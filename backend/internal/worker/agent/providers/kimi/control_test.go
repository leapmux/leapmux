package kimi

import (
	"encoding/json"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func approvalEvent(approvalID string, display map[string]any) map[string]any {
	return map[string]any{
		"type": contracts.KimiFrameInteraction, "kind": contracts.KimiInteractionKindApproval, "status": kimiInteractionPending,
		"interaction_id": approvalID, "agent_id": kimiMainAgentID,
		"request": map[string]any{"tool_name": contracts.KimiToolBash, "tool_input_display": display},
	}
}

func questionEvent(questionID string) map[string]any {
	return map[string]any{
		"type": contracts.KimiFrameInteraction, "kind": contracts.KimiInteractionKindQuestion, "status": kimiInteractionPending,
		"interaction_id": questionID, "agent_id": kimiMainAgentID,
		"request": map[string]any{"questions": []map[string]any{{"id": "q_0", "question": "Color?", "options": []map[string]any{{"id": "opt_0_0", "label": "Red"}}}}},
	}
}

func TestBypassApprovesPendingAndLaterToolsButKeepsSpecialControls(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	for _, id := range []string{"first", "second"} {
		rig.feed(t, approvalEvent(id, map[string]any{"kind": "command", "command": "ls"}))
	}
	rig.feed(t, approvalEvent("plan", map[string]any{"kind": contracts.KimiDisplayPlanReview, "plan": "# Review this plan"}))
	rig.feed(t, approvalEvent("goal", map[string]any{"kind": contracts.KimiDisplayGoalStart}))
	rig.feed(t, questionEvent("question"))
	rig.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.KimiModeAuto))
	for _, id := range []string{"first", "second"} {
		posts := rig.fake.requestsTo("POST " + kimiItemPath(rig.sessionID(), "interactions", id, ""))
		require.Len(t, posts, 1, "Bypass answers every pending tool permission")
		assert.JSONEq(t, `{"kind":"approval","decision":"approved"}`, string(posts[0].Body))
	}
	assert.ElementsMatch(t, []string{"first", "second"}, rig.sink.CanceledControls())
	for _, id := range []string{"plan", "goal"} {
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "interactions", id, "")))
	}
	assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "interactions", "question", "")))
	rig.feed(t, approvalEvent("later", map[string]any{"kind": "command", "command": "pwd"}))
	waitFor(t, func() bool {
		return len(rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "interactions", "later", ""))) == 1
	}, "the later tool is approved")
	assert.Equal(t, 5, rig.sink.PublishedControlCount(), "the later tool needs no manual card")
}

func TestDeliveredApprovalCannotBeAnsweredAgainBeforeItsResolutionEvent(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	rig.feed(t, approvalEvent("approval", map[string]any{"kind": "command", "command": "ls"}))
	answer := rig.sink.Answer("approval", answerFor(t, rig, "approval", "allow", nil, nil))
	require.NoError(t, rig.agent.SendRawInput(answer))
	require.ErrorIs(t, rig.agent.SendRawInput(answer), errKimiControlGone)
	require.Len(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "interactions", "approval", "")), 1)
}

func TestKimiRefusesUnstatedOrReplacedControlInstance(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	rig.feed(t, approvalEvent("approval", map[string]any{"kind": "command", "command": "ls"}))
	published := rig.sink.LastPublishedControl()
	answer := answerFor(t, rig, "approval", "allow", nil, nil)

	require.ErrorIs(t, rig.agent.SendRawInput(agent.RawInput{Data: answer}), agent.ErrControlInstanceUnstated)
	require.ErrorIs(t, rig.agent.SendRawInput(agent.RawInput{Data: answer, ControlInstanceID: "stale-instance"}), agent.ErrControlInstanceReplaced)
	assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "interactions", "approval", "")))

	require.NoError(t, rig.agent.SendRawInput(agent.RawInput{Data: answer, ControlInstanceID: published.InstanceID}))
	require.Len(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "interactions", "approval", "")), 1)
}

func TestFailedAutomaticApprovalKeepsItsManualCardWithoutAnotherAttempt(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDPermissionMode, contracts.KimiModeAuto)})
	firstRoute := "POST " + kimiItemPath(rig.sessionID(), "interactions", "first", "")
	rig.fake.reply(firstRoute, fakeKapReply{Code: 40001, Msg: "the decision was refused"})
	rig.feed(t, approvalEvent("first", map[string]any{"kind": "command"}))
	waitFor(t, rig.agent.approvalWork.Idle, "the failed approval reaches its manual fallback")
	rig.feed(t, approvalEvent("later", map[string]any{"kind": "command"}))
	waitFor(t, rig.agent.approvalWork.Idle, "the later approval finishes")
	assert.Len(t, rig.fake.requestsTo(firstRoute), 1)
	assert.Equal(t, 1, rig.sink.PublishedControlCount())
	assert.Equal(t, "first", rig.sink.LastPublishedControl().RequestID)
	assert.Empty(t, rig.sink.CanceledControls())
}

func TestNarrowerPolicyKeepsAnUnclaimedToolForManualApproval(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDPermissionMode, contracts.KimiModeAuto)})
	started, release := make(chan struct{}), make(chan struct{})
	markStarted := sync.OnceFunc(func() { close(started) })
	defer func() { close(release); waitFor(t, rig.agent.approvalWork.Idle, "the held approval task finishes") }()
	rig.agent.approvalWork.Run("permissions", func() {
		markStarted()
		<-release
		rig.agent.sessionMu.Lock()
		defer rig.agent.sessionMu.Unlock()
		rig.agent.approvePendingPermissions()
	})
	<-started
	rig.feed(t, approvalEvent("approval", map[string]any{"kind": "command"}))
	require.Zero(t, rig.sink.PublishedControlCount())
	rig.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.KimiModeManual))
	assert.Equal(t, 1, rig.sink.PublishedControlCount())
	assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "interactions", "approval", "")))
}

// answerFor resolves a neutral answer against the request the sink stored, as
// the service does, and returns what SendRawInput receives.
func answerFor(t *testing.T, rig *kimiTestRig, requestID, behavior string, fields map[string]any, plan *leapmuxv1.PlanApprovalSettings) []byte {
	t.Helper()
	var stored []byte
	for _, control := range rig.sink.PublishedControls() {
		if control.RequestID == requestID {
			stored = control.Payload
		}
	}
	require.NotNil(t, stored, "request %q was published", requestID)
	res := resolve(t, requestID, string(stored), browserAnswer(t, requestID, behavior, fields), plan)
	require.False(t, res.Withhold)
	return res.Content
}

func TestKimiPublishesControlRequests(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
	native.conversationFrame(t, `{"type":"turn.started","turn":{"turn_id":"t0","ordinal":0,"kind":"agent","status":"running","started_at":"2026-11-18T00:00:00Z","steps":[]}}`)
	native.conversationFrame(t, `{"type":"item.started","turn_id":"t0","item":{"type":"assistant_message","item_id":"answer","status":"running","created_at":"2026-11-18T00:00:00Z","text":"I will run ls."}}`)
	rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
	rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
	rig.feed(t, questionEvent("question_1"))
	awaitKimiTestOutput(t, rig.agent.sink)

	controls := rig.sink.PublishedControls()
	require.Len(t, controls, 2, "a repeated request publishes once")
	assert.Equal(t, "approval_1", controls[0].RequestID)
	assert.Equal(t, "question_1", controls[1].RequestID)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(controls[0].Payload, &payload))
	assert.Equal(t, contracts.KimiFrameInteraction, payload["type"], "the request is the server's own payload")

	messages := rig.sink.Messages()
	require.NotEmpty(t, messages)
	view, err := decodeKimiConversationRecord(messages[0].Content)
	require.NoError(t, err)
	require.NotNil(t, view.item)
	require.NotNil(t, view.item.Text)
	assert.Equal(t, "I will run ls.", *view.item.Text, "the text before the request is flushed above its banner")
}

func TestKimiPlanReviewKeepsLeapMuxsCopyOfThePlan(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": contracts.KimiDisplayPlanReview, "plan": "# Refactor the parser\n\n1. Split it."}))
	require.Equal(t, 1, rig.sink.PlanUpdateCount())
	update := rig.sink.LastPlanUpdate()
	assert.Equal(t, "# Refactor the parser\n\n1. Split it.", string(update.Content))
	assert.Equal(t, "Refactor the parser", update.Title)

	sub := approvalEvent("approval_2", map[string]any{"kind": contracts.KimiDisplayPlanReview, "plan": "# A subagent's plan"})
	sub["agent_id"] = "agent-0"
	rig.feed(t, sub)
	assert.Equal(t, 1, rig.sink.PlanUpdateCount(), "a subagent's plan is not the session's plan")

	rig.feed(t, approvalEvent("approval_3", map[string]any{"kind": contracts.KimiDisplayPlanReview, "plan": "   "}))
	assert.Equal(t, 1, rig.sink.PlanUpdateCount(), "an empty plan replaces nothing")
}

func TestKimiDeliversAnswers(t *testing.T) {
	t.Parallel()

	t.Run("an approval", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
		require.NoError(t, rig.agent.SendRawInput(rig.sink.Answer("approval_1", answerFor(t, rig, "approval_1", "allow", map[string]any{"scope": "session"}, nil))))
		posts := rig.fake.requestsTo("POST " + kimiItemPath(rig.sessionID(), "interactions", "approval_1", ""))
		require.Len(t, posts, 1)
		assert.JSONEq(t, `{"kind":"approval","decision":"approved","scope":"session"}`, string(posts[0].Body))

		// The server's resolution that follows an answer withdraws nothing.
		rig.feed(t, map[string]any{"type": contracts.KimiFrameInteraction, "kind": contracts.KimiInteractionKindApproval, "status": kimiInteractionEnded, "outcome": "cancelled", "interaction_id": "approval_1", "decision": "approved"})
		assert.Empty(t, rig.sink.CanceledControls())
		require.ErrorIs(t, rig.agent.SendRawInput(rig.sink.Answer("approval_1", answerFor(t, rig, "approval_1", "allow", nil, nil))), errKimiControlGone,
			"a resolved request takes no second answer")
	})

	t.Run("a plan approval switches the mode before it leaves plan mode", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDPermissionMode, contracts.KimiModePlan)})
		rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": contracts.KimiDisplayPlanReview, "plan": "# Plan"}))
		content := answerFor(t, rig, "approval_1", "allow", nil, &leapmuxv1.PlanApprovalSettings{PermissionMode: contracts.KimiModeAuto})
		require.NoError(t, rig.agent.SendRawInput(rig.sink.Answer("approval_1", content)))

		profile := kimiSessionPath(rig.sessionID(), "/profile")
		approval := kimiItemPath(rig.sessionID(), "interactions", "approval_1", "")
		routes := rig.fake.routes()
		profileAt, approvalAt := -1, -1
		for i, route := range routes {
			switch route {
			case "POST " + profile:
				profileAt = i
			case "POST " + approval:
				approvalAt = i
			}
		}
		require.GreaterOrEqual(t, approvalAt, 0)
		assert.Less(t, profileAt, approvalAt, "the mode is applied while plan mode still holds")
		profiles := rig.fake.requestsTo("POST " + profile)
		assert.JSONEq(t, `{"agent_config":{"permission_mode":"auto"}}`, string(profiles[len(profiles)-1].Body))
		posts := rig.fake.requestsTo("POST " + approval)
		assert.JSONEq(t, `{"kind":"approval","decision":"approved"}`, string(posts[0].Body), "the mode is LeapMux's own and never reaches the approval")
		session, _ := rig.fake.session(rig.sessionID())
		assert.Equal(t, contracts.KimiModeAuto, session.Permission)
		assert.Empty(t, rig.sink.PermissionModes(),
			"the axis reads Plan until the status update that leaves plan mode reports the new mode")
	})

	t.Run("a subagent's plan approval leaves the main agent's mode alone", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDPermissionMode, contracts.KimiModeYolo)})
		sub := approvalEvent("approval_1", map[string]any{"kind": contracts.KimiDisplayPlanReview, "plan": "# A subagent's plan"})
		sub["agent_id"] = "agent-0"
		rig.feed(t, sub)
		profile := "POST " + kimiSessionPath(rig.sessionID(), "/profile")
		before := len(rig.fake.requestsTo(profile))

		// A subagent's plan reads as a permission, whose answer carries no plan
		// settings.
		content := answerFor(t, rig, "approval_1", "allow", nil, nil)
		require.NoError(t, rig.agent.SendRawInput(rig.sink.Answer("approval_1", content)))
		assert.Len(t, rig.fake.requestsTo(profile), before, "no profile write reaches the main session")
		posts := rig.fake.requestsTo("POST " + kimiItemPath(rig.sessionID(), "interactions", "approval_1", ""))
		require.Len(t, posts, 1)
		assert.JSONEq(t, `{"kind":"approval","decision":"approved"}`, string(posts[0].Body))
		session, _ := rig.fake.session(rig.sessionID())
		assert.Equal(t, contracts.KimiModeYolo, session.Permission, "the main agent keeps Ask When Needed")
		assert.Empty(t, rig.sink.PermissionModes())
	})

	// The server switches the mode by itself when it takes a goal start with a
	// mode, and reports the switch on no event. The worker applies the mode
	// through the profile first, so LeapMux's copy follows the server's.
	t.Run("a goal start in a chosen mode moves the permission mode with it", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": contracts.KimiDisplayGoalStart, "objective": "Ship it"}))
		content := answerFor(t, rig, "approval_1", "allow", map[string]any{"choice": contracts.KimiGoalModeYolo}, nil)
		require.NoError(t, rig.agent.SendRawInput(rig.sink.Answer("approval_1", content)))

		profiles := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/profile"))
		require.NotEmpty(t, profiles)
		assert.JSONEq(t, `{"agent_config":{"permission_mode":"yolo"}}`, string(profiles[len(profiles)-1].Body))
		posts := rig.fake.requestsTo("POST " + kimiItemPath(rig.sessionID(), "interactions", "approval_1", ""))
		require.Len(t, posts, 1)
		assert.JSONEq(t, `{"kind":"approval","decision":"approved","selected_label":"yolo"}`, string(posts[0].Body),
			"the label still rides, so the server's own reading of it agrees")
		assert.Equal(t, []string{contracts.KimiModeYolo}, rig.sink.PermissionModes())
		assert.Equal(t, contracts.KimiModeYolo, agent.CurrentOptions(rig.agent.OptionGroups())[agent.OptionIDPermissionMode])
	})

	t.Run("a goal start in the current mode writes no mode", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": contracts.KimiDisplayGoalStart, "objective": "Ship it"}))
		before := len(rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/profile")))
		require.NoError(t, rig.agent.SendRawInput(rig.sink.Answer("approval_1", answerFor(t, rig, "approval_1", "allow", nil, nil))))
		assert.Len(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/profile")), before)
		assert.Empty(t, rig.sink.PermissionModes())
	})

	t.Run("a question's answers", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.feed(t, questionEvent("question_1"))
		content := answerFor(t, rig, "question_1", "allow", map[string]any{"answers": map[string]any{"q_0": map[string]any{"kind": "single", "option_id": "opt_0_0"}}}, nil)
		require.NoError(t, rig.agent.SendRawInput(rig.sink.Answer("question_1", content)))
		posts := rig.fake.requestsTo("POST " + kimiItemPath(rig.sessionID(), "interactions", "question_1", ""))
		require.Len(t, posts, 1)
		assert.JSONEq(t, `{"kind":"question","answers":{"q_0":{"kind":"single","option_id":"opt_0_0"}},"method":"click"}`, string(posts[0].Body))
	})

	t.Run("a dismissal succeeds through the interaction route", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.feed(t, questionEvent("question_1"))
		route := kimiItemPath(rig.sessionID(), "interactions", "question_1", "")
		rig.fake.reply("POST "+route, fakeKapReply{Code: kimiCodeOK, Msg: "dismissed"})
		require.NoError(t, rig.agent.SendRawInput(rig.sink.Answer("question_1", answerFor(t, rig, "question_1", "deny", nil, nil))))
		assert.Len(t, rig.fake.requestsTo("POST "+route), 1)
	})

	t.Run("an answer another path already gave", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
		rig.fake.reply("POST "+kimiItemPath(rig.sessionID(), "interactions", "approval_1", ""), fakeKapReply{Code: kimiCodeInteractionEnded})
		require.ErrorIs(t, rig.agent.SendRawInput(rig.sink.Answer("approval_1", answerFor(t, rig, "approval_1", "allow", nil, nil))), errKimiControlGone)
	})

	t.Run("an answer whose reply was lost", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
		rig.fake.reply("POST "+kimiItemPath(rig.sessionID(), "interactions", "approval_1", ""), fakeKapReply{Drop: true})
		require.ErrorIs(t, rig.agent.SendRawInput(rig.sink.Answer("approval_1", answerFor(t, rig, "approval_1", "allow", nil, nil))), agent.ErrDeliveryUncertain)
	})

	t.Run("a refusal the server states", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
		rig.fake.reply("POST "+kimiItemPath(rig.sessionID(), "interactions", "approval_1", ""), fakeKapReply{Code: 40001, Msg: "bad decision"})
		err := rig.agent.SendRawInput(rig.sink.Answer("approval_1", answerFor(t, rig, "approval_1", "allow", nil, nil)))
		require.Error(t, err)
		assert.False(t, errors.Is(err, errKimiControlGone) || errors.Is(err, agent.ErrDeliveryUncertain))
	})
}

func TestKimiRefusesAnswersItCannotDeliver(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})

	for name, raw := range map[string]string{
		"no request id":   `{"response":{"request_id":"","response":{"decision":"approved"}}}`,
		"no answer":       `{"response":{"request_id":"approval_1"}}`,
		"an unsafe id":    `{"response":{"request_id":"../x","response":{"decision":"approved"}}}`,
		"an unknown id":   `{"response":{"request_id":"approval_404","response":{"decision":"approved"}}}`,
		"not an envelope": `[1,2]`,
	} {
		assert.Error(t, rig.agent.SendRawInput(agent.RawInput{Data: []byte(raw)}), name)
	}

	rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
	rig.agent.Mu.Lock()
	rig.agent.controls["approval_1"].sessionID = "session_old"
	rig.agent.Mu.Unlock()
	err := rig.agent.SendRawInput(rig.sink.Answer("approval_1", []byte(`{"response":{"request_id":"approval_1","response":{"decision":"approved"}}}`)))
	require.ErrorContains(t, err, "previous session")
	assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "interactions", "approval_1", "")))
}

func TestKimiWithdrawsWhatTheServerResolvedByItself(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
	rig.feed(t, questionEvent("question_1"))
	rig.feed(t, questionEvent("question_2"))

	// The turn was aborted: the server resolves both with no decision.
	rig.feed(t, map[string]any{"type": contracts.KimiFrameInteraction, "kind": contracts.KimiInteractionKindApproval, "status": kimiInteractionEnded, "outcome": "cancelled", "interaction_id": "approval_1"})
	rig.feed(t, map[string]any{"type": contracts.KimiFrameInteraction, "kind": contracts.KimiInteractionKindQuestion, "status": kimiInteractionEnded, "outcome": "dismissed", "interaction_id": "question_1"})
	assert.Equal(t, []string{"approval_1", "question_1"}, rig.sink.CanceledControls())

	rig.feed(t, map[string]any{"type": contracts.KimiFrameInteraction, "kind": contracts.KimiInteractionKindQuestion, "status": kimiInteractionEnded, "outcome": "answered", "interaction_id": "question_unknown"})
	rig.feed(t, map[string]any{"type": contracts.KimiFrameInteraction, "kind": contracts.KimiInteractionKindApproval, "status": kimiInteractionEnded, "outcome": "cancelled"})
	assert.Len(t, rig.sink.CanceledControls(), 2, "a resolution of a request LeapMux never published withdraws nothing")

	rig.agent.withdrawAllControls()
	assert.Equal(t, []string{"approval_1", "question_1", "question_2"}, rig.sink.CanceledControls())
}

func TestKimiCancelsARequestNoUserCanAnswer(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		event map[string]any
		route func(sessionID string) string
		body  string
	}{
		"an approval": {
			event: approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}),
			route: func(sessionID string) string { return kimiItemPath(sessionID, "interactions", "approval_1", "") },
			body:  `{"kind":"approval","decision":"cancelled"}`,
		},
		"a question": {
			event: questionEvent("question_1"),
			route: func(sessionID string) string {
				return kimiItemPath(sessionID, "interactions", "question_1", "")
			},
			body: `{"kind":"question","dismissed":true}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newKimiTestRig(t, agent.Options{})
			rig.sink.PublicationError = errors.New("the store is full")
			rig.feed(t, tc.event)
			route := "POST " + tc.route(rig.sessionID())
			waitFor(t, func() bool { return len(rig.fake.requestsTo(route)) == 1 }, "the unpublished request is cancelled")
			assert.JSONEq(t, tc.body, string(rig.fake.requestsTo(route)[0].Body))
			rig.agent.Mu.Lock()
			pending := len(rig.agent.controls)
			rig.agent.Mu.Unlock()
			assert.Zero(t, pending)
		})
	}
}

func TestClassifyKimiControlError(t *testing.T) {
	t.Parallel()

	assert.NoError(t, classifyKimiControlError(nil))
	assert.ErrorIs(t, classifyKimiControlError(&kimiAPIError{Code: kimiCodeInteractionEnded}), errKimiControlGone)
	other := &kimiAPIError{Code: 40001}
	assert.Same(t, error(other), classifyKimiControlError(other))
	assert.ErrorIs(t, classifyKimiControlError(errors.New("connection reset")), agent.ErrDeliveryUncertain)
}

func TestKimiIgnoresARequestWithNoID(t *testing.T) {
	t.Parallel()
	rig := newKimiOutputRig(t)
	approval := approvalEvent("", map[string]any{"kind": "command", "command": "ls"})
	rig.feed(t, approval)
	question := questionEvent("")
	rig.feed(t, question)
	assert.Zero(t, rig.sink.PublishedControlCount(), "no answer could address a request with no id")
	rig.agent.Mu.Lock()
	pending := len(rig.agent.controls)
	rig.agent.Mu.Unlock()
	assert.Zero(t, pending)
}

// The native interaction carries one agent tag. A missing tag denotes main.
func TestKimiApprovalUsesItsNativeAgentTag(t *testing.T) {
	t.Parallel()
	rig := newKimiOutputRig(t)

	sub := approvalEvent("approval_1", map[string]any{"kind": contracts.KimiDisplayPlanReview, "plan": "# A subagent's plan"})
	sub["agent_id"] = "agent-0"
	rig.feed(t, sub)
	assert.Zero(t, rig.sink.PlanUpdateCount(), "the interaction states a subagent, whose plan is not the session's")
	assert.Equal(t, 1, rig.sink.PublishedControlCount(), "the user still answers it")

	main := approvalEvent("approval_2", map[string]any{"kind": contracts.KimiDisplayPlanReview, "plan": "# The session's plan"})
	delete(main, "agent_id")
	rig.feed(t, main)
	require.Equal(t, 1, rig.sink.PlanUpdateCount(), "a missing native tag denotes the main agent")
	assert.Equal(t, "The session's plan", rig.sink.LastPlanUpdate().Title)
}

// A confirmed native replay retires only old controls absent from the current session replay.
func TestKimiReconcileNativeControls(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	a := newOfflineKimiAgent(t, sink)
	a.controls = map[string]*kimiPendingControl{
		"approval_gone":     publishedKimiControl(kimiControlApproval, "session_1", false),
		"approval_answered": publishedKimiControl(kimiControlApproval, "session_1", true),
		"approval_old":      publishedKimiControl(kimiControlApproval, "session_old", false),
		"question_kept":     publishedKimiControl(kimiControlQuestion, "session_1", false),
	}

	a.controls["approval_child"] = publishedKimiControl(kimiControlApproval, "session_1", false)
	a.controls["approval_child"].agentID = "agent-0"
	a.dispatchMu.Lock()
	a.captureControlReplay("session_1")
	replay := a.controlReplay
	a.finishDispatch()
	question := questionEvent("question_kept")
	a.HandleOutput(kimiEventFrame(t, "session_1", question))
	child := approvalEvent("approval_child", map[string]any{"kind": "command", "command": "pwd"})
	child["agent_id"] = "agent-0"
	a.HandleOutput(kimiEventFrame(t, "session_1", child))
	a.finishControlReplay(replay, true)

	assert.Equal(t, []string{"approval_gone"}, sink.CanceledControls(),
		"only the request that the server resolved and nobody answered leaves the banner")
	assert.Zero(t, sink.PublishedControlCount(), "a request that is published already is not published twice")
	a.Mu.Lock()
	remaining := make([]string, 0, len(a.controls))
	for id := range a.controls {
		remaining = append(remaining, id)
	}
	a.Mu.Unlock()
	assert.ElementsMatch(t, []string{"approval_old", "approval_child", "question_kept"}, remaining,
		"a replay cannot retire another session or either still-pending request")
}

func TestKimiRefusesAnAnswerItCannotPost(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		requestID string
		event     map[string]any
		answer    string
		refusal   string
	}{
		"an approval that is not an object": {
			requestID: "approval_1",
			event:     approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}),
			answer:    `{"response":{"request_id":"approval_1","response":"approved"}}`,
			refusal:   "decode the Kimi Code approval",
		},
		"a question answer that is not an object": {
			requestID: "question_1",
			event:     questionEvent("question_1"),
			answer:    `{"response":{"request_id":"question_1","response":[1]}}`,
			refusal:   "decode the Kimi Code question answer",
		},
		"a permission mode that Kimi Code does not offer": {
			requestID: "approval_1",
			event:     approvalEvent("approval_1", map[string]any{"kind": contracts.KimiDisplayGoalStart, "objective": "Ship it"}),
			answer:    `{"response":{"request_id":"approval_1","response":{"decision":"approved","permission_mode":"plan"}}}`,
			refusal:   "not one Kimi Code offers",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newKimiTestRig(t, agent.Options{})
			rig.feed(t, tc.event)
			profiles := len(rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/profile")))
			require.ErrorContains(t, rig.agent.SendRawInput(rig.sink.Answer(tc.requestID, []byte(tc.answer))), tc.refusal)
			for _, route := range rig.fake.routes() {
				assert.NotContains(t, route, tc.requestID, "nothing reaches the server")
			}
			assert.Len(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/profile")), profiles)
		})
	}

	t.Run("a control of a kind this build does not know", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		control := publishedKimiControl(kimiControlKind(99), rig.agent.sessionID, false)
		rig.agent.Mu.Lock()
		rig.agent.controls = map[string]*kimiPendingControl{"approval_1": control}
		rig.agent.Mu.Unlock()
		err := rig.agent.SendRawInput(agent.RawInput{Data: []byte(`{"response":{"request_id":"approval_1","response":{"decision":"approved"}}}`), ControlInstanceID: control.instanceID})
		require.ErrorContains(t, err, "unknown Kimi Code control kind 99")
	})
}

// The mode switch goes first, so a switch that fails posts no approval: the
// agent would otherwise run in a mode the user did not choose. The request stays
// pending, and a second answer can still deliver it.
func TestKimiApprovalWhoseModeSwitchFailsStaysPending(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	rig.feed(t, approvalEvent("approval_1", map[string]any{"kind": contracts.KimiDisplayGoalStart, "objective": "Ship it"}))
	profile := "POST " + kimiSessionPath(rig.sessionID(), "/profile")
	approval := "POST " + kimiItemPath(rig.sessionID(), "interactions", "approval_1", "")
	content := rig.sink.Answer("approval_1", answerFor(t, rig, "approval_1", "allow", map[string]any{"choice": contracts.KimiGoalModeYolo}, nil))

	rig.fake.reply(profile, fakeKapReply{Code: 50000, Msg: "profile locked"})
	err := rig.agent.SendRawInput(content)
	require.ErrorContains(t, err, "switch the permission mode for the approval")
	assert.Contains(t, err.Error(), "profile locked")
	assert.Empty(t, rig.fake.requestsTo(approval))
	assert.Empty(t, rig.sink.PermissionModes(), "the axis did not move")

	rig.fake.reply(profile, fakeKapReply{})
	require.NoError(t, rig.agent.SendRawInput(content))
	assert.Len(t, rig.fake.requestsTo(approval), 1)
	assert.Equal(t, []string{contracts.KimiModeYolo}, rig.sink.PermissionModes())
}

func TestKimiCancelUnpublishedControlRefusesAnUnsafeID(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	before := len(rig.fake.routes())
	rig.agent.cancelUnpublishedControl(rig.sessionID(), "../approvals", kimiControlApproval)
	rig.agent.cancelUnpublishedControl("../session", "question_1", kimiControlQuestion)
	assert.Len(t, rig.fake.routes(), before, "an id that Kimi Code does not issue could reach another route")
}

// publishedKimiControl constructs a completed publication for state-only tests.
func publishedKimiControl(kind kimiControlKind, sessionID string, answered bool) *kimiPendingControl {
	pending := &kimiPendingControl{instanceID: "test-instance", kind: kind, sessionID: sessionID, agentID: kimiMainAgentID, answered: answered, ready: true, published: true, publicationDone: make(chan struct{})}
	pending.publicationOnce.Do(func() { close(pending.publicationDone) })
	return pending
}

type kimiInstanceCancelCall struct {
	requestID  string
	instanceID string
}

type kimiInstanceCancelSink struct {
	agenttest.ControlSink
	mu       sync.Mutex
	unscoped []string
	byInst   []kimiInstanceCancelCall
}

func (s *kimiInstanceCancelSink) CancelControlRequest(requestID string) {
	s.mu.Lock()
	s.unscoped = append(s.unscoped, requestID)
	s.mu.Unlock()
	s.ControlSink.CancelControlRequest(requestID)
}

func (s *kimiInstanceCancelSink) CancelControlRequestInstance(requestID, instanceID string) {
	s.mu.Lock()
	s.byInst = append(s.byInst, kimiInstanceCancelCall{requestID: requestID, instanceID: instanceID})
	s.mu.Unlock()
	s.ControlSink.CancelControlRequestInstance(requestID, instanceID)
}

func (s *kimiInstanceCancelSink) cancelSnapshots() (unscoped []string, scoped []kimiInstanceCancelCall) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.unscoped...), append([]kimiInstanceCancelCall(nil), s.byInst...)
}

func TestKimiControlWithdrawalsScopeToInstanceID(t *testing.T) {
	t.Parallel()

	t.Run("resolveControl withdraws by instance ID", func(t *testing.T) {
		t.Parallel()
		sink := &kimiInstanceCancelSink{}
		a := newOfflineKimiAgent(t, sink)
		sink.UpdateSessionID("session_1")
		a.HandleOutput(kimiEventFrame(t, "session_1", approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"})))
		published := sink.LastPublishedControl()
		require.NotEmpty(t, published.InstanceID)

		a.HandleOutput(kimiEventFrame(t, "session_1", map[string]any{
			"type": contracts.KimiFrameInteraction, "kind": contracts.KimiInteractionKindApproval,
			"status": kimiInteractionEnded, "outcome": "cancelled", "interaction_id": "approval_1",
		}))
		unscoped, scoped := sink.cancelSnapshots()
		assert.Empty(t, unscoped)
		assert.Equal(t, []kimiInstanceCancelCall{{requestID: "approval_1", instanceID: published.InstanceID}}, scoped)
	})

	t.Run("withdrawAllControls withdraws by instance ID", func(t *testing.T) {
		t.Parallel()
		sink := &kimiInstanceCancelSink{}
		a := newOfflineKimiAgent(t, sink)
		sink.UpdateSessionID("session_1")
		a.HandleOutput(kimiEventFrame(t, "session_1", approvalEvent("approval_b", map[string]any{"kind": "command", "command": "ls"})))
		instB := sink.LastPublishedControl().InstanceID
		a.HandleOutput(kimiEventFrame(t, "session_1", questionEvent("question_a")))
		instA := sink.LastPublishedControl().InstanceID

		a.withdrawAllControls()
		unscoped, scoped := sink.cancelSnapshots()
		assert.Empty(t, unscoped)
		assert.Equal(t, []kimiInstanceCancelCall{
			{requestID: "approval_b", instanceID: instB},
			{requestID: "question_a", instanceID: instA},
		}, scoped)
	})

	t.Run("finishControlReply withdraws by instance ID on automatic approval and retirement", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			err       error
			automatic bool
		}{
			{"automatic approval", nil, true},
			{"retired gone error", errKimiControlGone, false},
			{"retired uncertain error", agent.ErrDeliveryUncertain, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				sink := &kimiInstanceCancelSink{}
				a := newOfflineKimiAgent(t, sink)
				pending := publishedKimiControl(kimiControlApproval, "session_1", false)
				pending.instanceID = "inst-" + tc.name
				a.Mu.Lock()
				a.controls = map[string]*kimiPendingControl{"approval_1": pending}
				a.Mu.Unlock()

				a.finishControlReply("approval_1", pending, tc.err, tc.automatic)
				unscoped, scoped := sink.cancelSnapshots()
				assert.Empty(t, unscoped)
				assert.Equal(t, []kimiInstanceCancelCall{{requestID: "approval_1", instanceID: pending.instanceID}}, scoped)
			})
		}
	})

	t.Run("finishControlReplay withdraws absent controls by instance ID", func(t *testing.T) {
		t.Parallel()
		sink := &kimiInstanceCancelSink{}
		a := newOfflineKimiAgent(t, sink)
		pendingA := publishedKimiControl(kimiControlApproval, "session_1", false)
		pendingA.instanceID = "inst-a"
		pendingB := publishedKimiControl(kimiControlQuestion, "session_1", false)
		pendingB.instanceID = "inst-b"
		a.controls = map[string]*kimiPendingControl{
			"b_req": pendingB,
			"a_req": pendingA,
		}
		a.dispatchMu.Lock()
		a.captureControlReplay("session_1")
		replay := a.controlReplay
		a.finishDispatch()

		a.finishControlReplay(replay, true)
		unscoped, scoped := sink.cancelSnapshots()
		assert.Empty(t, unscoped)
		assert.Equal(t, []kimiInstanceCancelCall{
			{requestID: "a_req", instanceID: "inst-a"},
			{requestID: "b_req", instanceID: "inst-b"},
		}, scoped)
	})
}

func TestKimiControlRequestPropagatesExactSpanID(t *testing.T) {
	t.Parallel()

	t.Run("main agent active turn with empty and non-empty replyInputs", func(t *testing.T) {
		t.Parallel()
		rig := newKimiConversationRig(t)
		rig.startPublicTurn(t, kimiMainAgentID, "t0", 0)
		rig.conversationFrame(t, `{"type":"item.started","turn_id":"t0","item":{"type":"tool_call","item_id":"call_1","step_index":1,"name":"Bash","status":"running","stage":"executing","created_at":"2026-11-18T00:00:00Z","started_at":"2026-11-18T00:00:00Z","input":{"command":"pwd"}}}`)
		awaitKimiTestOutput(t, rig.agent.sink)

		wantKey := kimiConversationRecordView{
			record: contracts.KimiConversationRecord{
				Type:      contracts.KimiConversationRecordKindItem,
				SessionID: rig.sessionID(),
				AgentID:   kimiMainAgentID,
				TurnID:    "t0",
				Role:      contracts.KimiConversationRecordRoleRequest,
			},
			item: &kimiConversationItem{ItemID: "call_1"},
		}.key()

		// Case 1: empty replyInputs still populates SpanID before slices.Equal early continue.
		evEmpty := approvalEvent("apr_empty", map[string]any{"kind": "command", "command": "pwd"})
		evEmpty["session_id"] = rig.sessionID()
		evEmpty["tool_call_id"] = "call_1"
		rawEmpty, err := json.Marshal(evEmpty)
		require.NoError(t, err)
		rig.agent.dispatchMu.Lock()
		rig.agent.handleInteraction(rawEmpty)
		rig.agent.finishDispatch()
		awaitKimiTestOutput(t, rig.agent.sink)
		rig.agent.Mu.Lock()
		emptyProof := rig.agent.controls["apr_empty"].nativeInputs.Load()
		rig.agent.Mu.Unlock()
		assert.Nil(t, emptyProof)

		// Case 2: non-empty replyInputs populates both SpanID and nativeInputs.
		rig.conversationFrame(t, `{"type":"item.started","turn_id":"t0","item":{"type":"tool_call","item_id":"call_2","step_index":2,"name":"Bash","status":"running","stage":"executing","created_at":"2026-11-18T00:00:00Z","started_at":"2026-11-18T00:00:00Z","input":{"command":"ls"}}}`)
		rig.agent.dispatchMu.Lock()
		mainRun := rig.agent.run(kimiMainAgentID)
		pub := mainRun.conversation.turns["t0"]
		require.NotNil(t, pub)
		if mainRun.conversation.document.turns["t0"].items["in_item_1"] == nil {
			var step0 int64
			mainRun.conversation.document.turns["t0"].items["in_item_1"] = &kimiConversationItemState{
				identity: kimiConversationItemIdentity{kind: contracts.KimiConversationItemKindUserMessage, stepIndex: &step0},
			}
		}
		if pub.replyInputs == nil {
			pub.replyInputs = make(map[string]*kimiPromptSubmission)
		}
		pub.replyInputs["input-1"] = &kimiPromptSubmission{
			id: "input-1", sessionID: rig.sessionID(), receiver: kimiMainAgentID, turnID: "t0", itemID: "in_item_1", consumingOpener: true,
		}
		evNonEmpty := approvalEvent("apr_inputs", map[string]any{"kind": "command", "command": "ls"})
		evNonEmpty["session_id"] = rig.sessionID()
		evNonEmpty["tool_call_id"] = "call_2"
		rawNonEmpty, err := json.Marshal(evNonEmpty)
		require.NoError(t, err)
		rig.agent.handleInteraction(rawNonEmpty)
		rig.agent.finishDispatch()
		awaitKimiTestOutput(t, rig.agent.sink)

		wantKey2 := kimiConversationRecordView{
			record: contracts.KimiConversationRecord{
				Type:      contracts.KimiConversationRecordKindItem,
				SessionID: rig.sessionID(),
				AgentID:   kimiMainAgentID,
				TurnID:    "t0",
				Role:      contracts.KimiConversationRecordRoleRequest,
			},
			item: &kimiConversationItem{ItemID: "call_2"},
		}.key()

		published := rig.sink.PublishedControls()
		require.Len(t, published, 2)
		assert.Equal(t, wantKey, published[0].SpanID)
		assert.Equal(t, wantKey2, published[1].SpanID)
		rig.agent.Mu.Lock()
		nonEmptyProof := rig.agent.controls["apr_inputs"].nativeInputs.Load()
		rig.agent.Mu.Unlock()
		require.NotNil(t, nonEmptyProof)
		assert.Equal(t, []string{"input-1"}, nonEmptyProof.InputIDs)
	})

	t.Run("child and ambiguous tool calls yield empty SpanID and concurrent refresh stays race-free", func(t *testing.T) {
		t.Parallel()
		rig := newKimiConversationRig(t)
		rig.startPublicTurn(t, kimiMainAgentID, "t0", 0)
		rig.conversationFrame(t, `{"type":"item.started","turn_id":"t0","item":{"type":"tool_call","item_id":"ambig","step_index":1,"name":"Bash","status":"running","stage":"executing","created_at":"2026-11-18T00:00:00Z","started_at":"2026-11-18T00:00:00Z","input":{}}}`)
		rig.startPublicTurn(t, kimiMainAgentID, "t1", 1)
		rig.conversationFrame(t, `{"type":"item.started","turn_id":"t1","item":{"type":"tool_call","item_id":"ambig","step_index":1,"name":"Bash","status":"running","stage":"executing","created_at":"2026-11-18T00:00:00Z","started_at":"2026-11-18T00:00:00Z","input":{}}}`)
		rig.conversationFrame(t, `{"type":"item.started","turn_id":"t1","item":{"type":"tool_call","item_id":"unique_t1","step_index":2,"name":"Bash","status":"running","stage":"executing","created_at":"2026-11-18T00:00:00Z","started_at":"2026-11-18T00:00:00Z","input":{}}}`)
		awaitKimiTestOutput(t, rig.agent.sink)

		// Child agent interaction must leave SpanID empty.
		childEv := approvalEvent("apr_child", map[string]any{"kind": "command", "command": "ls"})
		childEv["session_id"] = rig.sessionID()
		childEv["agent_id"] = "sub_agent_1"
		childEv["tool_call_id"] = "unique_t1"
		rawChild, err := json.Marshal(childEv)
		require.NoError(t, err)

		// Ambiguous tool_call_id across two turns must leave SpanID empty.
		ambigEv := approvalEvent("apr_ambig", map[string]any{"kind": "command", "command": "ls"})
		ambigEv["session_id"] = rig.sessionID()
		ambigEv["tool_call_id"] = "ambig"
		rawAmbig, err := json.Marshal(ambigEv)
		require.NoError(t, err)

		rig.agent.dispatchMu.Lock()
		rig.agent.handleInteraction(rawChild)
		rig.agent.handleInteraction(rawAmbig)
		rig.agent.finishDispatch()
		awaitKimiTestOutput(t, rig.agent.sink)

		published := rig.sink.PublishedControls()
		require.Len(t, published, 2)
		assert.Empty(t, published[0].SpanID)
		assert.Empty(t, published[1].SpanID)

		// Emit running assistant text so flushConversationControlText returns afterText == true
		// and queues publishRegisteredControl onto the root OutputQueue.
		rig.conversationFrame(t, `{"type":"item.started","turn_id":"t1","item":{"type":"assistant_message","item_id":"msg_t1","step_index":3,"status":"running","created_at":"2026-11-18T00:00:00Z","text":"Running tool."}}`)
		queue := agent.OutputQueueFor(rig.agent.sink)
		require.NotNil(t, queue)
		var releaseQueue atomic.Bool
		queue.Append(agent.OutputWrite{
			Owner: agent.NewOutputOwner(),
			Label: "hold before apr_race publish",
			Run: func() error {
				if !releaseQueue.Load() {
					return agent.ErrOutputInFlight
				}
				return nil
			},
		})

		uniqueEv := approvalEvent("apr_race", map[string]any{"kind": "command", "command": "pwd"})
		uniqueEv["session_id"] = rig.sessionID()
		uniqueEv["tool_call_id"] = "unique_t1"
		rawUnique, err := json.Marshal(uniqueEv)
		require.NoError(t, err)
		rig.agent.dispatchMu.Lock()
		rig.agent.handleInteraction(rawUnique)
		rig.agent.finishDispatch()
		require.Len(t, rig.sink.PublishedControls(), 2, "apr_race must wait behind the held OutputQueue write")

		// Concurrent OutputQueue flush publishing apr_race while refreshExactControls updates spanID under dispatchMu.
		started := make(chan struct{})
		done := make(chan struct{})
		var stopOnce sync.Once
		stopRefresh := func() { stopOnce.Do(func() { close(done) }) }
		var wg sync.WaitGroup
		wg.Add(1)
		defer func() {
			stopRefresh()
			wg.Wait()
		}()
		go func() {
			defer wg.Done()
			close(started)
			for i := 0; ; i++ {
				rig.agent.dispatchMu.Lock()
				rig.agent.refreshExactControls(rig.agent.run(kimiMainAgentID))
				rig.agent.dispatchMu.Unlock()
				runtime.Gosched()
				if i >= 50 {
					select {
					case <-done:
						return
					default:
					}
				}
			}
		}()
		<-started
		releaseQueue.Store(true)
		ctx := testutil.DeadlineContext(t)
		for rig.sink.PublishedControlCount() < 3 {
			require.NoError(t, ctx.Err(), "apr_race must publish via OutputQueue flush")
			require.NoError(t, agent.FlushPendingOutput(rig.agent.sink))
			runtime.Gosched()
		}
		stopRefresh()
		wg.Wait()
		awaitKimiTestOutput(t, rig.agent.sink)

		wantUniqueKey := kimiToolRequestSpanID(rig.sessionID(), kimiMainAgentID, "t1", "unique_t1")
		published = rig.sink.PublishedControls()
		require.Len(t, published, 3)
		assert.Equal(t, wantUniqueKey, published[2].SpanID)
	})
}

func TestDeepReviewKimiRegressions(t *testing.T) {
	t.Parallel()

	t.Run("refreshExactControls republishes late-resolved SpanID for already published control", func(t *testing.T) {
		t.Parallel()
		rig := newKimiConversationRig(t)
		rig.startPublicTurn(t, kimiMainAgentID, "t-late", 0)
		awaitKimiTestOutput(t, rig.agent.sink)

		// Approval arrives BEFORE the tool call appears in the conversation document, so initial SpanID is empty.
		lateEv := approvalEvent("apr_late", map[string]any{"kind": "command", "command": "pwd"})
		lateEv["session_id"] = rig.sessionID()
		lateEv["tool_call_id"] = "call_late"
		rawLate, err := json.Marshal(lateEv)
		require.NoError(t, err)
		rig.agent.dispatchMu.Lock()
		rig.agent.handleInteraction(rawLate)
		rig.agent.finishDispatch()
		awaitKimiTestOutput(t, rig.agent.sink)

		published := rig.sink.PublishedControls()
		require.Len(t, published, 1)
		assert.Empty(t, published[0].SpanID)

		// Now the tool call arrives in the conversation document; refreshExactControls must update the published SpanID.
		rig.conversationFrame(t, `{"type":"item.started","turn_id":"t-late","item":{"type":"tool_call","item_id":"call_late","step_index":1,"name":"Shell","status":"running","stage":"executing","created_at":"2026-11-18T00:00:00Z","started_at":"2026-11-18T00:00:00Z","input":{}}}`)
		awaitKimiTestOutput(t, rig.agent.sink)

		wantSpanID := kimiConversationRecordView{
			record: contracts.KimiConversationRecord{
				Type: contracts.KimiConversationRecordKindItem, SessionID: rig.sessionID(), AgentID: kimiMainAgentID,
				TurnID: "t-late", Role: contracts.KimiConversationRecordRoleRequest,
			},
			item: &kimiConversationItem{ItemID: "call_late"},
		}.key()
		published = rig.sink.PublishedControls()
		require.GreaterOrEqual(t, len(published), 2, "late-resolved SpanID must trigger control re-publication")
		assert.Equal(t, wantSpanID, published[len(published)-1].SpanID)
	})

	t.Run("kimiLeasedChildServices routes PersistWorkerNotification through capture", func(t *testing.T) {
		t.Parallel()
		raw := &agenttest.Sink{}
		var captured atomic.Int32
		leased := &kimiLeasedChildServices{
			ProviderServices: agent.NewProviderServices(raw),
			capture: func(content agent.MessageContent, span agent.SpanInfo) agent.MessageContent {
				captured.Add(1)
				return raw.CaptureMessage(content, span)
			},
		}
		_, err := leased.PersistWorkerNotification(agent.MessageContent{Original: []byte(`{"type":"notice"}`)})
		require.NoError(t, err)
		assert.Equal(t, int32(1), captured.Load(), "PersistWorkerNotification must capture through child lease")
	})

	t.Run("Kimi live span update does not retry failed head write on OutputQueue", func(t *testing.T) {
		t.Parallel()
		rig := newKimiConversationRig(t)
		rig.startPublicTurn(t, kimiMainAgentID, "t-q", 0)
		awaitKimiTestOutput(t, rig.agent.sink)

		queue := agent.OutputQueueFor(rig.agent.sink)
		require.NotNil(t, queue)
		var headCalls atomic.Int32
		queue.Append(agent.OutputWrite{
			Label: "failing head",
			Run: func() error {
				headCalls.Add(1)
				return assert.AnError
			},
		})
		require.ErrorIs(t, queue.Flush(), assert.AnError)
		require.Equal(t, int32(1), headCalls.Load())
		headCalls.Store(0)

		rig.conversationFrame(t, `{"type":"item.started","turn_id":"t-q","item":{"type":"tool_call","item_id":"call_q","step_index":1,"name":"Shell","status":"running","stage":"executing","created_at":"2026-11-18T00:00:00Z","started_at":"2026-11-18T00:00:00Z","input":{}}}`)
		// batch.Prepare flushes once to retain the item; commitConversationBatchState must NOT trigger a second flush.
		assert.Equal(t, int32(1), headCalls.Load(), "Kimi live span update must not flush/retry a failed head write")
	})
}
