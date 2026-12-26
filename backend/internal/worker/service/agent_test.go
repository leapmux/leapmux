package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// retryingStub is a running agent with the turn-retry route. It records the
// offer that the manager passes and closes started when the retry's Start
// runs.
type retryingStub struct {
	agenttest.IdleAgent
	turnID  string
	model   string
	started chan struct{}
}

func (s *retryingStub) BeginTurnRetry(turnID, model string) (agent.TurnRetry, error) {
	s.turnID, s.model = turnID, model
	return retryingStubRetry{started: s.started}, nil
}

// retryingStubRetry is the accepted retry of retryingStub.
type retryingStubRetry struct {
	started chan struct{}
}

func (r retryingStubRetry) Replace() error { return nil }
func (r retryingStubRetry) Start() error {
	close(r.started)
	return nil
}
func (r retryingStubRetry) Abandon(error) {}

// RetryAgentTurn refuses a subagent: its turn belongs to the root agent.
func TestRetryAgentTurnRefusesASubagent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "root-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID: "child-1", ParentAgentID: sql.NullString{String: "root-1", Valid: true},
		SpawnSpanID: "spawn-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, &leapmuxv1.RetryAgentTurnRequest{
		AgentId: "child-1", TurnId: "turn-1", Model: "gpt-6-luna",
	}, writer)
	rejections := writer.rejections()
	require.Len(t, rejections, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), rejections[0].code)
}

// A retry for a turn or model the agent no longer offers is a refused
// precondition, not an internal failure.
func TestRetryAgentTurnMapsAnUnavailableOffer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "root-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	// A running provider with no turn-retry route.
	svc.Agents.PutAgentForTest("root-1", struct{ agenttest.IdleAgent }{})

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, &leapmuxv1.RetryAgentTurnRequest{
		AgentId: "root-1", TurnId: "turn-1", Model: "gpt-6-luna",
	}, writer)
	rejections := writer.rejections()
	require.Len(t, rejections, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), rejections[0].code)
	assert.Contains(t, rejections[0].message, "the agent no longer offers this retry")
}

// The request states the offered turn and model. An empty field is refused
// before anything runs.
func TestRetryAgentTurnValidatesTheOfferedTurnAndModel(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "root-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	for _, req := range []*leapmuxv1.RetryAgentTurnRequest{
		{AgentId: "root-1", TurnId: "", Model: "gpt-6-luna"},
		{AgentId: "root-1", TurnId: "turn-1", Model: ""},
		{AgentId: "root-1", TurnId: "  ", Model: "gpt-6-luna"},
		{AgentId: "root-1", TurnId: "turn-1", Model: "  "},
	} {
		writer := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, req, writer)
		rejections := writer.rejections()
		require.Len(t, rejections, 1)
		assert.Equal(t, int32(codes.InvalidArgument), rejections[0].code)
	}
}

// A store failure must remain distinct from an absent agent.
func TestRetryAgentTurnMapsAStoreFaultToInternal(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "root-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	svc.getAgentByIDFn = func(context.Context, string) (db.Agent, error) {
		return db.Agent{}, errors.New("store unavailable")
	}
	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, &leapmuxv1.RetryAgentTurnRequest{
		AgentId: "root-1", TurnId: "turn-1", Model: "gpt-6-luna",
	}, writer)
	rejections := writer.rejections()
	require.Len(t, rejections, 1)
	assert.Equal(t, int32(codes.Internal), rejections[0].code)
}

// RetryAgentTurn refuses an absent agent or a stored agent with no running process.
func TestRetryAgentTurnMapsAMissingAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "root-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	for _, test := range []struct {
		name    string
		agentID string
	}{
		{"an id this worker never held", "no-such-agent"},
		{"a stored agent with no running provider", "root-1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			writer := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, &leapmuxv1.RetryAgentTurnRequest{
				AgentId: test.agentID, TurnId: "turn-1", Model: "gpt-6-luna",
			}, writer)
			rejections := writer.rejections()
			require.Len(t, rejections, 1)
			assert.Equal(t, int32(codes.NotFound), rejections[0].code)
		})
	}
}

// The happy path: the handler sends the offered turn and model to the running
// provider and answers the empty success response. Both values arrive trimmed,
// so a padded field cannot miss the offer that identifies them. The response
// states the acceptance: the retry's phases run after it, in their own
// goroutine.
func TestRetryAgentTurnRunsTheOfferedRetry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "root-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	stub := &retryingStub{started: make(chan struct{})}
	svc.Agents.PutAgentForTest("root-1", stub)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, &leapmuxv1.RetryAgentTurnRequest{
		AgentId: "root-1", TurnId: " turn-1 ", Model: " gpt-6-luna ",
	}, writer)
	assert.Empty(t, writer.rejections())
	require.Len(t, writer.responses, 1)
	assert.Equal(t, "turn-1", stub.turnID, "the offered turn is sent trimmed")
	assert.Equal(t, "gpt-6-luna", stub.model, "the offered model is sent trimmed")
	select {
	case <-stub.started:
	case <-time.After(30 * time.Second):
		t.Fatal("the accepted retry never started its turn")
	}
}

// Each caller of restartAgentPreservingSession states its OWN action, whole.
//
// The parameter used to be a bare sentence FRAGMENT interpolated into four frames.
// It read correctly in some and not in others: "failed to finish input queue a forced
// stop" for both callers, "failed to restart agent after an agent settings restart"
// circularly, and the one notification no frame reached told a reader who pressed Stop
// that the agent had failed to RESTART.
func TestRestartMessagesStateTheirOwnCallersAction(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		messages restartMessages
		// word is what every sentence of this caller must state, so a message
		// copied from the other caller fails here.
		word string
	}{
		{name: "settings", messages: settingsRestartMessages, word: "settings"},
		{name: "forced stop", messages: forcedStopMessages, word: "force"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for label, sentence := range map[string]string{
				"pauseFailedLog":      tc.messages.pauseFailedLog,
				"finishFailedLog":     tc.messages.finishFailedLog,
				"restartFailedLog":    tc.messages.restartFailedLog,
				"pauseFailedNotice":   tc.messages.pauseFailedNotice,
				"restartFailedNotice": tc.messages.restartFailedNotice,
			} {
				assert.NotEmptyf(t, sentence, "%s must be stated", label)
				assert.Containsf(t, strings.ToLower(sentence), tc.word,
					"%s must state this caller's own action, not the other caller's", label)
			}
			// A notice is concatenated with the error text, so it has to end where
			// that text begins.
			for _, notice := range []string{tc.messages.pauseFailedNotice, tc.messages.restartFailedNotice} {
				assert.True(t, strings.HasSuffix(notice, ": "),
					"a notice ends where the error text begins: %q", notice)
			}
		})
	}
	assert.NotEqual(t, settingsRestartMessages, forcedStopMessages)
}

func TestOption1b_AgentStateLevelTriggersAndClientMetaValidation(t *testing.T) {
	t.Parallel()

	t.Run("stopped UpdateAgentSettings sets and clears pending_permission_preset", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		createOfflineAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, map[string]string{
			agent.OptionIDModel: "gpt-5.5",
		})
		rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

		beforeSet := len(rec.snapshot())
		w := &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
			AgentId:  "agent-1",
			Settings: &leapmuxv1.AgentSettings{PermissionPreset: agent.PermissionPresetBypass},
		}, w)
		require.Empty(t, w.errors)

		require.Eventually(t, func() bool {
			for _, evt := range rec.snapshot()[beforeSet:] {
				if st := evt.GetStateUpdate().GetAgentState(); st != nil &&
					st.GetAgentId() == "agent-1" &&
					st.GetPendingPermissionPreset() == agent.PermissionPresetBypass {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond, "setting pending_permission_preset on stopped agent must publish AgentStateLevel")

		beforeClear := len(rec.snapshot())
		w = &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
			AgentId: "agent-1",
			Settings: &leapmuxv1.AgentSettings{
				Options: map[string]string{agent.OptionIDPermissionMode: codex.ModeAskForApproval},
			},
		}, w)
		require.Empty(t, w.errors)

		require.Eventually(t, func() bool {
			for _, evt := range rec.snapshot()[beforeClear:] {
				if st := evt.GetStateUpdate().GetAgentState(); st != nil &&
					st.GetAgentId() == "agent-1" &&
					st.GetPendingPermissionPreset() == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond, "clearing pending_permission_preset on stopped agent must publish AgentStateLevel")
	})

	t.Run("live UpdateAgentSettings and CommitPendingPermissionPreset publish AgentStateLevel", func(t *testing.T) {
		t.Parallel()
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		svc, d, _ := setupTestService(t)
		defer drainAllInFlight(svc)
		createOfflineAgent(t, svc, provider, OptionMap{
			agent.OptionIDPermissionMode:           codex.ModeAskForApproval,
			contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace,
		})

		// Set pending_permission_preset while stopped.
		w := &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
			AgentId:  "agent-1",
			Settings: &leapmuxv1.AgentSettings{PermissionPreset: agent.PermissionPresetBypass},
		}, w)
		require.Empty(t, w.errors)

		rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

		// CommitPendingPermissionPreset clears pending_permission_preset and publishes AgentStateLevel.
		row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
		require.NoError(t, err)
		opts := applyDBSettingsToAgentOptions(svc.Agents.Registry(), svc.baseAgentOptions(row.ID, row.WorkingDir, provider), &row)
		prepared, err := svc.preparePendingPermissionPreset(t.Context(), opts)
		require.NoError(t, err)
		require.NotNil(t, prepared.CommitPendingPermissionPreset)

		beforeCommit := len(rec.snapshot())
		require.NoError(t, prepared.CommitPendingPermissionPreset(t.Context()))
		require.Eventually(t, func() bool {
			for _, evt := range rec.snapshot()[beforeCommit:] {
				if st := evt.GetStateUpdate().GetAgentState(); st != nil &&
					st.GetAgentId() == "agent-1" &&
					st.GetPendingPermissionPreset() == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond, "CommitPendingPermissionPreset must publish AgentStateLevel with cleared preset")

		// Live UpdateAgentSettings clearing pending_permission_preset also publishes AgentStateLevel.
		_, err = svc.DB.ExecContext(t.Context(),
			`UPDATE agents SET pending_permission_preset = ? WHERE id = ?`,
			int64(agent.PermissionPresetBypass), "agent-1")
		require.NoError(t, err)

		sink := newTestRootOutputSink(t, svc.Output, "agent-1", provider)
		liveAgent := &presetCatalogAgent{
			RunningAgent: agenttest.NewRunningAgent("agent-1"),
			groups: []*leapmuxv1.AvailableOptionGroup{
				{Id: agent.OptionIDPermissionMode, CurrentValue: codex.ModeAskForApproval},
				{Id: contracts.CodexOptionPermissionProfile, CurrentValue: codex.ProfileWorkspace},
			},
		}
		_, err = svc.Agents.StartAgentWith(t.Context(), opts, sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			return liveAgent, nil
		})
		require.NoError(t, err)
		svc.updateAgentSettingsFn = func(string, OptionMap) agent.SettingsApplyResult {
			return agent.SettingsApplyResult{AppliedLive: true}
		}

		beforeLive := len(rec.snapshot())
		w = &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
			AgentId: "agent-1",
			Settings: &leapmuxv1.AgentSettings{
				Options: map[string]string{agent.OptionIDPermissionMode: codex.ModeAskForApproval},
			},
		}, w)
		require.Empty(t, w.errors)

		require.Eventually(t, func() bool {
			for _, evt := range rec.snapshot()[beforeLive:] {
				if st := evt.GetStateUpdate().GetAgentState(); st != nil &&
					st.GetAgentId() == "agent-1" &&
					st.GetPendingPermissionPreset() == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond, "live UpdateAgentSettings clearing pending_permission_preset must publish AgentStateLevel")
	})

	t.Run("AdvanceAgentReadPosition publishes AgentStateLevel", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		seedAgent(t, svc, "agent-read")
		_, err := svc.DB.ExecContext(t.Context(), `UPDATE agents SET message_seq_hwm = 20 WHERE id = ?`, "agent-read")
		require.NoError(t, err)
		rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

		before := len(rec.snapshot())
		w := &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerAgentServiceAdvanceAgentReadPositionProcedure, &leapmuxv1.AdvanceAgentReadPositionRequest{
			AgentId: "agent-read",
			Seq:     10,
		}, w)
		require.Empty(t, w.errors)

		require.Eventually(t, func() bool {
			for _, evt := range rec.snapshot()[before:] {
				if st := evt.GetStateUpdate().GetAgentState(); st != nil &&
					st.GetAgentId() == "agent-read" &&
					st.GetReadSeq() == 10 {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond, "AdvanceAgentReadPosition must publish AgentStateLevel with updated read_seq")
	})

	t.Run("RenameAgent RenameTerminal RenameWorker AnswerControl reject invalid client metadata", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		seedAgent(t, svc, "agent-meta")
		seedTerminal(t, svc, "term-meta")

		tooLongID := strings.Repeat("c", 256)
		nulID := "tab-1\x00worker-meta"
		overflowSeq := uint64(math.MaxInt64) + 1

		type badMeta struct {
			name      string
			clientID  string
			clientSeq uint64
		}
		metaCases := []badMeta{
			{"client_id > 255", tooLongID, 1},
			{"client_id with NUL", nulID, 1},
			{"client_seq > MaxInt64", "tab-1:worker-meta", overflowSeq},
		}

		for _, tc := range metaCases {
			w := &testResponseWriter{}
			dispatch(d, leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, &leapmuxv1.RenameAgentRequest{
				AgentId:   "agent-meta",
				Title:     "New Agent",
				ClientId:  tc.clientID,
				ClientSeq: tc.clientSeq,
			}, w)
			require.Lenf(t, w.errors, 1, "RenameAgent %s", tc.name)
			assert.Equalf(t, codeInvalidArgument, w.errors[0].code, "RenameAgent %s", tc.name)

			w = &testResponseWriter{}
			dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{
				TerminalId: "term-meta",
				Title:      "New Terminal",
				ClientId:   tc.clientID,
				ClientSeq:  tc.clientSeq,
			}, w)
			require.Lenf(t, w.errors, 1, "RenameTerminal %s", tc.name)
			assert.Equalf(t, codeInvalidArgument, w.errors[0].code, "RenameTerminal %s", tc.name)

			w = &testResponseWriter{}
			dispatch(d, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{
				Name:      "New Worker",
				ClientId:  tc.clientID,
				ClientSeq: tc.clientSeq,
			}, w)
			require.Lenf(t, w.errors, 1, "RenameWorker %s", tc.name)
			assert.Equalf(t, codeInvalidArgument, w.errors[0].code, "RenameWorker %s", tc.name)

			w = &testResponseWriter{}
			dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, &leapmuxv1.UpdateWorkerAppearanceRequest{
				Icon:      "lucide:rocket",
				Color:     leapmuxv1.WorkerColor_WORKER_COLOR_BLUE,
				ClientId:  tc.clientID,
				ClientSeq: tc.clientSeq,
			}, w)
			require.Lenf(t, w.errors, 1, "UpdateWorkerAppearance %s", tc.name)
			assert.Equalf(t, codeInvalidArgument, w.errors[0].code, "UpdateWorkerAppearance %s", tc.name)
		}

		for _, tc := range []struct {
			name     string
			clientID string
		}{
			{"client_id > 255", tooLongID},
			{"client_id with NUL", nulID},
		} {
			w := &testResponseWriter{}
			dispatch(d, leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure, &leapmuxv1.AnswerControlRequest{
				AgentId:        "agent-meta",
				RequestId:      "req-1",
				ClaimToken:     "claim-1",
				ClientId:       tc.clientID,
				NativeResponse: &leapmuxv1.NativeControlAnswer{Content: []byte(`{"ok":true}`)},
			}, w)
			require.Lenf(t, w.errors, 1, "AnswerControl %s", tc.name)
			assert.Equalf(t, codeInvalidArgument, w.errors[0].code, "AnswerControl %s", tc.name)
		}
	})
}
