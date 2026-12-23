package httpsec

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The four defined values, a header with stray case or space, and the browser that sends
// no such header. The last one is every current browser at a plain-HTTP address other
// than localhost.
func TestStartedByAnotherDocument(t *testing.T) {
	t.Parallel()

	const hub = "192.168.1.20:4327"
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    bool
	}{
		{name: "the app's own link", headers: map[string]string{"Sec-Fetch-Site": "same-origin"}},
		{name: "typed or bookmarked", headers: map[string]string{"Sec-Fetch-Site": "none"}},
		{name: "another site", headers: map[string]string{"Sec-Fetch-Site": "cross-site"}, want: true},
		{name: "a sibling subdomain", headers: map[string]string{"Sec-Fetch-Site": "same-site"}, want: true},
		{name: "case and space do not matter", headers: map[string]string{"Sec-Fetch-Site": "  Same-Origin "}},
		{name: "an unknown value", headers: map[string]string{"Sec-Fetch-Site": "totally-new"}, want: true},
		{
			name:    "Sec-Fetch-Site comes before the other headers",
			headers: map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "http://" + hub, "Referer": "http://" + hub + "/elevate"},
			want:    true,
		},

		{name: "own Referer", headers: map[string]string{"Referer": "http://" + hub + "/elevate"}},
		{name: "own Referer behind a proxy that ends TLS", headers: map[string]string{"Referer": "https://" + hub + "/elevate"}},
		{name: "own Origin", headers: map[string]string{"Origin": "http://" + hub}},
		{name: "an empty Sec-Fetch-Site counts as absent", headers: map[string]string{"Sec-Fetch-Site": "", "Referer": "http://" + hub + "/elevate"}},
		{name: "foreign Referer", headers: map[string]string{"Referer": "http://attacker.example/"}, want: true},
		{name: "another port is another origin", headers: map[string]string{"Referer": "http://192.168.1.20:8080/"}, want: true},
		{name: "foreign Origin", headers: map[string]string{"Origin": "http://attacker.example"}, want: true},
		{
			name:    "a foreign Origin comes before the Referer",
			headers: map[string]string{"Origin": "http://attacker.example", "Referer": "http://" + hub + "/"},
			want:    true,
		},
		{name: "a page that hides its Origin", headers: map[string]string{"Origin": "null"}, want: true},
		{name: "a malformed Referer", headers: map[string]string{"Referer": "http://%zz"}, want: true},
		{name: "no source at all", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequest(http.MethodGet, "http://"+hub+"/auth/idp/gh/reauth", nil)
			for name, value := range tc.headers {
				r.Header.Set(name, value)
			}
			assert.Equal(t, tc.want, StartedByAnotherDocument(r))
		})
	}
}
