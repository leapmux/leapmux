package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/url"
	"path"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/leapmux/leapmux/developertools"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/sessioncookie"
)

var errDesktopSessionChanged = errors.New("the Desktop session changed; inspect the current session again")

// A binding is public and random, independent of the credential. Replacing
// or expiring a credential retires the binding, including a same-user login.
func (j *connectionJar) bindingLocked() string {
	if !j.active {
		return ""
	}
	key := sessionFingerprint(j.owner, j.base)
	if j.binding == "" || j.sessionKey != key {
		j.binding = rand.Text()
		j.sessionKey = key
	}
	return j.binding
}

func sessionFingerprint(jar http.CookieJar, base *url.URL) [sha256.Size]byte {
	req := &http.Request{Header: make(http.Header)}
	for _, cookie := range jar.Cookies(base) {
		if sessioncookie.IsName(cookie.Name) {
			req.AddCookie(cookie)
		}
	}
	return sha256.Sum256([]byte(req.Header.Get("Cookie")))
}

func (p *HubProxy) authClient(jar http.CookieJar) leapmuxv1connect.AuthServiceClient {
	client := *p.client
	client.Jar = jar
	client.CheckRedirect = pinRedirectsToOrigin(p.baseURL)
	return leapmuxv1connect.NewAuthServiceClient(connect.NewClient(connecthttp.NewTransport(&client, p.baseURL)))
}

func (m *DesktopLocalWorkerManager) setupAssociation(proxy *HubProxy) (*developertools.SetupAssociation, bool) {
	if m == nil {
		return nil, false
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	entry := m.activeInstance
	if entry == nil {
		// Reset detaches the instance before it stops the Worker.
		return nil, m.latestReset != nil || m.state == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_STARTING
	}
	if entry.proxy != proxy || entry.inst == nil || entry.stopRequested.Load() || entry.deregistered.Load() {
		return nil, true
	}
	return entry.inst.SetupAssociation(), true
}

func (a *App) associationFor(c *desktopConnection) (*developertools.SetupAssociation, bool) {
	if c.solo != nil {
		return c.solo.instance.SetupAssociation(), true
	}
	return a.localWorker.setupAssociation(c.proxy)
}

// setupHost authenticates through an isolated snapshot. Each write unit
// rechecks both the native session and the live Worker's registration.
func (a *App) setupHost(ctx context.Context, c *desktopConnection, expectedBinding string) (*developertools.Host, error) {
	if a.setup == nil || c.proxy == nil || c.proxy.jar == nil || c.proxy.endpoint == nil {
		return nil, errors.New("developer tools are unavailable")
	}
	p := c.proxy
	j := p.jar
	j.mu.Lock()
	binding := j.bindingLocked()
	snapshot := j.snapshotLocked(p.base)
	j.mu.Unlock()
	if binding == "" || binding != expectedBinding {
		return nil, errDesktopSessionChanged
	}
	verifyCtx, cancel := context.WithTimeout(ctx, localWorkerHubTimeout)
	defer cancel()
	user, err := p.authClient(snapshot).GetCurrentUser(verifyCtx, &pb.GetCurrentUserRequest{})
	if err != nil {
		return nil, err
	}
	owner := user.GetSessionReport().GetUser().GetId()
	if owner == "" {
		return nil, errors.New("sign in before opening developer tools")
	}
	association, running := a.associationFor(c)
	authority := p.endpoint.URL()
	host := a.setup
	if running {
		d, ok := association.Current()
		if !ok || d.AuthorityID != authority || !host.MatchesAccount(ctx, d) {
			return nil, errors.New("the local Worker has no matching verified setup identity")
		}
		host, err = association.Bind(d, "desktop", owner, binding, true)
		if err != nil {
			return nil, err
		}
	} else {
		host = host.ForPrincipal(developertools.Principal{Kind: "desktop", AuthorityID: authority, UserID: owner, DesktopSession: binding, CanReadFiles: true})
	}
	admit := func(ctx context.Context) (func(), error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a.lifecycleMu.RLock()
		defer a.lifecycleMu.RUnlock()
		j.mu.Lock()
		defer j.mu.Unlock()
		if a.connection != c || j.bindingLocked() != binding {
			return nil, errDesktopSessionChanged
		}
		current, isRunning := a.associationFor(c)
		if current != association || isRunning != running {
			return nil, developertools.ErrReviewChanged
		}
		return a.beginOperation()
	}
	release, err := admit(ctx)
	if err != nil {
		return nil, err
	}
	release()
	return host.WithAdmission(admit), nil
}

func nativeSetup[Req, Resp any](ctx context.Context, a *App, binding string, req Req, run func(*developertools.Host, context.Context, Req) (Resp, error)) (Resp, error) {
	var zero Resp
	done, err := a.beginOperation()
	if err != nil {
		return zero, err
	}
	defer done()
	a.lifecycleMu.RLock()
	c := a.connection
	a.lifecycleMu.RUnlock()
	if c == nil {
		return zero, errors.New("connect to a workspace before opening developer tools")
	}
	ctx, cancel := linkContexts(ctx, c.ctx, a.ctx)
	defer cancel()
	h, err := a.setupHost(ctx, c, binding)
	if err != nil {
		return zero, err
	}
	return run(h, ctx, req)
}

type logoutOutcome struct {
	done      chan struct{}
	confirmed bool
	localErr  error
}

func isHubLogout(u *url.URL) bool {
	return path.Clean(u.Path) == leapmuxv1connect.AuthServiceLogoutProcedure
}

// EndDesktopSession captures the credential and clears it under the same
// lock that admits setup. The Hub response only updates the captured jar.
func (a *App) EndDesktopSession(ctx context.Context, binding string) (*desktoppb.EndDesktopSessionResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	a.lifecycleMu.RLock()
	c := a.connection
	if c == nil || c.proxy == nil || c.proxy.jar == nil || binding == "" {
		a.lifecycleMu.RUnlock()
		return nil, errDesktopSessionChanged
	}
	p := c.proxy
	j := p.jar
	j.mu.Lock()
	if prior := j.logouts[binding]; prior != nil {
		j.mu.Unlock()
		a.lifecycleMu.RUnlock()
		select {
		case <-prior.done:
			return &desktoppb.EndDesktopSessionResponse{HubLogoutConfirmed: prior.confirmed}, prior.localErr
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		j.mu.Unlock()
		a.lifecycleMu.RUnlock()
		return nil, err
	}
	if j.bindingLocked() != binding || j.sessionKey == sha256.Sum256(nil) {
		j.mu.Unlock()
		a.lifecycleMu.RUnlock()
		return nil, errDesktopSessionChanged
	}
	a.lifecycleMu.RUnlock()
	snapshot := j.snapshotLocked(p.base)
	var localErr error
	if saved, ok := j.owner.(*persistentJar); ok {
		localErr = saved.clearSession()
	} else {
		j.owner.SetCookies(p.base, []*http.Cookie{
			{Name: sessioncookie.Name, MaxAge: -1, Path: "/"},
			{Name: sessioncookie.SecureName, MaxAge: -1, Path: "/", Secure: true},
		})
	}
	j.generation++
	j.binding = ""
	prior := &logoutOutcome{done: make(chan struct{}), localErr: localErr}
	if j.logouts == nil {
		j.logouts = make(map[string]*logoutOutcome)
	}
	j.logouts[binding] = prior
	j.mu.Unlock()

	logoutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), localWorkerHubTimeout)
	defer cancel()
	_, err = p.authClient(snapshot).Logout(logoutCtx, &pb.LogoutRequest{})
	prior.confirmed = err == nil
	close(prior.done)
	return &desktoppb.EndDesktopSessionResponse{HubLogoutConfirmed: prior.confirmed}, prior.localErr
}

func claimSetupSuggestion(host *developertools.Host, ctx context.Context, _ *desktoppb.ClaimSetupSuggestionRequest) (*desktoppb.ClaimSetupSuggestionResponse, error) {
	claimed, err := host.ClaimSuggestion(ctx)
	return &desktoppb.ClaimSetupSuggestionResponse{Claimed: claimed}, err
}
