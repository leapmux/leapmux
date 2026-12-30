package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/eventjournal"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestRestartAgentPendingFork(t *testing.T) {
	t.Parallel()
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			t.Parallel()
			svc, d, starts := manualRestartFixture(t)
			ctx := t.Context()
			repo := initRepo(t)
			exclude := filepath.Join(repo, ".git", "info", "exclude")
			const edited = "# local edits\nprivate.file\n"
			require.NoError(t, os.WriteFile(exclude, []byte(edited), 0600))
			const sourceID = "fork-source"
			seedTranscriptSource(t, svc, sourceID, repo, "prior-thread", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
			source := requireAgentRow(t, svc, sourceID)
			_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{ID: "history", AgentID: source.ID,
				AgentSessionID: source.AgentSessionID, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, Seq: 7, Content: []byte("{}")})
			require.NoError(t, err)
			const target = "fork-target"
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID: target, WorkingDir: source.WorkingDir, AgentProvider: source.AgentProvider, ForkedFromAgentID: source.ID,
			}))
			require.NoError(t, svc.Queries.SetPendingFork(ctx, db.SetPendingForkParams{ID: target,
				PendingForkHandle: source.AgentSessionID, PendingForkSeq: 7}))
			if changed {
				_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{ID: "new-history", AgentID: source.ID,
					AgentSessionID: source.AgentSessionID, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, Content: []byte("{}")})
				require.NoError(t, err)
			}
			start := svc.startAgentFn
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				assert.Equal(t, agent.ForkSession(source.AgentSessionID, source.WorkingDir), opts.Session)
				assert.Equal(t, source.ID, opts.ForkSourceAgentID)
				svc.nativeForkMu.Lock()
				held := svc.nativeForkReaders[nativeSessionKey{provider: source.AgentProvider, handle: source.AgentSessionID}]
				svc.nativeForkMu.Unlock()
				assert.NotZero(t, held)
				return start(ctx, opts, sink)
			}
			if changed {
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: target}, w)
				require.Len(t, w.errors, 1)
				assert.Contains(t, w.errors[0].message, "source conversation changed")
				assert.Zero(t, starts.count())
			} else {
				require.NotNil(t, restartRPC(t, d, target, nil).GetRestarted().GetActiveStatus())
				assert.Equal(t, 1, starts.count())
			}
			contents, err := os.ReadFile(exclude)
			require.NoError(t, err)
			assert.Equal(t, edited, string(contents))
			assert.Equal(t, source.AgentSessionID, requireAgentRow(t, svc, source.ID).AgentSessionID)
			assert.EqualValues(t, 7, requireAgentRow(t, svc, target).PendingForkSeq)
			assert.Empty(t, svc.nativeForkReaders)
		})
	}
}

func TestRestartAgentDurableFailurePreservesTranscript(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "retained-transcript", "thread")
	ctx := t.Context()
	for _, message := range []struct {
		id  string
		seq int64
	}{{"first-history", 1}, {"second-history", 3}} {
		_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{ID: message.id, AgentID: row.ID,
			AgentSessionID: row.AgentSessionID, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, Seq: message.seq, Content: []byte(`{"type":"retained"}`)})
		require.NoError(t, err)
	}
	list := func() []db.Message {
		t.Helper()
		messages, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: row.ID, Limit: 7})
		require.NoError(t, err)
		return messages
	}
	before := list()
	require.Len(t, before, 2)
	var attempts int
	start := svc.startAgentFn
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		attempts++
		return nil, assert.AnError
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	require.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	svc.AgentStartup = newAgentStartupRegistry(svc.Clock)
	info := listAgentInfo(t, d, row.ID)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, info.GetStatus())
	assert.NotEmpty(t, info.GetStartupError())
	require.Error(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, queuedStart))
	assert.Equal(t, 1, attempts)
	assert.Empty(t, starts.launches())
	svc.startAgentFn = start
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	assert.Equal(t, before, list())
	assert.EqualValues(t, 3, requireAgentRow(t, svc, row.ID).MessageSeqHwm)
	assert.Equal(t, []string{"thread"}, starts.launches())
}

func TestRestartAgentLoginRetainsOriginalInput(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "retain-login-input", "thread")
	starts.prepareFor = staleFirstInputPreparation
	enqueueRecoveryInput(t, svc, row.ID, "original")
	before := recoveryQueuedItem(t, svc, row.ID, "original")
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, assert.AnError
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	require.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	queue, text, err := svc.InputQueue.GetItem(t.Context(), row.ID, before.ID)
	require.NoError(t, err)
	require.Len(t, queue.Items, 1)
	assert.Equal(t, before.ID, queue.Items[0].ID)
	assert.Equal(t, "continue", text)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, queue.Items[0].State)
	assert.Equal(t, pauseStopped, queue.PauseReason)
	assert.Nil(t, svc.queueSnapshotProto(queue).ProcessRecovery)
	sent, _ := starts.fake(0).sent()
	assert.Empty(t, sent)
	afterResume, err := svc.InputQueue.SetPaused(t.Context(), row.ID, false)
	require.NoError(t, err)
	require.Len(t, afterResume.Items, 1)
	assert.Equal(t, before.ID, afterResume.Items[0].ID)
	assert.NotEqual(t, pauseStopped, afterResume.PauseReason)
}

func TestRestartAgentAccessTargetShape(t *testing.T) {
	t.Parallel()
	for _, shape := range []string{"closed", "native child", "nested root", "wrong registration"} {
		t.Run(shape, func(t *testing.T) {
			t.Parallel()
			svc, d, starts := manualRestartFixture(t)
			ipc := &agentIPCRecorder{}
			svc.ControlIPC = ipc
			row := seedRecoveryAgent(t, svc, "access-shape", "thread")
			target := row.ID
			switch shape {
			case "closed":
				_, err := svc.Queries.CloseAgent(t.Context(), target)
				require.NoError(t, err)
			case "native child":
				sink := newTestRootOutputSink(t, svc.Output, row.ID, row.AgentProvider)
				var err error
				target, err = sink.EnsureChildAgent(agent.ChildAgentSpec{ProviderChildKey: "child", Title: "Child", RegistryRole: bgtask.RoleChildTask})
				require.NoError(t, err)
			case "nested root":
				read := fixtureTabCreationIdentity(svc)
				svc.readTabCreationIdentityFn = func(ctx context.Context, key db.GetTabCreationParams) (db.TabCreation, error) {
					row, err := read(ctx, key)
					if err != nil {
						return row, err
					}
					var publication leapmuxv1.TabPublication
					if err = proto.Unmarshal(row.PublicationPayload, &publication); err != nil {
						return row, err
					}
					publication.Creation.Placement.ParentTabId = "layout-parent"
					row.PublicationPayload, err = proto.Marshal(&publication)
					return row, err
				}
			case "wrong registration":
				other := db.GetTabCreationParams{UserID: svc.RegisteredBy().String(), WorkerID: "different-worker", TabID: target}
				foreign, err := svc.readTabCreationIdentity(t.Context(), other)
				require.NoError(t, err)
				require.Equal(t, creationCommitted, foreign.State)
				svc.readTabCreationIdentityFn = svc.Queries.GetTabCreation
			}
			before := requireAgentRow(t, svc, target)
			for _, inspect := range []bool{true, false} {
				w := newTestWriter()
				if inspect {
					dispatch(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: target}, w)
				} else {
					dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: target}, w)
				}
				if shape == "nested root" {
					require.Empty(t, w.errors)
					require.Len(t, w.responses, 1)
				} else {
					require.Empty(t, w.responses)
					require.Len(t, w.errors, 1)
					assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
					assert.Equal(t, before, requireAgentRow(t, svc, target))
				}
				want := 0
				if shape == "nested root" && !inspect {
					want = 1
				}
				assert.Equal(t, want, starts.count())
				assert.Equal(t, want, ipc.mints)
			}
		})
	}
}

type restartIPCRecords struct {
	agentIPCRecorder
	launchIDs []string
}

func (f *restartIPCRecords) AgentSpawning(info AgentSpawnInfo) ([]string, func(), error) {
	f.launchIDs = append(f.launchIDs, info.ControlLaunchID)
	return f.agentIPCRecorder.AgentSpawning(info)
}

func TestRestartAgentOrdersExitAndControlIPC(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	ipc := &restartIPCRecords{}
	svc.ControlIPC = ipc
	row := seedRecoveryAgent(t, svc, "exit-order", "thread")
	ctx := testutil.DeadlineContext(t)
	exitEntered, releaseExit := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseExit) })
	defer release()
	var held atomic.Bool
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		if held.CompareAndSwap(false, true) {
			close(exitEntered)
			<-releaseExit
		}
		svc.HandleAgentProcessExit(exit)
	})
	var environments [][]string
	start := svc.startAgentFn
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		environments = append(environments, slices.Clone(opts.ExtraEnv))
		return start(ctx, opts, sink)
	}
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	done := make(chan error, 1)
	go func() {
		_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
		done <- err
	}()
	select {
	case <-exitEntered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assert.Equal(t, []string{"mint:token-1"}, ipc.log())
	assert.Equal(t, 1, starts.count())
	release()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Len(t, ipc.launchIDs, 2)
	assert.NotEmpty(t, ipc.launchIDs[0])
	assert.NotEmpty(t, ipc.launchIDs[1])
	assert.NotEqual(t, ipc.launchIDs[0], ipc.launchIDs[1])
	require.Len(t, environments, 2)
	assert.Contains(t, environments[0], "LEAPMUX_CONTROL_TOKEN=token-1")
	assert.Contains(t, environments[1], "LEAPMUX_CONTROL_TOKEN=token-2")
	assert.Equal(t, []string{"mint:token-1", "cleanup:token-1", "mint:token-2"}, ipc.log())
	closeTabAndWait(t, svc, d, &leapmuxv1.CloseTabRequest{
		Tab:            &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: row.ID},
		WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
	})
	assert.Equal(t, []string{"mint:token-1", "cleanup:token-1", "mint:token-2", "cleanup:token-2"}, ipc.log())
}

func TestRestartAgentQueueSettlementFaultRetainsReplacement(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "queue-settlement-fault", "thread")
	starts.prepareFor = func(int) func(int) error {
		return func(int) error {
			_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_test_restart_queue_release
BEFORE UPDATE OF pause_owner ON agent_input_queue_state
WHEN NEW.agent_id = 'queue-settlement-fault'
BEGIN SELECT RAISE(ABORT, 'queue settlement refused'); END`)
			return err
		}
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	assert.EqualValues(t, codes.Internal, w.errors[0].code)
	assert.Equal(t, "the agent started but its queue could not resume", w.errors[0].message)
	assert.Empty(t, requireAgentRow(t, svc, row.ID).StartupError)
	assert.True(t, svc.Agents.AgentAlive(row.ID))
	assert.Equal(t, 1, starts.count())
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), row.ID)
	require.NoError(t, err)
	assert.True(t, snapshot.Paused)
	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER reject_test_restart_queue_release")
	require.NoError(t, err)
	snapshot, err = svc.InputQueue.SetPaused(t.Context(), row.ID, false)
	require.NoError(t, err)
	assert.False(t, snapshot.Paused)
}

func TestRestartAgentAppliesAndRehydratesCurrentOptions(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "restart-options", "thread")
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	requested := OptionMap{
		agent.OptionIDModel: "gpt-5.6-sol", agent.OptionIDEffort: "medium",
		agent.OptionIDPermissionMode: "on-request", "service_tier": "fast", "fixture-option": "unsurfaced",
	}
	require.NoError(t, svc.Queries.SetAgentOptions(t.Context(), db.SetAgentOptionsParams{ID: row.ID, Options: marshalOptions(requested)}))
	start := svc.startAgentFn
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		for key, value := range requested {
			assert.Equal(t, value, opts.Options[key], key)
		}
		confirmed, err := start(ctx, opts, sink)
		if err != nil {
			return nil, err
		}
		if confirmed == nil {
			confirmed = make(OptionMap)
		}
		confirmed[agent.OptionIDModel] = "gpt-5.6-terra"
		return confirmed, nil
	}
	reply := restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus()
	require.NotNil(t, reply)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, reply.Status)
	assert.Equal(t, "gpt-5.6-terra", optionids.CurrentValue(reply.OptionGroups, agent.OptionIDModel))
	persisted := parseOptions(requireAgentRow(t, svc, row.ID).Options)
	requested[agent.OptionIDModel] = "gpt-5.6-terra"
	for key, value := range requested {
		assert.Equal(t, value, persisted[key], key)
	}
	info := listAgentInfo(t, d, row.ID)
	assert.Equal(t, "gpt-5.6-terra", optionids.CurrentValue(info.OptionGroups, agent.OptionIDModel))
	assert.Equal(t, "medium", optionids.CurrentValue(info.OptionGroups, agent.OptionIDEffort))
	assert.Equal(t, 2, starts.count())
}

type restartAgentRowRead struct {
	db.DBTX
	beforeRead func()
}

func (s *restartAgentRowRead) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: GetAgentByID :one") {
		s.beforeRead()
	}
	return s.DBTX.QueryRowContext(ctx, query, args...)
}

func TestRestartAgentRechecksConversationAfterStarting(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"new ID", "new lifetime", "new handle", "retired sink"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			svc, d, starts := manualRestartFixture(t)
			const id, session = "starting-drift", "thread"
			var row db.Agent
			var movedFile string
			if change == "new handle" {
				dir := t.TempDir()
				seedTranscriptSource(t, svc, id, dir, session, leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, false)
				row = requireAgentRow(t, svc, id)
				oldFile := filepath.Join(dir, "original.jsonl")
				movedFile = filepath.Join(dir, "moved.jsonl")
				for _, file := range []string{oldFile, movedFile} {
					require.NoError(t, os.WriteFile(file, []byte(`{"type":"session","version":2,"id":"thread"}`), 0600))
				}
				require.NoError(t, svc.Queries.UpdateAgentSessionHandle(t.Context(), db.UpdateAgentSessionHandleParams{ID: id, ResumeHandle: oldFile}))
				svc.startAgentFn = func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (map[string]string, error) {
					return svc.Agents.StartAgentWith(ctx, opts, services, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
						if opts.ResumeOutput != nil {
							if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: session, ObservedID: session, VerifiedHandle: opts.Session.ResumeID()}); err != nil {
								return nil, err
							}
						}
						return starts.start(ctx, opts, sink)
					})
				}
			} else {
				row = seedRecoveryAgent(t, svc, id, session)
			}
			ctx := testutil.DeadlineContext(t)
			require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
			svc.Output.WaitActivityRefreshes()
			original := starts.sinkOf(1)
			rootSink := requireRootOutputSink(t, svc.Output, row.ID)
			before, err := svc.inspectAgentRestart(ctx, row.ID)
			require.NoError(t, err)
			var changed atomic.Bool
			if change == "retired sink" {
				svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
					svc.HandleAgentProcessExit(exit)
					if changed.CompareAndSwap(false, true) {
						original.AdoptNativeSession("too-late")
						original.UpdateSessionHandle("too-late-handle")
					}
				})
			} else {
				record := svc.Watchers.recordAgentFact
				var starting atomic.Bool
				svc.Watchers.recordAgentFact = func(id string, input semanticevents.AgentFactInput) {
					record(id, input)
					if id == row.ID && input.Status != nil && input.Status.Status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTING {
						starting.Store(true)
					}
				}
				svc.Queries = db.New(&restartAgentRowRead{DBTX: svc.DB, beforeRead: func() {
					if !starting.Load() || !changed.CompareAndSwap(false, true) {
						return
					}
					switch change {
					case "new ID":
						original.AdoptNativeSession("another-thread")
					case "new lifetime":
						original.AdoptNativeSession(row.AgentSessionID)
					case "new handle":
						// The private state publisher is already called immediately
						// after this watcher fact.
						mutation := svc.Output.transcriptMutationMutex(row.ID)
						mutation.Lock()
						assert.NoError(t, rootSink.storeSessionHandle(svc.Queries, movedFile))
						mutation.Unlock()
					}
				}})
			}
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID, Approval: before.Snapshot}, w)
			require.True(t, changed.Load())
			after := requireAgentRow(t, svc, row.ID)
			assert.True(t, starts.fake(0).wasStopped())
			if strings.HasPrefix(change, "new ") && change != "new handle" {
				require.Len(t, w.errors, 1)
				assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
				assert.Equal(t, 1, starts.count())
				assert.NotEmpty(t, after.StartupError)
				if change == "new ID" {
					assert.Equal(t, "another-thread", after.AgentSessionID)
				} else {
					assert.Equal(t, row.AgentSessionID, after.AgentSessionID)
				}
				return
			}
			require.Empty(t, w.errors)
			require.Len(t, w.responses, 1)
			assert.Equal(t, row.AgentSessionID, after.AgentSessionID)
			assert.Equal(t, 2, starts.count())
			if change == "new handle" {
				assert.Equal(t, movedFile, starts.launches()[1])
				assert.Equal(t, movedFile, after.ResumeHandle)
			} else {
				assert.Empty(t, after.ResumeHandle)
				assert.Equal(t, row.AgentSessionID, starts.launches()[1])
			}
		})
	}
}

func TestRestartAgentPublishesSettledSemanticStatus(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			t.Parallel()
			svc, d, starts := manualRestartFixture(t)
			svc.EnableSemanticEvents()
			t.Cleanup(func() { svc.Shutdown(); svc.FinalizeSemanticEvents(true) })
			row := seedRecoveryAgent(t, svc, "semantic-restart", "thread")
			require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
			svc.Output.WaitActivityRefreshes()
			ctx := testutil.DeadlineContext(t)
			tab := eventjournal.Tab{Type: leapmuxv1.TabType_TAB_TYPE_AGENT, ID: row.ID}
			journal := svc.semanticEvents.journal.Load()
			require.NotNil(t, journal)
			_, checkpoint, err := journal.Open(ctx, tab, nil)
			require.NoError(t, err)
			readStatuses := func() []leapmuxv1.AgentStatus {
				t.Helper()
				reader, _, err := journal.Open(ctx, tab, checkpoint.GetCursor())
				require.NoError(t, err)
				frames, _, err := reader.Read(ctx, checkpoint.GetAfterSequence())
				require.NoError(t, err)
				var statuses []leapmuxv1.AgentStatus
				for _, frame := range frames {
					if status := frame.GetRecord().GetFact().GetAgentStatus(); status != nil {
						statuses = append(statuses, status.GetStatus())
					}
				}
				return statuses
			}
			watcher := newTestWriter()
			registerAgentWatch(svc, "restart-observer", row.ID, watcher)
			old := starts.sinkOf(1)
			start := svc.startAgentFn
			entered, releaseReady := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(releaseReady) })
			defer release()
			if fail {
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					old.BroadcastStatusActive(row.AgentSessionID)
					old.UpdatePermissionMode("on-request")
					return nil, assert.AnError
				}
			} else {
				svc.startAgentFn = start
				starts.prepareFor = func(int) func(int) error {
					return func(int) error {
						close(entered)
						<-releaseReady
						return nil
					}
				}
			}
			done := make(chan error, 1)
			go func() {
				_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
				done <- err
			}()
			if !fail {
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, listAgentInfo(t, d, row.ID).Status)
				before := len(agentOptionGroupChanges(watcher, row.ID))
				newSink := starts.sinkOf(2)
				newSink.BroadcastStatusActive(row.AgentSessionID)
				newSink.UpdatePermissionMode("on-request")
				svc.Watchers.DrainAgentEvents(row.ID)
				assert.Greater(t, len(agentOptionGroupChanges(watcher, row.ID)), before)
				assert.Equal(t, []leapmuxv1.AgentStatus{leapmuxv1.AgentStatus_AGENT_STATUS_STARTING}, readStatuses())
				release()
			}
			select {
			case err := <-done:
				if fail {
					require.ErrorIs(t, err, assert.AnError)
				} else {
					require.NoError(t, err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			final := leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE
			if fail {
				final = leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED
			}
			assert.Equal(t, []leapmuxv1.AgentStatus{leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, final}, readStatuses())
		})
	}
}

func TestRestartAgentScratchUsesAllocatedDirectory(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id = "restart-scratch"
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Creation: creationIntent(id),
		Launch: &leapmuxv1.AgentLaunch{
			Scratch:            true,
			AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			DefaultPermissions: true,
		},
	}, w)
	require.Empty(t, w.errors)
	svc.AgentStartup.WaitForInFlight()
	row := requireAgentRow(t, svc, id)
	require.NotEmpty(t, row.ScratchID)
	require.DirExists(t, row.WorkingDir)
	token := clearScratchTmp(t, row.WorkingDir)
	start := svc.startAgentFn
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		assert.Equal(t, row.ScratchID, opts.ScratchID)
		assert.Equal(t, row.WorkingDir, opts.WorkingDir)
		assert.Empty(t, opts.AdditionalDirs)
		assert.Empty(t, opts.ExtraEnv)
		assert.Equal(t, agent.FreshSession(), opts.Session)
		return start(ctx, opts, sink)
	}
	require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted().GetActiveStatus())
	assert.Equal(t, row.ScratchID, requireAgentRow(t, svc, id).ScratchID)
	assert.Equal(t, []string{"", ""}, starts.launches())
	metadata := filepath.Join(row.WorkingDir, ".leapmux")
	require.NoError(t, os.Rename(metadata, metadata+"-moved"))
	_, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
	require.Error(t, err)
	require.Equal(t, 2, starts.count())
	require.Zero(t, starts.fake(1).stopCalls.Load())
	require.NoDirExists(t, metadata)
	data, err := os.ReadFile(filepath.Join(metadata+"-moved", "scratch-token"))
	require.NoError(t, err)
	require.Equal(t, token, string(data))
}

func TestRestartAgentRejectsChangedWorktreeBeforeStop(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id = "changed-worktree"
	ctx := t.Context()
	repo := initRepo(t)
	directory := filepath.Join(t.TempDir(), "worktree")
	require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "restart-worktree", directory))
	info, err := queryGitPathInfo(ctx, directory)
	require.NoError(t, err)
	identity, err := captureSelectedWorktree(info)
	require.NoError(t, err)
	encoded, err := json.Marshal(identity)
	require.NoError(t, err)
	seedTranscriptSource(t, svc, id, identity.Path, "thread", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
	_, err = svc.readTabCreationIdentity(ctx, db.GetTabCreationParams{UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: id})
	require.NoError(t, err)
	writeIdentity := func(value []byte) {
		t.Helper()
		_, err := svc.DB.ExecContext(ctx, "UPDATE tab_creations SET selected_worktree_identity = ? WHERE tab_id = ?", value, id)
		require.NoError(t, err)
	}
	writeIdentity(simulateRemount(t, encoded, "index", "CheckoutID", "GitDirID"))
	require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted().GetActiveStatus())
	refused := func() {
		t.Helper()
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id}, w)
		require.Len(t, w.errors, 1)
		assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
		assert.Zero(t, starts.fake(0).stopCalls.Load())
		assert.Equal(t, 1, starts.count())
	}
	writeIdentity([]byte(`{"Path":"/missing-identities"}`))
	refused()
	writeIdentity(encoded)
	// A Git probe scheduled by the successful restart can hold the
	// worktree as its working directory and block the move on Windows.
	svc.GitRepos.Stop()
	moved := filepath.Join(t.TempDir(), "moved")
	require.NoError(t, gitutil.Run(ctx, repo, "worktree", "move", directory, moved))
	require.NoDirExists(t, directory)
	require.DirExists(t, moved)
	refused()
}

func TestRestartAgentPromptCanBeAnsweredWhileRPCWaits(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "prompt-restart", "thread")
	ctx := testutil.DeadlineContext(t)
	notice := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	start := svc.startAgentFn
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (map[string]string, error) {
		proceed, err := opts.ConfirmStartupPrompt(ctx, testStartupPrompt())
		if err != nil {
			return nil, err
		}
		if !proceed {
			return nil, agent.ErrStartupCanceled
		}
		return start(ctx, opts, services)
	}
	replied := make(chan error, 1)
	defer svc.AgentStartup.cancelPendingPromptsForShutdown()
	go func() {
		_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
		replied <- err
	}()
	var promptID string
	for promptID == "" {
		select {
		case event := <-notice.ch:
			state := event.GetStateUpdate().GetAgentState()
			if state.GetAgentId() == row.ID {
				promptID = state.GetStartupPrompt().GetPromptId()
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, listAgentInfo(t, d, row.ID).Status)
	reply := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRespondAgentStartupPromptProcedure, &leapmuxv1.RespondAgentStartupPromptRequest{
		AgentId: row.ID, PromptId: promptID, Proceed: true,
	}, reply)
	require.Empty(t, reply.errors)
	select {
	case err := <-replied:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assert.Equal(t, 1, starts.count())
	assert.Nil(t, listAgentInfo(t, d, row.ID).GetStartupPrompt())
}

func TestRestartAgentCloseUnblocksReadiness(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "close-restart", "thread")
	ctx := testutil.DeadlineContext(t)
	entered := make(chan struct{})
	starts.prepareFor = func(int) func(int) error {
		return func(int) error {
			close(entered)
			<-starts.fake(0).stopped
			return context.Canceled
		}
	}
	replied := make(chan error, 1)
	go func() {
		_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
		replied <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	closeTabAndWait(t, svc, d, &leapmuxv1.CloseTabRequest{
		Tab:            &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: row.ID},
		WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
	})
	select {
	case err := <-replied:
		require.ErrorIs(t, err, errAgentClosedDuringLaunch)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stored := requireAgentRow(t, svc, row.ID)
	assert.True(t, stored.ClosedAt.Valid)
	assert.Empty(t, stored.StartupError)
	assert.False(t, svc.AgentStartup.hasUnfinishedClaim(row.ID))
	assert.False(t, svc.Agents.HasAgent(row.ID))
}

func TestRestartAgentAndLoginRecoveryCannotOverlap(t *testing.T) {
	t.Parallel()
	for _, manualFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(manualFirst), func(t *testing.T) {
			t.Parallel()
			svc, _, starts := manualRestartFixture(t)
			row := seedRecoveryAgent(t, svc, "recovery-race", "thread")
			ctx := testutil.DeadlineContext(t)
			entered, allowReady := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(allowReady) })
			defer release()
			starts.prepareFor = func(launch int) func(int) error {
				switch launch {
				case 1:
					return staleFirstInputPreparation(launch)
				case 2:
					return func(call int) error {
						if call == 1 {
							close(entered)
							<-allowReady
						}
						return nil
					}
				default:
					return nil
				}
			}
			enqueueRecoveryInput(t, svc, row.ID, "held")
			recoveryQueuedItem(t, svc, row.ID, "held")
			approved := svc.inputProcessRecovery(row.ID)
			require.NotNil(t, approved)
			manual := func() error {
				_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
				return err
			}
			recover := func() error { return svc.recoverAgentInputProcess(row.ID, approved) }
			first, second := recover, manual
			if manualFirst {
				first, second = manual, recover
			}
			done := make(chan error, 1)
			go func() { done <- first() }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			require.Error(t, second())
			assert.Equal(t, 2, starts.count())
			sent, _ := starts.fake(1).sent()
			assert.Empty(t, sent)
			release()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			messages := waitForMessageCount(t, svc, row.ID, 1)
			assert.Equal(t, "held", messages[0].ID)
			sent, _ = starts.fake(1).sent()
			assert.Equal(t, []string{"continue"}, sent)
		})
	}
}

type restartSettingsWrite struct {
	db.DBTX
	beforeOptionsCAS func()
}

func (s *restartSettingsWrite) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: UpdateAgentConfirmedSettings :one") {
		s.beforeOptionsCAS()
	}
	return s.DBTX.QueryRowContext(ctx, query, args...)
}

func TestRestartAgentKeepsConcurrentCatalogAtConfirmation(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "restart-catalog", "thread")
	base := OptionMap{agent.OptionIDModel: "gpt-5.6-sol"}
	require.NoError(t, svc.Queries.SetAgentOptions(t.Context(), db.SetAgentOptionsParams{ID: row.ID, Options: marshalOptions(base)}))
	richer := mustMarshalOptionGroups(t, []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Discovered models", Options: []*leapmuxv1.AvailableOption{
			{Id: "gpt-5.6-sol", Name: "Sol"}, {Id: "gpt-5.6-terra", Name: "Terra"}, {Id: "gpt-5.6-luna", Name: "Luna"},
		}},
	})
	queries := svc.Queries
	var changed atomic.Bool
	svc.Queries = db.New(&restartSettingsWrite{DBTX: svc.DB, beforeOptionsCAS: func() {
		if changed.CompareAndSwap(false, true) {
			assert.NoError(t, queries.SetAgentOptionGroups(t.Context(), db.SetAgentOptionGroupsParams{ID: row.ID, OptionGroups: richer}))
		}
	}})
	start := svc.startAgentFn
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		_, err := start(ctx, opts, sink)
		return OptionMap{agent.OptionIDModel: "gpt-5.6-terra"}, err
	}
	reply := restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus()
	require.True(t, changed.Load())
	assert.Equal(t, richer, requireAgentRow(t, svc, row.ID).OptionGroups)
	assert.Equal(t, "gpt-5.6-terra", optionids.CurrentValue(reply.GetOptionGroups(), agent.OptionIDModel))
	assert.Equal(t, 1, starts.count())
}

func TestRestartAgentAdmitsPendingSessionSelection(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id, session = "pending-selection", "selected-thread"
	dir := t.TempDir()
	file := filepath.Join(dir, "pending.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(`{"type":"session","version":2,"id":"selected-thread"}`), 0600))
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: id, WorkingDir: dir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI,
		PendingResumeSessionID: file, SelectedFileSessionID: session,
	}))
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, services, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: session, ObservedID: session, VerifiedHandle: file}); err != nil {
				return nil, err
			}
			return starts.start(ctx, opts, sink)
		})
	}
	reply := restartRPC(t, d, id, nil)
	require.NotNil(t, reply.GetRestarted().GetActiveStatus())
	assert.False(t, reply.GetRestarted().GetIdentityPending())
	assert.Equal(t, []string{file}, starts.launches())
	after := requireAgentRow(t, svc, id)
	assert.Equal(t, session, after.AgentSessionID)
	assert.Equal(t, file, after.ResumeHandle)
	assert.Empty(t, after.PendingResumeSessionID)
}

type restartOwnerCheckingIPC struct {
	agentIPCRecorder
}

func (f *restartOwnerCheckingIPC) AgentSpawning(info AgentSpawnInfo) ([]string, func(), error) {
	if info.UserID.IsZero() {
		return nil, nil, fmt.Errorf("control IPC requires the Worker owner: %w", assert.AnError)
	}
	return f.agentIPCRecorder.AgentSpawning(info)
}

func TestRestartAgentFailsBeforeMintWhenWorkerHasNoOwner(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "missing-owner", "thread")
	ipc := &restartOwnerCheckingIPC{}
	svc.ControlIPC = ipc
	owner := svc.RegisteredBy()
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		svc.HandleAgentProcessExit(exit)
		svc.owner.Store(nil)
	})
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	svc.SetRegisteredBy(owner)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	assert.Equal(t, 1, starts.count())
	assert.Equal(t, []string{"mint:token-1", "cleanup:token-1"}, ipc.log())
	assert.Equal(t, row.AgentSessionID, requireAgentRow(t, svc, row.ID).AgentSessionID)
}

func TestRestartAgentStopsReplacementOnFinalizationStoreFault(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "finalization-store-fault", "thread")
	ipc := &agentIPCRecorder{}
	svc.ControlIPC = ipc
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_test_restart_error_clear
BEFORE UPDATE OF startup_error ON agents
WHEN NEW.id = 'finalization-store-fault' AND NEW.startup_error = ''
BEGIN SELECT RAISE(ABORT, 'restart error clear refused'); END`)
	require.NoError(t, err)
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.Internal, w.errors[0].code)
	assert.NotContains(t, w.errors[0].message, "restart error clear refused")
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	require.Equal(t, 1, starts.count())
	assert.True(t, starts.fake(0).wasStopped())
	assert.Equal(t, []string{"mint:token-1", "cleanup:token-1"}, ipc.log())
	assert.Equal(t, row.AgentSessionID, requireAgentRow(t, svc, row.ID).AgentSessionID)
	assert.NotEmpty(t, requireAgentRow(t, svc, row.ID).StartupError)
}

func TestRestartAgentRefusesLaunchWhenControlRetirementCannotEnumerate(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "retirement-fault", "thread")
	ipc := &agentIPCRecorder{}
	svc.ControlIPC = ipc
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	old := starts.sinkOf(1)
	require.NoError(t, old.PublishControlRequest(agent.ControlRequest{RequestID: "blocking", Payload: []byte("{}")}))
	require.NoError(t, old.PublishControlRequest(agent.ControlRequest{RequestID: "question", NonBlocking: true, Payload: []byte("{}")}))
	approval, err := svc.inspectAgentRestart(t.Context(), row.ID)
	require.NoError(t, err)
	fault := &recoverySubtreeReadFault{DBTX: svc.DB}
	svc.Queries = db.New(fault)
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		svc.HandleAgentProcessExit(exit)
		fault.enabled.Store(true)
	})
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure,
		&leapmuxv1.RestartAgentRequest{AgentId: row.ID, Approval: approval.Snapshot}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	assert.Contains(t, w.errors[0].message, "read the stopped process's control owners")
	assert.Equal(t, 1, starts.count())
	assert.Equal(t, []string{"mint:token-1", "cleanup:token-1", "mint:token-2", "cleanup:token-2"}, ipc.log())
	requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, "question")
	requireNoControlRequest(t, t.Context(), svc.Output, row.ID, "blocking")
}

func TestRestartAgentRetainsQuestionAndReplacesBlockingControl(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "restart-controls", "thread")
	ctx := testutil.DeadlineContext(t)
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	old := starts.sinkOf(1)
	require.NoError(t, old.PublishControlRequest(agent.ControlRequest{RequestID: "blocking", Payload: []byte(`{"old":true}`)}))
	require.NoError(t, old.PublishControlRequest(agent.ControlRequest{
		RequestID: "question", NonBlocking: true, Payload: []byte(`{"saved":true}`),
	}))
	question := requireLookupControlRequest(t, ctx, svc.Output, row.ID, "question")
	original := requireLookupControlRequest(t, ctx, svc.Output, row.ID, "blocking")
	review, err := svc.inspectAgentRestart(ctx, row.ID)
	require.NoError(t, err)
	require.True(t, review.Snapshot.PromptPending)
	starts.prepareFor = func(int) func(int) error {
		return func(int) error {
			return starts.sinkOf(2).PublishControlRequest(agent.ControlRequest{RequestID: "blocking", Payload: []byte(`{"replacement":true}`)})
		}
	}
	require.NotNil(t, restartRPC(t, d, row.ID, review.Snapshot).GetRestarted().GetActiveStatus())
	current := requireLookupControlRequest(t, ctx, svc.Output, row.ID, "blocking")
	assert.NotEqual(t, original.ClaimToken, current.ClaimToken)
	assert.JSONEq(t, `{"replacement":true}`, string(current.Payload))
	assert.Equal(t, question, requireLookupControlRequest(t, ctx, svc.Output, row.ID, "question"))
}

func TestRestartAgentDoesNotModifyGitExclude(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	for _, session := range []string{"", "thread"} {
		t.Run(session, func(t *testing.T) {
			repo := initRepo(t)
			path := filepath.Join(repo, ".git", "info", "exclude")
			const edited = "# local edits\nprivate.file\n"
			require.NoError(t, os.WriteFile(path, []byte(edited), 0600))
			id := "restart-exclude-" + session
			seedTranscriptSource(t, svc, id, repo, session, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
			require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted().GetActiveStatus())
			contents, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, edited, string(contents))
		})
	}
	assert.Equal(t, []string{"", "thread"}, starts.launches())
}
