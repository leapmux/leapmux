package service

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify/webpush"
)

const (
	maxWebPushLabelRunes     = 120
	maxWebPushUserAgentRunes = 256
)

func webPushVAPIDSubject(endpoint string) string {
	if u, err := url.Parse(strings.TrimSpace(endpoint)); err == nil && u.Scheme == "https" && u.Hostname() != "" {
		return "https://" + u.Host
	}
	return "mailto:notifications@leapmux.local"
}

func (svc *Service) webPushSender() *webpush.Sender {
	if svc.WebPush != nil {
		return svc.WebPush
	}
	svc.defaultWebPushOnce.Do(func() {
		svc.defaultWebPush = webpush.NewSender(svc.Queries, svc.Clock, webPushVAPIDSubject(svc.hubEndpointURL()))
	})
	return svc.defaultWebPush
}

func webPushSubscriptionProto(row db.WebPushSubscription) *leapmuxv1.WebPushSubscription {
	out := &leapmuxv1.WebPushSubscription{
		Id:        row.ID,
		Label:     row.Label,
		UserAgent: row.UserAgent,
		CreatedAt: timestamppb.New(row.CreatedAt.Time),
		LastError: row.LastError,
	}
	if row.LastSentAt.Valid {
		out.LastSentAt = timestamppb.New(row.LastSentAt.Time)
	}
	return out
}

func (svc *Service) handleGetWebPushVapidKey(ctx context.Context, _ channel.Caller, _ *leapmuxv1.GetWebPushVapidKeyRequest, sender channel.ResponseWriter) {
	key, err := svc.webPushSender().Key(ctx)
	if err != nil {
		sendInternalError(sender, "failed to load Web Push signing key")
		return
	}
	sendProtoResponse(sender, &leapmuxv1.GetWebPushVapidKeyResponse{
		PublicKey: slices.Clone(key.PublicKey),
		WorkerId:  svc.WorkerID,
	})
}

func (svc *Service) handleSubscribeWebPush(ctx context.Context, caller channel.Caller, req *leapmuxv1.SubscribeWebPushRequest, sender channel.ResponseWriter) {
	endpointURL, err := webpush.ParseEndpoint(strings.TrimSpace(req.GetEndpoint()))
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if err := webpush.ValidateSubscriptionKeys(req.GetP256Dh(), req.GetAuth()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	label, err := cleanCappedText(req.GetLabel(), maxWebPushLabelRunes, true, "label")
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	userAgent, err := cleanCappedText(req.GetUserAgent(), maxWebPushUserAgentRunes, true, "user_agent")
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, notificationAdminRequired)
		return
	}
	row, err := svc.Queries.UpsertWebPushSubscription(ctx, db.UpsertWebPushSubscriptionParams{
		ID:          id.Generate(),
		OwnerUserID: ownerID,
		Endpoint:    endpointURL.String(),
		P256dh:      slices.Clone(req.GetP256Dh()),
		Auth:        slices.Clone(req.GetAuth()),
		Label:       label,
		UserAgent:   userAgent,
	})
	if errors.Is(err, sql.ErrNoRows) {
		sendFailedPrecondition(sender, "this Web Push endpoint belongs to another account")
		return
	}
	if err != nil {
		sendInternalError(sender, "failed to save Web Push subscription")
		return
	}
	svc.publishNotificationChannelsChanged(caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.SubscribeWebPushResponse{Subscription: webPushSubscriptionProto(row)})
}

func (svc *Service) handleListWebPushSubscriptions(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListWebPushSubscriptionsRequest, sender channel.ResponseWriter) {
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, notificationAdminRequired)
		return
	}
	rows, err := svc.Queries.ListWebPushSubscriptions(ctx, ownerID)
	if err != nil {
		sendInternalError(sender, "failed to list Web Push subscriptions")
		return
	}
	subs := make([]*leapmuxv1.WebPushSubscription, 0, len(rows))
	for _, row := range rows {
		subs = append(subs, webPushSubscriptionProto(row))
	}
	sendProtoResponse(sender, &leapmuxv1.ListWebPushSubscriptionsResponse{Subscriptions: subs})
}

func (svc *Service) handleDeleteWebPushSubscription(ctx context.Context, caller channel.Caller, req *leapmuxv1.DeleteWebPushSubscriptionRequest, sender channel.ResponseWriter) {
	subID := strings.TrimSpace(req.GetSubscriptionId())
	if subID == "" {
		sendInvalidArgument(sender, "subscription_id is required")
		return
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, notificationAdminRequired)
		return
	}
	affected, err := svc.Queries.DeleteWebPushSubscription(ctx, db.DeleteWebPushSubscriptionParams{
		OwnerUserID: ownerID,
		ID:          subID,
	})
	if err != nil {
		sendInternalError(sender, "failed to delete Web Push subscription")
		return
	}
	if affected == 0 {
		sendNotFoundError(sender, "Web Push subscription not found")
		return
	}
	svc.publishNotificationChannelsChanged(caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.DeleteWebPushSubscriptionResponse{})
}

func (svc *Service) handleTestWebPushSubscription(ctx context.Context, caller channel.Caller, req *leapmuxv1.TestWebPushSubscriptionRequest, sender channel.ResponseWriter) {
	subID := strings.TrimSpace(req.GetSubscriptionId())
	if subID == "" {
		sendInvalidArgument(sender, "subscription_id is required")
		return
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, notificationAdminRequired)
		return
	}
	row, err := svc.Queries.GetWebPushSubscription(ctx, db.GetWebPushSubscriptionParams{
		OwnerUserID: ownerID,
		ID:          subID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		sendNotFoundError(sender, "Web Push subscription not found")
		return
	}
	if err != nil {
		sendInternalError(sender, "failed to read Web Push subscription")
		return
	}
	payload := webpush.Payload{
		Title:    "LeapMux test notification",
		Body:     "Web Push notifications are working for " + svc.notificationWorkerName() + ".",
		URL:      "/",
		Tag:      "webpush-test",
		WorkerID: svc.WorkerID,
	}
	var sendErr error
	if svc.sendWebPushTestFn != nil {
		sendErr = svc.sendWebPushTestFn(ctx, row, payload)
	} else {
		sendErr = svc.webPushSender().Send(ctx, row, payload)
	}
	svc.publishNotificationChannelsChanged(caller.UserID)
	if sendErr != nil {
		sendFailedPrecondition(sender, sendErr.Error())
		return
	}
	sendProtoResponse(sender, &leapmuxv1.TestWebPushSubscriptionResponse{})
}
