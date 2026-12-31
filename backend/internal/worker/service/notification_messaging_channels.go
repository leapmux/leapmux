package service

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/notify/messaging"
)

const (
	maxChannelNameRunes     = 80
	maxChannelTargetRunes   = 128
	maxChannelTokenBytes    = 512
	maxChannelAllowedUsers  = 64
	maxChannelUserIDRunes   = 128
	maxChannelWorkerIDRunes = 128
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
	displayName, err := cleanCappedText(settings.GetDisplayName(), maxChannelNameRunes, false, "display_name")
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
		out.Status = leapmuxv1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_STANDBY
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

func (svc *Service) handleListMessagingChannels(ctx context.Context, _ channel.Caller, _ *leapmuxv1.ListMessagingChannelsRequest, sender channel.ResponseWriter) {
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
	const maxConcurrentListenerLookups = 8
	channels := make([]*leapmuxv1.MessagingChannel, len(versions))
	if len(versions) > 0 {
		sem := make(chan struct{}, min(len(versions), maxConcurrentListenerLookups))
		var wg sync.WaitGroup
		for i, version := range versions {
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				channels[i] = svc.messagingChannelToProto(ctx, version)
			})
		}
		wg.Wait()
	}
	sendProtoResponse(sender, &leapmuxv1.ListMessagingChannelsResponse{Channels: channels})
}

func (svc *Service) handleCreateMessagingChannel(ctx context.Context, caller channel.Caller, req *leapmuxv1.CreateMessagingChannelRequest, sender channel.ResponseWriter) {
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

func (svc *Service) mutateMessagingChannel(
	ctx context.Context,
	owner userid.UserID,
	what, rawChannelID, expectedChangeID string,
	sender channel.ResponseWriter,
	buildObject func(channelID, objectID string, existing *leapmuxv1.MessagingChannelConfig) (*leapmuxv1.StoredObject, error),
) (channelID, objectID string, ok bool) {
	if svc.AccountStore == nil {
		sendUnavailable(sender, "the account store is unavailable")
		return "", "", false
	}
	channelID = strings.TrimSpace(rawChannelID)
	objectID = seal.MessagingChannelObjectPrefix + channelID
	if channelID == "" || seal.ValidateObjectID(objectID) != nil {
		sendInvalidArgument(sender, "channel_id is required")
		return "", "", false
	}
	expected := strings.TrimSpace(expectedChangeID)
	build := func(view accountstore.View) ([]*leapmuxv1.StoredObject, error) {
		present, found := view.Object(objectID)
		if !found || present.Object.GetDeleted() || present.Object.GetMessagingChannel() == nil {
			if reason := view.WaitReason(); reason != nil {
				return nil, reason
			}
			return nil, errMessagingChannelNotFound
		}
		if expected != "" && expected != present.ChangeID {
			if reason := view.WaitReason(); reason != nil {
				return nil, reason
			}
			return nil, errMessagingChannelChanged
		}
		obj, err := buildObject(channelID, objectID, present.Object.GetMessagingChannel())
		if err != nil {
			return nil, err
		}
		return []*leapmuxv1.StoredObject{obj}, nil
	}
	_, err := svc.AccountStore.Change(ctx, id.Generate(), build)
	if errors.Is(err, errMessagingChannelChanged) {
		svc.refreshAccountStore(ctx)
		_, err = svc.AccountStore.Change(ctx, id.Generate(), build)
	}
	if err != nil {
		sendMessagingChannelWriteError(sender, what, err)
		return "", "", false
	}
	if svc.Messaging != nil {
		svc.Messaging.Wake()
	}
	svc.publishNotificationChannelsChanged(owner)
	return channelID, objectID, true
}

func (svc *Service) handleUpdateMessagingChannel(ctx context.Context, caller channel.Caller, req *leapmuxv1.UpdateMessagingChannelRequest, sender channel.ResponseWriter) {
	if req.GetSettings() == nil {
		if svc.AccountStore == nil {
			sendUnavailable(sender, "the account store is unavailable")
			return
		}
		channelID := strings.TrimSpace(req.GetChannelId())
		if channelID == "" || seal.ValidateObjectID(seal.MessagingChannelObjectPrefix+channelID) != nil {
			sendInvalidArgument(sender, "channel_id is required")
			return
		}
		sendInvalidArgument(sender, "channel settings are required")
		return
	}
	_, objectID, ok := svc.mutateMessagingChannel(ctx, caller.UserID, "update messaging channel", req.GetChannelId(), req.GetExpectedChangeId(), sender,
		func(channelID, objectID string, existing *leapmuxv1.MessagingChannelConfig) (*leapmuxv1.StoredObject, error) {
			updated, err := normalizeMessagingChannelConfig(channelID, existing.GetKind(), req.GetSettings(), existing)
			if err != nil {
				return nil, err
			}
			return &leapmuxv1.StoredObject{
				ObjectId:  objectID,
				ChangedBy: changedByUser(),
				Body:      &leapmuxv1.StoredObject_MessagingChannel{MessagingChannel: updated},
			}, nil
		})
	if !ok {
		return
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read updated messaging channel", err)
		return
	}
	version, found := view.Object(objectID)
	if !found || version.Object.GetDeleted() || version.Object.GetMessagingChannel() == nil {
		sendNotFoundError(sender, errMessagingChannelNotFound.Error())
		return
	}
	sendProtoResponse(sender, &leapmuxv1.UpdateMessagingChannelResponse{Channel: svc.messagingChannelToProto(ctx, version)})
}

func (svc *Service) handleDeleteMessagingChannel(ctx context.Context, caller channel.Caller, req *leapmuxv1.DeleteMessagingChannelRequest, sender channel.ResponseWriter) {
	channelID, _, ok := svc.mutateMessagingChannel(ctx, caller.UserID, "delete messaging channel", req.GetChannelId(), req.GetExpectedChangeId(), sender,
		func(_, objectID string, _ *leapmuxv1.MessagingChannelConfig) (*leapmuxv1.StoredObject, error) {
			return &leapmuxv1.StoredObject{
				ObjectId:  objectID,
				Deleted:   true,
				ChangedBy: changedByUser(),
			}, nil
		})
	if !ok {
		return
	}
	_, _ = svc.Queries.DeleteMessagingSentCardsByChannel(ctx, channelID)
	sendProtoResponse(sender, &leapmuxv1.DeleteMessagingChannelResponse{})
}

func (svc *Service) handleTestMessagingChannel(ctx context.Context, _ channel.Caller, req *leapmuxv1.TestMessagingChannelRequest, sender channel.ResponseWriter) {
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
