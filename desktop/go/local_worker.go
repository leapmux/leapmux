package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/ctxutil"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/leapmux/leapmux/worker"
	"github.com/leapmux/leapmux/worker/busywork"
)

const (
	localWorkerPrefFileName = "desktop-worker.json"
	localWorkerHubTimeout   = 15 * time.Second
	localWorkerRevokeBudget = 10 * time.Second
)

type localWorkerPreference struct {
	HubURL  string `json:"hub_url"`
	UserID  string `json:"user_id"`
	Enabled bool   `json:"enabled"`
}

// managedWorkerHandle is the lifecycle surface of a running managed Worker.
// Production wraps *worker.ManagedInstance; tests inject deterministic fakes.
type managedWorkerHandle interface {
	WorkerID() string
	InspectBusyWork(ctx context.Context) busywork.Snapshot
	Stop() error
	Wait() error
}

type workerEpoch struct {
	id       uint64
	ctx      context.Context
	cancel   context.CancelFunc
	inFlight sync.WaitGroup
}

type managedEntry struct {
	proxy         *HubProxy
	hubOrigin     string
	userID        string
	dataDir       string
	inst          managedWorkerHandle
	deregistered  atomic.Bool
	stopRequested atomic.Bool
	lastConnState *worker.ConnectionState // guarded by DesktopLocalWorkerManager.stateMu
	watcherDone   chan struct{}
}

// DesktopLocalWorkerManager manages the opt-in in-process local Worker for
// Desktop Distributed mode.
//
// Locking discipline:
//   - opMu serializes user/reconcile start and stop operations. SidecarInfo,
//     InspectBusyWork, GetStatus, OnConnectionState, OnDeregister, and every
//     reset path NEVER acquire opMu.
//   - stateMu protects only in-memory epoch, instance, watcher, and status
//     bookkeeping. It is NEVER held across worker.StartManaged, Stop, Wait,
//     watcher joins, or Hub RPCs.
type DesktopLocalWorkerManager struct {
	controlCLI    string
	workersDir    func() (string, error)
	startManaged  func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error)
	onStatus      func(*desktoppb.LocalWorkerStatus)
	onJoinWatcher func()

	opMu ctxutil.Mutex

	stateMu          sync.Mutex
	distributedProxy *HubProxy
	currentEpoch     *workerEpoch
	latestReset      chan struct{}
	retiringEpochs   map[uint64]chan struct{}
	activeInstance   *managedEntry
	activeWatchers   map[*managedEntry]struct{}

	enabled         bool
	state           desktoppb.LocalWorkerState
	workerID        string
	errorMessage    string
	statusHubOrigin string
	statusUserID    string
}

// NewDesktopLocalWorkerManager creates a manager ready for Distributed-mode
// connections.
func NewDesktopLocalWorkerManager(controlCLI string) *DesktopLocalWorkerManager {
	epCtx, epCancel := context.WithCancel(context.Background())
	return &DesktopLocalWorkerManager{
		controlCLI: controlCLI,
		workersDir: defaultDesktopWorkersDir,
		startManaged: func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			return worker.StartManaged(ctx, cfg)
		},
		currentEpoch: &workerEpoch{
			id:     1,
			ctx:    epCtx,
			cancel: epCancel,
		},
		retiringEpochs: make(map[uint64]chan struct{}),
		activeWatchers: make(map[*managedEntry]struct{}),
		state:          desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED,
	}
}

func defaultDesktopWorkersDir() (string, error) {
	p, err := configPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "workers"), nil
}

func (m *DesktopLocalWorkerManager) dataDirFor(hubOrigin, userID string) (string, error) {
	base, err := m.workersDir()
	if err != nil {
		return "", fmt.Errorf("resolve desktop workers directory: %w", err)
	}
	sum := sha256.Sum256([]byte(hubOrigin + "|" + userID))
	return filepath.Join(base, fmt.Sprintf("%x", sum)), nil
}

func readLocalWorkerPreference(dataDir, hubOrigin, userID string) (localWorkerPreference, bool, error) {
	path := filepath.Join(dataDir, localWorkerPrefFileName)
	data, err := useronly.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return localWorkerPreference{}, false, nil
		}
		return localWorkerPreference{}, false, err
	}
	var pref localWorkerPreference
	if err := json.Unmarshal(data, &pref); err != nil {
		return localWorkerPreference{}, false, fmt.Errorf("parse %s: %w", path, err)
	}
	if pref.HubURL != hubOrigin || pref.UserID != userID {
		return localWorkerPreference{}, false, nil
	}
	return pref, true, nil
}

func writeLocalWorkerPreference(dataDir string, pref localWorkerPreference) error {
	if err := atomicfile.MkdirAllPrivate(dataDir); err != nil {
		return fmt.Errorf("create local worker directory: %w", err)
	}
	data, err := json.MarshalIndent(pref, "", "  ")
	if err != nil {
		return fmt.Errorf("encode local worker preference: %w", err)
	}
	path := filepath.Join(dataDir, localWorkerPrefFileName)
	if err := atomicfile.WriteFileDurable(path, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// SetDistributedProxy binds proxy as the current Distributed connection's Hub
// proxy, retiring any prior epoch cleanly.
func (m *DesktopLocalWorkerManager) SetDistributedProxy(proxy *HubProxy) {
	_, _ = m.resetEpoch(nil, nil, false, proxy, true)
}

// ResetConnectionSession retires the current auth session's local Worker only
// when proxy is still the active Distributed proxy. Called outside
// App.lifecycleMu after a browser sign-in completes.
func (m *DesktopLocalWorkerManager) ResetConnectionSession(proxy *HubProxy) {
	if proxy == nil {
		return
	}
	_, _ = m.resetEpoch(nil, proxy, false, nil, false)
}

// CloseAll retires the active local Worker and detaches the Distributed proxy.
// Called during Phase B teardown of disconnectAndStopLocalRuntime outside
// App.lifecycleMu.
func (m *DesktopLocalWorkerManager) CloseAll() {
	_, _ = m.resetEpoch(nil, nil, true, nil, false)
}

// ResetLocalWorker retires reqEpoch (or idempotently joins retiringEpochs[reqEpoch]
// when reqEpoch < currentEpoch.id), returning the latest reset epoch without
// acquiring opMu or checking Hub session cookies.
func (m *DesktopLocalWorkerManager) ResetLocalWorker(_ string, reqEpoch uint64) (uint64, error) {
	return m.resetEpoch(&reqEpoch, nil, false, nil, false)
}

func (m *DesktopLocalWorkerManager) resetEpoch(
	matchEpoch *uint64,
	matchProxy *HubProxy,
	clearProxy bool,
	nextProxy *HubProxy,
	setProxy bool,
) (uint64, error) {
	m.stateMu.Lock()
	if matchEpoch != nil {
		reqEpoch := *matchEpoch
		if reqEpoch == 0 {
			m.stateMu.Unlock()
			return 0, errors.New("reset_epoch must be non-zero")
		}
		if reqEpoch > m.currentEpoch.id {
			current := m.currentEpoch.id
			m.stateMu.Unlock()
			return 0, fmt.Errorf("reset_epoch %d is ahead of current epoch %d", reqEpoch, current)
		}
		if reqEpoch < m.currentEpoch.id {
			done := m.retiringEpochs[reqEpoch]
			m.stateMu.Unlock()
			if done != nil {
				<-done
			}
			m.stateMu.Lock()
			latest := m.currentEpoch.id
			m.stateMu.Unlock()
			return latest, nil
		}
	}
	if matchProxy != nil && m.distributedProxy != matchProxy {
		latest := m.currentEpoch.id
		m.stateMu.Unlock()
		return latest, nil
	}

	oldEntry := m.activeInstance
	m.activeInstance = nil
	oldEp := m.currentEpoch
	predecessor := m.latestReset

	newEpCtx, newEpCancel := context.WithCancel(context.Background())
	m.currentEpoch = &workerEpoch{
		id:     oldEp.id + 1,
		ctx:    newEpCtx,
		cancel: newEpCancel,
	}
	done := make(chan struct{})
	m.latestReset = done
	m.retiringEpochs[oldEp.id] = done
	if setProxy {
		m.distributedProxy = nextProxy
	} else if clearProxy {
		m.distributedProxy = nil
	}
	if oldEntry != nil {
		oldEntry.stopRequested.Store(true)
	}
	// Cancel oldEp immediately under stateMu without waiting behind opMu.
	oldEp.cancel()
	m.stateMu.Unlock()

	if oldEntry != nil && oldEntry.inst != nil {
		_ = oldEntry.inst.Stop()
	}
	oldEp.inFlight.Wait()

	m.joinActiveWatchers()
	if predecessor != nil {
		<-predecessor
	}

	var emit *desktoppb.LocalWorkerStatus
	m.stateMu.Lock()
	delete(m.retiringEpochs, oldEp.id)
	if m.latestReset == done {
		m.latestReset = nil
	}
	if m.activeInstance == nil {
		prevState := m.state
		m.enabled = false
		m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED
		m.workerID = ""
		m.errorMessage = ""
		m.statusHubOrigin = ""
		m.statusUserID = ""
		if prevState != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED &&
			prevState != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_UNSPECIFIED {
			emit = m.statusSnapshotLocked()
		}
	}
	latest := m.currentEpoch.id
	close(done)
	m.stateMu.Unlock()

	if emit != nil {
		m.emitStatus(emit)
	}
	return latest, nil
}

func (m *DesktopLocalWorkerManager) joinActiveWatchers() {
	m.stateMu.Lock()
	watchers := make([]chan struct{}, 0, len(m.activeWatchers))
	for w := range m.activeWatchers {
		watchers = append(watchers, w.watcherDone)
	}
	onJoin := m.onJoinWatcher
	m.stateMu.Unlock()
	for _, wd := range watchers {
		if onJoin != nil {
			onJoin()
		}
		<-wd
	}
}

// RunningInfo reports whether the Distributed local Worker is currently active
// and its registered Worker ID. Safe to call under App.lifecycleMu because it
// acquires only short-held stateMu.
func (m *DesktopLocalWorkerManager) RunningInfo() (bool, string) {
	if m == nil {
		return false, ""
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	switch m.state {
	case desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING,
		desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED,
		desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_RECONNECTING,
		desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING:
		return true, m.workerID
	default:
		return false, ""
	}
}

// InspectBusyWork inspects the active Distributed local Worker without holding
// stateMu or opMu across the process scan.
func (m *DesktopLocalWorkerManager) InspectBusyWork(ctx context.Context) busywork.Snapshot {
	if m == nil {
		return busywork.Snapshot{}
	}
	m.stateMu.Lock()
	var inst managedWorkerHandle
	if m.activeInstance != nil {
		inst = m.activeInstance.inst
	}
	m.stateMu.Unlock()
	if inst == nil {
		return busywork.Snapshot{}
	}
	return inst.InspectBusyWork(ctx)
}

// GetStatus returns the current local Worker status for (proxy, expectedUserID)
// without acquiring opMu or performing Hub session cookie checks.
func (m *DesktopLocalWorkerManager) GetStatus(proxy *HubProxy, expectedUserID string) (*desktoppb.LocalWorkerStatus, error) {
	expectedUserID = strings.TrimSpace(expectedUserID)
	if expectedUserID == "" {
		return nil, errors.New("expected_user_id is required")
	}
	if proxy == nil || proxy.base == nil {
		m.stateMu.Lock()
		epoch := m.currentEpoch.id
		m.stateMu.Unlock()
		return &desktoppb.LocalWorkerStatus{
			Enabled:    false,
			State:      desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED,
			ResetEpoch: epoch,
		}, nil
	}
	hubOrigin, err := canonicalHubOrigin(proxy.base)
	if err != nil {
		return nil, err
	}
	dataDir, err := m.dataDirFor(hubOrigin, expectedUserID)
	if err != nil {
		return nil, err
	}
	pref, _, prefErr := readLocalWorkerPreference(dataDir, hubOrigin, expectedUserID)
	if prefErr != nil {
		slog.Warn("local worker: failed to read persisted preference", "path", dataDir, "error", prefErr)
	}

	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.activeInstance != nil &&
		m.activeInstance.hubOrigin == hubOrigin &&
		m.activeInstance.userID == expectedUserID {
		return m.statusSnapshotLocked(), nil
	}
	if m.state == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING &&
		m.statusHubOrigin == hubOrigin &&
		m.statusUserID == expectedUserID {
		return m.statusSnapshotLocked(), nil
	}
	if m.state == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR &&
		m.statusHubOrigin == hubOrigin &&
		m.statusUserID == expectedUserID {
		return &desktoppb.LocalWorkerStatus{
			Enabled:      pref.Enabled,
			State:        desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR,
			ErrorMessage: m.errorMessage,
			ResetEpoch:   m.currentEpoch.id,
		}, nil
	}
	return &desktoppb.LocalWorkerStatus{
		Enabled:    pref.Enabled,
		State:      desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED,
		ResetEpoch: m.currentEpoch.id,
	}, nil
}

// ReconcileLocalWorker reads desktop-worker.json without modifying it, starting
// the local Worker only when persisted opt-in is already enabled.
func (m *DesktopLocalWorkerManager) ReconcileLocalWorker(
	requestCtx, connCtx, appCtx context.Context,
	proxy *HubProxy,
	expectedUserID string,
	reqEpoch uint64,
) (*desktoppb.LocalWorkerStatus, error) {
	return m.runStartOrReconcile(requestCtx, connCtx, appCtx, proxy, expectedUserID, reqEpoch, false)
}

// SetLocalWorkerEnabled toggles the per-account opt-in in desktop-worker.json
// and starts or stops the local Worker.
func (m *DesktopLocalWorkerManager) SetLocalWorkerEnabled(
	requestCtx, connCtx, appCtx context.Context,
	proxy *HubProxy,
	expectedUserID string,
	reqEpoch uint64,
	enabled bool,
) (*desktoppb.LocalWorkerStatus, error) {
	if enabled {
		return m.runStartOrReconcile(requestCtx, connCtx, appCtx, proxy, expectedUserID, reqEpoch, true)
	}
	return m.runDisable(requestCtx, connCtx, appCtx, proxy, expectedUserID, reqEpoch)
}

func (m *DesktopLocalWorkerManager) acquireEpochOp(
	requestCtx, connCtx, appCtx context.Context,
	reqEpoch uint64,
) (*workerEpoch, context.Context, func(), error) {
	if reqEpoch == 0 {
		return nil, nil, nil, errors.New("reset_epoch must be non-zero")
	}
	baseCtx, cancelBase := linkContexts(requestCtx, connCtx, appCtx)
	for {
		m.stateMu.Lock()
		resetWait := m.latestReset
		if resetWait == nil {
			if reqEpoch != m.currentEpoch.id {
				current := m.currentEpoch.id
				m.stateMu.Unlock()
				cancelBase()
				return nil, nil, nil, fmt.Errorf("stale reset_epoch %d (current %d)", reqEpoch, current)
			}
			ep := m.currentEpoch
			ep.inFlight.Add(1)
			m.stateMu.Unlock()

			opCtx, cancelOp := ctxutil.WithLinkedCancel(baseCtx, ep.ctx)
			release := func() {
				cancelOp()
				cancelBase()
				ep.inFlight.Done()
			}
			return ep, opCtx, release, nil
		}
		m.stateMu.Unlock()

		select {
		case <-resetWait:
		case <-baseCtx.Done():
			cancelBase()
			return nil, nil, nil, baseCtx.Err()
		}
	}
}

func linkContexts(ctxs ...context.Context) (context.Context, context.CancelFunc) {
	var base context.Context
	var cancels []context.CancelFunc
	for _, c := range ctxs {
		if c == nil {
			continue
		}
		if base == nil {
			base = c
			continue
		}
		next, cancel := ctxutil.WithLinkedCancel(base, c)
		base = next
		cancels = append(cancels, cancel)
	}
	if base == nil {
		base = context.Background()
	}
	return base, func() {
		for i := len(cancels) - 1; i >= 0; i-- {
			cancels[i]()
		}
	}
}

func (m *DesktopLocalWorkerManager) runDisable(
	requestCtx, connCtx, appCtx context.Context,
	proxy *HubProxy,
	expectedUserID string,
	reqEpoch uint64,
) (*desktoppb.LocalWorkerStatus, error) {
	expectedUserID = strings.TrimSpace(expectedUserID)
	if expectedUserID == "" {
		return nil, errors.New("expected_user_id is required")
	}
	if proxy == nil || proxy.base == nil {
		return nil, errors.New("distributed Hub connection is required")
	}
	hubOrigin, err := canonicalHubOrigin(proxy.base)
	if err != nil {
		return nil, err
	}
	dataDir, err := m.dataDirFor(hubOrigin, expectedUserID)
	if err != nil {
		return nil, err
	}

	ep, opCtx, releaseEpoch, err := m.acquireEpochOp(requestCtx, connCtx, appCtx, reqEpoch)
	if err != nil {
		return nil, err
	}
	defer releaseEpoch()

	if err := m.opMu.Lock(opCtx); err != nil {
		return nil, err
	}
	defer m.opMu.Unlock()

	var (
		toStop       *managedEntry
		emitStopping *desktoppb.LocalWorkerStatus
	)
	m.stateMu.Lock()
	if m.currentEpoch != ep {
		m.stateMu.Unlock()
		return nil, errors.New("local worker session was reset")
	}
	if m.activeInstance != nil &&
		m.activeInstance.hubOrigin == hubOrigin &&
		m.activeInstance.userID == expectedUserID {
		toStop = m.activeInstance
		toStop.stopRequested.Store(true)
		if m.state != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING {
			m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING
			m.errorMessage = ""
			emitStopping = m.statusSnapshotLocked()
		}
	}
	m.stateMu.Unlock()

	if emitStopping != nil {
		m.emitStatus(emitStopping)
	}
	if toStop != nil && toStop.inst != nil {
		_ = toStop.inst.Stop()
	}
	m.joinActiveWatchers()

	// Re-check epoch before persisting desktop-worker.json so a reset/account
	// switch cannot be clobbered by a canceled stop.
	m.stateMu.Lock()
	stillCurrent := m.currentEpoch == ep
	m.stateMu.Unlock()
	if !stillCurrent {
		return nil, errors.New("local worker session was reset")
	}

	if err := writeLocalWorkerPreference(dataDir, localWorkerPreference{
		HubURL:  hubOrigin,
		UserID:  expectedUserID,
		Enabled: false,
	}); err != nil {
		return nil, err
	}

	var emitFinal *desktoppb.LocalWorkerStatus
	m.stateMu.Lock()
	if m.currentEpoch != ep {
		m.stateMu.Unlock()
		return nil, errors.New("local worker session was reset")
	}
	prevState := m.state
	m.enabled = false
	m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED
	m.workerID = ""
	m.errorMessage = ""
	m.statusHubOrigin = hubOrigin
	m.statusUserID = expectedUserID
	status := m.statusSnapshotLocked()
	if prevState != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED &&
		prevState != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_UNSPECIFIED {
		emitFinal = status
	}
	m.stateMu.Unlock()

	if emitFinal != nil {
		m.emitStatus(emitFinal)
	}
	return status, nil
}

func (m *DesktopLocalWorkerManager) runStartOrReconcile(
	requestCtx, connCtx, appCtx context.Context,
	proxy *HubProxy,
	expectedUserID string,
	reqEpoch uint64,
	persistEnable bool,
) (*desktoppb.LocalWorkerStatus, error) {
	expectedUserID = strings.TrimSpace(expectedUserID)
	if expectedUserID == "" {
		return nil, errors.New("expected_user_id is required")
	}
	if proxy == nil || proxy.base == nil || proxy.endpoint == nil {
		return nil, errors.New("distributed Hub connection is required")
	}
	hubOrigin, err := canonicalHubOrigin(proxy.base)
	if err != nil {
		return nil, err
	}
	dataDir, err := m.dataDirFor(hubOrigin, expectedUserID)
	if err != nil {
		return nil, err
	}

	ep, opCtx, releaseEpoch, err := m.acquireEpochOp(requestCtx, connCtx, appCtx, reqEpoch)
	if err != nil {
		return nil, err
	}
	defer releaseEpoch()

	if err := m.opMu.Lock(opCtx); err != nil {
		return nil, err
	}
	defer m.opMu.Unlock()

	// Idempotent fast path: if a healthy local Worker already runs for the same
	// (hubOrigin, expectedUserID), return its live status without stopping it
	// or waiting on watcherDone.
	m.stateMu.Lock()
	if m.currentEpoch != ep {
		m.stateMu.Unlock()
		return nil, errors.New("local worker session was reset")
	}
	if m.activeInstance != nil &&
		!m.activeInstance.deregistered.Load() &&
		m.activeInstance.hubOrigin == hubOrigin &&
		m.activeInstance.userID == expectedUserID {
		status := m.statusSnapshotLocked()
		m.stateMu.Unlock()
		return status, nil
	}
	var foreign *managedEntry
	if m.activeInstance != nil && !m.activeInstance.deregistered.Load() {
		foreign = m.activeInstance
		foreign.stopRequested.Store(true)
	}
	m.stateMu.Unlock()

	// Reconcile is strictly read-only: stay DISABLED when desktop-worker.json
	// is absent or disabled.
	if !persistEnable {
		pref, exists, readErr := readLocalWorkerPreference(dataDir, hubOrigin, expectedUserID)
		if readErr != nil {
			return nil, readErr
		}
		if !exists || !pref.Enabled {
			m.stateMu.Lock()
			if m.currentEpoch != ep {
				m.stateMu.Unlock()
				return nil, errors.New("local worker session was reset")
			}
			m.stateMu.Unlock()
			return &desktoppb.LocalWorkerStatus{
				Enabled:    false,
				State:      desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED,
				ResetEpoch: ep.id,
			}, nil
		}
	}

	// Stop any mismatched running instance and join every exiting watcher before
	// mutating desktop-worker.json or calling worker.StartManaged.
	if foreign != nil && foreign.inst != nil {
		_ = foreign.inst.Stop()
	}
	m.joinActiveWatchers()

	if err := opCtx.Err(); err != nil {
		return nil, err
	}

	// Snapshot proxy.jar once into an isolated HTTP client and verify
	// GetCurrentUser == expectedUserID before EVERY start (including warm
	// restarts reusing state.json).
	snapshotClient, err := snapshotProxyHTTPClient(proxy)
	if err != nil {
		return nil, err
	}
	if err := verifySessionUser(opCtx, snapshotClient, proxy.baseURL, expectedUserID); err != nil {
		return nil, err
	}

	m.stateMu.Lock()
	stillCurrent := m.currentEpoch == ep && m.distributedProxy == proxy
	m.stateMu.Unlock()
	if !stillCurrent || opCtx.Err() != nil {
		return nil, errors.New("local worker session changed before startup")
	}

	if persistEnable {
		if err := writeLocalWorkerPreference(dataDir, localWorkerPreference{
			HubURL:  hubOrigin,
			UserID:  expectedUserID,
			Enabled: true,
		}); err != nil {
			return nil, err
		}
	}

	// Emit STARTING before calling worker.StartManaged.
	var emitStarting *desktoppb.LocalWorkerStatus
	m.stateMu.Lock()
	if m.currentEpoch != ep {
		m.stateMu.Unlock()
		return nil, errors.New("local worker session was reset")
	}
	m.enabled = true
	m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING
	m.workerID = ""
	m.errorMessage = ""
	m.statusHubOrigin = hubOrigin
	m.statusUserID = expectedUserID
	emitStarting = m.statusSnapshotLocked()
	m.stateMu.Unlock()
	m.emitStatus(emitStarting)

	// Allocate entry BEFORE worker.StartManaged so fast loopback
	// OnConnectionState and early OnDeregister callbacks record against entry.
	entry := &managedEntry{
		proxy:       proxy,
		hubOrigin:   hubOrigin,
		userID:      expectedUserID,
		dataDir:     dataDir,
		watcherDone: make(chan struct{}),
	}

	rpcClient := connect.NewClient(connecthttp.NewTransport(snapshotClient, proxy.baseURL, connecthttp.WithReadMaxBytes(0)))
	workerMgmtClient := leapmuxv1connect.NewWorkerManagementServiceClient(rpcClient)
	managedCfg := worker.ManagedConfig{
		DataDir:     dataDir,
		HubEndpoint: proxy.endpoint, // Cookie-free endpoint.
		ControlCLI:  m.controlCLI,
		SshEnabled:  true,
		MintRegistrationKey: func(mintCtx context.Context) (string, error) {
			callCtx, cancel := context.WithTimeout(mintCtx, localWorkerHubTimeout)
			defer cancel()
			resp, err := workerMgmtClient.CreateRegistrationKey(callCtx, &leapmuxv1.CreateRegistrationKeyRequest{})
			if err != nil {
				return "", err
			}
			return resp.GetRegistrationKey(), nil
		},
		RevokeRegistrationKey: func(_ context.Context, registrationKey string) error {
			callCtx, cancel := context.WithTimeout(context.Background(), localWorkerRevokeBudget)
			defer cancel()
			_, err := workerMgmtClient.RevokeRegistrationKey(callCtx, &leapmuxv1.RevokeRegistrationKeyRequest{
				RegistrationKey: registrationKey,
			})
			if connect.CodeOf(err) == connect.CodeNotFound {
				return nil
			}
			return err
		},
		OnConnectionState: func(cs worker.ConnectionState) {
			var emit *desktoppb.LocalWorkerStatus
			m.stateMu.Lock()
			if !entry.stopRequested.Load() && !entry.deregistered.Load() {
				csCopy := cs
				entry.lastConnState = &csCopy
				if m.activeInstance == entry {
					applyLocalWorkerConnStateLocked(m, csCopy)
					emit = m.statusSnapshotLocked()
				}
			}
			m.stateMu.Unlock()
			if emit != nil {
				m.emitStatus(emit)
			}
		},
		OnDeregister: func() error {
			var emit *desktoppb.LocalWorkerStatus
			m.stateMu.Lock()
			entry.deregistered.Store(true)
			if m.activeInstance == entry && !entry.stopRequested.Load() {
				m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING
				m.errorMessage = ""
				emit = m.statusSnapshotLocked()
			}
			m.stateMu.Unlock()
			if emit != nil {
				m.emitStatus(emit)
			}
			return nil
		},
	}

	inst, startErr := m.startManaged(opCtx, managedCfg)
	if startErr != nil {
		var emitErr *desktoppb.LocalWorkerStatus
		m.stateMu.Lock()
		if m.currentEpoch == ep && m.activeInstance == nil {
			m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR
			m.workerID = ""
			m.errorMessage = startErr.Error()
			m.statusHubOrigin = hubOrigin
			m.statusUserID = expectedUserID
			emitErr = m.statusSnapshotLocked()
		}
		m.stateMu.Unlock()
		if emitErr != nil {
			m.emitStatus(emitErr)
		}
		return nil, startErr
	}

	m.stateMu.Lock()
	if m.currentEpoch != ep || m.distributedProxy != proxy || connCtx.Err() != nil || appCtx.Err() != nil {
		entry.stopRequested.Store(true)
		m.stateMu.Unlock()
		_ = inst.Stop()
		_ = inst.Wait()
		return nil, errors.New("local worker start superseded by session reset")
	}

	entry.inst = inst
	m.activeInstance = entry
	m.activeWatchers[entry] = struct{}{}
	m.enabled = true
	m.workerID = inst.WorkerID()
	m.statusHubOrigin = hubOrigin
	m.statusUserID = expectedUserID
	switch {
	case entry.deregistered.Load():
		m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING
		m.errorMessage = ""
	case entry.lastConnState != nil:
		applyLocalWorkerConnStateLocked(m, *entry.lastConnState)
	default:
		m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING
		m.errorMessage = ""
	}
	status := m.statusSnapshotLocked()
	m.stateMu.Unlock()

	// Emit the initial installed status BEFORE starting watchEntry so an
	// already-deregistered or immediate-exit watcher never emits DISABLED/ERROR
	// ahead of the initial status event.
	m.emitStatus(status)
	go m.watchEntry(entry)

	return status, nil
}

func (m *DesktopLocalWorkerManager) watchEntry(entry *managedEntry) {
	waitErr := entry.inst.Wait()

	if entry.deregistered.Load() {
		if prefErr := writeLocalWorkerPreference(entry.dataDir, localWorkerPreference{
			HubURL:  entry.hubOrigin,
			UserID:  entry.userID,
			Enabled: false,
		}); prefErr != nil {
			slog.Warn("local worker: failed to persist disabled preference after Hub deregister",
				"data_dir", entry.dataDir, "error", prefErr)
		}
	}

	var emit *desktoppb.LocalWorkerStatus
	m.stateMu.Lock()
	if m.activeInstance == entry {
		m.activeInstance = nil
		m.workerID = ""
		switch {
		case entry.deregistered.Load():
			m.enabled = false
			m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED
			m.errorMessage = ""
		case waitErr != nil && !entry.stopRequested.Load():
			m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR
			m.errorMessage = waitErr.Error()
			m.statusHubOrigin = entry.hubOrigin
			m.statusUserID = entry.userID
		default:
			m.enabled = false
			m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED
			m.errorMessage = ""
		}
		emit = m.statusSnapshotLocked()
	}
	m.stateMu.Unlock()

	// Emit the final status BEFORE removing entry from activeWatchers and
	// closing watcherDone so any subsequent SetLocalWorkerEnabled(true) joining
	// activeWatchers observes all cleanup side effects completed.
	if emit != nil {
		m.emitStatus(emit)
	}

	m.stateMu.Lock()
	delete(m.activeWatchers, entry)
	close(entry.watcherDone)
	m.stateMu.Unlock()
}

func applyLocalWorkerConnStateLocked(m *DesktopLocalWorkerManager, cs worker.ConnectionState) {
	if cs.Connected {
		m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED
		m.errorMessage = ""
		return
	}
	m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_RECONNECTING
	if cs.Err != nil {
		m.errorMessage = cs.Err.Error()
	} else {
		m.errorMessage = ""
	}
}

func (m *DesktopLocalWorkerManager) statusSnapshotLocked() *desktoppb.LocalWorkerStatus {
	return &desktoppb.LocalWorkerStatus{
		Enabled:      m.enabled,
		State:        m.state,
		WorkerId:     m.workerID,
		ErrorMessage: m.errorMessage,
		ResetEpoch:   m.currentEpoch.id,
	}
}

func (m *DesktopLocalWorkerManager) emitStatus(status *desktoppb.LocalWorkerStatus) {
	if m.onStatus == nil || status == nil {
		return
	}
	m.onStatus(&desktoppb.LocalWorkerStatus{
		Enabled:      status.GetEnabled(),
		State:        status.GetState(),
		WorkerId:     status.GetWorkerId(),
		ErrorMessage: status.GetErrorMessage(),
		ResetEpoch:   status.GetResetEpoch(),
	})
}

func snapshotProxyHTTPClient(proxy *HubProxy) (*http.Client, error) {
	if proxy == nil || proxy.endpoint == nil || proxy.base == nil {
		return nil, errors.New("distributed Hub proxy is unavailable")
	}
	client := proxy.endpoint.StreamClient()
	if proxy.jar != nil {
		client.Jar = proxy.jar.snapshot(proxy.base)
	}
	client.CheckRedirect = pinRedirectsToOrigin(proxy.baseURL)
	return client, nil
}

func verifySessionUser(ctx context.Context, client *http.Client, baseURL, expectedUserID string) error {
	rpcClient := connect.NewClient(connecthttp.NewTransport(client, baseURL, connecthttp.WithReadMaxBytes(0)))
	authClient := leapmuxv1connect.NewAuthServiceClient(rpcClient)
	callCtx, cancel := context.WithTimeout(ctx, localWorkerHubTimeout)
	defer cancel()
	resp, err := authClient.GetCurrentUser(callCtx, &leapmuxv1.GetCurrentUserRequest{})
	if err != nil {
		return fmt.Errorf("verify Hub session before starting local Worker: %w", err)
	}
	actualUserID := strings.TrimSpace(resp.GetSessionReport().GetUser().GetId())
	if actualUserID == "" || actualUserID != expectedUserID {
		return fmt.Errorf("authenticated Hub user %q does not match expected user %q", actualUserID, expectedUserID)
	}
	return nil
}
