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

func TestDiscordDeferredReceiptDoesNotSettle(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var receipts, notices atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/interactions/click/secret/callback":
			receipts.Add(1)
			var body struct{ Type int }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Type != 6 {
				t.Errorf("expected deferred receipt, got %d (%v)", body.Type, err)
			}
		default:
			notices.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	driver := discordAdapter{http: server.Client(), discordURL: server.URL}
	driver.interaction(ctx, listener{
		check: func(ctx context.Context) error { return ctx.Err() },
		resolve: func(_ context.Context, c Callback) Disposition {
			require.Equal(t, Callback{Token: "action", UserID: "member", DestinationID: "channel"}, c)
			cancel()
			return Disposition{Final: true, State: v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, Message: "Done"}
		},
	}, []byte(`{"id":"click","token":"secret","type":3,"channel_id":"channel","application_id":"app","member":{"user":{"id":"member"}},"data":{"custom_id":"action"}}`))
	require.EqualValues(t, 1, receipts.Load())
	require.Zero(t, notices.Load())
}
