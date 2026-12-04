package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/sessioncookie"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func nativeBinding(j *connectionJar) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.bindingLocked()
}

func TestEndDesktopSessionRevokesOnlyTheCapturedHubSession(t *testing.T) {
	hub := solotest.Start(t)
	p := mustNewProxy(t, hub.HubURL)
	p.jar.SetCookies(p.base, hub.HTTPClient.Jar.Cookies(p.base))
	a := &App{connection: &desktopConnection{ctx: t.Context(), proxy: p}}
	outgoing := nativeBinding(p.jar)
	old := p.authClient(p.jar.snapshot(p.base))
	first, err := old.GetCurrentUser(t.Context(), &pb.GetCurrentUserRequest{})
	require.NoError(t, err)

	started := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	var logouts atomic.Int32
	base := p.client.Transport
	p.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if isHubLogout(req.URL) {
			if logouts.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return base.RoundTrip(req)
	})
	_, _, err = a.ProxyHTTP(t.Context(), http.MethodPost, leapmuxv1connect.AuthServiceLogoutProcedure, nil, nil)
	require.ErrorContains(t, err, "native Desktop logout")
	_, err = a.EndDesktopSession(t.Context(), "unknown")
	require.ErrorIs(t, err, errDesktopSessionChanged)
	require.Zero(t, logouts.Load())
	delayedRenewal := p.jar.requestJar(p.base)
	expiry := delayedRenewal.Cookies(p.base)
	type result struct {
		response *desktoppb.EndDesktopSessionResponse
		err      error
	}
	finished := make(chan result, 1)
	go func() {
		response, err := a.EndDesktopSession(t.Context(), outgoing)
		finished <- result{response, err}
	}()
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("the native logout never reached the Hub")
	}
	delayedRenewal.SetCookies(p.base, expiry)
	require.Empty(t, p.jar.Cookies(p.base))
	client := p.authClient(p.jar)
	_, err = client.Login(t.Context(), &pb.LoginRequest{Username: first.SessionReport.User.Username, Password: solotest.LoginPassword})
	require.NoError(t, err)
	successor := nativeBinding(p.jar)
	require.NotEqual(t, outgoing, successor)
	unblock()
	end := <-finished
	require.NoError(t, end.err)
	require.True(t, end.response.HubLogoutConfirmed)
	ack, err := a.EndDesktopSession(t.Context(), outgoing)
	require.NoError(t, err)
	require.True(t, ack.HubLogoutConfirmed)
	require.EqualValues(t, 1, logouts.Load())
	_, err = old.GetCurrentUser(t.Context(), &pb.GetCurrentUserRequest{})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	current, err := client.GetCurrentUser(t.Context(), &pb.GetCurrentUserRequest{})
	require.NoError(t, err)
	assert.Equal(t, hub.UserID, current.SessionReport.User.Id)
	assert.Equal(t, successor, nativeBinding(p.jar))
}

func TestEndDesktopSessionKeepsItsOutcomeWhenTheHubIsOffline(t *testing.T) {
	p := mustNewProxy(t, "https://hub.example.test")
	var calls atomic.Int32
	p.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { calls.Add(1); return nil, errors.New("offline") })
	p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "one", Path: "/"}})
	a := &App{connection: &desktopConnection{ctx: t.Context(), proxy: p}}
	binding := nativeBinding(p.jar)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := a.EndDesktopSession(cancelled, binding)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, binding, nativeBinding(p.jar))
	for range 2 {
		result, err := a.EndDesktopSession(t.Context(), binding)
		require.NoError(t, err)
		assert.False(t, result.HubLogoutConfirmed)
	}
	assert.Empty(t, p.jar.Cookies(p.base))
	assert.EqualValues(t, 1, calls.Load())
}

func TestSoloPublishesVerifiedLocalSetupIdentity(t *testing.T) {
	setUniqueSoloLocalListen(t)
	locallistentest.SandboxHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	require.NoError(t, app.ConnectSolo(t.Context()))
	c := app.connection
	a := c.solo.instance.SetupAssociation()
	var d developertools.SetupDescriptor
	require.Eventually(t, func() bool { var ok bool; d, ok = a.Current(); return ok }, 30*time.Second, 10*time.Millisecond)
	user, err := c.proxy.authClient(c.proxy.jar.snapshot(c.proxy.base)).GetCurrentUser(t.Context(), &pb.GetCurrentUserRequest{})
	require.NoError(t, err)
	assert.Equal(t, user.SessionReport.User.Id, d.OwnerID)
	assert.Equal(t, d.AuthorityID, user.GetHubAuthorityId())
	assert.Equal(t, c.solo.instance.LocalListenURL(), d.HubURL)
	authorityID, err := uuid.Parse(d.AuthorityID)
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, authorityID)
	assert.NotEmpty(t, d.WorkerID)
	assert.DirExists(t, d.PolicyDirectory)
	_, err = app.setupHost(t.Context(), c, nativeBinding(c.proxy.jar))
	require.NoError(t, err)
	require.NoError(t, app.Shutdown())
	_, online := a.Current()
	assert.False(t, online)
}

func TestNativeSetupChecksEachWorkerAndSessionBeforeTheNextFile(t *testing.T) {
	for _, mode := range []string{"solo", "distributed"} {
		for _, change := range []string{"renew", "logout", "reauthenticate", "disable", "deregister", "owner", "mode-switch", "shutdown"} {
			t.Run(mode+"/"+change, func(t *testing.T) {
				if runtime.GOOS == "windows" {
					t.Skip("the fixture exercises user command links on Unix")
				}
				hub := newFakeLocalWorkerHub(t, "owner", "one")
				hub.handler.cookieToUser["two"] = "owner"
				p := mustNewProxy(t, hub.URL)
				setCookie := func(value string, maxAge int) {
					p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: value, Path: "/", MaxAge: maxAge}})
				}
				setCookie("one", 60)
				home, err := filepath.EvalSymlinks(t.TempDir())
				require.NoError(t, err)
				account := developertools.Account{Home: home, Name: "fixture", ID: "fixture", InstallationID: "test-installation", LocalData: home, RoamingData: home, Documents: home}
				source := filepath.Join(home, "packaged-cli")
				require.NoError(t, os.WriteFile(source, []byte("packaged CLI bytes"), 0o600))
				cfg := developertools.Config{CommandSource: source, Account: func(context.Context) (developertools.Account, error) { return account, nil }, Getenv: func(string) string { return "" }}
				c := &desktopConnection{ctx: t.Context(), proxy: p}
				app := &App{setup: developertools.New(cfg), connection: c}
				cfg.WorkerID = "registered"
				cfg.PolicyDirectory = t.TempDir()
				cfg.HubURL = p.endpoint.URL()
				host := developertools.New(cfg)
				assoc := new(developertools.SetupAssociation)
				d, _, err := assoc.Publish(t.Context(), host, hub.handler.hubAuthorityID, "owner")
				require.NoError(t, err)
				entry := &managedEntry{proxy: p, inst: &fakeManagedWorker{association: assoc}}
				if mode == "solo" {
					c.solo = &soloRuntime{instance: &recordingSoloInstance{association: assoc}}
				} else {
					app.localWorker = &DesktopLocalWorkerManager{activeInstance: entry, distributedProxy: p}
				}
				bound, err := app.setupHost(t.Context(), c, nativeBinding(c.proxy.jar))
				require.NoError(t, err)
				inv, err := bound.Inspect(t.Context(), &pb.InspectSetupRequest{})
				require.NoError(t, err)
				require.Equal(t, d.WorkerID, inv.WorkerId)
				intent := &pb.SetupIntent{DestinationId: inv.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}
				preview, err := bound.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
				require.NoError(t, err)
				request := &pb.ApplySetupRequest{OperationId: uuid.NewString(), Intent: intent, ReviewDigest: preview.ReviewDigest, RecoveryScopeId: preview.RecoveryScopeId}
				var paths []string
				for _, item := range preview.Changes {
					if item.Actionable {
						request.Approved = append(request.Approved, &pb.SetupApproval{ChangeId: item.Id, Precondition: item.Precondition, UnitId: item.UnitId})
						if item.Action == pb.SetupAction_SETUP_ACTION_INSTALL_COMMAND {
							paths = append(paths, item.Paths[0])
						}
					}
				}
				require.Len(t, paths, 2)
				var invalidated bool
				bound = bound.WithAdmission(func(context.Context) (func(), error) {
					if invalidated {
						return func() {}, nil
					}
					for _, path := range paths {
						if _, err := os.Lstat(path); err != nil {
							continue
						}
						invalidated = true
						switch change {
						case "renew":
							setCookie("one", 3600)
						case "reauthenticate":
							setCookie("two", 3600)
						case "logout":
							_, err := app.EndDesktopSession(t.Context(), nativeBinding(p.jar))
							require.NoError(t, err)
						case "disable":
							if mode == "distributed" {
								entry.stopRequested.Store(true)
							} else {
								assoc.Close()
							}
						case "mode-switch":
							app.beginDisconnect()
						case "shutdown":
							app.ops.Close(nil)
						case "deregister":
							assoc.Disconnect()
						case "owner":
							_, _, err := assoc.Publish(t.Context(), host, hub.handler.hubAuthorityID, "new-owner")
							require.NoError(t, err)
						}
						break
					}
					return func() {}, nil
				})
				out, err := bound.Apply(t.Context(), request)
				require.NoError(t, err)
				require.True(t, invalidated)
				count := 0
				for _, path := range paths {
					if _, err := os.Lstat(path); err == nil {
						count++
					}
				}
				if change == "renew" {
					assert.Equal(t, 2, count)
					assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, out.Receipt.State)
				} else {
					assert.Equal(t, 1, count)
					assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, out.Receipt.State)
				}
			})
		}
	}
}

func TestManagedWorkerUsesItsOwnVerifiedPolicyDirectory(t *testing.T) {
	hub := solotest.Start(t)
	p := mustNewProxy(t, hub.HubURL)
	p.jar.SetCookies(p.base, hub.HTTPClient.Jar.Cookies(p.base))
	manager := NewDesktopLocalWorkerManager("", nil, nil)
	dir := t.TempDir()
	manager.workersDir = func() (string, error) { return dir, nil }
	manager.SetDistributedProxy(p)
	t.Cleanup(manager.CloseAll)
	app := &App{ctx: t.Context(), connection: &desktopConnection{proxy: p, ctx: t.Context()}, localWorker: manager, setup: developertools.New(developertools.Config{})}
	status, err := app.SetLocalWorkerEnabled(t.Context(), &desktoppb.SetLocalWorkerEnabledRequest{ExpectedUserId: hub.UserID, ResetEpoch: manager.currentEpoch.id, Enabled: true})
	require.NoError(t, err)
	require.NotEqual(t, hub.WorkerID, status.Status.WorkerId)
	assoc, running, _ := manager.setupAssociation(p)
	require.True(t, running)
	var descriptor developertools.SetupDescriptor
	require.Eventually(t, func() bool { var ok bool; descriptor, ok = assoc.Current(); return ok }, 30*time.Second, 10*time.Millisecond)
	assert.Equal(t, status.Status.WorkerId, descriptor.WorkerID)
	assert.Equal(t, hub.UserID, descriptor.OwnerID)
	expected, err := manager.dataDirFor(hub.HubURL, hub.UserID)
	require.NoError(t, err)
	expected, err = filepath.EvalSymlinks(expected)
	require.NoError(t, err)
	assert.Equal(t, expected, descriptor.PolicyDirectory)
	_, err = app.setupHost(t.Context(), app.connection, nativeBinding(p.jar))
	require.NoError(t, err)
	_, err = app.SetLocalWorkerEnabled(t.Context(), &desktoppb.SetLocalWorkerEnabledRequest{ExpectedUserId: hub.UserID, ResetEpoch: manager.currentEpoch.id, Enabled: false})
	require.NoError(t, err)
	_, online := assoc.Current()
	assert.False(t, online)
}

func TestDesktopClaimWaitsForAuthenticatedWorkerStartup(t *testing.T) {
	hub := newFakeLocalWorkerHub(t, "owner", "secret")
	proxy := mustNewProxy(t, hub.URL)
	proxy.jar.SetCookies(proxy.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "secret", Path: "/"}})
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	binary, err := os.Executable()
	require.NoError(t, err)
	account := developertools.Account{
		Home: home, ID: "fixture", Name: "owner", InstallationID: "local",
		LocalData: home, RoamingData: home, Documents: home,
	}
	host := developertools.New(developertools.Config{
		CommandSource: binary,
		Account: func(context.Context) (developertools.Account, error) {
			return account, nil
		},
		Getenv: func(string) string { return "" },
	})
	manager := &DesktopLocalWorkerManager{state: desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING, distributedProxy: proxy}
	app := &App{ctx: t.Context(), connection: &desktopConnection{proxy: proxy, ctx: t.Context()}, localWorker: manager, setup: host}
	binding := nativeBinding(proxy.jar)
	requestID := uuid.NewString()
	request := &desktoppb.ClaimSetupSuggestionRequest{}

	reply, err := app.claimSetupSuggestion(t.Context(), "stale", requestID, request)
	require.ErrorIs(t, err, errDesktopSessionChanged)
	require.Nil(t, reply)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	reply, err = app.claimSetupSuggestion(cancelled, binding, requestID, request)
	require.Error(t, err)
	require.Nil(t, reply)

	reply, err = app.claimSetupSuggestion(t.Context(), binding, requestID, request)
	require.NoError(t, err)
	require.True(t, reply.GetTemporarilyUnavailable())
	assert.False(t, reply.GetClaimed())

	manager.state = desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED
	reply, err = app.claimSetupSuggestion(t.Context(), binding, requestID, request)
	require.NoError(t, err)
	require.True(t, reply.GetClaimed())
	assert.False(t, reply.GetTemporarilyUnavailable())
	reply, err = app.claimSetupSuggestion(t.Context(), binding, uuid.NewString(), request)
	require.NoError(t, err)
	assert.False(t, reply.GetClaimed())
	assert.False(t, reply.GetTemporarilyUnavailable())
}

func TestDesktopRefusesSetupFromAnUnadoptedSession(t *testing.T) {
	p := mustNewProxy(t, "https://hub.example.test")
	var calls atomic.Int32
	p.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("unexpected request")
	})
	c := &desktopConnection{ctx: t.Context(), proxy: p}
	a := &App{connection: c, setup: developertools.New(developertools.Config{})}
	for _, binding := range []string{"", "unknown"} {
		_, err := a.setupHost(t.Context(), c, binding)
		assert.ErrorIs(t, err, errDesktopSessionChanged)
	}
	assert.Zero(t, calls.Load())
}

func TestHistoricalDesktopSetupRequiresTheAuthenticatedHubAndOwner(t *testing.T) {
	const owner = "fixture-owner"
	hub := newFakeLocalWorkerHub(t, owner, "owner-session")
	hub.handler.cookieToUser["other-session"] = "other-user"
	p := mustNewProxy(t, hub.URL)
	login := func(token string) string {
		p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: token, Path: "/"}})
		return nativeBinding(p.jar)
	}
	binding := login("owner-session")
	authority := hub.handler.hubAuthorityID
	setAuthority := func(id string) {
		hub.handler.mu.Lock()
		defer hub.handler.mu.Unlock()
		hub.handler.hubAuthorityID = id
	}

	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	account := developertools.Account{
		Home: home, ID: "fixture-account", Name: owner, InstallationID: "fixture-installation",
		LocalData: home, RoamingData: home, Documents: home,
	}
	config := developertools.Config{
		Account: func(context.Context) (developertools.Account, error) { return account, nil },
		Getenv:  func(string) string { return "" },
	}
	setup := developertools.New(config)
	config.HubURL, config.WorkerID, config.PolicyDirectory = p.endpoint.URL(), "fixture-worker", t.TempDir()
	association := new(developertools.SetupAssociation)
	_, _, err = association.Publish(t.Context(), developertools.New(config), authority, owner)
	require.NoError(t, err)
	manager := &DesktopLocalWorkerManager{
		distributedProxy: p,
		activeInstance:   &managedEntry{proxy: p, inst: &fakeManagedWorker{association: association}},
	}
	app := &App{ctx: t.Context(), setup: setup, localWorker: manager, connection: &desktopConnection{ctx: t.Context(), proxy: p}}

	otherAuthority := uuid.NewString()
	setAuthority(otherAuthority)
	_, err = app.setupHost(t.Context(), app.connection, binding)
	require.ErrorContains(t, err, "no matching verified setup identity")
	setAuthority(authority)

	inventory, err := nativeSetup(t.Context(), app, binding, &pb.InspectSetupRequest{}, (*developertools.Host).Inspect)
	require.NoError(t, err)
	request := &pb.RetireSetupRequest{DestinationId: inventory.GetDestinationId(), RecoveryScopeId: inventory.GetRecoveryScopeId(), OperationId: uuid.NewString()}
	recorded, err := nativeSetup(t.Context(), app, binding, request, (*developertools.Host).Retire)
	require.NoError(t, err)
	require.NotNil(t, recorded.GetReceipt())
	association.Close()
	manager.activeInstance = nil

	lookup := &pb.GetSetupResultRequest{DestinationId: request.GetDestinationId(), RecoveryScopeId: request.GetRecoveryScopeId(), OperationId: request.GetOperationId()}
	for _, tc := range []struct {
		name, authority, session, failure string
	}{
		{name: "same Hub and owner", authority: authority, session: "owner-session"},
		{name: "different Hub at the same URL", authority: otherAuthority, session: "owner-session", failure: "original setup route"},
		{name: "different authenticated owner", authority: authority, session: "other-session", failure: "original setup route"},
		{name: "missing Hub identity", session: "owner-session", failure: "valid setup authority"},
		{name: "invalid Hub identity", authority: p.endpoint.URL(), session: "owner-session", failure: "valid setup authority"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setAuthority(tc.authority)
			result, err := nativeSetupRequest(t.Context(), app, login(tc.session), true, lookup, (*developertools.Host).Result)
			if tc.failure != "" {
				require.ErrorContains(t, err, tc.failure)
				require.Nil(t, result)
				return
			}
			require.NoError(t, err)
			assert.True(t, proto.Equal(recorded.GetReceipt(), result.GetReceipt()))
		})
	}
}

func TestNativeSetupReplacesOnlyTheReviewedFileAndReturnsItsBackup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture exercises a foreign Unix command symlink")
	}
	hub := newFakeLocalWorkerHub(t, "owner", "one")
	hub.handler.cookieToUser["two"] = "owner"
	p := mustNewProxy(t, hub.URL)
	login := func(token string) {
		p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: token, Path: "/"}})
	}
	login("one")
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dir := filepath.Join(home, ".local", "bin")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	original := filepath.Join(dir, "leapmux")
	foreign := filepath.Join(dir, "lmx")
	external := filepath.Join(home, "external")
	source := filepath.Join(home, "packaged")
	require.NoError(t, os.WriteFile(original, []byte("keep my bytes"), 0o600))
	require.NoError(t, os.WriteFile(external, []byte("external bytes"), 0o600))
	require.NoError(t, os.WriteFile(source, []byte("package bytes"), 0o600))
	require.NoError(t, os.Symlink(external, foreign))
	host := developertools.New(developertools.Config{CommandSource: source, Account: func(context.Context) (developertools.Account, error) {
		return developertools.Account{Home: home, ID: "id", Name: "owner", InstallationID: "machine"}, nil
	}, Getenv: func(string) string { return "" }})
	app := &App{connection: &desktopConnection{ctx: t.Context(), proxy: p}, setup: host}
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	call := func(req *desktoppb.Request) *desktoppb.Response {
		t.Helper()
		req.RequestId = uuid.NewString()
		session.handleRequest(t.Context(), req, nil)
		f, err := ReadFrame(&output)
		require.NoError(t, err)
		return f.GetResponse()
	}
	binding := nativeBinding(p.jar)
	r := call(&desktoppb.Request{Method: &desktoppb.Request_InspectSetup{InspectSetup: &pb.InspectSetupRequest{}}, ExpectedSessionBinding: binding})
	require.Empty(t, r.Error)
	inv := r.GetInspectSetup()
	require.NotNil(t, inv)
	require.Empty(t, inv.WorkerId)
	intent := &pb.SetupIntent{DestinationId: inv.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}
	for _, resource := range inv.Resources {
		if resource.Path == original {
			intent.Repairs = []*pb.SetupRepair{{ResourceId: resource.Id, Revision: resource.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE}}
		}
	}
	require.Len(t, intent.Repairs, 1)
	r = call(&desktoppb.Request{Method: &desktoppb.Request_PreviewSetup{PreviewSetup: &pb.PreviewSetupRequest{Intent: intent}}, ExpectedSessionBinding: binding})
	require.Empty(t, r.Error)
	preview := r.GetPreviewSetup()
	request := &pb.ApplySetupRequest{Intent: intent, OperationId: uuid.NewString(), ReviewDigest: preview.ReviewDigest, RecoveryScopeId: preview.RecoveryScopeId}
	for _, change := range preview.Changes {
		if change.Actionable {
			request.Approved = append(request.Approved, &pb.SetupApproval{ChangeId: change.Id, Precondition: change.Precondition, UnitId: change.UnitId})
		}
	}
	require.NotEmpty(t, request.Approved)
	apply := &desktoppb.Request{Method: &desktoppb.Request_ApplySetup{ApplySetup: request}, ExpectedSessionBinding: binding}
	r = call(apply)
	require.Empty(t, r.Error)
	receipt := r.GetApplySetup().GetReceipt()
	require.NotNil(t, receipt)
	var backup string
	for _, item := range receipt.Items {
		if item.BackupPath != "" {
			backup = item.BackupPath
		}
	}
	require.NotEmpty(t, backup)
	saved, err := os.ReadFile(backup)
	require.NoError(t, err)
	assert.Equal(t, "keep my bytes", string(saved))
	retained, err := os.Readlink(foreign)
	require.NoError(t, err)
	assert.Equal(t, external, retained)
	trace := &pb.GetSetupResultRequest{DestinationId: inv.DestinationId, OperationId: request.OperationId}
	lookup := &desktoppb.Request{Method: &desktoppb.Request_GetSetupResult{GetSetupResult: trace}, ExpectedSessionBinding: binding}
	login("two")
	require.NotEmpty(t, call(lookup).Error)
	lookup.ExpectedSessionBinding = nativeBinding(p.jar)
	r = call(lookup)
	require.Empty(t, r.Error)
	assert.Equal(t, receipt.JournalRevision, r.GetGetSetupResult().GetReceipt().GetJournalRevision())
	apply.ExpectedSessionBinding = nativeBinding(p.jar)
	request.OperationId = uuid.NewString()
	assert.NotEmpty(t, call(apply).Error)
}

func TestLocalWorkerResetBlocksStandaloneSetupUntilTeardownFinishes(t *testing.T) {
	hub := newFakeLocalWorkerHub(t, "owner", "session")
	p := mustNewProxy(t, hub.URL)
	p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "session", Path: "/"}})
	c := &desktopConnection{ctx: t.Context(), proxy: p}
	manager := &DesktopLocalWorkerManager{distributedProxy: p, latestReset: make(chan struct{}), state: desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED}
	app := &App{connection: c, localWorker: manager, setup: developertools.New(developertools.Config{})}
	_, err := app.setupHost(t.Context(), c, nativeBinding(p.jar))
	require.ErrorContains(t, err, "no matching verified setup identity")
}

func TestNativeReadCancellationReachesTheHubAndLeavesTheNextReadActive(t *testing.T) {
	hub := newFakeLocalWorkerHub(t, "owner", "session")
	p := mustNewProxy(t, hub.URL)
	p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "session", Path: "/"}})
	entered := make(chan context.Context, 2)
	release := make(chan struct{})
	defer close(release)
	hub.handler.onGetCurrentUser = func(ctx context.Context, _ string) error {
		entered <- ctx
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}
	app := &App{connection: &desktopConnection{ctx: t.Context(), proxy: p}, setup: developertools.New(developertools.Config{})}
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	start := func(id string) (context.Context, <-chan struct{}) {
		t.Helper()
		done := make(chan struct{})
		req := &desktoppb.Request{RequestId: id, ExpectedSessionBinding: nativeBinding(p.jar), Method: &desktoppb.Request_InspectSetup{InspectSetup: &pb.InspectSetupRequest{}}}
		go func() { defer close(done); session.handleRequest(t.Context(), req, nil) }()
		select {
		case ctx := <-entered:
			return ctx, done
		case <-time.After(30 * time.Second):
			t.Fatal("native read did not reach the Hub")
			return nil, nil
		}
	}
	cancel := func(id string) {
		session.handleRequest(t.Context(), &desktoppb.Request{Method: &desktoppb.Request_CancelRequest{CancelRequest: &desktoppb.CancelRequest{RequestId: id}}}, nil)
	}
	old, oldDone := start("old")
	cancel("old")
	select {
	case <-old.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("native cancellation did not reach the Hub")
	}
	<-oldDone
	next, nextDone := start("new")
	cancel("old")
	assert.NoError(t, next.Err())
	cancel("new")
	<-nextDone
}

func TestEndDesktopSessionRetriesOnlyTheOutgoingSavedCredential(t *testing.T) {
	for _, successor := range []bool{false, true} {
		t.Run(fmt.Sprintf("successor=%t", successor), func(t *testing.T) {
			p := mustNewProxy(t, "https://hub.example.test")
			dir := filepath.Join(t.TempDir(), "sessions")
			require.NoError(t, useronly.Mkdir(dir))
			saved := openPersistentJar(p.base, dir)
			p.jar.owner = saved
			p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "outgoing", Path: "/"}})
			binding := nativeBinding(p.jar)
			var calls atomic.Int32
			p.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				return nil, errors.New("offline")
			})
			a := &App{connection: &desktopConnection{ctx: t.Context(), proxy: p}}
			held := saved.path + ".held"
			require.NoError(t, os.Rename(saved.path, held))
			require.NoError(t, os.Mkdir(saved.path, 0o700))
			blocker := filepath.Join(saved.path, "blocker")
			require.NoError(t, os.WriteFile(blocker, []byte("fixture"), 0o600))
			_, err := a.EndDesktopSession(t.Context(), binding)
			require.ErrorContains(t, err, "remove the saved Desktop session")
			require.Empty(t, p.jar.Cookies(p.base))

			require.NoError(t, os.Remove(blocker))
			require.NoError(t, os.Remove(saved.path))
			require.NoError(t, os.Rename(held, saved.path))
			reopened := openPersistentJar(p.base, dir)
			require.Len(t, reopened.Cookies(p.base), 1)
			require.Equal(t, "outgoing", reopened.Cookies(p.base)[0].Value)
			if successor {
				p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "successor", Path: "/"}})
			}
			response, err := a.EndDesktopSession(t.Context(), binding)
			require.NoError(t, err)
			assert.False(t, response.HubLogoutConfirmed)
			assert.EqualValues(t, 1, calls.Load())
			reopened = openPersistentJar(p.base, dir)
			if successor {
				require.Len(t, reopened.Cookies(p.base), 1)
				assert.Equal(t, "successor", reopened.Cookies(p.base)[0].Value)
			} else {
				assert.Empty(t, reopened.Cookies(p.base))
			}
		})
	}
}

func TestEndDesktopSessionRPCRejectsConflictingBindings(t *testing.T) {
	p := mustNewProxy(t, "https://hub.example.test")
	p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "credential", Path: "/"}})
	a := &App{connection: &desktopConnection{ctx: t.Context(), proxy: p}}
	var calls atomic.Int32
	p.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("fixture Hub offline")
	})
	var out bytes.Buffer
	rpc := NewRPCSession(a, bytes.NewReader(nil), &out, nil)
	binding := nativeBinding(p.jar)
	logout := func(expected string) *desktoppb.Response {
		t.Helper()
		rpc.handleRequest(t.Context(), &desktoppb.Request{Id: 1, ExpectedSessionBinding: expected,
			Method: &desktoppb.Request_EndDesktopSession{EndDesktopSession: &desktoppb.EndDesktopSessionRequest{ExpectedSessionBinding: binding}}}, nil)
		frame, err := ReadFrame(&out)
		require.NoError(t, err)
		return frame.GetResponse()
	}
	assert.NotEmpty(t, logout("earlier-session").Error)
	require.EqualValues(t, 0, calls.Load())
	require.Equal(t, binding, nativeBinding(p.jar))
	assert.Empty(t, logout(binding).Error)
	assert.Empty(t, p.jar.Cookies(p.base))
	assert.EqualValues(t, 1, calls.Load())
}
