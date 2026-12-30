//go:build setup_e2e

package webpush

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const fixtureEndpointPrefixEnv = "LEAPMUX_E2E_WEBPUSH_ENDPOINT_PREFIX"

func parseFixtureEndpoint(raw string) (*url.URL, bool) {
	prefix := strings.TrimSpace(os.Getenv(fixtureEndpointPrefixEnv))
	if prefix == "" || !strings.HasPrefix(raw, prefix) {
		return nil, false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" || parsed.Port() == "" || parsed.User != nil || parsed.Fragment != "" {
		return nil, false
	}
	return parsed, true
}

func fixturePushClient(endpoint *url.URL) *http.Client {
	if endpoint == nil {
		return nil
	}
	if _, ok := parseFixtureEndpoint(endpoint.String()); !ok {
		return nil
	}
	return &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
