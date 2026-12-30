package messaging

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestTelegramConfirmsOnlySettledPrefix(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	type getUpdates struct {
		Offset int64 `json:"offset"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/botbot/getUpdates":
			var data getUpdates
			if err := json.NewDecoder(req.Body).Decode(&data); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch calls.Add(1) {
			case 1, 2:
				if data.Offset != 0 {
					t.Errorf("first poll in a lease confirms offset %d", data.Offset)
				}
				_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":17,"callback_query":{"id":"17","data":"pending","from":{"id":51},"message":{"chat":{"id":42}}}},{"update_id":19,"callback_query":{"id":"19","data":"next","from":{"id":51},"message":{"chat":{"id":42}}}}]}`))
			case 3:
				if data.Offset != 20 {
					t.Errorf("settled prefix confirmation offset = %d", data.Offset)
				}
				w.WriteHeader(http.StatusConflict)
			default:
				t.Errorf("unexpected poll")
			}
		case "/botbot/answerCallbackQuery":
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := telegramAdapter{http: server.Client(), telegramURL: server.URL, config: &v1.MessagingChannelConfig{BotToken: "bot"}}
	var seen []string
	settled := false
	handler := listener{
		connected: func() {},
		check:     func(context.Context) error { return nil },
		resolve: func(_ context.Context, callback Callback) Disposition {
			seen = append(seen, callback.Token)
			return Disposition{Final: settled}
		},
		confirmed: func(_ context.Context, _ int64) error {
			t.Error("recorded confirmation before Telegram accepted it")
			return nil
		},
	}
	require.ErrorContains(t, client.listen(t.Context(), handler), "waiting for a durable callback result")
	require.Equal(t, []string{"pending"}, seen)
	settled = true
	require.ErrorContains(t, client.listen(t.Context(), handler), "HTTP 409")
	require.Equal(t, []string{"pending", "pending", "next"}, seen)
}
