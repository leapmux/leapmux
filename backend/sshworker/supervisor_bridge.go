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
	"runtime"
	"slices"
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
	timeout := DefaultPersistentCloseTimeout
	if a.live != nil {
		timeout = s.closeTimeoutFor(a.live.ephemeral)
	}
	a.closeWithTimeout(s, timeout)
}

func (a *awaitingRegSession) closeWithTimeout(_ *Supervisor, timeout time.Duration) {
	if a == nil {
		return
	}
	a.stopTimer()
	a.closeOnce.Do(func() {
		if a.live != nil {
			a.live.close(timeout)
			return
		}
		if a.directProc != nil {
			_ = a.directProc.GracefulClose(timeout)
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
	return attachDetachableCancel(ctx, func() {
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
}

func attachBridgeProcessAttemptCancel(ctx context.Context, proc *BridgeProcess) (detach func()) {
	if ctx == nil || proc == nil {
		return func() {}
	}
	return attachDetachableCancel(ctx, func() {
		_ = proc.Close()
	})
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

func (s *Supervisor) sendControl(sess *mux.Session, cmd BridgeControlCommand) error {
	if s.sendControlCmd != nil {
		return s.sendControlCmd(sess, cmd)
	}
	return sendBridgeControlCmd(sess, cmd)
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

// remoteBinaryLookupSnippet builds a single-line POSIX sh fragment (with zero
// single quotes, backslashes, or newlines) that sets DATA_DIR and resolves BIN
// to the first executable remote leapmux binary among dirs, PATH,
// ~/.local/bin/leapmux, or any cached version under DATA_DIR/bin.
func remoteBinaryLookupSnippet(dataDirExpr string, dirs ...string) string {
	var candidates []string
	seen := make(map[string]struct{}, len(dirs))
	for _, d := range dirs {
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
	return fmt.Sprintf(
		`DATA_DIR=%s; BIN=""; for d in %s; do if [ -x "$DATA_DIR/bin/$d/leapmux" ]; then BIN="$DATA_DIR/bin/$d/leapmux"; break; fi; done; if [ -z "$BIN" ]; then if command -v leapmux >/dev/null 2>&1; then BIN=$(command -v leapmux); elif [ -x "$HOME/.local/bin/leapmux" ]; then BIN="$HOME/.local/bin/leapmux"; else for b in "$DATA_DIR/bin/"*/leapmux; do case "$b" in "$DATA_DIR/bin/reviewed-"*/leapmux) continue;; esac; if [ -x "$b" ]; then BIN="$b"; fi; done; fi; fi`,
		dataDirExpr, strings.Join(candidates, " "),
	)
}

// installedBridgeCommand executes the selected remote binary without
// provisioning. Reviewed operations first request its capability report.
func (s *Supervisor) installedBridgeCommand(spec HostSpec, reviewed bool) string {
	cacheVer, fallbackVer := s.cacheVersions()
	preferred := ""
	if spec.EphemeralRunID == "" {
		preferred = "reviewed-" + HubKey(spec.OwnerUserID, spec.ID)
	}
	overrideDir := ""
	opts := BootstrapOptions{OverrideBinaryPath: spec.OverrideBinaryPath}
	if path := opts.overridePath(); path != "" && spec.Config.GetBinarySource() != leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
		if sum, err := sha256File(path); err == nil {
			overrideDir = "override-" + sum[:12]
		}
	}
	dataDir := remoteDataDirUploadExpr(effectiveRemoteDataDir(spec.Config))
	lookup := remoteBinaryLookupSnippet(dataDir, preferred, overrideDir, cacheVer, fallbackVer)
	preflight := ""
	if reviewed {
		preflight = `; "$BIN" --worker-preflight </dev/null 2>/dev/null || exit 1; printf "REVIEWED_INSPECTED\n"`
	}
	return "/bin/sh -c '" + lookup + `; if [ -z "$BIN" ]; then echo LMX_NO_BINARY; exit 0; fi` + preflight + `; exec "$BIN" _ssh-bridge'`
}

// StopRemoteWorker connects over SSH and asks `leapmux _ssh-bridge` to
// gracefully stop the detached remote Worker for spec.
func (s *Supervisor) StopRemoteWorker(ctx context.Context, spec HostSpec) error {
	if err := ValidateConfig(spec.Config); err != nil {
		return err
	}
	env := BootstrapEnvelope{
		HubKey:         HubKey(spec.OwnerUserID, spec.ID),
		RemoteDataDir:  spec.Config.GetRemoteDataDir(),
		Ephemeral:      spec.EphemeralRunID != "",
		EphemeralRunID: spec.EphemeralRunID,
		StopWorker:     true,
	}

	envBytes, mErr := json.Marshal(env)
	if mErr != nil {
		return fmt.Errorf("marshal bootstrap envelope: %w", mErr)
	}
	execCfg, cleanupExec := s.prepareSilentAgentExec(ctx, spec.Config)
	defer cleanupExec()
	stopCmd := s.installedBridgeCommand(spec, false)
	stdout, stderr, execErr := s.runner.ExecWithConfig(ctx, spec.Config, stopCmd, bytes.NewReader(append(envBytes, '\n')), execCfg)
	if bytes.Contains(stdout, []byte("LMX_NO_BINARY")) {
		// No remote binary exists, so no remote Worker is installed to stop.
		return nil
	}
	var reply BridgeSingleShotReply
	if parsed, ok := parseSingleShotReply(stdout); ok {
		reply = parsed
	} else if execErr != nil {
		if errors.Is(execErr, context.Canceled) {
			return execErr
		}
		if se, ok := errors.AsType[*SshError](execErr); ok {
			return se
		}
		return ClassifyStderr(string(stderr), execErr)
	} else {
		return fmt.Errorf("unexpected response from remote _ssh-bridge: %q", strings.TrimSpace(string(stdout)))
	}

	if !reply.OK {
		return &SshError{
			Code:    bridgeErrorCode(reply.ErrorCode),
			Message: cmp.Or(reply.Message, "remote worker stop failed"),
		}
	}
	return nil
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

type regKeyTracker struct {
	callbacks RegistrationCallbacks
	key       string
	minted    string
	consumed  bool
	revoked   bool
}

func newRegKeyTracker(callbacks RegistrationCallbacks, initialKey string) *regKeyTracker {
	return &regKeyTracker{
		callbacks: callbacks,
		key:       strings.TrimSpace(initialKey),
	}
}

func (t *regKeyTracker) ensureMinted(ctx context.Context) error {
	if t.callbacks == nil || t.key != "" {
		return nil
	}
	key, err := t.callbacks.MintRegistrationKey(ctx)
	if err != nil {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
			Message: fmt.Sprintf("mint registration key: %v", err),
			Cause:   err,
		}
	}
	t.minted = key
	t.key = key
	return nil
}

func (t *regKeyTracker) markOutcome(ctx context.Context, unused bool) {
	if unused {
		t.revokeIfUnused(ctx)
		return
	}
	if t.minted != "" {
		t.consumed = true
	}
}

func (t *regKeyTracker) revokeIfUnused(ctx context.Context) {
	if t.consumed || t.revoked || t.minted == "" || t.callbacks == nil {
		return
	}
	t.revoked = true
	revCtx, revCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer revCancel()
	_ = t.callbacks.RevokeRegistrationKey(revCtx, t.minted)
}

// verifyReusedRegistration checks whether a reused remote workerID still exists
// on the Hub. On attemptIdx == 0, a missing worker mints a registration key if
// needed and returns needsReset=true so the caller can retry with
// ResetStaleRegistration.
func (s *Supervisor) verifyReusedRegistration(
	ctx context.Context,
	spec HostSpec,
	workerID string,
	reusedState bool,
	attemptIdx int,
	keys *regKeyTracker,
) (needsReset bool, err error) {
	if !reusedState || s.callbacks == nil {
		return false, nil
	}
	exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.ID, workerID)
	if checkErr != nil {
		return false, fmt.Errorf("verify reused remote worker %q: %w", workerID, checkErr)
	}
	if exists {
		return false, nil
	}
	if attemptIdx == 0 {
		if err := keys.ensureMinted(ctx); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, &SshError{
		Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
		Message: fmt.Sprintf("reused remote worker %q is invalid on this Hub after reset", workerID),
	}
}

func (s *Supervisor) finalizeRegistration(
	ctx context.Context,
	spec HostSpec,
	workerID string,
	unusedRegKey bool,
	keys *regKeyTracker,
) error {
	if workerID != "" && s.persistWorkerID != nil {
		if err := s.persistWorkerID(ctx, spec.OwnerUserID, spec.ID, workerID); err != nil {
			return fmt.Errorf("persist ssh host worker link %q: %w", workerID, err)
		}
	}
	if keys != nil {
		keys.markOutcome(ctx, unusedRegKey)
	}
	return nil
}

func (s *Supervisor) waitWorkerOnline(
	ctx context.Context,
	spec HostSpec,
	gen uint64,
	opts ConnectOptions,
	workerID string,
) error {
	if !opts.WaitOnline || s.callbacks == nil || workerID == "" {
		return nil
	}
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CONNECTING_CHANNEL, "Waiting for Worker channel", -1, nil)
	return s.callbacks.WaitWorkerOnline(ctx, workerID)
}

func (s *Supervisor) runConnectAttempt(
	ctx context.Context,
	spec HostSpec,
	gen uint64,
	opts ConnectOptions,
	claimedGrant *ClaimedGrant,
) (string, *liveBridge, *awaitingRegSession, error) {
	cfg := spec.Config

	// 1. Explicit TOFU host-key pinning BEFORE resolving known_hosts or calling
	// PrepareAttempt so known_hosts already contains the newly trusted
	// fingerprint when scanning hops.
	if opts.TrustHostKey {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING, "Verifying SSH host key", -1, nil)
		if _, _, err := trustHostKeyWithResult(ctx, s.runner, cfg, opts.ExpectedHostKeyFingerprint); err != nil {
			return "", nil, nil, err
		}
	}

	attemptCtx := ctx
	var (
		authHandle        *AttemptHandle
		execCfg           *AttemptExecConfig
		cleanupAuthHandle func()
	)
	defer func() {
		if cleanupAuthHandle != nil {
			cleanupAuthHandle()
		}
	}()
	prepareAuth := func() error {
		if s.authBroker == nil || authHandle != nil {
			return nil
		}
		handle, prepErr := s.authBroker.PrepareAttempt(ctx, PrepareAttemptRequest{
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
			return prepErr
		}
		authHandle = handle
		if authHandle != nil {
			if authHandle.Close != nil {
				cleanupAuthHandle = authHandle.Close
			}
			if authHandle.AttemptCtx != nil {
				attemptCtx = authHandle.AttemptCtx
			}
			execCfg = authHandle.ExecConfig
		}
		return nil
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
	// (adopting a parked Test session when ADOPT_TEST matches and stays alive,
	// avoiding PrepareAttempt's askpass/agent-proxy setup on cache hit).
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

	if claimedGrant != nil &&
		claimedGrant.Action == SignInActionAdoptTest &&
		claimedGrant.LinkedTestGrantID != "" &&
		s.parkedTests != nil {
		verifiedFPs := ""
		if s.authBroker != nil {
			verifiedFPs = s.authBroker.ResolveVerifiedHopFingerprints(ctx, s.runner, cfg)
		}
		adoptKey := ParkedTestKey{
			OwnerUserID:             spec.OwnerUserID,
			HubScope:                cmp.Or(spec.HubScope, s.hubScope),
			ConfigHash:              ParkedTestConfigHash(cfg),
			VerifiedHopFingerprints: verifiedFPs,
			LinkedTestGrantID:       claimedGrant.LinkedTestGrantID,
		}
		if adopted, ok := s.parkedTests.Adopt(adoptKey); ok && adopted != nil && adopted.Session != nil {
			detachAdopted := adopted.Session.AttachContext(ctx)
			if pingErr := adopted.Session.Ping(ctx); pingErr == nil {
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
		if prepErr := prepareAuth(); prepErr != nil {
			return "", nil, nil, prepErr
		}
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
	}

	// Continue the rest of the attempt on attemptCtx so cancelling a touch
	// prompt or caller context aborts provisioning and registration cleanly.
	ctx = attemptCtx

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
		ForceRefresh:       opts.RefreshBinary,
	}
	var promoted, identity string
	if spec.EphemeralRunID == "" {
		promoted, identity, err = session.ReviewedBinary(HubKey(spec.OwnerUserID, spec.ID))
		if err != nil {
			return "", nil, nil, err
		}
	}
	usePromotion := promoted != "" && !opts.RefreshBinary
	refreshBuild := bootOpts.refreshBuild(cfg.GetBinarySource(), probe)
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CHECKING_BINARY, "Checking remote LeapMux binary", -1, func(st *leapmuxv1.SshHostStatus) {
		st.RefreshBuild = refreshBuild
		st.RemoteOs = probe.OS
		st.RemoteArch = probe.Arch
		st.RemoteHostname = probe.Hostname
		if usePromotion {
			st.RemoteWorkerVersion = ""
		} else if probe.ExistingBinaryVersion != "" {
			st.RemoteWorkerVersion = probe.ExistingBinaryVersion
		} else if probe.CachedBinaryPath != "" {
			st.RemoteWorkerVersion = cmp.Or(s.version, version.Value)
		}
	})

	onProgress := func(stage leapmuxv1.SshHostStage, detail string, percent int32) {
		s.updateHostStage(spec, gen, stage, detail, percent, nil)
	}
	var remoteBin string
	var observedPromotion *leapmuxv1.BuildInfo
	if usePromotion {
		remoteBin = promoted
		observedPromotion, err = session.InspectReviewedBinary(promoted)
	} else {
		remoteBin, err = ensureRemoteBinaryOnSession(ctx, session, cfg, probe, bootOpts, onProgress)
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
	// recorded on the host. Also refresh RemoteWorkerVersion when
	// ensureRemoteBinaryOnSession replaced a stale PATH binary.
	var updateRemoteVer func(st *leapmuxv1.SshHostStatus)
	if remoteBin != probe.ExistingBinaryPath {
		resolvedVer := ""
		if observedPromotion != nil {
			resolvedVer = observedPromotion.Version
		} else if promoted == "" && bootOpts.overridePath() == "" {
			resolvedVer = cmp.Or(s.version, version.Value)
		}
		updateRemoteVer = func(st *leapmuxv1.SshHostStatus) {
			st.RemoteWorkerVersion = resolvedVer
		}
	}
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING, "Registering remote Worker", -1, updateRemoteVer)
	resetStale := opts.ResetStaleRegistration
	if !resetStale && spec.WorkerID != "" && s.callbacks != nil {
		exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.ID, spec.WorkerID)
		if checkErr != nil {
			return "", nil, nil, fmt.Errorf("check existing worker %q: %w", spec.WorkerID, checkErr)
		}
		if !exists {
			if opts.Automatic {
				return "", nil, nil, ErrWorkerPaused
			}
			resetStale = true
		}
	}

	// Supply client-provided registration key directly when Callbacks is nil,
	// or mint a fresh single-use registration key via Callbacks only when
	// registration is likely needed (cold host, stale reset, or ephemeral) —
	// warm reconnects and auto-reconnect retries skip speculative mint/revoke
	// RPCs and mint on demand if remote reports REGISTRATION_REQUIRED.
	keys := newRegKeyTracker(s.callbacks, opts.RegistrationKey)
	if s.callbacks != nil && keys.key == "" && (spec.WorkerID == "" || resetStale || spec.EphemeralRunID != "") {
		if err := keys.ensureMinted(ctx); err != nil {
			return "", nil, nil, err
		}
	}
	defer func() {
		keys.revokeIfUnused(ctx)
	}()

	env := BootstrapEnvelope{
		HubKey:                 HubKey(spec.OwnerUserID, spec.ID),
		WorkerName:             workerDisplayName(cfg),
		RegistrationKey:        keys.key,
		EncryptionMode:         s.encryptionMode,
		TransportMode:          transportMode,
		DirectHubURL:           spec.DirectHubURL,
		RemoteDataDir:          cfg.GetRemoteDataDir(),
		Ephemeral:              spec.EphemeralRunID != "",
		EphemeralRunID:         spec.EphemeralRunID,
		RestartWorker:          opts.RestartWorker,
		ResetStaleRegistration: resetStale,
		ExpectedResetWorkerID:  opts.ExpectedResetTarget.GetWorkerId(),
		AwaitRegistrationAck:   s.callbacks != nil,
		AwaitRegistrationRetry: true,
	}

	if spec.EphemeralRunID == "" {
		switch {
		case opts.Automatic:
			env.TransportMode = "automatic_" + transportMode
			env.AutomaticWorkerID = spec.WorkerID
		case opts.RestartWorker:
			env.PromotionIdentity = identity
			env.TransportMode = "restart_" + transportMode
			if opts.RefreshBinary {
				env.TransportMode = "refresh_" + transportMode
			}
		}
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
		if prepErr := prepareAuth(); prepErr != nil {
			return nil, nil, nil, prepErr
		}
		ctx = attemptCtx
		proc, startErr := s.runner.StartBridgeWithConfig(context.Background(), cfg, remoteBridgeCommand(remoteBin), execCfg)
		if startErr != nil {
			return nil, nil, nil, startErr
		}
		var usedKeys []string
		if authHandle != nil && authHandle.UsedKeyIDs != nil {
			if ids := authHandle.UsedKeyIDs(); len(ids) > 0 {
				if s.authBroker != nil {
					s.authBroker.AcquireBridgeUse(ids...)
				}
				usedKeys = ids
			}
		}
		return proc, proc.Stdout, usedKeys, nil
	}

	// 6. Launch `_ssh-bridge` on the authenticated session and run the in-band
	// registration ack/retry handshake.
	var (
		reportedWorkerID string
		live             *liveBridge
	)
	if transportMode == BridgeTransportBridge {
		for attemptIdx := range 2 {
			env.RegistrationKey = keys.key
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
					if s.callbacks == nil {
						ar := &awaitingRegSession{
							live:       live,
							usedKeyIDs: append([]string(nil), live.usedKeyIDs...),
							configHash: ParkedTestConfigHash(cfg),
						}
						return "", nil, ar, controlEventError(ev)
					}
					if attemptIdx == 0 && keys.key == "" {
						if err := keys.ensureMinted(ctx); err != nil {
							live.close(s.closeTimeoutFor(live.ephemeral))
							return "", nil, nil, err
						}
						live.nextSeq++
						if sendErr := s.sendControl(live.sess, BridgeControlCommand{
							Command:         BridgeCmdRetryRegister,
							RegistrationKey: keys.key,
							Seq:             live.nextSeq,
						}); sendErr != nil {
							live.close(s.closeTimeoutFor(live.ephemeral))
							live = nil
							continue
						}
						continue
					}
				}
				live.close(s.closeTimeoutFor(live.ephemeral))
				return "", nil, nil, waitErr
			}

			reportedWorkerID = ev.WorkerID
			needsReset, verifyErr := s.verifyReusedRegistration(ctx, spec, reportedWorkerID, ev.ReusedState, attemptIdx, keys)
			if verifyErr != nil {
				live.close(s.closeTimeoutFor(live.ephemeral))
				return "", nil, nil, verifyErr
			}
			if needsReset {
				live.nextSeq++
				if sendErr := s.sendControl(live.sess, BridgeControlCommand{
					Command:                BridgeCmdRetryRegister,
					RegistrationKey:        keys.key,
					ResetStaleRegistration: true,
					Seq:                    live.nextSeq,
				}); sendErr == nil {
					continue
				}
				live.close(s.closeTimeoutFor(live.ephemeral))
				live = nil
				env.ResetStaleRegistration = true
				continue
			}

			if err := s.finalizeRegistration(ctx, spec, reportedWorkerID, ev.UnusedRegistrationKey, keys); err != nil {
				live.close(s.closeTimeoutFor(live.ephemeral))
				return "", nil, nil, err
			}
			if env.AwaitRegistrationAck {
				if sendErr := s.sendControl(live.sess, BridgeControlCommand{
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
		proc, brReader, usedKeys, procErr := takeExecProcess()
		if procErr != nil {
			return "", nil, nil, procErr
		}
		br, ok := brReader.(*bufio.Reader)
		if !ok {
			br = bufio.NewReaderSize(brReader, 64*1024)
		}
		var (
			directAwaiting *awaitingRegSession
			directErr      error
		)
		reportedWorkerID, directAwaiting, directErr = s.runDirectOnProcess(
			ctx, spec, gen, cfg, proc, br, env, usedKeys, keys,
		)
		if directErr != nil {
			return "", nil, directAwaiting, directErr
		}
	}

	// 7. In bridge mode, wait for `worker_started` control event.
	if live != nil {
		if opts.RestartWorker {
			s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_RESTARTING_WORKER, "Restarting remote Worker", -1, nil)
		} else {
			s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER, "Starting remote Worker", -1, nil)
		}
		if _, err := awaitBridgeControlEvent(ctx, live, BridgeEventWorkerStarted, live.nextSeq); err != nil {
			live.close(s.closeTimeoutFor(live.ephemeral))
			return "", nil, nil, err
		}
	}

	// 8. Optionally wait for the remote Worker's WebSocket channel to appear
	// online on the Hub.
	if err := s.waitWorkerOnline(ctx, spec, gen, opts, reportedWorkerID); err != nil {
		if live != nil {
			live.close(s.closeTimeoutFor(live.ephemeral))
		}
		return "", nil, nil, err
	}

	return reportedWorkerID, live, nil, nil
}

func (s *Supervisor) runDirectOnProcess(
	ctx context.Context,
	spec HostSpec,
	gen uint64,
	cfg *leapmuxv1.SshHostConfig,
	proc *BridgeProcess,
	br *bufio.Reader,
	env BootstrapEnvelope,
	usedKeys []string,
	keys *regKeyTracker,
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

	var reportedWorkerID string
	awaitingAck := env.AwaitRegistrationAck
	for attemptIdx := range 2 {
		reply, readErr := readSingleShotReplyLine(ctx, s.runner, cfg, proc, br)
		if readErr != nil {
			return "", nil, readErr
		}
		if !reply.OK {
			if reply.ErrorCode == BridgeErrorWorkerPaused {
				return "", nil, ErrWorkerPaused
			}
			if reply.ErrorCode == BridgeErrorRegistrationRequired {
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
				if attemptIdx == 0 && keys.key == "" {
					if err := keys.ensureMinted(ctx); err != nil {
						return "", nil, err
					}
					cmdBytes, _ := json.Marshal(BridgeControlCommand{
						Command:         BridgeCmdRetryRegister,
						RegistrationKey: keys.key,
					})
					if _, wErr := proc.Stdin.Write(append(cmdBytes, '\n')); wErr != nil {
						return "", nil, ClassifyStderr(proc.Stderr(), wErr)
					}
					continue
				}
			}
			return "", nil, &SshError{
				Code:    bridgeErrorCode(reply.ErrorCode),
				Message: cmp.Or(reply.Message, "remote direct registration failed"),
			}
		}

		reportedWorkerID = reply.WorkerID
		needsReset, verifyErr := s.verifyReusedRegistration(ctx, spec, reportedWorkerID, reply.ReusedState, attemptIdx, keys)
		if verifyErr != nil {
			return "", nil, verifyErr
		}
		if needsReset {
			cmdBytes, _ := json.Marshal(BridgeControlCommand{
				Command:                BridgeCmdRetryRegister,
				RegistrationKey:        keys.key,
				ResetStaleRegistration: true,
			})
			if _, wErr := proc.Stdin.Write(append(cmdBytes, '\n')); wErr != nil {
				return "", nil, ClassifyStderr(proc.Stderr(), wErr)
			}
			// Direct mode clears AwaitRegistrationAck on stale-reset retry so
			// the next reply completes startup without a proceed round-trip.
			awaitingAck = false
			continue
		}

		if err := s.finalizeRegistration(ctx, spec, reportedWorkerID, reply.UnusedRegistrationKey, keys); err != nil {
			return "", nil, err
		}

		if awaitingAck {
			if env.RestartWorker {
				s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_RESTARTING_WORKER, "Restarting remote Worker", -1, nil)
			} else {
				s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER, "Starting remote Worker", -1, nil)
			}
			cmdBytes, _ := json.Marshal(BridgeControlCommand{Command: BridgeCmdProceed})
			if _, wErr := proc.Stdin.Write(append(cmdBytes, '\n')); wErr != nil {
				return "", nil, ClassifyStderr(proc.Stderr(), wErr)
			}
			finalReply, finalErr := readSingleShotReplyLine(ctx, s.runner, cfg, proc, br)
			if finalErr != nil {
				return "", nil, finalErr
			}
			if !finalReply.OK {
				if finalReply.ErrorCode == BridgeErrorWorkerPaused {
					return "", nil, ErrWorkerPaused
				}
				return "", nil, &SshError{
					Code:    bridgeErrorCode(finalReply.ErrorCode),
					Message: cmp.Or(finalReply.Message, "remote direct worker start failed"),
				}
			}
			reportedWorkerID = cmp.Or(finalReply.WorkerID, reportedWorkerID)
		}
		return reportedWorkerID, nil, nil
	}

	return reportedWorkerID, nil, nil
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
				return BridgeSingleShotReply{}, classifyContextError(proc.Stderr(), ctx.Err())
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

	keys := newRegKeyTracker(s.callbacks, opts.RegistrationKey)
	if err := keys.ensureMinted(ctx); err != nil {
		return "", nil, err
	}
	defer keys.revokeIfUnused(ctx)

	detach := attachLiveBridgeAttemptCancel(ctx, live)
	defer detach()

	// Drain stale buffered events from the prior generation before bumping Seq.
	drainControlChannel(live.controlCh)
	live.nextSeq++
	seq := live.nextSeq

	if sendErr := s.sendControl(live.sess, BridgeControlCommand{
		Command:                BridgeCmdRetryRegister,
		RegistrationKey:        keys.key,
		ResetStaleRegistration: opts.ResetStaleRegistration,
		Seq:                    seq,
	}); sendErr != nil {
		if ctx.Err() != nil {
			return "", nil, classifyContextError(live.proc.Stderr(), ctx.Err())
		}
		return "", nil, errHandoffTransportDead
	}

	ev, waitErr := awaitBridgeControlEvent(ctx, live, BridgeEventRegistered, seq)
	if waitErr != nil {
		if ctx.Err() != nil {
			return "", nil, classifyContextError(live.proc.Stderr(), ctx.Err())
		}
		if ev.Event == BridgeEventError {
			return "", nil, waitErr
		}
		return "", nil, errHandoffTransportDead
	}

	reportedWorkerID := ev.WorkerID
	if err := s.finalizeRegistration(ctx, spec, reportedWorkerID, ev.UnusedRegistrationKey, keys); err != nil {
		return "", nil, err
	}

	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER, "Starting remote Worker", -1, nil)
	if _, startErr := awaitBridgeControlEvent(ctx, live, BridgeEventWorkerStarted, seq); startErr != nil {
		return "", nil, startErr
	}

	if err := s.waitWorkerOnline(ctx, spec, gen, opts, reportedWorkerID); err != nil {
		return "", nil, err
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
			return "", nil, classifyContextError(awaiting.directProc.Stderr(), ctx.Err())
		}
		return "", nil, errHandoffTransportDead
	}

	reply, readErr := readSingleShotReplyLine(ctx, s.runner, spec.Config, awaiting.directProc, awaiting.directBr)
	if readErr != nil {
		if ctx.Err() != nil {
			return "", nil, classifyContextError(awaiting.directProc.Stderr(), ctx.Err())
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
	if err := s.finalizeRegistration(ctx, spec, reply.WorkerID, false, nil); err != nil {
		return "", nil, err
	}
	if err := s.waitWorkerOnline(ctx, spec, gen, opts, reply.WorkerID); err != nil {
		return "", nil, err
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
	envLine, err := json.Marshal(env)
	if err != nil {
		_ = proc.Close()
		_ = proc.Wait()
		s.releaseUsedKeys(usedKeyIDs)
		return nil, fmt.Errorf("marshal bootstrap envelope: %w", err)
	}
	envLine = append(envLine, '\n')

	// Cancel startup cleanly if ctx ends before the preamble finishes. For
	// ephemeral hosts, close stdin first so a started remote `_ssh-bridge` can
	// tear down cleanly, then escalate to proc.Close() after the ephemeral stop
	// timeout using s.clock so a stalled pre-exec OpenSSH process cannot hang
	// SkipPreamble.
	var (
		escalateMu      sync.Mutex
		escalateStopped bool
		escalateStarted bool
		escalateTimer   *quartz.Timer
		escalateDone    chan struct{}
		abortDeadline   time.Time
	)
	detachAbort := attachDetachableCancel(ctx, func() {
		if !env.Ephemeral {
			_ = proc.Close()
			return
		}
		_ = proc.Stdin.Close()
		timeout := s.closeTimeoutFor(true)
		abortDeadline = s.clock.Now().Add(timeout)
		doneCh := make(chan struct{})
		escalateDone = doneCh
		escalateTimer = s.clock.AfterFunc(timeout, func() {
			escalateMu.Lock()
			if escalateStopped {
				escalateMu.Unlock()
				return
			}
			escalateStarted = true
			escalateMu.Unlock()
			defer close(doneCh)
			_ = proc.Close()
		}, bridgePreambleAbortTimerTag)
	})
	cancelAbort := func() time.Time {
		detachAbort()
		if escalateTimer != nil && !escalateTimer.Stop() {
			escalateMu.Lock()
			escalateStopped = true
			waitForEscalate := escalateStarted
			escalateMu.Unlock()
			if waitForEscalate {
				<-escalateDone
			}
		}
		return abortDeadline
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
			return nil, classifyContextError(proc.Stderr(), ctx.Err())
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
		proc:       proc,
		sess:       sess,
		proxy:      proxy,
		proxyDone:  proxyDone,
		controlCh:  controlCh,
		ephemeral:  env.Ephemeral,
		usedKeyIDs: append([]string(nil), usedKeyIDs...),
		onClose:    s.releaseUsedKeys,
		clock:      s.clock,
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
			return BridgeControlEvent{}, classifyContextError(live.proc.Stderr(), ctx.Err())
		}
	}
}

func parseSingleShotReply(stdout []byte) (BridgeSingleShotReply, bool) {
	lines := strings.Split(strings.TrimSpace(string(stdout)), "\n")
	for _, line := range slices.Backward(lines) {
		line := strings.TrimSpace(line)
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
	case BridgeErrorWorkerPaused, BridgeErrorWorkerStartFailed,
		BridgeErrorStopFailed,
		BridgeErrorInvalidRequest:
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
	}
	return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
}

func controlEventError(ev BridgeControlEvent) *SshError {
	if ev.ErrorCode == BridgeErrorWorkerPaused {
		return &SshError{Message: ErrWorkerPaused.Error(), Cause: ErrWorkerPaused}
	}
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
