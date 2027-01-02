package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// The close reason is the ONLY thing that tells a refused client which of the
// two policy-violation closes it got, and they call for opposite actions:
// re-authenticate, or close a tab. It is the outcome's own Label() rather than a
// mapping beside it, so this asserts against Label() from the caller's side: every
// outcome must be sendable as a close reason, and only the cap may claim the cap's
// token.
//
// The mapping this replaced was an `if` over ONE outcome that defaulted every
// other to credential prose, so a third refusal would have reached the wire
// claiming an expired credential -- advice a client cannot act on, for a reason
// nobody has written yet.
func TestLeaseOutcomeLabelIsSendableAsACloseReason(t *testing.T) {
	t.Parallel()

	for _, outcome := range []auth.LeaseOutcome{
		auth.LeaseGranted,
		auth.LeaseRefusedCredential,
		auth.LeaseRefusedTooManyConnections,
		// An outcome nobody has written yet.
		auth.LeaseOutcome(99),
	} {
		reason := outcome.Label()
		require.NotEmpty(t, reason,
			"outcome %d must map to a reason the client can act on, not an empty close frame", outcome)
		// RFC 6455 caps a close reason at 123 bytes and coder/websocket refuses
		// to send a longer one -- which would turn a refusal into a silent drop.
		assert.LessOrEqual(t, len(reason), 123, "outcome %d", outcome)
	}

	assert.Equal(t, contracts.CloseReasonTooManyConnections,
		auth.LeaseRefusedTooManyConnections.Label())

	// Everything that is not the cap must NOT claim to be: a client shown the
	// cap's token closes a tab, which does nothing for a revoked credential. And
	// each of them is its OWN token rather than a shared fallback, so a third
	// refusal arrives on the wire as itself instead of reading as a credential
	// failure.
	seen := map[string]bool{}
	for _, notTheCap := range []auth.LeaseOutcome{
		auth.LeaseGranted,
		auth.LeaseRefusedCredential,
		auth.LeaseOutcome(99),
	} {
		label := notTheCap.Label()
		assert.NotEqual(t, contracts.CloseReasonTooManyConnections, label,
			"outcome %d must not be reported as a connection-cap refusal", notTheCap)
		assert.False(t, seen[label],
			"outcome %d shares a close token with another outcome, so a client cannot tell them apart", notTheCap)
		seen[label] = true
	}
}

func TestWebSocketAuthLeaseMediaAndControlBucketsAreIndependent(t *testing.T) {
	t.Parallel()

	registry := newTestAuthContexts(t)
	registry.SetMaxConnectionsPerUser(1)
	user := &auth.UserInfo{
		ID:         userid.MustNew("u-ws-buckets"),
		Credential: auth.SessionCredential("sess-1"),
	}

	mediaLease := newWebSocketAuthLeaseForBucket(registry, auth.LeaseBucketMedia)
	ctrlLease := newWebSocketAuthLeaseForBucket(registry, auth.LeaseBucketControl)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Spin up an echo-only upgrade server to produce real *websocket.Conn handles.
	serverConns := make(chan *websocket.Conn, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		serverConns <- c
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialPair := func() (client *websocket.Conn, server *websocket.Conn) {
		c, _, err := websocket.Dial(ctx, wsURL, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.CloseNow() })
		s := <-serverConns
		t.Cleanup(func() { _ = s.CloseNow() })
		return c, s
	}

	// Bind media first, then control: both succeed at cap=1.
	_, mediaSrvConn := dialPair()
	mediaCtx, cleanupMedia, mediaOutcome := mediaLease.bind(ctx, user, mediaSrvConn)
	require.Equal(t, auth.LeaseGranted, mediaOutcome)
	defer cleanupMedia()

	_, ctrlSrvConn := dialPair()
	ctrlCtx, cleanupCtrl, ctrlOutcome := ctrlLease.bind(ctx, user, ctrlSrvConn)
	require.Equal(t, auth.LeaseGranted, ctrlOutcome)
	defer cleanupCtrl()

	// A second media bind exceeds the media cap and closes with StatusPolicyViolation.
	extraClient, extraSrv := dialPair()
	bindDone := make(chan auth.LeaseOutcome, 1)
	go func() {
		_, _, out := mediaLease.bind(ctx, user, extraSrv)
		bindDone <- out
	}()
	_, _, readErr := extraClient.Read(ctx)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(readErr))
	require.Equal(t, auth.LeaseRefusedTooManyConnections, <-bindDone)

	// Revoking the session cancels both media and control contexts.
	registry.Evict("sess-1")
	select {
	case <-mediaCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("revocation did not cancel media lease context")
	}
	select {
	case <-ctrlCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("revocation did not cancel control lease context")
	}
}
