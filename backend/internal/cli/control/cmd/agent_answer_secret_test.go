package cmd

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

// secretAsker answers each prompt for a secret with the next of answers, and
// records the label of each prompt.
type secretAsker struct {
	answers []string
	labels  []string
}

func (a *secretAsker) ask(label string) (string, error) {
	a.labels = append(a.labels, label)
	if len(a.answers) == 0 {
		return "", errors.New("the test gave no more secrets")
	}
	answer := a.answers[0]
	a.answers = a.answers[1:]
	return answer, nil
}

func secretDialogPrompt() *leapmuxv1.ControlPrompt {
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{
		Title: "Sudo password", Message: "Hermes runs this command with sudo: sudo ls", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET,
	}}}
}

// loginPrompt is a form with a secret password, as Hermes asks to save a login.
func loginPrompt() *leapmuxv1.ControlPrompt {
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{
		Mode:       "form",
		SchemaJson: `{"type":"object","properties":{"identifier":{"type":"string"},"password":{"type":"string","format":"password"},"pin":{"type":"string"}},"required":["identifier","password"]}`,
		FieldRules: []*leapmuxv1.ElicitationFieldRule{{Key: "password", Secret: true}, {Key: "pin", Secret: true}},
	}}}
}

func TestAnswerDecision_ASecretDialogTakesTheSecretFromThePrompt(t *testing.T) {
	asker := &secretAsker{answers: []string{"hunter2 "}}
	got, err := answerDecision(secretDialogPrompt(), answerSpec{askSecret: asker.ask})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, Value: "hunter2 "}), got)
	assert.Equal(t, []string{"Sudo password"}, asker.labels, "the prompt states the title of the dialog")

	asker = &secretAsker{answers: []string{""}}
	got, err = answerDecision(secretDialogPrompt(), answerSpec{askSecret: asker.ask})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT}), got, "an empty secret skips the request")
}

func TestAnswerDecision_ASecretDialogRefusesASecretOnTheCommandLine(t *testing.T) {
	asker := &secretAsker{answers: []string{"unused"}}
	_, err := answerDecision(secretDialogPrompt(), answerSpec{texts: []string{"hunter2"}, askSecret: asker.ask})
	requireUsage(t, err, "no argument takes")
	assert.Contains(t, cli.FromError(err).Hints[0], "type the secret at its prompt")
	assert.NotContains(t, err.Error(), "hunter2", "the error must not repeat the secret")
	assert.Empty(t, asker.labels, "a refused command line prompts for nothing")

	_, err = answerDecision(secretDialogPrompt(), answerSpec{})
	requireUsage(t, err, "cannot prompt")

	_, err = answerDecision(secretDialogPrompt(), answerSpec{askSecret: (&secretAsker{}).ask})
	require.EqualError(t, err, "the test gave no more secrets", "the prompt's own failure reaches the caller")

	_, err = answerDecision(secretDialogPrompt(), answerSpec{askSecret: (&secretAsker{answers: []string{"a\nb"}}).ask})
	requireUsage(t, err, "one line")
}

func TestApproveAndDenyOfASecretDialog(t *testing.T) {
	_, err := approveDecision(secretDialogPrompt(), planSettings{})
	requireUsage(t, err, "asks for a secret")
	got, err := denyDecision(secretDialogPrompt(), "", nil)
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL}), got)
}

func TestAnswerDecision_AFormTakesItsSecretFieldsFromThePrompt(t *testing.T) {
	asker := &secretAsker{answers: []string{"hunter2", ""}}
	got, err := answerDecision(loginPrompt(), answerSpec{fields: []string{"identifier=ada@example.com"}, askSecret: asker.ask})
	require.NoError(t, err)
	assert.Equal(t, []string{"password", "pin"}, asker.labels, "each secret field is asked in the order of the schema")
	var content map[string]any
	require.NoError(t, json.Unmarshal([]byte(got.GetElicitation().GetContentJson()), &content))
	assert.Equal(t, map[string]any{"identifier": "ada@example.com", "password": "hunter2"}, content, "an empty optional secret is left out")

	_, err = answerDecision(loginPrompt(), answerSpec{fields: []string{"identifier=ada", "password=hunter2"}, askSecret: (&secretAsker{}).ask})
	requireUsage(t, err, `field "password" is a secret`)
	assert.NotContains(t, err.Error(), "hunter2")

	_, err = answerDecision(loginPrompt(), answerSpec{fields: []string{"identifier=ada"}, askSecret: (&secretAsker{answers: []string{"", ""}}).ask})
	requireUsage(t, err, "the form requires password")
	assert.Contains(t, cli.FromError(err).Hints, `type each secret at the prompt of "leapmux agent answer <agent> <request>"`)
}

func TestApproveDecision_AFormWithARequiredSecretNeedsTheAnswerCommand(t *testing.T) {
	_, err := approveDecision(loginPrompt(), planSettings{})
	requireUsage(t, err, "the form requires identifier, password")
	assert.Contains(t, cli.FromError(err).Hints, `type each secret at the prompt of "leapmux agent answer <agent> <request>"`)
}

func TestApproveDecision_ConfirmsASavedSecretWithoutPrompting(t *testing.T) {
	t.Parallel()
	prompt := elicitationPrompt(`{"type":"object","properties":{},"additionalProperties":false}`)
	got, err := approveDecision(prompt, planSettings{})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, got.GetElicitation().GetAction())
	assert.JSONEq(t, "{}", got.GetElicitation().GetContentJson())
}

func TestAnswerDecision_PromptsForASecretOnlyForm(t *testing.T) {
	p := loginPrompt()
	form := p.GetElicitation()
	form.SchemaJson = `{"type":"object","properties":{"password":{"type":"string","format":"password"}},"required":["password"]}`
	form.FieldRules = form.FieldRules[:1]
	asker := &secretAsker{answers: []string{"typed"}}
	got, err := answerDecision(p, answerSpec{askSecret: asker.ask})
	require.NoError(t, err)
	assert.Equal(t, []string{"password"}, asker.labels)
	assert.JSONEq(t, `{"password":"typed"}`, got.GetElicitation().GetContentJson())
}

// A secret never arrives through the command line or a pipe: a script holds both. The
// tests run with no terminal, so the command refuses the prompt and sends nothing.
// `agent deny` needs no secret, and cancels the dialog.
func TestAgentAnswerOverIPC_TakesASecretOnlyAtATerminal(t *testing.T) {
	id := fullTestID("ag-2")
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", secretDialogPrompt())}}}
	startAgentWorker(t, id, w)

	f := runControl(t, "agent", "answer", id, "claim-1", "hunter2").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "no argument takes")
	assert.NotContains(t, f.Message, "hunter2")
	o := runControlIn(t, "hunter2\n", "agent", "answer", id, "claim-1")
	assert.Equal(t, cli.ExitUsage, o.Code, "stderr: %s", o.Stderr)
	assert.Contains(t, o.Stderr, "a secret is typed at the prompt of a terminal")
	f = runControl(t, "agent", "approve", id, "claim-1").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "asks for a secret")
	assert.Empty(t, w.recordedAnswers(), "no refused command sends an answer")

	runControl(t, "agent", "deny", id, "claim-1").Data(t)
	answers := w.recordedAnswers()
	require.Len(t, answers, 1)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL}), answers[0].GetDecision())
}
