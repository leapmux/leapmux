package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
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
			seedFailoverSource(t, hub, svc, checkout, &selection)
			worktree, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{
				ID: "source-worktree", WorktreePath: checkout, RepoRoot: repo, RepoGitDir: repoInfo.CommonDir, BranchName: repoInfo.BranchName,
			})
			require.NoError(t, err)
			require.NoError(t, svc.Queries.AddWorktreeTab(t.Context(), db.AddWorktreeTabParams{
				WorktreeID: worktree.ID, TabType: v1.TabType_TAB_TYPE_AGENT, TabID: failoverFixtureSource,
			}))
			svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
				assert.Equal(t, agent.PermissionPresetSmart, opts.RequiredPermissionPreset.GetKind(),
					"a new attempt uses the account's default permission preference")
				assert.Equal(t, checkout, opts.WorkingDir)
				svc.Agents.PutAgentForTest(opts.AgentID, agenttest.NewRunningAgent("replacement-session"))
				return nil, nil
			}
			_, err = svc.InputQueue.SetPaused(t.Context(), failoverFixtureSource, true)
			require.NoError(t, err)
			_, err = svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{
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
				foreignDB := openRecoveryDatabase(t, path)
				foreignConfig := useFailoverHub(hub.config(foreignDB, directory), hub)
				foreignConfig.HubAuthorityID = "different-hub"
				foreignConfig.ReplacePublishedTab = func(context.Context, *v1.ReplacePublishedTabRequest) (*v1.ReplacePublishedTabResponse, error) {
					t.Error("another Hub must not replay the failover")
					return nil, connect.NewError(connect.CodePermissionDenied, "different Hub")
				}
				foreign, _ := newRecoveryService(t, foreignConfig)
				require.NoError(t, foreign.ResolvePendingTabCreations(t.Context()))
				foreign.Shutdown()
				require.NoError(t, foreignDB.Close())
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

			retry := newTestWriter()
			dispatchRecoveryRequest(t.Context(), fresh, freshDispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, request, retry)
			require.Empty(t, retry.rejections())
			require.Len(t, retry.responsesSnapshot(), 1)
			replayed := &v1.FailoverAgentResponse{}
			require.NoError(t, proto.Unmarshal(retry.responsesSnapshot()[0].GetPayload(), replayed))
			assert.True(t, proto.Equal(out, replayed), "a retry returns the exact settled response")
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
