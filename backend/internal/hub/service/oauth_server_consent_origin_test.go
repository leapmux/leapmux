package service_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SameSite=Lax sends the session cookie with a form of a SIBLING subdomain, so the
// consent forms must refuse a request that another origin started.
func TestConsentForms_RefuseAnotherOrigin(t *testing.T) {
	t.Parallel()
	env := setupAPIAuth(t)
	cookie := env.elevatedAdminCookie(t)

	for name, tc := range map[string]struct {
		headers map[string]string
		refused bool
	}{
		"a sibling subdomain":                 {map[string]string{"Sec-Fetch-Site": "same-site"}, true},
		"another site":                        {map[string]string{"Sec-Fetch-Site": "cross-site"}, true},
		"another origin, in an older browser": {map[string]string{"Origin": "https://blog.example.test"}, true},
		"an opaque origin":                    {map[string]string{"Origin": "null"}, true},
		"the page of the Hub":                 {map[string]string{"Sec-Fetch-Site": "same-origin"}, false},
		"the page of the Hub, older browser":  {map[string]string{"Origin": env.server.URL}, false},
		"a client that is no browser":         {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, userCode := startDeviceAuthorization(t, env, url.Values{"installation_name": {"server-1"}})
			for path, form := range map[string]url.Values{
				"/oauth/device":  {"user_code": {userCode}, "decision": {"allow"}},
				"/oauth/consent": {"decision": {"allow"}},
			} {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.server.URL+path, strings.NewReader(form.Encode()))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				for key, value := range tc.headers {
					req.Header.Set(key, value)
				}
				req.AddCookie(cookie)
				resp, err := noRedirectClient().Do(req)
				require.NoError(t, err)
				body := readBody(t, resp)
				require.NoError(t, resp.Body.Close())
				if tc.refused {
					assert.Equal(t, http.StatusForbidden, resp.StatusCode, path)
					assert.Contains(t, body, "another site started this request", path)
				} else {
					assert.NotContains(t, body, "another site started this request", path)
				}
			}
		})
	}
}

// submitAsBrowser posts form as a browser submits it from page at a plain-HTTP
// address other than localhost. A browser sends no Sec-Fetch-Site there, so the
// Origin is all that the Hub can read, and the referrer policy of the page decides
// its value: "no-referrer" makes the browser send "null".
func submitAsBrowser(t *testing.T, env *apiAuthEnv, page *http.Response, path string, form url.Values, cookie *http.Cookie) *http.Response {
	t.Helper()
	require.Equal(t, http.StatusOK, page.StatusCode)
	policy := page.Header.Get("Referrer-Policy")
	assert.Equal(t, "same-origin", policy, "the browser must state the origin of the page")
	origin := env.server.URL
	if policy == "no-referrer" {
		origin = "null"
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.server.URL+path, strings.NewReader(form.Encode()))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie)
	resp, err := noRedirectClient().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// The origin check must admit the Hub's own forms at a plain-HTTP address of the
// local network, where a browser sends no Sec-Fetch-Site.
func TestConsentForms_AcceptTheirOwnPageAtAPlainHTTPAddress(t *testing.T) {
	t.Parallel()
	env := setupAPIAuth(t)
	cookie := env.elevatedAdminCookie(t)

	t.Run("consent form", func(t *testing.T) {
		t.Parallel()
		page := getWithCookie(t, env.server.URL+"/oauth/authorize?"+startQuery(nil).Encode(), cookie)
		form := hiddenFields(t, bodyOf(t, page))
		form.Set("decision", "allow")

		answer := submitAsBrowser(t, env, page, "/oauth/consent", form, cookie)
		require.Equal(t, http.StatusFound, answer.StatusCode, bodyOf(t, answer))
		callback, err := url.Parse(answer.Header.Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "127.0.0.1:54321", callback.Host)
		assert.NotEmpty(t, callback.Query().Get("code"))
	})

	t.Run("device form, also after it asks to confirm an admin permission", func(t *testing.T) {
		t.Parallel()
		_, userCode := startDeviceAuthorization(t, env, url.Values{"scope": {"admin:read"}})
		page := getWithCookie(t, env.server.URL+"/oauth/device?"+url.Values{"user_code": {userCode}}.Encode(), cookie)

		form := url.Values{"user_code": {userCode}, "decision": {"allow"}}
		confirm := submitAsBrowser(t, env, page, "/oauth/device", form, cookie)
		confirmed := hiddenFields(t, bodyOf(t, confirm))
		require.Equal(t, "1", confirmed.Get("admin_confirmed"), "the first Allow must only ask for the confirmation")
		form.Set("admin_confirmed", confirmed.Get("admin_confirmed"))

		answer := submitAsBrowser(t, env, confirm, "/oauth/device", form, cookie)
		require.Equal(t, http.StatusOK, answer.StatusCode)
		assert.Contains(t, bodyOf(t, answer), "App authorized")
	})
}
