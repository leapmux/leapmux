package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// TestRunWorkspaceCleanupFanout_AllSuccess verifies the happy-path
// orchestration: every worker_id from DeleteWorkspace gets a
// CleanupWorkspace, and every entry reports "ok".
func TestRunWorkspaceCleanupFanout_AllSuccess(t *testing.T) {
	var (
		mu     sync.Mutex
		called []string
	)
	caller := func(_ context.Context, workerID string, _ []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		mu.Lock()
		called = append(called, workerID)
		mu.Unlock()
		return &leapmuxv1.CleanupWorkspaceResponse{}, nil
	}

	status, entries := runWorkspaceCleanupFanout(context.Background(), workerTabsFor("w1", "w2", "w3"), caller)
	assert.Equal(t, "ok", status)
	// Fan-out runs workers in parallel, so observed call order is
	// non-deterministic — assert set-equality, then check the result
	// slice preserves input order (the user-facing contract).
	assert.ElementsMatch(t, []string{"w1", "w2", "w3"}, called)
	require.Len(t, entries, 3)
	for i, wid := range []string{"w1", "w2", "w3"} {
		assert.Equal(t, wid, entries[i].WorkerID)
		assert.Equal(t, "ok", entries[i].Status)
	}
}

// TestRunWorkspaceCleanupFanout_PartialFailure verifies the most
// important user-visible property: when one worker's cleanup fails,
// every other worker's result still lands in the entries slice and
// overall status downgrades to "partial". Without this, a
// deterministic-failure on worker A could silently swallow workers
// B and C.
func TestRunWorkspaceCleanupFanout_PartialFailure(t *testing.T) {
	caller := func(_ context.Context, workerID string, _ []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		if workerID == "w2" {
			return nil, errors.New("network unreachable")
		}
		return &leapmuxv1.CleanupWorkspaceResponse{}, nil
	}

	status, entries := runWorkspaceCleanupFanout(context.Background(), workerTabsFor("w1", "w2", "w3"), caller)
	assert.Equal(t, "partial", status, "any failure must downgrade overall status to 'partial'")
	require.Len(t, entries, 3)

	assert.Equal(t, "ok", entries[0].Status)
	assert.Equal(t, "failed", entries[1].Status)
	assert.Contains(t, entries[1].Error, "network unreachable")
	assert.Equal(t, "ok", entries[2].Status, "siblings of a failed worker must still surface a result")
}

// TestRunWorkspaceCleanupFanout_AllFailure pins the all-failed case:
// the per-worker entries still get assembled (the user wants to see
// what was attempted) and overall status is "partial".
func TestRunWorkspaceCleanupFanout_AllFailure(t *testing.T) {
	caller := func(_ context.Context, _ string, _ []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		return nil, errors.New("worker offline")
	}
	status, entries := runWorkspaceCleanupFanout(context.Background(), workerTabsFor("w1", "w2"), caller)
	assert.Equal(t, "partial", status)
	require.Len(t, entries, 2)
	for _, e := range entries {
		assert.Equal(t, "failed", e.Status)
	}
}

// TestRunWorkspaceCleanupFanout_NoWorkers covers the empty-tabs case
// (workspace had no tabs at delete time): the hub-side delete is the
// only step, no fan-out is needed, and overall status is "ok".
func TestRunWorkspaceCleanupFanout_NoWorkers(t *testing.T) {
	called := false
	caller := func(_ context.Context, _ string, _ []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		called = true
		return nil, nil
	}
	status, entries := runWorkspaceCleanupFanout(context.Background(), nil, caller)
	assert.Equal(t, "ok", status)
	assert.Empty(t, entries)
	assert.False(t, called, "no workers means caller should not be invoked")
}

// TestRunWorkspaceCleanupFanout_SuccessEntryHoldsOnlyTheWorkerAndStatus pins
// the whole entry of a worker that cleaned up. CleanupWorkspaceResponse
// carries no fields, so the entry states the worker and the outcome and
// nothing else: no empty list, and no error key on a success.
func TestRunWorkspaceCleanupFanout_SuccessEntryHoldsOnlyTheWorkerAndStatus(t *testing.T) {
	caller := func(_ context.Context, _ string, _ []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		return &leapmuxv1.CleanupWorkspaceResponse{}, nil
	}
	_, entries := runWorkspaceCleanupFanout(context.Background(), workerTabsFor("w1"), caller)
	require.Len(t, entries, 1)
	assert.Equal(t, map[string]any{"worker_id": "w1", "status": "ok"}, jsonMap(t, entries[0]))
}

// cleanupDispatcher stands in for the worker's CleanupWorkspace handler and
// records the requests that reach it.
type cleanupDispatcher struct {
	mu       sync.Mutex
	methods  []string
	requests []*leapmuxv1.CleanupWorkspaceRequest
}

func (d *cleanupDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	d.mu.Lock()
	d.methods = append(d.methods, req.GetMethod())
	d.mu.Unlock()
	if req.GetMethod() != leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure {
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		return
	}
	var in leapmuxv1.CleanupWorkspaceRequest
	if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	d.mu.Lock()
	d.requests = append(d.requests, &in)
	d.mu.Unlock()
	_ = w.SendResponse(&leapmuxv1.InnerRpcResponse{})
}

// The production caller sends each worker its own tab identities through the
// worker's CleanupWorkspace procedure. The worker closes exactly the tabs it
// receives, so a tab that loses its type or id on the way is a tab that the
// delete leaves open.
func TestCliCleanupCaller_SendsTheTabIdentitiesToTheWorker(t *testing.T) {
	disp := &cleanupDispatcher{}
	startSpawnIPC(t, &recordingHub{}, disp)
	c, err := control.NewClientFromEnv("")
	require.NoError(t, err)

	tabs := []*leapmuxv1.TabIdent{
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a-1"},
		{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "f-1"},
	}
	resp, err := cliCleanupCaller(c)(t.Context(), "worker-A", tabs)
	require.NoError(t, err)
	assert.NotNil(t, resp, "a success returns the worker's reply")

	disp.mu.Lock()
	defer disp.mu.Unlock()
	assert.Equal(t, []string{leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure}, disp.methods)
	require.Len(t, disp.requests, 1)
	got := disp.requests[0].GetTabs()
	require.Len(t, got, len(tabs))
	for i, want := range tabs {
		assert.Equal(t, want.GetTabType(), got[i].GetTabType())
		assert.Equal(t, want.GetTabId(), got[i].GetTabId())
	}
}

// A worker that refuses the cleanup returns no reply, so the fan-out reports
// that worker as failed instead of reading an empty success.
func TestCliCleanupCaller_ReturnsTheWorkersRefusal(t *testing.T) {
	startSpawnIPC(t, &recordingHub{}, inBandErrorDispatcher{code: codes.Unavailable, message: "worker is shutting down"})
	c, err := control.NewClientFromEnv("")
	require.NoError(t, err)

	resp, err := cliCleanupCaller(c)(t.Context(), "worker-A", nil)
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "worker is shutting down")
}

// TestRunWorkspaceCleanupFanout_RoutesEachWorkerItsOwnTabs pins the routing the
// tab-list shape introduced: CleanupWorkspace no longer takes a workspace id, so
// the fan-out has to hand every worker exactly the tabs IT hosts.
//
// Getting this wrong is not a cosmetic mis-send. A worker acts on the ids it is
// given -- closeTabCommon closes them and drops their worktree links -- and tab
// ids are unique per user, not per worker, so a tab id leaked into the wrong
// worker's list is a live tab on that machine that the request would close.
func TestRunWorkspaceCleanupFanout_RoutesEachWorkerItsOwnTabs(t *testing.T) {
	var (
		mu   sync.Mutex
		seen = map[string][]string{}
	)
	caller := func(_ context.Context, workerID string, tabs []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		ids := make([]string, 0, len(tabs))
		for _, t := range tabs {
			ids = append(ids, t.GetTabId())
		}
		mu.Lock()
		seen[workerID] = ids
		mu.Unlock()
		return &leapmuxv1.CleanupWorkspaceResponse{}, nil
	}

	workerTabs := []*leapmuxv1.WorkerTabs{
		{WorkerId: "w1", Tabs: []*leapmuxv1.TabIdent{
			{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a-1"},
			{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "t-1"},
		}},
		{WorkerId: "w2", Tabs: []*leapmuxv1.TabIdent{
			{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "f-2"},
		}},
	}

	status, _ := runWorkspaceCleanupFanout(context.Background(), workerTabs, caller)
	assert.Equal(t, "ok", status)
	assert.Equal(t, []string{"a-1", "t-1"}, seen["w1"])
	assert.Equal(t, []string{"f-2"}, seen["w2"], "w2 must not be handed w1's tab ids")
}

// TestRunWorkspaceCleanupFanout_EmptyTabGroupIsStillCalled pins the
// best-effort half of the contract.
//
// The hub groups the tabs it read inside the delete transaction, so a worker it
// names normally arrives WITH tabs -- but the wire shape permits an empty group,
// and a worker in the list must still be called rather than skipped. Calling it
// with nothing to close is a harmless no-op the reconciler covers; skipping it
// would drop that worker from the per-worker status the user is shown.
func TestRunWorkspaceCleanupFanout_EmptyTabGroupIsStillCalled(t *testing.T) {
	var (
		mu     sync.Mutex
		called = map[string]int{}
	)
	caller := func(_ context.Context, workerID string, tabs []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		assert.Emptyf(t, tabs, "%s arrived with an empty group, so it must be called with no tabs", workerID)
		mu.Lock()
		called[workerID]++
		mu.Unlock()
		return &leapmuxv1.CleanupWorkspaceResponse{}, nil
	}

	status, entries := runWorkspaceCleanupFanout(context.Background(),
		[]*leapmuxv1.WorkerTabs{{WorkerId: "w-empty"}}, caller)

	assert.Equal(t, "ok", status)
	assert.Equal(t, 1, called["w-empty"], "a worker with an empty tab group must still be called")
	require.Len(t, entries, 1)
	assert.Equal(t, "w-empty", entries[0].WorkerID)
}

// TestRunWorkspaceCleanupFanout_ContextPropagates verifies the
// per-worker call receives the same context the CLI was given
// (carries deadlines, cancellation). Important so a Ctrl-C between
// workers cancels the in-flight call.
func TestRunWorkspaceCleanupFanout_ContextPropagates(t *testing.T) {
	type ctxKey string
	const key ctxKey = "k"
	parent := context.WithValue(context.Background(), key, "v")

	caller := func(ctx context.Context, _ string, _ []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		assert.Equal(t, "v", ctx.Value(key), "fan-out must propagate the caller's context")
		return &leapmuxv1.CleanupWorkspaceResponse{}, nil
	}
	_, _ = runWorkspaceCleanupFanout(parent, workerTabsFor("w1"), caller)
}

// TestRunWorkspaceList_InsideWorkerSpawn is the end-to-end regression
// test for `leapmux control workspace list` run from inside a
// worker-spawned agent. The spawn injects LEAPMUX_CONTROL_USER_ID into
// every agent process (see controlipc/server.go); the command must
// ignore it and issue exactly one hub call. It used to bind the value
// to a --user-id flag whose resolver leg called the (now-deleted)
// hub GetUser RPC -- which the agent's delegation bearer may not
// invoke -- aborting an otherwise-legal ListWorkspaces with
// `resolve_failed`.
func TestRunWorkspaceList_InsideWorkerSpawn(t *testing.T) {
	// No worker.* call, so the spawn needs no local dispatcher.
	hub := &recordingHub{}
	startSpawnIPC(t, hub, nil)
	// The worker injects this into every spawned agent (see
	// controlipc.EnvVars).
	t.Setenv("LEAPMUX_CONTROL_USER_ID", "u-spawn")

	data := runControl(t, "workspace", "list").Data(t)
	rows, ok := data["workspaces"].([]any)
	require.True(t, ok, "a list lives under its plural noun: %v", data)
	require.Len(t, rows, 1)
	// The whole row, so a field that the struct drops or renames fails
	// here. The stub sends no created_at, and an absent instant is omitted.
	assert.Equal(t, map[string]any{"id": "ws-1", "created_by": "u-spawn", "title": "First"}, rows[0])
	assert.Equal(t, []string{leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure}, hub.called(),
		"a session-scoped list resolves no entity-id env var, and it does not ask for the archived workspaces")
}

// workerTabsFor builds the per-worker fan-out shape for tests that only care
// about which workers are called, not which tabs each gets.
func workerTabsFor(workerIDs ...string) []*leapmuxv1.WorkerTabs {
	out := make([]*leapmuxv1.WorkerTabs, 0, len(workerIDs))
	for _, wid := range workerIDs {
		out = append(out, &leapmuxv1.WorkerTabs{WorkerId: wid})
	}
	return out
}

// `workspace get` and `workspace list` print created_at as the same formatted
// string every other listing verb prints, not as a protojson Timestamp object,
// and omit it when the hub sends none.
func TestWorkspaceRowOf_PrintsCreatedAtAsAString(t *testing.T) {
	created := time.Date(2026, 10, 1, 12, 30, 0, 0, time.UTC)
	titles := map[string]string{"ws-1": "First"}
	row := jsonMap(t, workspaceRowOf(&leapmuxv1.Workspace{
		Id: "ws-1", CreatedBy: "u-1", CreatedAt: timestamppb.New(created),
	}, titles))
	assert.Equal(t, map[string]any{
		"id":         "ws-1",
		"created_by": "u-1",
		"title":      "First",
		"created_at": timefmt.Format(created),
	}, row)

	row = jsonMap(t, workspaceRowOf(&leapmuxv1.Workspace{Id: "ws-2"}, titles))
	assert.NotContains(t, row, "created_at", "an absent timestamp is omitted, not printed as the epoch")
}

// TestWorkspaceRowOf_CarriesEveryFieldOfWorkspace is the tripwire for the
// explicit row. A field that the Workspace message gains prints nowhere until
// workspaceRowOf prints it, and an operator's script then reads an absent
// key, not an error.
func TestWorkspaceRowOf_CarriesEveryFieldOfWorkspace(t *testing.T) {
	// The key that prints each field. The Hub needs the revision only to refuse
	// a rename that is based on an old title, so no command prints it.
	keys := map[string]string{
		"id": "id", "created_by": "created_by", "sealed_meta": "title", "pinned": "pinned",
		"archive_state": "archived", "created_at": "created_at", "revision": "",
	}
	fields := (&leapmuxv1.Workspace{}).ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		assert.Contains(t, keys, string(fields.Get(i).Name()), "add the new field to workspaceRowOf, or state here why no command prints it")
	}
	assert.Len(t, keys, fields.Len())

	created := time.Date(2026, 10, 1, 12, 30, 0, 0, time.UTC)
	workspace := &leapmuxv1.Workspace{
		Id: "ws-1", CreatedBy: "u-1", SealedMeta: []byte("sealed"), Pinned: true, CreatedAt: timestamppb.New(created), Revision: 7,
		ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
	}
	want := map[string]any{
		"id": "ws-1", "created_by": "u-1", "title": "First", "pinned": true, "archived": true, "created_at": timefmt.Format(created),
	}
	assert.Equal(t, want, jsonMap(t, workspaceRowOf(workspace, map[string]string{"ws-1": "First"})))

	want["title"], want["locked"] = "(locked)", true
	assert.Equal(t, want, jsonMap(t, workspaceRowOf(workspace, nil)), "a title that nobody opened reads as locked")

	workspace.Pinned = false
	workspace.ArchiveState = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
	delete(want, "pinned")
	delete(want, "archived")
	assert.Equal(t, want, jsonMap(t, workspaceRowOf(workspace, nil)))
}

func TestLiveTabsOfWorkspace_SortedDeterministicallyAndIncludesFloatingWindows(t *testing.T) {
	rootID := fullTestID("root-ws")
	fwRootID := fullTestID("fw-root")
	b := newStateBuilder().
		workspace("ws-1", rootID).
		leafNode(rootID, "", "a0").
		leafNode(fwRootID, "", "a0").
		tab("tab-z", rootID, leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab("tab-a", fwRootID, leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tab("tab-m", rootID, leapmuxv1.TabType_TAB_TYPE_FILE).
		floatingWindow("fw-1", "ws-1", fwRootID, 0, 0, 640, 420, 1)

	got := liveTabsOfWorkspace(b.indexed(), "ws-1")
	require.Len(t, got, 3)
	assert.Equal(t, []string{"tab-a", "tab-m", "tab-z"}, []string{got[0].TabID, got[1].TabID, got[2].TabID})
}

type funcHubClient func(ctx context.Context, userID userid.UserID, procedure string, payload []byte) ([]byte, error)

func (f funcHubClient) CallInner(ctx context.Context, userID userid.UserID, procedure string, payload []byte) ([]byte, error) {
	return f(ctx, userID, procedure, payload)
}

func TestWorkspaceUnarchive_NonexistentExplicitIDReturnsNotFound(t *testing.T) {
	missingID := fullTestID("missing-ws")
	customHub := funcHubClient(func(_ context.Context, _ userid.UserID, procedure string, payload []byte) ([]byte, error) {
		switch procedure {
		case leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure:
			return nil, connect.NewError(connect.CodeNotFound, "workspace not found")
		case leapmuxv1connect.SectionServiceListSectionsProcedure:
			return proto.Marshal(&leapmuxv1.ListSectionsResponse{
				Sections: []*leapmuxv1.Section{
					{Id: "sec-prog", Name: "In progress", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS},
					{Id: "sec-arch", Name: "Archived", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED},
				},
			})
		default:
			return nil, connect.NewError(connect.CodePermissionDenied, "unexpected procedure: "+procedure)
		}
	})
	startSpawnIPC(t, &recordingHub{}, nil, func(r *controlipc.Router) {
		r.Hub = customHub
	})

	o := runControl(t, "workspace", "unarchive", "id:"+missingID)
	o.requireFailure(t, cli.CodeNotFound)
}

func TestWorkspaceGet_ExplicitIDCallsGetWorkspaceOnce(t *testing.T) {
	wsID := fullTestID("ws-1")
	var (
		mu    sync.Mutex
		calls []string
	)
	customHub := funcHubClient(func(_ context.Context, _ userid.UserID, procedure string, _ []byte) ([]byte, error) {
		mu.Lock()
		calls = append(calls, procedure)
		mu.Unlock()
		if procedure == leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure {
			return proto.Marshal(&leapmuxv1.GetWorkspaceResponse{
				Workspace: &leapmuxv1.Workspace{Id: wsID, SealedMeta: fakeSealedTitle("Alpha")},
			})
		}
		return nil, connect.NewError(connect.CodePermissionDenied, "unexpected procedure: "+procedure)
	})
	startSpawnIPC(t, &recordingHub{}, nil, func(r *controlipc.Router) {
		r.Hub = customHub
	})

	data := runControl(t, "workspace", "get", "id:"+wsID).Data(t)
	assert.Equal(t, wsID, data["id"])
	assert.Equal(t, "Alpha", data["title"])
	assert.Equal(t, []string{leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure}, calls)
}

func TestWorkspaceMove_ValidatesPositionFlagsBeforeDialing(t *testing.T) {
	hub := &recordingHub{}
	startSpawnIPC(t, hub, nil)

	o := runControl(t, "workspace", "move", "ws-1")
	f := o.requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "specify --section or a position flag")
	assert.Empty(t, hub.called())

	o = runControl(t, "workspace", "move", "ws-1", "--section", "In progress", "--first", "--last")
	o.requireFailure(t, cli.CodeUsage)
	assert.Empty(t, hub.called())

	o = runControl(t, "workspace", "move", "ws-1", "--section", "In progress", "--before", "   ")
	o.requireFailure(t, cli.CodeUsage)
	assert.Empty(t, hub.called())
}

func TestWorkspaceMove_OptionalSectionReordersWithinCurrentSection(t *testing.T) {
	ws1 := fullTestID("ws-move-1")
	ws2 := fullTestID("ws-move-2")
	var (
		mu       sync.Mutex
		moveReqs []*leapmuxv1.MoveWorkspaceRequest
	)
	customHub := funcHubClient(func(_ context.Context, _ userid.UserID, procedure string, payload []byte) ([]byte, error) {
		switch procedure {
		case leapmuxv1connect.SectionServiceListSectionsProcedure:
			return proto.Marshal(&leapmuxv1.ListSectionsResponse{
				Sections: []*leapmuxv1.Section{
					{Id: "sec-prog", Name: "In progress", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS},
					{Id: "sec-arch", Name: "Archived", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED},
				},
				Items: []*leapmuxv1.SectionItem{
					{SectionId: "sec-arch", WorkspaceId: ws2, Position: "m"},
					{SectionId: "sec-arch", WorkspaceId: ws1, Position: "n"},
				},
			})
		case leapmuxv1connect.WorkspaceServiceMoveWorkspaceProcedure:
			var in leapmuxv1.MoveWorkspaceRequest
			if err := proto.Unmarshal(payload, &in); err != nil {
				return nil, err
			}
			mu.Lock()
			moveReqs = append(moveReqs, &in)
			mu.Unlock()
			return proto.Marshal(&leapmuxv1.MoveWorkspaceResponse{})
		default:
			return nil, connect.NewError(connect.CodeUnimplemented, "unexpected procedure: "+procedure)
		}
	})
	startSpawnIPC(t, &recordingHub{}, nil, func(r *controlipc.Router) {
		r.Hub = customHub
	})

	data := runControl(t, "workspace", "move", "id:"+ws1, "--first").Data(t)
	assert.Equal(t, ws1, data["id"])
	assert.Equal(t, "sec-arch", data["section_id"])
	assert.Equal(t, "Archived", data["section_name"])
	assert.NotEmpty(t, data["position"])

	require.Len(t, moveReqs, 1)
	assert.Equal(t, ws1, moveReqs[0].GetWorkspaceId())
	assert.Equal(t, "sec-arch", moveReqs[0].GetSectionId())
	assert.Less(t, moveReqs[0].GetPosition(), "m", "--first must rank before the existing first workspace in the same section")
}

type deleteGuardDispatcher struct {
	mu                sync.Mutex
	inspectErrCode    codes.Code
	inspectErrorHint  string
	inspectAdvisory   string
	workingAgent      bool
	dirtyWorktree     bool
	sharedPath        string
	inspectCloseCalls int
	// The tab IDs of every activity check and of every checkout inspection, in request order.
	activityProbes  [][]string
	inspectedTabs   [][]string
	cleanup         *leapmuxv1.CleanupWorkspaceResponse
	cleanupRequests []*leapmuxv1.CleanupWorkspaceRequest
}

func (d *deleteGuardDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var in leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		d.activityProbes = append(d.activityProbes, in.GetTabIds())
		state := leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
		if d.workingAgent {
			state = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
		}
		agents := make([]*leapmuxv1.AgentInfo, 0, len(in.GetTabIds()))
		for _, id := range in.GetTabIds() {
			agents = append(agents, &leapmuxv1.AgentInfo{Id: id, ActivityState: state})
		}
		writeProtoResponse(rw, &leapmuxv1.ListAgentsResponse{Agents: agents})
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		d.inspectCloseCalls++
		if d.inspectErrCode != codes.OK {
			_ = rw.SendError(int32(d.inspectErrCode), "git inspect failed")
			return
		}
		var in leapmuxv1.InspectTabsCloseRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		inspected := make([]string, 0, len(in.GetTabs()))
		for _, tab := range in.GetTabs() {
			inspected = append(inspected, tab.GetTabId())
		}
		d.inspectedTabs = append(d.inspectedTabs, inspected)
		items := make([]*leapmuxv1.TabCloseInspection, 0, len(in.GetTabs()))
		for _, tab := range in.GetTabs() {
			item := &leapmuxv1.TabCloseInspection{Tab: tab, AdvisoryHint: d.inspectAdvisory, WorkingDir: d.sharedPath}
			switch {
			case d.inspectErrorHint != "":
				item.ErrorHint = d.inspectErrorHint
			case d.dirtyWorktree:
				item.ShouldPrompt = true
				item.IsWorktree = true
				item.BranchName = "feature/wip"
				item.WorktreePath = d.sharedPath
				item.GitState = &leapmuxv1.BranchGitState{HasUncommittedChanges: true}
			default:
				item.GitState = &leapmuxv1.BranchGitState{}
			}
			items = append(items, item)
		}
		writeProtoResponse(rw, closeCheckoutFixture(items))
	case leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure:
		var request leapmuxv1.CleanupWorkspaceRequest
		if err := proto.Unmarshal(req.GetPayload(), &request); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.cleanupRequests = append(d.cleanupRequests, &request)
		writeProtoResponse(rw, d.cleanup)
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

// closeCheckoutFixture gives tests with a single checkout per tab the
// full review alongside the per-tab inspection. Tabs on one checkout
// share a single review.
func closeCheckoutFixture(items []*leapmuxv1.TabCloseInspection) *leapmuxv1.InspectTabsCloseResponse {
	review := &leapmuxv1.InspectTabsCloseResponse{Items: items}
	byPath := map[string]*leapmuxv1.TabCloseCheckoutReview{}
	for _, item := range items {
		if item == nil || item.GetErrorHint() != "" || item.GetGitState() == nil {
			continue
		}
		path := item.GetWorktreePath()
		if path == "" {
			path = item.GetWorkingDir()
		}
		checkout := byPath[path]
		if checkout == nil {
			target := leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH
			if item.GetIsWorktree() {
				target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE
			}
			disposition := leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_STILL_IN_USE
			if item.GetShouldPrompt() {
				disposition = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED
			}
			checkout = &leapmuxv1.TabCloseCheckoutReview{
				Target: target, CheckoutPath: path, BranchName: item.GetBranchName(), GitState: item.GetGitState(), Disposition: disposition,
			}
			byPath[path] = checkout
			review.Checkouts = append(review.Checkouts, checkout)
		}
		checkout.Tabs = append(checkout.Tabs, item.GetTab())
	}
	return review
}

func TestWorkspaceDeleteGuard_FailsClosedAndPrioritizesBusyTabs(t *testing.T) {
	rootID := fullTestID("root-ws")
	tabID := fullTestID("ag-guard")

	buildState := func() *leapmuxv1.LayoutStateSnapshot {
		return newStateBuilder().
			workspace("ws-1", rootID).
			leafNode(rootID, "", "a0").
			tabOnWorker(tabID, rootID, "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st
	}

	t.Run("fails closed on non-unavailable InspectTabsClose error", func(t *testing.T) {
		disp := &deleteGuardDispatcher{inspectErrCode: codes.Internal}
		hub := &recordingHub{workers: workerRows("worker-A"), layout: buildState()}
		startSpawnIPC(t, hub, disp)

		o := runControl(t, "workspace", "delete", "ws-1")
		f := o.Failure(t)
		assert.Equal(t, cli.CodeInternal, f.Code)
		assert.Contains(t, f.Message, "git inspect failed")
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})

	t.Run("fails closed on non-empty error_hint from InspectTabsClose", func(t *testing.T) {
		disp := &deleteGuardDispatcher{
			inspectErrorHint: "git state unavailable: dubious ownership",
		}
		hub := &recordingHub{workers: workerRows("worker-A"), layout: buildState()}
		startSpawnIPC(t, hub, disp)

		o := runControl(t, "workspace", "delete", "ws-1")
		f := o.requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, f.Message, "dubious ownership")
		assert.Equal(t, 1, disp.inspectCloseCalls)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})

	t.Run("does not inspect a workspace containing only a native transcript", func(t *testing.T) {
		b := newStateBuilder().
			workspace("ws-1", rootID).
			leafNode(rootID, "", "a0").
			nativeTabOnWorker(tabID, fullTestID("native-root-elsewhere"), rootID, "worker-A")
		disp := &deleteGuardDispatcher{inspectErrorHint: "native transcript has no checkout"}
		hub := &recordingHub{workers: workerRows("worker-A"), layout: b.st}
		startSpawnIPC(t, hub, disp)

		// This fixture denies the final owner-only deletion, after the preflight.
		failure := runControl(t, "workspace", "delete", "ws-1").requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, failure.Message, leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
		assert.Zero(t, disp.inspectCloseCalls)
	})

	t.Run("busy tab takes priority over dirty worktree", func(t *testing.T) {
		disp := &deleteGuardDispatcher{
			workingAgent:  true,
			dirtyWorktree: true,
			sharedPath:    "/repo/wip",
		}
		hub := &recordingHub{workers: workerRows("worker-A"), layout: buildState()}
		startSpawnIPC(t, hub, disp)

		o := runControl(t, "workspace", "delete", "ws-1")
		f := o.requireFailure(t, cli.CodeTabBusyRefused)
		assert.Contains(t, f.Message, "agent turn is in progress")
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})

	t.Run("reports a comparison advisory before the workspace deletion", func(t *testing.T) {
		disp := &deleteGuardDispatcher{
			inspectAdvisory: "could not check for unpushed commits before closing",
			sharedPath:      "/repo/checkout",
		}
		hub := &recordingHub{workers: workerRows("worker-A"), layout: buildState()}
		startSpawnIPC(t, hub, disp)

		outcome := runControl(t, "workspace", "delete", "ws-1")
		assert.Contains(t, outcome.Stderr, "warning: could not check for unpushed commits before closing (/repo/checkout)")
		// The fixture grants inspection, but its local delegation denies
		// the deletion RPC. Reaching that gate proves the advisory allowed
		// the command to continue.
		failure := outcome.requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, failure.Message, leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})

	t.Run("shares a checkout within one Worker and inspects another Worker independently", func(t *testing.T) {
		disp := &deleteGuardDispatcher{
			dirtyWorktree: true,
			sharedPath:    "/repo/same-path",
		}
		startSpawnIPC(t, &recordingHub{}, disp)
		c, err := control.NewClientFromEnv("")
		require.NoError(t, err)
		ipcClient, ok := c.(*control.WorkerIPCClient)
		require.True(t, ok)

		// Within one Worker, two sibling tabs sharing /repo/same-path issue one
		// InspectTabsClose call and report one deduplicated dirty reason.
		refs := []layoutTabRef{
			{TabID: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			{TabID: fullTestID("ag-sib"), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		}
		w := workerCall{ipc: ipcClient, workerID: "worker-A"}
		reviewA, err := inspectTabsCloseOnChannel(t.Context(), w, refs)
		require.NoError(t, err)
		dirtyA, err := dirtyCloseReasonsFromReview(reviewA)
		require.NoError(t, err)
		require.Len(t, dirtyA, 1)
		assert.Equal(t, 1, disp.inspectCloseCalls, "sibling tabs on the same Worker should share one InspectTabsClose RPC")

		// A separate Worker invocation inspects /repo/same-path again.
		reviewB, err := inspectTabsCloseOnChannel(t.Context(), w, refs[:1])
		require.NoError(t, err)
		dirtyB, err := dirtyCloseReasonsFromReview(reviewB)
		require.NoError(t, err)
		require.Len(t, dirtyB, 1)
		assert.Equal(t, 2, disp.inspectCloseCalls, "each Worker must inspect /repo/same-path independently")
	})
}

func TestWorkspaceDelete_ReportsPendingCleanupAndUsesAuthoritativeLateTabs(t *testing.T) {
	lateTab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: fullTestID("late-terminal")}
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprint(pending), func(t *testing.T) {
			state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
			hub := &recordingHub{layout: state, workers: workerRows("worker-A")}
			hub.deleteWorkspace = func(request *leapmuxv1.DeleteWorkspaceRequest) (*leapmuxv1.DeleteWorkspaceResponse, error) {
				assert.Equal(t, "ws-1", request.GetWorkspaceId())
				return &leapmuxv1.DeleteWorkspaceResponse{
					WorkerTabs: []*leapmuxv1.WorkerTabs{{WorkerId: "worker-A", Tabs: []*leapmuxv1.TabIdent{lateTab}}},
				}, nil
			}
			worker := &deleteGuardDispatcher{cleanup: &leapmuxv1.CleanupWorkspaceResponse{}}
			if pending {
				worker.cleanup.PendingTabs = []*leapmuxv1.TabIdent{lateTab}
			}
			harness := startHubChannelHarness(t, hub, worker)
			out := runControl(t, "workspace", "delete", "id:ws-1", "--hub", harness.url).Data(t)
			cleanup := out["cleanup"].([]any)
			require.Len(t, cleanup, 1)
			row := cleanup[0].(map[string]any)
			if pending {
				assert.Equal(t, "partial", out["status"])
				assert.Equal(t, "pending", row["status"])
				assert.Equal(t, []any{lateTab.GetTabId()}, row["pending_tabs"])
			} else {
				assert.Equal(t, "ok", out["status"])
				assert.Equal(t, "ok", row["status"])
			}
			worker.mu.Lock()
			defer worker.mu.Unlock()
			require.Zero(t, worker.inspectCloseCalls, "the late tab was absent at preflight")
			require.Len(t, worker.cleanupRequests, 1)
			require.Len(t, worker.cleanupRequests[0].GetTabs(), 1)
			assert.True(t, proto.Equal(lateTab, worker.cleanupRequests[0].GetTabs()[0]))
		})
	}
}

// The Worker cannot resolve a checkout for a native transcript, and the Hub
// keeps such a view out of the Worker teardown. The delete preflight therefore
// selects ordinary tabs only, so a workspace that holds only views deletes.
func TestWorkspaceDeleteSkipsNativeTranscriptPreflight(t *testing.T) {
	targetRoot, otherRoot := fullTestID("target-root"), fullTestID("other-root")
	ordinaryRoot, view := fullTestID("native-root"), fullTestID("native-view")
	const checkoutError = "The Worker could not resolve the tab's checkout references"

	t.Run("a workspace that holds only a native view", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-1", targetRoot).leafNode(targetRoot, "", "a0").
			workspace("ws-2", otherRoot).leafNode(otherRoot, "", "a0").
			tabOnWorker(ordinaryRoot, otherRoot, "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			nativeTabOnWorker(view, ordinaryRoot, targetRoot, "worker-A").st
		hub := &recordingHub{layout: state, workers: workerRows("worker-A")}
		hub.deleteWorkspace = func(request *leapmuxv1.DeleteWorkspaceRequest) (*leapmuxv1.DeleteWorkspaceResponse, error) {
			assert.Equal(t, "ws-1", request.GetWorkspaceId())
			return &leapmuxv1.DeleteWorkspaceResponse{}, nil
		}
		worker := &deleteGuardDispatcher{inspectErrorHint: checkoutError}
		harness := startHubChannelHarness(t, hub, worker)

		out := runControl(t, "workspace", "delete", "id:ws-1", "--hub", harness.url).Data(t)

		assert.Equal(t, "ok", out["status"])
		deletes := 0
		for _, procedure := range hub.called() {
			if procedure == leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure {
				deletes++
			}
		}
		assert.Equal(t, 1, deletes)
		worker.mu.Lock()
		defer worker.mu.Unlock()
		assert.Empty(t, worker.activityProbes, "no tab of this workspace needs an activity check")
		assert.Zero(t, worker.inspectCloseCalls, "the view has no checkout to inspect")
		assert.Empty(t, worker.cleanupRequests, "the Hub lists no tab for the Worker to clean up")
	})

	t.Run("a busy ordinary agent next to the view", func(t *testing.T) {
		busy := fullTestID("busy-agent")
		state := newStateBuilder().
			workspace("ws-1", targetRoot).leafNode(targetRoot, "", "a0").
			workspace("ws-2", otherRoot).leafNode(otherRoot, "", "a0").
			tabOnWorker(ordinaryRoot, otherRoot, "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabOnWorker(busy, targetRoot, "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			nativeTabOnWorker(view, ordinaryRoot, targetRoot, "worker-A").st
		hub := &recordingHub{layout: state, workers: workerRows("worker-A")}
		worker := &deleteGuardDispatcher{workingAgent: true, inspectErrorHint: checkoutError}
		harness := startHubChannelHarness(t, hub, worker)

		runControl(t, "workspace", "delete", "id:ws-1", "--hub", harness.url).requireFailure(t, cli.CodeTabBusyRefused)

		worker.mu.Lock()
		defer worker.mu.Unlock()
		assert.Equal(t, [][]string{{busy}}, worker.activityProbes, "only the ordinary tab gets an activity check")
		assert.Equal(t, [][]string{{busy}}, worker.inspectedTabs, "only the ordinary tab gets a checkout inspection")
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})
}

// The Hub stores only sealed titles, so each command that shows, selects, or changes a
// title does it on this computer.
func TestWorkspaceCommands_SealAndOpenTheTitles(t *testing.T) {
	hub, userID := signInToAccountHub(t)
	created := runControl(t, "workspace", "create", " Alpha ").Data(t)
	alpha := created["id"].(string)
	assert.Equal(t, "Alpha", created["title"])
	beta := runControl(t, "workspace", "create", "Beta").Data(t)["id"].(string)

	stored, err := hub.Store.Workspaces().GetByID(t.Context(), alpha)
	require.NoError(t, err)
	assert.Equal(t, userID, stored.OwnerUserID)
	assert.NotContains(t, string(stored.SealedMeta), "Alpha", "the Hub must not learn the title")

	rows := func(args ...string) map[string]map[string]any {
		t.Helper()
		byID := map[string]map[string]any{}
		for _, row := range runControl(t, append([]string{"workspace", "list"}, args...)...).Data(t)["workspaces"].([]any) {
			byID[row.(map[string]any)["id"].(string)] = row.(map[string]any)
		}
		return byID
	}

	renamed := runControl(t, "workspace", "rename", "title:Alpha", "Gamma").Data(t)
	assert.Equal(t, map[string]any{"id": alpha, "title": "Gamma"}, renamed)
	runControl(t, "workspace", "rename", "title:Alpha", "Delta").requireFailure(t, cli.CodeNotFound)
	runControl(t, "workspace", "rename", "id:"+alpha, "Gamma 2").ok(t)
	runControl(t, "workspace", "rename", "title:Gamma 2", "Gamma").ok(t)

	assert.Equal(t, map[string]any{"id": beta, "pinned": true}, runControl(t, "workspace", "pin", "title:Beta").Data(t))
	assert.Equal(t, true, rows()[beta]["pinned"])
	runControl(t, "workspace", "unpin", "Beta").ok(t)
	assert.NotContains(t, rows()[beta], "pinned")

	runControl(t, "workspace", "archive", "title:Gamma").ok(t)
	assert.NotContains(t, rows(), alpha)
	all := rows("--archived")
	require.Len(t, all, 2)
	assert.Equal(t, "Gamma", all[alpha]["title"])
	assert.Equal(t, true, all[alpha]["archived"])
	assert.NotContains(t, all[beta], "archived")

	assert.Equal(t, alpha, runControl(t, "workspace", "unarchive", "title:Gamma").Data(t)["id"], "a title also selects an archived workspace")
	assert.Equal(t, "Gamma", rows()[alpha]["title"])

	for _, invalid := range []string{" ", "\u0000", strings.Repeat("x", 2000)} {
		runControl(t, "workspace", "rename", "id:"+alpha, invalid).requireFailure(t, cli.CodeUsage)
		runControl(t, "workspace", "create", invalid).requireFailure(t, cli.CodeUsage)
	}
	assert.Len(t, rows("--archived"), 2)
}

func TestWorkspaceCommands_WithoutTheKeyTitlesAreLocked(t *testing.T) {
	hub, _ := signInToAccountHub(t)
	id := runControl(t, "workspace", "create", "Alpha").Data(t)["id"].(string)
	recoveryKey := runControl(t, "workspace", "recovery-key", "export").Data(t)["recovery_key"].(string)
	file := filepath.Join(t.TempDir(), "recovery-key.txt")
	assert.Equal(t, map[string]any{"output": file}, runControl(t, "workspace", "recovery-key", "export", "--output", file).Data(t))
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, recoveryKey+"\n", string(content))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(file)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	assert.Equal(t, recoveryKey+"\n", runControlText(t, "workspace", "recovery-key", "export").Stdout, "the text form is the key alone")

	require.NoError(t, control.DeleteAccountKeys(hub.URL))
	row := runControl(t, "workspace", "list").Data(t)["workspaces"].([]any)[0].(map[string]any)
	assert.Equal(t, "(locked)", row["title"])
	assert.Equal(t, true, row["locked"])
	assert.Equal(t, "(locked)", runControl(t, "workspace", "get", "id:"+id).Data(t)["title"])

	locked := runControl(t, "workspace", "archive", "title:Alpha").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, strings.Join(locked.Hints, "\n"), "cannot open the title of 1 of your workspaces")
	for _, args := range [][]string{{"rename", "id:" + id, "Beta"}, {"create", "Beta"}, {"recovery-key", "export"}} {
		failure := runControl(t, append([]string{"workspace"}, args...)...).requireFailure(t, cli.CodeConflict)
		assert.Contains(t, strings.Join(failure.Hints, "\n"), "recovery-key import", args)
	}

	runControlIn(t, "no key", "workspace", "recovery-key", "import", "-", "--json").requireFailure(t, cli.CodeUsage)
	runControl(t, "workspace", "recovery-key", "import", filepath.Join(t.TempDir(), "absent")).requireFailure(t, cli.CodeUsage)
	imported := runControlIn(t, recoveryKey+"\n", "workspace", "recovery-key", "import", "-", "--json").Data(t)
	assert.Equal(t, map[string]any{"imported": true, "older": false}, imported)
	assert.Equal(t, "Alpha", runControl(t, "workspace", "get", "id:"+id).Data(t)["title"])

	require.NoError(t, control.DeleteAccountKeys(hub.URL))
	runControl(t, "workspace", "recovery-key", "import", file).ok(t)
	assert.Equal(t, "Alpha", runControl(t, "workspace", "get", "id:"+id).Data(t)["title"])
}

func TestWorkspaceRecoveryKeyImport_SaysThatAnOlderKeyHelpsOnlyInPart(t *testing.T) {
	hub, userID := signInToAccountHub(t)
	old := runControl(t, "workspace", "create", "Old").Data(t)["id"].(string)
	recoveryKey := runControl(t, "workspace", "recovery-key", "export").Data(t)["recovery_key"].(string)

	// Another device replaces the key, and it renames nothing.
	first, err := seal.ParseRecoveryKey(recoveryKey)
	require.NoError(t, err)
	second, err := seal.NewMetadataKey(2)
	require.NoError(t, err)
	client, err := control.NewClientOrAnonymous(hub.URL)
	require.NoError(t, err)
	_, err = client.AccountKeyService().AdvanceAccountKeyEpoch(t.Context(), &leapmuxv1.AdvanceAccountKeyEpochRequest{
		ExpectedEpoch: 1, ExpectedKeyFingerprint: seal.KeyFingerprint(first.GetKeys()[0]), KeyFingerprint: seal.KeyFingerprint(second), StartOver: true,
	})
	require.NoError(t, err)
	envelope, err := seal.SealWorkspaceMeta(second, userID, fullTestID("new"), &leapmuxv1.WorkspacePrivateMeta{Title: "New"})
	require.NoError(t, err)
	_, err = client.WorkspaceService().CreateWorkspace(t.Context(), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: fullTestID("new"), SealedMeta: envelope})
	require.NoError(t, err)

	out := runControlIn(t, recoveryKey, "workspace", "recovery-key", "import", "-")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	const notice = "This Recovery Key is older than your current key. Titles that a newer key sealed stay locked."
	assert.Contains(t, out.Stdout, notice)
	titles := map[string]any{}
	for _, row := range runControl(t, "workspace", "list").Data(t)["workspaces"].([]any) {
		titles[row.(map[string]any)["id"].(string)] = row.(map[string]any)["title"]
	}
	assert.Equal(t, map[string]any{old: "Old", fullTestID("new"): "(locked)"}, titles)
	runControl(t, "workspace", "rename", "id:"+old, "Renamed").requireFailure(t, cli.CodeConflict)
}

func TestWorkspaceRecoveryKeyStartOver(t *testing.T) {
	hub, _ := signInToAccountHub(t)
	runControl(t, "workspace", "recovery-key", "start-over", "--yes").requireFailure(t, cli.CodeNotFound)
	old := runControl(t, "workspace", "create", "Old").Data(t)["id"].(string)

	f := runControl(t, "workspace", "recovery-key", "start-over").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "starting over requires --yes. After it, you cannot read the titles of your existing workspaces, unless a Worker that still has the old key connects again. The workspaces and their tabs stay", f.Message)
	assert.Equal(t, []string{"leapmux workspace recovery-key import"}, f.Hints)
	f = runControl(t, "workspace", "recovery-key", "start-over", "--yes").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "this computer has the current key")

	require.NoError(t, control.DeleteAccountKeys(hub.URL))
	runControl(t, "workspace", "create", "New").requireFailure(t, cli.CodeConflict)
	assert.Equal(t, map[string]any{"started_over": true}, runControl(t, "workspace", "recovery-key", "start-over", "--yes").Data(t))
	runControl(t, "workspace", "create", "New").ok(t)
	assert.Equal(t, "(locked)", runControl(t, "workspace", "get", "id:"+old).Data(t)["title"])
	runControl(t, "workspace", "rename", "id:"+old, "Old again").ok(t)
	assert.Equal(t, "Old again", runControl(t, "workspace", "get", "id:"+old).Data(t)["title"], "a rename seals the title with the new key")
}

// An agent runs in a tab. An explicit --hub would use the sign-in of the user, so the command
// refuses it there also.
func TestWorkspaceRecoveryKeyStartOver_RefusesATab(t *testing.T) {
	hub, _ := signInToAccountHub(t)
	t.Setenv("LEAPMUX_CONTROL_SOCK", "unix:/nonexistent")
	f := runControl(t, "workspace", "recovery-key", "start-over", "--yes", "--hub", hub.URL).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "this command does not run inside a LeapMux tab", f.Message)
	assert.Zero(t, hub.Calls(leapmuxv1connect.AccountKeyServiceGetAccountKeyHeadProcedure))
}

// A process in a tab has no key, and the Hub refuses its change of a workspace also. The
// command says so before it calls the Hub.
func TestWorkspaceCommands_AProcessInATabCannotUseTheKey(t *testing.T) {
	for _, args := range [][]string{
		{"workspace", "create", "Alpha"},
		{"workspace", "rename", "id:ws-1", "Alpha"},
		{"workspace", "recovery-key", "export"},
		{"workspace", "recovery-key", "import", "-"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			hub := &recordingHub{}
			startSpawnIPC(t, hub, nil)
			failure := runControlIn(t, "LMXR1-x", append(args, "--json")...).requireFailure(t, cli.CodePermissionDenied)
			assert.Contains(t, failure.Message, "a process in a LeapMux tab cannot")
			assert.Contains(t, strings.Join(failure.Hints, "\n"), "--hub")
			for _, procedure := range hub.called() {
				assert.Contains(t, []string{
					leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, leapmuxv1connect.WorkspaceServiceListArchivedWorkspacesProcedure,
				}, procedure)
			}
		})
	}
}

// scratchWorker is a Worker whose tabs work in scratch folders.
type scratchWorker struct {
	mu sync.Mutex
	// agents maps each agent to its scratch folder. An agent without an entry is unknown.
	agents map[string]string
	// folders holds the pages of ListScratchFolders.
	folders    [][]*leapmuxv1.ScratchFolder
	cleanupErr bool
	deleteErr  string
	calls      []string
}

func (w *scratchWorker) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var in leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		resp := &leapmuxv1.ListAgentsResponse{}
		for _, id := range in.GetTabIds() {
			if scratchID, known := w.agents[id]; known {
				resp.Agents = append(resp.Agents, &leapmuxv1.AgentInfo{Id: id, ScratchId: scratchID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE})
			}
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		var in leapmuxv1.InspectTabsCloseRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		items := make([]*leapmuxv1.TabCloseInspection, 0, len(in.GetTabs()))
		for _, tab := range in.GetTabs() {
			items = append(items, &leapmuxv1.TabCloseInspection{Tab: tab, GitState: &leapmuxv1.BranchGitState{}})
		}
		writeProtoResponse(rw, closeCheckoutFixture(items))
	case leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure:
		w.calls = append(w.calls, "cleanup")
		if w.cleanupErr {
			_ = rw.SendError(int32(codes.Unavailable), "the Worker stops")
			return
		}
		writeProtoResponse(rw, &leapmuxv1.CleanupWorkspaceResponse{})
	case leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure:
		var in leapmuxv1.DeleteScratchFolderRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.calls = append(w.calls, "delete "+in.GetScratchId())
		if w.deleteErr != "" {
			_ = rw.SendError(int32(codes.FailedPrecondition), w.deleteErr)
			return
		}
		writeProtoResponse(rw, &leapmuxv1.DeleteScratchFolderResponse{})
	case leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure:
		var in leapmuxv1.ListScratchFoldersRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		page := 0
		if in.GetAfterId() != "" {
			page = slices.IndexFunc(w.folders, func(page []*leapmuxv1.ScratchFolder) bool { return page[len(page)-1].GetScratchId() == in.GetAfterId() }) + 1
		}
		resp := &leapmuxv1.ListScratchFoldersResponse{}
		if page < len(w.folders) {
			resp.Folders = w.folders[page]
		}
		if page+1 < len(w.folders) {
			resp.NextAfterId = resp.Folders[len(resp.Folders)-1].GetScratchId()
		}
		writeProtoResponse(rw, resp)
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func TestWorkspaceDelete_DeletesTheScratchFoldersAfterTheTabs(t *testing.T) {
	first, second, other := fullTestID("ag-first"), fullTestID("ag-second"), fullTestID("ag-other")
	scratchA, scratchB := fullTestID("scratch-a"), fullTestID("scratch-b")
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(first, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(second, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(other, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
	run := func(t *testing.T, worker *scratchWorker, args ...string) (cliOutcome, *recordingHub) {
		t.Helper()
		if worker.agents == nil {
			worker.agents = map[string]string{first: scratchA, second: scratchA, other: ""}
		}
		hub := &recordingHub{layout: state, workers: workerRows("worker-A")}
		hub.deleteWorkspace = func(*leapmuxv1.DeleteWorkspaceRequest) (*leapmuxv1.DeleteWorkspaceResponse, error) {
			return &leapmuxv1.DeleteWorkspaceResponse{WorkerTabs: []*leapmuxv1.WorkerTabs{{WorkerId: "worker-A", Tabs: []*leapmuxv1.TabIdent{
				{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: first}, {TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: second}, {TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: other},
			}}}}, nil
		}
		harness := startHubChannelHarness(t, hub, worker)
		return runControl(t, append([]string{"workspace", "delete", "id:ws-1", "--hub", harness.url}, args...)...), hub
	}
	scratchRows := func(data map[string]any) []any {
		rows, _ := data["scratch"].([]any)
		return rows
	}

	t.Run("without the flag, the folder stays", func(t *testing.T) {
		worker := &scratchWorker{}
		out, _ := run(t, worker)
		assert.Empty(t, scratchRows(out.Data(t)))
		assert.Equal(t, []string{"cleanup"}, worker.calls)
	})
	t.Run("two tabs share one folder", func(t *testing.T) {
		worker := &scratchWorker{}
		out, _ := run(t, worker, "--delete-scratch")
		data := out.Data(t)
		assert.Equal(t, "ok", data["status"])
		assert.Equal(t, []any{map[string]any{"scratch_id": scratchA, "worker_id": "worker-A", "status": "ok"}}, scratchRows(data))
		assert.Equal(t, []string{"cleanup", "delete " + scratchA}, worker.calls)
	})
	t.Run("two folders", func(t *testing.T) {
		worker := &scratchWorker{agents: map[string]string{first: scratchA, second: scratchB, other: ""}}
		out, _ := run(t, worker, "--delete-scratch")
		assert.Len(t, scratchRows(out.Data(t)), 2)
		assert.ElementsMatch(t, []string{"cleanup", "delete " + scratchA, "delete " + scratchB}, worker.calls)
		assert.Equal(t, "cleanup", worker.calls[0])
	})
	t.Run("the Worker refuses the folder", func(t *testing.T) {
		worker := &scratchWorker{deleteErr: "a tab uses this folder"}
		out, _ := run(t, worker, "--delete-scratch")
		data := out.Data(t)
		assert.Equal(t, "partial", data["status"])
		row := scratchRows(data)[0].(map[string]any)
		assert.Equal(t, "failed", row["status"])
		assert.Contains(t, row["error"], "a tab uses this folder")
	})
	t.Run("after a failed cleanup, no folder is deleted", func(t *testing.T) {
		worker := &scratchWorker{cleanupErr: true}
		out, _ := run(t, worker, "--delete-scratch")
		data := out.Data(t)
		assert.NotEqual(t, "ok", data["status"])
		assert.Equal(t, "failed", scratchRows(data)[0].(map[string]any)["status"])
		assert.Equal(t, []string{"cleanup"}, worker.calls)
	})
	t.Run("a Worker that does not know a tab stops the deletion", func(t *testing.T) {
		worker := &scratchWorker{agents: map[string]string{first: scratchA, other: ""}}
		out, hub := run(t, worker, "--delete-scratch", "--allow-busy")
		failure := out.requireFailure(t, cli.CodeWorkerOffline)
		assert.Contains(t, strings.Join(failure.Hints, "\n"), "without --delete-scratch")
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure, "the command changed nothing")
		assert.Empty(t, worker.calls)
	})
}

func TestWorkspaceScratch_ListAndDelete(t *testing.T) {
	folder := func(id string) *leapmuxv1.ScratchFolder {
		return &leapmuxv1.ScratchFolder{ScratchId: id, Path: "/data/scratch/" + id, CreatedAt: "2026-12-24T00:00:00Z"}
	}
	first, second, third := fullTestID("abcd-first"), fullTestID("abcd-second"), fullTestID("wxyz-third")
	worker := &scratchWorker{folders: [][]*leapmuxv1.ScratchFolder{{folder(first), folder(second)}, {folder(third)}}}
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, worker)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")

	folders := runControl(t, "workspace", "scratch", "list").Data(t)["folders"].([]any)
	require.Len(t, folders, 3, "the command reads every page")
	assert.Equal(t, map[string]any{
		"id": first, "worker_id": "worker-A", "path": "/data/scratch/" + first, "created_at": "2026-12-24T00:00:00Z",
	}, folders[0])

	assert.Equal(t, map[string]any{"id": third, "worker_id": "worker-A"}, runControl(t, "workspace", "scratch", "delete", third[:6]).Data(t))
	assert.Equal(t, []string{"delete " + third}, worker.calls)
	ambiguous := runControl(t, "workspace", "scratch", "delete", "abcd").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Len(t, ambiguous.Candidates, 2)
	runControl(t, "workspace", "scratch", "delete", "nothing").requireFailure(t, cli.CodeNotFound)
	runControl(t, "workspace", "scratch", "delete", "a").requireFailure(t, cli.CodeUsage)
	assert.Len(t, worker.calls, 1)
}

// The text form and the quiet form of the Recovery Key are for a person and for a script.
func TestWorkspaceRecoveryKey_TextAndQuietOutput(t *testing.T) {
	hub, _ := signInToAccountHub(t)
	runControl(t, "workspace", "create", "Alpha").ok(t)
	recoveryKey := runControl(t, "workspace", "recovery-key", "export").Data(t)["recovery_key"].(string)
	dir := t.TempDir()
	file := filepath.Join(dir, "recovery-key.txt")
	stdout := func(args ...string) string {
		out := runControlText(t, append([]string{"workspace", "recovery-key"}, args...)...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		return out.Stdout
	}
	assert.Equal(t, recoveryKey+"\n", stdout("export", "-q"))
	assert.Equal(t, "Wrote the Recovery Key to "+file+"\n", stdout("export", "--output", file))
	assert.Equal(t, file+"\n", stdout("export", "--output", file, "-q"))
	assert.Equal(t, "Imported the Recovery Key.\n", stdout("import", file))

	f := runControl(t, "workspace", "recovery-key", "export", "--output", " ").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "--output is empty", f.Message)
	f = runControl(t, "workspace", "recovery-key", "export", "--output", filepath.Join(dir, "absent", "key.txt")).requireFailure(t, cli.CodeInternal)
	assert.NotContains(t, f.Message, recoveryKey, "a failure must not show the key")

	require.NoError(t, control.DeleteAccountKeys(hub.URL))
	assert.Equal(t, "Created a new key. Save the new Recovery Key with \"leapmux workspace recovery-key export\".\n", stdout("start-over", "--yes"))
}
