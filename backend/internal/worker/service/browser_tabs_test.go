package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The callers below are built as each transport builds them.

// browserAgentCaller is a process in the tab sourceTabID: the tab socket's
// grant under the delegation ceiling.
func browserAgentCaller(sourceTabID string) channel.Caller {
	caller := channel.LocalIPCCaller(userid.MustNew("user-1"))
	caller.SourceTabID = sourceTabID
	return caller
}

// browserQuakeCaller is a quake terminal: the tab socket's grant and no tab.
func browserQuakeCaller() channel.Caller {
	return channel.LocalIPCCaller(userid.MustNew("user-1"))
}

// browserUserCaller is the direct account caller.
func browserUserCaller() channel.Caller {
	caller := channel.LocalAgentCaller(userid.MustNew("user-1"))
	caller.ChannelLifetime = channel.NewChannelLifetime(context.Background())
	return caller
}

func dispatchBrowserCaller(d testRPCDispatcher, caller channel.Caller, method string, req proto.Message, w *testResponseWriter) {
	payload, err := proto.Marshal(req)
	if err != nil {
		panic(err)
	}
	dispatchTestRequest(d, context.Background(), caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
}

func browserTabPayload(url, owner, bound string) *leapmuxv1.TabPayload {
	return &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Url: url, OwnerTabId: owner, BoundAgentId: bound}}}
}

// routedBrowserPayload is a user's payload whose tab reaches the network of
// networkWorkerID.
func routedBrowserPayload(networkWorkerID string) *leapmuxv1.TabPayload {
	payload := browserTabPayload("http://localhost:5173/", "", "")
	payload.GetBrowser().NetworkWorkerId = networkWorkerID
	return payload
}

func registerBrowserRequest(tabID string, payload *leapmuxv1.TabPayload) *leapmuxv1.RegisterTabPayloadRequest {
	return &leapmuxv1.RegisterTabPayloadRequest{Creation: creationIntent(tabID), Payload: payload}
}

func requireRejection(t *testing.T, w *testResponseWriter, code codes.Code) testError {
	t.Helper()
	rejections := w.rejections()
	require.Len(t, rejections, 1, "responses: %v", w.responsesSnapshot())
	assert.Equal(t, int32(code), rejections[0].code, rejections[0].message)
	return rejections[0]
}

func requireNoRejection(t *testing.T, w *testResponseWriter) {
	t.Helper()
	require.Empty(t, w.rejections())
	require.Len(t, w.responsesSnapshot(), 1)
}

// requireNoBrowserTab asserts that no payload row and no creation row exist
// for tabID.
func requireNoBrowserTab(t *testing.T, svc *Service, tabID string) {
	t.Helper()
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
	assert.ErrorIs(t, err, ErrTabPayloadNotFound)
	_, err = svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tabID})
	assert.Error(t, err, "a refused registration records no creation")
}

func TestRegisterBrowserPayload_StampsTheOwner(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)

	agentWriter := newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-agent", browserTabPayload("http://localhost:5173/", "", "")), agentWriter)
	requireNoRejection(t, agentWriter)
	stored, err := svc.TabPayloads.Get(t.Context(), "user-1", "b-agent")
	require.NoError(t, err)
	assert.Equal(t, "agent-tab", stored.GetBrowser().GetOwnerTabId(), "the owner is the tab that made the call")
	assert.Equal(t, "http://localhost:5173/", stored.GetBrowser().GetUrl())

	userWriter := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-user", browserTabPayload("", "", "")), userWriter)
	requireNoRejection(t, userWriter)
	stored, err = svc.TabPayloads.Get(t.Context(), "user-1", "b-user")
	require.NoError(t, err)
	assert.Empty(t, stored.GetBrowser().GetOwnerTabId(), "a tab that the user opened has no owner")
}

func TestRegisterBrowserPayload_TheSameAgentRequestTwiceIsOneTab(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	var publications int
	var mu sync.Mutex
	svc.PublishTab = func(ctx context.Context, r *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		mu.Lock()
		publications++
		mu.Unlock()
		return fixturePublishTab(ctx, r)
	}
	request := registerBrowserRequest("b-retry", browserTabPayload("https://example.com", "", ""))
	for range 2 {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, request, w)
		requireNoRejection(t, w)
	}
	rows, err := svc.Queries.ListWorkerTabPayloadsByUser(t.Context(), "user-1")
	require.NoError(t, err)
	assert.Len(t, rows, 1)
	assert.Equal(t, 1, publications, "the retry replays the first creation")
}

func TestRegisterBrowserPayload_Refusals(t *testing.T) {
	t.Parallel()
	readOnly, err := authscope.New(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_FILE_READ, leapmuxv1.Scope_SCOPE_BROWSER_READ)
	require.NoError(t, err)
	noTunnelDirect := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write workspace:write").Close())
	noTunnelDirect.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	noTunnelAgent := channel.Caller{
		UserID:      userid.MustNew("user-1"),
		Scopes:      mustScopes("browser:write workspace:write").Close(),
		Origin:      channel.CallerOriginLocalIPC,
		SourceTabID: "agent-tab",
	}
	withProfile := func(payload *leapmuxv1.TabPayload) *leapmuxv1.TabPayload {
		payload.GetBrowser().ProfileId = "profile-1"
		return payload
	}
	offlineProfile := withProfile(browserTabPayload("", "", ""))
	offlineProfile.GetBrowser().Offline = true
	for _, tc := range []struct {
		name     string
		caller   channel.Caller
		payload  *leapmuxv1.TabPayload
		code     codes.Code
		contains string
	}{
		{"a caller without browser:write", channel.Caller{UserID: userid.MustNew("user-1"), Scopes: readOnly, SourceTabID: "agent-tab"}, browserTabPayload("", "", ""), codes.PermissionDenied, "browser:write"},
		{"a direct caller without tunnel:open routing to another Worker", noTunnelDirect, routedBrowserPayload("worker-2"), codes.PermissionDenied, "tunnel:open"},
		{"a direct caller without tunnel:open routing to this Worker", noTunnelDirect, routedBrowserPayload("worker-1"), codes.PermissionDenied, "tunnel:open"},
		{"an agent without tunnel:open routing to another Worker", noTunnelAgent, routedBrowserPayload("worker-2"), codes.PermissionDenied, "tunnel:open"},
		{"a quake terminal, which has no tab", browserQuakeCaller(), browserTabPayload("", "", ""), codes.FailedPrecondition, ""},
		{"a payload that states its owner", browserAgentCaller("agent-tab"), browserTabPayload("", "agent-tab", ""), codes.InvalidArgument, ""},
		{"a user's payload that states an owner", browserUserCaller(), browserTabPayload("", "agent-tab", ""), codes.InvalidArgument, ""},
		{"a binding that is no tab id", browserUserCaller(), browserTabPayload("", "", "../x"), codes.InvalidArgument, ""},
		{"an agent's initial binding", browserAgentCaller("agent-tab"), browserTabPayload("", "", "other-agent"), codes.PermissionDenied, "binding"},
		{"a javascript URL", browserAgentCaller("agent-tab"), browserTabPayload("javascript:alert(1)", "", ""), codes.InvalidArgument, ""},
		{"a network Worker that is this Worker", browserUserCaller(), routedBrowserPayload("worker-1"), codes.InvalidArgument, ""},
		{"a profiled tab with a javascript URL", browserUserCaller(), withProfile(browserTabPayload("javascript:alert(1)", "", "")), codes.InvalidArgument, ""},
		{"a profiled tab routed by a caller without tunnel:open", noTunnelDirect, withProfile(routedBrowserPayload("worker-2")), codes.PermissionDenied, "tunnel:open"},
		{"a persistent profile in offline mode", browserUserCaller(), offlineProfile, codes.InvalidArgument, "offline"},
		{"a persistent profile opened by an agent", browserAgentCaller("agent-tab"), withProfile(browserTabPayload("", "", "")), codes.PermissionDenied, "direct account caller"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupBrowserService(t)
			if tc.payload.GetBrowser().GetProfileId() != "" {
				_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
					ID: "profile-1", OwnerUserID: "user-1", Name: "Fixture",
				})
				require.NoError(t, err)
			}
			w := newTestWriter()
			dispatchBrowserCaller(d, tc.caller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-refused", tc.payload), w)
			rejected := requireRejection(t, w, tc.code)
			if tc.contains != "" {
				assert.Contains(t, rejected.message, tc.contains)
			}
			requireNoBrowserTab(t, svc, "b-refused")
		})
	}
}

// A binding may identify an agent of another Worker of the user: this Worker
// cannot read that Worker's tabs, so it accepts a well-formed tab id that
// identifies no agent tab of its own. An agent tab of this Worker must be open.
func TestRegisterBrowserPayload_BindingsAcrossWorkers(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "agent-open", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "agent-closed", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))
	_, err := svc.Queries.CloseAgent(t.Context(), "agent-closed")
	require.NoError(t, err)

	for _, tc := range []struct{ tabID, bound string }{
		{"b-bound-here", "agent-open"},
		{"b-bound-elsewhere", "agent-on-another-worker"},
	} {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(tc.tabID, browserTabPayload("", "", tc.bound)), w)
		requireNoRejection(t, w)
		assert.Equal(t, tc.bound, storedBrowserPayload(t, svc, tc.tabID).GetBoundAgentId())
	}

	w := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-bound-closed", browserTabPayload("", "", "agent-closed")), w)
	assert.Contains(t, requireRejection(t, w, codes.InvalidArgument).message, "identifies a closed agent tab of this Worker")
	requireNoBrowserTab(t, svc, "b-bound-closed")
}

// A tab may reach the network of any other Worker: the row keeps it, and the
// tab's session reads it from the row. The Hub refuses the route's channel to
// a Worker that the user does not own.
func TestRegisterBrowserPayload_KeepsAnotherNetworkWorker(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	for _, caller := range []struct {
		name   string
		tabID  string
		caller channel.Caller
	}{
		{"the user", "b-routed-user", browserUserCaller()},
		{"an agent", "b-routed-agent", browserAgentCaller("agent-tab")},
		{"a direct app with tunnel:open", "b-routed-app", channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write workspace:write tunnel:open").Close())},
	} {
		w := newTestWriter()
		dispatchBrowserCaller(d, caller.caller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(caller.tabID, routedBrowserPayload("worker-2")), w)
		requireNoRejection(t, w)
		assert.Equal(t, "worker-2", storedBrowserPayload(t, svc, caller.tabID).GetNetworkWorkerId(), caller.name)
	}

	// A direct app without tunnel:open can still open a non-routed tab on this Worker.
	w := newTestWriter()
	dispatchBrowserCaller(d, channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write workspace:write").Close()),
		leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-local-app", browserTabPayload("http://localhost:5173/", "", "")), w)
	requireNoRejection(t, w)
	assert.Empty(t, storedBrowserPayload(t, svc, "b-local-app").GetNetworkWorkerId())

	// GetTabPayload and RegisterTabPayload enforce each tab kind's own scope
	// over the worker:read floor: browser:read sees browser payloads without
	// file:read, while FILE tabs still require file:read.
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   "f-scoped",
		Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filepath.Join(t.TempDir(), "a.txt")}}},
	}))
	browserReader := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:read").Close())
	w = newTestWriter()
	dispatchBrowserCaller(d, browserReader, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, &leapmuxv1.GetTabPayloadRequest{TabId: "b-local-app"}, w)
	requireNoRejection(t, w)
	w = newTestWriter()
	dispatchBrowserCaller(d, browserReader, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, &leapmuxv1.GetTabPayloadRequest{TabId: "f-scoped"}, w)
	requireRejection(t, w, codes.NotFound)

	noFileWriter := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write workspace:write").Close())
	w = newTestWriter()
	dispatchBrowserCaller(d, noFileWriter, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, &leapmuxv1.RegisterTabPayloadRequest{
		Creation: creationIntent("f-denied"),
		Payload:  &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filepath.Join(t.TempDir(), "b.txt")}}},
	}, w)
	requireRejection(t, w, codes.PermissionDenied)

	openBrowserSession(t, d, fake, "b-routed-user")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.Len(t, fake.registered, 1)
	assert.Equal(t, "worker-2", fake.registered[0].NetworkWorkerID, "the session routes through the Worker that the row states")
}

// RegisterTabPayload and GetTabPayload share a worker:read proto floor and
// enforce each payload kind's own scope inside the handler.
func TestTabPayloadPerKindScopesOverWorkerRead(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	ownerID := userid.MustNew("user-1")
	dir := t.TempDir()
	filePath := filepath.Join(dir, "doc.txt")
	artifactAddr := publishViewerFixture(t, svc)

	callerWith := func(scopes string) channel.Caller {
		c := channel.NewCaller(ownerID, mustScopes(scopes).Close())
		c.ChannelLifetime = channel.NewChannelLifetime(t.Context())
		return c
	}

	// RegisterTabPayload per-kind scope checks.
	for _, tc := range []struct {
		name    string
		scopes  string
		req     *leapmuxv1.RegisterTabPayloadRequest
		allowed bool
	}{
		{
			name:    "FILE denied without file:read",
			scopes:  "worker:read workspace:write",
			req:     &leapmuxv1.RegisterTabPayloadRequest{Creation: creationIntent("f-no-scope"), Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filePath}}}},
			allowed: false,
		},
		{
			name:    "FILE allowed with file:read + workspace:write",
			scopes:  "file:read workspace:write",
			req:     &leapmuxv1.RegisterTabPayloadRequest{Creation: creationIntent("f-ok"), Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filePath}}}},
			allowed: true,
		},
		{
			name:    "IMAGE denied with file:read only",
			scopes:  "file:read workspace:write",
			req:     &leapmuxv1.RegisterTabPayloadRequest{Creation: creationIntent("img-no-scope"), Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Image{Image: &leapmuxv1.ImageTabPayload{AgentId: "agent-1", Seq: 1}}}},
			allowed: false,
		},
		{
			name:    "IMAGE allowed with agent:read + workspace:write without file:read",
			scopes:  "agent:read workspace:write",
			req:     &leapmuxv1.RegisterTabPayloadRequest{Creation: creationIntent("img-ok"), Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Image{Image: &leapmuxv1.ImageTabPayload{AgentId: "agent-1", Seq: 1}}}},
			allowed: true,
		},
		{
			name:    "ARTIFACT denied without artifact:write",
			scopes:  "artifact:read workspace:write",
			req:     artifactViewerCreation(creationIntent("art-no-write"), artifactAddr),
			allowed: false,
		},
		{
			name:    "ARTIFACT allowed with direct owner + artifact:write + workspace:write without file:read",
			scopes:  "artifact:write workspace:write",
			req:     artifactViewerCreation(creationIntent("art-ok"), artifactAddr),
			allowed: true,
		},
		{
			name:    "ARTIFACTS allowed with artifact:read + workspace:write without file:read",
			scopes:  "artifact:read workspace:write",
			req:     &leapmuxv1.RegisterTabPayloadRequest{Creation: creationIntent("lib-ok"), Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_ArtifactLibrary{ArtifactLibrary: &leapmuxv1.ArtifactLibraryTabPayload{}}}},
			allowed: true,
		},
		{
			name:    "BROWSER allowed with browser:write + workspace:write without file:read",
			scopes:  "browser:write workspace:write",
			req:     registerBrowserRequest("br-ok", browserTabPayload("http://localhost:5173/", "", "")),
			allowed: true,
		},
	} {
		w := newTestWriter()
		dispatchBrowserCaller(d, callerWith(tc.scopes), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, tc.req, w)
		if tc.allowed {
			requireNoRejection(t, w)
		} else {
			requireRejection(t, w, codes.PermissionDenied)
		}
	}

	// A caller without the stored kind's read scope cannot distinguish
	// a malformed payload from an absent row.
	putBrokenPayload(t, svc.Queries, "relative", leapmuxv1.TabType_TAB_TYPE_FILE, mustMarshalFilePayload("relative", ""))
	putBrokenPayload(t, svc.Queries, "bad-browser", leapmuxv1.TabType_TAB_TYPE_BROWSER, []byte{0xff})
	getDenied := func(id string) testError {
		t.Helper()
		w := newTestWriter()
		dispatchBrowserCaller(d, callerWith("worker:read"), leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, &leapmuxv1.GetTabPayloadRequest{TabId: id}, w)
		return requireRejection(t, w, codes.NotFound)
	}
	missing := getDenied("missing")
	assert.Equal(t, missing, getDenied("relative"))
	assert.Equal(t, missing, getDenied("bad-browser"))

	// GetTabPayload per-kind scope checks: ungranted kinds answer NotFound.
	for _, tc := range []struct {
		scopes string
		tabID  string
		found  bool
	}{
		{"worker:read", "f-ok", false},
		{"worker:read", "img-ok", false},
		{"worker:read", "art-ok", false},
		{"worker:read", "lib-ok", false},
		{"worker:read", "br-ok", false},
		{"file:read", "f-ok", true},
		{"file:read", "img-ok", false},
		{"file:read", "art-ok", false},
		{"file:read", "lib-ok", false},
		{"file:read", "br-ok", false},
		{"agent:read", "f-ok", false},
		{"agent:read", "img-ok", true},
		{"agent:read", "art-ok", false},
		{"agent:read", "lib-ok", false},
		{"agent:read", "br-ok", false},
		{"artifact:read", "f-ok", false},
		{"artifact:read", "img-ok", false},
		{"artifact:read", "art-ok", true},
		{"artifact:read", "lib-ok", true},
		{"artifact:read", "br-ok", false},
		{"browser:read", "f-ok", false},
		{"browser:read", "img-ok", false},
		{"browser:read", "art-ok", false},
		{"browser:read", "lib-ok", false},
		{"browser:read", "br-ok", true},
	} {
		w := newTestWriter()
		dispatchBrowserCaller(d, callerWith(tc.scopes), leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, &leapmuxv1.GetTabPayloadRequest{TabId: tc.tabID}, w)
		if tc.found {
			requireNoRejection(t, w)
		} else {
			requireRejection(t, w, codes.NotFound)
		}
	}
}

// TestRecoverBrowserCreation_SkipsTheTransportChecks resumes an agent's
// BROWSER creation after a restart. The recovered caller has no SourceTabID,
// and the stored request already holds the creator. Recovery must use the
// stored request and bypass the RPC entry checks.
func TestRecoverBrowserCreation_SkipsTheTransportChecks(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	request := registerBrowserRequest("b-recovered", browserTabPayload("http://localhost:5173/", "agent-tab", ""))
	requestPayload, err := proto.Marshal(request)
	require.NoError(t, err)
	publicationPayload, err := proto.Marshal(&leapmuxv1.TabPublication{Creation: request.Creation, TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER})
	require.NoError(t, err)
	hash, err := tabcreation.Fingerprint(request)
	require.NoError(t, err)
	runtime, err := json.Marshal(creationRecoveryInputs{Runtime: json.RawMessage(`{}`), Scopes: authscope.DelegationCeiling().Scopes()})
	require.NoError(t, err)
	key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "b-recovered"}
	require.NoError(t, svc.Queries.InsertTabCreation(t.Context(), db.InsertTabCreationParams{UserID: key.UserID, WorkerID: key.WorkerID, TabID: key.TabID, TabType: int64(leapmuxv1.TabType_TAB_TYPE_BROWSER), RequestHash: hash, RequestPayload: requestPayload, PublicationPayload: publicationPayload, RuntimePayload: runtime, PublicationResult: []byte{}, State: creationPending}))
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-recovered", Payload: request.Payload}))
	var published []*leapmuxv1.TabPublication
	svc.PublishTab = func(ctx context.Context, r *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		published = append(published, r)
		return fixturePublishTab(ctx, r)
	}

	require.NoError(t, svc.ResolvePendingTabCreations(t.Context()), "a recovery that ran the entry's checks would fail here and stop every later inventory")
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	assert.Equal(t, creationCommitted, row.State)
	require.Len(t, published, 1)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_BROWSER, published[0].GetTabType())
	stored, err := svc.TabPayloads.Get(t.Context(), "user-1", "b-recovered")
	require.NoError(t, err)
	assert.Equal(t, "agent-tab", stored.GetBrowser().GetOwnerTabId())
}

func TestRecoverBrowserCreation_EnforcesBrowserScopes(t *testing.T) {
	t.Parallel()
	seed := func(t *testing.T, svc *Service, tabID, networkWorkerID string, scopes []leapmuxv1.Scope) db.GetTabCreationParams {
		t.Helper()
		payload := browserTabPayload("http://localhost:5173/", "agent-tab", "")
		payload.GetBrowser().NetworkWorkerId = networkWorkerID
		request := registerBrowserRequest(tabID, payload)
		requestPayload, err := proto.Marshal(request)
		require.NoError(t, err)
		publicationPayload, err := proto.Marshal(&leapmuxv1.TabPublication{Creation: request.Creation, TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER})
		require.NoError(t, err)
		hash, err := tabcreation.Fingerprint(request)
		require.NoError(t, err)
		runtime, err := json.Marshal(creationRecoveryInputs{Runtime: json.RawMessage(`{}`), Scopes: scopes})
		require.NoError(t, err)
		key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tabID}
		require.NoError(t, svc.Queries.InsertTabCreation(t.Context(), db.InsertTabCreationParams{
			UserID: key.UserID, WorkerID: key.WorkerID, TabID: key.TabID,
			TabType: int64(leapmuxv1.TabType_TAB_TYPE_BROWSER), RequestHash: hash,
			RequestPayload: requestPayload, PublicationPayload: publicationPayload,
			RuntimePayload: runtime, PublicationResult: []byte{}, State: creationPending,
		}))
		require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: request.Payload}))
		return key
	}

	t.Run("refuses pending browser creation with only browser:read", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		key := seed(t, svc, "b-read-only", "", []leapmuxv1.Scope{
			leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE,
			leapmuxv1.Scope_SCOPE_BROWSER_READ,
		})
		err := svc.ResolvePendingTabCreations(t.Context())
		require.Error(t, err)
		row, getErr := svc.Queries.GetTabCreation(t.Context(), key)
		require.NoError(t, getErr)
		assert.Equal(t, creationPending, row.State)
	})

	t.Run("refuses pending routed browser creation without tunnel:open", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		key := seed(t, svc, "b-routed-no-tunnel", "worker-net", []leapmuxv1.Scope{
			leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE,
			leapmuxv1.Scope_SCOPE_BROWSER_READ,
			leapmuxv1.Scope_SCOPE_BROWSER_WRITE,
		})
		err := svc.ResolvePendingTabCreations(t.Context())
		require.Error(t, err)
		row, getErr := svc.Queries.GetTabCreation(t.Context(), key)
		require.NoError(t, getErr)
		assert.Equal(t, creationPending, row.State)
	})

	t.Run("resumes pending routed browser creation with browser:write and tunnel:open", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		key := seed(t, svc, "b-routed-ok", "worker-net", []leapmuxv1.Scope{
			leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE,
			leapmuxv1.Scope_SCOPE_BROWSER_READ,
			leapmuxv1.Scope_SCOPE_BROWSER_WRITE,
			leapmuxv1.Scope_SCOPE_TUNNEL_OPEN,
		})
		require.NoError(t, svc.ResolvePendingTabCreations(t.Context()))
		row, getErr := svc.Queries.GetTabCreation(t.Context(), key)
		require.NoError(t, getErr)
		assert.Equal(t, creationCommitted, row.State)
	})
}

func TestCloseBrowserTab_RechecksUnderLockAfterRetirementCheck(t *testing.T) {
	t.Parallel()

	t.Run("aborts when user takes control during CheckTabRetirement", func(t *testing.T) {
		t.Parallel()
		svc, d, fake := setupBrowserService(t)
		const tabID = "b-toctou-ctrl"
		registerStoredBrowserTab(t, svc, tabID, "agent-tab")
		session := openBrowserSession(t, d, fake, tabID)
		require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, session.Controller())

		svc.CheckTabRetirement = func(_ context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
			session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
			return tabs, nil
		}

		// The handler's check passed, so the Worker accepted the close, and
		// the recheck under the lock refuses it in the outcome.
		outcome := closeBrowserTabAndWait(t, svc, d, browserAgentCaller("agent-tab"), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		requireBrowserCloseRefusedAfterReply(t, outcome, "the user controls this browser tab")
		_, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
		require.NoError(t, err, "payload row must remain intact when close is refused")
		assert.Same(t, session, fake.session(tabID), "browser session must remain open")
		closed, _ := fake.calls()
		assert.Empty(t, closed)
	})

	t.Run("aborts when workspace is archived during CheckTabRetirement", func(t *testing.T) {
		t.Parallel()
		svc, d, fake := setupBrowserService(t)
		const tabID = "b-toctou-arch"
		registerStoredBrowserTab(t, svc, tabID, "")
		session := openBrowserSession(t, d, fake, tabID)
		tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}

		svc.CheckTabRetirement = func(ctx context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
			_, err := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
				testTabOwner, []*leapmuxv1.TabIdent{tab})
			require.NoError(t, err)
			return tabs, nil
		}

		outcome := closeBrowserTabAndWait(t, svc, d, browserUserCaller(), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		requireBrowserCloseRefusedAfterReply(t, outcome, "archived workspace")
		_, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
		require.NoError(t, err, "payload row must remain intact when close is refused")
		assert.Same(t, session, fake.session(tabID), "browser session must remain open")
		closed, _ := fake.calls()
		assert.Empty(t, closed)
	})
}

func TestCancelBrowserCreation_ChecksBeforeCallingHubAndFencesMutations(t *testing.T) {
	t.Parallel()

	t.Run("refuses before calling Hub when user already took control", func(t *testing.T) {
		t.Parallel()
		svc, d, fake := setupBrowserService(t)
		const tabID = "b-cancel-before-hub-ctrl"
		key := seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
		registerStoredBrowserTab(t, svc, tabID, "agent-tab")
		session := openBrowserSession(t, d, fake, tabID)
		session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)

		hubCalled := false
		svc.CancelTabPublication = func(_ context.Context, _ *leapmuxv1.TabPublication, _ leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			hubCalled = true
			return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
		}

		w := callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		requireBrowserCode(t, w, codes.FailedPrecondition, "the user controls this browser tab")
		assert.False(t, hubCalled, "refused browser close must not call Hub CancelTabPublication")
		row, err := svc.Queries.GetTabCreation(t.Context(), key)
		require.NoError(t, err)
		assert.Equal(t, creationPending, row.State, "refused cancellation must leave creation pending")
		_, err = svc.TabPayloads.Get(t.Context(), "user-1", tabID)
		require.NoError(t, err, "payload row must remain intact")
		assert.Same(t, session, fake.session(tabID))
	})

	t.Run("refuses before calling Hub when workspace is already archived", func(t *testing.T) {
		t.Parallel()
		svc, d, fake := setupBrowserService(t)
		const tabID = "b-cancel-before-hub-arch"
		key := seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
		registerStoredBrowserTab(t, svc, tabID, "agent-tab")
		session := openBrowserSession(t, d, fake, tabID)
		tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}
		_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
			testTabOwner, []*leapmuxv1.TabIdent{tab})
		require.NoError(t, err)

		hubCalled := false
		svc.CancelTabPublication = func(_ context.Context, _ *leapmuxv1.TabPublication, _ leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			hubCalled = true
			return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
		}

		w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		requireBrowserCode(t, w, codes.FailedPrecondition, "archived workspace")
		assert.False(t, hubCalled, "archived browser close must not call Hub CancelTabPublication")
		row, err := svc.Queries.GetTabCreation(t.Context(), key)
		require.NoError(t, err)
		assert.Equal(t, creationPending, row.State, "refused cancellation must leave creation pending")
		_, err = svc.TabPayloads.Get(t.Context(), "user-1", tabID)
		require.NoError(t, err, "payload row must remain intact")
		assert.Same(t, session, fake.session(tabID))
	})

	t.Run("releases closing fence when Hub refuses cancellation as hosted", func(t *testing.T) {
		t.Parallel()
		svc, d, fake := setupBrowserService(t)
		const tabID = "b-cancel-hub-hosted"
		seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
		registerStoredBrowserTab(t, svc, tabID, "agent-tab")
		openBrowserSession(t, d, fake, tabID)

		svc.CancelTabPublication = func(_ context.Context, _ *leapmuxv1.TabPublication, _ leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_HOSTED, nil
		}

		// The Worker accepted the close before it asked the Hub, so the Hub's
		// refusal arrives in the outcome.
		outcome := closeBrowserTabAndWait(t, svc, d, browserAgentCaller("agent-tab"), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		assert.Equal(t, teardownFailed, outcome.GetTeardownState())
		assert.Equal(t, "The Worker could not stop the tab's startup", outcome.GetFailureMessage())

		// After Hub refuses cancellation, user takeover must succeed again.
		takeover := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
			&leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER})
		requireBrowserAllowed(t, takeover, "closing fence must clear after Hub refuses cancellation")
	})
}

func registerStoredBrowserTab(t *testing.T, svc *Service, tabID, owner string) {
	t.Helper()
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: browserTabPayload("http://localhost:5173/", owner, "")}))
}

func closeBrowserRequest(tabID string, tabType leapmuxv1.TabType) *leapmuxv1.CloseTabRequest {
	return &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID}}
}

// closeBrowserTabAndWait closes one tab as caller through the real CloseTab
// RPC. CloseTab replies before the close ends, so the helper requires that the
// Worker accepted the request, and waits for the outcome of the close.
func closeBrowserTabAndWait(t *testing.T, svc *Service, d testRPCDispatcher, caller channel.Caller, req *leapmuxv1.CloseTabRequest) *leapmuxv1.TabCloseOutcome {
	t.Helper()
	return startCloseAs(t, d, t.Context(), caller, req).wait(t, svc)
}

// requireBrowserCloseRefusedAfterReply requires the outcome of a BROWSER close
// that the Worker accepted and then refused under the tab's lock, because the
// tab changed after the reply. The refusal arrives in the outcome, not as an
// RPC error.
func requireBrowserCloseRefusedAfterReply(t *testing.T, outcome *leapmuxv1.TabCloseOutcome, contains string) {
	t.Helper()
	assert.Equal(t, teardownFailed, outcome.GetTeardownState())
	assert.Equal(t, "Failed to close browser tab", outcome.GetFailureMessage())
	assert.Contains(t, outcome.GetFailureDetail(), contains)
}

var refusedBrowserCloseIDs = []string{"..", "../..", "a/../b", "/abs", "", strings.Repeat("x", tabcreation.MaxTabIDBytes+1), `a\b`, "a b", "."}

func TestCloseBrowserTab_RefusesAnInvalidTabID(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	svc.DataDir = t.TempDir()
	keep := seedTabDirs(t, svc.DataDir, "kept-tab")
	other := filepath.Join(svc.DataDir, "other")
	require.NoError(t, os.Mkdir(other, 0o700))
	for _, id := range refusedBrowserCloseIDs {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(id, leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
		requireRejection(t, w, codes.InvalidArgument)
	}
	closed, _ := fake.calls()
	assert.Empty(t, closed, "an invalid id reaches no session")
	for _, dir := range append(keep, other) {
		assert.DirExists(t, dir)
	}
}

func TestCloseBrowserTab_AnAgentCanCloseAgentControlledTabs(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	registerStoredBrowserTab(t, svc, "b-other", "other-agent")
	registerStoredBrowserTab(t, svc, "b-user", "")
	registerStoredBrowserTab(t, svc, "b-mine", "agent-tab")

	for _, tc := range []struct {
		tabID   string
		tabType leapmuxv1.TabType
	}{
		{"b-user", leapmuxv1.TabType_TAB_TYPE_BROWSER},
		{"b-user", leapmuxv1.TabType_TAB_TYPE_IMAGE},
	} {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tc.tabID, tc.tabType), w)
		rejection := requireRejection(t, w, codes.FailedPrecondition)
		assert.Equal(t, "the user controls this browser tab", rejection.message, "the refusal reads the stored kind, not %s", tc.tabType)
		_, err := svc.TabPayloads.Get(t.Context(), "user-1", tc.tabID)
		require.NoError(t, err, "a refused close keeps the tab")
	}
	// A quake terminal owns nothing, not even a tab that the user opened.
	w := newTestWriter()
	dispatchBrowserCaller(d, browserQuakeCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-user", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireRejection(t, w, codes.FailedPrecondition)

	closeBrowserTabAndWait(t, svc, d, browserAgentCaller("agent-tab"), closeBrowserRequest("b-mine", leapmuxv1.TabType_TAB_TYPE_BROWSER))
	closeBrowserTabAndWait(t, svc, d, browserAgentCaller("agent-tab"), closeBrowserRequest("b-other", leapmuxv1.TabType_TAB_TYPE_BROWSER))
	closed, rowGone := fake.calls()
	assert.Equal(t, []string{"user-1/b-mine", "user-1/b-other"}, closed)
	assert.Equal(t, []bool{true, true}, rowGone, "the session closes after the close committed")

	// A retried close of a tab whose row is gone stays idempotent.
	closeBrowserTabAndWait(t, svc, d, browserAgentCaller("agent-tab"), closeBrowserRequest("b-mine", leapmuxv1.TabType_TAB_TYPE_BROWSER))
}

func TestCloseBrowserTab_ConvergenceAndANilManager(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	registerStoredBrowserTab(t, svc, "b-converge", "")
	svc.closePayloadTabCommon("user-1", "b-converge", leapmuxv1.TabType_TAB_TYPE_BROWSER, worktreeCloseChoice{})
	closed, rowGone := fake.calls()
	assert.Equal(t, []string{"user-1/b-converge"}, closed)
	assert.Equal(t, []bool{true}, rowGone)

	svc.Browsers = nil
	registerStoredBrowserTab(t, svc, "b-nil", "")
	closeBrowserTabAndWait(t, svc, d, browserUserCaller(), closeBrowserRequest("b-nil", leapmuxv1.TabType_TAB_TYPE_BROWSER))
}

func seedPendingBrowserCreation(t *testing.T, svc *Service, tabID, owner string) db.GetTabCreationParams {
	t.Helper()
	request := registerBrowserRequest(tabID, browserTabPayload("http://localhost:5173/pending", owner, ""))
	request.Payload.WorkingDir = t.TempDir()
	requestPayload, err := proto.Marshal(request)
	require.NoError(t, err)
	publicationPayload, err := proto.Marshal(&leapmuxv1.TabPublication{Creation: request.Creation, TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER})
	require.NoError(t, err)
	hash, err := tabcreation.Fingerprint(request)
	require.NoError(t, err)
	runtime, err := json.Marshal(creationRecoveryInputs{Runtime: json.RawMessage(`{}`), Unscoped: true})
	require.NoError(t, err)
	key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tabID}
	require.NoError(t, svc.Queries.InsertTabCreation(t.Context(), db.InsertTabCreationParams{UserID: key.UserID, WorkerID: key.WorkerID, TabID: key.TabID, TabType: int64(leapmuxv1.TabType_TAB_TYPE_BROWSER), RequestHash: hash, RequestPayload: requestPayload, PublicationPayload: publicationPayload, RuntimePayload: runtime, PublicationResult: []byte{}, State: creationPending}))
	return key
}

func TestInspectBrowserClose_FollowsTheController(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	registerStoredBrowserTab(t, svc, "b-other", "other-agent")
	registerStoredBrowserTab(t, svc, "b-user", "")
	registerStoredBrowserTab(t, svc, "b-mine", "agent-tab")
	check := func(caller channel.Caller, tabIDs ...string) *testResponseWriter {
		w := newTestWriter()
		dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, &leapmuxv1.CheckBrowserCloseRequest{TabIds: tabIDs}, w)
		return w
	}

	requireNoRejection(t, check(browserAgentCaller("agent-tab"), "b-other"))
	requireRejection(t, check(browserQuakeCaller(), "b-user"), codes.FailedPrecondition)
	requireNoRejection(t, check(browserAgentCaller("agent-tab"), "b-mine", "b-other"))
	requireRejection(t, check(browserAgentCaller("agent-tab"), "b-mine", "b-user"), codes.FailedPrecondition)
	requireNoRejection(t, check(browserAgentCaller("agent-tab"), "b-mine"))
	requireNoRejection(t, check(browserUserCaller(), "b-other"))
	requireNoRejection(t, check(browserUserCaller(), "b-mine", "b-other", "b-user"))
}

func TestArchivableTabTypeAcceptsBrowser(t *testing.T) {
	t.Parallel()
	assert.True(t, archivableTabType(leapmuxv1.TabType_TAB_TYPE_BROWSER))
}

func TestTabTypeReadScopeOfBrowser(t *testing.T) {
	t.Parallel()
	scope, governed := tabTypeReadScope(leapmuxv1.TabType_TAB_TYPE_BROWSER)
	assert.True(t, governed)
	assert.Equal(t, leapmuxv1.Scope_SCOPE_BROWSER_READ, scope)
}

// payloadEvents records the TabPayloadRegistered events of BROWSER and COMPUTER tabs
// that the service publishes after the subscription starts.
type payloadEvents struct {
	svc      *Service
	done     <-chan struct{}
	mu       sync.Mutex
	events   []*leapmuxv1.TabPayloadRegistered
	barriers map[string]chan struct{}
	seq      int
}

func recordPayloadEvents(t *testing.T, svc *Service) *payloadEvents {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan struct{})
	r := &payloadEvents{
		svc:      svc,
		done:     done,
		barriers: make(map[string]chan struct{}),
	}
	go func() {
		defer close(done)
		var once sync.Once
		_ = svc.PrivateEvents.SnapshotAndSubscribe(ctx, userid.MustNew("user-1"), PrivateSubscribeOptions{},
			func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				once.Do(func() { close(ready) })
				return PrivateSnapshotResult{}, nil
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if registered := evt.GetStateUpdate().GetTabPayloadRegistered(); registered.GetPayload().GetBrowser() != nil || registered.GetPayload().GetComputer() != nil {
					r.mu.Lock()
					r.events = append(r.events, registered)
					r.mu.Unlock()
				}
				if reveal := evt.GetCommand().GetTabRevealCommand(); reveal != nil {
					r.mu.Lock()
					if ch, ok := r.barriers[reveal.GetTabId()]; ok {
						delete(r.barriers, reveal.GetTabId())
						close(ch)
					}
					r.mu.Unlock()
				}
				return nil
			})
	}()
	<-ready
	t.Cleanup(func() { cancel(); <-done })
	return r
}

// flush publishes a command barrier and waits for the subscriber to observe it.
// Because PrivateEventsBus flushes pending state updates before FIFO commands,
// every TabPayloadRegistered published before flush is recorded in r.events
// before flush returns, preventing coalescing with later writes to the same tab.
func (r *payloadEvents) flush(t *testing.T) {
	t.Helper()
	r.mu.Lock()
	r.seq++
	marker := fmt.Sprintf("__payload_events_barrier_%d__", r.seq)
	ch := make(chan struct{})
	r.barriers[marker] = ch
	r.mu.Unlock()
	r.svc.PrivateEvents.PublishTabRevealCommand(userid.MustNew("user-1"), leapmuxv1.TabType_TAB_TYPE_AGENT, marker)
	select {
	case <-ch:
	case <-r.done:
		t.Fatalf("payload events subscriber stopped before barrier %s", marker)
	case <-testutil.WallClockContext(t).Done():
		t.Fatalf("timed out waiting for payload events barrier %s", marker)
	}
}

func (r *payloadEvents) forTab(tabID string) []*leapmuxv1.TabPayloadRegistered {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*leapmuxv1.TabPayloadRegistered
	for _, e := range r.events {
		if e.GetTabId() == tabID {
			out = append(out, e)
		}
	}
	return out
}

func storedBrowserPayload(t *testing.T, svc *Service, tabID string) *leapmuxv1.BrowserTabPayload {
	t.Helper()
	payload, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
	require.NoError(t, err)
	return payload.GetBrowser()
}

// openBrowserSession registers a tab's session the way a viewer or a command
// does, and returns the fake's session.
func openBrowserSession(t *testing.T, d *testServiceDispatcher, fake *fakeBrowserManager, tabID string) *fakeBrowserSession {
	t.Helper()
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, tabID))
	require.Zero(t, browserAnswerError(w).code, browserAnswerError(w).message)
	session := fake.session(tabID)
	require.NotNil(t, session)
	return session
}

func TestBrowserTabURLRewriteIsDebounced(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	registerStoredBrowserTab(t, svc, "b-nav", "")
	events := recordPayloadEvents(t, svc)
	session := openBrowserSession(t, d, fake, "b-nav")

	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/1", svc.BrowserSessionChanged)
	call := debounce.MustWait(ctx)
	assert.Equal(t, browserPageRewriteDebounce, call.Duration)
	call.MustRelease(ctx)
	for i := 2; i <= 5; i++ {
		session.navigate(fmt.Sprintf("http://localhost:5173/%d", i), svc.BrowserSessionChanged)
	}
	clock.Advance(browserPageRewriteDebounce - time.Millisecond).MustWait(ctx)
	assert.Equal(t, "http://localhost:5173/", storedBrowserPayload(t, svc, "b-nav").GetUrl(), "nothing is written inside the debounce")
	clock.Advance(time.Millisecond).MustWait(ctx)
	assert.Equal(t, "http://localhost:5173/5", storedBrowserPayload(t, svc, "b-nav").GetUrl())
	eventuallyTrue(t, "the event", func() bool { return len(events.forTab("b-nav")) == 1 })
	assert.Equal(t, "http://localhost:5173/5", events.forTab("b-nav")[0].GetPayload().GetBrowser().GetUrl(), "five navigations, one rewrite")

	// A URL that the URL rule refuses stays out of the row.
	session.navigate("chrome://settings", svc.BrowserSessionChanged)
	assert.Equal(t, "http://localhost:5173/5", storedBrowserPayload(t, svc, "b-nav").GetUrl())
}

func TestBrowserTabPublishesATitleChangeAtTheSameURL(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	registerStoredBrowserTab(t, svc, "b-title", "")
	events := recordPayloadEvents(t, svc)
	session := openBrowserSession(t, d, fake, "b-title")
	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()

	session.mu.Lock()
	session.state.Pages[0].Title = "Billing settings"
	session.mu.Unlock()
	go svc.BrowserSessionChanged("b-title")
	debounce.MustWait(ctx).MustRelease(ctx)
	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)

	stored := storedBrowserPayload(t, svc, "b-title")
	assert.Equal(t, "Billing settings", stored.GetTitle())
	assert.Equal(t, "http://localhost:5173/", stored.GetUrl())
	eventuallyTrue(t, "the private title event", func() bool { return len(events.forTab("b-title")) == 1 })
	assert.Equal(t, "Billing settings", events.forTab("b-title")[0].GetPayload().GetBrowser().GetTitle())
}

func TestBrowserTabRewriteKeepsAReturnNavigationDuringTheWrite(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	const tabID = "b-return"
	registerStoredBrowserTab(t, svc, tabID, "")
	session := openBrowserSession(t, d, fake, tabID)
	firstURL := session.URL()
	const awayURL = "http://localhost:5173/away"
	session.mu.Lock()
	session.state.Pages[0].Title = ""
	session.mu.Unlock()
	session.navigate(awayURL, svc.BrowserSessionChanged)
	returnToFirstPage := sync.OnceFunc(func() { session.navigate(firstURL, svc.BrowserSessionChanged) })
	session.afterTabPageSample = func(sample browser.TabPageMetadata) {
		if sample.URL == awayURL {
			returnToFirstPage()
		}
	}

	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)
	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)
	assert.Equal(t, firstURL, session.URL())
	assert.Equal(t, firstURL, storedBrowserPayload(t, svc, tabID).GetUrl())
}

func TestBrowserTabBindRewritesAtOnceAndKeepsTheURL(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "agent-x", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))
	registerStoredBrowserTab(t, svc, "b-bind", "")
	events := recordPayloadEvents(t, svc)
	session := openBrowserSession(t, d, fake, "b-bind")

	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/moved", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)

	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: "b-bind", AgentId: "agent-x"})
	require.Zero(t, browserAnswerError(w).code, browserAnswerError(w).message)
	stored := storedBrowserPayload(t, svc, "b-bind")
	assert.Equal(t, "agent-x", stored.GetBoundAgentId(), "a binding is written at once")
	assert.EqualValues(t, 2, stored.GetRevision())
	eventuallyTrue(t, "the binding's event", func() bool { return len(events.forTab("b-bind")) == 1 })

	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)
	stored = storedBrowserPayload(t, svc, "b-bind")
	assert.Equal(t, "http://localhost:5173/moved", stored.GetUrl())
	assert.Equal(t, "agent-x", stored.GetBoundAgentId(), "the URL rewrite keeps the binding")
	assert.EqualValues(t, 3, stored.GetRevision())

	// An agent of another Worker of the user: this Worker cannot read its
	// tabs, so a well-formed id binds.
	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: "b-bind", AgentId: "agent-on-another-worker"})
	require.Zero(t, browserAnswerError(w).code, browserAnswerError(w).message)
	assert.Equal(t, "agent-on-another-worker", storedBrowserPayload(t, svc, "b-bind").GetBoundAgentId())

	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: "b-bind", AgentId: "../x"})
	requireBrowserCode(t, w, codes.InvalidArgument, "agent_id is not a tab id")
	_, err := svc.Queries.CloseAgent(t.Context(), "agent-x")
	require.NoError(t, err)
	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: "b-bind", AgentId: "agent-x"})
	requireBrowserCode(t, w, codes.InvalidArgument, "agent_id identifies a closed agent tab of this Worker")
	assert.Equal(t, "agent-on-another-worker", storedBrowserPayload(t, svc, "b-bind").GetBoundAgentId(), "a refused binding changes nothing")

	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: "b-bind"})
	require.Zero(t, browserAnswerError(w).code)
	assert.Empty(t, storedBrowserPayload(t, svc, "b-bind").GetBoundAgentId(), "an empty agent clears the binding")
}

func TestBrowserTabCloseInsideTheDebounceWritesNothing(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	registerStoredBrowserTab(t, svc, "b-close", "")
	events := recordPayloadEvents(t, svc)
	session := openBrowserSession(t, d, fake, "b-close")
	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/late", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)

	closeBrowserTabAndWait(t, svc, d, browserUserCaller(), closeBrowserRequest("b-close", leapmuxv1.TabType_TAB_TYPE_BROWSER))
	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", "b-close")
	require.ErrorIs(t, err, ErrTabPayloadNotFound, "no row comes back after the close")
	events.flush(t)
	assert.Empty(t, events.forTab("b-close"), "no TabPayloadRegistered after the close")
}

func TestBrowserTabShutdownWritesThePendingRewrite(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	registerStoredBrowserTab(t, svc, "b-down", "")
	session := openBrowserSession(t, d, fake, "b-down")
	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/before-shutdown", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)
	svc.stopBrowserPageRewrites()
	assert.Equal(t, "http://localhost:5173/before-shutdown", storedBrowserPayload(t, svc, "b-down").GetUrl())
}

func TestBrowserTabArchiveSuspendsItsSession(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-archive", "")
	session := openBrowserSession(t, d, fake, "b-archive")
	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-archive"}})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, session.State().GetStatus())
	_, err = svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-archive"}})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, session.State().GetStatus(), "an unarchive leaves it suspended until used")
	fake.mu.Lock()
	assert.Equal(t, []string{"b-archive"}, fake.suspended)
	fake.mu.Unlock()
}

// seedTabDirs makes each per-tab directory of a tab, with a file inside.
func seedTabDirs(t *testing.T, dataDir, tabID string) []string {
	t.Helper()
	var dirs []string
	for _, kind := range browser.TabDirKinds {
		dir, err := browser.TabDir(dataDir, kind, tabID)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "1"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "1", "file"), []byte("x"), 0o600))
		dirs = append(dirs, dir)
	}
	return dirs
}

func TestBrowserTabCloseRemovesItsDirectories(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	for _, withSession := range []bool{false, true} {
		tabID := fmt.Sprintf("b-dirs-%t", withSession)
		registerStoredBrowserTab(t, svc, tabID, "")
		dirs := seedTabDirs(t, svc.DataDir, tabID)
		if withSession {
			openBrowserSession(t, d, fake, tabID)
		}
		closeBrowserTabAndWait(t, svc, d, browserUserCaller(), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		for _, dir := range dirs {
			assert.NoDirExists(t, dir, "with a session: %t", withSession)
		}
	}
	closed, _ := fake.calls()
	assert.Equal(t, []string{"user-1/b-dirs-false", "user-1/b-dirs-true"}, closed)
}

func TestBrowserTabCloseOfARefusedIDRemovesNothing(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	keep := seedTabDirs(t, svc.DataDir, "kept-tab")
	other := filepath.Join(svc.DataDir, "other")
	require.NoError(t, os.MkdirAll(other, 0o700))
	for _, id := range refusedBrowserCloseIDs {
		unlock := svc.browserTabs.lock(id)
		svc.browserTabClosed(userid.MustNew("user-1"), id)
		unlock()
	}
	for _, dir := range append(keep, other, filepath.Join(svc.DataDir, "browser")) {
		assert.DirExists(t, dir)
	}
}

// The lock of a tab admits one holder at a time, never blocks another tab,
// and leaves no entry behind once every holder released it.
func TestBrowserTabStateLockSerializesEachTabAndForgetsIt(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	b := newBrowserTabState()

	held := b.lock("b-0")
	other := make(chan struct{})
	go func() {
		b.lock("b-1")()
		close(other)
	}()
	select {
	case <-other:
	case <-ctx.Done():
		t.Fatal("the lock of one tab blocked another tab")
	}
	held()

	var holders [2]atomic.Int32
	var overlapped atomic.Bool
	var callers sync.WaitGroup
	for i := range 64 {
		tab := i % 2
		callers.Go(func() {
			unlock := b.lock(fmt.Sprintf("b-%d", tab))
			if holders[tab].Add(1) > 1 {
				overlapped.Store(true)
			}
			runtime.Gosched()
			holders[tab].Add(-1)
			unlock()
		})
	}
	callers.Wait()
	assert.False(t, overlapped.Load(), "two holders of one tab's lock at once")
	b.mu.Lock()
	defer b.mu.Unlock()
	assert.Empty(t, b.locks, "a released lock leaves no entry")
}

// An agent can cancel a pending agent-controlled BROWSER creation, and the
// user can cancel any pending BROWSER creation. Completed cancellations clear
// the stored request and runtime payloads.
func TestCancelBrowserCreation_TheAgentAndUserCanCancel(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	for _, tc := range []struct {
		tabID  string
		caller channel.Caller
	}{
		{"b-own", browserAgentCaller("agent-tab")},
		{"b-users", browserUserCaller()},
	} {
		key := seedPendingBrowserCreation(t, svc, tc.tabID, "agent-tab")
		registerStoredBrowserTab(t, svc, tc.tabID, "agent-tab")
		first := closeBrowserTabAndWait(t, svc, d, tc.caller, closeBrowserRequest(tc.tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		row, err := svc.Queries.GetTabCreation(t.Context(), key)
		require.NoError(t, err)
		assert.Equal(t, creationCanceled, row.State, tc.tabID)

		replayed := closeBrowserTabAndWait(t, svc, d, browserAgentCaller("agent-tab"), closeBrowserRequest(tc.tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		assert.True(t, proto.Equal(first, replayed), "a repeated close replays the recorded outcome: %v, %v", first, replayed)

		assert.Empty(t, row.RequestPayload)
		assert.Empty(t, row.RuntimePayload)
	}

	closed, rowGone := fake.calls()
	assert.Equal(t, []string{"user-1/b-own", "user-1/b-users"}, closed)
	assert.Equal(t, []bool{true, true}, rowGone)
}

// A close of a BROWSER tab whose row is already gone, as after an earlier
// close that failed midway, still closes the session and removes the tab's
// directories.
func TestCloseBrowserTab_ARetriedCloseReleasesWhatTheTabHeld(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	opened := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		registerBrowserRequest("b-retry", browserTabPayload("http://localhost:5173/", "", "")), opened)
	requireNoRejection(t, opened)
	dirs := seedTabDirs(t, svc.DataDir, "b-retry")
	openBrowserSession(t, d, fake, "b-retry")
	require.NoError(t, svc.TabPayloads.RevokeRow(t.Context(), "user-1", "b-retry"))

	closeBrowserTabAndWait(t, svc, d, browserUserCaller(), closeBrowserRequest("b-retry", leapmuxv1.TabType_TAB_TYPE_BROWSER))
	closed, _ := fake.calls()
	assert.Equal(t, []string{"user-1/b-retry"}, closed)
	for _, dir := range dirs {
		assert.NoDirExists(t, dir)
	}
	_, registered := fake.Registered("b-retry")
	assert.False(t, registered)
}

// A pending rewrite reads the session's URL when it runs: a URL that the URL
// rule refuses by then stays out of the row, and nothing is published.
func TestBrowserTabURLRewriteSkipsAURLThatTheRuleRefuses(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	registerStoredBrowserTab(t, svc, "b-refused", "")
	events := recordPayloadEvents(t, svc)
	session := openBrowserSession(t, d, fake, "b-refused")

	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/allowed", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)
	session.navigate("chrome://settings", svc.BrowserSessionChanged)
	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)

	assert.Equal(t, "http://localhost:5173/", storedBrowserPayload(t, svc, "b-refused").GetUrl())
	events.flush(t)
	assert.Empty(t, events.forTab("b-refused"))
	// The next allowed URL schedules a rewrite again.
	go session.navigate("http://localhost:5173/next", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)
	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)
	assert.Equal(t, "http://localhost:5173/next", storedBrowserPayload(t, svc, "b-refused").GetUrl())
}

// The shutdown writes every pending rewrite before it stops the browser, and
// limits the browser's stop.
func TestBrowserShutdownWritesThePendingRewriteBeforeTheBrowserStops(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	registerStoredBrowserTab(t, svc, "b-shutdown", "")
	session := openBrowserSession(t, d, fake, "b-shutdown")
	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/last", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)

	// The browser stops on a goroutine of the shutdown, so the hook records
	// what it read and the test asserts it afterwards.
	var storedAtStop *leapmuxv1.TabPayload
	var readErr error
	fake.mu.Lock()
	fake.onShutdown = func() {
		storedAtStop, readErr = svc.TabPayloads.Get(context.Background(), "user-1", "b-shutdown")
		session.navigate("http://localhost:5173/during-shutdown", svc.BrowserSessionChanged)
		fake.mu.Lock()
		delete(fake.sessions, "b-shutdown")
		fake.mu.Unlock()
	}
	fake.mu.Unlock()
	d.CloseAdmission()
	svc.Shutdown()

	budgets := fake.shutdownBudgets()
	require.Len(t, budgets, 1)
	assert.Positive(t, budgets[0])
	assert.LessOrEqual(t, budgets[0], 10*time.Second)
	require.NoError(t, readErr)
	assert.Equal(t, "http://localhost:5173/last", storedAtStop.GetBrowser().GetUrl(), "the rewrite ran before the browser stopped")
	assert.Equal(t, "http://localhost:5173/during-shutdown", storedBrowserPayload(t, svc, "b-shutdown").GetUrl())
}

// CheckBrowserClose reads each tab's stored kind and refuses the whole batch
// when any tab is a user-controlled BROWSER tab or belongs to an archived
// workspace.
func TestCheckBrowserClose_ReadsTheStoredKindAndReportsArchivedReason(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	registerStoredBrowserTab(t, svc, "b-user", "")
	registerStoredBrowserTab(t, svc, "b-mine", "agent-tab")
	w := newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, &leapmuxv1.CheckBrowserCloseRequest{
		TabIds: []string{"b-mine", "b-user"},
	}, w)
	assert.Equal(t, "the user controls this browser tab", requireRejection(t, w, codes.FailedPrecondition).message)

	// Archived browser tab returns FailedPrecondition with RPC_ERROR_REASON_BROWSER_ARCHIVED.
	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-mine"}})
	require.NoError(t, err)
	wArchived := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, &leapmuxv1.CheckBrowserCloseRequest{
		TabIds: []string{"b-mine"},
	}, wArchived)
	requireRejection(t, wArchived, codes.FailedPrecondition)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, wArchived.errors[0].domain)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED, wArchived.errors[0].reason)
}

// Each tab kind has its own message for a close whose database write failed.
func TestDBCloseFailureMessageOfEveryTabType(t *testing.T) {
	t.Parallel()
	seen := map[string]leapmuxv1.TabType{}
	for ordinal := range leapmuxv1.TabType_name {
		kind := leapmuxv1.TabType(ordinal)
		message := dbCloseFailureMessage(kind)
		if kind == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			assert.Equal(t, "Failed to close tab", message)
			continue
		}
		assert.NotEqualf(t, "Failed to close tab", message, "%s has no message of its own", kind)
		previous, repeated := seen[message]
		assert.Falsef(t, repeated, "%s and %s share the message %q", kind, previous, message)
		seen[message] = kind
	}
	assert.Equal(t, "Failed to close browser tab", dbCloseFailureMessage(leapmuxv1.TabType_TAB_TYPE_BROWSER))
}

// A retry of a BROWSER creation whose tab was closed since then replays the
// creation and finds no tab: it is refused with Aborted and opens nothing.
func TestRegisterBrowserPayload_ARetryAfterTheCloseOpensNoTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	request := registerBrowserRequest("b-closed", browserTabPayload("http://localhost:5173/", "", ""))
	w := newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, request, w)
	requireNoRejection(t, w)
	closeBrowserTabAndWait(t, svc, d, browserAgentCaller("agent-tab"), closeBrowserRequest("b-closed", leapmuxv1.TabType_TAB_TYPE_BROWSER))

	w = newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, request, w)
	assert.Equal(t, "the Worker no longer has the tab's resource", requireRejection(t, w, codes.Aborted).message)
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", "b-closed")
	require.ErrorIs(t, err, ErrTabPayloadNotFound, "the retry restores no row")
	assert.Empty(t, fake.registrations())
}

// Closing a BROWSER tab needs browser:write, whether or not a creation of it
// is pending: a grant without it keeps the tab.
func TestCloseBrowserTab_NeedsBrowserWrite(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	registerStoredBrowserTab(t, svc, "b-stored", "agent-tab")
	pending := seedPendingBrowserCreation(t, svc, "b-pending", "agent-tab")
	noBrowser, err := authscope.New(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_FILE_READ, leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE)
	require.NoError(t, err)
	caller := channel.Caller{UserID: userid.MustNew("user-1"), Scopes: noBrowser, SourceTabID: "agent-tab"}

	for _, tc := range []struct {
		tabID   string
		tabType leapmuxv1.TabType
	}{
		{"b-pending", leapmuxv1.TabType_TAB_TYPE_BROWSER},
		{"b-stored", leapmuxv1.TabType_TAB_TYPE_BROWSER},
		{"b-stored", leapmuxv1.TabType_TAB_TYPE_FILE},
		{"b-stored", leapmuxv1.TabType_TAB_TYPE_IMAGE},
	} {
		w := newTestWriter()
		dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tc.tabID, tc.tabType), w)
		assert.Equal(t, authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_BROWSER_WRITE), requireRejection(t, w, codes.PermissionDenied).message, tc.tabType)
	}
	_, err = svc.TabPayloads.Get(t.Context(), "user-1", "b-stored")
	require.NoError(t, err, "a refused close keeps the tab")
	row, err := svc.Queries.GetTabCreation(t.Context(), pending)
	require.NoError(t, err)
	assert.Equal(t, creationPending, row.State, "a refused close cancels nothing")
}

func TestCloseBrowserTabPreservesAnArchivedTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-archived-close"
	registerStoredBrowserTab(t, svc, tabID, "")
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}
	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		testTabOwner, []*leapmuxv1.TabIdent{tab})
	require.NoError(t, err)
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
		&leapmuxv1.CloseTabRequest{Tab: tab})
	requireBrowserCode(t, w, codes.FailedPrecondition, "archived workspace")
	_, err = svc.TabPayloads.Get(t.Context(), "user-1", tabID)
	require.NoError(t, err)
	closed, _ := fake.calls()
	assert.Empty(t, closed)
}

func TestCloseBrowserTabKeepsTheCreationLockUntilRetirement(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	const tabID = "b-close-while-creating"
	unlock := sync.OnceFunc(svc.browserTabs.lock(tabID))
	defer unlock()
	joined := make(chan *testResponseWriter, 1)
	go func() {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
		joined <- w
	}()
	waitForBrowserTabLockReferences(t, svc, tabID, 2)
	svc.creations.mu.Lock()
	creationLock := svc.creations.locks[creationKey{owner: "user-1", tabID: tabID}]
	svc.creations.mu.Unlock()
	if assert.NotNil(t, creationLock, "registration must wait while close uses the missing journal result") {
		if creationLock.mutex.TryLock() {
			creationLock.mutex.Unlock()
			t.Error("registration can acquire the creation lock before retirement")
		}
	}
	unlock()
	requireNoRejection(t, testutil.Receive(t, joined, "browser close to finish"))
}

func TestBrowserPendingCancellationRefusesNewCalls(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-closing-admission"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	key := seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	agent := browserAgentCaller("agent-tab")
	_, err = setCreationCancel(t.Context(), svc.Queries, row, keepWorktreeChoice, cancelUnpublished, true)
	require.NoError(t, err)
	svc.browserTabs.cancelUses(agent.UserID, tabID, errBrowserClosing, nil)
	for _, method := range []string{
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
	} {
		caller := agent
		if method == leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure {
			caller = browserUserCaller()
		}
		w := callBrowser(t, d, caller, method, browserRequest(method, tabID))
		requireBrowserCode(t, w, codes.FailedPrecondition, "the browser tab is closing")
	}
	assert.Empty(t, fake.registrations())
}

func TestBrowserTabIDReservationSurvivesRetirement(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	const tabID = "b-Id"
	const alias = "b-id"
	register := func(id string) *testResponseWriter {
		return callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
			registerBrowserRequest(id, browserTabPayload("", "", "")))
	}
	requireNoRejection(t, register(tabID))
	requireRejection(t, register(alias), codes.FailedPrecondition)
	requireNoBrowserTab(t, svc, alias)
	closeBrowserTabAndWait(t, svc, d, browserUserCaller(), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	requireRejection(t, register(alias), codes.FailedPrecondition)
	requireNoBrowserTab(t, svc, alias)
}

func TestBrowserCloseOfAnAbsentRowKeepsAnotherOwnersResources(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	const tabID = "b-owner-change"
	registerStoredBrowserTab(t, svc, tabID, "")
	session := openBrowserSession(t, d, fake, tabID)
	dirs := seedTabDirs(t, svc.DataDir, tabID)
	require.Equal(t, IdentityNewOwner, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-2"}))
	newOwner := channel.LocalAgentCaller(userid.MustNew("user-2"))
	closeBrowserTabAndWait(t, svc, d, newOwner, closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	assert.Same(t, session, fake.session(tabID))
	for _, dir := range dirs {
		assert.DirExists(t, dir)
	}
}

func TestBrowserSessionRequiresMatchingOwner(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("user-1")
	owned := newFakeBrowserSession(browser.SessionKey{TabID: "b-owned", UserID: owner})
	unowned := newFakeBrowserSession(browser.SessionKey{TabID: "b-unowned"})
	assert.True(t, browserSessionOwnedBy(owned, owner))
	assert.False(t, browserSessionOwnedBy(owned, userid.MustNew("user-2")))
	assert.False(t, browserSessionOwnedBy(owned, userid.UserID{}))
	assert.False(t, browserSessionOwnedBy(unowned, userid.UserID{}))
	assert.False(t, browserSessionOwnedBy(unowned, owner))
	assert.False(t, browserSessionOwnedBy(nil, owner))
}

func TestRegisterBrowserPayloadRefusesDisabledBrowserTabs(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.BrowserEnabled = false
	const tabID = "b-disabled"
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		registerBrowserRequest(tabID, browserTabPayload("", "", "")))
	requireBrowserCode(t, w, codes.FailedPrecondition, msgBrowsersDisabled)
	requireNoBrowserTab(t, svc, tabID)
	assert.Empty(t, fake.registrations())
}

func TestRegisterBrowserPayloadReplaysACommittedTabAfterBrowserDisable(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	const tabID = "b-disabled-replay"
	caller := browserAgentCaller("agent-tab")
	request := registerBrowserRequest(tabID, browserTabPayload("", "", ""))
	register := func(req *leapmuxv1.RegisterTabPayloadRequest) *testResponseWriter {
		return callBrowser(t, d, caller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, req)
	}
	first := register(request)
	requireNoRejection(t, first)
	svc.BrowserEnabled = false

	replay := register(request)
	requireNoRejection(t, replay)
	assert.Equal(t, first.responsesSnapshot()[0].GetPayload(), replay.responsesSnapshot()[0].GetPayload())
	requireBrowserCode(t, register(registerBrowserRequest("b-disabled-new", browserTabPayload("", "", ""))), codes.FailedPrecondition, msgBrowsersDisabled)
	requireNoBrowserTab(t, svc, "b-disabled-new")
}

// Missing sessions and sessions with unchanged page metadata schedule no
// rewrite. A Service with no browser manager ignores every change.
func TestBrowserSessionChangedSkipsUnchangedPageMetadata(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-same", "")
	session := openBrowserSession(t, d, fake, "b-same")
	session.mu.Lock()
	session.state.Pages[0].Title = ""
	session.mu.Unlock()
	pendingRewrites := func() int {
		svc.browserTabs.mu.Lock()
		defer svc.browserTabs.mu.Unlock()
		return len(svc.browserTabs.rewrites)
	}

	svc.BrowserSessionChanged("b-unregistered")
	svc.BrowserSessionChanged("b-same")
	assert.Zero(t, pendingRewrites(), "the session's URL and title match the stored values")

	svc.Browsers = nil
	svc.BrowserSessionChanged("b-same")
	assert.Zero(t, pendingRewrites())
}

func TestBrowserShutdownJoinsARewriteAlreadyWaitingForItsTab(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	const tabID = "b-shutdown-running"
	registerStoredBrowserTab(t, svc, tabID, "")
	session := openBrowserSession(t, d, fake, tabID)
	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/last", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)

	unlock := sync.OnceFunc(svc.browserTabs.lock(tabID))
	t.Cleanup(unlock)
	advance := clock.Advance(browserPageRewriteDebounce)
	waitForBrowserTabLockReferences(t, svc, tabID, 2)

	var storedAtStop *leapmuxv1.TabPayload
	var readErr error
	fake.mu.Lock()
	fake.onShutdown = func() {
		storedAtStop, readErr = svc.TabPayloads.Get(context.Background(), "user-1", tabID)
	}
	fake.mu.Unlock()

	d.CloseAdmission()
	done := make(chan struct{})
	go func() {
		svc.Shutdown()
		close(done)
	}()
	// Shutdown must either wait at the tab lock or incorrectly close the
	// browser while the rewrite still waits for it.
	eventuallyTrue(t, "shutdown to reach the Browser tab", func() bool {
		select {
		case <-done:
			return true
		default:
		}
		svc.browserTabs.mu.Lock()
		defer svc.browserTabs.mu.Unlock()
		return svc.browserTabs.locks[tabID].refs == 3
	})
	unlock()
	advance.MustWait(ctx)
	<-done
	require.NoError(t, readErr)
	assert.Equal(t, "http://localhost:5173/last", storedAtStop.GetBrowser().GetUrl())
}

func TestBrowserBindingAndURLRewriteWaitForTheSameTabLock(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	const tabID = "b-binding-concurrent"
	registerStoredBrowserTab(t, svc, tabID, "")
	session := openBrowserSession(t, d, fake, tabID)
	ctx := testutil.DeadlineContext(t)
	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/moved", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)

	unlock := sync.OnceFunc(svc.browserTabs.lock(tabID))
	t.Cleanup(unlock)
	binding := make(chan *testResponseWriter, 1)
	go func() {
		binding <- callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
			&leapmuxv1.BindBrowserTabRequest{TabId: tabID, AgentId: "agent-new"})
	}()
	waitForBrowserTabLockReferences(t, svc, tabID, 2)
	advance := clock.Advance(browserPageRewriteDebounce)
	waitForBrowserTabLockReferences(t, svc, tabID, 3)
	before := storedBrowserPayload(t, svc, tabID)
	assert.Empty(t, before.GetBoundAgentId())
	assert.Equal(t, "http://localhost:5173/", before.GetUrl())

	unlock()
	require.Zero(t, browserAnswerError(<-binding).code)
	advance.MustWait(ctx)
	after := storedBrowserPayload(t, svc, tabID)
	assert.Equal(t, "agent-new", after.GetBoundAgentId())
	assert.Equal(t, "http://localhost:5173/moved", after.GetUrl())
}

func TestOfflineDocumentTabCreation(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()

	direct := channel.NewCaller(svc.RegisteredBy(), mustScopes("worker:read workspace:write browser:read browser:write artifact:read artifact:write tunnel:open"))
	direct.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	regProc := leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	pubProc := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure

	// Publish HTML, SVG, Markdown, and a cross-owner HTML artifact for address-based tests.
	var htmlView, svgView, mdView, otherOwnerView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, d, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "off-html", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Widget Demo", Source: []byte("<!doctype html><h1>Demo</h1>"),
	}, &htmlView)
	callArtifactRPC(t, d, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "off-svg", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG,
		Title: "Vector Chart", Source: []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`),
	}, &svgView)
	callArtifactRPC(t, d, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "off-md", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		Title: "Plain Notes", Source: []byte("# hello"),
	}, &mdView)
	callArtifactRPC(t, d, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "off-html-other-owner", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Other Owner Doc", Source: []byte("<!doctype html><h1>Other</h1>"),
	}, &otherOwnerView)
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE artifact_families SET owner_user_id = ? WHERE id = ?", "other-user", otherOwnerView.GetRevision().GetRef().GetArtifactId())
	require.NoError(t, err)

	htmlAddr := testArtifactAddress(&htmlView)
	svgAddr := testArtifactAddress(&svgView)
	mdAddr := testArtifactAddress(&mdView)
	otherOwnerAddr := testArtifactAddress(&otherOwnerView)
	nonexistentAddr := &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "missing-artifact-id", RevisionId: "missing-revision-id"},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}},
	}

	inlineDoc := func(content []byte, mediaType, title string) *leapmuxv1.BrowserArtifactDocument {
		return &leapmuxv1.BrowserArtifactDocument{
			Source: &leapmuxv1.BrowserArtifactDocument_Inline{
				Inline: &leapmuxv1.InlineBrowserArtifactDocument{Content: content, MediaType: mediaType},
			},
			Title: title,
		}
	}
	addrDoc := func(addr *leapmuxv1.ArtifactAddress) *leapmuxv1.BrowserArtifactDocument {
		return &leapmuxv1.BrowserArtifactDocument{
			Source: &leapmuxv1.BrowserArtifactDocument_Address{Address: addr},
		}
	}

	// 1. Static validation rejections.
	for _, tc := range []struct {
		name     string
		caller   channel.Caller
		payload  *leapmuxv1.BrowserTabPayload
		wantCode codes.Code
	}{
		{
			name:   "initial_document without offline",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				InitialDocument: inlineDoc([]byte("<h1>x</h1>"), "text/html", ""),
			},
			wantCode: codes.InvalidArgument,
		},
		{
			name:   "initial_document with non-empty url",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				Url:             "http://localhost:5173/",
				Offline:         true,
				InitialDocument: inlineDoc([]byte("<h1>x</h1>"), "text/html", ""),
			},
			wantCode: codes.InvalidArgument,
		},
		{
			name:   "offline with network_worker_id",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				Url:             "about:blank",
				Offline:         true,
				NetworkWorkerId: "worker-other",
			},
			wantCode: codes.InvalidArgument,
		},
		{
			name:   "initial_document with no source",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: &leapmuxv1.BrowserArtifactDocument{Title: "Empty"},
			},
			wantCode: codes.InvalidArgument,
		},
		{
			name:   "initial_document inline with empty content",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: inlineDoc(nil, "text/html", ""),
			},
			wantCode: codes.InvalidArgument,
		},
		{
			name:   "inline content with disallowed media_type",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: inlineDoc([]byte("alert(1)"), "application/javascript", ""),
			},
			wantCode: codes.InvalidArgument,
		},
		{
			name:   "agent caller rejected for initial_document",
			caller: browserAgentCaller("agent-tab"),
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: inlineDoc([]byte("<h1>x</h1>"), "text/html", ""),
			},
			wantCode: codes.PermissionDenied,
		},
		{
			name: "relayed caller rejected for initial_document",
			caller: func() channel.Caller {
				c := direct
				c.RelayWorkerID = "worker-other"
				return c
			}(),
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: addrDoc(htmlAddr),
			},
			wantCode: codes.PermissionDenied,
		},
		{
			name: "missing SCOPE_ARTIFACT_READ for address",
			caller: func() channel.Caller {
				c := channel.NewCaller(svc.RegisteredBy(), mustScopes("worker:read browser:read browser:write"))
				c.ChannelLifetime = channel.NewChannelLifetime(t.Context())
				return c
			}(),
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: addrDoc(htmlAddr),
			},
			wantCode: codes.PermissionDenied,
		},
		{
			name:   "cross-owner artifact rejected",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: addrDoc(otherOwnerAddr),
			},
			wantCode: codes.NotFound,
		},
		{
			name:   "nonexistent artifact rejected",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: addrDoc(nonexistentAddr),
			},
			wantCode: codes.NotFound,
		},
		{
			name:   "non-HTML/SVG artifact kind rejected",
			caller: direct,
			payload: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: addrDoc(mdAddr),
			},
			wantCode: codes.InvalidArgument,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := registerBrowserRequest("b-off-bad-"+strings.ReplaceAll(tc.name, " ", "-"), &leapmuxv1.TabPayload{
				Kind: &leapmuxv1.TabPayload_Browser{Browser: tc.payload},
			})
			w := newTestWriter()
			dispatchBrowserCaller(d, tc.caller, regProc, req, w)
			requireRejection(t, w, tc.wantCode)
		})
	}

	// 2. Archived-workspace artifact rejected.
	seedUploadingAgent(t, svc, "arch-agent-off")
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 1 WHERE id = ?", "arch-agent-off")
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE artifact_revisions SET author_agent_id = ? WHERE id = ?", "arch-agent-off", htmlView.GetRevision().GetRef().GetRevisionId())
	require.NoError(t, err)
	w := newTestWriter()
	dispatchBrowserCaller(d, direct, regProc, registerBrowserRequest("b-off-arch", &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
			Offline:         true,
			InitialDocument: addrDoc(htmlAddr),
		}},
	}), w)
	requireRejection(t, w, codes.PermissionDenied)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE artifact_revisions SET author_agent_id = '' WHERE id = ?", htmlView.GetRevision().GetRef().GetRevisionId())
	require.NoError(t, err)

	// 3. WaitReady Unavailable error maps cleanly (not Internal).
	fake.waitReadyErr = browser.ErrShutdown
	w = newTestWriter()
	dispatchBrowserCaller(d, direct, regProc, registerBrowserRequest("b-off-wait", &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
			Offline:         true,
			InitialDocument: addrDoc(htmlAddr),
		}},
	}), w)
	requireRejection(t, w, codes.Unavailable)
	fake.waitReadyErr = nil

	// 3b. Empty DataDir rejected with Unavailable.
	t.Run("empty DataDir rejected", func(t *testing.T) {
		origDataDir := svc.DataDir
		svc.DataDir = ""
		t.Cleanup(func() { svc.DataDir = origDataDir })
		w := newTestWriter()
		dispatchBrowserCaller(d, direct, regProc, registerBrowserRequest("b-off-nodatadir", &leapmuxv1.TabPayload{
			Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
				Offline:         true,
				InitialDocument: addrDoc(htmlAddr),
			}},
		}), w)
		requireRejection(t, w, codes.Unavailable)
	})

	// 4. Happy path (address): persists canonical .doc.leapmux.invalid URL, offline=true, initial_document=nil, stages on disk, and CloseTab wipes dir.
	w = newTestWriter()
	dispatchBrowserCaller(d, direct, regProc, registerBrowserRequest("b-off-html", &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
			Offline:         true,
			InitialDocument: addrDoc(htmlAddr),
		}},
	}), w)
	requireNoRejection(t, w)
	stored := storedBrowserPayload(t, svc, "b-off-html")
	assert.True(t, stored.GetOffline())
	assert.Nil(t, stored.GetInitialDocument(), "initial_document must not be persisted into worker_tab_payloads")
	assert.True(t, strings.HasSuffix(stored.GetUrl(), browser.OfflineDocumentHostSuffix+"/"), stored.GetUrl())
	assert.Equal(t, "Widget Demo", stored.GetTitle())
	tabDocDir, err := browser.TabDir(svc.DataDir, browser.TabDirDocuments, "b-off-html")
	require.NoError(t, err)
	assert.DirExists(t, tabDocDir)

	// SessionKey constructed by resolveBrowserTabCore has Offline=true and non-nil Documents.
	_ = openBrowserSession(t, d, fake, "b-off-html")
	regs := fake.registrations()
	require.NotEmpty(t, regs)
	lastKey := regs[len(regs)-1]
	assert.True(t, lastKey.Offline)
	assert.NotNil(t, lastKey.Documents)

	// CloseTab removes <DataDir>/browser/documents/<tab_id>/.
	closeBrowserTabAndWait(t, svc, d, direct, closeBrowserRequest("b-off-html", leapmuxv1.TabType_TAB_TYPE_BROWSER))
	assert.NoDirExists(t, tabDocDir)

	// 4b. Happy path (SVG address): stages with media_type "image/svg+xml" and exact SVG body.
	w = newTestWriter()
	dispatchBrowserCaller(d, direct, regProc, registerBrowserRequest("b-off-svg", &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
			Offline:         true,
			InitialDocument: addrDoc(svgAddr),
		}},
	}), w)
	requireNoRejection(t, w)
	storedSVG := storedBrowserPayload(t, svc, "b-off-svg")
	assert.True(t, storedSVG.GetOffline())
	assert.Nil(t, storedSVG.GetInitialDocument())
	assert.Equal(t, "Vector Chart", storedSVG.GetTitle())
	svgDocID := strings.TrimSuffix(strings.TrimPrefix(storedSVG.GetUrl(), "http://"), browser.OfflineDocumentHostSuffix+"/")
	require.NotEmpty(t, svgDocID)
	svgTabDocDir, err := browser.TabDir(svc.DataDir, browser.TabDirDocuments, "b-off-svg")
	require.NoError(t, err)
	metaBytes, err := os.ReadFile(filepath.Join(svgTabDocDir, svgDocID, "meta.json"))
	require.NoError(t, err)
	var stagedMeta struct {
		MediaType string `json:"media_type"`
	}
	require.NoError(t, json.Unmarshal(metaBytes, &stagedMeta))
	assert.Equal(t, "image/svg+xml", stagedMeta.MediaType)
	bodyBytes, err := os.ReadFile(filepath.Join(svgTabDocDir, svgDocID, "index"))
	require.NoError(t, err)
	assert.Equal(t, `<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`, string(bodyBytes))

	// 5. Happy path (inline cross-Worker fallback): inline bytes never persisted in worker_tab_payloads.
	w = newTestWriter()
	dispatchBrowserCaller(d, direct, regProc, registerBrowserRequest("b-off-inline", &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
			Offline:         true,
			InitialDocument: inlineDoc([]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), "image/svg+xml", "Inline SVG"),
		}},
	}), w)
	requireNoRejection(t, w)
	storedInline := storedBrowserPayload(t, svc, "b-off-inline")
	assert.True(t, storedInline.GetOffline())
	assert.Nil(t, storedInline.GetInitialDocument())
	assert.Equal(t, "Inline SVG", storedInline.GetTitle())

	// 6. Rollback cleanup on DB error (duplicate tab ID): leaves no staged document directory behind.
	w = newTestWriter()
	dispatchBrowserCaller(d, direct, regProc, registerBrowserRequest("b-off-inline", &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
			Offline:         true,
			InitialDocument: inlineDoc([]byte("<h1>dup</h1>"), "text/html", ""),
		}},
	}), w)
	requireRejection(t, w, codes.FailedPrecondition)
	docsRoot := filepath.Join(svc.DataDir, "browser", string(browser.TabDirDocuments))
	entries, err := os.ReadDir(docsRoot)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasPrefix(e.Name(), "stage-"), "failed creation must clean up temp stage dir %s", e.Name())
	}

	// 7. Direct URL targeting the reserved offline document host is rejected
	// even when offline=true and initial_document is omitted.
	for _, offline := range []bool{false, true} {
		w = newTestWriter()
		dispatchBrowserCaller(d, direct, regProc, registerBrowserRequest(fmt.Sprintf("b-reserved-%v", offline), &leapmuxv1.TabPayload{
			Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
				Offline: offline,
				Url:     "https://forged.doc.leapmux.invalid/index.html",
			}},
		}), w)
		requireRejection(t, w, codes.InvalidArgument)
	}
}

func TestRegisterBrowserPayload_DisabledBrowsersReturnsBrowserDomain(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	svc.BrowserEnabled = false
	w := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		registerBrowserRequest("b-disabled-domain", browserTabPayload("", "", "")), w)
	requireBrowserCode(t, w, codes.FailedPrecondition, msgBrowsersDisabled)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, w.errors[0].domain)
}

func TestCancelBrowserCreation_BlocksControlTakeoverDuringHubCancel(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-cancel-no-split-brain"
	key := seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	session := openBrowserSession(t, d, fake, tabID)
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, session.Controller())

	entered, release := make(chan struct{}), make(chan struct{})
	svc.CancelTabPublication = func(_ context.Context, _ *leapmuxv1.TabPublication, _ leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		close(entered)
		<-release
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}

	closing := startCloseAs(t, d, t.Context(), browserAgentCaller("agent-tab"), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))

	testutil.Receive(t, entered, "Hub CancelTabPublication in flight")
	takeover := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
		&leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER})
	requireBrowserCode(t, takeover, codes.FailedPrecondition, "the browser tab is closing")

	close(release)
	// The close finishes after the Hub admits the cancellation.
	closing.wait(t, svc)
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, row.State)
}

func TestSetBrowserManagerNilClearsInterface(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	svc.SetBrowserManager(nil)
	assert.Nil(t, svc.Browsers, "SetBrowserManager(nil) must store a nil interface, not a typed nil wrapper")
	assert.NotPanics(t, func() {
		svc.BrowserSessionChanged("b-any")
	})
}

func TestCheckBrowserClose_ChecksBrowserScopeBeforeArchiveState(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	const tabID = "b-archived-scope"
	registerStoredBrowserTab(t, svc, tabID, "")
	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}})
	require.NoError(t, err)

	readOnlyCaller := browserUserCaller()
	readOnlyScopes, err := authscope.New(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_GIT_READ)
	require.NoError(t, err)
	readOnlyCaller.Scopes = readOnlyScopes
	for _, id := range []string{tabID, "b-nonexistent"} {
		w := newTestWriter()
		dispatchBrowserCaller(d, readOnlyCaller, leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure,
			&leapmuxv1.CheckBrowserCloseRequest{TabIds: []string{id}}, w)
		requireBrowserCode(t, w, codes.PermissionDenied, "")
	}
}

func TestArchiveBrowserTab_CancelsPendingRewriteAndBlocksPayloadMutation(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	const tabID = "b-archive-rewrite"
	registerStoredBrowserTab(t, svc, tabID, "")
	events := recordPayloadEvents(t, svc)
	session := openBrowserSession(t, d, fake, tabID)

	ctx := testutil.DeadlineContext(t)
	debounce := clock.Trap().AfterFunc("browser", "page-rewrite")
	defer debounce.Close()
	go session.navigate("http://localhost:5173/before-archive", svc.BrowserSessionChanged)
	debounce.MustWait(ctx).MustRelease(ctx)

	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}})
	require.NoError(t, err)
	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)

	assert.Equal(t, "http://localhost:5173/", storedBrowserPayload(t, svc, tabID).GetUrl(), "archiving must cancel pending rewrites and not mutate the archived row")
	events.flush(t)
	assert.Empty(t, events.forTab(tabID), "archiving must emit no TabPayloadRegistered rewrite event")

	// Direct updateBrowserPayloadLocked must also refuse to mutate an archived row.
	unlock := svc.browserTabs.lock(tabID)
	updated, err := svc.updateBrowserPayloadLocked(t.Context(), testTabOwner, tabID, func(_ *db.Queries, p *leapmuxv1.BrowserTabPayload) (bool, error) {
		p.Url = "http://localhost:5173/mutated"
		return true, nil
	})
	unlock()
	assert.False(t, updated)
	assert.ErrorIs(t, err, errBrowserArchived)
	assert.Equal(t, "http://localhost:5173/", storedBrowserPayload(t, svc, tabID).GetUrl())
}

func TestRewriteBrowserPageLocked_DoesNotRememberRejectedOfflineDocURL(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-online-reject-doc"
	registerStoredBrowserTab(t, svc, tabID, "")
	session := openBrowserSession(t, d, fake, tabID)
	session.navigate(browser.DocumentURL("doc-1"), nil)

	unlock := svc.browserTabs.lock(tabID)
	wrote := svc.rewriteBrowserPageLocked(t.Context(), session)
	unlock()

	assert.False(t, wrote, "rejected offline-doc URL on an online tab must report wrote=false")
	known, ok := svc.browserTabs.knownPage(tabID)
	require.True(t, ok)
	assert.Equal(t, "http://localhost:5173/", known.page.URL, "rejected URL must not be remembered in b.written")
}

func TestBrowserSessionChangedSkipsOfflineDocURLOnOnlineTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-online-skip-doc"
	registerStoredBrowserTab(t, svc, tabID, "")
	session := openBrowserSession(t, d, fake, tabID)
	t.Cleanup(func() { svc.browserTabs.cancelRewrite(tabID) })
	session.navigate(browser.DocumentURL("d1234"), nil)

	svc.BrowserSessionChanged(tabID)

	svc.browserTabs.mu.Lock()
	_, pending := svc.browserTabs.rewrites[tabID]
	svc.browserTabs.mu.Unlock()
	assert.False(t, pending, "an online tab must not schedule a rewrite timer for an offline document URL")
}

func TestSendBrowserInput_FastPathInvalidatesOnArchiveAndClose(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-fast-input"
	registerStoredBrowserTab(t, svc, tabID, "")
	_ = openBrowserSession(t, d, fake, tabID)

	// First input uses cached metadata populated by resolveBrowserTabCore.
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure,
		&leapmuxv1.SendBrowserInputRequest{TabId: tabID, ViewerId: "v1", Seq: 1})
	requireBrowserAllowed(t, w, "first input succeeds on fast path")

	// Archiving removes the input entry, so subsequent input falls through to SQLite and fails.
	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}})
	require.NoError(t, err)
	wArch := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure,
		&leapmuxv1.SendBrowserInputRequest{TabId: tabID, ViewerId: "v1", Seq: 2})
	requireBrowserCode(t, wArch, codes.FailedPrecondition, "archived workspace")
}

func TestBrowserBindingRefusesAttemptsDuringFailover(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupBrowserService(t)
	svc.HubAuthorityID = "fixture-hub"
	ctx := t.Context()
	for _, agentID := range []string{"source-agent", "next-agent"} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: agentID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
	}
	require.NoError(t, svc.Queries.CreateAgentFailover(ctx, db.CreateAgentFailoverParams{
		ID: "failover", RequestID: "request", OwnerUserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID,
		HubAuthorityID: svc.HubAuthorityID, OldAgentID: "source-agent", NewAgentID: "next-agent",
		TargetProvider: int64(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), State: failoverReplaced, RequestPayload: []byte{},
	}))

	existing := newTestWriter()
	dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		registerBrowserRequest("existing-browser", browserTabPayload("", "", "other-agent")), existing)
	requireNoRejection(t, existing)
	for _, agentID := range []string{"source-agent", "next-agent"} {
		// Layout placement has no parent. The payload is the only association.
		tabID := "browser-for-" + agentID
		writer := newTestWriter()
		dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
			registerBrowserRequest(tabID, browserTabPayload("", "", agentID)), writer)
		requireRejection(t, writer, codes.FailedPrecondition)
		requireNoBrowserTab(t, svc, tabID)

		writer = newTestWriter()
		dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
			&leapmuxv1.BindBrowserTabRequest{TabId: "existing-browser", AgentId: agentID}, writer)
		requireRejection(t, writer, codes.FailedPrecondition)
	}
	writer := newTestWriter()
	dispatchBrowserCaller(dispatcher, browserAgentCaller("source-agent"), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		registerBrowserRequest("opened-by-source", browserTabPayload("", "", "")), writer)
	requireRejection(t, writer, codes.FailedPrecondition)
	requireNoBrowserTab(t, svc, "opened-by-source")
	stored, err := svc.TabPayloads.Get(ctx, svc.RegisteredBy().String(), "existing-browser")
	require.NoError(t, err)
	assert.Equal(t, "other-agent", stored.GetBrowser().GetBoundAgentId())
	assert.EqualValues(t, 1, stored.GetBrowser().GetRevision())
}

func TestBrowserBindingRefusesAnAgentWithReservedTeardown(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupBrowserService(t)
	ctx := t.Context()
	const agentID = "closing-agent"
	seedAgent(t, svc, agentID)
	seedSideChatAgentCreation(t, svc, agentID, svc.RegisteredBy().String(), svc.WorkerID, leapmuxv1.TabType_TAB_TYPE_AGENT)
	existing := newTestWriter()
	dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		registerBrowserRequest("existing-browser", browserTabPayload("", "", "")), existing)
	requireNoRejection(t, existing)

	require.NoError(t, expectFailoverWrite(svc.Queries.SetTabTeardownPending(ctx, db.SetTabTeardownPendingParams{
		UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: agentID, TabType: int64(leapmuxv1.TabType_TAB_TYPE_AGENT),
	})))
	writer := newTestWriter()
	dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		registerBrowserRequest("late-browser", browserTabPayload("", "", agentID)), writer)
	requireRejection(t, writer, codes.FailedPrecondition)
	requireNoBrowserTab(t, svc, "late-browser")

	writer = newTestWriter()
	dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: "existing-browser", AgentId: agentID}, writer)
	requireRejection(t, writer, codes.FailedPrecondition)
	stored, err := svc.TabPayloads.Get(ctx, svc.RegisteredBy().String(), "existing-browser")
	require.NoError(t, err)
	assert.Empty(t, stored.GetBrowser().GetBoundAgentId())
}

func TestBrowserAssociationRechecksTeardownAtItsWrite(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"register", "bind"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupBrowserService(t)
			ctx := testutil.DeadlineContext(t)
			const agentID, tabID = "closing-agent", "browser-tab"
			seedAgent(t, svc, agentID)
			seedSideChatAgentCreation(t, svc, agentID, svc.RegisteredBy().String(), svc.WorkerID, leapmuxv1.TabType_TAB_TYPE_AGENT)
			if operation == "bind" {
				writer := newTestWriter()
				dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
					registerBrowserRequest(tabID, browserTabPayload("", "", "")), writer)
				requireNoRejection(t, writer)
			}

			beforeWrite, releaseWrite := make(chan string, 1), make(chan struct{})
			release := sync.OnceFunc(func() { close(releaseWrite) })
			defer release()
			svc.beforeBrowserBindingWriteFn = func(id string) {
				beforeWrite <- id
				<-releaseWrite
			}
			writer := newTestWriter()
			done := make(chan struct{})
			go func() {
				defer close(done)
				if operation == "bind" {
					dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
						&leapmuxv1.BindBrowserTabRequest{TabId: tabID, AgentId: agentID}, writer)
					return
				}
				dispatchBrowserCaller(dispatcher, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
					registerBrowserRequest(tabID, browserTabPayload("", "", agentID)), writer)
			}()
			select {
			case id := <-beforeWrite:
				assert.Equal(t, tabID, id)
			case <-ctx.Done():
				t.Fatal("the browser request did not reach its write transaction")
			}
			require.NoError(t, expectFailoverWrite(svc.Queries.SetTabTeardownPending(ctx, db.SetTabTeardownPendingParams{
				UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: agentID, TabType: int64(leapmuxv1.TabType_TAB_TYPE_AGENT),
			})))
			release()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("the browser write did not finish")
			}
			requireRejection(t, writer, codes.FailedPrecondition)
			if operation == "register" {
				requireNoBrowserTab(t, svc, tabID)
				return
			}
			stored, err := svc.TabPayloads.Get(ctx, svc.RegisteredBy().String(), tabID)
			require.NoError(t, err)
			assert.Empty(t, stored.GetBrowser().GetBoundAgentId())
			assert.EqualValues(t, 1, stored.GetBrowser().GetRevision())
		})
	}
}
