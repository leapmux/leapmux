package sshworker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/util/version"
)

// remoteBridgeCommand builds a POSIX `/bin/sh -c '...'` command executing
// `remoteBinPath _ssh-bridge` via `exec` (no extra shell stays alive) with zero
// single quotes, backslashes, bangs, or newlines inside the single-quoted body
// so bash, zsh, dash, fish, tcsh, csh, and nu login shells all invoke it cleanly.
func remoteBridgeCommand(remoteBinPath string) string {
	if isPlainPosixToken(remoteBinPath) {
		return "/bin/sh -c 'exec " + remoteBinPath + " _ssh-bridge'"
	}
	return `/bin/sh -c 'BIN=` + posixAwkBytesExpr(remoteBinPath) + `; exec "$BIN" _ssh-bridge'`
}

// remoteStopBridgeCommand resolves an existing remote leapmux binary and runs
// `exec "$BIN" _ssh-bridge` in a single POSIX `/bin/sh -c '...'` invocation
// without running the full remote environment/agent probe.
func remoteStopBridgeCommand(dataDir, overrideDir, cacheVer, fallbackVer string) string {
	var candidates []string
	seen := make(map[string]struct{}, 3)
	for _, d := range []string{overrideDir, cacheVer, fallbackVer} {
		if d == "" {
			continue
		}
		tok := sanitizePathToken(d)
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		candidates = append(candidates, tok)
	}
	inner := fmt.Sprintf(
		`DATA_DIR=%s; BIN=""; for d in %s; do if [ -x "$DATA_DIR/bin/$d/leapmux" ]; then BIN="$DATA_DIR/bin/$d/leapmux"; break; fi; done; if [ -z "$BIN" ]; then if command -v leapmux >/dev/null 2>&1; then BIN=$(command -v leapmux); elif [ -x "$HOME/.local/bin/leapmux" ]; then BIN="$HOME/.local/bin/leapmux"; else for b in "$DATA_DIR/bin/"*/leapmux; do if [ -x "$b" ]; then BIN="$b"; fi; done; fi; fi; if [ -z "$BIN" ]; then echo LMX_NO_BINARY; exit 0; fi; exec "$BIN" _ssh-bridge`,
		remoteDataDirUploadExpr(dataDir), strings.Join(candidates, " "),
	)
	return "/bin/sh -c '" + inner + "'"
}

// StopRemoteWorker connects over SSH and asks `leapmux _ssh-bridge` to
// gracefully stop the detached remote Worker for spec.
func (s *Supervisor) StopRemoteWorker(ctx context.Context, spec HostSpec) error {
	if err := ValidateConfig(spec.Config); err != nil {
		return err
	}
	cacheVer, fallbackVer := s.cacheVersions()
	overrideDir := ""
	overridePath := strings.TrimSpace(spec.OverrideBinaryPath)
	if overridePath == "" {
		overridePath = strings.TrimSpace(os.Getenv(EnvSSHWorkerBinary))
	}
	if overridePath != "" {
		if sum, hashErr := sha256File(overridePath); hashErr == nil && len(sum) >= 12 {
			overrideDir = "override-" + sum[:12]
		}
	}

	env := BootstrapEnvelope{
		HubKey:         HubKey(spec.OwnerUserID, spec.ID),
		RemoteDataDir:  spec.Config.GetRemoteDataDir(),
		Ephemeral:      spec.EphemeralRunID != "",
		EphemeralRunID: spec.EphemeralRunID,
		StopWorker:     true,
	}

	var (
		reply BridgeSingleShotReply
		err   error
	)
	if !s.customRemoteCmdBuilder {
		envBytes, mErr := json.Marshal(env)
		if mErr != nil {
			return fmt.Errorf("marshal bootstrap envelope: %w", mErr)
		}
		stopCmd := remoteStopBridgeCommand(effectiveRemoteDataDir(spec.Config), overrideDir, cacheVer, fallbackVer)
		stdout, stderr, execErr := s.runner.Exec(ctx, spec.Config, stopCmd, bytes.NewReader(append(envBytes, '\n')))
		if bytes.Contains(stdout, []byte("LMX_NO_BINARY")) {
			// No remote binary exists, so no remote Worker is installed to stop.
			return nil
		}
		if parsed, ok := parseSingleShotReply(stdout); ok {
			reply = parsed
		} else if execErr != nil {
			if errors.Is(execErr, context.Canceled) {
				return execErr
			}
			var se *SshError
			if errors.As(execErr, &se) {
				return se
			}
			return ClassifyStderr(string(stderr), execErr)
		} else {
			return fmt.Errorf("unexpected response from remote _ssh-bridge: %q", strings.TrimSpace(string(stdout)))
		}
	} else {
		// Custom RemoteCommandBuilder path: locate any existing remote binary
		// with a lightweight lookup, then invoke s.remoteCmdBuilder(remoteBin).
		remoteBin, locErr := s.locateRemoteBinaryForStop(ctx, spec.Config, overrideDir, cacheVer, fallbackVer)
		if locErr != nil {
			return locErr
		}
		if remoteBin == "" {
			return nil
		}
		reply, err = s.runDirectBridge(ctx, spec.Config, remoteBin, env)
		if err != nil {
			return err
		}
	}

	if !reply.OK {
		return &SshError{
			Code:    bridgeErrorCode(reply.ErrorCode),
			Message: cmp.Or(reply.Message, "remote worker stop failed"),
		}
	}
	return nil
}

func (s *Supervisor) locateRemoteBinaryForStop(ctx context.Context, cfg *leapmuxv1.SshHostConfig, overrideDir, cacheVer, fallbackVer string) (string, error) {
	var candidates []string
	for _, d := range []string{overrideDir, cacheVer, fallbackVer} {
		if d != "" {
			candidates = append(candidates, sanitizePathToken(d))
		}
	}
	script := fmt.Sprintf(`set -u
DATA_DIR=%s
BIN=""
for d in %s; do
  if [ -x "$DATA_DIR/bin/$d/leapmux" ]; then
    BIN="$DATA_DIR/bin/$d/leapmux"
    break
  fi
done
if [ -z "$BIN" ]; then
  if command -v leapmux >/dev/null 2>&1; then
    BIN=$(command -v leapmux)
  elif [ -x "$HOME/.local/bin/leapmux" ]; then
    BIN="$HOME/.local/bin/leapmux"
  else
    for b in "$DATA_DIR/bin/"*/leapmux; do
      if [ -x "$b" ]; then
        BIN="$b"
      fi
    done
  fi
fi
printf '%%s\n' "$BIN"
`, remoteDataDirExpr(effectiveRemoteDataDir(cfg)), strings.Join(candidates, " "))
	stdout, stderr, err := s.runner.Exec(ctx, cfg, "/bin/sh -s", strings.NewReader(script))
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return "", err
		}
		var se *SshError
		if errors.As(err, &se) {
			return "", se
		}
		return "", ClassifyStderr(string(stderr), err)
	}
	return strings.TrimSpace(string(stdout)), nil
}

func (s *Supervisor) runConnectAttempt(
	ctx context.Context,
	spec HostSpec,
	gen uint64,
	opts ConnectOptions,
) (string, *liveBridge, error) {
	cfg := spec.Config

	// 1. Explicit TOFU host-key pinning when requested; otherwise ProbeRemote
	// runs under BatchMode=yes (honoring StrictHostKeyChecking from local SSH
	// config and failing closed on unknown/changed keys by default) in one
	// round-trip without a redundant un-multiplexed CheckHostKey handshake.
	if opts.TrustHostKey {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING, "Verifying SSH host key", -1, nil)
		if _, _, err := trustHostKeyWithResult(ctx, s.runner, cfg, opts.ExpectedHostKeyFingerprint); err != nil {
			return "", nil, err
		}
	}

	// 2. Remote environment probe.
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING, "Probing remote host", -1, nil)
	cacheVer, fallbackVer := s.cacheVersions()
	probe, err := ProbeRemote(ctx, s.runner, cfg, cacheVer, fallbackVer)
	if err != nil {
		return "", nil, err
	}
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CHECKING_BINARY, "Checking remote LeapMux binary", -1, func(st *leapmuxv1.SshHostStatus) {
		st.RemoteOs = probe.OS
		st.RemoteArch = probe.Arch
		st.RemoteHostname = probe.Hostname
		if probe.ExistingBinaryVersion != "" {
			st.RemoteWorkerVersion = probe.ExistingBinaryVersion
		} else if probe.CachedBinaryPath != "" {
			st.RemoteWorkerVersion = cmp.Or(s.version, version.Value)
		}
	})

	// 3. Provision remote binary.
	localBin := ""
	if s.localBinaryPath != "" && probe.OS == runtime.GOOS && probe.Arch == runtime.GOARCH {
		localBin = s.localBinaryPath
	}
	remoteBin, err := EnsureRemoteBinary(ctx, s.runner, cfg, probe, BootstrapOptions{
		ExpectedVersion:    s.version,
		ExpectedCommit:     s.commit,
		LocalBinaryPath:    localBin,
		OverrideBinaryPath: spec.OverrideBinaryPath,
		BinaryProvider:     s.binaryProvider,
	}, func(stage leapmuxv1.SshHostStage, detail string, percent int32) {
		s.updateHostStage(spec, gen, stage, detail, percent, nil)
	})
	if err != nil {
		return "", nil, err
	}

	// 4. Resolve transport mode.
	transportMode, err := resolveTransportMode(cfg.GetTransportMode(), spec.DirectHubURL)
	if err != nil {
		return "", nil, err
	}
	if transportMode == BridgeTransportBridge {
		if s.dialPipe == nil && s.endpoint == nil {
			return "", nil, errors.New("ssh supervisor: bridge transport requires DialPipe or Endpoint")
		}
		if s.dialPipe == nil && s.endpoint != nil && locallisten.IsLocal(s.endpoint.URL()) {
			return "", nil, fmt.Errorf("ssh supervisor: bridge transport forbids local IPC endpoint %q; use DialPipe for in-process Hub bridges", s.endpoint.URL())
		}
	}

	// 5. Up-front stale-registration check when a previously linked WorkerID is
	// recorded on the host.
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING, "Registering remote Worker", -1, nil)
	resetStale := opts.ResetStaleRegistration
	if !resetStale && spec.WorkerID != "" && s.callbacks != nil {
		exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.ID, spec.WorkerID)
		if checkErr != nil {
			return "", nil, fmt.Errorf("check existing worker %q: %w", spec.WorkerID, checkErr)
		}
		if !exists {
			resetStale = true
		}
	}

	// Supply client-provided registration key directly when Callbacks is nil,
	// or mint a fresh single-use registration key via Callbacks only when
	// registration is likely needed (cold host, stale reset, or ephemeral) —
	// warm reconnects and auto-reconnect retries skip speculative mint/revoke
	// RPCs and mint on demand if remote reports REGISTRATION_REQUIRED.
	var (
		mintedRegKey string
		regKey       = strings.TrimSpace(opts.RegistrationKey)
		keyConsumed  bool
		keyRevoked   bool
	)
	ensureRegKeyMinted := func() error {
		if s.callbacks == nil || regKey != "" {
			return nil
		}
		key, mintErr := s.callbacks.MintRegistrationKey(ctx)
		if mintErr != nil {
			return &SshError{
				Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
				Message: fmt.Sprintf("mint registration key: %v", mintErr),
				Cause:   mintErr,
			}
		}
		mintedRegKey = key
		regKey = key
		return nil
	}
	if s.callbacks != nil && regKey == "" && (spec.WorkerID == "" || resetStale || spec.EphemeralRunID != "") {
		if err := ensureRegKeyMinted(); err != nil {
			return "", nil, err
		}
	}
	revokeUnusedKey := func() {
		if keyRevoked || mintedRegKey == "" || s.callbacks == nil {
			return
		}
		keyRevoked = true
		revCtx, revCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer revCancel()
		_ = s.callbacks.RevokeRegistrationKey(revCtx, mintedRegKey)
	}
	defer func() {
		if !keyConsumed {
			revokeUnusedKey()
		}
	}()

	env := BootstrapEnvelope{
		HubKey:                 HubKey(spec.OwnerUserID, spec.ID),
		WorkerName:             workerDisplayName(cfg),
		RegistrationKey:        regKey,
		EncryptionMode:         s.encryptionMode,
		TransportMode:          transportMode,
		DirectHubURL:           spec.DirectHubURL,
		RemoteDataDir:          cfg.GetRemoteDataDir(),
		Ephemeral:              spec.EphemeralRunID != "",
		EphemeralRunID:         spec.EphemeralRunID,
		ResetStaleRegistration: resetStale,
	}

	// 6. Launch `_ssh-bridge` (with at most one retry for stale remote
	// state.json or an unexpected missing remote state.json on a warm reconnect).
	var (
		reportedWorkerID string
		live             *liveBridge
	)
	for attemptIdx := range 2 {
		env.RegistrationKey = regKey
		var (
			reusedState  bool
			unusedRegKey bool
			startErr     error
		)
		if transportMode == BridgeTransportBridge {
			live, reportedWorkerID, reusedState, unusedRegKey, startErr = s.startBridgeAndAwaitRegistered(ctx, cfg, remoteBin, env)
		} else {
			var reply BridgeSingleShotReply
			reply, startErr = s.runDirectBridge(ctx, cfg, remoteBin, env)
			if startErr == nil {
				if !reply.OK {
					startErr = &SshError{
						Code:    bridgeErrorCode(reply.ErrorCode),
						Message: cmp.Or(reply.Message, "remote direct registration failed"),
					}
				} else {
					reportedWorkerID = reply.WorkerID
					reusedState = reply.ReusedState
					unusedRegKey = reply.UnusedRegistrationKey
				}
			}
		}
		if startErr != nil {
			if live != nil {
				live.close(s.closeTimeoutFor(live.ephemeral))
				live = nil
			}
			if attemptIdx == 0 && s.callbacks != nil && regKey == "" &&
				ErrorCodeOf(startErr) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED {
				if err := ensureRegKeyMinted(); err != nil {
					return "", nil, err
				}
				continue
			}
			return "", nil, startErr
		}

		// Uniform stale-state check for BOTH bridge and direct modes when Hub
		// callbacks are wired: even when spec.WorkerID == "", a reused remote
		// state.json may refer to a deleted Worker or another user's/host's
		// Worker. Verify BEFORE persisting WorkerID or revoking the key.
		if reusedState && s.callbacks != nil {
			exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.ID, reportedWorkerID)
			if checkErr != nil {
				if live != nil {
					live.close(s.closeTimeoutFor(live.ephemeral))
					live = nil
				}
				return "", nil, fmt.Errorf("verify reused remote worker %q: %w", reportedWorkerID, checkErr)
			}
			if !exists {
				if live != nil {
					// Wait for `_ssh-bridge` #1 to exit completely before
					// launching `_ssh-bridge` #2 with reset_stale_registration.
					live.close(s.closeTimeoutFor(live.ephemeral))
					live = nil
				}
				if attemptIdx == 0 {
					if err := ensureRegKeyMinted(); err != nil {
						return "", nil, err
					}
					env.ResetStaleRegistration = true
					continue
				}
				return "", nil, &SshError{
					Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
					Message: fmt.Sprintf("reused remote worker %q is invalid on this Hub after reset", reportedWorkerID),
				}
			}
		}

		// Worker is verified valid (or caller handles Hub verification when
		// Callbacks is nil): persist linkage and revoke unused key.
		if reportedWorkerID != "" && s.persistWorkerID != nil {
			if persistErr := s.persistWorkerID(ctx, spec.OwnerUserID, spec.ID, reportedWorkerID); persistErr != nil {
				if live != nil {
					live.close(s.closeTimeoutFor(live.ephemeral))
					live = nil
				}
				return "", nil, fmt.Errorf("persist ssh host worker link %q: %w", reportedWorkerID, persistErr)
			}
		}
		if unusedRegKey {
			revokeUnusedKey()
		} else if mintedRegKey != "" {
			keyConsumed = true
		}
		break
	}

	// 7. In bridge mode, wait for `worker_started` control event.
	if live != nil {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER, "Starting remote Worker", -1, nil)
		if _, err := awaitBridgeControlEvent(ctx, live, BridgeEventWorkerStarted); err != nil {
			live.close(s.closeTimeoutFor(live.ephemeral))
			return "", nil, err
		}
	}

	// 8. Optionally wait for the remote Worker's WebSocket channel to appear
	// online on the Hub.
	if opts.WaitOnline && s.callbacks != nil && reportedWorkerID != "" {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CONNECTING_CHANNEL, "Waiting for Worker channel", -1, nil)
		if err := s.callbacks.WaitWorkerOnline(ctx, reportedWorkerID); err != nil {
			if live != nil {
				live.close(s.closeTimeoutFor(live.ephemeral))
			}
			return "", nil, err
		}
	}

	return reportedWorkerID, live, nil
}

func (s *Supervisor) startBridgeAndAwaitRegistered(
	ctx context.Context,
	cfg *leapmuxv1.SshHostConfig,
	remoteBin string,
	env BootstrapEnvelope,
) (live *liveBridge, workerID string, reusedState bool, unusedRegKey bool, err error) {
	envBytes, err := json.Marshal(env)
	if err != nil {
		return nil, "", false, false, fmt.Errorf("marshal bootstrap envelope: %w", err)
	}
	envLine := append(envBytes, '\n')

	// Start the SSH child with context.Background() so canceling a caller or
	// shutdown context never SIGKILLs ssh before GracefulClose lets an ephemeral
	// `_ssh-bridge` stop its Worker and delete its temp directory.
	proc, err := s.runner.StartBridge(context.Background(), cfg, s.remoteCmdBuilder(remoteBin))
	if err != nil {
		return nil, "", false, false, err
	}

	// Cancel startup cleanly if ctx ends before the preamble finishes. For
	// ephemeral hosts, close stdin first so a started remote `_ssh-bridge` can
	// tear down cleanly, then escalate to proc.Close() after the ephemeral stop
	// timeout so a stalled pre-exec OpenSSH process cannot hang SkipPreamble.
	var (
		abortMu       sync.Mutex
		preambleDone  bool
		escalateTimer *time.Timer
		abortDeadline time.Time
	)
	stopAbort := context.AfterFunc(ctx, func() {
		abortMu.Lock()
		if preambleDone {
			abortMu.Unlock()
			return
		}
		if !env.Ephemeral {
			abortMu.Unlock()
			_ = proc.Close()
			return
		}
		_ = proc.Stdin.Close()
		timeout := s.closeTimeoutFor(true)
		abortDeadline = time.Now().Add(timeout)
		escalateTimer = time.AfterFunc(timeout, func() {
			_ = proc.Close()
		})
		abortMu.Unlock()
	})
	cancelAbort := func() time.Time {
		stopAbort()
		abortMu.Lock()
		preambleDone = true
		if escalateTimer != nil {
			escalateTimer.Stop()
		}
		dl := abortDeadline
		abortMu.Unlock()
		return dl
	}

	if _, writeErr := proc.Stdin.Write(envLine); writeErr != nil {
		cancelAbort()
		_ = proc.Close()
		_ = proc.Wait()
		return nil, "", false, false, ClassifyStderr(proc.Stderr(), fmt.Errorf("write bootstrap envelope: %w", writeErr))
	}

	metaJSON, restReader, preambleErr := mux.SkipPreamble(proc.Stdout, MuxSentinel, 64*1024)
	dl := cancelAbort()
	if preambleErr != nil {
		closeTimeout := s.closeTimeoutFor(env.Ephemeral)
		if !dl.IsZero() {
			closeTimeout = max(time.Until(dl), 0)
		}
		_ = proc.GracefulClose(closeTimeout)
		if ctx.Err() != nil {
			return nil, "", false, false, ctx.Err()
		}
		classified := ClassifyStderr(proc.Stderr(), fmt.Errorf("read ssh bridge preamble: %w", preambleErr))
		if classified.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || classified.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
			return nil, "", false, false, enrichHostKeyError(ctx, s.runner, cfg, classified)
		}
		return nil, "", false, false, classified
	}

	var meta BridgeStartupMeta
	if err := json.Unmarshal(metaJSON, &meta); err != nil {
		_ = proc.GracefulClose(s.closeTimeoutFor(env.Ephemeral))
		return nil, "", false, false, fmt.Errorf("parse ssh bridge startup metadata: %w", err)
	}
	if meta.Protocol != 1 {
		_ = proc.GracefulClose(s.closeTimeoutFor(env.Ephemeral))
		return nil, "", false, false, fmt.Errorf("unsupported ssh bridge protocol version %d", meta.Protocol)
	}

	proxy, err := NewBridgeProxy(BridgeProxyConfig{
		DialPipe: s.dialPipe,
		Endpoint: s.endpoint,
	})
	if err != nil {
		_ = proc.GracefulClose(s.closeTimeoutFor(env.Ephemeral))
		return nil, "", false, false, err
	}

	controlCh := make(chan BridgeControlEvent, 16)
	sess := mux.New(restReader, proc.Stdin, mux.Config{
		Clock: s.clock,
		OnControl: func(payload []byte) {
			var ev BridgeControlEvent
			if json.Unmarshal(payload, &ev) != nil {
				return
			}
			select {
			case controlCh <- ev:
			default:
			}
		},
	})

	proxyDone := make(chan struct{})
	go func() {
		defer close(proxyDone)
		_ = proxy.Serve(sess)
	}()

	live = &liveBridge{
		proc:      proc,
		sess:      sess,
		proxy:     proxy,
		proxyDone: proxyDone,
		controlCh: controlCh,
		ephemeral: env.Ephemeral,
	}

	// Wait for the "registered" control event.
	ev, waitErr := awaitBridgeControlEvent(ctx, live, BridgeEventRegistered)
	if waitErr != nil {
		live.close(s.closeTimeoutFor(env.Ephemeral))
		return nil, "", false, false, waitErr
	}
	return live, ev.WorkerID, ev.ReusedState, ev.UnusedRegistrationKey, nil
}

func handleAwaitedControlEvent(ev BridgeControlEvent, wantEvent BridgeEventType) (bool, BridgeControlEvent, error) {
	if ev.Event == wantEvent {
		return true, ev, nil
	}
	switch ev.Event {
	case BridgeEventError:
		return true, BridgeControlEvent{}, controlEventError(ev)
	case BridgeEventWorkerExited:
		return true, BridgeControlEvent{}, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
			Message: cmp.Or(ev.Message, fmt.Sprintf("remote worker exited: %s", ev.Reason)),
		}
	case BridgeEventRegistered, BridgeEventWorkerStarted:
		return false, BridgeControlEvent{}, nil
	}
	return false, BridgeControlEvent{}, nil
}

func awaitBridgeControlEvent(ctx context.Context, live *liveBridge, wantEvent BridgeEventType) (BridgeControlEvent, error) {
	for {
		select {
		case ev := <-live.controlCh:
			if matched, res, err := handleAwaitedControlEvent(ev, wantEvent); matched {
				return res, err
			}
		case <-live.sess.Done():
			// Drain any control event delivered before readLoop closed Done on
			// EOF so a select tie against sess.Done never drops a final error.
			for {
				select {
				case ev := <-live.controlCh:
					if matched, res, err := handleAwaitedControlEvent(ev, wantEvent); matched {
						return res, err
					}
				default:
					return BridgeControlEvent{}, ClassifyStderr(live.proc.Stderr(), cmp.Or(live.sess.Err(), io.EOF))
				}
			}
		case <-ctx.Done():
			return BridgeControlEvent{}, ctx.Err()
		}
	}
}

func (s *Supervisor) runDirectBridge(
	ctx context.Context,
	cfg *leapmuxv1.SshHostConfig,
	remoteBin string,
	env BootstrapEnvelope,
) (BridgeSingleShotReply, error) {
	envBytes, err := json.Marshal(env)
	if err != nil {
		return BridgeSingleShotReply{}, fmt.Errorf("marshal bootstrap envelope: %w", err)
	}
	stdout, stderr, err := s.runner.Exec(ctx, cfg, s.remoteCmdBuilder(remoteBin), bytes.NewReader(append(envBytes, '\n')))
	if reply, ok := parseSingleShotReply(stdout); ok {
		return reply, nil
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return BridgeSingleShotReply{}, err
		}
		var se *SshError
		if errors.As(err, &se) {
			if se.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || se.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				return BridgeSingleShotReply{}, enrichHostKeyError(ctx, s.runner, cfg, se)
			}
			return BridgeSingleShotReply{}, se
		}
		return BridgeSingleShotReply{}, ClassifyStderr(string(stderr), err)
	}
	return BridgeSingleShotReply{}, fmt.Errorf("unexpected response from remote _ssh-bridge: %q", strings.TrimSpace(string(stdout)))
}

func parseSingleShotReply(stdout []byte) (BridgeSingleShotReply, bool) {
	lines := strings.Split(strings.TrimSpace(string(stdout)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var reply BridgeSingleShotReply
		if json.Unmarshal([]byte(line), &reply) == nil {
			return reply, true
		}
	}
	return BridgeSingleShotReply{}, false
}

// IsValidDirectHubURL reports whether raw parses as an http or https URL with a
// non-empty host (rejecting empty strings, hostless "http://", and unix:/npipe:
// local IPC endpoints).
func IsValidDirectHubURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != "" && u.Hostname() != ""
}

func resolveTransportMode(mode leapmuxv1.SshTransportMode, directHubURL string) (BridgeTransportMode, error) {
	switch mode {
	case leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE:
		return BridgeTransportBridge, nil
	case leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT:
		if !IsValidDirectHubURL(directHubURL) {
			return "", fmt.Errorf("direct transport mode requires a valid http(s) Hub URL (got %q)", directHubURL)
		}
		return BridgeTransportDirect, nil
	default:
		return "", fmt.Errorf("unsupported ssh transport mode %v", mode)
	}
}

func bridgeErrorCode(code BridgeErrorCode) leapmuxv1.SshErrorCode {
	switch code {
	case BridgeErrorRegistrationRequired:
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED
	case BridgeErrorRegistrationFailed:
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED
	case BridgeErrorTimeout:
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT
	case BridgeErrorWorkerStartFailed,
		BridgeErrorStopFailed,
		BridgeErrorInvalidRequest:
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
	}
	return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
}

func controlEventError(ev BridgeControlEvent) *SshError {
	return &SshError{
		Code:    bridgeErrorCode(ev.ErrorCode),
		Message: cmp.Or(ev.Message, "remote bridge reported an error"),
	}
}

func workerDisplayName(cfg *leapmuxv1.SshHostConfig) string {
	if cfg == nil {
		return "ssh-worker"
	}
	if name := strings.TrimSpace(cfg.GetDisplayName()); name != "" {
		return name
	}
	if target := strings.TrimSpace(cfg.GetTarget()); target != "" {
		return target
	}
	return "ssh-worker"
}
