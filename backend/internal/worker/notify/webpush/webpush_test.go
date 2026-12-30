package webpush

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func vectorBytes(t *testing.T, value string) []byte {
	t.Helper()
	data, err := base64.RawURLEncoding.DecodeString(value)
	require.NoError(t, err)
	return data
}

func TestRFC8291EncryptedRecord(t *testing.T) {
	t.Parallel()
	sender, err := ecdh.P256().NewPrivateKey(vectorBytes(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	require.NoError(t, err)
	recipient := vectorBytes(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4")
	auth := vectorBytes(t, "BTBZMqHH6r4Tts7J_aSIgg")
	salt := [saltSize]byte(vectorBytes(t, "DGv6ra1nlYgDCS1FRnbzlw"))
	message := vectorBytes(t, "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24")
	body, err := encryptRecord(sender, recipient, auth, salt, message)
	require.NoError(t, err)
	assert.Equal(t, "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN",
		base64.RawURLEncoding.EncodeToString(body))

	boundary := make([]byte, MaxPlaintextBytes)
	got, err := Encrypt(recipient, auth, boundary)
	require.NoError(t, err)
	require.Len(t, got, 4096)
	_, err = Encrypt(recipient, auth, append(boundary, 0))
	require.ErrorIs(t, err, ErrPayloadTooLarge)
	require.Error(t, ValidateSubscriptionKeys(make([]byte, 65), auth))
	require.Error(t, ValidateSubscriptionKeys(recipient, make([]byte, 15)))
}

func TestVAPIDAuthorizationOriginAndES256(t *testing.T) {
	t.Parallel()
	endpoint, err := url.Parse("https://push.example.test:443/queue")
	require.NoError(t, err)
	public, private, err := newVAPIDKey()
	require.NoError(t, err)
	now := time.Unix(1780000000, 0)
	header, err := vapidAuthorization(endpoint, "mailto:admin@example.test", private, now)
	require.NoError(t, err)
	token, key, ok := strings.Cut(strings.TrimPrefix(header, "vapid t="), ", k=")
	require.True(t, ok)
	assert.Equal(t, public, vectorBytes(t, key))
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)
	assert.JSONEq(t, `{"typ":"JWT","alg":"ES256"}`, string(vectorBytes(t, parts[0])))
	var claims map[string]any
	require.NoError(t, json.Unmarshal(vectorBytes(t, parts[1]), &claims))
	assert.Equal(t, "https://push.example.test", claims["aud"])
	assert.Equal(t, float64(now.Add(12*time.Hour).Unix()), claims["exp"])
	assert.Equal(t, "mailto:admin@example.test", claims["sub"])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	signature := vectorBytes(t, parts[2])
	require.Len(t, signature, 64)
	verifyKey, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), public)
	require.NoError(t, err)
	assert.True(t, ecdsa.Verify(verifyKey, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])))
}

func TestPushTransportRefusesPrivateAndMappedEndpoints(t *testing.T) {
	t.Parallel()
	var reached atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		reached.Add(1)
	}))
	t.Cleanup(server.Close)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL, nil)
	require.NoError(t, err)
	_, err = newPushClient().Do(req)
	require.ErrorIs(t, err, ErrDestination)
	assert.Zero(t, reached.Load())
	for _, address := range []string{"127.0.0.1", "::1", "10.0.0.1", "169.254.169.254", "::ffff:127.0.0.1", "2002:7f00:1::1", "64:ff9b::7f00:1"} {
		ip := netip.MustParseAddr(address)
		lookup := func(context.Context, string, string) ([]netip.Addr, error) { return []netip.Addr{ip}, nil }
		_, err := dialPublic(t.Context(), "tcp", "push.example.test:443", lookup, func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("the transport tried to dial a protected destination")
			return nil, nil
		})
		require.ErrorIs(t, err, ErrDestination, address)
	}
	_, err = ParseEndpoint("http://example.test")
	require.ErrorIs(t, err, ErrDestination)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestSenderRefusesRedirectsAndRemovesGoneSubscription(t *testing.T) {
	t.Parallel()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), database))
	q := db.New(database)
	receiver, err := ecdh.P256().GenerateKey(bytes.NewReader(bytes.Repeat([]byte{1}, 128)))
	require.NoError(t, err)
	sub, err := q.UpsertWebPushSubscription(t.Context(), db.UpsertWebPushSubscriptionParams{
		ID: "subscription", OwnerUserID: "owner", Endpoint: "https://push.example.test/queue",
		P256dh: receiver.PublicKey().Bytes(), Auth: make([]byte, 16),
	})
	require.NoError(t, err)
	s := NewSender(q, quartz.NewReal(), "mailto:admin@example.test")
	status := http.StatusFound
	s.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, "push.example.test", req.URL.Host)
		assert.Equal(t, "aes128gcm", req.Header.Get("Content-Encoding"))
		return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://127.0.0.1/"}}, Request: req}, nil
	})
	require.ErrorContains(t, s.Send(t.Context(), sub, Payload{Title: "Test"}), "HTTP 302")
	sub, err = q.GetWebPushSubscription(t.Context(), db.GetWebPushSubscriptionParams{ID: sub.ID, OwnerUserID: "owner"})
	require.NoError(t, err)
	assert.Equal(t, "the push service returned HTTP 302", sub.LastError)
	status = http.StatusGone
	require.ErrorIs(t, s.Send(t.Context(), sub, Payload{Title: "Test"}), errSubscriptionGone)
	rows, err := q.ListWebPushSubscriptions(t.Context(), "owner")
	require.NoError(t, err)
	require.Empty(t, rows)

	notFoundSub, err := q.UpsertWebPushSubscription(t.Context(), db.UpsertWebPushSubscriptionParams{
		ID: "subscription-not-found", OwnerUserID: "owner", Endpoint: "https://push.example.test/missing",
		P256dh: receiver.PublicKey().Bytes(), Auth: make([]byte, 16),
	})
	require.NoError(t, err)
	status = http.StatusNotFound
	require.ErrorIs(t, s.Send(t.Context(), notFoundSub, Payload{Title: "Test"}), errSubscriptionGone)
	rows, err = q.ListWebPushSubscriptions(t.Context(), "owner")
	require.NoError(t, err)
	require.Empty(t, rows)
}

func TestPushTransportDoesNotUseHTTPProxy(t *testing.T) {
	t.Parallel()
	client := newPushClient()
	tr, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.Nil(t, tr.Proxy, "Web Push transport must bypass HTTP_PROXY/HTTPS_PROXY to keep DialContext IP validation authoritative")
}

func TestMarshalFitPayloadTruncatesOversizedBodyAndEncrypts(t *testing.T) {
	t.Parallel()
	receiver, err := ecdh.P256().GenerateKey(bytes.NewReader(bytes.Repeat([]byte{3}, 128)))
	require.NoError(t, err)
	oversized := Payload{
		Title:    "Automation failed",
		Body:     strings.Repeat("日本語error\n", 1000),
		URL:      "/?tab=agent-1",
		Tag:      "auto-1",
		WorkerID: "worker-1",
	}
	plain, err := marshalFitPayload(oversized)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(plain), MaxPlaintextBytes)
	var decoded Payload
	require.NoError(t, json.Unmarshal(plain, &decoded))
	assert.Equal(t, oversized.Title, decoded.Title)
	assert.Equal(t, oversized.URL, decoded.URL)
	assert.NotEmpty(t, decoded.Body)

	ciphertext, err := Encrypt(receiver.PublicKey().Bytes(), make([]byte, 16), plain)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(ciphertext), 4096)
}
