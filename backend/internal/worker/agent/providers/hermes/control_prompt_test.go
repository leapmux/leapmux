package hermes

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func questionFrame(t *testing.T, list ...any) []byte {
	t.Helper()
	return agenttest.MustJSON(t, object{"id": "srq-1", "method": "clarify", "params": object{"questions": list}})
}

func TestReadAnApproval(t *testing.T) {
	t.Parallel()
	prompt := agenttest.ControlPromptOf(hermesProvider{}, agenttest.MustJSON(t, approval("p1"))).GetPermission()
	require.NotNil(t, prompt)
	assert.Equal(t, "rm -rf ./x", prompt.GetCommand())
	assert.Equal(t, "deletes files", prompt.GetReason())
	assert.Equal(t, []string{"once", "session", "always", "deny"}, agenttest.PermissionOptionIDs(prompt.GetOptions()))
	always := prompt.GetOptions()[2]
	assert.Contains(t, always.GetName(), "every Hermes chat", "the rule reaches further than in other agents")
	assert.Equal(t, leapmuxv1.PermissionScope_PERMISSION_SCOPE_USER, always.GetScope())
	assert.Equal(t, leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, prompt.GetOptions()[3].GetKind())

	narrow := approval("p1")
	narrow["choices"] = []string{"deny", "once", "later"}
	prompt = agenttest.ControlPromptOf(hermesProvider{}, agenttest.MustJSON(t, narrow)).GetPermission()
	assert.Equal(t, []string{"once", "deny"}, agenttest.PermissionOptionIDs(prompt.GetOptions()), "only the offered choices appear")
}

// The chat draws the title, the command, and the reason. A usual command keeps the prompt that it had, and the title of
// another approval says what it asks.
// Hermes sends one of these texts with each command while its approvals are manual, so a short view leaves it out. Every
// other text says something about the command.
func TestReadTheReasonOfAnApproval(t *testing.T) {
	t.Parallel()
	const manual = "Asked because approvals are set to Manual and no saved approval for this chat or profile covers this. A session approval covers only the chat it was given in."
	require.Contains(t, standardReasons, manual)
	call := func(why any) *leapmuxv1.PermissionCall {
		card := approval("p1")
		card["why"], card["runs_on"] = why, "local"
		return agenttest.ControlPromptOf(hermesProvider{}, agenttest.MustJSON(t, card)).GetPermission().GetCall()
	}
	for _, reason := range standardReasons {
		got := call(reason)
		assert.True(t, got.GetIsStandardReason(), reason)
		assert.Equal(t, "why", got.GetReasonArgument())
		assert.JSONEq(t, string(agenttest.MustJSON(t, object{"why": reason})), got.GetInputJson(), "the dialog shows the complete reason")
	}
	for name, reason := range map[string]string{
		// prompt_reason in approval/provenance.py joins these.
		"a saved approval for a part": manual + " A saved approval already covers pipe to shell (session approval, this chat only), but not upload.",
		"a saved rule":                manual + " This profile's saved rule `chmod 777 …` does not match this exact command.",
		"a chained command":           manual + " This profile's saved rule `git push` cannot match it: saved command rules never apply to commands joined with shell operators.",
		"an addition without a space": manual + "\n",
		"an addition before it":       "Careful. " + manual,
		"its first sentence alone":    "Asked because approvals are set to Manual and no saved approval for this chat or profile covers this.",
		"smart review":                "Asked because smart review could not clear this on its own and no saved approval for this chat or profile covers it. A session approval covers only the chat it was given in.",
		"a risk":                      "Asked because smart review judged this risky, so only a one-time answer is offered.",
		"one run at a time":           "Asked because this kind of command is approved one run at a time, so saved approvals never cover it.",
		"a real warning":              "This deletes files in /srv/data.",
	} {
		got := call(reason)
		assert.False(t, got.GetIsStandardReason(), name)
		assert.Equal(t, "why", got.GetReasonArgument(), name)
	}
	for name, why := range map[string]any{"no text": []string{manual}, "a blank text": " \n", "none": nil} {
		assert.False(t, call(why).GetIsStandardReason(), name)
	}
}

func TestReadTheKindOfAnApproval(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		kind  any
		title string
	}{
		"none":           {nil, "terminal"},
		"a command":      {"command", "terminal"},
		"a new schedule": {"schedule", "New schedule"},
		"a changed one":  {"schedule_edit", "Change of a schedule"},
		"a folder":       {"access", "Access to a folder"},
		"a host":         {"network", "Access to a host"},
		"a later kind":   {"payment", "payment"},
	} {
		request := approval("p1")
		request["approval_kind"], request["runs_on"] = c.kind, "device"
		prompt := agenttest.ControlPromptOf(hermesProvider{}, agenttest.MustJSON(t, request)).GetPermission()
		require.NotNil(t, prompt, name)
		assert.Equal(t, c.title, prompt.GetTitle(), name)
		assert.Equal(t, "rm -rf ./x", prompt.GetCommand(), name)
		assert.Equal(t, "deletes files", prompt.GetReason(), name)
		assert.Empty(t, prompt.GetInputJson(), name)
		assert.Contains(t, prompt.GetCall().GetInputJson(), `"runs_on":"device"`, name)
	}
}

// The chat keeps the label that Hermes writes in place of a command, and no form of it gets an automatic answer.
func TestReadAnApprovalWithoutACommand(t *testing.T) {
	t.Parallel()
	for label, description := range map[string]string{
		"<write to ~/.ssh/config>":        "Write to SSH client config file(s): ~/.ssh/config.",
		"<write to a, b>":                 "Write to shell startup file(s): a, b.",
		"<deploy> (plugin approval rule)": "Deploys the site",
		`write_file {"path": "/r/a.txt"}`: `approvals.tools rule "write_file" asks before this call`,
	} {
		request := approval("p1")
		request["command"], request["description"] = label, description
		payload := agenttest.MustJSON(t, request)
		prompt := agenttest.ControlPromptOf(hermesProvider{}, payload).GetPermission()
		require.NotNil(t, prompt, label)
		assert.Equal(t, "terminal", prompt.GetTitle(), label)
		assert.Equal(t, label, prompt.GetCommand(), label)
		assert.Equal(t, description, prompt.GetReason(), label)
		assert.Empty(t, prompt.GetInputJson(), label)
		assert.True(t, prompt.GetFileChanges() != nil || prompt.GetCall().GetIncomplete(), "%s: the user must look at it", label)
		_, ok := hermesProvider{}.ShellCommandOf(agent.NewControlRequestInput(payload))
		assert.False(t, ok, label)
	}
}

func TestReadQuestions(t *testing.T) {
	t.Parallel()
	value := func(text string) *string { return &text }
	agenttest.RequireProto(t, &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{Questions: []*leapmuxv1.ControlQuestion{
		{Id: "q1", Question: "Color?", AllowEmpty: true, Options: []*leapmuxv1.QuestionOption{
			{Value: value("Red"), Label: "Red", Description: "Recommended"}, {Value: value("Blue"), Label: "Blue"},
		}},
		{Id: "q2", Question: "Toppings?", AllowEmpty: true, MultiSelect: true, Options: []*leapmuxv1.QuestionOption{{Value: value("A"), Label: "A"}}},
	}}}}, agenttest.ControlPromptOf(hermesProvider{}, questionFrame(t,
		object{"qid": "q1", "question": "Color?", "choices": []string{"Red (Recommended)", "Blue"}},
		object{"qid": "q2", "question": "Toppings?", "choices": []string{"A"}, "multi_select": true},
	)))
	single := agenttest.ControlPromptOf(hermesProvider{}, agenttest.MustJSON(t, object{"kind": "clarify", "prompt_id": "p1", "question": "Name?"})).GetQuestion()
	require.Len(t, single.GetQuestions(), 1)
	assert.Equal(t, "Name?", single.GetQuestions()[0].GetQuestion())
	assert.False(t, single.GetQuestions()[0].GetAllowEmpty())
	assert.Empty(t, single.GetQuestions()[0].GetOptions())
}

func TestRequestsThatCannotBeRead(t *testing.T) {
	t.Parallel()
	question := object{"qid": "q1", "question": "Which?"}
	for name, payload := range map[string][]byte{
		"not json":               []byte("not json"),
		"an empty object":        []byte("{}"),
		"an approval of nothing": agenttest.MustJSON(t, object{"kind": "approval", "prompt_id": "p1", "choices": []string{"later"}}),
		"a question of nothing":  agenttest.MustJSON(t, object{"kind": "clarify", "prompt_id": "p1"}),
		"a later kind":           agenttest.MustJSON(t, object{"kind": "vote", "prompt_id": "p1"}),
		"another request":        agenttest.MustJSON(t, object{"id": "srq-1", "method": "later", "params": object{}}),
		"a sudo without an id":   agenttest.MustJSON(t, object{"method": "sudo", "params": object{}}),
		"no questions":           questionFrame(t),
		"a question without id":  questionFrame(t, object{"question": "Which?"}),
		"a question of blanks":   questionFrame(t, object{"qid": "q1", "question": " "}),
		"a repeated id":          questionFrame(t, question, question),
	} {
		agenttest.RequireProto(t, agent.UnrecognizedControlPrompt(), agenttest.ControlPromptOf(hermesProvider{}, payload), name)
	}
}

// answerOf returns the native answer that a decision gives.
func answerOf(t *testing.T, payload []byte, decision *leapmuxv1.ControlDecision) (object, string) {
	t.Helper()
	key, ok := hermesProvider{}.ControlRequestKey(payload, testSession)
	require.True(t, ok)
	answer, err := agenttest.AnswerControl(hermesProvider{}, payload, key, decision)
	require.NoError(t, err)
	resolution := agenttest.ResolveAnswer(hermesProvider{}, payload, key, answer)
	assert.False(t, resolution.Withhold, "the own answer of the provider must pass its own check")
	return jsonOf(t, agent.DecodeControlInnerResponse(answer.Content)), answer.FollowUp
}

func TestAnswerAnApproval(t *testing.T) {
	t.Parallel()
	payload := agenttest.MustJSON(t, approval("p1"))
	answer, followUp := answerOf(t, payload, agenttest.PermissionDecision("always", ""))
	assert.Equal(t, object{"choice": "always"}, answer)
	assert.Empty(t, followUp)
	answer, followUp = answerOf(t, payload, agenttest.PermissionDecision("deny", "Use git clean."))
	assert.Equal(t, object{"choice": "deny"}, answer)
	assert.Equal(t, "Use git clean.", followUp, "Hermes takes no reason, so it becomes the next message")
	_, followUp = answerOf(t, payload, agenttest.PermissionDecision("deny", " \n"))
	assert.Empty(t, followUp)
	_, err := agenttest.AnswerControl(hermesProvider{}, payload, "hermes:prompt:p1", agenttest.PermissionDecision("later", ""))
	require.Error(t, err)
}

func TestAnswerQuestions(t *testing.T) {
	t.Parallel()
	set := questionFrame(t,
		object{"qid": "q1", "question": "Color?", "choices": []string{"Red (Recommended)", "Blue"}},
		object{"qid": "q2", "question": "Toppings?", "choices": []string{"A", "B"}, "multi_select": true},
		object{"qid": "q3", "question": "Name?"},
	)
	answer, _ := answerOf(t, set, agenttest.QuestionDecision(
		agenttest.QuestionAnswer("", "Red"), agenttest.QuestionAnswer("C", "A", "B"), agenttest.QuestionAnswer("Ann"),
	))
	values := answer["answers"].(object)
	assert.Equal(t, "Red", values["q1"], "Hermes accepts the choice without its mark")
	var toppings []string
	require.NoError(t, json.Unmarshal([]byte(values["q2"].(string)), &toppings))
	assert.ElementsMatch(t, []string{"A", "B", "C"}, toppings)
	assert.Equal(t, "Ann", values["q3"])

	answer, _ = answerOf(t, set, agenttest.QuestionDecision(agenttest.QuestionAnswer("", "Blue"), agenttest.QuestionAnswer(""), agenttest.QuestionAnswer("")))
	assert.Equal(t, object{"q1": "Blue", "q2": nil, "q3": nil}, answer["answers"], "null skips a question")

	answer, followUp := answerOf(t, set, agenttest.CancelQuestions("Do something else."))
	assert.Equal(t, object{"answers": object{}}, answer)
	assert.Equal(t, "Do something else.", followUp)

	single := agenttest.MustJSON(t, object{"kind": "clarify", "prompt_id": "p1", "question": "Name?"})
	answer, _ = answerOf(t, single, agenttest.QuestionDecision(agenttest.QuestionAnswer("Ann")))
	assert.Equal(t, object{"answer": "Ann"}, answer)
	answer, _ = answerOf(t, single, agenttest.CancelQuestions(""))
	assert.Equal(t, object{"answer": ""}, answer)
}

func TestAnswerAnUnreadablePrompt(t *testing.T) {
	t.Parallel()
	_, err := hermesProvider{}.AnswerControlRequest(agent.ControlAnswerInput{Prompt: agent.UnrecognizedControlPrompt()})
	assert.Error(t, err)
}

func TestProviderPreservesRawControlResponses(t *testing.T) {
	t.Parallel()
	agenttest.AssertPreservesTheResponseWithoutARequest(t, hermesProvider{})
	agenttest.AssertWithholdsTheResponseForAMalformedRequest(t, hermesProvider{})
}

// Nothing but an offered choice may reach Hermes.
func TestAnAnswerThatTheRequestDoesNotOfferIsWithheld(t *testing.T) {
	t.Parallel()
	narrow := approval("p1")
	narrow["choices"] = []string{"once", "deny"}
	approvalPayload := agenttest.MustJSON(t, narrow)
	single := agenttest.MustJSON(t, object{"kind": "clarify", "prompt_id": "p1", "question": "Name?"})
	set := questionFrame(t, object{"qid": "q1", "question": "Color?"})
	for name, tc := range map[string]struct {
		payload []byte
		answer  any
		want    string
	}{
		"a choice that is not offered":   {approvalPayload, object{"choice": "always"}, agent.RefusalUnofferedOption(leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, "always")},
		"a text for an approval":         {approvalPayload, object{"answer": "yes"}, agent.RefusalNoDecision},
		"an approval without a decision": {approvalPayload, object{}, agent.RefusalNoDecision},
		"a choice for a question":        {single, object{"choice": "once"}, agent.RefusalNoDecision},
		"a set without answers":          {set, object{"choice": "once"}, agent.RefusalNoDecision},
		"an answer to another question":  {set, object{"answers": object{"q9": "A"}}, agent.RefusalAnswersDoNotFit},
		"a later kind":                   {agenttest.MustJSON(t, object{"kind": "vote", "prompt_id": "p1"}), object{"choice": "once"}, agent.RefusalUnreadableRequest},
		"an unreadable set":              {questionFrame(t), object{"answers": object{}}, agent.RefusalUnreadableRequest},
		"a choice for a password":        {valueFrame(t, "sudo", object{"command": "ls"}), object{"choice": "once"}, agent.RefusalNoDecision},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			key, ok := hermesProvider{}.ControlRequestKey(tc.payload, testSession)
			require.True(t, ok)
			resolution := agenttest.ResolveAnswer(hermesProvider{}, tc.payload, key, agent.ControlAnswer{Content: agent.ControlResponseEnvelope(key, tc.answer)})
			assert.True(t, resolution.Withhold)
			assert.EqualError(t, resolution.Refusal(), tc.want)
		})
	}
}

func TestControlRequestKeyNeedsAnIdentity(t *testing.T) {
	t.Parallel()
	for _, payload := range []string{"", "{}", `{"prompt_id":7}`, `{"id":""}`, "not json"} {
		_, ok := hermesProvider{}.ControlRequestKey([]byte(payload), testSession)
		assert.False(t, ok, payload)
	}
}

func valueFrame(t *testing.T, method string, params object) []byte {
	t.Helper()
	return agenttest.MustJSON(t, object{"id": "srq-1", "method": method, "params": params})
}

func secretDialog(title, message string, timeout int64) *leapmuxv1.ControlPrompt {
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{
		Title: title, Message: message, Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET, TimeoutMs: &timeout,
	}}}
}

func TestReadRequestsForAValue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		payload []byte
		want    *leapmuxv1.ControlPrompt
	}{
		"a sudo password": {
			valueFrame(t, "sudo", object{"session_id": testSession, "command": "sudo apt install jq"}),
			secretDialog("Sudo password", "Hermes runs this command with sudo: sudo apt install jq", 120_000),
		},
		"a sudo password for no stated command": {
			valueFrame(t, "sudo", object{}),
			secretDialog("Sudo password", "Hermes runs a command with sudo.", 120_000),
		},
		"a secret": {
			valueFrame(t, "secret", object{"env_var": "TENOR_API_KEY", "prompt": "Tenor API key", "metadata": object{"help": "https://example.com"}}),
			secretDialog("Tenor API key", "Hermes saves the value as TENOR_API_KEY in the .env file of its profile. The model does not see it.", 120_000),
		},
		"a secret without a prompt": {
			valueFrame(t, "secret", object{"env_var": "TENOR_API_KEY", "prompt": ""}),
			secretDialog("Value of TENOR_API_KEY", "Hermes saves the value as TENOR_API_KEY in the .env file of its profile. The model does not see it.", 120_000),
		},
		"a master password": {
			valueFrame(t, "vault.unlock_prompt", object{"backend": "bitwarden", "display_name": "Bitwarden"}),
			secretDialog("Unlock Bitwarden", "Hermes asks for the master password of Bitwarden, to use your saved logins in this session.", 120_000),
		},
		"a master password of a manager without a display name": {
			valueFrame(t, "vault.unlock_prompt", object{"backend": "bitwarden", "display_name": ""}),
			secretDialog("Unlock bitwarden", "Hermes asks for the master password of bitwarden, to use your saved logins in this session.", 120_000),
		},
		"a one-time code": {
			valueFrame(t, "vault.code", object{"site": "example.com", "hint": "Sent to the phone that ends in 12."}),
			secretDialog("One-time code for example.com", "Sent to the phone that ends in 12.", 180_000),
		},
		"a one-time code of no stated site": {
			valueFrame(t, "vault.code", object{"site": nil, "hint": nil}),
			secretDialog("One-time code", "Enter the code that the site sent you.", 180_000),
		},
		"a login to save": {
			valueFrame(t, "vault.save_login", object{"origin": "https://example.com", "site": "example.com"}),
			&leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{
				Mode: "form", Title: "Save a login for example.com", SchemaJson: loginSchema,
				Message: "Hermes saves this login in your password manager and signs in to https://example.com with it.",
			}}},
		},
	} {
		agenttest.RequireProto(t, tc.want, agenttest.ControlPromptOf(hermesProvider{}, tc.payload), name)
		assert.True(t, controlprompt.AsksSecret(agent.ReadControlPrompt(hermesProvider{}, agent.NewControlRequestInput(tc.payload))), name)
	}
}

func TestTheLoginFormAsksForAPassword(t *testing.T) {
	t.Parallel()
	prompt := agent.ReadControlPrompt(hermesProvider{}, agent.NewControlRequestInput(valueFrame(t, "vault.save_login", object{"origin": "https://example.com", "site": "example.com"})))
	agenttest.RequireProto(t, &leapmuxv1.ElicitationFieldRule{Key: "password", Secret: true}, prompt.GetElicitation().GetFieldRules()[0])
	assert.Len(t, prompt.GetElicitation().GetFieldRules(), 1, "the identifier is no secret")
	var schema struct {
		Required []string `json:"required"`
	}
	require.NoError(t, json.Unmarshal([]byte(prompt.GetElicitation().GetSchemaJson()), &schema))
	assert.Equal(t, []string{"identifier", "password"}, schema.Required)
}

func TestAnswerARequestForAValue(t *testing.T) {
	t.Parallel()
	sudo := valueFrame(t, "sudo", object{"command": "ls"})
	submit := leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT
	answer, followUp := answerOf(t, sudo, agenttest.DialogDecision(submit, "hunter2 "))
	assert.Equal(t, object{"value": "hunter2 "}, answer, "the value reaches Hermes as the user typed it")
	assert.Empty(t, followUp)
	answer, _ = answerOf(t, sudo, agenttest.DialogDecision(submit, ""))
	assert.Equal(t, object{"value": ""}, answer, "an empty value skips the request")
	answer, _ = answerOf(t, sudo, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL, ""))
	assert.Equal(t, object{"value": ""}, answer, "a cancel skips the request")

	login := valueFrame(t, "vault.save_login", object{"origin": "https://example.com", "site": "example.com"})
	accept := leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT
	answer, _ = answerOf(t, login, agenttest.ElicitationDecision(accept, `{"identifier":"ada@example.com","password":"hunter2"}`))
	assert.JSONEq(t, `{"identifier":"ada@example.com","password":"hunter2"}`, answer["value"].(string))
	for _, action := range []leapmuxv1.ElicitationAction{leapmuxv1.ElicitationAction_ELICITATION_ACTION_DECLINE, leapmuxv1.ElicitationAction_ELICITATION_ACTION_CANCEL} {
		answer, _ = answerOf(t, login, agenttest.ElicitationDecision(action, ""))
		assert.Equal(t, object{"value": ""}, answer, action)
	}
}

func TestRefuseAnAnswerThatDoesNotFitTheRequestForAValue(t *testing.T) {
	t.Parallel()
	sudo := valueFrame(t, "sudo", object{"command": "ls"})
	login := valueFrame(t, "vault.save_login", object{"origin": "https://example.com", "site": "example.com"})
	accept := leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT
	for name, tc := range map[string]struct {
		payload  []byte
		decision *leapmuxv1.ControlDecision
	}{
		"a confirmation of a password": {sudo, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_CONFIRM, "")},
		"a password of two lines":      {sudo, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, "a\nb")},
		"a permission for a password":  {sudo, agenttest.PermissionDecision("once", "")},
		"a login without a password":   {login, agenttest.ElicitationDecision(accept, `{"identifier":"ada","password":""}`)},
		"a login of no password":       {login, agenttest.ElicitationDecision(accept, `{"identifier":"ada"}`)},
		"a login of no identifier":     {login, agenttest.ElicitationDecision(accept, `{"password":"hunter2"}`)},
		"a login of a number":          {login, agenttest.ElicitationDecision(accept, `{"identifier":7,"password":"hunter2"}`)},
		"an accept of no login":        {login, agenttest.ElicitationDecision(accept, "")},
	} {
		_, err := agenttest.AnswerControl(hermesProvider{}, tc.payload, "hermes:request:srq-1", tc.decision)
		assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, name)
	}
}

// The Worker stores the answer that the redacted decision builds, so that answer
// must hold the placeholder and nothing of the secret.
func TestTheRedactedAnswerHoldsNoSecret(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		payload  []byte
		decision *leapmuxv1.ControlDecision
	}{
		"a sudo password": {valueFrame(t, "sudo", object{"command": "ls"}), agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, "hunter2")},
		"a login": {
			valueFrame(t, "vault.save_login", object{"origin": "https://example.com", "site": "example.com"}),
			agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, `{"identifier":"ada","password":"hunter2"}`),
		},
	} {
		input := agent.NewControlRequestInput(tc.payload)
		prompt := agent.ReadControlPrompt(hermesProvider{}, input)
		redacted, err := agent.RedactControlDecision(prompt, tc.decision)
		require.NoError(t, err, name)
		answer, err := hermesProvider{}.AnswerControlRequest(agent.ControlAnswerInput{Request: input, RequestID: "hermes:request:srq-1", Prompt: prompt, Decision: redacted})
		require.NoError(t, err, name)
		assert.NotContains(t, string(answer.Content), "hunter2", name)
		assert.Contains(t, string(answer.Content), agent.SecretPlaceholder, name)
	}
}
