package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

const defaultTelegramCallbackTimeout = 5 * time.Second

type telegramAdapter struct {
	transport
	config          *v1.MessagingChannelConfig
	callbackTimeout time.Duration
}

func (a telegramAdapter) resolveTimeout() time.Duration {
	if a.callbackTimeout > 0 {
		return a.callbackTimeout
	}
	return defaultTelegramCallbackTimeout
}

type telegramMessage struct {
	MessageID int64 `json:"message_id"`
	Chat      struct {
		ID int64 `json:"id"`
	} `json:"chat"`
}

func (a telegramAdapter) telegram(ctx context.Context, method string, data, result any) error {
	var reply struct {
		OK     bool            `json:"ok"`
		Code   int             `json:"error_code"`
		Result json.RawMessage `json:"result"`
	}
	endpoint := a.telegramURL + "/bot" + url.PathEscape(a.config.GetBotToken()) + "/" + method
	if err := a.call(ctx, http.MethodPost, endpoint, "", data, &reply); err != nil {
		return err
	}
	if !reply.OK {
		return providerHTTPError{status: reply.Code}
	}
	if result != nil && json.Unmarshal(reply.Result, result) != nil {
		return errors.New("the Telegram API returned an invalid response")
	}
	return nil
}

func (a telegramAdapter) identity(ctx context.Context) (string, error) {
	var bot struct {
		ID int64 `json:"id"`
	}
	err := a.telegram(ctx, "getMe", nil, &bot)
	if err != nil {
		return "", err
	}
	if bot.ID == 0 {
		return "", errors.New("the Telegram API returned no bot identity")
	}
	return "telegram:" + strconv.FormatInt(bot.ID, 10), nil
}

func (a telegramAdapter) send(ctx context.Context, event notify.Event, buttons []notify.ActionButton) (notify.Card, error) {
	payload := map[string]any{"chat_id": a.config.GetTargetChannelId(), "text": fitLabel(alertText(event), 4096)}
	if len(buttons) > 0 {
		var keyboard [][]map[string]string
		for _, button := range buttons {
			keyboard = append(keyboard, []map[string]string{{"text": fitLabel(button.Title, 64), "callback_data": button.Token}})
		}
		payload["reply_markup"] = map[string]any{"inline_keyboard": keyboard}
	}
	var reply telegramMessage
	err := a.telegram(ctx, "sendMessage", payload, &reply)
	return notify.Card{DestinationID: strconv.FormatInt(reply.Chat.ID, 10), MessageID: strconv.FormatInt(reply.MessageID, 10)}, err
}

func (a telegramAdapter) settle(ctx context.Context, card notify.Card, state v1.ControlResponseState) error {
	messageID, err := strconv.ParseInt(card.MessageID, 10, 64)
	if err != nil {
		return errors.New("invalid Telegram card ID")
	}
	return a.telegram(ctx, "editMessageText", map[string]any{
		"chat_id": card.DestinationID, "message_id": messageID, "text": dispositionText(state),
		"reply_markup": map[string]any{"inline_keyboard": []any{}},
	}, nil)
}

type telegramUpdate struct {
	ID       int64 `json:"update_id"`
	Callback *struct {
		ID   string `json:"id"`
		Data string `json:"data"`
		From struct {
			ID int64 `json:"id"`
		} `json:"from"`
		Message telegramMessage `json:"message"`
	} `json:"callback_query"`
}

func (a telegramAdapter) listen(ctx context.Context, handler listener) error {
	// Telegram retains the confirmed offset on its own server. Starting with
	// zero lets a new listener see any settled updates that were not confirmed.
	var offset int64
	connected := false
	for ctx.Err() == nil {
		if err := handler.check(ctx); err != nil {
			return err
		}
		var updates []telegramUpdate
		err := a.telegram(ctx, "getUpdates", map[string]any{
			"offset": offset, "timeout": 25, "limit": 32, "allowed_updates": []string{"callback_query"},
		}, &updates)
		if err != nil {
			return err
		}
		if !connected {
			handler.connected()
			connected = true
		}
		if offset > 0 {
			if err := handler.confirmed(ctx, offset); err != nil {
				return err
			}
		}
		for _, update := range updates {
			if err := handler.check(ctx); err != nil {
				return err
			}
			if callback := update.Callback; callback != nil {
				resolveCtx, cancelResolve := context.WithTimeout(ctx, a.resolveTimeout())
				result := handler.resolve(resolveCtx, Callback{
					Token: callback.Data, UserID: strconv.FormatInt(callback.From.ID, 10),
					DestinationID: strconv.FormatInt(callback.Message.Chat.ID, 10),
				})
				cancelResolve()
				replyCtx, cancelReply := context.WithTimeout(ctx, replyTimeout)
				if err := handler.check(replyCtx); err != nil {
					cancelReply()
					return err
				}
				_ = a.telegram(replyCtx, "answerCallbackQuery", map[string]any{
					"callback_query_id": callback.ID, "text": fitLabel(result.Message, 160),
				}, nil)
				cancelReply()
				if !result.Final {
					// The pending update and every update behind it remain unconfirmed.
					return errors.New("the Telegram listener is waiting for a durable callback result")
				}
			}
			offset = update.ID + 1
		}
	}
	return ctx.Err()
}
