package captcha

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// siteverifyTimeout limits one siteverify call, and nothing else does. verify
// detaches the call from the request, so neither a deadline nor a disconnect of
// the caller ends it sooner.
//
// It must stay below the default API timeout, so that a slow but correct
// answer leaves time for the protected handler. It must also stay below
// httpDrainTimeout of the hub server, because the call outlives the cancel
// that a shutdown sends to the handlers.
const siteverifyTimeout = 5 * time.Second

// Breaker policy: once siteverifyBreakerThreshold consecutive calls end in a
// fault, the circuit opens for siteverifyBreakerCooldown and every
// verification fails closed without dialing — a provider outage must not hold
// one goroutine per in-flight login for the full timeout. After the cooldown
// the circuit half-opens for exactly one probe: the first caller dials
// alone while every other caller still fails fast, a success closes it,
// and a fault re-opens it without another threshold run — an unlimited
// probe burst on a recovering-but-shaky provider would re-trip it and
// stretch the outage.
//
// A fault is a call without a decision about the token: an unreachable
// endpoint, a timeout, an unreadable answer, or an answer that blames the
// operator or the provider (faultCodes). A decided answer counts as a success,
// even a denial — the provider is healthy when it answers.
//
// Only the provider may decide between the two. Whatever a CALLER can choose,
// such as a deadline, a disconnect, or the token, must never cause a fault:
// five faults stop the sign-in of everybody, and a fault does not count
// against the failure limit of the caller.
const (
	siteverifyBreakerThreshold = 5
	siteverifyBreakerCooldown  = 30 * time.Second
)

// siteverifyResponseLimit is far more than the few hundred bytes of an answer.
const siteverifyResponseLimit = 64 << 10

// faultCodes are the error codes of an answer that blames the operator or the
// provider. While one of them lasts, every token fails, so the operator must see
// it in the log and nobody may be locked out for it.
//
// Every other code is a denial, also an unknown one: the caller chooses the
// token, so the caller can be the reason for the code.
var faultCodes = []string{"missing-input-secret", "invalid-input-secret", "internal-error"}

// errBreakerOpen fails a verification fast while the circuit is open.
var errBreakerOpen = errors.New("captcha siteverify breaker open")

// siteverifyResponse is the reply shape shared by Google's and
// Cloudflare's siteverify endpoints (identical field names; Score is
// only ever populated by reCAPTCHA v3).
type siteverifyResponse struct {
	Success    bool     `json:"success"`
	Score      float64  `json:"score"`
	Action     string   `json:"action"`
	Hostname   string   `json:"hostname"`
	ErrorCodes []string `json:"error-codes"`
}

// siteverifyClient posts token verification to one provider's siteverify
// endpoint. reCAPTCHA and Turnstile use the same request encoding
// (form-urlencoded secret + response) and reply shape, so one client
// serves both; only the endpoint and the policy checks differ.
//
// remoteip is deliberately NOT forwarded: hubs commonly sit behind a
// reverse proxy, and the proxy's address would reach the provider as the
// client IP, turning a correct token into a spurious denial. The token's
// own validity, its action, and (for reCAPTCHA) its score are the
// security decisions; the IP is not load-bearing without trusted-proxy
// configuration this project does not require.
type siteverifyClient struct {
	provider Provider
	endpoint string
	http     *http.Client

	// mu guards the breaker state below.
	mu        sync.Mutex
	faults    int       // consecutive transport-level faults
	trippedAt time.Time // zero while the circuit is closed
	// halfOpen is true while the single post-cooldown probe is in flight.
	halfOpen bool
	// cooldown overrides siteverifyBreakerCooldown; tests shrink it.
	cooldown time.Duration
}

func newSiteverifyClient(provider Provider, endpoint string) *siteverifyClient {
	return &siteverifyClient{
		provider: provider,
		endpoint: endpoint,
		http:     &http.Client{Timeout: siteverifyTimeout},
		cooldown: siteverifyBreakerCooldown,
	}
}

// verify submits secret + token and decodes the reply, shedding load
// through the breaker while the circuit is open. A returned error is a
// fault (see the breaker policy) or errBreakerOpen; policy decisions on a
// decoded reply are the caller's.
//
// The call keeps the values of ctx, such as the ones for logging, but not its
// deadline and its cancel. siteverifyTimeout ends it.
func (c *siteverifyClient) verify(ctx context.Context, secret, token string) (siteverifyResponse, error) {
	if err := c.enterCall(); err != nil {
		return siteverifyResponse{}, err
	}
	resp, err := c.call(context.WithoutCancel(ctx), secret, token)
	if err != nil {
		c.recordFault()
		return siteverifyResponse{}, err
	}
	c.recordSuccess()
	return resp, nil
}

// enterCall is the single admission gate. It returns errBreakerOpen while
// the circuit is open or another caller holds the half-open probe. When
// the cooldown has elapsed it admits exactly one caller as the probe,
// whose outcome recordFault or recordSuccess settles.
func (c *siteverifyClient) enterCall() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halfOpen {
		return errBreakerOpen
	}
	if !c.trippedAt.IsZero() {
		if time.Since(c.trippedAt) < c.cooldown {
			return errBreakerOpen
		}
		c.halfOpen = true
	}
	return nil
}

// breakerTripped reports whether the circuit currently denies calls
// (open, or half-open with the one probe in flight). It records no
// state; enterCall owns the transitions.
func (c *siteverifyClient) breakerTripped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halfOpen {
		return true
	}
	return !c.trippedAt.IsZero() && time.Since(c.trippedAt) < c.cooldown
}

func (c *siteverifyClient) recordFault() {
	c.mu.Lock()
	wasProbe := c.halfOpen
	c.faults++
	c.halfOpen = false
	var tripped bool
	switch {
	case wasProbe:
		// The probe faulted: re-open with a fresh cooldown, without
		// another threshold run.
		c.trippedAt = time.Now()
		tripped = true
	case c.faults >= siteverifyBreakerThreshold && c.trippedAt.IsZero():
		c.trippedAt = time.Now()
		tripped = true
	}
	c.mu.Unlock()
	if tripped {
		slog.Warn("captcha siteverify breaker open: failing closed without provider calls",
			"provider", ProviderAlias(c.provider), "cooldown", c.cooldown.String())
	}
}

func (c *siteverifyClient) recordSuccess() {
	c.mu.Lock()
	c.faults = 0
	c.trippedAt = time.Time{}
	c.halfOpen = false
	c.mu.Unlock()
}

// call submits the form post and decodes the reply.
func (c *siteverifyClient) call(ctx context.Context, secret, token string) (siteverifyResponse, error) {
	var zero siteverifyResponse
	form := url.Values{}
	form.Set("secret", secret)
	form.Set("response", token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return zero, fmt.Errorf("build %s siteverify request: %w", c.provider, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.http.Do(req)
	if err != nil {
		return zero, fmt.Errorf("call %s siteverify: %w", c.provider, err)
	}
	defer func() { _ = resp.Body.Close() }()
	// A complete read also lets the next call reuse the connection.
	body, err := io.ReadAll(io.LimitReader(resp.Body, siteverifyResponseLimit))
	if err != nil {
		return zero, fmt.Errorf("read %s siteverify response: %w", c.provider, err)
	}

	var out siteverifyResponse
	decodeErr := json.Unmarshal(body, &out)
	for _, code := range out.ErrorCodes {
		if slices.Contains(faultCodes, code) {
			return zero, fmt.Errorf("%s siteverify answered %s with the error code %s", c.provider, resp.Status, code)
		}
	}
	// Turnstile sends its error codes with status 400 also, so another status than
	// 200 is an outage only when no code explains it.
	if resp.StatusCode != http.StatusOK && (out.Success || len(out.ErrorCodes) == 0) {
		return zero, fmt.Errorf("%s siteverify returned %s", c.provider, resp.Status)
	}
	if decodeErr != nil {
		return zero, fmt.Errorf("decode %s siteverify response: %w", c.provider, decodeErr)
	}
	return out, nil
}

// verifyWithClient is the policy half shared by both external providers:
// limit the failures of one caller, fail closed on a fault, and leave the
// success-path policy (action/score) to accept.
//
// The limit surrounds the provider call and nothing else, because the outbound
// request is what it protects. ALTCHA sends none, so it has no limit, and a
// person whose address sent junk before can still sign in.
//
// A fault does not count against the caller: it says nothing about the token.
func (m *Manager) verifyWithClient(ctx context.Context, client *siteverifyClient, secret, token string, accept func(siteverifyResponse) bool) error {
	done, err := m.reserve(ctx)
	if err != nil {
		return &limitRefusal{answer: err}
	}
	refused := true // A panic counts as a failure, and still releases the reservation.
	defer func() { done(refused) }()

	resp, err := client.verify(ctx, secret, token)
	if err != nil {
		refused = false
		// Fail closed, like every other captcha fault: an unreachable provider
		// must not become an open door. The warn is the operator's only signal,
		// since clients see the uniform denial. An open circuit logs nothing per
		// request, because its trip already warned once.
		if !errors.Is(err, errBreakerOpen) {
			slog.WarnContext(ctx, "captcha siteverify request failed", "provider", ProviderAlias(client.provider), "error", err)
		}
		return ErrVerificationFailed
	}
	if refused = !resp.Success || !accept(resp); refused {
		return ErrVerificationFailed
	}
	return nil
}
