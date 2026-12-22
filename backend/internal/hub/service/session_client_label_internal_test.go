package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSessionClientLabel states the name that a person sees for each client.
// The markers overlap on purpose in real user agents, so every row that a
// neighbour's marker also matches pins the ORDER of the tables.
func TestSessionClientLabel(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ userAgent, want string }{
		"Chrome on macOS": {
			"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36",
			"Chrome on macOS",
		},
		"Edge sends the markers of Chrome and Safari too": {
			"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0",
			"Microsoft Edge on Windows",
		},
		"Opera sends the markers of Chrome and Safari too": {
			"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/138.0.0.0 Safari/537.36 OPR/122.0.0.0",
			"Opera on Linux",
		},
		"Firefox on Linux": {
			"Mozilla/5.0 (X11; Linux x86_64; rv:143.0) Gecko/20100101 Firefox/143.0",
			"Firefox on Linux",
		},
		"Safari on macOS": {
			"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
			"Safari on macOS",
		},
		"an iPhone says like Mac OS X": {
			"Mozilla/5.0 (iPhone; CPU iPhone OS 18_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1",
			"Safari on iPhone",
		},
		"Chrome on iOS has a marker of its own": {
			"Mozilla/5.0 (iPhone; CPU iPhone OS 18_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/140.0.7339.101 Mobile/15E148 Safari/604.1",
			"Chrome on iPhone",
		},
		"Android sends Linux too": {
			"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36",
			"Chrome on Android",
		},
		"ChromeOS": {
			"Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36",
			"Chrome on ChromeOS",
		},
		"an app gives its own name": {
			"LeapMux Desktop on alice@laptop", "LeapMux Desktop on alice@laptop",
		},
		// The name of a computer is free text, so it must never reach the tables.
		"an app on a computer with the name of a system": {
			"LeapMux Desktop on alice@Windows-Firefox/1", "LeapMux Desktop on alice@Windows-Firefox/1",
		},
		"a tool":                      {"curl/8.7.1", "curl/8.7.1"},
		"a browser without a system":  {"Mozilla/5.0 (Unknown) Firefox/143.0", "Firefox"},
		"a system without a browser":  {"Mozilla/5.0 (Windows NT 10.0) SomethingNew/1.0", "Browser on Windows"},
		"a browser that states none":  {"Mozilla/5.0 (compatible; Thing/1.0)", "Mozilla/5.0 (compatible; Thing/1.0)"},
		"spaces around the text":      {"  curl/8.7.1 ", "curl/8.7.1"},
		"no user agent":               {"", unknownSessionClient},
		"a user agent of only spaces": {"   ", unknownSessionClient},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, sessionClientLabel(tc.userAgent))
		})
	}
}
