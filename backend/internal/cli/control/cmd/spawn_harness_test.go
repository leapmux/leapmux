package cmd

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
	"github.com/leapmux/leapmux/internal/worker/service"
)

// Shared scaffolding for the "run this command from inside a
// worker-spawned agent" regression tests. A spawned agent talks to
// its worker over a per-agent unix socket (controlipc), and the
// worker proxies `hub.*` calls onward using a delegation bearer --
// a bearer the hub limits with `auth.CeilingFor(BearerKindDelegation)`.
// Any hub RPC needing a scope outside that ceiling comes back denied,
// so these tests stand up a hub stub that refuses everything but the
// workspace listing and assert the command still completes.
//
// The stub is DELIBERATELY narrower than the live ceiling, which admits
// worker:read. A test that mirrored the ceiling exactly would stop
// exercising the tolerance the moment the ceiling widened, and the
// tolerance is the behaviour under test: the CLI must complete whatever
// the bearer was granted.

// shortIPCSocket builds a unix-socket path in a short directory (see
// testutil.ShortTempDir), so that it fits the platform's sun_path limit
// (~104 chars on macOS). t.TempDir() routinely produces directories that
// exceed it.
func shortIPCSocket(t *testing.T) string {
	t.Helper()
	return "unix:" + filepath.Join(testutil.ShortTempDir(t, "leapmux-spawn-"), "ipc.sock")
}

// recordingHub is a controlipc.HubClient stub that serves
// ListWorkspaces and ListArchivedWorkspaces and refuses everything else: the
// narrowest grant a worker-spawned agent's bearer could carry. A command that reaches for
// WorkerManagementService (GetWorker, ListWorkers) inside a spawn
// therefore gets PermissionDenied here, which is the case each test
// below asserts the command survives.
type recordingHub struct {
	// account, when non-nil, is the store of a real Hub. The harness with a channel then serves the
	// workspaces and the sections from it.
	account store.Store
	// answer, when non-nil, answers every call instead of the fields below.
	answer            func(procedure string, payload []byte) (proto.Message, error)
	listWorkspacesErr error
	// workspaces holds the active and the archived workspaces. sections states
	// which of them are archived.
	workspaces []*leapmuxv1.Workspace
	// titles holds the workspace titles that the Worker of the harness gives, by the workspace ID.
	titles           map[string]string
	sections         *leapmuxv1.ListSectionsResponse
	tabs             []*leapmuxv1.WorkspaceTab
	systemBuild      *leapmuxv1.BuildInfo
	readLayoutEvents func(*leapmuxv1.ReadLayoutEventsRequest) (*leapmuxv1.ReadLayoutEventsResponse, error)
	workerEnrollment func() int64
	workerInventory  func() *leapmuxv1.GetWorkerInventoryResponse
	// listWorkerPages, when non-nil, makes the stub answer ListWorkers one
	// page at a time: the cursor "" reads the first page, and the cursor
	// "page-N" reads page N. Each page but the last carries the next cursor.
	listWorkerPages [][]string

	// stallLastWorkerPage makes the last page of listWorkerPages answer its
	// own cursor as the next one, the way a hub with a pagination fault
	// would, instead of the empty cursor that ends the listing.
	stallLastWorkerPage bool

	// workers, when non-nil, makes the stub answer GetWorker instead of
	// denying it, the way the hub answers a bearer that holds worker:read:
	// the row whose id the request carries, and NotFound for any other id.
	// The CLI's worker preflight asks GetWorker, so a test can pin the
	// preflight's positive behaviour over the same harness.
	workers []*leapmuxv1.Worker

	// getWorkerErr, when non-nil, is what GetWorker answers instead of a
	// row or the denial: a failure of the lookup itself.
	getWorkerErr error

	// refuseChannelOpen, when non-nil, is what the hub of a hubChannelHarness
	// answers to a channel open, the way a hub answers for an offline worker.
	refuseChannelOpen error

	// unlocatableTab makes LocateTab answer NotFound even when layout
	// is set, the way the hub answers for a quake terminal, which has no layout
	// tab.
	unlocatableTab bool

	// locateTabErr simulates a failed read without asserting that the tab is absent.
	locateTabErr error

	// onExecuteCommands, when non-nil, answers ExecuteLayoutCommands. A test
	// that needs the layout write to fail in a particular way, or to block,
	// supplies it.
	onExecuteCommands func(ctx context.Context) ([]byte, error)
	onExecuteCommand  func(*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error)

	// onGetLayoutSnapshot, when non-nil, answers GetLayoutSnapshot instead of
	// the layout snapshot. A test that needs the layout bootstrap to fail, or
	// to stay in flight, supplies it.
	onGetLayoutSnapshot func(ctx context.Context) ([]byte, error)
	// layoutOf, when non-nil, answers GetLayoutSnapshot with the workspaces that
	// the request selects, as the Hub does. `layout` ignores that selection.
	layoutOf func(workspaceIDs []string) (*leapmuxv1.LayoutStateSnapshot, error)

	// layout, when non-nil, answers GetLayoutSnapshot with this snapshot.
	// A command that bootstraps the layout (every `tab` mutation) needs one
	// before it can preflight its target, so a test that drives such a command
	// end to end supplies the tree its tab lives in.
	layout *leapmuxv1.LayoutStateSnapshot

	// locateTab, when non-nil, is the tab LocateTab answers with. It
	// stands alone from layout, because a command can resolve a
	// tab without bootstrapping the layout: `tab rename` reads only
	// (tab id, tab type, worker id) and submits no command. A test of such
	// a command declares the tab here instead of supplying a tree it
	// never reads.
	locateTab *leapmuxv1.WorkspaceTab

	// relocatedTab, when non-nil, is what every LocateTab AFTER the first
	// answers with: a tab that moved after the first lookup. A command that
	// looks the tab up once never reads it.
	relocatedTab *leapmuxv1.WorkspaceTab

	// canonicalPlacement makes fixture lookups read their exact IDs from the state.
	canonicalPlacement bool
	createWorkspace    func(*leapmuxv1.CreateWorkspaceRequest) (*leapmuxv1.CreateWorkspaceResponse, error)
	deleteWorkspace    func(*leapmuxv1.DeleteWorkspaceRequest) (*leapmuxv1.DeleteWorkspaceResponse, error)

	mu sync.Mutex
	// procedures records the procedure path of each call, in order.
	procedures []string
	locates    int
	// workerPageLimits records the page limit of each ListWorkers request
	// that listWorkerPages answers.
	workerPageLimits []int32
	// listRequests records id_prefix, limit, and workspace_ids for List* RPCs.
	listRequests []recordedListCall
}

type recordedListCall struct {
	procedure    string
	idPrefix     string
	limit        int32
	workspaceIDs []string
}

func (h *recordingHub) recordListCall(procedure, idPrefix string, limit int32, workspaceIDs []string) {
	h.mu.Lock()
	h.listRequests = append(h.listRequests, recordedListCall{
		procedure:    procedure,
		idPrefix:     idPrefix,
		limit:        limit,
		workspaceIDs: append([]string(nil), workspaceIDs...),
	})
	h.mu.Unlock()
}

func (h *recordingHub) recordedListCalls() []recordedListCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]recordedListCall(nil), h.listRequests...)
}

// workerTitles returns titles. A Hub that lists no workspaces answers with its own ws-1, whose title
// is First.
func (h *recordingHub) workerTitles() map[string]string {
	if h.workspaces == nil && h.titles == nil {
		return map[string]string{"ws-1": "First"}
	}
	return h.titles
}

// requestedWorkspace returns the row of workspaces that a GetWorkspaceRequest asks for, or nil.
func (h *recordingHub) requestedWorkspace(payload []byte) *leapmuxv1.Workspace {
	var req leapmuxv1.GetWorkspaceRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		return nil
	}
	for _, workspace := range h.workspaces {
		if workspace.GetId() == req.GetWorkspaceId() {
			return workspace
		}
	}
	return nil
}

func (h *recordingHub) CallInner(ctx context.Context, _ userid.UserID, procedure string, payload []byte) ([]byte, error) {
	h.mu.Lock()
	h.procedures = append(h.procedures, procedure)
	h.mu.Unlock()
	if h.answer != nil {
		message, err := h.answer(procedure, payload)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(message)
	}
	switch {
	case procedure == leapmuxv1connect.WorkerManagementServiceGetWorkerInventoryProcedure && (h.workerInventory != nil || h.workerEnrollment != nil):
		if h.workerInventory != nil {
			return proto.Marshal(h.workerInventory())
		}
		ids := make([]string, 0, len(h.workers))
		for _, w := range h.workers {
			ids = append(ids, w.GetId())
		}
		return proto.Marshal(&leapmuxv1.GetWorkerInventoryResponse{
			OwnerUserId: "u-spawn", Revision: h.workerEnrollment(), WorkerIds: ids,
		})
	case procedure == leapmuxv1connect.WorkspaceServiceReadLayoutEventsProcedure && h.readLayoutEvents != nil:
		request := new(leapmuxv1.ReadLayoutEventsRequest)
		if err := proto.Unmarshal(payload, request); err != nil {
			return nil, err
		}
		page, err := h.readLayoutEvents(request)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(page)
	case procedure == leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure && h.listWorkspacesErr != nil:
		return nil, h.listWorkspacesErr
	case procedure == leapmuxv1connect.SystemServiceGetSystemInfoProcedure && h.systemBuild != nil:
		return proto.Marshal(&leapmuxv1.GetSystemInfoResponse{Build: h.systemBuild})
	case procedure == leapmuxv1connect.SectionServiceListSectionsProcedure && h.sections != nil:
		var req leapmuxv1.ListSectionsRequest
		if len(payload) > 0 {
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
			}
		}
		h.recordListCall(procedure, req.GetIdPrefix(), 0, nil)
		sections := h.sections.GetSections()
		if prefix := req.GetIdPrefix(); prefix != "" {
			filtered := make([]*leapmuxv1.Section, 0, len(sections))
			for _, sec := range sections {
				if strings.HasPrefix(sec.GetId(), prefix) {
					filtered = append(filtered, sec)
				}
			}
			sections = filtered
		}
		return proto.Marshal(&leapmuxv1.ListSectionsResponse{
			Sections: sections,
			Items:    h.sections.GetItems(),
		})
	case procedure == leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure:
		var req leapmuxv1.ListWorkspacesRequest
		if len(payload) > 0 {
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
			}
		}
		h.recordListCall(procedure, req.GetIdPrefix(), 0, nil)
		return proto.Marshal(&leapmuxv1.ListWorkspacesResponse{
			Workspaces: h.listedWorkspaces(req.GetIdPrefix(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE),
		})
	case procedure == leapmuxv1connect.WorkspaceServiceListArchivedWorkspacesProcedure:
		var req leapmuxv1.ListArchivedWorkspacesRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
		}
		h.recordListCall(procedure, req.GetIdPrefix(), req.GetPage().GetLimit(), nil)
		return proto.Marshal(&leapmuxv1.ListArchivedWorkspacesResponse{
			Workspaces: h.listedWorkspaces(req.GetIdPrefix(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED),
			Page:       &leapmuxv1.PageResponse{},
		})
	// The three round-trips a `tab` mutation makes before it touches the tab:
	// the resolver's existence check and tab lookup, then the CRDT bootstrap.
	// All three answer only when a test supplies a snapshot, so a test that
	// wants the denial keeps getting it.
	case procedure == leapmuxv1connect.WorkspaceServiceCreateWorkspaceProcedure && h.createWorkspace != nil:
		var req leapmuxv1.CreateWorkspaceRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		response, err := h.createWorkspace(&req)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(response)
	case procedure == leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure && h.deleteWorkspace != nil:
		var req leapmuxv1.DeleteWorkspaceRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		response, err := h.deleteWorkspace(&req)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(response)
	case procedure == leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure && h.requestedWorkspace(payload) != nil:
		return proto.Marshal(&leapmuxv1.GetWorkspaceResponse{Workspace: h.requestedWorkspace(payload)})
	case procedure == leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure && h.canonicalPlacement:
		var req leapmuxv1.GetWorkspaceRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		if indexLayoutSnapshot(h.layout).Workspaces[req.GetWorkspaceId()] != nil {
			return proto.Marshal(&leapmuxv1.GetWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: req.GetWorkspaceId()}})
		}
		return nil, connect.NewError(connect.CodeNotFound, "workspace not found")
	case procedure == leapmuxv1connect.WorkspaceServiceLocateTabProcedure && h.canonicalPlacement:
		var req leapmuxv1.LocateTabRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		snap := indexLayoutSnapshot(h.layout)
		row := snap.Tabs[req.GetTabId()]
		if row != nil {
			tileID := row.GetTileId()
			wsID := row.GetWorkspaceId()
			if wsID == "" {
				wsID = nodeWorkspaceFromState(snap, tileID)
			}
			return proto.Marshal(&leapmuxv1.LocateTabResponse{Tab: &leapmuxv1.WorkspaceTab{
				Tab: identForTab(refForTab(row)), WorkerId: row.GetWorkerId(), TileId: tileID,
				WorkspaceId: wsID, ParentTabId: row.GetParentTabId(), AttentionMode: row.GetAttentionMode(),
			}})
		}
		return nil, connect.NewError(connect.CodeNotFound, "tab not found")
	case procedure == leapmuxv1connect.WorkspaceServiceLocateTileProcedure && h.canonicalPlacement:
		var req leapmuxv1.LocateTileRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		if wsID := nodeWorkspaceFromState(indexLayoutSnapshot(h.layout), req.GetTileId()); wsID != "" {
			return proto.Marshal(&leapmuxv1.LocateTileResponse{WorkspaceId: wsID})
		}
		return nil, connect.NewError(connect.CodeNotFound, "tile not found")
	case procedure == leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure && h.layout != nil:
		return proto.Marshal(&leapmuxv1.GetWorkspaceResponse{
			Workspace: &leapmuxv1.Workspace{Id: "ws-1", CreatedBy: "u-spawn"},
		})
	case procedure == leapmuxv1connect.WorkspaceServiceLocateTabProcedure && h.locateTabErr != nil:
		return nil, h.locateTabErr
	case procedure == leapmuxv1connect.WorkspaceServiceLocateTabProcedure && h.unlocatableTab:
		return nil, connect.NewError(connect.CodeNotFound, "tab not found")
	case procedure == leapmuxv1connect.WorkspaceServiceLocateTabProcedure && (h.locateTab != nil || h.layout != nil):
		h.mu.Lock()
		h.locates++
		relocated := h.locates > 1 && h.relocatedTab != nil
		h.mu.Unlock()
		if relocated {
			return proto.Marshal(&leapmuxv1.LocateTabResponse{Tab: h.relocatedTab})
		}
		tab := h.locateTab
		if tab == nil && h.layout != nil {
			var req leapmuxv1.LocateTabRequest
			if err := proto.Unmarshal(payload, &req); err == nil && req.GetTabId() != "" {
				snap := indexLayoutSnapshot(h.layout)
				if row := snap.Tabs[req.GetTabId()]; row != nil {
					tileID := row.GetTileId()
					wsID := row.GetWorkspaceId()
					if wsID == "" {
						wsID = nodeWorkspaceFromState(snap, tileID)
					}
					workerID := row.GetWorkerId()
					if workerID == "" {
						workerID = "worker-A"
					}
					tab = &leapmuxv1.WorkspaceTab{
						Tab: identForTab(refForTab(row)), WorkerId: workerID, TileId: tileID,
						WorkspaceId: wsID, ParentTabId: row.GetParentTabId(), AttentionMode: row.GetAttentionMode(),
					}
				}
			}
		}
		if tab == nil {
			tab = &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-2"},
				TileId:      "root-1",
				WorkerId:    "worker-A",
				WorkspaceId: "ws-1",
			}
		}
		return proto.Marshal(&leapmuxv1.LocateTabResponse{Tab: tab})
	// The layout verbs resolve a TILE the same way `tab` verbs resolve a tab.
	// The snapshot already states which workspace the tile is in, so answering
	// from it keeps one source of truth for the tree in a test.
	case procedure == leapmuxv1connect.WorkspaceServiceLocateTileProcedure && h.layout != nil:
		return proto.Marshal(&leapmuxv1.LocateTileResponse{WorkspaceId: "ws-1"})
	case procedure == leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure && h.onGetLayoutSnapshot != nil:
		return h.onGetLayoutSnapshot(ctx)
	case procedure == leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure && h.layoutOf != nil:
		var req leapmuxv1.GetLayoutSnapshotRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		snapshot, err := h.layoutOf(req.GetWorkspaceIds())
		if err != nil {
			return nil, err
		}
		return proto.Marshal(&leapmuxv1.GetLayoutSnapshotResponse{Snapshot: snapshot})
	case procedure == leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure && h.layout != nil:
		return proto.Marshal(&leapmuxv1.GetLayoutSnapshotResponse{Snapshot: h.layout})
	case procedure == leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure && h.onExecuteCommand != nil:
		var request leapmuxv1.ExecuteLayoutCommandsRequest
		if err := proto.Unmarshal(payload, &request); err != nil {
			return nil, err
		}
		results := make([]*leapmuxv1.LayoutCommandResult, 0, len(request.GetCommands()))
		for _, env := range request.GetCommands() {
			result, err := h.onExecuteCommand(env)
			if err != nil {
				return nil, err
			}
			if result.GetClientSeq() == 0 {
				result.ClientSeq = env.GetClientSeq()
			}
			if result.GetIdempotencyKey() == "" {
				result.IdempotencyKey = env.GetIdempotencyKey()
			}
			if result.GetOutcome() == nil {
				result.Outcome = &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: 1}}
			}
			results = append(results, result)
		}
		return proto.Marshal(&leapmuxv1.ExecuteLayoutCommandsResponse{Results: results, Rev: 1})
	case procedure == leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure && h.onExecuteCommands != nil:
		raw, err := h.onExecuteCommands(ctx)
		if err != nil {
			return nil, err
		}
		var response leapmuxv1.ExecuteLayoutCommandsResponse
		if err := proto.Unmarshal(raw, &response); err != nil {
			return nil, err
		}
		return marshalCommandFixture(payload, &response)
	case procedure == leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure && h.getWorkerErr != nil:
		return nil, h.getWorkerErr
	case procedure == leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure && h.workers != nil:
		return h.answerGetWorker(payload)
	case procedure == leapmuxv1connect.WorkerManagementServiceListWorkersProcedure && h.listWorkerPages != nil:
		return h.answerWorkerPage(payload)
	// The list calls that resolve a short target. They answer from the same
	// rows that the lookups above serve, so a test that gives a short id
	// resolves it the way the CLI resolves a prefix.
	case procedure == leapmuxv1connect.WorkerManagementServiceListWorkersProcedure && h.workers != nil:
		var req leapmuxv1.ListWorkersRequest
		if len(payload) > 0 {
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
			}
		}
		h.recordListCall(procedure, req.GetIdPrefix(), req.GetPage().GetLimit(), nil)
		workers := h.workers
		if prefix := req.GetIdPrefix(); prefix != "" {
			filtered := make([]*leapmuxv1.Worker, 0, len(workers))
			for _, w := range workers {
				if strings.HasPrefix(w.GetId(), prefix) {
					filtered = append(filtered, w)
				}
			}
			workers = filtered
		}
		return proto.Marshal(&leapmuxv1.ListWorkersResponse{Workers: workers, Page: &leapmuxv1.PageResponse{}})
	case procedure == leapmuxv1connect.WorkspaceServiceListTabsProcedure && (h.tabs != nil || h.locateTab != nil || h.layout != nil):
		var req leapmuxv1.ListTabsRequest
		if len(payload) > 0 {
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
			}
		}
		h.recordListCall(procedure, req.GetIdPrefix(), 0, req.GetWorkspaceIds())
		tabs := h.tabs
		if tabs == nil {
			tabs = h.listedTabs()
		}
		if prefix := req.GetIdPrefix(); prefix != "" {
			filtered := make([]*leapmuxv1.WorkspaceTab, 0, len(tabs))
			for _, tab := range tabs {
				if strings.HasPrefix(tab.GetTab().GetTabId(), prefix) {
					filtered = append(filtered, tab)
				}
			}
			tabs = filtered
		}
		return proto.Marshal(&leapmuxv1.ListTabsResponse{Tabs: tabs})
	default:
		return nil, connect.NewError(connect.CodePermissionDenied, "delegation token cannot call this procedure: "+procedure)
	}
}

// listedWorkspaces returns the workspaces of one archive state, as the hub places them by
// their section.
func (h *recordingHub) listedWorkspaces(idPrefix string, state leapmuxv1.WorkspaceArchiveState) []*leapmuxv1.Workspace {
	all := h.workspaces
	if all == nil {
		all = []*leapmuxv1.Workspace{{Id: "ws-1", CreatedBy: "u-spawn"}}
	}
	index := indexSections(h.sections)
	var out []*leapmuxv1.Workspace
	for _, workspace := range all {
		if strings.HasPrefix(workspace.GetId(), idPrefix) && index.archiveState(workspace.GetId()) == state {
			listed := proto.CloneOf(workspace)
			listed.ArchiveState = state
			out = append(out, listed)
		}
	}
	return out
}

// listedTabs is what ListTabs answers: the tab that LocateTab serves, and
// every live tab of the snapshot, in workspace ws-1.
func (h *recordingHub) listedTabs() []*leapmuxv1.WorkspaceTab {
	var out []*leapmuxv1.WorkspaceTab
	seen := map[string]bool{}
	if h.locateTab != nil {
		out = append(out, h.locateTab)
		seen[h.locateTab.GetTab().GetTabId()] = true
	}
	snap := indexLayoutSnapshot(h.layout)
	ids := make([]string, 0, len(snap.Tabs))
	for id := range snap.Tabs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		rec := snap.Tabs[id]
		if seen[id] || rec == nil {
			continue
		}
		workerID := rec.GetWorkerId()
		if workerID == "" {
			// The hub places every tab on a worker. A snapshot that leaves the
			// field unset means the spawn's own worker.
			workerID = "worker-A"
		}
		wsID := rec.GetWorkspaceId()
		if wsID == "" {
			wsID = nodeWorkspaceFromState(snap, rec.GetTileId())
		}
		if wsID == "" {
			wsID = "ws-1"
		}
		out = append(out, &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: rec.GetTab().GetTabType(), TabId: id},
			TileId:      rec.GetTileId(),
			WorkerId:    workerID,
			WorkspaceId: wsID,
			ParentTabId: rec.GetParentTabId(), AttentionMode: rec.GetAttentionMode(),
		})
	}
	return out
}

// answerGetWorker serves the row of workers whose id the request carries, and
// NotFound for any other id, as the hub's GetWorker does.
func (h *recordingHub) answerGetWorker(payload []byte) ([]byte, error) {
	var req leapmuxv1.GetWorkerRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	for _, w := range h.workers {
		if w.GetId() == req.GetWorkerId() {
			return proto.Marshal(&leapmuxv1.GetWorkerResponse{Worker: w})
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "worker not found")
}

// workerRows builds the minimal GetWorker rows for ids, for a test that needs
// the preflight to find a worker and reads nothing else from the row.
func workerRows(ids ...string) []*leapmuxv1.Worker {
	rows := make([]*leapmuxv1.Worker, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, &leapmuxv1.Worker{Id: id})
	}
	return rows
}

// answerWorkerPage serves one page of listWorkerPages, chosen by the
// request's cursor.
func (h *recordingHub) answerWorkerPage(payload []byte) ([]byte, error) {
	var req leapmuxv1.ListWorkersRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	h.recordListCall(leapmuxv1connect.WorkerManagementServiceListWorkersProcedure, req.GetIdPrefix(), req.GetPage().GetLimit(), nil)
	h.mu.Lock()
	h.workerPageLimits = append(h.workerPageLimits, req.GetPage().GetLimit())
	h.mu.Unlock()
	if prefix := req.GetIdPrefix(); prefix != "" {
		var matched []*leapmuxv1.Worker
		for _, pageIDs := range h.listWorkerPages {
			for _, id := range pageIDs {
				if strings.HasPrefix(id, prefix) {
					matched = append(matched, &leapmuxv1.Worker{Id: id})
				}
			}
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].GetId() < matched[j].GetId() })
		next := ""
		if limit := int(req.GetPage().GetLimit()); limit > 0 && len(matched) > limit {
			matched = matched[:limit]
			next = "page-prefix-next"
		}
		return proto.Marshal(&leapmuxv1.ListWorkersResponse{Workers: matched, Page: &leapmuxv1.PageResponse{NextCursor: next}})
	}
	index := 0
	if cursor := req.GetPage().GetCursor(); cursor != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(cursor, "page-"))
		if err != nil || n <= 0 || n >= len(h.listWorkerPages) {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("bad cursor %q", cursor))
		}
		index = n
	}
	workers := make([]*leapmuxv1.Worker, 0, len(h.listWorkerPages[index]))
	for _, id := range h.listWorkerPages[index] {
		workers = append(workers, &leapmuxv1.Worker{Id: id})
	}
	next := ""
	switch {
	case index+1 < len(h.listWorkerPages):
		next = "page-" + strconv.Itoa(index+1)
	case h.stallLastWorkerPage:
		next = req.GetPage().GetCursor()
	}
	return proto.Marshal(&leapmuxv1.ListWorkersResponse{Workers: workers, Page: &leapmuxv1.PageResponse{NextCursor: next}})
}

func (h *recordingHub) called() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.procedures...)
}

func (h *recordingHub) requestedWorkerPageLimits() []int32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]int32(nil), h.workerPageLimits...)
}

// writeProtoResponse answers one inner RPC of a stub dispatcher with resp.
func writeProtoResponse(w channel.ResponseWriter, resp proto.Message) {
	payload, err := proto.Marshal(resp)
	if err != nil {
		_ = w.SendError(int32(codes.Internal), err.Error())
		return
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
}

// spawnedIPC is the tab socket that startSpawnIPC started, with the store of
// its tunnel sessions and the bus that the store publishes on. StopWorker ends
// the lifetime of the socket, as a stop of the Worker does before the socket
// closes.
type spawnedIPC struct {
	Server     *controlipc.Server
	TabTunnels *service.TabTunnelStore
	Events     *service.PrivateEventsBus
	StopWorker context.CancelFunc
}

// startSpawnIPC stands up the per-agent local-IPC server a worker
// gives every process it spawns and points LEAPMUX_CONTROL_SOCK /
// LEAPMUX_CONTROL_TOKEN at it. `hub` receives the `hub.*` calls the
// router proxies onward; `disp` answers `worker.*` calls routed back
// to this same worker (pass nil for commands that make none).
//
// Every LEAPMUX_CONTROL_*_ID variable is cleared first so the test
// declares exactly which ones the spawn injects; the worker's real
// injection list lives in controlipc.EnvVars.
//
// Each configure function adjusts the router before the server starts, for a
// test that needs a part of it the arguments do not state.
func startSpawnIPC(t *testing.T, hub *recordingHub, disp controlipc.LocalDispatcher, configure ...func(*controlipc.Router)) spawnedIPC {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses unix sockets; npipe variant exercised elsewhere")
	}
	clearRemoteEnv(t)

	router := &controlipc.Router{
		WorkerID:        "worker-A",
		UserID:          userid.MustNew("u-spawn"),
		Hub:             hub,
		LocalDispatcher: titleDispatcher{titles: newFakeTitles(hub.workerTitles()), next: disp},
		CallSource:      controlipctest.SourceOfToken,
	}
	for _, apply := range configure {
		apply(router)
	}

	events := service.NewPrivateEventsBus()
	t.Cleanup(events.Stop)
	tabTunnels := service.NewTabTunnelStore(events)
	lifetime, stopWorker := context.WithCancel(context.Background())
	t.Cleanup(stopWorker)

	sockURL := shortIPCSocket(t)
	rawToken := controlipc.MintToken()
	srv, err := controlipc.Listen(controlipc.Options{
		SocketURL: sockURL,
		Token:     rawToken,
		TokenInfo: controlipc.TokenInfo{
			UserID:   userid.MustNew("u-spawn"),
			WorkerID: "worker-A",
			TabID:    "agent-1",
			TabType:  leapmuxv1.TabType_TAB_TYPE_AGENT,
		},
		Router:     router,
		TabTunnels: tabTunnels,
		Lifetime:   lifetime,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	t.Setenv("LEAPMUX_CONTROL_SOCK", sockURL)
	t.Setenv("LEAPMUX_CONTROL_TOKEN", rawToken)
	return spawnedIPC{Server: srv, TabTunnels: tabTunnels, Events: events, StopWorker: stopWorker}
}

// marshalCommandFixture expands an empty result fixture into the exact receipt
// for the request. Explicit outcomes keep their own fields for rejection tests.
func marshalCommandFixture(payload []byte, response *leapmuxv1.ExecuteLayoutCommandsResponse) ([]byte, error) {
	var request leapmuxv1.ExecuteLayoutCommandsRequest
	if err := proto.Unmarshal(payload, &request); err != nil {
		return nil, err
	}
	if len(response.GetResults()) == 0 && len(request.GetCommands()) > 0 {
		response.Results = make([]*leapmuxv1.LayoutCommandResult, len(request.GetCommands()))
		for i := range response.Results {
			response.Results[i] = &leapmuxv1.LayoutCommandResult{}
		}
	}
	for i, result := range response.GetResults() {
		if i < len(request.GetCommands()) && result.GetOutcome() == nil {
			env := request.GetCommands()[i]
			result.ClientSeq = env.GetClientSeq()
			result.IdempotencyKey = env.GetIdempotencyKey()
			result.Outcome = &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: max(response.GetRev(), 1)}}
		}
	}
	if response.Rev == 0 {
		response.Rev = 1
	}
	return proto.Marshal(response)
}
