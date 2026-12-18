package zcode

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ZCode's task notifications.
//
// ZCode 4.2.0 runs every subagent in the background by default. When one ends,
// ZCode queues a notification for the parent, and the notification starts the
// parent's next turn: a `turn.started` whose `inputSource` is `background_task`
// and whose model-only `input` holds one or more <task-notification> blocks.
// `formatLocalAgentTaskNotification` writes the block of a subagent:
//
//	<task-notification>
//	<task-id>agent_…</task-id>
//	<tool-use-id>the Agent call</tool-use-id>
//	<output-file>…</output-file>
//	<status>completed</status>
//	<summary>Agent "…" finished</summary>
//	<note>…</note>
//	<result>the report</result>
//	<usage>…</usage>
//	</task-notification>
//
// The block is the only place where 4.2.0 states the report. The final
// `subagent_stopped` lifecycle event states the end and no text, and the
// structured `originMeta` of the turn states the status and no text either.
//
// ZCode escapes `&`, `<` and `>` in each value (`escapeXmlText`), so a value
// cannot hold the closing tag of its element. ZCode cuts a notification longer
// than 120,000 characters and appends "\n[truncated]", so the last block can
// lack its closing tags.
const (
	zcodeTaskNotificationOpen  = "<task-notification>"
	zcodeTaskNotificationClose = "</task-notification>"

	// zcodeTaskNotificationCompleted is the status of a run that ended with its
	// report. A parked subagent sends an interim notice, and a failed or a
	// stopped run ends with the lifecycle event, which states its error.
	zcodeTaskNotificationCompleted = "completed"
)

// zcodeTaskNotificationUnescaper reverses ZCode's `escapeXmlText` in one pass,
// so an escaped entity in the original text stays as the original wrote it.
var zcodeTaskNotificationUnescaper = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")

// zcodeTaskNotification is one <task-notification> block.
type zcodeTaskNotification struct {
	taskID string
	status string
	result string
	// hasResult separates an absent <result> from an empty one.
	hasResult bool
}

// parseZCodeTaskNotifications reads each <task-notification> block of input,
// in order. Input without a block gives none.
func parseZCodeTaskNotifications(input string) []zcodeTaskNotification {
	var notices []zcodeTaskNotification
	rest := input
	for {
		start := strings.Index(rest, zcodeTaskNotificationOpen)
		if start < 0 {
			return notices
		}
		rest = rest[start+len(zcodeTaskNotificationOpen):]
		body := rest
		if end := strings.Index(rest, zcodeTaskNotificationClose); end >= 0 {
			body, rest = rest[:end], rest[end+len(zcodeTaskNotificationClose):]
		} else {
			rest = ""
		}
		notice := zcodeTaskNotification{
			taskID: zcodeTaskNotificationField(body, "task-id"),
			status: zcodeTaskNotificationField(body, "status"),
		}
		if value, ok := zcodeTaskNotificationElement(body, "result"); ok {
			notice.result, notice.hasResult = value, true
		}
		notices = append(notices, notice)
	}
}

// zcodeTaskNotificationField reads the text of the first element `name` in body,
// or an empty string when body has no such element.
func zcodeTaskNotificationField(body, name string) string {
	value, _ := zcodeTaskNotificationElement(body, name)
	return value
}

// zcodeTaskNotificationElement reads the text of the first element `name` in
// body. An element whose closing tag is missing runs to the end of body, which
// is how a truncated notification ends.
func zcodeTaskNotificationElement(body, name string) (string, bool) {
	open, closing := "<"+name+">", "</"+name+">"
	start := strings.Index(body, open)
	if start < 0 {
		return "", false
	}
	value := body[start+len(open):]
	if end := strings.Index(value, closing); end >= 0 {
		value = value[:end]
	}
	return zcodeTaskNotificationUnescaper.Replace(value), true
}

// persistZCodeNotifiedSubagentReports writes the report of each subagent run
// that the input of a background-result turn reports as completed.
//
// The notification can arrive on either side of the subagent's final lifecycle
// event: an idle parent starts the notification turn first, and a busy parent
// starts it after the subagent ended. The task ID resolves an active spawn and
// an ended one alike. A later run can already own the row, so
// use the native notification turn and block for both copies. The row
// determines the destination only.
//
// The parent reads the notification in a turn of its own, so the report goes to
// the subagent's tab and to the parent transcript. Only the parent shows the title.
func (a *Agent) persistZCodeNotifiedSubagentReports(sessionID, turnID, input string) {
	for index, notice := range parseZCodeTaskNotifications(input) {
		if notice.status != zcodeTaskNotificationCompleted || strings.TrimSpace(notice.result) == "" {
			continue
		}
		spanID, identity, ok := a.children.notifiedSpawn(notice.taskID)
		if !ok {
			continue
		}
		registryKey := identity.childSessionID
		if registryKey == "" {
			registryKey = spanID
		}
		write := agent.SubagentReportWrite{
			ReportID: fmt.Sprintf("zcode-notice:%q:%q:%d", sessionID, turnID, index),
			Report:   agent.SubagentReport{Text: notice.result},
		}
		childID, _, found, err := a.sink.LookupBackgroundTask(registryKey)
		if err != nil {
			slog.Warn("zcode could not find the child for a report", "row_key", registryKey, "error", err)
		} else if found && childID != "" {
			providerkit.PersistSubagentReport(a.sink.ChildSink(childID), write)
		}
		write.Report.Label = identity.title
		providerkit.PersistSubagentReport(a.sink, write)
	}
}
