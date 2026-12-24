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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/google/uuid"
	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/ctxutil"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/leapmux/leapmux/worker"
	"github.com/leapmux/leapmux/worker/busywork"
	"google.golang.org/protobuf/proto"
)

const (
	localWorkerPrefFileName = "desktop-worker.json"
	localWorkerHubTimeout   = 15 * time.Second
	localWorkerRevokeBudget = 10 * time.Second
)

// errElevationRequired means that the Hub wants a proven factor before it registers this
// computer. Only the webview can ask for one.
var errElevationRequired = errors.New("the Hub needs a recently proven factor")

// elevationRequiredText is the status of a local Worker that the Hub refused with
// errElevationRequired. The user reads it, so it says what to do.
const elevationRequiredText = "Verify your identity to use this computer as a Worker."

type localWorkerPreference struct {
	HubURL  string `json:"hub_url"`
	UserID  string `json:"user_id"`
	Enabled bool   `json:"enabled"`
	// RefuseWorkerCalls refuses the agents and terminals on the user's other
	// Workers. An absent field accepts them, which is the default of the Worker
	// option accept_worker_calls.
	RefuseWorkerCalls bool `json:"refuse_worker_calls"`
}

// managedWorkerHandle is the lifecycle surface of a running managed Worker.
// Production wraps *worker.ManagedInstance; tests inject deterministic fakes.
type managedWorkerHandle interface {
	AdmitReviewedStop(context.Context, string, func() error) error
	WorkerID() string
	WakeReconnect()
	SetRefuseWorkerCalls(refuse bool)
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
	disablePending bool // guarded by stateMu
	instanceID     string
	proxy          *HubProxy
	hubOrigin      string
	userID         string
	dataDir        string
	inst           managedWorkerHandle
	deregistered   atomic.Bool
	stopRequested  atomic.Bool
	lastConnState  *worker.ConnectionState // guarded by DesktopLocalWorkerManager.stateMu
	watcherDone    chan struct{}
}

// DesktopLocalWorkerManager manages the opt-in in-process local Worker for
// Desktop Distributed mode.
//
// Locking discipline:
//   - opMu serializes start, stop and wake operations. SidecarInfo,
//     InspectBusyWork, GetStatus, OnConnectionState, OnDeregister, and every
//     reset path NEVER acquire opMu.
//   - emitMu serializes onStatus delivery outside stateMu so emitted status
//     frames follow the exact order of stateMu transitions. flushStatuses
//     acquires emitMu, briefly locks stateMu to dequeue one snapshot, and
//     releases stateMu before calling onStatus. NEVER acquire emitMu while
//     holding stateMu.
//   - stateMu protects only in-memory epoch, instance, watcher, pending status
//     queue, and status bookkeeping. It is NEVER held across
//     worker.StartManaged, Stop, Wait, SetRefuseWorkerCalls, watcher joins,
//     onStatus delivery, or Hub RPCs.
//   - prefMu makes the read and the write of desktop-worker.json one step in
//     updatePreference, because watchEntry writes the file without opMu. NEVER
//     acquire prefMu while holding stateMu.
type DesktopLocalWorkerManager struct {
	savePreference    func(string, localWorkerPreference) error
	controlCLI        string
	workersDir        func() (string, error)
	startManaged      func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error)
	newSnapshotClient func(proxy *HubProxy) (*http.Client, error)
	onStatus          func(*desktoppb.LocalWorkerStatus)
	onJoinWatcher     func()
	// sshAuthBroker returns the broker that a new managed Worker receives, or
	// nil. lockSshCredentials locks the sidecar's in-memory SSH credentials.
	// Both are fixed at construction, and either can be nil.
	sshAuthBroker      func() sshworker.InteractiveAuthBroker
	lockSshCredentials func()

	opMu   ctxutil.Mutex
	emitMu ctxutil.Mutex
	prefMu ctxutil.Mutex

	stateMu          sync.Mutex
	distributedProxy *HubProxy
	currentEpoch     *workerEpoch
	latestReset      chan struct{}
	retiringEpochs   map[uint64]chan struct{}
	activeInstance   *managedEntry
	activeWatchers   map[*managedEntry]struct{}
	pendingStatuses  []*desktoppb.LocalWorkerStatus

	enabled bool
	// refuseWorkerCalls is the rule that the running local Worker applies, or else
	// the stored choice of the account of the status.
	refuseWorkerCalls bool
	state             desktoppb.LocalWorkerState
	workerID          string
	errorMessage      string
	statusHubOrigin   string
	statusUserID      string
}

// NewDesktopLocalWorkerManager creates a manager ready for Distributed-mode
// connections. sshAuthBroker supplies the interactive SSH authentication broker
// of each managed Worker it starts, and lockSshCredentials locks the
// credentials when the active Worker stops. Either can be nil, for a manager
// without interactive SSH authentication.
func NewDesktopLocalWorkerManager(controlCLI string, sshAuthBroker func() sshworker.InteractiveAuthBroker, lockSshCredentials func()) *DesktopLocalWorkerManager {
	epCtx, epCancel := context.WithCancel(context.Background())
	return &DesktopLocalWorkerManager{
		savePreference:     writeLocalWorkerPreference,
		controlCLI:         controlCLI,
		sshAuthBroker:      sshAuthBroker,
		lockSshCredentials: lockSshCredentials,
		workersDir:         defaultDesktopWorkersDir,
		startManaged: func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			return worker.StartManaged(ctx, cfg)
		},
		newSnapshotClient: snapshotProxyHTTPClient,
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

func (m *DesktopLocalWorkerManager) getSshAuthBroker() sshworker.InteractiveAuthBroker {
	if m.sshAuthBroker == nil {
		return nil
	}
	return m.sshAuthBroker()
}

func (m *DesktopLocalWorkerManager) invokeSshAuthLock() {
	if m.lockSshCredentials != nil {
		m.lockSshCredentials()
	}
}

// defaultDesktopWorkersDir is the parent of the data directories of the local
// Workers, which hold their databases, keys, and state. It sits in the data
// root of the account, beside the data of each mode, because the
// configuration root holds configuration only.
func defaultDesktopWorkersDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(accountpaths.DataRootIn(os.Getenv, home), "desktop", "workers"), nil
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

// updatePreference changes the stored preference of one account and returns the
// result. Every writer goes through it, so a writer that sets one field keeps the
// others. It refuses to replace a file that it cannot read: the file can hold a
// refusal of the user's other Workers, and a new file would drop it without a word.
func (m *DesktopLocalWorkerManager) updatePreference(dataDir, hubOrigin, userID string, change func(*localWorkerPreference)) (localWorkerPreference, error) {
	_ = m.prefMu.Lock(context.Background())
	defer m.prefMu.Unlock()
	pref, _, err := readLocalWorkerPreference(dataDir, hubOrigin, userID)
	if err != nil {
		return localWorkerPreference{}, err
	}
	pref.HubURL, pref.UserID = hubOrigin, userID
	change(&pref)
	if err := m.savePreference(dataDir, pref); err != nil {
		return localWorkerPreference{}, err
	}
	return pref, nil
}

type epochProxyAction uint8

const (
	epochProxyKeep epochProxyAction = iota
	epochProxyClear
	epochProxySet
)

type resetEpochRequest struct {
	matchEpoch  *uint64
	matchProxy  *HubProxy
	proxyAction epochProxyAction
	nextProxy   *HubProxy
}

// SetDistributedProxy binds proxy as the current Distributed connection's Hub
// proxy, retiring any prior epoch cleanly.
func (m *DesktopLocalWorkerManager) SetDistributedProxy(proxy *HubProxy) {
	_, _ = m.resetEpoch(resetEpochRequest{
		proxyAction: epochProxySet,
		nextProxy:   proxy,
	})
}

// DetachDistributedProxy clears proxy when it is still the active Distributed
// proxy, rolling back a ConnectDistributed that failed or was cancelled before
// committing the connection.
func (m *DesktopLocalWorkerManager) DetachDistributedProxy(proxy *HubProxy) {
	if proxy == nil {
		return
	}
	_, _ = m.resetEpoch(resetEpochRequest{
		matchProxy:  proxy,
		proxyAction: epochProxyClear,
	})
}

// ResetConnectionSession retires the current auth session's local Worker only
// when proxy is still the active Distributed proxy. Called outside
// App.lifecycleMu after a browser sign-in completes.
func (m *DesktopLocalWorkerManager) ResetConnectionSession(proxy *HubProxy) {
	if proxy == nil {
		return
	}
	_, _ = m.resetEpoch(resetEpochRequest{
		matchProxy:  proxy,
		proxyAction: epochProxyKeep,
	})
}

// CloseAll retires the active local Worker and detaches the Distributed proxy.
// Called during Phase B teardown of disconnectAndStopLocalRuntime outside
// App.lifecycleMu.
func (m *DesktopLocalWorkerManager) CloseAll() {
	_, _ = m.resetEpoch(resetEpochRequest{
		proxyAction: epochProxyClear,
	})
}

// ResetLocalWorker retires reqEpoch (or idempotently joins retiringEpochs[reqEpoch]
// when reqEpoch < currentEpoch.id), returning the latest reset epoch without
// acquiring opMu or checking Hub session cookies.
func (m *DesktopLocalWorkerManager) ResetLocalWorker(reqEpoch uint64) (uint64, error) {
	return m.resetEpoch(resetEpochRequest{
		matchEpoch:  &reqEpoch,
		proxyAction: epochProxyKeep,
	})
}

func (m *DesktopLocalWorkerManager) resetEpoch(req resetEpochRequest) (uint64, error) {
	m.stateMu.Lock()
	if req.matchEpoch != nil {
		reqEpoch := *req.matchEpoch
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
			m.flushStatuses()
			m.stateMu.Lock()
			latest := m.currentEpoch.id
			m.stateMu.Unlock()
			return latest, nil
		}
	}
	if req.matchProxy != nil && m.distributedProxy != req.matchProxy {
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
	switch req.proxyAction {
	case epochProxySet:
		m.distributedProxy = req.nextProxy
	case epochProxyClear:
		m.distributedProxy = nil
	case epochProxyKeep:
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

	// Lock SSH credentials outside stateMu BEFORE clearing retiringEpochs /
	// latestReset and closing done so replayed resets, chained resets, and
	// successor acquireEpochOp waiters cannot unblock while unlocked vault
	// credentials remain.
	m.invokeSshAuthLock()

	m.stateMu.Lock()
	delete(m.retiringEpochs, oldEp.id)
	if m.latestReset == done {
		m.latestReset = nil
	}
	if m.activeInstance == nil {
		prevState := m.state
		m.enabled = false
		m.refuseWorkerCalls = false
		m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED
		m.workerID = ""
		m.errorMessage = ""
		m.statusHubOrigin = ""
		m.statusUserID = ""
		if prevState != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED &&
			prevState != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_UNSPECIFIED {
			m.enqueueStatusLocked(m.statusSnapshotLocked())
		}
	}
	latest := m.currentEpoch.id
	close(done)
	m.stateMu.Unlock()

	m.flushStatuses()
	return latest, nil
}

func (m *DesktopLocalWorkerManager) joinActiveWatchers() {
	m.joinWatchers(func(*managedEntry) bool { return true })
}

func (m *DesktopLocalWorkerManager) joinActiveWatchersFor(hubOrigin, userID string) {
	m.joinWatchers(func(w *managedEntry) bool {
		return w.hubOrigin == hubOrigin && w.userID == userID
	})
}

func (m *DesktopLocalWorkerManager) joinWatchers(match func(*managedEntry) bool) {
	m.stateMu.Lock()
	watchers := make([]chan struct{}, 0, len(m.activeWatchers))
	for w := range m.activeWatchers {
		if match(w) {
			watchers = append(watchers, w.watcherDone)
		}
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
	hubOrigin, err := huburl.Origin(proxy.base)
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
	if (m.state == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING || m.state == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING) &&
		m.statusHubOrigin == hubOrigin &&
		m.statusUserID == expectedUserID {
		return m.statusSnapshotLocked(), nil
	}
	if m.state == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR &&
		m.statusHubOrigin == hubOrigin &&
		m.statusUserID == expectedUserID {
		if prefErr != nil {
			pref.Enabled = m.enabled
			pref.RefuseWorkerCalls = m.refuseWorkerCalls
		}
		return &desktoppb.LocalWorkerStatus{
			Enabled:           pref.Enabled,
			State:             desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR,
			ErrorMessage:      m.errorMessage,
			ResetEpoch:        m.currentEpoch.id,
			RefuseWorkerCalls: pref.RefuseWorkerCalls,
		}, nil
	}
	return &desktoppb.LocalWorkerStatus{
		Enabled:           pref.Enabled,
		State:             desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED,
		ResetEpoch:        m.currentEpoch.id,
		RefuseWorkerCalls: pref.RefuseWorkerCalls,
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

// WakeLocalWorkerReconnect skips a retry delay only for the displayed instance.
func (m *DesktopLocalWorkerManager) WakeLocalWorkerReconnect(
	requestCtx, connCtx, appCtx context.Context,
	proxy *HubProxy, expectedUserID string, reqEpoch uint64, workerID, instanceID string,
) (*desktoppb.LocalWorkerStatus, error) {
	if strings.TrimSpace(workerID) == "" || strings.TrimSpace(instanceID) == "" {
		return nil, errors.New("worker_id and instance_id are required")
	}
	op, err := m.beginAccountOp(requestCtx, connCtx, appCtx, proxy, expectedUserID, reqEpoch, true)
	if err != nil {
		return nil, err
	}
	defer op.release()

	// Reset bypasses opMu. Keep the identity check and nonblocking wake together.
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if err := op.ctx.Err(); err != nil {
		return nil, err
	}
	entry := m.activeInstance
	if m.currentEpoch != op.epoch || m.distributedProxy != proxy || !m.enabled ||
		entry == nil || entry.inst == nil || entry.proxy != proxy || entry.hubOrigin != op.hubOrigin ||
		entry.userID != op.userID || entry.instanceID != instanceID || m.workerID != workerID ||
		entry.stopRequested.Load() || entry.deregistered.Load() {
		return nil, errors.New("the local Worker instance is no longer active")
	}
	switch m.state {
	case desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_RECONNECTING:
		entry.inst.WakeReconnect()
	case desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED:
		// The Worker recovered while the request was in flight.
	default:
		return nil, errors.New("the local Worker is not reconnecting")
	}
	return m.statusSnapshotLocked(), nil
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
	return m.runDisable(requestCtx, connCtx, appCtx, proxy, expectedUserID, reqEpoch, nil)
}

// SetRefuseWorkerCalls stores whether the local Worker refuses the agents and
// terminals on the user's other Workers. A local Worker that runs applies the
// change immediately, without a restart, so its agents and terminals continue.
// It never starts or stops the local Worker.
func (m *DesktopLocalWorkerManager) SetRefuseWorkerCalls(
	requestCtx, connCtx, appCtx context.Context,
	proxy *HubProxy,
	expectedUserID string,
	reqEpoch uint64,
	refuse bool,
) (*desktoppb.LocalWorkerStatus, error) {
	op, err := m.beginAccountOp(requestCtx, connCtx, appCtx, proxy, expectedUserID, reqEpoch, false)
	if err != nil {
		return nil, err
	}
	defer op.release()

	// Store the choice first. The running Worker then never applies a rule that
	// its next start does not know.
	if _, err := m.updatePreference(op.dataDir, op.hubOrigin, op.userID, func(pref *localWorkerPreference) {
		pref.RefuseWorkerCalls = refuse
	}); err != nil {
		return nil, fmt.Errorf("could not save the setting: %w", err)
	}

	// opMu excludes a start, so an instance that is absent here stays absent.
	m.stateMu.Lock()
	entry := m.activeInstance
	m.stateMu.Unlock()
	if entry != nil && entry.hubOrigin == op.hubOrigin && entry.userID == op.userID {
		entry.inst.SetRefuseWorkerCalls(refuse)
	}

	m.stateMu.Lock()
	if m.currentEpoch != op.epoch {
		m.stateMu.Unlock()
		return nil, errors.New("local worker session was reset")
	}
	if m.statusHubOrigin == op.hubOrigin && m.statusUserID == op.userID {
		m.refuseWorkerCalls = refuse
		// Each error status also goes to the log file as a failure of the local
		// Worker. This is none, so only the reply carries the status then.
		if m.state != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR {
			m.enqueueStatusLocked(m.statusSnapshotLocked())
		}
	}
	m.stateMu.Unlock()
	m.flushStatuses()
	return m.GetStatus(proxy, op.userID)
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
		for _, cancel := range slices.Backward(cancels) {
			cancel()
		}
	}
}

type localWorkerOpScope struct {
	userID    string
	hubOrigin string
	dataDir   string
	epoch     *workerEpoch
	ctx       context.Context
	release   func()
}

func (m *DesktopLocalWorkerManager) beginAccountOp(
	requestCtx, connCtx, appCtx context.Context,
	proxy *HubProxy,
	expectedUserID string,
	reqEpoch uint64,
	requireEndpoint bool,
) (*localWorkerOpScope, error) {
	userID := strings.TrimSpace(expectedUserID)
	if userID == "" {
		return nil, errors.New("expected_user_id is required")
	}
	if proxy == nil || proxy.base == nil || (requireEndpoint && proxy.endpoint == nil) {
		return nil, errors.New("distributed Hub connection is required")
	}
	hubOrigin, err := huburl.Origin(proxy.base)
	if err != nil {
		return nil, err
	}
	dataDir, err := m.dataDirFor(hubOrigin, userID)
	if err != nil {
		return nil, err
	}

	ep, opCtx, releaseEpoch, err := m.acquireEpochOp(requestCtx, connCtx, appCtx, reqEpoch)
	if err != nil {
		return nil, err
	}
	if err := m.opMu.Lock(opCtx); err != nil {
		releaseEpoch()
		return nil, err
	}
	return &localWorkerOpScope{
		userID:    userID,
		hubOrigin: hubOrigin,
		dataDir:   dataDir,
		epoch:     ep,
		ctx:       opCtx,
		release: func() {
			m.opMu.Unlock()
			releaseEpoch()
		},
	}, nil
}

// DisableReviewedWorker requires the reviewed active instance. Preferences
// can still disable startup when there is no running instance.
func (m *DesktopLocalWorkerManager) DisableReviewedWorker(requestCtx, connCtx, appCtx context.Context, proxy *HubProxy, user string, epoch uint64, guard *desktoppb.LocalWorkerStopReview) (*desktoppb.LocalWorkerStatus, error) {
	if strings.TrimSpace(guard.GetWorkerId()) == "" || strings.TrimSpace(guard.GetInstanceId()) == "" || strings.TrimSpace(guard.GetReviewId()) == "" {
		return nil, errors.New("a complete local Worker review is required")
	}
	return m.runDisable(requestCtx, connCtx, appCtx, proxy, user, epoch, guard)
}

func (m *DesktopLocalWorkerManager) matchesReviewLocked(op *localWorkerOpScope, proxy *HubProxy, entry *managedEntry, guard *desktoppb.LocalWorkerStopReview) bool {
	return op.ctx.Err() == nil && m.currentEpoch == op.epoch && m.distributedProxy == proxy && m.enabled && m.state == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED &&
		entry != nil && m.activeInstance == entry && entry.proxy == proxy && entry.userID == op.userID && entry.hubOrigin == op.hubOrigin && entry.inst != nil &&
		entry.instanceID == guard.InstanceId && m.workerID == guard.WorkerId && !entry.stopRequested.Load() && !entry.deregistered.Load()
}

func (m *DesktopLocalWorkerManager) markDisableLocked(entry *managedEntry) {
	entry.disablePending = true
	entry.stopRequested.Store(true)
	if m.state != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING {
		m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING
		m.errorMessage = ""
		m.enqueueStatusLocked(m.statusSnapshotLocked())
	}
}

func (m *DesktopLocalWorkerManager) runDisable(
	requestCtx, connCtx, appCtx context.Context,
	proxy *HubProxy,
	expectedUserID string,
	reqEpoch uint64,
	guard *desktoppb.LocalWorkerStopReview,
) (*desktoppb.LocalWorkerStatus, error) {
	op, err := m.beginAccountOp(requestCtx, connCtx, appCtx, proxy, expectedUserID, reqEpoch, guard != nil)
	if err != nil {
		return nil, err
	}
	defer op.release()
	if guard != nil {
		client, err := m.snapshotClientFor(proxy)
		if err != nil {
			return nil, err
		}
		if err := verifySessionUser(op.ctx, client, proxy.baseURL, op.userID); err != nil {
			return nil, err
		}
	}
	m.stateMu.Lock()
	if m.currentEpoch != op.epoch || op.ctx.Err() != nil {
		m.stateMu.Unlock()
		return nil, errors.New("local worker session was reset")
	}
	entry := m.activeInstance
	if guard != nil {
		valid := m.matchesReviewLocked(op, proxy, entry, guard)
		m.stateMu.Unlock()
		if !valid {
			return nil, errors.New("the reviewed Worker is no longer connected")
		}
		if err := entry.inst.AdmitReviewedStop(op.ctx, guard.ReviewId, func() error {
			m.stateMu.Lock()
			defer m.stateMu.Unlock()
			if !m.matchesReviewLocked(op, proxy, entry, guard) {
				return errors.New("the local Worker changed during review")
			}
			m.markDisableLocked(entry)
			return nil
		}); err != nil {
			return nil, err
		}
	} else {
		if entry != nil && entry.hubOrigin == op.hubOrigin && entry.userID == op.userID {
			m.markDisableLocked(entry)
		} else {
			entry = nil
		}
		m.stateMu.Unlock()
	}

	var stopErr error
	if entry != nil {
		m.flushStatuses()
		if entry.inst != nil {
			stopErr = entry.inst.Stop()
		}
	}
	m.joinActiveWatchersFor(op.hubOrigin, op.userID)

	// Reset can retire the epoch without opMu. Once this decision wins,
	// retirement waits for the original account's write through op.release.
	m.stateMu.Lock()
	current := m.currentEpoch == op.epoch && (entry == nil || entry.disablePending && m.activeInstance == nil) && (guard == nil || m.distributedProxy == proxy)
	m.stateMu.Unlock()
	if !current {
		return nil, errors.Join(stopErr, errors.New("local worker session was reset"))
	}
	persisted, saveErr := m.updatePreference(op.dataDir, op.hubOrigin, op.userID, func(pref *localWorkerPreference) {
		pref.Enabled = false
	})
	var readErr error
	if saveErr != nil {
		persisted, _, readErr = readLocalWorkerPreference(op.dataDir, op.hubOrigin, op.userID)
		if readErr != nil {
			persisted.Enabled = entry != nil
		}
		saveErr = fmt.Errorf("could not save the local Worker setting. The Worker may start again: %w", errors.Join(saveErr, readErr))
	}
	resultErr := errors.Join(stopErr, saveErr)
	m.stateMu.Lock()
	if m.currentEpoch != op.epoch || guard != nil && m.distributedProxy != proxy {
		m.stateMu.Unlock()
		return nil, errors.Join(resultErr, errors.New("local worker session was reset during the preference write"))
	}
	if entry != nil {
		entry.disablePending = false
	}
	status := &desktoppb.LocalWorkerStatus{
		State:             desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED,
		ResetEpoch:        op.epoch.id,
		RefuseWorkerCalls: persisted.RefuseWorkerCalls,
	}
	if m.activeInstance == nil {
		previous := m.state
		m.enabled = persisted.Enabled
		if readErr == nil {
			m.refuseWorkerCalls = persisted.RefuseWorkerCalls
		}
		m.state = status.State
		m.workerID = ""
		m.errorMessage = ""
		m.statusHubOrigin = op.hubOrigin
		m.statusUserID = op.userID
		if resultErr != nil {
			m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR
			m.errorMessage = resultErr.Error()
		}
		status = m.statusSnapshotLocked()
		if resultErr != nil || previous != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED && previous != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_UNSPECIFIED {
			m.enqueueStatusLocked(status)
		}
	}
	m.stateMu.Unlock()
	m.flushStatuses()
	if entry == nil {
		m.invokeSshAuthLock()
	}
	if resultErr != nil {
		return nil, resultErr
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
	op, err := m.beginAccountOp(requestCtx, connCtx, appCtx, proxy, expectedUserID, reqEpoch, true)
	if err != nil {
		return nil, err
	}
	defer op.release()

	// Idempotent fast path: if a healthy local Worker already runs for the same
	// (hubOrigin, userID), return its live status without stopping it or
	// waiting on watcherDone.
	var (
		foreign      *managedEntry
		emitStopping bool
	)
	m.stateMu.Lock()
	if m.currentEpoch != op.epoch {
		m.stateMu.Unlock()
		return nil, errors.New("local worker session was reset")
	}
	if m.activeInstance != nil &&
		!m.activeInstance.deregistered.Load() &&
		m.activeInstance.hubOrigin == op.hubOrigin &&
		m.activeInstance.userID == op.userID {
		status := m.statusSnapshotLocked()
		m.stateMu.Unlock()
		return status, nil
	}
	if m.activeInstance != nil && !m.activeInstance.deregistered.Load() {
		foreign = m.activeInstance
		foreign.stopRequested.Store(true)
		if m.state != desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING {
			m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING
			m.errorMessage = ""
			m.enqueueStatusLocked(m.statusSnapshotLocked())
			emitStopping = true
		}
	}
	m.stateMu.Unlock()

	if emitStopping {
		m.flushStatuses()
	}

	// Stop any mismatched running instance and join every exiting watcher before
	// reading or mutating desktop-worker.json or calling worker.StartManaged.
	// Joining exiting watchers first ensures a foreign Worker is never left
	// running with silenced callbacks and that an exiting OnDeregister watcher
	// finishes writing Enabled: false before Reconcile reads the preference.
	if foreign != nil && foreign.inst != nil {
		_ = foreign.inst.Stop()
	}
	m.joinActiveWatchers()

	if err := op.ctx.Err(); err != nil {
		return nil, err
	}

	// Reconcile is strictly read-only: stay DISABLED when desktop-worker.json
	// is absent or disabled.
	var pref localWorkerPreference
	if !persistEnable {
		var (
			exists  bool
			readErr error
		)
		pref, exists, readErr = readLocalWorkerPreference(op.dataDir, op.hubOrigin, op.userID)
		if readErr != nil {
			return nil, readErr
		}
		if !exists || !pref.Enabled {
			m.stateMu.Lock()
			if m.currentEpoch != op.epoch {
				m.stateMu.Unlock()
				return nil, errors.New("local worker session was reset")
			}
			m.stateMu.Unlock()
			return &desktoppb.LocalWorkerStatus{
				Enabled:           false,
				State:             desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED,
				ResetEpoch:        op.epoch.id,
				RefuseWorkerCalls: pref.RefuseWorkerCalls,
			}, nil
		}
	}

	// Snapshot proxy.jar once into an isolated HTTP client and verify
	// GetCurrentUser == userID before EVERY start (including warm restarts
	// reusing credentials.json).
	snapshotClient, err := m.snapshotClientFor(proxy)
	if err != nil {
		return nil, err
	}
	if err := verifySessionUser(op.ctx, snapshotClient, proxy.baseURL, op.userID); err != nil {
		return nil, err
	}

	m.stateMu.Lock()
	stillCurrent := m.currentEpoch == op.epoch && m.distributedProxy == proxy
	m.stateMu.Unlock()
	if !stillCurrent || op.ctx.Err() != nil {
		return nil, errors.New("local worker session changed before startup")
	}

	if persistEnable {
		pref, err = m.updatePreference(op.dataDir, op.hubOrigin, op.userID, func(pref *localWorkerPreference) {
			pref.Enabled = true
		})
		if err != nil {
			return nil, err
		}
	}

	// Emit STARTING before calling worker.StartManaged.
	m.stateMu.Lock()
	if m.currentEpoch != op.epoch {
		m.stateMu.Unlock()
		return nil, errors.New("local worker session was reset")
	}
	m.enabled = true
	m.refuseWorkerCalls = pref.RefuseWorkerCalls
	m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING
	m.workerID = ""
	m.errorMessage = ""
	m.statusHubOrigin = op.hubOrigin
	m.statusUserID = op.userID
	m.enqueueStatusLocked(m.statusSnapshotLocked())
	m.stateMu.Unlock()
	m.flushStatuses()

	// Allocate entry BEFORE worker.StartManaged so fast loopback
	// OnConnectionState and early OnDeregister callbacks record against entry.
	entry := &managedEntry{
		instanceID:  uuid.New().String(),
		proxy:       proxy,
		hubOrigin:   op.hubOrigin,
		userID:      op.userID,
		dataDir:     op.dataDir,
		watcherDone: make(chan struct{}),
	}

	managedCfg := m.buildManagedWorkerConfig(op.dataDir, proxy, snapshotClient, entry, pref.RefuseWorkerCalls)
	inst, startErr := m.startManaged(op.ctx, managedCfg)
	if startErr != nil {
		needsFactor := errors.Is(startErr, errElevationRequired)
		m.stateMu.Lock()
		current := m.currentEpoch == op.epoch
		if current && m.activeInstance == nil {
			m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR
			m.workerID = ""
			m.errorMessage = startErr.Error()
			if needsFactor {
				m.errorMessage = elevationRequiredText
			}
			m.statusHubOrigin = op.hubOrigin
			m.statusUserID = op.userID
			m.enqueueStatusLocked(m.statusSnapshotLocked())
		}
		m.stateMu.Unlock()
		m.flushStatuses()
		if needsFactor && !current {
			// The refusal belongs to the session that ended. The webview must not open the
			// step-up prompt of the next session for it.
			return nil, errors.New("local worker session was reset")
		}
		return nil, startErr
	}

	m.stateMu.Lock()
	if m.currentEpoch != op.epoch || m.distributedProxy != proxy || connCtx.Err() != nil || appCtx.Err() != nil {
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
	m.statusHubOrigin = op.hubOrigin
	m.statusUserID = op.userID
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
	m.enqueueStatusLocked(status)
	m.stateMu.Unlock()

	// Flush the initial installed status BEFORE starting watchEntry so an
	// already-deregistered or immediate-exit watcher never emits DISABLED/ERROR
	// ahead of the initial status event.
	m.flushStatuses()
	go m.watchEntry(entry)

	return status, nil
}

func (m *DesktopLocalWorkerManager) buildManagedWorkerConfig(
	dataDir string,
	proxy *HubProxy,
	snapshotClient *http.Client,
	entry *managedEntry,
	refuseWorkerCalls bool,
) worker.ManagedConfig {
	rpcClient := connect.NewClient(connecthttp.NewTransport(snapshotClient, proxy.baseURL, connecthttp.WithReadMaxBytes(0)))
	workerMgmtClient := leapmuxv1connect.NewWorkerManagementServiceClient(rpcClient)
	return worker.ManagedConfig{
		InstanceID:        entry.instanceID,
		DataDir:           dataDir,
		HubEndpoint:       proxy.endpoint, // Cookie-free endpoint.
		ControlCLI:        m.controlCLI,
		SshEnabled:        true,
		RefuseWorkerCalls: refuseWorkerCalls,
		SshAuthBroker:     m.getSshAuthBroker(),
		MintRegistrationKey: func(mintCtx context.Context) (string, error) {
			callCtx, cancel := context.WithTimeout(mintCtx, localWorkerHubTimeout)
			defer cancel()
			callCtx, info := connect.NewClientContext(callCtx)
			resp, err := workerMgmtClient.CreateRegistrationKey(callCtx, &leapmuxv1.CreateRegistrationKeyRequest{})
			if err != nil && info.ResponseHeader().Get(contracts.ElevationRequiredHeader) != "" {
				return "", fmt.Errorf("%w: %w", errElevationRequired, err)
			}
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
			var enqueued bool
			m.stateMu.Lock()
			if !entry.stopRequested.Load() && !entry.deregistered.Load() {
				csCopy := cs
				entry.lastConnState = &csCopy
				if m.activeInstance == entry {
					applyLocalWorkerConnStateLocked(m, csCopy)
					m.enqueueStatusLocked(m.statusSnapshotLocked())
					enqueued = true
				}
			}
			m.stateMu.Unlock()
			if enqueued {
				m.flushStatuses()
			}
		},
		OnDeregister: func() error {
			var enqueued bool
			m.stateMu.Lock()
			entry.deregistered.Store(true)
			if m.activeInstance == entry && !entry.stopRequested.Load() {
				m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING
				m.errorMessage = ""
				m.enqueueStatusLocked(m.statusSnapshotLocked())
				enqueued = true
			}
			m.stateMu.Unlock()
			if enqueued {
				m.flushStatuses()
			}
			return nil
		},
	}
}

func (m *DesktopLocalWorkerManager) watchEntry(entry *managedEntry) {
	waitErr := entry.inst.Wait()

	if entry.deregistered.Load() {
		if _, prefErr := m.updatePreference(entry.dataDir, entry.hubOrigin, entry.userID, func(pref *localWorkerPreference) {
			pref.Enabled = false
		}); prefErr != nil {
			slog.Warn("local worker: failed to persist disabled preference after Hub deregister",
				"data_dir", entry.dataDir, "error", prefErr)
		}
	}

	var wasActive bool
	m.stateMu.Lock()
	if m.activeInstance == entry {
		wasActive = true
		m.activeInstance = nil
		m.workerID = ""
		if !entry.disablePending {
			if waitErr != nil && !entry.stopRequested.Load() && !entry.deregistered.Load() {
				m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR
				m.errorMessage = waitErr.Error()
				m.statusHubOrigin = entry.hubOrigin
				m.statusUserID = entry.userID
			} else {
				m.enabled = false
				m.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED
				m.errorMessage = ""
			}
			m.enqueueStatusLocked(m.statusSnapshotLocked())
		}
	}
	m.stateMu.Unlock()

	if wasActive {
		m.invokeSshAuthLock()
	}

	// Flush the final status BEFORE removing entry from activeWatchers and
	// closing watcherDone so any subsequent SetLocalWorkerEnabled(true) joining
	// activeWatchers observes all cleanup side effects completed.
	m.flushStatuses()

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
	var instanceID string
	if m.activeInstance != nil {
		instanceID = m.activeInstance.instanceID
	}
	return &desktoppb.LocalWorkerStatus{
		InstanceId:        instanceID,
		Enabled:           m.enabled,
		State:             m.state,
		WorkerId:          m.workerID,
		ErrorMessage:      m.errorMessage,
		ResetEpoch:        m.currentEpoch.id,
		RefuseWorkerCalls: m.refuseWorkerCalls,
	}
}

func (m *DesktopLocalWorkerManager) enqueueStatusLocked(status *desktoppb.LocalWorkerStatus) {
	if m.onStatus == nil || status == nil {
		return
	}
	m.pendingStatuses = append(m.pendingStatuses, proto.CloneOf(status))
}

func (m *DesktopLocalWorkerManager) flushStatuses() {
	_ = m.emitMu.Lock(context.Background())
	defer m.emitMu.Unlock()
	for {
		m.stateMu.Lock()
		if len(m.pendingStatuses) == 0 {
			m.stateMu.Unlock()
			return
		}
		next := m.pendingStatuses[0]
		m.pendingStatuses[0] = nil
		m.pendingStatuses = m.pendingStatuses[1:]
		if len(m.pendingStatuses) == 0 {
			m.pendingStatuses = nil
		}
		onStatus := m.onStatus
		m.stateMu.Unlock()
		if onStatus != nil {
			onStatus(next)
		}
	}
}

func (m *DesktopLocalWorkerManager) snapshotClientFor(proxy *HubProxy) (*http.Client, error) {
	if m.newSnapshotClient != nil {
		return m.newSnapshotClient(proxy)
	}
	return snapshotProxyHTTPClient(proxy)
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
		return fmt.Errorf("verify Hub session for the local Worker: %w", err)
	}
	actualUserID := strings.TrimSpace(resp.GetSessionReport().GetUser().GetId())
	if actualUserID == "" || actualUserID != expectedUserID {
		return fmt.Errorf("authenticated Hub user %q does not match expected user %q", actualUserID, expectedUserID)
	}
	return nil
}
