package codex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startOrResumeThread must never answer a failed thread/resume with
// thread/start. Codex opens an EMPTY thread for a start, so the fallback
// reported success and left the user with a tab that has no history, no memory
// of the work, and no report of why -- only a warning in the worker log.
func TestCodexStartOrResumeThread(t *testing.T) {
	t.Parallel()

	const timeout = 5 * time.Second

	resume := func(t *testing.T, body agenttest.RPCReply) (codexThreadResult, func() []codexRecordedRequest, error) {
		t.Helper()
		a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
			return body
		})
		thread, err := a.startOrResumeThread(map[string]any{}, "thread-old", timeout)
		return thread, requests, err
	}

	t.Run("adopts the resumed thread and sends no thread/start", func(t *testing.T) {
		t.Parallel()
		thread, requests, err := resume(t, agenttest.RPCReply{Result: json.RawMessage(`{"thread":{"id":"thread-old"},"cwd":"/work","runtimeWorkspaceRoots":["/work"],"model":"gpt-5.6-sol"}`)})
		require.NoError(t, err)
		assert.Equal(t, "thread-old", thread.ID)
		require.NotNil(t, thread.settings[agent.OptionIDModel])
		assert.Equal(t, "gpt-5.6-sol", *thread.settings[agent.OptionIDModel])
		sent := requests()
		require.Len(t, sent, 1, "a resume that holds must not also start a thread")
		assert.Equal(t, "thread/resume", sent[0].Method)
	})

	// codexThreadParams sends a concrete model and omits the account default, and
	// applyThreadResult then adopts whatever model the response reports. The two
	// halves are asserted separately: a row whose stored model equals its response
	// model proves nothing about the second half, so every row here either omits the
	// model on the wire or reports a DIFFERENT model back.
	t.Run("pins concrete models and adopts the reported one", func(t *testing.T) {
		t.Parallel()

		for _, test := range []struct {
			name string
			// storedModel is a.model at launch, and what codexThreadParams reads.
			storedModel string
			// responseModel is the effective model Codex reports back.
			responseModel string
			// wantModelOmitted states the wire shape explicitly, so a row that omits
			// wantModel cannot assert omission by accident. "model" absent and "model"
			// present but empty are different requests, and only the first is correct.
			wantModelOmitted bool
			// resumeID is empty for the thread/start path.
			resumeID   string
			wantMethod string
		}{
			{name: "user selection is pinned and kept", storedModel: "gpt-5.6-luna", responseModel: "gpt-5.6-luna", resumeID: "thread-old", wantMethod: "thread/resume"},
			{name: "retired selection is pinned and clamped by codex", storedModel: "gpt-5.2", responseModel: "gpt-5.6-sol", resumeID: "thread-old", wantMethod: "thread/resume"},
			{name: "interrupted startup default resolves on resume", storedModel: agent.DefaultModelSentinel, responseModel: "gpt-5.6-sol", wantModelOmitted: true, resumeID: "thread-old", wantMethod: "thread/resume"},
			{name: "new session omits the account default", storedModel: agent.DefaultModelSentinel, responseModel: "gpt-5.6-sol", wantModelOmitted: true, wantMethod: "thread/start"},
			{name: "new session pins a concrete model", storedModel: "gpt-5.6-terra", responseModel: "gpt-5.6-terra", wantMethod: "thread/start"},
		} {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()

				a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
					return agenttest.RPCReply{Result: json.RawMessage(`{"thread":{"id":"thread-1"},"cwd":"/work","runtimeWorkspaceRoots":["/work"],"model":"` + test.responseModel + `"}`)}
				})
				a.model = test.storedModel
				params := codexThreadParams(test.storedModel, "/work", codexPermissionSettings{mode: DefaultPermissionMode, profile: ProfileWorkspace}, contracts.CodexOptionDefaultServiceTier, "")

				thread, err := a.startOrResumeThread(params, test.resumeID, timeout)
				require.NoError(t, err)
				a.applyThreadResult(thread)

				sent := requests()
				require.Len(t, sent, 1)
				assert.Equal(t, test.wantMethod, sent[0].Method)
				assert.Equal(t, map[string]any{"model_reasoning_summary": "detailed"}, sent[0].Params["config"])
				if test.resumeID == "" {
					assert.NotContains(t, sent[0].Params, "excludeTurns", "thread/start does not accept the resume-only field")
				} else {
					assert.Equal(t, true, sent[0].Params["excludeTurns"], "thread/resume must skip history hydration")
				}
				if test.wantModelOmitted {
					assert.NotContains(t, sent[0].Params, "model", "the account default lets Codex resolve the model")
				} else {
					assert.Equal(t, test.storedModel, sent[0].Params["model"], "a concrete model is pinned on the wire")
				}
				assert.Equal(t, test.responseModel, a.model, "the agent adopts the model the response reports")
			})
		}
	})

	// An RPC error arrives as a delivered body rather than as a transport error,
	// so the agent's own message is only in the response. The failure must carry
	// it: "carried no thread ID" identifies the symptom and hides the reason.
	t.Run("fails with the agent's own reason when the resume is refused", func(t *testing.T) {
		t.Parallel()
		_, requests, err := resume(t, agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"thread not found"}`)})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "thread-old")
		assert.Contains(t, err.Error(), "thread not found")
		assert.Contains(t, err.Error(), "/clear")
		require.Len(t, requests(), 1, "a refused resume must not start a thread behind the user's back")
	})

	t.Run("fails when the response does not parse", func(t *testing.T) {
		t.Parallel()
		_, requests, err := resume(t, agenttest.RPCReply{Result: json.RawMessage(`not json`)})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "thread-old")
		assert.Contains(t, err.Error(), "/clear")
		require.Len(t, requests(), 1)
	})

	t.Run("fails when the response carries no thread ID", func(t *testing.T) {
		t.Parallel()
		_, requests, err := resume(t, agenttest.RPCReply{Result: json.RawMessage(`{"thread":{}}`)})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "thread-old")
		assert.Contains(t, err.Error(), "/clear")
		require.Len(t, requests(), 1)
	})

	// A launch with no stored thread goes straight to thread/start, which is the
	// only path that mints a new thread now.
	t.Run("starts a thread when there is nothing to resume", func(t *testing.T) {
		t.Parallel()
		a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Result: json.RawMessage(`{"thread":{"id":"thread-new"},"cwd":"/work","runtimeWorkspaceRoots":["/work"],"model":"gpt-5.4"}`)}
		})
		thread, err := a.startOrResumeThread(map[string]any{}, "", timeout)
		require.NoError(t, err)
		assert.Equal(t, "thread-new", thread.ID)
		sent := requests()
		require.Len(t, sent, 1)
		assert.Equal(t, "thread/start", sent[0].Method)
	})

	t.Run("keeps the server reason when thread start fails", func(t *testing.T) {
		t.Parallel()
		a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"model unavailable"}`)}
		})

		_, err := a.startOrResumeThread(map[string]any{}, "", timeout)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "model unavailable")
		require.Len(t, requests(), 1)
	})
}

func TestCodexClearContextStartsFreshThread(t *testing.T) {
	t.Parallel()

	unsubscribed := make(chan struct{})
	a, sink, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
		if method == "thread/unsubscribe" {
			close(unsubscribed)
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		}
		if method == "config/read" {
			return agenttest.RPCReply{Result: json.RawMessage(`{"config":{"developer_instructions":"Answer in English."}}`)}
		}
		require.Equal(t, "thread/start", method)
		return agenttest.RPCReply{Result: json.RawMessage(`{
			"thread":{"id":"thread-new"},
			"cwd":"/work","runtimeWorkspaceRoots":["/work"],"model":"gpt-5.6-sol",
			"reasoningEffort":"medium",
			"approvalPolicy":"never",
			"approvalsReviewer":"user",
			"activePermissionProfile":{"id":":danger-full-access","extends":null}
		}`)}
	})
	a.threadID = "thread-old"
	a.mainTurn.id = "turn-old"
	a.turnSawPlan = true
	a.turnPlanText = "old plan"
	a.turnAssistantText = "old answer"
	a.model = "gpt-5.6-sol"
	a.permissionMode = ModeNever
	a.permissionProfile = ProfileDangerFullAccess
	a.serviceTier = ServiceTierFast

	sessionID, clearErr := a.ClearContext("The port is 4327.")

	require.NoError(t, clearErr)
	assert.Equal(t, "thread-new", sessionID)
	assert.Equal(t, "thread-new", a.threadID)
	assert.Empty(t, a.mainTurn.id)
	assert.False(t, a.turnSawPlan)
	assert.Empty(t, a.turnPlanText)
	assert.Empty(t, a.turnAssistantText)
	assert.Equal(t, ModeNever, a.permissionMode)
	assert.Equal(t, ProfileDangerFullAccess, a.permissionProfile)
	assert.True(t, a.permissionsAcknowledged, "the new thread's response acknowledges its settings")
	assert.Equal(t, "thread-new", sink.LastSessionID())

	<-unsubscribed
	sent := requests()
	require.Len(t, sent, 3)
	assert.Equal(t, "config/read", sent[0].Method)
	sent = sent[1:]
	assert.Equal(t, "thread/start", sent[0].Method)
	assert.NotContains(t, sent[0].Params, "threadId", "a clear must not resume the old thread")
	assert.Equal(t, "clear", sent[0].Params["sessionStartSource"])
	assert.Equal(t, "Answer in English.\n\nThe port is 4327.", sent[0].Params["developerInstructions"], "the new thread has the instructions of the user and the present memory")
	assert.Equal(t, "gpt-5.6-sol", sent[0].Params["model"])
	assert.Equal(t, ModeNever, sent[0].Params["approvalPolicy"])
	assert.Equal(t, codexReviewerUser, sent[0].Params["approvalsReviewer"])
	assert.Equal(t, ProfileDangerFullAccess, sent[0].Params["permissions"])
	assert.NotContains(t, sent[0].Params, "sandbox")
	assert.Equal(t, ServiceTierFast, sent[0].Params["serviceTier"])
	assert.Equal(t, map[string]any{"model_reasoning_summary": "detailed"}, sent[0].Params["config"])
	// The replaced thread is retired, so its frames reach no transcript. The
	// unsubscribe tells Codex to stop sending them, and Codex can then unload
	// the thread.
	assert.Equal(t, "thread/unsubscribe", sent[1].Method)
	assert.Equal(t, "thread-old", sent[1].Params["threadId"])
}

func TestCodexClearContextDoesNotRouteLateChildOutputToTheNewRoot(t *testing.T) {
	t.Parallel()

	a, sink, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{
			"thread":{"id":"thread-new"},
			"cwd":"/work","runtimeWorkspaceRoots":["/work"],"model":"gpt-5.4",
			"reasoningEffort":"high",
			"approvalPolicy":"on-request",
			"approvalsReviewer":"user",
			"activePermissionProfile":{"id":":workspace","extends":null}
		}`)}
	})
	a.threadID = "thread-old"
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"thread-old","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-call","kind":"started","agentThreadId":"old-child","agentPath":"/root/old_child"}}}`)))

	_, clearErr := a.ClearContext("")
	require.NoError(t, clearErr)
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"old-child","turnId":"child-turn","item":{"type":"agentMessage","id":"late-message","text":"LATE_OLD_CHILD_OUTPUT","phase":"final_answer"}}}`)))

	assert.Empty(t, sink.Messages(), "an old child item must not enter the new root transcript")
}

func TestCodexClearContextRejectsAChildRouteThatFinishesLate(t *testing.T) {
	t.Parallel()

	a, baseSink, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{
			"thread":{"id":"thread-new"},
			"cwd":"/work","runtimeWorkspaceRoots":["/work"],"model":"gpt-5.4",
			"reasoningEffort":"high",
			"approvalPolicy":"on-request",
			"approvalsReviewer":"user",
			"activePermissionProfile":{"id":":workspace","extends":null}
		}`)}
	})
	a.threadID = "thread-old"
	blockingSink := &blockingCodexEnsureSink{
		Sink:    baseSink,
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	a.sink = agent.NewProviderServices(blockingSink)
	done := make(chan struct{})
	go func() {
		handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"thread-old","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-call","kind":"started","agentThreadId":"old-child","agentPath":"/root/old_child"}}}`)))
		close(done)
	}()
	<-blockingSink.started

	clearDone := make(chan error, 1)
	go func() {
		_, clearErr := a.ClearContext("")
		clearDone <- clearErr
	}()
	close(blockingSink.release)
	clearErr := <-clearDone
	require.NoError(t, clearErr)
	<-done

	a.Mu.Lock()
	_, oldRouteReturned := a.collabChildren["old-child"]
	a.Mu.Unlock()
	assert.False(t, oldRouteReturned, "a completed old-thread write cannot repopulate the new context")
}

func testCodexThreadResponse(id, model string, effort, serviceTier, approvalPolicy, approvalsReviewer, activePermissionProfile json.RawMessage) codexThreadResponse {
	response := codexThreadResponse{
		Model:                   model,
		Effort:                  effort,
		ServiceTier:             serviceTier,
		ApprovalPolicy:          approvalPolicy,
		ApprovalsReviewer:       approvalsReviewer,
		ActivePermissionProfile: activePermissionProfile,
	}
	response.Thread.ID = id
	return response
}

func TestCodexThreadResultAppliesConfirmedSettings(t *testing.T) {
	t.Parallel()

	result, err := newCodexThreadResult(testCodexThreadResponse(
		"thread-1",
		"gpt-5.6-sol",
		json.RawMessage(`"medium"`),
		json.RawMessage(`"fast"`),
		json.RawMessage(`"on-request"`),
		json.RawMessage(`"user"`),
		json.RawMessage(`{"id":":workspace","extends":null}`),
	))
	require.NoError(t, err)

	a := &Agent{
		model:             "gpt-5.6-luna",
		serviceTier:       contracts.CodexOptionDefaultServiceTier,
		permissionMode:    ModeNever,
		permissionProfile: ProfileReadOnly,
	}
	a.applyThreadResult(result)

	assert.Equal(t, "gpt-5.6-sol", a.model)
	assert.Empty(t, a.effort, "the reported level is the configured level, never the selection")
	assert.Equal(t, "medium", a.configuredEffort)
	assert.Equal(t, ServiceTierFast, a.serviceTier)
	assert.Equal(t, ModeAskForApproval, a.permissionMode)
	assert.Equal(t, ProfileWorkspace, a.permissionProfile)
}

// TestCodexThreadResultReadsThePermissionMode pins how the approval policy and the
// approvals reviewer that Codex reports fold into one LeapMux permission mode.
func TestCodexThreadResultReadsThePermissionMode(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		policy   json.RawMessage
		reviewer json.RawMessage
		want     string
	}{
		{name: "approve for me", policy: json.RawMessage(`"on-request"`), reviewer: json.RawMessage(`"auto_review"`), want: ModeApproveForMe},
		{name: "ask for approval", policy: json.RawMessage(`"on-request"`), reviewer: json.RawMessage(`"user"`), want: ModeAskForApproval},
		{name: "an absent reviewer reads as the user", policy: json.RawMessage(`"on-request"`), want: ModeAskForApproval},
		{name: "a reviewer on never reviews nothing", policy: json.RawMessage(`"never"`), reviewer: json.RawMessage(`"auto_review"`), want: ModeNever},
		{name: "a reviewer on untrusted reviews nothing", policy: json.RawMessage(`"untrusted"`), reviewer: json.RawMessage(`"auto_review"`), want: ModeUnlessTrusted},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result, err := newCodexThreadResult(testCodexThreadResponse("thread-1", "gpt-5.6-sol", nil, nil, test.policy, test.reviewer, nil))
			require.NoError(t, err)
			a := &Agent{permissionMode: "prior"}
			a.applyThreadResult(result)
			assert.Equal(t, test.want, a.permissionMode)
		})
	}
}

// TestCodexThreadResultKeepsTheRequestedProfile covers the two profile answers that
// carry no id: Codex reports null for a thread on the legacy sandbox settings, and
// an absent field says nothing. Both keep the requested profile.
func TestCodexThreadResultKeepsTheRequestedProfile(t *testing.T) {
	t.Parallel()

	for _, raw := range []json.RawMessage{nil, json.RawMessage(`null`), json.RawMessage(`{"id":""}`)} {
		result, err := newCodexThreadResult(testCodexThreadResponse("thread-1", "gpt-5.6-sol", nil, nil, nil, nil, raw))
		require.NoError(t, err)
		a := &Agent{permissionProfile: ProfileReadOnly}
		a.applyThreadResult(result)
		assert.Equalf(t, ProfileReadOnly, a.permissionProfile, "activePermissionProfile %s", raw)
	}

	custom, err := newCodexThreadResult(testCodexThreadResponse("thread-1", "gpt-5.6-sol", nil, nil, nil, nil,
		json.RawMessage(`{"id":"my-profile","extends":":workspace"}`)))
	require.NoError(t, err)
	a := &Agent{permissionProfile: ProfileReadOnly}
	a.applyThreadResult(custom)
	assert.Equal(t, "my-profile", a.permissionProfile, "a config.toml profile is adopted by its id")
}

func TestCodexThreadResultRejectsAnInvalidProfile(t *testing.T) {
	t.Parallel()

	_, err := newCodexThreadResult(testCodexThreadResponse("thread-1", "gpt-5.6-sol", nil, nil, nil, nil, json.RawMessage(`42`)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "activePermissionProfile")
}

func TestCodexThreadResultPreservesTurnOnlySettings(t *testing.T) {
	t.Parallel()

	result, err := newCodexThreadResult(testCodexThreadResponse(
		"thread-1",
		"gpt-5.6-sol",
		json.RawMessage(`"high"`),
		nil,
		nil,
		nil,
		nil,
	))
	require.NoError(t, err)

	a := &Agent{effort: "low"}
	a.applyThreadResult(result)

	assert.Equal(t, "low", a.effort,
		"thread/start does not accept effort, so its response must not replace an explicit turn setting")
}

func TestCodexThreadResultNullSettingsUseProviderDefaults(t *testing.T) {
	t.Parallel()

	result, err := newCodexThreadResult(testCodexThreadResponse(
		"thread-1",
		"gpt-5.6-sol",
		json.RawMessage(`null`),
		json.RawMessage(`null`),
		json.RawMessage(`null`),
		nil,
		json.RawMessage(`null`),
	))
	require.NoError(t, err)

	a := &Agent{
		effort:      agent.EffortHigh,
		serviceTier: ServiceTierFast,
	}
	a.applyThreadResult(result)

	assert.Equal(t, agent.EffortHigh, a.effort)
	assert.Equal(t, contracts.CodexOptionDefaultServiceTier, a.serviceTier)
	assert.Equal(t, "", a.permissionMode, "a null policy keeps the unset mode, which has no lifecycle default")
	assert.Equal(t, "", a.permissionProfile)

	absent := &Agent{configuredEffort: "low"}
	absent.applyThreadResult(result)
	assert.Equal(t, "", absent.effort,
		"a null effort means that no config sets one; Auto is a choice, so nothing stores it for an agent that holds no effort")
	assert.Equal(t, "", absent.configuredEffort, "the new thread's null replaces the configured level of the earlier one")
}

// Auto is the user's choice to run the model's default. thread/start, thread/resume,
// thread/fork and a context clear report the level of the config TOML, which Auto
// ignores, so no lifecycle response may replace it. The first turn/start states Auto.
func TestCodexThreadResultKeepsAHeldAuto(t *testing.T) {
	t.Parallel()

	for _, reported := range []json.RawMessage{json.RawMessage(`"medium"`), json.RawMessage(`null`)} {
		t.Run(string(reported), func(t *testing.T) {
			t.Parallel()
			result, err := newCodexThreadResult(testCodexThreadResponse("thread-1", "gpt-5.6-sol", reported, nil, nil, nil, nil))
			require.NoError(t, err)
			a := &Agent{effort: agent.EffortAuto}
			a.applyThreadResult(result)
			assert.Equal(t, agent.EffortAuto, a.effort)
		})
	}
}

// A lifecycle response reports the configured level for every selection: thread/start
// states no effort, and a resume applies the configuration again. The agent keeps the
// level apart from the selection, and the new thread forgets the level that the old
// thread echoed.
func TestCodexThreadResultStoresTheConfiguredLevelApart(t *testing.T) {
	t.Parallel()

	result, err := newCodexThreadResult(testCodexThreadResponse("thread-1", "gpt-5.6-sol", json.RawMessage(`"high"`), nil, nil, nil, nil))
	require.NoError(t, err)
	for _, selection := range []string{"", agent.EffortAuto, "low"} {
		a := &Agent{effort: selection, echoedEffort: "xhigh"}
		a.applyThreadResult(result)
		assert.Equal(t, selection, a.effort, "selection %q", selection)
		assert.Equal(t, "high", a.configuredEffort, "selection %q", selection)
		assert.Empty(t, a.echoedEffort, "selection %q", selection)
	}
}

func TestCodexThreadResultDistinguishesWhitespaceAndNull(t *testing.T) {
	t.Parallel()
	for _, value := range []string{" \n\t", " \nnull\t"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			raw := json.RawMessage(value)
			result, err := newCodexThreadResult(testCodexThreadResponse("thread-1", "gpt-5.6-sol", raw, raw, raw, nil, raw))
			require.NoError(t, err)
			for _, key := range []string{agent.OptionIDEffort, contracts.CodexOptionServiceTier, agent.OptionIDPermissionMode, contracts.CodexOptionPermissionProfile} {
				setting, present := result.settings[key]
				assert.Equal(t, strings.Contains(value, "null"), present, key)
				assert.Nil(t, setting, key)
			}
		})
	}
}

func TestCodexThreadResultPreservesGranularApprovalPolicy(t *testing.T) {
	t.Parallel()

	result, err := newCodexThreadResult(testCodexThreadResponse(
		"thread-1",
		"gpt-5.6-sol",
		nil,
		nil,
		json.RawMessage(`{"granular":{"sandboxApproval":true}}`),
		json.RawMessage(`"user"`),
		nil,
	))
	require.NoError(t, err)

	a := &Agent{permissionMode: DefaultPermissionMode}
	a.applyThreadResult(result)

	assert.Equal(t, DefaultPermissionMode, a.permissionMode)
}

func TestCodexResumeReplacesPreviousRoots(t *testing.T) {
	t.Parallel()
	for _, cwd := range []string{"/original", "/moved"} {
		t.Run(cwd, func(t *testing.T) {
			t.Parallel()
			a, _, requests := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
				// A cold resume retains the prior extra when the request omits the list.
				roots := []string{cwd, "/previous"}
				if _, ok := request.Params["runtimeWorkspaceRoots"]; ok {
					roots = []string{cwd}
				}
				result, err := json.Marshal(map[string]any{"thread": map[string]string{"id": "prior"}, "model": "gpt-5.4", "cwd": cwd, "runtimeWorkspaceRoots": roots})
				if err != nil {
					panic(err)
				}
				return agenttest.RPCReply{Result: result}
			})
			a.workingDir = cwd
			_, err := a.startOrResumeThread(map[string]any{"cwd": cwd}, "prior", time.Second)
			require.NoError(t, err)
			require.Len(t, requests(), 1)
			require.Equal(t, []any{cwd}, requests()[0].Params["runtimeWorkspaceRoots"])
		})
	}
}

func TestCodexClearRefusesInvalidRoots(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		result       string
		errorField   string
		retireThread string
	}{
		{
			name:         "stale roots",
			result:       `{"thread":{"id":"unexpected"},"model":"gpt-5.4","cwd":"/work","runtimeWorkspaceRoots":["/work","/prior"]}`,
			errorField:   "different working folders",
			retireThread: "unexpected",
		},
		{
			name:         "malformed roots before identity",
			result:       `{"runtimeWorkspaceRoots":{"path":"/work"},"thread":{"id":"unexpected"},"model":"gpt-5.4","cwd":"/work"}`,
			errorField:   "runtimeWorkspaceRoots",
			retireThread: "unexpected",
		},
		{
			name:         "malformed cwd",
			result:       `{"thread":{"id":"unexpected"},"model":"gpt-5.4","cwd":42,"runtimeWorkspaceRoots":["/work"]}`,
			errorField:   "cwd",
			retireThread: "unexpected",
		},
		{
			name:       "malformed roots with the current thread identity",
			result:     `{"thread":{"id":"original"},"model":"gpt-5.4","cwd":"/work","runtimeWorkspaceRoots":true}`,
			errorField: "runtimeWorkspaceRoots",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			replyDelivered := make(chan struct{})
			var a *Agent
			a, sink, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
				switch method {
				case "thread/unsubscribe":
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				case "turn/start":
					feedCodexLines(a,
						`{"method":"turn/started","params":{"threadId":"original","turn":{"id":"next-turn"}}}`,
						`{"method":"item/completed","params":{"threadId":"original","turnId":"next-turn","item":{"id":"reply","type":"agentMessage","text":"still here"}}}`,
						`{"method":"turn/completed","params":{"threadId":"original","turn":{"id":"next-turn","status":"completed"}}}`,
					)
					close(replyDelivered)
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				case "thread/start":
					return agenttest.RPCReply{Result: json.RawMessage(tc.result)}
				default:
					panic("unexpected Codex method " + method)
				}
			})
			a.workingDir = "/work"
			a.threadID = "original"
			sink.UpdateSessionID("original")
			_, err := a.ClearContext("")
			require.ErrorContains(t, err, tc.errorField)
			require.Equal(t, "original", a.threadID)
			require.NoError(t, agenttest.SendInput(a, "continue here", nil))
			select {
			case <-replyDelivered:
			case <-testutil.DeadlineContext(t).Done():
				t.Fatal("the retained native context did not complete the turn")
			}
			sent := requests()
			if tc.retireThread != "" {
				require.Len(t, sent, 3)
				require.Equal(t, "thread/unsubscribe", sent[1].Method)
				require.Equal(t, tc.retireThread, sent[1].Params["threadId"])
			} else {
				require.Len(t, sent, 2)
			}
			require.Equal(t, "thread/start", sent[0].Method)
			last := sent[len(sent)-1]
			require.Equal(t, "turn/start", last.Method)
			require.Equal(t, "original", last.Params["threadId"])
			require.Condition(t, func() bool {
				for _, message := range sink.Messages() {
					if message.AgentSessionID == "original" && strings.Contains(string(message.Content), "still here") {
						return true
					}
				}
				return false
			}, "the retained thread must receive the next reply")
		})
	}
}
