package sshworker

import (
	"bufio"
	"cmp"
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
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
	"github.com/leapmux/leapmux/internal/util/filelock"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/leapmux/leapmux/util/validate"
	"github.com/leapmux/leapmux/util/version"
)

// MuxSentinel prefixes the single JSON startup metadata line emitted by
// `leapmux _ssh-bridge` before entering binary mux framing on stdout.
const MuxSentinel = "__LEAPMUX_SSH_MUX_V1__ "

// ErrRegistrationRequired reports that remote credentials.json is absent (and
// no recoverable pending-registration.json exists) while no registration_key
// was supplied in the bootstrap envelope.
var ErrRegistrationRequired = errors.New("registration_key is required when credentials.json is absent")

// bridgeTempSuffixBytes is the fixed length of `.<8hex>` appended to the final
// bridge Unix socket path during atomic bind-and-rename replacement.
const bridgeTempSuffixBytes = 9

// BridgeTransportMode identifies how the remote Worker reaches the Hub.
type BridgeTransportMode string

const (
	BridgeTransportBridge BridgeTransportMode = "bridge"
	BridgeTransportDirect BridgeTransportMode = "direct"
)

// BridgeEventType identifies the kind of control event emitted by `_ssh-bridge`.
type BridgeEventType string

const (
	BridgeEventRegistered    BridgeEventType = "registered"
	BridgeEventWorkerStarted BridgeEventType = "worker_started"
	BridgeEventWorkerExited  BridgeEventType = "worker_exited"
	BridgeEventError         BridgeEventType = "error"
)

// BridgeExitReason classifies why a supervised remote Worker exited.
type BridgeExitReason string

const (
	BridgeExitReasonExited        BridgeExitReason = "exited"
	BridgeExitReasonWorkerDeleted BridgeExitReason = "worker_deleted"
)

// BridgeErrorCode identifies structured error codes reported by `_ssh-bridge`.
type BridgeErrorCode string

const (
	BridgeErrorWorkerPaused         BridgeErrorCode = "worker_paused"
	BridgeErrorRegistrationRequired BridgeErrorCode = "registration_required"
	BridgeErrorRegistrationFailed   BridgeErrorCode = "registration_failed"
	BridgeErrorWorkerStartFailed    BridgeErrorCode = "worker_start_failed"
	BridgeErrorStopFailed           BridgeErrorCode = "stop_failed"
	BridgeErrorInvalidRequest       BridgeErrorCode = "invalid_request"
	BridgeErrorTimeout              BridgeErrorCode = "timeout"
)

// BootstrapEnvelope is the single JSON line delivered on `_ssh-bridge` stdin
// carrying private registration secrets and lifecycle directives.
type BootstrapEnvelope struct {
	AutomaticWorkerID      string `json:"automatic_worker_id,omitempty"`
	PromotionIdentity      string `json:"promotion_identity,omitempty"`
	automatic, refresh     bool
	HubKey                 string              `json:"hub_key"`
	WorkerName             string              `json:"worker_name"`
	RegistrationKey        string              `json:"registration_key,omitempty"`
	EncryptionMode         string              `json:"encryption_mode,omitempty"`
	TransportMode          BridgeTransportMode `json:"transport_mode,omitempty"`
	DirectHubURL           string              `json:"direct_hub_url,omitempty"`
	RemoteDataDir          string              `json:"remote_data_dir,omitempty"`
	Ephemeral              bool                `json:"ephemeral,omitempty"`
	EphemeralRunID         string              `json:"ephemeral_run_id,omitempty"`
	StopWorker             bool                `json:"stop_worker,omitempty"`
	RestartWorker          bool                `json:"restart_worker,omitempty"`
	ExpectedResetWorkerID  string              `json:"expected_reset_worker_id,omitempty"`
	ResetStaleRegistration bool                `json:"reset_stale_registration,omitempty"`
	AwaitRegistrationAck   bool                `json:"await_registration_ack,omitempty"`
	AwaitRegistrationRetry bool                `json:"await_registration_retry,omitempty"`
}

// BridgeStartupMeta is the JSON object appended after MuxSentinel before
// binary mux framing begins.
type BridgeStartupMeta struct {
	Protocol     int    `json:"protocol"`
	Version      string `json:"version"`
	HubKey       string `json:"hub_key"`
	BridgeSocket string `json:"bridge_socket"`
}

const (
	// BridgeCmdProceed directs `_ssh-bridge` to launch or wake the remote
	// Worker after the local Supervisor has verified the registered WorkerID.
	BridgeCmdProceed = "proceed"
	// BridgeCmdRetryRegister directs `_ssh-bridge` to re-run remote
	// registration in-band using a fresh RegistrationKey (and optional stale
	// state reset) on the same authenticated SSH session.
	BridgeCmdRetryRegister = "retry_register"

	defaultInBandControlTimeout = 30 * time.Second
)

// BridgeControlCommand is a JSON directive sent from the local Supervisor to
// `_ssh-bridge` on mux FrameControl StreamID 0 in bridge mode or as a
// newline-terminated JSON line on stdin in direct mode.
type BridgeControlCommand struct {
	Command                string `json:"command"`
	RegistrationKey        string `json:"registration_key,omitempty"`
	ResetStaleRegistration bool   `json:"reset_stale_registration,omitempty"`
	Seq                    uint64 `json:"seq,omitempty"`
}

// An in-band retry concerns the registration the bridge just reported.
// The original confirmation belongs only to the initial bootstrap.
func (env *BootstrapEnvelope) applyRegistrationRetry(cmd BridgeControlCommand, state *workerconfig.State) {
	env.RegistrationKey = cmd.RegistrationKey
	env.ResetStaleRegistration = cmd.ResetStaleRegistration
	env.ExpectedResetWorkerID = ""
	if cmd.ResetStaleRegistration && state != nil {
		env.ExpectedResetWorkerID = state.WorkerID
	}
}

// BridgeControlEvent is a JSON payload carried on mux FrameControl (StreamID 0)
// from `_ssh-bridge` to the local Supervisor.
type BridgeControlEvent struct {
	Event                 BridgeEventType  `json:"event"`
	WorkerID              string           `json:"worker_id,omitempty"`
	ReusedState           bool             `json:"reused_state,omitempty"`
	UnusedRegistrationKey bool             `json:"unused_registration_key,omitempty"`
	Reason                BridgeExitReason `json:"reason,omitempty"`
	ErrorCode             BridgeErrorCode  `json:"error_code,omitempty"`
	Message               string           `json:"message,omitempty"`
	AwaitingRetry         bool             `json:"awaiting_retry,omitempty"`
	Seq                   uint64           `json:"seq,omitempty"`
}

// BridgeSingleShotReply is the single JSON stdout line emitted by `_ssh-bridge`
// in `stop_worker=true` and `transport_mode="direct"` modes.
type BridgeSingleShotReply struct {
	OK                    bool            `json:"ok"`
	WorkerID              string          `json:"worker_id,omitempty"`
	ReusedState           bool            `json:"reused_state,omitempty"`
	UnusedRegistrationKey bool            `json:"unused_registration_key,omitempty"`
	Stopped               bool            `json:"stopped,omitempty"`
	ErrorCode             BridgeErrorCode `json:"error_code,omitempty"`
	Message               string          `json:"message,omitempty"`
	AwaitingAck           bool            `json:"awaiting_ack,omitempty"`
	AwaitingRetry         bool            `json:"awaiting_retry,omitempty"`
}

func classifyBridgeError(err error, fallback BridgeErrorCode) BridgeErrorCode {
	if errors.Is(err, ErrWorkerPaused) {
		return BridgeErrorWorkerPaused
	}
	if errors.Is(err, ErrRegistrationRequired) {
		return BridgeErrorRegistrationRequired
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return BridgeErrorTimeout
	}
	return fallback
}

// RemoteBridgeOptions configures RunRemoteBridge (primarily for injecting
// process spawning or timeouts in tests).
type RemoteBridgeOptions struct {
	// Executable overrides os.Executable() when spawning `daemon worker run`.
	Executable string

	// WorkerCommand overrides the argv used to spawn the detached Worker
	// (defaults to [<exe>, "daemon", "worker", "run", ...]). Used in tests.
	WorkerCommand func(dataDir, workerName, encryptionMode, configPath string) *exec.Cmd

	// StartupObserveTimeout limits how long the bridge waits for the spawned
	// Worker to confirm that it is running (default 15s).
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

	// InBandControlTimeout caps how long `_ssh-bridge` holds open awaiting a
	// follow-up proceed or retry_register command (defaults to 30s).
	InBandControlTimeout time.Duration
}

func (o RemoteBridgeOptions) inBandControlTimeout() time.Duration {
	if o.InBandControlTimeout > 0 {
		return o.InBandControlTimeout
	}
	return defaultInBandControlTimeout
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
	if dir := strings.TrimSpace(os.Getenv(accountpaths.RuntimeDirEnv)); filepath.IsAbs(dir) {
		candidates = append(candidates, filepath.Join(dir, "ssh"))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); filepath.IsAbs(xdg) {
		candidates = append(candidates, filepath.Join(xdg, "leapmux", "ssh"))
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

// Each SSH Worker has a data directory of its own in one of these two directories
// of the remote data directory.
const (
	persistentWorkersDir = "hubs"
	ephemeralWorkersDir  = "ephemeral"
)

// WorkerDataDirs returns the data directories of the SSH Workers in base, which is
// a remote data directory on this machine. RemoteDataDirPath selects each of them.
//
// ephemeral lists those of the temporary Workers. When a bridge or the machine
// stops abruptly, such a directory stays, and no Worker starts from it again.
func WorkerDataDirs(base string) (persistent, ephemeral []string, err error) {
	if persistent, err = subdirectories(filepath.Join(base, persistentWorkersDir)); err != nil {
		return nil, nil, err
	}
	if ephemeral, err = subdirectories(filepath.Join(base, ephemeralWorkersDir)); err != nil {
		return nil, nil, err
	}
	return persistent, ephemeral, nil
}

// subdirectories returns the path of each directory in dir, or nothing when dir
// does not exist.
func subdirectories(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// On Windows, ReadDir on an existing regular file returns ERROR_PATH_NOT_FOUND
			// (os.ErrNotExist). Treat the directory as absent only when Stat confirms it.
			if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
				return nil, nil
			}
		}
		return nil, fmt.Errorf("list the SSH Workers in %s: %w", dir, err)
	}
	var paths []string
	for _, entry := range entries {
		if entry.IsDir() {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths, nil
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
		return filepath.Join(base, ephemeralWorkersDir, runID), nil
	}
	if !isValidHexKey(env.HubKey, 16) {
		return "", fmt.Errorf("invalid hub_key %q", env.HubKey)
	}
	return filepath.Join(base, persistentWorkersDir, env.HubKey), nil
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
	line, err := br.ReadSlice('\n')
	terminated := err == nil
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
	if env.TransportMode == BridgeTransportLifecycle {
		if !terminated {
			return ErrHostChanged
		}
		return runReviewedLifecycle(ctx, line, stdout)
	}
	if env.TransportMode == "" {
		env.TransportMode = BridgeTransportBridge
	}
	if err := env.decodeTransport(); err != nil {
		return err
	}
	mode, err := workerconfig.ParseEncryptionMode(env.EncryptionMode)
	if err != nil {
		return writeSingleShotIfNeeded(env, stdout, err)
	}
	env.EncryptionMode, err = workerconfig.EncryptionModeName(mode)
	if err != nil {
		return writeSingleShotIfNeeded(env, stdout, err)
	}
	if env.Ephemeral && !env.StopWorker && env.TransportMode == BridgeTransportDirect {
		return writeSingleShotIfNeeded(env, stdout, errors.New("ephemeral mode is not supported with direct transport"))
	}

	dataDir, err := RemoteDataDirPath(env)
	if err != nil {
		return writeSingleShotIfNeeded(env, stdout, err)
	}
	if err := atomicfile.MkdirAllPrivate(dataDir); err != nil {
		return writeSingleShotIfNeeded(env, stdout, fmt.Errorf("create remote data dir %s: %w", dataDir, err))
	}

	// Defer ephemeral teardown immediately after creating ephemeral/<run-id>
	// so every early setup error path (socket bind, registration failure,
	// worker startup timeout) cleans up instead of leaking remote dirs/Workers.
	cleanupDir := dataDir
	if env.Ephemeral && !env.StopWorker {
		defer func() {
			ephemCtx, ephemCancel := context.WithTimeout(context.Background(), opts.StopTimeout)
			defer ephemCancel()
			_, _ = lifecycle.Stop(ephemCtx, lifecycle.RoleWorker, cleanupDir)
			// Safety guard: only remove paths strictly inside an "ephemeral" parent.
			if filepath.Base(filepath.Dir(cleanupDir)) == ephemeralWorkersDir {
				_ = os.RemoveAll(cleanupDir)
			}
		}()
	}

	canonicalDir, err := lifecycle.CanonicalDir(dataDir)
	if err != nil {
		return writeSingleShotIfNeeded(env, stdout, err)
	}
	cleanupDir = canonicalDir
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
				ErrorCode: classifyBridgeError(stopErr, BridgeErrorStopFailed),
				Message:   stopErr.Error(),
			})
			return stopErr
		}
		return writeSingleShotJSON(stdout, BridgeSingleShotReply{
			OK:      true,
			Stopped: stopped,
		})
	}

	registration := remoteRegistration{register: registerFn}
	if env.ExpectedResetWorkerID != "" {
		if !env.ResetStaleRegistration || strings.TrimSpace(env.RegistrationKey) == "" {
			return writeSingleShotIfNeeded(env, stdout, errors.New("a confirmed reset requires a registration key and a reset request"))
		}
		// A fresh bridge replaces the socket before registration. Verify
		// the target under the operation lock before replacing that socket.
		release, err := acquireOperationLockWithRetry(ctx, canonicalDir)
		if err != nil {
			return writeSingleShotIfNeeded(env, stdout, err)
		}
		registration.releaseReset = sync.OnceFunc(release)
		defer registration.releaseReset()
		if err := checkResetWorker(&workerconfig.Config{DataDir: canonicalDir}, env.ExpectedResetWorkerID); err != nil {
			return writeSingleShotIfNeeded(env, stdout, err)
		}
	}

	if env.TransportMode == BridgeTransportBridge {
		return runBridgeMode(ctx, br, stdinCloser, stdinNonPollableFile, stdout, env, canonicalDir, paths, opts, &registration)
	}
	if env.TransportMode == BridgeTransportDirect {
		return runDirectMode(ctx, br, stdout, env, canonicalDir, paths, opts, &registration)
	}
	return fmt.Errorf("unsupported transport_mode %q", env.TransportMode)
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
	if env.StopWorker || env.TransportMode == BridgeTransportDirect {
		_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
			OK:        false,
			ErrorCode: BridgeErrorInvalidRequest,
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
	br *bufio.Reader,
	stdout io.Writer,
	env BootstrapEnvelope,
	dataDir string,
	paths lifecycle.Paths,
	opts RemoteBridgeOptions,
	registration *remoteRegistration,
) error {
	if strings.TrimSpace(env.DirectHubURL) == "" {
		err := errors.New("direct_hub_url is required in direct transport mode")
		_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{OK: false, ErrorCode: BridgeErrorInvalidRequest, Message: err.Error()})
		return err
	}

	var (
		cmdOnce sync.Once
		cmdCh   chan BridgeControlCommand
	)
	waitDirectCmd := func() (BridgeControlCommand, bool) {
		cmdOnce.Do(func() {
			cmdCh = make(chan BridgeControlCommand, 4)
			go func() {
				defer close(cmdCh)
				for {
					raw, readErr := br.ReadBytes('\n')
					trimmed := strings.TrimSpace(string(raw))
					if trimmed != "" {
						var cmd BridgeControlCommand
						if json.Unmarshal([]byte(trimmed), &cmd) == nil && cmd.Command != "" {
							cmdCh <- cmd
						}
					}
					if readErr != nil {
						return
					}
				}
			}()
		})
		timer := time.NewTimer(opts.inBandControlTimeout())
		defer timer.Stop()
		select {
		case cmd, ok := <-cmdCh:
			return cmd, ok
		case <-timer.C:
			return BridgeControlCommand{}, false
		case <-ctx.Done():
			return BridgeControlCommand{}, false
		}
	}

	var (
		state       *workerconfig.State
		reusedState bool
		unusedKey   bool
		err         error
	)
	for {
		state, reusedState, unusedKey, err = registration.ensure(ctx, env, dataDir, paths, env.DirectHubURL, opts)
		if err != nil {
			if env.AwaitRegistrationRetry && errors.Is(err, ErrRegistrationRequired) {
				_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
					OK:            false,
					ErrorCode:     BridgeErrorRegistrationRequired,
					Message:       err.Error(),
					AwaitingRetry: true,
				})
				cmd, ok := waitDirectCmd()
				if !ok || cmd.Command != BridgeCmdRetryRegister {
					return err
				}
				env.applyRegistrationRetry(cmd, state)
				env.AwaitRegistrationRetry = false
				continue
			}
			_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
				OK:        false,
				ErrorCode: classifyBridgeError(err, BridgeErrorRegistrationFailed),
				Message:   err.Error(),
			})
			return err
		}

		if env.AwaitRegistrationAck {
			if writeErr := writeSingleShotJSON(stdout, BridgeSingleShotReply{
				OK:                    true,
				WorkerID:              state.WorkerID,
				ReusedState:           reusedState,
				UnusedRegistrationKey: unusedKey,
				AwaitingAck:           true,
			}); writeErr != nil {
				return writeErr
			}
			cmd, ok := waitDirectCmd()
			if !ok {
				return errors.New("timed out or closed while awaiting direct registration acknowledgement")
			}
			if cmd.Command == BridgeCmdRetryRegister {
				env.applyRegistrationRetry(cmd, state)
				env.AwaitRegistrationAck = false
				env.AwaitRegistrationRetry = false
				continue
			}
			if cmd.Command != BridgeCmdProceed {
				ackErr := fmt.Errorf("unexpected direct bridge control command %q", cmd.Command)
				_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
					OK:        false,
					ErrorCode: BridgeErrorInvalidRequest,
					Message:   ackErr.Error(),
				})
				return ackErr
			}
		}
		break
	}

	if err := wakeOrSpawnDetachedWorker(ctx, env, dataDir, paths, opts); err != nil {
		_ = writeSingleShotJSON(stdout, BridgeSingleShotReply{
			OK:        false,
			ErrorCode: classifyBridgeError(err, BridgeErrorWorkerStartFailed),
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
	registration *remoteRegistration,
) error {
	socketDir, socketPath, err := BridgeSocketPath(env.HubKey)
	if err != nil {
		return err
	}

	release := registration.releaseReset
	if release == nil {
		release, err = acquireOperationLockWithRetry(ctx, dataDir)
		if err != nil {
			return err
		}
	}
	var bridgeLn net.Listener
	var cleanupSocket func()
	selectionErr := checkPromotionSelection(env, dataDir)
	if selectionErr == nil {
		bridgeLn, cleanupSocket, err = bindAndSwapBridgeSocket(ctx, socketDir, socketPath)
	}
	if registration.releaseReset == nil {
		release()
	}
	if err != nil {
		return err
	}
	if cleanupSocket != nil {
		defer cleanupSocket()
	}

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
	cmdCh := make(chan BridgeControlCommand, 8)
	sess := mux.New(stdin, stdout, mux.Config{
		IsServer:          true,
		Closer:            muxCloser,
		KeepaliveInterval: opts.KeepaliveInterval,
		KeepaliveTimeout:  opts.KeepaliveTimeout,
		OnControl: func(payload []byte) {
			var cmd BridgeControlCommand
			if json.Unmarshal(payload, &cmd) != nil || cmd.Command == "" {
				return
			}
			select {
			case cmdCh <- cmd:
			default:
			}
		},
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

	if selectionErr != nil {
		payload, err := json.Marshal(BridgeControlEvent{Event: BridgeEventError, ErrorCode: classifyBridgeError(selectionErr, BridgeErrorInvalidRequest), Message: selectionErr.Error()})
		if err != nil {
			return err
		}
		if err := sess.SendControl(payload); err != nil {
			return err
		}
		return selectionErr
	}
	// Forward every accepted Unix connection on bridgeSocket over mux streams.
	var acceptWG sync.WaitGroup
	acceptWG.Go(func() {
		serveBridgeAcceptLoop(muxCtx, bridgeLn, sess)
	})

	stopAcceptLoop := func() {
		cancelMux()
		_ = sess.Close()
		cleanupSocket()
		acceptWG.Wait()
	}

	sendEvent := func(ev BridgeControlEvent) {
		if payload, mErr := json.Marshal(ev); mErr == nil {
			_ = sess.SendControl(payload)
		}
	}

	waitBridgeCmd := func(timeout time.Duration) (BridgeControlCommand, bool) {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case cmd := <-cmdCh:
			return cmd, true
		case <-timer.C:
			return BridgeControlCommand{}, false
		case <-sess.Done():
			return BridgeControlCommand{}, false
		case <-muxCtx.Done():
			return BridgeControlCommand{}, false
		}
	}

	targetHubURL := "unix:" + socketPath
	var (
		currentSeq  uint64
		state       *workerconfig.State
		reusedState bool
		unusedKey   bool
	)
	for {
		state, reusedState, unusedKey, err = registration.ensure(muxCtx, env, dataDir, paths, targetHubURL, opts)
		if err != nil {
			if env.AwaitRegistrationRetry && errors.Is(err, ErrRegistrationRequired) {
				sendEvent(BridgeControlEvent{
					Event:         BridgeEventError,
					ErrorCode:     BridgeErrorRegistrationRequired,
					Message:       err.Error(),
					AwaitingRetry: true,
					Seq:           currentSeq,
				})
				cmd, ok := waitBridgeCmd(opts.inBandControlTimeout())
				if !ok || cmd.Command != BridgeCmdRetryRegister {
					stopAcceptLoop()
					return err
				}
				currentSeq = cmd.Seq
				env.applyRegistrationRetry(cmd, state)
				env.AwaitRegistrationRetry = false
				continue
			}
			sendEvent(BridgeControlEvent{
				Event:     BridgeEventError,
				ErrorCode: classifyBridgeError(err, BridgeErrorRegistrationFailed),
				Message:   err.Error(),
				Seq:       currentSeq,
			})
			stopAcceptLoop()
			return err
		}

		sendEvent(BridgeControlEvent{
			Event:                 BridgeEventRegistered,
			WorkerID:              state.WorkerID,
			ReusedState:           reusedState,
			UnusedRegistrationKey: unusedKey,
			Seq:                   currentSeq,
		})

		if env.AwaitRegistrationAck {
			cmd, ok := waitBridgeCmd(opts.inBandControlTimeout())
			if !ok {
				stopAcceptLoop()
				return cmp.Or(muxCtx.Err(), io.EOF)
			}
			if cmd.Command == BridgeCmdRetryRegister {
				currentSeq = cmd.Seq
				env.applyRegistrationRetry(cmd, state)
				env.AwaitRegistrationRetry = false
				continue
			}
			if cmd.Command != BridgeCmdProceed {
				ackErr := fmt.Errorf("unexpected bridge control command %q", cmd.Command)
				sendEvent(BridgeControlEvent{
					Event:     BridgeEventError,
					ErrorCode: BridgeErrorInvalidRequest,
					Message:   ackErr.Error(),
					Seq:       currentSeq,
				})
				stopAcceptLoop()
				return ackErr
			}
		}
		break
	}

	startWorkerAndNotify := func(curEnv BootstrapEnvelope, workerID string, seq uint64) error {
		if startErr := wakeOrSpawnDetachedWorker(muxCtx, curEnv, dataDir, paths, opts); startErr != nil {
			sendEvent(BridgeControlEvent{
				Event:     BridgeEventError,
				ErrorCode: classifyBridgeError(startErr, BridgeErrorWorkerStartFailed),
				Message:   startErr.Error(),
				Seq:       seq,
			})
			stopAcceptLoop()
			return startErr
		}
		sendEvent(BridgeControlEvent{
			Event:    BridgeEventWorkerStarted,
			WorkerID: workerID,
			Seq:      seq,
		})
		return nil
	}

	if err := startWorkerAndNotify(env, state.WorkerID, currentSeq); err != nil {
		return err
	}

	startLivenessMonitor := func(seq uint64) (context.CancelFunc, chan struct{}) {
		livenessCtx, livenessCancel := context.WithCancel(muxCtx)
		livenessDone := make(chan struct{})
		go func() {
			defer close(livenessDone)
			monitorWorkerLiveness(livenessCtx, dataDir, paths, opts.LivenessPollInterval, func(ev BridgeControlEvent) {
				ev.Seq = seq
				sendEvent(ev)
			})
		}()
		return livenessCancel, livenessDone
	}

	// Monitor Worker liveness on a per-run cancelable sub-context so a
	// post-start in-band `retry_register` can cancel and join it BEFORE
	// stopping the stale Worker and clearing credentials.json.
	livenessCancel, livenessDone := startLivenessMonitor(currentSeq)

	// Serve muxed streams and post-start in-band `retry_register` commands
	// until stdin EOF (SSH disconnect), keepalive timeout, or ctx cancellation.
	for {
		select {
		case <-muxCtx.Done():
			livenessCancel()
			<-livenessDone
			stopAcceptLoop()
			return nil
		case cmd := <-cmdCh:
			if cmd.Command != BridgeCmdRetryRegister {
				continue
			}
			livenessCancel()
			<-livenessDone

			currentSeq = cmd.Seq
			env.applyRegistrationRetry(cmd, state)

			newState, newReused, newUnused, retryErr := registration.ensure(muxCtx, env, dataDir, paths, targetHubURL, opts)
			if retryErr != nil {
				sendEvent(BridgeControlEvent{
					Event:     BridgeEventError,
					ErrorCode: classifyBridgeError(retryErr, BridgeErrorRegistrationFailed),
					Message:   retryErr.Error(),
					Seq:       currentSeq,
				})
				stopAcceptLoop()
				return retryErr
			}
			state = newState
			sendEvent(BridgeControlEvent{
				Event:                 BridgeEventRegistered,
				WorkerID:              state.WorkerID,
				ReusedState:           newReused,
				UnusedRegistrationKey: newUnused,
				Seq:                   currentSeq,
			})
			if startErr := startWorkerAndNotify(env, state.WorkerID, currentSeq); startErr != nil {
				return startErr
			}
			livenessCancel, livenessDone = startLivenessMonitor(currentSeq)
		}
	}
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
	var (
		connWG sync.WaitGroup
		mu     sync.Mutex
		closed bool
		conns  = make(map[net.Conn]struct{})
	)
	stopCancel := context.AfterFunc(ctx, func() {
		mu.Lock()
		closed = true
		active := make([]net.Conn, 0, len(conns))
		for c := range conns {
			active = append(active, c)
		}
		mu.Unlock()
		for _, c := range active {
			_ = c.Close()
		}
	})
	defer func() {
		stopCancel()
		connWG.Wait()
	}()

	for {
		rawConn, err := ln.Accept()
		if err != nil {
			return
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			_ = rawConn.Close()
			return
		}
		conns[rawConn] = struct{}{}
		mu.Unlock()

		connWG.Add(1)
		go func(c net.Conn) {
			defer connWG.Done()
			defer func() {
				mu.Lock()
				delete(conns, c)
				mu.Unlock()
				_ = c.Close()
			}()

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

type remoteRegistration struct {
	register     func(context.Context, *hubtransport.Endpoint, workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error)
	releaseReset func()
}

func checkResetWorker(cfg *workerconfig.Config, expected string) error {
	state, err := cfg.LoadState()
	if err != nil {
		return fmt.Errorf("read credentials before registration reset: %w", err)
	}
	if state == nil || state.WorkerID != expected {
		return ErrResetTargetChanged
	}
	return nil
}

// ensure handles registration resets, Hub URL changes, draining Workers
// and recovery or replacement of pending-registration.json. It holds the
// directory lease and operation lock through registration and releases
// both before returning. Confirmed resets lock before socket setup.
func (r *remoteRegistration) ensure(
	ctx context.Context,
	env BootstrapEnvelope,
	dataDir string,
	paths lifecycle.Paths,
	targetHubURL string,
	opts RemoteBridgeOptions,
) (state *workerconfig.State, reusedState bool, unusedRegKey bool, err error) {
	wcfg := &workerconfig.Config{DataDir: dataDir}
	targetHubURL = strings.TrimSpace(targetHubURL)

	// Explicit stale-registration reset: validate registration_key BEFORE
	// stopping any running Worker or clearing credentials.json so a malformed request
	// cannot disrupt a healthy remote Worker.
	if env.automatic && env.ResetStaleRegistration {
		return nil, false, false, ErrWorkerPaused
	}
	if env.ResetStaleRegistration {
		if strings.TrimSpace(env.RegistrationKey) == "" {
			return nil, false, false, errors.New("reset_stale_registration requires a non-empty registration_key")
		}
		release := r.releaseReset
		r.releaseReset = nil
		if release == nil {
			release, err = acquireOperationLockWithRetry(ctx, dataDir)
			if err != nil {
				return nil, false, false, err
			}
		}
		defer release()
		if err := checkPromotionSelection(env, dataDir); err != nil {
			return nil, false, false, err
		}
		if env.ExpectedResetWorkerID != "" {
			if err := checkResetWorker(wcfg, env.ExpectedResetWorkerID); err != nil {
				return nil, false, false, err
			}
		}
		stopCtx, stopCancel := context.WithTimeout(ctx, opts.StopTimeout)
		_, stopErr := lifecycle.Stop(stopCtx, lifecycle.RoleWorker, dataDir)
		stopCancel()
		if stopErr != nil {
			return nil, false, false, fmt.Errorf("stop worker before stale registration reset: %w", stopErr)
		}
		owner := lifecycle.NewDirectoryOwner(lifecycle.RoleWorker, dataDir)
		lease, err := lifecycle.AcquireDirectory(owner, lifecycle.RoleWorker, dataDir)
		if err != nil {
			return nil, false, false, err
		}
		defer func() { _ = lease.Close() }()
		if env.ExpectedResetWorkerID != "" {
			if err := checkResetWorker(wcfg, env.ExpectedResetWorkerID); err != nil {
				return nil, false, false, err
			}
		}
		if marker, err := readPause(dataDir); err != nil {
			return nil, false, false, err
		} else if marker != nil {
			if env.ExpectedResetWorkerID == "" || marker.WorkerID != env.ExpectedResetWorkerID {
				return nil, false, false, ErrWorkerPaused
			}
			if err := clearPause(dataDir, marker.WorkerID, marker.AttemptID); err != nil {
				return nil, false, false, err
			}
		}
		if err := workerconfig.ClearRegistration(wcfg); err != nil {
			return nil, false, false, fmt.Errorf("clear stale registration: %w", err)
		}
	} else {
		releaseLocks, reused, err := acquireStateLocks(ctx, wcfg, dataDir, paths, targetHubURL, opts.StopTimeout, env)
		if err != nil {
			return nil, false, false, err
		}
		if reused != nil {
			return reused, true, true, nil
		}
		defer releaseLocks()
	}

	endpoint, err := hubtransport.New(targetHubURL)
	if err != nil {
		return nil, false, false, fmt.Errorf("build hub endpoint %q: %w", targetHubURL, err)
	}
	defer endpoint.CloseIdleConnections()

	regKey := strings.TrimSpace(env.RegistrationKey)
	res, err := workerhub.EnsureDurableRegistration(ctx, workerhub.DurableRegistrationOptions{
		Config:       wcfg,
		Endpoint:     endpoint,
		TargetHubURL: targetHubURL,
		OnExistingStateHubMismatch: func(*workerconfig.State) (workerhub.ExistingStateMismatchAction, error) {
			return workerhub.ExistingStateMismatchUpdateURL, nil
		},
		ValidatePending: func(*workerconfig.PendingRegistration) error {
			// Bridge socket paths vary across SSH sessions, so pending records
			// are recovered against the current session's targetHubURL.
			return nil
		},
		RemovePendingOnRefusal: workerhub.IsReplaceablePendingRefusal,
		AcquireKey: func(context.Context) (string, error) {
			if regKey == "" {
				return "", ErrRegistrationRequired
			}
			return regKey, nil
		},
		Register: r.register,
	})
	if err != nil {
		return nil, false, false, err
	}
	reusedState = res.Outcome == workerhub.DurableOutcomeReusedState || res.Outcome == workerhub.DurableOutcomeFinishedCleanup
	return res.State, reusedState, res.UnusedSuppliedKey, nil
}

func stopRunningWorkerIfHeld(ctx context.Context, dataDir string, paths lifecycle.Paths, stopTimeout time.Duration) {
	if held, probeErr := lifecycle.ProbeRuntimeLock(paths); probeErr == nil && held {
		stopCtx, stopCancel := context.WithTimeout(ctx, stopTimeout)
		_, _ = lifecycle.Stop(stopCtx, lifecycle.RoleWorker, dataDir)
		_ = lifecycle.WaitForRuntimeRelease(stopCtx, paths)
		stopCancel()
	}
}

// acquireStateLocks checks for a peer registration before each attempt.
// Always take the operation lock before the directory lease and release
// it before waiting for a busy directory.
func acquireStateLocks(
	ctx context.Context,
	wcfg *workerconfig.Config,
	dataDir string,
	paths lifecycle.Paths,
	targetHubURL string,
	stopTimeout time.Duration,
	env BootstrapEnvelope,
) (release func(), reused *workerconfig.State, err error) {
	owner := lifecycle.NewDirectoryOwner(lifecycle.RoleWorker, dataDir)
	bo := backoffutil.NewBackoff(25*time.Millisecond, 500*time.Millisecond, 0)

	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		// Reuse matching credentials without contending with the running Worker.
		existing, loadErr := wcfg.LoadState()
		if loadErr != nil {
			return nil, nil, fmt.Errorf("load credentials.json: %w", loadErr)
		}
		if !env.automatic && env.PromotionIdentity == "" && existing != nil && existing.Registered() && huburl.Same(existing.HubURL, targetHubURL) {
			return nil, existing, nil
		}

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

		if err := checkPromotionSelection(env, dataDir); err != nil {
			opRelease()
			return nil, nil, err
		}
		// A peer may have registered between the first read and the lock.
		// Recheck before stopping a Worker that now has usable credentials.
		peer, loadErr := wcfg.LoadState()
		if loadErr != nil {
			opRelease()
			return nil, nil, fmt.Errorf("load credentials.json: %w", loadErr)
		}
		if env.automatic {
			// A fresh target may finish pending registration or request a key.
			// Never replace a previously linked Worker on an unattended attempt.
			if env.AutomaticWorkerID != "" && (peer == nil || peer.WorkerID != env.AutomaticWorkerID) {
				opRelease()
				return nil, nil, ErrHostChanged
			}
			if peer != nil {
				if _, err := peer.UsableKeypair(); err != nil {
					opRelease()
					return nil, nil, err
				}
			}
		}
		if peer != nil && peer.Registered() && huburl.Same(peer.HubURL, targetHubURL) {
			opRelease()
			return nil, peer, nil
		}
		if !env.automatic || peer != nil {
			stopRunningWorkerIfHeld(ctx, dataDir, paths, stopTimeout)
		}
		lease, leaseErr := lifecycle.AcquireDirectory(owner, lifecycle.RoleWorker, dataDir)
		if leaseErr != nil {
			opRelease()
			if errors.Is(leaseErr, lifecycle.ErrDirectoryInUse) {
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
// lock and spawns a fresh detached Worker. The bridge confirms readiness
// through its authenticated endpoint even when stdin closes during startup.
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
	if err := checkPromotionSelection(env, dataDir); err != nil {
		return err
	}
	candidate, err := reviewedPromotion(env, dataDir)
	if err != nil {
		return err
	}
	if candidate != nil {
		defer func() { _ = candidate.Close() }()
	}
	marker, err := readPause(dataDir)
	if err != nil {
		return err
	}
	if marker != nil {
		state, err := (&workerconfig.Config{DataDir: dataDir}).UsableRegistration()
		if err != nil || state.WorkerID != marker.WorkerID {
			return ErrWorkerPaused
		}
	}

	cleanedName := validate.CleanName(env.WorkerName)
	if env.RestartWorker {
		stopCtx, stopCancel := context.WithTimeout(ctx, opts.StopTimeout)
		_, stopErr := lifecycle.Stop(stopCtx, lifecycle.RoleWorker, dataDir)
		stopCancel()
		if stopErr != nil {
			return fmt.Errorf("stop running worker for restart: %w", stopErr)
		}
	} else {
		reconnected, recErr := lifecycle.ReconnectWithOptions(ctx, lifecycle.RoleWorker, dataDir, lifecycle.ReconnectOptions{
			DisplayName: cleanedName,
		})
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
			if marker != nil {
				return clearPause(dataDir, marker.WorkerID, marker.AttemptID)
			}
			return nil
		}
	}

	if err := checkPromotionSelection(env, dataDir); err != nil {
		return err
	}
	if candidate != nil {
		info, err := candidate.Stat()
		if err != nil || !sameSelectedFile(info, candidate.Name()) {
			return ErrHostChanged
		}
		opts.Executable = candidate.Name()
	}
	if _, err = spawnDetachedWorker(ctx, env, dataDir, opts, nil); err != nil {
		return err
	}
	if candidate != nil {
		if err := promoteUpdatedWorker(candidate, promotionPath(dataDir, env.HubKey)); err != nil {
			return err
		}
	}
	if marker != nil {
		return clearPause(dataDir, marker.WorkerID, marker.AttemptID)
	}
	return nil
}

func spawnDetachedWorker(ctx context.Context, env BootstrapEnvelope, dataDir string, opts RemoteBridgeOptions, replacement *replacementLaunch) (string, error) {
	stateDir, err := accountpaths.StateDirForDataDir(dataDir)
	if err != nil {
		return "", fmt.Errorf("resolve remote worker state directory: %w", err)
	}
	if err := atomicfile.MkdirAllPrivate(stateDir); err != nil {
		return "", fmt.Errorf("create remote worker state directory: %w", err)
	}

	// Ensure isolated worker.yaml exists so the spawned Worker never reads an
	// unrelated ~/.config/leapmux/worker/worker.yaml.
	workerConfigPath := filepath.Join(stateDir, "worker.yaml")
	if _, statErr := os.Stat(workerConfigPath); replacement == nil && errors.Is(statErr, os.ErrNotExist) {
		if writeErr := atomicfile.WriteFile(workerConfigPath, []byte("{}\n"), 0o600); writeErr != nil {
			return "", fmt.Errorf("write isolated worker.yaml: %w", writeErr)
		}
	}

	// Sync the gateway-managed display name into worker.db before spawning so
	// offline renames and SshHostDialog/CLI updates override any stale persisted
	// name from an earlier online RenameWorker call.
	if cleanedName := validate.CleanName(env.WorkerName); replacement == nil && cleanedName != "" {
		dbPath := (&workerconfig.Config{DataDir: dataDir}).DBPath()
		if err := workerdb.SaveDisplayName(ctx, dbPath, cleanedName); err != nil {
			return "", fmt.Errorf("persist ssh worker display name: %w", err)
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
				return "", fmt.Errorf("resolve current executable: %w", exeErr)
			}
		}
		args := defaultRemoteWorkerArgs(dataDir, env.EncryptionMode, workerConfigPath, env.WorkerName)
		cmd = exec.Command(exe, args...)
	}

	// This Worker loses its route and data directory when the bridge session ends.
	// A durable setup receipt therefore cannot be recovered through this registration.
	ephemeralSetup := "0"
	if env.Ephemeral {
		ephemeralSetup = "1"
	}
	cmd.Env = append(cmd.Environ(), EphemeralSetupEnv+"="+ephemeralSetup, SshManagedEnv+"=1")
	if replacement != nil {
		cmd.Env = append(cmd.Env, RestartOperationEnv+"="+replacement.operation)
	}
	logPath := filepath.Join(stateDir, "worker.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", fmt.Errorf("open worker.log: %w", err)
	}
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	procutil.DetachFromTerminal(cmd)

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return "", fmt.Errorf("spawn detached worker: %w", err)
	}
	_ = logFile.Close()

	// Wait for the spawned PID to report ProcessRunning on its authenticated
	// endpoint. The startup context survives stdin EOF while the child publishes
	// its token, record and status endpoint.
	if replacement == nil {
		return "", waitForSpawnedWorkerReady(cmd, dataDir, opts.StartupObserveTimeout, env.Ephemeral)
	}
	var id string
	err = observeSpawnedWorker(cmd, opts.StartupObserveTimeout, false, func(ctx context.Context, pid int) (bool, error) {
		status, err := lifecycle.Observe(ctx, dataDir)
		if err != nil || !matchesWorker(status, replacement.state, pid) || *status.Attempt.ID == replacement.previous {
			return false, err
		}
		current, err := (&workerconfig.Config{DataDir: dataDir}).UsableRegistration()
		if err != nil || !reflect.DeepEqual(current, replacement.state) {
			return false, ErrHostChanged
		}
		id = *status.Attempt.ID
		return true, nil
	})
	return id, err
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

func waitForSpawnedWorkerReady(cmd *exec.Cmd, dataDir string, timeout time.Duration, killOnTimeout bool) error {
	return observeSpawnedWorker(cmd, timeout, killOnTimeout, func(ctx context.Context, pid int) (bool, error) {
		return lifecycle.ProcessReportsRunning(ctx, dataDir, pid)
	})
}

func observeSpawnedWorker(cmd *exec.Cmd, timeout time.Duration, killOnTimeout bool, ready func(context.Context, int) (bool, error)) error {
	startupCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	exitedCh := make(chan error, 1)
	go func() {
		exitedCh <- cmd.Wait()
	}()

	retry, err := backoffutil.NewRetry(25*time.Millisecond, 500*time.Millisecond, 2, 0, 0)
	if err != nil {
		return err
	}

	pid := cmd.Process.Pid
	killAndReap := func() {
		if !killOnTimeout {
			return
		}
		_ = cmd.Process.Kill()
		// Drain cmd.Wait() so the killed child is reaped; the SIGKILL exit error is expected.
		if waitErr := <-exitedCh; waitErr != nil {
			_ = waitErr
		}
	}

	for {
		running, obsErr := ready(startupCtx, pid)
		if running {
			return nil
		}
		// Keep polling across ErrUnresponsive and transient startup states;
		// only surface a fatal exit or timeout.
		if obsErr != nil && !errors.Is(obsErr, lifecycle.ErrUnresponsive) && !errors.Is(obsErr, os.ErrNotExist) {
			if startupCtx.Err() != nil {
				killAndReap()
				if errors.Is(obsErr, context.DeadlineExceeded) {
					return fmt.Errorf("worker did not reach ProcessRunning within %s: %w", timeout, obsErr)
				}
				return fmt.Errorf("worker did not reach ProcessRunning within %s: %w (%v)", timeout, startupCtx.Err(), obsErr)
			}
		}

		delay, _ := retry.Peek()
		retry.Commit()
		timer := time.NewTimer(delay)
		select {
		case waitErr := <-exitedCh:
			timer.Stop()
			if waitErr != nil {
				return fmt.Errorf("detached worker exited during startup: %w", waitErr)
			}
			return errors.New("detached worker exited cleanly during startup before reaching ProcessRunning")
		case <-startupCtx.Done():
			timer.Stop()
			killAndReap()
			return fmt.Errorf("timed out waiting %s for detached worker (pid %d) to reach ProcessRunning: %w", timeout, pid, context.DeadlineExceeded)
		case <-timer.C:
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
				busy, err := lifecycle.ProbeLockAt(paths.OperationLock)
				if err != nil || busy {
					continue
				}
				if running, err := lifecycle.ProbeRuntimeLock(paths); err != nil || running {
					continue
				}
				reason := BridgeExitReasonExited
				if _, statErr := os.Stat(wcfg.StatePath()); errors.Is(statErr, os.ErrNotExist) {
					reason = BridgeExitReasonWorkerDeleted
				}
				emit(BridgeControlEvent{
					Event:  BridgeEventWorkerExited,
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

// EphemeralSetupEnv identifies a bridge-owned registration with a session lifetime.
const EphemeralSetupEnv = "LEAPMUX_SSH_EPHEMERAL_WORKER"

// SshManagedEnv identifies a remote Worker process spawned by `_ssh-bridge`.
const SshManagedEnv = "LEAPMUX_SSH_MANAGED_WORKER"
