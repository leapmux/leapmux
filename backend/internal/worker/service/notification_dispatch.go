package service

import (
	"net/url"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

func notificationTabLink(tabID string) string {
	if tabID == "" {
		return "/"
	}
	return "/?tab=" + url.QueryEscape(tabID)
}

func (svc *Service) notifyTabAttention(tabID string, kind v1.TabAttentionKind) {
	var title string
	switch kind {
	case v1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR:
		title = "A LeapMux tab reported an error"
	case v1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT:
		title = "A LeapMux tab stopped"
	default:
		return
	}
	svc.Notifications.Publish(notify.Event{
		Kind: notify.TurnError, Owner: svc.agentPublicationOwner(tabID),
		Title: title, URL: notificationTabLink(tabID), Tag: tabID,
	})
}
