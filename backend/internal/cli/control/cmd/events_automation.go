package cmd

import (
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

var automationNoticeKinds = map[leapmuxv1.AutomationNoticeKind]string{
	leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED:          kindAutomationCreated,
	leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_STARTED:      kindAutomationRunStarted,
	leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_ENDED:        kindAutomationRunEnded,
	leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CHECK_FAILED:     kindAutomationCheckFailed,
	leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CONDITION_FAILED: kindAutomationConditionFailed,
}

// onAutomationNotice prints what happened to an Automation. The notice has no workspace. The last level of the Automation has
// it, so a stream of one workspace prints nothing about an Automation that it does not know yet.
func (s *eventStream) onAutomationNotice(fs *feedState, notice *leapmuxv1.AutomationNotice) error {
	kind, known := automationNoticeKinds[notice.GetKind()]
	level := fs.automations[notice.GetAutomationId()]
	if !known || s.workspace != "" && level.GetWorkspaceId() != s.workspace {
		return nil
	}
	return s.emit(automationNoticeEvent(kind, fs.workerID, notice, level))
}

// automationNoticeEvent describes a notice. The level is nil when the stream does not know the Automation.
func automationNoticeEvent(kind, workerID string, notice *leapmuxv1.AutomationNotice, level *leapmuxv1.Automation) streamEvent {
	run := notice.GetRun()
	ev := streamEvent{
		Kind: kind, WorkspaceID: level.GetWorkspaceId(), WorkerID: workerID, AutomationID: notice.GetAutomationId(), Title: notice.GetAutomationName(),
		RunID: run.GetRunId(), AutomationEventID: notice.GetEventId(), Status: enumToken(run.GetStatus()), Error: run.GetFailure(),
	}
	if run.GetAgentId() != "" {
		ev.TabID, ev.TabType = run.GetAgentId(), resolve.TabTypeWireName(leapmuxv1.TabType_TAB_TYPE_AGENT)
	}
	name := fmt.Sprintf("%q", notice.GetAutomationName())
	switch kind {
	case kindAutomationCreated:
		ev.Summary = name
	case kindAutomationRunStarted:
		ev.Summary = name + " started a run: " + run.GetTitle()
	case kindAutomationRunEnded:
		ev.Summary = withError(name+": "+tokenWords(ev.Status), ev.Error)
	case kindAutomationCheckFailed:
		title := ""
		for _, event := range level.GetEvents() {
			if event.GetEventId() == notice.GetEventId() {
				title, ev.Error = fmt.Sprintf(" %q", event.GetTitle()), event.GetFailure()
			}
		}
		ev.Summary = withError("the check"+title+" of "+name+" cannot look", ev.Error)
	case kindAutomationConditionFailed:
		ev.Summary = withError("the condition of "+name+" failed", ev.Error)
	}
	return ev
}
