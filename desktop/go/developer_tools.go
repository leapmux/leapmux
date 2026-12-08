package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"log/slog"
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

// startDeveloperToolsRefresh refreshes LeapMux-managed shell scripts and
// unmodified skills in the background when developer tools are enabled,
// tracked by beginOperation so App.Shutdown cancels and drains it cleanly.
func (a *App) startDeveloperToolsRefresh() {
	if a.setup == nil {
		return
	}
	done, err := a.beginOperation()
	if err != nil {
		return
	}
	go func() {
		defer done()
		if err := a.setup.RefreshOnStartup(a.ctx); err != nil {
			slog.Warn("startup developer tools refresh failed", "error", err)
		}
	}()
}

func (a *App) activeLocalWorkerID(c *desktopConnection) string {
	a.lifecycleMu.RLock()
	defer a.lifecycleMu.RUnlock()
	_, running, id := a.localWorkerInfoLocked(c)
	if !running {
		return ""
	}
	return id
}

func backfillWorkerID(status *pb.DeveloperToolsStatus, workerID string) {
	if workerID != "" && status != nil && status.GetWorkerId() == "" {
		status.WorkerId = workerID
	}
}

func (a *App) bindingStillValid(c *desktopConnection, expectedBinding string) error {
	if c == nil || c.proxy == nil || c.proxy.jar == nil || expectedBinding == "" {
		return errDesktopSessionChanged
	}
	a.lifecycleMu.RLock()
	stillValid := a.connection == c && nativeSetupBinding(c.proxy.jar) == expectedBinding
	a.lifecycleMu.RUnlock()
	if !stillValid {
		return errDesktopSessionChanged
	}
	return nil
}

// verifyDesktopSetupSession checks that the Desktop session binding is still
// active and authenticated on the connected Hub before running a local setup call.
func (a *App) verifyDesktopSetupSession(ctx context.Context, c *desktopConnection, expectedBinding string) (*developertools.Host, string, error) {
	if a.setup == nil || c.proxy == nil || c.proxy.jar == nil || c.proxy.endpoint == nil {
		return nil, "", errors.New("developer tools are unavailable")
	}
	p := c.proxy
	j := p.jar
	j.mu.Lock()
	binding := j.bindingLocked()
	snapshot := j.snapshotLocked(p.base)
	j.mu.Unlock()
	if binding == "" || binding != expectedBinding {
		return nil, "", errDesktopSessionChanged
	}
	verifyCtx, cancel := context.WithTimeout(ctx, localWorkerHubTimeout)
	defer cancel()
	user, err := p.authClient(snapshot).GetCurrentUser(verifyCtx, &pb.GetCurrentUserRequest{})
	if err != nil {
		return nil, "", err
	}
	if user.GetSessionReport().GetUser().GetId() == "" {
		return nil, "", errors.New("sign in before opening developer tools")
	}
	if err := a.bindingStillValid(c, binding); err != nil {
		return nil, "", err
	}
	return a.setup, a.activeLocalWorkerID(c), nil
}

func runDesktopSetup[Resp any](
	ctx context.Context,
	a *App,
	binding string,
	run func(ctx context.Context, host *developertools.Host, workerID string) (Resp, error),
) (Resp, error) {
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
	host, workerID, err := a.verifyDesktopSetupSession(ctx, c, binding)
	if err != nil {
		return zero, err
	}
	admit := func() error {
		return a.bindingStillValid(c, binding)
	}
	ctx = developertools.WithAdmission(ctx, admit)
	resp, err := run(ctx, host, workerID)
	if err != nil {
		return zero, err
	}
	if err := admit(); err != nil {
		return zero, err
	}
	return resp, nil
}

func (a *App) GetDeveloperTools(ctx context.Context, binding string, req *pb.GetDeveloperToolsRequest) (*pb.GetDeveloperToolsResponse, error) {
	return runDesktopSetup(ctx, a, binding, func(ctx context.Context, host *developertools.Host, workerID string) (*pb.GetDeveloperToolsResponse, error) {
		resp, err := host.Get(ctx, req)
		if err != nil {
			return nil, err
		}
		backfillWorkerID(resp.GetStatus(), workerID)
		return resp, nil
	})
}

func (a *App) SetDeveloperTools(ctx context.Context, binding string, req *pb.SetDeveloperToolsRequest) (*pb.SetDeveloperToolsResponse, error) {
	return runDesktopSetup(ctx, a, binding, func(ctx context.Context, host *developertools.Host, workerID string) (*pb.SetDeveloperToolsResponse, error) {
		resp, err := host.Set(ctx, req)
		if err != nil {
			return nil, err
		}
		backfillWorkerID(resp.GetStatus(), workerID)
		return resp, nil
	})
}

func (a *App) DiffDeveloperSkills(ctx context.Context, binding string, req *pb.DiffWorkerSkillsRequest) (*pb.DiffWorkerSkillsResponse, error) {
	return runDesktopSetup(ctx, a, binding, func(ctx context.Context, host *developertools.Host, _ string) (*pb.DiffWorkerSkillsResponse, error) {
		return host.DiffSkills(ctx, req)
	})
}

func nativeSetupBinding(jar *connectionJar) string {
	jar.mu.Lock()
	defer jar.mu.Unlock()
	return jar.bindingLocked()
}

type logoutOutcome struct {
	done       chan struct{}
	confirmed  bool
	localErr   error
	credential [sha256.Size]byte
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
	a.lifecycleMu.RUnlock()
	if c == nil || c.proxy == nil || c.proxy.jar == nil || binding == "" {
		return nil, errDesktopSessionChanged
	}
	release, err := a.sessionFiles.lock(ctx, sessionFileName(c.proxy.base))
	if err != nil {
		return nil, err
	}
	a.lifecycleMu.RLock()
	if a.connection != c {
		a.lifecycleMu.RUnlock()
		release()
		return nil, errDesktopSessionChanged
	}
	p := c.proxy
	j := p.jar
	j.mu.Lock()
	if prior := j.logouts[binding]; prior != nil {
		j.mu.Unlock()
		a.lifecycleMu.RUnlock()
		release()
		select {
		case <-prior.done:
			result := &desktoppb.EndDesktopSessionResponse{HubLogoutConfirmed: prior.confirmed}
			return result, a.retryDesktopSessionDeletion(ctx, c, prior)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		j.mu.Unlock()
		a.lifecycleMu.RUnlock()
		release()
		return nil, err
	}
	if j.bindingLocked() != binding || j.sessionKey == sha256.Sum256(nil) {
		j.mu.Unlock()
		a.lifecycleMu.RUnlock()
		release()
		return nil, errDesktopSessionChanged
	}
	a.lifecycleMu.RUnlock()
	credential := j.sessionKey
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
	prior := &logoutOutcome{done: make(chan struct{}), localErr: localErr, credential: credential}
	if j.logouts == nil {
		j.logouts = make(map[string]*logoutOutcome)
	}
	j.logouts[binding] = prior
	j.mu.Unlock()
	release()

	logoutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), localWorkerHubTimeout)
	defer cancel()
	_, err = p.authClient(snapshot).Logout(logoutCtx, &pb.LogoutRequest{})
	prior.confirmed = err == nil
	close(prior.done)
	return &desktoppb.EndDesktopSessionResponse{HubLogoutConfirmed: prior.confirmed}, localErr
}

func (a *App) retryDesktopSessionDeletion(ctx context.Context, c *desktopConnection, prior *logoutOutcome) error {
	release, err := a.sessionFiles.lock(ctx, sessionFileName(c.proxy.base))
	if err != nil {
		return err
	}
	defer release()
	a.lifecycleMu.RLock()
	if a.connection != c {
		a.lifecycleMu.RUnlock()
		return errDesktopSessionChanged
	}
	j := c.proxy.jar
	j.mu.Lock()
	a.lifecycleMu.RUnlock()
	defer j.mu.Unlock()
	if prior.localErr == nil {
		return nil
	}
	if saved, ok := j.owner.(*persistentJar); ok {
		prior.localErr = saved.retrySessionDeletion(prior.credential)
	}
	return prior.localErr
}

func (a *App) claimSetupSuggestion(ctx context.Context, binding, requestID string, _ *desktoppb.ClaimSetupSuggestionRequest) (*desktoppb.ClaimSetupSuggestionResponse, error) {
	if !validRequestID(requestID) {
		return nil, errors.New("request id is invalid")
	}
	return runDesktopSetup(ctx, a, binding, func(ctx context.Context, host *developertools.Host, _ string) (*desktoppb.ClaimSetupSuggestionResponse, error) {
		claimed, err := a.setupClaims.claim(ctx, setupClaimKey{binding, requestID}, host.ClaimSuggestion)
		return &desktoppb.ClaimSetupSuggestionResponse{Claimed: claimed}, err
	})
}
