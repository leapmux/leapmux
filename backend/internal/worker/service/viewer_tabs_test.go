package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func automationViewer(id string) *v1.TabPayload {
	return &v1.TabPayload{Kind: &v1.TabPayload_Automation{Automation: &v1.AutomationTabPayload{AutomationId: id}}}
}

func attemptViewer(id string) *v1.TabPayload {
	return &v1.TabPayload{Kind: &v1.TabPayload_PreviousAttempt{PreviousAttempt: &v1.PreviousAttemptTabPayload{AgentId: id}}}
}

func seedViewerAutomation(t *testing.T, svc *Service, owner, hub, workspace string, state v1.AutomationWorkspaceState) {
	t.Helper()
	svc.DirectHubURL = func(context.Context) string { return testHub }
	require.NoError(t, svc.Queries.InsertAutomation(t.Context(), db.InsertAutomationParams{
		ID: "saved", OwnerUserID: owner, HubUrl: hub, WorkspaceID: workspace, WorkspaceState: state,
		Spec: []byte{}, CreatedAt: sqltime.NewSQLiteTime(start),
	}))
}

func TestViewerTabs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind    v1.TabType
		payload *v1.TabPayload
		scope   string
	}{
		{v1.TabType_TAB_TYPE_MEMORY, &v1.TabPayload{Kind: &v1.TabPayload_Memory{Memory: &v1.MemoryTabPayload{}}}, "memory:read"},
		{v1.TabType_TAB_TYPE_AUTOMATION, automationViewer("saved"), "automation:read"},
		{v1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT, attemptViewer("retired"), "agent:read"},
		{v1.TabType_TAB_TYPE_OVERVIEW, &v1.TabPayload{Kind: &v1.TabPayload_Overview{Overview: &v1.OverviewTabPayload{}}}, "agent:read"},
		{v1.TabType_TAB_TYPE_SEARCH, &v1.TabPayload{Kind: &v1.TabPayload_Search{Search: &v1.SearchTabPayload{}}}, "agent:read"},
	} {
		t.Run(tc.kind.String(), func(t *testing.T) {
			t.Parallel()
			svc, d := seedFailoverSelectorChain(t)
			defer drainAllInFlight(svc)
			starts := failCreationProcessStarts(svc)
			owner := svc.RegisteredBy()
			seedViewerAutomation(t, svc, owner.String(), testHub, "workspace", workspaceReady)
			caller := channel.NewCaller(owner, mustScopes("worker:read workspace:write "+tc.scope).Close())
			denied := channel.NewCaller(owner, mustScopes("worker:read workspace:write file:read").Close())
			tab := &v1.TabIdent{TabId: "viewer", TabType: tc.kind}
			req := &v1.RegisterTabPayloadRequest{Creation: creationIntent(tab.TabId), Payload: proto.CloneOf(tc.payload)}
			req.Payload.WorkingDir = t.TempDir()
			call := func(as channel.Caller, method string, request proto.Message) *testResponseWriter {
				w := newTestWriter()
				dispatchWithCaller(d, as, method, request, w)
				return w
			}
			register := rpc.WorkerPrivateServiceRegisterTabPayloadProcedure
			requireRefused(t, call(denied, register, req), codes.PermissionDenied)
			reader := channel.NewCaller(owner, mustScopes("worker:read "+tc.scope).Close())
			requireRefused(t, call(reader, register, req), codes.PermissionDenied)
			require.True(t, privateDomainAllowed(reader, v1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS))
			for range 2 {
				w := call(caller, register, req)
				requireNoRejection(t, w)
				resp := decodeQueueResponse(t, w, &v1.RegisterTabPayloadResponse{})
				require.True(t, proto.Equal(tab, resp.GetPublication().GetTab()))
			}
			get := &v1.GetTabPayloadRequest{TabId: tab.TabId}
			requireRefused(t, call(denied, rpc.WorkerPrivateServiceGetTabPayloadProcedure, get), codes.NotFound)
			w := call(reader, rpc.WorkerPrivateServiceGetTabPayloadProcedure, get)
			requireNoRejection(t, w)
			got := decodeQueueResponse(t, w, &v1.GetTabPayloadResponse{})
			assert.True(t, proto.Equal(tc.payload, got.GetPayload()), "the viewer must discard the working directory")
			snap, err := svc.TabPayloads.SnapshotForOwner(t.Context(), owner)
			require.NoError(t, err)
			require.Len(t, snap, 1)
			assert.True(t, proto.Equal(tc.payload, snap[0].GetTabPayloadRegistered().GetPayload()))
			assert.True(t, privateEventVisible(reader, wrapStateUpdate(snap[0])))
			assert.False(t, privateEventVisible(denied, wrapStateUpdate(snap[0])))
			revoked := wrapStateUpdate(&v1.WorkerStateUpdate{Update: &v1.WorkerStateUpdate_TabPayloadRevoked{
				TabPayloadRevoked: &v1.TabPayloadRevoked{TabId: tab.TabId, TabType: tc.kind},
			}})
			assert.True(t, privateEventVisible(reader, revoked))
			assert.False(t, privateEventVisible(denied, revoked))
			assert.False(t, tabcreation.TabTypeParticipatesInGit(tc.kind))
			_, err = svc.getTabWorkingDir(t.Context(), tc.kind, tab.TabId, owner.String())
			assert.ErrorIs(t, err, errNoTabWorkingDir)
			assert.True(t, archivableTabType(tc.kind))
			closeReq := &v1.CloseTabRequest{Tab: tab}
			requireRefused(t, call(denied, rpc.WorkerTabServiceCloseTabProcedure, closeReq), codes.PermissionDenied)
			outcome := startCloseAs(t, d, t.Context(), caller, closeReq).wait(t, svc)
			assert.Empty(t, outcome.GetFailureMessage())
			_, err = svc.TabPayloads.Get(t.Context(), owner.String(), tab.TabId)
			require.ErrorIs(t, err, ErrTabPayloadNotFound)
			agent, err := svc.Queries.GetAgentLifecycleMeta(t.Context(), "successor")
			require.NoError(t, err)
			assert.False(t, agent.ClosedAt.Valid)
			assert.Zero(t, starts.Load())
			saved, err := svc.Queries.GetAutomation(t.Context(), "saved")
			require.NoError(t, err)
			assert.Equal(t, workspaceReady, saved.WorkspaceState)
		})
	}
}

func TestViewerTabsValidateIDs(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"", " ", "../outside", "nul", "a\x00b", strings.Repeat("a", tabcreation.MaxTabIDBytes+1)} {
		for _, payload := range []*v1.TabPayload{automationViewer(id), attemptViewer(id)} {
			_, err := tabPayloadType(payload)
			assert.Error(t, err, "%q", id)
		}
	}
}

func TestViewerTabsRequireAnOwnedTarget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label                 string
		payload               *v1.TabPayload
		owner, hub, workspace string
		state                 v1.AutomationWorkspaceState
	}{
		{"missing", automationViewer("missing"), "user-1", testHub, "workspace", workspaceReady},
		{"foreign owner", automationViewer("saved"), "other", testHub, "workspace", workspaceReady},
		{"foreign Hub", automationViewer("saved"), "user-1", "https://other.example.test", "workspace", workspaceReady},
		{"other workspace", automationViewer("saved"), "user-1", testHub, "other", workspaceReady},
		{"deleted", automationViewer("saved"), "user-1", testHub, "workspace", workspaceDeleted},
		{label: "missing attempt", payload: attemptViewer("missing")},
		{label: "current attempt", payload: attemptViewer("successor")},
		{label: "foreign attempt", payload: attemptViewer("foreign")},
		{label: "ordinary closed agent", payload: attemptViewer("closed")},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			svc, d := seedFailoverSelectorChain(t)
			ctx := t.Context()
			if tc.payload.GetAutomation() != nil {
				seedViewerAutomation(t, svc, tc.owner, tc.hub, tc.workspace, tc.state)
			} else if tc.label == "ordinary closed agent" {
				seedAgent(t, svc, "closed")
				seedSideChatAgentCreation(t, svc, "closed", svc.RegisteredBy().String(), svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)
				_, err := svc.Queries.CloseAgent(ctx, "closed")
				require.NoError(t, err)
			} else if tc.label == "foreign attempt" {
				seedAgent(t, svc, "foreign")
				seedSideChatAgentCreation(t, svc, "foreign", "other", svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)
				_, err := svc.Queries.SetAgentAttemptSuccessor(ctx, db.SetAgentAttemptSuccessorParams{SourceID: "foreign", SuccessorID: "successor"})
				require.NoError(t, err)
			}
			w := newTestWriter()
			dispatch(d, rpc.WorkerPrivateServiceRegisterTabPayloadProcedure, &v1.RegisterTabPayloadRequest{Creation: creationIntent("viewer"), Payload: tc.payload}, w)
			requireRefused(t, w, codes.NotFound)
			_, err := svc.TabPayloads.Get(ctx, "user-1", "viewer")
			require.ErrorIs(t, err, ErrTabPayloadNotFound)
			_, err = svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "viewer"})
			require.ErrorIs(t, err, sql.ErrNoRows)
		})
	}
}

func TestViewerTabsRecoverIndependentSearches(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "worker.db")
	dbBefore := openRecoveryDatabase(t, path)
	before, _ := newRecoveryService(t, hub.config(dbBefore, dir))
	search := &v1.TabPayload{Kind: &v1.TabPayload_Search{Search: &v1.SearchTabPayload{}}}
	blob, err := proto.Marshal(search)
	require.NoError(t, err)
	const kind = v1.TabType_TAB_TYPE_SEARCH
	for _, id := range []string{"first", "second"} {
		intent := hub.intent(id)
		seedRecoveryCreation(t, before, recoveryCreationSeed{
			request:     &v1.RegisterTabPayloadRequest{Creation: intent, Payload: search},
			publication: &v1.TabPublication{Creation: intent, TabType: kind},
			runtime:     &payloadCreationRuntime{}, state: creationPending,
			write: func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
				return q.InsertWorkerTabPayload(ctx, db.InsertWorkerTabPayloadParams{
					UserID: hub.owner.String(), TabID: id, TabType: int64(kind), Payload: blob,
				})
			},
		})
	}
	before.Shutdown()
	require.NoError(t, dbBefore.Close())
	require.Empty(t, hub.tabs(t))

	after, _ := newRecoveryService(t, hub.config(openRecoveryDatabase(t, path), dir))
	starts := failCreationProcessStarts(after)
	require.NoError(t, after.ResolvePendingTabCreations(t.Context()))
	tabs := hub.tabs(t)
	require.Len(t, tabs, 2)
	for _, id := range []string{"first", "second"} {
		require.Equal(t, kind, tabs[id].GetTab().GetTabType())
		require.Equal(t, hub.workerID, tabs[id].GetWorkerId())
		payload, err := after.TabPayloads.Get(t.Context(), hub.owner.String(), id)
		require.NoError(t, err)
		assert.True(t, proto.Equal(search, payload))
	}
	assert.Zero(t, starts.Load())
}

func TestViewerTabsCannotUseTheAttemptAsTheTabID(t *testing.T) {
	t.Parallel()
	svc, d := seedFailoverSelectorChain(t)
	w := newTestWriter()
	dispatch(d, rpc.WorkerPrivateServiceRegisterTabPayloadProcedure, &v1.RegisterTabPayloadRequest{
		Creation: creationIntent("retired"), Payload: attemptViewer("retired"),
	}, w)
	requireRefused(t, w, codes.InvalidArgument)
	_, err := svc.TabPayloads.Get(t.Context(), svc.RegisteredBy().String(), "retired")
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
}
