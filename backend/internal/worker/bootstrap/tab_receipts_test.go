package bootstrap

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	hubservice "github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

// Every close that the Worker did not finish appears in ClosingTabs, because it
// still needs the publication receipt of its tab. Only an admitted close leaves
// Tabs.
func TestBuildTabSync_ReportsUnfinishedCloses(t *testing.T) {
	t.Parallel()
	queries, database := setupTestDBWithHandle(t)
	ctx := t.Context()
	const owner, worker = "user-1", "worker-1"
	const kind = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	committed := int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_COMMITTED)
	cancelRequested := int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_CANCEL_REQUESTED)
	canceled := int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_CANCELED)
	seed := func(user, tabID string, state int64, closed bool, update string, args ...any) {
		t.Helper()
		require.NoError(t, queries.UpsertTerminal(ctx, db.UpsertTerminalParams{ID: tabID, Cols: 80, Rows: 24, Screen: []byte{}}))
		if closed {
			_, err := queries.CloseTerminal(ctx, tabID)
			require.NoError(t, err)
		}
		require.NoError(t, queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
			UserID: user, WorkerID: worker, TabID: tabID, TabType: int64(kind), RequestHash: make([]byte, 32),
			RequestPayload: []byte{}, PublicationPayload: []byte{}, RuntimePayload: []byte{}, PublicationResult: []byte{}, State: state,
		}))
		if update != "" {
			_, err := database.ExecContext(ctx, "UPDATE tab_creations SET "+update+" WHERE tab_id = ?", append(args, tabID)...)
			require.NoError(t, err)
		}
	}
	const cancel = "cancel_mode = ?, cancel_action = ?, cancel_admitted = ?"
	lost := int64(leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE)
	keep := int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP)
	seed(owner, "hosted", committed, false, "")
	seed(owner, "finished", committed, true, "")
	seed(owner, "teardown-open", committed, false, "teardown_pending = TRUE")
	seed(owner, "teardown-closed", canceled, true, "teardown_pending = TRUE")
	seed(owner, "cancel-admitted", cancelRequested, false, cancel, lost, keep, true)
	seed(owner, "cancel-requested", cancelRequested, false, cancel, lost, keep, false)
	seed(owner, "cancel-finished", canceled, true, cancel, lost, keep, true)
	seed("user-2", "foreign-teardown", committed, true, "teardown_pending = TRUE")

	inventory, err := BuildTabSync(ctx, queries, userid.MustNew(owner), worker)
	require.NoError(t, err)
	ids := func(tabs []*leapmuxv1.TabIdent) []string {
		out := make([]string, 0, len(tabs))
		for _, tab := range tabs {
			assert.Equal(t, kind, tab.GetTabType())
			out = append(out, tab.GetTabId())
		}
		return out
	}
	assert.ElementsMatch(t, []string{"hosted", "cancel-requested"}, ids(inventory.GetTabs()))
	assert.ElementsMatch(t, []string{"teardown-open", "teardown-closed", "cancel-admitted", "cancel-requested"}, ids(inventory.GetClosingTabs()))
	assert.False(t, inventory.GetComplete(), "only the client completes a report")
}

// receiptWorker is one Worker with its real database and Service, connected to
// the real layout engine of a Hub by direct calls.
type receiptWorker struct {
	svc         *service.Service
	st          store.Store
	engine      *layout.Engine
	owner       userid.UserID
	workerID    string
	workspaceID string
}

func newReceiptWorker(t *testing.T) *receiptWorker {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "receipt-owner")
	w := &receiptWorker{
		st: st, owner: userid.MustNew(user.ID), workerID: storetest.SeedWorker(t, st, user.ID).ID,
		workspaceID: id.Generate(),
		engine:      layout.NewEngine(st, nil, hubservice.NewLayoutAuthChecker(st)),
	}
	t.Cleanup(w.engine.Close)
	require.NoError(t, st.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
		ID: w.workspaceID, OwnerUserID: w.owner, SealedMeta: sealtest.WorkspaceMeta(t, w.owner.String(), w.workspaceID, "Receipts"), RootNodeID: "root",
	}))
	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID: w.owner, NodeID: "root", WorkspaceID: w.workspaceID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))

	_, database := setupTestDBWithHandle(t)
	registry, err := agent.NewRegistry(claude.Registration())
	require.NoError(t, err)
	keys, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	send := func(*leapmuxv1.ConnectRequest) error { return nil }
	channels := channel.NewManager(w.workerID, keys, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, send, nil, 0, 0)
	t.Cleanup(channels.CloseAll)
	w.svc = service.New(service.Config{
		DB: database, WorkerID: w.workerID, SeedRegisteredBy: user.ID, DataDir: t.TempDir(),
		Channels: channels, Send: send, Agents: agent.NewManager(registry, nil), Terminals: terminal.NewManager(),
		PublishTab: func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			return w.engine.PublishTab(ctx, w.owner, w.workerID, publication, nil)
		},
		ResolveTabPublication: func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
			return w.engine.ResolveTabPublication(ctx, w.owner, w.workerID, publication)
		},
		CancelTabPublication: func(ctx context.Context, publication *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			return w.engine.CancelTabPublication(ctx, w.owner, w.workerID, publication, mode)
		},
		CheckTabRetirement: func(ctx context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
			return w.engine.CheckTabRetirement(ctx, w.owner, w.workerID, tabs)
		},
		RetireNativeAgentTabs: func(ctx context.Context, root *leapmuxv1.TabIdent) error {
			return w.engine.RetireNativeAgentTabs(ctx, w.owner, w.workerID, root)
		},
	})
	t.Cleanup(w.svc.Shutdown)
	return w
}

// host stores an open tab of kind on the Worker and publishes it.
func (w *receiptWorker) host(t *testing.T, kind leapmuxv1.TabType, tabID string) *leapmuxv1.TabPublication {
	t.Helper()
	ctx := t.Context()
	publication := &leapmuxv1.TabPublication{TabType: kind, Creation: &leapmuxv1.TabCreation{
		TabId: tabID,
		Placement: &leapmuxv1.TabPlacement{
			WorkspaceId: w.workspaceID, Destination: &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}},
			Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
		},
	}}
	switch kind {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		require.NoError(t, w.svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: tabID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		require.NoError(t, w.svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{ID: tabID, Cols: 80, Rows: 24, Screen: []byte{}}))
	case leapmuxv1.TabType_TAB_TYPE_FILE:
		require.NoError(t, w.svc.Queries.UpsertWorkerTabPayload(ctx, db.UpsertWorkerTabPayloadParams{
			UserID: w.owner.String(), TabID: tabID, TabType: int64(kind), Payload: mustMarshalFilePayload("/tmp/a.go", ""),
		}))
	default:
		t.Fatalf("unsupported tab type %s", kind)
	}
	response, err := w.svc.PublishTab(ctx, publication)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished(), response)
	payload, err := proto.Marshal(publication)
	require.NoError(t, err)
	result, err := proto.Marshal(response)
	require.NoError(t, err)
	require.NoError(t, w.svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
		UserID: w.owner.String(), WorkerID: w.workerID, TabID: tabID, TabType: int64(kind), RequestHash: make([]byte, 32),
		RequestPayload: []byte{}, PublicationPayload: payload, RuntimePayload: []byte{}, PublicationResult: result,
		State: int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_COMMITTED),
	}))
	return publication
}

// reconnect runs the inventory exchange of a new connection, and returns the
// report of the Worker.
func (w *receiptWorker) reconnect(t *testing.T) *leapmuxv1.WorkerTabInventory {
	t.Helper()
	ctx := testutil.WallClockContext(t)
	snapshot, err := w.engine.BeginWorkerTabInventory(ctx, w.owner, w.workerID)
	require.NoError(t, err)
	require.NoError(t, w.svc.PrepareTabInventory(ctx))
	inventory, err := loadTabInventory(ctx, w.svc.DB, w.svc.RegisteredBy(), w.svc.WorkerID, nil)
	require.NoError(t, err)
	snapshot.RecordHostedTabs(inventory.GetTabs())
	snapshot.RecordClosingTabs(inventory.GetClosingTabs())
	require.NoError(t, w.engine.FinishWorkerTabInventory(ctx, snapshot))
	return inventory
}

// A user closes a tab while its Worker is offline. The receipt of the tab stays
// at the Hub through every connection until the Worker finished the close, and
// the next connection after that deletes it.
func TestTabReceipt_StaysUntilTheWorkerFinishedTheClose(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{
		leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_FILE,
	} {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			w := newReceiptWorker(t)
			const tabID, survivorID = "closed-tab", "open-tab"
			tab := &leapmuxv1.TabIdent{TabType: kind, TabId: tabID}
			survivor := &leapmuxv1.TabIdent{TabType: kind, TabId: survivorID}
			publication := w.host(t, kind, tabID)
			w.host(t, kind, survivorID)
			response, err := w.engine.ExecuteCommands(ctx, layout.ExecuteInput{
				Owner: w.owner, PrincipalID: w.owner.String(),
				Commands: []*leapmuxv1.LayoutCommandEnvelope{{ClientSeq: 1, IdempotencyKey: "close", Command: &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTabs{CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{tab}}},
				}}},
			})
			require.NoError(t, err)
			require.NotNil(t, response.GetResults()[0].GetCommitted(), response.GetResults()[0])
			// requireReceipt also repeats the publication, as a Worker does that lost
			// the first reply. The stored receipt answers it.
			requireReceipt := func() {
				t.Helper()
				_, err := w.svc.PublishTab(ctx, publication)
				require.NoError(t, err)
				_, err = w.st.Layout().GetTab(ctx, w.owner, tabID)
				require.ErrorIs(t, err, store.ErrNotFound, "a repeated publication opened the closed tab again")
				proofs, err := w.svc.CheckTabRetirement(ctx, []*leapmuxv1.TabIdent{tab})
				require.NoError(t, err)
				require.Len(t, proofs, 1)
			}
			requireTabs := func(expected []*leapmuxv1.TabIdent, actual []*leapmuxv1.TabIdent) {
				t.Helper()
				require.True(t, proto.Equal(&leapmuxv1.WorkerTabInventory{Tabs: expected}, &leapmuxv1.WorkerTabInventory{Tabs: actual}), "%v", actual)
			}

			inventory := w.reconnect(t)
			assert.Len(t, inventory.GetTabs(), 2, "the Worker still hosts the closed tab")
			assert.Empty(t, inventory.GetClosingTabs())
			requireReceipt()

			_, err = w.svc.DB.ExecContext(ctx, `CREATE TRIGGER hold_teardown BEFORE UPDATE OF teardown_pending ON tab_creations
				WHEN OLD.teardown_pending AND NOT NEW.teardown_pending BEGIN SELECT RAISE(ABORT, 'the teardown is held'); END`)
			require.NoError(t, err)
			pass := w.svc.BeginTabReconciliation()
			finished, _ := pass.ReapIf(kind, w.owner.String(), tabID, func() bool { return true })
			pass.Done()
			require.False(t, finished, "precondition: the Worker did not finish the close")
			inventory = w.reconnect(t)
			requireTabs([]*leapmuxv1.TabIdent{survivor}, inventory.GetTabs())
			requireTabs([]*leapmuxv1.TabIdent{tab}, inventory.GetClosingTabs())
			requireReceipt()

			_, err = w.svc.DB.ExecContext(ctx, "DROP TRIGGER hold_teardown")
			require.NoError(t, err)
			require.NoError(t, w.svc.DrainPendingTabTeardowns(ctx), "the receipt still proves the retirement")
			inventory = w.reconnect(t)
			requireTabs([]*leapmuxv1.TabIdent{survivor}, inventory.GetTabs())
			assert.Empty(t, inventory.GetClosingTabs())
			for id, exists := range map[string]bool{tabID: false, survivorID: true} {
				_, err := w.st.WorkerTabPublications().Get(ctx, store.WorkerTabPublicationKey{UserID: w.owner, WorkerID: w.workerID, TabID: id})
				if exists {
					assert.NoError(t, err, id)
				} else {
					assert.ErrorIs(t, err, store.ErrNotFound, id)
				}
			}
		})
	}
}
