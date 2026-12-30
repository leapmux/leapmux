package messaging

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

const (
	defaultSlackCallbackTimeout = 2500 * time.Millisecond
	replyTimeout                = 2 * time.Second
)

type slackAdapter struct {
	transport
	config          *v1.MessagingChannelConfig
	callbackTimeout time.Duration
}

func (a slackAdapter) resolveTimeout() time.Duration {
	if a.callbackTimeout > 0 {
		return a.callbackTimeout
	}
	return defaultSlackCallbackTimeout
}

type slackResult struct {
	OK        bool   `json:"ok"`
	Channel   string `json:"channel"`
	Timestamp string `json:"ts"`
	URL       string `json:"url"`
	BotID     string `json:"bot_id"`
	UserID    string `json:"user_id"`
	TeamID    string `json:"team_id"`
}

func (a slackAdapter) slack(ctx context.Context, method, token string, data any) (slackResult, error) {
	var reply slackResult
	err := a.call(ctx, http.MethodPost, a.slackURL+"/"+method, "Bearer "+token, data, &reply)
	if err == nil && !reply.OK {
		err = errors.New("the Slack API refused the messaging request")
	}
	return reply, err
}

func (a slackAdapter) identity(ctx context.Context) (string, error) {
	reply, err := a.slack(ctx, "auth.test", a.config.GetBotToken(), nil)
	if err != nil {
		return "", err
	}
	if reply.BotID == "" {
		reply.BotID = reply.UserID
	}
	if reply.BotID == "" || reply.TeamID == "" {
		return "", errors.New("the Slack API returned no bot identity")
	}
	return "slack:" + reply.TeamID + ":" + reply.BotID, nil
}

func (a slackAdapter) send(ctx context.Context, event notify.Event, buttons []notify.ActionButton) (notify.Card, error) {
	payload := map[string]any{
		"channel": a.config.GetTargetChannelId(), "text": alertText(event), "mrkdwn": false,
		"unfurl_links": false, "unfurl_media": false,
	}
	if len(buttons) > 0 {
		items := make([]map[string]any, 0, len(buttons))
		for _, button := range buttons {
			items = append(items, map[string]any{
				"type": "button", "action_id": button.Token, "value": button.Token,
				"text": map[string]string{"type": "plain_text", "text": fitLabel(button.Title, 75)},
			})
		}
		payload["blocks"] = []map[string]any{
			{"type": "section", "text": map[string]string{"type": "plain_text", "text": fitLabel(alertText(event), 3000)}},
			{"type": "actions", "elements": items},
		}
	}
	reply, err := a.slack(ctx, "chat.postMessage", a.config.GetBotToken(), payload)
	return notify.Card{DestinationID: reply.Channel, MessageID: reply.Timestamp}, err
}

func (a slackAdapter) settle(ctx context.Context, card notify.Card, state v1.ControlResponseState) error {
	_, err := a.slack(ctx, "chat.update", a.config.GetBotToken(), map[string]any{
		"channel": card.DestinationID, "ts": card.MessageID, "text": dispositionText(state), "blocks": []any{}, "mrkdwn": false,
	})
	return err
}

func (a slackAdapter) listen(ctx context.Context, handler listener) error {
	reply, err := a.slack(ctx, "apps.connections.open", a.config.GetAppToken(), nil)
	if err != nil {
		return err
	}
	if !providerSocket(reply.URL, "slack.com") {
		return errors.New("the Slack API returned an invalid Socket Mode URL")
	}
	socket, _, err := websocket.Dial(ctx, reply.URL, &websocket.DialOptions{HTTPClient: a.http})
	if err != nil {
		return errors.New("the Slack Socket Mode connection failed")
	}
	defer func() { _ = socket.CloseNow() }()
	socket.SetReadLimit(1 << 20)
	for ctx.Err() == nil {
		var envelope struct {
			Type    string `json:"type"`
			ID      string `json:"envelope_id"`
			Payload struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
				Channel struct {
					ID string `json:"id"`
				} `json:"channel"`
				Container struct {
					ChannelID string `json:"channel_id"`
				} `json:"container"`
				Actions []struct {
					Value string `json:"value"`
				} `json:"actions"`
			} `json:"payload"`
		}
		if err := wsjson.Read(ctx, socket, &envelope); err != nil {
			return errors.New("the Slack Socket Mode connection closed")
		}
		if envelope.Type == "hello" {
			handler.connected()
		}
		if envelope.Type == "disconnect" {
			return errors.New("the Slack server requested a Socket Mode reconnect")
		}
		if envelope.ID == "" {
			continue
		}
		callbackCtx, cancel := context.WithTimeout(ctx, a.resolveTimeout())
		if err := handler.check(callbackCtx); err != nil {
			cancel()
			return err
		}
		final := true
		var replyText, destination, userID string
		if envelope.Type == "interactive" && len(envelope.Payload.Actions) == 1 {
			destination = envelope.Payload.Channel.ID
			if destination == "" {
				destination = envelope.Payload.Container.ChannelID
			}
			userID = envelope.Payload.User.ID
			result := handler.resolve(callbackCtx, Callback{
				Token: envelope.Payload.Actions[0].Value, UserID: userID, DestinationID: destination,
			})
			final = result.Final
			replyText = result.Message
		}
		if final && callbackCtx.Err() == nil {
			if err := handler.check(callbackCtx); err != nil {
				cancel()
				return err
			}
			if err := wsjson.Write(callbackCtx, socket, map[string]string{"envelope_id": envelope.ID}); err != nil {
				cancel()
				return errors.New("the Slack Socket Mode acknowledgement failed")
			}
			cancel()
			if replyText != "" && destination != "" && userID != "" {
				if err := a.sendEphemeral(ctx, handler, destination, userID, replyText); err != nil {
					return err
				}
			}
			continue
		}
		cancel()
		if err := a.sendEphemeral(ctx, handler, destination, userID, replyText); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (a slackAdapter) sendEphemeral(ctx context.Context, handler listener, channel, user, text string) error {
	replyCtx, stopReply := context.WithTimeout(ctx, replyTimeout)
	defer stopReply()
	if err := handler.check(replyCtx); err != nil {
		return err
	}
	if text == "" || channel == "" || user == "" {
		return nil
	}
	_, _ = a.slack(replyCtx, "chat.postEphemeral", a.config.GetBotToken(), map[string]any{
		"channel": channel, "user": user, "text": text,
	})
	return nil
}
