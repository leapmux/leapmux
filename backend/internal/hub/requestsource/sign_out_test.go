package requestsource_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/requestsource"
	"github.com/leapmux/leapmux/internal/hub/settings"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// These cases prove the sign-out warnings of secure_cookies, of public_url, and of
// trusted_proxy_ranges. A user signs in under the first settings, and then
// sends a request with the cookie of that sign-in under the second ones.
func TestSettingChangesThatSignOut(t *testing.T) {
	t.Parallel()
	const proxy = `["192.0.2.10"]`
	for name, tc := range map[string]struct {
		secureBefore, secureAfter   string
		proxiesBefore, proxiesAfter string
		// publicBefore and publicAfter are the values of public_url.
		publicBefore, publicAfter string
		// direct sends the requests to the Hub without the proxy.
		direct bool
		// protocol is what the proxy reports.
		protocol  string
		signedOut bool
	}{
		"a new proxy that reports HTTPS": {
			secureBefore: "false", proxiesBefore: "[]", secureAfter: "false", proxiesAfter: proxy, protocol: "https", signedOut: true,
		},
		"a new proxy that reports HTTPS, with secure cookies": {
			secureBefore: "true", proxiesBefore: "[]", secureAfter: "true", proxiesAfter: proxy, protocol: "https",
		},
		"a new proxy that reports HTTP": {
			secureBefore: "false", proxiesBefore: "[]", secureAfter: "false", proxiesAfter: proxy, protocol: "http",
		},
		"a new proxy that reports no protocol": {
			secureBefore: "false", proxiesBefore: "[]", secureAfter: "false", proxiesAfter: proxy,
		},
		"a new proxy that the user does not use": {
			secureBefore: "false", proxiesBefore: "[]", secureAfter: "false", proxiesAfter: proxy, protocol: "https", direct: true,
		},
		"a proxy that is trusted no more": {
			secureBefore: "false", proxiesBefore: proxy, secureAfter: "false", proxiesAfter: "[]", protocol: "https",
		},
		"secure cookies on": {
			secureBefore: "false", proxiesBefore: "[]", secureAfter: "true", proxiesAfter: "[]", protocol: "https", signedOut: true,
		},
		"secure cookies on, behind a trusted proxy that reports HTTPS": {
			secureBefore: "false", proxiesBefore: proxy, secureAfter: "true", proxiesAfter: proxy, protocol: "https",
		},
		"an HTTPS public URL for the host of the request": {
			secureBefore: "false", proxiesBefore: "[]", secureAfter: "false", proxiesAfter: "[]", publicAfter: "https://hub.example.test", signedOut: true,
		},
		"a new proxy that reports HTTPS, with an HTTPS public URL": {
			secureBefore: "false", proxiesBefore: "[]", publicBefore: "https://hub.example.test",
			secureAfter: "false", proxiesAfter: proxy, publicAfter: "https://hub.example.test", protocol: "https",
		},
		"an HTTPS public URL for another host": {
			secureBefore: "false", proxiesBefore: "[]", secureAfter: "false", proxiesAfter: "[]", publicAfter: "https://other.example.test",
		},
		"secure cookies off": {
			secureBefore: "true", proxiesBefore: "[]", secureAfter: "false", proxiesAfter: "[]", protocol: "https",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			manager := settings.NewManager(hubtestutil.OpenTestStore(t), append(settings.CoreDescriptors(), requestsource.SettingsDescriptors()...))
			require.NoError(t, manager.Load(t.Context()))
			// serve runs handle as a handler of the Hub, for a request that
			// carries cookie. It gives the handler the cookie policy of the request.
			serve := func(cookie *http.Cookie, handle func(r *http.Request, secure bool)) {
				request := httptest.NewRequest(http.MethodGet, "http://hub.example.test/", nil)
				request.RemoteAddr = "192.0.2.10:1234"
				if tc.direct {
					request.RemoteAddr = "198.51.100.7:1234"
				}
				request.Header.Set("X-Forwarded-For", "198.51.100.7")
				if tc.protocol != "" {
					request.Header.Set("X-Forwarded-Proto", tc.protocol)
				}
				if cookie != nil {
					request.AddCookie(cookie)
				}
				requestsource.Middleware(requestsource.TrustFromSettings(manager), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					handle(r, settings.SecureCookiesFor(r.Context(), manager.Snapshot(r.Context())))
				})).ServeHTTP(httptest.NewRecorder(), request)
			}
			apply := func(secure, proxies, public string) {
				require.NoError(t, settings.KeyPublicURL.Set(t.Context(), manager, public))
				require.NoError(t, manager.Update(context.Background(), settings.KeySecureCookies, []byte(secure)))
				require.NoError(t, manager.Update(context.Background(), requestsource.KeyTrustedProxyRanges, []byte(proxies)))
			}

			apply(tc.secureBefore, tc.proxiesBefore, tc.publicBefore)
			var cookie *http.Cookie
			serve(nil, func(_ *http.Request, secure bool) {
				cookie = auth.BuildSessionCookie("the-session", time.Now().Add(time.Hour), secure)
			})
			apply(tc.secureAfter, tc.proxiesAfter, tc.publicAfter)
			var session string
			serve(cookie, func(r *http.Request, secure bool) {
				session = auth.SessionTokenFromCookieHeader(r.Header.Get("Cookie"), secure)
			})
			if tc.signedOut {
				assert.Empty(t, session)
			} else {
				assert.Equal(t, "the-session", session)
			}
		})
	}
}

// `leapmux admin settings` and the preferences state the same rule. Each has
// its own text, because the command prints one line, and the preferences warn
// beside the Apply button.
func TestTrustedProxyWarning_IsTheSameInTheCommandAndInThePreferences(t *testing.T) {
	t.Parallel()
	const rule = "everyone who uses LeapMux through a proxy that you add must sign in again, if that proxy reports HTTPS"
	assert.Contains(t, requestsource.KeyTrustedProxyRanges.UI().Summary, "while secure_cookies is off and public_url does not start with https://, "+rule)

	source, err := os.ReadFile(testutil.RepoPath(t, "frontend/src/components/settings/controls/TrustedProxiesControl.tsx"))
	require.NoError(t, err)
	text := regexp.MustCompile(`<[^>]+>|\{' '\}`).ReplaceAllString(string(source), " ")
	assert.Contains(t, strings.Join(strings.Fields(text), " "), "While Secure cookies is off and Public base URL does not start with https://, "+rule+".")
}
