package sshworker

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/util/ctxutil"
	"github.com/leapmux/leapmux/util/version"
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

	// defaultReconnectJitter applies +-20% symmetric jitter to reconnect delays.
	defaultReconnectJitter = 0.2

	// DefaultEphemeralStopTimeout limits graceful stdin-EOF shutdown of an
	// ephemeral `_ssh-bridge` before escalating to SIGKILL.
	DefaultEphemeralStopTimeout = 35 * time.Second

	// DefaultPersistentCloseTimeout limits graceful stdin-EOF shutdown of a
	// persistent `_ssh-bridge` before escalating to SIGKILL.
	DefaultPersistentCloseTimeout = 5 * time.Second

	// DefaultEncryptionMode is used when SupervisorConfig.EncryptionMode is empty.
	DefaultEncryptionMode = "post-quantum"
)

var (
	ErrHostChanged         = errors.New("the saved SSH host changed during connection")
	ErrResetTargetChanged  = errors.New("the SSH connection changed. Reconnect and review the current host")
	ErrResetPolicyConflict = errors.New("another SSH connection is in progress with different registration permissions")
)

// ErrSupervisorDraining is returned when a new Connect or Reconnect is
// requested after BeginDrain or Shutdown has started.
var ErrSupervisorDraining = errors.New("ssh supervisor is draining")

// HostSpec describes one SSH host supervised by Supervisor.
type HostSpec struct {
	ID          string
	OwnerUserID string
	HubScope    string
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

// RegistrationCallbacks supplies client-side Hub registration and Worker
// readiness callbacks for CLI-driven SSH supervision without coupling package
// sshworker to a specific RPC client implementation.
type RegistrationCallbacks interface {
	// MintRegistrationKey creates a single-use Worker registration key on the Hub.
	MintRegistrationKey(ctx context.Context) (registrationKey string, err error)

	// RevokeRegistrationKey revokes an unused registration key after the remote
	// host reused existing credentials.json or recovered pending-registration.json.
	RevokeRegistrationKey(ctx context.Context, registrationKey string) error

	// CheckWorkerExists reports whether workerID exists, is non-deleted, and is
	// not linked to a different SSH host than sshHostID.
	CheckWorkerExists(ctx context.Context, sshHostID, workerID string) (bool, error)

	// WaitWorkerOnline waits until workerID has an active Worker channel to the
	// Hub or ctx ends. May return nil immediately when online checking is not
	// applicable.
	WaitWorkerOnline(ctx context.Context, workerID string) error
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

	// Callbacks wires client-side registration key mint/revoke, Worker
	// validation, and online readiness waiting. Optional when the caller
	// supplies RegistrationKey per Connect call (Worker-hosted mode).
	Callbacks RegistrationCallbacks

	// PersistWorkerID is the sole hook for persisting the link between sshHostID
	// and workerID after registration or reuse. Optional.
	PersistWorkerID func(ctx context.Context, ownerUserID, sshHostID, workerID string) error

	// OnStatusChange fires whenever a host's status or linked WorkerID changes.
	// The status argument is always a freshly cloned snapshot.
	OnStatusChange func(ownerUserID, sshHostID, workerID string, status *leapmuxv1.SshHostStatus, lastConnectedAtMs int64)

	// Clock overrides real time for deterministic reconnect backoff tests.
	Clock quartz.Clock

	// EphemeralStopTimeout caps graceful stdin-EOF teardown of ephemeral
	// bridges before escalating to SIGKILL. Defaults to DefaultEphemeralStopTimeout.
	EphemeralStopTimeout time.Duration

	// GatewayWorkerID identifies the local gateway Worker running this
	// Supervisor (used to bind Desktop interactive SSH sign-in grants).
	GatewayWorkerID string

	// HubScope identifies the canonical Hub URL scope for this Supervisor's
	// SSH hosts (used for origin-locked credential and parked Test binding).
	HubScope string

	// AuthBroker wires Desktop interactive SSH authentication (Solo and
	// Distributed local Worker). Nil on headless/remote Workers so they stay
	// strictly non-interactive (BatchMode=yes).
	AuthBroker InteractiveAuthBroker
}

// ConnectOptions controls one Connect or Reconnect call.
type ConnectOptions struct {
	Automatic bool
	// HostInvalidated closes when a mutation invalidates the saved row.
	HostInvalidated            <-chan struct{}
	TrustHostKey               bool
	ExpectedHostKeyFingerprint string
	WaitOnline                 bool
	// RegistrationKey is an optional client-supplied one-time Hub registration
	// key passed straight to `_ssh-bridge` when Callbacks is nil.
	RegistrationKey string
	// ResetStaleRegistration asks `_ssh-bridge` to stop a stale remote Worker,
	// clear credentials.json, and register fresh using RegistrationKey.
	ResetStaleRegistration   bool
	RequireResetConfirmation bool
	ExpectedResetTarget      *leapmuxv1.SshRegistrationResetTarget
	// ForceReconnect replaces a bridge or ordinary attempt without an
	// intermediate DISCONNECTED state. Only RestartWorker or a separate
	// registration reset stops the remote Worker. An active confirmed reset
	// rejects replacement.
	ForceReconnect bool
	// RestartWorker asks `_ssh-bridge` to gracefully stop the running detached
	// remote Worker and spawn a fresh one using the resolved binary.
	RestartWorker bool
	// RefreshBinary skips the remote cached binary (and remote PATH under AUTO)
	// so provisioning fetches or uploads a fresh binary before launching.
	RefreshBinary bool
	// Async schedules the connect attempt on the supervisor's background
	// lifecycle context and returns immediately with CONNECTING state.
	Async bool
	// DesktopAuthGrantID carries an optional single-use local Desktop sign-in
	// grant minted via BeginSshSignIn (CONNECT or ADOPT_TEST).
	DesktopAuthGrantID string
	// AllowSilentVaultReuse is an internal-only flag (never accepted from RPCs)
	// set by unattended auto_connect and background reconnects to reuse
	// already-unlocked session keys and consent-pinned OS keyring credentials
	// without showing a UI modal.
	AllowSilentVaultReuse bool
}

// ConnectResult is the snapshot returned by Connect and Reconnect.
type ConnectResult struct {
	WorkerID          string
	Status            *leapmuxv1.SshHostStatus
	LastConnectedAtMs int64
}

type connectAttempt struct {
	done            chan struct{}
	cancel          context.CancelFunc
	opts            ConnectOptions // immutable after launch; RegistrationKey trimmed, WaitOnline holds effective waitOnline
	hasClaimedGrant bool           // true strictly when ConsumeGrant succeeded for this attempt
	async           bool
	superseded      bool
	waiters         int
	err             error
}

type managedHost struct {
	lifecycle         *lifecycleReservation
	stagedRefresh     *stagedRefresh
	runtimeID         string
	spec              HostSpec
	status            *leapmuxv1.SshHostStatus
	lastConnectedAtMs int64

	activeAttempt     *connectAttempt
	pendingSuperseder chan struct{}
	live              *liveBridge
	loopCancel        context.CancelFunc
	loopDone          chan struct{}
	loopHandoff       *bool
	awaitingReg       *awaitingRegSession

	lastProgressNotify  time.Time
	lastProgressPercent int32
	lastProgressStage   leapmuxv1.SshHostStage

	explicitDisconnect bool
	restartUnconfirmed bool
	workerDeleted      bool
	generation         uint64
}

func clearPendingSupersederLocked(h *managedHost) {
	if h != nil && h.pendingSuperseder != nil {
		close(h.pendingSuperseder)
		h.pendingSuperseder = nil
	}
}

// Supervisor manages SSH host probing, binary provisioning, Worker
// registration, stdio bridge proxies, and automatic reconnection.
type Supervisor struct {
	refreshSequences          map[refreshScope]*refreshSequence
	runner                    *Runner
	binaryProvider            *BinaryProvider
	localBinaryPath           string
	version                   string
	commit                    string
	encryptionMode            string
	dialPipe                  func(ctx context.Context) (net.Conn, error)
	endpoint                  *hubtransport.Endpoint
	callbacks                 RegistrationCallbacks
	persistWorkerID           func(ctx context.Context, ownerUserID, sshHostID, workerID string) error
	onStatusChange            func(ownerUserID, sshHostID, workerID string, status *leapmuxv1.SshHostStatus, lastConnectedAtMs int64)
	clock                     quartz.Clock
	newReconnectBackoff       func() *backoffutil.Backoff
	sendControlCmd            func(sess *mux.Session, cmd BridgeControlCommand) error
	ephemeralStopTimeout      time.Duration
	gatewayWorkerID           string
	hubScope                  string
	authBroker                InteractiveAuthBroker
	parkedTests               *ParkedTestStore
	unregisterParkedCanceller func()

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
	encMode := cfg.EncryptionMode
	if encMode == "" {
		encMode = DefaultEncryptionMode
	}
	ephemTimeout := cfg.EphemeralStopTimeout
	if ephemTimeout <= 0 {
		ephemTimeout = DefaultEphemeralStopTimeout
	}
	provider := cfg.BinaryProvider

	baseCtx, baseCancel := context.WithCancel(context.Background())
	sup := &Supervisor{
		runner:          runner,
		binaryProvider:  provider,
		localBinaryPath: cfg.LocalBinaryPath,
		version:         cfg.Version,
		commit:          cfg.Commit,
		encryptionMode:  encMode,
		dialPipe:        cfg.DialPipe,
		endpoint:        cfg.Endpoint,
		callbacks:       cfg.Callbacks,
		persistWorkerID: cfg.PersistWorkerID,
		onStatusChange:  cfg.OnStatusChange,
		clock:           clk,
		newReconnectBackoff: func() *backoffutil.Backoff {
			return backoffutil.NewBackoff(DefaultReconnectInitialDelay, DefaultReconnectMaxDelay, defaultReconnectJitter)
		},
		sendControlCmd:       sendBridgeControlCmd,
		ephemeralStopTimeout: ephemTimeout,
		gatewayWorkerID:      cfg.GatewayWorkerID,
		hubScope:             cfg.HubScope,
		authBroker:           cfg.AuthBroker,
		baseCtx:              baseCtx,
		baseCancel:           baseCancel,
		drainCh:              make(chan struct{}),
		hosts:                make(map[string]*managedHost),
	}
	sup.parkedTests = NewParkedTestStore(clk, DefaultParkedTestTTL, sup.releaseUsedKeys)
	if sup.authBroker != nil {
		sup.unregisterParkedCanceller = sup.authBroker.RegisterParkedTestCanceller(sup.parkedTests.CancelByGrant, sup.parkedTests.CloseAllActive)
	}
	return sup, nil
}

// CancelParkedTestByConfigHash closes every parked Test session matching
// (ownerUserID, hubScope, configHash), leaving unrelated hosts and freshly
// parked sessions for other configs untouched.
func (s *Supervisor) CancelParkedTestByConfigHash(ownerUserID, hubScope, configHash string) int {
	if s == nil || s.parkedTests == nil {
		return 0
	}
	return s.parkedTests.CancelByConfigHash(ownerUserID, cmp.Or(hubScope, s.hubScope), configHash)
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
	st.RuntimeId = h.runtimeID
	return st
}

// Connect connects (or joins an active connect attempt for) spec.
// Concurrent Connect calls for the same spec.ID share one single-flight attempt,
// unless an incoming caller supplies stronger credentials or directives
// (RegistrationKey over a keyless attempt, ResetStaleRegistration,
// TrustHostKey, or ForceReconnect), in which case the active attempt is
// superseded cleanly. An admitted confirmed reset rejects competing attempts.
func (s *Supervisor) Connect(ctx context.Context, spec HostSpec, opts ConnectOptions) (ConnectResult, error) {
	if spec.ID == "" {
		return ConnectResult{}, errors.New("ssh supervisor: host ID is required")
	}
	if err := ValidateConfig(spec.Config); err != nil {
		return ConnectResult{}, err
	}
	trimmedRegKey := strings.TrimSpace(opts.RegistrationKey)
	trimmedGrantID := strings.TrimSpace(opts.DesktopAuthGrantID)
	connectAllowedActions := []SignInAction{SignInActionConnect}
	// A confirmed reset must open a fresh SSH session.
	if opts.ExpectedResetTarget == nil {
		connectAllowedActions = append(connectAllowedActions, SignInActionAdoptTest)
	}
	if opts.ResetStaleRegistration && trimmedRegKey == "" && s.callbacks == nil {
		return ConnectResult{}, errors.New("ssh supervisor: reset_stale_registration requires a non-empty registration_key")
	}

	var (
		supersedeGen       uint64
		forcedOnce         bool
		waitedHost         *managedHost
		mySupersedeHandoff chan struct{}
	)

	// releaseSupersedeHandoffLocked clears this caller's superseder reservation
	// on waitedHost and wakes any weaker callers waiting to join the replacement.
	// Expects s.mu held.
	releaseSupersedeHandoffLocked := func() {
		if mySupersedeHandoff != nil {
			if waitedHost != nil && waitedHost.pendingSuperseder == mySupersedeHandoff {
				close(mySupersedeHandoff)
				waitedHost.pendingSuperseder = nil
			}
			mySupersedeHandoff = nil
		}
	}

	// abortAfterSupersedeLocked transitions h out of CONNECTING if this caller
	// superseded a prior attempt (leaving h.generation == supersedeGen) and
	// aborts before launching its replacement attempt. Verifies cur == waitedHost
	// so a concurrently Remove()d and recreated host with the same ID and
	// generation is never overwritten. Expects s.mu held; unlocks s.mu before notifying.
	abortAfterSupersedeLocked := func(abortErr error) {
		releaseSupersedeHandoffLocked()
		if supersedeGen == 0 {
			s.mu.Unlock()
			return
		}
		cur, ok := s.hosts[spec.ID]
		if !ok || (waitedHost != nil && cur != waitedHost) || cur.generation != supersedeGen || cur.explicitDisconnect {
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
		select {
		case <-opts.HostInvalidated:
			abortAfterSupersedeLocked(ErrHostChanged)
			return ConnectResult{}, ErrHostChanged
		default:
		}
		if waitedHost != nil {
			cur, ok := s.hosts[spec.ID]
			if !ok || cur != waitedHost || cur.explicitDisconnect {
				releaseSupersedeHandoffLocked()
				s.mu.Unlock()
				wID, st, lastMs := s.Snapshot(spec.ID)
				return ConnectResult{WorkerID: wID, Status: st, LastConnectedAtMs: lastMs}, errors.New("ssh supervisor: host disconnected or removed during connect")
			}
		}

		// Check the saved and live configurations under the same lock that
		// admits the replacement. The client never supplies the launch spec.
		if target := opts.ExpectedResetTarget; target != nil {
			current := s.hosts[spec.ID]
			if current == nil || current.activeAttempt != nil || current.pendingSuperseder != nil ||
				current.status.GetState() != leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED ||
				current.runtimeID != target.GetRuntimeId() || current.generation != target.GetGeneration() ||
				current.spec.WorkerID != target.GetWorkerId() || spec.WorkerID != target.GetWorkerId() ||
				ConnectionFieldsChanged(current.spec.Config, target.GetConfig()) ||
				ConnectionFieldsChanged(spec.Config, target.GetConfig()) {
				s.mu.Unlock()
				return ConnectResult{}, ErrResetTargetChanged
			}
		}
		h := s.getOrCreateHostWithoutMutatingLocked(spec)
		if h.lifecycle != nil {
			abortAfterSupersedeLocked(ErrHostChanged)
			return ConnectResult{}, ErrHostChanged
		}
		if stage := h.stagedRefresh; stage != nil {
			stage.cancel()
			s.mu.Unlock()
			select {
			case <-stage.done:
			case <-ctx.Done():
			case <-s.drainCh:
			}
			s.mu.Lock()
			continue
		}

		// If another caller reserved the superseder slot for this host, wait
		// until it installs its replacement attempt or aborts so a superseded
		// or newly arrived weaker caller cannot race ahead and relaunch.
		if h.pendingSuperseder != nil && h.pendingSuperseder != mySupersedeHandoff {
			waitHandoff := h.pendingSuperseder
			waitedHost = h
			s.mu.Unlock()
			select {
			case <-waitHandoff:
			case <-ctx.Done():
			case <-s.drainCh:
			}
			s.mu.Lock()
			continue
		}

		forcePending := opts.ForceReconnect && !forcedOnce

		// Already connected with an active supervised bridge: return immediately
		// unless ResetStaleRegistration, ForceReconnect, RestartWorker, or
		// RefreshBinary asks to tear down and establish a fresh connection.
		// Direct-mode hosts have h.live == nil (no liveness monitor), so Connect
		// must re-run remote bootstrap to verify or restart the detached Worker.
		if h.live != nil && h.status.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED && h.activeAttempt == nil && !opts.ResetStaleRegistration && !forcePending && !opts.RestartWorker && !opts.RefreshBinary {
			releaseSupersedeHandoffLocked()
			workerID := h.spec.WorkerID
			snap := ConnectResult{
				WorkerID:          workerID,
				Status:            snapshotStatusLocked(h),
				LastConnectedAtMs: h.lastConnectedAtMs,
			}
			s.mu.Unlock()
			if opts.WaitOnline && s.callbacks != nil && workerID != "" {
				if err := s.callbacks.WaitWorkerOnline(ctx, workerID); err != nil {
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

			// Cancelling an admitted reset can leave the remote Worker
			// stopped with no credentials. Do not replace it with another dial.
			if existing.opts.ExpectedResetTarget != nil {
				s.mu.Unlock()
				return ConnectResult{}, ErrResetPolicyConflict
			}

			hasValidGrant := trimmedGrantID != "" && s.authBroker != nil &&
				s.authBroker.HasValidGrant(trimmedGrantID, s.gatewayWorkerID, spec.ID, spec.Config, connectAllowedActions)
			shouldSupersede := forcePending ||
				(opts.RestartWorker && !existing.opts.RestartWorker) ||
				(opts.RefreshBinary && !existing.opts.RefreshBinary) ||
				(trimmedRegKey != "" && existing.opts.RegistrationKey == "") ||
				(opts.ResetStaleRegistration && (!existing.opts.ResetStaleRegistration || (trimmedRegKey != "" && trimmedRegKey != existing.opts.RegistrationKey))) ||
				(opts.TrustHostKey && (!existing.opts.TrustHostKey || opts.ExpectedHostKeyFingerprint != existing.opts.ExpectedHostKeyFingerprint)) ||
				(hasValidGrant && !existing.hasClaimedGrant)
			if shouldSupersede {
				releaseSupersedeHandoffLocked()
				if opts.ForceReconnect {
					forcedOnce = true
				}
				existing.superseded = true
				h.generation++
				supersedeGen = h.generation
				waitedHost = h
				handoff := make(chan struct{})
				h.pendingSuperseder = handoff
				mySupersedeHandoff = handoff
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

			if existing.opts.RequireResetConfirmation != opts.RequireResetConfirmation {
				s.mu.Unlock()
				return ConnectResult{}, ErrResetPolicyConflict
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
				if opts.WaitOnline && !existing.opts.WaitOnline && s.callbacks != nil && wID != "" {
					if err := s.callbacks.WaitWorkerOnline(ctx, wID); err != nil {
						return res, err
					}
				}
				return res, nil
			case <-ctx.Done():
				s.releaseAttemptWaiter(existing)
				return snap, ctx.Err()
			}
		}

		// Decide whether an existing open bridge (h.live) or paused
		// REGISTRATION_REQUIRED session (h.awaitingReg) can be handed off for
		// in-band retry_register before updating h.spec.
		var (
			handoffLive     *liveBridge
			handoffAwaiting *awaitingRegSession
			prevLoopCancel  context.CancelFunc
			prevLoopDone    chan struct{}
			prevLive        *liveBridge
			prevAwaiting    *awaitingRegSession
		)
		canHandoffLive := !opts.TrustHostKey &&
			!opts.RestartWorker &&
			!opts.RefreshBinary &&
			h.live != nil &&
			!forcePending &&
			opts.ResetStaleRegistration &&
			(trimmedRegKey != "" || s.callbacks != nil) &&
			!ConnectionFieldsChanged(h.spec.Config, spec.Config)
		if canHandoffLive {
			if h.loopHandoff != nil {
				*h.loopHandoff = true
			}
			handoffLive = h.live
			prevLoopCancel = h.loopCancel
			prevLoopDone = h.loopDone
			h.live = nil
			h.loopCancel = nil
			h.loopDone = nil
			h.loopHandoff = nil
		} else {
			prevLoopCancel = h.loopCancel
			prevLoopDone = h.loopDone
			prevLive = h.live
			h.loopCancel = nil
			h.loopDone = nil
			h.live = nil
			h.loopHandoff = nil
		}

		canHandoffAwaiting := handoffLive == nil &&
			!opts.TrustHostKey &&
			!opts.RestartWorker &&
			!opts.RefreshBinary &&
			h.awaitingReg != nil &&
			!forcePending &&
			trimmedRegKey != "" &&
			h.awaitingReg.configHash == ParkedTestConfigHash(spec.Config)
		if canHandoffAwaiting {
			handoffAwaiting = h.awaitingReg
			h.awaitingReg = nil
			handoffAwaiting.stopTimer()
		} else if h.awaitingReg != nil {
			prevAwaiting = h.awaitingReg
			h.awaitingReg = nil
			prevAwaiting.stopTimer()
		}

		// Claim any Desktop interactive sign-in grant synchronously BEFORE
		// returning initialSnap so async callers (and any subsequent
		// CancelSignIn(grantID, closeParkedTest=true)) observe the grant as
		// already consumed.
		var claimedGrant *ClaimedGrant
		if trimmedGrantID != "" && s.authBroker != nil {
			if cg, ok := s.authBroker.ConsumeGrant(trimmedGrantID, s.gatewayWorkerID, spec.ID, spec.Config, connectAllowedActions); ok {
				claimedGrant = cg
			}
		}

		// Only update h.spec once this caller actually owns the new attempt.
		updateHostSpecLocked(h, spec)

		h.explicitDisconnect = false
		h.restartUnconfirmed = false
		h.workerDeleted = false
		h.generation++
		gen := h.generation
		// Once this caller launches its own replacement attempt, the attempt
		// goroutine owns transitioning h.status out of CONNECTING.
		supersedeGen = 0
		forcedOnce = true

		attemptCtx, attemptCancel := ctxutil.WithLinkedCancel(context.WithoutCancel(ctx), s.baseCtx)
		waitOnline := opts.WaitOnline || opts.Async
		attemptOpts := opts
		attemptOpts.RegistrationKey = trimmedRegKey
		attemptOpts.DesktopAuthGrantID = trimmedGrantID
		attemptOpts.WaitOnline = waitOnline

		attempt := &connectAttempt{
			done:            make(chan struct{}),
			cancel:          attemptCancel,
			opts:            attemptOpts,
			hasClaimedGrant: claimedGrant != nil,
			async:           opts.Async,
		}
		if !opts.Async {
			attempt.waiters = 1
		}
		h.activeAttempt = attempt
		releaseSupersedeHandoffLocked()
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
			if prevAwaiting != nil {
				prevAwaiting.close(s)
			}

			var (
				workerID string
				bridge   *liveBridge
				awaiting *awaitingRegSession
				err      error
			)
			switch {
			case handoffLive != nil:
				workerID, bridge, err = s.retryRegisterOnLiveBridge(attemptCtx, specCopy, gen, attemptOpts, handoffLive)
				if errors.Is(err, errHandoffTransportDead) {
					handoffLive.close(s.closeTimeoutFor(handoffLive.ephemeral))
					workerID, bridge, awaiting, err = s.runConnectAttempt(attemptCtx, specCopy, gen, attemptOpts, claimedGrant)
				} else if err != nil {
					handoffLive.close(s.closeTimeoutFor(handoffLive.ephemeral))
				}
			case handoffAwaiting != nil:
				workerID, bridge, err = s.retryRegisterOnAwaiting(attemptCtx, specCopy, gen, attemptOpts, handoffAwaiting)
				if errors.Is(err, errHandoffTransportDead) {
					handoffAwaiting.close(s)
					workerID, bridge, awaiting, err = s.runConnectAttempt(attemptCtx, specCopy, gen, attemptOpts, claimedGrant)
				} else if err != nil {
					handoffAwaiting.close(s)
				}
			default:
				workerID, bridge, awaiting, err = s.runConnectAttempt(attemptCtx, specCopy, gen, attemptOpts, claimedGrant)
			}
			attempt.err = err

			s.mu.Lock()
			if h.activeAttempt == attempt {
				h.activeAttempt = nil
			}
			if err != nil {
				var closeAwaiting *awaitingRegSession
				if awaiting != nil {
					if h.generation == gen && !h.explicitDisconnect && !s.shutdown && !s.draining {
						s.installAwaitingRegLocked(h, awaiting)
					} else {
						closeAwaiting = awaiting
					}
				}
				if bridge != nil || closeAwaiting != nil {
					s.mu.Unlock()
					if bridge != nil {
						bridge.close(s.closeTimeoutFor(bridge.ephemeral))
					}
					if closeAwaiting != nil {
						closeAwaiting.close(s)
					}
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
				if awaiting != nil {
					awaiting.close(s)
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
				loopHandoff := new(bool)
				h.live = bridge
				h.loopCancel = loopCancel
				h.loopDone = loopDone
				h.loopHandoff = loopHandoff
				s.wg.Add(1)
				finalSpec := cloneHostSpec(h.spec)
				s.mu.Unlock()

				s.notifyStatus(finalSpec.OwnerUserID, finalSpec.ID, finalSpec.WorkerID, notifySt, nowMs)
				go func() {
					defer s.wg.Done()
					defer loopCancel()
					defer close(loopDone)
					s.watchBridgeAndReconnect(loopCtx, h, finalSpec, gen, bridge, loopHandoff)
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

// Reconnect atomically tears down any existing connection for spec.ID (without
// stopping the remote Worker) and starts a fresh Connect with the updated spec.
func (s *Supervisor) Reconnect(ctx context.Context, spec HostSpec, opts ConnectOptions) (ConnectResult, error) {
	opts.ForceReconnect = true
	return s.Connect(ctx, spec, opts)
}

type stopHostMode int

const (
	stopHostDisconnect stopHostMode = iota
	stopHostResetConfig
	stopHostRemove
)

// Disconnect stops any active connect attempt, bridge, or reconnect loop for
// sshHostID. When stopRemoteWorker is true, it also asks the remote host to
// stop its detached Worker cleanly via `leapmux _ssh-bridge`.
func (s *Supervisor) Disconnect(ctx context.Context, sshHostID string, stopRemoteWorker bool) error {
	spec, hasSpec := s.stopHost(sshHostID, stopHostDisconnect)
	if stopRemoteWorker && hasSpec {
		return s.StopRemoteWorker(ctx, spec)
	}
	return nil
}

// ResetHostConfig stops any active connect attempt, bridge, reconnect loop, or
// paused registration session for sshHostID after its connection config
// changes. Unlike Remove, it preserves the host entry in s.hosts so its
// generation increases monotonically, clears the stale HostSpec and WorkerID,
// resets status to DISCONNECTED, and notifies OnStatusChange.
func (s *Supervisor) ResetHostConfig(_ context.Context, sshHostID string) {
	s.stopHost(sshHostID, stopHostResetConfig)
}

// Remove disconnects any active session for sshHostID and deletes its runtime
// entry from the supervisor.
func (s *Supervisor) Remove(_ context.Context, sshHostID string) error {
	s.stopHost(sshHostID, stopHostRemove)
	return nil
}

// stopHost cancels active work for sshHostID, waits for teardown to complete,
// updates or removes the host map entry according to mode, and returns the
// last known HostSpec.
func (s *Supervisor) stopHost(sshHostID string, mode stopHostMode) (HostSpec, bool) {
	s.mu.Lock()
	h := s.hosts[sshHostID]
	if h == nil || h.lifecycle != nil {
		s.mu.Unlock()
		return HostSpec{}, false
	}
	return s.stopHostLocked(h, mode), true
}

// stopHostLocked detaches this generation under s.mu, then releases the
// mutex before waiting for the detached resources.
func (s *Supervisor) stopHostLocked(h *managedHost, mode stopHostMode) HostSpec {
	sshHostID := h.spec.ID
	stage := h.stagedRefresh
	if stage != nil {
		stage.cancel()
	}
	h.explicitDisconnect = true
	h.generation++
	clearPendingSupersederLocked(h)
	attempt := h.activeAttempt
	loopCancel := h.loopCancel
	loopDone := h.loopDone
	live := h.live
	awaiting := h.awaitingReg
	h.loopCancel = nil
	h.loopDone = nil
	h.loopHandoff = nil
	h.live = nil
	h.awaitingReg = nil
	if awaiting != nil {
		awaiting.stopTimer()
	}
	spec := cloneHostSpec(h.spec)
	notifyWorkerID := spec.WorkerID
	lastMs := h.lastConnectedAtMs
	var notifySt *leapmuxv1.SshHostStatus
	switch mode {
	case stopHostRemove:
		delete(s.hosts, sshHostID)
	case stopHostResetConfig:
		h.spec = HostSpec{
			ID:          h.spec.ID,
			OwnerUserID: h.spec.OwnerUserID,
			HubScope:    h.spec.HubScope,
		}
		h.lastConnectedAtMs = 0
		h.workerDeleted = false
		h.lastProgressNotify = time.Time{}
		h.lastProgressPercent = 0
		h.lastProgressStage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_UNSPECIFIED
		h.status = &leapmuxv1.SshHostStatus{
			State:      leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			Generation: h.generation,
		}
		notifySt = snapshotStatusLocked(h)
		notifyWorkerID = ""
		lastMs = 0
	case stopHostDisconnect:
		h.status = &leapmuxv1.SshHostStatus{
			State:      leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			Generation: h.generation,
		}
		notifySt = snapshotStatusLocked(h)
	}
	s.mu.Unlock()
	if stage != nil {
		<-stage.done
	}

	if attempt != nil {
		attempt.cancel()
	}
	if loopCancel != nil {
		loopCancel()
	}
	if live != nil {
		live.close(s.closeTimeoutFor(live.ephemeral))
	}
	if awaiting != nil {
		awaiting.close(s)
	}
	if attempt != nil {
		<-attempt.done
	}
	if loopDone != nil {
		<-loopDone
	}

	if mode != stopHostRemove {
		s.notifyStatus(spec.OwnerUserID, spec.ID, notifyWorkerID, notifySt, lastMs)
	}
	return spec
}

// BeginDrain prevents new Connect/Reconnect calls and wakes any pending
// reconnect backoff timers without closing already-connected SSH bridges.
// Call this before notifying live SSH Workers of Hub shutdown.
func (s *Supervisor) BeginDrain() {
	s.mu.Lock()
	s.draining = true
	for _, h := range s.hosts {
		if h.stagedRefresh != nil {
			h.stagedRefresh.cancel()
		}
	}
	s.mu.Unlock()
	s.drainOnce.Do(func() { close(s.drainCh) })
}

// Shutdown drains and closes all active SSH bridges, paused registration
// sessions, and parked Test sessions, waits for ephemeral hosts to clean up
// under a fresh detached timeout, and waits for every supervisor goroutine to
// exit. If ctx carries a deadline and expires before supervisor goroutines
// finish draining, Shutdown returns ctx.Err().
func (s *Supervisor) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	_, hasDeadline := ctx.Deadline()
	alreadyCanceledNoDeadline := !hasDeadline && ctx.Err() != nil
	s.BeginDrain()

	s.mu.Lock()
	s.shutdown = true
	type hostHandle struct {
		spec       HostSpec
		attempt    *connectAttempt
		loopCancel context.CancelFunc
		live       *liveBridge
		awaiting   *awaitingRegSession
	}
	handles := make([]hostHandle, 0, len(s.hosts))
	for _, h := range s.hosts {
		h.explicitDisconnect = true
		h.generation++
		clearPendingSupersederLocked(h)
		if h.awaitingReg != nil {
			h.awaitingReg.stopTimer()
		}
		handles = append(handles, hostHandle{
			spec:       cloneHostSpec(h.spec),
			attempt:    h.activeAttempt,
			loopCancel: h.loopCancel,
			live:       h.live,
			awaiting:   h.awaitingReg,
		})
		h.loopCancel = nil
		h.loopHandoff = nil
		h.live = nil
		h.awaitingReg = nil
	}
	s.mu.Unlock()

	if s.unregisterParkedCanceller != nil {
		s.unregisterParkedCanceller()
	}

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
	if s.parkedTests != nil {
		timeout := capTimeout(DefaultPersistentCloseTimeout)
		closeWG.Add(1)
		go func() {
			defer closeWG.Done()
			s.parkedTests.CloseAllWithTimeout(timeout)
		}()
	}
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
		if hh.awaiting != nil {
			ar := hh.awaiting
			base := DefaultPersistentCloseTimeout
			if ar.live != nil {
				base = s.closeTimeoutFor(ar.live.ephemeral)
			}
			timeout := capTimeout(base)
			closeWG.Add(1)
			go func() {
				defer closeWG.Done()
				ar.closeWithTimeout(s, timeout)
			}()
		}
	}
	closeWG.Wait()

	wgDone := make(chan struct{})
	go func() {
		defer close(wgDone)
		s.wg.Wait()
	}()
	// When ctx has no deadline and was already canceled on entry (for example
	// during signal-driven teardown after the parent context closes), detach
	// from ctx.Done() just like capTimeout does so ephemeral bridge cleanup and
	// watcher goroutines finish without returning a spurious context.Canceled.
	if alreadyCanceledNoDeadline {
		<-wgDone
		return nil
	}
	select {
	case <-wgDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// installAwaitingRegLocked attaches ar to h and starts its 30s expiry timer
// goroutine tracked by s.wg. Expects s.mu held.
func (s *Supervisor) installAwaitingRegLocked(h *managedHost, ar *awaitingRegSession) {
	if h.awaitingReg != nil {
		prev := h.awaitingReg
		prev.stopTimer()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			prev.close(s)
		}()
	}
	ar.stopCh = make(chan struct{})
	ar.timer = s.clock.NewTimer(defaultAwaitingRegTimeout, AwaitingRegTimerTag)
	h.awaitingReg = ar
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-ar.timer.C:
			s.mu.Lock()
			if h.awaitingReg != ar {
				s.mu.Unlock()
				return
			}
			h.awaitingReg = nil
			s.mu.Unlock()
			ar.close(s)
		case <-ar.stopCh:
			ar.timer.Stop()
		case <-s.baseCtx.Done():
			ar.timer.Stop()
		}
	}()
}

func (s *Supervisor) cacheVersions() (cacheVer, fallbackVer string) {
	ver := cmp.Or(s.version, version.Value)
	commit := cmp.Or(s.commit, version.CommitHash)
	return CacheVersion(ver, commit, s.localBinaryPath), CacheVersion(ver, commit, "")
}

func (s *Supervisor) closeTimeoutFor(ephemeral bool) time.Duration {
	if ephemeral {
		return s.ephemeralStopTimeout
	}
	return DefaultPersistentCloseTimeout
}

func (s *Supervisor) getOrCreateHostWithoutMutatingLocked(spec HostSpec) *managedHost {
	h, ok := s.hosts[spec.ID]
	if !ok {
		h = &managedHost{
			runtimeID: rand.Text(),
			spec:      cloneHostSpec(spec),
			status: &leapmuxv1.SshHostStatus{
				State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			},
		}
		s.hosts[spec.ID] = h
	}
	return h
}

func updateHostSpecLocked(h *managedHost, spec HostSpec) {
	// Preserve previously learned WorkerID if the caller passed an empty one,
	// otherwise take the latest spec.
	prevWorkerID := h.spec.WorkerID
	h.spec = cloneHostSpec(spec)
	if h.spec.WorkerID == "" {
		h.spec.WorkerID = prevWorkerID
	}
}

func (s *Supervisor) notifyStatus(ownerUserID, sshHostID, workerID string, status *leapmuxv1.SshHostStatus, lastConnectedAtMs int64) {
	if s.onStatusChange != nil {
		s.onStatusChange(ownerUserID, sshHostID, workerID, status, lastConnectedAtMs)
	}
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

// ActiveBridge identifies one live transport. Direct Workers do not depend
// on a bridge and have no liveBridge in the supervisor.
type ActiveBridge struct {
	HostID, RuntimeID string
	Generation        uint64
}

func (s *Supervisor) ActiveBridges(owner, hub string) []ActiveBridge {
	s.mu.Lock()
	defer s.mu.Unlock()
	var bridges []ActiveBridge
	for id, h := range s.hosts {
		if h.live != nil && h.live.sess != nil && h.live.sess.Err() == nil && h.spec.OwnerUserID == owner && h.spec.HubScope == hub {
			bridges = append(bridges, ActiveBridge{id, h.runtimeID, h.generation})
		}
	}
	slices.SortFunc(bridges, func(a, b ActiveBridge) int { return cmp.Compare(a.HostID, b.HostID) })
	return bridges
}
