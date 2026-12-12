package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/sessioncookie"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestDesktopDevtools_GetSetDiffAndSessionBinding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX command symlinks")
	}
	hub := newFakeLocalWorkerHub(t, "owner", "one")
	hub.handler.cookieToUser["two"] = "owner"
	p := mustNewProxy(t, hub.URL)
	login := func(token string) string {
		p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: token, Path: "/"}})
		return nativeBinding(p.jar)
	}
	binding := login("one")

	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dir := filepath.Join(home, ".local", "bin")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	original := filepath.Join(dir, "leapmux")
	source := filepath.Join(home, "packaged")
	require.NoError(t, os.WriteFile(original, []byte("keep my bytes"), 0o600))
	require.NoError(t, os.WriteFile(source, []byte("#!/bin/sh\nexit 0\n"), 0o700))

	host := devtools.New(devtools.Config{
		CommandSource: source,
		Account: func(context.Context) (devtools.Account, error) {
			return devtoolstest.WithDefaultDataRoot(devtools.Account{
				Home: home, ID: "id", Name: "owner", InstallationID: "machine",
				LocalData: home, RoamingData: home, Documents: home,
			}), nil
		},
		Getenv: func(string) string { return "" },
	})
	c := &desktopConnection{
		ctx:   t.Context(),
		proxy: p,
		solo:  &soloRuntime{instance: &recordingSoloInstance{workerID: "solo-worker-42"}},
	}
	app := &App{ctx: t.Context(), connection: c, setup: host}

	// SidecarInfo exposes LocalWorkerId in Solo mode too.
	info := app.SidecarInfo()
	assert.Equal(t, desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_SOLO, info.GetShellMode())
	assert.True(t, info.GetLocalWorkerRunning())
	assert.Equal(t, "solo-worker-42", info.GetLocalWorkerId())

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

	// Unbound / mismatched binding is rejected.
	r := call(&desktoppb.Request{Method: &desktoppb.Request_GetDevtools{GetDevtools: &pb.GetDevtoolsRequest{}}, ExpectedSessionBinding: "wrong"})
	require.Equal(t, errDesktopSessionChanged.Error(), r.GetError())

	// GetDevtools returns active Solo Worker ID.
	r = call(&desktoppb.Request{Method: &desktoppb.Request_GetDevtools{GetDevtools: &pb.GetDevtoolsRequest{}}, ExpectedSessionBinding: binding})
	require.Empty(t, r.GetError())
	status := r.GetGetDevtools().GetStatus()
	require.NotNil(t, status)
	assert.Equal(t, "solo-worker-42", status.GetWorkerId())

	// SetDevtools turns on Terminal (skipping foreign conflict) and Agents.
	on := true
	_, err = app.SetDevtools(t.Context(), binding, &pb.SetDevtoolsRequest{Terminal: &on, ExpectedDestinationId: "stale"})
	require.ErrorIs(t, err, devtools.ErrInvalidArgument)
	partial, err := runDesktopSetup(t.Context(), app, binding, func(context.Context, *devtools.Host, string) (*pb.SetDevtoolsResponse, error) {
		return &pb.SetDevtoolsResponse{ApplyError: "partial", RestoreFailures: []*pb.SetupRestoreFailure{{SourcePath: "/saved", DestinationPath: "/original"}}}, nil
	})
	require.NoError(t, err)
	require.Len(t, partial.RestoreFailures, 1)
	assert.Equal(t, "/saved", partial.RestoreFailures[0].SourcePath)
	assert.Equal(t, "/original", partial.RestoreFailures[0].DestinationPath)
	r = call(&desktoppb.Request{
		Method:                 &desktoppb.Request_SetDevtools{SetDevtools: &pb.SetDevtoolsRequest{Terminal: &on, Agents: &on, ExpectedDestinationId: status.DestinationId}},
		ExpectedSessionBinding: binding,
	})
	require.Empty(t, r.GetError())
	setResp := r.GetSetDevtools()
	require.NotNil(t, setResp)
	assert.Equal(t, "solo-worker-42", setResp.GetStatus().GetWorkerId())
	assert.NotEmpty(t, setResp.GetStatus().GetTerminal().GetNotes())
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, setResp.GetStatus().GetAgents().GetState())

	// Resolve conflict note and verify backup preserved original bytes.
	var conflictNoteID string
	for _, n := range setResp.GetStatus().GetTerminal().GetNotes() {
		if n.GetKind() == pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI {
			conflictNoteID = n.GetId()
		}
	}
	require.NotEmpty(t, conflictNoteID)
	r = call(&desktoppb.Request{
		Method:                 &desktoppb.Request_SetDevtools{SetDevtools: &pb.SetDevtoolsRequest{ResolveNoteIds: []string{conflictNoteID}}},
		ExpectedSessionBinding: binding,
	})
	require.Empty(t, r.GetError())
	var backup string
	for _, ch := range r.GetSetDevtools().GetChanges() {
		if ch.GetBackupPath() != "" {
			backup = ch.GetBackupPath()
		}
	}
	require.NotEmpty(t, backup)
	saved, err := os.ReadFile(backup)
	require.NoError(t, err)
	assert.Equal(t, "keep my bytes", string(saved))

	// Edit a skill and call DiffDeveloperSkills.
	skillMD := filepath.Join(home, ".agents", "skills", "leapmux", "SKILL.md")
	require.NoError(t, os.WriteFile(skillMD, []byte("# edited\n"), 0o600))
	r = call(&desktoppb.Request{
		Method:                 &desktoppb.Request_DiffDeveloperSkills{DiffDeveloperSkills: &pb.DiffWorkerSkillsRequest{SkillNames: []string{"leapmux"}}},
		ExpectedSessionBinding: binding,
	})
	require.Empty(t, r.GetError())
	require.NotEmpty(t, r.GetDiffDeveloperSkills().GetResults())
	assert.Equal(t, "modified", r.GetDiffDeveloperSkills().GetResults()[0].GetState())

	// Rotating the session cookie invalidates the old binding.
	newBinding := login("two")
	r = call(&desktoppb.Request{
		Method:                 &desktoppb.Request_GetDevtools{GetDevtools: &pb.GetDevtoolsRequest{}},
		ExpectedSessionBinding: binding,
	})
	require.Equal(t, errDesktopSessionChanged.Error(), r.GetError())

	r = call(&desktoppb.Request{
		Method:                 &desktoppb.Request_GetDevtools{GetDevtools: &pb.GetDevtoolsRequest{}},
		ExpectedSessionBinding: newBinding,
	})
	require.Empty(t, r.GetError())

	// Distributed mode propagates DesktopLocalWorkerManager's worker ID via SidecarInfo and GetDevtools.
	distConn := &desktopConnection{ctx: t.Context(), proxy: p}
	distApp := &App{
		ctx:        t.Context(),
		connection: distConn,
		setup:      host,
		localWorker: &DesktopLocalWorkerManager{
			state:    desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED,
			workerID: "dist-worker-99",
		},
	}
	distInfo := distApp.SidecarInfo()
	assert.Equal(t, desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_DISTRIBUTED, distInfo.GetShellMode())
	assert.True(t, distInfo.GetLocalWorkerRunning())
	assert.Equal(t, "dist-worker-99", distInfo.GetLocalWorkerId())
	distResp, err := distApp.GetDevtools(t.Context(), newBinding, &pb.GetDevtoolsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "dist-worker-99", distResp.GetStatus().GetWorkerId())
}

func TestAppShutdownCancelsAndWaitsForStartupDevtoolsRefresh(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()

	app := NewApp("")
	app.setup = devtools.New(devtools.Config{
		Account: func(ctx context.Context) (devtools.Account, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			<-release
			return devtools.Account{}, ctx.Err()
		},
	})

	app.startDevtoolsRefresh()
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("startup developer tools refresh did not start")
	}

	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- app.Shutdown()
	}()

	select {
	case <-canceled:
	case <-time.After(30 * time.Second):
		t.Fatal("App.Shutdown did not cancel startup developer tools refresh context")
	}

	// Shutdown must still be waiting on the in-flight refresh goroutine.
	select {
	case err := <-shutdownDone:
		t.Fatalf("App.Shutdown returned before startup refresh finished (err=%v)", err)
	default:
	}

	unblock()
	select {
	case err := <-shutdownDone:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("App.Shutdown did not return after startup refresh unblocked")
	}
}

func TestClaimSetupSuggestion(t *testing.T) {
	hub := newFakeLocalWorkerHub(t, "owner", "secret")
	proxy := mustNewProxy(t, hub.URL)
	proxy.jar.SetCookies(proxy.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "secret", Path: "/"}})
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	binary, err := os.Executable()
	require.NoError(t, err)
	account := devtoolstest.WithDefaultDataRoot(devtools.Account{
		Home: home, ID: "fixture", Name: "owner", InstallationID: "local",
		LocalData: home, RoamingData: home, Documents: home,
	})
	host := devtools.New(devtools.Config{
		CommandSource: binary,
		Account: func(context.Context) (devtools.Account, error) {
			return account, nil
		},
		Getenv: func(string) string { return "" },
	})
	app := &App{ctx: t.Context(), connection: &desktopConnection{proxy: proxy, ctx: t.Context()}, setup: host}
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
	require.True(t, reply.GetClaimed())
	// Replaying the same requestID returns the cached true claim.
	reply, err = app.claimSetupSuggestion(t.Context(), binding, requestID, request)
	require.NoError(t, err)
	require.True(t, reply.GetClaimed())
	// A fresh requestID sees the suggestion as already claimed.
	reply, err = app.claimSetupSuggestion(t.Context(), binding, uuid.NewString(), request)
	require.NoError(t, err)
	assert.False(t, reply.GetClaimed())
}

func TestDesktopRefusesSetupFromAnUnadoptedSession(t *testing.T) {
	p := mustNewProxy(t, "https://hub.example.test")
	var calls atomic.Int32
	p.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("unexpected request")
	})
	c := &desktopConnection{ctx: t.Context(), proxy: p}
	a := &App{ctx: t.Context(), connection: c, setup: devtools.New(devtools.Config{})}
	for _, binding := range []string{"", "unknown"} {
		_, err := a.GetDevtools(t.Context(), binding, &pb.GetDevtoolsRequest{})
		assert.ErrorIs(t, err, errDesktopSessionChanged)
	}
	assert.Zero(t, calls.Load())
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
	app := &App{ctx: t.Context(), connection: &desktopConnection{ctx: t.Context(), proxy: p}, setup: devtools.New(devtools.Config{})}
	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
	start := func(id string) (context.Context, <-chan struct{}) {
		t.Helper()
		done := make(chan struct{})
		req := &desktoppb.Request{RequestId: id, ExpectedSessionBinding: nativeBinding(p.jar), Method: &desktoppb.Request_GetDevtools{GetDevtools: &pb.GetDevtoolsRequest{}}}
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

func TestDesktopSetDevtoolsRejectsSessionRotationBeforeMutation(t *testing.T) {
	hub := newFakeLocalWorkerHub(t, "owner", "one")
	p := mustNewProxy(t, hub.URL)
	p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "one", Path: "/"}})
	binding := nativeBinding(p.jar)

	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	enteredAccount := make(chan struct{})
	releaseAccount := make(chan struct{})
	host := devtools.New(devtools.Config{
		Account: func(ctx context.Context) (devtools.Account, error) {
			close(enteredAccount)
			select {
			case <-releaseAccount:
			case <-ctx.Done():
				return devtools.Account{}, ctx.Err()
			}
			return devtoolstest.WithDefaultDataRoot(devtools.Account{
				Home: home, ID: "id", Name: "owner", InstallationID: "machine",
				LocalData: home, RoamingData: home, Documents: home,
			}), nil
		},
		Getenv: func(string) string { return "" },
	})
	app := &App{ctx: t.Context(), connection: &desktopConnection{ctx: t.Context(), proxy: p}, setup: host}

	errCh := make(chan error, 1)
	go func() {
		on := true
		_, setErr := app.SetDevtools(t.Context(), binding, &pb.SetDevtoolsRequest{Agents: &on})
		errCh <- setErr
	}()

	select {
	case <-enteredAccount:
	case <-time.After(30 * time.Second):
		t.Fatal("SetDevtools did not reach account resolution")
	}

	// Rotate the Desktop session while SetDevtools is in flight before acquiring the lock.
	p.jar.SetCookies(p.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "two", Path: "/"}})
	close(releaseAccount)

	select {
	case setErr := <-errCh:
		require.ErrorIs(t, setErr, errDesktopSessionChanged)
	case <-time.After(30 * time.Second):
		t.Fatal("SetDevtools did not return after session rotation")
	}
	assert.NoDirExists(t, filepath.Join(home, ".agents", "skills", "leapmux"), "rotated session must not mutate disk")
}

func TestStartupDevtoolsLogPrivacy(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	defer slog.SetDefault(previous)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	app := NewApp("")
	app.setup = devtools.New(devtools.Config{Account: func(context.Context) (devtools.Account, error) {
		return devtools.Account{}, errors.New("/private/sentinel")
	}})
	app.startDevtoolsRefresh()
	require.NoError(t, app.Shutdown())
	assert.Contains(t, logs.String(), "startup developer tools refresh failed")
	assert.NotContains(t, logs.String(), "/private/sentinel")
}
