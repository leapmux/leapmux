package service

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/computer"
)

// computerHandoffRequested is the manager's OnHandoff: it tells the user of the tab that
// an agent asks for help, with the tab as the destination of the notification. The user
// can work somewhere else, and the agent waits only for a limited time.
func (svc *Service) computerHandoffRequested(ctx context.Context, handoff computer.Handoff) {
	svc.publishNotification(handoff.UserID, &leapmuxv1.UserNotification{
		Id:          computerHandoffNotificationID(handoff),
		Title:       svc.callingTabName(ctx, handoff.AgentID) + " asks you to take over a computer",
		Body:        handoff.Message,
		SourceTabId: handoff.AgentID,
		Destination: &leapmuxv1.NotificationDestination{
			Target: &leapmuxv1.NotificationDestination_Tab{Tab: &leapmuxv1.TabIdent{TabId: handoff.TabID, TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER}},
		},
	})
}

// computerHandoffEnded is the manager's OnHandoffEnded: it clears the notification of the
// request.
func (svc *Service) computerHandoffEnded(handoff computer.Handoff) {
	svc.clearNotification(handoff.UserID, computerHandoffNotificationID(handoff))
}

func computerHandoffNotificationID(handoff computer.Handoff) string {
	return "computer-handoff-" + handoff.TabID + "-" + handoff.ID
}
