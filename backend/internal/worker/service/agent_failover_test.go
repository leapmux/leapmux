package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/layout"
	hubservice "github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

const failoverFixtureSource = "failover-source"

func seedFailoverSource(t *testing.T, hub *recoveryPublicationHub, svc *Service, directory string, selection *selectedWorktreeIdentity) {
	t.Helper()
	kind := v1.TabType_TAB_TYPE_AGENT
	intent := hub.intent(failoverFixtureSource)
	_, request := recoveryCreationRequest(t, kind, intent, directory)
	op := seedRecoveryCreation(t, svc, recoveryCreationSeed{
		request: request, publication: &v1.TabPublication{Creation: intent, TabType: kind},
		runtime: &agentCreationRuntime{Startup: creationStartupIntent{Plan: gitModePlan{SelectedWorktree: selection}}},
		state:   creationPublished,
		write: func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
			return q.CreateAgent(ctx, db.CreateAgentParams{
				ID: intent.GetTabId(), AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				WorkingDir: directory, WorkspaceID: hub.workspaceID, Title: "Fixture agent",
				RoleID: "reviewer", WithoutWorkspaceMemory: true,
			})
		},
	})
	require.NoError(t, expectFailoverWrite(svc.Queries.CompletePublishedTabCreation(t.Context(), db.CompletePublishedTabCreationParams{
		State: creationCommitted, State_2: creationPublished, UserID: op.key().owner,
		WorkerID: svc.WorkerID, TabID: op.key().tabID,
	})))
}

func useFailoverHub(config Config, hub *recoveryPublicationHub) Config {
	config.HubAuthorityID = "failover-hub"
	config.ReplacePublishedTab = func(ctx context.Context, request *v1.ReplacePublishedTabRequest) (*v1.ReplacePublishedTabResponse, error) {
		return hub.engine.ReplacePublishedTab(ctx, hub.owner, hub.workerID, request)
	}
	config.ListOwnedTabs = func(ctx context.Context) (*v1.ListOwnedTabsForWorkerResponse, error) {
		rows, err := hub.store.Layout().ListOwnedTabsByWorker(ctx, hub.owner, hub.workerID)
		if err != nil {
			return nil, err
		}
		response := &v1.ListOwnedTabsForWorkerResponse{OwnerUserId: hub.owner.String()}
		for _, row := range rows {
			response.TabStates = append(response.TabStates, &v1.WorkerTabState{
				Tab:          &v1.TabIdent{TabType: row.TabType, TabId: row.TabID},
				ArchiveState: row.ArchiveState, WorkspaceId: row.WorkspaceID,
			})
		}
		return response, nil
	}
	config.RetireNativeAgentTabs = func(ctx context.Context, tab *v1.TabIdent) error {
		return hub.engine.RetireNativeAgentTabs(ctx, hub.owner, hub.workerID, tab)
	}
	return config
}

func TestFailoverRecoversLostResultAndObservesSuccessorState(t *testing.T) {
	t.Parallel()

	for _, destination := range []string{"active", "archived", "closed"} {
		t.Run(destination, func(t *testing.T) {
			t.Parallel()
			hub := newRecoveryPublicationHub(t)
			directory := t.TempDir()
			path := filepath.Join(directory, "worker.db")
			database := openRecoveryDatabase(t, path)
			cfg := useFailoverHub(hub.config(database, directory), hub)
			firstPublication := cfg.ReplacePublishedTab
			if destination == "archived" {
				_, err := database.ExecContext(t.Context(), `
					CREATE TRIGGER fail_local_failover_receipt BEFORE UPDATE ON agent_failovers
					WHEN NEW.state = 4 BEGIN SELECT RAISE(ABORT, 'fixture could not save the Hub receipt'); END
				`)
				require.NoError(t, err)
			}
			var successor atomic.Pointer[v1.PublishedTab]
			cfg.ReplacePublishedTab = func(ctx context.Context, request *v1.ReplacePublishedTabRequest) (*v1.ReplacePublishedTabResponse, error) {
				result, err := firstPublication(ctx, request)
				if err != nil {
					return nil, err
				}
				successor.CompareAndSwap(nil, result.GetTab())
				if destination == "archived" {
					return result, nil
				}
				return nil, connect.NewError(connect.CodeUnavailable, "fixture lost the Hub receipt")
			}
			svc, dispatcher := newRecoveryService(t, cfg)
			repo := testutil.NewGitRepo(t)
			checkout := filepath.Join(directory, "checkout")
			runGitCmd(t, repo, "worktree", "add", "-b", "failover-fixture", checkout)
			repoInfo, err := queryGitPathInfo(t.Context(), checkout)
			require.NoError(t, err)
			selection, err := captureSelectedWorktree(repoInfo)
			require.NoError(t, err)
			checkout = selection.Path
			seedFailoverSource(t, hub, svc, checkout, &selection)
			worktree, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{
				ID: "source-worktree", WorktreePath: checkout, RepoRoot: filepath.Dir(repoInfo.CommonDir), RepoGitDir: repoInfo.CommonDir, BranchName: repoInfo.BranchName,
			})
			require.NoError(t, err)
			require.NoError(t, svc.Queries.AddWorktreeTab(t.Context(), db.AddWorktreeTabParams{
				WorktreeID: worktree.ID, TabType: v1.TabType_TAB_TYPE_AGENT, TabID: failoverFixtureSource,
			}))
			sourceProcess := agenttest.NewRunningAgent("source-session")
			svc.Agents.PutAgentForTest(failoverFixtureSource, sourceProcess)
			nativeMessage := ""
			if destination == "active" {
				seedFailoverChildren(t, hub, svc, checkout)
				nativeMessage = "native-history"
				seedLandmark(t, svc, "native-child", nativeMessage, v1.LandmarkKind_LANDMARK_KIND_TURN_END)
			}
			svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
				assert.Equal(t, agent.PermissionPresetSmart, opts.RequiredPermissionPreset.GetKind(),
					"a new attempt uses the account's default permission preference")
				assert.Equal(t, checkout, opts.WorkingDir)
				assert.False(t, sourceProcess.IsStopped(), "the successor starts before the source stops")
				linked, err := svc.Queries.GetWorktreeForTab(t.Context(), db.GetWorktreeForTabParams{
					TabType: v1.TabType_TAB_TYPE_AGENT, TabID: opts.AgentID,
				})
				assert.NoError(t, err)
				assert.Equal(t, worktree.ID, linked.ID)
				svc.Agents.PutAgentForTest(opts.AgentID, agenttest.NewRunningAgent("replacement-session"))
				return nil, nil
			}
			if destination == "active" {
				_, err = svc.InputQueue.SetPaused(t.Context(), failoverFixtureSource, true)
				require.NoError(t, err)
			}
			// Store the pending input without waking dispatch on the fixture's source.
			sourceQueue := inputqueue.NewStore(database, svc.Clock)
			_, err = sourceQueue.Enqueue(t.Context(), inputqueue.NewItem{
				ID: "queued", AgentID: failoverFixtureSource, Kind: v1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Check the patch.",
			})
			require.NoError(t, err)
			var reapDone chan bool
			var releaseProof func()
			if destination == "active" {
				awaitProof := make(chan struct{})
				prove := make(chan struct{})
				releaseProof = sync.OnceFunc(func() { close(prove) })
				defer releaseProof()
				check := svc.CheckTabRetirement
				svc.CheckTabRetirement = func(ctx context.Context, tabs []*v1.TabIdent) ([]*v1.TabIdent, error) {
					close(awaitProof)
					<-prove
					return check(ctx, tabs)
				}
				reapDone = make(chan bool, 1)
				go func() {
					pass := svc.BeginTabReconciliation()
					defer pass.Done()
					_, closed := pass.ReapIf(v1.TabType_TAB_TYPE_AGENT, hub.owner.String(), failoverFixtureSource, func() bool { return true })
					reapDone <- closed
				}()
				select {
				case <-awaitProof:
				case <-creationOutcomeContext(t).Done():
					t.Fatal("the orphan pass did not reach its retirement proof")
				}
			}
			request := &v1.FailoverAgentRequest{
				AgentId: failoverFixtureSource, TargetProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
				RequestId: "unique-failover", HandoffNote: "Continue the review.",
			}
			original, err := hub.store.Layout().GetTab(t.Context(), hub.owner, failoverFixtureSource)
			require.NoError(t, err)
			writer := newTestWriter()
			dispatchRecoveryRequest(t.Context(), svc, dispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, request, writer)
			require.NotNil(t, successor.Load(), writer.rejections())
			newID := successor.Load().GetTab().GetTabId()
			assert.Equal(t, original.TileID, successor.Load().GetTileId())
			assert.Equal(t, original.Position, successor.Load().GetPosition())
			assert.False(t, sourceProcess.IsStopped(), "unknown publication leaves the original process running")

			if reapDone != nil {
				releaseProof()
				select {
				case closed := <-reapDone:
					assert.False(t, closed, "an orphan pass admitted before failover must preserve the source")
				case <-creationOutcomeContext(t).Done():
					t.Fatal("the orphan pass did not finish")
				}
			}
			current, err := svc.Queries.GetAgentByID(t.Context(), failoverFixtureSource)
			require.NoError(t, err)
			assert.False(t, current.ClosedAt.Valid)
			successorSelection, err := svc.readTabWorktreeSelection(t.Context(), v1.TabType_TAB_TYPE_AGENT, newID, hub.owner)
			require.NoError(t, err)
			assert.Equal(t, &selection, successorSelection, "the successor must verify the selected checkout's registered identity")
			restart, err := svc.InputQueue.BeginManualRestart(t.Context(), failoverFixtureSource)
			if restart != nil {
				require.NoError(t, restart.FinishInputRecovery(t.Context(), false, v1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED))
			}
			assert.ErrorIs(t, err, inputqueue.ErrConflict, "a pending failover owns source restart admission")

			childIntent := hub.intent("late-child")
			childIntent.Placement.ParentTabId = failoverFixtureSource
			_, childRequest := recoveryCreationRequest(t, v1.TabType_TAB_TYPE_TERMINAL, childIntent, directory)
			hash, err := tabcreation.Fingerprint(childRequest)
			require.NoError(t, err)
			child := &creationOperation{
				coordinator: svc.creations,
				caller:      channel.NewCaller(hub.owner, authscope.NonAdminGrant()),
				request:     childRequest,
				publication: &v1.TabPublication{Creation: childIntent, TabType: v1.TabType_TAB_TYPE_TERMINAL},
				hash:        hash,
			}
			writeReached := false
			err = child.persist(&terminalCreationRuntime{}, func(context.Context, *db.Queries, *sql.Tx) error {
				writeReached = true
				return nil
			})
			assert.ErrorContains(t, err, "the parent tab has a pending failover")
			assert.False(t, writeReached, "creation must refuse before writing the child's resources")
			switch destination {
			case "archived":
				require.NoError(t, hub.store.WorkspaceSections().Create(t.Context(), store.CreateWorkspaceSectionParams{
					ID: "archive-section", UserID: hub.owner, Name: "Archived", Position: "z",
					SectionType: v1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Sidebar: v1.Sidebar_SIDEBAR_LEFT,
				}))
				require.NoError(t, hub.store.WorkspaceSectionItems().Set(t.Context(), store.SetWorkspaceSectionItemParams{
					UserID: hub.owner, WorkspaceID: hub.workspaceID, SectionID: "archive-section", Position: "a",
				}))
			case "closed":
				require.NoError(t, hub.store.Layout().DeleteTabsByIDs(t.Context(), hub.owner, []string{newID}))
			}
			svc.Shutdown()
			if destination == "archived" {
				_, err := database.ExecContext(t.Context(), "DROP TRIGGER fail_local_failover_receipt")
				require.NoError(t, err)
			}
			require.NoError(t, database.Close())

			if destination == "active" {
				for _, change := range []string{"Hub", "owner"} {
					foreignDB := openRecoveryDatabase(t, path)
					foreignConfig := useFailoverHub(hub.config(foreignDB, directory), hub)
					if change == "Hub" {
						foreignConfig.HubAuthorityID = "different-hub"
					} else {
						foreignConfig.SeedRegisteredBy = "different-owner"
					}
					foreignConfig.ReplacePublishedTab = func(context.Context, *v1.ReplacePublishedTabRequest) (*v1.ReplacePublishedTabResponse, error) {
						t.Errorf("a different %s must not replay the failover", change)
						return nil, connect.NewError(connect.CodePermissionDenied, "different registration")
					}
					foreign, _ := newRecoveryService(t, foreignConfig)
					require.NoError(t, foreign.ResolvePendingTabCreations(t.Context()))
					unchanged, err := foreign.Queries.GetAgentByID(t.Context(), failoverFixtureSource)
					require.NoError(t, err)
					assert.False(t, unchanged.ClosedAt.Valid, "a different %s must not retire the source", change)
					assert.Empty(t, unchanged.ReplacedByAgentID)
					foreign.Shutdown()
					require.NoError(t, foreignDB.Close())
				}
			}

			freshDB := openRecoveryDatabase(t, path)
			fresh, freshDispatcher := newRecoveryService(t, useFailoverHub(hub.config(freshDB, directory), hub))
			starts := failCreationProcessStarts(fresh)
			fresh.RestoreState()
			require.NoError(t, fresh.ResolvePendingTabCreations(creationOutcomeContext(t)))
			replaced, err := fresh.Queries.GetAgentByID(t.Context(), failoverFixtureSource)
			require.NoError(t, err)
			assert.True(t, replaced.ClosedAt.Valid)
			assert.Equal(t, newID, replaced.ReplacedByAgentID)
			next, err := fresh.Queries.GetAgentByID(t.Context(), newID)
			require.NoError(t, err)
			assert.Equal(t, destination == "closed", next.ClosedAt.Valid)
			assert.Equal(t, destination == "archived", next.WorkspaceArchived)
			assert.Equal(t, failoverFixtureSource, next.ReplacesAgentID)
			assert.Equal(t, replaced.AttemptNumber+1, next.AttemptNumber)
			assert.Equal(t, replaced.RoleID, next.RoleID)
			assert.Equal(t, replaced.WithoutWorkspaceMemory, next.WithoutWorkspaceMemory)
			require.NoError(t, fresh.InputQueue.DrainRecovered(t.Context(), fresh.currentHostedAgent))
			assert.Zero(t, starts.Load(), "the manual pause or the Hub state must prevent dispatch")
			hosted, err := fresh.currentHostedAgent(t.Context(), newID)
			require.NoError(t, err)
			assert.Equal(t, destination == "active", hosted, "a committed attempt uses live inventory for later input")
			if destination != "closed" {
				linked, err := fresh.Queries.GetWorktreeForTab(t.Context(), db.GetWorktreeForTabParams{TabType: v1.TabType_TAB_TYPE_AGENT, TabID: newID})
				require.NoError(t, err)
				assert.Equal(t, worktree.ID, linked.ID)
				queue, err := fresh.InputQueue.Snapshot(t.Context(), newID)
				require.NoError(t, err)
				require.Len(t, queue.Items, 2)
				assert.True(t, queue.Paused)
				pauseReason := v1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL
				if destination == "archived" {
					pauseReason = v1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
				}
				assert.Equal(t, pauseReason, queue.PauseReason)
				assert.Equal(t, []string{"Continue the review.", "Check the patch."}, []string{queue.Items[0].TextPreview, queue.Items[1].TextPreview})
			}
			row, err := fresh.Queries.GetAgentFailoverByRequestID(t.Context(), db.GetAgentFailoverByRequestIDParams{
				OwnerUserID: hub.owner.String(), WorkerID: hub.workerID, HubAuthorityID: cfg.HubAuthorityID, RequestID: request.GetRequestId(),
			})
			require.NoError(t, err)
			assert.Equal(t, failoverCompleted, row.State)
			out := &v1.FailoverAgentResponse{}
			require.NoError(t, proto.Unmarshal(row.ResponsePayload, out))
			assert.Equal(t, newID, out.GetAgent().GetId())
			assert.EqualValues(t, 1, out.GetMigratedQueueItems())

			if destination == "active" {
				assert.EqualValues(t, 2, out.GetReparentedChildren())
				reparented := channel.CallingAgents{{ID: newID, Provider: v1.AgentProvider_AGENT_PROVIDER_CODEX}}
				child, err := fresh.Queries.GetAgentByID(t.Context(), "independent-child")
				require.NoError(t, err)
				assert.Equal(t, reparented, child.OpenedByAgents)
				terminal, err := fresh.Queries.GetTerminal(t.Context(), "terminal-child")
				require.NoError(t, err)
				assert.Equal(t, reparented, terminal.OpenedByAgents)
				for _, id := range []string{child.ID, terminal.ID} {
					layoutChild, err := hub.store.Layout().GetTab(t.Context(), hub.owner, id)
					require.NoError(t, err)
					assert.Equal(t, newID, layoutChild.ParentTabID)
				}
				native, err := fresh.Queries.GetAgentByID(t.Context(), "native-child")
				require.NoError(t, err)
				assert.True(t, native.ClosedAt.Valid)
				assert.Equal(t, failoverFixtureSource, native.ParentAgentID.String)
				history := newTestWriter()
				dispatchRecoveryRequest(t.Context(), fresh, freshDispatcher, rpc.WorkerAgentServiceListAgentMessagesProcedure,
					&v1.ListAgentMessagesRequest{AgentId: native.ID, HistoricalAttempt: true}, history)
				require.Empty(t, history.rejections())
				page := decodeQueueResponse(t, history, &v1.ListAgentMessagesResponse{})
				require.Len(t, page.GetMessages(), 1)
				assert.Equal(t, nativeMessage, page.GetMessages()[0].GetId())
			}

			retry := newTestWriter()
			dispatchRecoveryRequest(t.Context(), fresh, freshDispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, request, retry)
			require.Empty(t, retry.rejections())
			require.Len(t, retry.responsesSnapshot(), 1)
			replayed := &v1.FailoverAgentResponse{}
			require.NoError(t, proto.Unmarshal(retry.responsesSnapshot()[0].GetPayload(), replayed))
			assert.True(t, proto.Equal(out, replayed), "a retry returns the exact settled response")
			releaseQueue := func(ctx context.Context) error {
				_, err := fresh.InputQueue.SetPaused(ctx, newID, false)
				return err
			}
			if destination == "archived" {
				require.NoError(t, hub.store.WorkspaceSectionItems().Delete(t.Context(), store.DeleteWorkspaceSectionItemParams{
					UserID: hub.owner, WorkspaceID: hub.workspaceID,
				}))
				observation := fresh.beginArchiveObservation()
				defer observation.done()
				hosted, err := fresh.failoverInventory(t.Context(), hub.owner, newID)
				require.NoError(t, err)
				require.Equal(t, v1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, hosted.GetArchiveState())
				_, err = fresh.applyObservedTabArchiveState(t.Context(), hosted.GetArchiveState(), hub.owner, []*v1.TabIdent{hosted.GetTab()}, observation)
				require.NoError(t, err)
				queue, err := fresh.InputQueue.Snapshot(t.Context(), newID)
				require.NoError(t, err)
				assert.False(t, queue.Paused, "unarchiving releases the archive pause")
				releaseQueue = func(ctx context.Context) error {
					return fresh.InputQueue.DrainRecovered(ctx, fresh.currentHostedAgent)
				}
			}
			if destination != "closed" {
				followFailoverQueueDispatch(t, fresh, newID, releaseQueue)
			}
		})
	}
}

func TestFailoverRefusesStartupConfirmation(t *testing.T) {
	t.Parallel()

	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(directory, "worker.db"))
	service, dispatcher := newRecoveryService(t, useFailoverHub(hub.config(database, directory), hub))
	seedFailoverSource(t, hub, service, directory, nil)
	service.startAgentFn = func(ctx context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		approved, err := opts.ConfirmStartupPrompt(ctx, agent.StartupPrompt{Title: "Confirm native workspace trust"})
		assert.False(t, approved)
		return nil, err
	}
	reply := newTestWriter()
	dispatchRecoveryRequest(t.Context(), service, dispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, &v1.FailoverAgentRequest{
		AgentId: failoverFixtureSource, TargetProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX, RequestId: "confirmation",
	}, reply)
	require.Len(t, reply.rejections(), 1)
	assert.EqualValues(t, codes.FailedPrecondition, reply.rejections()[0].code)
	assert.Contains(t, reply.rejections()[0].message, "Confirm native workspace trust")
	require.Contains(t, hub.tabs(t), failoverFixtureSource)
	require.Len(t, hub.tabs(t), 1)
}

func TestFailoverInventoryRefusesMissingAndChangedOwners(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	owner := svc.RegisteredBy()
	const agentID = "successor"
	inventory := &v1.ListOwnedTabsForWorkerResponse{TabStates: []*v1.WorkerTabState{
		{Tab: &v1.TabIdent{TabId: agentID, TabType: v1.TabType_TAB_TYPE_AGENT}},
	}}
	svc.ListOwnedTabs = func(context.Context) (*v1.ListOwnedTabsForWorkerResponse, error) { return inventory, nil }
	_, err := svc.failoverInventory(t.Context(), userid.UserID{}, agentID)
	require.ErrorIs(t, err, errFailoverOwnerChanged)
	_, err = svc.failoverInventory(t.Context(), owner, agentID)
	require.ErrorIs(t, err, errFailoverOwnerChanged)

	inventory.OwnerUserId = owner.String()
	hosted, err := svc.failoverInventory(t.Context(), owner, agentID)
	require.NoError(t, err)
	require.Equal(t, agentID, hosted.GetTab().GetTabId())

	svc.ListOwnedTabs = func(context.Context) (*v1.ListOwnedTabsForWorkerResponse, error) {
		svc.SetRegisteredBy(userid.MustNew("different-owner"))
		return inventory, nil
	}
	_, err = svc.failoverInventory(t.Context(), owner, agentID)
	require.ErrorIs(t, err, errFailoverOwnerChanged)
}

func seedFailoverChildren(t *testing.T, hub *recoveryPublicationHub, svc *Service, checkout string) {
	t.Helper()

	publish := svc.PublishTab
	defer func() { svc.PublishTab = publish }()
	svc.PublishTab = func(ctx context.Context, request *v1.TabPublication) (*v1.PublishTabResponse, error) {
		return hub.engine.PublishTab(ctx, hub.owner, hub.workerID, request, func(_ context.Context, _ store.Store, workerIDs ...string) (bool, error) {
			for _, workerID := range workerIDs {
				if workerID != hub.workerID {
					return false, nil
				}
			}
			return true, nil
		})
	}
	openers := channel.CallingAgents{{ID: failoverFixtureSource, Provider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}}
	for _, child := range []struct {
		id      string
		kind    v1.TabType
		runtime creationRuntime
		write   func(context.Context, *db.Queries, *sql.Tx) error
	}{
		{"independent-child", v1.TabType_TAB_TYPE_AGENT, &agentCreationRuntime{}, func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
			return q.CreateAgent(ctx, db.CreateAgentParams{
				ID: "independent-child", AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				WorkingDir: checkout, WorkspaceID: hub.workspaceID, OpenedByAgents: openers,
			})
		}},
		{"terminal-child", v1.TabType_TAB_TYPE_TERMINAL, &terminalCreationRuntime{}, func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
			return q.CreateTerminal(ctx, db.CreateTerminalParams{
				ID: "terminal-child", WorkingDir: checkout, Shell: testutil.TestShell(), Cols: 80, Rows: 25,
				Screen: []byte{}, OpenedByAgents: openers,
			})
		}},
	} {
		intent := hub.intent(child.id)
		intent.Placement.ParentTabId = failoverFixtureSource
		_, request := recoveryCreationRequest(t, child.kind, intent, checkout)
		op := seedRecoveryCreation(t, svc, recoveryCreationSeed{
			request: request, runtime: child.runtime, state: creationPublished, write: child.write,
			publication: &v1.TabPublication{
				Creation: intent, TabType: child.kind,
				InitiatingAuthority: &v1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
			},
		})
		require.NoError(t, expectFailoverWrite(svc.Queries.CompletePublishedTabCreation(t.Context(), db.CompletePublishedTabCreationParams{
			State: creationCommitted, State_2: creationPublished, UserID: op.key().owner, WorkerID: svc.WorkerID, TabID: child.id,
		})))
	}
	require.NoError(t, svc.Queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: "native-child", ParentAgentID: sql.NullString{String: failoverFixtureSource, Valid: true},
		AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: checkout,
	}))
}

type failoverQueueFixtureProcess struct {
	*agenttest.RunningAgent
	inputs chan string
}

func (p *failoverQueueFixtureProcess) SendInput(input agent.Input) (agent.InputDelivery, error) {
	p.inputs <- input.Text
	return agent.InputDelivery{Disposition: agent.InputStartedTurn}, nil
}

func followFailoverQueueDispatch(t *testing.T, svc *Service, id string, release func(context.Context) error) {
	t.Helper()
	ctx := creationOutcomeContext(t)
	process := &failoverQueueFixtureProcess{
		RunningAgent: agenttest.NewRunningAgent("replacement-session"), inputs: make(chan string, 2),
	}
	svc.Agents.PutAgentForTest(id, process)
	require.NoError(t, release(ctx))
	select {
	case text := <-process.inputs:
		assert.Equal(t, "Continue the review.", text)
	case <-ctx.Done():
		t.Fatal("the hosted successor did not receive the handoff")
	}
	require.Eventually(t, func() bool {
		snapshot, err := svc.InputQueue.Snapshot(ctx, id)
		return err == nil && len(snapshot.Items) == 1 && snapshot.Items[0].ID == "queued"
	}, 30*time.Second, 10*time.Millisecond, "the successor must accept the handoff before it releases the queue")
	_, err := svc.InputQueue.TurnEnded(ctx, id)
	require.NoError(t, err)
	select {
	case text := <-process.inputs:
		assert.Equal(t, "Check the patch.", text)
	case <-ctx.Done():
		t.Fatal("the migrated input did not follow the handoff")
	}
}

type failoverCommitBarrier struct {
	store.Store
	once    sync.Once
	started chan struct{}
	release <-chan struct{}
}

func (s *failoverCommitBarrier) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		if err := fn(tx); err != nil {
			return err
		}
		s.once.Do(func() { close(s.started) })
		select {
		case <-s.release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

func TestFailoverConcurrentRequestsShareOneCommittedReceipt(t *testing.T) {
	t.Parallel()

	ctx := creationOutcomeContext(t)
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(directory, "worker.db"))
	cfg := useFailoverHub(hub.config(database, directory), hub)
	beforeCommit := make(chan struct{})
	allowCommit := make(chan struct{})
	release := sync.OnceFunc(func() { close(allowCommit) })
	defer release()
	// Pause the SQLite commit itself. The regular fixture rehearses each
	// transaction against a rollback before it runs the real one.
	pausedStore := &failoverCommitBarrier{Store: hub.store.(storetest.DoubleRunStore).Store, started: beforeCommit, release: allowCommit}
	engine := layout.NewEngine(pausedStore, hub.broadcaster, hubservice.NewLayoutAuthChecker(hub.store))
	t.Cleanup(engine.Close)
	var publications atomic.Int32
	cfg.ReplacePublishedTab = func(ctx context.Context, request *v1.ReplacePublishedTabRequest) (*v1.ReplacePublishedTabResponse, error) {
		publications.Add(1)
		return engine.ReplacePublishedTab(ctx, hub.owner, hub.workerID, request)
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	seedFailoverSource(t, hub, svc, directory, nil)
	watchCtx, stopWatch := context.WithCancel(ctx)
	removed := make(chan *v1.AgentStateRemoved, 1)
	watchDone := subscribeReady(t, watchCtx, svc.PrivateEvents, hub.owner.String(), PrivateSubscribeOptions{}, func(event *v1.WorkerPrivateEvent) error {
		if removal := event.GetStateUpdate().GetAgentRemoved(); removal.GetAgentId() == failoverFixtureSource {
			removed <- removal
		}
		return nil
	})
	defer func() {
		stopWatch()
		<-watchDone
	}()
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		svc.Agents.PutAgentForTest(opts.AgentID, agenttest.NewRunningAgent("replacement-session"))
		return nil, nil
	}
	request := &v1.FailoverAgentRequest{
		AgentId: failoverFixtureSource, TargetProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX, RequestId: "same-request",
	}
	call := func(done chan struct{}, writer *testResponseWriter) {
		defer close(done)
		dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, request, writer)
	}
	first, second := newTestWriter(), newTestWriter()
	firstDone, secondDone := make(chan struct{}), make(chan struct{})
	go call(firstDone, first)
	select {
	case <-beforeCommit:
	case <-ctx.Done():
		t.Fatal("the first request did not reach the Hub transaction's commit")
	}

	go call(secondDone, second)
	requestKey := creationKey{hub.owner.String(), "failover-request:" + request.GetRequestId()}
	require.Eventually(t, func() bool {
		svc.creations.mu.Lock()
		defer svc.creations.mu.Unlock()
		lock := svc.creations.locks[requestKey]
		return lock != nil && lock.users == 2
	}, 30*time.Second, 5*time.Millisecond, "both handlers must hold or wait for the Worker request lock before the Hub commit")
	assert.EqualValues(t, 1, publications.Load())
	release()
	for _, done := range []chan struct{}{firstDone, secondDone} {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("the failover requests did not settle")
		}
	}
	require.Empty(t, first.rejections())
	require.Empty(t, second.rejections())
	firstReceipt, secondReceipt := &v1.FailoverAgentResponse{}, &v1.FailoverAgentResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, first), firstReceipt))
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, second), secondReceipt))
	assert.True(t, proto.Equal(firstReceipt, secondReceipt))
	assert.EqualValues(t, 1, publications.Load())
	assert.Len(t, hub.tabs(t), 1)
	assert.Contains(t, hub.tabs(t), firstReceipt.GetAgent().GetId())
	newID := firstReceipt.GetAgent().GetId()
	select {
	case removal := <-removed:
		assert.Equal(t, newID, removal.GetReplacedByAgentId())
	case <-ctx.Done():
		t.Fatal("the source removal was not published")
	}

	queue := newTestWriter()
	dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerAgentInputServiceListAgentInputQueueProcedure,
		&v1.ListAgentInputQueueRequest{AgentId: failoverFixtureSource, ReplyInputId: "undelivered-input"}, queue)
	require.Empty(t, queue.rejections())
	receipt := &v1.ListAgentInputQueueResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, queue), receipt))
	assert.Equal(t, newID, receipt.GetReplacedByAgentId())
	assert.Zero(t, receipt.GetAcceptedSeq())
}

func TestFailoverCancelsScheduledAutoRetries(t *testing.T) {
	t.Parallel()

	ctx := creationOutcomeContext(t)
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(directory, "worker.db"))
	cfg := useFailoverHub(hub.config(database, directory), hub)
	svc, dispatcher := newRecoveryService(t, cfg)
	seedFailoverSource(t, hub, svc, directory, nil)
	svc.Agents.PutAgentForTest(failoverFixtureSource, agenttest.NewRunningAgent("source-session"))
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		svc.Agents.PutAgentForTest(opts.AgentID, agenttest.NewRunningAgent("replacement-session"))
		return nil, nil
	}

	_, err := svc.InputQueue.SetPaused(ctx, failoverFixtureSource, true)
	require.NoError(t, err)
	sourceStore := inputqueue.NewStore(database, svc.Clock)
	_, err = sourceStore.Enqueue(ctx, inputqueue.NewItem{
		ID: "queued-user", AgentID: failoverFixtureSource, Kind: v1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Carry this message.",
	})
	require.NoError(t, err)
	require.NoError(t, svc.InputQueue.ScheduleAutoRetry(ctx, failoverFixtureSource, agent.AutoRetrySchedule{
		Kind: v1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, ResetAt: svc.Clock.Now().Add(time.Hour),
	}))
	require.NoError(t, svc.InputQueue.ScheduleAutoRetry(ctx, failoverFixtureSource, agent.AutoRetrySchedule{
		Kind: v1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR,
	}))

	writer := newTestWriter()
	dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, &v1.FailoverAgentRequest{
		AgentId: failoverFixtureSource, TargetProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
		RequestId: "failover-cancel-retries", HandoffNote: "Continue after failover.",
	}, writer)
	require.Empty(t, writer.rejections())
	resp := &v1.FailoverAgentResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, writer), resp))
	assert.EqualValues(t, 1, resp.GetMigratedQueueItems())
	assert.EqualValues(t, 0, resp.GetUndeliveredQueueItems())

	newID := resp.GetAgent().GetId()
	successorQueue, err := svc.InputQueue.Snapshot(ctx, newID)
	require.NoError(t, err)
	require.Len(t, successorQueue.Items, 2)
	assert.Equal(t, []string{"Continue after failover.", "Carry this message."},
		[]string{successorQueue.Items[0].TextPreview, successorQueue.Items[1].TextPreview})
	for _, item := range successorQueue.Items {
		assert.False(t, inputqueue.IsAutoRetryKind(item.Kind), "successor must not receive auto-retry %v", item.Kind)
	}

	sourceQueue, err := svc.InputQueue.Snapshot(ctx, failoverFixtureSource)
	require.NoError(t, err)
	assert.Empty(t, sourceQueue.Items)
}

func seedFailoverComputer(t *testing.T, svc *Service, tabID, ownerTabID, boundAgentID string) {
	t.Helper()
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: svc.RegisteredBy().String(), TabID: tabID,
		Payload: &v1.TabPayload{Kind: &v1.TabPayload_Computer{Computer: &v1.ComputerTabPayload{
			WorkerId: svc.WorkerID, DisplayId: "fake-1", Mode: v1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL,
			OwnerTabId: ownerTabID, BoundAgentId: boundAgentID,
		}}},
	}))
}

func assertFailoverComputer(t *testing.T, svc *Service, tabID, ownerTabID, boundAgentID string) *v1.TabPayload {
	t.Helper()
	payload, err := svc.TabPayloads.Get(t.Context(), svc.RegisteredBy().String(), tabID)
	require.NoError(t, err)
	c := payload.GetComputer()
	require.NotNil(t, c)
	assert.Equal(t, ownerTabID, c.GetOwnerTabId(), tabID)
	assert.Equal(t, boundAgentID, c.GetBoundAgentId(), tabID)
	assert.Equal(t, svc.WorkerID, c.GetWorkerId())
	assert.Equal(t, "fake-1", c.GetDisplayId())
	assert.Equal(t, v1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, c.GetMode())
	return payload
}

func TestFailoverComputerControl(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	hub := newRecoveryPublicationHub(t)
	dir := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(dir, "worker.db"))
	svc, dispatcher := newRecoveryService(t, useFailoverHub(hub.config(database, dir), hub))
	fake := installTestComputerManager(t, svc, true)
	seedFailoverSource(t, hub, svc, dir, nil)
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		svc.Agents.PutAgentForTest(opts.AgentID, agenttest.NewRunningAgent("replacement-session"))
		return nil, nil
	}
	const old = failoverFixtureSource
	seedFailoverComputer(t, svc, "both", old, old)
	seedFailoverComputer(t, svc, "owner", old, "other")
	seedFailoverComputer(t, svc, "binding", "", old)
	seedFailoverComputer(t, svc, "unrelated", "other", "")
	seedFailoverComputer(t, svc, "closed", old, old)
	require.NoError(t, svc.TabPayloads.RevokeRow(ctx, hub.owner.String(), "closed"))
	state, err := svc.Computer.OpenSession(ctx, computer.SessionOptions{TabID: "both", Mode: v1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, DisplayID: "fake-1", BoundAgentID: old})
	require.NoError(t, err)
	original := state.GetSessionGeneration()
	handback := func(gen uint64) error {
		_, err := svc.Computer.SetControl(ctx, hub.owner.String(), &v1.SetComputerControlRequest{
			TabId: "both", Controller: v1.ComputerController_COMPUTER_CONTROLLER_AGENT,
			SessionGeneration: gen, ExplicitHandback: true,
		})
		return err
	}
	watcher, err := svc.Computer.Watch(ctx, &v1.WatchComputerRequest{TabId: "both", ViewerId: "owner"}, true)
	require.NoError(t, err)
	defer watcher.Close()
	private, err := svc.Computer.SetControl(ctx, hub.owner.String(), &v1.SetComputerControlRequest{
		TabId: "both", SessionGeneration: original, Controller: v1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		ViewerId: "owner", PrivateEntry: true,
	})
	require.NoError(t, err)
	require.True(t, private.GetPrivateEntry())
	use, release := svc.computerTabs.beginUse(ctx, "both", tabUse{owner: hub.owner})
	defer release()
	events := subscribeTestPrivateEvents(t, svc.PrivateEvents, hub.owner, v1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
	request := &v1.FailoverAgentRequest{AgentId: old, TargetProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX, RequestId: "transfer-computer"}
	run := func() *testResponseWriter {
		w := newTestWriter()
		dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, request, w)
		return w
	}
	_, err = database.ExecContext(ctx, `CREATE TRIGGER fail_transfer BEFORE UPDATE ON agent_failovers
		WHEN NEW.state = 4 AND NEW.response_payload IS NOT NULL BEGIN SELECT RAISE(ABORT, 'rollback'); END`)
	require.NoError(t, err)
	require.Len(t, run().rejections(), 1)
	// Recovery starts as soon as the RPC fails. Hold the tab lock just
	// as the control handler does while reading and using the generation.
	func() {
		defer svc.computerTabs.lock("both")()
		assertFailoverComputer(t, svc, "both", old, old)
		paused := svc.Computer.SessionState("both")
		require.Equal(t, v1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK, paused.GetStatus())
		require.Equal(t, old, paused.GetBoundAgentId())
		require.False(t, paused.GetPrivateEntry())
		require.Empty(t, paused.GetLeaseHolderId())
		require.Equal(t, v1.ComputerController_COMPUTER_CONTROLLER_LOCAL, paused.GetController())
		require.Greater(t, paused.GetSessionGeneration(), original)
		require.ErrorIs(t, use.Err(), context.Canceled)
		_, err = database.ExecContext(ctx, "DROP TRIGGER fail_transfer")
		require.NoError(t, err)
		require.NoError(t, handback(paused.GetSessionGeneration()))
	}()
	result := run()
	require.Empty(t, result.rejections())
	receipt := decodeQueueResponse(t, result, &v1.FailoverAgentResponse{})
	next := receipt.GetAgent().GetId()
	require.NotEmpty(t, next)
	want := map[string]*v1.TabPayload{
		"both":    assertFailoverComputer(t, svc, "both", next, next),
		"owner":   assertFailoverComputer(t, svc, "owner", next, "other"),
		"binding": assertFailoverComputer(t, svc, "binding", "", next),
	}
	assertFailoverComputer(t, svc, "unrelated", "other", "")
	_, err = svc.TabPayloads.Get(ctx, hub.owner.String(), "closed")
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
	current := svc.Computer.SessionState("both")
	require.Equal(t, next, current.GetBoundAgentId())
	require.Equal(t, v1.ComputerController_COMPUTER_CONTROLLER_LOCAL, current.GetController())
	require.False(t, current.GetPrivateEntry())
	gen := current.GetSessionGeneration()
	act := func(id string, generation uint64) error {
		_, err := svc.Computer.Act(ctx, v1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT, id, &v1.ActOnComputerRequest{
			TabId: "both", SessionGeneration: generation, Actions: []*v1.ComputerAction{computerClick(22, 21)},
		})
		return err
	}
	require.Error(t, handback(original))
	require.Error(t, act(next, gen))
	require.NoError(t, handback(gen))
	require.Error(t, act(old, original))
	require.Error(t, act(next, original))
	require.Error(t, act("side-question-"+next, gen))
	require.NoError(t, act(next, gen))
	fake.mu.Lock()
	count := len(fake.executed)
	fake.mu.Unlock()
	require.Equal(t, 1, count)
	replay := run()
	require.Empty(t, replay.rejections())
	require.True(t, proto.Equal(receipt, decodeQueueResponse(t, replay, &v1.FailoverAgentResponse{})))
	require.Equal(t, gen, svc.Computer.SessionState("both").GetSessionGeneration())
	// A final registration puts a marker after every event from the replay.
	seedFailoverComputer(t, svc, "marker", "", "")
	for {
		reg := testutil.Receive(t, events, "Computer tab publication").GetStateUpdate().GetTabPayloadRegistered()
		if reg.GetTabId() == "marker" {
			break
		}
		if reg == nil {
			continue
		}
		require.Contains(t, want, reg.GetTabId())
		require.True(t, proto.Equal(want[reg.GetTabId()], reg.GetPayload()))
		delete(want, reg.GetTabId())
	}
	require.Empty(t, want)
}
