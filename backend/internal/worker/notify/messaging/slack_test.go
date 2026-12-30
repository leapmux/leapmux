package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type testTransport func(*http.Request) (*http.Response, error)

func (r testTransport) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func TestSlackDoesNotAckAfterLeaseLoss(t *testing.T) {
	t.Parallel()
	for _, committed := range []bool{false, true} {
		t.Run(map[bool]string{false: "before forwarding", true: "after commit"}[committed], func(t *testing.T) {
			t.Parallel()
			var checks, forwards atomic.Int32
			acknowledged := make(chan bool, 1)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/socket" {
					if r.Header.Get("Authorization") != "Bearer socket-token" {
						t.Error("Slack Socket Mode did not use the app token")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "wss://wss.slack.com/socket"})
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = conn.CloseNow() }()
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				err = wsjson.Write(ctx, conn, json.RawMessage(`{"type":"interactive","envelope_id":"card","payload":{"user":{"id":"user"},"channel":{"id":"dest"},"actions":[{"value":"act_12345678_abcdefgh"}]}}`))
				if err != nil {
					t.Errorf("send envelope: %v", err)
				}
				var ack map[string]string
				acknowledged <- wsjson.Read(ctx, conn, &ack) == nil
			}))
			defer server.Close()
			target, err := url.Parse(server.URL)
			require.NoError(t, err)
			client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				req = req.Clone(req.Context())
				req.URL.Host, req.Host = target.Host, target.Host
				return server.Client().Transport.RoundTrip(req)
			})}
			driver := slackAdapter{http: client, slackURL: server.URL, config: &v1.MessagingChannelConfig{AppToken: "socket-token"}}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err = driver.listen(ctx, listener{
				connected: func() {},
				check: func(context.Context) error {
					if committed && checks.Add(1) == 1 {
						return nil
					}
					cancel()
					return errors.New("stale lease")
				},
				resolve: func(_ context.Context, c Callback) Disposition {
					forwards.Add(1)
					if c.UserID != "user" || c.DestinationID != "dest" {
						t.Errorf("incorrect callback: %+v", c)
					}
					return Disposition{Final: true}
				},
			})
			require.Error(t, err)
			require.False(t, <-acknowledged)
			if committed {
				require.EqualValues(t, 1, forwards.Load())
			} else {
				require.Zero(t, forwards.Load())
			}
		})
	}
}
