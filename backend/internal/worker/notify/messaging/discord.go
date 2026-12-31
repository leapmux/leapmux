package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

const defaultDiscordCallbackTimeout = 5 * time.Second

type discordAdapter struct {
	transport
	config          *v1.MessagingChannelConfig
	resume          discordResume
	callbackTimeout time.Duration
}

func (a *discordAdapter) resolveTimeout() time.Duration {
	if a.callbackTimeout > 0 {
		return a.callbackTimeout
	}
	return defaultDiscordCallbackTimeout
}

type discordResume struct {
	sessionID, gatewayURL string
	sequence              int64
}

type discordMessage struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
}

func (a *discordAdapter) identity(ctx context.Context) (string, error) {
	var bot struct {
		ID string `json:"id"`
	}
	err := a.call(ctx, http.MethodGet, a.discordURL+"/users/@me", "Bot "+a.config.GetBotToken(), nil, &bot)
	if err != nil {
		return "", err
	}
	if bot.ID == "" {
		return "", errors.New("the Discord API returned no bot identity")
	}
	return "discord:" + bot.ID, nil
}

func (a *discordAdapter) send(ctx context.Context, event notify.Event, buttons []notify.ActionButton) (notify.Card, error) {
	payload := map[string]any{
		"content":          fitLabel(alertText(event), 2000),
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	if len(buttons) != 0 {
		items := make([]map[string]any, 0, len(buttons))
		for _, button := range buttons {
			items = append(items, map[string]any{"type": 2, "style": 2, "label": fitLabel(button.Title, 80), "custom_id": button.Token})
		}
		payload["components"] = []map[string]any{{"type": 1, "components": items}}
	}
	var reply discordMessage
	err := a.call(ctx, http.MethodPost, a.discordURL+"/channels/"+url.PathEscape(a.config.GetTargetChannelId())+"/messages",
		"Bot "+a.config.GetBotToken(), payload, &reply)
	return notify.Card{DestinationID: reply.ChannelID, MessageID: reply.ID}, err
}

func (a *discordAdapter) settle(ctx context.Context, card notify.Card, state v1.ControlResponseState) error {
	return a.call(ctx, http.MethodPatch,
		a.discordURL+"/channels/"+url.PathEscape(card.DestinationID)+"/messages/"+url.PathEscape(card.MessageID),
		"Bot "+a.config.GetBotToken(), map[string]any{"content": DispositionText(state), "components": []any{}, "allowed_mentions": map[string]any{"parse": []string{}}}, nil)
}

type gatewayFrame struct {
	Op       int             `json:"op"`
	Data     json.RawMessage `json:"d"`
	Sequence *int64          `json:"s"`
	Event    string          `json:"t"`
}

func (a *discordAdapter) gateway(ctx context.Context) (string, error) {
	raw := a.resume.gatewayURL
	if raw == "" {
		var reply struct {
			URL string `json:"url"`
		}
		if err := a.call(ctx, http.MethodGet, a.discordURL+"/gateway/bot", "Bot "+a.config.GetBotToken(), nil, &reply); err != nil {
			return "", err
		}
		raw = reply.URL
	}
	if !providerSocket(raw, "discord.gg", "discord.com") {
		return "", errors.New("the Discord API returned an invalid Gateway URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	query := u.Query()
	query.Set("v", "10")
	query.Set("encoding", "json")
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func (a *discordAdapter) listen(ctx context.Context, handler listener) error {
	endpoint, err := a.gateway(ctx)
	if err != nil {
		return err
	}
	socket, _, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: a.http})
	if err != nil {
		return errors.New("the Discord Gateway could not connect")
	}
	defer func() { _ = socket.CloseNow() }()
	socket.SetReadLimit(1 << 20)
	var hello gatewayFrame
	if err := wsjson.Read(ctx, socket, &hello); err != nil || hello.Op != 10 {
		return errors.New("the Discord Gateway sent no hello")
	}
	var schedule struct {
		Interval int64 `json:"heartbeat_interval"`
	}
	if json.Unmarshal(hello.Data, &schedule) != nil || schedule.Interval < 100 || schedule.Interval > 300000 {
		return errors.New("the Discord Gateway sent an invalid heartbeat interval")
	}
	ctx, cancel := context.WithCancel(ctx)
	var children sync.WaitGroup
	defer children.Wait()
	defer cancel()
	var sequence atomic.Int64
	var waitingHeartbeat atomic.Bool
	var writeMu sync.Mutex
	sequence.Store(a.resume.sequence)
	send := func(op int, data any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return wsjson.Write(ctx, socket, map[string]any{"op": op, "d": data})
	}
	heartbeat := func() error {
		var latest any
		if number := sequence.Load(); number != 0 {
			latest = number
		}
		waitingHeartbeat.Store(true)
		return send(1, latest)
	}
	interval := time.Duration(schedule.Interval) * time.Millisecond
	heartbeatNow := make(chan struct{}, 1)
	children.Go(func() {
		timer := time.NewTicker(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-heartbeatNow:
				if heartbeat() != nil {
					cancel()
					return
				}
				timer.Reset(interval)
			case <-timer.C:
				if waitingHeartbeat.Load() || heartbeat() != nil {
					cancel()
					return
				}
			}
		}
	})
	if a.resume.sessionID != "" {
		err = send(6, map[string]any{"token": a.config.GetBotToken(), "session_id": a.resume.sessionID, "seq": a.resume.sequence})
	} else {
		err = send(2, map[string]any{"token": a.config.GetBotToken(), "intents": 0, "properties": map[string]string{"os": "leapmux", "browser": "leapmux", "device": "leapmux"}})
	}
	if err != nil {
		return errors.New("the Discord Gateway could not authenticate")
	}
	interactions := make(chan struct{}, 16)
	for ctx.Err() == nil {
		var frame gatewayFrame
		if err := wsjson.Read(ctx, socket, &frame); err != nil {
			if status := websocket.CloseStatus(err); status == 4007 || status == 4009 {
				a.resume = discordResume{}
			}
			return errors.New("the Discord Gateway disconnected")
		}
		if frame.Sequence != nil {
			a.resume.sequence = *frame.Sequence
			sequence.Store(*frame.Sequence)
		}
		switch frame.Op {
		case 1:
			select {
			case heartbeatNow <- struct{}{}:
			default:
			}
		case 7:
			return errors.New("the Discord Gateway requested a reconnect")
		case 9:
			var resumable bool
			if json.Unmarshal(frame.Data, &resumable) != nil || !resumable {
				a.resume = discordResume{}
			}
			return errors.New("the Discord Gateway invalidated the session")
		case 11:
			waitingHeartbeat.Store(false)
		case 0:
			if frame.Event == "READY" {
				var ready struct {
					SessionID  string `json:"session_id"`
					GatewayURL string `json:"resume_gateway_url"`
				}
				if json.Unmarshal(frame.Data, &ready) == nil {
					a.resume.sessionID, a.resume.gatewayURL = ready.SessionID, ready.GatewayURL
				}
			}
			if frame.Event == "READY" || frame.Event == "RESUMED" {
				handler.connected()
			}
			if frame.Event == "INTERACTION_CREATE" {
				select {
				case interactions <- struct{}{}:
					children.Go(func() {
						defer func() { <-interactions }()
						a.interaction(ctx, cancel, handler, frame.Data)
					})
				default:
				}
			}
		}
	}
	return ctx.Err()
}

func (a *discordAdapter) interaction(ctx context.Context, stopGateway context.CancelFunc, handler listener, data []byte) {
	var click struct {
		ID            string `json:"id"`
		Token         string `json:"token"`
		Type          int    `json:"type"`
		ChannelID     string `json:"channel_id"`
		ApplicationID string `json:"application_id"`
		Member        struct {
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"member"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Data struct {
			Value string `json:"custom_id"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &click) != nil || click.Type != 3 || click.ID == "" || click.Token == "" {
		return
	}
	ackCtx, cancel := context.WithTimeout(ctx, 2400*time.Millisecond)
	defer cancel()
	if handler.check(ackCtx) != nil {
		stopGateway()
		return
	}
	endpoint := a.discordURL + "/interactions/" + url.PathEscape(click.ID) + "/" + url.PathEscape(click.Token) + "/callback"
	if err := a.call(ackCtx, http.MethodPost, endpoint, "", map[string]int{"type": 6}, nil); err != nil {
		return
	}
	userID := click.Member.User.ID
	if userID == "" {
		userID = click.User.ID
	}
	resolveCtx, end := context.WithTimeout(ctx, a.resolveTimeout())
	result := handler.resolve(resolveCtx, Callback{Token: click.Data.Value, UserID: userID, DestinationID: click.ChannelID})
	end()
	if result.Message == "" || click.ApplicationID == "" {
		return
	}
	replyCtx, stop := context.WithTimeout(ctx, replyTimeout)
	defer stop()
	if handler.check(replyCtx) != nil {
		stopGateway()
		return
	}
	endpoint = a.discordURL + "/webhooks/" + url.PathEscape(click.ApplicationID) + "/" + url.PathEscape(click.Token)
	_ = a.call(replyCtx, http.MethodPost, endpoint, "", map[string]any{
		"content": result.Message, "flags": 64,
	}, nil)
}
