package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"

	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

// Tests that capture slog's default logger do not call t.Parallel().
// The logger is process-global, so concurrent tests could add unrelated
// lines to the captured output. Other tests in this file may run in parallel.

type inventoryTestEnv struct {
	st          store.Store
	engine      *layout.Engine
	aliceID     userid.UserID
	bobID       userid.UserID
	aliceWS     string
	bobWS       string
	workerID    string
	bobWorkerID string
}

func newInventoryTestEnv(t *testing.T) *inventoryTestEnv {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	alice := storetest.SeedUser(t, st, "alice")
	bob := storetest.SeedUser(t, st, "bob")
	aliceUID := userid.MustNew(alice.ID)
	bobUID := userid.MustNew(bob.ID)
	wAlice := storetest.SeedWorker(t, st, alice.ID)
	wBob := storetest.SeedWorker(t, st, bob.ID)
	aliceWS := storetest.SeedWorkspace(t, st, alice.ID)
	bobWS := storetest.SeedWorkspace(t, st, bob.ID)
	for _, item := range []struct {
		uid userid.UserID
		ws  string
	}{{aliceUID, aliceWS}, {bobUID, bobWS}} {
		require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
			UserID: item.uid, NodeID: "root-" + item.ws, WorkspaceID: item.ws, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))
	}
	engine := layout.NewEngine(st, nil, NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)
	return &inventoryTestEnv{
		st:          st,
		engine:      engine,
		aliceID:     aliceUID,
		bobID:       bobUID,
		aliceWS:     aliceWS,
		bobWS:       bobWS,
		workerID:    wAlice.ID,
		bobWorkerID: wBob.ID,
	}
}

func (e *inventoryTestEnv) seedTab(t *testing.T, owner userid.UserID, wsID, workerID, tabID string, updatedRev uint64) {
	t.Helper()
	require.NoError(t, e.st.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
		UserID: owner, WorkspaceID: wsID, TileID: "root-" + wsID,
		TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: tabID,
		WorkerID: workerID, Position: "a0", UpdatedRev: updatedRev,
	}))
}

// seedReceipt stores the publication receipt of a tab of Alice's Worker. The tab
// has no layout row, as after a close.
func (e *inventoryTestEnv) seedReceipt(t *testing.T, tabID string) {
	t.Helper()
	require.NoError(t, e.st.WorkerTabPublications().Insert(t.Context(), store.InsertWorkerTabPublicationParams{
		UserID: e.aliceID, WorkerID: e.workerID, TabID: tabID,
		RequestHash: make([]byte, 32), ResponsePayload: []byte("published"),
	}))
}

// retiredReceipts lists the receipts of Alice's Worker that have no layout row.
func (e *inventoryTestEnv) retiredReceipts(t *testing.T) []string {
	t.Helper()
	tabIDs, err := e.st.WorkerTabPublications().ListRetiredTabIDs(t.Context(), e.aliceID, e.workerID)
	require.NoError(t, err)
	return tabIDs
}

// The Hub reads both lists of every segment, and a segment can hold closing tabs
// only. The receipts change only after the final segment.
func TestWorkerInventorySegments_KeepTheReceiptsOfReportedTabs(t *testing.T) {
	t.Parallel()
	env := newInventoryTestEnv(t)
	all := []string{"closing", "finished", "hosted"}
	for _, tabID := range all {
		env.seedReceipt(t, tabID)
	}
	svc := &WorkerConnectorService{hasher: hubtestutil.TestSecretHasher(), store: env.st, layoutEngine: env.engine}
	inventory, err := svc.beginWorkerInventory(t.Context(), env.workerID, env.aliceID.String())
	require.NoError(t, err)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, func(*leapmuxv1.ConnectResponse) error { return nil })
	tab := func(tabID string) []*leapmuxv1.TabIdent {
		return []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: tabID}}
	}
	for _, segment := range []*leapmuxv1.WorkerTabInventory{{ClosingTabs: tab("closing")}, {Tabs: tab("hosted")}} {
		require.NoError(t, svc.handleWorkspaceTabsSync(t.Context(), conn, "", segment, inventory))
		assert.ElementsMatch(t, all, env.retiredReceipts(t), "an incomplete inventory deletes nothing")
	}
	require.NoError(t, svc.handleWorkspaceTabsSync(t.Context(), conn, "", &leapmuxv1.WorkerTabInventory{Complete: true}, inventory))
	assert.ElementsMatch(t, []string{"closing", "hosted"}, env.retiredReceipts(t))
}

func TestWorkerInventorySegments_ReconcilesOnlyOnCompletion(t *testing.T) {
	t.Parallel()
	env := newInventoryTestEnv(t)
	env.seedTab(t, env.aliceID, env.aliceWS, env.workerID, "present", 1)
	env.seedTab(t, env.aliceID, env.aliceWS, env.workerID, "stale", 1)
	env.seedTab(t, env.aliceID, env.aliceWS, env.workerID, "moved", 0)
	env.seedTab(t, env.bobID, env.bobWS, env.bobWorkerID, "stale", 1)
	ctx := t.Context()
	archives := []string{"missing-root", "native-view"}
	const section = "archive"
	require.NoError(t, env.st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{ID: section, UserID: env.aliceID, SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Name: "Archived", Position: "n", Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT}))
	for _, ws := range archives {
		require.NoError(t, env.st.Workspaces().Create(ctx, store.CreateWorkspaceParams{ID: ws, OwnerUserID: env.aliceID, RootNodeID: "root-" + ws}))
		require.NoError(t, env.st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{UserID: env.aliceID, WorkspaceID: ws, NodeID: "root-" + ws, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF}))
		require.NoError(t, env.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{UserID: env.aliceID, WorkspaceID: ws, SectionID: section, Position: "n"}))
	}
	env.seedTab(t, env.aliceID, archives[0], env.workerID, "absent", 0)
	require.NoError(t, env.st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{UserID: env.aliceID, TabID: "native", RootAgentID: "absent", WorkerID: env.workerID}))
	env.seedTab(t, env.aliceID, archives[1], env.workerID, "native", 0)
	require.NoError(t, env.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
		UserID: env.aliceID, WorkspaceID: archives[0], TileID: "root-" + archives[0], TabID: "survivor", WorkerID: env.workerID,
		ParentTabID: "absent", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, Position: "z",
	}))
	svc := &WorkerConnectorService{
		hasher:       hubtestutil.TestSecretHasher(),
		store:        env.st,
		layoutEngine: env.engine,
	}
	inventory, err := svc.beginWorkerInventory(t.Context(), env.workerID, env.aliceID.String())
	require.NoError(t, err)
	var sent atomic.Int32
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, func(*leapmuxv1.ConnectResponse) error { sent.Add(1); return nil })
	require.NoError(t, svc.handleWorkspaceTabsSync(t.Context(), conn, "", &leapmuxv1.WorkerTabInventory{Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "present"}, {TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "survivor"}}}, inventory))
	_, err = env.st.Layout().GetTab(t.Context(), env.aliceID, "stale")
	require.NoError(t, err)
	require.Zero(t, sent.Load())
	// This tab was added after admission; it must not be deleted.
	env.seedTab(t, env.aliceID, env.aliceWS, env.workerID, "new", 2)
	// This admission-time candidate was moved after admission, bumping its
	// updated_rev; it must survive even when omitted from inventory.
	moveResp, err := env.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
		Owner:       env.aliceID,
		PrincipalID: env.aliceID.String(),
		ClientID:    "inv-move:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{{
			ClientSeq:      1,
			IdempotencyKey: "move-after-admission",
			Command: &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_MoveTab{
					MoveTab: &leapmuxv1.MoveTabCommand{
						Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "moved"},
						TargetTileId: "root-" + env.aliceWS,
						SourceTileId: "root-" + env.aliceWS, SourceWorkspaceId: env.aliceWS, TargetWorkspaceId: env.aliceWS, Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
					},
				},
			},
		}},
	})
	require.NoError(t, err)
	require.Len(t, moveResp.GetResults(), 1)
	require.NotNil(t, moveResp.GetResults()[0].GetCommitted(), moveResp.GetResults()[0])
	movedAfter, err := env.st.Layout().GetTab(t.Context(), env.aliceID, "moved")
	require.NoError(t, err)
	require.Positive(t, movedAfter.UpdatedRev, "MoveTab must advance updated_rev past admission snapshot")

	require.NoError(t, svc.handleWorkspaceTabsSync(t.Context(), conn, "", &leapmuxv1.WorkerTabInventory{Complete: true}, inventory))
	_, err = env.st.Layout().GetTab(t.Context(), env.aliceID, "stale")
	assert.ErrorIs(t, err, store.ErrNotFound)
	_, err = env.st.Layout().GetTab(t.Context(), env.aliceID, "present")
	require.NoError(t, err)
	_, err = env.st.Layout().GetTab(t.Context(), env.aliceID, "new")
	require.NoError(t, err)
	_, err = env.st.Layout().GetTab(t.Context(), env.aliceID, "moved")
	require.NoError(t, err)
	_, err = env.st.Layout().GetTab(t.Context(), env.bobID, "stale")
	require.NoError(t, err)
	for _, tab := range []string{"native", "absent"} {
		_, err := env.st.Layout().GetTab(ctx, env.aliceID, tab)
		require.ErrorIs(t, err, store.ErrNotFound)
	}
	child, err := env.st.Layout().GetTab(ctx, env.aliceID, "survivor")
	require.NoError(t, err)
	assert.Empty(t, child.ParentTabID)
	assert.Equal(t, uint64(1), child.ParentRev)
	head, err := env.st.UserSync().GetLastLayoutRev(ctx, env.aliceID)
	require.NoError(t, err)
	require.Greater(t, head, moveResp.GetRev())
	for _, ws := range archives {
		item, err := env.st.WorkspaceSectionItems().Get(ctx, store.GetWorkspaceSectionItemParams{UserID: env.aliceID, WorkspaceID: ws})
		require.NoError(t, err)
		assert.Equal(t, head, item.ArchivedLayoutRev)
	}
	testutil.AssertEventually(t, func() bool { return sent.Load() == 1 })
	require.Error(t, svc.handleWorkspaceTabsSync(t.Context(), conn, "", &leapmuxv1.WorkerTabInventory{Complete: true}, inventory))
}

func TestWorkerInventorySegments_RejectsMalformedReports(t *testing.T) {
	t.Parallel()
	for _, report := range []*leapmuxv1.WorkerTabInventory{
		{}, {Tabs: []*leapmuxv1.TabIdent{nil}, Complete: true},
		{Tabs: []*leapmuxv1.TabIdent{{TabId: "tab"}}, Complete: true},
		{Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}}, Complete: true},
		{Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType(-1), TabId: "tab"}}, Complete: true},
		{Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType(999), TabId: "tab"}}, Complete: true},
		{Tabs: []*leapmuxv1.TabIdent{{TabType: lastDeclaredTabType() + 1, TabId: "tab"}}, Complete: true},
		{ClosingTabs: []*leapmuxv1.TabIdent{nil}, Complete: true},
		{ClosingTabs: []*leapmuxv1.TabIdent{{TabId: "tab"}}, Complete: true},
		{ClosingTabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}}, Complete: true},
	} {
		t.Run(fmt.Sprint(report), func(t *testing.T) {
			svc := &WorkerConnectorService{
				hasher: hubtestutil.TestSecretHasher(),
			}
			conn := workermgrtest.NewConnWithWrite(t, "w1", func(*leapmuxv1.ConnectResponse) error { t.Error("malformed inventory was acknowledged"); return nil })
			require.Error(t, svc.handleWorkspaceTabsSync(t.Context(), conn, "", report, &workerInventory{}))
		})
	}
}

// lastDeclaredTabType is the highest TabType that common.proto declares.
func lastDeclaredTabType() leapmuxv1.TabType {
	var last int32
	for ordinal := range leapmuxv1.TabType_name {
		last = max(last, ordinal)
	}
	return leapmuxv1.TabType(last)
}

// A Worker reports every tab it hosts, so every declared tab type, from the
// first after UNSPECIFIED to the last, is a valid inventory entry. A type
// added to common.proto that the check does not admit would make every Worker
// hosting such a tab fail its inventory and lose its connection.
func TestWorkerInventorySegments_AcceptsEveryDeclaredTabType(t *testing.T) {
	t.Parallel()
	require.GreaterOrEqual(t, lastDeclaredTabType(), leapmuxv1.TabType_TAB_TYPE_COMPUTER,
		"precondition: the computer tab is declared")
	for tabType := leapmuxv1.TabType_TAB_TYPE_AGENT; tabType <= lastDeclaredTabType(); tabType++ {
		t.Run(tabType.String(), func(t *testing.T) {
			svc := &WorkerConnectorService{hasher: hubtestutil.TestSecretHasher()}
			acks := make(chan *leapmuxv1.ConnectResponse, 1)
			conn := workermgrtest.NewConnWithWrite(t, "w1", func(msg *leapmuxv1.ConnectResponse) error {
				acks <- msg
				return nil
			})
			report := &leapmuxv1.WorkerTabInventory{Complete: true, Tabs: []*leapmuxv1.TabIdent{{TabType: tabType, TabId: "tab"}}}
			require.NoError(t, svc.handleWorkspaceTabsSync(t.Context(), conn, "req-1", report, &workerInventory{}))
			select {
			case ack := <-acks:
				assert.Equal(t, "req-1", ack.GetRequestId())
				assert.NotNil(t, ack.GetWorkerTabInventoryResp(), "the Hub acknowledges the inventory")
			case <-time.After(30 * time.Second):
				t.Fatal("the Hub did not acknowledge the inventory")
			}
		})
	}
}

func TestWorkerInventoryAdmission_RefusesMissingOwner(t *testing.T) {
	t.Parallel()
	env := newInventoryTestEnv(t)
	svc := &WorkerConnectorService{
		hasher:       hubtestutil.TestSecretHasher(),
		store:        env.st,
		layoutEngine: env.engine,
	}
	_, err := svc.beginWorkerInventory(t.Context(), env.workerID, "")
	require.ErrorContains(t, err, "blank registrant")
}

func TestWorkerInventorySegments_ForeignIdentityCollisionIsInvisible(t *testing.T) {
	t.Parallel()
	env := newInventoryTestEnv(t)
	env.seedTab(t, env.aliceID, env.aliceWS, env.workerID, "same", 1)
	env.seedTab(t, env.bobID, env.bobWS, env.bobWorkerID, "same", 1)
	svc := &WorkerConnectorService{
		hasher:       hubtestutil.TestSecretHasher(),
		store:        env.st,
		layoutEngine: env.engine,
	}
	inventory, err := svc.beginWorkerInventory(t.Context(), env.workerID, env.aliceID.String())
	require.NoError(t, err)
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, func(*leapmuxv1.ConnectResponse) error { return nil })
	require.NoError(t, svc.handleWorkspaceTabsSync(t.Context(), conn, "", &leapmuxv1.WorkerTabInventory{Complete: true, Tabs: []*leapmuxv1.TabIdent{{TabId: "same", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}}}, inventory))
	_, err = env.st.Layout().GetTab(t.Context(), env.aliceID, "same")
	require.NoError(t, err)
	_, err = env.st.Layout().GetTab(t.Context(), env.bobID, "same")
	require.NoError(t, err)
}

// closeWorkerConnChannels used to branch on a shutdown channel and skip everything below
// it, which meant the Hub had two teardown paths for a disconnecting worker and
// only ever exercised the second one on the way out. These pin the single path:
// the channels go, whatever else is happening to the process.
func TestCloseWorkerChannels_ClosesTheWorkersChannels(t *testing.T) {
	t.Parallel()
	cMgr := channelmgr.New(0)
	svc := NewWorkerConnectorService(WorkerConnectorServiceDeps{Hasher: hubtestutil.TestSecretHasher(),
		Store:             nil,
		WorkerManager:     nil,
		ChannelManager:    cMgr,
		PendingRequests:   nil,
		Notifier:          nil,
		LayoutEngine:      nil,
		QueuePool:         sendq.NewMaxBytesPoolForTest(),
		Clock:             quartz.NewReal(),
		DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
		Notices:           NewCredentialNotices(nil, mail.Renderer{}),
		Approvals:         testRegistrationApprovals(),
	})

	cMgr.RegisterForWorkerConn("ch1", "w1", 0, "u1", channelmgr.AuthInfo{}, nil)
	cMgr.RegisterForWorkerConn("ch2", "w1", 0, "u1", channelmgr.AuthInfo{}, nil)
	cMgr.RegisterForWorkerConn("ch-other", "w2", 0, "u1", channelmgr.AuthInfo{}, nil)

	svc.closeWorkerConnChannels("w1", 0)

	assert.False(t, cMgr.Exists("ch1"))
	assert.False(t, cMgr.Exists("ch2"))
	assert.True(t, cMgr.Exists("ch-other"), "another worker's channels are not this worker's to close")
}

// The Worker connection that registerGreetedConn builds closes a channel its
// queue shed: the Hub forgets the channel, and the Worker is told with the same
// close a frontend-side close sends. A handler that only forgot the lane would
// leave the Worker holding a channel that the Hub no longer relays.
func TestWorkerConnector_AShedChannelIsClosedOnTheHubAndTheWorker(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "shed-owner")
	worker, _ := hubtestutil.CreateTestWorker(t, st, owner.ID)
	cm := channelmgr.New(0)
	cm.RegisterForWorkerConn("ch-1", worker.ID, 0, owner.ID, channelmgr.AuthInfo{}, nil)
	cm.RegisterForWorkerConn("ch-2", worker.ID, 0, owner.ID, channelmgr.AuthInfo{}, nil)
	svc := NewWorkerConnectorService(WorkerConnectorServiceDeps{
		Store: st, Hasher: hubtestutil.TestSecretHasher(), WorkerManager: workermgr.New(workermgr.DenyAllReach()),
		ChannelManager: cm, Clock: quartz.NewReal(), QueuePool: sendq.NewMaxBytesPoolForTest(),
		DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
		Notices:           NewCredentialNotices(nil, mail.Renderer{}),
		Approvals:         testRegistrationApprovals(),
	})

	var (
		mu      sync.Mutex
		written []*leapmuxv1.ConnectResponse
	)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn, pump, _, err := svc.registerGreetedConn(ctx, cancel, worker,
		&leapmuxv1.WorkerHello{Keys: worker.PublicKeys.Proto(), EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM},
		func(_ context.Context, msg *leapmuxv1.ConnectResponse) error {
			mu.Lock()
			defer mu.Unlock()
			written = append(written, msg)
			return nil
		})
	require.NoError(t, err)
	t.Cleanup(conn.Fence)

	// No pump drains until the flood is over, so the queue fills and sheds ch-1.
	var sendErr error
	for i := uint64(1); sendErr == nil && i < 64; i++ {
		sendErr = conn.Send(&leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
			ChannelMessage: &leapmuxv1.ChannelMessage{ChannelId: "ch-1", Ciphertext: make([]byte, 1<<20)},
		}})
	}
	require.ErrorIs(t, sendErr, workermgr.ErrChannelShed)

	closes := func() []*leapmuxv1.ConnectResponse {
		mu.Lock()
		defer mu.Unlock()
		var out []*leapmuxv1.ConnectResponse
		for _, msg := range written {
			if msg.GetChannelClose() != nil {
				out = append(out, msg)
			}
		}
		return out
	}
	// Eventually runs one condition at a time, so this is the only drainer.
	require.Eventually(t, func() bool {
		assert.NoError(t, pump.Drain())
		return len(closes()) == 1
	}, 30*time.Second, time.Millisecond, "the Worker must be told that the shed channel closed")
	assert.True(t, proto.Equal(newChannelCloseResponse("ch-1"), closes()[0]))
	assert.False(t, cm.Exists("ch-1"), "the Hub forgets the shed channel")
	assert.True(t, cm.Exists("ch-2"), "the Worker's other channel stays")
	mu.Lock()
	for _, msg := range written {
		assert.Empty(t, msg.GetChannelMessage().GetChannelId(), "no frame of the shed channel reaches the Worker")
	}
	mu.Unlock()
	select {
	case <-conn.Done():
		t.Fatal("shedding one channel must not fence the Worker connection")
	default:
	}
}

// closeShedChannel matches a channel by its Worker alone: the shed belongs to
// the Worker connection, so the channel goes whatever frontend connection it is
// bound to. A channel of another Worker is not this connection's to close.
func TestWorkerConnector_CloseShedChannelClosesOnlyAChannelOfItsWorker(t *testing.T) {
	t.Parallel()
	cm := channelmgr.New(0)
	cm.RegisterForWorkerConn("ch-mine", "w1", 0, "u1", channelmgr.AuthInfo{}, nil)
	cm.RegisterForWorkerConn("ch-other", "w2", 0, "u1", channelmgr.AuthInfo{}, nil)
	var (
		mu         sync.Mutex
		toFrontend []*leapmuxv1.ChannelMessage
	)
	cm.BindUser("u1", "conn-1", func(msg *leapmuxv1.ChannelMessage) error {
		mu.Lock()
		defer mu.Unlock()
		toFrontend = append(toFrontend, msg)
		return nil
	}, func() {})
	_, bound, err := cm.UseAuthorizedChannel("ch-mine", "conn-1", func(channelmgr.ChannelInfo) bool { return true }, nil)
	require.NoError(t, err)
	require.True(t, bound, "precondition: the channel is bound to a frontend connection")
	toWorker := &toWorkerRecorder{}
	conn := workermgrtest.NewConnWithWrite(t, "w1", toWorker.write)
	svc := &WorkerConnectorService{hasher: hubtestutil.TestSecretHasher(), channelMgr: cm}

	svc.closeShedChannel(conn, "w1", "ch-other")
	assert.True(t, cm.Exists("ch-other"), "another Worker's channel stays")

	svc.closeShedChannel(conn, "w1", "ch-mine")
	assert.False(t, cm.Exists("ch-mine"), "the shed channel goes, whatever connection it is bound to")
	mu.Lock()
	require.Len(t, toFrontend, 1)
	assert.True(t, channelwire.IsCloseNotification(toFrontend[0]), "the frontend reads the channel's close")
	assert.Equal(t, "ch-mine", toFrontend[0].GetChannelId())
	mu.Unlock()
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelFlush()
	require.NoError(t, conn.Flush(flushCtx))
	assert.Equal(t, []string{"ch-mine"}, toWorker.closes(), "the Worker hears only of its own shed channel")
}

// A service built without a channel manager holds no channel, so a shed has
// nothing to close, and must neither panic nor tell the Worker anything.
func TestWorkerConnector_CloseShedChannelWithoutAChannelManagerDoesNothing(t *testing.T) {
	t.Parallel()
	toWorker := &toWorkerRecorder{}
	conn := workermgrtest.NewConnWithWrite(t, "w1", toWorker.write)
	svc := &WorkerConnectorService{hasher: hubtestutil.TestSecretHasher()}

	assert.NotPanics(t, func() { svc.closeShedChannel(conn, "w1", "ch-1") })
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelFlush()
	require.NoError(t, conn.Flush(flushCtx))
	assert.Empty(t, toWorker.closes())
}

// The channels a relay disconnect already closed are the common case at
// shutdown, and they must leave no trace: nothing to close means nothing to say.
func TestCloseWorkerChannels_IsSilentWhenThereIsNothingToClose(t *testing.T) {
	cMgr := channelmgr.New(0)
	svc := NewWorkerConnectorService(WorkerConnectorServiceDeps{Hasher: hubtestutil.TestSecretHasher(),
		Store:             nil,
		WorkerManager:     nil,
		ChannelManager:    cMgr,
		PendingRequests:   nil,
		Notifier:          nil,
		LayoutEngine:      nil,
		QueuePool:         sendq.NewMaxBytesPoolForTest(),
		Clock:             quartz.NewReal(),
		DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
		Notices:           NewCredentialNotices(nil, mail.Renderer{}),
		Approvals:         testRegistrationApprovals(),
	})
	buf := testutil.CaptureDefaultLogger(t)

	svc.closeWorkerConnChannels("w-with-no-channels", 0)

	assert.Empty(t, buf.String())
}

// TestStreamEndReason verifies that nil, EOF, and accepted WebSocket close
// statuses produce the healthy close text. Other errors keep their text.
func TestStreamEndReason(t *testing.T) {
	t.Parallel()
	abnormalClose := websocket.CloseError{Code: websocket.StatusInternalError, Reason: "x"}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"no observed error", nil, "worker closed the stream"},
		{"eof", io.EOF, "worker closed the stream"},
		{"normal close", websocket.CloseError{Code: websocket.StatusNormalClosure}, "worker closed the stream"},
		{"going away", websocket.CloseError{Code: websocket.StatusGoingAway}, "worker closed the stream"},
		{"no status", websocket.CloseError{Code: websocket.StatusNoStatusRcvd}, "worker closed the stream"},
		{"abnormal close", abnormalClose, "worker stream failed: " + abnormalClose.Error()},
		{"transport failure", errors.New("read unix /hub.sock->: i/o timeout"), "worker stream failed: read unix /hub.sock->: i/o timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, streamEndReason(tc.err))
		})
	}
}

func TestValidateWorkerHello(t *testing.T) {
	t.Parallel()

	// A complete, valid set: every defect case below starts from it, so exactly
	// one thing is wrong with each.
	complete := workerkeystest.Keys(workerkeystest.SeededWorkerFill)
	hello := func(mode leapmuxv1.EncryptionMode, mutate func(*leapmuxv1.WorkerPublicKeys)) *leapmuxv1.ConnectRequest {
		keys := proto.Clone(complete).(*leapmuxv1.WorkerPublicKeys)
		if mutate != nil {
			mutate(keys)
		}
		return &leapmuxv1.ConnectRequest{Payload: &leapmuxv1.ConnectRequest_Hello{Hello: &leapmuxv1.WorkerHello{
			Keys:           keys,
			EncryptionMode: mode,
		}}}
	}
	pq := leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM
	t.Run("accepts post-quantum with every key", func(t *testing.T) {
		msg := hello(pq, nil)
		got, err := validateWorkerHello(msg)
		require.NoError(t, err)
		assert.Same(t, msg.GetHello(), got)
	})

	// A first message that is not a hello, or a mode that is not supported.
	for name, msg := range map[string]*leapmuxv1.ConnectRequest{
		"a nil message":       nil,
		"a tab inventory":     {Payload: &leapmuxv1.ConnectRequest_WorkerTabInventory{WorkerTabInventory: &leapmuxv1.WorkerTabInventory{}}},
		"an unspecified mode": hello(leapmuxv1.EncryptionMode_ENCRYPTION_MODE_UNSPECIFIED, nil),
		"an unknown mode":     hello(leapmuxv1.EncryptionMode(99), nil),
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			_, err := validateWorkerHello(msg)
			require.Error(t, err)
		})
	}

	t.Run("refuses a hello with no keys", func(t *testing.T) {
		_, err := validateWorkerHello(&leapmuxv1.ConnectRequest{Payload: &leapmuxv1.ConnectRequest_Hello{
			Hello: &leapmuxv1.WorkerHello{EncryptionMode: pq},
		}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing")
	})

	// Every key defect, each on an otherwise complete set, and each error must
	// identify the key that is wrong.
	for name, tc := range map[string]struct {
		msg *leapmuxv1.ConnectRequest
		key string
	}{
		"missing slhdsa": {
			msg: hello(pq, func(k *leapmuxv1.WorkerPublicKeys) { k.Slhdsa = nil }), key: "slhdsa",
		},
		"missing mlkem": {
			msg: hello(pq, func(k *leapmuxv1.WorkerPublicKeys) { k.Mlkem = nil }), key: "mlkem",
		},
		"a short p521": {
			msg: hello(pq, func(k *leapmuxv1.WorkerPublicKeys) { k.P521 = k.P521[:len(k.P521)-1] }), key: "P-521",
		},
		"a long p521": {
			msg: hello(pq, func(k *leapmuxv1.WorkerPublicKeys) { k.P521 = append(k.P521, 0) }), key: "P-521",
		},
		"a short mlkem": {
			msg: hello(pq, func(k *leapmuxv1.WorkerPublicKeys) { k.Mlkem = k.Mlkem[:100] }), key: "mlkem",
		},
		"a short slhdsa": {
			msg: hello(pq, func(k *leapmuxv1.WorkerPublicKeys) { k.Slhdsa = k.Slhdsa[:10] }), key: "slhdsa",
		},
		"an mlkem key of the right size filled with 0xff": {
			msg: hello(pq, func(k *leapmuxv1.WorkerPublicKeys) {
				for i := range k.Mlkem {
					k.Mlkem[i] = 0xFF
				}
			}),
			key: "mlkem",
		},
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			_, err := validateWorkerHello(tc.msg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.key, "the error must identify the defective key")
		})
	}
}

// The queue pool and the clock carry no nil-tolerant default, so the
// constructor refuses each one rather than let the first stream handler panic.
func TestNewWorkerConnectorServiceRequiresAQueuePoolAndAClock(t *testing.T) {
	t.Parallel()

	assert.PanicsWithValue(t, "service: NewWorkerConnectorService requires a queue pool", func() {
		NewWorkerConnectorService(WorkerConnectorServiceDeps{Hasher: hubtestutil.TestSecretHasher(),
			Store:             nil,
			WorkerManager:     nil,
			ChannelManager:    nil,
			PendingRequests:   nil,
			Notifier:          nil,
			LayoutEngine:      nil,
			QueuePool:         nil,
			Clock:             quartz.NewReal(),
			DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
		})
	})
	assert.PanicsWithValue(t, "service: NewWorkerConnectorService requires a clock", func() {
		NewWorkerConnectorService(WorkerConnectorServiceDeps{Hasher: hubtestutil.TestSecretHasher(),
			Store:             nil,
			WorkerManager:     nil,
			ChannelManager:    nil,
			PendingRequests:   nil,
			Notifier:          nil,
			LayoutEngine:      nil,
			QueuePool:         sendq.NewMaxBytesPoolForTest(),
			Clock:             nil,
			DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
		})
	})
}

// scriptedWorkerStream answers each Receive from a channel that the test feeds.
// A Receive with nothing to answer blocks, as a real stream does.
type scriptedWorkerStream struct {
	results chan workerReceiveResult
	onSend  func(context.Context, *leapmuxv1.ConnectResponse) error
}

func newScriptedWorkerStream() *scriptedWorkerStream {
	return &scriptedWorkerStream{results: make(chan workerReceiveResult, 8)}
}

func (s *scriptedWorkerStream) Receive() (*leapmuxv1.ConnectRequest, error) {
	result, ok := <-s.results
	if !ok {
		return nil, io.EOF
	}
	return result.msg, result.err
}

func (s *scriptedWorkerStream) Send(ctx context.Context, msg *leapmuxv1.ConnectResponse) error {
	if s.onSend != nil {
		return s.onSend(ctx, msg)
	}
	return nil
}

func (s *scriptedWorkerStream) startLiveness(context.Context, func(), func()) {}

func (s *scriptedWorkerStream) feed(results ...workerReceiveResult) {
	for _, result := range results {
		s.results <- result
	}
}

func inventoryMessage(requestID string) *leapmuxv1.ConnectRequest {
	return &leapmuxv1.ConnectRequest{
		RequestId: requestID,
		Payload:   &leapmuxv1.ConnectRequest_WorkerTabInventory{WorkerTabInventory: &leapmuxv1.WorkerTabInventory{}},
	}
}

// Each case below ends inside a synctest bubble, which fails the test when a
// goroutine outlives the bubble's main goroutine. That is the proof that the
// pump stops: no case can observe an exit any other way.

// The hello wait and the main loop read one channel, so the pump delivers every
// outcome in stream order, and a receive error ends it.
func TestStartWorkerReceivePump_DeliversInOrderAndStopsAfterAnError(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		stream := newScriptedWorkerStream()
		received := startWorkerReceivePump(t.Context(), stream)

		stream.feed(
			workerReceiveResult{msg: inventoryMessage("first")},
			workerReceiveResult{msg: inventoryMessage("second")},
			workerReceiveResult{err: io.EOF},
		)
		assert.Equal(t, "first", (<-received).msg.GetRequestId())
		assert.Equal(t, "second", (<-received).msg.GetRequestId())
		assert.ErrorIs(t, (<-received).err, io.EOF)
		synctest.Wait()
	})
}

// A handler that stopped reading leaves the pump parked on a full channel, and
// the connection's context is what ends it.
func TestStartWorkerReceivePump_StopsWhenTheContextEndsWithAFullChannel(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		stream := newScriptedWorkerStream()
		received := startWorkerReceivePump(ctx, stream)

		stream.feed(
			workerReceiveResult{msg: inventoryMessage("buffered")},
			workerReceiveResult{msg: inventoryMessage("read ahead")},
		)
		synctest.Wait()
		require.Len(t, received, 1, "precondition: the channel is full, and the pump holds the next message")

		cancel()
		synctest.Wait()
		assert.Equal(t, "buffered", (<-received).msg.GetRequestId(), "a parked pump delivers nothing more")
	})
}

// A handler that returns ends the stream, which unblocks Receive with an error,
// and cancels the context. The pump stops whichever way that error goes.
func TestStartWorkerReceivePump_StopsWhenTheStreamEndsAfterTheContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		stream := newScriptedWorkerStream()
		startWorkerReceivePump(ctx, stream)
		synctest.Wait()

		cancel()
		stream.feed(workerReceiveResult{err: errors.New("the stream ended")})
		synctest.Wait()
	})
}

// receiveHello reads the stream only through the pump's channel, so each outcome
// of the hello wait is one result on that channel.
func TestReceiveHello_TakesItsResultFromThePump(t *testing.T) {
	t.Parallel()

	svc := &WorkerConnectorService{
		hasher: hubtestutil.TestSecretHasher(),
		clock:  quartz.NewReal()}

	t.Run("reports a worker that closed the stream", func(t *testing.T) {
		received := make(chan workerReceiveResult, 1)
		received <- workerReceiveResult{err: io.EOF}
		hello, err := svc.receiveHello(t.Context(), received)
		require.NoError(t, err)
		assert.Nil(t, hello)
	})

	t.Run("returns a receive failure", func(t *testing.T) {
		failure := errors.New("the transport failed")
		received := make(chan workerReceiveResult, 1)
		received <- workerReceiveResult{err: failure}
		_, err := svc.receiveHello(t.Context(), received)
		assert.ErrorIs(t, err, failure)
	})

	t.Run("refuses a first message that is not a hello", func(t *testing.T) {
		received := make(chan workerReceiveResult, 1)
		received <- workerReceiveResult{msg: inventoryMessage("first")}
		_, err := svc.receiveHello(t.Context(), received)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be a hello")
		requireStreamRefusal(t, err, websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage)
	})

	t.Run("accepts a normal close", func(t *testing.T) {
		received := make(chan workerReceiveResult, 1)
		received <- workerReceiveResult{err: websocket.CloseError{Code: websocket.StatusNormalClosure}}
		hello, err := svc.receiveHello(t.Context(), received)
		require.NoError(t, err)
		assert.Nil(t, hello)
	})
	t.Run("preserves a malformed frame refusal", func(t *testing.T) {
		refusal := refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage, channelwire.ErrMalformedFrame)
		received := make(chan workerReceiveResult, 1)
		received <- workerReceiveResult{err: refusal}
		_, err := svc.receiveHello(t.Context(), received)
		assert.Same(t, refusal, err)
	})
	t.Run("reports the hello timeout", func(t *testing.T) {
		clock := testutil.NewQuartzMock(t)
		newTimer, stopTimer := testutil.NewTimerTraps(t, clock, workerHelloTimerTag)
		ctx := testutil.DeadlineContext(t)
		result := make(chan error, 1)
		go func() {
			_, err := (&WorkerConnectorService{
				hasher: hubtestutil.TestSecretHasher(),
				clock:  clock}).receiveHello(ctx, make(chan workerReceiveResult))
			result <- err
		}()
		delay := testutil.WaitForTimer(t, ctx, newTimer)
		assert.Equal(t, 10*time.Second, delay)
		testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stopTimer)
		requireStreamRefusal(t, <-result, websocket.StatusProtocolError, channelwire.WorkerCloseReasonHelloTimeout)
	})

	t.Run("returns the context's error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := svc.receiveHello(ctx, make(chan workerReceiveResult))
		assert.ErrorIs(t, err, context.Canceled)
	})
}

// A read that the identity cap ended and a read that a disconnect ended both leave
// ctx.Err() as context.Canceled. Only the cause tells an operator that the cap
// fired and held the owner's delivery lock for its whole length.
func TestOwnerUsername_LogsWhyTheReadEnded(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	st := hubtestutil.OpenTestStore(t)
	svc := NewWorkerConnectorService(WorkerConnectorServiceDeps{Hasher: hubtestutil.TestSecretHasher(),
		Store:             st,
		WorkerManager:     nil,
		ChannelManager:    nil,
		PendingRequests:   nil,
		Notifier:          nil,
		LayoutEngine:      nil,
		QueuePool:         sendq.NewMaxBytesPoolForTest(),
		Clock:             quartz.NewReal(),
		DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
		Notices:           NewCredentialNotices(nil, mail.Renderer{}),
		Approvals:         testRegistrationApprovals(),
	})
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(context.DeadlineExceeded)

	username, ok := svc.ownerUsername(ctx, "owner-1")

	assert.False(t, ok)
	assert.Empty(t, username)
	assert.Contains(t, logs.String(), "cause=\"context deadline exceeded\"")
}

func TestNewWorkerConnectorServiceRequiresItsEffects(t *testing.T) {
	t.Parallel()
	deps := func(change func(*WorkerConnectorServiceDeps)) WorkerConnectorServiceDeps {
		d := WorkerConnectorServiceDeps{
			QueuePool: sendq.NewMaxBytesPoolForTest(), Clock: quartz.NewReal(),
			DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
			Notices:           NewCredentialNotices(nil, mail.Renderer{}),
			Approvals:         testRegistrationApprovals(),
		}
		change(&d)
		return d
	}
	require.NotPanics(t, func() { NewWorkerConnectorService(deps(func(*WorkerConnectorServiceDeps) {})) })
	for missing, change := range map[string]func(*WorkerConnectorServiceDeps){
		"deregistration effects":     func(d *WorkerConnectorServiceDeps) { d.DeregisterEffects = nil },
		"the credential notices":     func(d *WorkerConnectorServiceDeps) { d.Notices = nil },
		"the registration approvals": func(d *WorkerConnectorServiceDeps) { d.Approvals = nil },
	} {
		assert.PanicsWithValue(t, "service: NewWorkerConnectorService requires "+missing, func() {
			NewWorkerConnectorService(deps(change))
		})
	}
}

func requireStreamRefusal(t *testing.T, err error, status websocket.StatusCode, reason string) {
	t.Helper()
	var refusal *workerStreamRefusal
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, status, refusal.status)
	assert.Equal(t, reason, refusal.reason)
}

func TestWorkerStreamRefusal(t *testing.T) {
	t.Parallel()
	cause := errors.New("invalid hello")
	err := refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage, cause)
	requireStreamRefusal(t, err, websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage)
	assert.ErrorIs(t, err, cause)
	assert.Contains(t, err.Error(), cause.Error())
}

func TestConnectionEndReason(t *testing.T) {
	t.Parallel()
	reqCtx, stop := context.WithCancel(t.Context())
	stop()
	assert.Equal(t, "request context ended (hub shutdown or transport closed)", connectionEndReason(reqCtx, reqCtx))
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{errWorkerStoppedAnsweringPings, "worker stopped answering pings"},
		{context.Canceled, "connection cancelled (fenced or replaced)"},
	} {
		connCtx, cancel := context.WithCancelCause(t.Context())
		cancel(tc.cause)
		assert.Equal(t, tc.want, connectionEndReason(t.Context(), connCtx))
	}
}

func TestWorkerClosedStream(t *testing.T) {
	t.Parallel()
	for _, code := range []websocket.StatusCode{websocket.StatusNormalClosure, websocket.StatusGoingAway, websocket.StatusNoStatusRcvd} {
		err := fmt.Errorf("receive: %w", websocket.CloseError{Code: code})
		assert.True(t, workerClosedStream(err))
		assert.Equal(t, "worker closed the stream", streamEndReason(err))
	}
	assert.True(t, workerClosedStream(io.EOF))
	for _, err := range []error{nil, errors.New("failed"), websocket.CloseError{Code: websocket.StatusInternalError, Reason: "x"}} {
		assert.False(t, workerClosedStream(err))
		if err != nil {
			assert.Contains(t, streamEndReason(err), "worker stream failed:")
		}
	}
}

type failTxStore struct {
	store.Store
	fail atomic.Bool
}

func (s *failTxStore) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	if s.fail.Load() {
		return errors.New("commit unavailable")
	}
	return s.Store.RunInTransaction(ctx, fn)
}

func TestWorkerInventory_FailedCommitIsNotAcknowledged(t *testing.T) {
	t.Parallel()
	env := newInventoryTestEnv(t)
	env.seedTab(t, env.aliceID, env.aliceWS, env.workerID, "stale", 1)
	env.seedReceipt(t, "finished")
	faultStore := &failTxStore{Store: env.st}
	engine := layout.NewEngine(faultStore, nil, NewLayoutAuthChecker(faultStore))
	t.Cleanup(engine.Close)
	svc := &WorkerConnectorService{
		hasher:       hubtestutil.TestSecretHasher(),
		store:        faultStore,
		layoutEngine: engine,
	}
	inventory, err := svc.beginWorkerInventory(t.Context(), env.workerID, env.aliceID.String())
	require.NoError(t, err)
	faultStore.fail.Store(true)
	var sent atomic.Int32
	conn := workermgrtest.NewConnWithWrite(t, env.workerID, func(*leapmuxv1.ConnectResponse) error { sent.Add(1); return nil })
	err = svc.handleWorkspaceTabsSync(t.Context(), conn, "", &leapmuxv1.WorkerTabInventory{Complete: true}, inventory)
	var refusal *workerStreamRefusal
	require.ErrorAs(t, err, &refusal)
	assert.Zero(t, sent.Load())
	_, err = env.st.Layout().GetTab(t.Context(), env.aliceID, "stale")
	require.NoError(t, err)
	assert.Equal(t, []string{"finished"}, env.retiredReceipts(t))
}

type noopAuthFreshness struct{}

func (noopAuthFreshness) IsAuthContextCurrent(*auth.UserInfo) bool { return true }
func (noopAuthFreshness) CurrentCredentialExpiry(context.Context, *auth.UserInfo) auth.CredentialDeadline {
	return auth.NeverExpires()
}

// A replacement Worker connection must tear down only the superseded
// connection's channels, never deadlocking on or destroying a channel opened on
// the replacement connection.
func TestServeWorkerStream_ReplacementConnIsolatesChannels(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "replace-owner")
	worker, _ := hubtestutil.CreateTestWorker(t, st, owner.ID)
	wMgr := workermgr.New(NewWorkerReachAuthorizer(st))
	cMgr := channelmgr.New(0)
	pending := workermgr.NewPendingRequests(func() time.Duration { return 5 * time.Second })
	svc := NewWorkerConnectorService(WorkerConnectorServiceDeps{
		Store:             st,
		Hasher:            hubtestutil.TestSecretHasher(),
		WorkerManager:     wMgr,
		ChannelManager:    cMgr,
		PendingRequests:   pending,
		Clock:             quartz.NewReal(),
		QueuePool:         sendq.NewMaxBytesPoolForTest(),
		DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
		Notices:           NewCredentialNotices(nil, mail.Renderer{}),
		Approvals:         testRegistrationApprovals(),
	})
	chSvc := NewChannelService(st, wMgr, cMgr, pending, noopAuthFreshness{})
	helloReq := &leapmuxv1.ConnectRequest{
		Payload: &leapmuxv1.ConnectRequest_Hello{
			Hello: &leapmuxv1.WorkerHello{
				Keys:           worker.PublicKeys.Proto(),
				EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
			},
		},
	}

	// Start OLD_conn: pause its 1st send (Greeting) so we can queue 33 frames
	// (> connDrainMaxFrames=32) and cancel OLD_conn's stream context. When
	// Greeting returns, DrainTurn yields after 32 frames, the main loop exits
	// via ctx.Done(), defer calls Unregister (removed=true!), and then
	// pump.Drain() blocks on the remaining send while NEW_conn connects and
	// opens ch-new.
	greetingEntered := make(chan struct{})
	releaseGreeting := make(chan struct{})
	oldDrainEntered := make(chan struct{})
	releaseOldDrain := make(chan struct{})
	var (
		closeGreetingOnce sync.Once
		closeOldDrainOnce sync.Once
		closeReleaseOnce  sync.Once
		closeOldRecvOnce  sync.Once
		closeNewRecvOnce  sync.Once
		oldSendCount      atomic.Int32
	)
	oldCtx, cancelOld := context.WithCancel(t.Context())
	var oldConnRef atomic.Pointer[workermgr.Conn]
	oldStream := newScriptedWorkerStream()
	oldStream.onSend = func(_ context.Context, _ *leapmuxv1.ConnectResponse) error {
		n := oldSendCount.Add(1)
		if n == 1 {
			close(greetingEntered)
			<-releaseGreeting
			return nil
		}
		if wMgr.ConnForTrustedPath(worker.ID) == nil {
			closeOldDrainOnce.Do(func() { close(oldDrainEntered) })
			<-releaseOldDrain
			return nil
		}
		// If the main loop's select picks pump.Ready() before ctx.Done(), keep
		// one frame queued so deferred pump.Drain() after Unregister always runs.
		if oldCtx.Err() != nil {
			if c := oldConnRef.Load(); c != nil {
				_ = c.SendControl(&leapmuxv1.ConnectResponse{
					Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
				})
			}
		}
		return nil
	}
	oldStream.feed(workerReceiveResult{msg: helloReq})
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		_ = svc.serveWorkerStream(oldCtx, worker, oldStream)
	}()
	t.Cleanup(func() {
		cancelOld()
		closeGreetingOnce.Do(func() { close(releaseGreeting) })
		closeReleaseOnce.Do(func() { close(releaseOldDrain) })
		closeOldRecvOnce.Do(func() { close(oldStream.results) })
		<-oldDone
	})

	select {
	case <-greetingEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("OLD_conn did not start Greeting send")
	}
	oldConn := wMgr.ConnForTrustedPath(worker.ID)
	require.NotNil(t, oldConn)
	oldConnRef.Store(oldConn)

	require.NoError(t, oldConn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}))
	cancelOld()
	closeOldRecvOnce.Do(func() { close(oldStream.results) })
	closeGreetingOnce.Do(func() { close(releaseGreeting) })
	select {
	case <-oldDrainEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("OLD_conn did not enter deferred pump.Drain")
	}

	// While OLD_conn is stuck in pump.Drain() after Unregister, NEW_conn connects
	// and serves OpenChannel for ch-new.
	newStream := newScriptedWorkerStream()
	newStream.onSend = func(_ context.Context, msg *leapmuxv1.ConnectResponse) error {
		if openReq := msg.GetChannelOpen(); openReq != nil {
			pending.Complete(msg.GetRequestId(), &leapmuxv1.ConnectRequest{
				RequestId: msg.GetRequestId(),
				Payload: &leapmuxv1.ConnectRequest_ChannelOpenResp{
					ChannelOpenResp: &leapmuxv1.ChannelOpenResponse{
						ChannelId:      openReq.GetChannelId(),
						MaxMessageSize: openReq.GetMaxMessageSize(),
					},
				},
			})
		}
		return nil
	}
	newStream.feed(workerReceiveResult{msg: helloReq})
	newCtx, cancelNew := context.WithCancel(t.Context())
	newDone := make(chan struct{})
	go func() {
		defer close(newDone)
		_ = svc.serveWorkerStream(newCtx, worker, newStream)
	}()
	t.Cleanup(func() {
		cancelNew()
		closeNewRecvOnce.Do(func() { close(newStream.results) })
		<-newDone
	})

	require.Eventually(t, func() bool {
		c := wMgr.ConnForTrustedPath(worker.ID)
		return c != nil && c != oldConn
	}, 5*time.Second, time.Millisecond)

	authCtx := auth.WithUser(t.Context(), &auth.UserInfo{
		ID:     userid.MustNew(owner.ID),
		Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ),
	})
	openResp, err := chSvc.OpenChannel(authCtx, &leapmuxv1.OpenChannelRequest{WorkerId: worker.ID})
	require.NoError(t, err)
	newChID := openResp.GetChannelId()
	require.True(t, cMgr.Exists(newChID))

	// Now unblock OLD_conn's drain and let OLD_conn's disconnect defer finish.
	closeReleaseOnce.Do(func() { close(releaseOldDrain) })
	select {
	case <-oldDone:
	case <-time.After(5 * time.Second):
		t.Fatal("OLD_conn did not exit")
	}

	assert.True(t, cMgr.Exists(newChID), "OLD_conn's disconnect defer must not destroy a channel opened on NEW_conn")
}
