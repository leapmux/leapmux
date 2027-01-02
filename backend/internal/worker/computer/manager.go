// Package computer manages the Worker's Computer Use subsystem:
//   - Host-only local IPC server over locallisten (mode-0600 Unix socket or SDDL
//     peer-verified Windows Named Pipe) accepting both the persistent
//     leapmux-computer-use companion stream and short-lived local admin
//     ReloadPolicyRequest and GetAvailabilityRequest connections without
//     evicting the active companion
//   - Local opt-in ceiling and policy matrix (OFF / OBSERVE / CONTROL)
//   - Physical singleton session + parallel VIRTUAL sessions
//   - Monotonic session_generation fencing, 3-controller (AGENT / VIEWER / LOCAL)
//     state machine, exclusive expiring agent, VIEWER and PrivateEntry leases
//   - Viewer-specific single-stream PrivateEntry isolation
//   - Atomic pause at a loss of the desktop or of the companion, which only an explicit
//     handback ends
//   - Reusable binding/failover authority revocation (never transferring a live lease)
//   - Redacted SQLite + structured metadata-only audit log
//   - mediarecord.Recorder integration + Browser FrameTranscoder & CompanionDecoder adapters
//
// manager.go opens and closes the sessions. Each other topic has a file of its own.
package computer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/accountpaths"
)

const (
	// DefaultAgentLeaseTTL is how long an agent keeps control without a request. An
	// agent sends nothing while it thinks, so a shorter time ends its control during
	// ordinary work. A user can take control at any time.
	DefaultAgentLeaseTTL = 5 * time.Minute
	// DefaultViewerLeaseTTL is how long a viewer keeps control without input and without
	// feedback on its stream.
	DefaultViewerLeaseTTL = 5 * time.Minute
	// DefaultPrivateEntryLeaseTTL limits Private Entry, so a viewer that stalls cannot
	// keep the desktop hidden and the recording stopped for ever.
	DefaultPrivateEntryLeaseTTL = 2 * time.Minute
	// DefaultPanicHotkey is the default stop shortcut. Only a person at the host can
	// press it.
	DefaultPanicHotkey = "Ctrl+Alt+Escape"
	// maxIPCFrameBytes caps a single companion IPC protobuf frame (32 MiB). It must be
	// equal to MAX_IPC_FRAME_BYTES in computer/rust/src/ipc.rs. A larger request of the
	// Worker fails alone (encodeIPCFrame), and a larger frame of the companion ends the
	// connection.
	maxIPCFrameBytes = 32 << 20
	// defaultIPCRPCTimeout limits one companion request and its reply, and also the
	// write of one frame.
	defaultIPCRPCTimeout = 15 * time.Second
	// computerSocketFileName is the short runtime Unix socket file name.
	computerSocketFileName = "computer.sock"
)

// ManagerConfig configures the Worker's Computer Use manager.
type ManagerConfig struct {
	DataDir                   string
	SocketURL                 string
	DeferListener             bool
	EnableCompanionSupervisor bool
	CompanionBinaryPath       string
	CompanionLauncher         CompanionLauncher
	CompanionRestartDelay     time.Duration
	CompanionShutdownTimeout  time.Duration
	OpenH264InstallDir        string
	OpenH264Pin               *BinaryPin
	OpenH264HTTPClient        *http.Client
	OpenH264TargetOS          string
	Queries                   *db.Queries
	// BaseAvailability replaces the host probes. The Manager copies this snapshot
	// before adding the current policy and companion state.
	BaseAvailability *leapmuxv1.ComputerAvailability
	// LinuxInputSetup gives the steps for the Worker account on this machine.
	LinuxInputSetup func(string) *leapmuxv1.LinuxInputSetup
	// Recorder stores the recordings of every tab of the Worker, also those of Browser
	// tabs, so they share one quota. It is required.
	Recorder *mediarecord.Recorder
	Clock    quartz.Clock
	// AdmitRecordingStart, when it is set, runs start for each new recording. It can take
	// its own locks and refuse the start with an error, because SetRecording calls it
	// without a lock of the Manager. The files of the recording exist before this call, so
	// start does not wait for the disk.
	AdmitRecordingStart func(ctx context.Context, tabID string, start func() error) error
	// OnHandoff runs when an agent asks the user for help, and OnHandoffEnded runs once at
	// the end of each request. Both run without a lock of the Manager, one call at a time.
	OnHandoff      func(ctx context.Context, handoff Handoff)
	OnHandoffEnded func(handoff Handoff)
	// OnDisplay runs when a physical desktop starts to show a display, and when somebody
	// selects another one. It runs as OnHandoff does, and after the calls before it.
	OnDisplay func(display ShownDisplay)
	// OnUse runs when a use of a desktop begins (see InUse), and for each batch of actions
	// or of input, which waits for it. It must not call the Manager.
	OnUse                func()
	AgentLeaseTTL        time.Duration
	ViewerLeaseTTL       time.Duration
	PrivateEntryLeaseTTL time.Duration
}

type computerSession struct {
	// inputMu keeps the events of one batch of viewer input together, and the parts of one
	// text of an agent. Its holder waits for the companion, so only a sender of actions may
	// wait for it, and never with m.mu.
	inputMu          sync.Mutex
	tabID            string
	userID           userid.UserID
	mode             leapmuxv1.ComputerSessionMode
	status           leapmuxv1.ComputerSessionStatus
	controller       leapmuxv1.ComputerController
	generation       uint64
	nativeGeneration uint64
	// lastStartGeneration is the newest generation that a StartSession carried.
	lastStartGeneration uint64
	blockedReason       leapmuxv1.ComputerBlockedReason
	blockedMessage      string
	// interruption is the last report of the companion about this native session (see
	// presentInterruptionLocked). Each start clears it.
	interruption         string
	authorityAvailable   bool
	privateEntry         bool
	privateEntryStreamID uint64
	// privateInputLogged is true when the audit log has its entry for the input of this
	// Private Entry.
	privateInputLogged  bool
	viewerInput         viewerInput
	controllingViewerID string
	leaseHolderID       string
	leaseExpiresAt      time.Time
	boundAgentID        string
	// controlTurn counts how often the control of a person ended, and how often a pause ended.
	// agentReads holds the turn in which each agent last read the screen.
	controlTurn        uint64
	agentReads         map[string]uint64
	pickerActivationID string
	// handoff is the request of the agent for help, or nil.
	handoff         *Handoff
	activeDisplayID string
	displays        []*leapmuxv1.ComputerDisplay
	recording       *computerRecording
	// recordingRuns is false until the companion confirms that it records.
	recordingRuns   bool
	recordingStatus string
	pointer         hostPointer
	watchers        map[uint64]*Watcher
	// slowViewers holds the viewers that fell behind (noteSlowViewerLocked).
	slowViewers map[string]struct{}
}

// Manager coordinates Computer Use sessions, companion IPC, policy enforcement,
// leases, PrivateEntry isolation, recordings, and redacted audit logging.
type Manager struct {
	cfg      ManagerConfig
	clock    quartz.Clock
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	recorder *mediarecord.Recorder

	policyMu                  sync.Mutex
	mu                        sync.Mutex
	policy                    policySnapshot
	socketURL                 string
	listener                  net.Listener
	companion                 *companionConn
	managedProc               CompanionProcess
	requestRecordingOnConnect bool
	supervision               supervision
	openH264                  openH264Install
	supervisorWake            chan struct{}
	// hookCalls holds the calls that hookLoop did not make yet.
	hookCalls         []func()
	hookWake          chan struct{}
	supervisorEnabled bool
	sessions          map[string]*computerSession
	nextWatcherID     uint64
	nextPickID        uint64
	// auditSeq is the newest entry of the audit log, and announcedAuditSeq is the one
	// that the viewers know.
	auditSeq, announcedAuditSeq int64
	// waitingAudit holds the entries that the audit log does not have yet. storeAudit holds
	// auditMu, and then m.mu.
	waitingAudit []auditEntry
	auditMu      sync.Mutex
	// restoreTokenMu keeps two writes of the restore token in their order. Its holder takes
	// m.mu.
	restoreTokenMu sync.Mutex
	// shutdown is true after SuspendAll began, and ending after ShutdownWithin began to
	// end the companion.
	shutdown, ending bool
	// ended closes when the shutdown ended every goroutine.
	ended chan struct{}
	// globalGen is the last session generation that this process gave. It is always
	// higher than each one of an earlier process.
	globalGen uint64
	// nativeCallTimeout limits a companion request that must not end with the request
	// of a client, also the release of the inputs and the stop of one session. The
	// companion serves one request at a time, so a shorter limit stops nothing earlier. It
	// ends every session when the companion is only busy with a request of another tab.
	// Tests lower it.
	nativeCallTimeout time.Duration
}

// NewManager constructs and starts a Computer Use Manager.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Recorder == nil {
		return nil, errors.New("computer: the configuration has no recorder")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = quartz.NewReal()
	}
	if cfg.AgentLeaseTTL <= 0 {
		cfg.AgentLeaseTTL = DefaultAgentLeaseTTL
	}
	if cfg.ViewerLeaseTTL <= 0 {
		cfg.ViewerLeaseTTL = DefaultViewerLeaseTTL
	}
	if cfg.PrivateEntryLeaseTTL <= 0 {
		cfg.PrivateEntryLeaseTTL = DefaultPrivateEntryLeaseTTL
	}
	if cfg.CompanionRestartDelay <= 0 {
		cfg.CompanionRestartDelay = 2 * time.Second
	}
	if cfg.CompanionShutdownTimeout <= 0 {
		cfg.CompanionShutdownTimeout = 3 * time.Second
	}
	if cfg.OpenH264InstallDir == "" {
		cfg.OpenH264InstallDir = DefaultOpenH264InstallDir()
	}
	if cfg.OpenH264TargetOS == "" {
		cfg.OpenH264TargetOS = runtime.GOOS
	}
	supervisorEnabled := cfg.EnableCompanionSupervisor || cfg.CompanionLauncher != nil
	if cfg.CompanionLauncher == nil {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("LEAPMUX_COMPUTER_SUPERVISOR"))) {
		case "off", "0", "false":
			supervisorEnabled = false
		}
	}
	// Bootstrap can start a Worker in a Go test or a Playwright server. A fake
	// companion alone does not prevent the Worker from reading macOS permissions.
	if cfg.BaseAvailability == nil && (accountpaths.InTestBinary() ||
		(!supervisorEnabled && os.Getenv("LEAPMUX_E2E_COMPUTER_BIN") != "")) {
		cfg.BaseAvailability = &leapmuxv1.ComputerAvailability{Os: runtime.GOOS}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		cfg:               cfg,
		clock:             clk,
		ctx:               ctx,
		cancel:            cancel,
		recorder:          cfg.Recorder,
		supervisorWake:    make(chan struct{}, 1),
		hookWake:          make(chan struct{}, 1),
		supervision:       newSupervision(cfg.CompanionRestartDelay),
		supervisorEnabled: supervisorEnabled,
		policy:            defaultPolicy(),
		sessions:          make(map[string]*computerSession),
		// A viewer and an agent can hold a generation of an earlier Worker process. No
		// process gives one generation for each millisecond, so the time is above all of
		// them.
		globalGen:         uint64(clk.Now().UnixMilli()),
		nativeCallTimeout: defaultIPCRPCTimeout,
		ended:             make(chan struct{}),
	}

	policy, err := m.readPolicy(ctx)
	if err != nil {
		slog.Error("computer: Computer Use stays off", "error", err)
	}
	m.policy = policy
	m.auditSeq = m.newestAuditSeq(ctx)
	m.announcedAuditSeq = m.auditSeq

	socketURL := cfg.SocketURL
	if !cfg.DeferListener && socketURL == "" && cfg.DataDir != "" {
		var err error
		socketURL, err = SocketURLForDataDir(cfg.DataDir)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	if !cfg.DeferListener && socketURL != "" {
		ln, err := locallisten.Listen(socketURL)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("computer: listen on %s: %w", socketURL, err)
		}
		m.socketURL = socketURL
		m.listener = ln
		m.wg.Add(1)
		go m.acceptLoop(ln)
	}

	// Start periodic lease-expiry reaper on quartz.Clock (deterministic in tests).
	m.wg.Add(1)
	go m.leaseReaperLoop()
	m.wg.Go(m.hookLoop)

	if m.supervisorEnabled && m.socketURL != "" {
		m.wg.Add(1)
		go m.companionSupervisorLoop()
		m.wakeSupervisor()
	}

	m.recorder.SetCompanionDecoder(m.CompanionDecoder())
	return m, nil
}

// SocketURL returns the host-only local IPC URL that leapmux-computer-use and
// `leapmux daemon worker computer enable|disable` connect to.
func (m *Manager) SocketURL() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.socketURL
}

func (m *Manager) leaseReaperLoop() {
	defer m.wg.Done()
	ticker := m.clock.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			m.CheckLeaseExpirations(m.ctx)
			m.writeAudit(m.ctx)
			m.sendWaitingPointers()
		}
	}
}

// ListSessions returns current ComputerState snapshots for all active sessions.
func (m *Manager) ListSessions() []*leapmuxv1.ComputerState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*leapmuxv1.ComputerState, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, m.stateSnapshotLocked(s, "", false))
	}
	slices.SortFunc(out, func(a, b *leapmuxv1.ComputerState) int {
		return strings.Compare(a.GetTabId(), b.GetTabId())
	})
	return out
}

// SessionState returns the current ComputerState of tabID, or nil if absent.
func (m *Manager) SessionState(tabID string) *leapmuxv1.ComputerState {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[tabID]
	if !ok {
		return nil
	}
	return m.stateSnapshotLocked(s, "", false)
}

// SessionOptions describes the session that a request needs.
type SessionOptions struct {
	TabID string
	// UserID is the owner of the tab. A handoff asks this user for help.
	UserID userid.UserID
	// Mode, DisplayID and BoundAgentID apply only to a session that does not exist yet.
	Mode leapmuxv1.ComputerSessionMode
	// DisplayID is empty for the primary display.
	DisplayID    string
	BoundAgentID string
	// Actor is who sent the request. The zero value is the Worker itself.
	Actor Actor
}

// OpenSession creates or returns the live Computer session of a tab.
// Enforces policy != OFF and physical singleton (at most 1 active PHYSICAL session).
func (m *Manager) OpenSession(ctx context.Context, options SessionOptions) (*leapmuxv1.ComputerState, error) {
	tabID, mode := options.TabID, options.Mode
	if !tabcreation.ValidTabID(tabID) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}
	virtual := false
	switch mode {
	case leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_UNSPECIFIED:
		mode = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL
	case leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL:
	case leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL:
		virtual = true
	default:
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, fmt.Sprintf("unknown Computer session mode %d", mode))
	}

	if state := m.activeState(tabID); state != nil {
		return state, nil
	}
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	virtualMissing := virtual && !m.hostHasVirtualDesktop()
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return nil, newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "Computer Use is shutting down")
	}
	if m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		m.mu.Unlock()
		return nil, newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED, "Computer Use is disabled on this Worker")
	}
	comp := m.companion
	s, exists := m.sessions[tabID]
	if !exists {
		if virtualMissing {
			m.mu.Unlock()
			return nil, noVirtualDesktop()
		}
		if mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL {
			for _, other := range m.sessions {
				if other.mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL {
					m.mu.Unlock()
					return nil, newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD, "another physical Computer session is already active on this Worker")
				}
			}
		}
		m.globalGen++
		s = &computerSession{
			tabID:              tabID,
			userID:             options.UserID,
			mode:               mode,
			status:             leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_READY,
			controller:         IdleController(mode),
			generation:         m.globalGen,
			authorityAvailable: comp != nil,
			boundAgentID:       options.BoundAgentID,
			activeDisplayID:    options.DisplayID,
			watchers:           make(map[uint64]*Watcher),
		}
		if comp == nil {
			s.status = leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_PREFLIGHT
			s.blockedReason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED
			s.blockedMessage = "LeapMux Computer Use is not connected to this Worker."
		}
		m.sessions[tabID] = s
	}
	needsStart := comp != nil && (!exists ||
		s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_PREFLIGHT)
	var viewers watcherStreamConfig
	if needsStart {
		if err := m.startNativeLocked(comp, s); err != nil {
			// A session with a native part must stay, because its state is the only one that
			// refers to the native session.
			if !exists && s.nativeGeneration == 0 {
				m.removeSessionLocked(s)
			}
			m.mu.Unlock()
			return nil, err
		}
		viewers, _ = s.watchConfigLocked()
		s.assignWatcherTiersLocked(viewers.low != nil)
		m.broadcastStateLocked(s)
	}
	state := m.stateSnapshotLocked(s, "", false)
	m.mu.Unlock()

	if needsStart {
		// A user can give control before the companion connects.
		if state.GetController() != IdleController(mode) {
			if err := m.showController(comp, tabID); err != nil {
				return nil, err
			}
		}
		if hasViewport(viewers.primary) {
			comp.sendViewerConfig(tabID, state.GetSessionGeneration(), viewers)
		}
		m.reportBegunUse()
	}
	if !exists {
		actor := options.Actor.orWorker()
		m.recordAudit(ctx, auditEntry{
			actor: actor, event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_SESSION_OPEN,
			tabID: tabID, detail: openDetail(options), generation: state.GetSessionGeneration(),
		})
	}
	return state, nil
}

// activeState returns the state of a session that runs, or nil. It does not wait for
// policyMu, because the start of another tab can hold that lock for seconds, and a user
// must be able to take control of this tab meanwhile.
func (m *Manager) activeState(tabID string) *leapmuxv1.ComputerState {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[tabID]
	if s == nil || s.status != leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE ||
		m.shutdown || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		return nil
	}
	return m.stateSnapshotLocked(s, "", false)
}

// removeSessionLocked also ends the streams of the session.
func (m *Manager) removeSessionLocked(s *computerSession) {
	delete(m.sessions, s.tabID)
	m.finishInputLocked(s)
	m.endHandoffLocked(s)
	for _, w := range s.watchers {
		w.disconnectLocked()
	}
}

// CloseSession stops the native session before deleting its recordings. closedBy is who
// closed the tab. Its zero value is the Worker itself.
func (m *Manager) CloseSession(ctx context.Context, tabID string, closedBy Actor) error {
	if err := m.endSession(ctx, tabID, "tab_closed", "Ended with its tab", closedBy); err != nil {
		return err
	}
	// The deletion waits for the disk, so no other operation waits for it.
	m.recorder.ForgetTab(mediarecord.ComputerKind, tabID)
	return nil
}

// SuspendSession ends the live session and retains its saved recordings.
func (m *Manager) SuspendSession(ctx context.Context, tabID string) error {
	return m.endSession(ctx, tabID, "session_suspended", "Ended, and its tab stays", Actor{})
}

// endSession stops the native session. It does not wait until the last pictures of a
// recording are on the disk. reason goes to the recording, and detail to the audit log.
func (m *Manager) endSession(ctx context.Context, tabID, reason, detail string, actor Actor) error {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	s := m.sessions[tabID]
	if s == nil {
		m.mu.Unlock()
		return nil
	}
	m.removeSessionLocked(s)
	gen := s.generation
	nativeGen := s.nativeGeneration
	rec := s.detachRecordingLocked()
	comp := m.companion
	m.mu.Unlock()

	if rec != nil {
		rec.finish(m.recorder, reason)
	}
	var stopErr error
	if comp != nil && nativeGen != 0 {
		// Retirement must complete even when the initiating request ends.
		deadline := time.Now().Add(m.nativeCallTimeout)
		if earlier, ok := ctx.Deadline(); ok && earlier.Before(deadline) {
			deadline = earlier
		}
		stopCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
		defer cancel()
		stopErr = m.stopNativeSession(stopCtx, comp, tabID, nativeGen)
	}
	m.recordAudit(ctx, auditEntry{
		actor: actor.orWorker(), event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_SESSION_CLOSE,
		tabID: tabID, detail: detail, generation: gen,
	})
	return stopErr
}
