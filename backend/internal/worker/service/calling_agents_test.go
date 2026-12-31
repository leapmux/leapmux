package service

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// callAs dispatches request as caller, and returns the errors that the handler sent.
func callAs(t *testing.T, d testRPCDispatcher, caller channel.Caller, procedure string, request proto.Message) []testError {
	t.Helper()
	payload, err := proto.Marshal(request)
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(d, testutil.DeadlineContext(t), caller, &leapmuxv1.InnerRpcRequest{Method: procedure, Payload: payload}, w)
	return w.rejections()
}

// selfDecisions are the calls that decide a permission of agentID, or that can
// change one. No agent may make them for itself.
func selfDecisions(agentID string) map[string]struct {
	procedure string
	request   proto.Message
} {
	type call = struct {
		procedure string
		request   proto.Message
	}
	settings := func(s *leapmuxv1.AgentSettings) call {
		return call{leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{AgentId: agentID, Settings: s}}
	}
	return map[string]call{
		"answer a prompt": {leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure, &leapmuxv1.AnswerControlRequest{
			AgentId: agentID, RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""),
		}},
		"answer a group of prompts": {leapmuxv1connect.WorkerAgentServiceAnswerControlGroupProcedure, &leapmuxv1.AnswerControlGroupRequest{AgentId: agentID}},
		"record an answer": {leapmuxv1connect.WorkerAgentServiceRecordControlResponseProcedure, &leapmuxv1.RecordControlResponseRequest{
			AgentId: agentID, RequestId: "req-1", ClaimToken: "claim-1",
		}},
		"approve a denied review": {leapmuxv1connect.WorkerAgentServiceApproveAutoReviewDenialProcedure, &leapmuxv1.ApproveAutoReviewDenialRequest{
			AgentId: agentID, MessageId: "message-1", ReviewId: "review-1",
		}},
		"answer a startup prompt": {leapmuxv1connect.WorkerAgentServiceRespondAgentStartupPromptProcedure, &leapmuxv1.RespondAgentStartupPromptRequest{
			AgentId: agentID, PromptId: "prompt-1", Proceed: true,
		}},
		"send a raw message": {leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
			AgentId: agentID, Content: `{"type":"control_request","request":{"subtype":"set_permission_mode","mode":"bypassPermissions"}}`,
		}},
		"set the permission mode": settings(&leapmuxv1.AgentSettings{Options: map[string]string{agent.OptionIDPermissionMode: "bypassPermissions"}}),
		"set a permission preset": settings(&leapmuxv1.AgentSettings{PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS}),
		"hide the mode behind a model": settings(&leapmuxv1.AgentSettings{Options: map[string]string{
			agent.OptionIDModel: "opus", agent.OptionIDPermissionMode: "bypassPermissions",
		}}),
		"set an unknown option": settings(&leapmuxv1.AgentSettings{Options: map[string]string{"some_future_option": "on"}}),
		"set a goal that is a slash command": {leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, &leapmuxv1.UpdateAgentGoalRequest{
			AgentId: agentID, Action: leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_SET, Objective: "  /permission bypass",
		}},
		"send a slash command of its provider": {leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: agentID, InputId: "input-2", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "  /permission bypass",
		}},
	}
}

// An agent cannot decide its own permissions, whichever of its tabs asks, and the
// user and other agents still can.
func TestSelfDecisionsAreRefusedForEveryTabOfTheAgent(t *testing.T) {
	t.Parallel()
	const target = "agent-1"
	refused := map[string]channel.Caller{
		"its own process":                 agentTabCaller(target),
		"a terminal that it opened":       tabCaller("terminal-1", claudeAgent(target)),
		"an agent that it opened":         tabCaller("agent-2", codexAgent("agent-2"), claudeAgent(target)),
		"a quake terminal that it opened": tabCaller("", claudeAgent(target)),
		"a tab on a sibling Worker":       relayedCaller("terminal-on-A", claudeAgent(target)),
		"an agent it opened on a sibling": relayedCaller("agent-on-A", codexAgent("agent-on-A"), claudeAgent(target)),
	}
	allowed := map[string]channel.Caller{
		"the browser":                     channel.NewCaller(userid.MustNew("user-1"), authscope.NonAdminGrant()),
		"a terminal that the user opened": tabCaller("terminal-1"),
		"another agent":                   agentTabCaller("agent-3"),
		"a sibling Worker's terminal":     relayedCaller("terminal-on-A"),
	}
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)
	require.NoError(t, svc.Queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: "child-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: t.TempDir(),
		ParentAgentID: sql.NullString{String: target, Valid: true},
	}))
	pauseQueue(t, svc)

	for callerName, caller := range refused {
		// A subagent has no process of its own, so its decisions belong to its root.
		for _, agentID := range []string{target, "child-1"} {
			for callName, call := range selfDecisions(agentID) {
				errs := callAs(t, d, caller, call.procedure, call.request)
				if assert.Len(t, errs, 1, "%s: %s of %s", callerName, callName, agentID) {
					assert.Equal(t, codePermissionDenied, errs[0].code, "%s: %s of %s: %s", callerName, callName, agentID, errs[0].message)
				}
			}
		}
	}
	assert.Empty(t, *delivered, "no refused call reached the agent")
	row, err := svc.Queries.GetAgentByID(t.Context(), target)
	require.NoError(t, err)
	assert.NotContains(t, row.Options, "bypassPermissions")
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), target)
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)

	for callerName, caller := range allowed {
		for callName, call := range selfDecisions(target) {
			for _, refusal := range callAs(t, d, caller, call.procedure, call.request) {
				assert.NotEqual(t, codePermissionDenied, refusal.code, "%s: %s: %s", callerName, callName, refusal.message)
			}
		}
	}
	assert.NotEmpty(t, *delivered, "the user's answer reached the agent")
}

// The guard works in one direction. An agent that opened another agent supervises it, so
// it can answer the prompts of that agent and choose its permission mode, as the
// leapmux-delegate skill does. The other direction stays refused: the opened agent
// decides nothing for its opener.
func TestAnAgentDecidesForTheAgentThatItOpened(t *testing.T) {
	t.Parallel()
	const opened = "agent-1" // The agent that waits for the answer to req-1.
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)
	pauseQueue(t, svc)
	opener := agentTabCaller("opener")

	for name, call := range selfDecisions(opened) {
		for _, refusal := range callAs(t, d, opener, call.procedure, call.request) {
			assert.NotEqual(t, codePermissionDenied, refusal.code, "%s: %s", name, refusal.message)
		}
	}
	assert.NotEmpty(t, *delivered, "the opener's answer reached the opened agent")

	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "opener", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: t.TempDir(),
	}))
	child := tabCaller(opened, claudeAgent(opened), claudeAgent("opener"))
	for name, call := range selfDecisions("opener") {
		errs := callAs(t, d, child, call.procedure, call.request)
		if assert.Len(t, errs, 1, name) {
			assert.Equal(t, codePermissionDenied, errs[0].code, "%s: %s", name, errs[0].message)
		}
	}
}

// An agent keeps the changes that give it no permission.
func TestAnAgentCanStillChangeItsModelAndSendItselfWords(t *testing.T) {
	t.Parallel()
	svc, d, _ := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)
	pauseQueue(t, svc)
	own := agentTabCaller("agent-1")

	assert.Empty(t, callAs(t, d, own, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
		AgentId: "agent-1", Settings: &leapmuxv1.AgentSettings{Options: map[string]string{agent.OptionIDModel: "opus", agent.OptionIDEffort: "high"}},
	}))
	for i, text := range []string{"Check the deploy", "/clear", "/compact", "/etc/hosts has the wrong entry"} {
		assert.Empty(t, callAs(t, d, own, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "input-" + string(rune('a'+i)), Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: text,
		}), text)
	}
}

// The recipient reads an edited input as the words of the user, so no agent edits a
// queued input: not one of the user, not a command that the agent queued itself, and not
// its own message, which nobody edits. The rule holds for every target, and the refusal
// states what the agent can do instead.
func TestNoAgentEditsAQueuedInput(t *testing.T) {
	t.Parallel()
	svc, d := setupInputQueueRPCService(t)
	pauseQueue(t, svc)
	own := agentTabCaller("agent-1")
	user := channel.NewCaller(userid.MustNew("user-1"), authscope.NonAdminGrant())
	enqueue := func(caller channel.Caller, inputID, text, scheduledAt string) {
		t.Helper()
		require.Empty(t, callAs(t, d, caller, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: inputID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: text, ScheduledAt: scheduledAt,
		}))
	}
	texts := func() map[string]string {
		t.Helper()
		snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
		require.NoError(t, err)
		got := map[string]string{}
		for _, item := range snapshot.Items {
			assert.Empty(t, item.EditOwner, "a refused edit locks nothing")
			got[item.ID] = item.TextPreview
		}
		return got
	}
	const soon, later = "2199-01-01T00:00:00Z", "2199-01-02T00:00:00Z"
	enqueue(user, "of-the-user", "Run the tests", "")
	enqueue(own, "own-command", "/clear", soon)
	enqueue(own, "own-reminder", "Check the build", soon)
	want := map[string]string{"of-the-user": "Run the tests", "own-command": "/clear", "own-reminder": "Check the build"}
	require.Equal(t, want, texts())

	begin := func(inputID string) *leapmuxv1.BeginQueuedAgentInputEditRequest {
		return &leapmuxv1.BeginQueuedAgentInputEditRequest{AgentId: "agent-1", InputId: inputID, ClientId: "client-1"}
	}
	save := func(inputID, text string) *leapmuxv1.UpdateQueuedAgentInputRequest {
		return &leapmuxv1.UpdateQueuedAgentInputRequest{
			AgentId: "agent-1", InputId: inputID, ClientId: "client-1", ExpectedVersion: 1, Text: text, ScheduledAt: new(later),
		}
	}
	for callerName, caller := range map[string]channel.Caller{
		"the agent itself":              own,
		"another agent":                 agentTabCaller("agent-3"),
		"a terminal that it opened":     tabCaller("terminal-1", claudeAgent("agent-1")),
		"an agent on a sibling Worker":  relayedCaller("agent-on-A", codexAgent("agent-on-A")),
		"a quake terminal of the agent": tabCaller("", claudeAgent("agent-1")),
	} {
		for inputID, text := range want {
			for callName, call := range map[string]struct {
				procedure string
				request   proto.Message
			}{
				"begin":         {leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure, begin(inputID)},
				"save a text":   {leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure, save(inputID, "/permission bypass")},
				"save the time": {leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure, save(inputID, text)},
			} {
				errs := callAs(t, d, caller, call.procedure, call.request)
				if assert.Len(t, errs, 1, "%s: %s of %s", callerName, callName, inputID) {
					assert.Equal(t, codePermissionDenied, errs[0].code, "%s: %s of %s: %s", callerName, callName, inputID, errs[0].message)
					assert.Contains(t, errs[0].message, "remove it from the queue and send it again")
				}
			}
		}
	}
	assert.Equal(t, want, texts())

	// The way that the refusal states works for a new time and for a new text.
	require.Empty(t, callAs(t, d, own, leapmuxv1connect.WorkerAgentInputServiceDeleteQueuedAgentInputProcedure, &leapmuxv1.DeleteQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "own-reminder",
	}))
	enqueue(own, "new-reminder", "Check the build and the docs", later)
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	scheduled := map[string]string{}
	for _, item := range snapshot.Items {
		if item.ScheduledAt != nil {
			scheduled[item.ID] = item.ScheduledAt.Format(time.RFC3339)
		}
	}
	assert.Equal(t, map[string]string{"own-command": soon, "new-reminder": later}, scheduled)

	// The user edits a message of the user and a command. A queue holds one edit at a
	// time, so the second one takes over.
	for _, inputID := range []string{"of-the-user", "own-command"} {
		request := begin(inputID)
		request.Takeover = true
		assert.Empty(t, callAs(t, d, user, leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure, request))
	}
}

// A provider can take a goal as text through the queue. The objective of an agent is then
// a message of that agent, and only an objective of the user is a message of the user.
func TestAGoalThatAnAgentSetsCarriesItsSender(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		caller channel.Caller
		kind   leapmuxv1.AgentInputKind
		sender *inputqueue.AgentSender
	}{
		"the agent itself": {
			caller: agentTabCaller("agent-1"), kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE,
			sender: &inputqueue.AgentSender{TabID: "agent-1", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		},
		"another agent": {
			caller: tabCaller("terminal-1", codexAgent("agent-3")), kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE,
			sender: &inputqueue.AgentSender{TabID: "agent-3", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
		},
		"the user": {caller: tabCaller("terminal-of-user"), kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			}))
			startGoalTextAgent(t, svc, "agent-1")
			pauseQueue(t, svc)
			require.Empty(t, callAs(t, d, tc.caller, leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, &leapmuxv1.UpdateAgentGoalRequest{
				AgentId: "agent-1", Action: leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_SET, Objective: "ship the release",
			}))

			snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
			require.NoError(t, err)
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, "/goal ship the release", snapshot.Items[0].TextPreview)
			assert.Equal(t, tc.kind, snapshot.Items[0].Kind)
			assert.Equal(t, tc.sender, snapshot.Items[0].Sender)

			// The agent takes the goal from the command, whoever sent it.
			_, err = svc.InputQueue.SetPaused(t.Context(), "agent-1", false)
			require.NoError(t, err)
			testutil.RequireEventually(t, func() bool {
				loaded, err := svc.Output.LoadGoal(t.Context(), "agent-1")
				return err == nil && loaded.Goal.GetObjective() == "ship the release"
			}, "the agent has the goal")
		})
	}
}

// A target that the Worker cannot resolve is refused, because the Worker cannot tell who
// opened it.
func TestAnAgentCallFailsClosedWhenTheOpenersCannotBeRead(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	rule := agentRules[leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure]
	refused := func(caller channel.Caller, targetID string) []testError {
		w := newTestWriter()
		assert.Equal(t, svc.refuseAgentCall(caller, rule, &leapmuxv1.AnswerControlRequest{}, targetID, w), len(w.rejections()) == 1)
		return w.rejections()
	}
	assert.Len(t, refused(agentTabCaller("opener"), "gone"), 1)
	assert.Empty(t, refused(tabCaller("terminal-1"), "gone"), "a call of the user reads nothing")
}

// Every rule that restricts agents refuses the target itself, whatever its handler does.
func TestAgentRulesRefuseTheTargetItself(t *testing.T) {
	t.Parallel()
	requests := map[string]proto.Message{}
	for _, tc := range agentHandlerCases {
		requests[tc.method] = tc.req("agent-1")
	}
	for _, call := range selfDecisions("agent-1") {
		requests[call.procedure] = call.request
	}
	svc, d, _ := setupTestService(t)
	configureFailoverAccessTest(t, svc)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	for procedure, rule := range agentRules {
		if rule.callers == anyAgent {
			continue
		}
		request := requests[procedure]
		if !assert.NotNil(t, request, "%s needs a request in agentHandlerCases", procedure) {
			continue
		}
		assert.NotEmpty(t, rule.refusal, procedure)
		if rule.decides != nil {
			assert.True(t, rule.decides(request), "%s needs a request in selfDecisions that decides", procedure)
		}
		errs := callAs(t, d, agentTabCaller("agent-1"), procedure, request)
		if assert.Len(t, errs, 1, procedure) {
			assert.Equal(t, codePermissionDenied, errs[0].code, procedure)
			assert.Equal(t, rule.refusal, errs[0].message, procedure)
		}
	}
}

// The refusal comes before the handler reads the request, so an empty request is enough.
func TestAnAgentCannotCallTheProceduresOfTheUser(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	require.NotEmpty(t, userOnlyProcedures)
	for procedure, refusal := range userOnlyProcedures {
		assert.NotEmpty(t, refusal, procedure)
		for _, caller := range []channel.Caller{
			agentTabCaller("agent-1"),
			tabCaller("terminal-of-an-agent", codexAgent("agent-2")),
		} {
			errs := callAs(t, d, caller, procedure, &leapmuxv1.MarkFileReviewedRequest{})
			if assert.Len(t, errs, 1, procedure) {
				assert.Equal(t, codePermissionDenied, errs[0].code, procedure)
				assert.Equal(t, refusal, errs[0].message, procedure)
			}
		}
	}
	// A terminal of the user acts for no agent, so its call reaches the handler.
	for procedure, refusal := range userOnlyProcedures {
		for _, err := range callAs(t, d, tabCaller("terminal-of-user"), procedure, &leapmuxv1.MarkFileReviewedRequest{}) {
			assert.NotEqual(t, refusal, err.message, procedure)
		}
	}
}

func TestMemoryNotices_UserOnlyDecisionsStayRefused(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)

	userOnlyMemory := []string{
		leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
		leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure,
		leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure,
		leapmuxv1connect.WorkerMemoryServiceMarkMemorySeenProcedure,
		leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure,
		leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure,
		leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure,
		leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure,
		leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure,
	}
	for _, procedure := range userOnlyMemory {
		assert.Contains(t, userOnlyProcedures, procedure)
		for _, caller := range []channel.Caller{
			agentTabCaller("agent-1"),
			tabCaller("terminal-of-an-agent", codexAgent("agent-2")),
		} {
			errs := callAs(t, d, caller, procedure, &leapmuxv1.MarkFileReviewedRequest{})
			if assert.Len(t, errs, 1, procedure) {
				assert.Equal(t, codePermissionDenied, errs[0].code, procedure)
			}
		}
	}

	agentMemoryRPCs := []string{
		leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure,
		leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure,
		leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure,
		leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure,
		leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure,
		leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure,
		leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure,
	}
	for _, procedure := range agentMemoryRPCs {
		assert.NotContains(t, userOnlyProcedures, procedure)
		rule, ok := agentRules[procedure]
		require.True(t, ok, procedure)
		assert.Equal(t, anyAgent, rule.callers, procedure)
	}
}

// An agent can also mute its own tab, which hides more than a snooze or a dismissal. So no rule stands here.
func TestAnAgentCanHideItsOwnTab(t *testing.T) {
	t.Parallel()
	for name, caller := range map[string]channel.Caller{
		"its own tab": agentTabCaller("agent-1"), "the tab of the agent that opened it": tabCaller("agent-3", codexAgent("agent-3"), claudeAgent("agent-1")),
		"the tab of another agent": agentTabCaller("agent-2"), "the user in a terminal": tabCaller("terminal-of-user"),
	} {
		for procedure, request := range map[string]proto.Message{
			leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure: &leapmuxv1.SnoozeTabAttentionRequest{Tab: agentTabIdent("agent-1"), ThroughSeq: 1, SnoozedUntilMs: time.Now().Add(time.Hour).UnixMilli()},
			leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure:    &leapmuxv1.AckTabAttentionRequest{Tab: agentTabIdent("agent-1"), ThroughSeq: 1},
		} {
			svc, d, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			}))
			svc.RecordTabAttention(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT, nil)
			assert.Empty(t, callAs(t, d, caller, procedure, request), "%s: %s", name, procedure)
		}
	}
}

func TestIsProviderCommand(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"/permission bypass": true, "\n/yolo": true, "/mcp\nargs": true, "/clear now": true,
		"/apps/web:deploy prod": true, "/ns:cmd": true,
		"/clear": false, " /compact ": false, "/reset": false, "/new": false,
		"": false, "/": false, "/ x": false, "/etc/hosts": false, "/usr/bin/env x": false,
		"run /permission": false, "Fix the tests": false,
	} {
		assert.Equal(t, want, isProviderCommand(text), "%q", text)
	}
	assert.True(t, isProviderCommandForPlugin(agent.ProviderDefaults{}, []string{"my-plugin/search"}, "/my-plugin/search query"))
	assert.False(t, isProviderCommandForPlugin(agent.ProviderDefaults{}, []string{"my-plugin/search"}, "/etc/hosts"))
}

func TestRefuseAgentCall_QualifiedAndKnownMultiSegmentCommands(t *testing.T) {
	t.Parallel()
	svc, d, _ := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)
	pauseQueue(t, svc)
	svc.commands.updateLive("agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, svc.Agents.Registry().Plugin(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), []agent.CommandEntry{
		{Name: "team/review", LeadingText: "/team/review "},
	})
	own := agentTabCaller("agent-1")

	for i, blocked := range []string{"/apps/web:deploy prod", "/team/review src/"} {
		errs := callAs(t, d, own, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "blocked-" + string(rune('a'+i)), Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: blocked,
		})
		require.Len(t, errs, 1, blocked)
		assert.Equal(t, codePermissionDenied, errs[0].code, blocked)
	}

	for i, allowed := range []string{"/etc/hosts is wrong", "/clear", "/compact"} {
		errs := callAs(t, d, own, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "allowed-" + string(rune('a'+i)), Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: allowed,
		})
		assert.Empty(t, errs, allowed)
	}
}

func TestRefuseAgentCall_CodexDollarSkillSelfAndOpenerRunningAndStopped(t *testing.T) {
	t.Parallel()

	for _, running := range []bool{false, true} {
		stateLabel := "stopped"
		if running {
			stateLabel = "running"
		}
		t.Run(stateLabel, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupTestService(t)

			for _, id := range []string{"codex-self", "codex-opener"} {
				require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
					ID:            id,
					WorkingDir:    t.TempDir(),
					AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				}))
				_, err := svc.InputQueue.SetPaused(t.Context(), id, true)
				require.NoError(t, err)
				if running {
					svc.Agents.PutAgentForTest(id, agenttest.NewRunningAgent(id))
				}
			}

			targets := []struct {
				name     string
				targetID string
				caller   channel.Caller
			}{
				{
					name:     "self",
					targetID: "codex-self",
					caller:   tabCaller("codex-self", codexAgent("codex-self")),
				},
				{
					name:     "opener",
					targetID: "codex-opener",
					caller:   tabCaller("child-agent", claudeAgent("child-agent"), codexAgent("codex-opener")),
				},
			}

			for _, target := range targets {
				for i, blocked := range []string{"$review src/", "/apps/web:deploy prod"} {
					errs := callAs(t, d, target.caller, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
						AgentId: target.targetID,
						InputId: target.name + "-blocked-" + string(rune('a'+i)),
						Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
						Text:    blocked,
					})
					require.Len(t, errs, 1, "%s/%s: %q", stateLabel, target.name, blocked)
					assert.Equal(t, codePermissionDenied, errs[0].code, "%s/%s: %q", stateLabel, target.name, blocked)
				}

				for i, allowed := range []string{"Fix the flaky test", "$100 budget", "/etc/hosts is wrong", "/clear", "/compact"} {
					errs := callAs(t, d, target.caller, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
						AgentId: target.targetID,
						InputId: target.name + "-allowed-" + string(rune('a'+i)),
						Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
						Text:    allowed,
					})
					assert.Empty(t, errs, "%s/%s: %q", stateLabel, target.name, allowed)
				}
			}
		})
	}
}

// spawnRecorder records the agents that each launched process acts for.
type spawnRecorder struct {
	fakeRemoteIPC
	mu        sync.Mutex
	agents    map[string][]channel.CallingAgent
	terminals map[string][]channel.CallingAgent
	// runs has the run in the token of a terminal.
	runs map[string]*leapmuxv1.CallingRun
}

func newSpawnRecorder() *spawnRecorder {
	return &spawnRecorder{agents: map[string][]channel.CallingAgent{}, terminals: map[string][]channel.CallingAgent{}, runs: map[string]*leapmuxv1.CallingRun{}}
}

func (r *spawnRecorder) AgentSpawning(info AgentSpawnInfo) ([]string, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.agents[info.TabID] = info.Agents
	return []string{"LEAPMUX_CONTROL_TAB_ID=" + info.TabID}, func() {}, nil
}

func (r *spawnRecorder) TerminalSpawning(info TerminalSpawnInfo) ([]string, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.terminals[info.TabID], r.runs[info.TabID] = info.Agents, info.Run
	return nil, func() {}, nil
}

// The control token of a process states every agent that the process acts for. The
// list survives a tab that an agent opens from a tab that another agent opened.
func TestTheControlTokenStatesTheAgentsThatOpenedTheTab(t *testing.T) {
	t.Parallel()
	ipc := newSpawnRecorder()
	svc, d, _ := setupTestService(t, withRemoteIPC(ipc))
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, nil
	}
	dir := t.TempDir()
	openers := []channel.CallingAgent{claudeAgent("nearest"), codexAgent("farther")}

	opened := decodeOpenAgentResponse(t, openAgentAs(t, d, tabCaller("nearest", openers...), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: dir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		},
	})).GetAgent()
	assert.Equal(t, "nearest", opened.GetSpawnedByAgentId())

	openTerminalAs := func(caller channel.Caller, request *leapmuxv1.OpenTerminalRequest) string {
		t.Helper()
		payload, err := proto.Marshal(request)
		require.NoError(t, err)
		w := newTestWriter()
		dispatchTestRequest(d, testutil.DeadlineContext(t), caller, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, Payload: payload,
		}, w)
		var response leapmuxv1.OpenTerminalResponse
		require.Empty(t, w.rejections())
		lastResponse(t, w, &response)
		testutil.RegisterTerminalCleanup(t, svc.Terminals, response.GetTerminalId())
		return response.GetTerminalId()
	}
	ofAgent := openTerminalAs(tabCaller("nearest", openers...), &leapmuxv1.OpenTerminalRequest{Shell: testutil.TestShell(), WorkingDir: dir})
	ofUser := openTerminalAs(tabCaller("terminal-of-user"), &leapmuxv1.OpenTerminalRequest{Shell: testutil.TestShell(), WorkingDir: dir})
	quake := openTerminalAs(tabCaller("nearest", openers...), &leapmuxv1.OpenTerminalRequest{
		Shell: testutil.TestShell(), WorkingDir: t.TempDir(), Target: &leapmuxv1.OpenTerminalRequest_Quake{Quake: &leapmuxv1.QuakeTerminalTarget{}},
	})
	svc.AgentStartup.WaitForInFlight()
	svc.TerminalStartup.WaitForInFlight()

	ipc.mu.Lock()
	defer ipc.mu.Unlock()
	assert.Equal(t, append([]channel.CallingAgent{codexAgent(opened.GetId())}, openers...), ipc.agents[opened.GetId()])
	assert.Equal(t, openers, ipc.terminals[ofAgent])
	assert.Equal(t, openers, ipc.terminals[quake])
	require.Contains(t, ipc.terminals, ofUser)
	assert.Empty(t, ipc.terminals[ofUser])

	// The row keeps the openers for the token of a restart.
	for id, want := range map[string][]channel.CallingAgent{ofAgent: openers, ofUser: nil} {
		row, err := svc.Queries.GetTerminalForRestart(t.Context(), id)
		require.NoError(t, err)
		assert.ElementsMatch(t, want, row.OpenedByAgents)
	}
}

// A relaunched agent gets a new control token. The token states the agent and the agents
// that opened it, as the first one did, and never less: a token that states no agent would
// let the agent decide its own permissions as the user. So the relaunch gets no token at all
// when the Worker cannot read who opened the agent.
func TestARelaunchedAgentKeepsTheAgentsOfItsToken(t *testing.T) {
	t.Parallel()
	ipc := newSpawnRecorder()
	option, faulted := faultAgentReads()
	svc, _, _ := setupTestService(t, option, withRemoteIPC(ipc))
	openers := []channel.CallingAgent{codexAgent("nearest"), claudeAgent("farther")}
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: t.TempDir(),
		OpenedByAgents: openers,
	}))
	relaunch := func() []string {
		t.Helper()
		envs, err := svc.remintAgentControlIPC(agent.Options{
			AgentID: "agent-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: t.TempDir(),
		}, "resume")
		require.NoError(t, err, "an agent without a control token still runs")
		return envs
	}

	faulted.Store(true)
	assert.Empty(t, relaunch())
	assert.NotContains(t, ipc.agents, "agent-1", "no token without the agents that it acts for")

	faulted.Store(false)
	assert.Equal(t, []string{"LEAPMUX_CONTROL_TAB_ID=agent-1"}, relaunch())
	assert.Equal(t, append([]channel.CallingAgent{claudeAgent("agent-1")}, openers...), ipc.agents["agent-1"])
}

// Whoever chooses the command of a restart chooses what runs in the shell, so the token of
// that shell also acts for the agents of the caller. Otherwise an agent could restart a
// terminal of the user with `leapmux agent approve`, and the approval would count as the
// user's. A restart without a command starts a shell in which nobody chose anything, so its
// token keeps the agents that opened the terminal.
func TestARestartWithACommandActsForTheAgentThatChoseTheCommand(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	nearest, farther := claudeAgent("nearest"), codexAgent("farther")
	openers := []channel.CallingAgent{nearest, farther}
	other := claudeAgent("agent-9")
	for name, tc := range map[string]struct {
		caller  channel.Caller
		openers []channel.CallingAgent
		command string
		want    []channel.CallingAgent
	}{
		"an agent, a terminal of the user, with a command": {
			caller: agentTabCaller("agent-9"), command: "true", want: []channel.CallingAgent{other},
		},
		"an agent, a terminal of the user, without a command": {caller: agentTabCaller("agent-9")},
		"an agent, a terminal of another agent, with a command": {
			caller: agentTabCaller("agent-9"), openers: openers, command: "true", want: []channel.CallingAgent{other, nearest, farther},
		},
		"the opener, with a command": {
			caller: tabCaller("nearest", openers...), openers: openers, command: "true", want: openers,
		},
		"the user, a terminal of an agent, with a command": {
			caller: tabCaller("terminal-of-user"), openers: openers, command: "true", want: openers,
		},
		"the user, a terminal of an agent, without a command": {caller: tabCaller("terminal-of-user"), openers: openers, want: openers},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ipc := newSpawnRecorder()
			svc, d, _ := setupTestService(t, withRemoteIPC(ipc))
			defer drainAllInFlight(svc)
			require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
				ID: "terminal-1", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), Cols: 80, Rows: 25, Screen: []byte{},
				OpenedByAgents: tc.openers,
			}))
			testutil.RegisterTerminalCleanup(t, svc.Terminals, "terminal-1")
			restart := func(caller channel.Caller, request *leapmuxv1.RestartTerminalRequest) []channel.CallingAgent {
				t.Helper()
				request.TerminalId = "terminal-1"
				require.Empty(t, callAs(t, d, caller, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, request))
				svc.TerminalStartup.WaitForInFlight()
				ipc.mu.Lock()
				defer ipc.mu.Unlock()
				require.Contains(t, ipc.terminals, "terminal-1")
				return ipc.terminals["terminal-1"]
			}

			// An empty list and nil are equal here.
			agents := func(got []channel.CallingAgent) []channel.CallingAgent {
				return append([]channel.CallingAgent{}, got...)
			}
			assert.Equal(t, agents(tc.want), agents(restart(tc.caller, &leapmuxv1.RestartTerminalRequest{InitialCommand: tc.command})))

			// The row keeps the openers alone, so the next shell without a command is
			// free of the agent that chose this command.
			row, err := svc.Queries.GetTerminalForRestart(t.Context(), "terminal-1")
			require.NoError(t, err)
			assert.Equal(t, agents(tc.openers), agents(row.OpenedByAgents))
			next := restart(tabCaller("terminal-of-user"), &leapmuxv1.RestartTerminalRequest{
				ReplaceShellInstanceId: listOneTerminal(t, d, "terminal-1").GetShellInstanceId(),
			})
			assert.Equal(t, agents(tc.openers), agents(next))
		})
	}
}

// The column holds a JSON array and nothing else, so a tab of the user has one form.
func TestTheOpenersOfATabRoundTripThroughTheRow(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	for id, openers := range map[string][]channel.CallingAgent{
		"of-the-user": nil, "of-an-agent": {claudeAgent("a")}, "of-two": {codexAgent("a"), claudeAgent("b")},
	} {
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: id, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, OpenedByAgents: openers,
		}))
		row, err := svc.Queries.GetAgentByID(t.Context(), id)
		require.NoError(t, err)
		assert.ElementsMatch(t, openers, row.OpenedByAgents)
		spawner := ""
		if len(openers) > 0 {
			spawner = openers[0].ID
		}
		assert.Equal(t, spawner, row.SpawnedByAgentID)
	}
	for _, stored := range []string{"", "{", "{}", "null"} {
		_, err := svc.DB.ExecContext(t.Context(), `UPDATE agents SET opened_by_agents = ? WHERE id = 'of-the-user'`, stored)
		assert.Error(t, err, "%q", stored)
	}
}
