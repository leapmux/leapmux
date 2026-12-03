package sshworker

import (
	"bufio"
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

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/util/version"
)

const (
	// AwaitingRegTimerTag tags the quartz timer that closes a paused
	// REGISTRATION_REQUIRED session if no follow-up Connect arrives in 30s.
	AwaitingRegTimerTag = "sshworker.awaiting_reg_timeout"

	bridgePreambleAbortTimerTag = "sshworker.bridge_preamble_abort"

	defaultAwaitingRegTimeout = 30 * time.Second
)

// errHandoffTransportDead signals that a handed-off live or awaitingReg
// session closed or hit EOF before completing retry_register so Connect falls
// back to opening a fresh SingleSession.
var errHandoffTransportDead = errors.New("handed-off ssh bridge session closed before registration")

type awaitingRegSession struct {
	live       *liveBridge
	directProc *BridgeProcess
	directBr   *bufio.Reader
	usedKeyIDs []string
	onRelease  func(usedKeyIDs []string)
	configHash string
	timer      *quartz.Timer
	stopCh     chan struct{}
	stopOnce   sync.Once
	closeOnce  sync.Once
}

func (a *awaitingRegSession) stopTimer() {
	if a == nil {
		return
	}
	a.stopOnce.Do(func() {
		if a.stopCh != nil {
			close(a.stopCh)
		}
		if a.timer != nil {
			a.timer.Stop()
		}
	})
}

func (a *awaitingRegSession) close(s *Supervisor) {
	if a == nil {
		return
	}
	a.stopTimer()
	a.closeOnce.Do(func() {
		if a.live != nil {
			a.live.close(s.closeTimeoutFor(a.live.ephemeral))
			return
		}
		if a.directProc != nil {
			_ = a.directProc.GracefulClose(DefaultPersistentCloseTimeout)
		}
		if a.onRelease != nil && len(a.usedKeyIDs) > 0 {
			a.onRelease(a.usedKeyIDs)
		}
	})
}

func attachLiveBridgeAttemptCancel(ctx context.Context, live *liveBridge) (detach func()) {
	if ctx == nil || live == nil {
		return func() {}
	}
	var (
		mu       sync.Mutex
		detached bool
	)
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		if detached {
			mu.Unlock()
			return
		}
		mu.Unlock()
		if live.sess != nil {
			_ = live.sess.Close()
		}
		if live.ephemeral {
			// Ephemeral hosts close stdin (EOF) so live.close enforces the
			// ephemeral drain timeout rather than calling raw proc.Close().
			if live.proc != nil && live.proc.Stdin != nil {
				_ = live.proc.Stdin.Close()
			}
			return
		}
		if live.proc != nil {
			_ = live.proc.Close()
		}
	})
	return func() {
		mu.Lock()
		detached = true
		mu.Unlock()
		stop()
	}
}

func attachBridgeProcessAttemptCancel(ctx context.Context, proc *BridgeProcess) (detach func()) {
	if ctx == nil || proc == nil {
		return func() {}
	}
	var (
		mu       sync.Mutex
		detached bool
	)
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		if detached {
			mu.Unlock()
			return
		}
		mu.Unlock()
		_ = proc.Close()
	})
	return func() {
		mu.Lock()
		detached = true
		mu.Unlock()
		stop()
	}
}

func drainControlChannel(ch chan BridgeControlEvent) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func sendBridgeControlCmd(sess *mux.Session, cmd BridgeControlCommand) error {
	payload, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return sess.SendControl(payload)
}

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
		execCfg, cleanupExec := s.prepareSilentAgentExec(ctx, spec.Config)
		defer cleanupExec()
		stopCmd := remoteStopBridgeCommand(effectiveRemoteDataDir(spec.Config), overrideDir, cacheVer, fallbackVer)
		stdout, stderr, execErr := s.runner.ExecWithConfig(ctx, spec.Config, stopCmd, bytes.NewReader(append(envBytes, '\n')), execCfg)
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
	execCfg, cleanupExec := s.prepareSilentAgentExec(ctx, cfg)
	defer cleanupExec()
	stdout, stderr, err := s.runner.ExecWithConfig(ctx, cfg, "/bin/sh -s", strings.NewReader(script), execCfg)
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

func (s *Supervisor) prepareSilentAgentExec(ctx context.Context, cfg *leapmuxv1.SshHostConfig) (*AttemptExecConfig, func()) {
	if s.authBroker == nil || cfg == nil || cfg.GetNonInteractiveOnly() {
		return nil, func() {}
	}
	handle, err := s.authBroker.PrepareAttempt(ctx, PrepareAttemptRequest{
		Runner:          s.runner,
		Config:          cfg,
		SilentAgentOnly: true,
	})
	if err != nil || handle == nil {
		return nil, func() {}
	}
	cleanup := handle.Close
	if cleanup == nil {
		cleanup = func() {}
	}
	return handle.ExecConfig, cleanup
}

func (s *Supervisor) runConnectAttempt(
	ctx context.Context,
	spec HostSpec,
	gen uint64,
	opts ConnectOptions,
	claimedGrant *ClaimedGrant,
) (string, *liveBridge, *awaitingRegSession, error) {
	cfg := spec.Config

	// 1. Explicit TOFU host-key pinning BEFORE PrepareAttempt so known_hosts
	// already contains the newly trusted fingerprint when the broker scans
	// known_hosts for this hop.
	if opts.TrustHostKey {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING, "Verifying SSH host key", -1, nil)
		if _, _, err := trustHostKeyWithResult(ctx, s.runner, cfg, opts.ExpectedHostKeyFingerprint); err != nil {
			return "", nil, nil, err
		}
	}

	attemptCtx := ctx
	var (
		authHandle *AttemptHandle
		execCfg    *AttemptExecConfig
	)
	if s.authBroker != nil {
		var prepErr error
		authHandle, prepErr = s.authBroker.PrepareAttempt(ctx, PrepareAttemptRequest{
			Runner:                s.runner,
			Config:                cfg,
			HostRowID:             spec.ID,
			HostLabel:             workerDisplayName(cfg),
			OwnerUserID:           spec.OwnerUserID,
			HubScope:              cmp.Or(spec.HubScope, s.hubScope),
			ClaimedGrant:          claimedGrant,
			AllowSilentVaultReuse: opts.AllowSilentVaultReuse,
		})
		if prepErr != nil {
			return "", nil, nil, prepErr
		}
		if authHandle != nil {
			if authHandle.Close != nil {
				defer authHandle.Close()
			}
			if authHandle.AttemptCtx != nil {
				attemptCtx = authHandle.AttemptCtx
			}
			execCfg = authHandle.ExecConfig
		}
	}

	classifyAuthErr := func(inErr error) error {
		if inErr == nil {
			return nil
		}
		if ErrorCodeOf(inErr) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED {
			if authHandle != nil && authHandle.OnAuthFailed != nil {
				authHandle.OnAuthFailed()
			}
			if claimedGrant == nil && authHandle != nil && authHandle.InteractiveEligible {
				return &SshError{
					Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_REQUIRED,
					Message: fmt.Sprintf("SSH sign-in required for %q", cfg.GetTarget()),
					Cause:   inErr,
				}
			}
		}
		return inErr
	}

	// 2 & 3. Remote environment probe + binary provisioning on one session
	// (adopting a parked Test session when ADOPT_TEST matches and stays alive).
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING, "Probing remote host", -1, nil)
	cacheVer, fallbackVer := s.cacheVersions()

	var (
		session        *SingleSession
		detachSession  = func() {}
		sessionOwned   bool
		adoptedSession bool
		probe          *RemoteProbe
		err            error
	)
	defer func() {
		detachSession()
		if sessionOwned && session != nil {
			usedKeys := session.UsedKeyIDs()
			_ = session.Close()
			s.releaseUsedKeys(usedKeys)
		}
	}()

	if !s.customRemoteCmdBuilder &&
		claimedGrant != nil &&
		claimedGrant.Action == SignInActionAdoptTest &&
		claimedGrant.LinkedTestGrantID != "" &&
		s.parkedTests != nil {
		verifiedFPs := ""
		if authHandle != nil {
			verifiedFPs = authHandle.VerifiedHopFingerprints
		}
		adoptKey := ParkedTestKey{
			OwnerUserID:             spec.OwnerUserID,
			HubScope:                cmp.Or(spec.HubScope, s.hubScope),
			ConfigHash:              ParkedTestConfigHash(cfg),
			VerifiedHopFingerprints: verifiedFPs,
			LinkedTestGrantID:       claimedGrant.LinkedTestGrantID,
		}
		if adopted, ok := s.parkedTests.Adopt(adoptKey); ok && adopted != nil && adopted.Session != nil {
			detachAdopted := adopted.Session.AttachContext(attemptCtx)
			if pingErr := adopted.Session.Ping(attemptCtx); pingErr == nil {
				session = adopted.Session
				detachSession = detachAdopted
				probe = adopted.Probe
				sessionOwned = true
				adoptedSession = true
			} else {
				detachAdopted()
				_ = adopted.Session.Close()
				s.releaseUsedKeys(adopted.UsedKeyIDs)
			}
		}
	}

	if !adoptedSession {
		if !s.customRemoteCmdBuilder {
			session, err = OpenSingleSession(attemptCtx, s.runner, cfg, execCfg)
			if err != nil {
				return "", nil, nil, classifyAuthErr(err)
			}
			detachSession = session.AttachContext(attemptCtx)
			sessionOwned = true
			probe, err = session.Probe(attemptCtx, cacheVer, fallbackVer)
			if err != nil {
				return "", nil, nil, classifyAuthErr(err)
			}
			// SSH authentication succeeded as soon as __LEAPMUX_PROBE_END__
			// arrived: commit any pending server password / PAM saves now so
			// REGISTRATION_REQUIRED on attempt #1 still persists them.
			if authHandle != nil && authHandle.CommitPendingSaves != nil {
				_ = authHandle.CommitPendingSaves(attemptCtx)
			}
			if authHandle != nil && authHandle.UsedKeyIDs != nil {
				if usedKeys := authHandle.UsedKeyIDs(); len(usedKeys) > 0 {
					if s.authBroker != nil {
						s.authBroker.AcquireBridgeUse(usedKeys...)
					}
					session.SetUsedKeyIDs(usedKeys)
				}
			}
		} else {
			probe, err = ProbeRemote(attemptCtx, s.runner, cfg, cacheVer, fallbackVer)
			if err != nil {
				return "", nil, nil, classifyAuthErr(err)
			}
		}
	}

	// Continue the rest of the attempt on attemptCtx so cancelling a touch
	// prompt or caller context aborts provisioning and registration cleanly.
	ctx = attemptCtx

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

	localBin := ""
	if s.localBinaryPath != "" && probe.OS == runtime.GOOS && probe.Arch == runtime.GOARCH {
		localBin = s.localBinaryPath
	}
	bootOpts := BootstrapOptions{
		ExpectedVersion:    s.version,
		ExpectedCommit:     s.commit,
		LocalBinaryPath:    localBin,
		OverrideBinaryPath: spec.OverrideBinaryPath,
		BinaryProvider:     s.binaryProvider,
	}
	onProgress := func(stage leapmuxv1.SshHostStage, detail string, percent int32) {
		s.updateHostStage(spec, gen, stage, detail, percent, nil)
	}
	var remoteBin string
	if sessionOwned {
		remoteBin, err = ensureRemoteBinaryOnSession(ctx, session, cfg, probe, bootOpts, onProgress)
	} else {
		remoteBin, err = EnsureRemoteBinary(ctx, s.runner, cfg, probe, bootOpts, onProgress)
	}
	if err != nil {
		return "", nil, nil, err
	}

	// 4. Resolve transport mode.
	transportMode, err := resolveTransportMode(cfg.GetTransportMode(), spec.DirectHubURL)
	if err != nil {
		return "", nil, nil, err
	}
	if transportMode == BridgeTransportBridge {
		if s.dialPipe == nil && s.endpoint == nil {
			return "", nil, nil, errors.New("ssh supervisor: bridge transport requires DialPipe or Endpoint")
		}
		if s.dialPipe == nil && s.endpoint != nil && locallisten.IsLocal(s.endpoint.URL()) {
			return "", nil, nil, fmt.Errorf("ssh supervisor: bridge transport forbids local IPC endpoint %q; use DialPipe for in-process Hub bridges", s.endpoint.URL())
		}
	}

	// 5. Up-front stale-registration check when a previously linked WorkerID is
	// recorded on the host.
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING, "Registering remote Worker", -1, nil)
	resetStale := opts.ResetStaleRegistration
	if !resetStale && spec.WorkerID != "" && s.callbacks != nil {
		exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.ID, spec.WorkerID)
		if checkErr != nil {
			return "", nil, nil, fmt.Errorf("check existing worker %q: %w", spec.WorkerID, checkErr)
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
			return "", nil, nil, err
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
		AwaitRegistrationAck:   s.callbacks != nil,
		AwaitRegistrationRetry: true,
	}

	takeExecProcess := func() (*BridgeProcess, io.Reader, []string, error) {
		if sessionOwned && session != nil {
			usedKeys := session.UsedKeyIDs()
			proc, br, execErr := session.ExecBridge(remoteBin)
			sessionOwned = false
			// Detach SingleSession's caller cancel hook BEFORE handing proc to
			// any surviving owner (liveBridge, awaitingReg, or direct-mode reader).
			detachSession()
			if execErr != nil {
				_ = session.Close()
				s.releaseUsedKeys(usedKeys)
				return nil, nil, nil, execErr
			}
			return proc, br, usedKeys, nil
		}
		proc, startErr := s.runner.StartBridge(context.Background(), cfg, s.remoteCmdBuilder(remoteBin))
		if startErr != nil {
			return nil, nil, nil, startErr
		}
		return proc, proc.Stdout, nil, nil
	}

	// 6. Launch `_ssh-bridge` (reusing the same authenticated session for
	// in-band registration ack/retry whenever supported, with fallback for
	// legacy test stubs).
	var (
		reportedWorkerID string
		live             *liveBridge
	)
	if transportMode == BridgeTransportBridge {
		for attemptIdx := range 2 {
			env.RegistrationKey = regKey
			if live == nil {
				proc, stdoutReader, usedKeys, procErr := takeExecProcess()
				if procErr != nil {
					return "", nil, nil, procErr
				}
				var startErr error
				live, startErr = s.startBridgeOnProcess(ctx, cfg, proc, stdoutReader, env, usedKeys)
				if startErr != nil {
					return "", nil, nil, startErr
				}
			}

			ev, waitErr := awaitBridgeControlEvent(ctx, live, BridgeEventRegistered, live.nextSeq)
			if waitErr != nil {
				if ev.Event == BridgeEventError && ev.ErrorCode == BridgeErrorRegistrationRequired {
					if ev.AwaitingRetry {
						if s.callbacks == nil {
							ar := &awaitingRegSession{
								live:       live,
								usedKeyIDs: append([]string(nil), live.usedKeyIDs...),
								configHash: ParkedTestConfigHash(cfg),
							}
							return "", nil, ar, controlEventError(ev)
						}
						if attemptIdx == 0 && regKey == "" {
							if err := ensureRegKeyMinted(); err != nil {
								live.close(s.closeTimeoutFor(live.ephemeral))
								return "", nil, nil, err
							}
							live.nextSeq++
							if sendErr := sendBridgeControlCmd(live.sess, BridgeControlCommand{
								Command:         BridgeCmdRetryRegister,
								RegistrationKey: regKey,
								Seq:             live.nextSeq,
							}); sendErr != nil {
								live.close(s.closeTimeoutFor(live.ephemeral))
								live = nil
								continue
							}
							continue
						}
					} else if attemptIdx == 0 && s.callbacks != nil && regKey == "" {
						live.close(s.closeTimeoutFor(live.ephemeral))
						live = nil
						if err := ensureRegKeyMinted(); err != nil {
							return "", nil, nil, err
						}
						continue
					}
				}
				live.close(s.closeTimeoutFor(live.ephemeral))
				return "", nil, nil, waitErr
			}

			reportedWorkerID = ev.WorkerID
			reusedState := ev.ReusedState
			unusedRegKey := ev.UnusedRegistrationKey

			if reusedState && s.callbacks != nil {
				exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.ID, reportedWorkerID)
				if checkErr != nil {
					live.close(s.closeTimeoutFor(live.ephemeral))
					return "", nil, nil, fmt.Errorf("verify reused remote worker %q: %w", reportedWorkerID, checkErr)
				}
				if !exists {
					if attemptIdx == 0 {
						if err := ensureRegKeyMinted(); err != nil {
							live.close(s.closeTimeoutFor(live.ephemeral))
							return "", nil, nil, err
						}
						if live.inBandControl {
							live.nextSeq++
							if sendErr := sendBridgeControlCmd(live.sess, BridgeControlCommand{
								Command:                BridgeCmdRetryRegister,
								RegistrationKey:        regKey,
								ResetStaleRegistration: true,
								Seq:                    live.nextSeq,
							}); sendErr == nil {
								continue
							}
						}
						live.close(s.closeTimeoutFor(live.ephemeral))
						live = nil
						env.ResetStaleRegistration = true
						continue
					}
					live.close(s.closeTimeoutFor(live.ephemeral))
					return "", nil, nil, &SshError{
						Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
						Message: fmt.Sprintf("reused remote worker %q is invalid on this Hub after reset", reportedWorkerID),
					}
				}
			}

			if reportedWorkerID != "" && s.persistWorkerID != nil {
				if persistErr := s.persistWorkerID(ctx, spec.OwnerUserID, spec.ID, reportedWorkerID); persistErr != nil {
					live.close(s.closeTimeoutFor(live.ephemeral))
					return "", nil, nil, fmt.Errorf("persist ssh host worker link %q: %w", reportedWorkerID, persistErr)
				}
			}
			if unusedRegKey {
				revokeUnusedKey()
			} else if mintedRegKey != "" {
				keyConsumed = true
			}
			if live.inBandControl && env.AwaitRegistrationAck {
				if sendErr := sendBridgeControlCmd(live.sess, BridgeControlCommand{
					Command: BridgeCmdProceed,
					Seq:     live.nextSeq,
				}); sendErr != nil {
					live.close(s.closeTimeoutFor(live.ephemeral))
					return "", nil, nil, sendErr
				}
			}
			break
		}
	} else {
		var (
			directAwaiting *awaitingRegSession
			directErr      error
		)
		if sessionOwned {
			proc, brReader, usedKeys, procErr := takeExecProcess()
			if procErr != nil {
				return "", nil, nil, procErr
			}
			br, ok := brReader.(*bufio.Reader)
			if !ok {
				br = bufio.NewReaderSize(brReader, 64*1024)
			}
			reportedWorkerID, directAwaiting, directErr = s.runDirectOnProcess(
				ctx, spec, cfg, remoteBin, proc, br, env, usedKeys,
				&regKey, &mintedRegKey, &keyConsumed, ensureRegKeyMinted, revokeUnusedKey,
			)
		} else {
			reportedWorkerID, directErr = s.runDirectLegacyLoop(
				ctx, spec, cfg, remoteBin, env,
				&regKey, &mintedRegKey, &keyConsumed, ensureRegKeyMinted, revokeUnusedKey,
			)
		}
		if directErr != nil {
			return "", nil, directAwaiting, directErr
		}
	}

	// 7. In bridge mode, wait for `worker_started` control event.
	if live != nil {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER, "Starting remote Worker", -1, nil)
		if _, err := awaitBridgeControlEvent(ctx, live, BridgeEventWorkerStarted, live.nextSeq); err != nil {
			live.close(s.closeTimeoutFor(live.ephemeral))
			return "", nil, nil, err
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
			return "", nil, nil, err
		}
	}

	return reportedWorkerID, live, nil, nil
}

func (s *Supervisor) runDirectOnProcess(
	ctx context.Context,
	spec HostSpec,
	cfg *leapmuxv1.SshHostConfig,
	remoteBin string,
	proc *BridgeProcess,
	br *bufio.Reader,
	env BootstrapEnvelope,
	usedKeys []string,
	regKey *string,
	mintedRegKey *string,
	keyConsumed *bool,
	ensureRegKeyMinted func() error,
	revokeUnusedKey func(),
) (string, *awaitingRegSession, error) {
	detachProc := attachBridgeProcessAttemptCancel(ctx, proc)
	procOwned := true
	defer func() {
		detachProc()
		if procOwned {
			_ = proc.GracefulClose(DefaultPersistentCloseTimeout)
			s.releaseUsedKeys(usedKeys)
		}
	}()

	envBytes, err := json.Marshal(env)
	if err != nil {
		return "", nil, fmt.Errorf("marshal bootstrap envelope: %w", err)
	}
	if _, err := proc.Stdin.Write(append(envBytes, '\n')); err != nil {
		return "", nil, ClassifyStderr(proc.Stderr(), fmt.Errorf("write bootstrap envelope: %w", err))
	}

	var (
		reportedWorkerID string
		fallbackReset    bool
	)
	for attemptIdx := range 2 {
		reply, readErr := readSingleShotReplyLine(ctx, s.runner, cfg, proc, br)
		if readErr != nil {
			return "", nil, readErr
		}
		if !reply.OK {
			if reply.ErrorCode == BridgeErrorRegistrationRequired {
				if reply.AwaitingRetry {
					if s.callbacks == nil {
						// Detach attempt cancel hook STRICTLY BEFORE handing proc
						// to h.awaitingReg so caller cancellation never kills the
						// paused direct-mode bridge.
						detachProc()
						procOwned = false
						ar := &awaitingRegSession{
							directProc: proc,
							directBr:   br,
							usedKeyIDs: append([]string(nil), usedKeys...),
							onRelease:  s.releaseUsedKeys,
							configHash: ParkedTestConfigHash(cfg),
						}
						return "", ar, &SshError{
							Code:    bridgeErrorCode(reply.ErrorCode),
							Message: cmp.Or(reply.Message, "remote direct registration failed"),
						}
					}
					if attemptIdx == 0 && *regKey == "" {
						if err := ensureRegKeyMinted(); err != nil {
							return "", nil, err
						}
						cmdBytes, _ := json.Marshal(BridgeControlCommand{
							Command:         BridgeCmdRetryRegister,
							RegistrationKey: *regKey,
						})
						if _, wErr := proc.Stdin.Write(append(cmdBytes, '\n')); wErr != nil {
							return "", nil, ClassifyStderr(proc.Stderr(), wErr)
						}
						continue
					}
				} else if attemptIdx == 0 && s.callbacks != nil && *regKey == "" {
					// Legacy direct stub exited without AwaitingRetry; fall back.
					if err := ensureRegKeyMinted(); err != nil {
						return "", nil, err
					}
					detachProc()
					_ = proc.GracefulClose(DefaultPersistentCloseTimeout)
					s.releaseUsedKeys(usedKeys)
					procOwned = false
					env.RegistrationKey = *regKey
					wID, fbErr := s.runDirectLegacyLoop(ctx, spec, cfg, remoteBin, env, regKey, mintedRegKey, keyConsumed, ensureRegKeyMinted, revokeUnusedKey)
					return wID, nil, fbErr
				}
			}
			return "", nil, &SshError{
				Code:    bridgeErrorCode(reply.ErrorCode),
				Message: cmp.Or(reply.Message, "remote direct registration failed"),
			}
		}

		reportedWorkerID = reply.WorkerID
		reusedState := reply.ReusedState
		unusedRegKey := reply.UnusedRegistrationKey

		if reusedState && s.callbacks != nil {
			exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.ID, reportedWorkerID)
			if checkErr != nil {
				return "", nil, fmt.Errorf("verify reused remote worker %q: %w", reportedWorkerID, checkErr)
			}
			if !exists {
				if attemptIdx == 0 {
					if err := ensureRegKeyMinted(); err != nil {
						return "", nil, err
					}
					if reply.AwaitingAck {
						cmdBytes, _ := json.Marshal(BridgeControlCommand{
							Command:                BridgeCmdRetryRegister,
							RegistrationKey:        *regKey,
							ResetStaleRegistration: true,
						})
						if _, wErr := proc.Stdin.Write(append(cmdBytes, '\n')); wErr != nil {
							return "", nil, ClassifyStderr(proc.Stderr(), wErr)
						}
						continue
					}
					fallbackReset = true
					break
				}
				return "", nil, &SshError{
					Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
					Message: fmt.Sprintf("reused remote worker %q is invalid on this Hub after reset", reportedWorkerID),
				}
			}
		}

		if reportedWorkerID != "" && s.persistWorkerID != nil {
			if persistErr := s.persistWorkerID(ctx, spec.OwnerUserID, spec.ID, reportedWorkerID); persistErr != nil {
				return "", nil, fmt.Errorf("persist ssh host worker link %q: %w", reportedWorkerID, persistErr)
			}
		}
		if unusedRegKey {
			revokeUnusedKey()
		} else if *mintedRegKey != "" {
			*keyConsumed = true
		}

		if reply.AwaitingAck {
			cmdBytes, _ := json.Marshal(BridgeControlCommand{Command: BridgeCmdProceed})
			if _, wErr := proc.Stdin.Write(append(cmdBytes, '\n')); wErr != nil {
				return "", nil, ClassifyStderr(proc.Stderr(), wErr)
			}
			finalReply, finalErr := readSingleShotReplyLine(ctx, s.runner, cfg, proc, br)
			if finalErr != nil {
				return "", nil, finalErr
			}
			if !finalReply.OK {
				return "", nil, &SshError{
					Code:    bridgeErrorCode(finalReply.ErrorCode),
					Message: cmp.Or(finalReply.Message, "remote direct worker start failed"),
				}
			}
			reportedWorkerID = cmp.Or(finalReply.WorkerID, reportedWorkerID)
		}
		return reportedWorkerID, nil, nil
	}

	if fallbackReset {
		detachProc()
		_ = proc.GracefulClose(DefaultPersistentCloseTimeout)
		s.releaseUsedKeys(usedKeys)
		procOwned = false
		env.RegistrationKey = *regKey
		env.ResetStaleRegistration = true
		wID, fbErr := s.runDirectLegacyLoop(ctx, spec, cfg, remoteBin, env, regKey, mintedRegKey, keyConsumed, ensureRegKeyMinted, revokeUnusedKey)
		return wID, nil, fbErr
	}
	return reportedWorkerID, nil, nil
}

func (s *Supervisor) runDirectLegacyLoop(
	ctx context.Context,
	spec HostSpec,
	cfg *leapmuxv1.SshHostConfig,
	remoteBin string,
	env BootstrapEnvelope,
	regKey *string,
	mintedRegKey *string,
	keyConsumed *bool,
	ensureRegKeyMinted func() error,
	revokeUnusedKey func(),
) (string, error) {
	env.AwaitRegistrationAck = false
	env.AwaitRegistrationRetry = false
	var reportedWorkerID string
	for attemptIdx := range 2 {
		env.RegistrationKey = *regKey
		reply, startErr := s.runDirectBridge(ctx, cfg, remoteBin, env)
		if startErr == nil && !reply.OK {
			startErr = &SshError{
				Code:    bridgeErrorCode(reply.ErrorCode),
				Message: cmp.Or(reply.Message, "remote direct registration failed"),
			}
		}
		if startErr != nil {
			if attemptIdx == 0 && s.callbacks != nil && *regKey == "" &&
				ErrorCodeOf(startErr) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED {
				if err := ensureRegKeyMinted(); err != nil {
					return "", err
				}
				continue
			}
			return "", startErr
		}
		reportedWorkerID = reply.WorkerID
		if reply.ReusedState && s.callbacks != nil {
			exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.ID, reportedWorkerID)
			if checkErr != nil {
				return "", fmt.Errorf("verify reused remote worker %q: %w", reportedWorkerID, checkErr)
			}
			if !exists {
				if attemptIdx == 0 {
					if err := ensureRegKeyMinted(); err != nil {
						return "", err
					}
					env.ResetStaleRegistration = true
					continue
				}
				return "", &SshError{
					Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
					Message: fmt.Sprintf("reused remote worker %q is invalid on this Hub after reset", reportedWorkerID),
				}
			}
		}
		if reportedWorkerID != "" && s.persistWorkerID != nil {
			if persistErr := s.persistWorkerID(ctx, spec.OwnerUserID, spec.ID, reportedWorkerID); persistErr != nil {
				return "", fmt.Errorf("persist ssh host worker link %q: %w", reportedWorkerID, persistErr)
			}
		}
		if reply.UnusedRegistrationKey {
			revokeUnusedKey()
		} else if *mintedRegKey != "" {
			*keyConsumed = true
		}
		return reportedWorkerID, nil
	}
	return reportedWorkerID, nil
}

func readSingleShotReplyLine(
	ctx context.Context,
	runner *Runner,
	cfg *leapmuxv1.SshHostConfig,
	proc *BridgeProcess,
	br *bufio.Reader,
) (BridgeSingleShotReply, error) {
	var seen []string
	for {
		line, err := readSessionLine(br)
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				return BridgeSingleShotReply{}, ctx.Err()
			}
			waitErr := proc.Wait()
			classified := ClassifyStderr(proc.Stderr(), cmp.Or(waitErr, err))
			if classified.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN ||
				classified.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				return BridgeSingleShotReply{}, enrichHostKeyError(ctx, runner, cfg, classified)
			}
			if len(seen) > 0 && waitErr == nil {
				return BridgeSingleShotReply{}, fmt.Errorf("unexpected response from remote _ssh-bridge: %q", strings.Join(seen, "\n"))
			}
			return BridgeSingleShotReply{}, classified
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "{") {
			var reply BridgeSingleShotReply
			if json.Unmarshal([]byte(trimmed), &reply) == nil {
				return reply, nil
			}
		}
		if trimmed != "" {
			seen = append(seen, trimmed)
		}
	}
}

func (s *Supervisor) retryRegisterOnLiveBridge(
	ctx context.Context,
	spec HostSpec,
	gen uint64,
	opts ConnectOptions,
	live *liveBridge,
) (string, *liveBridge, error) {
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING, "Registering remote Worker", -1, nil)

	regKey := strings.TrimSpace(opts.RegistrationKey)
	var (
		mintedRegKey string
		keyConsumed  bool
	)
	if s.callbacks != nil && regKey == "" {
		key, mintErr := s.callbacks.MintRegistrationKey(ctx)
		if mintErr != nil {
			return "", nil, &SshError{
				Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
				Message: fmt.Sprintf("mint registration key: %v", mintErr),
				Cause:   mintErr,
			}
		}
		mintedRegKey = key
		regKey = key
	}
	defer func() {
		if !keyConsumed && mintedRegKey != "" && s.callbacks != nil {
			revCtx, revCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer revCancel()
			_ = s.callbacks.RevokeRegistrationKey(revCtx, mintedRegKey)
		}
	}()

	detach := attachLiveBridgeAttemptCancel(ctx, live)
	defer detach()

	// Drain stale buffered events from the prior generation before bumping Seq.
	drainControlChannel(live.controlCh)
	live.nextSeq++
	seq := live.nextSeq

	if sendErr := sendBridgeControlCmd(live.sess, BridgeControlCommand{
		Command:                BridgeCmdRetryRegister,
		RegistrationKey:        regKey,
		ResetStaleRegistration: opts.ResetStaleRegistration,
		Seq:                    seq,
	}); sendErr != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "", nil, errHandoffTransportDead
	}

	ev, waitErr := awaitBridgeControlEvent(ctx, live, BridgeEventRegistered, seq)
	if waitErr != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		if ev.Event == BridgeEventError {
			return "", nil, waitErr
		}
		return "", nil, errHandoffTransportDead
	}

	reportedWorkerID := ev.WorkerID
	if reportedWorkerID != "" && s.persistWorkerID != nil {
		if persistErr := s.persistWorkerID(ctx, spec.OwnerUserID, spec.ID, reportedWorkerID); persistErr != nil {
			return "", nil, fmt.Errorf("persist ssh host worker link %q: %w", reportedWorkerID, persistErr)
		}
	}
	if !ev.UnusedRegistrationKey && mintedRegKey != "" {
		keyConsumed = true
	}

	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER, "Starting remote Worker", -1, nil)
	if _, startErr := awaitBridgeControlEvent(ctx, live, BridgeEventWorkerStarted, seq); startErr != nil {
		return "", nil, startErr
	}

	if opts.WaitOnline && s.callbacks != nil && reportedWorkerID != "" {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CONNECTING_CHANNEL, "Waiting for Worker channel", -1, nil)
		if err := s.callbacks.WaitWorkerOnline(ctx, reportedWorkerID); err != nil {
			return "", nil, err
		}
	}

	// Detach attempt cancel hook STRICTLY BEFORE returning live for promotion
	// to h.live so defer attemptCancel() never tears down the promoted bridge.
	detach()
	return reportedWorkerID, live, nil
}

func (s *Supervisor) retryRegisterOnAwaiting(
	ctx context.Context,
	spec HostSpec,
	gen uint64,
	opts ConnectOptions,
	awaiting *awaitingRegSession,
) (string, *liveBridge, error) {
	if awaiting.live != nil {
		return s.retryRegisterOnLiveBridge(ctx, spec, gen, opts, awaiting.live)
	}
	if awaiting.directProc == nil {
		return "", nil, errHandoffTransportDead
	}

	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING, "Registering remote Worker", -1, nil)
	detach := attachBridgeProcessAttemptCancel(ctx, awaiting.directProc)
	defer detach()

	cmdBytes, err := json.Marshal(BridgeControlCommand{
		Command:                BridgeCmdRetryRegister,
		RegistrationKey:        strings.TrimSpace(opts.RegistrationKey),
		ResetStaleRegistration: opts.ResetStaleRegistration,
	})
	if err != nil {
		return "", nil, err
	}
	if _, wErr := awaiting.directProc.Stdin.Write(append(cmdBytes, '\n')); wErr != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "", nil, errHandoffTransportDead
	}

	reply, readErr := readSingleShotReplyLine(ctx, s.runner, spec.Config, awaiting.directProc, awaiting.directBr)
	if readErr != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "", nil, errHandoffTransportDead
	}

	detach()
	// Direct mode has no h.live; close the completed SSH process and release
	// any held key bridge-use refcounts immediately.
	awaiting.close(s)

	if !reply.OK {
		return "", nil, &SshError{
			Code:    bridgeErrorCode(reply.ErrorCode),
			Message: cmp.Or(reply.Message, "remote direct registration failed"),
		}
	}
	if reply.WorkerID != "" && s.persistWorkerID != nil {
		if persistErr := s.persistWorkerID(ctx, spec.OwnerUserID, spec.ID, reply.WorkerID); persistErr != nil {
			return "", nil, fmt.Errorf("persist ssh host worker link %q: %w", reply.WorkerID, persistErr)
		}
	}
	if opts.WaitOnline && s.callbacks != nil && reply.WorkerID != "" {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CONNECTING_CHANNEL, "Waiting for Worker channel", -1, nil)
		if err := s.callbacks.WaitWorkerOnline(ctx, reply.WorkerID); err != nil {
			return "", nil, err
		}
	}
	return reply.WorkerID, nil, nil
}

func (s *Supervisor) releaseUsedKeys(ids []string) {
	if s.authBroker != nil && len(ids) > 0 {
		s.authBroker.ReleaseBridgeUse(ids...)
	}
}

func (s *Supervisor) startBridgeOnProcess(
	ctx context.Context,
	cfg *leapmuxv1.SshHostConfig,
	proc *BridgeProcess,
	stdoutReader io.Reader,
	env BootstrapEnvelope,
	usedKeyIDs []string,
) (*liveBridge, error) {
	envBytes, err := json.Marshal(env)
	if err != nil {
		_ = proc.Close()
		_ = proc.Wait()
		s.releaseUsedKeys(usedKeyIDs)
		return nil, fmt.Errorf("marshal bootstrap envelope: %w", err)
	}
	envLine := append(envBytes, '\n')

	// Cancel startup cleanly if ctx ends before the preamble finishes. For
	// ephemeral hosts, close stdin first so a started remote `_ssh-bridge` can
	// tear down cleanly, then escalate to proc.Close() after the ephemeral stop
	// timeout using s.clock so a stalled pre-exec OpenSSH process cannot hang
	// SkipPreamble.
	var (
		abortMu       sync.Mutex
		preambleDone  bool
		escalateTimer *quartz.Timer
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
		abortDeadline = s.clock.Now().Add(timeout)
		escalateTimer = s.clock.AfterFunc(timeout, func() {
			_ = proc.Close()
		}, bridgePreambleAbortTimerTag)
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
		s.releaseUsedKeys(usedKeyIDs)
		return nil, ClassifyStderr(proc.Stderr(), fmt.Errorf("write bootstrap envelope: %w", writeErr))
	}

	metaJSON, restReader, preambleErr := mux.SkipPreamble(stdoutReader, MuxSentinel, 64*1024)
	dl := cancelAbort()
	if preambleErr != nil {
		closeTimeout := s.closeTimeoutFor(env.Ephemeral)
		if !dl.IsZero() {
			closeTimeout = max(s.clock.Until(dl), 0)
		}
		_ = proc.gracefulCloseWithClock(closeTimeout, s.clock)
		s.releaseUsedKeys(usedKeyIDs)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		classified := ClassifyStderr(proc.Stderr(), fmt.Errorf("read ssh bridge preamble: %w", preambleErr))
		if classified.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || classified.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
			return nil, enrichHostKeyError(ctx, s.runner, cfg, classified)
		}
		return nil, classified
	}

	var meta BridgeStartupMeta
	if err := json.Unmarshal(metaJSON, &meta); err != nil {
		_ = proc.gracefulCloseWithClock(s.closeTimeoutFor(env.Ephemeral), s.clock)
		s.releaseUsedKeys(usedKeyIDs)
		return nil, fmt.Errorf("parse ssh bridge startup metadata: %w", err)
	}
	if meta.Protocol != 1 {
		_ = proc.gracefulCloseWithClock(s.closeTimeoutFor(env.Ephemeral), s.clock)
		s.releaseUsedKeys(usedKeyIDs)
		return nil, fmt.Errorf("unsupported ssh bridge protocol version %d", meta.Protocol)
	}

	proxy, err := NewBridgeProxy(BridgeProxyConfig{
		DialPipe: s.dialPipe,
		Endpoint: s.endpoint,
	})
	if err != nil {
		_ = proc.gracefulCloseWithClock(s.closeTimeoutFor(env.Ephemeral), s.clock)
		s.releaseUsedKeys(usedKeyIDs)
		return nil, err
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

	return &liveBridge{
		proc:          proc,
		sess:          sess,
		proxy:         proxy,
		proxyDone:     proxyDone,
		controlCh:     controlCh,
		ephemeral:     env.Ephemeral,
		inBandControl: meta.InBandControl,
		usedKeyIDs:    append([]string(nil), usedKeyIDs...),
		onClose:       s.releaseUsedKeys,
		clock:         s.clock,
	}, nil
}

func handleAwaitedControlEvent(ev BridgeControlEvent, wantEvent BridgeEventType, minSeq uint64) (bool, BridgeControlEvent, error) {
	if ev.Event == BridgeEventWorkerExited && ev.Seq < minSeq {
		return false, BridgeControlEvent{}, nil
	}
	if ev.Event == wantEvent {
		if ev.Seq < minSeq {
			return false, BridgeControlEvent{}, nil
		}
		return true, ev, nil
	}
	switch ev.Event {
	case BridgeEventError:
		if ev.Seq < minSeq {
			return false, BridgeControlEvent{}, nil
		}
		return true, ev, controlEventError(ev)
	case BridgeEventWorkerExited:
		return true, ev, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
			Message: cmp.Or(ev.Message, fmt.Sprintf("remote worker exited: %s", ev.Reason)),
		}
	case BridgeEventRegistered, BridgeEventWorkerStarted:
		return false, BridgeControlEvent{}, nil
	}
	return false, BridgeControlEvent{}, nil
}

func awaitBridgeControlEvent(ctx context.Context, live *liveBridge, wantEvent BridgeEventType, minSeq uint64) (BridgeControlEvent, error) {
	for {
		select {
		case ev := <-live.controlCh:
			if matched, res, err := handleAwaitedControlEvent(ev, wantEvent, minSeq); matched {
				return res, err
			}
		case <-live.sess.Done():
			// Drain any control event delivered before readLoop closed Done on
			// EOF so a select tie against sess.Done never drops a final error.
			for {
				select {
				case ev := <-live.controlCh:
					if matched, res, err := handleAwaitedControlEvent(ev, wantEvent, minSeq); matched {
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
	execCfg, cleanupExec := s.prepareSilentAgentExec(ctx, cfg)
	defer cleanupExec()
	stdout, stderr, err := s.runner.ExecWithConfig(ctx, cfg, s.remoteCmdBuilder(remoteBin), bytes.NewReader(append(envBytes, '\n')), execCfg)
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
