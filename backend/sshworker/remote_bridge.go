package sshworker

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
	"github.com/leapmux/leapmux/internal/util/filelock"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/leapmux/leapmux/util/version"
)

// MuxSentinel prefixes the single JSON startup metadata line emitted by
// `leapmux _ssh-bridge` before entering binary mux framing on stdout.
const MuxSentinel = "__LEAPMUX_SSH_MUX_V1__ "

// ErrRegistrationRequired reports that remote state.json is absent (and no
// recoverable pending-registration.json exists) while no registration_key was
// supplied in the bootstrap envelope.
var ErrRegistrationRequired = errors.New("registration_key is required when state.json is absent")

// bridgeTempSuffixBytes is the fixed length of `.<8hex>` appended to the final
// bridge Unix socket path during atomic bind-and-rename replacement.
const bridgeTempSuffixBytes = 9

// BootstrapEnvelope is the single JSON line delivered on `_ssh-bridge` stdin
// carrying private registration secrets and lifecycle directives.
type BootstrapEnvelope struct {
	HubKey                 string `json:"hub_key"`
	WorkerName             string `json:"worker_name"`
	RegistrationKey        string `json:"registration_key,omitempty"`
	EncryptionMode         string `json:"encryption_mode,omitempty"`
	TransportMode          string `json:"transport_mode,omitempty"` // "bridge" | "direct"
	DirectHubURL           string `json:"direct_hub_url,omitempty"`
	RemoteDataDir          string `json:"remote_data_dir,omitempty"`
	Ephemeral              bool   `json:"ephemeral,omitempty"`
	EphemeralRunID         string `json:"ephemeral_run_id,omitempty"`
	StopWorker             bool   `json:"stop_worker,omitempty"`
	ResetStaleRegistration bool   `json:"reset_stale_registration,omitempty"`
}

// BridgeStartupMeta is the JSON object appended after MuxSentinel before
// binary mux framing begins.
type BridgeStartupMeta struct {
	Protocol     int    `json:"protocol"`
	Version      string `json:"version"`
	HubKey       string `json:"hub_key"`
	BridgeSocket string `json:"bridge_socket"`
}

// BridgeControlEvent is a JSON payload carried on mux FrameControl (StreamID 0)
// from `_ssh-bridge` to the local Supervisor.
type BridgeControlEvent struct {
	Event                 string `json:"event"` // "registered" | "worker_started" | "worker_exited" | "error"
	WorkerID              string `json:"worker_id,omitempty"`
	ReusedState           bool   `json:"reused_state,omitempty"`
	UnusedRegistrationKey bool   `json:"unused_registration_key,omitempty"`
	Reason                string `json:"reason,omitempty"`
	ErrorCode             string `json:"error_code,omitempty"`
	Message               string `json:"message,omitempty"`
}

// BridgeSingleShotReply is the single JSON stdout line emitted by `_ssh-bridge`
// in `stop_worker=true` and `transport_mode="direct"` modes.
type BridgeSingleShotReply struct {
	OK                    bool   `json:"ok"`
	WorkerID              string `json:"worker_id,omitempty"`
	ReusedState           bool   `json:"reused_state,omitempty"`
	UnusedRegistrationKey bool   `json:"unused_registration_key,omitempty"`
	Stopped               bool   `json:"stopped,omitempty"`
	ErrorCode             string `json:"error_code,omitempty"`
	Message               string `json:"message,omitempty"`
}

// RemoteBridgeOptions configures RunRemoteBridge (primarily for injecting
// process spawning or timeouts in tests).
type RemoteBridgeOptions struct {
	// Executable overrides os.Executable() when spawning `daemon worker run`.
	Executable string

	// WorkerCommand overrides the argv used to spawn the detached Worker
	// (defaults to [<exe>, "daemon", "worker", "run", ...]). Used in tests.
	WorkerCommand func(dataDir, workerName, encryptionMode, configPath string) *exec.Cmd

	// StartupObserveTimeout caps the detached post-spawn lifecycle.Observe
	// readiness wait (default 15s).
	StartupObserveTimeout time.Duration

	// StopTimeout caps lifecycle.Stop drain waits (default 35s, >= 30s).
	StopTimeout time.Duration

	// RegisterFunc overrides workerhub.Register for tests.
	RegisterFunc func(ctx context.Context, endpoint *hubtransport.Endpoint, opts workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error)

	// KeepaliveInterval / KeepaliveTimeout configure the mux session keepalive
	// (zero uses mux defaults; negative disables in unit tests).
	KeepaliveInterval time.Duration
	KeepaliveTimeout  time.Duration

	// LivenessPollInterval overrides the polling cadence used when watching an
	// already-running remote Worker's runtime.lock (defaults to 1s).
	LivenessPollInterval time.Duration
}

// BridgeSocketPath computes and validates the short 0700 runtime directory and
// Unix domain socket path for hubKey, reserving bridgeTempSuffixBytes (+9) for
// `.<8hex>` atomic bind-and-swap before choosing $XDG_RUNTIME_DIR over
// /tmp/lmx-ssh-<uid>/.
func BridgeSocketPath(hubKey string) (socketDir, socketPath string, err error) {
	if !isValidHexKey(hubKey, 16) {
		return "", "", fmt.Errorf("invalid hub_key %q (expected 16 lowercase hex chars)", hubKey)
	}
	maxLen := locallisten.MaxUnixSocketPathBytes()
	uid := strconv.Itoa(os.Getuid())
	subDir := "lmx-ssh-" + uid
	fileName := "b-" + hubKey + ".sock"

	var candidates []string
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, subDir))
	}
	candidates = append(candidates, filepath.Join("/tmp", subDir))

	for _, dir := range candidates {
		p := filepath.Join(dir, fileName)
		if len(p)+bridgeTempSuffixBytes > maxLen {
			continue
		}
		if mkErr := atomicfile.MkdirAllPrivate(dir); mkErr != nil {
			continue
		}
		if vErr := useronly.VerifyDirectory(dir); vErr != nil {
			continue
		}
		return dir, p, nil
	}
	return "", "", fmt.Errorf("no private Unix socket directory fits within %d bytes (reserving %d-byte bind suffix)", maxLen, bridgeTempSuffixBytes)
}

func isValidHexKey(s string, exactLen int) bool {
	if len(s) != exactLen {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// RemoteDataDirPath resolves the isolated persistent (`hubs/<hub_key>`) or
// ephemeral (`ephemeral/<run_id>`) Worker data directory for env.
func RemoteDataDirPath(env BootstrapEnvelope) (string, error) {
	base := strings.TrimSpace(env.RemoteDataDir)
	if base == "" {
		base = DefaultRemoteDataDir
	}
	if err := validateRemoteDataDir(base); err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot resolve remote HOME directory")
	}
	base = pathutil.ExpandHome(base, home)
	if !filepath.IsAbs(base) {
		base = filepath.Join(home, base)
	}
	base = filepath.Clean(base)

	if env.Ephemeral {
		runID := strings.TrimSpace(env.EphemeralRunID)
		if runID == "" || strings.ContainsAny(runID, `/\`) || runID == "." || runID == ".." || containsWhitespaceOrControl(runID) {
			return "", fmt.Errorf("invalid ephemeral_run_id %q", env.EphemeralRunID)
		}
		return filepath.Join(base, "ephemeral", runID), nil
	}
	if !isValidHexKey(env.HubKey, 16) {
		return "", fmt.Errorf("invalid hub_key %q", env.HubKey)
	}
	return filepath.Join(base, "hubs", env.HubKey), nil
}

// RunRemoteBridge executes the remote side of LeapMux's SSH Worker bridge:
// reads one BootstrapEnvelope JSON line from stdin, manages registration and
// detached Worker lifecycle via backend/lifecycle, and (in bridge mode) serves
// the Unix bridge socket over a bidirectional keepalive mux session.
func RunRemoteBridge(ctx context.Context, stdin io.Reader, stdout io.Writer, opts RemoteBridgeOptions) error {
	if opts.StartupObserveTimeout <= 0 {
		opts.StartupObserveTimeout = 15 * time.Second
	}
	if opts.StopTimeout < 30*time.Second {
		opts.StopTimeout = 35 * time.Second
	}
	registerFn := opts.RegisterFunc
	if registerFn == nil {
		registerFn = workerhub.Register
	}

	var stdinCloser io.Closer
	stdinNonPollableFile := false
	if f, ok := stdin.(*os.File); ok {
		stdinCloser = fileReadCloser{f: f}
		if errors.Is(f.SetReadDeadline(time.Time{}), os.ErrNoDeadline) {
			stdinNonPollableFile = true
		}
	} else if c, ok := stdin.(io.Closer); ok {
		stdinCloser = c
	}

	br := bufio.NewReaderSize(stdin, 64*1024)
	line, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read bootstrap envelope: %w", err)
	}
	line = []byte(strings.TrimSpace(string(line)))
	if len(line) == 0 {
		return errors.New("empty bootstrap envelope on stdin")
	}
	var env BootstrapEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return fmt.Errorf("parse bootstrap envelope: %w", err)
	}
	if env.TransportMode == "" {
		env.TransportMode = "bridge"
	}
	if env.EncryptionMode == "" {
		env.EncryptionMode = "post-quantum"
	}

	dataDir, err := RemoteDataDirPath(env)
	if err != nil {
		return writeSingleShotIfNeeded(env, stdout, err)
	}
	if err := atomicfile.MkdirAllPrivate(dataDir); err != nil {
		return writeSingleShotIfNeeded(env, stdout, fmt.Errorf("create remote data dir %s: %w", dataDir, err))
	}
	canonicalDir, err := lifecycle.CanonicalDir(dataDir)
	if err != nil {
		return writeSingleShotIfNeeded(env, stdout, err)
	}
	paths, err := lifecycle.PathsFor(canonicalDir)
	if err != nil {
		return writeSingleShotIfNeeded(env, stdout, err)
	}

	// Single-shot stop mode: stop Worker gracefully via lifecycle.Stop and exit.
	if env.StopWorker {
		stopCtx, stopCancel := context.WithTimeout(ctx, opts.StopTimeout)
		defer stopCancel()
		stopped, stopErr := lifecycle.Stop(stopCtx, lifecycle.RoleWorker, canonicalDir)
		if stopErr != nil {
			_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
				OK:        false,
				ErrorCode: "stop_failed",
				Message:   stopErr.Error(),
			})
			return stopErr
		}
		return writeSingleShotJSON(stdout, BridgeSingleShotReply{
			OK:      true,
			Stopped: stopped,
		})
	}

	switch env.TransportMode {
	case "bridge":
		return runBridgeMode(ctx, br, stdinCloser, stdinNonPollableFile, stdout, env, canonicalDir, paths, opts, registerFn)
	case "direct":
		return runDirectMode(ctx, stdout, env, canonicalDir, paths, opts, registerFn)
	default:
		return fmt.Errorf("unsupported transport_mode %q", env.TransportMode)
	}
}

// fileReadCloser cancels any pollable pending Read before closing f.
type fileReadCloser struct {
	f *os.File
}

func (c fileReadCloser) Close() error {
	_ = c.f.SetReadDeadline(time.Unix(1, 0))
	return c.f.Close()
}

func writeSingleShotIfNeeded(env BootstrapEnvelope, stdout io.Writer, err error) error {
	if env.StopWorker || env.TransportMode == "direct" {
		_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
			OK:        false,
			ErrorCode: "invalid_request",
			Message:   err.Error(),
		})
	}
	return err
}

func writeSingleShotJSON(w io.Writer, reply BridgeSingleShotReply) error {
	data, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

func runDirectMode(
	ctx context.Context,
	stdout io.Writer,
	env BootstrapEnvelope,
	dataDir string,
	paths lifecycle.Paths,
	opts RemoteBridgeOptions,
	registerFn func(context.Context, *hubtransport.Endpoint, workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error),
) error {
	if strings.TrimSpace(env.DirectHubURL) == "" {
		err := errors.New("direct_hub_url is required in direct transport mode")
		_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{OK: false, ErrorCode: "invalid_request", Message: err.Error()})
		return err
	}

	state, reusedState, unusedKey, err := ensureRemoteRegistration(ctx, env, dataDir, paths, env.DirectHubURL, opts, registerFn)
	if err != nil {
		errCode := "registration_failed"
		if errors.Is(err, ErrRegistrationRequired) {
			errCode = "registration_required"
		}
		_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
			OK:        false,
			ErrorCode: errCode,
			Message:   err.Error(),
		})
		return err
	}

	if err := wakeOrSpawnDetachedWorker(ctx, env, dataDir, paths, opts); err != nil {
		_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
			OK:        false,
			ErrorCode: "worker_start_failed",
			Message:   err.Error(),
		})
		return err
	}

	return writeSingleShotJSON(stdout, BridgeSingleShotReply{
		OK:                    true,
		WorkerID:              state.WorkerID,
		ReusedState:           reusedState,
		UnusedRegistrationKey: unusedKey,
	})
}

func runBridgeMode(
	ctx context.Context,
	stdin io.Reader,
	stdinCloser io.Closer,
	stdinNonPollableFile bool,
	stdout io.Writer,
	env BootstrapEnvelope,
	dataDir string,
	paths lifecycle.Paths,
	opts RemoteBridgeOptions,
	registerFn func(context.Context, *hubtransport.Endpoint, workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error),
) error {
	socketDir, socketPath, err := BridgeSocketPath(env.HubKey)
	if err != nil {
		return err
	}

	bridgeLn, cleanupSocket, err := bindAndSwapBridgeSocket(ctx, socketDir, socketPath)
	if err != nil {
		return err
	}
	defer cleanupSocket()

	// Emit startup sentinel line before entering binary mux framing on stdout.
	meta := BridgeStartupMeta{
		Protocol:     int(mux.ProtocolVersion),
		Version:      version.Value,
		HubKey:       env.HubKey,
		BridgeSocket: socketPath,
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(stdout, "%s%s\n", MuxSentinel, metaJSON); err != nil {
		return fmt.Errorf("write mux startup metadata: %w", err)
	}

	// Non-pollable OS files (such as an inherited blocking os.Stdin pipe from
	// sshd) cannot be unblocked by Close() while readLoop is in syscall.Read;
	// pass Closer only when closing it can actually unblock the reader.
	muxCloser := stdinCloser
	if stdinNonPollableFile {
		muxCloser = nil
	}
	sess := mux.New(stdin, stdout, mux.Config{
		IsServer:          true,
		Closer:            muxCloser,
		KeepaliveInterval: opts.KeepaliveInterval,
		KeepaliveTimeout:  opts.KeepaliveTimeout,
	})
	defer func() {
		_ = sess.Close()
		if !stdinNonPollableFile {
			sess.Wait()
			return
		}
		waitDone := make(chan struct{})
		go func() {
			sess.Wait()
			close(waitDone)
		}()
		select {
		case <-waitDone:
		case <-time.After(200 * time.Millisecond):
		}
	}()

	// Tie registration, draining-Worker waits, and lock acquisition to mux
	// session closure (stdin EOF / SSH drop) so a dropped SSH session cancels
	// in-flight registration immediately and frees locks.
	muxCtx, cancelMux := context.WithCancel(ctx)
	defer cancelMux()
	go func() {
		select {
		case <-sess.Done():
			cancelMux()
		case <-muxCtx.Done():
		}
	}()

	// Forward every accepted Unix connection on bridgeSocket over mux streams.
	var acceptWG sync.WaitGroup
	acceptWG.Add(1)
	go func() {
		defer acceptWG.Done()
		serveBridgeAcceptLoop(muxCtx, bridgeLn, sess)
	}()

	sendEvent := func(ev BridgeControlEvent) {
		if payload, mErr := json.Marshal(ev); mErr == nil {
			_ = sess.SendControl(payload)
		}
	}

	targetHubURL := "unix:" + socketPath
	state, reusedState, unusedKey, err := ensureRemoteRegistration(muxCtx, env, dataDir, paths, targetHubURL, opts, registerFn)
	if err != nil {
		errCode := "registration_failed"
		if errors.Is(err, ErrRegistrationRequired) {
			errCode = "registration_required"
		}
		sendEvent(BridgeControlEvent{
			Event:     "error",
			ErrorCode: errCode,
			Message:   err.Error(),
		})
		cleanupSocket()
		acceptWG.Wait()
		return err
	}

	sendEvent(BridgeControlEvent{
		Event:                 "registered",
		WorkerID:              state.WorkerID,
		ReusedState:           reusedState,
		UnusedRegistrationKey: unusedKey,
	})

	if err := wakeOrSpawnDetachedWorker(muxCtx, env, dataDir, paths, opts); err != nil {
		sendEvent(BridgeControlEvent{
			Event:     "error",
			ErrorCode: "worker_start_failed",
			Message:   err.Error(),
		})
		cleanupSocket()
		acceptWG.Wait()
		return err
	}

	sendEvent(BridgeControlEvent{
		Event:    "worker_started",
		WorkerID: state.WorkerID,
	})

	// Monitor Worker liveness while the bridge stays alive; distinguish
	// hub-driven deregistration (state.json deleted by OnDeregister) from a
	// normal/crash exit.
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		monitorWorkerLiveness(muxCtx, dataDir, paths, opts.LivenessPollInterval, sendEvent)
	}()

	// Serve muxed streams until stdin EOF (SSH disconnect), keepalive timeout,
	// or ctx cancellation.
	select {
	case <-sess.Done():
	case <-ctx.Done():
		_ = sess.Close()
	}
	cancelMux()
	cleanupSocket()
	acceptWG.Wait()
	<-monitorDone

	// Ephemeral teardown runs under a detached context so SSH disconnect still
	// drains the ephemeral Worker and deletes ONLY ephemeral/<run-id>.
	if env.Ephemeral {
		ephemCtx, ephemCancel := context.WithTimeout(context.Background(), opts.StopTimeout)
		defer ephemCancel()
		_, _ = lifecycle.Stop(ephemCtx, lifecycle.RoleWorker, dataDir)
		// Safety guard: only remove paths strictly inside an "ephemeral" parent.
		if filepath.Base(filepath.Dir(dataDir)) == "ephemeral" {
			_ = os.RemoveAll(dataDir)
		}
	}
	return nil
}

// bindAndSwapBridgeSocket acquires bridge.lock ONLY during temp Unix socket
// creation and atomic rename, then releases bridge.lock before serving.
// Cleanup removes socketPath ONLY if os.SameFile confirms it still owns the
// socket inode so an exiting older bridge never unlinks a newer bridge.
func bindAndSwapBridgeSocket(ctx context.Context, socketDir, socketPath string) (net.Listener, func(), error) {
	lockPath := filepath.Join(socketDir, "bridge.lock")
	lockFile, err := filelock.Open(lockPath, false)
	if err != nil {
		return nil, nil, fmt.Errorf("open bridge.lock: %w", err)
	}
	if err := filelock.Lock(ctx, lockFile); err != nil {
		_ = lockFile.Close()
		return nil, nil, fmt.Errorf("acquire bridge.lock: %w", err)
	}

	var randBytes [4]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = filelock.Unlock(lockFile)
		_ = lockFile.Close()
		return nil, nil, err
	}
	tmpPath := socketPath + "." + hex.EncodeToString(randBytes[:])
	_ = os.Remove(tmpPath)

	uln, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmpPath, Net: "unix"})
	if err != nil {
		_ = filelock.Unlock(lockFile)
		_ = lockFile.Close()
		return nil, nil, fmt.Errorf("bind temp bridge socket %s: %w", tmpPath, err)
	}
	uln.SetUnlinkOnClose(false)
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = uln.Close()
		_ = os.Remove(tmpPath)
		_ = filelock.Unlock(lockFile)
		_ = lockFile.Close()
		return nil, nil, fmt.Errorf("chmod temp bridge socket: %w", err)
	}
	if err := os.Rename(tmpPath, socketPath); err != nil {
		_ = uln.Close()
		_ = os.Remove(tmpPath)
		_ = filelock.Unlock(lockFile)
		_ = lockFile.Close()
		return nil, nil, fmt.Errorf("swap bridge socket %s: %w", socketPath, err)
	}
	myInfo, lstatErr := os.Lstat(socketPath)
	_ = filelock.Unlock(lockFile)
	_ = lockFile.Close()
	if lstatErr != nil {
		_ = uln.Close()
		return nil, nil, fmt.Errorf("lstat bridge socket: %w", lstatErr)
	}

	var cleanOnce sync.Once
	cleanup := func() {
		cleanOnce.Do(func() {
			_ = uln.Close()
			cCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			lf, openErr := filelock.Open(lockPath, false)
			if openErr != nil {
				return
			}
			defer func() { _ = lf.Close() }()
			if lockErr := filelock.Lock(cCtx, lf); lockErr != nil {
				return
			}
			defer func() { _ = filelock.Unlock(lf) }()
			if curInfo, statErr := os.Lstat(socketPath); statErr == nil && os.SameFile(curInfo, myInfo) {
				_ = os.Remove(socketPath)
			}
		})
	}
	return uln, cleanup, nil
}

func serveBridgeAcceptLoop(ctx context.Context, ln net.Listener, sess *mux.Session) {
	var connWG sync.WaitGroup
	defer connWG.Wait()

	for {
		rawConn, err := ln.Accept()
		if err != nil {
			return
		}
		connWG.Add(1)
		go func(c net.Conn) {
			defer connWG.Done()
			defer func() { _ = c.Close() }()

			stream, openErr := sess.Open(ctx)
			if openErr != nil {
				return
			}
			defer func() { _ = stream.Close() }()

			var copyWG sync.WaitGroup
			copyWG.Add(2)
			go func() {
				defer copyWG.Done()
				_, _ = io.Copy(stream, c)
				if hc, ok := stream.(interface{ HalfClose() error }); ok {
					_ = hc.HalfClose()
				}
			}()
			go func() {
				defer copyWG.Done()
				_, _ = io.Copy(c, stream)
				if uc, ok := c.(interface{ CloseWrite() error }); ok {
					_ = uc.CloseWrite()
				}
			}()
			copyWG.Wait()
		}(rawConn)
	}
}

// ensureRemoteRegistration handles reset_stale_registration, HubURL switch,
// concurrent bridge lock contention (OperationLock -> AcquireDirectory),
// draining-Worker waits when state.json is absent, and pending-registration.json
// recovery/replacement. Both locks are ALWAYS released before returning!
func ensureRemoteRegistration(
	ctx context.Context,
	env BootstrapEnvelope,
	dataDir string,
	paths lifecycle.Paths,
	targetHubURL string,
	opts RemoteBridgeOptions,
	registerFn func(context.Context, *hubtransport.Endpoint, workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error),
) (state *workerconfig.State, reusedState bool, unusedRegKey bool, err error) {
	wcfg := &workerconfig.Config{DataDir: dataDir}

	// Explicit stale-registration reset: validate registration_key BEFORE
	// stopping any running Worker or clearing state.json so a malformed request
	// cannot disrupt a healthy remote Worker.
	if env.ResetStaleRegistration {
		if strings.TrimSpace(env.RegistrationKey) == "" {
			return nil, false, false, errors.New("reset_stale_registration requires a non-empty registration_key")
		}
		stopCtx, stopCancel := context.WithTimeout(ctx, opts.StopTimeout)
		_, stopErr := lifecycle.Stop(stopCtx, lifecycle.RoleWorker, dataDir)
		stopCancel()
		if stopErr != nil {
			return nil, false, false, fmt.Errorf("stop worker before stale registration reset: %w", stopErr)
		}
		releaseLocks, _, err := acquireStateLocks(ctx, nil, dataDir, paths, "", opts.StopTimeout)
		if err != nil {
			return nil, false, false, err
		}
		clearErr := workerconfig.ClearRegistration(wcfg)
		releaseLocks()
		if clearErr != nil {
			return nil, false, false, fmt.Errorf("clear stale registration: %w", clearErr)
		}
	}

	// Fast path: if state.json already exists with the matching HubURL, reuse
	// it immediately without contending on AcquireDirectory against a live Worker.
	if existing, loadErr := wcfg.LoadState(); loadErr == nil && existing != nil && existing.Registered() && existing.HubURL == targetHubURL {
		return existing, true, true, nil
	} else if loadErr != nil {
		return nil, false, false, fmt.Errorf("load state.json: %w", loadErr)
	}

	// Acquire OperationLock -> AcquireDirectory (matching lifecycle_native.go)
	// with contention retry and peer-reuse re-check.
	releaseLocks, reused, err := acquireStateLocks(ctx, wcfg, dataDir, paths, targetHubURL, opts.StopTimeout)
	if err != nil {
		return nil, false, false, err
	}
	if reused != nil {
		return reused, true, true, nil
	}
	defer releaseLocks()

	// Re-read state.json after holding both locks so an overlapping peer bridge
	// that just completed registration is reused instead of creating a duplicate.
	existing, loadErr := wcfg.LoadState()
	if loadErr != nil {
		return nil, false, false, fmt.Errorf("reload state.json under lock: %w", loadErr)
	}
	if existing != nil && existing.Registered() {
		if existing.HubURL != targetHubURL {
			existing.HubURL = targetHubURL
			if err := wcfg.SaveState(existing); err != nil {
				return nil, false, false, fmt.Errorf("update HubURL in state.json: %w", err)
			}
		}
		return existing, true, true, nil
	}

	endpoint, err := hubtransport.New(targetHubURL)
	if err != nil {
		return nil, false, false, fmt.Errorf("build hub endpoint %q: %w", targetHubURL, err)
	}
	defer endpoint.CloseIdleConnections()

	// Check for an interrupted pending-registration.json and attempt recovery
	// with its original AttemptID, RegKey, and keypair first.
	pending, err := wcfg.LoadPendingRegistration()
	if err != nil {
		return nil, false, false, fmt.Errorf("load pending-registration.json: %w", err)
	}
	if pending != nil {
		ck, keyErr := pending.CompositeKeypair()
		if keyErr != nil {
			return nil, false, false, fmt.Errorf("restore pending keypair: %w", keyErr)
		}
		regOpts, optErr := workerhub.RegistrationOptionsFromKeypair(pending.AttemptID, pending.RegKey, ck)
		if optErr != nil {
			return nil, false, false, optErr
		}
		res, recErr := registerFn(ctx, endpoint, regOpts)
		if recErr == nil {
			st := &workerconfig.State{
				HubURL:      targetHubURL,
				WorkerID:    res.WorkerID,
				AuthToken:   res.AuthToken,
				KeyMaterial: pending.KeyMaterial,
			}
			if err := wcfg.SaveState(st); err != nil {
				return nil, false, false, fmt.Errorf("save recovered state.json: %w", err)
			}
			_ = wcfg.RemovePendingRegistration()
			// Recovered under earlier key K1, so freshly minted envelope key K2 is unused.
			return st, false, true, nil
		}
		// Replace pending-registration.json ONLY on permanent Unauthenticated
		// or FailedPrecondition (e.g. orphaned Worker deleted on Hub before retry).
		if shouldReplacePendingRegistration(recErr) {
			if rmErr := wcfg.RemovePendingRegistration(); rmErr != nil {
				return nil, false, false, fmt.Errorf("remove obsolete pending-registration.json: %w", rmErr)
			}
			pending = nil
		} else {
			return nil, false, false, recErr
		}
	}

	// Fresh registration using envelope.RegistrationKey.
	if strings.TrimSpace(env.RegistrationKey) == "" {
		return nil, false, false, ErrRegistrationRequired
	}
	attemptID, err := lifecycle.NewAttemptID()
	if err != nil {
		return nil, false, false, err
	}
	newPending := &workerconfig.PendingRegistration{
		AttemptID: attemptID,
		HubURL:    targetHubURL,
		RegKey:    env.RegistrationKey,
	}
	ck, err := newPending.GenerateKeypair()
	if err != nil {
		return nil, false, false, fmt.Errorf("generate worker keypair: %w", err)
	}
	if err := wcfg.SavePendingRegistration(newPending); err != nil {
		return nil, false, false, fmt.Errorf("publish pending-registration.json: %w", err)
	}
	regOpts, err := workerhub.RegistrationOptionsFromKeypair(attemptID, env.RegistrationKey, ck)
	if err != nil {
		return nil, false, false, err
	}
	res, err := registerFn(ctx, endpoint, regOpts)
	if err != nil {
		return nil, false, false, err
	}
	st := &workerconfig.State{
		HubURL:      targetHubURL,
		WorkerID:    res.WorkerID,
		AuthToken:   res.AuthToken,
		KeyMaterial: newPending.KeyMaterial,
	}
	if err := wcfg.SaveState(st); err != nil {
		return nil, false, false, fmt.Errorf("save state.json: %w", err)
	}
	_ = wcfg.RemovePendingRegistration()
	return st, false, false, nil
}

func shouldReplacePendingRegistration(err error) bool {
	if !errors.Is(err, workerhub.ErrRegistrationRefused) {
		return false
	}
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return false
	}
	return ce.Code() == connect.CodeUnauthenticated || ce.Code() == connect.CodeFailedPrecondition
}

func stopRunningWorkerIfHeld(ctx context.Context, dataDir string, paths lifecycle.Paths, stopTimeout time.Duration) {
	if held, probeErr := lifecycle.ProbeRuntimeLock(paths); probeErr == nil && held {
		stopCtx, stopCancel := context.WithTimeout(ctx, stopTimeout)
		_, _ = lifecycle.Stop(stopCtx, lifecycle.RoleWorker, dataDir)
		_ = lifecycle.WaitForRuntimeRelease(stopCtx, paths)
		stopCancel()
	}
}

// acquireStateLocks acquires OperationLock then AcquireDirectory with capped
// backoff on ErrOperationInUse and ErrDirectoryInUse, always releasing any
// held lock before sleeping. When wcfg != nil and targetHubURL != "", it
// re-checks state.json before acquiring locks and on ErrDirectoryInUse so a
// peer bridge that just finished registering is reused immediately.
func acquireStateLocks(
	ctx context.Context,
	wcfg *workerconfig.Config,
	dataDir string,
	paths lifecycle.Paths,
	targetHubURL string,
	stopTimeout time.Duration,
) (release func(), reused *workerconfig.State, err error) {
	owner := lifecycle.NewDirectoryOwner(lifecycle.RoleWorker, dataDir)
	bo := backoffutil.NewBackoff(25*time.Millisecond, 500*time.Millisecond, 0)
	allowReuse := wcfg != nil && targetHubURL != ""

	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		if allowReuse {
			existing, loadErr := wcfg.LoadState()
			if loadErr != nil {
				return nil, nil, fmt.Errorf("load state.json: %w", loadErr)
			}
			if existing != nil && existing.Registered() && existing.HubURL == targetHubURL {
				return nil, existing, nil
			}
		}
		stopRunningWorkerIfHeld(ctx, dataDir, paths, stopTimeout)

		// Always acquire OperationLock BEFORE AcquireDirectory (matching
		// lifecycle_native.go) and release OperationLock before sleeping on
		// ErrDirectoryInUse.
		opRelease, opErr := lifecycle.OperationLock(dataDir)
		if opErr != nil {
			if errors.Is(opErr, lifecycle.ErrOperationInUse) {
				if !sleepContext(ctx, bo.Next()) {
					return nil, nil, ctx.Err()
				}
				continue
			}
			return nil, nil, opErr
		}

		lease, leaseErr := lifecycle.AcquireDirectory(owner, lifecycle.RoleWorker, dataDir)
		if leaseErr != nil {
			opRelease()
			if errors.Is(leaseErr, lifecycle.ErrDirectoryInUse) {
				if allowReuse {
					if peerState, sErr := wcfg.LoadState(); sErr == nil && peerState != nil && peerState.Registered() && peerState.HubURL == targetHubURL {
						return nil, peerState, nil
					}
					stopRunningWorkerIfHeld(ctx, dataDir, paths, stopTimeout)
				}
				if !sleepContext(ctx, bo.Next()) {
					return nil, nil, ctx.Err()
				}
				continue
			}
			return nil, nil, leaseErr
		}

		var releaseOnce sync.Once
		return func() {
			releaseOnce.Do(func() {
				_ = lease.Close()
				opRelease()
			})
		}, nil, nil
	}
}

func acquireOperationLockWithRetry(ctx context.Context, dataDir string) (func(), error) {
	bo := backoffutil.NewBackoff(25*time.Millisecond, 500*time.Millisecond, 0)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		release, err := lifecycle.OperationLock(dataDir)
		if err == nil {
			return release, nil
		}
		if !errors.Is(err, lifecycle.ErrOperationInUse) {
			return nil, err
		}
		if !sleepContext(ctx, bo.Next()) {
			return nil, ctx.Err()
		}
	}
}

// wakeOrSpawnDetachedWorker wakes an already-running Worker via
// lifecycle.Reconnect, or waits for a stopping Worker to release its runtime
// lock and spawns a fresh detached Worker, confirming readiness via
// lifecycle.Observe under a detached startup context so stdin EOF cannot cut
// off readiness confirmation.
//
// Serialized under lifecycle.OperationLock so two overlapping bridges never
// race spawning competing detached Workers against the same dataDir.
func wakeOrSpawnDetachedWorker(
	ctx context.Context,
	env BootstrapEnvelope,
	dataDir string,
	paths lifecycle.Paths,
	opts RemoteBridgeOptions,
) error {
	releaseOp, err := acquireOperationLockWithRetry(ctx, dataDir)
	if err != nil {
		return fmt.Errorf("acquire worker start lock: %w", err)
	}
	defer releaseOp()

	reconnected, recErr := lifecycle.Reconnect(ctx, lifecycle.RoleWorker, dataDir)
	if recErr != nil {
		if errors.Is(recErr, lifecycle.ErrInstanceStopping) {
			waitCtx, cancel := context.WithTimeout(ctx, opts.StopTimeout)
			waitErr := lifecycle.WaitForRuntimeRelease(waitCtx, paths)
			cancel()
			if waitErr != nil {
				return fmt.Errorf("wait for stopping worker to exit: %w", waitErr)
			}
			reconnected = false
		} else {
			return fmt.Errorf("reconnect running worker: %w", recErr)
		}
	}
	if reconnected {
		return nil
	}

	// Ensure isolated worker.yaml exists so the spawned Worker never reads an
	// unrelated ~/.config/leapmux/worker/worker.yaml.
	workerConfigPath := filepath.Join(dataDir, "worker.yaml")
	if _, statErr := os.Stat(workerConfigPath); errors.Is(statErr, os.ErrNotExist) {
		if writeErr := atomicfile.WriteFile(workerConfigPath, []byte("{}\n"), 0o600); writeErr != nil {
			return fmt.Errorf("write isolated worker.yaml: %w", writeErr)
		}
	}

	var cmd *exec.Cmd
	if opts.WorkerCommand != nil {
		cmd = opts.WorkerCommand(dataDir, env.WorkerName, env.EncryptionMode, workerConfigPath)
	} else {
		exe := opts.Executable
		if exe == "" {
			var exeErr error
			exe, exeErr = os.Executable()
			if exeErr != nil {
				return fmt.Errorf("resolve current executable: %w", exeErr)
			}
		}
		args := defaultRemoteWorkerArgs(dataDir, env.EncryptionMode, workerConfigPath, env.WorkerName)
		cmd = exec.Command(exe, args...)
	}

	logPath := filepath.Join(dataDir, "worker.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open worker.log: %w", err)
	}
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	procutil.DetachFromTerminal(cmd)

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("spawn detached worker: %w", err)
	}
	_ = logFile.Close()

	// Wait for lifecycle.Observe(startupCtx, dataDir) to confirm ProcessRunning
	// with matching cmd.Process.Pid under a DETACHED startup context so stdin
	// EOF cannot abort startup confirmation before control.token, runtime.yaml,
	// and /v1/status are all published for the new attempt.
	return waitForSpawnedWorkerReady(cmd, dataDir, opts.StartupObserveTimeout)
}

func defaultRemoteWorkerArgs(dataDir, encryptionMode, workerConfigPath, workerName string) []string {
	args := []string{
		"daemon", "worker", "run",
		"--data-dir", dataDir,
		"--encryption-mode", encryptionMode,
		"--config", workerConfigPath,
		"--ssh-enabled=false",
	}
	if trimmed := strings.TrimSpace(workerName); trimmed != "" {
		args = append(args, "--name", trimmed)
	}
	return args
}

func waitForSpawnedWorkerReady(cmd *exec.Cmd, dataDir string, timeout time.Duration) error {
	startupCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	exitedCh := make(chan error, 1)
	go func() {
		exitedCh <- cmd.Wait()
	}()

	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	pid := cmd.Process.Pid
	for {
		status, obsErr := lifecycle.Observe(startupCtx, dataDir)
		if obsErr == nil &&
			status.Process.State == lifecycle.ProcessRunning &&
			status.Process.PID != nil &&
			*status.Process.PID == pid {
			return nil
		}
		// Keep polling across ErrUnresponsive and transient startup states;
		// only surface a fatal exit or timeout.
		if obsErr != nil && !errors.Is(obsErr, lifecycle.ErrUnresponsive) && !errors.Is(obsErr, os.ErrNotExist) {
			if startupCtx.Err() != nil {
				return fmt.Errorf("worker did not reach ProcessRunning within %s: %w", timeout, obsErr)
			}
		}

		select {
		case waitErr := <-exitedCh:
			if waitErr != nil {
				return fmt.Errorf("detached worker exited during startup: %w", waitErr)
			}
			return errors.New("detached worker exited cleanly during startup before reaching ProcessRunning")
		case <-startupCtx.Done():
			return fmt.Errorf("timed out waiting %s for detached worker (pid %d) to reach ProcessRunning", timeout, pid)
		case <-ticker.C:
		}
	}
}

func monitorWorkerLiveness(ctx context.Context, dataDir string, paths lifecycle.Paths, interval time.Duration, emit func(BridgeControlEvent)) {
	if interval <= 0 {
		interval = time.Second
	}
	wcfg := &workerconfig.Config{DataDir: dataDir}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			held, err := lifecycle.ProbeRuntimeLock(paths)
			if err != nil {
				continue
			}
			if !held {
				reason := "exited"
				if _, statErr := os.Stat(wcfg.StatePath()); errors.Is(statErr, os.ErrNotExist) {
					reason = "worker_deleted"
				}
				emit(BridgeControlEvent{
					Event:  "worker_exited",
					Reason: reason,
				})
				return
			}
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
