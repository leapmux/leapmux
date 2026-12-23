package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/hub/captcha"
	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
)

// A script must not drive requests to the captcha provider without a limit. The limiter
// is an option of the captcha manager, so only this test notices when NewServer omits it.
func TestNewServerLimitsTheRefusedCaptchasOfAnAddress(t *testing.T) {
	t.Parallel()
	var asked atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = io.WriteString(w, `{"success":false,"error-codes":["invalid-input-response"]}`)
	}))
	t.Cleanup(provider.Close)
	hub := startWiringHub(t, withTurnstileEndpoint(provider.URL))
	ctx := t.Context()
	require.NoError(t, captcha.TurnstileKey.Set(ctx, hub.srv.settings, captcha.TurnstileRow{SiteKey: "site", SecretKey: "secret"}))
	require.NoError(t, captcha.CaptchaSelectedKey.Set(ctx, hub.srv.settings, captcha.ProviderAlias(captcha.ProviderTurnstile)))
	limit, ok := ratelimit.LimitKey(ratelimit.OpCaptcha)
	require.True(t, ok)
	require.NoError(t, limit.Set(ctx, hub.srv.settings, ratelimit.LimitValue{Enabled: true, MaxAttempts: 1, WindowSeconds: 900}))
	signIn := func() int {
		return hub.connectStatus(t, leapmuxv1connect.AuthServiceLoginProcedure, &leapmuxv1.LoginRequest{
			Username: "nobody", Password: "x", Captcha: &leapmuxv1.CaptchaProof{Payload: "bad"},
		}, func(*http.Request) {})
	}

	assert.Equal(t, http.StatusForbidden, signIn(), "the provider refuses the first token")
	assert.Equal(t, http.StatusTooManyRequests, signIn(), "the limit refuses the second one")
	assert.EqualValues(t, 1, asked.Load(), "the refused address must cause no second request")
}

// The registration of a Worker writes to the owner, through the notices that Serve joins
// before the store closes.
func TestNewServerSendsTheNoticeOfANewWorker(t *testing.T) {
	t.Parallel()
	sender := &parkedMailSender{entered: make(chan struct{}, 1), release: make(chan struct{})}
	hub := startWiringHub(t, withMailSender(sender))
	t.Cleanup(func() { close(sender.release) })
	key := id.Generate()
	require.NoError(t, hub.srv.store.RegistrationKeys().Create(t.Context(), store.CreateRegistrationKeyParams{
		ID: id.Generate(), KeyHash: hub.srv.hasher.Hash(key),
		CreatedBy: userid.MustNew(hub.adminID), ExpiresAt: time.Now().Add(time.Hour),
	}))
	endpoint, err := hubtransport.New(hub.url)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)
	requestCtx, call := connect.NewClientContext(t.Context())
	call.RequestHeader().Set("Authorization", "Bearer "+key)
	connector := workerhub.NewConnectorClient(endpoint.UnaryClient(hubtransport.DefaultUnaryTimeout), endpoint.BaseURL())
	_, err = connector.Register(requestCtx, &leapmuxv1.RegisterRequest{
		Keys: workermgrtest.TestHello().GetKeys(), AttemptId: strings.Repeat("a", 32),
	})
	require.NoError(t, err)
	select {
	case <-sender.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the registration never reached the sender")
	}
	assert.False(t, hub.srv.credentialNotices.Wait(0, ""), "the Hub's counter must hold a running send")
}
