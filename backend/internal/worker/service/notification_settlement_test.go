package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

type recordedSettlement struct {
	card  notify.Card
	state leapmuxv1.ControlResponseState
}

type recordingNotificationChannel struct {
	id      string
	sent    chan notify.Event
	settled chan recordedSettlement
}

func newRecordingNotificationChannel(id string) *recordingNotificationChannel {
	return &recordingNotificationChannel{
		id:      id,
		sent:    make(chan notify.Event, 16),
		settled: make(chan recordedSettlement, 16),
	}
}

func (c *recordingNotificationChannel) ID() string          { return c.id }
func (c *recordingNotificationChannel) AllowsActions() bool { return true }
func (c *recordingNotificationChannel) Accepts(notify.Event) bool {
	return true
}

func (c *recordingNotificationChannel) Send(ctx context.Context, event notify.Event, _ []notify.ActionButton) (notify.Card, error) {
	select {
	case c.sent <- event:
		return notify.Card{DestinationID: "dest-" + c.id, MessageID: "msg-" + event.Claim.RequestID}, nil
	case <-ctx.Done():
		return notify.Card{}, ctx.Err()
	}
}

func (c *recordingNotificationChannel) Settle(ctx context.Context, card notify.Card, state leapmuxv1.ControlResponseState) error {
	select {
	case c.settled <- recordedSettlement{card: card, state: state}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func setupNotificationSettlementService(t *testing.T) (*Service, *recordingNotificationChannel) {
	t.Helper()
	svc, _, _ := setupTestService(t)
	dispatcher := notify.NewDispatcher(t.Context(), svc.DB, svc.Clock, svc.WorkerID, svc.RegisteredBy)
	svc.Notifications = dispatcher
	t.Cleanup(dispatcher.Close)
	ch := newRecordingNotificationChannel("slack-1")
	t.Cleanup(dispatcher.Register(ch))
	return svc, ch
}

func approvePromptDecision(t *testing.T, prompt *leapmuxv1.ControlPrompt) *leapmuxv1.ControlDecision {
	t.Helper()
	decision, err := controlprompt.ApproveDecision(prompt)
	require.NoError(t, err)
	return decision
}

func TestNotificationSettlement_CompletedViaAppAndCLI(t *testing.T) {
	t.Parallel()
	svc, ch := setupNotificationSettlementService(t)
	const agentID = "agent-settle-complete"
	const requestID = "req-complete"
	const claimToken = "claim-complete"
	seedAgent(t, svc, agentID)
	payload := `{"type":"control_request","request_id":"req-complete","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, Payload: []byte(payload),
	})
	svc.publishAgentControls(t.Context(), agentID)

	promptEvent := testutil.Receive(t, ch.sent, "outbound prompt event")
	assert.Equal(t, notify.Prompt, promptEvent.Kind)
	assert.Equal(t, notify.Claim{AgentID: agentID, RequestID: requestID, Token: claimToken}, promptEvent.Claim)

	svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
	dbAgent, err := svc.getAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	resp, err := svc.answerControl(dbAgent, &leapmuxv1.AnswerControlRequest{
		AgentId:    agentID,
		RequestId:  requestID,
		ClaimToken: claimToken,
		ClientId:   "app-client-1",
		Decision:   approvePromptDecision(t, promptEvent.Prompt),
	})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())

	settled := testutil.Receive(t, ch.settled, "completed settlement")
	assert.Equal(t, notify.Card{DestinationID: "dest-slack-1", MessageID: "msg-req-complete"}, settled.card)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, settled.state)
	testutil.RequireEventually(t, func() bool {
		rows, readErr := svc.Queries.ListMessagingSentCards(t.Context(), db.ListMessagingSentCardsParams{
			AgentID: agentID, RequestID: requestID, ClaimToken: claimToken,
		})
		return readErr == nil && len(rows) == 0
	}, "completed settlement removes sent card row")
	assert.Empty(t, ch.settled)
}

func TestNotificationSettlement_GoneUncertain(t *testing.T) {
	t.Parallel()
	svc, ch := setupNotificationSettlementService(t)
	const agentID = "agent-settle-uncertain"
	const requestID = "req-uncertain"
	const claimToken = "claim-uncertain"
	seedAgent(t, svc, agentID)
	payload := `{"type":"control_request","request_id":"req-uncertain","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, Payload: []byte(payload),
	})
	svc.publishAgentControls(t.Context(), agentID)
	promptEvent := testutil.Receive(t, ch.sent, "outbound prompt event")

	svc.sendControlResponseFn = func(string, agent.RawInput) error {
		// Simulate the provider request disappearing during an uncertain write.
		svc.Output.controls.deleteObservedBlocking(agentID, requestID, claimToken, "", []byte(payload))
		return agent.ErrDeliveryUncertain
	}
	dbAgent, err := svc.getAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	resp, err := svc.answerControl(dbAgent, &leapmuxv1.AnswerControlRequest{
		AgentId:    agentID,
		RequestId:  requestID,
		ClaimToken: claimToken,
		ClientId:   "cli-client-1",
		Decision:   approvePromptDecision(t, promptEvent.Prompt),
	})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, resp.GetState())

	settled := testutil.Receive(t, ch.settled, "uncertain settlement")
	assert.Equal(t, notify.Card{DestinationID: "dest-slack-1", MessageID: "msg-req-uncertain"}, settled.card)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, settled.state)
}

func TestNotificationSettlement_CanceledWhenProviderRetires(t *testing.T) {
	t.Parallel()
	svc, ch := setupNotificationSettlementService(t)
	const agentID = "agent-settle-canceled"
	const requestID = "req-canceled"
	const claimToken = "claim-canceled"
	seedAgent(t, svc, agentID)
	payload := `{"type":"control_request","request_id":"req-canceled","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, Payload: []byte(payload),
	})
	svc.publishAgentControls(t.Context(), agentID)
	_ = testutil.Receive(t, ch.sent, "outbound prompt event")

	svc.Output.controls.deleteObservedBlocking(agentID, requestID, claimToken, "", []byte(payload))
	svc.publishAgentControls(t.Context(), agentID)

	settled := testutil.Receive(t, ch.settled, "canceled settlement")
	assert.Equal(t, notify.Card{DestinationID: "dest-slack-1", MessageID: "msg-req-canceled"}, settled.card)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, settled.state)
}

func TestNotificationSettlement_PostRestartSettlesPersistedCard(t *testing.T) {
	t.Parallel()
	svc, ch := setupNotificationSettlementService(t)
	const agentID = "agent-settle-restart"
	const requestID = "req-restart"
	const claimToken = "claim-restart"
	seedAgent(t, svc, agentID)
	payload := `{"type":"control_request","request_id":"req-restart","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, Payload: []byte(payload),
	})
	svc.publishAgentControls(t.Context(), agentID)
	promptEvent := testutil.Receive(t, ch.sent, "pre-restart prompt event")

	// Wait until the sent card row is persisted in SQLite before simulating Worker restart.
	testutil.RequireEventually(t, func() bool {
		rows, err := svc.Queries.ListMessagingSentCards(t.Context(), db.ListMessagingSentCardsParams{
			AgentID: agentID, RequestID: requestID, ClaimToken: claimToken,
		})
		return err == nil && len(rows) == 1
	}, "messaging_sent_cards row persisted")

	// Simulate Worker restart: replace the dispatcher with a fresh in-memory instance.
	svc.Notifications.Close()
	restarted := notify.NewDispatcher(t.Context(), svc.DB, svc.Clock, svc.WorkerID, svc.RegisteredBy)
	svc.Notifications = restarted
	t.Cleanup(restarted.Close)
	restartedCh := newRecordingNotificationChannel("slack-1")
	t.Cleanup(restarted.Register(restartedCh))

	svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
	dbAgent, err := svc.getAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	resp, err := svc.answerControl(dbAgent, &leapmuxv1.AnswerControlRequest{
		AgentId:    agentID,
		RequestId:  requestID,
		ClaimToken: claimToken,
		ClientId:   "app-client-restart",
		Decision:   approvePromptDecision(t, promptEvent.Prompt),
	})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())

	settled := testutil.Receive(t, restartedCh.settled, "post-restart completed settlement")
	assert.Equal(t, notify.Card{DestinationID: "dest-slack-1", MessageID: "msg-req-restart"}, settled.card)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, settled.state)
	// Stop the first restarted dispatcher before seeding claim2's pre-restart card so its
	// goroutine cannot race with answerControl(req2) and delete the seeded row before restarted2 runs.
	restarted.Close()

	// Also verify post-restart settlement when ObservePrompts never saw the claim in memory
	// (e.g., an already-completed answer reported via recordControlResponse after restart).
	const req2 = "req-restart-unseen"
	const claim2 = "claim-restart-unseen"
	payload2 := `{"type":"control_request","request_id":"req-restart-unseen","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"pwd"}}}`
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: req2, ClaimToken: claim2, Payload: []byte(payload2),
	})
	resp2, err := svc.answerControl(dbAgent, &leapmuxv1.AnswerControlRequest{
		AgentId:    agentID,
		RequestId:  req2,
		ClaimToken: claim2,
		ClientId:   "app-client-restart-2",
		Decision:   approvePromptDecision(t, promptEvent.Prompt),
	})
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp2.GetState())

	// Seed a persisted pre-restart card row directly and simulate a fresh restarted dispatcher
	// that has never observed claim2 in memory.
	_, err = svc.Queries.InsertMessagingSentCard(t.Context(), db.InsertMessagingSentCardParams{
		ChannelID: "slack-1", AgentID: agentID, RequestID: req2, ClaimToken: claim2,
		ExternalChannelID: "dest-slack-1", ExternalMessageID: "msg-req-restart-unseen",
	})
	require.NoError(t, err)
	restarted2 := notify.NewDispatcher(t.Context(), svc.DB, svc.Clock, svc.WorkerID, svc.RegisteredBy)
	svc.Notifications = restarted2
	t.Cleanup(restarted2.Close)
	restartedCh2 := newRecordingNotificationChannel("slack-1")
	t.Cleanup(restarted2.Register(restartedCh2))

	recResp, err := svc.recordControlResponse(dbAgent, &leapmuxv1.RecordControlResponseRequest{
		AgentId: agentID, RequestId: req2, ClaimToken: claim2,
	})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, recResp.GetState())
	settled2 := testutil.Receive(t, restartedCh2.settled, "post-restart unseen claim settlement")
	assert.Equal(t, notify.Card{DestinationID: "dest-slack-1", MessageID: "msg-req-restart-unseen"}, settled2.card)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, settled2.state)
}

func TestAutomationFailureNotification_RunAlerts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		end           runEnd
		wantTitle     string
		wantBody      string
		wantPublished bool
	}{
		{
			name:          "failed run",
			end:           endOf(runState{status: runFailed, failure: "agent process crashed"}),
			wantTitle:     "An Automation run failed",
			wantBody:      "agent process crashed",
			wantPublished: true,
		},
		{
			name:          "interrupted run",
			end:           endOf(runState{status: runInterrupted, failure: "worker restarted mid-turn"}),
			wantTitle:     "An Automation run was interrupted",
			wantBody:      "worker restarted mid-turn",
			wantPublished: true,
		},
		{
			name:          "time limit",
			end:           endAtLimit(30 * time.Minute),
			wantTitle:     "An Automation run reached its time limit",
			wantBody:      "Stopped after 30 minutes.",
			wantPublished: true,
		},
		{
			name:          "user stopped run gives no failure alert",
			end:           runEnd{status: runStopped},
			wantPublished: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			dispatcher := notify.NewDispatcher(t.Context(), f.svc.DB, f.svc.Clock, f.svc.WorkerID, f.svc.RegisteredBy)
			f.svc.Notifications = dispatcher
			t.Cleanup(dispatcher.Close)
			ch := newRecordingNotificationChannel("alerts-ch")
			t.Cleanup(dispatcher.Register(ch))

			require.NoError(t, f.engine().endRun(t.Context(), "run-own", tc.end))
			f.stopped(t)

			if !tc.wantPublished {
				assert.Empty(t, ch.sent)
				return
			}
			event := testutil.Receive(t, ch.sent, "automation run alert notification")
			assert.Equal(t, notify.AutomationFailure, event.Kind)
			assert.Equal(t, tc.wantTitle, event.Title)
			assert.Equal(t, tc.wantBody, event.Body)
			assert.Equal(t, notificationTabLink("own"), event.URL)
			assert.Equal(t, "run-own", event.Tag)
		})
	}
}

func TestAutomationFailureNotification_CheckAndConditionFailed(t *testing.T) {
	t.Parallel()

	t.Run("check failed emits outbound AutomationFailure notice", func(t *testing.T) {
		t.Parallel()
		f := newCheckFixture(t, nil)
		dispatcher := notify.NewDispatcher(t.Context(), f.svc.DB, f.svc.Clock, f.svc.WorkerID, f.svc.RegisteredBy)
		f.svc.Notifications = dispatcher
		t.Cleanup(dispatcher.Close)
		ch := newRecordingNotificationChannel("check-ch")
		t.Cleanup(dispatcher.Register(ch))

		f.checkGives(127, "sh: gh: not found")
		for i := range contracts.AutomationCheckFailuresBeforeNotice {
			f.at(t, fmt.Sprintf("08:%02d:00", 5*(i+1)))
		}
		event := testutil.Receive(t, ch.sent, "check failure notification")
		assert.Equal(t, notify.AutomationFailure, event.Kind)
		assert.Equal(t, "An Automation check failed", event.Title)
		assert.Contains(t, event.Body, "sh: gh: not found")
		assert.Equal(t, "/", event.URL)
		assert.Equal(t, "automation:check:check", event.Tag)
	})

	t.Run("condition failed emits outbound AutomationFailure notice", func(t *testing.T) {
		t.Parallel()
		f := newCheckFixture(t, conditional)
		dispatcher := notify.NewDispatcher(t.Context(), f.svc.DB, f.svc.Clock, f.svc.WorkerID, f.svc.RegisteredBy)
		f.svc.Notifications = dispatcher
		t.Cleanup(dispatcher.Close)
		ch := newRecordingNotificationChannel("cond-ch")
		t.Cleanup(dispatcher.Register(ch))

		f.checkGives(1, "problem found")
		f.conditionGives(127, "sh: jq: not found")
		f.at(t, "08:05:00")

		event := testutil.Receive(t, ch.sent, "condition failure notification")
		assert.Equal(t, notify.AutomationFailure, event.Kind)
		assert.Equal(t, "An Automation condition failed", event.Title)
		assert.Contains(t, event.Body, "sh: jq: not found")
		assert.Equal(t, "/", event.URL)
		assert.NotEmpty(t, event.Tag)
	})
}
