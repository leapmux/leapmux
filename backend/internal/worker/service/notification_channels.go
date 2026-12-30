package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/internal/worker/notify/messaging"
	"github.com/leapmux/leapmux/internal/worker/notify/webpush"
)

const (
	notificationChannelsDomain = leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATION_CHANNELS
	notificationAdminRequired  = "notification settings require a live direct account caller"
	messagingListenerRequired  = "messaging actions require an authenticated listener Worker"
	messagingAnswerClientID    = "messaging-channel"

	maxWebPushLabelRunes     = 120
	maxWebPushUserAgentRunes = 256
	maxChannelNameRunes      = 80
	maxChannelTargetRunes    = 128
	maxChannelTokenBytes     = 512
	maxChannelAllowedUsers   = 64
	maxChannelUserIDRunes    = 128
	maxChannelWorkerIDRunes  = 128
)

var (
	errMessagingChannelNotFound = errors.New("the messaging channel does not exist")
	errMessagingChannelChanged  = errors.New("the messaging channel changed on another device; refresh and try again")
	errMessagingChannelInvalid  = errors.New("invalid messaging channel settings")
)

type messagingChannelInputError struct {
	message string
}

func (e messagingChannelInputError) Error() string { return e.message }
func (e messagingChannelInputError) Unwrap() error { return errMessagingChannelInvalid }

func webPushVAPIDSubject(endpoint string) string {
	if u, err := url.Parse(strings.TrimSpace(endpoint)); err == nil && u.Scheme == "https" && u.Hostname() != "" {
		return "https://" + u.Host
	}
	return "mailto:notifications@leapmux.local"
}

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

func (svc *Service) webPushSender() *webpush.Sender {
	if svc.WebPush != nil {
		return svc.WebPush
	}
	return webpush.NewSender(svc.Queries, svc.Clock, webPushVAPIDSubject(svc.hubEndpointURL()))
}

func (svc *Service) readMessagingChannels(ctx context.Context) (userid.UserID, []messaging.ChannelVersion, error) {
	owner := svc.RegisteredBy()
	if owner.IsZero() || svc.AccountStore == nil {
		return owner, nil, nil
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		return owner, nil, err
	}
	versions := messagingChannelsIn(view)
	out := make([]messaging.ChannelVersion, 0, len(versions))
	for _, version := range versions {
		cfg := version.Object.GetMessagingChannel()
		if cfg == nil {
			continue
		}
		out = append(out, messaging.ChannelVersion{
			Config:   proto.CloneOf(cfg),
			Revision: version.Object.GetRevision(),
			ChangeID: version.ChangeID,
		})
	}
	return owner, out, nil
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
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure, dispatchPlain, svc.handleGetWebPushVapidKey)
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, dispatchTracked, svc.handleSubscribeWebPush)
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure, dispatchPlain, svc.handleListWebPushSubscriptions)
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure, dispatchTracked, svc.handleDeleteWebPushSubscription)
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure, dispatchPlain, svc.handleTestWebPushSubscription)

	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, dispatchPlain, svc.handleListMessagingChannels)
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, dispatchTracked, svc.handleCreateMessagingChannel)
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, dispatchTracked, svc.handleUpdateMessagingChannel)
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure, dispatchTracked, svc.handleDeleteMessagingChannel)
	registerUserOnly(d, leapmuxv1connect.WorkerNotificationChannelServiceTestMessagingChannelProcedure, dispatchPlain, svc.handleTestMessagingChannel)

	// Authenticate the relay origin and refuse any agent or source-tab lineage BEFORE decoding.
	d.RegisterMode(
		leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
		dispatchTracked,
		svc.requireAuthenticatedListenerOrigin(decodeInto[leapmuxv1.ResolveMessagingActionRequest, *leapmuxv1.ResolveMessagingActionRequest](svc.handleResolveMessagingAction)),
	)
}

func (svc *Service) isNotificationAdmin(caller channel.Caller) bool {
	return caller.IsLiveDirectAccount() && svc.RegisteredBy().MatchesUser(caller.UserID)
}

func (svc *Service) requireNotificationAdmin(caller channel.Caller, sender channel.ResponseWriter) bool {
	if !svc.isNotificationAdmin(caller) {
		sendPermissionDenied(sender, notificationAdminRequired)
		return false
	}
	return true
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

func cleanBoundedText(raw string, maxRunes int, allowEmpty bool, label string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !allowEmpty && trimmed == "" {
		return "", messagingChannelInputError{message: label + " is required"}
	}
	if !utf8.ValidString(trimmed) || utf8.RuneCountInString(trimmed) > maxRunes || strings.ContainsFunc(trimmed, unicode.IsControl) {
		return "", messagingChannelInputError{message: label + " is invalid or too long"}
	}
	return trimmed, nil
}

func cleanTokenText(raw string, maxBytes int, allowEmpty bool, label string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !allowEmpty && trimmed == "" {
		return "", messagingChannelInputError{message: label + " is required"}
	}
	if trimmed == "" {
		return "", nil
	}
	if !utf8.ValidString(trimmed) || len(trimmed) > maxBytes || strings.ContainsFunc(trimmed, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}) {
		return "", messagingChannelInputError{message: label + " contains invalid characters or is too long"}
	}
	return trimmed, nil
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

func (svc *Service) handleGetWebPushVapidKey(ctx context.Context, caller channel.Caller, _ *leapmuxv1.GetWebPushVapidKeyRequest, sender channel.ResponseWriter) {
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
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
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
	endpointURL, err := webpush.ParseEndpoint(strings.TrimSpace(req.GetEndpoint()))
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if err := webpush.ValidateSubscriptionKeys(req.GetP256Dh(), req.GetAuth()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	label, err := cleanBoundedText(req.GetLabel(), maxWebPushLabelRunes, true, "label")
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	userAgent, err := cleanBoundedText(req.GetUserAgent(), maxWebPushUserAgentRunes, true, "user_agent")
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
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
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
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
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
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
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

func defaultMessagingRouting() *leapmuxv1.MessagingChannelRouting {
	return &leapmuxv1.MessagingChannelRouting{
		AgentPrompts:       true,
		AutomationFailures: true,
		NotifyCommands:     true,
		TurnErrors:         true,
	}
}

func normalizeMessagingChannelConfig(channelID string, kind leapmuxv1.MessagingChannelKind, settings *leapmuxv1.MessagingChannelSettings, existing *leapmuxv1.MessagingChannelConfig) (*leapmuxv1.MessagingChannelConfig, error) {
	if settings == nil {
		return nil, messagingChannelInputError{message: "channel settings are required"}
	}
	switch kind {
	case leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK,
		leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_DISCORD,
		leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM:
	default:
		return nil, messagingChannelInputError{message: "choose Slack, Discord, or Telegram"}
	}
	displayName, err := cleanBoundedText(settings.GetDisplayName(), maxChannelNameRunes, false, "display_name")
	if err != nil {
		return nil, err
	}
	targetChannelID, err := cleanTokenText(settings.GetTargetChannelId(), maxChannelTargetRunes, false, "target_channel_id")
	if err != nil {
		return nil, err
	}
	preferredWorkerID, err := cleanTokenText(settings.GetPreferredWorkerId(), maxChannelWorkerIDRunes, true, "preferred_worker_id")
	if err != nil {
		return nil, err
	}
	botToken, err := cleanTokenText(settings.GetBotToken(), maxChannelTokenBytes, existing != nil, "bot_token")
	if err != nil {
		return nil, err
	}
	if botToken == "" && existing != nil {
		botToken = existing.GetBotToken()
	}
	if botToken == "" {
		return nil, messagingChannelInputError{message: "bot_token is required"}
	}
	var appToken string
	if kind == leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK {
		appToken, err = cleanTokenText(settings.GetAppToken(), maxChannelTokenBytes, existing != nil, "app_token")
		if err != nil {
			return nil, err
		}
		if appToken == "" && existing != nil {
			appToken = existing.GetAppToken()
		}
		if appToken == "" {
			return nil, messagingChannelInputError{message: "Slack channels require an app-level token"}
		}
	}
	seenUsers := make(map[string]struct{}, len(settings.GetAllowedUserIds()))
	allowedUsers := make([]string, 0, len(settings.GetAllowedUserIds()))
	for _, rawUser := range settings.GetAllowedUserIds() {
		userID, err := cleanTokenText(rawUser, maxChannelUserIDRunes, true, "allowed_user_ids")
		if err != nil {
			return nil, err
		}
		if userID == "" {
			continue
		}
		if _, dup := seenUsers[userID]; dup {
			continue
		}
		seenUsers[userID] = struct{}{}
		allowedUsers = append(allowedUsers, userID)
		if len(allowedUsers) > maxChannelAllowedUsers {
			return nil, messagingChannelInputError{message: "too many allowed user IDs"}
		}
	}
	routing := defaultMessagingRouting()
	if settings.GetRouting() != nil {
		routing = proto.CloneOf(settings.GetRouting())
	} else if existing != nil && existing.GetRouting() != nil {
		routing = proto.CloneOf(existing.GetRouting())
	}
	return &leapmuxv1.MessagingChannelConfig{
		Id:                channelID,
		Kind:              kind,
		DisplayName:       displayName,
		Enabled:           settings.GetEnabled(),
		TargetChannelId:   targetChannelID,
		AllowedUserIds:    allowedUsers,
		Routing:           routing,
		BotToken:          botToken,
		AppToken:          appToken,
		PreferredWorkerId: preferredWorkerID,
	}, nil
}

func (svc *Service) messagingChannelToProto(ctx context.Context, version accountstore.Version) *leapmuxv1.MessagingChannel {
	cfg := version.Object.GetMessagingChannel()
	out := &leapmuxv1.MessagingChannel{
		Id:                cfg.GetId(),
		Kind:              cfg.GetKind(),
		DisplayName:       cfg.GetDisplayName(),
		Enabled:           cfg.GetEnabled(),
		TargetChannelId:   cfg.GetTargetChannelId(),
		AllowedUserIds:    slices.Clone(cfg.GetAllowedUserIds()),
		Routing:           proto.CloneOf(cfg.GetRouting()),
		HasBotToken:       cfg.GetBotToken() != "",
		HasAppToken:       cfg.GetAppToken() != "",
		PreferredWorkerId: cfg.GetPreferredWorkerId(),
		ConfigChangeId:    version.ChangeID,
	}
	if !version.ChangedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(version.ChangedAt)
	}
	if !cfg.GetEnabled() {
		out.Status = leapmuxv1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_DISABLED
		return out
	}
	if svc.Messaging != nil {
		activeWorker, st := svc.Messaging.ActiveListener(ctx, cfg.GetId(), version.Object.GetRevision())
		out.ActiveListenerWorkerId = activeWorker
		out.Status = st.State
		out.LastError = st.Error
		if !st.ConnectedAt.IsZero() {
			out.ConnectedAt = timestamppb.New(st.ConnectedAt)
		}
	}
	if out.Status == leapmuxv1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_UNSPECIFIED {
		if out.ActiveListenerWorkerId != "" {
			out.Status = leapmuxv1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED
		} else {
			out.Status = leapmuxv1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_STANDBY
		}
	}
	return out
}

func sendMessagingChannelWriteError(sender channel.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, errMessagingChannelInvalid):
		sendInvalidArgument(sender, err.Error())
	case errors.Is(err, errMessagingChannelNotFound):
		sendNotFoundError(sender, err.Error())
	case errors.Is(err, errMessagingChannelChanged):
		sendFailedPrecondition(sender, err.Error())
	default:
		sendAccountStoreError(sender, what, err)
	}
}

func (svc *Service) handleListMessagingChannels(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListMessagingChannelsRequest, sender channel.ResponseWriter) {
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
	if svc.AccountStore == nil {
		sendUnavailable(sender, "the account store is unavailable")
		return
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "list messaging channels", err)
		return
	}
	versions := messagingChannelsIn(view)
	slices.SortFunc(versions, func(a, b accountstore.Version) int {
		if c := cmp.Compare(strings.ToLower(a.Object.GetMessagingChannel().GetDisplayName()), strings.ToLower(b.Object.GetMessagingChannel().GetDisplayName())); c != 0 {
			return c
		}
		return cmp.Compare(a.Object.GetMessagingChannel().GetId(), b.Object.GetMessagingChannel().GetId())
	})
	channels := make([]*leapmuxv1.MessagingChannel, 0, len(versions))
	for _, version := range versions {
		channels = append(channels, svc.messagingChannelToProto(ctx, version))
	}
	sendProtoResponse(sender, &leapmuxv1.ListMessagingChannelsResponse{Channels: channels})
}

func (svc *Service) handleCreateMessagingChannel(ctx context.Context, caller channel.Caller, req *leapmuxv1.CreateMessagingChannelRequest, sender channel.ResponseWriter) {
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
	if svc.AccountStore == nil {
		sendUnavailable(sender, "the account store is unavailable")
		return
	}
	channelID := id.Generate()
	objectID := seal.MessagingChannelObjectPrefix + channelID
	if err := seal.ValidateObjectID(objectID); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	cfg, err := normalizeMessagingChannelConfig(channelID, req.GetKind(), req.GetSettings(), nil)
	if err != nil {
		sendMessagingChannelWriteError(sender, "create messaging channel", err)
		return
	}
	_, err = svc.AccountStore.Change(ctx, id.Generate(), func(view accountstore.View) ([]*leapmuxv1.StoredObject, error) {
		if reason := view.WaitReason(); reason != nil {
			return nil, reason
		}
		return []*leapmuxv1.StoredObject{{
			ObjectId:  objectID,
			ChangedBy: changedByUser(),
			Body:      &leapmuxv1.StoredObject_MessagingChannel{MessagingChannel: proto.CloneOf(cfg)},
		}}, nil
	})
	if err != nil {
		sendMessagingChannelWriteError(sender, "create messaging channel", err)
		return
	}
	if svc.Messaging != nil {
		svc.Messaging.Wake()
	}
	svc.publishNotificationChannelsChanged(caller.UserID)
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read created messaging channel", err)
		return
	}
	version, ok := view.Object(objectID)
	if !ok || version.Object.GetDeleted() || version.Object.GetMessagingChannel() == nil {
		sendInternalError(sender, "the created messaging channel was not found after commit")
		return
	}
	sendProtoResponse(sender, &leapmuxv1.CreateMessagingChannelResponse{Channel: svc.messagingChannelToProto(ctx, version)})
}

func (svc *Service) handleUpdateMessagingChannel(ctx context.Context, caller channel.Caller, req *leapmuxv1.UpdateMessagingChannelRequest, sender channel.ResponseWriter) {
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
	if svc.AccountStore == nil {
		sendUnavailable(sender, "the account store is unavailable")
		return
	}
	channelID := strings.TrimSpace(req.GetChannelId())
	objectID := seal.MessagingChannelObjectPrefix + channelID
	if channelID == "" || seal.ValidateObjectID(objectID) != nil {
		sendInvalidArgument(sender, "channel_id is required")
		return
	}
	if req.GetSettings() == nil {
		sendInvalidArgument(sender, "channel settings are required")
		return
	}
	build := func(view accountstore.View) ([]*leapmuxv1.StoredObject, error) {
		present, ok := view.Object(objectID)
		if !ok || present.Object.GetDeleted() || present.Object.GetMessagingChannel() == nil {
			if reason := view.WaitReason(); reason != nil {
				return nil, reason
			}
			return nil, errMessagingChannelNotFound
		}
		if expected := strings.TrimSpace(req.GetExpectedChangeId()); expected != "" && expected != present.ChangeID {
			if reason := view.WaitReason(); reason != nil {
				return nil, reason
			}
			return nil, errMessagingChannelChanged
		}
		updated, err := normalizeMessagingChannelConfig(channelID, present.Object.GetMessagingChannel().GetKind(), req.GetSettings(), present.Object.GetMessagingChannel())
		if err != nil {
			return nil, err
		}
		return []*leapmuxv1.StoredObject{{
			ObjectId:  objectID,
			ChangedBy: changedByUser(),
			Body:      &leapmuxv1.StoredObject_MessagingChannel{MessagingChannel: updated},
		}}, nil
	}
	_, err := svc.AccountStore.Change(ctx, id.Generate(), build)
	if errors.Is(err, errMessagingChannelChanged) {
		svc.refreshAccountStore(ctx)
		_, err = svc.AccountStore.Change(ctx, id.Generate(), build)
	}
	if err != nil {
		sendMessagingChannelWriteError(sender, "update messaging channel", err)
		return
	}
	if svc.Messaging != nil {
		svc.Messaging.Wake()
	}
	svc.publishNotificationChannelsChanged(caller.UserID)
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read updated messaging channel", err)
		return
	}
	version, ok := view.Object(objectID)
	if !ok || version.Object.GetDeleted() || version.Object.GetMessagingChannel() == nil {
		sendNotFoundError(sender, errMessagingChannelNotFound.Error())
		return
	}
	sendProtoResponse(sender, &leapmuxv1.UpdateMessagingChannelResponse{Channel: svc.messagingChannelToProto(ctx, version)})
}

func (svc *Service) handleDeleteMessagingChannel(ctx context.Context, caller channel.Caller, req *leapmuxv1.DeleteMessagingChannelRequest, sender channel.ResponseWriter) {
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
	if svc.AccountStore == nil {
		sendUnavailable(sender, "the account store is unavailable")
		return
	}
	channelID := strings.TrimSpace(req.GetChannelId())
	objectID := seal.MessagingChannelObjectPrefix + channelID
	if channelID == "" || seal.ValidateObjectID(objectID) != nil {
		sendInvalidArgument(sender, "channel_id is required")
		return
	}
	build := func(view accountstore.View) ([]*leapmuxv1.StoredObject, error) {
		present, ok := view.Object(objectID)
		if !ok || present.Object.GetDeleted() || present.Object.GetMessagingChannel() == nil {
			if reason := view.WaitReason(); reason != nil {
				return nil, reason
			}
			return nil, errMessagingChannelNotFound
		}
		if expected := strings.TrimSpace(req.GetExpectedChangeId()); expected != "" && expected != present.ChangeID {
			if reason := view.WaitReason(); reason != nil {
				return nil, reason
			}
			return nil, errMessagingChannelChanged
		}
		return []*leapmuxv1.StoredObject{{
			ObjectId:  objectID,
			Deleted:   true,
			ChangedBy: changedByUser(),
		}}, nil
	}
	_, err := svc.AccountStore.Change(ctx, id.Generate(), build)
	if errors.Is(err, errMessagingChannelChanged) {
		svc.refreshAccountStore(ctx)
		_, err = svc.AccountStore.Change(ctx, id.Generate(), build)
	}
	if err != nil {
		sendMessagingChannelWriteError(sender, "delete messaging channel", err)
		return
	}
	_ = svc.Queries.DeleteMessagingChannelRuntime(ctx, channelID)
	if svc.Messaging != nil {
		svc.Messaging.Wake()
	}
	svc.publishNotificationChannelsChanged(caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.DeleteMessagingChannelResponse{})
}

func (svc *Service) handleTestMessagingChannel(ctx context.Context, caller channel.Caller, req *leapmuxv1.TestMessagingChannelRequest, sender channel.ResponseWriter) {
	if !svc.requireNotificationAdmin(caller, sender) {
		return
	}
	if svc.AccountStore == nil {
		sendUnavailable(sender, "the account store is unavailable")
		return
	}
	channelID := strings.TrimSpace(req.GetChannelId())
	objectID := seal.MessagingChannelObjectPrefix + channelID
	if channelID == "" || seal.ValidateObjectID(objectID) != nil {
		sendInvalidArgument(sender, "channel_id is required")
		return
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read messaging channel", err)
		return
	}
	version, ok := view.Object(objectID)
	if !ok || version.Object.GetDeleted() || version.Object.GetMessagingChannel() == nil {
		sendNotFoundError(sender, errMessagingChannelNotFound.Error())
		return
	}
	cfg := proto.CloneOf(version.Object.GetMessagingChannel())
	var testErr error
	switch {
	case svc.sendMessagingTestFn != nil:
		testErr = svc.sendMessagingTestFn(ctx, cfg)
	case svc.Messaging != nil:
		testErr = svc.Messaging.Test(ctx, cfg)
	default:
		sendUnavailable(sender, "the messaging manager is unavailable")
		return
	}
	if testErr != nil {
		sendFailedPrecondition(sender, testErr.Error())
		return
	}
	sendProtoResponse(sender, &leapmuxv1.TestMessagingChannelResponse{})
}

// ResolveLocalMessagingAction applies a messaging action from the local Worker's
// own listener through the exact same Hub-lease and AccountStore verification
// boundary as a cross-Worker relayed call.
func (svc *Service) ResolveLocalMessagingAction(ctx context.Context, req *leapmuxv1.ResolveMessagingActionRequest) (*leapmuxv1.ResolveMessagingActionResponse, error) {
	resp, code, err := svc.resolveMessagingAction(ctx, svc.WorkerID, req)
	if err == nil {
		return resp, nil
	}
	if isPreAdmissionCode(code) {
		return nil, messaging.Refusal{}
	}
	return nil, err
}

func isPreAdmissionCode(code codes.Code) bool {
	switch code {
	case codes.PermissionDenied, codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound:
		return true
	default:
		return false
	}
}

func (svc *Service) handleResolveMessagingAction(ctx context.Context, caller channel.Caller, req *leapmuxv1.ResolveMessagingActionRequest, sender channel.ResponseWriter) {
	resp, code, err := svc.resolveMessagingAction(ctx, caller.RelayWorkerID, req)
	if err != nil {
		_ = sender.SendError(int32(code), err.Error())
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) verifyMessagingActionListener(ctx context.Context, listenerWorkerID string, req *leapmuxv1.ResolveMessagingActionRequest) (codes.Code, error) {
	if svc.MessagingHub == nil || svc.AccountStore == nil {
		return codes.Unavailable, errors.New("messaging listener verification is unavailable")
	}
	lease, err := svc.MessagingHub.GetMessagingListener(ctx, req.GetChannelId())
	if err != nil {
		return codes.Unavailable, errors.New("could not verify the messaging listener lease")
	}
	if lease.GetWorkerId() == "" ||
		lease.GetWorkerId() != listenerWorkerID ||
		lease.GetLeaseId() != req.GetLeaseId() ||
		lease.GetConfigRevision() == 0 ||
		lease.GetConfigRevision() != req.GetConfigRevision() {
		return codes.PermissionDenied, errors.New("the messaging listener lease is no longer active")
	}
	objectID := seal.MessagingChannelObjectPrefix + req.GetChannelId()
	loadChannel := func() (accountstore.Version, bool, error) {
		view, err := svc.AccountStore.View(ctx)
		if err != nil {
			return accountstore.Version{}, false, err
		}
		version, ok := view.Object(objectID)
		return version, ok, nil
	}
	version, ok, err := loadChannel()
	if err != nil {
		return codes.Unavailable, errors.New("could not read messaging channel configuration")
	}
	if !ok || version.Object.GetRevision() < lease.GetConfigRevision() {
		svc.refreshAccountStore(ctx)
		version, ok, err = loadChannel()
		if err != nil {
			return codes.Unavailable, errors.New("could not refresh messaging channel configuration")
		}
	}
	if !ok || version.Object.GetDeleted() || version.Object.GetMessagingChannel() == nil {
		return codes.FailedPrecondition, errors.New("the messaging channel is no longer active")
	}
	if version.Object.GetRevision() != lease.GetConfigRevision() {
		return codes.FailedPrecondition, errors.New("the messaging channel configuration changed")
	}
	cfg := version.Object.GetMessagingChannel()
	if !cfg.GetEnabled() {
		return codes.FailedPrecondition, errors.New("the messaging channel is disabled")
	}
	if cfg.GetTargetChannelId() != req.GetExternalDestinationId() {
		return codes.PermissionDenied, errors.New("the action destination does not match the messaging channel")
	}
	if !slices.Contains(cfg.GetAllowedUserIds(), req.GetExternalUserId()) {
		return codes.PermissionDenied, errors.New("this external user is not allowed to answer prompts")
	}
	return codes.OK, nil
}

func (svc *Service) resolveMessagingAction(ctx context.Context, listenerWorkerID string, req *leapmuxv1.ResolveMessagingActionRequest) (*leapmuxv1.ResolveMessagingActionResponse, codes.Code, error) {
	if listenerWorkerID == "" ||
		req.GetToken() == "" ||
		req.GetChannelId() == "" ||
		req.GetExternalUserId() == "" ||
		req.GetExternalDestinationId() == "" ||
		req.GetLeaseId() == "" ||
		req.GetConfigRevision() == 0 {
		return nil, codes.InvalidArgument, errors.New("incomplete messaging action request")
	}
	if err := seal.ValidateObjectID(seal.MessagingChannelObjectPrefix + req.GetChannelId()); err != nil {
		return nil, codes.InvalidArgument, errors.New("invalid messaging channel ID")
	}
	// Verify the channel, active Hub lease, and committed config BEFORE reading the action token or touching the prompt.
	if code, err := svc.verifyMessagingActionListener(ctx, listenerWorkerID, req); err != nil {
		return nil, code, err
	}
	if svc.Notifications == nil {
		return nil, codes.Unavailable, errors.New("notification dispatcher is unavailable")
	}
	actionRow, err := svc.Notifications.Action(ctx, req.GetToken(), req.GetChannelId())
	if err != nil {
		return nil, codes.NotFound, errors.New("this messaging action is invalid or expired")
	}
	dbAgent, err := svc.getAgentByID(ctx, actionRow.AgentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codes.NotFound, errors.New("the agent for this action no longer exists")
	}
	if err != nil {
		return nil, codes.Internal, errors.New("could not load the agent for this action")
	}
	if dbAgent.WorkspaceArchived {
		return nil, codes.FailedPrecondition, errors.New("agent belongs to an archived workspace")
	}
	// If this exact claim already has a durable answer record (for example, a duplicate click
	// or retry after a lost reply), return its recorded state without issuing a second decision.
	if existing, answerErr := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
		AgentID: dbAgent.ID, RequestID: actionRow.RequestID, ClaimToken: actionRow.ClaimToken,
	}); answerErr == nil {
		opErr := svc.resumeControlResponseFinalization(bgCtx(), existing)
		state, _ := svc.reportControlResponseState(dbAgent, actionRow.RequestID, actionRow.ClaimToken, opErr)
		return &leapmuxv1.ResolveMessagingActionResponse{
			ResolvedSummary: messagingResolvedSummary(state),
			AnsweredBefore:  svc.messagingAnsweredBefore(dbAgent, existing, actionRow),
			State:           state,
		}, codes.OK, nil
	} else if !errors.Is(answerErr, sql.ErrNoRows) {
		return nil, codes.Internal, errors.New("could not read the control response state")
	}
	row, found, err := svc.Output.LookupControlRequest(ctx, dbAgent.ID, actionRow.RequestID)
	if err != nil {
		return nil, codes.Internal, errors.New("could not look up the pending control request")
	}
	if !found || row.ClaimToken != actionRow.ClaimToken {
		state, stateErr := controlResponseState(ctx, svc.Output, dbAgent.ID, actionRow.RequestID, actionRow.ClaimToken)
		if stateErr != nil {
			return nil, codes.Internal, errors.New("could not read the control request state")
		}
		return &leapmuxv1.ResolveMessagingActionResponse{
			ResolvedSummary: messagingResolvedSummary(state),
			AnsweredBefore:  true,
			State:           state,
		}, codes.OK, nil
	}
	plugin := svc.Agents.Registry().Plugin(dbAgent.AgentProvider)
	prompt := controlRequestPrompt(svc.Queries, plugin, dbAgent.ID, row.controlRequest())
	if controlprompt.AsksSecret(prompt) {
		return nil, codes.PermissionDenied, errors.New("secret prompts can only be answered in LeapMux")
	}
	decision, err := buildMessagingControlDecision(prompt, actionRow.Action, actionRow.OptionValue)
	if err != nil {
		return nil, codes.FailedPrecondition, errors.New("this prompt cannot be answered from a messaging channel")
	}
	var admitCode codes.Code
	answerResp, err := svc.answerControlWithAdmission(ctx, dbAgent, &leapmuxv1.AnswerControlRequest{
		AgentId:    dbAgent.ID,
		RequestId:  actionRow.RequestID,
		ClaimToken: actionRow.ClaimToken,
		Decision:   decision,
		ClientId:   messagingAnswerClientID,
	}, false, func(admitCtx context.Context) error {
		code, verifyErr := svc.verifyMessagingActionListener(admitCtx, listenerWorkerID, req)
		if verifyErr != nil {
			admitCode = code
			return verifyErr
		}
		freshAgent, agentErr := svc.getAgentByID(admitCtx, dbAgent.ID)
		if errors.Is(agentErr, sql.ErrNoRows) {
			admitCode = codes.NotFound
			return errors.New("the agent for this action no longer exists")
		}
		if agentErr != nil {
			admitCode = codes.Internal
			return errors.New("could not load the agent for this action")
		}
		if freshAgent.WorkspaceArchived {
			admitCode = codes.FailedPrecondition
			return errors.New("agent belongs to an archived workspace")
		}
		return nil
	})
	if err != nil {
		if admitCode != codes.OK {
			return nil, admitCode, err
		}
		if errors.Is(err, errInvalidControlArgument) || errors.Is(err, agent.ErrInvalidControlDecision) {
			return nil, codes.FailedPrecondition, err
		}
		return nil, codes.Unavailable, errors.New("could not apply the messaging action")
	}
	state := answerResp.GetState()
	if state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY ||
		state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED {
		return nil, codes.FailedPrecondition, errors.New(sanitizeMessagingActionError(answerResp.GetError()))
	}
	return &leapmuxv1.ResolveMessagingActionResponse{
		ResolvedSummary: messagingResolvedSummary(state),
		AnsweredBefore:  answerResp.GetAnsweredBefore(),
		State:           state,
	}, codes.OK, nil
}

func (svc *Service) messagingAnsweredBefore(dbAgent db.Agent, existing db.ControlResponseAnswer, actionRow db.MessagingActionToken) bool {
	if existing.ByLeapmux || existing.ClientID != messagingAnswerClientID {
		return true
	}
	plugin := svc.Agents.Registry().Plugin(existing.AgentProvider)
	meta := storedAnswerRequestMetadata(existing)
	prompt := controlRequestPrompt(svc.Queries, plugin, dbAgent.ID, meta.controlRequest())
	decision, err := buildMessagingControlDecision(prompt, actionRow.Action, actionRow.OptionValue)
	if err != nil {
		return true
	}
	answerReq := &leapmuxv1.AnswerControlRequest{
		AgentId:    dbAgent.ID,
		RequestId:  actionRow.RequestID,
		ClaimToken: actionRow.ClaimToken,
		Decision:   decision,
		ClientId:   messagingAnswerClientID,
	}
	return !svc.isStoredAnswer(dbAgent, existing, answerReq)
}

func sanitizeMessagingActionError(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !utf8.ValidString(trimmed) || strings.ContainsFunc(trimmed, unicode.IsControl) || utf8.RuneCountInString(trimmed) > 256 {
		return "this prompt cannot be answered from a messaging channel"
	}
	return trimmed
}

func buildMessagingControlDecision(prompt *leapmuxv1.ControlPrompt, action, optionValue string) (*leapmuxv1.ControlDecision, error) {
	switch action {
	case "approve":
		return controlprompt.ApproveDecision(prompt)
	case "deny":
		return controlprompt.DenyDecision(prompt)
	case "answer":
		return controlprompt.AnswerDecision(prompt, optionValue)
	default:
		return nil, errors.New("unknown messaging action")
	}
}

func messagingResolvedSummary(state leapmuxv1.ControlResponseState) string {
	switch state {
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED:
		return "Response delivered."
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED:
		return "Response completed."
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED:
		return "This request is no longer pending."
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN:
		return "Check LeapMux to see whether the response arrived."
	default:
		return "Waiting for confirmation in LeapMux."
	}
}
