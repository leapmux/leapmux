package commandcode

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

type commandcodeProvider struct{ agent.ProviderDefaults }

func (p commandcodeProvider) ResolveResumeHandle(handle, homeDir string) (string, error) {
	resolved, err := p.ProviderDefaults.ResolveResumeHandle(handle, homeDir)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(resolved, `/\\`) || resolved == "." || resolved == ".." {
		return "", fmt.Errorf("the Command Code resume handle must be a session token")
	}
	return resolved, nil
}

func (commandcodeProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	return providerkit.ValidateTextAndImageAttachment("Command Code", attachment)
}

func (commandcodeProvider) ListStoredSessions(ctx context.Context, query agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return storedSessions(ctx, query)
}

func (commandcodeProvider) IsInterrupt(content string) bool {
	var frame struct {
		Method string `json:"method"`
	}
	return json.Unmarshal([]byte(content), &frame) == nil && frame.Method == methodTurnInterrupt
}

func (commandcodeProvider) Classify(raw json.RawMessage) agent.NotificationClassification {
	var frame struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(raw, &frame) == nil && frame.Method == methodProtocolError {
		return agent.AgentErrorNotification()
	}
	event, err := eventFromFrame(raw)
	if err != nil {
		return agent.NotificationClassification{}
	}
	switch event.Type {
	case contracts.CommandCodeEventApiRetry, contracts.CommandCodeEventStreamRestart:
		return agent.APIRetryNotification()
	case contracts.CommandCodeEventRunError, contracts.CommandCodeEventModError:
		return agent.AgentErrorNotification()
	case contracts.CommandCodeEventCompactionOutcome:
		if event.Outcome == contracts.CommandCodeCompactionOutcomeSummarized {
			return agent.CompactionBoundaryNotification()
		}
		return agent.IncompleteCompactionBoundaryNotification()
	}
	return agent.NotificationClassification{}
}

func (commandcodeProvider) ExtractTodoEvent(_ string, content []byte, readRequest func() []byte) (todoevents.Event, bool) {
	event, err := eventFromFrame(content)
	if err != nil || event.Type != contracts.CommandCodeEventToolCompleted || readRequest == nil {
		return todoevents.Event{}, false
	}
	request, err := eventFromFrame(readRequest())
	if err != nil || request.ToolCallID == "" || request.ToolCallID != event.ToolCallID {
		return todoevents.Event{}, false
	}
	return todoEvent(request.ToolName, request.Input, nativeText(event.Result))
}

func (commandcodeProvider) SupportsFork() bool { return true }
