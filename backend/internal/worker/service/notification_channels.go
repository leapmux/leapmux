package service

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/internal/worker/notify/messaging"
	"github.com/leapmux/leapmux/internal/worker/notify/webpush"
)

const (
	notificationChannelsDomain = leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATION_CHANNELS
	notificationAdminRequired  = "notification settings require a live direct account caller"
	messagingListenerRequired  = "messaging actions require an authenticated listener Worker"
)

func (svc *Service) hubEndpointURL() string {
	if svc.HubEndpoint == nil {
		return ""
	}
	return strings.TrimSpace(svc.HubEndpoint.URL())
}

// ConfigureNotifications initializes the outbound notification dispatcher,
// Web Push sender, and AccountStore-backed messaging channel manager.
// Call before RegisterAll and before starting background loops.
func (svc *Service) ConfigureNotifications(ctx context.Context, hub messaging.Hub, resolve messaging.Resolver) {
	if svc.Notifications == nil {
		svc.Notifications = notify.NewDispatcher(ctx, svc.DB, svc.Clock, svc.WorkerID, svc.RegisteredBy)
	}
	if svc.WebPush == nil {
		svc.WebPush = webpush.NewSender(svc.Queries, svc.Clock, webPushVAPIDSubject(svc.hubEndpointURL()))
	}
	svc.Notifications.Register(webpush.Channel{Sender: svc.WebPush, WorkerID: svc.WorkerID})
	svc.MessagingHub = hub
	svc.Messaging = messaging.New(messaging.Options{
		Hub:          hub,
		Clock:        svc.Clock,
		Queries:      svc.Queries,
		Dispatcher:   svc.Notifications,
		WorkerID:     svc.WorkerID,
		WorkerName:   svc.notificationWorkerName,
		HubURL:       svc.notificationHubURL,
		Owner:        svc.RegisteredBy,
		ReadChannels: svc.readMessagingChannels,
		Resolve:      resolve,
		Changed:      svc.publishNotificationChannelsChanged,
	})
}

func (svc *Service) notificationWorkerName() string {
	svc.identityMu.RLock()
	name := svc.displayName
	svc.identityMu.RUnlock()
	if name != "" {
		return name
	}
	return svc.WorkerID
}

func (svc *Service) notificationHubURL(ctx context.Context) string {
	if svc.DirectHubURL != nil {
		if raw := strings.TrimSpace(svc.DirectHubURL(ctx)); raw != "" {
			return raw
		}
	}
	return svc.hubEndpointURL()
}

func (svc *Service) publishNotificationChannelsChanged(owner userid.UserID) {
	if owner.IsZero() || svc.PrivateEvents == nil {
		return
	}
	svc.PrivateEvents.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_NotificationChannelsChanged{
			NotificationChannelsChanged: &leapmuxv1.NotificationChannelsChanged{},
		},
	})
}

func registerNotificationChannelHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure, dispatchPlain, notificationAdminRequired, svc.handleGetWebPushVapidKey)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, dispatchTracked, notificationAdminRequired, svc.handleSubscribeWebPush)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure, dispatchPlain, notificationAdminRequired, svc.handleListWebPushSubscriptions)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure, dispatchTracked, notificationAdminRequired, svc.handleDeleteWebPushSubscription)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure, dispatchPlain, notificationAdminRequired, svc.handleTestWebPushSubscription)

	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, dispatchPlain, notificationAdminRequired, svc.handleListMessagingChannels)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, dispatchTracked, notificationAdminRequired, svc.handleCreateMessagingChannel)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, dispatchTracked, notificationAdminRequired, svc.handleUpdateMessagingChannel)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure, dispatchTracked, notificationAdminRequired, svc.handleDeleteMessagingChannel)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerNotificationChannelServiceTestMessagingChannelProcedure, dispatchPlain, notificationAdminRequired, svc.handleTestMessagingChannel)

	registerRelayListenerOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, dispatchTracked, svc.handleResolveMessagingAction)
}

func (svc *Service) isNotificationAdmin(caller channel.Caller) bool {
	return caller.IsLiveDirectAccount() && svc.RegisteredBy().MatchesUser(caller.UserID)
}

func (svc *Service) requireAuthenticatedListenerOrigin(next channel.HandlerFunc) channel.HandlerFunc {
	return func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, sender channel.ResponseWriter) {
		if caller.Origin != channel.CallerOriginRelay ||
			caller.RelayWorkerID == "" ||
			caller.SourceTabID != "" ||
			len(caller.Agents) > 0 ||
			!svc.RegisteredBy().MatchesUser(caller.UserID) {
			sendPermissionDenied(sender, messagingListenerRequired)
			return
		}
		next(ctx, caller, req, sender)
	}
}

func cleanCappedText(raw string, maxRunes int, allowEmpty bool, label string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !allowEmpty && trimmed == "" {
		return "", messagingChannelInputError{message: label + " is required"}
	}
	if !utf8.ValidString(trimmed) || utf8.RuneCountInString(trimmed) > maxRunes || strings.ContainsFunc(trimmed, unicode.IsControl) {
		return "", messagingChannelInputError{message: label + " is invalid or too long"}
	}
	return trimmed, nil
}
