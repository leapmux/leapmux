package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/util/validate"
)

type Callback struct {
	Token         string
	UserID        string
	DestinationID string
}

type Disposition struct {
	State   v1.ControlResponseState
	Message string
	// Final means an authenticated callback reached a durable disposition,
	// or it was definitively refused before admission.
	Final bool
}

type listener struct {
	connected func()
	check     func(context.Context) error
	resolve   func(context.Context, Callback) Disposition
}

type adapter interface {
	identity(context.Context) (string, error)
	send(context.Context, notify.Event, []notify.ActionButton) (notify.Card, error)
	settle(context.Context, notify.Card, v1.ControlResponseState) error
	listen(context.Context, listener) error
}

type transport struct {
	http                              *http.Client
	slackURL, discordURL, telegramURL string
}

func newTransport() transport {
	return applyFixtureTransport(transport{
		http: &http.Client{
			Timeout:       35 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		slackURL:    "https://slack.com/api",
		discordURL:  "https://discord.com/api/v10",
		telegramURL: "https://api.telegram.org",
	})
}

type providerHTTPError struct{ status int }

func (e providerHTTPError) Error() string {
	return fmt.Sprintf("the provider returned HTTP %d", e.status)
}

func (t transport) call(ctx context.Context, method, endpoint, authorization string, data, reply any) error {
	var body io.Reader
	if data != nil {
		encoded, err := json.Marshal(data)
		if err != nil {
			return errors.New("could not encode the messaging request")
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return errors.New("could not create the messaging request")
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := t.http.Do(req)
	if err != nil {
		return errors.New("the messaging provider could not be reached")
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 16<<10))
		_ = res.Body.Close()
	}()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return providerHTTPError{status: res.StatusCode}
	}
	if reply != nil {
		if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(reply); err != nil {
			return errors.New("the messaging provider returned an invalid response")
		}
	}
	return nil
}

func providerSocket(raw string, domains ...string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "wss" || u.User != nil || u.Fragment != "" || u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, domain := range domains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func DispositionText(state v1.ControlResponseState) string {
	switch state {
	case v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED:
		return "Response delivered."
	case v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED:
		return "Response completed."
	case v1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED:
		return "This request is no longer pending."
	case v1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN:
		return "Check LeapMux to see whether the response arrived."
	default:
		return "Waiting for confirmation in LeapMux."
	}
}

func alertText(event notify.Event) string {
	lines := []string{event.Title}
	if event.Body != "" {
		lines = append(lines, event.Body)
	}
	if event.URL != "" {
		lines = append(lines, event.URL)
	}
	return strings.Join(lines, "\n")
}

func fitLabel(value string, limit int) string { return validate.TruncateToBytes(value, limit) }
