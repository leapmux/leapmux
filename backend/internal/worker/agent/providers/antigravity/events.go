package antigravity

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	cascadeStatusIdle        = "CASCADE_RUN_STATUS_IDLE"
	cascadeStatusRunning     = "CASCADE_RUN_STATUS_RUNNING"
	cascadeStatusBusy        = "CASCADE_RUN_STATUS_BUSY"
	antigravityQueueInputTag = "leapmux:queue-input"
	pastEveryStep            = 1 << 30

	antigravityCompactCommand     = "compact"
	antigravityPlanCommand        = "plan"
	antigravitySystemSlashCommand = "SLASH_COMMAND_TYPE_SYSTEM"

	// antigravitySwarmWorkerType is the subagent type of a worker of a native
	// swarm, as a cascade summary states it.
	antigravitySwarmWorkerType = "worker"

	// executorTerminationUserCanceled is the reason that the language server
	// states for an execution that it canceled: a stop by the user, a kill of
	// the workflow that started the cascade, or a stop of the parent's tree.
	executorTerminationUserCanceled = "EXECUTOR_TERMINATION_REASON_USER_CANCELED"
)

type agentStateEnvelope struct {
	// Decode directly so a large initial frame needs no second copy of
	// the entire update. A missing or null update is invalid.
	Update *agentStateUpdate `json:"update"`
}

type agentStateUpdate struct {
	Status          string          `json:"status"`
	FullyIdle       bool            `json:"fullyIdle"`
	TrajectoryID    string          `json:"trajectoryId"`
	MainTrajectory  trajectoryPatch `json:"mainTrajectoryUpdate"`
	Subtrajectories map[string]struct {
		Status   string `json:"status"`
		Metadata struct {
			SubagentSpec struct {
				Role string `json:"role"`
			} `json:"subagentSpec"`
		} `json:"metadata"`
	} `json:"subtrajectoryUpdates"`
	ExecutionStatus struct {
		ModelRequest *modelRequestStatus `json:"modelRequest"`
	} `json:"executionStatus"`
	ContextWindowUsage *contextWindowUsage      `json:"contextWindowUsage"`
	BackgroundTasks    *backgroundTasksPatch    `json:"backgroundTasksUpdate"`
	CostSummary        *antigravityCostSummary  `json:"costSummary"`
	SubagentCosts      antigravitySubagentCosts `json:"subagentCosts"`
	// ExecutorMetadata states how the cascade's latest execution ended. It
	// stays raw because it also carries the whole cascade config, and a field
	// of another shape must not fail the update (executorTermination).
	ExecutorMetadata json.RawMessage `json:"executorMetadata"`
}

// antigravityCostSummary decodes server-estimated USD cost totals from
// AgentStateUpdate.costSummary, including optional per-child subagentCosts.
type antigravityCostSummary struct {
	TotalCostUSD  *float64
	SubagentCosts antigravitySubagentCosts
}

func (c *antigravityCostSummary) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*c = antigravityCostSummary{}
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	var parsed antigravityCostSummary
	for _, key := range []string{"totalCostUsd", "estimatedCostUsd", "costUsd"} {
		if value, ok := raw[key]; ok {
			if amount, valid := parseModelUsageFloat(value); valid {
				parsed.TotalCostUSD = &amount
				break
			}
		}
	}
	if subRaw, ok := raw["subagentCosts"]; ok {
		var sub antigravitySubagentCosts
		if err := json.Unmarshal(subRaw, &sub); err == nil {
			parsed.SubagentCosts = sub
		}
	}
	*c = parsed
	return nil
}

// antigravitySubagentCost captures one child cascade's server-estimated cost.
type antigravitySubagentCost struct {
	CascadeID string
	CostUSD   float64
	Model     string
	Role      string
}

// antigravitySubagentCosts decodes subagentCosts from either a JSON object
// keyed by child cascade ID (mapping to a number, string, or cost object) or
// a JSON array of child cost objects.
type antigravitySubagentCosts map[string]antigravitySubagentCost

func (s *antigravitySubagentCosts) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = nil
		return nil
	}
	switch trimmed[0] {
	case '{':
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return err
		}
		parsed := make(antigravitySubagentCosts, len(entries))
		for cascadeID, raw := range entries {
			cascadeID = strings.TrimSpace(cascadeID)
			if cascadeID == "" {
				continue
			}
			if entry, ok := parseSubagentCostEntry(cascadeID, raw); ok {
				parsed[cascadeID] = entry
			}
		}
		if len(parsed) == 0 {
			*s = nil
			return nil
		}
		*s = parsed
		return nil
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return err
		}
		parsed := make(antigravitySubagentCosts, len(items))
		for _, raw := range items {
			if entry, ok := parseSubagentCostEntry("", raw); ok && entry.CascadeID != "" {
				parsed[entry.CascadeID] = entry
			}
		}
		if len(parsed) == 0 {
			*s = nil
			return nil
		}
		*s = parsed
		return nil
	default:
		return fmt.Errorf("subagentCosts must be an object or array")
	}
}

func parseSubagentCostEntry(defaultID string, raw json.RawMessage) (antigravitySubagentCost, bool) {
	if amount, ok := parseModelUsageFloat(raw); ok {
		return antigravitySubagentCost{CascadeID: defaultID, CostUSD: amount}, defaultID != ""
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return antigravitySubagentCost{}, false
	}
	id := defaultID
	if id == "" {
		for _, key := range []string{"cascadeId", "conversationId", "subagentId", "id"} {
			if value, ok := providerkit.RawString(obj[key]); ok && strings.TrimSpace(value) != "" {
				id = strings.TrimSpace(value)
				break
			}
		}
	}
	if id == "" {
		return antigravitySubagentCost{}, false
	}
	var cost float64
	hasCost := false
	for _, key := range []string{"totalCostUsd", "estimatedCostUsd", "costUsd", "cost"} {
		if value, ok := obj[key]; ok {
			if amount, valid := parseModelUsageFloat(value); valid {
				cost = amount
				hasCost = true
				break
			}
		}
	}
	if !hasCost {
		return antigravitySubagentCost{}, false
	}
	model, _ := providerkit.RawString(obj["model"])
	role, _ := providerkit.RawString(obj["role"])
	return antigravitySubagentCost{
		CascadeID: id,
		CostUSD:   cost,
		Model:     strings.TrimSpace(model),
		Role:      strings.TrimSpace(role),
	}, true
}

func parseModelUsageFloat(raw json.RawMessage) (float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		number, parseErr := strconv.ParseFloat(strings.TrimSpace(text), 64)
		return number, parseErr == nil
	}
	var number float64
	if err := json.Unmarshal(trimmed, &number); err == nil {
		return number, true
	}
	return 0, false
}

// executorTermination is how the language server states that an execution
// of a cascade ended: the reason, and the execution that it ended.
type executorTermination struct {
	Reason      string
	ExecutionID string
}

// readExecutorTermination reads the termination out of the executorMetadata
// of an update. It reports false when the update states none, and when it
// states one that LeapMux cannot read.
func readExecutorTermination(raw json.RawMessage) (executorTermination, bool) {
	if len(raw) == 0 {
		return executorTermination{}, false
	}
	var metadata struct {
		TerminationReason string `json:"terminationReason"`
		ExecutionID       string `json:"executionId"`
	}
	if json.Unmarshal(raw, &metadata) != nil || metadata.TerminationReason == "" {
		return executorTermination{}, false
	}
	return executorTermination{Reason: metadata.TerminationReason, ExecutionID: metadata.ExecutionID}, true
}

type trajectoryPatch struct {
	// A nil patch gives no step count. Decode directly so the stream
	// decoder can skip large generator metadata in the same trajectory.
	StepsUpdate *stepsPatch `json:"stepsUpdate"`
}

type stepsPatch struct {
	Indices     []int             `json:"indices"`
	Steps       []json.RawMessage `json:"steps"`
	TotalLength int               `json:"totalLength"`
}

// orderedPositions pairs each step with its trajectory position. Repeated
// updates to one position retain their arrival order.
func (patch stepsPatch) orderedPositions() []int {
	count := min(len(patch.Indices), len(patch.Steps))
	if slices.IsSorted(patch.Indices[:count]) {
		return nil
	}
	order := make([]int, count)
	for position := range order {
		order[position] = position
	}
	slices.SortStableFunc(order, func(left, right int) int {
		return cmp.Compare(patch.Indices[left], patch.Indices[right])
	})
	return order
}

type modelRequestStatus struct {
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"maxAttempts"`
	RetryAt     string `json:"retryAt"`
}

type contextWindowUsage struct {
	EstimatedTokensUsed int64 `json:"estimatedTokensUsed"`
	MaxContextTokens    int64 `json:"maxContextTokens"`
}

type backgroundTasksPatch struct {
	Indices         []int                    `json:"indices"`
	BackgroundTasks []backgroundTaskSnapshot `json:"backgroundTasks"`
	TotalLength     int                      `json:"totalLength"`
}

type backgroundTaskSnapshot struct {
	TaskSnapshot struct {
		TaskID      string `json:"taskId"`
		ToolName    string `json:"toolName"`
		ToolSummary string `json:"toolSummary"`
		Description string `json:"description"`
		StepIndex   int    `json:"stepIndex"`
		LogURI      string `json:"logUri"`
	} `json:"taskSnapshot"`
}

type antigravityErrorDetails struct {
	UserErrorMessage  string `json:"userErrorMessage"`
	ModelErrorMessage string `json:"modelErrorMessage"`
	ShortError        string `json:"shortError"`
	FullError         string `json:"fullError"`
	Details           string `json:"details"`
}

type antigravityPlannerResponse struct {
	Response         string            `json:"response"`
	ModifiedResponse string            `json:"modifiedResponse"`
	Thinking         string            `json:"thinking"`
	ToolCalls        []json.RawMessage `json:"toolCalls"`
}

type antigravityInputItem struct {
	Item struct {
		SlashCommand struct {
			Info struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"info"`
		} `json:"slashCommand"`
	} `json:"item"`
}

// antigravityModelUsage decodes integer token counters and structured identity
// metadata (responseId, model, apiProvider, thinkingOutputTokens,
// responseOutputTokens) from metadata.modelUsage while ignoring unrecognized
// non-counter fields such as responseHeader.
type antigravityModelUsage struct {
	Counts                  map[string]int64
	Model                   string
	APIProvider             string
	ResponseID              string
	ThinkingOutputTokens    int64
	ResponseOutputTokens    int64
	HasThinkingOutputTokens bool
	HasResponseOutputTokens bool
}

func (u antigravityModelUsage) hasTokens() bool {
	if u.ThinkingOutputTokens > 0 || u.ResponseOutputTokens > 0 {
		return true
	}
	for _, key := range []string{
		"inputTokens", "outputTokens", "cacheReadTokens", "cacheWriteTokens",
		"thinkingOutputTokens", "responseOutputTokens", "thinkingTokens", "reasoningTokens",
	} {
		if u.Counts[key] > 0 {
			return true
		}
	}
	return false
}

func (u *antigravityModelUsage) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*u = antigravityModelUsage{}
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	var parsed antigravityModelUsage
	counts := make(map[string]int64)
	for key, value := range raw {
		if number, ok := parseModelUsageCount(value); ok {
			counts[key] = number
		}
	}
	if len(counts) > 0 {
		parsed.Counts = counts
	}
	if model, ok := providerkit.RawString(raw["model"]); ok {
		parsed.Model = strings.TrimSpace(model)
	}
	if apiProvider, ok := providerkit.RawString(raw["apiProvider"]); ok {
		parsed.APIProvider = strings.TrimSpace(apiProvider)
	}
	if responseID, ok := providerkit.RawString(raw["responseId"]); ok {
		parsed.ResponseID = strings.TrimSpace(responseID)
	}
	if v, ok := counts["thinkingOutputTokens"]; ok {
		parsed.ThinkingOutputTokens = v
		parsed.HasThinkingOutputTokens = true
	} else if v, ok := counts["thinkingTokens"]; ok {
		parsed.ThinkingOutputTokens = v
		parsed.HasThinkingOutputTokens = true
	}
	if v, ok := counts["responseOutputTokens"]; ok {
		parsed.ResponseOutputTokens = v
		parsed.HasResponseOutputTokens = true
	}
	*u = parsed
	return nil
}

func parseModelUsageCount(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		number, parseErr := strconv.ParseInt(text, 10, 64)
		return number, parseErr == nil
	}
	var number int64
	if err := json.Unmarshal(trimmed, &number); err == nil {
		return number, true
	}
	return 0, false
}

type antigravityStep struct {
	Type     string `json:"type"`
	Status   string `json:"status"`
	Metadata struct {
		ToolCall struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			ArgumentsJSON string `json:"argumentsJson"`
		} `json:"toolCall"`
		ModelUsage     antigravityModelUsage `json:"modelUsage"`
		GeneratorModel string                `json:"generatorModel"`
		ExecutionID    string                `json:"executionId"`
		// CreatedAt is the time at which the language server created the step,
		// in RFC 3339.
		CreatedAt   string `json:"createdAt"`
		CompletedAt string `json:"completedAt"`
		// SourceTrajectoryStepInfo states the cascade whose trajectory holds
		// the step.
		SourceTrajectoryStepInfo struct {
			CascadeID string `json:"cascadeId"`
		} `json:"sourceTrajectoryStepInfo"`
	} `json:"metadata"`
	RequestedInteraction json.RawMessage `json:"requestedInteraction"`
	// The count distinguishes repeated requests of the same step.
	CompletedInteractions []json.RawMessage          `json:"completedInteractions"`
	PlannerResponse       antigravityPlannerResponse `json:"plannerResponse"`
	UserInput             struct {
		Tags            []string               `json:"tags"`
		Items           []antigravityInputItem `json:"items"`
		ClientMessageID string                 `json:"clientMessageId"`
	} `json:"userInput"`
	SystemMessage struct {
		EventType    string `json:"eventType"`
		AgentMessage *struct {
			Content        string `json:"content"`
			HideFromUser   bool   `json:"hideFromUser"`
			SourceMetadata struct {
				Tool struct {
					ToolCall struct {
						Name string `json:"name"`
					} `json:"toolCall"`
				} `json:"tool"`
			} `json:"sourceMetadata"`
		} `json:"agentMessage"`
	} `json:"systemMessage"`
	RunCommand struct {
		CommandLine    string `json:"commandLine"`
		CWD            string `json:"cwd"`
		ExitCode       int    `json:"exitCode"`
		CombinedOutput struct {
			Full string `json:"full"`
		} `json:"combinedOutput"`
	} `json:"runCommand"`
	InvokeSubagent struct {
		Subagents []struct {
			TypeName string `json:"typeName"`
			Role     string `json:"role"`
		} `json:"subagents"`
		Results []struct {
			ConversationID string `json:"conversationId"`
		} `json:"results"`
	} `json:"invokeSubagent"`
	// Generic is the payload of a step in the language server's generic tool
	// shape (CORTEX_STEP_TYPE_GENERIC). Its fields differ by tool, so it stays
	// raw, and a reader decodes it only for the tool that it reads
	// (agentCards): a strict shape here would fail the decode of every
	// generic step whose payload differs.
	Generic      json.RawMessage         `json:"generic"`
	Error        antigravityErrorDetails `json:"error"`
	ErrorMessage struct {
		Error antigravityErrorDetails `json:"error"`
	} `json:"errorMessage"`
}

// agentCard is one agent that a step states in its render info: an agent
// that a run_workflow step started, or a worker that a swarm add or kill step
// acts on. Each such agent runs in a cascade of its own, and the language
// server states that cascade only in the agent card of the step: the parent's
// subtrajectoryUpdates never lists it.
type agentCard struct {
	ConversationID string `json:"conversationId"`
	Title          string `json:"title"`
}

// workflowRun is what a run_workflow step states about its run.
type workflowRun struct {
	// Description is the one-line goal of the workflow.
	Description string
	// Agents are the agents that the workflow started, in the order that it
	// started them.
	Agents []agentCard
}

// runsWorkflow reports whether the step runs a workflow script.
func (step antigravityStep) runsWorkflow() bool {
	return step.Metadata.ToolCall.Name == contracts.AntigravityToolRunWorkflow
}

// workflowRun reads the run of a run_workflow step. Any other step states no
// run.
//
// The description is an argument of the call, which the browser reads from the
// same field and trims by the same rule, and an unreadable description leaves
// the run without one. The agents are the step's agent cards (agentCards).
func (step antigravityStep) workflowRun() workflowRun {
	if !step.runsWorkflow() {
		return workflowRun{}
	}
	var run workflowRun
	var args struct {
		Description string `json:"Description"`
	}
	if json.Unmarshal([]byte(step.Metadata.ToolCall.ArgumentsJSON), &args) == nil {
		run.Description = agent.TrimJavaScriptSpace(args.Description)
	}
	run.Agents = step.agentCards()
	return run
}

// agentCards reads the agent cards of a generic step, in block order.
//
// The cards are in the step's render info, which the language server writes
// for display, so the reader skips each content block that identifies no
// agent, and reads the fields of a card one at a time: a card whose title has
// another type still identifies its agent. A payload whose render info has
// another shape states no agent. A card of the cascade that ran the step
// states no agent either: the step acts on other cascades. The title is
// trimmed as the browser trims it (agent.TrimJavaScriptSpace).
// testdata/antigravity_agent_cards_conformance.json holds this reader and the
// browser's to one rule.
func (step antigravityStep) agentCards() []agentCard {
	var payload struct {
		Result struct {
			StepRenderInfo struct {
				ContentBlocks []json.RawMessage `json:"contentBlocks"`
			} `json:"stepRenderInfo"`
		} `json:"result"`
	}
	if len(step.Generic) == 0 || json.Unmarshal(step.Generic, &payload) != nil {
		return nil
	}
	own := step.Metadata.SourceTrajectoryStepInfo.CascadeID
	var cards []agentCard
	for _, raw := range payload.Result.StepRenderInfo.ContentBlocks {
		var block struct {
			Agent map[string]json.RawMessage `json:"agent"`
		}
		if json.Unmarshal(raw, &block) != nil {
			continue
		}
		conversationID, _ := providerkit.RawString(block.Agent["conversationId"])
		title, _ := providerkit.RawString(block.Agent["title"])
		if conversationID != "" && conversationID != own {
			cards = append(cards, agentCard{ConversationID: conversationID, Title: agent.TrimJavaScriptSpace(title)})
		}
	}
	return cards
}

// swarmCall is what a swarm step asks for: its action, such as
// contracts.AntigravitySwarmActionAdd, and, for a title action, the title. Both
// are trimmed as the browser trims them (agent.TrimJavaScriptSpace).
type swarmCall struct {
	Action string
	Title  string
}

// readSwarmCall reads the arguments of a swarm step. Any other step, and
// arguments that are not a JSON object, ask for nothing: the zero value. A
// field that is not a string reads as empty.
func (step antigravityStep) readSwarmCall() swarmCall {
	if step.Metadata.ToolCall.Name != contracts.AntigravityToolSwarm {
		return swarmCall{}
	}
	args, ok := providerkit.RawObject(json.RawMessage(step.Metadata.ToolCall.ArgumentsJSON))
	if !ok {
		return swarmCall{}
	}
	call := swarmCall{Action: agent.TrimJavaScriptSpace(providerkit.ObjectString(args, "action"))}
	if call.Action == contracts.AntigravitySwarmActionTitle {
		call.Title = agent.TrimJavaScriptSpace(providerkit.ObjectString(args, "title"))
	}
	return call
}

// messageRecipient reads the cascade that a send_message step addresses, and
// the time at which the language server created the step, which precedes the
// delivery of the message. Any other step addresses no cascade.
//
// The call can address the cascade by another name than its ID. A finished
// step states the cascade that the language server resolved, so that one wins
// over the argument. A running step states only the argument, which then
// identifies a cascade only when the model gave its ID.
func (step antigravityStep) messageRecipient() (recipient string, createdAt time.Time) {
	if step.Metadata.ToolCall.Name != contracts.AntigravityToolSendMessage {
		return "", time.Time{}
	}
	var payload struct {
		Result struct {
			Metadata struct {
				Recipient json.RawMessage `json:"recipient"`
			} `json:"metadata"`
		} `json:"result"`
	}
	if len(step.Generic) > 0 && json.Unmarshal(step.Generic, &payload) == nil {
		recipient, _ = providerkit.RawString(payload.Result.Metadata.Recipient)
	}
	if recipient == "" {
		var args struct {
			Recipient json.RawMessage `json:"Recipient"`
		}
		if json.Unmarshal([]byte(step.Metadata.ToolCall.ArgumentsJSON), &args) == nil {
			recipient, _ = providerkit.RawString(args.Recipient)
		}
	}
	createdAt, _ = time.Parse(time.RFC3339Nano, step.Metadata.CreatedAt)
	return recipient, createdAt
}

// stepCreationTime reads the time at which the language server created a raw
// step. A step that states no readable time reports false.
func stepCreationTime(raw json.RawMessage) (time.Time, bool) {
	var step struct {
		Metadata struct {
			CreatedAt string `json:"createdAt"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &step) != nil || step.Metadata.CreatedAt == "" {
		return time.Time{}, false
	}
	created, err := time.Parse(time.RFC3339Nano, step.Metadata.CreatedAt)
	return created, err == nil
}

// permissionInteraction is the permission that a step requests, as the
// automatic approval policy reads it: the resource that the step acts on.
type permissionInteraction struct {
	Resource struct {
		Action string `json:"action"`
		Target string `json:"target"`
	} `json:"resource"`
}

func isOpenStepStatus(status string) bool {
	switch status {
	case contracts.AntigravityStepStatusGenerating, contracts.AntigravityStepStatusQueued, contracts.AntigravityStepStatusPending,
		contracts.AntigravityStepStatusRunning, contracts.AntigravityStepStatusWaiting:
		return true
	default:
		return false
	}
}

func decodeStep(raw json.RawMessage) (antigravityStep, error) {
	var step antigravityStep
	if err := json.Unmarshal(raw, &step); err != nil {
		return step, err
	}
	if step.Type == "" || step.Status == "" {
		return step, fmt.Errorf("step has no type or status")
	}
	return step, nil
}

func interactionKind(raw json.RawMessage) (antigravityControlKind, error) {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return 0, fmt.Errorf("waiting step has no requested interaction")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return 0, err
	}
	var kinds []string
	for key := range fields {
		kinds = append(kinds, key)
	}
	if len(kinds) != 1 {
		return 0, fmt.Errorf("requested interaction holds %d kinds", len(kinds))
	}
	switch kinds[0] {
	case "permission":
		return antigravityControlPermission, nil
	case "askQuestion":
		return antigravityControlQuestion, nil
	default:
		return 0, fmt.Errorf("unknown Antigravity interaction %q", kinds[0])
	}
}

func stepDeclined(step antigravityStep) bool {
	err := step.Error
	text := strings.Join([]string{err.UserErrorMessage, err.ModelErrorMessage, err.ShortError, err.FullError, err.Details}, "\n")
	return strings.Contains(text, "user denied permission")
}
