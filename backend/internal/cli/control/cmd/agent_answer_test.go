package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

// requireDecision asserts that got is want, and prints both and why on a
// mismatch.
func requireDecision(t *testing.T, want, got *leapmuxv1.ControlDecision, why ...string) {
	t.Helper()
	require.True(t, proto.Equal(want, got), "%s\nwant %s\ngot  %s", strings.Join(why, " "), protojson.Format(want), protojson.Format(got))
}

// requireUsage asserts that err is a usage error whose message holds text.
func requireUsage(t *testing.T, err error, text string) {
	t.Helper()
	require.Error(t, err)
	e := cli.FromError(err)
	assert.Equal(t, cli.CodeUsage, e.Code, e.Message)
	assert.Contains(t, e.Message, text)
}

func TestApproveDecision(t *testing.T) {
	got, err := approveDecision(permissionPrompt(), planSettings{})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PermissionDecision{OptionId: "once"}), got)

	onlyAlways := permissionPrompt()
	onlyAlways.GetPermission().Options = onlyAlways.GetPermission().GetOptions()[1:]
	_, err = approveDecision(onlyAlways, planSettings{})
	requireUsage(t, err, "no one-time approval")

	got, err = approveDecision(planPrompt(), planSettings{permissionMode: "acceptEdits", clearContext: true, set: true})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PlanDecision{Approve: true, PermissionMode: "acceptEdits", ClearContext: true}), got)

	_, err = approveDecision(permissionPrompt(), planSettings{clearContext: true, set: true})
	requireUsage(t, err, "apply to a plan")

	for _, variant := range []leapmuxv1.DialogVariant{leapmuxv1.DialogVariant_DIALOG_VARIANT_CONFIRM, leapmuxv1.DialogVariant_DIALOG_VARIANT_UNSPECIFIED} {
		got, err = approveDecision(dialogPrompt(variant), planSettings{})
		require.NoError(t, err)
		requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_CONFIRM}), got)
	}
	_, err = approveDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT), planSettings{})
	requireUsage(t, err, "asks for text")

	_, err = approveDecision(questionPrompt(databaseQuestion()), planSettings{})
	requireUsage(t, err, "takes an answer")

	_, err = approveDecision(elicitationPrompt(repositorySchema), planSettings{})
	requireUsage(t, err, "requires name")
	got, err = approveDecision(elicitationPrompt(`{"properties":{"private":{"type":"boolean","default":false}}}`), planSettings{})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.ElicitationDecision{Action: leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, ContentJson: `{"private":false}`}), got)

	_, err = approveDecision(&leapmuxv1.ControlPrompt{}, planSettings{})
	requireUsage(t, err, "takes no approval")
}

func TestDenyDecision(t *testing.T) {
	got, err := denyDecision(permissionPrompt(), "Run the unit tests only.", nil)
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PermissionDecision{OptionId: "deny", Feedback: "Run the unit tests only."}), got)

	noRefusal := permissionPrompt()
	noRefusal.GetPermission().Options = noRefusal.GetPermission().GetOptions()[:2]
	_, err = denyDecision(noRefusal, "", nil)
	requireUsage(t, err, "no one-time refusal")

	got, err = denyDecision(planPrompt(), "Backfill in batches.", nil)
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PlanDecision{Feedback: "Backfill in batches."}), got)

	got, err = denyDecision(questionPrompt(databaseQuestion()), "Not now.", nil)
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Cancelled: true, Feedback: "Not now."}), got)

	got, err = denyDecision(elicitationPrompt(repositorySchema), "", nil)
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.ElicitationDecision{Action: leapmuxv1.ElicitationAction_ELICITATION_ACTION_DECLINE}), got)
	_, err = denyDecision(elicitationPrompt(repositorySchema), "no", nil)
	requireUsage(t, err, "takes no reason")

	got, err = denyDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_CONFIRM), "", nil)
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_REFUSE}), got)
	got, err = denyDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR), "", nil)
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL}), got)

	_, err = denyDecision(&leapmuxv1.ControlPrompt{}, "", nil)
	requireUsage(t, err, "takes no refusal")
}

func TestAnswerDecision_SelectsIndexedOptionAndChoiceEvenWithEmptyID(t *testing.T) {
	t.Parallel()
	perm := &leapmuxv1.ControlPrompt{
		Kind: &leapmuxv1.ControlPrompt_Permission{
			Permission: &leapmuxv1.PermissionPrompt{
				Options: []*leapmuxv1.PermissionOption{
					{OptionId: "once", Name: "Allow once"},
					{OptionId: "", Name: "Blank ID option"},
				},
			},
		},
	}
	gotPerm, err := answerDecision(perm, answerSpec{options: []string{"2"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PermissionDecision{OptionId: ""}), gotPerm)

	plan := &leapmuxv1.ControlPrompt{
		Kind: &leapmuxv1.ControlPrompt_Plan{
			Plan: &leapmuxv1.PlanPrompt{
				Choices: []*leapmuxv1.PlanChoice{
					{Id: "", Label: "Approve blank", Effect: leapmuxv1.PlanChoiceEffect_PLAN_CHOICE_EFFECT_APPROVE},
					{Id: "", Label: "Refuse blank", Effect: leapmuxv1.PlanChoiceEffect_PLAN_CHOICE_EFFECT_REFUSE},
				},
			},
		},
	}
	gotPlan, err := answerDecision(plan, answerSpec{options: []string{"2"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PlanDecision{ChoiceId: "", Approve: false}), gotPlan)
}

// writeAnswerFile writes a file for --attach, and returns its path.
func writeAnswerFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func attachmentOf(name, content string) *leapmuxv1.Attachment {
	return &leapmuxv1.Attachment{Filename: name, Data: []byte(content)}
}

func TestDenyDecision_Files(t *testing.T) {
	errLog, spec := writeAnswerFile(t, "err.log", "boom"), writeAnswerFile(t, "spec.md", "# Spec")

	got, err := denyDecision(permissionPrompt(), "See the log.", []string{errLog, spec})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PermissionDecision{
		OptionId: "deny", Feedback: "See the log.", Attachments: []*leapmuxv1.Attachment{attachmentOf("err.log", "boom"), attachmentOf("spec.md", "# Spec")},
	}), got)

	got, err = denyDecision(planPrompt(), "", []string{errLog})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PlanDecision{Attachments: []*leapmuxv1.Attachment{attachmentOf("err.log", "boom")}}), got,
		"a file needs no reason beside it")

	for name, prompt := range map[string]*leapmuxv1.ControlPrompt{
		"question":    questionPrompt(databaseQuestion()),
		"elicitation": elicitationPrompt(repositorySchema),
		"dialog":      dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_CONFIRM),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := denyDecision(prompt, "", []string{errLog})
			requireUsage(t, err, "takes no files")
		})
	}

	_, err = denyDecision(planPrompt(), "", []string{filepath.Join(t.TempDir(), "missing.log")})
	requireUsage(t, err, "missing.log")
}

func TestAnswerDecision_Files(t *testing.T) {
	errLog, spec := writeAnswerFile(t, "err.log", "boom"), writeAnswerFile(t, "spec.md", "# Spec")
	errLogFile, specFile := attachmentOf("err.log", "boom"), attachmentOf("spec.md", "# Spec")

	got, err := answerDecision(permissionPrompt(), answerSpec{options: []string{"3"}, message: "Not that file.", paths: []string{errLog}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PermissionDecision{OptionId: "deny", Feedback: "Not that file.", Attachments: []*leapmuxv1.Attachment{errLogFile}}), got)

	got, err = answerDecision(planPrompt(), answerSpec{options: []string{"2"}, paths: []string{errLog}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PlanDecision{ChoiceId: "keep", Attachments: []*leapmuxv1.Attachment{errLogFile}}), got)

	got, err = answerDecision(questionPrompt(databaseQuestion()), answerSpec{paths: []string{errLog, spec}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{
		{Attachments: []*leapmuxv1.Attachment{errLogFile, specFile}},
	}}), got, "files alone answer a question, and one question needs no number")

	two := questionPrompt(databaseQuestion(), extrasQuestion())
	got, err = answerDecision(two, answerSpec{options: []string{"1:1"}, texts: []string{"2:See this."}, paths: []string{"2:" + errLog}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{
		{Selected: []string{"PostgreSQL"}},
		{CustomText: "See this.", Attachments: []*leapmuxv1.Attachment{errLogFile}},
	}}), got, "the number states the question of the file")

	singleDefault := databaseQuestion()
	singleDefault.InitialSelections = &leapmuxv1.QuestionSelections{Values: []string{"SQLite"}}
	got, err = answerDecision(questionPrompt(singleDefault), answerSpec{paths: []string{errLog}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{Attachments: []*leapmuxv1.Attachment{errLogFile}}}}), got,
		"a file replaces the agent's selection of a question that takes one answer, as a text does")
	multipleDefault := extrasQuestion()
	multipleDefault.InitialSelections = &leapmuxv1.QuestionSelections{Values: []string{"logs"}}
	got, err = answerDecision(questionPrompt(multipleDefault), answerSpec{paths: []string{errLog}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{
		{Selected: []string{"logs"}, Attachments: []*leapmuxv1.Attachment{errLogFile}},
	}}), got, "a multiple choice keeps the agent's selection beside the file")

	q, winPath, err := questionOf(`2:C:\tmp\err.log`, 2, questionPathValue)
	require.NoError(t, err)
	assert.Equal(t, 2, q)
	assert.Equal(t, `C:\tmp\err.log`, winPath)

	for name, tc := range map[string]struct {
		prompt *leapmuxv1.ControlPrompt
		spec   answerSpec
		want   string
	}{
		"a path without its question":               {two, answerSpec{paths: []string{errLog}}, "must say which one"},
		"a Windows path without its question":       {two, answerSpec{paths: []string{`C:\tmp\err.log`}}, "must say which one"},
		"a Windows slash path without its question": {two, answerSpec{paths: []string{`C:/tmp/err.log`}}, "must say which one"},
		"a non-numeric question label":              {two, answerSpec{paths: []string{"a:err.log"}}, "questions 1 to 2"},
		"a question past the last":                  {two, answerSpec{paths: []string{"3:" + errLog}}, "questions 1 to 2"},
		"a missing file":                            {two, answerSpec{paths: []string{"2:" + errLog + ".missing"}}, "err.log.missing"},
		"an empty path":                             {two, answerSpec{paths: []string{"2:"}}, `--attach ""`},
		"a form":                                    {elicitationPrompt(repositorySchema), answerSpec{fields: []string{"name=a"}, paths: []string{errLog}}, "takes no files"},
		"a dialog":                                  {dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT), answerSpec{texts: []string{"a"}, paths: []string{errLog}}, "takes no files"},
		"files and texts over the limit": {two, answerSpec{
			texts: []string{"1:" + strings.Repeat("x", contracts.MaxAgentInputItemBytes-7)}, paths: []string{"1:" + errLog, "2:" + errLog},
		}, "err.log is too large"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := answerDecision(tc.prompt, tc.spec)
			requireUsage(t, err, tc.want)
		})
	}
}

func TestAnswerDecision_Permission(t *testing.T) {
	got, err := answerDecision(permissionPrompt(), answerSpec{options: []string{"2"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PermissionDecision{OptionId: "session"}), got)

	got, err = answerDecision(permissionPrompt(), answerSpec{options: []string{" 3 "}, message: "Not that file."})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PermissionDecision{OptionId: "deny", Feedback: "Not that file."}), got)

	for name, tc := range map[string]struct {
		spec answerSpec
		want string
	}{
		"no option":      {answerSpec{message: "x"}, "give one option"},
		"two options":    {answerSpec{options: []string{"1", "2"}}, "give one option"},
		"zero":           {answerSpec{options: []string{"0"}}, "from 1 to 4"},
		"past the last":  {answerSpec{options: []string{"5"}}, "from 1 to 4"},
		"negative":       {answerSpec{options: []string{"-1"}}, "from 1 to 4"},
		"not a number":   {answerSpec{options: []string{"once"}}, "from 1 to 4"},
		"a text":         {answerSpec{texts: []string{"yes"}}, "takes no text"},
		"a field":        {answerSpec{fields: []string{"a=b"}}, "--field fills an MCP form"},
		"plan settings":  {answerSpec{options: []string{"1"}, settings: planSettings{set: true}}, "apply to a plan"},
		"a huge number":  {answerSpec{options: []string{"99999999999999999999"}}, "from 1 to 4"},
		"an empty value": {answerSpec{options: []string{""}}, "from 1 to 4"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := answerDecision(permissionPrompt(), tc.spec)
			requireUsage(t, err, tc.want)
		})
	}
}

func TestAnswerDecision_Plan(t *testing.T) {
	got, err := answerDecision(planPrompt(), answerSpec{options: []string{"1"}, settings: planSettings{permissionMode: "acceptEdits", set: true}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PlanDecision{Approve: true, ChoiceId: "auto", PermissionMode: "acceptEdits"}), got)

	got, err = answerDecision(planPrompt(), answerSpec{options: []string{"2"}, message: "Add a rollback step."})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.PlanDecision{ChoiceId: "keep", Feedback: "Add a rollback step."}), got,
		"a refusing choice refuses, and the Worker checks the settings")

	_, err = answerDecision(planPrompt(), answerSpec{message: "x"})
	requireUsage(t, err, "--option <n>")
	noChoices := planPrompt()
	noChoices.GetPlan().Choices = nil
	_, err = answerDecision(noChoices, answerSpec{options: []string{"1"}})
	requireUsage(t, err, "offers no choice")
}

func TestAnswerDecision_Questions(t *testing.T) {
	one := questionPrompt(extrasQuestion())
	got, err := answerDecision(one, answerSpec{options: []string{"1", "2"}, texts: []string{"Metrics"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Cache", "logs"}, CustomText: "Metrics"}}}), got,
		"a multiple choice sends the options and the text together, each option by its value")

	got, err = answerDecision(one, answerSpec{options: []string{"1:3"}, texts: []string{"2:Metrics"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Traces"}, CustomText: "2:Metrics"}}}), got,
		"with one question an option may specify it, and a text is all text")

	optional := extrasQuestion()
	optional.AllowEmpty = true
	got, err = answerDecision(questionPrompt(optional, optional), answerSpec{})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{}, {}}}), got,
		"questions that each allow no answer take an empty answer for each")

	defaulted := extrasQuestion()
	defaulted.InitialSelections = &leapmuxv1.QuestionSelections{Values: []string{"logs"}}
	got, err = answerDecision(questionPrompt(databaseQuestion(), defaulted), answerSpec{options: []string{"1:2"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"SQLite"}}, {Selected: []string{"logs"}}}}), got,
		"a question that the command line leaves unanswered keeps the agent's selection")
	got, err = answerDecision(questionPrompt(defaulted), answerSpec{options: []string{"3"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Traces"}}}}), got,
		"an option replaces the agent's selection")
	got, err = answerDecision(questionPrompt(defaulted), answerSpec{texts: []string{"Metrics"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"logs"}, CustomText: "Metrics"}}}), got,
		"a text joins the agent's selection of a multiple-choice question, as in the browser")

	singleDefault := databaseQuestion()
	singleDefault.InitialSelections = &leapmuxv1.QuestionSelections{Values: []string{"SQLite"}}
	got, err = answerDecision(questionPrompt(singleDefault), answerSpec{texts: []string{"MySQL"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{CustomText: "MySQL"}}}), got,
		"a text replaces the agent's selection of a question that takes one answer, as in the browser")
	got, err = answerDecision(questionPrompt(singleDefault, singleDefault), answerSpec{texts: []string{"1:MySQL"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{CustomText: "MySQL"}, {Selected: []string{"SQLite"}}}}), got,
		"a text replaces the selection of its own question only")

	got, err = answerDecision(questionPrompt(defaulted), answerSpec{})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"logs"}}}}), got,
		"no value at all sends the agent's selection")
	emptyDefault := extrasQuestion()
	emptyDefault.AllowEmpty = true
	emptyDefault.InitialSelections = &leapmuxv1.QuestionSelections{}
	got, err = answerDecision(questionPrompt(emptyDefault), answerSpec{})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{}}}), got)
	_, err = answerDecision(questionPrompt(defaulted, databaseQuestion()), answerSpec{})
	requireUsage(t, err, "give an answer")

	two := questionPrompt(databaseQuestion(), extrasQuestion())
	got, err = answerDecision(two, answerSpec{options: []string{"1:2", "2:1", "2:3"}, texts: []string{"2: Metrics: all of them"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{
		{Selected: []string{"SQLite"}},
		{Selected: []string{"Cache", "Traces"}, CustomText: " Metrics: all of them"},
	}}), got, "the text after the question number keeps its own colons")

	for name, tc := range map[string]struct {
		prompt *leapmuxv1.ControlPrompt
		spec   answerSpec
		want   string
	}{
		"an option without its question":   {two, answerSpec{options: []string{"1"}}, "must say which one"},
		"a text without its question":      {two, answerSpec{texts: []string{"SQLite"}}, "must say which one"},
		"a question past the last":         {two, answerSpec{options: []string{"3:1"}}, "questions 1 to 2"},
		"a question zero":                  {two, answerSpec{texts: []string{"0:x"}}, "questions 1 to 2"},
		"an option past the last":          {two, answerSpec{options: []string{"1:3"}}, "question 1 option number from 1 to 2"},
		"the same option twice":            {one, answerSpec{options: []string{"2", "1:2"}}, "twice"},
		"two texts for one question":       {two, answerSpec{texts: []string{"1:a", "1:b"}}, "two texts"},
		"two texts for the only question":  {one, answerSpec{texts: []string{"a", "b"}}, "two texts"},
		"an empty text":                    {one, answerSpec{texts: []string{"  "}}, "is empty"},
		"a reason":                         {one, answerSpec{options: []string{"1"}, message: "x"}, "--message"},
		"no question":                      {questionPrompt(), answerSpec{options: []string{"1"}}, "asks no question"},
		"no answer":                        {one, answerSpec{}, "give an answer"},
		"no answer to a required question": {questionPrompt(optional, databaseQuestion()), answerSpec{}, "give an answer"},
		"no answer and no question":        {questionPrompt(), answerSpec{}, "asks no question"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := answerDecision(tc.prompt, tc.spec)
			requireUsage(t, err, tc.want)
		})
	}
}

func TestAnswerDecision_Elicitation(t *testing.T) {
	got, err := answerDecision(elicitationPrompt(repositorySchema), answerSpec{
		fields:  []string{"name=leapmux", "private=false", "stars=42", "license=mit", "topics=go", "topics=cli"},
		options: []string{"2"},
	})
	require.NoError(t, err)
	decision := got.GetElicitation()
	require.NotNil(t, decision)
	assert.Equal(t, leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, decision.GetAction())
	assert.Equal(t, "session", decision.GetAcceptChoiceKey())
	assert.JSONEq(t, `{"name":"leapmux","private":false,"stars":42,"license":"mit","topics":["go","cli"]}`, decision.GetContentJson())

	got, err = answerDecision(elicitationPrompt(repositorySchema), answerSpec{fields: []string{"name=a=b"}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"a=b","private":true}`, got.GetElicitation().GetContentJson(), "a default fills an unset field, and a value keeps its own =")

	url := &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{Mode: "url", Url: "https://example.com/auth"}}}
	got, err = approveDecision(url, planSettings{})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.ElicitationDecision{Action: leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT}), got, "a URL mode accept carries no content")
	_, err = answerDecision(url, answerSpec{fields: []string{"a=b"}})
	requireUsage(t, err, "has no form")

	for name, tc := range map[string]struct {
		spec answerSpec
		want string
	}{
		"no equals sign":          {answerSpec{fields: []string{"name"}}, "<name>=<value>"},
		"no name":                 {answerSpec{fields: []string{"=x"}}, "<name>=<value>"},
		"an unknown field":        {answerSpec{fields: []string{"name=a", "color=red"}}, `no field "color"`},
		"a field twice":           {answerSpec{fields: []string{"name=a", "name=b"}}, "twice"},
		"a word for a boolean":    {answerSpec{fields: []string{"name=a", "private=maybe"}}, "true or false"},
		"a fraction for integer":  {answerSpec{fields: []string{"name=a", "stars=1.5"}}, "an integer"},
		"a value outside an enum": {answerSpec{fields: []string{"name=a", "license=gpl"}}, "takes one of mit, apache-2.0"},
		"a required field unset":  {answerSpec{fields: []string{"stars=1"}}, "requires name"},
		"a text":                  {answerSpec{texts: []string{"x"}}, "takes no text"},
		"an accept choice past":   {answerSpec{fields: []string{"name=a"}, options: []string{"3"}}, "accept choice number from 1 to 2"},
		"a reason":                {answerSpec{fields: []string{"name=a"}, message: "x"}, "--message"},
		"no field and no choice":  {answerSpec{}, "fill the form with --field"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := answerDecision(elicitationPrompt(repositorySchema), tc.spec)
			requireUsage(t, err, tc.want)
		})
	}

	t.Run("field rules", func(t *testing.T) {
		ruled := func(rules ...*leapmuxv1.ElicitationFieldRule) *leapmuxv1.ControlPrompt {
			prompt := elicitationPrompt(`{"properties":{` +
				`"choice":{"type":"string"},` +
				`"tags":{"type":"array","items":{"type":"string"}},` +
				`"details":{"type":"string"},` +
				`"count":{"type":"integer","default":0},` +
				`"replicas":{"type":"integer"},` +
				`"zone":{"type":"string"}` +
				`},"required":["details","zone"]}`)
			prompt.GetElicitation().FieldRules = rules
			return prompt
		}
		equal := leapmuxv1.ElicitationFieldComparison_ELICITATION_FIELD_COMPARISON_EQUAL
		notEqual := leapmuxv1.ElicitationFieldComparison_ELICITATION_FIELD_COMPARISON_NOT_EQUAL
		when := func(field string, comparison leapmuxv1.ElicitationFieldComparison, value string) []*leapmuxv1.ElicitationFieldCondition {
			return []*leapmuxv1.ElicitationFieldCondition{{Field: field, Comparison: comparison, ValueJson: value}}
		}
		rules := []*leapmuxv1.ElicitationFieldRule{
			{Key: "details", Conditions: when("choice", equal, `"yes"`)},
			{Key: "count", Hidden: true},
			{Key: "zone", Conditions: when("replicas", notEqual, `1`)},
		}
		content := func(t *testing.T, fields ...string) map[string]any {
			t.Helper()
			got, err := answerDecision(ruled(rules...), answerSpec{fields: fields})
			require.NoError(t, err)
			var decoded map[string]any
			require.NoError(t, json.Unmarshal([]byte(got.GetElicitation().GetContentJson()), &decoded))
			return decoded
		}

		assert.Equal(t, map[string]any{"choice": "no", "count": 0.0, "replicas": 1.0}, content(t, "choice=no", "replicas=1"),
			"an inactive field is neither sent nor required, and a hidden field sends its default")
		assert.Equal(t, map[string]any{"choice": "yes", "details": "d", "count": 0.0, "replicas": 1.0}, content(t, "choice=yes", "details=d", "replicas=1"),
			"a field whose condition holds is asked")
		_, err := answerDecision(ruled(rules...), answerSpec{fields: []string{"choice=yes", "replicas=1"}})
		requireUsage(t, err, "requires details")
		_, err = answerDecision(ruled(rules...), answerSpec{fields: []string{"choice=no", "details=stale", "replicas=1"}})
		requireUsage(t, err, `asks field "details" only when choice = "yes"`)
		_, err = answerDecision(ruled(rules...), answerSpec{fields: []string{"count=3"}})
		requireUsage(t, err, `keeps field "count" hidden`)
		_, err = answerDecision(ruled(rules...), answerSpec{fields: []string{"choice=no", "replicas=2"}})
		requireUsage(t, err, "requires zone")
		assert.Equal(t, map[string]any{"choice": "no", "count": 0.0, "replicas": 1.0}, content(t, "choice=no", "replicas=1"),
			"an integer answer matches the number of a condition")

		listRules := []*leapmuxv1.ElicitationFieldRule{{Key: "details", Conditions: when("tags", equal, `"b"`)}}
		got, err := answerDecision(ruled(listRules...), answerSpec{fields: []string{"tags=a", "tags=b", "details=d", "zone=z"}})
		require.NoError(t, err)
		assert.JSONEq(t, `{"tags":["a","b"],"details":"d","count":0,"zone":"z"}`, got.GetElicitation().GetContentJson(), "a list answer meets equal when it holds the value")
		_, err = answerDecision(ruled(listRules...), answerSpec{fields: []string{"tags=a", "zone=z"}})
		require.NoError(t, err, "a list answer without the value leaves the field inactive")

		noValue := []*leapmuxv1.ElicitationFieldRule{{Key: "details", Conditions: when("choice", notEqual, `"yes"`)}}
		got, err = answerDecision(ruled(noValue...), answerSpec{fields: []string{"zone=z"}})
		require.NoError(t, err)
		assert.JSONEq(t, `{"count":0,"zone":"z"}`, got.GetElicitation().GetContentJson(), "a condition on a field with no value holds for no comparison")

		got, err = approveDecision(ruled(rules...), planSettings{})
		require.NoError(t, err)
		assert.JSONEq(t, `{"count":0}`, got.GetElicitation().GetContentJson(),
			"an approval sends the active defaults, and requires no inactive field")
		_, err = approveDecision(ruled(&leapmuxv1.ElicitationFieldRule{Key: "count", Hidden: true}), planSettings{})
		requireUsage(t, err, "requires details, zone")
	})

	numbers := elicitationPrompt(`{"properties":{"ratio":{"type":"number"},"count":{"type":"integer"}}}`)
	for _, valid := range []string{"0", "-0", "42", "-3.5", "1e3", "1.5E-2"} {
		got, err = answerDecision(numbers, answerSpec{fields: []string{"ratio=" + valid}})
		require.NoError(t, err, "valid JSON number %q", valid)
		assert.True(t, json.Valid([]byte(got.GetElicitation().GetContentJson())), "marshaled output for %q must be valid JSON", valid)
	}
	for _, invalid := range []string{"many", "NaN", "Inf", "-Inf", "+5", ".5", "5.", "1_000", "0x1p2", "05", "-05", " 5 ", "1e400"} {
		_, err = answerDecision(numbers, answerSpec{fields: []string{"ratio=" + invalid}})
		requireUsage(t, err, "takes a number")
	}
	for _, valid := range []string{"0", "-42", "1000000"} {
		got, err = answerDecision(numbers, answerSpec{fields: []string{"count=" + valid}})
		require.NoError(t, err, "valid JSON integer %q", valid)
		assert.True(t, json.Valid([]byte(got.GetElicitation().GetContentJson())), "marshaled output for %q must be valid JSON", valid)
	}
	for _, invalid := range []string{"+5", "05", "-05", "1_000", "0x10", "1.5", " 5 ", "1e3"} {
		_, err = answerDecision(numbers, answerSpec{fields: []string{"count=" + invalid}})
		requireUsage(t, err, "takes an integer")
	}

	t.Run("null default treated as absent", func(t *testing.T) {
		schema := `{"properties":{"req":{"type":"string","default":null},"opt":{"type":"string","default":null},"ok":{"type":"string","default":"yes"}},"required":["req"]}`
		_, err := approveDecision(elicitationPrompt(schema), planSettings{})
		requireUsage(t, err, "requires req")

		got, err := answerDecision(elicitationPrompt(schema), answerSpec{fields: []string{"req=val"}})
		require.NoError(t, err)
		assert.JSONEq(t, `{"req":"val","ok":"yes"}`, got.GetElicitation().GetContentJson(), "null default on an optional field is omitted")

		equal := leapmuxv1.ElicitationFieldComparison_ELICITATION_FIELD_COMPARISON_EQUAL
		notEqual := leapmuxv1.ElicitationFieldComparison_ELICITATION_FIELD_COMPARISON_NOT_EQUAL
		condPrompt := elicitationPrompt(`{"properties":{` +
			`"env":{"type":"string","default":null},` +
			`"details":{"type":"string"},` +
			`"region":{"type":"string","default":null},` +
			`"note":{"type":"string","default":null}` +
			`},"required":["details","region"]}`)
		condPrompt.GetElicitation().FieldRules = []*leapmuxv1.ElicitationFieldRule{
			{Key: "details", Conditions: []*leapmuxv1.ElicitationFieldCondition{{Field: "env", Comparison: notEqual, ValueJson: `"prod"`}}},
			{Key: "region", Conditions: []*leapmuxv1.ElicitationFieldCondition{{Field: "env", Comparison: equal, ValueJson: `"prod"`}}},
			{Key: "note", Conditions: []*leapmuxv1.ElicitationFieldCondition{{Field: "env", Comparison: equal, ValueJson: `"prod"`}}},
		}
		got, err = approveDecision(condPrompt, planSettings{})
		require.NoError(t, err, "a null default leaves the governing field unset, so neither equal nor not_equal holds")
		assert.JSONEq(t, `{}`, got.GetElicitation().GetContentJson())

		_, err = answerDecision(condPrompt, answerSpec{fields: []string{"env=prod"}})
		requireUsage(t, err, "requires region")

		got, err = answerDecision(condPrompt, answerSpec{fields: []string{"env=prod", "region=us-east"}})
		require.NoError(t, err)
		assert.JSONEq(t, `{"env":"prod","region":"us-east"}`, got.GetElicitation().GetContentJson(), "an active optional conditional field with null default is omitted")
	})

	t.Run("large integer enum preserves exact representation", func(t *testing.T) {
		schema := `{"properties":{"limit":{"type":"integer","enum":[1000000,9007199254740993]},"cap":{"type":"integer","oneOf":[{"const":9007199254740993,"title":"Above 2^53"}]}}}`
		got, err := answerDecision(elicitationPrompt(schema), answerSpec{fields: []string{"limit=9007199254740993", "cap=9007199254740993"}})
		require.NoError(t, err)
		raw := got.GetElicitation().GetContentJson()
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		var decoded map[string]any
		require.NoError(t, dec.Decode(&decoded))
		assert.Equal(t, json.Number("9007199254740993"), decoded["limit"], "integer above 2^53 must not lose precision through float64")
		assert.Equal(t, json.Number("9007199254740993"), decoded["cap"])

		_, err = answerDecision(elicitationPrompt(schema), answerSpec{fields: []string{"limit=9007199254740992"}})
		requireUsage(t, err, "takes one of 1000000, 9007199254740993")
	})
}

func TestIsJSONNumberSyntax(t *testing.T) {
	t.Parallel()
	for _, valid := range []string{"0", "-0", "0.0", "-0.5", "42", "-42", "1e+10", "1e-10", "1.5E+2", "9007199254740993"} {
		assert.True(t, isJSONNumberSyntax(valid), "expected valid JSON number: %q", valid)
	}
	for _, invalid := range []string{"", "-", "-.", ".5", "5.", "+1", "01", "-01", "1e", "1e+", "1e-", " 1", "1 ", "\t0", "true", "null", `"1"`, "1 2", "NaN", "Inf"} {
		assert.False(t, isJSONNumberSyntax(invalid), "expected invalid JSON number: %q", invalid)
	}
}

func TestOrderedObject(t *testing.T) {
	keys, vals := orderedObject(json.RawMessage(`{"z":1,"a":"two","m":true}`))
	assert.Equal(t, []string{"z", "a", "m"}, keys)
	assert.Equal(t, json.RawMessage(`1`), vals["z"])
	assert.Equal(t, json.RawMessage(`"two"`), vals["a"])
	assert.Equal(t, json.RawMessage(`true`), vals["m"])

	keys, vals = orderedObject(json.RawMessage(`{"a":1,"b":2,"a":3}`))
	assert.Equal(t, []string{"a", "b"}, keys, "duplicate keys appear once in first-seen order")
	assert.Equal(t, json.RawMessage(`3`), vals["a"], "duplicate keys retain their last value")

	keys, vals = orderedObject(json.RawMessage(`{}`))
	assert.Empty(t, keys)
	assert.Empty(t, vals)

	for _, bad := range []string{``, `null`, `[1]`, `"str"`, `{"a":1`, `{"a":1}{}`, `{"a":1} trailing`} {
		k, v := orderedObject(json.RawMessage(bad))
		assert.Nil(t, k, bad)
		assert.Nil(t, v, bad)
	}
}

func TestAnswerDecision_Dialog(t *testing.T) {
	got, err := answerDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT), answerSpec{texts: []string{"feature/cli"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, Value: "feature/cli"}), got)

	got, err = answerDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR), answerSpec{texts: []string{"line 1\nline 2"}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, Value: "line 1\nline 2"}), got)

	got, err = answerDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR), answerSpec{texts: []string{""}})
	require.NoError(t, err)
	requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{Action: leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, Value: ""}), got)

	_, err = answerDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_CONFIRM), answerSpec{texts: []string{"yes"}})
	requireUsage(t, err, "takes no text")
	_, err = answerDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR), answerSpec{texts: []string{"a", "b"}})
	requireUsage(t, err, "one argument")
	_, err = answerDecision(dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR), answerSpec{options: []string{"1"}})
	requireUsage(t, err, "no options")
}

func TestFindControlRequest(t *testing.T) {
	requests := []*leapmuxv1.AgentControlRequest{
		pendingRequest("abc123", permissionPrompt()),
		pendingRequest("abd456", planPrompt()),
		pendingRequest("abc", questionPrompt(databaseQuestion())),
		pendingRequest("abx111", permissionPrompt()),
		pendingRequest("abx222", planPrompt()),
	}
	got, err := findControlRequest("ag-1", requests, "abc")
	require.NoError(t, err)
	assert.Equal(t, "abc", got.GetClaimToken(), "an exact handle wins over the prefix of a longer one")
	got, err = findControlRequest("ag-1", requests, " abd ")
	require.NoError(t, err)
	assert.Equal(t, "abd456", got.GetClaimToken())

	// Ambiguous >=3-char prefix returns ambiguous_target with candidates.
	_, err = findControlRequest("ag-1", requests, "abx")
	e := cli.FromError(err)
	assert.Equal(t, cli.CodeAmbiguousTarget, e.Code)
	assert.Len(t, e.Candidates, 2)

	// Prefixes shorter than minHandlePrefixLength (3) do not prefix-match.
	_, err = findControlRequest("ag-1", requests, "ab")
	e = cli.FromError(err)
	assert.Equal(t, cli.CodeNotFound, e.Code)

	_, err = findControlRequest("ag-1", requests, "zz")
	e = cli.FromError(err)
	assert.Equal(t, cli.CodeNotFound, e.Code)
	assert.Contains(t, e.Hints[0], "agent requests ag-1")

	_, err = findControlRequest("ag-1", requests, " ")
	requireUsage(t, err, "empty")
	_, err = findControlRequest("ag-1", nil, "abc")
	assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)
}

func TestRequireAnswerable(t *testing.T) {
	require.NoError(t, requireAnswerable("ag-1", pendingRequest("c1", permissionPrompt())))

	answered := pendingRequest("c1", permissionPrompt())
	answered.ResponseState = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED
	e := cli.FromError(requireAnswerable("ag-1", answered))
	assert.Equal(t, cli.CodeConflict, e.Code)
	assert.Contains(t, e.Message, "already has an answer (delivered)")

	unreadable := pendingRequest("c1", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Unreadable{Unreadable: leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_MALFORMED}})
	e = cli.FromError(requireAnswerable("ag-1", unreadable))
	assert.Equal(t, cli.CodeConflict, e.Code)
	assert.Contains(t, e.Hints[0], "agent interrupt ag-1")

	unrecognized := pendingRequest("c1", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Unreadable{Unreadable: leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNRECOGNIZED}})
	e = cli.FromError(requireAnswerable("ag-1", unrecognized))
	assert.Equal(t, cli.CodeConflict, e.Code)
	assert.Equal(t, "LeapMux cannot read request c1 (unrecognized), so it takes no answer", e.Message)

	e = cli.FromError(requireAnswerable("ag-1", pendingRequest("c1", &leapmuxv1.ControlPrompt{})))
	assert.Equal(t, cli.CodeVersionMismatch, e.Code)
}

func TestControlAnswerResultOf(t *testing.T) {
	result, err := controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED})
	require.NoError(t, err)
	assert.Equal(t, controlAnswerResult{ID: "c1", AgentID: "ag-1", State: "completed"}, result)
	for _, state := range []leapmuxv1.ControlResponseState{leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING} {
		_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: state})
		assert.NoError(t, err, "the Worker holds the answer and delivers it: %v", state)
	}

	// A canceled instance is a request that the agent replaced or withdrew, or
	// that another client answered. The Worker states a replacement with no
	// error text, and a withdrawal with its reason. Neither left an answer
	// with the Worker, and a replacement waits under a new handle.
	for _, errText := range []string{"", "the control request is no longer pending"} {
		_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, Error: errText})
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeConflict, e.Code, "error text %q", errText)
		assert.Equal(t, "request c1 is no longer pending: the agent replaced or withdrew it, or another client answered it", e.Message)
		require.Len(t, e.Hints, 1)
		assert.Contains(t, e.Hints[0], `"leapmux agent requests ag-1"`)
		assert.Contains(t, e.Hints[0], "new handle")
		assert.False(t, e.Retryable(), "the same answer to the same handle cannot succeed")
	}

	// The Worker keeps the first answer, so this command decided nothing.
	for state, token := range map[leapmuxv1.ControlResponseState]string{
		leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED: "completed",
		leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED: "delivered",
		leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING:   "pending",
		leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN: "uncertain",
	} {
		// With an error text, the Worker can also mean that it does not know whose answer counts.
		for errText, want := range map[string]string{
			"":                    "request c1 already has another answer (" + token + "), so the agent does not get this one",
			"storage unavailable": "request c1 can have another answer (" + token + "), and the Worker cannot confirm this one: storage unavailable",
		} {
			_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: state, AnsweredBefore: true, Error: errText})
			e := cli.FromError(err)
			assert.Equal(t, cli.CodeConflict, e.Code, token)
			assert.Equal(t, want, e.Message)
			assert.False(t, e.Retryable())
		}
	}

	_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, Error: "the agent's process ended"})
	e := cli.FromError(err)
	assert.Equal(t, cli.CodeUnavailable, e.Code, "an answer that was not sent can be sent again")
	assert.True(t, e.Retryable())

	// Unconfirmed states must be rejected even when Error is empty.
	_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY})
	e = cli.FromError(err)
	assert.Equal(t, cli.CodeUnavailable, e.Code, "READY without error text means the answer was not sent")
	assert.True(t, e.Retryable())

	_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN})
	e = cli.FromError(err)
	assert.Equal(t, cli.CodeInternal, e.Code, "UNCERTAIN without error text is not confirmed")
	assert.False(t, e.Retryable())
	assert.Contains(t, e.Message, "uncertain")

	_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED})
	e = cli.FromError(err)
	assert.Equal(t, cli.CodeInternal, e.Code, "UNSPECIFIED without error text is not confirmed")
	assert.False(t, e.Retryable())

	_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, Error: "no receipt"})
	e = cli.FromError(err)
	assert.Equal(t, cli.CodeInternal, e.Code)
	assert.False(t, e.Retryable(), "the Worker never sends a second answer")
	assert.Contains(t, e.Message, "uncertain")

	for _, state := range []leapmuxv1.ControlResponseState{
		leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED,
		leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED,
		leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING,
	} {
		_, err = controlAnswerResultOf("ag-1", "c1", &leapmuxv1.AnswerControlResponse{State: state, Error: "write failed"})
		e = cli.FromError(err)
		assert.Equal(t, cli.CodeInternal, e.Code, "non-empty error on %v must fail", state)
		assert.Contains(t, e.Message, "write failed")
	}
}

func TestAgentApproveOverIPC_SendsTheOneTimeApproval(t *testing.T) {
	id := fullTestID("ag-2")
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", permissionPrompt())}}}
	startAgentWorker(t, id, w)

	data := runControl(t, "agent", "approve", id, "claim").Data(t)
	assert.Equal(t, map[string]any{"id": "claim-1", "agent_id": id, "state": "completed"}, data)
	answers := w.recordedAnswers()
	require.Len(t, answers, 1)
	assert.Equal(t, id, answers[0].GetAgentId())
	assert.Equal(t, "req-claim-1", answers[0].GetRequestId())
	assert.Equal(t, "claim-1", answers[0].GetClaimToken(), "the answer identifies the instance that the caller read")
	assert.Equal(t, "once", answers[0].GetDecision().GetPermission().GetOptionId())
}

const presetApplied = leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_APPLIED

// approvalWorker serves one agent, whose provider offers Smart and Bypass, and
// its request with prompt.
func approvalWorker(t *testing.T, agentID string, prompt *leapmuxv1.ControlPrompt) *controlWorker {
	t.Helper()
	w := &controlWorker{
		requests:   map[string][]*leapmuxv1.AgentControlRequest{agentID: {pendingRequest("claim-1", prompt)}},
		agents:     []*leapmuxv1.AgentInfo{presetSourceInfo(agentID)},
		settlement: presetApplied,
	}
	startAgentWorker(t, agentID, w)
	return w
}

func TestAgentApproveOverIPC_PermissionsApprovesOnceAndThenSelectsThePreset(t *testing.T) {
	id := fullTestID("ag-2")
	for name, preset := range map[string]leapmuxv1.PermissionPresetKind{"smart": smartPreset, "bypass": bypassPreset} {
		t.Run(name, func(t *testing.T) {
			w := approvalWorker(t, id, permissionPrompt())
			data := runControl(t, "agent", "approve", id, "claim-1", "--permissions", name).Data(t)
			assert.Equal(t, map[string]any{"id": "claim-1", "agent_id": id, "state": "completed", "permission_preset_status": "applied"}, data)
			answers := w.recordedAnswers()
			require.Len(t, answers, 1)
			assert.Equal(t, "once", answers[0].GetDecision().GetPermission().GetOptionId(), "the approval stays a one-time approval")
			require.Len(t, w.settings, 1)
			assert.Equal(t, id, w.settings[0].GetAgentId())
			assert.Equal(t, preset, w.settings[0].GetSettings().GetPermissionPreset())
			assert.Empty(t, w.settings[0].GetSettings().GetOptions())
			assert.Equal(t, []int{1}, w.answersBeforeSettings, "a provider can restart for the preset, so the answer comes first")
		})
	}

	t.Run("the only request of the agent, without its handle", func(t *testing.T) {
		w := approvalWorker(t, id, permissionPrompt())
		runControl(t, "agent", "approve", id, "--permissions", "smart").Data(t)
		assert.Len(t, w.settings, 1)
	})
	t.Run("without the flag", func(t *testing.T) {
		w := approvalWorker(t, id, permissionPrompt())
		data := runControl(t, "agent", "approve", id, "claim-1").Data(t)
		assert.NotContains(t, data, "permission_preset_status")
		assert.Empty(t, w.settings)
	})
}

func TestAgentApproveOverIPC_PermissionsRefusesBeforeTheApproval(t *testing.T) {
	id := fullTestID("ag-2")
	independent := permissionPrompt()
	independent.GetPermission().IndependentOptions = true
	for _, tt := range []struct {
		name     string
		prompt   *leapmuxv1.ControlPrompt
		wantText string
		planHint bool
	}{
		{"a plan", planPrompt(), "applies to a permission prompt, not to a request of the kind plan", true},
		{"a question", questionPrompt(databaseQuestion()), "not to a request of the kind question", false},
		{"a dialog", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_CONFIRM}}}, "not to a request of the kind dialog", false},
		{"independent options", independent, "each of its options is a separate decision", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := approvalWorker(t, id, tt.prompt)
			f := runControl(t, "agent", "approve", id, "claim-1", "--permissions", "bypass").requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tt.wantText)
			assert.Equal(t, tt.planHint, strings.Contains(strings.Join(f.Hints, "\n"), "--permission-mode"))
			assert.Empty(t, w.recordedAnswers())
			assert.Empty(t, w.settings)
		})
	}

	t.Run("a provider without the preset", func(t *testing.T) {
		w := approvalWorker(t, id, permissionPrompt())
		w.agents[0].PermissionPresets = w.agents[0].PermissionPresets[1:]
		f := runControl(t, "agent", "approve", id, "claim-1", "--permissions", "smart").requireFailure(t, cli.CodeInvalidArgument)
		assert.Equal(t, "the provider of agent "+id+" has no Smart permissions", f.Message)
		assert.Contains(t, strings.Join(f.Hints, "\n"), "leapmux agent providers")
		assert.Empty(t, w.recordedAnswers())
	})
	t.Run("a subagent, whose settings nobody can change", func(t *testing.T) {
		w := approvalWorker(t, id, permissionPrompt())
		w.agents[0].ParentAgentId = fullTestID("ag-1")
		f := runControl(t, "agent", "approve", id, "claim-1", "--permissions", "smart").requireFailure(t, cli.CodeInvalidArgument)
		assert.Contains(t, f.Message, "is a subagent")
		assert.Empty(t, w.recordedAnswers())
	})
	t.Run("the calling agent", func(t *testing.T) {
		w := approvalWorker(t, id, permissionPrompt())
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", id)
		f := runControl(t, "agent", "approve", id, "claim-1", "--permissions", "bypass").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "cannot answer its own requests")
		assert.Empty(t, w.recordedAnswers())
		assert.Empty(t, w.settings)
	})
	// The Worker knows who opened whom, so it refuses the approval, and nothing changed yet.
	t.Run("an agent that the target opened", func(t *testing.T) {
		w := approvalWorker(t, id, permissionPrompt())
		w.refuseAnswer = "an agent cannot answer the agent that opened it"
		f := runControl(t, "agent", "approve", id, "claim-1", "--permissions", "bypass").requireFailure(t, cli.CodeInvalidArgument)
		assert.Contains(t, f.Message, "the agent that opened it")
		assert.Empty(t, w.settings)
	})
	t.Run("a preset that does not exist", func(t *testing.T) {
		w := approvalWorker(t, id, permissionPrompt())
		runControl(t, "agent", "approve", id, "claim-1", "--permissions", "plan").requireFailure(t, cli.CodeUsage)
		assert.Empty(t, w.recordedAnswers())
	})
}

func TestAgentApproveOverIPC_PermissionsKeepsThePresetWhenTheApprovalFails(t *testing.T) {
	id := fullTestID("ag-2")
	for name, response := range map[string]*leapmuxv1.AnswerControlResponse{
		"the agent withdrew the request": {State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED},
		"another client answered it":     {State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, AnsweredBefore: true},
	} {
		w := approvalWorker(t, id, permissionPrompt())
		w.answerResponse = response
		runControl(t, "agent", "approve", id, "claim-1", "--permissions", "bypass").requireFailure(t, cli.CodeConflict)
		assert.Len(t, w.recordedAnswers(), 1, name)
		assert.Empty(t, w.settings, "%s, so nobody approved with Bypass", name)
	}
}

// A pending answer can still fail, and then the agent never gets the approval.
func TestAgentApproveOverIPC_PermissionsKeepsThePresetWithoutAConfirmedApproval(t *testing.T) {
	id := fullTestID("ag-2")
	w := approvalWorker(t, id, permissionPrompt())
	w.answerResponse = &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING}
	f := runControl(t, "agent", "approve", id, "claim-1", "--permissions", "bypass").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "the permissions did not change")
	assert.Contains(t, strings.Join(f.Hints, "\n"), "leapmux agent requests "+id)
	assert.Empty(t, w.settings)
}

func TestAgentApproveOverIPC_PermissionsSaysThatTheApprovalWasSent(t *testing.T) {
	id := fullTestID("ag-2")
	const sent = "The approval was sent, but the agent did not confirm the Smart permissions."
	for _, tt := range []struct {
		name string
		fail func(*controlWorker)
		want string
	}{
		{"a failed call", func(w *controlWorker) { w.refuseSettings = "the agent is starting" }, sent + " the agent is starting"},
		{"a preset that the agent refused", func(w *controlWorker) {
			w.settlement = leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_NOT_APPLIED
		}, sent},
		{"a preset that the agent did not confirm", func(w *controlWorker) {
			w.settlement = leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_UNRESOLVED
		}, sent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := approvalWorker(t, id, permissionPrompt())
			tt.fail(w)
			run := runControl(t, "agent", "approve", id, "claim-1", "--permissions", "smart")
			f := run.requireFailure(t, cli.CodeInternal)
			assert.Equal(t, cli.ExitFailure, run.Code)
			assert.Equal(t, tt.want, f.Message)
			assert.Contains(t, strings.Join(f.Hints, "\n"), "leapmux agent set "+id+" --permissions smart")
			assert.Len(t, w.recordedAnswers(), 1)
		})
	}
}

func TestAgentApproveOverIPC_PreflightsWorker(t *testing.T) {
	id := fullTestID("ag-2")
	t.Run("missing worker fails before dialing the worker", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", permissionPrompt())}}}
		startSpawnIPC(t, &recordingHub{
			// Worker list is non-nil and omits worker-A, so GetWorker returns NotFound.
			workers: workerRows("worker-B"),
			locateTab: &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id},
				TileId:      "root-1",
				WorkerId:    "worker-A",
				WorkspaceId: "ws-1",
			},
		}, w)

		f := runControl(t, "agent", "approve", id, "claim-1").requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "no such Worker: worker-A")
		assert.Equal(t, 0, w.listCallCount(), "worker must not be dialed when preflight fails")
		assert.Empty(t, w.recordedAnswers())
	})

	t.Run("delegation bearer denied on GetWorker still succeeds", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", permissionPrompt())}}}
		startSpawnIPC(t, &recordingHub{
			// workers == nil causes GetWorker to return PermissionDenied, which maybePreflightWorker tolerates.
			locateTab: &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id},
				TileId:      "root-1",
				WorkerId:    "worker-A",
				WorkspaceId: "ws-1",
			},
		}, w)

		data := runControl(t, "agent", "approve", id, "claim-1").Data(t)
		assert.Equal(t, "completed", data["state"])
	})
}

func TestMatchGlobalRequestHandle(t *testing.T) {
	targets := []tabTarget{
		{ID: "ag-1", Type: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: "worker-A"},
		{ID: "ag-2", Type: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: "worker-B"},
	}
	agentIDs := []string{"ag-1", "ag-2"}
	req1 := pendingRequest("tok-1111aaaa", permissionPrompt())
	offlineErr := cli.Newf(cli.CodeWorkerOffline, "worker-B is offline")

	t.Run("short prefix fails when another worker could not be queried", func(t *testing.T) {
		listed := map[string]listedRequestProtos{
			"ag-1": {requests: []*leapmuxv1.AgentControlRequest{req1}},
			"ag-2": {err: offlineErr},
		}
		_, _, err := matchGlobalRequestHandle("tok-11", targets, agentIDs, listed)
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeUnavailable, e.Code)
		assert.Contains(t, e.Message, "cannot confirm that prefix")
		assert.Contains(t, e.Message, "worker-B")
	})

	t.Run("exact full handle still succeeds when another worker failed", func(t *testing.T) {
		listed := map[string]listedRequestProtos{
			"ag-1": {requests: []*leapmuxv1.AgentControlRequest{req1}},
			"ag-2": {err: offlineErr},
		}
		gotTarget, gotReq, err := matchGlobalRequestHandle("tok-1111aaaa", targets, agentIDs, listed)
		require.NoError(t, err)
		assert.Equal(t, "ag-1", gotTarget.ID)
		assert.Equal(t, "worker-A", gotTarget.WorkerID)
		assert.Same(t, req1, gotReq)
	})

	t.Run("zero matches with a worker failure returns the worker error", func(t *testing.T) {
		listed := map[string]listedRequestProtos{
			"ag-1": {requests: nil},
			"ag-2": {err: offlineErr},
		}
		_, _, err := matchGlobalRequestHandle("tok-9999", targets, agentIDs, listed)
		assert.Equal(t, cli.CodeWorkerOffline, cli.FromError(err).Code)
	})

	t.Run("ambiguous prefix across workers returns ambiguous_target", func(t *testing.T) {
		listed := map[string]listedRequestProtos{
			"ag-1": {requests: []*leapmuxv1.AgentControlRequest{req1}},
			"ag-2": {requests: []*leapmuxv1.AgentControlRequest{pendingRequest("tok-1111bbbb", planPrompt())}},
		}
		_, _, err := matchGlobalRequestHandle("tok-1111", targets, agentIDs, listed)
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeAmbiguousTarget, e.Code)
		assert.Len(t, e.Candidates, 2)
	})

	t.Run("unique prefix succeeds when all workers answer", func(t *testing.T) {
		listed := map[string]listedRequestProtos{
			"ag-1": {requests: []*leapmuxv1.AgentControlRequest{req1}},
			"ag-2": {requests: []*leapmuxv1.AgentControlRequest{pendingRequest("other-9999", planPrompt())}},
		}
		gotTarget, gotReq, err := matchGlobalRequestHandle("tok-11", targets, agentIDs, listed)
		require.NoError(t, err)
		assert.Equal(t, "ag-1", gotTarget.ID)
		assert.Same(t, req1, gotReq)
	})

	t.Run("short prefix below minimum length does not prefix-match globally", func(t *testing.T) {
		listed := map[string]listedRequestProtos{
			"ag-1": {requests: []*leapmuxv1.AgentControlRequest{req1}},
			"ag-2": {requests: nil},
		}
		_, _, err := matchGlobalRequestHandle("to", targets, agentIDs, listed)
		assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)
	})

	t.Run("duplicate exact handle across agents returns ambiguous_target", func(t *testing.T) {
		listed := map[string]listedRequestProtos{
			"ag-1": {requests: []*leapmuxv1.AgentControlRequest{req1}},
			"ag-2": {requests: []*leapmuxv1.AgentControlRequest{pendingRequest("tok-1111aaaa", planPrompt())}},
		}
		_, _, err := matchGlobalRequestHandle("tok-1111aaaa", targets, agentIDs, listed)
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeAmbiguousTarget, e.Code)
		assert.Len(t, e.Candidates, 2)
	})

	t.Run("short prefix with failing agent lacking worker id reports generic agent error", func(t *testing.T) {
		noWorkerTargets := []tabTarget{
			{ID: "ag-1", Type: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: "worker-A"},
			{ID: "ag-2", Type: leapmuxv1.TabType_TAB_TYPE_AGENT},
		}
		listed := map[string]listedRequestProtos{
			"ag-1": {requests: []*leapmuxv1.AgentControlRequest{req1}},
			"ag-2": {err: offlineErr},
		}
		_, _, err := matchGlobalRequestHandle("tok-11", noWorkerTargets, agentIDs, listed)
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeUnavailable, e.Code)
		assert.Contains(t, e.Message, "another agent could not be queried")
	})

	t.Run("findControlRequest strips id: prefix and keeps prefix matching", func(t *testing.T) {
		requests := []*leapmuxv1.AgentControlRequest{pendingRequest("tok-1111aaaa", permissionPrompt())}
		got, err := findControlRequest("ag-1", requests, " id: tok-1111 ")
		require.NoError(t, err)
		assert.Equal(t, "tok-1111aaaa", got.GetClaimToken())

		_, err = findControlRequest("ag-1", requests, "id: ")
		requireUsage(t, err, `missing request handle after "id:"`)
	})
}

func TestAgentApproveGlobalHandleOverIPC_StripsIDPrefixAndSkipsSecondList(t *testing.T) {
	id := fullTestID("ag-2")
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("tok-global1", permissionPrompt())}}}
	startSpawnIPC(t, &recordingHub{
		workers:        workerRows("worker-A"),
		unlocatableTab: true,
		tabs: []*leapmuxv1.WorkspaceTab{
			{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id},
				TileId:      "root-1",
				WorkerId:    "worker-A",
				WorkspaceId: "ws-1",
			},
		},
	}, w)

	data := runControl(t, "agent", "approve", "id:tok-global1").Data(t)
	assert.Equal(t, map[string]any{"id": "tok-global1", "agent_id": id, "state": "completed"}, data)
	assert.Equal(t, 1, w.listCallCount(), "global handle resolution must reuse the matched request without a second ListControlRequests RPC")
	require.Len(t, w.recordedAnswers(), 1)
}

type spyStdinReader struct {
	readErr error
	reads   int
}

func (s *spyStdinReader) Read(_ []byte) (int, error) {
	s.reads++
	return 0, s.readErr
}

func TestAgentAnswerOverIPC_LazyStdinHandling(t *testing.T) {
	id := fullTestID("ag-2")

	t.Run("does not read stdin when request is dash and --option disables shifting", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", questionPrompt(databaseQuestion()))}}}
		startAgentWorker(t, id, w)

		spy := &spyStdinReader{readErr: errors.New("stdin must not be read")}
		var out, errOut bytes.Buffer
		code := cli.Execute(context.Background(), NewCommand(), []string{"agent", "answer", id, "-", "--option", "1", "--json"}, spy, &out, &errOut)
		assert.NotEqual(t, cli.ExitOK, code)
		assert.Equal(t, 0, spy.reads, "stdin must not be drained when --option disables question-text shifting")
		assert.Contains(t, out.String(), `"code":"not_found"`)
		assert.Empty(t, w.recordedAnswers())
	})

	t.Run("lazily reads stdin when request shifts into sole pending question text", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", questionPrompt(databaseQuestion()))}}}
		startAgentWorker(t, id, w)

		o := runControlIn(t, "Use PostgreSQL", "agent", "answer", id, "-", "--json")
		require.Equal(t, cli.ExitOK, o.Code, "stderr: %s stdout: %s", o.Stderr, o.Stdout)
		answers := w.recordedAnswers()
		require.Len(t, answers, 1)
		requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{
			Answers: []*leapmuxv1.QuestionAnswer{{CustomText: "Use PostgreSQL"}},
		}), answers[0].GetDecision())
	})

	t.Run("lazily reads stdin when first arg is global handle and second arg is dash", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("tok-dialog1", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR))}}}
		startSpawnIPC(t, &recordingHub{
			workers:        workerRows("worker-A"),
			unlocatableTab: true,
			tabs: []*leapmuxv1.WorkspaceTab{
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id},
					TileId:      "root-1",
					WorkerId:    "worker-A",
					WorkspaceId: "ws-1",
				},
			},
		}, w)

		o := runControlIn(t, "hello from stdin", "agent", "answer", "tok-dialog1", "-", "--json")
		require.Equal(t, cli.ExitOK, o.Code, "stderr: %s stdout: %s", o.Stderr, o.Stdout)
		answers := w.recordedAnswers()
		require.Len(t, answers, 1)
		assert.Equal(t, "hello from stdin", answers[0].GetDecision().GetDialog().GetValue())

		f := runControlIn(t, "hello", "agent", "answer", "tok-dialog1", "-", "-", "--json").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, `only one text can be "-"`)
	})
}

func TestAgentDenyOverIPC_SendsTheReason(t *testing.T) {
	id := fullTestID("ag-2")
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", planPrompt())}}}
	startAgentWorker(t, id, w)

	runControl(t, "agent", "deny", id, "claim-1", "--message", "Backfill in batches.").Data(t)
	answers := w.recordedAnswers()
	require.Len(t, answers, 1)
	assert.Equal(t, "Backfill in batches.", answers[0].GetDecision().GetPlan().GetFeedback())
	assert.False(t, answers[0].GetDecision().GetPlan().GetApprove())
}

func TestAgentAnswerAndDenyOverIPC_SendFiles(t *testing.T) {
	errLog := writeAnswerFile(t, "err.log", "boom")
	files := []*leapmuxv1.Attachment{attachmentOf("err.log", "boom")}
	id := fullTestID("ag-2")
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {
		pendingRequest("claim-1", planPrompt()), pendingRequest("claim-2", questionPrompt(databaseQuestion(), extrasQuestion())),
	}}}
	startAgentWorker(t, id, w)

	runControl(t, "agent", "deny", id, "claim-1", "--attach", errLog).Data(t)
	runControl(t, "agent", "answer", id, "claim-2", "--option", "1:1", "--attach", "2:"+errLog).Data(t)
	answers := w.recordedAnswers()
	require.Len(t, answers, 2)
	requireDecision(t, decisionOf(&leapmuxv1.PlanDecision{Attachments: files}), answers[0].GetDecision())
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{
		{Selected: []string{"PostgreSQL"}}, {Attachments: files},
	}}), answers[1].GetDecision())

	tooMany := []string{"agent", "deny", id, "claim-1"}
	for range contracts.MaxAgentInputAttachmentsPerItem + 1 {
		tooMany = append(tooMany, "--attach", errLog)
	}
	f := runControl(t, tooMany...).requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, fmt.Sprintf("an answer holds at most %d attachments", contracts.MaxAgentInputAttachmentsPerItem))
	assert.Len(t, w.recordedAnswers(), 2, "the command sends no part of an answer that it refuses")
}

func TestAgentAnswerOverIPC_SendsOptionsAndText(t *testing.T) {
	id := fullTestID("ag-2")
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", questionPrompt(databaseQuestion(), extrasQuestion()))}}}
	startAgentWorker(t, id, w)

	runControl(t, "agent", "answer", id, "claim-1", "--option", "1:1", "--option", "2:2", "2:Metrics").Data(t)
	answers := w.recordedAnswers()
	require.Len(t, answers, 1)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{
		{Selected: []string{"PostgreSQL"}},
		{Selected: []string{"logs"}, CustomText: "Metrics"},
	}}), answers[0].GetDecision())
}

// A question that allows no answer takes `agent answer` with no answer at
// all, as the browser sends it, and refuses a form that would accept its
// defaults by accident.
func TestAgentAnswerOverIPC_SendsNoAnswerWhereTheQuestionAllowsIt(t *testing.T) {
	id := fullTestID("ag-2")
	optional := extrasQuestion()
	optional.AllowEmpty = true
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {
		pendingRequest("claim-1", questionPrompt(optional)),
		pendingRequest("form-1", elicitationPrompt(`{"properties":{"private":{"type":"boolean","default":false}}}`)),
	}}}
	startAgentWorker(t, id, w)

	f := runControl(t, "agent", "answer", id, "form-1").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "fill the form with --field")
	assert.Empty(t, w.recordedAnswers(), "an empty answer never accepts a form")

	runControl(t, "agent", "answer", id, "claim-1").Data(t)
	answers := w.recordedAnswers()
	require.Len(t, answers, 1)
	requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{{}}}), answers[0].GetDecision())
}

// An empty --option or --field, such as an unset variable in a script, is a
// usage error. It never vanishes, which would send the agent's default
// selection or the form's defaults in its place.
func TestAgentAnswerOverIPC_RefusesAnEmptyOptionOrField(t *testing.T) {
	id := fullTestID("ag-2")
	defaulted := extrasQuestion()
	defaulted.InitialSelections = &leapmuxv1.QuestionSelections{Values: []string{"logs"}}
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {
		pendingRequest("claim-1", questionPrompt(defaulted)),
		pendingRequest("form-1", elicitationPrompt(`{"properties":{"private":{"type":"boolean","default":false}}}`)),
	}}}
	startAgentWorker(t, id, w)

	f := runControl(t, "agent", "answer", id, "claim-1", "--option", "").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, `--option ""`)
	f = runControl(t, "agent", "answer", id, "form-1", "--field", "").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, `--field ""`)
	assert.Empty(t, w.recordedAnswers(), "an empty value sends no answer")
}

func TestAgentAnswerOverIPC_ReadsTheTextFromStdin(t *testing.T) {
	id := fullTestID("ag-2")
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR))}}}
	startAgentWorker(t, id, w)

	o := runControlIn(t, "line one\nline two\n", "agent", "answer", id, "claim-1", "-")
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	answers := w.recordedAnswers()
	require.Len(t, answers, 1)
	assert.Equal(t, "line one\nline two\n", answers[0].GetDecision().GetDialog().GetValue())

	f := runControl(t, "agent", "answer", id, "claim-1", "-", "-").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, `only one text`)
}

func TestAgentAnswerOverIPC_TextFlag(t *testing.T) {
	id := fullTestID("ag-2")

	t.Run("omitted request on multi-select question with --option and --text", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", questionPrompt(extrasQuestion()))},
		}}
		startAgentWorker(t, id, w)

		data := runControl(t, "agent", "answer", id, "--option", "1", "--text", "Also check metrics").Data(t)
		assert.Equal(t, "3kQ9xZ1b", data["id"])
		answers := w.recordedAnswers()
		require.Len(t, answers, 1)
		requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{
			Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Cache"}, CustomText: "Also check metrics"}},
		}), answers[0].GetDecision())
	})

	t.Run("omitted request on input dialog with --text", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT))},
		}}
		startAgentWorker(t, id, w)

		data := runControl(t, "agent", "answer", id, "--text", "v2.4.0").Data(t)
		assert.Equal(t, "3kQ9xZ1b", data["id"])
		answers := w.recordedAnswers()
		require.Len(t, answers, 1)
		requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{
			Action: leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT,
			Value:  "v2.4.0",
		}), answers[0].GetDecision())
	})

	t.Run("omitted request reads stdin via --text -", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR))},
		}}
		startAgentWorker(t, id, w)

		o := runControlIn(t, "release notes\nfrom stdin\n", "agent", "answer", id, "--text", "-")
		require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
		answers := w.recordedAnswers()
		require.Len(t, answers, 1)
		assert.Equal(t, "release notes\nfrom stdin\n", answers[0].GetDecision().GetDialog().GetValue())
	})

	t.Run("explicit request prefix with --text", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {
				pendingRequest("3kQ9xZ1b", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT)),
				pendingRequest("9Lm2Pq7c", permissionPrompt()),
			},
		}}
		startAgentWorker(t, id, w)

		data := runControl(t, "agent", "answer", id, "3kQ9", "--text", "v2.4.0").Data(t)
		assert.Equal(t, "3kQ9xZ1b", data["id"])
		answers := w.recordedAnswers()
		require.Len(t, answers, 1)
		assert.Equal(t, "v2.4.0", answers[0].GetDecision().GetDialog().GetValue())
	})

	t.Run("stale handle with --option and --text fails with not_found", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", questionPrompt(extrasQuestion()))},
		}}
		startAgentWorker(t, id, w)

		f := runControl(t, "agent", "answer", id, "stale-handle", "--option", "1", "--text", "note").requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "no pending request stale-handle")
		assert.Empty(t, w.recordedAnswers())
	})

	t.Run("stale handle with --text alone does not shift into question text or read stdin", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", questionPrompt(databaseQuestion()))},
		}}
		startAgentWorker(t, id, w)

		f := runControl(t, "agent", "answer", id, "stale-handle", "--text", "note").requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "no pending request stale-handle")

		spy := &spyStdinReader{readErr: errors.New("stdin must not be read")}
		var out, errOut bytes.Buffer
		code := cli.Execute(context.Background(), NewCommand(), []string{"agent", "answer", id, "stale-handle", "--text", "-", "--json"}, spy, &out, &errOut)
		assert.NotEqual(t, cli.ExitOK, code)
		assert.Equal(t, 0, spy.reads, "stdin must not be read when the explicit request handle is not found")
		assert.Contains(t, out.String(), `"code":"not_found"`)
		assert.Empty(t, w.recordedAnswers())
	})

	t.Run("rejects duplicate stdin dash across --text and positional args", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR))},
		}}
		startAgentWorker(t, id, w)

		f := runControlIn(t, "hello", "agent", "answer", id, "--text", "-", "--text", "-", "--json").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, `only one text can be "-"`)

		f = runControlIn(t, "hello", "agent", "answer", id, "3kQ9", "--text", "-", "-", "--json").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, `only one text can be "-"`)
		assert.Empty(t, w.recordedAnswers())
	})

	t.Run("repeatable --text answers multiple questions", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", questionPrompt(databaseQuestion(), extrasQuestion()))},
		}}
		startAgentWorker(t, id, w)

		runControl(t, "agent", "answer", id, "--text", "1:PostgreSQL", "--text", "2:Metrics").Data(t)
		answers := w.recordedAnswers()
		require.Len(t, answers, 1)
		requireDecision(t, decisionOf(&leapmuxv1.QuestionDecision{Answers: []*leapmuxv1.QuestionAnswer{
			{CustomText: "PostgreSQL"},
			{CustomText: "Metrics"},
		}}), answers[0].GetDecision())
	})

	t.Run("omitted request on editor dialog with inline --text", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR))},
		}}
		startAgentWorker(t, id, w)

		data := runControl(t, "agent", "answer", id, "--text", "line 1\nline 2").Data(t)
		assert.Equal(t, "3kQ9xZ1b", data["id"])
		answers := w.recordedAnswers()
		require.Len(t, answers, 1)
		requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{
			Action: leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT,
			Value:  "line 1\nline 2",
		}), answers[0].GetDecision())
	})

	t.Run("empty --text fails on question without falling back to defaults and submits empty on editor dialog", func(t *testing.T) {
		defaulted := extrasQuestion()
		defaulted.InitialSelections = &leapmuxv1.QuestionSelections{Values: []string{"logs"}}
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", questionPrompt(defaulted))},
		}}
		startAgentWorker(t, id, w)

		f := runControl(t, "agent", "answer", id, "--text", "").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "the text of question 1 is empty")
		assert.Empty(t, w.recordedAnswers(), "empty --text must not silently drop and send defaults")

		wDialog := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR))},
		}}
		startAgentWorker(t, id, wDialog)

		data := runControl(t, "agent", "answer", id, "--text", "").Data(t)
		assert.Equal(t, "3kQ9xZ1b", data["id"])
		answers := wDialog.recordedAnswers()
		require.Len(t, answers, 1)
		requireDecision(t, decisionOf(&leapmuxv1.DialogDecision{
			Action: leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT,
			Value:  "",
		}), answers[0].GetDecision())
	})

	t.Run("--text - returns internal error when stdin read fails", func(t *testing.T) {
		w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{
			id: {pendingRequest("3kQ9xZ1b", dialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR))},
		}}
		startAgentWorker(t, id, w)

		spy := &spyStdinReader{readErr: errors.New("broken pipe")}
		var out, errOut bytes.Buffer
		code := cli.Execute(context.Background(), NewCommand(), []string{"agent", "answer", id, "--text", "-", "--json"}, spy, &out, &errOut)
		assert.NotEqual(t, cli.ExitOK, code)
		assert.Equal(t, 1, spy.reads)
		assert.Contains(t, out.String(), `"code":"internal"`)
		assert.Contains(t, out.String(), "read stdin")
		assert.Contains(t, out.String(), "broken pipe")
		assert.Empty(t, w.recordedAnswers())
	})
}

func TestAgentAnswerOverIPC_Refusals(t *testing.T) {
	id := fullTestID("ag-2")
	answered := pendingRequest("claim-2", permissionPrompt())
	answered.ResponseState = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED
	w := &controlWorker{requests: map[string][]*leapmuxv1.AgentControlRequest{id: {pendingRequest("claim-1", permissionPrompt()), answered}}}
	startAgentWorker(t, id, w)

	t.Run("an unknown handle", func(t *testing.T) {
		f := runControl(t, "agent", "approve", id, "nope").requireFailure(t, cli.CodeNotFound)
		assert.Contains(t, f.Message, "no pending request nope")
	})
	t.Run("an ambiguous handle", func(t *testing.T) {
		f := runControl(t, "agent", "approve", id, "claim-").requireFailure(t, cli.CodeAmbiguousTarget)
		assert.Len(t, f.Candidates, 2)
	})
	t.Run("a request with an answer", func(t *testing.T) {
		runControl(t, "agent", "approve", id, "claim-2").requireFailure(t, cli.CodeConflict)
	})
	t.Run("no answer at all", func(t *testing.T) {
		runControl(t, "agent", "answer", id, "claim-1").requireFailure(t, cli.CodeUsage)
	})
	t.Run("the calling agent", func(t *testing.T) {
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", id)
		f := runControl(t, "agent", "approve", id, "claim-1").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "cannot answer its own requests")
	})
	assert.Empty(t, w.recordedAnswers(), "no refused command reached AnswerControl")

	t.Run("a decision that the Worker refuses", func(t *testing.T) {
		w.mu.Lock()
		w.refuseAnswer = "the decision does not answer the control request: the prompt offers no option"
		w.mu.Unlock()
		f := runControl(t, "agent", "approve", id, "claim-1").requireFailure(t, cli.CodeInvalidArgument)
		assert.Contains(t, f.Message, "offers no option")
	})
	t.Run("a request that the agent replaced, or that another client answered first", func(t *testing.T) {
		w.mu.Lock()
		w.refuseAnswer = ""
		w.answerResponse = &leapmuxv1.AnswerControlResponse{State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED}
		w.mu.Unlock()
		f := runControl(t, "agent", "approve", id, "claim-1").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, "no longer pending: the agent replaced or withdrew it")
	})
	for _, answer := range w.recordedAnswers() {
		assert.Equal(t, "claim-1", answer.GetClaimToken(), "an answered request is never answered again")
	}
}
