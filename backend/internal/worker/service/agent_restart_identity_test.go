package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"modernc.org/sqlite"
)

func TestRestartAgentLivenessDuringRegistrationReplacement(t *testing.T) {
	t.Parallel()
	svc, _, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "old-exit", "thread")
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	inExit, finishExit := make(chan struct{}), make(chan struct{})
	resumeExit := sync.OnceFunc(func() { close(finishExit) })
	defer resumeExit()
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		close(inExit)
		<-finishExit
		svc.HandleAgentProcessExit(exit)
	})
	finished := make(chan bool, 1)
	go func() { finished <- svc.Agents.StopAndWaitAgent(row.ID) }()
	testutil.Receive(t, inExit, "old registration's exit callback")

	live := svc.sampleAgentLiveness(row.ID, func() bool {
		running := svc.agentProcessRunning(&row)
		require.True(t, running, "the ordinary registration owns its slot during the exit callback")
		resumeExit()
		require.True(t, testutil.Receive(t, finished, "old registration cleanup"))
		candidate, err := svc.Output.newRootSink(row.ID, row.AgentProvider, true)
		require.NoError(t, err)
		decision := svc.resumeDecision(t.Context(), func() {}, candidate, row)
		decision.Reject(assert.AnError)
		return running
	})
	require.True(t, starts.fake(0).wasStopped())
	assert.True(t, live.running, "a candidate's failure cannot change the sampled old registration")
	assert.False(t, svc.agentLivenessOf(&row).running)
}

func TestRestartPermissionDuringOrdinaryExit(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id = "permission-exit"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: id, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options: marshalOptions(OptionMap{agent.OptionIDPermissionMode: "default"}),
	}))
	require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		close(entered)
		<-release
		svc.HandleAgentProcessExit(exit)
	})
	done := make(chan bool, 1)
	go func() { done <- svc.Agents.StopAndWaitAgent(id) }()
	testutil.Receive(t, entered, "ordinary exit")
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
		AgentId: id, Content: `{"type":"control_request","request_id":"mode","request":{"subtype":"set_permission_mode","mode":"plan"}}`,
	}, w)
	assert.Empty(t, w.errors)
	assert.Equal(t, 1, starts.count())
	unblock()
	require.True(t, testutil.Receive(t, done, "exit cleanup"))
	assert.Equal(t, "plan", parseOptions(requireAgentRow(t, svc, id).Options)[agent.OptionIDPermissionMode])
}

type pausedPermissionParser struct {
	agent.Provider
	entered, resume chan struct{}
}

func (p pausedPermissionParser) PermissionModeFromRawInput(content string) (string, bool) {
	close(p.entered)
	<-p.resume
	return p.Provider.PermissionModeFromRawInput(content)
}

type rawPermissionRecorder struct {
	agenttest.IdleAgent
	raw chan string
}

func (p rawPermissionRecorder) SendRawInput(input agent.RawInput) error {
	p.raw <- string(input.Data)
	return nil
}

func TestSendAgentRawMessage_PermissionAdmissionUsesOneRegistration(t *testing.T) {
	t.Parallel()
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	registration := claude.Registration()
	registration.Plugin = pausedPermissionParser{Provider: registration.Plugin, entered: entered, resume: resume}
	svc, d, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(registration)))
	const id = "live"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: id, WorkingDir: t.TempDir(), AgentProvider: registration.Provider,
	}))
	old := rawPermissionRecorder{raw: make(chan string, 1)}
	replacement := rawPermissionRecorder{raw: make(chan string, 1)}
	svc.Agents.PutAgentForTest(id, old)

	const frame = `{"type":"control_request","request_id":"mode","request":{"subtype":"set_permission_mode","mode":"bypassPermissions"}}`
	w := newTestWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{AgentId: id, Content: frame}, w)
	}()
	testutil.Receive(t, entered, "permission parsing")
	unlock := svc.Agents.LockAgent(id)
	svc.Agents.PutAgentForTest(id, replacement)
	unlock()
	release()
	testutil.Receive(t, done, "raw permission RPC")
	require.Empty(t, w.errors)
	require.Empty(t, old.raw, "the retired process must receive no bytes")
	require.Len(t, replacement.raw, 1)
	assert.Equal(t, frame, <-replacement.raw)
	row := requireAgentRow(t, svc, id)
	assert.Equal(t, "bypassPermissions", parseOptions(row.Options)[agent.OptionIDPermissionMode])
}

func TestQueuedClearResetFailureKeepsReclaimedSelection(t *testing.T) {
	t.Parallel()
	svc, dispatcher, starts := newInputRecoveryFixture(t, nil)
	start := svc.startAgentFn
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, assert.AnError
	}
	const session = "released-session"
	dir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	id := openTranscriptResumeAgent(t, dispatcher, dir, session, provider)
	drainAllInFlight(svc)
	row := requireAgentRow(t, svc, id)
	require.Equal(t, session, row.FailedResumeHandle)
	require.NoError(t, svc.claimFailedResume(t.Context(), row))
	require.Equal(t, session, requireAgentRow(t, svc, id).PendingResumeSessionID)
	svc.startAgentFn = start
	svc.Queries = db.New(&sessionResetFault{DBTX: svc.DB})
	publish, err := svc.prepareClearContext(id)
	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, publish)
	assert.Equal(t, session, requireAgentRow(t, svc, id).PendingResumeSessionID)

	w := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			AgentProvider: provider, WorkingDir: dir,
		}, SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: session},
	}, w)
	require.Len(t, w.errors, 1)
	assert.Contains(t, w.errors[0].message, "already open")
	assert.Zero(t, starts.count())

	_, err = svc.prepareClearContext(id)
	require.NoError(t, err)
	assert.Equal(t, []string{""}, starts.launches())
	assert.Empty(t, requireAgentRow(t, svc, id).PendingResumeSessionID)
}

func TestRestartAgentContinuityRejectsUnprovedEffects(t *testing.T) {
	t.Parallel()
	for _, effect := range []string{"message", "turn end", "notification", "control", "no proof"} {
		t.Run(effect, func(t *testing.T) {
			t.Parallel()
			svc, _ := newInputRecoveryService(t, nil)
			row := seedRecoveryAgent(t, svc, "continuity", "thread")
			old := newTestRootOutputSink(t, svc.Output, row.ID, row.AgentProvider)
			require.NoError(t, old.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				agent.MessageContent{Original: []byte(`{"text":"previous output"}`), IdempotencyKey: "previous"}, agent.SpanInfo{}))
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: row.ID, RequestID: "question", Payload: []byte(`{}`), NonBlocking: true, AgentSessionID: "thread",
			})
			question := requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, "question")
			priorMessages, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: row.ID})
			require.NoError(t, err)
			atCapture, deliver := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(deliver) })
			defer release()
			result := make(chan error, 1)
			fake := agenttest.NewRunningAgent(row.ID)
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (map[string]string, error) {
				return svc.Agents.StartAgentWith(ctx, opts, services, func(_ context.Context, opts agent.Options, destination agent.ProviderServices) (agent.Agent, error) {
					go func() {
						captured := destination.CaptureMessage(agent.MessageContent{
							Original: []byte(`{"text":"unverified output"}`), AgentSessionID: "thread",
						}, agent.SpanInfo{})
						close(atCapture)
						<-deliver
						var err error
						switch effect {
						case "message":
							err = destination.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, captured, agent.SpanInfo{})
						case "turn end":
							err = destination.PersistTurnEnd(captured, agent.SpanInfo{})
						case "notification":
							destination.PersistLeapMuxNotification(map[string]any{"type": "system", "text": "unverified notice"})
						case "control":
							err = destination.PublishControlRequest(agent.ControlRequest{RequestID: "foreign", Payload: []byte("{}"), NonBlocking: true})
						}
						result <- err
					}()
					testutil.Receive(t, atCapture, "candidate output capture")
					if effect != "no proof" {
						require.ErrorIs(t, opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "foreign"}), agent.ErrResumeUnverified)
					}
					return fake, nil
				})
			}
			_, err = svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
			require.ErrorIs(t, err, agent.ErrResumeUnverified)
			assert.True(t, fake.IsStopped())
			release()
			err = testutil.Receive(t, result, "held candidate effect")
			if effect == "message" || effect == "turn end" || effect == "control" {
				assert.ErrorIs(t, err, agent.ErrResumeUnverified)
			}
			after := requireAgentRow(t, svc, row.ID)
			assert.Equal(t, row.AgentSessionID, after.AgentSessionID)
			assert.Equal(t, question, requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, "question"))
			messages, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: row.ID})
			require.NoError(t, err)
			assert.Equal(t, priorMessages, messages)
			_, present, err := svc.Output.LookupControlRequest(t.Context(), row.ID, "foreign")
			require.NoError(t, err)
			assert.False(t, present)
		})
	}
}

type restartOutputReadFault struct{ db.DBTX }

func (q restartOutputReadFault) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.HasPrefix(query, "-- name: GetRootAgentSessionID :one") {
		return q.DBTX.QueryRowContext(ctx, "SELECT * FROM missing_root_identity")
	}
	return q.DBTX.QueryRowContext(ctx, query, args...)
}

func requireRestartStoreDiagnostic(t *testing.T, svc *Service, d testRPCDispatcher, id, want string) {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id}, w)
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.Internal, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	assert.Equal(t, want, w.errors[0].message)
	assert.Equal(t, want, requireAgentRow(t, svc, id).StartupError)
}

func TestRestartAgentOutputAllocationStoreFault(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "root-read", "thread")
	svc.Output.queries = db.New(restartOutputReadFault{svc.DB})
	requireRestartStoreDiagnostic(t, svc, d, row.ID, "the Worker could not read the saved session")
	assert.Equal(t, row.AgentSessionID, requireAgentRow(t, svc, row.ID).AgentSessionID)
	assert.Zero(t, starts.count())
}

func TestRestartAgentContinuityRollsBackFailedIdentityWrite(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id, native = "identity-write", "native"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: id, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, PendingResumeSessionID: native,
	}))
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER refuse_saved_identity BEFORE UPDATE OF agent_session_id ON agents
		WHEN NEW.agent_session_id = 'native' BEGIN SELECT RAISE(ABORT, 'identity write rejected'); END;`)
	require.NoError(t, err)
	_, err = svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
	require.ErrorContains(t, err, "identity write rejected")
	requireRestartStoreDiagnostic(t, svc, d, id, "the Worker could not save the verified session")
	root := requireRootOutputSink(t, svc.Output, id)
	assert.Empty(t, root.currentMessageSessionFact().id)
	assert.False(t, root.resumeOutput.OutputAdmitted())
	assert.Zero(t, starts.count())
	row := requireAgentRow(t, svc, id)
	assert.Empty(t, row.AgentSessionID)
	assert.Equal(t, native, row.PendingResumeSessionID)
	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER refuse_saved_identity")
	require.NoError(t, err)
	require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted().GetActiveStatus())
	assert.Equal(t, native, requireAgentRow(t, svc, id).AgentSessionID)
	assert.Equal(t, []string{native}, starts.launches())
}

type deferredRestartProbe struct {
	*presetCatalogAgent
	prepare func()
	raw     chan string
}

func (p *deferredRestartProbe) PrepareInputProcess() error {
	p.prepare()
	return nil
}

func (*deferredRestartProbe) InputProcessRecoveryRequired() bool { return false }

func (p *deferredRestartProbe) SendRawInput(input agent.RawInput) error {
	p.raw <- string(input.Data)
	return nil
}

func TestRestartAgentDeferredSettingsSurfaces(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("settlement failure=%t", fail), func(t *testing.T) {
			t.Parallel()
			svc, d, _ := newInputRecoveryFixture(t, nil)
			const id, native = "delayed-settings", "claude-history"
			const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
			options := OptionMap{agent.OptionIDPermissionMode: "default", agent.OptionIDModel: "saved"}
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: id, WorkingDir: t.TempDir(), AgentProvider: provider, Options: marshalOptions(options),
			}))
			require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: id, AgentSessionID: native}))
			optionGroups := func(model, mode string) []*leapmuxv1.AvailableOptionGroup {
				return []*leapmuxv1.AvailableOptionGroup{
					{Id: agent.OptionIDModel, CurrentValue: model, Options: []*leapmuxv1.AvailableOption{{Id: model, Name: model}}},
					{Id: agent.OptionIDPermissionMode, CurrentValue: mode},
				}
			}
			groups, err := marshalOptionGroups(optionGroups("saved", "default"))
			require.NoError(t, err)
			require.NoError(t, svc.Queries.SetAgentOptionGroups(t.Context(), db.SetAgentOptionGroupsParams{ID: id, OptionGroups: groups}))
			pending := sql.NullInt64{Int64: int64(agent.PermissionPresetBypass), Valid: true}
			_, err = writeAgentOptionsAndPendingPreset(t.Context(), svc.Queries, requireAgentRow(t, svc, id), pending, options)
			require.NoError(t, err)
			row := requireAgentRow(t, svc, id)
			require.Equal(t, pending, row.PendingPermissionPreset)

			preparing, prepared := make(chan struct{}), make(chan struct{})
			settling, settled := make(chan struct{}), make(chan struct{})
			releasePreparation := sync.OnceFunc(func() { close(prepared) })
			releaseSettings := sync.OnceFunc(func() { close(settled) })
			defer releasePreparation()
			defer releaseSettings()
			probe := &deferredRestartProbe{
				presetCatalogAgent: &presetCatalogAgent{RunningAgent: agenttest.NewRunningAgent(id), groups: optionGroups("replacement", "bypassPermissions")},
				prepare:            func() { close(preparing); <-prepared },
				raw:                make(chan string, 2),
			}
			var proof *agent.ResumeOutput
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				confirmed, err := svc.Agents.StartAgentWith(ctx, opts, sink, func(ctx context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
					proof = opts.ResumeOutput
					proof.AwaitFirstInput()
					root := requireRootOutputSink(t, svc.Output, id)
					proof.OnDeferredSettings(func(confirmed map[string]string, catalog []*leapmuxv1.AvailableOptionGroup) error {
						close(settling)
						<-settled
						if fail {
							return assert.AnError
						}
						fact := root.currentMessageSessionFact()
						return svc.settleResumeSettings(ctx, nativeSessionSource{sink: root, publisher: root, session: fact, publisherSession: fact},
							row, confirmed, catalog)
					})
					go func() {
						select {
						case <-ctx.Done():
						case <-t.Context().Done():
						}
						probe.Stop()
					}()
					return probe, nil
				})
				if err == nil && !fail {
					err = proof.Confirm(agent.ResumeProof{ExpectedID: native, ObservedID: native})
					testutil.Receive(t, settling, "settlement elected before startup reads the result")
				}
				return confirmed, err
			}
			const rawUser = `{"type":"user","message":{"role":"user","content":"raw"}}`
			const rawPermission = `{"type":"control_request","request_id":"mode","request":{"subtype":"set_permission_mode","mode":"plan"}}`
			assertRefuses := func(t *testing.T) {
				t.Helper()
				for _, raw := range []string{rawUser, rawPermission, `{"type":"user","request":{"subtype":"interrupt"}}`} {
					w := newTestWriter()
					dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{AgentId: id, Content: raw}, w)
					require.Len(t, w.errors, 1)
				}
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
					AgentId: id, Settings: &leapmuxv1.AgentSettings{Options: map[string]string{agent.OptionIDPermissionMode: "plan"}},
				}, w)
				require.Len(t, w.errors, 1)
				unchanged := requireAgentRow(t, svc, id)
				assert.Equal(t, row.Options, unchanged.Options)
				assert.Equal(t, pending, unchanged.PendingPermissionPreset)
				assert.Empty(t, probe.raw)
				messages, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: id})
				require.NoError(t, err)
				assert.Empty(t, messages)
			}
			assertCatalog := func(t *testing.T, model string) {
				t.Helper()
				current := requireAgentRow(t, svc, id)
				status := svc.buildAgentActiveStatus(&current, nil)
				assert.Equal(t, model, optionids.CurrentValue(status.GetOptionGroups(), agent.OptionIDModel))
				info := listAgentInfo(t, d, id)
				assert.Equal(t, model, optionids.CurrentValue(info.GetOptionGroups(), agent.OptionIDModel))
				private := svc.agentStateLevelWithFacts(t.Context(), &current, agentLevelInputs{}, nil)
				assert.Equal(t, model, private.GetOptionValues()[agent.OptionIDModel])
				w := newTestWriter()
				svc.replayAgentCatchUp(newReplaySink(w, 1, nil, nil), &leapmuxv1.WatchAgentEntry{AgentId: id}, current)
				var replayed string
				for _, response := range w.streamsSnapshot() {
					var evt leapmuxv1.WatchEventsResponse
					require.NoError(t, proto.Unmarshal(response.GetPayload(), &evt))
					if changed := evt.GetAgentEvent().GetOptionGroupsChanged(); changed != nil {
						replayed = optionids.CurrentValue(changed.GetOptionGroups(), agent.OptionIDModel)
					}
				}
				assert.Equal(t, model, replayed)
			}
			reply := make(chan *leapmuxv1.RestartAgentResponse, 1)
			errs := make(chan error, 1)
			go func() {
				r, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
				errs <- err
				reply <- r
			}()
			select {
			case <-preparing:
			case err := <-errs:
				t.Fatalf("the restart ended before preparation: %v", err)
			case <-testutil.DeadlineContext(t).Done():
				t.Fatal("the replacement did not begin preparation")
			}
			assertRefuses(t)
			assertCatalog(t, "saved")
			releasePreparation()
			require.NoError(t, testutil.Receive(t, errs, "restart response"))
			assert.True(t, testutil.Receive(t, reply, "readiness without proof").GetRestarted().GetIdentityPending())
			assertRefuses(t)
			assertCatalog(t, "saved")
			if fail {
				require.NoError(t, proof.Confirm(agent.ResumeProof{ExpectedID: native, ObservedID: native}))
				testutil.Receive(t, settling, "post-proof settings settlement")
			}
			assertRefuses(t)
			assertCatalog(t, "saved")
			const interrupt = `{"type":"control_request","request_id":"stop","request":{"subtype":"interrupt"}}`
			stop := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{AgentId: id, Content: interrupt}, stop)
			require.Empty(t, stop.errors)
			assert.Equal(t, interrupt, testutil.Receive(t, probe.raw, "raw interrupt"))
			queue, err := svc.InputQueue.Snapshot(t.Context(), id)
			require.NoError(t, err)
			assert.True(t, queue.Paused)
			releaseSettings()
			testutil.Receive(t, proof.Settled(), "completed settings settlement")
			if fail {
				svc.Agents.StopAndWaitAgent(id)
				assert.Equal(t, pending, requireAgentRow(t, svc, id).PendingPermissionPreset)
				assertCatalog(t, "saved")
				return
			}
			assertCatalog(t, "replacement")
			assert.False(t, requireAgentRow(t, svc, id).PendingPermissionPreset.Valid)
			for _, raw := range []string{rawUser, rawPermission} {
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{AgentId: id, Content: raw}, w)
				require.Empty(t, w.errors)
				assert.Equal(t, raw, testutil.Receive(t, probe.raw, "admitted raw input"))
			}
			assert.Equal(t, "plan", parseOptions(requireAgentRow(t, svc, id).Options)[agent.OptionIDPermissionMode])
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
				AgentId: id, Settings: &leapmuxv1.AgentSettings{Options: map[string]string{agent.OptionIDPermissionMode: "default"}},
			}, w)
			require.Empty(t, w.errors)
			assert.Equal(t, "default", parseOptions(requireAgentRow(t, svc, id).Options)[agent.OptionIDPermissionMode])
		})
	}
}

func TestRestartAgentContinuityKeepsVerifiedRetryLifetime(t *testing.T) {
	t.Parallel()
	svc, _ := newInputRecoveryService(t, nil)
	const id, native = "zcode", "restored"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: id, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: id, AgentSessionID: native}))
	var verified *nativeSessionFact
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, destination agent.ProviderServices) (agent.Agent, error) {
			root := requireRootOutputSink(t, svc.Output, id)
			verified = root.currentMessageSessionFact()
			require.NoError(t, opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: native, ObservedID: native}))
			destination.BroadcastSessionInfo(map[string]any{
				contracts.SessionInfoKeyModelAPIRetry: map[string]any{"phase": "waiting", "attempt": 2, "max_attempts": 5},
			})
			return agenttest.NewRunningAgent(id), nil
		})
	}
	_, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
	require.NoError(t, err)
	root := requireRootOutputSink(t, svc.Output, id)
	assert.Same(t, verified, root.currentMessageSessionFact())
	events := svc.Output.SessionInfoReplayEvents(id)
	require.NotEmpty(t, events)
	assert.NotEmpty(t, replayedSessionInfo(t, events[0])[contracts.SessionInfoKeyModelAPIRetry])
}

type uncertainResumeInput struct {
	*agenttest.RunningAgent
	proof *agent.ResumeOutput
	sent  chan string
}

func (p *uncertainResumeInput) SendInput(input agent.Input) (agent.NativeInputReceipt, error) {
	text := input.Text
	p.sent <- text
	<-p.proof.Done()
	return agent.NativeInputReceipt{}, agent.ErrDeliveryUncertain
}

func (p *uncertainResumeInput) SendInputForSession(_ string, input agent.Input) (agent.NativeInputReceipt, error) {
	return p.SendInput(agent.Input{Text: input.Text, Attachments: input.Attachments})
}

func TestRestartAgentContinuityDoesNotReplayUncertainFirstInput(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "uncertain-first", "thread")
	nextStart := svc.startAgentFn
	var process *uncertainResumeInput
	exits := make(chan agent.ProcessExit, 2)
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		svc.HandleAgentProcessExit(exit)
		exits <- exit
	})
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
			process = &uncertainResumeInput{RunningAgent: agenttest.NewRunningAgent(row.ID), proof: opts.ResumeOutput, sent: make(chan string, 2)}
			process.proof.AwaitFirstInput()
			return process, nil
		})
	}
	require.True(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetIdentityPending())
	root := requireRootOutputSink(t, svc.Output, row.ID)
	enqueue := func(id, text string) {
		t.Helper()
		_, err := svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{ID: id, AgentID: row.ID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: text})
		require.NoError(t, err)
	}
	uncertainty := make(chan struct{})
	var observable sync.Once
	watcher := &turnAdmissionWatchingWriter{testResponseWriter: &testResponseWriter{channelID: "uncertain-delivery"}}
	watcher.onEvent = func(event *leapmuxv1.AgentEvent) {
		items := event.GetInputQueueChanged().GetSnapshot().GetItems()
		if len(items) == 2 && items[0].GetState() == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN {
			observable.Do(func() { close(uncertainty) })
		}
	}
	registerAgentWatch(svc, watcher.channelID, row.ID, watcher)
	enqueue("input-1", "send once")
	assert.Equal(t, "send once", testutil.Receive(t, process.sent, "first dispatch"))
	enqueue("input-2", "remain queued")
	require.ErrorIs(t, process.proof.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "foreign"}), agent.ErrResumeUnverified)
	// The first send resumes only to report uncertainty. A second input must not
	// cross the durable pause installed by that outcome or by process cleanup.
	testutil.Receive(t, uncertainty, "published uncertain input")
	assert.Empty(t, process.sent)
	require.True(t, svc.Agents.StopAndWaitAgent(row.ID))
	exit := testutil.Receive(t, exits, "original process exit callback")
	assert.Equal(t, agent.NewProviderServices(root), exit.Output)
	assert.Same(t, process.proof, exit.ResumeOutput)
	require.Equal(t, "thread", requireAgentRow(t, svc, row.ID).AgentSessionID)

	// A reconnect gets the queue state from the ordinary catch-up stream.
	w := newTestWriter()
	svc.replayAgentCatchUp(newReplaySink(w, 2, nil, nil), &leapmuxv1.WatchAgentEntry{
		AgentId: row.ID, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST,
	}, requireAgentRow(t, svc, row.ID))
	var queue *leapmuxv1.AgentInputQueueSnapshot
	for _, stream := range w.streamsSnapshot() {
		var evt leapmuxv1.WatchEventsResponse
		require.NoError(t, proto.Unmarshal(stream.GetPayload(), &evt))
		if changed := evt.GetAgentEvent().GetInputQueueChanged(); changed != nil {
			queue = changed.GetSnapshot()
		}
	}
	require.Len(t, queue.GetItems(), 2)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, queue.GetItems()[0].GetState())
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, queue.GetItems()[1].GetState())

	svc.startAgentFn = nextStart
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	after, err := svc.InputQueue.Snapshot(t.Context(), row.ID)
	require.NoError(t, err)
	require.Len(t, after.Items, 2)
	assert.True(t, after.Paused)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, after.Items[0].State)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, after.Items[1].State)
	sent, _ := starts.fake(0).sent()
	assert.Empty(t, sent)
}

func TestRestartAgentContinuityRetiresObsoleteDecisions(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"restart before proof", "restart after rejection", "close before proof"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := manualRestartFixture(t)
			row := seedRecoveryAgent(t, svc, "old-decision", "thread")
			nextStart := svc.startAgentFn
			exits := make(chan agent.ProcessExit, 2)
			svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
				svc.HandleAgentProcessExit(exit)
				exits <- exit
			})
			var original *agent.ResumeOutput
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
					original = opts.ResumeOutput
					original.AwaitFirstInput()
					return agenttest.NewRunningAgent(row.ID), nil
				})
			}
			require.True(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetIdentityPending())
			oldRoot := requireRootOutputSink(t, svc.Output, row.ID)
			if operation == "close before proof" {
				closeTabAndWait(t, svc, d, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(row.ID)})
				require.ErrorIs(t, original.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "thread"}), agent.ErrResumeUnverified)
				closed := requireAgentRow(t, svc, row.ID)
				assert.True(t, closed.ClosedAt.Valid)
				assert.Empty(t, closed.StartupError)
			} else {
				if operation == "restart after rejection" {
					require.ErrorIs(t, original.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "foreign"}), agent.ErrResumeUnverified)
				}
				svc.startAgentFn = nextStart
				require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
				assert.NotSame(t, oldRoot, requireRootOutputSink(t, svc.Output, row.ID))
				require.ErrorIs(t, original.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "thread"}), agent.ErrResumeUnverified)
			}
			exit := testutil.Receive(t, exits, "the old registration's exit")
			assert.Same(t, original, exit.ResumeOutput)
			assert.Equal(t, agent.NewProviderServices(oldRoot), exit.Output)
			// An obsolete verdict must preserve a later registration's success.
			svc.finishRejectedResume(exit)
			after := requireAgentRow(t, svc, row.ID)
			assert.Equal(t, "thread", after.AgentSessionID)
			assert.Empty(t, after.StartupError)
		})
	}
}

type heldRawPermissionRecorder struct {
	rawPermissionRecorder
	writing, written chan struct{}
}

func (p heldRawPermissionRecorder) SendRawInput(input agent.RawInput) error {
	close(p.writing)
	<-p.written
	return p.rawPermissionRecorder.SendRawInput(input)
}

func TestSendAgentRawMessage_HoldsPermissionAdmissionThroughDelivery(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	const id = "raw-permission"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: id, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	old := heldRawPermissionRecorder{
		raw: make(chan string, 1), writing: make(chan struct{}), written: make(chan struct{}),
	}
	release := sync.OnceFunc(func() { close(old.written) })
	defer release()
	svc.Agents.PutAgentForTest(id, old)
	const frame = `{"type":"control_request","request_id":"mode","request":{"subtype":"set_permission_mode","mode":"plan"}}`
	writer := newTestWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
			AgentId: id, Content: frame,
		}, writer)
	}()
	testutil.Receive(t, old.writing, "permission delivery")
	if unlock, admitted := svc.Agents.TryLockAgent(id); admitted {
		unlock()
		t.Fatal("another registration can start before this mode delivery ends")
	}
	assert.Equal(t, "plan", parseOptions(requireAgentRow(t, svc, id).Options)[agent.OptionIDPermissionMode])
	release()
	testutil.Receive(t, done, "completed admission")
	require.Empty(t, writer.errors)
	replacement := rawPermissionRecorder{raw: make(chan string, 1)}
	unlock := svc.Agents.LockAgent(id)
	svc.Agents.PutAgentForTest(id, replacement)
	unlock()
	assert.Equal(t, frame, testutil.Receive(t, old.raw, "matched predecessor frame"))
	assert.Empty(t, replacement.raw)
}

func TestRestartAgentContinuityInstallsVerifiedMovedHandle(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id, native = "file-resume", "saved"
	work := t.TempDir()
	original := filepath.Join(work, "original.jsonl")
	moved := filepath.Join(work, "moved.jsonl")
	require.NoError(t, os.WriteFile(original, []byte(`{"type":"session","id":"saved"}`), 0600))
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: id, WorkingDir: work, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: id, AgentSessionID: native}))
	require.NoError(t, svc.Queries.UpdateAgentSessionHandle(t.Context(), db.UpdateAgentSessionHandleParams{ID: id, ResumeHandle: original}))
	before := requireAgentRow(t, svc, id)
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(ctx context.Context, opts agent.Options, destination agent.ProviderServices) (agent.Agent, error) {
			assert.Equal(t, original, opts.Session.ResumeID())
			require.NoError(t, os.Rename(original, moved))
			require.NoError(t, opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: native, ObservedID: native, VerifiedHandle: moved}))
			return starts.start(ctx, opts, destination)
		})
	}
	require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted().GetActiveStatus())
	after := requireAgentRow(t, svc, id)
	assert.Equal(t, native, after.AgentSessionID)
	assert.Equal(t, moved, after.ResumeHandle)
	assert.Equal(t, before.SessionStartSeq, after.SessionStartSeq)
	assert.Equal(t, []string{original}, starts.launches())
}

func TestRestartAgentContinuityLaunchesFreshOrResumesCompletedFork(t *testing.T) {
	t.Parallel()
	for _, forked := range []bool{false, true} {
		t.Run(fmt.Sprintf("completed fork=%t", forked), func(t *testing.T) {
			t.Parallel()
			svc, d, starts := manualRestartFixture(t)
			const id, source = "root", "source"
			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
			native, forkedFrom := "", ""
			if forked {
				native, forkedFrom = "forked-thread", source
				seedRecoveryAgent(t, svc, source, "source-thread")
			}
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: id, WorkingDir: t.TempDir(), AgentProvider: provider, ForkedFromAgentID: forkedFrom,
			}))
			if forked {
				require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: id, AgentSessionID: native}))
			}
			start := svc.startAgentFn
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				assert.False(t, opts.Session.IsFork(), "the finished fork must never launch another fork")
				assert.Equal(t, native, opts.Session.ResumeID())
				assert.Equal(t, forked, opts.ResumeOutput != nil)
				return start(ctx, opts, sink)
			}
			require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted().GetActiveStatus())
			assert.Equal(t, []string{native}, starts.launches())
			assert.Equal(t, forkedFrom, requireAgentRow(t, svc, id).ForkedFromAgentID)
		})
	}
}

type abandonedResumeAgent struct {
	*agenttest.RunningAgent
	confirm func()
}

func (p *abandonedResumeAgent) Stop() {
	p.confirm()
	p.RunningAgent.Stop()
}

func TestRestartAgentSealsCandidateBeforeFailedPresetCleanup(t *testing.T) {
	t.Parallel()
	svc, _, _ := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "rejected-preset-candidate", "thread")
	root := newTestRootOutputSink(t, svc.Output, row.ID, row.AgentProvider)
	commits := 0
	var proof *agent.ResumeOutput
	proof = agent.NewResumeOutput("thread", "thread", func(agent.ResumeProof) error {
		return proof.CommitIfPending(func() error { commits++; return nil })
	}, nil)
	var lateProofErr error
	provider := &abandonedResumeAgent{
		RunningAgent: agenttest.NewRunningAgent(row.ID),
		confirm: func() {
			lateProofErr = proof.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "thread"})
		},
	}
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{
		AgentID: row.ID, WorkingDir: row.WorkingDir, ResumeOutput: proof,
		Options:                  OptionMap{agent.OptionIDPermissionMode: "required"},
		RequiredPermissionPreset: &leapmuxv1.PermissionPreset{Options: map[string]string{agent.OptionIDPermissionMode: "required"}},
	}, agent.NewProviderServices(root), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
		proof.AwaitFirstInput()
		return provider, nil
	})
	require.ErrorIs(t, err, agent.ErrPermissionPresetUnavailable)
	assert.Error(t, lateProofErr)
	assert.Zero(t, commits)
	assert.False(t, proof.OutputAdmitted())
}

func TestRestartAgentOrdersRawInterruptBookkeeping(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t, retentionDatabase(t))
	row := seedRecoveryAgent(t, svc, "raw-stop-restart", "thread")
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	writing, settle := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(settle) })
	defer release()
	var held atomic.Bool
	useRestartSQLiteConnections(t, svc, func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, table, column, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthUpdate && table == "agent_input_queue_state" && column == "pause_reason" && held.CompareAndSwap(false, true) {
				close(writing)
				<-settle
			}
			return sqlite.AuthorizerOK
		})
	})
	raw := newTestWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
			AgentId: row.ID,
			Content: `{"method":"turn/interrupt","id":1,"params":{"threadId":"thread","turnId":"turn"}}`,
		}, raw)
	}()
	testutil.Receive(t, writing, "the raw interrupt pauses its queue")
	unlock, available := svc.Agents.TryLockAgent(row.ID)
	if available {
		unlock()
		release()
		testutil.Receive(t, done, "raw interrupt completion")
		t.Fatal("restart can take lifecycle ownership during an admitted raw interrupt's bookkeeping")
	}
	w := newTestWriter()
	refused := make(chan struct{})
	go func() {
		defer close(refused)
		dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	}()
	testutil.Receive(t, refused, "restart refusal during raw interrupt bookkeeping")
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	release()
	testutil.Receive(t, done, "raw interrupt completion")
	require.Empty(t, raw.errors)
	require.Len(t, raw.responses, 1)
	messages, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: row.ID})
	require.NoError(t, err)
	require.Len(t, messages, 1)
	svc.Output.WaitActivityRefreshes()
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	assert.Equal(t, 2, starts.count())
}

func TestRestartAgentRejectsRetiredPermissionPublisher(t *testing.T) {
	t.Parallel()
	svc, d, _ := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "retired-permission", "thread")
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	old := requireRootOutputSink(t, svc.Output, row.ID)
	watcher := newTestWriter()
	registerAgentWatch(svc, testChannelID, row.ID, watcher)
	private := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	started, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	var held atomic.Bool
	svc.Output.queries = db.New(&restartAgentRowRead{DBTX: svc.DB, beforeRead: func() {
		if held.CompareAndSwap(false, true) {
			close(started)
			<-resume
		}
	}})
	done := make(chan struct{})
	go func() { defer close(done); old.UpdatePermissionMode("untrusted") }()
	testutil.Receive(t, started, "the old permission callback reads its row")
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	replacement := requireRootOutputSink(t, svc.Output, row.ID)
	require.NotSame(t, old, replacement)
	const mode = "never"
	replacement.UpdatePermissionMode(mode)
	changes := agentOptionGroupChanges(watcher, row.ID)
	require.NotEmpty(t, changes)
	assert.Equal(t, mode, optionids.CurrentValue(changes[len(changes)-1].GetOptionGroups(), agent.OptionIDPermissionMode))
	testutil.RequireEventually(t, func() bool {
		for _, event := range private.snapshot() {
			state := event.GetStateUpdate().GetAgentState()
			if state.GetAgentId() == row.ID && state.GetOptionValues()[agent.OptionIDPermissionMode] == mode {
				return true
			}
		}
		return false
	}, "private stream reports the replacement mode")
	release()
	testutil.Receive(t, done, "completion of the retired permission callback")
	assert.Equal(t, mode, parseOptions(requireAgentRow(t, svc, row.ID).Options)[agent.OptionIDPermissionMode])
	assert.Len(t, agentOptionGroupChanges(watcher, row.ID), len(changes))
	for _, event := range private.snapshot() {
		assert.NotEqual(t, "untrusted", event.GetStateUpdate().GetAgentState().GetOptionValues()[agent.OptionIDPermissionMode])
	}
}
