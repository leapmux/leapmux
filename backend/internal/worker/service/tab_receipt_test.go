package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// closeTab closes tab at the Hub only, as a user does while the Worker is
// offline.
func (h *recoveryPublicationHub) closeTab(t *testing.T, tab *leapmuxv1.TabIdent) {
	t.Helper()
	response, err := h.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
		Owner: h.owner, PrincipalID: h.owner.String(),
		Commands: []*leapmuxv1.LayoutCommandEnvelope{{
			ClientSeq: 1, IdempotencyKey: "close-" + tab.GetTabId(),
			Command: &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseTabs{
				CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{tab}},
			}},
		}},
	})
	require.NoError(t, err)
	require.Len(t, response.GetResults(), 1)
	require.NotNil(t, response.GetResults()[0].GetCommitted(), response.GetResults()[0])
}

// finishInventory runs one complete inventory of a Worker that hosts the given
// tabs and closes none. The Hub then deletes every other receipt of a closed
// tab. The tests of the bootstrap package cover the inventory that a Worker
// builds.
func (h *recoveryPublicationHub) finishInventory(t *testing.T, hosted ...*leapmuxv1.TabIdent) {
	t.Helper()
	snapshot, err := h.engine.BeginWorkerTabInventory(t.Context(), h.owner, h.workerID)
	require.NoError(t, err)
	snapshot.RecordHostedTabs(hosted)
	require.NoError(t, h.engine.FinishWorkerTabInventory(t.Context(), snapshot))
}

func (h *recoveryPublicationHub) requireReceipt(t *testing.T, tabID string, exists bool) {
	t.Helper()
	_, err := h.store.WorkerTabPublications().Get(t.Context(), store.WorkerTabPublicationKey{UserID: h.owner, WorkerID: h.workerID, TabID: tabID})
	if exists {
		require.NoError(t, err)
		return
	}
	require.ErrorIs(t, err, store.ErrNotFound)
}

// seedReceiptAgent stores an agent whose creation did not finish its startup.
func (h *recoveryPublicationHub) seedReceiptAgent(t *testing.T, svc *Service, id, directory string, state int64) *leapmuxv1.TabPublication {
	t.Helper()
	intent := h.intent(id)
	_, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, intent, directory)
	publication := &leapmuxv1.TabPublication{Creation: intent, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	seedRecoveryCreation(t, svc, recoveryCreationSeed{
		request: request, publication: publication, state: state,
		runtime: &agentCreationRuntime{
			Startup: creationStartupIntent{Plan: gitModePlan{Mode: gitModeUseCurrent, WorkingDir: directory, PlannedWorkingDir: directory}},
			Session: agent.ResumeSession(""), Options: OptionMap{},
		},
		write: func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
			return q.CreateAgent(ctx, db.CreateAgentParams{ID: id, WorkingDir: directory, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE})
		},
	})
	return publication
}

// closeReceiptTab closes tab on the Worker, through the RPC of its owner.
func (h *recoveryPublicationHub) closeReceiptTab(t *testing.T, svc *Service, dispatcher *channel.Dispatcher, tab *leapmuxv1.TabIdent) *leapmuxv1.TabCloseOutcome {
	t.Helper()
	return startCloseAs(t, dispatcher, t.Context(), channel.NewCaller(h.owner, authscope.NonAdminGrant()), &leapmuxv1.CloseTabRequest{
		Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
	}).wait(t, svc)
}

// openReceiptAgent opens an agent through the RPC and waits until its creation
// is COMMITTED. The process of the agent does not start.
func openReceiptAgent(t *testing.T, hub *recoveryPublicationHub, svc *Service, dispatcher *channel.Dispatcher, id, directory string) *leapmuxv1.TabIdent {
	t.Helper()
	failCreationProcessStarts(svc)
	method, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, hub.intent(id), directory)
	writer := newTestWriter()
	dispatchRecoveryRequest(creationOutcomeContext(t), svc, dispatcher, method, request, writer)
	require.Empty(t, writer.rejections())
	svc.AgentStartup.WaitForInFlight()
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: id})
	require.NoError(t, err)
	require.Equal(t, creationCommitted, row.State)
	return &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id}
}

// The user closes a tab while its Worker is offline, and the creation of the tab
// has not finished its startup. The Worker resolves the creation, reports the
// agent as hosted, and closes it with the receipt as the proof.
func TestTabReceipt_ClosesAPublishedAgentAfterTheReconnect(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	svc, _ := newRecoveryService(t, hub.config(openRecoveryDatabase(t, filepath.Join(directory, "published.db")), directory))
	starts := failCreationProcessStarts(svc)
	const id = "published-agent"
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id}
	publication := hub.seedReceiptAgent(t, svc, id, directory, creationPublished)
	hub.closeTab(t, tab)

	snapshot, err := hub.engine.BeginWorkerTabInventory(t.Context(), hub.owner, hub.workerID)
	require.NoError(t, err)
	require.NoError(t, svc.PrepareTabInventory(creationOutcomeContext(t)))
	hosted, err := svc.Queries.ListHostedAgentIDsForTabSync(t.Context())
	require.NoError(t, err)
	require.Equal(t, []db.ListHostedAgentIDsForTabSyncRow{{AgentID: id, RootID: id}}, hosted)
	snapshot.RecordHostedTabs([]*leapmuxv1.TabIdent{tab})
	require.NoError(t, hub.engine.FinishWorkerTabInventory(t.Context(), snapshot))
	hub.requireReceipt(t, id, true)
	_, err = svc.PublishTab(t.Context(), publication)
	require.NoError(t, err)
	assert.NotContains(t, hub.tabs(t), id, "a repeated publication does not open the closed tab again")

	reconciler := NewOrphanReconciler(svc.Queries, func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		return &leapmuxv1.ListOwnedTabsForWorkerResponse{OwnerUserId: hub.owner.String()}, nil
	}, OrphanReconcilerOptions{
		TabGrace: -1, BeginTabReconciliation: svc.BeginTabReconciliation,
		ResumeAgents: func([]string) {}, DrainTabTeardowns: svc.DrainPendingTabTeardowns,
	})
	assert.True(t, reconciler.reconcileOnce(t.Context()))
	resource, err := svc.Queries.GetAgentByID(t.Context(), id)
	require.NoError(t, err)
	assert.True(t, resource.ClosedAt.Valid)
	assert.Zero(t, starts.Load())
}

// The Hub can delete the receipt of a tab at any time after the Worker finished
// the close, also between the steps of a second close. A second close therefore
// needs no proof, and it leaves no teardown that waits for one.
func TestTabReceipt_ARepeatedCloseNeedsNoReceipt(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	cfg := hub.config(openRecoveryDatabase(t, filepath.Join(directory, "repeated-close.db")), directory)
	afterProof := func() {}
	check := cfg.CheckTabRetirement
	cfg.CheckTabRetirement = func(ctx context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
		proofs, err := check(ctx, tabs)
		afterProof()
		return proofs, err
	}
	cfg.RetireNativeAgentTabs = func(ctx context.Context, root *leapmuxv1.TabIdent) error {
		return hub.engine.RetireNativeAgentTabs(ctx, hub.owner, hub.workerID, root)
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	var tabs []*leapmuxv1.TabIdent
	for _, id := range []string{"first-closed-agent", "second-closed-agent"} {
		tab := openReceiptAgent(t, hub, svc, dispatcher, id, directory)
		hub.closeTab(t, tab)
		require.Equal(t, teardownConfirmed, hub.closeReceiptTab(t, svc, dispatcher, tab).GetTeardownState())
		hub.requireReceipt(t, id, true)
		tabs = append(tabs, tab)
	}
	requireFinished := func(id string) {
		t.Helper()
		row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: id})
		require.NoError(t, err)
		assert.False(t, row.TeardownPending)
	}

	// A close that asks for a proof loses the receipt before its next step.
	afterProof = func() { hub.finishInventory(t) }
	assert.Equal(t, teardownConfirmed, hub.closeReceiptTab(t, svc, dispatcher, tabs[0]).GetTeardownState())
	requireFinished(tabs[0].GetTabId())

	hub.finishInventory(t)
	for _, tab := range tabs {
		hub.requireReceipt(t, tab.GetTabId(), false)
		assert.Equal(t, teardownConfirmed, hub.closeReceiptTab(t, svc, dispatcher, tab).GetTeardownState())
		requireFinished(tab.GetTabId())
	}
	writer := newTestWriter()
	dispatchRecoveryRequest(t.Context(), svc, dispatcher, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, &leapmuxv1.CleanupWorkspaceRequest{Tabs: tabs}, writer)
	cleanup := readCleanupWorkspace(t, writer)
	assert.Empty(t, cleanup.GetPendingTabs(), "the cleanup of a workspace closes several tabs at once")
	assert.Empty(t, cleanup.GetFailedTabs())
}

// The status of a launch comes from the record of the Worker when the Hub has no
// receipt any more.
func TestTabReceipt_LaunchStatusOutlivesTheReceipt(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	svc, dispatcher := newRecoveryService(t, hub.config(openRecoveryDatabase(t, filepath.Join(directory, "launch-status.db")), directory))
	status := func(id string) *leapmuxv1.GetAgentLaunchStatusResponse {
		t.Helper()
		response, err := svc.agentLaunchStatus(t.Context(), hub.owner.String(), id)
		require.NoError(t, err)
		return response
	}
	t.Run("retired", func(t *testing.T) {
		const id = "retired-launch"
		tab := openReceiptAgent(t, hub, svc, dispatcher, id, directory)
		hub.closeTab(t, tab)
		before := status(id)
		require.Equal(t, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_RETIRED, before.GetStatus())
		require.Equal(t, teardownConfirmed, hub.closeReceiptTab(t, svc, dispatcher, tab).GetTeardownState())
		hub.finishInventory(t)
		hub.requireReceipt(t, id, false)
		assert.True(t, proto.Equal(before, status(id)), "%v", status(id))
	})
	t.Run("canceled before publication", func(t *testing.T) {
		const id = "canceled-launch"
		tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id}
		hub.seedReceiptAgent(t, svc, id, directory, creationPending)
		require.Equal(t, teardownConfirmed, hub.closeReceiptTab(t, svc, dispatcher, tab).GetTeardownState())
		before := status(id)
		require.Equal(t, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_REFUSED, before.GetStatus())
		hub.finishInventory(t)
		hub.requireReceipt(t, id, false)
		assert.True(t, proto.Equal(before, status(id)), "%v", status(id))
	})
	t.Run("an unfinished close proves nothing", func(t *testing.T) {
		const id = "open-launch"
		hub.closeTab(t, openReceiptAgent(t, hub, svc, dispatcher, id, directory))
		// No Worker sends this inventory, because it still hosts the agent.
		hub.finishInventory(t)
		assert.Equal(t, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN, status(id).GetStatus())
	})
}
