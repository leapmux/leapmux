package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

// copilotProvider is the stateless wire-format plugin for GitHub Copilot. It answers
// the questions the service layer asks without a running agent.
//
// Every method below states a decision about Copilot's NATIVE protocol. A default
// that Copilot simply takes needs no method here.
type copilotProvider struct {
	agent.ProviderDefaults
}

func copilotCompactionSucceeded(data json.RawMessage) bool {
	var payload struct {
		Success bool `json:"success"`
	}
	return json.Unmarshal(data, &payload) == nil && payload.Success
}

// Classify identifies every native compaction end as a notification boundary.
func (copilotProvider) Classify(raw json.RawMessage) agent.NotificationClassification {
	if data, ok := copilotEventOfType(raw, contracts.CopilotEventSessionCompactionComplete); ok {
		if copilotCompactionSucceeded(data) {
			return agent.CompactionBoundaryNotification()
		}
		return agent.IncompleteCompactionBoundaryNotification()
	}
	return agent.NotificationClassification{}
}

// ValidateAttachment refuses a binary file, whose file name alone reaches the
// model. Copilot gives a PDF to a model on the Responses or the Messages API as a
// file. On Chat Completions it sends the PDF's file name alone, which the echo of
// the message states (reportUnreadDocuments).
func (copilotProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	if err := (agent.ProviderDefaults{}).ValidateAttachment(attachment); err != nil {
		return err
	}
	if attachment.Kind == contracts.AttachmentMediaKindBinary {
		return fmt.Errorf("copilot cannot deliver %s attachment %q to its model", attachment.Kind, attachment.Filename)
	}
	return nil
}

// IsInterrupt recognizes Copilot's own abort frame.
//
// The frontend uses the InterruptAgent remote procedure call. This parser supports
// raw provider input from another caller.
func (copilotProvider) IsInterrupt(content string) bool {
	var frame struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal([]byte(content), &frame); err != nil {
		return false
	}
	return frame.Method == "session.abort"
}

// ListStoredSessions reads Copilot's own per-session sidecars. See sessions.go.
func (copilotProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return copilotStoredSessions(ctx, q)
}

// copilotSessionEventFrame is the part of a stored native frame that identifies its event.
type copilotSessionEventFrame struct {
	Method string `json:"method"`
	Params struct {
		SessionID string `json:"sessionId"`
		Event     struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		} `json:"event"`
	} `json:"params"`
}

// copilotEventOfType decodes one stored native frame and reports its event data when
// the frame carries the event that `eventType` identifies.
//
// The byte search is the cheap exit for the great majority of rows. What decides
// CORRECTNESS is the exact check that follows: a tool result that merely quotes the
// event name carries its own `method`, and the decode rejects it.
func copilotEventOfType(content []byte, eventType string) (json.RawMessage, bool) {
	if !bytes.Contains(content, []byte(`"`+eventType+`"`)) {
		return nil, false
	}
	var frame copilotSessionEventFrame
	if json.Unmarshal(content, &frame) != nil || frame.Method != copilotMethodSessionEvent {
		return nil, false
	}
	if frame.Params.Event.Type != eventType {
		return nil, false
	}
	return frame.Params.Event.Data, true
}

// ExtractTodoEvent reads Copilot's to-do list off one persisted message.
//
// The list rides the `update_todo` tool call, and Copilot's own schema describes that
// tool's single argument as "a markdown checklist of TODO items showing completed and
// pending tasks". The checklist is therefore the provider's own statement of the
// list, and the whole list arrives on every call, so this is a snapshot.
func (copilotProvider) ExtractTodoEvent(_ string, content []byte, _ func() []byte) (todoevents.Event, bool) {
	if bytes.Contains(content, []byte(contracts.CopilotLeapmuxRowTypeSqlTodos)) {
		var snapshot struct {
			Type string          `json:"type"`
			Rows json.RawMessage `json:"rows"`
		}
		if json.Unmarshal(content, &snapshot) == nil && snapshot.Type == contracts.CopilotLeapmuxRowTypeSqlTodos {
			rows, ok := decodeCopilotSQLTodos(snapshot.Rows)
			if !ok {
				return todoevents.Event{}, false
			}
			items := make([]todoevents.Item, 0, len(rows))
			for _, row := range rows {
				text := strings.TrimSpace(row.Title)
				if text == "" {
					text = strings.TrimSpace(row.Description)
				}
				if text == "" {
					continue
				}
				status := todoevents.StatusPending
				switch row.Status {
				case "done":
					status = todoevents.StatusCompleted
				case "in_progress":
					status = todoevents.StatusInProgress
				case "blocked":
					status = todoevents.StatusBlocked
				}
				items = append(items, todoevents.Item{ID: row.ID, Content: text, ActiveForm: text, Description: row.Description, Status: status})
			}
			return todoevents.Event{Kind: todoevents.KindSnapshot, Snapshot: items}, true
		}
	}
	data, ok := copilotEventOfType(content, contracts.CopilotEventToolStarted)
	if !ok {
		return todoevents.Event{}, false
	}
	var start struct {
		ToolName  string `json:"toolName"`
		Arguments struct {
			Todos string `json:"todos"`
		} `json:"arguments"`
	}
	if json.Unmarshal(data, &start) != nil || start.ToolName != contracts.CopilotToolUpdateTodo {
		return todoevents.Event{}, false
	}
	return todoevents.Event{Kind: todoevents.KindSnapshot, Snapshot: parseCopilotChecklist(start.Arguments.Todos)}, true
}

// copilotSQLTodo is one row from plan.readSqlTodos. Native columns are optional.
type copilotSQLTodo struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

// decodeCopilotSQLTodos rejects malformed data without clearing a stored to-do list.
func decodeCopilotSQLTodos(raw json.RawMessage) ([]*copilotSQLTodo, bool) {
	var rows []*copilotSQLTodo
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil, false
	}
	for _, row := range rows {
		if row == nil {
			return nil, false
		}
	}
	return rows, true
}

// copilotChecklistItem matches one markdown task-list row.
//
// The pattern is the same one the browser plugin applies, and
// testdata/copilot_checklist_conformance.json is the corpus both suites replay.
var copilotChecklistItem = regexp.MustCompile(`^[ \t]*[-*+][ \t]+\[(.)\][ \t]+(\S.*)?$`)

// parseCopilotChecklist reads a markdown task list.
//
// Only the two markers that the markdown task-list syntax defines are read as
// finished and unfinished. Every other marker reads as pending, which is the answer
// todoevents.StatusFromProviderWord already gives an unrecognized status word: a state that
// this build cannot understand must not be shown as done.
func parseCopilotChecklist(checklist string) []todoevents.Item {
	items := make([]todoevents.Item, 0)
	for line := range strings.SplitSeq(checklist, "\n") {
		match := copilotChecklistItem.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if match == nil {
			continue
		}
		text := strings.TrimSpace(match[2])
		if text == "" {
			continue
		}
		status := todoevents.StatusPending
		if match[1] == "x" || match[1] == "X" {
			status = todoevents.StatusCompleted
		}
		items = append(items, todoevents.Item{Content: text, ActiveForm: text, Status: status})
	}
	return items
}

// ResolveControlResponse turns the neutral answer into Copilot's native answer.
//
// The translation lives in control_response.go, which also classifies the
// plan decision. It is Exit rather than Prompt because the runtime ASKED and stays
// blocked until it is answered. The request name is inside the stored native frame:
// Copilot's control requests carry no `tool_name` envelope, so the shared metadata
// reader leaves ToolName empty and the payload is the only source.
func (copilotProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	if result, ok := providerkit.ResolveWorkspaceTrustResponse(ctx); ok {
		return result
	}
	if result, ok := copilotResolveControlAnswer(ctx); ok {
		return result
	}
	return agent.DefaultControlResponseResolution(ctx)
}

// PlanModePermissionMode is empty for every kind.
//
// Copilot's plan axis is its SESSION mode, not its permission mode, and the runtime
// leaves plan mode itself when it accepts the exit response -- it then reports
// `session.mode_changed`, which the running agent folds back into its settings. A
// mode pushed from here would travel down the permission-mode axis, whose values are
// manual, assisted and allow-all, and the runtime rejects every other word.
func (copilotProvider) PlanModePermissionMode(agent.PlanModeControlKind) string { return "" }

// PlanApprovalOptions gives the permission mode that the user chose in the plan
// prompt. Without a choice it gives none: the exit leaves the permission mode alone,
// so the session keeps the one that it runs.
func (copilotProvider) PlanApprovalOptions(permissionMode string) map[string]string {
	if permissionMode == "" {
		return nil
	}
	return map[string]string{agent.OptionIDPermissionMode: permissionMode}
}

// PlanApprovalOptionsPrecedeExit is true: Copilot takes `permissions.setMode` while its
// `exit_plan_mode` call waits, and the exit moves the session mode alone. Copilot CLI
// 1.0.128 itself sets the permission mode first and answers the plan second. The
// opposite order leaves a gap: the runtime reports the end of the call and starts the
// next model request at once, so that step could still run in Allow All.
func (copilotProvider) PlanApprovalOptionsPrecedeExit() bool { return true }

// PlanExecutionOptions also leaves the Plan session mode. Copilot keeps plan mode there,
// and a fresh session opens in the session mode of the one before it.
func (p copilotProvider) PlanExecutionOptions(permissionMode string) map[string]string {
	options := map[string]string{copilotOptionSessionMode: contracts.CopilotModeInteractive}
	maps.Copy(options, p.PlanApprovalOptions(permissionMode))
	return options
}

// ChildCapabilities states what a child tab offers. Copilot's task cancel
// stops any subagent (Agent.InterruptChild). Copilot's task message reaches
// only a subagent that runs in the background (Agent.SendChildInput): a
// foreground subagent never reads it.
func (copilotProvider) ChildCapabilities(options optionmap.Map) agent.ChildCapabilities {
	return agent.ChildCapabilities{
		AcceptsMessages:  options[copilotOptionExecutionMode] == copilotExecutionBackground,
		AcceptsInterrupt: true,
	}
}
