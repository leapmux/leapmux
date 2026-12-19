package zcode

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// zcodeSubagentNotification builds one <task-notification> block of a background
// subagent, in the layout of ZCode 4.2.0 (`formatLocalAgentTaskNotification`).
// result is the escaped text, as ZCode writes it; an empty result omits the
// element, as ZCode does when the run wrote no text.
func zcodeSubagentNotification(taskID, spawnCallID, status, escapedResult string) string {
	lines := []string{
		"<task-notification>",
		"<task-id>" + taskID + "</task-id>",
		"<tool-use-id>" + spawnCallID + "</tool-use-id>",
		"<output-file>/tmp/agents/" + taskID + "/output.txt</output-file>",
		"<status>" + status + "</status>",
		`<summary>Agent "file census" finished</summary>`,
		"<note>A task-notification fires each time this agent stops with no live background children of its own. The user can send it another message and resume it, so the same task-id may notify more than once.</note>",
	}
	if escapedResult != "" {
		lines = append(lines, "<result>"+escapedResult+"</result>")
	}
	lines = append(lines,
		"<usage><subagent_tokens>4</subagent_tokens><tool_uses>1</tool_uses><duration_ms>3289</duration_ms></usage>",
		"</task-notification>")
	return strings.Join(lines, "\n")
}

// zcodeNotificationTurnStart is the turn.started payload of the parent turn that
// ZCode 4.2.0 starts to deliver background results: the input is model-only, and
// originMeta states the subagent result without its text.
func zcodeNotificationTurnStart(t *testing.T, input string) string {
	t.Helper()
	return fmt.Sprintf(`{"turnNumber":2,"input":%q,"inputId":"notify-input","inputSource":"background_task","inputVisibility":"model-only",`+
		`"originMeta":{"backgroundSource":"subagent","title":"file census","workId":"agent_1","subagentResult":{"status":"completed"}},"backgroundSource":"subagent"}`, input)
}

// zcodeReportFreeLifecycleEnd is the final lifecycle event of ZCode 4.2.0 for a
// background subagent. It states the end and no report text.
const zcodeReportFreeLifecycleEnd = `{"agentId":"agent_1","executionId":"run-1","agentType":"general-purpose","background":true,` +
	`"childSessionId":"sess_subagent_agent_1","parentToolCallId":"spawn-1","status":"completed","outputFile":"/tmp/agents/agent_1/output.txt",` +
	`"totalDurationMs":3289,"totalToolUseCount":1,"totalTokens":4}`

// zcodeSubagentReports returns the label and the text of each subagent report in
// the transcript of s.
func zcodeSubagentReports(s *agenttest.Sink) [][2]string {
	var reports [][2]string
	for _, n := range s.LeapMuxNotifications() {
		if n[contracts.NotificationFieldType] != contracts.NotificationTypeSubagentReport {
			continue
		}
		label, _ := n[contracts.NotificationFieldLabel].(string)
		text, _ := n[contracts.NotificationFieldText].(string)
		reports = append(reports, [2]string{label, text})
	}
	return reports
}

// ZCode 4.2.0 runs every subagent in the background, and only the task
// notification that starts the next parent turn carries the report. The child
// tab closes with the report, and the parent states which subagent reported.
func TestZCodeTaskNotification_PersistsTheReportOfABackgroundSubagent(t *testing.T) {
	t.Parallel()
	for name, notificationFirst := range map[string]bool{
		// The parent is idle, so the notification turn starts before the final
		// lifecycle event, as the observed 4.2.0 run shows.
		"the notification comes first": true,
		// A busy parent starts the notification turn after the subagent ended.
		"the lifecycle end comes first": false,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, _, _ := newZCodeLifecycleChild(t)
			notification := func(seq int64) []byte {
				return zcodeTurnEventLine(t, seq, "notify", contracts.ZCodeEventTurnStarted,
					zcodeNotificationTurnStart(t, zcodeSubagentNotification("agent_1", "spawn-1", "completed", "There are 42 files.")))
			}
			end := func(seq int64) {
				a.HandleOutput(zcodeEventLine(t, seq, contracts.ZCodeEventSessionUpdated, zcodeBackgroundSubagentTask("completed")))
				a.HandleOutput(zcodeEventLine(t, seq+1, contracts.ZCodeEventSessionUpdated, zcodeReportFreeLifecycleEnd))
			}
			if notificationFirst {
				a.HandleOutput(notification(5))
				end(6)
			} else {
				end(5)
				a.HandleOutput(notification(7))
			}

			childIDs := sink.ChildAgentIDs()
			require.Len(t, childIDs, 1)
			assert.Equal(t, [][2]string{{"", "There are 42 files."}}, zcodeSubagentReports(sink.Child(childIDs[0])),
				"the child tab closes with the report, which needs no label in the subagent's own tab")
			assert.Equal(t, [][2]string{{"file census", "There are 42 files."}}, zcodeSubagentReports(&sink.Sink),
				"the parent names the subagent that reported")
		})
	}
}

func TestZCodeDelayedReportsAcrossRevival(t *testing.T) {
	t.Parallel()
	a, sink, _, _ := newZCodeLifecycleChild(t)
	a.HandleOutput(zcodeEventLine(t, 5, contracts.ZCodeEventSessionUpdated, zcodeBackgroundSubagentTask("completed")))
	a.HandleOutput(zcodeEventLine(t, 6, contracts.ZCodeEventSessionUpdated, zcodeReportFreeLifecycleEnd))
	a.HandleOutput(zcodeEventLine(t, 7, contracts.ZCodeEventToolUpdated, `{"kind":"scheduled","toolCallId":"sm-1","toolName":"SendMessage","input":{"to":"agent_1","message":"Next"}}`))
	a.HandleOutput(zcodeEventLine(t, 8, contracts.ZCodeEventToolUpdated, `{"kind":"result","toolCallId":"sm-1","result":{"success":true,"content":"Message delivered."}}`))
	require.Len(t, sink.RevivedTasks(), 1)
	for i, text := range []string{"First.", "Second."} {
		input := zcodeSubagentNotification("agent_1", "spawn-1", "completed", text)
		line := zcodeTurnEventLine(t, 9+int64(i), fmt.Sprintf("notice-%d", i), contracts.ZCodeEventTurnStarted, zcodeNotificationTurnStart(t, input))
		a.HandleOutput(line)
		a.HandleOutput(line)
	}
	assert.Equal(t, [][2]string{{"file census", "First."}, {"file census", "Second."}}, zcodeSubagentReports(&sink.Sink))
	assert.Equal(t, [][2]string{{"", "First."}, {"", "Second."}}, zcodeSubagentReports(sink.Child(sink.ChildAgentIDs()[0])))
}

// A replay of the notification turn writes the report once.
func TestZCodeTaskNotification_AReplayedNotificationKeepsOneReport(t *testing.T) {
	t.Parallel()
	a, sink, _, _ := newZCodeLifecycleChild(t)
	input := zcodeSubagentNotification("agent_1", "spawn-1", "completed", "There are 42 files.")
	a.HandleOutput(zcodeTurnEventLine(t, 5, "notify", contracts.ZCodeEventTurnStarted, zcodeNotificationTurnStart(t, input)))
	require.NoError(t, sink.ReviveBackgroundTask("sess_subagent_agent_1"))
	a.persistZCodeNotifiedSubagentReports("sess-1", "notify", input)

	childIDs := sink.ChildAgentIDs()
	require.Len(t, childIDs, 1)
	assert.Len(t, zcodeSubagentReports(sink.Child(childIDs[0])), 1)
	assert.Len(t, zcodeSubagentReports(&sink.Sink), 1)
}

// Only a completed run reports. A parked subagent sends an interim notice, and
// a failed or a stopped run reports its end through the lifecycle event.
func TestZCodeTaskNotification_PersistsNoReportOfAnUnfinishedRun(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"parked", "failed", "killed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			a, sink, _, _ := newZCodeLifecycleChild(t)
			a.HandleOutput(zcodeTurnEventLine(t, 5, "notify", contracts.ZCodeEventTurnStarted,
				zcodeNotificationTurnStart(t, zcodeSubagentNotification("agent_1", "spawn-1", status, "Partial output."))))

			childIDs := sink.ChildAgentIDs()
			require.Len(t, childIDs, 1)
			assert.Empty(t, zcodeSubagentReports(sink.Child(childIDs[0])))
			assert.Empty(t, zcodeSubagentReports(&sink.Sink))
		})
	}
}

// A notification of a task that LeapMux does not know, such as a background
// shell or another agent's subagent, writes nothing. A user turn never carries
// a notification of ZCode's own.
func TestZCodeTaskNotification_IgnoresUnknownTasksAndUserTurns(t *testing.T) {
	t.Parallel()
	a, sink, _, _ := newZCodeLifecycleChild(t)
	a.HandleOutput(zcodeTurnEventLine(t, 5, "notify", contracts.ZCodeEventTurnStarted,
		zcodeNotificationTurnStart(t, zcodeSubagentNotification("agent_other", "spawn-other", "completed", "Not ours."))))
	a.HandleOutput(zcodeTurnEventLine(t, 6, "user", contracts.ZCodeEventTurnStarted,
		fmt.Sprintf(`{"turnNumber":3,"input":%q,"inputId":"typed"}`, zcodeSubagentNotification("agent_1", "spawn-1", "completed", "Typed by the user."))))

	childIDs := sink.ChildAgentIDs()
	require.Len(t, childIDs, 1)
	assert.Empty(t, zcodeSubagentReports(sink.Child(childIDs[0])))
	assert.Empty(t, zcodeSubagentReports(&sink.Sink))
}

func TestParseZCodeTaskNotifications(t *testing.T) {
	t.Parallel()
	t.Run("reads each block of a merged turn", func(t *testing.T) {
		t.Parallel()
		input := zcodeSubagentNotification("agent_1", "spawn-1", "completed", "First.") + "\n\n" +
			zcodeSubagentNotification("agent_2", "spawn-2", "parked", "")
		assert.Equal(t, []zcodeTaskNotification{
			{taskID: "agent_1", status: "completed", result: "First.", hasResult: true},
			{taskID: "agent_2", status: "parked"},
		}, parseZCodeTaskNotifications(input))
	})
	t.Run("restores the three characters that ZCode escapes, once", func(t *testing.T) {
		t.Parallel()
		input := zcodeSubagentNotification("agent_1", "spawn-1", "completed",
			"Use &lt;b&gt; for &quot;bold&quot; &amp;amp; keep &amp;lt;tags&amp;gt;.\nSecond line.")
		notices := parseZCodeTaskNotifications(input)
		require.Len(t, notices, 1)
		assert.Equal(t, "Use <b> for &quot;bold&quot; &amp; keep &lt;tags&gt;.\nSecond line.", notices[0].result)
	})
	t.Run("keeps the text and the marker of a truncated notification", func(t *testing.T) {
		t.Parallel()
		full := zcodeSubagentNotification("agent_1", "spawn-1", "completed", "A very long report")
		cut := full[:strings.Index(full, "</result>")-len(" report")] + "\n[truncated]"
		notices := parseZCodeTaskNotifications(cut)
		require.Len(t, notices, 1)
		assert.Equal(t, "A very long\n[truncated]", notices[0].result)
		assert.True(t, notices[0].hasResult)
	})
	t.Run("reads nothing from text without a notification", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, parseZCodeTaskNotifications(""))
		assert.Empty(t, parseZCodeTaskNotifications("Continue working toward the active session goal."))
	})
	t.Run("leaves a field empty when its element is absent", func(t *testing.T) {
		t.Parallel()
		notices := parseZCodeTaskNotifications("<task-notification>\n<status>completed</status>\n</task-notification>")
		assert.Equal(t, []zcodeTaskNotification{{status: "completed"}}, notices)
	})
}
