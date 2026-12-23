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
