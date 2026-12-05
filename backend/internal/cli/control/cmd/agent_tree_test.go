package cmd

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// interceptHub wraps a controlipc.HubClient so a test can override specific
// Hub RPCs without modifying shared test scaffolding.
type interceptHub struct {
	base    controlipc.HubClient
	handler func(ctx context.Context, uid userid.UserID, procedure string, payload []byte) ([]byte, error, bool)
}

func (h *interceptHub) CallInner(ctx context.Context, uid userid.UserID, procedure string, payload []byte) ([]byte, error) {
	if h.handler != nil {
		if resp, err, handled := h.handler(ctx, uid, procedure, payload); handled {
			return resp, err
		}
	}
	return h.base.CallInner(ctx, uid, procedure, payload)
}

type treeAgentDispatcher struct {
	mu                sync.Mutex
	agents            []*leapmuxv1.AgentInfo
	listErr           string
	nativeOpens       []*leapmuxv1.OpenNativeAgentTabRequest
	nativeResult      *leapmuxv1.PublishedTab
	nativeRootRetired bool
	calls             []*leapmuxv1.ListAgentsRequest
}

func (d *treeAgentDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	if req.GetMethod() == leapmuxv1connect.WorkerTabServiceOpenNativeAgentTabProcedure {
		var in leapmuxv1.OpenNativeAgentTabRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.mu.Lock()
		d.nativeOpens = append(d.nativeOpens, &in)
		d.mu.Unlock()
		if d.nativeRootRetired {
			_ = rw.SendError(int32(codes.FailedPrecondition), "the transcript's root agent is unavailable")
			return
		}
		if d.nativeResult != nil {
			writeProtoResponse(rw, d.nativeResult)
			return
		}
		create := in.GetCreation()
		writeProtoResponse(rw, &leapmuxv1.PublishedTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: create.GetTabId()},
			WorkspaceId: create.GetPlacement().GetWorkspaceId(), TileId: create.GetPlacement().GetTileId(), Position: "native-rank",
		})
		return
	}
	if req.GetMethod() != leapmuxv1connect.WorkerAgentServiceListAgentsProcedure {
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		return
	}
	var in leapmuxv1.ListAgentsRequest
	_ = proto.Unmarshal(req.GetPayload(), &in)
	d.mu.Lock()
	d.calls = append(d.calls, &in)
	listErr := d.listErr
	agents := d.agents
	d.mu.Unlock()
	if listErr != "" {
		_ = rw.SendError(int32(codes.Unavailable), listErr)
		return
	}
	writeProtoResponse(rw, &leapmuxv1.ListAgentsResponse{Agents: agents})
}

func TestAgentTreeOverIPC_RendersOpenAndUnopenedDescendants(t *testing.T) {
	rootID := fullTestID("ag-root")
	childOpenID := fullTestID("ag-open")
	childClosedID := fullTestID("ag-shut")

	hub := &recordingHub{
		workers: workerRows("worker-A"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID},
			TileId:      "tile-1",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
		tabs: []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: childOpenID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
		},
	}
	disp := &treeAgentDispatcher{
		agents: []*leapmuxv1.AgentInfo{
			{Id: rootID, Title: "Root", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
			{Id: childOpenID, Title: "Opened Child", ParentAgentId: rootID, RootAgentId: rootID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: childClosedID, Title: "Unopened Child", ParentAgentId: rootID, RootAgentId: rootID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
	}
	startSpawnIPC(t, hub, disp)

	data := runControl(t, "agent", "tree", rootID).Data(t)
	root := data["root"].(map[string]any)
	assert.Equal(t, rootID, root["id"])
	assert.Equal(t, true, root["open_in_tab"])
	children := root["children"].([]any)
	require.Len(t, children, 2)

	byID := map[string]map[string]any{}
	for _, c := range children {
		m := c.(map[string]any)
		byID[m["id"].(string)] = m
	}
	assert.Equal(t, true, byID[childOpenID]["open_in_tab"])
	assert.Equal(t, false, byID[childClosedID]["open_in_tab"])
	assert.Equal(t, "subagent", byID[childOpenID]["relation"])
	assert.Equal(t, "subagent", byID[childClosedID]["relation"])
}

func TestAgentTreeOverIPC_DiscoversSpawnedAgentsAndRelations(t *testing.T) {
	rootID := fullTestID("ag-root")
	subID := fullTestID("ag-sub")
	spawnedID := fullTestID("ag-spawn1")
	spawnedSubID := fullTestID("ag-sp1sub")
	grandSpawnedID := fullTestID("ag-spawn2")
	unrelatedID := fullTestID("ag-unrel")

	hub := &recordingHub{
		workers: workerRows("worker-A"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID},
			TileId:      "tile-1",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
		tabs: []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: spawnedID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: grandSpawnedID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: unrelatedID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
		},
	}
	allAgents := map[string]*leapmuxv1.AgentInfo{
		rootID: {
			Id:            rootID,
			Title:         "Coordinator",
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		},
		subID: {
			Id:            subID,
			Title:         "Virtual Sub",
			ParentAgentId: rootID,
			RootAgentId:   rootID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		},
		spawnedID: {
			Id:                spawnedID,
			Title:             "Spawned Peer",
			SpawnedByAgentId:  rootID,
			ForkedFromAgentId: rootID,
			AgentProvider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			ActivityState:     leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		},
		spawnedSubID: {
			Id:            spawnedSubID,
			Title:         "Spawned Virtual Sub",
			ParentAgentId: spawnedID,
			RootAgentId:   spawnedID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		},
		grandSpawnedID: {
			Id:               grandSpawnedID,
			Title:            "Nested Spawned",
			SpawnedByAgentId: spawnedID,
			AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			ActivityState:    leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		},
		unrelatedID: {
			Id:            unrelatedID,
			Title:         "Unrelated Agent",
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		},
	}
	var (
		mu       sync.Mutex
		requests []*leapmuxv1.ListAgentsRequest
	)
	disp := &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
		if method != leapmuxv1connect.WorkerAgentServiceListAgentsProcedure {
			return nil, connect.NewError(connect.CodeUnimplemented, "unexpected method: "+method)
		}
		var req leapmuxv1.ListAgentsRequest
		require.NoError(t, proto.Unmarshal(body, &req))
		mu.Lock()
		requests = append(requests, &req)
		mu.Unlock()
		return &leapmuxv1.ListAgentsResponse{Agents: matchMockListAgents(allAgents, &req)}, nil
	}}
	startSpawnIPC(t, hub, disp)

	data := runControl(t, "agent", "tree", rootID).Data(t)
	root := data["root"].(map[string]any)
	assert.Equal(t, rootID, root["id"])
	_, hasRootRelation := root["relation"]
	assert.False(t, hasRootRelation)

	children := root["children"].([]any)
	require.Len(t, children, 2)
	byID := map[string]map[string]any{}
	for _, c := range children {
		m := c.(map[string]any)
		byID[m["id"].(string)] = m
	}

	require.Contains(t, byID, subID)
	assert.Equal(t, "subagent", byID[subID]["relation"])
	assert.Equal(t, false, byID[subID]["open_in_tab"])

	require.Contains(t, byID, spawnedID)
	assert.Equal(t, "spawned", byID[spawnedID]["relation"])
	assert.Equal(t, rootID, byID[spawnedID]["spawned_by_agent_id"])
	assert.Equal(t, rootID, byID[spawnedID]["forked_from_agent_id"])
	assert.Equal(t, true, byID[spawnedID]["open_in_tab"])

	grandChildren := byID[spawnedID]["children"].([]any)
	require.Len(t, grandChildren, 2)
	gcByID := map[string]map[string]any{}
	for _, raw := range grandChildren {
		m := raw.(map[string]any)
		gcByID[m["id"].(string)] = m
	}
	require.Contains(t, gcByID, grandSpawnedID)
	assert.Equal(t, "spawned", gcByID[grandSpawnedID]["relation"])
	assert.Equal(t, spawnedID, gcByID[grandSpawnedID]["spawned_by_agent_id"])
	require.Contains(t, gcByID, spawnedSubID)
	assert.Equal(t, "subagent", gcByID[spawnedSubID]["relation"])
	assert.Equal(t, false, gcByID[spawnedSubID]["open_in_tab"])

	mu.Lock()
	for _, req := range requests {
		assert.NotContains(t, req.GetTabIds(), unrelatedID, "unrelated open tabs must never be hydrated via TabIds")
		assert.NotContains(t, req.GetTabIds(), spawnedID, "spawned discovery must use SpawnedByAgentIds rather than hydrating open tabs via TabIds")
	}
	mu.Unlock()

	text := runControlText(t, "agent", "tree", rootID)
	require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
	assert.Contains(t, text.Stdout, "[subagent]")
	assert.Contains(t, text.Stdout, "[spawned]")
	assert.Contains(t, text.Stdout, "(unopened)")
}

func matchMockListAgents(allAgents map[string]*leapmuxv1.AgentInfo, req *leapmuxv1.ListAgentsRequest) []*leapmuxv1.AgentInfo {
	seen := map[string]bool{}
	var out []*leapmuxv1.AgentInfo
	add := func(a *leapmuxv1.AgentInfo) {
		if a == nil || seen[a.GetId()] {
			return
		}
		seen[a.GetId()] = true
		out = append(out, a)
	}
	var roots []string
	for _, id := range req.GetTabIds() {
		if a, ok := allAgents[id]; ok {
			add(a)
			roots = append(roots, id)
		}
	}
	for _, spawnerID := range req.GetSpawnedByAgentIds() {
		for _, cand := range allAgents {
			if cand.GetSpawnedByAgentId() == spawnerID {
				add(cand)
				roots = append(roots, cand.GetId())
			}
		}
	}
	if req.GetIncludeDescendants() {
		for len(roots) > 0 {
			var next []string
			for _, pid := range roots {
				for _, cand := range allAgents {
					if cand.GetParentAgentId() == pid && !seen[cand.GetId()] {
						add(cand)
						next = append(next, cand.GetId())
					}
				}
			}
			roots = next
		}
	}
	return out
}

func TestAgentTreeOverIPC_PropagatesListTabsError(t *testing.T) {
	rootID := fullTestID("ag-root")
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID},
			TileId:      "tile-1",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
	}
	disp := &treeAgentDispatcher{
		agents: []*leapmuxv1.AgentInfo{
			{Id: rootID, Title: "Root", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
	}
	startSpawnIPC(t, hub, disp, func(r *controlipc.Router) {
		base := r.Hub
		r.Hub = &interceptHub{
			base: base,
			handler: func(_ context.Context, _ userid.UserID, procedure string, _ []byte) ([]byte, error, bool) {
				if procedure == leapmuxv1connect.WorkspaceServiceListTabsProcedure {
					return nil, connect.NewError(connect.CodeUnavailable, "hub tab store unavailable"), true
				}
				return nil, nil, false
			},
		}
	})

	f := runControl(t, "agent", "tree", rootID).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, "hub tab store unavailable")
}

func TestAgentOpenTabOverIPC_FindsSubagentOutsideDestinationWorkspaceAndUsesWorkerPlacement(t *testing.T) {
	parentID := fullTestID("ag-parent")
	subagentID := fullTestID("5e9a01bc-sub")

	state := newStateBuilder().
		workspace("ws-dest", "split-1").
		splitNode("split-1", "", "0|a:").
		tombstonedNode("tile-dead", "split-1").
		leafNode("tile-second", "split-1", "0|b:").
		leafNode("tile-first", "split-1", "0|a:").
		st

	hub := &recordingHub{
		workers: workerRows("worker-A"),
		workspaces: []*leapmuxv1.Workspace{
			{Id: "ws-src", Title: "Source"},
			{Id: "ws-dest", Title: "Dest"},
		},
		tabs: []*leapmuxv1.WorkspaceTab{
			{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID},
				TileId:      "tile-src",
				WorkerId:    "worker-A",
				WorkspaceId: "ws-src",
			},
		},
		materialized: state,
	}
	disp := &treeAgentDispatcher{
		agents: []*leapmuxv1.AgentInfo{
			{Id: parentID, Title: "Parent", WorkerId: "worker-A"},
			{Id: subagentID, Title: "Subagent", ParentAgentId: parentID, WorkerId: "worker-A"},
		},
	}

	var (
		mu             sync.Mutex
		listTabsReqs   []*leapmuxv1.ListTabsRequest
		submittedBatch *leapmuxv1.OpBatch
	)
	startSpawnIPC(t, hub, disp, func(r *controlipc.Router) {
		base := r.Hub
		r.Hub = &interceptHub{
			base: base,
			handler: func(ctx context.Context, uid userid.UserID, procedure string, payload []byte) ([]byte, error, bool) {
				switch procedure {
				case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
					var req leapmuxv1.ListTabsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					mu.Lock()
					listTabsReqs = append(listTabsReqs, &req)
					mu.Unlock()
					// Respect WorkspaceIds filter so a bug that passes ws-dest would return nothing.
					if len(req.GetWorkspaceIds()) > 0 {
						var filtered []*leapmuxv1.WorkspaceTab
						for _, tab := range hub.tabs {
							for _, wid := range req.GetWorkspaceIds() {
								if tab.GetWorkspaceId() == wid {
									filtered = append(filtered, tab)
								}
							}
						}
						b, err := proto.Marshal(&leapmuxv1.ListTabsResponse{Tabs: filtered})
						return b, err, true
					}
					return nil, nil, false
				case leapmuxv1connect.UserCRDTSubmitOpsProcedure:
					var req leapmuxv1.SubmitOpsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					require.Len(t, req.GetBatches(), 1)
					mu.Lock()
					submittedBatch = req.GetBatches()[0]
					mu.Unlock()
					b, err := proto.Marshal(&leapmuxv1.SubmitOpsResponse{
						Results: []*leapmuxv1.BatchResult{{BatchId: req.GetBatches()[0].GetBatchId()}},
					})
					return b, err, true
				default:
					return nil, nil, false
				}
			},
		}
	})

	data := runControl(t, "agent", "open-tab", "5e9a01bc", "--workspace", "ws-dest").Data(t)
	assert.Equal(t, subagentID, data["id"])
	assert.Equal(t, "ws-dest", data["workspace_id"])
	assert.Equal(t, "tile-first", data["tile_id"], "firstLiveLeaf selects the first live leaf in display order")
	assert.Equal(t, "worker-A", data["worker_id"])

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, listTabsReqs)
	assert.Empty(t, listTabsReqs[0].GetWorkspaceIds(), "subagent discovery must search across all workspaces, not the destination --workspace")
	require.Nil(t, submittedBatch, "the CLI cannot publish a native identity")
	disp.mu.Lock()
	defer disp.mu.Unlock()
	require.Len(t, disp.nativeOpens, 1)
	creation := disp.nativeOpens[0].GetCreation()
	assert.Equal(t, subagentID, creation.GetTabId())
	assert.Equal(t, "ws-dest", creation.GetPlacement().GetWorkspaceId())
	assert.Equal(t, "tile-first", creation.GetPlacement().GetTileId())
	assert.Empty(t, creation.GetPlacement().GetParentTabId())
	assert.Equal(t, "native-rank", data["position"])
}

func TestAgentOpenTabOverIPC_RejectsMismatchedTileAndWorkspace(t *testing.T) {
	parentID := fullTestID("ag-parent")
	subagentID := fullTestID("5e9a01bc-sub")

	state := newStateBuilder().
		workspace("ws-1", "tile-ws1").
		leafNode("tile-ws1", "", "0|a:").
		workspace("ws-2", "tile-ws2").
		leafNode("tile-ws2", "", "0|a:").
		st

	hub := &recordingHub{
		workers: workerRows("worker-A"),
		workspaces: []*leapmuxv1.Workspace{
			{Id: "ws-1", Title: "One"},
			{Id: "ws-2", Title: "Two"},
		},
		tabs: []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID}, TileId: "tile-ws1", WorkerId: "worker-A", WorkspaceId: "ws-1"},
		},
		materialized: state,
	}
	disp := &treeAgentDispatcher{
		agents: []*leapmuxv1.AgentInfo{
			{Id: parentID, Title: "Parent", WorkerId: "worker-A"},
			{Id: subagentID, Title: "Subagent", ParentAgentId: parentID, WorkerId: "worker-A"},
		},
	}

	startSpawnIPC(t, hub, disp, func(r *controlipc.Router) {
		base := r.Hub
		r.Hub = &interceptHub{
			base: base,
			handler: func(_ context.Context, _ userid.UserID, procedure string, payload []byte) ([]byte, error, bool) {
				switch procedure {
				case leapmuxv1connect.WorkspaceServiceLocateTileProcedure:
					var req leapmuxv1.LocateTileRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					ws := "ws-1"
					if req.GetTileId() == "tile-ws2" {
						ws = "ws-2"
					}
					b, err := proto.Marshal(&leapmuxv1.LocateTileResponse{WorkspaceId: ws})
					return b, err, true
				case leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure:
					var req leapmuxv1.GetWorkspaceRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					b, err := proto.Marshal(&leapmuxv1.GetWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: req.GetWorkspaceId()}})
					return b, err, true
				default:
					return nil, nil, false
				}
			},
		}
	})

	f := runControl(t, "agent", "open-tab", subagentID, "--tile", "id:tile-ws1", "--workspace", "id:ws-2").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "conflicting inputs")
}

func TestAgentOpenTabOverIPC_RejectsNonAgentExistingTab(t *testing.T) {
	termID := fullTestID("tm-existing")
	state := newStateBuilder().
		workspace("ws-1", "tile-1").
		leafNode("tile-1", "", "0|a:").
		tab(termID, "tile-1", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	hub := &recordingHub{
		workers:      workerRows("worker-A"),
		workspaces:   []*leapmuxv1.Workspace{{Id: "ws-1", Title: "One"}},
		tabs:         []*leapmuxv1.WorkspaceTab{},
		materialized: state,
	}
	var submitted bool
	startSpawnIPC(t, hub, &treeAgentDispatcher{}, func(r *controlipc.Router) {
		base := r.Hub
		r.Hub = &interceptHub{
			base: base,
			handler: func(_ context.Context, _ userid.UserID, procedure string, _ []byte) ([]byte, error, bool) {
				if procedure == leapmuxv1connect.UserCRDTSubmitOpsProcedure {
					submitted = true
				}
				return nil, nil, false
			},
		}
	})

	f := runControl(t, "agent", "open-tab", "id:"+termID, "--workspace", "id:ws-1", "--worker", "worker-A").requireFailure(t, cli.CodeInvalidArgument)
	assert.Contains(t, f.Message, "has type terminal; expected agent")
	assert.False(t, submitted, "a non-agent tab must never be revived as an agent tab")
}

func TestAgentOpenTabOverIPC_RejectsLongNonUUIDMissAndPropagatesListError(t *testing.T) {
	const longNonUUID = "not-a-uuid-prefix-36-chars-long-1234"
	require.Len(t, longNonUUID, 36)

	t.Run("36-char non-UUID miss returns not_found instead of falling through as a full ID", func(t *testing.T) {
		hub := &recordingHub{
			workers:    workerRows("worker-A"),
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-1", Title: "One"}},
			tabs:       []*leapmuxv1.WorkspaceTab{},
		}
		startSpawnIPC(t, hub, &treeAgentDispatcher{})

		f := runControl(t, "agent", "open-tab", longNonUUID, "--workspace", "id:ws-1", "--worker", "worker-A").
			requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "no subagent matches")
	})

	t.Run("ListTabs Unavailable error propagates for 36-char non-UUID", func(t *testing.T) {
		hub := &recordingHub{
			workers:    workerRows("worker-A"),
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-1", Title: "One"}},
		}
		startSpawnIPC(t, hub, &treeAgentDispatcher{}, func(r *controlipc.Router) {
			base := r.Hub
			r.Hub = &interceptHub{
				base: base,
				handler: func(_ context.Context, _ userid.UserID, procedure string, _ []byte) ([]byte, error, bool) {
					if procedure == leapmuxv1connect.WorkspaceServiceListTabsProcedure {
						return nil, connect.NewError(connect.CodeUnavailable, "hub tab store unavailable"), true
					}
					return nil, nil, false
				},
			}
		})

		f := runControl(t, "agent", "open-tab", longNonUUID, "--workspace", "id:ws-1", "--worker", "worker-A").
			requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, f.Message, "hub tab store unavailable")
	})
}

func TestResolveSubagentAcrossWorkers_ConcurrentAndDeterministic(t *testing.T) {
	t.Run("fans out concurrently across workers", func(t *testing.T) {
		entered := make(chan string, 2)
		release := make(chan struct{})
		byWorker := map[string][]string{
			"worker-b": {"root-b"},
			"worker-a": {"root-a"},
		}
		go func() {
			<-entered
			<-entered
			close(release)
		}()
		id, wk, verified, err := resolveSubagentAcrossWorkers(
			context.Background(),
			"sub-unique",
			byWorker,
			func(_ context.Context, workerID string, _ []string) ([]*leapmuxv1.AgentInfo, error) {
				entered <- workerID
				<-release
				if workerID == "worker-b" {
					return []*leapmuxv1.AgentInfo{{Id: "sub-unique-1234", Title: "Child"}}, nil
				}
				return nil, nil
			},
		)
		require.NoError(t, err)
		assert.True(t, verified)
		assert.Equal(t, "sub-unique-1234", id)
		assert.Equal(t, "worker-b", wk)
	})

	t.Run("exact match picks deterministically by worker ID and ignores failing sibling worker", func(t *testing.T) {
		byWorker := map[string][]string{
			"worker-c": {"root-c"},
			"worker-a": {"root-a"},
			"worker-b": {"root-b"},
		}
		id, wk, verified, err := resolveSubagentAcrossWorkers(
			context.Background(),
			"sub-exact",
			byWorker,
			func(_ context.Context, workerID string, _ []string) ([]*leapmuxv1.AgentInfo, error) {
				if workerID == "worker-a" {
					return nil, errors.New("worker offline")
				}
				return []*leapmuxv1.AgentInfo{{Id: "sub-exact", Title: "Dup on " + workerID}}, nil
			},
		)
		require.NoError(t, err)
		assert.True(t, verified)
		assert.Equal(t, "sub-exact", id)
		assert.Equal(t, "worker-b", wk, "lowest worker ID wins deterministically")
	})

	t.Run("ambiguous prefix returns sorted candidates deterministically", func(t *testing.T) {
		byWorker := map[string][]string{
			"worker-b": {"root-b"},
			"worker-a": {"root-a"},
		}
		_, _, verified, err := resolveSubagentAcrossWorkers(
			context.Background(),
			"sub-",
			byWorker,
			func(_ context.Context, workerID string, _ []string) ([]*leapmuxv1.AgentInfo, error) {
				if workerID == "worker-b" {
					return []*leapmuxv1.AgentInfo{{Id: "sub-zzz", Title: "Z"}, {Id: "sub-aaa", Title: "A"}}, nil
				}
				return []*leapmuxv1.AgentInfo{{Id: "sub-mmm", Title: "M"}}, nil
			},
		)
		assert.False(t, verified)
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeAmbiguousTarget, e.Code)
		require.Len(t, e.Candidates, 3)
		assert.Equal(t, []string{"sub-aaa", "sub-mmm", "sub-zzz"}, []string{
			e.Candidates[0].ID, e.Candidates[1].ID, e.Candidates[2].ID,
		})
	})

	t.Run("all workers failing returns no match and no error", func(t *testing.T) {
		byWorker := map[string][]string{
			"worker-a": {"root-a"},
			"worker-b": {"root-b"},
		}
		id, wk, verified, err := resolveSubagentAcrossWorkers(
			context.Background(),
			"sub-unique",
			byWorker,
			func(_ context.Context, workerID string, _ []string) ([]*leapmuxv1.AgentInfo, error) {
				return nil, errors.New(workerID + " offline")
			},
		)
		require.NoError(t, err)
		assert.False(t, verified)
		assert.Empty(t, id)
		assert.Empty(t, wk)
	})

	t.Run("empty worker map returns no match and no error", func(t *testing.T) {
		id, wk, verified, err := resolveSubagentAcrossWorkers(
			context.Background(),
			"sub-unique",
			nil,
			func(_ context.Context, _ string, _ []string) ([]*leapmuxv1.AgentInfo, error) {
				t.Fatal("callback must not run for an empty worker map")
				return nil, nil
			},
		)
		require.NoError(t, err)
		assert.False(t, verified)
		assert.Empty(t, id)
		assert.Empty(t, wk)
	})

	t.Run("exact short id matches while short non-exact prefix does not", func(t *testing.T) {
		byWorker := map[string][]string{"worker-a": {"root-a"}}
		list := func(_ context.Context, _ string, _ []string) ([]*leapmuxv1.AgentInfo, error) {
			return []*leapmuxv1.AgentInfo{
				{Id: "sub-unique-1234", Title: "Child"},
				{Id: "s1", Title: "Short"},
			}, nil
		}

		id, wk, verified, err := resolveSubagentAcrossWorkers(context.Background(), "s1", byWorker, list)
		require.NoError(t, err)
		assert.True(t, verified)
		assert.Equal(t, "s1", id)
		assert.Equal(t, "worker-a", wk)

		id, wk, verified, err = resolveSubagentAcrossWorkers(context.Background(), "sub", byWorker, list)
		require.NoError(t, err)
		assert.False(t, verified)
		assert.Empty(t, id)
		assert.Empty(t, wk)
	})
}

func TestAgentOpenTabOverIPC_NestedSplitLayoutAndEmptyWorkspace(t *testing.T) {
	parentID := fullTestID("ag-parent")
	subagentID := fullTestID("5e9a01bc-sub")

	t.Run("nested split skips dead branch and selects first live leaf in depth-first order", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-nested", "root-split").
			splitNode("root-split", "", "0|a:").
			splitNode("left-split", "root-split", "0|a:").
			tombstonedNode("dead-left", "left-split").
			splitNode("right-split", "root-split", "0|b:").
			splitNode("inner-split", "right-split", "0|a:").
			leafNode("leaf-far-right", "right-split", "0|b:").
			leafNode("leaf-inner-b", "inner-split", "0|b:").
			leafNode("leaf-inner-a", "inner-split", "0|a:").
			st

		hub := &recordingHub{
			workers: workerRows("worker-A"),
			workspaces: []*leapmuxv1.Workspace{
				{Id: "ws-nested", Title: "Nested"},
			},
			tabs: []*leapmuxv1.WorkspaceTab{
				{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID}, TileId: "leaf-far-right", WorkerId: "worker-A", WorkspaceId: "ws-nested"},
			},
			materialized: state,
		}
		disp := &treeAgentDispatcher{
			agents: []*leapmuxv1.AgentInfo{
				{Id: parentID, Title: "Parent", WorkerId: "worker-A"},
				{Id: subagentID, Title: "Subagent", ParentAgentId: parentID, WorkerId: "worker-A"},
			},
		}
		startSpawnIPC(t, hub, disp, func(r *controlipc.Router) {
			base := r.Hub
			r.Hub = &interceptHub{
				base: base,
				handler: func(_ context.Context, _ userid.UserID, procedure string, payload []byte) ([]byte, error, bool) {
					if procedure == leapmuxv1connect.UserCRDTSubmitOpsProcedure {
						var req leapmuxv1.SubmitOpsRequest
						require.NoError(t, proto.Unmarshal(payload, &req))
						b, err := proto.Marshal(&leapmuxv1.SubmitOpsResponse{
							Results: []*leapmuxv1.BatchResult{{BatchId: req.GetBatches()[0].GetBatchId()}},
						})
						return b, err, true
					}
					return nil, nil, false
				},
			}
		})

		data := runControl(t, "agent", "open-tab", subagentID, "--workspace", "ws-nested").Data(t)
		assert.Equal(t, subagentID, data["id"])
		assert.Equal(t, "leaf-inner-a", data["tile_id"], "firstLiveLeaf must descend past dead branches into nested splits")
	})

	t.Run("workspace with no live leaf fails with not_found", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-dead", "split-dead").
			splitNode("split-dead", "", "0|a:").
			tombstonedNode("leaf-dead", "split-dead").
			st

		hub := &recordingHub{
			workers:      workerRows("worker-A"),
			workspaces:   []*leapmuxv1.Workspace{{Id: "ws-dead", Title: "Dead"}},
			tabs:         []*leapmuxv1.WorkspaceTab{{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID}, TileId: "t1", WorkerId: "worker-A", WorkspaceId: "ws-src"}},
			materialized: state,
		}
		disp := &treeAgentDispatcher{
			agents: []*leapmuxv1.AgentInfo{
				{Id: parentID, Title: "Parent", WorkerId: "worker-A"},
				{Id: subagentID, Title: "Subagent", ParentAgentId: parentID, WorkerId: "worker-A"},
			},
		}
		startSpawnIPC(t, hub, disp)

		f := runControl(t, "agent", "open-tab", subagentID, "--workspace", "ws-dead").requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "workspace ws-dead has no leaf tile")
	})
}

func TestAgentOpenTabOverIPC_UnverifiedFullIDChecksWorkerAndValidatesInput(t *testing.T) {
	subagentID := fullTestID("unseen-sub")

	state := newStateBuilder().
		workspace("ws-1", "tile-1").
		leafNode("tile-1", "", "0|a:").
		st

	t.Run("absent full id fails verification on worker without submitting ops", func(t *testing.T) {
		hub := &recordingHub{
			workers:      workerRows("worker-A"),
			workspaces:   []*leapmuxv1.Workspace{{Id: "ws-1", Title: "One"}},
			tabs:         []*leapmuxv1.WorkspaceTab{},
			materialized: state,
		}
		var submitted bool
		startSpawnIPC(t, hub, &treeAgentDispatcher{}, func(r *controlipc.Router) {
			base := r.Hub
			r.Hub = &interceptHub{
				base: base,
				handler: func(_ context.Context, _ userid.UserID, procedure string, _ []byte) ([]byte, error, bool) {
					if procedure == leapmuxv1connect.UserCRDTSubmitOpsProcedure {
						submitted = true
					}
					return nil, nil, false
				},
			}
		})

		f := runControl(t, "agent", "open-tab", subagentID, "--workspace", "id:ws-1", "--worker", "worker-A").requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "no subagent "+subagentID+" exists on worker")
		assert.False(t, submitted)
	})

	t.Run("invalid empty id: and short prefix fail with usage", func(t *testing.T) {
		hub := &recordingHub{
			workers:    workerRows("worker-A"),
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-1", Title: "One"}},
			tabs:       []*leapmuxv1.WorkspaceTab{},
		}
		startSpawnIPC(t, hub, &treeAgentDispatcher{})

		f := runControl(t, "agent", "open-tab", "id:   ", "--workspace", "id:ws-1").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, `"id:" needs an id after the colon`)

		f = runControl(t, "agent", "open-tab", "ab", "--workspace", "id:ws-1").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "too short for a subagent id prefix")

		f = runControl(t, "agent", "open-tab", "id:ab", "--workspace", "id:ws-1").requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "no subagent matches")
	})

	t.Run("id: prefix matches unique subagent prefix and never matches title", func(t *testing.T) {
		parentID := fullTestID("ag-parent")
		targetID := fullTestID("7f8e9d0c-sub")
		hub := &recordingHub{
			workers:    workerRows("worker-A"),
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-1", Title: "One"}},
			tabs: []*leapmuxv1.WorkspaceTab{
				{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID}, TileId: "tile-1", WorkerId: "worker-A", WorkspaceId: "ws-1"},
			},
			materialized: state,
		}
		disp := &treeAgentDispatcher{
			agents: []*leapmuxv1.AgentInfo{
				{Id: parentID, Title: "Parent", WorkerId: "worker-A"},
				{Id: targetID, Title: "SubTitle", ParentAgentId: parentID, WorkerId: "worker-A"},
			},
		}
		startSpawnIPC(t, hub, disp, func(r *controlipc.Router) {
			base := r.Hub
			r.Hub = &interceptHub{
				base: base,
				handler: func(_ context.Context, _ userid.UserID, procedure string, payload []byte) ([]byte, error, bool) {
					if procedure == leapmuxv1connect.UserCRDTSubmitOpsProcedure {
						var req leapmuxv1.SubmitOpsRequest
						require.NoError(t, proto.Unmarshal(payload, &req))
						b, err := proto.Marshal(&leapmuxv1.SubmitOpsResponse{
							Results: []*leapmuxv1.BatchResult{{BatchId: req.GetBatches()[0].GetBatchId()}},
						})
						return b, err, true
					}
					return nil, nil, false
				},
			}
		})

		data := runControl(t, "agent", "open-tab", "id:7f8e9d0c", "--workspace", "id:ws-1").Data(t)
		assert.Equal(t, targetID, data["id"])

		f := runControl(t, "agent", "open-tab", "id:SubTitle", "--workspace", "id:ws-1").requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "no subagent matches")
	})
}

func TestAgentTreeOverIPC_PropagatesSpawnedChildExpansionError(t *testing.T) {
	rootID := fullTestID("ag-tr-root")
	spawnedID := fullTestID("ag-tr-sp1")
	unrelatedID := fullTestID("ag-tr-unr")

	hub := &recordingHub{
		workers: workerRows("worker-A"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID},
			TileId:      "tile-1",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
		tabs: []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: spawnedID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: unrelatedID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
		},
	}

	var (
		mu       sync.Mutex
		requests []*leapmuxv1.ListAgentsRequest
	)
	disp := &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
		if method != leapmuxv1connect.WorkerAgentServiceListAgentsProcedure {
			return nil, connect.NewError(connect.CodeUnimplemented, "unexpected method: "+method)
		}
		var req leapmuxv1.ListAgentsRequest
		require.NoError(t, proto.Unmarshal(body, &req))
		mu.Lock()
		requests = append(requests, &req)
		mu.Unlock()

		// Initial root query with IncludeDescendants=true succeeds.
		if req.GetIncludeDescendants() && slices.Contains(req.GetTabIds(), rootID) {
			return &leapmuxv1.ListAgentsResponse{
				Agents: []*leapmuxv1.AgentInfo{{
					Id:    rootID,
					Title: "Root",
				}},
			}, nil
		}
		// Wave 1 (SpawnedByAgentIds=[rootID]) discovers the spawned peer.
		if req.GetIncludeDescendants() && slices.Contains(req.GetSpawnedByAgentIds(), rootID) {
			return &leapmuxv1.ListAgentsResponse{
				Agents: []*leapmuxv1.AgentInfo{{
					Id:               spawnedID,
					Title:            "Spawned Peer",
					SpawnedByAgentId: rootID,
				}},
			}, nil
		}
		// Wave 2 (SpawnedByAgentIds=[spawnedID]) fails with Unavailable.
		if req.GetIncludeDescendants() && slices.Contains(req.GetSpawnedByAgentIds(), spawnedID) {
			return nil, connect.NewError(connect.CodeUnavailable, "worker subtree query failed")
		}
		return &leapmuxv1.ListAgentsResponse{}, nil
	}}
	startSpawnIPC(t, hub, disp)

	f := runControl(t, "agent", "tree", rootID).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, "worker subtree query failed")

	mu.Lock()
	defer mu.Unlock()
	for _, req := range requests {
		assert.NotContains(t, req.GetTabIds(), unrelatedID, "unrelated open tabs must never be queried via TabIds")
		assert.NotContains(t, req.GetTabIds(), spawnedID, "spawned waves must use SpawnedByAgentIds, not TabIds")
	}
}

func TestResolveChildAgents_WorkspaceScopeFiltersSpawnedChildren(t *testing.T) {
	parentID := fullTestID("ag-ch-par")
	virtualChildID := fullTestID("ag-ch-vrt")
	spawnedWS1ID := fullTestID("ag-ch-ws1")
	spawnedWS2ID := fullTestID("ag-ch-ws2")
	unrelatedWS1ID := fullTestID("ag-ch-unr")

	ws1 := fullTestID("ws-ch-a")
	ws2 := fullTestID("ws-ch-b")

	allTabs := []*leapmuxv1.WorkspaceTab{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID}, TileId: "tile-1", WorkerId: "worker-A", WorkspaceId: ws1},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: virtualChildID}, TileId: "tile-1", WorkerId: "worker-A", WorkspaceId: ws1},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: spawnedWS1ID}, TileId: "tile-1", WorkerId: "worker-A", WorkspaceId: ws1},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: spawnedWS2ID}, TileId: "tile-2", WorkerId: "worker-A", WorkspaceId: ws2},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: unrelatedWS1ID}, TileId: "tile-1", WorkerId: "worker-A", WorkspaceId: ws1},
	}

	allAgents := map[string]*leapmuxv1.AgentInfo{
		parentID:       {Id: parentID, Title: "Parent"},
		virtualChildID: {Id: virtualChildID, Title: "Virtual Child", ParentAgentId: parentID},
		spawnedWS1ID:   {Id: spawnedWS1ID, Title: "Spawned WS1", SpawnedByAgentId: parentID},
		spawnedWS2ID:   {Id: spawnedWS2ID, Title: "Spawned WS2", SpawnedByAgentId: parentID},
		unrelatedWS1ID: {Id: unrelatedWS1ID, Title: "Unrelated WS1"},
	}

	var (
		mu             sync.Mutex
		agentReqs      []*leapmuxv1.ListAgentsRequest
		listTabsScopes [][]string
	)
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		workspaces: []*leapmuxv1.Workspace{
			{Id: ws1, Title: "WS A"},
			{Id: ws2, Title: "WS B"},
		},
		tabs: allTabs,
	}
	disp := &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
		if method != leapmuxv1connect.WorkerAgentServiceListAgentsProcedure {
			return nil, connect.NewError(connect.CodeUnimplemented, "unexpected method: "+method)
		}
		var req leapmuxv1.ListAgentsRequest
		require.NoError(t, proto.Unmarshal(body, &req))
		mu.Lock()
		agentReqs = append(agentReqs, &req)
		mu.Unlock()
		return &leapmuxv1.ListAgentsResponse{Agents: matchMockListAgents(allAgents, &req)}, nil
	}}

	startSpawnIPC(t, hub, disp, func(r *controlipc.Router) {
		base := r.Hub
		r.Hub = &interceptHub{
			base: base,
			handler: func(_ context.Context, _ userid.UserID, procedure string, payload []byte) ([]byte, error, bool) {
				switch procedure {
				case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
					var req leapmuxv1.ListTabsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					mu.Lock()
					listTabsScopes = append(listTabsScopes, append([]string(nil), req.GetWorkspaceIds()...))
					mu.Unlock()
					var filtered []*leapmuxv1.WorkspaceTab
					for _, tab := range allTabs {
						if len(req.GetWorkspaceIds()) == 0 || slices.Contains(req.GetWorkspaceIds(), tab.GetWorkspaceId()) {
							filtered = append(filtered, tab)
						}
					}
					b, err := proto.Marshal(&leapmuxv1.ListTabsResponse{Tabs: filtered})
					return b, err, true
				case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
					var req leapmuxv1.LocateTabRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					for _, tab := range allTabs {
						if tab.GetTab().GetTabId() == req.GetTabId() {
							b, err := proto.Marshal(&leapmuxv1.LocateTabResponse{Tab: tab})
							return b, err, true
						}
					}
					return nil, connect.NewError(connect.CodeNotFound, "tab not found"), true
				case leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure:
					var req leapmuxv1.GetWorkspaceRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					b, err := proto.Marshal(&leapmuxv1.GetWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: req.GetWorkspaceId()}})
					return b, err, true
				default:
					return nil, nil, false
				}
			},
		}
	})
	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	inv := captureTestInvocation(t, "wait [agent...]", addTargetWorkspaceFlag, "--workspace", ws1)
	inv.Context = t.Context()
	s, err := openSession(inv)
	require.NoError(t, err)
	defer s.Close()

	targets, err := s.resolveVariadicTabs(resolve.KindAgent, []string{"children"}, resolve.Need{WorkerID: true})
	require.NoError(t, err)

	gotIDs := make([]string, 0, len(targets))
	for _, tgt := range targets {
		gotIDs = append(gotIDs, tgt.ID)
	}
	assert.Equal(t, []string{virtualChildID, spawnedWS1ID}, gotIDs, "workspace-scoped children must include only ws1 children and exclude ws2 spawned children")

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, listTabsScopes)
	assert.Equal(t, []string{ws1}, listTabsScopes[0], "resolveChildAgents must use the workspace-scoped listing.Tabs")
	require.Len(t, agentReqs, 1, "same-worker children resolution must combine TabIds and SpawnedByAgentIds in one RPC")
	assert.Equal(t, []string{parentID}, agentReqs[0].GetTabIds())
	assert.True(t, agentReqs[0].GetIncludeDescendants())
	assert.Equal(t, []string{parentID}, agentReqs[0].GetSpawnedByAgentIds())
	assert.NotContains(t, agentReqs[0].GetTabIds(), unrelatedWS1ID, "unrelated open tabs must never be queried via TabIds")
}

func TestResolveChildAgents_CrossWorkerUsesSpawnedByAgentIdsWithoutHydratingUnrelatedTabs(t *testing.T) {
	parentID := fullTestID("ag-xw-par")
	spawnedOnBID := fullTestID("ag-xw-spb")
	unrelatedOnBID := fullTestID("ag-xw-unb")
	ws1 := fullTestID("ws-xw-1")

	allTabs := []*leapmuxv1.WorkspaceTab{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID}, TileId: "tile-1", WorkerId: "worker-A", WorkspaceId: ws1},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: spawnedOnBID}, TileId: "tile-1", WorkerId: "worker-B", WorkspaceId: ws1},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: unrelatedOnBID}, TileId: "tile-1", WorkerId: "worker-B", WorkspaceId: ws1},
	}
	agentsA := map[string]*leapmuxv1.AgentInfo{
		parentID: {Id: parentID, Title: "Parent"},
	}
	agentsB := map[string]*leapmuxv1.AgentInfo{
		spawnedOnBID:   {Id: spawnedOnBID, Title: "Remote Spawned", SpawnedByAgentId: parentID},
		unrelatedOnBID: {Id: unrelatedOnBID, Title: "Remote Unrelated"},
	}

	var (
		mu    sync.Mutex
		reqsB []*leapmuxv1.ListAgentsRequest
	)
	dispA := &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
		var req leapmuxv1.ListAgentsRequest
		require.NoError(t, proto.Unmarshal(body, &req))
		return &leapmuxv1.ListAgentsResponse{Agents: matchMockListAgents(agentsA, &req)}, nil
	}}
	dispB := &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
		var req leapmuxv1.ListAgentsRequest
		require.NoError(t, proto.Unmarshal(body, &req))
		mu.Lock()
		reqsB = append(reqsB, &req)
		mu.Unlock()
		return &leapmuxv1.ListAgentsResponse{Agents: matchMockListAgents(agentsB, &req)}, nil
	}}

	hub := &recordingHub{
		workers: workerRows("worker-A", "worker-B"),
		tabs:    allTabs,
	}
	h := startHubChannelHarness(t, hub, dispA)
	h.managerForWorker("worker-B").SetDispatcher(harnessDispatcher(dispB))

	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	inv := captureTestInvocation(t, "wait [agent...]", addTargetWorkspaceFlag)
	inv.Command.Root().PersistentFlags().String("hub", h.url, "")
	require.NoError(t, inv.Command.Root().PersistentFlags().Set("hub", h.url))
	inv.Context = t.Context()
	s, err := openSession(inv)
	require.NoError(t, err)
	defer s.Close()

	targets, err := s.resolveVariadicTabs(resolve.KindAgent, []string{"children"}, resolve.Need{WorkerID: true})
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, spawnedOnBID, targets[0].ID)
	assert.Equal(t, "worker-B", targets[0].WorkerID)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, reqsB, 1)
	assert.Empty(t, reqsB[0].GetTabIds(), "remote worker query must use SpawnedByAgentIds only, never TabIds")
	assert.Equal(t, []string{parentID}, reqsB[0].GetSpawnedByAgentIds())
}

func TestAgentTreeOverIPC_HidesFinishedUnopenedSubagentsByDefault(t *testing.T) {
	rootID := fullTestID("ag-root")
	openDoneID := fullTestID("ag-open")
	pausedID := fullTestID("ag-pause")
	runningID := fullTestID("ag-run")
	hiddenLeafID := fullTestID("ag-hleaf")
	hiddenSubParentID := fullTestID("ag-hsubp")
	hiddenSubChildID := fullTestID("ag-hsubc")
	bridgeDoneID := fullTestID("ag-bridge")
	spawnedPeerID := fullTestID("ag-peer")

	allAgents := map[string]*leapmuxv1.AgentInfo{
		rootID: {
			Id: rootID, Title: "Coordinator",
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		},
		openDoneID: {
			Id: openDoneID, Title: "Opened Done", ParentAgentId: rootID, RootAgentId: rootID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_STOPPED,
		},
		pausedID: {
			Id: pausedID, Title: "Paused Sub", ParentAgentId: rootID, RootAgentId: rootID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_PAUSED,
		},
		runningID: {
			Id: runningID, Title: "Running Sub", ParentAgentId: rootID, RootAgentId: rootID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_RUNNING,
		},
		hiddenLeafID: {
			Id: hiddenLeafID, Title: "Hidden Leaf", ParentAgentId: rootID, RootAgentId: rootID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED,
		},
		hiddenSubParentID: {
			Id: hiddenSubParentID, Title: "Hidden Parent", ParentAgentId: rootID, RootAgentId: rootID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_FAILED,
		},
		hiddenSubChildID: {
			Id: hiddenSubChildID, Title: "Hidden Child", ParentAgentId: hiddenSubParentID, RootAgentId: rootID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED,
		},
		// Finished unopened subagent that spawned an open peer agent: must stay visible as ancestor.
		bridgeDoneID: {
			Id: bridgeDoneID, Title: "Bridge Done", ParentAgentId: rootID, RootAgentId: rootID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED,
		},
		spawnedPeerID: {
			Id: spawnedPeerID, Title: "Spawned Peer", SpawnedByAgentId: bridgeDoneID,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		},
	}

	hub := &recordingHub{
		workers: workerRows("worker-A"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID},
			TileId:      "tile-1",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
		tabs: []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: openDoneID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: spawnedPeerID}, WorkerId: "worker-A", WorkspaceId: "ws-1"},
		},
	}
	disp := &codedWorkerDispatcher{fn: func(_ string, body []byte) (proto.Message, error) {
		var req leapmuxv1.ListAgentsRequest
		require.NoError(t, proto.Unmarshal(body, &req))
		return &leapmuxv1.ListAgentsResponse{Agents: matchMockListAgents(allAgents, &req)}, nil
	}}
	startSpawnIPC(t, hub, disp)

	// Default hides 3 finished unopened subagents (hiddenLeafID, hiddenSubParentID, hiddenSubChildID).
	textOut := runControlText(t, "agent", "tree", rootID)
	require.Equal(t, cli.ExitOK, textOut.Code, textOut.Stderr)
	assert.Contains(t, textOut.Stdout, `stopped  "Opened Done"`)
	assert.Contains(t, textOut.Stdout, `paused  "Paused Sub"`)
	assert.Contains(t, textOut.Stdout, `working  "Running Sub"`)
	assert.Contains(t, textOut.Stdout, `succeeded  "Bridge Done"`)
	assert.Contains(t, textOut.Stdout, `"Spawned Peer"`)
	assert.NotContains(t, textOut.Stdout, `"Hidden Leaf"`)
	assert.NotContains(t, textOut.Stdout, `"Hidden Parent"`)
	assert.NotContains(t, textOut.Stdout, `"Hidden Child"`)
	assert.Contains(t, textOut.Stdout, "Hidden (3 finished subagents; pass --all to show)")

	jsonOut := runControl(t, "agent", "tree", rootID).Data(t)
	assert.EqualValues(t, 3, jsonOut["hidden_subagents"])

	// --all includes every finished unopened subagent with its real status.
	allOut := runControlText(t, "agent", "tree", rootID, "--all")
	require.Equal(t, cli.ExitOK, allOut.Code, allOut.Stderr)
	assert.Contains(t, allOut.Stdout, `succeeded  "Hidden Leaf"`)
	assert.Contains(t, allOut.Stdout, `failed  "Hidden Parent"`)
	assert.Contains(t, allOut.Stdout, `succeeded  "Hidden Child"`)
	assert.NotContains(t, allOut.Stdout, "Hidden (")

	allJSON := runControl(t, "agent", "tree", rootID, "--all").Data(t)
	assert.NotContains(t, allJSON, "hidden_subagents")

	// Querying a finished unopened subagent directly keeps it as the root and
	// still hides its finished unopened children unless --all is passed.
	hub.locateTab = &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: hiddenSubParentID},
		TileId:      "tile-1",
		WorkerId:    "worker-A",
		WorkspaceId: "ws-1",
	}
	subRootOut := runControlText(t, "agent", "tree", hiddenSubParentID)
	require.Equal(t, cli.ExitOK, subRootOut.Code, subRootOut.Stderr)
	assert.Contains(t, subRootOut.Stdout, `failed  "Hidden Parent"`)
	assert.NotContains(t, subRootOut.Stdout, `"Hidden Child"`)
	assert.Contains(t, subRootOut.Stdout, "Hidden (1 finished subagent; pass --all to show)")
}
