package webpush

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/coder/quartz"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/util/validate"
)

var ErrDestination = errors.New("the Web Push endpoint must use HTTPS and a public IP address")

// Web Push endpoints come from subscribers. The transport checks DNS answers
// itself and dials those exact addresses, while TLS verifies the original hostname.
func newPushClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialPublic(ctx, network, address, net.DefaultResolver.LookupNetIP, dialer.DialContext)
		},
		TLSHandshakeTimeout: 5 * time.Second,
		IdleConnTimeout:     time.Minute,
		MaxIdleConns:        16,
		ForceAttemptHTTP2:   true,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func ParseEndpoint(raw string) (*url.URL, error) {
	if endpoint, ok := parseFixtureEndpoint(raw); ok {
		return endpoint, nil
	}
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme != "https" || endpoint.User != nil || endpoint.Hostname() == "" || endpoint.Fragment != "" {
		return nil, ErrDestination
	}
	if ip, err := netip.ParseAddr(endpoint.Hostname()); err == nil && !isPublic(ip) {
		return nil, ErrDestination
	}
	if port := endpoint.Port(); port != "" {
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return nil, ErrDestination
		}
	}
	return endpoint, nil
}

type ipLookup func(context.Context, string, string) ([]netip.Addr, error)
type ipDial func(context.Context, string, string) (net.Conn, error)

func dialPublic(ctx context.Context, network, address string, lookup ipLookup, dial ipDial) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, ErrDestination
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		ips, err = lookup(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	if len(ips) == 0 {
		return nil, ErrDestination
	}
	for _, ip := range ips {
		if !isPublic(ip) {
			return nil, ErrDestination
		}
	}
	for _, ip := range ips {
		conn, dialErr := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if dialErr == nil {
			return conn, nil
		}
		err = dialErr
		if ctx.Err() != nil {
			break
		}
	}
	return nil, err
}

// The special-purpose registries include addresses that IsGlobalUnicast
// accepts. Refuse protocol assignments and transition ranges as well as
// private, local, reserved, benchmark, and documentation addresses.
var forbiddenIPv4 = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

var forbiddenIPv6 = [...]netip.Prefix{
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func isPublic(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	if ip.Is4() {
		for _, blocked := range forbiddenIPv4 {
			if blocked.Contains(ip) {
				return false
			}
		}
		return true
	}
	if !ipv6GlobalUnicast.Contains(ip) {
		return false
	}
	for _, blocked := range forbiddenIPv6 {
		if blocked.Contains(ip) {
			return false
		}
	}
	return true
}

type Sender struct {
	queries *db.Queries
	client  *http.Client
	clock   quartz.Clock
	subject string
}

func NewSender(queries *db.Queries, clock quartz.Clock, subject string) *Sender {
	return &Sender{queries: queries, client: newPushClient(), clock: clock, subject: subject}
}

func (s *Sender) Key(ctx context.Context) (db.WebPushVapidKey, error) {
	stored, err := s.queries.GetWebPushVapidKey(ctx)
	if !errors.Is(err, sql.ErrNoRows) {
		return stored, err
	}
	public, private, err := newVAPIDKey()
	if err != nil {
		return stored, err
	}
	defer clear(private)
	err = s.queries.InsertWebPushVapidKey(ctx, db.InsertWebPushVapidKeyParams{PublicKey: public, PrivateKey: private, Subject: s.subject})
	if err != nil {
		return stored, err
	}
	return s.queries.GetWebPushVapidKey(ctx)
}

type Payload struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	URL      string `json:"url"`
	Tag      string `json:"tag"`
	WorkerID string `json:"workerId"`
}

func marshalFitPayload(payload Payload) ([]byte, error) {
	plain, err := json.Marshal(payload)
	if err != nil || len(plain) <= MaxPlaintextBytes {
		return plain, err
	}
	fitted := payload
	// Binary search the longest UTF-8-safe Body (then Title if needed) whose
	// JSON encoding fits within MaxPlaintextBytes.
	fitField := func(get func(*Payload) string, set func(*Payload, string)) ([]byte, error) {
		raw := get(&fitted)
		if raw == "" {
			return json.Marshal(fitted)
		}
		lo, hi := 0, len(raw)
		var best []byte
		for lo <= hi {
			mid := lo + (hi-lo)/2
			set(&fitted, validate.TruncateToBytes(raw, mid))
			candidate, mErr := json.Marshal(fitted)
			if mErr != nil {
				return nil, mErr
			}
			if len(candidate) <= MaxPlaintextBytes {
				best = candidate
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		if best != nil {
			return best, nil
		}
		set(&fitted, "")
		return json.Marshal(fitted)
	}
	plain, err = fitField(func(p *Payload) string { return p.Body }, func(p *Payload, v string) { p.Body = v })
	if err != nil || len(plain) <= MaxPlaintextBytes {
		return plain, err
	}
	plain, err = fitField(func(p *Payload) string { return p.Title }, func(p *Payload, v string) { p.Title = v })
	if err != nil || len(plain) <= MaxPlaintextBytes {
		return plain, err
	}
	return plain, nil
}

func (s *Sender) Send(ctx context.Context, subscription db.WebPushSubscription, payload Payload) error {
	plain, err := marshalFitPayload(payload)
	if err != nil {
		return err
	}
	key, err := s.Key(ctx)
	if err != nil {
		return errors.New("could not read the Web Push signing key")
	}
	defer clear(key.PrivateKey)
	return s.sendPrepared(ctx, subscription, plain, key)
}

func (s *Sender) sendPrepared(ctx context.Context, subscription db.WebPushSubscription, plain []byte, key db.WebPushVapidKey) error {
	owner, ok := userid.New(subscription.OwnerUserID)
	if !ok {
		return ErrDestination
	}
	ownerID := owner.String()
	err := s.send(ctx, subscription, plain, key)
	if errors.Is(err, errSubscriptionGone) {
		_, deleteErr := s.queries.DeleteWebPushSubscriptionAfterSend(ctx, db.DeleteWebPushSubscriptionAfterSendParams{
			ID: subscription.ID, OwnerUserID: ownerID, P256dh: subscription.P256dh, Auth: subscription.Auth,
		})
		return errors.Join(err, deleteErr)
	}
	lastSent := subscription.LastSentAt
	message := ""
	if err == nil {
		lastSent = sqltime.SQLiteNullTimeOf(s.clock.Now())
	} else {
		message = err.Error()
	}
	_, writeErr := s.queries.UpdateWebPushSubscriptionDelivery(ctx, db.UpdateWebPushSubscriptionDeliveryParams{
		ID: subscription.ID, OwnerUserID: ownerID, LastSentAt: lastSent, LastError: message,
		P256dh: subscription.P256dh, Auth: subscription.Auth,
	})
	return errors.Join(err, writeErr)
}

var errSubscriptionGone = errors.New("the push service removed this subscription")

func (s *Sender) send(ctx context.Context, subscription db.WebPushSubscription, plain []byte, key db.WebPushVapidKey) error {
	endpoint, err := ParseEndpoint(subscription.Endpoint)
	if err != nil {
		return err
	}
	body, err := Encrypt(subscription.P256dh, subscription.Auth, plain)
	if err != nil {
		return err
	}
	authorization, err := vapidAuthorization(endpoint, key.Subject, key.PrivateKey, s.clock.Now())
	if err != nil {
		return errors.New("could not authorize the Web Push request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return ErrDestination
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "300")
	client := s.client
	if fixtureClient := fixturePushClient(endpoint); fixtureClient != nil {
		client = fixtureClient
	}
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrDestination) {
			return ErrDestination
		}
		return errors.New("could not reach the push service")
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 16<<10))
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return errSubscriptionGone
	case res.StatusCode < 200 || res.StatusCode >= 300:
		return fmt.Errorf("the push service returned HTTP %d", res.StatusCode)
	default:
		return nil
	}
}

// Channel adapts a Worker's subscriptions to the dispatcher.
type Channel struct {
	Sender   *Sender
	WorkerID string
}

func (Channel) ID() string                                                         { return "web-push" }
func (Channel) AllowsActions() bool                                                { return false }
func (Channel) Accepts(event notify.Event) bool                                    { return event.Kind != notify.Settlement }
func (Channel) Settle(context.Context, notify.Card, v1.ControlResponseState) error { return nil }

const maxConcurrentPushSends = 8

func (ch Channel) Send(ctx context.Context, event notify.Event, _ []notify.ActionButton) (notify.Card, error) {
	ownerID, ok := userid.OwnerFilter(event.Owner)
	if !ok {
		return notify.Card{}, nil
	}
	rows, err := ch.Sender.queries.ListWebPushSubscriptions(ctx, ownerID)
	if err != nil {
		return notify.Card{}, err
	}
	if len(rows) == 0 {
		return notify.Card{}, nil
	}
	payload := Payload{Title: event.Title, Body: event.Body, URL: event.URL, Tag: event.Tag, WorkerID: ch.WorkerID}
	plain, err := marshalFitPayload(payload)
	if err != nil {
		return notify.Card{}, err
	}
	key, err := ch.Sender.Key(ctx)
	if err != nil {
		return notify.Card{}, errors.New("could not read the Web Push signing key")
	}
	defer clear(key.PrivateKey)
	var (
		mu       sync.Mutex
		failures error
		wg       sync.WaitGroup
		sem      = make(chan struct{}, min(len(rows), maxConcurrentPushSends))
	)
	for _, row := range rows {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			if sendErr := ch.Sender.sendPrepared(ctx, row, plain, key); sendErr != nil {
				mu.Lock()
				failures = errors.Join(failures, sendErr)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return notify.Card{}, failures
}
