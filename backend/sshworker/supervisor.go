package sshworker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/util/ctxutil"
)

const (
	// ReconnectBackoffTimerTag tags the quartz timer used between unexpected
	// SSH bridge reconnect attempts so tests can drive backoff deterministically.
	ReconnectBackoffTimerTag = "sshworker.reconnect_backoff"

	// DefaultReconnectInitialDelay is the initial delay before the first
	// automatic reconnect after an unexpected SSH bridge drop.
	DefaultReconnectInitialDelay = 1 * time.Second

	// DefaultReconnectMaxDelay caps exponential reconnect backoff.
	DefaultReconnectMaxDelay = 60 * time.Second

	// DefaultEphemeralStopTimeout limits graceful stdin-EOF shutdown of an
	// ephemeral `_ssh-bridge` before escalating to SIGKILL.
	DefaultEphemeralStopTimeout = 35 * time.Second

	// DefaultPersistentCloseTimeout limits graceful stdin-EOF shutdown of a
	// persistent `_ssh-bridge` before escalating to SIGKILL.
	DefaultPersistentCloseTimeout = 5 * time.Second

	// DefaultEncryptionMode is used when SupervisorConfig.EncryptionMode is empty.
	DefaultEncryptionMode = "post-quantum"
)

// ErrSupervisorDraining is returned when a new Connect or Reconnect is
// requested after BeginDrain or Shutdown has started.
var ErrSupervisorDraining = errors.New("ssh supervisor is draining")

// HostSpec describes one SSH host supervised by Supervisor.
type HostSpec struct {
	ID          string
	OwnerUserID string
	Config      *leapmuxv1.SshHostConfig
	WorkerID    string

	// OverrideBinaryPath is an optional process-local custom binary path
	// (LEAPMUX_SSH_WORKER_BINARY or CLI --worker-binary). It is never persisted
	// in the database or accepted from RPC configs.
	OverrideBinaryPath string

	// DirectHubURL is dialed directly by the remote Worker when TransportMode
	// resolves to "direct".
	DirectHubURL string

	// EphemeralRunID, when non-empty, runs the remote Worker inside an isolated
	// ephemeral/<EphemeralRunID> directory and tears down the Worker and temp
	// directory automatically when the SSH bridge closes.
	EphemeralRunID string
}

// RegistrationCallbacks integrates Supervisor with either an in-process Hub or
// a remote Hub without coupling package sshworker to package hub.
type RegistrationCallbacks interface {
	// MintRegistrationKey creates a single-use Worker registration key for
	// ownerUserID. Returns keyID (for revocation if unused) and keySecret.
	MintRegistrationKey(ctx context.Context, ownerUserID, name string) (keyID, keySecret string, err error)

	// RevokeRegistrationKey revokes an unused registration key after the remote
	// host reused existing state.json or recovered pending-registration.json.
	RevokeRegistrationKey(ctx context.Context, ownerUserID, keyID string) error

	// CheckWorkerExists reports whether workerID exists, is non-deleted, is
	// owned by ownerUserID, and is not linked to a different SSH host than
	// sshHostID.
	CheckWorkerExists(ctx context.Context, ownerUserID, sshHostID, workerID string) (bool, error)

	// SetWorkerID persists the link between sshHostID and workerID.
	SetWorkerID(ctx context.Context, ownerUserID, sshHostID, workerID string) error

	// WaitWorkerOnline waits until workerID has an active Worker channel to the
	// Hub or ctx ends. May return nil immediately when online checking is not
	// applicable.
	WaitWorkerOnline(ctx context.Context, ownerUserID, workerID string) error
}

// SupervisorConfig configures a Supervisor instance.
type SupervisorConfig struct {
	Runner          *Runner
	BinaryProvider  *BinaryProvider
	LocalBinaryPath string
	Version         string
	Commit          string
	EncryptionMode  string

	// Bridge proxy upstream: supply either DialPipe (in-process Hub) or
	// Endpoint (remote Hub).
	DialPipe func(ctx context.Context) (net.Conn, error)
	Endpoint *hubtransport.Endpoint

	// Callbacks wires registration key mint/revoke, Worker validation,
	// WorkerID persistence, and online readiness waiting. Optional when the
	// caller supplies RegistrationKey per Connect call (Worker-hosted mode).
	Callbacks RegistrationCallbacks

	// PersistWorkerID persists the link between sshHostID and workerID after
	// registration or reuse. When non-nil, Supervisor calls it instead of
	// Callbacks.SetWorkerID, allowing Worker-hosted callers to omit Callbacks.
	PersistWorkerID func(ctx context.Context, ownerUserID, sshHostID, workerID string) error

	// OnStatusChange fires whenever a host's status or linked WorkerID changes.
	// The status argument is always a freshly cloned snapshot.
	OnStatusChange func(ownerUserID, sshHostID, workerID string, status *leapmuxv1.SshHostStatus, lastConnectedAtMs int64)

	// Clock overrides real time for deterministic reconnect backoff tests.
	Clock quartz.Clock

	// RandFloat64 overrides jitter randomness in [0, 1) for deterministic tests.
	RandFloat64 func() float64

	// EphemeralStopTimeout caps graceful stdin-EOF teardown of ephemeral
	// bridges before escalating to SIGKILL. Defaults to DefaultEphemeralStopTimeout.
	EphemeralStopTimeout time.Duration

	// RemoteCommandBuilder overrides how the remote `_ssh-bridge` shell command
	// is formatted from the resolved remote binary path.
	RemoteCommandBuilder func(remoteBinPath string) string
}

// ConnectOptions controls one Connect or Reconnect call.
type ConnectOptions struct {
	TrustHostKey               bool
	ExpectedHostKeyFingerprint string
	WaitOnline                 bool
	// WaitBootstrapped waits until the remote Worker finishes bootstrap and
	// registration (reporting its worker_id) without requiring Hub callbacks.
	WaitBootstrapped bool
	// RegistrationKey is an optional client-supplied one-time Hub registration
	// key passed straight to `_ssh-bridge` when Callbacks is nil.
	RegistrationKey string
	// ResetStaleRegistration asks `_ssh-bridge` to stop a stale remote Worker,
	// clear state.json, and register fresh using RegistrationKey.
	ResetStaleRegistration bool
	// Async schedules the connect attempt on the supervisor's background
	// lifecycle context and returns immediately with CONNECTING state.
	Async bool
}

// ConnectResult is the snapshot returned by Connect and Reconnect.
type ConnectResult struct {
	WorkerID          string
	Status            *leapmuxv1.SshHostStatus
	LastConnectedAtMs int64
}

type connectAttempt struct {
	done                       chan struct{}
	cancel                     context.CancelFunc
	async                      bool
	waitedOnline               bool
	hasRegistrationKey         bool
	registrationKey            string
	resetStaleRegistration     bool
	trustHostKey               bool
	expectedHostKeyFingerprint string
	superseded                 bool
	waiters                    int
	err                        error
}

type liveBridge struct {
	proc      *BridgeProcess
	sess      *mux.Session
	proxy     *BridgeProxy
	proxyDone chan struct{}
	controlCh chan BridgeControlEvent
	ephemeral bool

	closeOnce sync.Once
}

func (b *liveBridge) close(timeout time.Duration) {
	b.closeOnce.Do(func() {
		if b.sess != nil {
			_ = b.sess.Close()
		}
		// Close stdin so remote `_ssh-bridge` observes EOF and runs clean
		// teardown (such as stopping an ephemeral Worker and deleting its temp
		// directory). Wait for mux.Session (reading proc.StdoutPipe) to finish
		// BEFORE calling proc.Wait() / Cmd.Wait() so os/exec never closes
		// StdoutPipe/StderrPipe while readers are still draining.
		if b.proc != nil && b.proc.Stdin != nil {
			_ = b.proc.Stdin.Close()
		}
		if b.proxy != nil {
			_ = b.proxy.Close()
		}
		if b.proxyDone != nil {
			<-b.proxyDone
		}
		if b.sess != nil {
			sessDone := make(chan struct{})
			go func() {
				defer close(sessDone)
				b.sess.Wait()
			}()
			if b.proc != nil && timeout > 0 {
				timer := time.NewTimer(timeout)
				select {
				case <-sessDone:
					timer.Stop()
				case <-timer.C:
					_ = b.proc.Close()
					<-sessDone
				}
			} else {
				if b.proc != nil {
					_ = b.proc.Close()
				}
				<-sessDone
			}
		}
		if b.proc != nil {
			_ = b.proc.GracefulClose(timeout)
		}
	})
}

type managedHost struct {
	spec              HostSpec
	status            *leapmuxv1.SshHostStatus
	lastConnectedAtMs int64

	activeAttempt *connectAttempt
	live          *liveBridge
	loopCancel    context.CancelFunc
	loopDone      chan struct{}

	lastProgressNotify  time.Time
	lastProgressPercent int32
	lastProgressStage   leapmuxv1.SshHostStage

	explicitDisconnect bool
	workerDeleted      bool
	generation         uint64
}

// Supervisor manages SSH host probing, binary provisioning, Worker
// registration, stdio bridge proxies, and automatic reconnection.
type Supervisor struct {
	runner               *Runner
	binaryProvider       *BinaryProvider
	localBinaryPath      string
	version              string
	commit               string
	encryptionMode       string
	dialPipe             func(ctx context.Context) (net.Conn, error)
	endpoint             *hubtransport.Endpoint
	callbacks            RegistrationCallbacks
	persistWorkerID      func(ctx context.Context, ownerUserID, sshHostID, workerID string) error
	onStatusChange       func(ownerUserID, sshHostID, workerID string, status *leapmuxv1.SshHostStatus, lastConnectedAtMs int64)
	clock                quartz.Clock
	randFloat64          func() float64
	ephemeralStopTimeout time.Duration
	remoteCmdBuilder     func(remoteBinPath string) string

	baseCtx    context.Context
	baseCancel context.CancelFunc

	drainOnce sync.Once
	drainCh   chan struct{}

	mu       sync.Mutex
	draining bool
	shutdown bool
	hosts    map[string]*managedHost

	wg sync.WaitGroup
}

// NewSupervisor creates a Supervisor from cfg.
func NewSupervisor(cfg SupervisorConfig) (*Supervisor, error) {
	runner := cfg.Runner
	if runner == nil {
		runner = &Runner{}
	}
	if cfg.DialPipe != nil && cfg.Endpoint != nil {
		return nil, errors.New("ssh supervisor: set either DialPipe or Endpoint, not both")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = quartz.NewReal()
	}
	rng := cfg.RandFloat64
	if rng == nil {
		rng = rand.Float64
	}
	encMode := cfg.EncryptionMode
	if encMode == "" {
		encMode = DefaultEncryptionMode
	}
	ephemTimeout := cfg.EphemeralStopTimeout
	if ephemTimeout <= 0 {
		ephemTimeout = DefaultEphemeralStopTimeout
	}
	provider := cfg.BinaryProvider
	cmdBuilder := cfg.RemoteCommandBuilder
	if cmdBuilder == nil {
		cmdBuilder = func(remoteBinPath string) string {
			return shellquote.ForOS("linux").Arg(remoteBinPath) + " _ssh-bridge"
		}
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Supervisor{
		runner:               runner,
		binaryProvider:       provider,
		localBinaryPath:      cfg.LocalBinaryPath,
		version:              cfg.Version,
		commit:               cfg.Commit,
		encryptionMode:       encMode,
		dialPipe:             cfg.DialPipe,
		endpoint:             cfg.Endpoint,
		callbacks:            cfg.Callbacks,
		persistWorkerID:      cfg.PersistWorkerID,
		onStatusChange:       cfg.OnStatusChange,
		clock:                clk,
		randFloat64:          rng,
		ephemeralStopTimeout: ephemTimeout,
		remoteCmdBuilder:     cmdBuilder,
		baseCtx:              baseCtx,
		baseCancel:           baseCancel,
		drainCh:              make(chan struct{}),
		hosts:                make(map[string]*managedHost),
	}, nil
}

// Status returns a cloned snapshot of the host's live SshHostStatus.
func (s *Supervisor) Status(sshHostID string) *leapmuxv1.SshHostStatus {
	_, st, _ := s.Snapshot(sshHostID)
	return st
}

// Snapshot returns the host's linked WorkerID, cloned SshHostStatus, and last
// connected timestamp in epoch milliseconds.
func (s *Supervisor) Snapshot(sshHostID string) (string, *leapmuxv1.SshHostStatus, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.hosts[sshHostID]
	if !ok {
		return "", &leapmuxv1.SshHostStatus{
			State:      leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			Generation: 0,
		}, 0
	}
	return h.spec.WorkerID, snapshotStatusLocked(h), h.lastConnectedAtMs
}

// snapshotStatusLocked clones h.status and stamps the host's current generation
// so every status returned or broadcast carries its exact attempt generation.
func snapshotStatusLocked(h *managedHost) *leapmuxv1.SshHostStatus {
	st := cloneStatus(h.status)
	st.Generation = h.generation
	return st
}

// Connect connects (or joins an active connect attempt for) spec.
// Concurrent Connect calls for the same spec.ID share one single-flight attempt,
// unless an incoming caller supplies stronger credentials or directives
// (RegistrationKey over a keyless attempt, ResetStaleRegistration, or
// TrustHostKey), in which case the active attempt is superseded cleanly.
func (s *Supervisor) Connect(ctx context.Context, spec HostSpec, opts ConnectOptions) (ConnectResult, error) {
	if spec.ID == "" {
		return ConnectResult{}, errors.New("ssh supervisor: host ID is required")
	}
	if err := ValidateConfig(spec.Config); err != nil {
		return ConnectResult{}, err
	}
	trimmedRegKey := strings.TrimSpace(opts.RegistrationKey)
	if opts.ResetStaleRegistration && trimmedRegKey == "" && s.callbacks == nil {
		return ConnectResult{}, errors.New("ssh supervisor: reset_stale_registration requires a non-empty registration_key")
	}

	var (
		supersedeGen uint64
		waitedHost   *managedHost
	)

	// abortAfterSupersedeLocked transitions h out of CONNECTING if this caller
	// superseded a prior attempt (leaving h.generation == supersedeGen) and
	// aborts before launching its replacement attempt. Looks up s.hosts[spec.ID]
	// directly so a concurrently Remove()d host is never recreated. Expects
	// s.mu held; unlocks s.mu before notifying.
	abortAfterSupersedeLocked := func(abortErr error) {
		if supersedeGen == 0 {
			s.mu.Unlock()
			return
		}
		cur, ok := s.hosts[spec.ID]
		if !ok || cur.generation != supersedeGen || cur.explicitDisconnect {
			s.mu.Unlock()
			return
		}
		var notifySt *leapmuxv1.SshHostStatus
		if errors.Is(abortErr, ErrSupervisorDraining) || s.draining || s.shutdown {
			cur.status = &leapmuxv1.SshHostStatus{
				State:      leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
				Generation: cur.generation,
			}
			notifySt = snapshotStatusLocked(cur)
		} else {
			applyErrorStatusLocked(cur, abortErr)
			notifySt = snapshotStatusLocked(cur)
		}
		ownerID := cur.spec.OwnerUserID
		hostID := cur.spec.ID
		wID := cur.spec.WorkerID
		lastMs := cur.lastConnectedAtMs
		s.mu.Unlock()
		s.notifyStatus(ownerID, hostID, wID, notifySt, lastMs)
	}

	s.mu.Lock()
	for {
		if s.draining || s.shutdown {
			abortAfterSupersedeLocked(ErrSupervisorDraining)
			return ConnectResult{}, ErrSupervisorDraining
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			abortAfterSupersedeLocked(ctxErr)
			wID, st, lastMs := s.Snapshot(spec.ID)
			return ConnectResult{WorkerID: wID, Status: st, LastConnectedAtMs: lastMs}, ctxErr
		}
		if waitedHost != nil {
			cur, ok := s.hosts[spec.ID]
			if !ok || cur != waitedHost || cur.explicitDisconnect {
				s.mu.Unlock()
				wID, st, lastMs := s.Snapshot(spec.ID)
				return ConnectResult{WorkerID: wID, Status: st, LastConnectedAtMs: lastMs}, errors.New("ssh supervisor: host disconnected or removed during connect")
			}
		}

		h := s.getOrCreateHostLocked(spec)

		// Already connected with an active bridge (or direct mode already
		// connected): return immediately unless ResetStaleRegistration asks to
		// tear down and re-register fresh.
		if h.status.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED && h.activeAttempt == nil && !opts.ResetStaleRegistration {
			workerID := h.spec.WorkerID
			snap := ConnectResult{
				WorkerID:          workerID,
				Status:            snapshotStatusLocked(h),
				LastConnectedAtMs: h.lastConnectedAtMs,
			}
			s.mu.Unlock()
			if opts.WaitOnline && s.callbacks != nil && workerID != "" {
				if err := s.callbacks.WaitWorkerOnline(ctx, spec.OwnerUserID, workerID); err != nil {
					return snap, err
				}
			}
			return snap, nil
		}

		// Single-flight: handle an already running connect attempt for this host.
		if existing := h.activeAttempt; existing != nil {
			if existing.superseded {
				// Never join a dying superseded attempt: wait for it to finish
				// unwinding (or ctx.Done / BeginDrain) and re-evaluate in the
				// admission loop without incrementing h.generation again.
				waitedHost = h
				s.mu.Unlock()
				select {
				case <-existing.done:
				case <-ctx.Done():
				case <-s.drainCh:
				}
				s.mu.Lock()
				continue
			}

			shouldSupersede := (trimmedRegKey != "" && !existing.hasRegistrationKey) ||
				(opts.ResetStaleRegistration && (!existing.resetStaleRegistration || (trimmedRegKey != "" && trimmedRegKey != existing.registrationKey))) ||
				(opts.TrustHostKey && (!existing.trustHostKey || opts.ExpectedHostKeyFingerprint != existing.expectedHostKeyFingerprint))
			if shouldSupersede {
				existing.superseded = true
				h.generation++
				supersedeGen = h.generation
				waitedHost = h
				s.mu.Unlock()
				existing.cancel()
				select {
				case <-existing.done:
				case <-ctx.Done():
				case <-s.drainCh:
				}
				s.mu.Lock()
				continue
			}

			if opts.Async {
				existing.async = true
			} else {
				existing.waiters++
			}
			snap := ConnectResult{
				WorkerID:          h.spec.WorkerID,
				Status:            snapshotStatusLocked(h),
				LastConnectedAtMs: h.lastConnectedAtMs,
			}
			s.mu.Unlock()
			if opts.Async {
				return snap, nil
			}
			select {
			case <-existing.done:
				s.mu.Lock()
				wasSuperseded := existing.superseded
				if wasSuperseded {
					// Another caller superseded the attempt we joined; stay
					// locked and re-evaluate in the admission loop so we join
					// the replacement attempt cleanly.
					waitedHost = h
					continue
				}
				s.mu.Unlock()
				wID, st, lastMs := s.Snapshot(spec.ID)
				res := ConnectResult{WorkerID: wID, Status: st, LastConnectedAtMs: lastMs}
				if existing.err != nil {
					return res, existing.err
				}
				if opts.WaitOnline && !existing.waitedOnline && s.callbacks != nil && wID != "" {
					if err := s.callbacks.WaitWorkerOnline(ctx, spec.OwnerUserID, wID); err != nil {
						return res, err
					}
				}
				return res, nil
			case <-ctx.Done():
				s.releaseAttemptWaiter(existing)
				return snap, ctx.Err()
			}
		}

		// Stop any prior reconnect loop or live bridge before starting this
		// Connect, while reserving activeAttempt atomically so concurrent
		// callers join us.
		prevLoopCancel := h.loopCancel
		prevLoopDone := h.loopDone
		prevLive := h.live
		h.loopCancel = nil
		h.loopDone = nil
		h.live = nil
		h.explicitDisconnect = false
		h.workerDeleted = false
		h.generation++
		gen := h.generation
		// Once this caller launches its own replacement attempt, the attempt
		// goroutine owns transitioning h.status out of CONNECTING.
		supersedeGen = 0

		attemptCtx, attemptCancel := ctxutil.WithLinkedCancel(context.WithoutCancel(ctx), s.baseCtx)
		waitOnline := opts.WaitOnline || opts.Async

		attempt := &connectAttempt{
			done:                       make(chan struct{}),
			cancel:                     attemptCancel,
			async:                      opts.Async,
			waitedOnline:               waitOnline,
			hasRegistrationKey:         trimmedRegKey != "",
			registrationKey:            trimmedRegKey,
			resetStaleRegistration:     opts.ResetStaleRegistration,
			trustHostKey:               opts.TrustHostKey,
			expectedHostKeyFingerprint: opts.ExpectedHostKeyFingerprint,
		}
		if !opts.Async {
			attempt.waiters = 1
		}
		h.activeAttempt = attempt
		h.status = &leapmuxv1.SshHostStatus{
			State:           leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING,
			Stage:           leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING,
			ProgressPercent: -1,
			Generation:      gen,
		}
		initialSnap := ConnectResult{
			WorkerID:          h.spec.WorkerID,
			Status:            snapshotStatusLocked(h),
			LastConnectedAtMs: h.lastConnectedAtMs,
		}
		specCopy := cloneHostSpec(h.spec)
		s.wg.Add(1)
		s.mu.Unlock()

		s.notifyStatus(specCopy.OwnerUserID, specCopy.ID, initialSnap.WorkerID, initialSnap.Status, initialSnap.LastConnectedAtMs)

		go func() {
			defer s.wg.Done()
			defer attemptCancel()
			defer close(attempt.done)

			if prevLoopCancel != nil {
				prevLoopCancel()
			}
			if prevLive != nil {
				prevLive.close(s.closeTimeoutFor(prevLive.ephemeral))
			}
			if prevLoopDone != nil {
				<-prevLoopDone
			}

			workerID, bridge, err := s.runConnectAttempt(attemptCtx, specCopy, gen, opts, waitOnline)
			attempt.err = err

			s.mu.Lock()
			if h.activeAttempt == attempt {
				h.activeAttempt = nil
			}
			if err != nil {
				if bridge != nil {
					s.mu.Unlock()
					bridge.close(s.closeTimeoutFor(bridge.ephemeral))
					s.mu.Lock()
				}
				// Only write ERROR status if this generation is still current and
				// the host was not explicitly disconnected.
				if h.generation == gen && !h.explicitDisconnect {
					applyErrorStatusLocked(h, err)
					notifySt := snapshotStatusLocked(h)
					wID := h.spec.WorkerID
					lastMs := h.lastConnectedAtMs
					s.mu.Unlock()
					s.notifyStatus(specCopy.OwnerUserID, specCopy.ID, wID, notifySt, lastMs)
					return
				}
				s.mu.Unlock()
				return
			}

			// Check staleness BEFORE mutating h.spec.WorkerID or h.lastConnectedAtMs
			// so a racing superseded completion never leaks stale metadata onto h.
			if h.generation != gen || h.explicitDisconnect || s.shutdown {
				s.mu.Unlock()
				if bridge != nil {
					bridge.close(s.closeTimeoutFor(bridge.ephemeral))
				}
				return
			}

			if workerID != "" {
				h.spec.WorkerID = workerID
			}
			nowMs := s.clock.Now().UnixMilli()
			h.lastConnectedAtMs = nowMs

			applyConnectedStatusLocked(h)
			notifySt := snapshotStatusLocked(h)

			if bridge != nil {
				loopCtx, loopCancel := ctxutil.WithLinkedCancel(context.WithoutCancel(ctx), s.baseCtx)
				loopDone := make(chan struct{})
				h.live = bridge
				h.loopCancel = loopCancel
				h.loopDone = loopDone
				s.wg.Add(1)
				finalSpec := cloneHostSpec(h.spec)
				s.mu.Unlock()

				s.notifyStatus(finalSpec.OwnerUserID, finalSpec.ID, finalSpec.WorkerID, notifySt, nowMs)
				go func() {
					defer s.wg.Done()
					defer loopCancel()
					defer close(loopDone)
					s.watchBridgeAndReconnect(loopCtx, h, finalSpec, gen, bridge)
				}()
				return
			}

			finalSpec := cloneHostSpec(h.spec)
			s.mu.Unlock()
			s.notifyStatus(finalSpec.OwnerUserID, finalSpec.ID, finalSpec.WorkerID, notifySt, nowMs)
		}()

		if opts.Async {
			return initialSnap, nil
		}

		select {
		case <-attempt.done:
			s.mu.Lock()
			if attempt.superseded {
				// Another caller superseded the attempt we launched; stay locked
				// and re-evaluate in the admission loop so we join its replacement.
				waitedHost = h
				continue
			}
			s.mu.Unlock()
			wID, st, lastMs := s.Snapshot(spec.ID)
			return ConnectResult{WorkerID: wID, Status: st, LastConnectedAtMs: lastMs}, attempt.err
		case <-ctx.Done():
			if s.releaseAttemptWaiter(attempt) {
				<-attempt.done
			}
			wID, st, lastMs := s.Snapshot(spec.ID)
			return ConnectResult{WorkerID: wID, Status: st, LastConnectedAtMs: lastMs}, ctx.Err()
		}
	}
}

func (s *Supervisor) releaseAttemptWaiter(attempt *connectAttempt) bool {
	s.mu.Lock()
	if attempt.waiters > 0 {
		attempt.waiters--
	}
	shouldCancel := !attempt.async && attempt.waiters == 0
	s.mu.Unlock()
	if shouldCancel {
		attempt.cancel()
		return true
	}
	return false
}

// Reconnect tears down any existing connection for spec.ID (without stopping
// the remote Worker) and starts a fresh Connect with the updated spec.
func (s *Supervisor) Reconnect(ctx context.Context, spec HostSpec, opts ConnectOptions) (ConnectResult, error) {
	if err := s.Disconnect(ctx, spec.ID, false); err != nil {
		return ConnectResult{}, err
	}
	return s.Connect(ctx, spec, opts)
}

// Disconnect stops any active connect attempt, bridge, or reconnect loop for
// sshHostID. When stopRemoteWorker is true, it also asks the remote host to
// stop its detached Worker cleanly via `leapmux _ssh-bridge`.
func (s *Supervisor) Disconnect(ctx context.Context, sshHostID string, stopRemoteWorker bool) error {
	spec, hasSpec := s.stopHost(sshHostID, false)
	if stopRemoteWorker && hasSpec {
		return s.StopRemoteWorker(ctx, spec)
	}
	return nil
}

// DisconnectByOwner disconnects every host belonging to ownerUserID.
func (s *Supervisor) DisconnectByOwner(ownerUserID string) {
	s.mu.Lock()
	var ids []string
	for id, h := range s.hosts {
		if h.spec.OwnerUserID == ownerUserID {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()

	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(hostID string) {
			defer wg.Done()
			s.stopHost(hostID, true)
		}(id)
	}
	wg.Wait()
}

// Remove disconnects any active session for sshHostID and deletes its runtime
// entry from the supervisor.
func (s *Supervisor) Remove(_ context.Context, sshHostID string) error {
	s.stopHost(sshHostID, true)
	return nil
}

// stopHost cancels active work for sshHostID, waits for teardown to complete,
// resets status to DISCONNECTED (or removes the host map entry if removeEntry),
// and returns the last known HostSpec.
func (s *Supervisor) stopHost(sshHostID string, removeEntry bool) (HostSpec, bool) {
	s.mu.Lock()
	h, ok := s.hosts[sshHostID]
	if !ok {
		s.mu.Unlock()
		return HostSpec{}, false
	}
	h.explicitDisconnect = true
	h.generation++
	attempt := h.activeAttempt
	loopCancel := h.loopCancel
	loopDone := h.loopDone
	live := h.live
	h.loopCancel = nil
	h.loopDone = nil
	h.live = nil
	spec := cloneHostSpec(h.spec)
	var notifySt *leapmuxv1.SshHostStatus
	if removeEntry {
		delete(s.hosts, sshHostID)
	} else {
		h.status = &leapmuxv1.SshHostStatus{
			State:      leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			Generation: h.generation,
		}
		notifySt = snapshotStatusLocked(h)
	}
	lastMs := h.lastConnectedAtMs
	s.mu.Unlock()

	if attempt != nil {
		attempt.cancel()
	}
	if loopCancel != nil {
		loopCancel()
	}
	if live != nil {
		live.close(s.closeTimeoutFor(live.ephemeral))
	}
	if attempt != nil {
		<-attempt.done
	}
	if loopDone != nil {
		<-loopDone
	}

	if !removeEntry {
		s.notifyStatus(spec.OwnerUserID, spec.ID, spec.WorkerID, notifySt, lastMs)
	}
	return spec, true
}

// BeginDrain prevents new Connect/Reconnect calls and wakes any pending
// reconnect backoff timers without closing already-connected SSH bridges.
// Call this before notifying live SSH Workers of Hub shutdown.
func (s *Supervisor) BeginDrain() {
	s.mu.Lock()
	s.draining = true
	s.mu.Unlock()
	s.drainOnce.Do(func() { close(s.drainCh) })
}

// Shutdown drains and closes all active SSH bridges, waits for ephemeral hosts
// to clean up under a fresh detached timeout, closes ControlMaster sockets
// best-effort, and waits for every supervisor goroutine to exit.
// If ctx carries a deadline, each close and wait is capped by the remaining
// budget so callers with a shutdown deadline cannot stall past it.
func (s *Supervisor) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.BeginDrain()

	s.mu.Lock()
	s.shutdown = true
	type hostHandle struct {
		spec       HostSpec
		attempt    *connectAttempt
		loopCancel context.CancelFunc
		live       *liveBridge
	}
	handles := make([]hostHandle, 0, len(s.hosts))
	for _, h := range s.hosts {
		h.explicitDisconnect = true
		h.generation++
		handles = append(handles, hostHandle{
			spec:       cloneHostSpec(h.spec),
			attempt:    h.activeAttempt,
			loopCancel: h.loopCancel,
			live:       h.live,
		})
		h.loopCancel = nil
		h.live = nil
	}
	s.mu.Unlock()

	s.baseCancel()

	capTimeout := func(base time.Duration) time.Duration {
		deadline, ok := ctx.Deadline()
		if !ok {
			return base
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return 50 * time.Millisecond
		}
		if rem < base {
			return rem
		}
		return base
	}

	var closeWG sync.WaitGroup
	for _, hh := range handles {
		if hh.attempt != nil {
			hh.attempt.cancel()
		}
		if hh.loopCancel != nil {
			hh.loopCancel()
		}
		if hh.live != nil {
			live := hh.live
			timeout := capTimeout(s.closeTimeoutFor(live.ephemeral))
			closeWG.Add(1)
			go func() {
				defer closeWG.Done()
				live.close(timeout)
			}()
		}
	}
	closeWG.Wait()

	wgDone := make(chan struct{})
	go func() {
		defer close(wgDone)
		s.wg.Wait()
	}()
	select {
	case <-wgDone:
	case <-ctx.Done():
	}

	// Close any ControlMaster sockets best-effort concurrently under a short detached timeout.
	masterTimeout := capTimeout(3 * time.Second)
	masterCtx, masterCancel := context.WithTimeout(context.Background(), masterTimeout)
	defer masterCancel()
	var masterWG sync.WaitGroup
	for _, hh := range handles {
		if hh.spec.Config != nil {
			cfg := hh.spec.Config
			masterWG.Add(1)
			go func() {
				defer masterWG.Done()
				s.runner.CloseMaster(masterCtx, cfg)
			}()
		}
	}
	masterWG.Wait()
	return nil
}

// CheckOrTrustHostKey inspects cfg's host key against known_hosts and, when
// trust is true, pins it atomically if the probed fingerprint matches
// expectedFingerprint. Unlike Test, it never runs remote shell commands.
func (s *Supervisor) CheckOrTrustHostKey(ctx context.Context, cfg *leapmuxv1.SshHostConfig, trust bool, expectedFingerprint string) (*leapmuxv1.SshHostKeyResult, error) {
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	if err := ValidateTrustHostKey(trust, expectedFingerprint); err != nil {
		return nil, err
	}

	if trust {
		probe, newlyTrusted, err := trustHostKeyWithResult(ctx, s.runner, cfg, expectedFingerprint)
		if err == nil {
			return &leapmuxv1.SshHostKeyResult{
				State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
				NewlyTrusted:           newlyTrusted,
				HostKeyType:            probe.KeyType,
				HostKeyFingerprint:     probe.Fingerprint,
				HostKeyKnownHostsEntry: probe.KnownHostsEntry,
			}, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		var sshErr *SshError
		if errors.As(err, &sshErr) {
			res := &leapmuxv1.SshHostKeyResult{
				HostKeyType:            cmp.Or(sshErr.HostKeyType, probe.KeyType),
				HostKeyFingerprint:     cmp.Or(sshErr.HostKeyFingerprint, probe.Fingerprint),
				HostKeyKnownHostsEntry: cmp.Or(sshErr.HostKeyKnownHostsEntry, probe.KnownHostsEntry),
				ErrorCode:              sshErr.Code,
				ErrorMessage:           sshErr.Error(),
			}
			if sshErr.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				res.State = leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED
			}
			return res, nil
		}
		return nil, err
	}

	state, err := CheckHostKey(ctx, s.runner, cfg)
	if err == nil && state == HostKeyTrusted {
		probe, _ := ProbeHostKey(ctx, s.runner, cfg)
		entry := ResolveKnownHostsEntry(ctx, s.runner, cfg)
		return &leapmuxv1.SshHostKeyResult{
			State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
			HostKeyType:            probe.KeyType,
			HostKeyFingerprint:     probe.Fingerprint,
			HostKeyKnownHostsEntry: entry,
		}, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}

	code := ErrorCodeOf(err)
	switch {
	case state == HostKeyChanged || code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED:
		probe, _ := ProbeHostKey(ctx, s.runner, cfg)
		entry := cmp.Or(knownHostsEntryOf(err), ResolveKnownHostsEntry(ctx, s.runner, cfg))
		return &leapmuxv1.SshHostKeyResult{
			State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED,
			HostKeyType:            probe.KeyType,
			HostKeyFingerprint:     probe.Fingerprint,
			HostKeyKnownHostsEntry: entry,
			ErrorCode:              leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			ErrorMessage:           fmt.Sprintf("SSH host key for %q has changed (%s %s); remove the old entry with ssh-keygen -R before connecting", cfg.GetTarget(), probe.KeyType, probe.Fingerprint),
		}, nil
	case code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || (err == nil && state == HostKeyUnknown):
		probe, probeErr := ProbeHostKey(ctx, s.runner, cfg)
		if probeErr != nil {
			if errors.Is(probeErr, context.Canceled) || errors.Is(probeErr, context.DeadlineExceeded) {
				return nil, probeErr
			}
			return &leapmuxv1.SshHostKeyResult{
				State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
				ErrorCode:    ErrorCodeOf(probeErr),
				ErrorMessage: probeErr.Error(),
			}, nil
		}
		entry := cmp.Or(knownHostsEntryOf(err), ResolveKnownHostsEntry(ctx, s.runner, cfg))
		return &leapmuxv1.SshHostKeyResult{
			State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
			HostKeyType:            probe.KeyType,
			HostKeyFingerprint:     probe.Fingerprint,
			HostKeyKnownHostsEntry: entry,
			ErrorCode:              leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			ErrorMessage:           fmt.Sprintf("SSH host key for %q is not in known_hosts (%s %s)", cfg.GetTarget(), probe.KeyType, probe.Fingerprint),
		}, nil
	default:
		return &leapmuxv1.SshHostKeyResult{
			State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
			ErrorCode:    code,
			ErrorMessage: err.Error(),
		}, nil
	}
}

// Test probes connectivity, host-key status, platform metadata, existing
// Worker binary, and installed coding agents on cfg.
func (s *Supervisor) Test(ctx context.Context, cfg *leapmuxv1.SshHostConfig, trustHostKey bool, expectedFingerprint string) (*leapmuxv1.SshTestResult, error) {
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	start := s.clock.Now()

	hkRes, err := s.verifyHostKey(ctx, cfg, trustHostKey, expectedFingerprint)
	if err != nil {
		var sshErr *SshError
		res := &leapmuxv1.SshTestResult{
			Reachable:    false,
			ErrorCode:    ErrorCodeOf(err),
			ErrorMessage: err.Error(),
			LatencyMs:    s.clock.Now().Sub(start).Milliseconds(),
		}
		if errors.As(err, &sshErr) {
			res.HostKeyType = sshErr.HostKeyType
			res.HostKeyFingerprint = sshErr.HostKeyFingerprint
			res.HostKeyKnownHostsEntry = sshErr.HostKeyKnownHostsEntry
		}
		if hkRes.KeyType != "" && res.HostKeyType == "" {
			res.HostKeyType = hkRes.KeyType
		}
		if hkRes.Fingerprint != "" && res.HostKeyFingerprint == "" {
			res.HostKeyFingerprint = hkRes.Fingerprint
		}
		if hkRes.KnownHostsEntry != "" && res.HostKeyKnownHostsEntry == "" {
			res.HostKeyKnownHostsEntry = hkRes.KnownHostsEntry
		}
		return res, nil
	}

	cacheVer := CacheVersion(s.version, s.commit, s.localBinaryPath)
	probe, err := ProbeRemote(ctx, s.runner, cfg, cacheVer)
	if err != nil {
		res := &leapmuxv1.SshTestResult{
			Reachable:    false,
			ErrorCode:    ErrorCodeOf(err),
			ErrorMessage: err.Error(),
			LatencyMs:    s.clock.Now().Sub(start).Milliseconds(),
		}
		var sshErr *SshError
		if errors.As(err, &sshErr) {
			res.HostKeyType = sshErr.HostKeyType
			res.HostKeyFingerprint = sshErr.HostKeyFingerprint
			res.HostKeyKnownHostsEntry = sshErr.HostKeyKnownHostsEntry
		}
		return res, nil
	}

	existingPath := probe.CachedBinaryPath
	existingVer := s.version
	if existingPath == "" {
		existingPath = probe.ExistingBinaryPath
		existingVer = probe.ExistingBinaryVersion
	}

	return &leapmuxv1.SshTestResult{
		Reachable:             true,
		RemoteOs:              probe.OS,
		RemoteArch:            probe.Arch,
		RemoteHostname:        probe.Hostname,
		ExistingWorkerVersion: existingVer,
		ExistingWorkerPath:    existingPath,
		DetectedAgents:        probe.DetectedAgents,
		LatencyMs:             s.clock.Now().Sub(start).Milliseconds(),
	}, nil
}

// StopRemoteWorker connects over SSH and asks `leapmux _ssh-bridge` to
// gracefully stop the detached remote Worker for spec.
func (s *Supervisor) StopRemoteWorker(ctx context.Context, spec HostSpec) error {
	if err := ValidateConfig(spec.Config); err != nil {
		return err
	}
	cacheVer := CacheVersion(s.version, s.commit, s.localBinaryPath)
	probe, err := ProbeRemote(ctx, s.runner, spec.Config, cacheVer)
	if err != nil {
		return err
	}
	remoteBin := ""
	overridePath := strings.TrimSpace(spec.OverrideBinaryPath)
	if overridePath == "" {
		overridePath = strings.TrimSpace(os.Getenv(EnvSSHWorkerBinary))
	}
	if overridePath != "" {
		if sum, hashErr := sha256File(overridePath); hashErr == nil && len(sum) >= 12 {
			if existing, ok := checkRemoteOverrideHash(ctx, s.runner, spec.Config, effectiveRemoteDataDir(spec.Config), "override-"+sum[:12], sum); ok {
				remoteBin = existing
			}
		}
	}
	if remoteBin == "" {
		remoteBin = cmp.Or(probe.CachedBinaryPath, probe.FallbackCachedBinaryPath, probe.ExistingBinaryPath, probe.AnyCachedBinaryPath)
	}
	if remoteBin == "" {
		// No remote binary exists, so no remote Worker is installed to stop.
		return nil
	}

	env := BootstrapEnvelope{
		HubKey:         HubKey(spec.OwnerUserID, spec.ID),
		RemoteDataDir:  spec.Config.GetRemoteDataDir(),
		Ephemeral:      spec.EphemeralRunID != "",
		EphemeralRunID: spec.EphemeralRunID,
		StopWorker:     true,
	}
	reply, err := s.runDirectBridge(ctx, spec.Config, remoteBin, env)
	if err != nil {
		return err
	}
	if !reply.OK {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
			Message: cmp.Or(reply.Message, "remote worker stop failed"),
		}
	}
	return nil
}

func (s *Supervisor) runConnectAttempt(
	ctx context.Context,
	spec HostSpec,
	gen uint64,
	opts ConnectOptions,
	waitOnline bool,
) (string, *liveBridge, error) {
	cfg := spec.Config

	// 1. Host key verification.
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING, "Verifying SSH host key", -1, nil)
	if _, err := s.verifyHostKey(ctx, cfg, opts.TrustHostKey, opts.ExpectedHostKeyFingerprint); err != nil {
		return "", nil, err
	}

	// 2. Remote environment probe.
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING, "Probing remote host", -1, nil)
	cacheVer := CacheVersion(s.version, s.commit, s.localBinaryPath)
	probe, err := ProbeRemote(ctx, s.runner, cfg, cacheVer)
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
			st.RemoteWorkerVersion = s.version
		}
	})

	// 3. Provision remote binary.
	localBin := ""
	if s.localBinaryPath != "" && probe.OS == runtime.GOOS && probe.Arch == runtime.GOARCH {
		localBin = s.localBinaryPath
	} else if probe.CachedBinaryPath == "" && probe.FallbackCachedBinaryPath != "" {
		// On cross-platform dev builds without a commit hash, EnsureRemoteBinary
		// caches under <ver>-local rather than <ver>-<host-sha>. Reuse that cache
		// entry directly so reconnects do not re-download on every attempt.
		if CacheVersion(s.version, s.commit, "") != cacheVer {
			probe.CachedBinaryPath = probe.FallbackCachedBinaryPath
		}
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
	if transportMode == "bridge" && s.dialPipe == nil && s.endpoint == nil {
		return "", nil, errors.New("ssh supervisor: bridge transport requires DialPipe or Endpoint")
	}

	// 5. Up-front stale-registration check when a previously linked WorkerID is
	// recorded on the host.
	s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING, "Registering remote Worker", -1, nil)
	resetStale := opts.ResetStaleRegistration
	if !resetStale && spec.WorkerID != "" && s.callbacks != nil {
		exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.OwnerUserID, spec.ID, spec.WorkerID)
		if checkErr != nil {
			return "", nil, fmt.Errorf("check existing worker %q: %w", spec.WorkerID, checkErr)
		}
		if !exists {
			resetStale = true
		}
	}

	// Supply client-provided registration key directly when Callbacks is nil,
	// or mint a fresh single-use registration key via Callbacks (revoked if
	// unused or if setup aborts before registration consumes it).
	var (
		regKeyID     string
		regKeySecret = strings.TrimSpace(opts.RegistrationKey)
		keyConsumed  bool
		keyRevoked   bool
	)
	if s.callbacks != nil && regKeySecret == "" {
		var mintErr error
		regKeyID, regKeySecret, mintErr = s.callbacks.MintRegistrationKey(ctx, spec.OwnerUserID, workerDisplayName(cfg))
		if mintErr != nil {
			return "", nil, &SshError{
				Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
				Message: fmt.Sprintf("mint registration key: %v", mintErr),
				Cause:   mintErr,
			}
		}
	}
	revokeUnusedKey := func() {
		if keyRevoked || regKeyID == "" || s.callbacks == nil {
			return
		}
		keyRevoked = true
		revCtx, revCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer revCancel()
		_ = s.callbacks.RevokeRegistrationKey(revCtx, spec.OwnerUserID, regKeyID)
	}
	defer func() {
		if !keyConsumed {
			revokeUnusedKey()
		}
	}()

	env := BootstrapEnvelope{
		HubKey:                 HubKey(spec.OwnerUserID, spec.ID),
		WorkerName:             workerDisplayName(cfg),
		RegistrationKey:        regKeySecret,
		EncryptionMode:         s.encryptionMode,
		TransportMode:          transportMode,
		DirectHubURL:           spec.DirectHubURL,
		RemoteDataDir:          cfg.GetRemoteDataDir(),
		Ephemeral:              spec.EphemeralRunID != "",
		EphemeralRunID:         spec.EphemeralRunID,
		ResetStaleRegistration: resetStale,
	}

	// 6. Launch `_ssh-bridge` (with at most one stale-state retry if remote
	// state.json referred to a Worker that no longer exists on this Hub).
	var (
		reportedWorkerID string
		live             *liveBridge
	)
	for attemptIdx := range 2 {
		var (
			reusedState  bool
			unusedRegKey bool
			startErr     error
		)
		if transportMode == "bridge" {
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
			return "", nil, startErr
		}

		// Uniform stale-state check for BOTH bridge and direct modes when Hub
		// callbacks are wired: even when spec.WorkerID == "", a reused remote
		// state.json may refer to a deleted Worker or another user's/host's
		// Worker. Verify BEFORE persisting WorkerID or revoking the key.
		if reusedState && s.callbacks != nil {
			exists, checkErr := s.callbacks.CheckWorkerExists(ctx, spec.OwnerUserID, spec.ID, reportedWorkerID)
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
		if reportedWorkerID != "" {
			var persistErr error
			if s.persistWorkerID != nil {
				persistErr = s.persistWorkerID(ctx, spec.OwnerUserID, spec.ID, reportedWorkerID)
			} else if s.callbacks != nil {
				persistErr = s.callbacks.SetWorkerID(ctx, spec.OwnerUserID, spec.ID, reportedWorkerID)
			}
			if persistErr != nil {
				if live != nil {
					live.close(s.closeTimeoutFor(live.ephemeral))
					live = nil
				}
				return "", nil, fmt.Errorf("persist ssh host worker link %q: %w", reportedWorkerID, persistErr)
			}
		}
		if unusedRegKey {
			revokeUnusedKey()
		} else {
			keyConsumed = true
		}
		break
	}

	// 7. In bridge mode, wait for `worker_started` control event.
	if live != nil {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER, "Starting remote Worker", -1, nil)
		if err := awaitWorkerStarted(ctx, live); err != nil {
			live.close(s.closeTimeoutFor(live.ephemeral))
			return "", nil, err
		}
	}

	// 8. Optionally wait for the remote Worker's WebSocket channel to appear
	// online on the Hub.
	if waitOnline && s.callbacks != nil && reportedWorkerID != "" {
		s.updateHostStage(spec, gen, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CONNECTING_CHANNEL, "Waiting for Worker channel", -1, nil)
		if err := s.callbacks.WaitWorkerOnline(ctx, spec.OwnerUserID, reportedWorkerID); err != nil {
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

	// Cancel startup cleanly if ctx ends before the preamble finishes.
	stopAbort := context.AfterFunc(ctx, func() {
		if env.Ephemeral {
			_ = proc.Stdin.Close()
		} else {
			_ = proc.Close()
		}
	})

	if _, writeErr := proc.Stdin.Write(envLine); writeErr != nil {
		stopAbort()
		_ = proc.Close()
		_ = proc.Wait()
		return nil, "", false, false, ClassifyStderr(proc.Stderr(), fmt.Errorf("write bootstrap envelope: %w", writeErr))
	}

	metaJSON, restReader, preambleErr := mux.SkipPreamble(proc.Stdout, MuxSentinel, 64*1024)
	stopAbort()
	if preambleErr != nil {
		_ = proc.GracefulClose(s.closeTimeoutFor(env.Ephemeral))
		if ctx.Err() != nil {
			return nil, "", false, false, ctx.Err()
		}
		return nil, "", false, false, ClassifyStderr(proc.Stderr(), fmt.Errorf("read ssh bridge preamble: %w", preambleErr))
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
	ev, waitErr := awaitBridgeControlEvent(ctx, live, "registered")
	if waitErr != nil {
		live.close(s.closeTimeoutFor(env.Ephemeral))
		return nil, "", false, false, waitErr
	}
	return live, ev.WorkerID, ev.ReusedState, ev.UnusedRegistrationKey, nil
}

func awaitWorkerStarted(ctx context.Context, live *liveBridge) error {
	_, err := awaitBridgeControlEvent(ctx, live, "worker_started")
	return err
}

func handleAwaitedControlEvent(ev BridgeControlEvent, wantEvent string) (bool, BridgeControlEvent, error) {
	switch ev.Event {
	case wantEvent:
		return true, ev, nil
	case "error":
		return true, BridgeControlEvent{}, controlEventError(ev)
	case "worker_exited":
		return true, BridgeControlEvent{}, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED,
			Message: cmp.Or(ev.Message, fmt.Sprintf("remote worker exited: %s", ev.Reason)),
		}
	default:
		return false, BridgeControlEvent{}, nil
	}
}

func awaitBridgeControlEvent(ctx context.Context, live *liveBridge, wantEvent string) (BridgeControlEvent, error) {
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

// watchBridgeAndReconnect monitors a live bridge session for control events or
// unexpected SSH drops and auto-reconnects with exponential backoff when
// appropriate.
func (s *Supervisor) watchBridgeAndReconnect(
	ctx context.Context,
	h *managedHost,
	spec HostSpec,
	gen uint64,
	bridge *liveBridge,
) {
	current := bridge
	attempt := int32(0)

	for {
		// Monitor the currently active bridge until a control event stops it,
		// the bridge drops, or the loop context is canceled.
		workerDeletedMsg, exited, droppedErr := s.monitorLiveBridge(ctx, current)
		current.close(s.closeTimeoutFor(current.ephemeral))

		if exited {
			return
		}

		// Handle worker_deleted cleanly without auto-reconnecting.
		if workerDeletedMsg != "" {
			s.mu.Lock()
			if h.generation != gen || h.explicitDisconnect {
				s.mu.Unlock()
				return
			}
			h.live = nil
			h.workerDeleted = true
			h.spec.WorkerID = ""
			st := cloneStatus(h.status)
			st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED
			st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_WORKER_DELETED
			st.StageDetail = workerDeletedMsg
			st.ProgressPercent = -1
			st.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
			st.ErrorMessage = workerDeletedMsg
			st.ReconnectAttempt = 0
			st.NextRetryAtMs = 0
			st.Generation = h.generation
			h.status = st
			notifySt := snapshotStatusLocked(h)
			lastMs := h.lastConnectedAtMs
			s.mu.Unlock()
			s.notifyStatus(spec.OwnerUserID, spec.ID, "", notifySt, lastMs)
			return
		}

		// Check whether auto-reconnect should run.
		s.mu.Lock()
		stopReconnect := h.generation != gen || h.explicitDisconnect || h.workerDeleted || s.draining || s.shutdown || spec.EphemeralRunID != ""
		if h.live == current {
			h.live = nil
		}
		if stopReconnect {
			if h.generation == gen && !h.explicitDisconnect && !s.draining && !s.shutdown {
				st := cloneStatus(h.status)
				st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED
				st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_UNSPECIFIED
				st.ProgressPercent = -1
				if droppedErr != nil {
					st.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BRIDGE_DISCONNECTED
					st.ErrorMessage = droppedErr.Error()
				}
				st.Generation = h.generation
				h.status = st
				notifySt := snapshotStatusLocked(h)
				wID := h.spec.WorkerID
				lastMs := h.lastConnectedAtMs
				s.mu.Unlock()
				s.notifyStatus(spec.OwnerUserID, spec.ID, wID, notifySt, lastMs)
				return
			}
			s.mu.Unlock()
			return
		}
		latestSpec := cloneHostSpec(h.spec)
		s.mu.Unlock()

		// Exponential backoff reconnect loop: 1s -> 60s with +-20% jitter.
		var reconnected *liveBridge
		for {
			attempt++
			delay := s.nextReconnectDelay(attempt)
			nextRetryMs := s.clock.Now().Add(delay).UnixMilli()

			errMsg := "SSH bridge disconnected"
			if droppedErr != nil {
				errMsg = droppedErr.Error()
			}
			s.mu.Lock()
			if h.generation != gen || h.explicitDisconnect || s.draining || s.shutdown {
				s.mu.Unlock()
				return
			}
			st := cloneStatus(h.status)
			st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING
			st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_RECONNECTING
			st.StageDetail = fmt.Sprintf("Reconnect attempt %d", attempt)
			st.ProgressPercent = -1
			st.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BRIDGE_DISCONNECTED
			st.ErrorMessage = errMsg
			st.ReconnectAttempt = attempt
			st.NextRetryAtMs = nextRetryMs
			st.Generation = h.generation
			h.status = st
			notifySt := snapshotStatusLocked(h)
			wID := h.spec.WorkerID
			lastMs := h.lastConnectedAtMs
			s.mu.Unlock()
			s.notifyStatus(latestSpec.OwnerUserID, latestSpec.ID, wID, notifySt, lastMs)

			timer := s.clock.NewTimer(delay, ReconnectBackoffTimerTag)
			select {
			case <-timer.C:
			case <-s.drainCh:
				timer.Stop()
				return
			case <-ctx.Done():
				timer.Stop()
				return
			}

			s.mu.Lock()
			if h.generation != gen || h.explicitDisconnect || s.draining || s.shutdown {
				s.mu.Unlock()
				return
			}
			latestSpec = cloneHostSpec(h.spec)
			s.mu.Unlock()

			// Reconnect never trusts an unknown or changed host key automatically
			// and supplies no registration key so remote state.json is reused.
			newWorkerID, newBridge, recErr := s.runConnectAttempt(ctx, latestSpec, gen, ConnectOptions{WaitOnline: true}, true)
			if recErr == nil && newBridge != nil {
				s.mu.Lock()
				if h.generation != gen || h.explicitDisconnect || s.shutdown {
					s.mu.Unlock()
					newBridge.close(s.closeTimeoutFor(newBridge.ephemeral))
					return
				}
				if newWorkerID != "" {
					h.spec.WorkerID = newWorkerID
				}
				nowMs := s.clock.Now().UnixMilli()
				h.lastConnectedAtMs = nowMs
				h.live = newBridge
				applyConnectedStatusLocked(h)
				notifySt := snapshotStatusLocked(h)
				wID := h.spec.WorkerID
				s.mu.Unlock()
				s.notifyStatus(latestSpec.OwnerUserID, latestSpec.ID, wID, notifySt, nowMs)
				reconnected = newBridge
				attempt = 0
				break
			}

			if newBridge != nil {
				newBridge.close(s.closeTimeoutFor(newBridge.ephemeral))
			}

			// Stop auto-reconnecting on permanent security/auth errors so the
			// user sees the actionable error immediately.
			code := ErrorCodeOf(recErr)
			if isPermanentReconnectError(code) {
				s.mu.Lock()
				if h.generation == gen && !h.explicitDisconnect {
					applyErrorStatusLocked(h, recErr)
					notifySt := snapshotStatusLocked(h)
					wID := h.spec.WorkerID
					lastMs := h.lastConnectedAtMs
					s.mu.Unlock()
					s.notifyStatus(latestSpec.OwnerUserID, latestSpec.ID, wID, notifySt, lastMs)
					return
				}
				s.mu.Unlock()
				return
			}
			droppedErr = recErr
		}
		current = reconnected
	}
}

func applyConnectedStatusLocked(h *managedHost) *leapmuxv1.SshHostStatus {
	st := cloneStatus(h.status)
	st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED
	st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY
	st.StageDetail = ""
	st.ProgressPercent = -1
	st.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
	st.ErrorMessage = ""
	st.HostKeyKnownHostsEntry = ""
	st.ReconnectAttempt = 0
	st.NextRetryAtMs = 0
	st.Generation = h.generation
	h.status = st
	return st
}

func applyErrorStatusLocked(h *managedHost, err error) *leapmuxv1.SshHostStatus {
	st := cloneStatus(h.status)
	st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR
	st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_UNSPECIFIED
	st.StageDetail = ""
	st.ProgressPercent = -1
	st.ErrorCode = ErrorCodeOf(err)
	st.ErrorMessage = err.Error()
	st.HostKeyKnownHostsEntry = ""
	st.NextRetryAtMs = 0
	st.Generation = h.generation
	var sshErr *SshError
	if errors.As(err, &sshErr) {
		if sshErr.HostKeyType != "" {
			st.HostKeyType = sshErr.HostKeyType
		}
		if sshErr.HostKeyFingerprint != "" {
			st.HostKeyFingerprint = sshErr.HostKeyFingerprint
		}
		if sshErr.HostKeyKnownHostsEntry != "" {
			st.HostKeyKnownHostsEntry = sshErr.HostKeyKnownHostsEntry
		}
	}
	h.status = st
	return st
}

func handleMonitoredControlEvent(ev BridgeControlEvent) (handled bool, workerDeletedMsg string, droppedErr error) {
	if ev.Event == "worker_exited" && ev.Reason == "worker_deleted" {
		return true, cmp.Or(ev.Message, "remote Worker was deregistered"), nil
	}
	if ev.Event == "worker_exited" {
		return true, "", errors.New(cmp.Or(ev.Message, "remote Worker exited"))
	}
	if ev.Event == "error" {
		return true, "", controlEventError(ev)
	}
	return false, "", nil
}

func (s *Supervisor) monitorLiveBridge(ctx context.Context, live *liveBridge) (workerDeletedMsg string, ctxCanceled bool, droppedErr error) {
	for {
		select {
		case ev := <-live.controlCh:
			if handled, delMsg, err := handleMonitoredControlEvent(ev); handled {
				return delMsg, false, err
			}
		case <-live.sess.Done():
			for {
				select {
				case ev := <-live.controlCh:
					if handled, delMsg, err := handleMonitoredControlEvent(ev); handled {
						return delMsg, false, err
					}
				default:
					return "", false, cmp.Or(live.sess.Err(), errors.New("SSH bridge closed"))
				}
			}
		case <-ctx.Done():
			return "", true, nil
		}
	}
}

func (s *Supervisor) verifyHostKey(ctx context.Context, cfg *leapmuxv1.SshHostConfig, trustHostKey bool, expectedFingerprint string) (HostKeyProbe, error) {
	if trustHostKey {
		// TrustHostKey acquires the known_hosts lock, checks whether the key is
		// already trusted or changed, and otherwise probes, verifies the pinned
		// fingerprint, and writes the entry in one locked flow.
		if trustErr := TrustHostKey(ctx, s.runner, cfg, expectedFingerprint); trustErr != nil {
			var sshErr *SshError
			if errors.As(trustErr, &sshErr) {
				if sshErr.HostKeyKnownHostsEntry == "" {
					sshErr.HostKeyKnownHostsEntry = ResolveKnownHostsEntry(ctx, s.runner, cfg)
				}
				if sshErr.HostKeyType != "" && sshErr.HostKeyFingerprint != "" {
					return HostKeyProbe{
						KeyType:         sshErr.HostKeyType,
						Fingerprint:     sshErr.HostKeyFingerprint,
						KnownHostsEntry: sshErr.HostKeyKnownHostsEntry,
					}, sshErr
				}
				probe, _ := ProbeHostKey(ctx, s.runner, cfg)
				if sshErr.HostKeyType == "" {
					sshErr.HostKeyType = probe.KeyType
				}
				if sshErr.HostKeyFingerprint == "" {
					sshErr.HostKeyFingerprint = probe.Fingerprint
				}
				probe.KnownHostsEntry = sshErr.HostKeyKnownHostsEntry
				return probe, sshErr
			}
			probe, _ := ProbeHostKey(ctx, s.runner, cfg)
			entry := ResolveKnownHostsEntry(ctx, s.runner, cfg)
			probe.KnownHostsEntry = entry
			return probe, &SshError{
				Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
				Message:                trustErr.Error(),
				HostKeyType:            probe.KeyType,
				HostKeyFingerprint:     probe.Fingerprint,
				HostKeyKnownHostsEntry: entry,
				Cause:                  trustErr,
			}
		}
		return HostKeyProbe{}, nil
	}

	state, err := CheckHostKey(ctx, s.runner, cfg)
	if err == nil && state == HostKeyTrusted {
		return HostKeyProbe{}, nil
	}

	code := ErrorCodeOf(err)
	switch {
	case state == HostKeyChanged || code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED:
		probe, _ := ProbeHostKey(ctx, s.runner, cfg)
		entry := cmp.Or(knownHostsEntryOf(err), ResolveKnownHostsEntry(ctx, s.runner, cfg))
		probe.KnownHostsEntry = entry
		return probe, &SshError{
			Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			Message:                fmt.Sprintf("SSH host key for %q has changed (%s %s); remove the old entry with ssh-keygen -R before connecting", cfg.GetTarget(), probe.KeyType, probe.Fingerprint),
			HostKeyType:            probe.KeyType,
			HostKeyFingerprint:     probe.Fingerprint,
			HostKeyKnownHostsEntry: entry,
			Cause:                  err,
		}

	case code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || (err == nil && state == HostKeyUnknown):
		probe, probeErr := ProbeHostKey(ctx, s.runner, cfg)
		if probeErr != nil {
			return HostKeyProbe{}, probeErr
		}
		entry := cmp.Or(knownHostsEntryOf(err), ResolveKnownHostsEntry(ctx, s.runner, cfg))
		probe.KnownHostsEntry = entry
		return probe, &SshError{
			Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			Message:                fmt.Sprintf("SSH host key for %q is not in known_hosts (%s %s)", cfg.GetTarget(), probe.KeyType, probe.Fingerprint),
			HostKeyType:            probe.KeyType,
			HostKeyFingerprint:     probe.Fingerprint,
			HostKeyKnownHostsEntry: entry,
			Cause:                  err,
		}

	default:
		return HostKeyProbe{}, err
	}
}

func (s *Supervisor) nextReconnectDelay(attempt int32) time.Duration {
	delay := DefaultReconnectInitialDelay
	for i := int32(1); i < attempt; i++ {
		delay *= 2
		if delay >= DefaultReconnectMaxDelay {
			delay = DefaultReconnectMaxDelay
			break
		}
	}
	// Apply +-20% jitter using s.randFloat64 in [0, 1).
	r := s.randFloat64()
	if r < 0 {
		r = 0
	} else if r > 1 {
		r = 1
	}
	factor := 0.8 + 0.4*r
	return time.Duration(float64(delay) * factor)
}

func (s *Supervisor) closeTimeoutFor(ephemeral bool) time.Duration {
	if ephemeral {
		return s.ephemeralStopTimeout
	}
	return DefaultPersistentCloseTimeout
}

func (s *Supervisor) getOrCreateHostLocked(spec HostSpec) *managedHost {
	h, ok := s.hosts[spec.ID]
	if !ok {
		h = &managedHost{
			spec: cloneHostSpec(spec),
			status: &leapmuxv1.SshHostStatus{
				State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			},
		}
		s.hosts[spec.ID] = h
		return h
	}
	// Preserve previously learned WorkerID if the caller passed an empty one,
	// otherwise take the latest spec.
	prevWorkerID := h.spec.WorkerID
	h.spec = cloneHostSpec(spec)
	if h.spec.WorkerID == "" {
		h.spec.WorkerID = prevWorkerID
	}
	return h
}

func (s *Supervisor) updateHostStage(
	spec HostSpec,
	gen uint64,
	stage leapmuxv1.SshHostStage,
	detail string,
	percent int32,
	mutate func(*leapmuxv1.SshHostStatus),
) {
	s.mu.Lock()
	h, ok := s.hosts[spec.ID]
	if !ok || h.generation != gen {
		s.mu.Unlock()
		return
	}
	prevState := h.status.GetState()
	prevStage := h.status.GetStage()
	st := cloneStatus(h.status)
	if st.State != leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING {
		st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING
	}
	st.Stage = stage
	st.StageDetail = detail
	st.ProgressPercent = percent
	if mutate != nil {
		mutate(st)
	}
	st.Generation = h.generation
	h.status = st
	wID := h.spec.WorkerID
	lastMs := h.lastConnectedAtMs

	// Throttle intermediate 1% upload/download progress ticks so status
	// broadcasts do not flood Worker DB reads or private-event streams.
	now := s.clock.Now()
	isProgressOnly := mutate == nil && st.State == prevState && stage == prevStage && percent > 0 && percent < 100
	shouldNotify := true
	if isProgressOnly && h.lastProgressStage == stage {
		delta := percent - h.lastProgressPercent
		if delta < 0 {
			delta = -delta
		}
		if delta < 5 && now.Sub(h.lastProgressNotify) < 250*time.Millisecond {
			shouldNotify = false
		}
	}
	var notifySt *leapmuxv1.SshHostStatus
	if shouldNotify {
		h.lastProgressNotify = now
		h.lastProgressPercent = percent
		h.lastProgressStage = stage
		notifySt = snapshotStatusLocked(h)
	}
	s.mu.Unlock()

	if shouldNotify {
		s.notifyStatus(spec.OwnerUserID, spec.ID, wID, notifySt, lastMs)
	}
}

func (s *Supervisor) notifyStatus(ownerUserID, sshHostID, workerID string, status *leapmuxv1.SshHostStatus, lastConnectedAtMs int64) {
	if s.onStatusChange != nil {
		s.onStatusChange(ownerUserID, sshHostID, workerID, status, lastConnectedAtMs)
	}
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

func resolveTransportMode(mode leapmuxv1.SshTransportMode, directHubURL string) (string, error) {
	switch mode {
	case leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE:
		return "bridge", nil
	case leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT:
		if !IsValidDirectHubURL(directHubURL) {
			return "", fmt.Errorf("direct transport mode requires a valid http(s) Hub URL (got %q)", directHubURL)
		}
		return "direct", nil
	default:
		return "", fmt.Errorf("unsupported ssh transport mode %v", mode)
	}
}

func isPermanentReconnectError(code leapmuxv1.SshErrorCode) bool {
	switch code {
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REMOTE_NOEXEC,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED:
		return true
	default:
		return false
	}
}

func bridgeErrorCode(raw string) leapmuxv1.SshErrorCode {
	switch raw {
	case "registration_required":
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED
	case "bridge_disconnected":
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BRIDGE_DISCONNECTED
	case "timeout":
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT
	default:
		return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED
	}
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

func cloneHostSpec(spec HostSpec) HostSpec {
	out := spec
	if spec.Config != nil {
		out.Config = proto.Clone(spec.Config).(*leapmuxv1.SshHostConfig)
	}
	return out
}

func cloneStatus(st *leapmuxv1.SshHostStatus) *leapmuxv1.SshHostStatus {
	if st == nil {
		return &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED}
	}
	return proto.Clone(st).(*leapmuxv1.SshHostStatus)
}
