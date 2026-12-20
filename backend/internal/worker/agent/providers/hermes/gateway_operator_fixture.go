//go:build setup_e2e

package hermes

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

const (
	fixtureMarker   = "LEAPMUX_E2E_HERMES_FIXTURE"
	fixtureEndpoint = "LEAPMUX_E2E_HERMES_GATEWAY_URL"
	fixtureToken    = "LEAPMUX_E2E_HERMES_GATEWAY_TOKEN"
	fixtureInstance = "LEAPMUX_E2E_HERMES_INSTANCE"
)

type fixtureGateway struct {
	endpoint, token, instance string
}

var fixtureTokenPattern = regexp.MustCompile("^[0-9a-f]{64}$")

// The marker alone isolates the suite Worker without making a viewer available.
// Even a malformed private configuration must never select native discovery.
func gatewayFixture() (fixtureGateway, bool) {
	var isolated bool
	for _, key := range []string{fixtureMarker, fixtureEndpoint, fixtureToken, fixtureInstance} {
		if _, ok := os.LookupEnv(key); ok {
			isolated = true
		}
	}
	g := fixtureGateway{os.Getenv(fixtureEndpoint), os.Getenv(fixtureToken), os.Getenv(fixtureInstance)}
	u, err := url.Parse(g.endpoint)
	if err != nil || os.Getenv(fixtureMarker) != "1" || !gatewayRunID.MatchString(g.instance) || !fixtureTokenPattern.MatchString(g.token) {
		return fixtureGateway{}, isolated
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 || !net.ParseIP(u.Hostname()).IsLoopback() || g.endpoint != "http://"+net.JoinHostPort(u.Hostname(), u.Port()) {
		return fixtureGateway{}, true
	}
	return g, true
}

func newGatewayOperator() agent.GatewayOperator {
	g, _ := gatewayFixture()
	return g
}

func (g fixtureGateway) request(ctx context.Context, path string) (string, error) {
	if g.endpoint == "" {
		return "", agent.ErrGatewayUnsupported
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint+path, nil)
	if err != nil {
		return "", agent.ErrGatewayUnverified
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	// RoundTrip follows no redirects. The zero proxy and a new connection
	// keep the fixture credential on the selected loopback endpoint.
	transport := &http.Transport{DisableKeepAlives: true}
	reply, err := transport.RoundTrip(req)
	if err != nil {
		return "", agent.ErrGatewayUnverified
	}
	defer func() { _ = reply.Body.Close() }()
	if reply.StatusCode != http.StatusOK {
		return "", agent.ErrGatewayUnverified
	}
	body, err := io.ReadAll(io.LimitReader(reply.Body, 64))
	if err != nil {
		return "", agent.ErrGatewayUnverified
	}
	return string(body), nil
}

func fixtureError(verdict string) error {
	switch verdict {
	case "STALE":
		return agent.ErrGatewayStale
	case "BUSY":
		return agent.ErrGatewayBusy
	case "UNSUPPORTED":
		return agent.ErrGatewayUnsupported
	case "UNCONFIRMED":
		return agent.ErrGatewayUnconfirmed
	default:
		return agent.ErrGatewayUnverified
	}
}

func (g fixtureGateway) Review(ctx context.Context, _ agent.Options) (agent.GatewayReview, error) {
	verdict, err := g.request(ctx, "/review")
	if err != nil {
		return agent.GatewayReview{}, err
	}
	binding := serviceBinding{service: systemdUser, key: g.endpoint}
	switch verdict {
	case "REVIEWED_SYSTEMD_SHARED":
		binding.sharedCleanup = true
	case "REVIEWED_SYSTEMD_PRIVATE":
	case "REVIEWED_LAUNCH_AGENT":
		binding.service = launchAgent
	default:
		return agent.GatewayReview{}, fixtureError(verdict)
	}
	instance := gatewayInstance{id: g.instance}
	for _, label := range []string{"default", "ops", "work"} {
		instance.profiles = append(instance.profiles, agent.GatewayProfile{Label: label, ProfileID: label})
	}
	return agent.GatewayReview{
		InstanceKey: g.instance, Service: binding.service, SharedCleanup: binding.sharedCleanup,
		Profiles: instance.profiles, Target: gatewayTarget{binding: binding, instance: instance},
	}, nil
}

func (g fixtureGateway) Restart(ctx context.Context, opts agent.Options, review agent.GatewayReview, admit func() error) error {
	current, err := g.Review(ctx, opts)
	if err != nil {
		return err
	}
	if !current.Target.SameTarget(review.Target) {
		return agent.ErrGatewayStale
	}
	if err := admit(); err != nil {
		return err
	}
	reply, err := g.request(ctx, "/restart")
	if err != nil {
		return agent.ErrGatewayUnconfirmed
	}
	if reply == "READY" {
		return nil
	}
	return fixtureError(reply)
}
