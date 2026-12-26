package semanticevents

import leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

// AgentActivityFact describes one agent activity state transition for the
// semantic event journal.
type AgentActivityFact struct {
	State     leapmuxv1.AgentActivityState
	ToolCalls *int32
}

// AgentStatusFact describes one agent lifecycle status transition for the
// semantic event journal.
type AgentStatusFact struct {
	Status       leapmuxv1.AgentStatus
	StartupError string
}

// AgentControlCancelFact describes one retired or answered control request
// instance for the semantic event journal.
type AgentControlCancelFact struct {
	RequestID     string
	ClaimToken    string
	ResponseState leapmuxv1.ControlResponseState
}

// AgentFactInput carries one domain-level agent transition decoupled from
// WatchEvents proto envelopes. Exactly one field should be populated.
type AgentFactInput struct {
	Activity        *AgentActivityFact
	Status          *AgentStatusFact
	TurnEnd         bool
	ControlRequest  *leapmuxv1.AgentControlRequest
	ControlCancel   *AgentControlCancelFact
	Todos           *leapmuxv1.AgentTodoSnapshot
	BackgroundTasks *leapmuxv1.AgentBackgroundTaskSnapshot
}

// AgentFact projects one domain-level agent input into a SemanticTabFact for
// the event journal. A request's derived instance identity is stored without
// its live claim token or raw payload.
func AgentFact(input AgentFactInput, instance func(string) []byte) *leapmuxv1.SemanticTabFact {
	fact := &leapmuxv1.SemanticTabFact{}
	switch {
	case input.Activity != nil:
		if input.Activity.State == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED {
			return nil
		}
		record := &leapmuxv1.SemanticAgentActivity{State: input.Activity.State}
		if input.Activity.ToolCalls != nil {
			calls := *input.Activity.ToolCalls
			record.ToolCalls = &calls
		}
		fact.Event = &leapmuxv1.SemanticTabFact_AgentActivity{AgentActivity: record}
	case input.Status != nil:
		if input.Status.Status == leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED {
			return nil
		}
		fact.Event = &leapmuxv1.SemanticTabFact_AgentStatus{AgentStatus: &leapmuxv1.SemanticAgentStatus{
			Status:       input.Status.Status,
			StartupError: input.Status.StartupError,
		}}
	case input.TurnEnd:
		fact.Event = &leapmuxv1.SemanticTabFact_AgentTurnEnd{AgentTurnEnd: &leapmuxv1.AgentTurnEnd{}}
	case input.ControlRequest != nil:
		request := input.ControlRequest
		if instance == nil || request.GetClaimToken() == "" || request.GetRequestId() == "" ||
			request.GetResponseState() != leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY {
			return nil
		}
		fact.Event = &leapmuxv1.SemanticTabFact_AgentRequest{AgentRequest: &leapmuxv1.SemanticAgentRequest{
			RequestId:       request.GetRequestId(),
			RequestInstance: instance(request.GetClaimToken()),
			PromptKind:      PromptKind(request.GetPrompt()),
			Blocking:        !request.GetNonBlocking(),
			Detail:          PromptDetail(request.GetPrompt()),
		}}
	case input.ControlCancel != nil:
		ended := input.ControlCancel
		if instance == nil || ended.ClaimToken == "" || ended.RequestID == "" {
			return nil
		}
		fact.Event = &leapmuxv1.SemanticTabFact_AgentRequestEnded{AgentRequestEnded: &leapmuxv1.SemanticAgentRequestEnded{
			RequestId:       ended.RequestID,
			RequestInstance: instance(ended.ClaimToken),
			State:           ended.ResponseState,
		}}
	case input.Todos != nil:
		fact.Event = &leapmuxv1.SemanticTabFact_AgentTodos{AgentTodos: SummarizeTodos(input.Todos.GetTodos())}
	case input.BackgroundTasks != nil:
		fact.Event = &leapmuxv1.SemanticTabFact_AgentBackgroundTasks{
			AgentBackgroundTasks: SummarizeBackgroundTasks(input.BackgroundTasks.GetTasks()),
		}
	default:
		return nil
	}
	return fact
}

// SummarizeTodos counts visible items and keeps the first in-progress label.
func SummarizeTodos(items []*leapmuxv1.TodoItem) *leapmuxv1.SemanticAgentTodos {
	summary := &leapmuxv1.SemanticAgentTodos{}
	for _, item := range items {
		switch item.GetStatus() {
		case leapmuxv1.TodoStatus_TODO_STATUS_DELETED, leapmuxv1.TodoStatus_TODO_STATUS_SKIPPED:
			continue
		case leapmuxv1.TodoStatus_TODO_STATUS_COMPLETED:
			summary.Completed++
		case leapmuxv1.TodoStatus_TODO_STATUS_IN_PROGRESS:
			summary.InProgress++
			if summary.Current == "" {
				summary.Current = firstNonEmpty(item.GetActiveForm(), item.GetContent())
			}
		case leapmuxv1.TodoStatus_TODO_STATUS_UNSPECIFIED,
			leapmuxv1.TodoStatus_TODO_STATUS_PENDING,
			leapmuxv1.TodoStatus_TODO_STATUS_BLOCKED,
			leapmuxv1.TodoStatus_TODO_STATUS_FAILED:
		}
		summary.Total++
	}
	return summary
}

// SummarizeBackgroundTasks counts active and total tasks in a snapshot.
func SummarizeBackgroundTasks(items []*leapmuxv1.BackgroundTaskItem) *leapmuxv1.SemanticAgentBackgroundTasks {
	summary := &leapmuxv1.SemanticAgentBackgroundTasks{Total: int32(len(items))}
	for _, item := range items {
		if item.GetEndedAt() == "" {
			summary.Active++
		}
	}
	return summary
}
