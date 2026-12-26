package hermes

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// recommendedSuffix marks the choice that the model recommends. Hermes adds it to
// the text, and accepts the answer without it.
const recommendedSuffix = " (Recommended)"

// approvalOptions gives the prompt option of each native choice, in the order
// that the prompt shows.
//
// "Always" is wider than in other agents: Hermes writes the rule to the
// configuration of the profile, so it holds in every chat of every client, and
// after a restart. The label states that.
var approvalOptions = []*leapmuxv1.PermissionOption{
	{OptionId: contracts.HermesApprovalChoiceOnce, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Allow once"},
	{
		OptionId: contracts.HermesApprovalChoiceSession, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS,
		Name: "Allow in this session", Scope: leapmuxv1.PermissionScope_PERMISSION_SCOPE_SESSION,
	},
	{
		OptionId: contracts.HermesApprovalChoiceAlways, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS,
		Name: "Always allow, in every Hermes chat", Scope: leapmuxv1.PermissionScope_PERMISSION_SCOPE_USER,
		ScopeLabel: "every Hermes chat",
	},
	{OptionId: contracts.HermesApprovalChoiceDeny, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Deny"},
}

// offeredApprovals returns the options that Hermes offers for one approval. A
// request can leave out the two wider choices.
func offeredApprovals(choices []string) []*leapmuxv1.PermissionOption {
	var offered []*leapmuxv1.PermissionOption
	for _, option := range approvalOptions {
		if slices.Contains(choices, option.GetOptionId()) {
			offered = append(offered, option)
		}
	}
	return offered
}

// ReadControlRequest reads the requests that the agent publishes: an approval, a
// single question, a set of questions, a request of one string, and LeapMux's own
// question about the trust of the project. An MCP form arrives as a set of
// questions.
func (hermesProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	if prompt, ok := providerkit.ReadWorkspaceTrustPrompt(input.Payload, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES); ok {
		return prompt
	}
	if prompt, ok := readPrompt(input.Payload); ok {
		switch prompt.Kind {
		case promptKindApproval:
			if options := offeredApprovals(prompt.Choices); len(options) > 0 {
				return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{
					Title: contracts.HermesToolTerminal, Reason: prompt.Description, Command: prompt.Command, Options: options,
				}}}
			}
		case promptKindClarify:
			if prompt.Question != "" {
				return questionPrompt([]nativeQuestion{{ID: "answer", Question: prompt.Question, Choices: prompt.Choices, MultiSelect: prompt.MultiSelect}})
			}
		}
		return agent.UnrecognizedControlPrompt()
	}
	if questions, ok := readQuestions(input.Payload); ok {
		return questionPrompt(questions)
	}
	if request, ok := readValueRequest(input.Payload); ok {
		return valuePrompt(request)
	}
	return agent.UnrecognizedControlPrompt()
}

// localMachine is the RunsOn of a command that runs on the machine of Hermes itself.
const localMachine = "local"

// redactionMarks are the texts that Hermes puts in place of a secret in the command of an approval
// (`agent/redact.py`). It hides everything that looks like the value of a secret, so a mark can also
// stand for a part that the shell expands.
var redactionMarks = []string{"***", "...", "…", "«", "[REDACTED"}

// ShellCommandOf returns the command of an approval of the command gate for this machine. Hermes uses
// an approval also for other questions, and a part that is not Hermes can write their text. It offers
// no approval for the session when its reviewer denied the command, because only a person can overrule
// the reviewer.
func (hermesProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	prompt, ok := readPrompt(input.Payload)
	if !ok || prompt.Kind != promptKindApproval || prompt.RunsOn != localMachine || prompt.ApprovalKind != "" || providerkit.StatesValue(prompt.Edit) {
		return "", false
	}
	for _, choice := range []string{contracts.HermesApprovalChoiceOnce, contracts.HermesApprovalChoiceSession} {
		if !slices.Contains(prompt.Choices, choice) {
			return "", false
		}
	}
	for _, mark := range redactionMarks {
		if strings.Contains(prompt.Command, mark) {
			return "", false
		}
	}
	return prompt.Command, prompt.Command != ""
}

func readPrompt(payload []byte) (nativePrompt, bool) {
	var prompt nativePrompt
	if json.Unmarshal(payload, &prompt) != nil || prompt.PromptID == "" {
		return nativePrompt{}, false
	}
	return prompt, true
}

// readQuestions reads a clarify request. A question without an id or a text, or
// a repeated id, makes the request unreadable: its answer could not be addressed.
func readQuestions(payload []byte) ([]nativeQuestion, bool) {
	var request nativeQuestionRequest
	if json.Unmarshal(payload, &request) != nil || request.ID == "" || request.Method != requestClarify || len(request.Params.Questions) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	for _, question := range request.Params.Questions {
		if question.ID == "" || strings.TrimSpace(question.Question) == "" || seen[question.ID] {
			return nil, false
		}
		seen[question.ID] = true
	}
	return request.Params.Questions, true
}

func questionPrompt(natives []nativeQuestion) *leapmuxv1.ControlPrompt {
	questions := make([]*leapmuxv1.ControlQuestion, 0, len(natives))
	for _, native := range natives {
		question := &leapmuxv1.ControlQuestion{
			Id: native.ID, Question: native.Question, MultiSelect: native.MultiSelect,
			// Hermes lets the user skip a question of a set. A form of an MCP server
			// can hold optional fields.
			AllowEmpty: len(natives) > 1,
		}
		for _, choice := range native.Choices {
			value, recommended := strings.CutSuffix(choice, recommendedSuffix)
			option := &leapmuxv1.QuestionOption{Value: &value, Label: value}
			if recommended {
				option.Description = "Recommended"
			}
			question.Options = append(question.Options, option)
		}
		questions = append(questions, question)
	}
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{Questions: questions}}}
}

// AnswerControlRequest builds the answer that answerControl sends.
//
// Hermes takes no reason for a refused command, so the reason also follows as
// the user's next message.
func (hermesProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	if providerkit.IsWorkspaceTrustQuestion(input.Request.Payload) {
		return providerkit.AnswerWorkspaceTrust(input)
	}
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Permission:
		decision, option, err := agent.PermissionDecisionOf(input)
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		choice := option.GetOptionId()
		return agent.ControlAnswer{
			Content:  agent.ControlResponseEnvelope(input.RequestID, controlAnswer{Choice: &choice}),
			FollowUp: followUp(decision.GetFeedback()),
		}, nil
	case *leapmuxv1.ControlPrompt_Question:
		return answerQuestions(input)
	case *leapmuxv1.ControlPrompt_Dialog, *leapmuxv1.ControlPrompt_Elicitation:
		return answerValueRequest(input)
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Hermes states no %T prompt", input.Prompt.GetKind())
	}
}

func followUp(feedback string) string {
	if agent.TrimJavaScriptSpace(feedback) == "" {
		return ""
	}
	return feedback
}

// answerQuestions builds the answers of one question or of a set. Hermes takes
// one string for each question: the choice, the typed text, or a JSON array of
// the choices. A question without an answer is null, which skips it, and an
// empty set cancels every question.
func answerQuestions(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, questions, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	_, single := readPrompt(input.Request.Payload)
	reply := controlAnswer{}
	answers := map[string]*string{}
	for i, question := range questions {
		if decision.GetCancelled() {
			break
		}
		answer, err := nativeAnswer(question, agent.QuestionAnswerAt(decision, i))
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		answers[question.GetId()] = answer
	}
	if single {
		text := ""
		for _, answer := range answers {
			if answer != nil {
				text = *answer
			}
		}
		reply.Answer = &text
	} else {
		reply.Answers = &answers
	}
	return agent.ControlAnswer{
		Content:  agent.ControlResponseEnvelope(input.RequestID, reply),
		FollowUp: followUp(decision.GetFeedback()),
	}, nil
}

func nativeAnswer(question *leapmuxv1.ControlQuestion, answer *leapmuxv1.QuestionAnswer) (*string, error) {
	values := agent.QuestionAnswerValues(question, answer)
	if len(values) == 0 {
		return nil, nil
	}
	text := values[0]
	if question.GetMultiSelect() {
		raw, err := json.Marshal(values)
		if err != nil {
			return nil, err
		}
		text = string(raw)
	}
	return &text, nil
}

// ResolveControlResponse refuses an answer that the stored request does not
// offer, so nothing but an offered choice reaches Hermes.
func (hermesProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	if resolution, handled := providerkit.ResolveWorkspaceTrustResponse(ctx); handled {
		return resolution
	}
	resolution := agent.DefaultControlResponseResolution(ctx)
	if len(ctx.RequestPayload) == 0 {
		return resolution
	}
	var answer controlAnswer
	if json.Unmarshal(agent.DecodeControlInnerResponse(ctx.ResponseContent), &answer) != nil {
		resolution.Refuse(agent.RefusalNoDecision)
		return resolution
	}
	if prompt, ok := readPrompt(ctx.RequestPayload); ok {
		switch {
		case prompt.Kind == promptKindApproval && answer.Choice != nil:
			if !slices.Contains(prompt.Choices, *answer.Choice) {
				resolution.Refuse(agent.RefusalUnofferedOption(leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, *answer.Choice))
			}
		case prompt.Kind == promptKindClarify && answer.Answer != nil:
		case prompt.Kind != promptKindApproval && prompt.Kind != promptKindClarify:
			resolution.Refuse(agent.RefusalUnreadableRequest)
		default:
			resolution.Refuse(agent.RefusalNoDecision)
		}
		return resolution
	}
	if _, ok := readValueRequest(ctx.RequestPayload); ok {
		if answer.Value == nil {
			resolution.Refuse(agent.RefusalNoDecision)
		}
		return resolution
	}
	questions, ok := readQuestions(ctx.RequestPayload)
	if !ok {
		resolution.Refuse(agent.RefusalUnreadableRequest)
		return resolution
	}
	if answer.Answers == nil {
		resolution.Refuse(agent.RefusalNoDecision)
		return resolution
	}
	for questionID := range *answer.Answers {
		if !slices.ContainsFunc(questions, func(question nativeQuestion) bool { return question.ID == questionID }) {
			resolution.Refuse(agent.RefusalAnswersDoNotFit)
			return resolution
		}
	}
	return resolution
}
