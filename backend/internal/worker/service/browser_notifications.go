package service

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// BrowserHandoffRequested is the manager's OnHandoff: it tells the tab's user
// that an agent handed control over and what the agent asks, with the tab as
// the notification's destination.
func (svc *Service) BrowserHandoffRequested(ctx context.Context, tabID, handoffID string, handoff *leapmuxv1.BrowserHandoff) {
	title := svc.callingTabName(ctx, handoff.GetAgentId()) + " asks you to take over a browser tab"
	svc.notifyBrowserUser(tabID, handoff.GetAgentId(), browserHandoffNotificationID(tabID, handoffID), title, handoff.GetMessage())
}

// BrowserHandoffEnded is the manager's OnHandoffEnded: it clears the
// hand-off's notification, whose request the user answered or whose tab
// closed.
func (svc *Service) BrowserHandoffEnded(userID userid.UserID, tabID, handoffID string) {
	svc.clearNotification(userID, browserHandoffNotificationID(tabID, handoffID))
}

// browserHandoffNotificationID identifies one hand-off on a browser tab.
func browserHandoffNotificationID(tabID, handoffID string) string {
	return "browser-handoff-" + tabID + "-" + handoffID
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
