//go:build setup_e2e

package messaging

import (
	"net/url"
	"os"
	"strings"
)

func loopbackFixtureURL(envName string) string {
	raw := strings.TrimSpace(os.Getenv(envName))
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" || parsed.Port() == "" {
		return ""
	}
	return strings.TrimRight(raw, "/")
}

func applyFixtureTransport(t transport) transport {
	if u := loopbackFixtureURL("LEAPMUX_E2E_SLACK_API_URL"); u != "" {
		t.slackURL = u
	}
	if u := loopbackFixtureURL("LEAPMUX_E2E_DISCORD_API_URL"); u != "" {
		t.discordURL = u
	}
	if u := loopbackFixtureURL("LEAPMUX_E2E_TELEGRAM_API_URL"); u != "" {
		t.telegramURL = u
	}
	return t
}
