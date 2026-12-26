package antigravity

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

type updateStepsItem struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

// ExtractTodoEvent reads Antigravity's update_steps checklist off one finished
// generic step. Each call sends the full ordered list, so every completed step
// is a snapshot.
func (antigravityProvider) ExtractTodoEvent(_ string, content []byte, _ func() []byte) (todoevents.Event, bool) {
	if !bytes.Contains(content, []byte(`"`+contracts.AntigravityToolUpdateSteps+`"`)) {
		return todoevents.Event{}, false
	}
	var step struct {
		Type     string `json:"type"`
		Status   string `json:"status"`
		Metadata struct {
			ToolCall struct {
				Name          string `json:"name"`
				ArgumentsJSON string `json:"argumentsJson"`
			} `json:"toolCall"`
		} `json:"metadata"`
		Generic struct {
			Args struct {
				Steps string `json:"steps"`
			} `json:"args"`
		} `json:"generic"`
	}
	if json.Unmarshal(content, &step) != nil {
		return todoevents.Event{}, false
	}
	if step.Type != contracts.AntigravityStepTypeGeneric ||
		step.Metadata.ToolCall.Name != contracts.AntigravityToolUpdateSteps ||
		step.Status != contracts.AntigravityStepStatusDone {
		return todoevents.Event{}, false
	}
	rawSteps, ok := decodeUpdateSteps(step.Metadata.ToolCall.ArgumentsJSON, step.Generic.Args.Steps)
	if !ok {
		return todoevents.Event{}, false
	}
	items := make([]todoevents.Item, 0, len(rawSteps))
	for _, entry := range rawSteps {
		title := strings.TrimSpace(entry.Title)
		if title == "" {
			continue
		}
		items = append(items, todoevents.Item{
			Content: title,
			Status:  todoevents.StatusFromProviderWord(entry.Status),
		})
	}
	return todoevents.Event{Kind: todoevents.KindSnapshot, Snapshot: items}, true
}

func decodeUpdateSteps(argumentsJSON, genericStepsJSON string) ([]updateStepsItem, bool) {
	if strings.TrimSpace(argumentsJSON) != "" {
		var args struct {
			Steps *[]updateStepsItem `json:"steps"`
		}
		if json.Unmarshal([]byte(argumentsJSON), &args) != nil || args.Steps == nil {
			return nil, false
		}
		return *args.Steps, true
	}
	if strings.TrimSpace(genericStepsJSON) == "" {
		return nil, false
	}
	var steps []updateStepsItem
	if json.Unmarshal([]byte(genericStepsJSON), &steps) != nil || steps == nil {
		return nil, false
	}
	return steps, true
}
