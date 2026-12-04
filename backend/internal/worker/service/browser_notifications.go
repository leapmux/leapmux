package service

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// BrowserApprovalRequested is the manager's OnApproval: it tells the tab's
// user that an agent's call waits for an approval, with the tab as the
// notification's destination.
func (svc *Service) BrowserApprovalRequested(ctx context.Context, tabID string, approval *leapmuxv1.BrowserApproval) {
	body := approval.GetSummary()
	if origin := approval.GetOrigin(); origin != "" {
		body += " on " + origin
	}
	title := svc.browserSourceName(ctx, approval.GetAgentId()) + " waits for your approval in a browser tab"
	svc.notifyBrowserUser(tabID, approval.GetAgentId(), browserApprovalNotificationID(tabID, approval.GetApprovalId()), title, body)
}

// BrowserApprovalEnded is the manager's OnApprovalEnded: it clears the
// approval's notification, whose tab no longer asks anything.
func (svc *Service) BrowserApprovalEnded(userID userid.UserID, tabID, approvalID string) {
	svc.clearNotification(userID, browserApprovalNotificationID(tabID, approvalID))
}

// browserApprovalNotificationID is the id of an approval's notification. An
// approval id is unique in its tab, so the pair finds the notification again
// when the approval ends.
func browserApprovalNotificationID(tabID, approvalID string) string {
	return "browser-approval-" + tabID + "-" + approvalID
}

// BrowserHandoffRequested is the manager's OnHandoff: it tells the tab's user
// that an agent handed control over and what the agent asks, with the tab as
// the notification's destination.
func (svc *Service) BrowserHandoffRequested(ctx context.Context, tabID string, handoff *leapmuxv1.BrowserHandoff) {
	title := svc.browserSourceName(ctx, handoff.GetAgentId()) + " asks you to take over a browser tab"
	svc.notifyBrowserUser(tabID, handoff.GetAgentId(), browserHandoffNotificationID(tabID), title, handoff.GetMessage())
}

// BrowserHandoffEnded is the manager's OnHandoffEnded: it clears the
// hand-off's notification, whose request the user answered or whose tab
// closed.
func (svc *Service) BrowserHandoffEnded(userID userid.UserID, tabID string) {
	svc.clearNotification(userID, browserHandoffNotificationID(tabID))
}

// browserHandoffNotificationID is the id of a hand-off's notification. A tab
// has at most one hand-off at a time, so the tab finds it again when the
// hand-off ends.
func browserHandoffNotificationID(tabID string) string {
	return "browser-handoff-" + tabID
}

// notifyBrowserUser publishes the notification noticeID to the user of a
// browser tab on behalf of the agent or terminal tab sourceTabID. A tab with
// no registered session has no user to tell.
func (svc *Service) notifyBrowserUser(tabID, sourceTabID, noticeID, title, body string) {
	if svc.Browsers == nil {
		return
	}
	session, ok := svc.Browsers.Registered(tabID)
	if !ok {
		return
	}
	svc.publishNotification(session.UserID(), &leapmuxv1.UserNotification{
		Id:          noticeID,
		Title:       title,
		Body:        body,
		SourceTabId: sourceTabID,
		Destination: &leapmuxv1.NotificationDestination{
			Target: &leapmuxv1.NotificationDestination_Tab{Tab: &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER}},
		},
	})
}

// browserSourceName names the tab that called a browser method, as the
// subject of a notification's title: an agent tab by its provider, such as
// "Claude Code"; a terminal tab as "A terminal"; and any other source as
// "An agent".
func (svc *Service) browserSourceName(ctx context.Context, sourceTabID string) string {
	if sourceTabID == "" {
		return "An agent"
	}
	if agent, err := svc.Queries.GetAgentByID(ctx, sourceTabID); err == nil {
		if _, known := leapmuxv1.AgentProvider_name[int32(agent.AgentProvider)]; known && agent.AgentProvider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			return agentlabels.DisplayName(agent.AgentProvider)
		}
		return "An agent"
	}
	if _, err := svc.Queries.GetTerminal(ctx, sourceTabID); err == nil {
		return "A terminal"
	}
	return "An agent"
}
