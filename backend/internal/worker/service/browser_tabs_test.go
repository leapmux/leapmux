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
// grant, the delegation ceiling, which lacks browser:control.
func browserAgentCaller(sourceTabID string) channel.Caller {
	caller := channel.LocalIPCCaller(userid.MustNew("user-1"))
	caller.SourceTabID = sourceTabID
	return caller
}

// browserQuakeCaller is a quake terminal: the tab socket's grant and no tab.
func browserQuakeCaller() channel.Caller {
	return channel.LocalIPCCaller(userid.MustNew("user-1"))
}

// browserUserCaller is the user: a grant that allows browser:control.
func browserUserCaller() channel.Caller {
	return channel.LocalAgentCaller(userid.MustNew("user-1"))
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

// profileBrowserPayload is a payload whose tab runs in the named profile.
func profileBrowserPayload(profile string) *leapmuxv1.TabPayload {
	payload := browserTabPayload("http://localhost:5173/", "", "")
	payload.GetBrowser().Profile = profile
	return payload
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
	for _, tc := range []struct {
		name    string
		caller  channel.Caller
		payload *leapmuxv1.TabPayload
		code    codes.Code
	}{
		{"a caller without browser:write", channel.Caller{UserID: userid.MustNew("user-1"), Scopes: readOnly, SourceTabID: "agent-tab"}, browserTabPayload("", "", ""), codes.PermissionDenied},
		{"a quake terminal, which has no tab", browserQuakeCaller(), browserTabPayload("", "", ""), codes.FailedPrecondition},
		{"a payload that states its owner", browserAgentCaller("agent-tab"), browserTabPayload("", "agent-tab", ""), codes.InvalidArgument},
		{"a user's payload that states an owner", browserUserCaller(), browserTabPayload("", "agent-tab", ""), codes.InvalidArgument},
		{"a binding that is no tab id", browserUserCaller(), browserTabPayload("", "", "../x"), codes.InvalidArgument},
		{"an agent's initial binding", browserAgentCaller("agent-tab"), browserTabPayload("", "", "other-agent"), codes.PermissionDenied},
		{"a javascript URL", browserAgentCaller("agent-tab"), browserTabPayload("javascript:alert(1)", "", ""), codes.InvalidArgument},
		{"a network Worker that is this Worker", browserUserCaller(), routedBrowserPayload("worker-1"), codes.InvalidArgument},
		{"an agent's payload with a profile", browserAgentCaller("agent-tab"), profileBrowserPayload("work"), codes.PermissionDenied},
		{"a quake terminal's payload with a profile", browserQuakeCaller(), profileBrowserPayload("work"), codes.PermissionDenied},
		{"a relayed agent's payload with a profile", browserRelayedCaller("agent-tab"), profileBrowserPayload("work"), codes.PermissionDenied},
		{"a profile name that climbs", browserUserCaller(), profileBrowserPayload("A/b"), codes.InvalidArgument},
		{"a profile name of capitals", browserUserCaller(), profileBrowserPayload("Work"), codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupBrowserService(t)
			w := newTestWriter()
			dispatchBrowserCaller(d, tc.caller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-refused", tc.payload), w)
			requireRejection(t, w, tc.code)
			requireNoBrowserTab(t, svc, "b-refused")
		})
	}
}

// A binding may name an agent of another Worker of the user: this Worker
// cannot read that Worker's tabs, so it accepts a well-formed tab id that
// names no agent tab of its own. An agent tab of this Worker must be open.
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
	assert.Contains(t, requireRejection(t, w, codes.InvalidArgument).message, "names a closed agent tab of this Worker")
	requireNoBrowserTab(t, svc, "b-bound-closed")
}

// Only the user opens a tab with a profile, and a profile backs one tab at a
// time: a second tab that names it is refused, while a retry of the first
// tab's own request is not its rival. The tab's session runs in the profile.
func TestRegisterBrowserPayload_AProfileBacksOneTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	request := registerBrowserRequest("b-profile", profileBrowserPayload("work"))
	for range 2 {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, request, w)
		requireNoRejection(t, w)
	}
	assert.Equal(t, "work", storedBrowserPayload(t, svc, "b-profile").GetProfile())

	w := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-second", profileBrowserPayload("work")), w)
	assert.Equal(t, "the profile work is in use by another browser tab", requireRejection(t, w, codes.FailedPrecondition).message)
	requireNoBrowserTab(t, svc, "b-second")

	w = newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-other", profileBrowserPayload("home")), w)
	requireNoRejection(t, w)

	openBrowserSession(t, d, fake, "b-profile")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.Len(t, fake.registered, 1)
	assert.Equal(t, "work", fake.registered[0].Profile, "the session runs in the profile that the row states")
}

// Two tabs that name one profile at once: both pass the check at the RPC
// entry before either stores its row. The insert checks again, under a lock
// that every registration of a profile takes, so exactly one stores its row
// and the other gets the refusal.
func TestRegisterBrowserPayload_ConcurrentRegistrationsOfOneProfileAdmitOne(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	// The worktree admission comes after the RPC entry's check and before
	// the insert: each registration waits there until both passed the check.
	var arrived sync.WaitGroup
	arrived.Add(2)
	svc.worktreeLifecycle.beforeAdmissionFn = func() {
		arrived.Done()
		arrived.Wait()
	}
	tabs := []string{"b-first", "b-second"}
	writers := []*testResponseWriter{newTestWriter(), newTestWriter()}
	var done sync.WaitGroup
	for i, tabID := range tabs {
		done.Go(func() {
			dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(tabID, profileBrowserPayload("work")), writers[i])
		})
	}
	done.Wait()

	var admitted, refused []string
	for i, w := range writers {
		if len(w.rejections()) == 0 {
			requireNoRejection(t, w)
			admitted = append(admitted, tabs[i])
			continue
		}
		assert.Equal(t, "the profile work is in use by another browser tab", requireRejection(t, w, codes.FailedPrecondition).message)
		refused = append(refused, tabs[i])
	}
	require.Len(t, admitted, 1, "exactly one tab takes the profile")
	require.Len(t, refused, 1)
	assert.Equal(t, "work", storedBrowserPayload(t, svc, admitted[0]).GetProfile())
	requireNoBrowserTab(t, svc, refused[0])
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
	} {
		w := newTestWriter()
		dispatchBrowserCaller(d, caller.caller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(caller.tabID, routedBrowserPayload("worker-2")), w)
		requireNoRejection(t, w)
		assert.Equal(t, "worker-2", storedBrowserPayload(t, svc, caller.tabID).GetNetworkWorkerId(), caller.name)
	}

	openBrowserSession(t, d, fake, "b-routed-user")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.Len(t, fake.registered, 1)
	assert.Equal(t, "worker-2", fake.registered[0].NetworkWorkerID, "the session routes through the Worker that the row states")
}

// TestRecoverBrowserCreation_SkipsTheTransportChecks resumes an agent's
// BROWSER creation after a restart. The recovered caller has no SourceTabID
// and no browser:control, and the stored request already holds the owner, so
// the RPC entry's checks would refuse it twice over; recovery must run the
// inner function only.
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

func registerStoredBrowserTab(t *testing.T, svc *Service, tabID, owner string) {
	t.Helper()
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: browserTabPayload("http://localhost:5173/", owner, "")}))
}

func closeBrowserRequest(tabID string, tabType leapmuxv1.TabType) *leapmuxv1.CloseTabRequest {
	return &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID}}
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

func TestCloseBrowserTab_AnAgentClosesOnlyItsOwnTab(t *testing.T) {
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
		{"b-other", leapmuxv1.TabType_TAB_TYPE_BROWSER},
		{"b-user", leapmuxv1.TabType_TAB_TYPE_BROWSER},
		{"b-other", leapmuxv1.TabType_TAB_TYPE_FILE},
		{"b-user", leapmuxv1.TabType_TAB_TYPE_IMAGE},
	} {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tc.tabID, tc.tabType), w)
		rejection := requireRejection(t, w, codes.FailedPrecondition)
		assert.Equal(t, errForeignBrowserTab, rejection.message, "the refusal reads the stored kind, not %s", tc.tabType)
		_, err := svc.TabPayloads.Get(t.Context(), "user-1", tc.tabID)
		require.NoError(t, err, "a refused close keeps the tab")
	}
	// A quake terminal owns nothing, not even a tab that the user opened.
	w := newTestWriter()
	dispatchBrowserCaller(d, browserQuakeCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-user", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireRejection(t, w, codes.FailedPrecondition)

	w = newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-mine", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireNoRejection(t, w)
	w = newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-other", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireNoRejection(t, w)
	closed, rowGone := fake.calls()
	assert.Equal(t, []string{"user-1/b-mine", "user-1/b-other"}, closed)
	assert.Equal(t, []bool{true, true}, rowGone, "the session closes after the close committed")

	// A retried close of a tab whose row is gone stays idempotent.
	w = newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-mine", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireNoRejection(t, w)
}

func TestCloseBrowserTab_ConvergenceAndANilManager(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	registerStoredBrowserTab(t, svc, "b-converge", "")
	svc.closeTabForConvergence(leapmuxv1.TabType_TAB_TYPE_BROWSER, "user-1", "b-converge", dropWorktreeLink)
	closed, rowGone := fake.calls()
	assert.Equal(t, []string{"user-1/b-converge"}, closed)
	assert.Equal(t, []bool{true}, rowGone)

	svc.Browsers = nil
	registerStoredBrowserTab(t, svc, "b-nil", "")
	w := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-nil", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireNoRejection(t, w)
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

func TestCancelBrowserCreation_AnAgentCancelsOnlyItsOwn(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	key := seedPendingBrowserCreation(t, svc, "b-pending", "other-agent")
	for _, tabType := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_BROWSER} {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-pending", tabType), w)
		rejection := requireRejection(t, w, codes.FailedPrecondition)
		assert.Equal(t, errForeignBrowserTab, rejection.message)
	}
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	assert.Equal(t, creationPending, row.State, "a refused cancel persists nothing")
	assert.False(t, row.CancelAction.Valid)
}

func TestInspectBrowserClose_RefusesAForeignTab(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	registerStoredBrowserTab(t, svc, "b-other", "other-agent")
	registerStoredBrowserTab(t, svc, "b-user", "")
	registerStoredBrowserTab(t, svc, "b-mine", "agent-tab")
	last := func(caller channel.Caller, tabID string) *testResponseWriter {
		w := newTestWriter()
		dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, &leapmuxv1.InspectLastTabCloseRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}}, w)
		return w
	}
	batch := func(caller channel.Caller, tabIDs ...string) *testResponseWriter {
		var tabs []*leapmuxv1.TabIdent
		for _, id := range tabIDs {
			tabs = append(tabs, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: id})
		}
		w := newTestWriter()
		dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{Tabs: tabs}, w)
		return w
	}

	requireRejection(t, last(browserAgentCaller("agent-tab"), "b-other"), codes.FailedPrecondition)
	requireRejection(t, last(browserQuakeCaller(), "b-user"), codes.FailedPrecondition)
	requireRejection(t, batch(browserAgentCaller("agent-tab"), "b-mine", "b-other"), codes.FailedPrecondition)
	requireRejection(t, batch(browserQuakeCaller(), "b-user"), codes.FailedPrecondition)
	requireNoRejection(t, last(browserAgentCaller("agent-tab"), "b-mine"))
	requireNoRejection(t, last(browserUserCaller(), "b-other"))
	requireNoRejection(t, batch(browserAgentCaller("agent-tab"), "b-mine"))
	requireNoRejection(t, batch(browserUserCaller(), "b-mine", "b-other", "b-user"))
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

// payloadEvents records the TabPayloadRegistered events of BROWSER tabs
// that the service publishes after the subscription starts.
type payloadEvents struct {
	mu     sync.Mutex
	events []*leapmuxv1.TabPayloadRegistered
}

func recordPayloadEvents(t *testing.T, svc *Service) *payloadEvents {
	t.Helper()
	r := &payloadEvents{}
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var once sync.Once
		_ = svc.PrivateEvents.SnapshotAndSubscribe(ctx, userid.MustNew("user-1"),
			func(context.Context, userid.UserID) []*leapmuxv1.WorkerPrivateEvent {
				once.Do(func() { close(ready) })
				return nil
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if registered := evt.GetTabPayloadRegistered(); registered.GetPayload().GetBrowser() != nil {
					r.mu.Lock()
					r.events = append(r.events, registered)
					r.mu.Unlock()
				}
				return nil
			})
	}()
	<-ready
	t.Cleanup(func() { cancel(); <-done })
	return r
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
	assert.Equal(t, "agent-x", session.boundAgent(), "the session copies the row")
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
	assert.Equal(t, "agent-on-another-worker", session.boundAgent())

	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: "b-bind", AgentId: "../x"})
	requireBrowserCode(t, w, codes.InvalidArgument, "agent_id is not a tab id")
	_, err := svc.Queries.CloseAgent(t.Context(), "agent-x")
	require.NoError(t, err)
	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: "b-bind", AgentId: "agent-x"})
	requireBrowserCode(t, w, codes.InvalidArgument, "agent_id names a closed agent tab of this Worker")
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

	w := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-close", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireNoRejection(t, w)
	clock.Advance(browserPageRewriteDebounce).MustWait(ctx)
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", "b-close")
	require.ErrorIs(t, err, ErrTabPayloadNotFound, "no row comes back after the close")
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
		w := newTestWriter()
		dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
		requireNoRejection(t, w)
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

// The agent that owns a pending BROWSER creation cancels it, and the user
// cancels any. A pending creation whose stored request does not decode is
// refused with Internal, and persists nothing.
func TestCancelBrowserCreation_TheOwnerAndTheUserCancel(t *testing.T) {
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
		w := newTestWriter()
		dispatchBrowserCaller(d, tc.caller, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tc.tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
		requireNoRejection(t, w)
		row, err := svc.Queries.GetTabCreation(t.Context(), key)
		require.NoError(t, err)
		assert.Equal(t, creationCanceled, row.State, tc.tabID)

		replay := newTestWriter()
		dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tc.tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER), replay)
		requireNoRejection(t, replay)
		require.Len(t, replay.responsesSnapshot(), 1)
		assert.Equal(t, w.responsesSnapshot()[0].GetPayload(), replay.responsesSnapshot()[0].GetPayload())

		for _, foreign := range []channel.Caller{browserAgentCaller("other-agent"), browserQuakeCaller()} {
			refused := newTestWriter()
			dispatchBrowserCaller(d, foreign, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tc.tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER), refused)
			assert.Equal(t, errForeignBrowserTab, requireRejection(t, refused, codes.FailedPrecondition).message)
		}

		var replayRequest leapmuxv1.RegisterTabPayloadRequest
		require.NoError(t, proto.Unmarshal(row.RequestPayload, &replayRequest))
		assert.True(t, proto.Equal(&replayRequest, &leapmuxv1.RegisterTabPayloadRequest{
			Payload: browserTabPayload("", "agent-tab", ""),
		}), "the completed cancellation keeps only the Browser owner")
		assert.Empty(t, row.RuntimePayload)
	}

	closed, rowGone := fake.calls()
	assert.Equal(t, []string{"user-1/b-own", "user-1/b-users"}, closed)
	assert.Equal(t, []bool{true, true}, rowGone)

	key := seedPendingBrowserCreation(t, svc, "b-garbled", "agent-tab")
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE tab_creations SET request_payload = X'FF' WHERE tab_id = ?", key.TabID)
	require.NoError(t, err)
	w := newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-garbled", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	assert.Contains(t, requireRejection(t, w, codes.Internal).message, "decode the pending browser creation")
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	assert.Equal(t, creationPending, row.State, "a refused cancel persists nothing")
}

// A close of a BROWSER tab whose row is already gone, as after an earlier
// close that failed midway, still closes the session and removes the tab's
// directories.
func TestCloseBrowserTab_ARetriedCloseReleasesWhatTheTabHeld(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	registerStoredBrowserTab(t, svc, "b-retry", "")
	dirs := seedTabDirs(t, svc.DataDir, "b-retry")
	openBrowserSession(t, d, fake, "b-retry")
	require.NoError(t, svc.TabPayloads.RevokeRow(t.Context(), "user-1", "b-retry"))

	w := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-retry", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireNoRejection(t, w)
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

// The close inspections read each tab's stored kind: an agent's batch that
// states FILE for another agent's BROWSER tab is refused as a whole.
func TestInspectTabsClose_ReadsTheStoredKind(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	registerStoredBrowserTab(t, svc, "b-other", "other-agent")
	registerStoredBrowserTab(t, svc, "b-mine", "agent-tab")
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE} {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{Tabs: []*leapmuxv1.TabIdent{
			{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-mine"},
			{TabType: kind, TabId: "b-other"},
		}}, w)
		assert.Equal(t, errForeignBrowserTab, requireRejection(t, w, codes.FailedPrecondition).message, "a batch that states %s", kind)
	}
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
	w = newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-closed", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireNoRejection(t, w)

	w = newTestWriter()
	dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, request, w)
	assert.Equal(t, "the created payload was closed", requireRejection(t, w, codes.Aborted).message)
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", "b-closed")
	require.ErrorIs(t, err, ErrTabPayloadNotFound, "the retry restores no row")
	assert.Empty(t, fake.registrations())
}

// Closing a BROWSER tab needs browser:read, whether or not a creation of it
// is pending: a grant without it keeps the tab.
func TestCloseBrowserTab_NeedsBrowserRead(t *testing.T) {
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
		assert.Equal(t, authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_BROWSER_READ), requireRejection(t, w, codes.PermissionDenied).message, tc.tabType)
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
	require.NoError(t, svc.requestPendingCreationCancellation(t.Context(), agent, row, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP))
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
	requireNoRejection(t, callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
		closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER)))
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
	requireNoRejection(t, callBrowser(t, d, newOwner, leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
		closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER)))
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

func TestRegisterBrowserPayloadReplaysACommittedTabAfterPolicyChanges(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	const tabID = "b-policy-replay"
	caller := browserAgentCaller("agent-tab")
	request := registerBrowserRequest(tabID, browserTabPayload("", "", ""))
	register := func(req *leapmuxv1.RegisterTabPayloadRequest) *testResponseWriter {
		return callBrowser(t, d, caller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, req)
	}
	first := register(request)
	requireNoRejection(t, first)
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF))

	replay := register(request)
	requireNoRejection(t, replay)
	assert.Equal(t, first.responsesSnapshot()[0].GetPayload(), replay.responsesSnapshot()[0].GetPayload())
	requireBrowserCode(t, register(registerBrowserRequest("b-policy-new", browserTabPayload("", "", ""))), codes.FailedPrecondition, browser.MsgAgentBrowsersOff)
	requireNoBrowserTab(t, svc, "b-policy-new")
}

func TestBrowserPrivatePayloadFollowsBrowserAdmission(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-private-payload"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	request := &leapmuxv1.GetTabPayloadRequest{TabId: tabID}
	read := func(caller channel.Caller) *testResponseWriter {
		return callBrowser(t, d, caller, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, request)
	}
	requireBrowserAllowed(t, read(browserUserCaller()), "the user can hydrate the browser tab")
	requireBrowserCode(t, read(browserAgentCaller("other-agent")), codes.NotFound, "tab payload not found")
	owner := browserAgentCaller("agent-tab")
	requireBrowserAllowed(t, read(owner), "the owner can read its tab under ON")
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK))
	requireBrowserCode(t, read(owner), codes.NotFound, "tab payload not found")
	assert.Empty(t, fake.registrations(), "metadata reads leave the browser closed")
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF))
	requireBrowserCode(t, read(owner), codes.NotFound, "tab payload not found")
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
	ctx := testutil.DeadlineContext(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	const tabID = "b-binding-concurrent"
	registerStoredBrowserTab(t, svc, tabID, "")
	session := openBrowserSession(t, d, fake, tabID)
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
