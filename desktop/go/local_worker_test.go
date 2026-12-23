package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/sessioncookie"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/worker"
	"github.com/leapmux/leapmux/worker/busywork"
)

type fakeManagedWorker struct {
	beforeWaitReturns func()
	beforeAdmit       func()
	validated         atomic.Int32
	workerID          string
	busy              busywork.Snapshot
	waitCh            chan struct{}
	stopOnce          sync.Once
	waitErrMu         sync.Mutex
	waitErr           error
	onStop            func()
	onInspect         func(context.Context) busywork.Snapshot
	wakeCount         atomic.Int32
	stopCalled        atomic.Int32
	waitCalled        atomic.Int32
	inspectHits       atomic.Int32
	refusalsMu        sync.Mutex
	refusals          []bool
}

func newFakeManagedWorker(workerID string, busy busywork.Snapshot) *fakeManagedWorker {
	return &fakeManagedWorker{
		workerID: workerID,
		busy:     busy,
		waitCh:   make(chan struct{}),
	}
}

func (f *fakeManagedWorker) WakeReconnect() { f.wakeCount.Add(1) }

func (f *fakeManagedWorker) SetRefuseWorkerCalls(refuse bool) {
	f.refusalsMu.Lock()
	defer f.refusalsMu.Unlock()
	f.refusals = append(f.refusals, refuse)
}

// appliedRefusals returns each value that SetRefuseWorkerCalls received, in order.
func (f *fakeManagedWorker) appliedRefusals() []bool {
	f.refusalsMu.Lock()
	defer f.refusalsMu.Unlock()
	return slices.Clone(f.refusals)
}

func (f *fakeManagedWorker) WorkerID() string { return f.workerID }

func (f *fakeManagedWorker) InspectBusyWork(ctx context.Context) busywork.Snapshot {
	f.inspectHits.Add(1)
	if f.onInspect != nil {
		return f.onInspect(ctx)
	}
	return f.busy
}

func (f *fakeManagedWorker) AdmitReviewedStop(ctx context.Context, id string, admit func() error) error {
	f.validated.Add(1)
	if id != "review" {
		return errors.New("invalid review")
	}
	if f.beforeAdmit != nil {
		f.beforeAdmit()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return admit()
}

func (f *fakeManagedWorker) Stop() error {
	f.stopCalled.Add(1)
	f.stopOnce.Do(func() {
		if f.onStop != nil {
			f.onStop()
		}
		close(f.waitCh)
	})
	<-f.waitCh
	f.waitErrMu.Lock()
	defer f.waitErrMu.Unlock()
	return f.waitErr
}

func (f *fakeManagedWorker) exitWith(err error) {
	f.waitErrMu.Lock()
	f.waitErr = err
	f.waitErrMu.Unlock()
	f.stopOnce.Do(func() { close(f.waitCh) })
}

func (f *fakeManagedWorker) Wait() error {
	f.waitCalled.Add(1)
	<-f.waitCh
	if f.beforeWaitReturns != nil {
		f.beforeWaitReturns()
	}
	f.waitErrMu.Lock()
	defer f.waitErrMu.Unlock()
	return f.waitErr
}

type fakeLocalWorkerHubHandler struct {
	leapmuxv1connect.UnimplementedAuthServiceHandler
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler
	mu                     sync.Mutex
	hubAuthorityID         string
	cookieToUser           map[string]string
	getCurrentUserCalls    int
	createKeyCookies       []string
	revokedKeys            []string
	nextKeySeq             int
	onGetCurrentUser       func(ctx context.Context, cookie string) error
	onCreateKey            func(ctx context.Context, cookie string) error
	connectorCookieHeaders []string
}

type testCookieCtxKey struct{}

func cookieFromTestCtx(ctx context.Context) string {
	v, _ := ctx.Value(testCookieCtxKey{}).(string)
	return v
}

func (h *fakeLocalWorkerHubHandler) GetCurrentUser(ctx context.Context, _ *leapmuxv1.GetCurrentUserRequest) (*leapmuxv1.GetCurrentUserResponse, error) {
	cookie := cookieFromTestCtx(ctx)
	h.mu.Lock()
	h.getCurrentUserCalls++
	hook := h.onGetCurrentUser
	uid := h.userForCookieLocked(cookie)
	authority := h.hubAuthorityID
	h.mu.Unlock()

	if hook != nil {
		if err := hook(ctx, cookie); err != nil {
			return nil, err
		}
	}
	if uid == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, "not signed in")
	}
	return &leapmuxv1.GetCurrentUserResponse{
		HubAuthorityId: authority,
		SessionReport: &leapmuxv1.SessionReport{
			User: &leapmuxv1.User{Id: uid, Username: uid},
		},
	}, nil
}

func (h *fakeLocalWorkerHubHandler) CreateRegistrationKey(ctx context.Context, _ *leapmuxv1.CreateRegistrationKeyRequest) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
	cookie := cookieFromTestCtx(ctx)
	h.mu.Lock()
	h.createKeyCookies = append(h.createKeyCookies, cookie)
	hook := h.onCreateKey
	uid := h.userForCookieLocked(cookie)
	h.nextKeySeq++
	key := "lmx_reg_" + uid + "_" + string(rune('0'+h.nextKeySeq))
	h.mu.Unlock()

	if hook != nil {
		if err := hook(ctx, cookie); err != nil {
			return nil, err
		}
	}
	if uid == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, "not signed in")
	}
	return &leapmuxv1.CreateRegistrationKeyResponse{RegistrationKey: key}, nil
}

func (h *fakeLocalWorkerHubHandler) RevokeRegistrationKey(ctx context.Context, req *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error) {
	h.mu.Lock()
	h.revokedKeys = append(h.revokedKeys, req.GetRegistrationKey())
	h.mu.Unlock()
	return &leapmuxv1.RevokeRegistrationKeyResponse{}, nil
}

func (h *fakeLocalWorkerHubHandler) userForCookieLocked(cookieHeader string) string {
	for tok, uid := range h.cookieToUser {
		if strings.Contains(cookieHeader, sessioncookie.Name+"="+tok) {
			return uid
		}
	}
	return ""
}

type fakeLocalWorkerHub struct {
	*httptest.Server
	handler *fakeLocalWorkerHubHandler
}

func newFakeLocalWorkerHubHandler(userID, cookieToken string) (*fakeLocalWorkerHubHandler, http.Handler) {
	h := &fakeLocalWorkerHubHandler{
		cookieToUser:   map[string]string{cookieToken: userID},
		hubAuthorityID: uuid.NewString(),
	}
	rpcServer := connect.NewServer()
	leapmuxv1connect.RegisterAuthServiceHandler(rpcServer, h)
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(rpcServer, h)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpcServer)
	mux.HandleFunc("/leapmux.v1.WorkerConnectorService/", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.connectorCookieHeaders = append(h.connectorCookieHeaders, r.Header.Get("Cookie"))
		h.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), testCookieCtxKey{}, r.Header.Get("Cookie"))
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
	return h, wrapped
}

func newFakeLocalWorkerHub(t *testing.T, userID, cookieToken string) *fakeLocalWorkerHub {
	t.Helper()
	h, wrapped := newFakeLocalWorkerHubHandler(userID, cookieToken)
	srv := httptest.NewServer(wrapped)
	t.Cleanup(srv.Close)
	return &fakeLocalWorkerHub{Server: srv, handler: h}
}

type handlerRoundTripper struct {
	handler http.Handler
}

func (rt handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.handler.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func newInMemoryDistributedProxy(t *testing.T, app *App, rawURL, userID, cookieToken string) (*HubProxy, *fakeLocalWorkerHubHandler) {
	t.Helper()
	h, wrapped := newFakeLocalWorkerHubHandler(userID, cookieToken)
	proxy := newTestDistributedProxy(t, app, rawURL, cookieToken)
	app.localWorker.newSnapshotClient = func(p *HubProxy) (*http.Client, error) {
		client, err := snapshotProxyHTTPClient(p)
		if err != nil {
			return nil, err
		}
		client.Transport = handlerRoundTripper{handler: wrapped}
		return client, nil
	}
	return proxy, h
}

func assertLocalWorkerPending[T any](t *testing.T, ch <-chan T, msg string) {
	t.Helper()
	synctest.Wait()
	select {
	case <-ch:
		t.Fatal(msg)
	default:
	}
}

func newTestDistributedProxy(t *testing.T, app *App, rawURL, cookieToken string) *HubProxy {
	t.Helper()
	proxy, err := newProxy(rawURL)
	require.NoError(t, err)
	if cookieToken != "" {
		u, err := url.Parse(rawURL)
		require.NoError(t, err)
		proxy.jar.SetCookies(u, []*http.Cookie{{Name: sessioncookie.Name, Value: cookieToken, Path: "/"}})
	}
	app.localWorker.SetDistributedProxy(proxy)
	installTestConnection(app, proxy, nil, rawURL)
	return proxy
}

func TestDesktopLocalWorker_WakeReconnect(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
		m := app.localWorker
		m.workersDir = func() (string, error) { return dir, nil }
		proxy, _ := newInMemoryDistributedProxy(t, app, "http://hub.example.test", "usr", "token")
		var events atomic.Int32
		m.onStatus = func(*desktoppb.LocalWorkerStatus) { events.Add(1) }
		var handles []*fakeManagedWorker
		var report func(worker.ConnectionState)
		busy := busywork.Snapshot{Agents: []busywork.Agent{{TabID: "tab"}}}
		m.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			report = cfg.OnConnectionState
			report(worker.ConnectionState{})
			handle := newFakeManagedWorker("wrk", busy)
			handles = append(handles, handle)
			return handle, nil
		}
		ctx := t.Context()
		listed, err := m.GetStatus(proxy, "usr")
		require.NoError(t, err)
		epoch := listed.GetResetEpoch()
		toggle := func(enabled bool) (*desktoppb.LocalWorkerStatus, error) {
			return m.SetLocalWorkerEnabled(ctx, ctx, ctx, proxy, "usr", epoch, enabled)
		}
		start := func() string {
			status, err := toggle(true)
			require.NoError(t, err)
			require.NotEmpty(t, status.GetInstanceId())
			require.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_RECONNECTING, status.GetState())
			return status.GetInstanceId()
		}
		id := start()
		first := handles[0]
		wake := func(instance string) (*desktoppb.LocalWorkerStatus, error) {
			return m.WakeLocalWorkerReconnect(ctx, ctx, ctx, proxy, "usr", epoch, "wrk", instance)
		}
		count := events.Load()
		status, err := wake(id)
		require.NoError(t, err)
		assert.Equal(t, id, status.GetInstanceId())
		assert.True(t, status.GetEnabled())
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_RECONNECTING, status.GetState())
		assert.Equal(t, count, events.Load())
		assert.EqualValues(t, 1, first.wakeCount.Load())
		assert.EqualValues(t, 0, first.stopCalled.Load())
		assert.Equal(t, busy, m.InspectBusyWork(ctx))
		require.Len(t, handles, 1)

		other, err := newProxy(proxy.baseURL)
		require.NoError(t, err)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		for _, tc := range []struct {
			request          context.Context
			target           *HubProxy
			user             string
			version          uint64
			worker, instance string
		}{
			{ctx, proxy, "usr", epoch, "", id},
			{ctx, proxy, "usr", epoch, " ", id},
			{ctx, proxy, "usr", epoch, "wrk", ""},
			{ctx, proxy, "usr", epoch, "wrk", " "},
			{ctx, proxy, "usr", epoch, "other", id},
			{ctx, proxy, "usr", epoch, "wrk", "other"},
			{ctx, proxy, "other", epoch, "wrk", id},
			{ctx, proxy, "", epoch, "wrk", id},
			{ctx, other, "usr", epoch, "wrk", id},
			{ctx, nil, "usr", epoch, "wrk", id},
			{ctx, proxy, "usr", 0, "wrk", id},
			{ctx, proxy, "usr", ^uint64(0), "wrk", id},
			{canceled, proxy, "usr", epoch, "wrk", id},
		} {
			_, err := m.WakeLocalWorkerReconnect(tc.request, ctx, ctx, tc.target, tc.user, tc.version, tc.worker, tc.instance)
			require.Error(t, err)
		}
		entry := m.activeInstance
		for _, state := range []desktoppb.LocalWorkerState{
			desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING,
			desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING,
			desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED,
			desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR,
		} {
			m.state = state
			_, err = wake(id)
			require.Error(t, err)
		}
		report(worker.ConnectionState{})
		for _, flag := range []*atomic.Bool{&entry.deregistered, &entry.stopRequested} {
			flag.Store(true)
			_, err = wake(id)
			flag.Store(false)
			require.Error(t, err)
		}

		queue := func(instance string) <-chan error {
			done := make(chan error, 1)
			go func() {
				_, err := wake(instance)
				done <- err
			}()
			assertLocalWorkerPending(t, done, "wake must wait for the account operation")
			return done
		}
		require.NoError(t, m.opMu.Lock(ctx))
		queued := queue(id)
		report(worker.ConnectionState{Connected: true})
		m.opMu.Unlock()
		require.NoError(t, <-queued)
		status, err = wake(id)
		require.NoError(t, err)
		assert.Equal(t, id, status.GetInstanceId())
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, status.GetState())
		report(worker.ConnectionState{})

		// Hold disable in Stop. The waiting wake must see the retired instance.
		entered, release := make(chan struct{}), make(chan struct{})
		first.onStop = func() { close(entered); <-release }
		disabled := make(chan error, 1)
		go func() { _, err := toggle(false); disabled <- err }()
		<-entered
		queued = queue(id)
		close(release)
		require.NoError(t, <-disabled)
		require.Error(t, <-queued)
		status, err = m.GetStatus(proxy, "usr")
		require.NoError(t, err)
		assert.Empty(t, status.GetInstanceId())
		_, err = wake(id)
		require.Error(t, err)
		// A warm start can install a different instance with the same ID and
		// epoch while a request for the previous instance waits on opMu.
		begin, install := make(chan struct{}), make(chan struct{})
		originalStart := m.startManaged
		m.startManaged = func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			close(begin)
			<-install
			return originalStart(ctx, cfg)
		}
		started := make(chan error, 1)
		go func() { _, err := toggle(true); started <- err }()
		<-begin
		queued = queue(id)
		close(install)
		require.NoError(t, <-started)
		require.Error(t, <-queued)
		status, err = m.GetStatus(proxy, "usr")
		require.NoError(t, err)
		next := status.GetInstanceId()
		require.NotEmpty(t, next)
		require.NotEqual(t, id, next)
		_, err = wake(id)
		require.Error(t, err)
		assert.EqualValues(t, 1, first.wakeCount.Load())
		assert.Zero(t, handles[1].wakeCount.Load())
		_, err = wake(next)
		require.NoError(t, err)

		// Unexpected exit retires the instance while the account remains opted in.
		second := handles[1]
		watcherDone := m.activeInstance.watcherDone
		second.exitWith(errors.New("worker exited"))
		<-watcherDone
		status, err = m.GetStatus(proxy, "usr")
		require.NoError(t, err)
		assert.True(t, status.GetEnabled())
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR, status.GetState())
		assert.Empty(t, status.GetInstanceId())
		assert.Nil(t, m.activeInstance)
		_, err = wake(next)
		require.ErrorContains(t, err, "no longer active")
		assert.EqualValues(t, 1, second.wakeCount.Load())

		m.startManaged = originalStart
		next = start()
		_, err = wake(next)
		require.NoError(t, err)
		require.NoError(t, m.opMu.Lock(ctx))
		queued = queue(next)
		_, err = m.ResetLocalWorker(epoch)
		m.opMu.Unlock()
		require.NoError(t, err)
		require.Error(t, <-queued)
		_, err = wake(next)
		require.Error(t, err)
		assert.EqualValues(t, 1, handles[2].wakeCount.Load())
	})
}

func TestDesktopLocalWorker_DirectoryIsolationAndReconcileLifecycle(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	workersDir := t.TempDir()
	app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

	hub1 := newFakeLocalWorkerHub(t, "usr-alice", "tok-alice")
	hub2 := newFakeLocalWorkerHub(t, "usr-alice", "tok-alice-2")
	u1, _ := url.Parse(hub1.URL)
	u2, _ := url.Parse(hub2.URL)
	o1, err := huburl.Origin(u1)
	require.NoError(t, err)
	o2, err := huburl.Origin(u2)
	require.NoError(t, err)

	// Per-(hubOrigin, userID) directory isolation.
	dirAliceHub1, err := app.localWorker.dataDirFor(o1, "usr-alice")
	require.NoError(t, err)
	dirBobHub1, err := app.localWorker.dataDirFor(o1, "usr-bob")
	require.NoError(t, err)
	dirAliceHub2, err := app.localWorker.dataDirFor(o2, "usr-alice")
	require.NoError(t, err)
	assert.NotEqual(t, dirAliceHub1, dirBobHub1)
	assert.NotEqual(t, dirAliceHub1, dirAliceHub2)

	newTestDistributedProxy(t, app, hub1.URL, "tok-alice")

	var startCalls atomic.Int32
	app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		startCalls.Add(1)
		assert.Equal(t, dirAliceHub1, cfg.DataDir)
		assert.True(t, cfg.SshEnabled)
		if cfg.OnConnectionState != nil {
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
		}
		return newFakeManagedWorker("wrk-alice", busywork.Snapshot{}), nil
	}

	// Reconcile when desktop-worker.json is absent stays DISABLED and does NOT create file.
	stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-alice"})
	require.NoError(t, err)
	epoch := stResp.GetStatus().GetResetEpoch()

	recResp, err := app.ReconcileLocalWorker(context.Background(), &desktoppb.ReconcileLocalWorkerRequest{
		ExpectedUserId: "usr-alice",
		ResetEpoch:     epoch,
	})
	require.NoError(t, err)
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, recResp.GetStatus().GetState())
	assert.Equal(t, int32(0), startCalls.Load())
	_, statErr := os.Stat(filepath.Join(dirAliceHub1, localWorkerPrefFileName))
	assert.True(t, os.IsNotExist(statErr), "ReconcileLocalWorker must not write desktop-worker.json")

	// Enable -> persists enabled:true and starts local Worker.
	enResp, err := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
		ExpectedUserId: "usr-alice",
		ResetEpoch:     epoch,
		Enabled:        true,
	})
	require.NoError(t, err)
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, enResp.GetStatus().GetState())
	assert.Equal(t, "wrk-alice", enResp.GetStatus().GetWorkerId())
	assert.Equal(t, int32(1), startCalls.Load())

	// Idempotent ReconcileLocalWorker and SetLocalWorkerEnabled(true) while already running
	// return immediately without stopping the Worker or calling startManaged again.
	recAgain, err := app.ReconcileLocalWorker(context.Background(), &desktoppb.ReconcileLocalWorkerRequest{
		ExpectedUserId: "usr-alice",
		ResetEpoch:     epoch,
	})
	require.NoError(t, err)
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, recAgain.GetStatus().GetState())
	enAgain, err := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
		ExpectedUserId: "usr-alice",
		ResetEpoch:     epoch,
		Enabled:        true,
	})
	require.NoError(t, err)
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, enAgain.GetStatus().GetState())
	assert.Equal(t, int32(1), startCalls.Load())

	// Reset and then ReconcileLocalWorker auto-starts because desktop-worker.json has enabled:true,
	// AND re-verifies GetCurrentUser on warm start!
	resetResp, err := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{
		ResetEpoch: epoch,
	})
	require.NoError(t, err)
	epoch2 := resetResp.GetResetEpoch()
	assert.Greater(t, epoch2, epoch)

	hub1.handler.mu.Lock()
	callsBeforeWarm := hub1.handler.getCurrentUserCalls
	hub1.handler.mu.Unlock()

	recWarm, err := app.ReconcileLocalWorker(context.Background(), &desktoppb.ReconcileLocalWorkerRequest{
		ExpectedUserId: "usr-alice",
		ResetEpoch:     epoch2,
	})
	require.NoError(t, err)
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, recWarm.GetStatus().GetState())
	assert.Equal(t, int32(2), startCalls.Load())

	hub1.handler.mu.Lock()
	callsAfterWarm := hub1.handler.getCurrentUserCalls
	hub1.handler.mu.Unlock()
	assert.Greater(t, callsAfterWarm, callsBeforeWarm, "warm restart must verify GetCurrentUser before starting")

	// Disable writes enabled:false and subsequent Reconcile stays DISABLED.
	disResp, err := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
		ExpectedUserId: "usr-alice",
		ResetEpoch:     epoch2,
		Enabled:        false,
	})
	require.NoError(t, err)
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, disResp.GetStatus().GetState())

	recAfterDis, err := app.ReconcileLocalWorker(context.Background(), &desktoppb.ReconcileLocalWorkerRequest{
		ExpectedUserId: "usr-alice",
		ResetEpoch:     epoch2,
	})
	require.NoError(t, err)
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, recAfterDis.GetStatus().GetState())
	assert.Equal(t, int32(2), startCalls.Load())
}

func TestDesktopLocalWorker_SessionVerificationTOCTOUCookieIsolationAndRevoke(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	workersDir := t.TempDir()
	app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

	hubSrv := newFakeLocalWorkerHub(t, "usr-alice", "tok-alice")
	hubSrv.handler.mu.Lock()
	hubSrv.handler.cookieToUser["tok-bob"] = "usr-bob"
	hubSrv.handler.mu.Unlock()

	proxy := newTestDistributedProxy(t, app, hubSrv.URL, "tok-alice")

	// 1. Mismatched expectedUserID is rejected without writing desktop-worker.json.
	stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-bob"})
	require.NoError(t, err)
	epoch := stResp.GetStatus().GetResetEpoch()

	_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
		ExpectedUserId: "usr-bob",
		ResetEpoch:     epoch,
		Enabled:        true,
	})
	require.ErrorContains(t, err, "does not match expected user")

	// 2. TOCTOU cookie swap on live proxy.jar AFTER GetCurrentUser snapshot does NOT
	// change CreateRegistrationKey's cookie, AND HubEndpoint passed to StartManaged
	// carries zero Cookie header, AND RevokeRegistrationKey works on refusal.
	hubSrv.handler.mu.Lock()
	hubSrv.handler.onGetCurrentUser = func(_ context.Context, _ string) error {
		// Swap live proxy.jar to Bob's cookie mid-flight!
		u, _ := url.Parse(hubSrv.URL)
		proxy.jar.SetCookies(u, []*http.Cookie{{Name: sessioncookie.Name, Value: "tok-bob", Path: "/"}})
		return nil
	}
	hubSrv.handler.mu.Unlock()

	app.localWorker.startManaged = func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		// Prove HubEndpoint carries ZERO Cookie header!
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, cfg.HubEndpoint.BaseURL()+"/leapmux.v1.WorkerConnectorService/Register", nil)
		require.NoError(t, reqErr)
		resp, doErr := cfg.HubEndpoint.StreamClient().Do(req)
		require.NoError(t, doErr)
		_ = resp.Body.Close()

		// Mint and then simulate permanent refusal triggering RevokeRegistrationKey.
		key, mintErr := cfg.MintRegistrationKey(ctx)
		require.NoError(t, mintErr)
		assert.Contains(t, key, "usr-alice", "CreateRegistrationKey must use Alice's snapshotted jar, not Bob's swapped cookie")
		require.NoError(t, cfg.RevokeRegistrationKey(ctx, key))
		return nil, errors.New("simulated permanent refusal")
	}

	_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
		ExpectedUserId: "usr-alice",
		ResetEpoch:     epoch,
		Enabled:        true,
	})
	require.ErrorContains(t, err, "simulated permanent refusal")

	hubSrv.handler.mu.Lock()
	connectorCookies := append([]string(nil), hubSrv.handler.connectorCookieHeaders...)
	createCookies := append([]string(nil), hubSrv.handler.createKeyCookies...)
	revoked := append([]string(nil), hubSrv.handler.revokedKeys...)
	hubSrv.handler.mu.Unlock()

	require.Len(t, connectorCookies, 1)
	assert.Empty(t, connectorCookies[0], "worker.StartManaged HubEndpoint must never carry session cookies")
	require.Len(t, createCookies, 1)
	assert.Contains(t, createCookies[0], sessioncookie.Name+"=tok-alice")
	require.Len(t, revoked, 1)
	assert.Contains(t, revoked[0], "usr-alice")
}

func TestDesktopLocalWorker_EarlyCallbacksAndDeregisterRace(t *testing.T) {
	t.Run("fast loopback OnConnectionState before StartManaged returns settles CONNECTED", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")

		var eventsMu sync.Mutex
		var states []desktoppb.LocalWorkerState
		app.SetEventSink(func(ev *desktoppb.Event) {
			if st := ev.GetLocalWorkerStatusChanged().GetStatus(); st != nil {
				eventsMu.Lock()
				states = append(states, st.GetState())
				eventsMu.Unlock()
			}
		})

		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			// Fire Connected BEFORE returning!
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return newFakeManagedWorker("wrk-fast", busywork.Snapshot{}), nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		resp, err := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     stResp.GetStatus().GetResetEpoch(),
			Enabled:        true,
		})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, resp.GetStatus().GetState())

		eventsMu.Lock()
		assert.Contains(t, states, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED)
		eventsMu.Unlock()
	})

	t.Run("early OnDeregister before StartManaged returns derives STOPPING, persists disabled, and finishes DISABLED", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")

		var eventsMu sync.Mutex
		var states []desktoppb.LocalWorkerState
		app.SetEventSink(func(ev *desktoppb.Event) {
			if st := ev.GetLocalWorkerStatusChanged().GetStatus(); st != nil {
				eventsMu.Lock()
				states = append(states, st.GetState())
				eventsMu.Unlock()
			}
		})

		var dataDir string
		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			dataDir = cfg.DataDir
			require.NoError(t, cfg.OnDeregister())
			w := newFakeManagedWorker("wrk-early-dereg", busywork.Snapshot{})
			w.exitWith(nil)
			return w, nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		resp, err := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     stResp.GetStatus().GetResetEpoch(),
			Enabled:        true,
		})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING, resp.GetStatus().GetState())

		// Wait for watcher to persist enabled:false and settle DISABLED.
		require.Eventually(t, func() bool {
			st, _ := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
			return st.GetStatus().GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED && !st.GetStatus().GetEnabled()
		}, 5*time.Second, 10*time.Millisecond)

		u, _ := url.Parse(hubSrv.URL)
		origin, _ := huburl.Origin(u)
		pref, ok, readErr := readLocalWorkerPreference(dataDir, origin, "usr-1")
		require.NoError(t, readErr)
		require.True(t, ok)
		assert.False(t, pref.Enabled)

		eventsMu.Lock()
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, states[len(states)-1])
		eventsMu.Unlock()
	})

	t.Run("concurrent Hub OnDeregister + immediate SetLocalWorkerEnabled(true) joins old watcher cleanly", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		var eventsMu sync.Mutex
		var statusEvents []*desktoppb.LocalWorkerStatus
		app.SetEventSink(func(ev *desktoppb.Event) {
			if lw := ev.GetLocalWorkerStatusChanged(); lw != nil && lw.GetStatus() != nil {
				eventsMu.Lock()
				statusEvents = append(statusEvents, lw.GetStatus())
				eventsMu.Unlock()
			}
		})

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")

		var firstDereg func() error
		firstWorker := newFakeManagedWorker("wrk-first", busywork.Snapshot{})
		secondWorker := newFakeManagedWorker("wrk-second", busywork.Snapshot{})
		var startCount atomic.Int32
		var firstReleased atomic.Bool
		var getCurrentUserCount atomic.Int32
		var dataDir string

		hubSrv.handler.onGetCurrentUser = func(_ context.Context, _ string) error {
			if getCurrentUserCount.Add(1) >= 2 {
				assert.True(t, firstReleased.Load(), "second GetCurrentUser must not run before exiting first watcher completes")
			}
			return nil
		}

		joiningWatcher := make(chan struct{}, 1)
		app.localWorker.onJoinWatcher = func() {
			select {
			case joiningWatcher <- struct{}{}:
			default:
			}
		}

		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			dataDir = cfg.DataDir
			if startCount.Add(1) == 1 {
				firstDereg = cfg.OnDeregister
				cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
				return firstWorker, nil
			}
			assert.True(t, firstReleased.Load(), "second StartManaged must wait for exiting first watcher")
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return secondWorker, nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		epoch := stResp.GetStatus().GetResetEpoch()

		_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     epoch,
			Enabled:        true,
		})
		require.NoError(t, err)

		// Trigger OnDeregister while firstWorker.Wait() is still draining, then
		// immediately call SetLocalWorkerEnabled(true) and assert it enters
		// joinActiveWatchers and blocks on <-entry.watcherDone until firstWorker exits.
		require.NoError(t, firstDereg())

		reenableDone := make(chan error, 1)
		go func() {
			_, rErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch,
				Enabled:        true,
			})
			reenableDone <- rErr
		}()

		select {
		case <-joiningWatcher:
		case err := <-reenableDone:
			t.Fatalf("SetLocalWorkerEnabled returned before joining first watcher: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for SetLocalWorkerEnabled to enter joinActiveWatchers")
		}

		select {
		case err := <-reenableDone:
			t.Fatalf("SetLocalWorkerEnabled returned before firstWorker exited: %v", err)
		default:
		}
		assert.Equal(t, int32(1), startCount.Load(), "second worker must not start while first watcher is still active")

		firstReleased.Store(true)
		firstWorker.exitWith(nil)
		require.NoError(t, <-reenableDone)

		// Second worker must remain CONNECTED and desktop-worker.json must remain enabled:true.
		stAfter, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, stAfter.GetStatus().GetState())
		assert.Equal(t, "wrk-second", stAfter.GetStatus().GetWorkerId())

		// Verify wire-emitted LocalWorkerStatusChangedEvent stream records the first
		// watcher's DISABLED transition before the second worker's STARTING and
		// CONNECTED(wrk-second) events, with zero trailing DISABLED after it.
		eventsMu.Lock()
		require.NotEmpty(t, statusEvents)
		lastEv := statusEvents[len(statusEvents)-1]
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, lastEv.GetState())
		assert.Equal(t, "wrk-second", lastEv.GetWorkerId())
		firstDisabledIdx := -1
		secondStartingIdx := -1
		secondConnectedIdx := -1
		for idx, ev := range statusEvents {
			if firstDisabledIdx == -1 && ev.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED {
				firstDisabledIdx = idx
			}
			if firstDisabledIdx != -1 && secondStartingIdx == -1 && ev.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING {
				secondStartingIdx = idx
			}
			if ev.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED && ev.GetWorkerId() == "wrk-second" {
				secondConnectedIdx = idx
			}
		}
		assert.GreaterOrEqual(t, firstDisabledIdx, 0, "first watcher must emit DISABLED before second start")
		assert.Greater(t, secondStartingIdx, firstDisabledIdx, "second worker STARTING must follow first watcher DISABLED")
		assert.Greater(t, secondConnectedIdx, secondStartingIdx, "second worker CONNECTED must follow STARTING")
		for _, ev := range statusEvents[secondConnectedIdx+1:] {
			assert.NotEqual(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, ev.GetState(), "old deregister watcher must not emit trailing DISABLED after new worker connects")
		}
		eventsMu.Unlock()

		u, _ := url.Parse(hubSrv.URL)
		origin, _ := huburl.Origin(u)
		pref, ok, err := readLocalWorkerPreference(dataDir, origin, "usr-1")
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, pref.Enabled, "old deregister watcher must not overwrite enabled:true")
	})

	t.Run("fatal crash / ErrKeysRefused keeps desktop-worker.json intact, emits ERROR, and ignores late OnConnectionState", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		var eventsMu sync.Mutex
		var statusEvents []*desktoppb.LocalWorkerStatus
		app.SetEventSink(func(ev *desktoppb.Event) {
			if lw := ev.GetLocalWorkerStatusChanged(); lw != nil && lw.GetStatus() != nil {
				eventsMu.Lock()
				statusEvents = append(statusEvents, lw.GetStatus())
				eventsMu.Unlock()
			}
		})

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")

		var connCB func(worker.ConnectionState)
		var dataDir string
		w := newFakeManagedWorker("wrk-crash", busywork.Snapshot{})
		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			dataDir = cfg.DataDir
			connCB = cfg.OnConnectionState
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return w, nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     stResp.GetStatus().GetResetEpoch(),
			Enabled:        true,
		})
		require.NoError(t, err)

		eventsMu.Lock()
		preCrashEvents := len(statusEvents)
		eventsMu.Unlock()

		// Crash with key refusal error.
		w.exitWith(errors.New("the hub refused this worker's public keys"))

		require.Eventually(t, func() bool {
			eventsMu.Lock()
			defer eventsMu.Unlock()
			for _, ev := range statusEvents[preCrashEvents:] {
				if ev.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR &&
					strings.Contains(ev.GetErrorMessage(), "refused") {
					return true
				}
			}
			return false
		}, 5*time.Second, 10*time.Millisecond)

		eventsMu.Lock()
		postCrashCount := len(statusEvents)
		for _, ev := range statusEvents[preCrashEvents:] {
			assert.NotEqual(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, ev.GetState(), "fatal crash must emit ERROR, never DISABLED")
		}
		eventsMu.Unlock()

		// Late OnConnectionState on the exited entry must be ignored and emit no further event.
		connCB(worker.ConnectionState{Connected: true, HubURL: hubSrv.URL})
		eventsMu.Lock()
		assert.Equal(t, postCrashCount, len(statusEvents), "late OnConnectionState must not emit a status event")
		eventsMu.Unlock()

		stAfter, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR, stAfter.GetStatus().GetState())
		assert.Contains(t, stAfter.GetStatus().GetErrorMessage(), "refused")

		// desktop-worker.json stays enabled:true so user can retry or toggle off.
		u, _ := url.Parse(hubSrv.URL)
		origin, _ := huburl.Origin(u)
		pref, ok, err := readLocalWorkerPreference(dataDir, origin, "usr-1")
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, pref.Enabled)
	})

	t.Run("late OnConnectionState on deregistered active entry is ignored", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")

		var eventsMu sync.Mutex
		var states []desktoppb.LocalWorkerState
		app.SetEventSink(func(ev *desktoppb.Event) {
			if st := ev.GetLocalWorkerStatusChanged().GetStatus(); st != nil {
				eventsMu.Lock()
				states = append(states, st.GetState())
				eventsMu.Unlock()
			}
		})

		var connCB func(worker.ConnectionState)
		var deregCB func() error
		w := newFakeManagedWorker("wrk-dereg-active", busywork.Snapshot{})
		t.Cleanup(func() { w.exitWith(nil) })
		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			connCB = cfg.OnConnectionState
			deregCB = cfg.OnDeregister
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return w, nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     stResp.GetStatus().GetResetEpoch(),
			Enabled:        true,
		})
		require.NoError(t, err)

		// Deregister while w.Wait() has not returned yet so activeInstance is still entry.
		require.NoError(t, deregCB())

		app.localWorker.stateMu.Lock()
		stillActive := app.localWorker.activeInstance != nil
		app.localWorker.stateMu.Unlock()
		require.True(t, stillActive, "entry must remain activeInstance while watcher is blocked in Wait")

		eventsMu.Lock()
		require.NotEmpty(t, states)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING, states[len(states)-1])
		eventsBeforeLate := len(states)
		eventsMu.Unlock()

		// Late OnConnectionState callbacks must be ignored while entry is deregistered.
		connCB(worker.ConnectionState{Connected: true, HubURL: hubSrv.URL})
		connCB(worker.ConnectionState{Connected: false, Err: errors.New("late drop"), HubURL: hubSrv.URL})

		stAfter, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING, stAfter.GetStatus().GetState())
		assert.Empty(t, stAfter.GetStatus().GetErrorMessage())

		eventsMu.Lock()
		assert.Len(t, states, eventsBeforeLate, "late OnConnectionState must not emit events after OnDeregister")
		eventsMu.Unlock()

		w.exitWith(nil)
		require.Eventually(t, func() bool {
			st, _ := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
			return st.GetStatus().GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED
		}, 5*time.Second, 10*time.Millisecond)
	})

	t.Run("late OnConnectionState on stopping active entry is ignored", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")

		var eventsMu sync.Mutex
		var states []desktoppb.LocalWorkerState
		app.SetEventSink(func(ev *desktoppb.Event) {
			if st := ev.GetLocalWorkerStatusChanged().GetStatus(); st != nil {
				eventsMu.Lock()
				states = append(states, st.GetState())
				eventsMu.Unlock()
			}
		})

		stopEntered := make(chan struct{})
		releaseStop := make(chan struct{})
		var releaseStopOnce sync.Once
		release := func() { releaseStopOnce.Do(func() { close(releaseStop) }) }
		t.Cleanup(release)

		var connCB func(worker.ConnectionState)
		w := newFakeManagedWorker("wrk-stop-active", busywork.Snapshot{})
		w.onStop = func() {
			close(stopEntered)
			<-releaseStop
		}
		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			connCB = cfg.OnConnectionState
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return w, nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		epoch := stResp.GetStatus().GetResetEpoch()

		_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     epoch,
			Enabled:        true,
		})
		require.NoError(t, err)

		disableDone := make(chan error, 1)
		go func() {
			_, dErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch,
				Enabled:        false,
			})
			disableDone <- dErr
		}()

		select {
		case <-stopEntered:
		case <-time.After(30 * time.Second):
			t.Fatal("SetLocalWorkerEnabled(false) did not enter Stop")
		}

		app.localWorker.stateMu.Lock()
		stillActive := app.localWorker.activeInstance != nil
		app.localWorker.stateMu.Unlock()
		require.True(t, stillActive, "entry must remain activeInstance while Stop is blocked")

		eventsMu.Lock()
		require.NotEmpty(t, states)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING, states[len(states)-1])
		eventsBeforeLate := len(states)
		eventsMu.Unlock()

		// Late OnConnectionState callbacks must be ignored while stopRequested is set.
		connCB(worker.ConnectionState{Connected: true, HubURL: hubSrv.URL})
		connCB(worker.ConnectionState{Connected: false, Err: errors.New("late drop"), HubURL: hubSrv.URL})

		stAfter, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING, stAfter.GetStatus().GetState())
		assert.Empty(t, stAfter.GetStatus().GetErrorMessage())

		eventsMu.Lock()
		assert.Len(t, states, eventsBeforeLate, "late OnConnectionState must not emit events while stopping")
		eventsMu.Unlock()

		release()
		select {
		case dErr := <-disableDone:
			require.NoError(t, dErr)
		case <-time.After(30 * time.Second):
			t.Fatal("SetLocalWorkerEnabled(false) did not finish after releasing Stop")
		}
	})
}

func TestDesktopLocalWorker_ResetCancelsInFlightWithoutOpMuDeadlockAndFencesEpochs(t *testing.T) {
	workersDir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		_, _ = newInMemoryDistributedProxy(t, app, "http://hub.example.test", "usr-1", "tok-1")

		enteredStart := make(chan struct{})
		releaseStartDrain := make(chan struct{})
		var releaseDrainOnce sync.Once
		releaseDrain := func() { releaseDrainOnce.Do(func() { close(releaseStartDrain) }) }
		t.Cleanup(releaseDrain)
		startCanceled := atomic.Bool{}
		startDrainFinished := atomic.Bool{}

		var callNum atomic.Int32
		app.localWorker.startManaged = func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			if callNum.Add(1) == 1 {
				close(enteredStart)
				<-ctx.Done()
				startCanceled.Store(true)
				<-releaseStartDrain
				startDrainFinished.Store(true)
				return nil, ctx.Err()
			}
			assert.True(t, startDrainFinished.Load(), "epoch N+1 start must not cut ahead of epoch N in-flight drain")
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return newFakeManagedWorker("wrk-epoch-2", busywork.Snapshot{}), nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		epoch1 := stResp.GetStatus().GetResetEpoch()

		start1Err := make(chan error, 1)
		go func() {
			_, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch1,
				Enabled:        true,
			})
			start1Err <- sErr
		}()

		<-enteredStart

		// ResetLocalWorker must cancel oldEp immediately without deadlocking on opMu,
		// AND must wait on oldEp.inFlight before returning.
		reset1Done := make(chan uint64, 1)
		go func() {
			rResp, rErr := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{
				ResetEpoch: epoch1,
			})
			require.NoError(t, rErr)
			reset1Done <- rResp.GetResetEpoch()
		}()

		synctest.Wait()
		require.True(t, startCanceled.Load(),
			"ResetLocalWorker must cancel in-flight StartManaged immediately without waiting on opMu")

		// Start an epoch-2 request AND a stale-epoch-1 replay while epoch-1 teardown is still blocked.
		epoch2 := epoch1 + 1
		staleReplayDone := make(chan uint64, 1)
		go func() {
			rResp, rErr := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{
				ResetEpoch: epoch1,
			})
			require.NoError(t, rErr)
			staleReplayDone <- rResp.GetResetEpoch()
		}()

		start2Done := make(chan *desktoppb.LocalWorkerStatus, 1)
		go func() {
			sResp, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch2,
				Enabled:        true,
			})
			require.NoError(t, sErr)
			start2Done <- sResp.GetStatus()
		}()

		assertLocalWorkerPending(t, reset1Done, "ResetLocalWorker returned before canceled StartManaged finished draining")
		assertLocalWorkerPending(t, staleReplayDone, "stale ResetLocalWorker replay returned before epoch-1 teardown finished")
		assertLocalWorkerPending(t, start2Done, "epoch-2 SetLocalWorkerEnabled returned before epoch-1 teardown finished")

		releaseDrain()

		require.Error(t, <-start1Err)
		assert.Equal(t, epoch2, <-reset1Done)
		assert.Equal(t, epoch2, <-staleReplayDone)
		st2 := <-start2Done
		assert.Equal(t, "wrk-epoch-2", st2.GetWorkerId())
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, st2.GetState())
	})
}

func TestDesktopLocalWorker_RetireConnectionRelaysScopedToProxyAndInspectBusyWork(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	workersDir := t.TempDir()
	app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

	hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
	proxyA := newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")
	connA := app.connection

	wantBusy := busywork.Snapshot{
		Terminals: []busywork.Terminal{{TabID: "term-local", Title: "Build", TotalCount: 1}},
	}
	workerA := newFakeManagedWorker("wrk-A", wantBusy)
	app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
		return workerA, nil
	}

	stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
	require.NoError(t, err)
	_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
		ExpectedUserId: "usr-1",
		ResetEpoch:     stResp.GetStatus().GetResetEpoch(),
		Enabled:        true,
	})
	require.NoError(t, err)

	// InspectLocalBusyWork returns Distributed local Worker's busy work.
	gotBusy, err := app.InspectLocalBusyWork(context.Background())
	require.NoError(t, err)
	assert.Equal(t, wantBusy, gotBusy)

	// Calling ResetConnectionSession with an unrelated proxy does NOT stop proxyA's worker.
	otherProxy, err := newProxy(hubSrv.URL)
	require.NoError(t, err)
	app.localWorker.ResetConnectionSession(otherProxy)
	assert.Equal(t, int32(0), workerA.stopCalled.Load())

	// Calling retireConnectionRelays on the active connection stops proxyA's worker outside lifecycleMu.
	var sidecarInfoInStop *desktoppb.SidecarInfo
	workerA.onStop = func() {
		require.True(t, app.lifecycleMu.TryRLock(),
			"retireConnectionRelays must release lifecycleMu before stopping localWorker")
		app.lifecycleMu.RUnlock()
		sidecarInfoInStop = app.SidecarInfo()
	}
	app.retireConnectionRelays(connA)
	assert.Equal(t, int32(1), workerA.stopCalled.Load())
	require.NotNil(t, sidecarInfoInStop)
	assert.Equal(t, desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_DISTRIBUTED, sidecarInfoInStop.GetShellMode())
	_ = proxyA
}

func TestDesktopLocalWorker_GetStatusReportsStartingWhileStartManagedBlocked(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	workersDir := t.TempDir()
	app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

	hubSrv := newFakeLocalWorkerHub(t, "usr-alice", "tok-alice")
	newTestDistributedProxy(t, app, hubSrv.URL, "tok-alice")

	runCase := func(t *testing.T, label string, startOp func(epoch uint64) (*desktoppb.LocalWorkerStatus, error)) uint64 {
		t.Helper()

		enteredStart := make(chan struct{})
		releaseStart := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseStart) }) }
		t.Cleanup(release)

		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			close(enteredStart)
			<-releaseStart
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return newFakeManagedWorker("wrk-"+label, busywork.Snapshot{}), nil
		}

		stBefore, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-alice"})
		require.NoError(t, err)
		epoch := stBefore.GetStatus().GetResetEpoch()

		type opResult struct {
			status *desktoppb.LocalWorkerStatus
			err    error
		}
		opDone := make(chan opResult, 1)
		go func() {
			st, opErr := startOp(epoch)
			opDone <- opResult{status: st, err: opErr}
		}()

		select {
		case <-enteredStart:
		case <-time.After(30 * time.Second):
			t.Fatalf("%s did not enter startManaged", label)
		}

		// While StartManaged is running and activeInstance is still nil,
		// GetLocalWorkerStatus must report STARTING without blocking on opMu.
		duringStart, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-alice"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING, duringStart.GetStatus().GetState())
		assert.True(t, duringStart.GetStatus().GetEnabled())
		assert.Equal(t, epoch, duringStart.GetStatus().GetResetEpoch())

		// Another user must still see DISABLED while usr-alice is starting.
		otherUser, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-bob"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, otherUser.GetStatus().GetState())
		assert.False(t, otherUser.GetStatus().GetEnabled())

		release()

		select {
		case res := <-opDone:
			require.NoError(t, res.err)
			assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, res.status.GetState())
			assert.Equal(t, "wrk-"+label, res.status.GetWorkerId())
		case <-time.After(30 * time.Second):
			t.Fatalf("%s did not complete after releasing startManaged", label)
		}

		return epoch
	}

	epoch1 := runCase(t, "enable", func(epoch uint64) (*desktoppb.LocalWorkerStatus, error) {
		resp, err := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-alice",
			ResetEpoch:     epoch,
			Enabled:        true,
		})
		if err != nil {
			return nil, err
		}
		return resp.GetStatus(), nil
	})

	_, err := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{
		ResetEpoch: epoch1,
	})
	require.NoError(t, err)

	runCase(t, "reconcile", func(epoch uint64) (*desktoppb.LocalWorkerStatus, error) {
		resp, err := app.ReconcileLocalWorker(context.Background(), &desktoppb.ReconcileLocalWorkerRequest{
			ExpectedUserId: "usr-alice",
			ResetEpoch:     epoch,
		})
		if err != nil {
			return nil, err
		}
		return resp.GetStatus(), nil
	})
}

func TestDesktopLocalWorker_PhaseBAndShutdownCancelInFlightWithoutOpMuDeadlock(t *testing.T) {
	t.Run("ResetLocalWorker cancels blocked GetCurrentUser without opMu deadlock", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")

		enteredGetUser := make(chan struct{})
		releaseCleanup := make(chan struct{})
		var enterOnce sync.Once
		var releaseCleanupOnce sync.Once
		t.Cleanup(func() { releaseCleanupOnce.Do(func() { close(releaseCleanup) }) })

		hubSrv.handler.mu.Lock()
		hubSrv.handler.onGetCurrentUser = func(ctx context.Context, _ string) error {
			enterOnce.Do(func() { close(enteredGetUser) })
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-releaseCleanup:
				return context.Canceled
			}
		}
		hubSrv.handler.mu.Unlock()

		var startCalls atomic.Int32
		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			startCalls.Add(1)
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return newFakeManagedWorker("wrk-after-reset", busywork.Snapshot{}), nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		epoch1 := stResp.GetStatus().GetResetEpoch()

		start1Err := make(chan error, 1)
		go func() {
			_, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch1,
				Enabled:        true,
			})
			start1Err <- sErr
		}()

		select {
		case <-enteredGetUser:
		case <-time.After(30 * time.Second):
			t.Fatal("SetLocalWorkerEnabled did not reach GetCurrentUser")
		}

		type resetResult struct {
			epoch uint64
			err   error
		}
		resetDone := make(chan resetResult, 1)
		go func() {
			rResp, rErr := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{
				ResetEpoch: epoch1,
			})
			resetDone <- resetResult{epoch: rResp.GetResetEpoch(), err: rErr}
		}()

		var epoch2 uint64
		select {
		case res := <-resetDone:
			require.NoError(t, res.err)
			epoch2 = res.epoch
		case <-time.After(30 * time.Second):
			t.Fatal("ResetLocalWorker deadlocked on opMu while GetCurrentUser was blocked")
		}

		select {
		case sErr := <-start1Err:
			require.Error(t, sErr)
			assert.ErrorIs(t, sErr, context.Canceled)
		case <-time.After(30 * time.Second):
			t.Fatal("canceled SetLocalWorkerEnabled did not return")
		}
		assert.Equal(t, epoch1+1, epoch2)
		assert.Equal(t, int32(0), startCalls.Load())

		// After unblocking GetCurrentUser, a start on epoch2 succeeds cleanly.
		hubSrv.handler.mu.Lock()
		hubSrv.handler.onGetCurrentUser = nil
		hubSrv.handler.mu.Unlock()

		st2, err := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     epoch2,
			Enabled:        true,
		})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, st2.GetStatus().GetState())
		assert.Equal(t, int32(1), startCalls.Load())
	})

	t.Run("disconnectAndStopLocalRuntime cancels blocked GetCurrentUser without opMu deadlock", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")
		conn := app.connection

		enteredGetUser := make(chan struct{})
		releaseCleanup := make(chan struct{})
		var enterOnce sync.Once
		var releaseCleanupOnce sync.Once
		t.Cleanup(func() { releaseCleanupOnce.Do(func() { close(releaseCleanup) }) })

		hubSrv.handler.mu.Lock()
		hubSrv.handler.onGetCurrentUser = func(ctx context.Context, _ string) error {
			enterOnce.Do(func() { close(enteredGetUser) })
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-releaseCleanup:
				return context.Canceled
			}
		}
		hubSrv.handler.mu.Unlock()

		var startCalls atomic.Int32
		app.localWorker.startManaged = func(_ context.Context, _ worker.ManagedConfig) (managedWorkerHandle, error) {
			startCalls.Add(1)
			return newFakeManagedWorker("wrk-unexpected", busywork.Snapshot{}), nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		epoch1 := stResp.GetStatus().GetResetEpoch()

		start1Err := make(chan error, 1)
		go func() {
			_, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch1,
				Enabled:        true,
			})
			start1Err <- sErr
		}()

		select {
		case <-enteredGetUser:
		case <-time.After(30 * time.Second):
			t.Fatal("SetLocalWorkerEnabled did not reach GetCurrentUser")
		}

		disconnectDone := make(chan error, 1)
		go func() {
			disconnectDone <- app.disconnectAndStopLocalRuntime()
		}()

		select {
		case dErr := <-disconnectDone:
			require.NoError(t, dErr)
		case <-time.After(30 * time.Second):
			t.Fatal("disconnectAndStopLocalRuntime deadlocked on opMu while GetCurrentUser was blocked")
		}

		select {
		case sErr := <-start1Err:
			require.Error(t, sErr)
			assert.ErrorIs(t, sErr, context.Canceled)
		case <-time.After(30 * time.Second):
			t.Fatal("canceled SetLocalWorkerEnabled did not return")
		}
		assert.Equal(t, int32(0), startCalls.Load())
		assert.NoError(t, app.ctx.Err(), "Phase B teardown must abort GetCurrentUser via oldEp.cancel(), not app.ctx")
		assert.ErrorIs(t, conn.ctx.Err(), context.Canceled)

		stAfter, err := app.localWorker.GetStatus(nil, "usr-1")
		require.NoError(t, err)
		assert.Greater(t, stAfter.GetResetEpoch(), epoch1)
	})

	t.Run("disconnectAndStopLocalRuntime cancels blocked StartManaged and waits on oldEp.inFlight", func(t *testing.T) {
		workersDir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

			app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
			_, _ = newInMemoryDistributedProxy(t, app, "http://hub.example.test", "usr-1", "tok-1")
			conn := app.connection

			enteredStart := make(chan struct{})
			startCanceled := make(chan struct{})
			releaseStartDrain := make(chan struct{})
			var releaseDrainOnce sync.Once
			releaseDrain := func() { releaseDrainOnce.Do(func() { close(releaseStartDrain) }) }
			t.Cleanup(releaseDrain)
			var drainCompleted atomic.Bool

			app.localWorker.startManaged = func(ctx context.Context, _ worker.ManagedConfig) (managedWorkerHandle, error) {
				close(enteredStart)
				<-ctx.Done()
				close(startCanceled)
				<-releaseStartDrain
				drainCompleted.Store(true)
				return nil, ctx.Err()
			}

			stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
			require.NoError(t, err)
			epoch1 := stResp.GetStatus().GetResetEpoch()

			start1Err := make(chan error, 1)
			go func() {
				_, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
					ExpectedUserId: "usr-1",
					ResetEpoch:     epoch1,
					Enabled:        true,
				})
				start1Err <- sErr
			}()

			<-enteredStart

			app.localWorker.stateMu.Lock()
			assert.Nil(t, app.localWorker.activeInstance)
			app.localWorker.stateMu.Unlock()

			disconnectDone := make(chan error, 1)
			var sawDrainCompleted atomic.Bool
			go func() {
				dErr := app.disconnectAndStopLocalRuntime()
				sawDrainCompleted.Store(drainCompleted.Load())
				disconnectDone <- dErr
			}()

			<-startCanceled

			// Neither app.ctx nor conn.ctx (canceled only in Phase C) is canceled yet,
			// proving oldEp.cancel() aborted StartManaged and Phase B is still waiting
			// on oldEp.inFlight before Phase C runs.
			assertLocalWorkerPending(t, disconnectDone,
				"disconnectAndStopLocalRuntime returned before canceled StartManaged finished draining")
			assert.NoError(t, app.ctx.Err())
			assert.NoError(t, conn.ctx.Err())

			releaseDrain()

			require.NoError(t, <-disconnectDone)
			assert.True(t, sawDrainCompleted.Load(), "Phase B teardown must wait for oldEp.inFlight before returning")

			sErr := <-start1Err
			require.Error(t, sErr)
			assert.ErrorIs(t, sErr, context.Canceled)
			assert.ErrorIs(t, conn.ctx.Err(), context.Canceled)

			stAfter, err := app.localWorker.GetStatus(nil, "usr-1")
			require.NoError(t, err)
			assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, stAfter.GetState())
			assert.Greater(t, stAfter.GetResetEpoch(), epoch1)
		})
	})

	t.Run("Shutdown cancels blocked GetCurrentUser without opMu deadlock", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		workersDir := t.TempDir()
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		hubSrv := newFakeLocalWorkerHub(t, "usr-1", "tok-1")
		newTestDistributedProxy(t, app, hubSrv.URL, "tok-1")

		enteredGetUser := make(chan struct{})
		releaseCleanup := make(chan struct{})
		var enterOnce sync.Once
		var releaseCleanupOnce sync.Once
		t.Cleanup(func() { releaseCleanupOnce.Do(func() { close(releaseCleanup) }) })

		hubSrv.handler.mu.Lock()
		hubSrv.handler.onGetCurrentUser = func(ctx context.Context, _ string) error {
			enterOnce.Do(func() { close(enteredGetUser) })
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-releaseCleanup:
				return context.Canceled
			}
		}
		hubSrv.handler.mu.Unlock()

		var startCalls atomic.Int32
		app.localWorker.startManaged = func(_ context.Context, _ worker.ManagedConfig) (managedWorkerHandle, error) {
			startCalls.Add(1)
			return newFakeManagedWorker("wrk-unexpected", busywork.Snapshot{}), nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		epoch1 := stResp.GetStatus().GetResetEpoch()

		start1Err := make(chan error, 1)
		go func() {
			_, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch1,
				Enabled:        true,
			})
			start1Err <- sErr
		}()

		select {
		case <-enteredGetUser:
		case <-time.After(30 * time.Second):
			t.Fatal("SetLocalWorkerEnabled did not reach GetCurrentUser")
		}

		shutdownDone := make(chan error, 1)
		go func() { shutdownDone <- app.Shutdown() }()

		select {
		case shErr := <-shutdownDone:
			require.NoError(t, shErr)
		case <-time.After(30 * time.Second):
			t.Fatal("Shutdown deadlocked while GetCurrentUser was blocked")
		}

		select {
		case sErr := <-start1Err:
			require.Error(t, sErr)
			assert.ErrorIs(t, sErr, context.Canceled)
		case <-time.After(30 * time.Second):
			t.Fatal("canceled SetLocalWorkerEnabled did not return")
		}
		assert.Equal(t, int32(0), startCalls.Load())
	})

	t.Run("Shutdown Phase B cancels blocked StartManaged and waits on oldEp.inFlight", func(t *testing.T) {
		workersDir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

			app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
			_, _ = newInMemoryDistributedProxy(t, app, "http://hub.example.test", "usr-1", "tok-1")
			conn := app.connection

			enteredStart := make(chan struct{})
			startCanceled := make(chan struct{})
			releaseStartDrain := make(chan struct{})
			var releaseDrainOnce sync.Once
			releaseDrain := func() { releaseDrainOnce.Do(func() { close(releaseStartDrain) }) }
			t.Cleanup(releaseDrain)
			var drainCompleted atomic.Bool

			app.localWorker.startManaged = func(ctx context.Context, _ worker.ManagedConfig) (managedWorkerHandle, error) {
				close(enteredStart)
				<-ctx.Done()
				close(startCanceled)
				<-releaseStartDrain
				drainCompleted.Store(true)
				return nil, ctx.Err()
			}

			stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
			require.NoError(t, err)
			epoch1 := stResp.GetStatus().GetResetEpoch()

			start1Err := make(chan error, 1)
			go func() {
				_, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
					ExpectedUserId: "usr-1",
					ResetEpoch:     epoch1,
					Enabled:        true,
				})
				start1Err <- sErr
			}()

			<-enteredStart

			shutdownDone := make(chan error, 1)
			var sawDrainCompleted atomic.Bool
			go func() {
				shErr := app.Shutdown()
				sawDrainCompleted.Store(drainCompleted.Load())
				shutdownDone <- shErr
			}()

			<-startCanceled

			// Advance synctest's virtual clock past operationDrainTimeout so
			// Shutdown advances into Phase B's localWorker.CloseAll(), rotates
			// currentEpoch without deadlocking opMu, and blocks on oldEp.inFlight.
			time.Sleep(operationDrainTimeout)
			assertLocalWorkerPending(t, shutdownDone,
				"Shutdown returned before Phase B oldEp.inFlight finished draining")

			stDuringDrain, err := app.localWorker.GetStatus(nil, "usr-1")
			require.NoError(t, err)
			assert.Greater(t, stDuringDrain.GetResetEpoch(), epoch1)
			assert.NoError(t, conn.ctx.Err(), "Phase C must not cancel conn.ctx before Phase B finishes waiting on oldEp.inFlight")

			releaseDrain()

			require.NoError(t, <-shutdownDone)
			assert.True(t, sawDrainCompleted.Load(), "Shutdown Phase B must wait for oldEp.inFlight before returning")
			require.Error(t, <-start1Err)
			assert.ErrorIs(t, conn.ctx.Err(), context.Canceled)
		})
	})
}

func TestDesktopLocalWorker_PostStartManagedEpochRecheckRollsBackWorker(t *testing.T) {
	workersDir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
		_, _ = newInMemoryDistributedProxy(t, app, "http://hub.example.test", "usr-1", "tok-1")

		enteredStart := make(chan struct{})
		stopEntered := make(chan struct{})
		releaseStop := make(chan struct{})
		var releaseStopOnce sync.Once
		release := func() { releaseStopOnce.Do(func() { close(releaseStop) }) }
		t.Cleanup(release)

		liveWorker := newFakeManagedWorker("wrk-superseded", busywork.Snapshot{})
		var rollbackFinished atomic.Bool
		liveWorker.onStop = func() {
			close(stopEntered)
			<-releaseStop
			rollbackFinished.Store(true)
		}

		app.localWorker.startManaged = func(ctx context.Context, _ worker.ManagedConfig) (managedWorkerHandle, error) {
			close(enteredStart)
			// Wait for ResetLocalWorker to rotate the epoch, then return a live
			// worker to exercise the post-StartManaged epoch re-check rollback.
			<-ctx.Done()
			return liveWorker, nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		epoch1 := stResp.GetStatus().GetResetEpoch()

		start1Err := make(chan error, 1)
		go func() {
			_, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch1,
				Enabled:        true,
			})
			start1Err <- sErr
		}()

		<-enteredStart

		type resetResult struct {
			epoch uint64
			err   error
		}
		resetDone := make(chan resetResult, 1)
		var sawRollbackFinished atomic.Bool
		go func() {
			rResp, rErr := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{
				ResetEpoch: epoch1,
			})
			sawRollbackFinished.Store(rollbackFinished.Load())
			resetDone <- resetResult{epoch: rResp.GetResetEpoch(), err: rErr}
		}()

		<-stopEntered

		// ResetLocalWorker must remain blocked in oldEp.inFlight.Wait() until the
		// rollback finishes Stop() and Wait() on the superseded worker.
		assertLocalWorkerPending(t, resetDone,
			"ResetLocalWorker returned before post-StartManaged rollback finished")

		release()

		require.ErrorContains(t, <-start1Err, "superseded by session reset")

		res := <-resetDone
		require.NoError(t, res.err)
		assert.Equal(t, epoch1+1, res.epoch)
		assert.True(t, sawRollbackFinished.Load(), "ResetLocalWorker must wait for post-StartManaged rollback via oldEp.inFlight")

		assert.Equal(t, int32(1), liveWorker.stopCalled.Load(), "superseded worker must be stopped")
		assert.Equal(t, int32(1), liveWorker.waitCalled.Load(), "superseded worker must be joined via Wait")

		app.localWorker.stateMu.Lock()
		assert.Nil(t, app.localWorker.activeInstance)
		assert.Empty(t, app.localWorker.activeWatchers)
		app.localWorker.stateMu.Unlock()

		stAfter, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, stAfter.GetStatus().GetState())
		assert.Empty(t, stAfter.GetStatus().GetWorkerId())
		assert.Equal(t, epoch1+1, stAfter.GetStatus().GetResetEpoch())
	})
}

func TestDesktopLocalWorker_ReconcileForeignAccountStopsRunningWorker(t *testing.T) {
	t.Run("reconcile for disabled account stops foreign worker cleanly", func(t *testing.T) {
		workersDir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
			app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

			const hubURL = "http://hub.example.test"
			_, _ = newInMemoryDistributedProxy(t, app, hubURL, "usr-alice", "tok-alice")

			var eventsMu sync.Mutex
			var states []desktoppb.LocalWorkerState
			app.SetEventSink(func(ev *desktoppb.Event) {
				if st := ev.GetLocalWorkerStatusChanged().GetStatus(); st != nil {
					eventsMu.Lock()
					states = append(states, st.GetState())
					eventsMu.Unlock()
				}
			})

			aliceWorker := newFakeManagedWorker("wrk-alice", busywork.Snapshot{})
			t.Cleanup(func() { aliceWorker.exitWith(nil) })
			var aliceDataDir string
			app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
				aliceDataDir = cfg.DataDir
				cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
				return aliceWorker, nil
			}

			stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-alice"})
			require.NoError(t, err)
			epoch := stResp.GetStatus().GetResetEpoch()

			_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-alice",
				ResetEpoch:     epoch,
				Enabled:        true,
			})
			require.NoError(t, err)

			eventsMu.Lock()
			eventsBeforeReconcile := len(states)
			eventsMu.Unlock()

			// usr-bob has no desktop-worker.json; ReconcileLocalWorker must stop
			// usr-alice's foreign Worker instead of setting stopRequested without Stop().
			recResp, err := app.ReconcileLocalWorker(context.Background(), &desktoppb.ReconcileLocalWorkerRequest{
				ExpectedUserId: "usr-bob",
				ResetEpoch:     epoch,
			})
			require.NoError(t, err)
			assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, recResp.GetStatus().GetState())
			assert.Equal(t, int32(1), aliceWorker.stopCalled.Load(), "foreign worker must be stopped cleanly")
			assert.Equal(t, int32(1), aliceWorker.waitCalled.Load(), "foreign worker watcher must be joined")

			app.localWorker.stateMu.Lock()
			assert.Nil(t, app.localWorker.activeInstance, "activeInstance must be cleared after stopping foreign worker")
			app.localWorker.stateMu.Unlock()

			eventsMu.Lock()
			assert.Contains(t, states[eventsBeforeReconcile:], desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED)
			eventsMu.Unlock()

			// usr-alice's persisted preference must stay intact.
			u, _ := url.Parse(hubURL)
			origin, _ := huburl.Origin(u)
			pref, ok, readErr := readLocalWorkerPreference(aliceDataDir, origin, "usr-alice")
			require.NoError(t, readErr)
			require.True(t, ok)
			assert.True(t, pref.Enabled)
		})
	})

	t.Run("reconcile with unreadable preference stops foreign worker instead of silencing it", func(t *testing.T) {
		workersDir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
			app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

			const hubURL = "http://hub.example.test"
			_, _ = newInMemoryDistributedProxy(t, app, hubURL, "usr-alice", "tok-alice")

			aliceWorker := newFakeManagedWorker("wrk-alice-corrupt", busywork.Snapshot{})
			t.Cleanup(func() { aliceWorker.exitWith(nil) })
			app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
				cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
				return aliceWorker, nil
			}

			stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-alice"})
			require.NoError(t, err)
			epoch := stResp.GetStatus().GetResetEpoch()

			_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-alice",
				ResetEpoch:     epoch,
				Enabled:        true,
			})
			require.NoError(t, err)

			u, _ := url.Parse(hubURL)
			origin, _ := huburl.Origin(u)
			bobDir, err := app.localWorker.dataDirFor(origin, "usr-bob")
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(bobDir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(bobDir, localWorkerPrefFileName), []byte("{corrupt"), 0o600))

			_, err = app.ReconcileLocalWorker(context.Background(), &desktoppb.ReconcileLocalWorkerRequest{
				ExpectedUserId: "usr-bob",
				ResetEpoch:     epoch,
			})
			require.Error(t, err)
			assert.Equal(t, int32(1), aliceWorker.stopCalled.Load(), "foreign worker must be stopped even when reading preference fails")

			app.localWorker.stateMu.Lock()
			assert.Nil(t, app.localWorker.activeInstance)
			app.localWorker.stateMu.Unlock()
		})
	})
}

func TestDesktopLocalWorker_ReconcileDuringDeregisterDoesNotResurrect(t *testing.T) {
	workersDir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

		const hubURL = "http://hub.example.test"
		_, _ = newInMemoryDistributedProxy(t, app, hubURL, "usr-1", "tok-1")

		var firstDereg func() error
		firstWorker := newFakeManagedWorker("wrk-dereg-reconcile", busywork.Snapshot{})
		t.Cleanup(func() { firstWorker.exitWith(nil) })
		var startCount atomic.Int32
		var dataDir string

		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			dataDir = cfg.DataDir
			if startCount.Add(1) == 1 {
				firstDereg = cfg.OnDeregister
				cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
				return firstWorker, nil
			}
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return newFakeManagedWorker("wrk-resurrected", busywork.Snapshot{}), nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		epoch := stResp.GetStatus().GetResetEpoch()

		_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     epoch,
			Enabled:        true,
		})
		require.NoError(t, err)

		// Fire OnDeregister while firstWorker.Wait() is still draining so
		// watchEntry has NOT written Enabled: false to desktop-worker.json yet.
		require.NoError(t, firstDereg())

		type recResult struct {
			status *desktoppb.LocalWorkerStatus
			err    error
		}
		recDone := make(chan recResult, 1)
		go func() {
			rResp, rErr := app.ReconcileLocalWorker(context.Background(), &desktoppb.ReconcileLocalWorkerRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch,
			})
			recDone <- recResult{status: rResp.GetStatus(), err: rErr}
		}()

		assertLocalWorkerPending(t, recDone, "ReconcileLocalWorker must wait for deregistering watcher before reading desktop-worker.json")
		assert.Equal(t, int32(1), startCount.Load())

		firstWorker.exitWith(nil)
		res := <-recDone
		require.NoError(t, res.err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, res.status.GetState())
		assert.False(t, res.status.GetEnabled())
		assert.Equal(t, int32(1), startCount.Load(), "ReconcileLocalWorker must not resurrect a deregistered local Worker")

		u, _ := url.Parse(hubURL)
		origin, _ := huburl.Origin(u)
		pref, ok, readErr := readLocalWorkerPreference(dataDir, origin, "usr-1")
		require.NoError(t, readErr)
		require.True(t, ok)
		assert.False(t, pref.Enabled)
	})
}

func TestConnectDistributed_DoesNotHoldLifecycleMuAcrossSetDistributedProxy(t *testing.T) {
	setTestHome(t)
	workersDir := t.TempDir()

	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == leapmuxv1connect.SystemServiceGetSystemInfoProcedure {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{}"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(probeSrv.Close)

	app := NewApp("")
	stopEntered := make(chan struct{})
	releaseStop := make(chan struct{})
	var releaseStopOnce sync.Once
	release := func() { releaseStopOnce.Do(func() { close(releaseStop) }) }
	t.Cleanup(func() {
		release()
		require.NoError(t, app.Shutdown())
	})

	app.localWorker.workersDir = func() (string, error) { return workersDir, nil }
	_, _ = newInMemoryDistributedProxy(t, app, "http://prior-hub.example.test", "usr-1", "tok-1")

	priorWorker := newFakeManagedWorker("wrk-prior", busywork.Snapshot{})
	priorWorker.onStop = func() {
		close(stopEntered)
		<-releaseStop
	}
	app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
		return priorWorker, nil
	}

	stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
	require.NoError(t, err)
	epoch1 := stResp.GetStatus().GetResetEpoch()

	_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
		ExpectedUserId: "usr-1",
		ResetEpoch:     epoch1,
		Enabled:        true,
	})
	require.NoError(t, err)

	// Return App to launcher state while a concurrent ResetLocalWorker still
	// holds latestReset waiting on priorWorker.Stop().
	app.lifecycleMu.Lock()
	app.connection = nil
	app.lifecycleMu.Unlock()

	resetDone := make(chan error, 1)
	go func() {
		_, rErr := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{
			ResetEpoch: epoch1,
		})
		resetDone <- rErr
	}()

	select {
	case <-stopEntered:
	case <-time.After(30 * time.Second):
		t.Fatal("ResetLocalWorker did not enter priorWorker.Stop")
	}

	connectDone := make(chan error, 1)
	go func() {
		connectDone <- app.ConnectDistributed(context.Background(), probeSrv.URL)
	}()

	// Wait until ConnectDistributed advances past probeHub into SetDistributedProxy,
	// rotating currentEpoch to epoch1+2 and blocking on <-predecessor.
	require.Eventually(t, func() bool {
		st, _ := app.localWorker.GetStatus(nil, "usr-1")
		return st.GetResetEpoch() >= epoch1+2
	}, 30*time.Second, time.Millisecond)

	// While SetDistributedProxy is waiting on the in-flight ResetLocalWorker,
	// lifecycleMu must NOT be held.
	require.True(t, app.lifecycleMu.TryRLock(), "ConnectDistributed must not hold lifecycleMu across SetDistributedProxy")
	app.lifecycleMu.RUnlock()

	infoDuringWait := app.SidecarInfo()
	assert.False(t, infoDuringWait.GetConnected())
	assert.Equal(t, desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_LAUNCHER, infoDuringWait.GetShellMode())

	release()

	select {
	case rErr := <-resetDone:
		require.NoError(t, rErr)
	case <-time.After(30 * time.Second):
		t.Fatal("ResetLocalWorker did not finish")
	}
	select {
	case cErr := <-connectDone:
		require.NoError(t, cErr)
	case <-time.After(30 * time.Second):
		t.Fatal("ConnectDistributed did not finish")
	}

	infoAfter := app.SidecarInfo()
	assert.True(t, infoAfter.GetConnected())
	assert.Equal(t, desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_DISTRIBUTED, infoAfter.GetShellMode())

	app.lifecycleMu.RLock()
	connProxy := app.connection.proxy
	app.lifecycleMu.RUnlock()
	app.localWorker.stateMu.Lock()
	boundProxy := app.localWorker.distributedProxy
	app.localWorker.stateMu.Unlock()
	assert.Same(t, connProxy, boundProxy, "ConnectDistributed must bind the committed proxy on localWorker")
}

func TestDesktopLocalWorker_StatusEventsAreStrictlyOrdered(t *testing.T) {
	t.Run("install STARTING always precedes concurrent OnConnectionState CONNECTED", func(t *testing.T) {
		workersDir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
			app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

			const hubURL = "http://hub.example.test"
			_, _ = newInMemoryDistributedProxy(t, app, hubURL, "usr-1", "tok-1")

			startingInSink := make(chan struct{})
			releaseStarting := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseStarting) }) }
			t.Cleanup(release)

			var startingOnce sync.Once
			var eventsMu sync.Mutex
			var recorded []*desktoppb.LocalWorkerStatus
			app.SetEventSink(func(ev *desktoppb.Event) {
				st := ev.GetLocalWorkerStatusChanged().GetStatus()
				if st == nil {
					return
				}
				if st.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING && st.GetWorkerId() == "wrk-order" {
					startingOnce.Do(func() {
						close(startingInSink)
						<-releaseStarting
					})
				}
				eventsMu.Lock()
				recorded = append(recorded, st)
				eventsMu.Unlock()
			})

			var connCB func(worker.ConnectionState)
			w := newFakeManagedWorker("wrk-order", busywork.Snapshot{})
			app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
				connCB = cfg.OnConnectionState
				return w, nil
			}

			stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
			require.NoError(t, err)
			epoch := stResp.GetStatus().GetResetEpoch()

			startDone := make(chan error, 1)
			go func() {
				_, sErr := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
					ExpectedUserId: "usr-1",
					ResetEpoch:     epoch,
					Enabled:        true,
				})
				startDone <- sErr
			}()

			<-startingInSink

			connDone := make(chan struct{})
			go func() {
				defer close(connDone)
				connCB(worker.ConnectionState{Connected: true, HubURL: hubURL})
			}()

			// OnConnectionState must not overtake the earlier STARTING frame.
			assertLocalWorkerPending(t, connDone, "OnConnectionState overtook earlier STARTING status frame")

			release()
			require.NoError(t, <-startDone)
			<-connDone

			eventsMu.Lock()
			defer eventsMu.Unlock()
			startingIdx := -1
			connectedIdx := -1
			for idx, ev := range recorded {
				if ev.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING && ev.GetWorkerId() == "wrk-order" {
					startingIdx = idx
				}
				if ev.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED && ev.GetWorkerId() == "wrk-order" {
					connectedIdx = idx
				}
			}
			require.GreaterOrEqual(t, startingIdx, 0)
			require.Greater(t, connectedIdx, startingIdx, "CONNECTED must be delivered after STARTING")
		})
	})

	t.Run("epoch-1 OnConnectionState never arrives after epoch-2 ResetLocalWorker DISABLED", func(t *testing.T) {
		workersDir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
			app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

			const hubURL = "http://hub.example.test"
			_, _ = newInMemoryDistributedProxy(t, app, hubURL, "usr-1", "tok-1")

			reconnInSink := make(chan struct{})
			releaseReconn := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseReconn) }) }
			t.Cleanup(release)

			var reconnOnce sync.Once
			var eventsMu sync.Mutex
			var recorded []*desktoppb.LocalWorkerStatus
			app.SetEventSink(func(ev *desktoppb.Event) {
				st := ev.GetLocalWorkerStatusChanged().GetStatus()
				if st == nil {
					return
				}
				if st.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_RECONNECTING {
					reconnOnce.Do(func() {
						close(reconnInSink)
						<-releaseReconn
					})
				}
				eventsMu.Lock()
				recorded = append(recorded, st)
				eventsMu.Unlock()
			})

			var connCB func(worker.ConnectionState)
			w := newFakeManagedWorker("wrk-epoch-order", busywork.Snapshot{})
			app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
				connCB = cfg.OnConnectionState
				cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
				return w, nil
			}

			stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
			require.NoError(t, err)
			epoch1 := stResp.GetStatus().GetResetEpoch()

			_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
				ExpectedUserId: "usr-1",
				ResetEpoch:     epoch1,
				Enabled:        true,
			})
			require.NoError(t, err)

			reconnDone := make(chan struct{})
			go func() {
				defer close(reconnDone)
				connCB(worker.ConnectionState{Connected: false, Err: errors.New("transient drop"), HubURL: hubURL})
			}()

			<-reconnInSink

			resetDone := make(chan uint64, 1)
			go func() {
				rResp, rErr := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{
					ResetEpoch: epoch1,
				})
				require.NoError(t, rErr)
				resetDone <- rResp.GetResetEpoch()
			}()

			// ResetLocalWorker must not overtake the in-flight epoch-1 frame on the wire.
			assertLocalWorkerPending(t, resetDone, "ResetLocalWorker emitted epoch-2 DISABLED ahead of in-flight epoch-1 OnConnectionState")

			release()
			<-reconnDone
			epoch2 := <-resetDone
			assert.Equal(t, epoch1+1, epoch2)

			eventsMu.Lock()
			defer eventsMu.Unlock()
			reconnIdx := -1
			disabledEpoch2Idx := -1
			for idx, ev := range recorded {
				if idx > 0 {
					assert.GreaterOrEqual(t, ev.GetResetEpoch(), recorded[idx-1].GetResetEpoch(),
						"emitted status reset_epoch must be monotonically non-decreasing")
				}
				if ev.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_RECONNECTING && ev.GetResetEpoch() == epoch1 {
					reconnIdx = idx
				}
				if ev.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED && ev.GetResetEpoch() == epoch2 {
					disabledEpoch2Idx = idx
				}
			}
			require.GreaterOrEqual(t, reconnIdx, 0)
			require.Greater(t, disabledEpoch2Idx, reconnIdx, "epoch-2 DISABLED must arrive after epoch-1 RECONNECTING")
		})
	})
}

func TestConnectDistributed_RollbackDetachesDistributedProxy(t *testing.T) {
	makeConfigUnwritable(t)

	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == leapmuxv1connect.SystemServiceGetSystemInfoProcedure {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{}"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(probeSrv.Close)

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	err := app.ConnectDistributed(context.Background(), probeSrv.URL)
	require.ErrorContains(t, err, "save config")

	app.localWorker.stateMu.Lock()
	boundProxy := app.localWorker.distributedProxy
	app.localWorker.stateMu.Unlock()
	assert.Nil(t, boundProxy, "uncommitted ConnectDistributed must detach distributedProxy")
}

func TestDesktopLocalWorker_DeregisteredExitWithErrorSettlesDisabled(t *testing.T) {
	workersDir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

		const hubURL = "http://hub.example.test"
		_, _ = newInMemoryDistributedProxy(t, app, hubURL, "usr-1", "tok-1")

		var deregCB func() error
		var dataDir string
		w := newFakeManagedWorker("wrk-dereg-err", busywork.Snapshot{})
		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			dataDir = cfg.DataDir
			deregCB = cfg.OnDeregister
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return w, nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     stResp.GetStatus().GetResetEpoch(),
			Enabled:        true,
		})
		require.NoError(t, err)

		require.NoError(t, deregCB())
		w.exitWith(errors.New("worker deregistered by hub"))
		synctest.Wait()

		stAfter, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, stAfter.GetStatus().GetState())
		assert.False(t, stAfter.GetStatus().GetEnabled())
		assert.Empty(t, stAfter.GetStatus().GetErrorMessage())

		u, _ := url.Parse(hubURL)
		origin, _ := huburl.Origin(u)
		pref, ok, readErr := readLocalWorkerPreference(dataDir, origin, "usr-1")
		require.NoError(t, readErr)
		require.True(t, ok)
		assert.False(t, pref.Enabled)
	})
}

func TestDesktopLocalWorker_DisableOtherAccountDoesNotDeadlockOrClobberActiveWorker(t *testing.T) {
	workersDir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
		app.localWorker.workersDir = func() (string, error) { return workersDir, nil }

		const hubURL = "http://hub.example.test"
		_, _ = newInMemoryDistributedProxy(t, app, hubURL, "usr-alice", "tok-alice")

		aliceWorker := newFakeManagedWorker("wrk-alice-active", busywork.Snapshot{})
		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			cfg.OnConnectionState(worker.ConnectionState{Connected: true, HubURL: cfg.HubEndpoint.URL()})
			return aliceWorker, nil
		}

		stResp, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-alice"})
		require.NoError(t, err)
		epoch := stResp.GetStatus().GetResetEpoch()

		_, err = app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-alice",
			ResetEpoch:     epoch,
			Enabled:        true,
		})
		require.NoError(t, err)

		// Disabling usr-bob must not deadlock on usr-alice's active watcher or
		// clobber usr-alice's active CONNECTED status.
		disResp, err := app.SetLocalWorkerEnabled(context.Background(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-bob",
			ResetEpoch:     epoch,
			Enabled:        false,
		})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, disResp.GetStatus().GetState())
		assert.Equal(t, int32(0), aliceWorker.stopCalled.Load())

		aliceAfter, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-alice"})
		require.NoError(t, err)
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, aliceAfter.GetStatus().GetState())
		assert.Equal(t, "wrk-alice-active", aliceAfter.GetStatus().GetWorkerId())

		u, _ := url.Parse(hubURL)
		origin, _ := huburl.Origin(u)
		bobDir, err := app.localWorker.dataDirFor(origin, "usr-bob")
		require.NoError(t, err)
		pref, ok, readErr := readLocalWorkerPreference(bobDir, origin, "usr-bob")
		require.NoError(t, readErr)
		require.True(t, ok)
		assert.False(t, pref.Enabled)
	})
}

func TestDesktopLocalWorker_ResetEpochProxyActionsAndValidation(t *testing.T) {
	mgr := NewDesktopLocalWorkerManager("", nil, nil)
	proxyA := &HubProxy{baseURL: "https://hub-a.example.test"}
	proxyB := &HubProxy{baseURL: "https://hub-b.example.test"}

	snapshot := func() (uint64, *HubProxy) {
		mgr.stateMu.Lock()
		defer mgr.stateMu.Unlock()
		return mgr.currentEpoch.id, mgr.distributedProxy
	}

	// Initial state: epoch 1, no proxy.
	epoch, proxy := snapshot()
	assert.Equal(t, uint64(1), epoch)
	assert.Nil(t, proxy)

	// ResetLocalWorker rejects 0 and future epochs without rotating.
	_, err := mgr.ResetLocalWorker(0)
	require.ErrorContains(t, err, "reset_epoch must be non-zero")
	_, err = mgr.ResetLocalWorker(epoch + 1)
	require.ErrorContains(t, err, "ahead of current epoch")
	curEpoch, curProxy := snapshot()
	assert.Equal(t, epoch, curEpoch)
	assert.Nil(t, curProxy)

	// SetDistributedProxy installs proxyA and advances the epoch.
	mgr.SetDistributedProxy(proxyA)
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(2), epoch)
	assert.Same(t, proxyA, proxy)

	// ResetLocalWorker advances the epoch and keeps proxyA.
	nextEpoch, err := mgr.ResetLocalWorker(epoch)
	require.NoError(t, err)
	assert.Equal(t, uint64(3), nextEpoch)
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(3), epoch)
	assert.Same(t, proxyA, proxy)

	// Stale ResetLocalWorker replay returns the latest epoch without advancing.
	replayEpoch, err := mgr.ResetLocalWorker(2)
	require.NoError(t, err)
	assert.Equal(t, uint64(3), replayEpoch)
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(3), epoch)
	assert.Same(t, proxyA, proxy)

	// ResetConnectionSession ignores nil and mismatched proxies; matching proxy advances while keeping proxyA.
	mgr.ResetConnectionSession(nil)
	mgr.ResetConnectionSession(proxyB)
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(3), epoch)
	assert.Same(t, proxyA, proxy)

	mgr.ResetConnectionSession(proxyA)
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(4), epoch)
	assert.Same(t, proxyA, proxy)

	// DetachDistributedProxy ignores nil and mismatched proxies; matching proxy clears distributedProxy.
	mgr.DetachDistributedProxy(nil)
	mgr.DetachDistributedProxy(proxyB)
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(4), epoch)
	assert.Same(t, proxyA, proxy)

	mgr.DetachDistributedProxy(proxyA)
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(5), epoch)
	assert.Nil(t, proxy)

	// SetDistributedProxy followed by CloseAll clears distributedProxy and advances the epoch.
	mgr.SetDistributedProxy(proxyB)
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(6), epoch)
	assert.Same(t, proxyB, proxy)

	mgr.CloseAll()
	epoch, proxy = snapshot()
	assert.Equal(t, uint64(7), epoch)
	assert.Nil(t, proxy)
}

// The data directories of the local Workers hold databases, keys, and state, so
// they sit in the LeapMux data root of the account, not beside desktop.json.
func TestDefaultDesktopWorkersDirIsInTheDataRoot(t *testing.T) {
	home := setTestHome(t)
	dir, err := defaultDesktopWorkersDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(accountpaths.DataRootIn(os.Getenv, home), "desktop", "workers"), dir)
}

func runningDesktopFixture(t *testing.T) (*App, *HubProxy, *fakeManagedWorker, *desktoppb.SetLocalWorkerEnabledRequest) {
	t.Helper()
	dir := t.TempDir()
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	m := app.localWorker
	m.workersDir = func() (string, error) { return dir, nil }
	proxy, _ := newInMemoryDistributedProxy(t, app, "http://hub.example.test", "usr", "cookie")
	handle := newFakeManagedWorker("worker", busywork.Snapshot{})
	m.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		cfg.OnConnectionState(worker.ConnectionState{Connected: true})
		return handle, nil
	}
	status, err := m.GetStatus(proxy, "usr")
	require.NoError(t, err)
	ctx := t.Context()
	running, err := m.SetLocalWorkerEnabled(ctx, ctx, ctx, proxy, "usr", status.ResetEpoch, true)
	require.NoError(t, err)
	require.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, running.State)
	return app, proxy, handle, &desktoppb.SetLocalWorkerEnabledRequest{ExpectedUserId: "usr", ResetEpoch: running.ResetEpoch, StopReview: &desktoppb.LocalWorkerStopReview{WorkerId: running.WorkerId, InstanceId: running.InstanceId, ReviewId: "review"}}
}

func TestReviewedDisableRejectsReplacement(t *testing.T) {
	t.Parallel()
	app, proxy, handle, req := runningDesktopFixture(t)
	req.StopReview.InstanceId = uuid.NewString()
	_, err := app.SetLocalWorkerEnabled(t.Context(), req)
	assert.Error(t, err)
	assert.Zero(t, handle.stopCalled.Load())
	status, err := app.localWorker.GetStatus(proxy, "usr")
	require.NoError(t, err)
	assert.True(t, status.Enabled)
}

func TestDisableReportsStopFailure(t *testing.T) {
	t.Parallel()
	app, proxy, handle, req := runningDesktopFixture(t)
	handle.waitErrMu.Lock()
	handle.waitErr = assert.AnError
	handle.waitErrMu.Unlock()
	req.StopReview = nil
	_, err := app.SetLocalWorkerEnabled(t.Context(), req)
	assert.ErrorIs(t, err, assert.AnError)
	assert.EqualValues(t, 1, handle.stopCalled.Load())
	status, err := app.localWorker.GetStatus(proxy, "usr")
	require.NoError(t, err)
	assert.False(t, status.Enabled)
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR, status.State)
	assert.Empty(t, status.InstanceId)
}

func TestDisableWaitsForPreference(t *testing.T) {
	t.Parallel()
	app, _, handle, req := runningDesktopFixture(t)
	m := app.localWorker
	m.stateMu.Lock()
	path := filepath.Join(m.activeInstance.dataDir, localWorkerPrefFileName)
	m.stateMu.Unlock()
	handle.onStop = func() {
		require.NoError(t, os.Remove(path))
		require.NoError(t, os.Mkdir(path, 0o700))
	}
	var disabled atomic.Bool
	m.onStatus = func(s *desktoppb.LocalWorkerStatus) {
		if s.State == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED {
			disabled.Store(true)
		}
	}
	req.StopReview = nil
	_, err := app.SetLocalWorkerEnabled(t.Context(), req)
	require.Error(t, err)
	assert.False(t, disabled.Load(), "the watcher announced disabled before the preference write failed")
}

func TestReviewedDisableGuards(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"worker", "instance", "epoch", "user", "invalid review", "empty review", "enable", "canceled", "failure", "success"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			app, proxy, handle, req := runningDesktopFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var writes, locks atomic.Int32
			m := app.localWorker
			m.lockSshCredentials = func() { locks.Add(1) }
			m.savePreference = func(dir string, pref localWorkerPreference) error {
				writes.Add(1)
				current, err := m.GetStatus(proxy, "usr")
				assert.NoError(t, err)
				assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STOPPING, current.State)
				if scenario == "failure" {
					return assert.AnError
				}
				return writeLocalWorkerPreference(dir, pref)
			}
			switch scenario {
			case "worker":
				req.StopReview.WorkerId = "other"
			case "instance":
				req.StopReview.InstanceId = ""
			case "epoch":
				req.ResetEpoch = 0
			case "user":
				req.ExpectedUserId = "other"
			case "invalid review":
				req.StopReview.ReviewId = "invalid"
			case "empty review":
				req.StopReview.ReviewId = ""
			case "enable":
				req.Enabled = true
			case "canceled":
				cancel()
			}
			resp, err := app.SetLocalWorkerEnabled(ctx, req)
			if scenario == "success" {
				require.NoError(t, err)
				require.False(t, resp.Status.Enabled)
				require.Empty(t, resp.Status.WorkerId)
				require.Empty(t, resp.Status.InstanceId)
			} else {
				require.Error(t, err)
			}
			status, err := m.GetStatus(proxy, "usr")
			require.NoError(t, err)
			assert.Equal(t, scenario != "success", status.Enabled)
			if scenario == "failure" {
				assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR, status.State)
				assert.Contains(t, status.ErrorMessage, "may start again")
			}
			if scenario == "failure" || scenario == "success" {
				assert.EqualValues(t, 1, handle.stopCalled.Load())
				assert.EqualValues(t, 1, handle.validated.Load())
				assert.EqualValues(t, 1, writes.Load())
				assert.EqualValues(t, 1, locks.Load())
			} else {
				assert.Zero(t, handle.stopCalled.Load())
				assert.Zero(t, writes.Load())
			}
		})
	}
}

func TestReviewedDisableResetOrdering(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"during review validation", "before watcher completion", "after preference commit decision"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				app, proxy, handle, req := runningDesktopFixture(t)
				manager := app.localWorker
				hubOrigin, err := huburl.Origin(proxy.base)
				require.NoError(t, err)
				dataDir, err := manager.dataDirFor(hubOrigin, req.ExpectedUserId)
				require.NoError(t, err)
				paused, release := make(chan struct{}), make(chan struct{})
				var writes, staleDisabledEvents atomic.Int32
				manager.onStatus = func(status *desktoppb.LocalWorkerStatus) {
					if status.ResetEpoch == req.ResetEpoch && status.State == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED {
						staleDisabledEvents.Add(1)
					}
				}
				releasePause := sync.OnceFunc(func() { close(release) })
				defer releasePause()
				pause := func() { close(paused); <-release }
				switch phase {
				case "during review validation":
					handle.beforeAdmit = pause
				case "before watcher completion":
					handle.beforeWaitReturns = pause
				}
				commitWon := phase == "after preference commit decision"
				manager.savePreference = func(dir string, pref localWorkerPreference) error {
					if commitWon {
						pause()
					}
					assert.Equal(t, dataDir, dir)
					assert.Equal(t, localWorkerPreference{HubURL: hubOrigin, UserID: req.ExpectedUserId}, pref)
					writes.Add(1)
					return writeLocalWorkerPreference(dir, pref)
				}
				result := make(chan error, 1)
				go func() {
					response, err := app.SetLocalWorkerEnabled(t.Context(), req)
					assert.Nil(t, response, "a superseded request must not return a status")
					result <- err
				}()
				<-paused
				if phase == "before watcher completion" {
					assert.EqualValues(t, 1, handle.validated.Load())
					assert.EqualValues(t, 1, handle.stopCalled.Load(), "review admission must precede reset")
				}
				reset := make(chan error, 1)
				go func() { _, err := manager.ResetLocalWorker(req.ResetEpoch); reset <- err }()
				assertLocalWorkerPending(t, reset, "reset must join the old operation")
				releasePause()
				resultErr := <-result
				switch phase {
				case "during review validation":
					require.ErrorIs(t, resultErr, context.Canceled)
				case "before watcher completion":
					require.EqualError(t, resultErr, "local worker session was reset")
				case "after preference commit decision":
					require.EqualError(t, resultErr, "local worker session was reset during the preference write")
				}
				require.NoError(t, <-reset)
				assert.Zero(t, staleDisabledEvents.Load())
				current, err := manager.GetStatus(proxy, req.ExpectedUserId)
				require.NoError(t, err)
				assert.Equal(t, req.ResetEpoch+1, current.ResetEpoch)
				assert.Equal(t, !commitWon, current.Enabled)
				pref, found, err := readLocalWorkerPreference(dataDir, hubOrigin, req.ExpectedUserId)
				require.NoError(t, err)
				require.True(t, found)
				assert.Equal(t, !commitWon, pref.Enabled)
				if commitWon {
					assert.EqualValues(t, 1, writes.Load())
				} else {
					assert.Zero(t, writes.Load())
				}
			})
		})
	}
}

// refusedDesktopFixture is a Distributed app whose Hub refuses to create a registration
// key, and whose local Worker needs one to start.
func refusedDesktopFixture(t *testing.T) (*App, *fakeLocalWorkerHubHandler, *desktoppb.SetLocalWorkerEnabledRequest) {
	t.Helper()
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	m := app.localWorker
	dir := t.TempDir()
	m.workersDir = func() (string, error) { return dir, nil }
	proxy, fakeHub := newInMemoryDistributedProxy(t, app, "http://hub.example.test", "usr", "token")
	m.startManaged = func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		if _, err := cfg.MintRegistrationKey(ctx); err != nil {
			return nil, fmt.Errorf("mint registration key: %w", err)
		}
		return newFakeManagedWorker("wrk", busywork.Snapshot{}), nil
	}
	fakeHub.onCreateKey = func(ctx context.Context, _ string) error {
		info, ok := connect.CallInfoForServerContext(ctx)
		require.True(t, ok)
		info.ResponseHeader().Set(contracts.ElevationRequiredHeader, "1")
		return connect.NewError(connect.CodeFailedPrecondition, "this action needs a recent sign-in")
	}
	listed, err := m.GetStatus(proxy, "usr")
	require.NoError(t, err)
	return app, fakeHub, &desktoppb.SetLocalWorkerEnabledRequest{ExpectedUserId: "usr", ResetEpoch: listed.GetResetEpoch(), Enabled: true}
}

// The webview opens the step-up prompt only for its own requests. So a refusal of the
// request that this app sends must reach it as data, and the second request must work.
func TestDesktopLocalWorker_ReportsThatTheHubNeedsAProvenFactor(t *testing.T) {
	t.Parallel()
	app, fakeHub, req := refusedDesktopFixture(t)
	var statuses []*desktoppb.LocalWorkerStatus
	app.localWorker.onStatus = func(status *desktoppb.LocalWorkerStatus) { statuses = append(statuses, status) }

	resp, err := app.SetLocalWorkerEnabled(t.Context(), req)
	require.NoError(t, err)
	assert.True(t, resp.GetElevationRequired())
	assert.Nil(t, resp.GetStatus())
	// Preferences shows this text while the prompt is open.
	require.NotEmpty(t, statuses)
	last := statuses[len(statuses)-1]
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR, last.GetState())
	assert.Equal(t, elevationRequiredText, last.GetErrorMessage())

	// The start of the app opens no prompt, so its request fails like for any other reason.
	_, err = app.ReconcileLocalWorker(t.Context(), &desktoppb.ReconcileLocalWorkerRequest{ExpectedUserId: req.ExpectedUserId, ResetEpoch: req.ResetEpoch})
	require.ErrorIs(t, err, errElevationRequired)

	// Another refusal stays an error: a prompt cannot help.
	fakeHub.onCreateKey = func(context.Context, string) error {
		return connect.NewError(connect.CodeFailedPrecondition, "this action needs a recent sign-in")
	}
	_, err = app.SetLocalWorkerEnabled(t.Context(), req)
	require.ErrorContains(t, err, "needs a recent sign-in")
	require.NotErrorIs(t, err, errElevationRequired)

	fakeHub.onCreateKey = nil
	resp, err = app.SetLocalWorkerEnabled(t.Context(), req)
	require.NoError(t, err)
	assert.False(t, resp.GetElevationRequired())
	assert.NotEmpty(t, resp.GetStatus().GetInstanceId())
}

// A refusal that arrives after a reset belongs to the session that ended. The webview must
// not open the step-up prompt of the next session for it.
func TestDesktopLocalWorker_ARefusalAfterAResetAsksForNoFactor(t *testing.T) {
	t.Parallel()
	app, _, req := refusedDesktopFixture(t)
	m := app.localWorker
	reset := make(chan error, 1)
	m.startManaged = func(ctx context.Context, _ worker.ManagedConfig) (managedWorkerHandle, error) {
		go func() {
			_, err := m.ResetLocalWorker(req.ResetEpoch)
			reset <- err
		}()
		<-ctx.Done() // The reset retires the session of this start.
		return nil, fmt.Errorf("mint registration key: %w", errElevationRequired)
	}
	resp, err := app.SetLocalWorkerEnabled(t.Context(), req)
	require.ErrorContains(t, err, "local worker session was reset")
	assert.Nil(t, resp)
	require.NoError(t, <-reset)
}
