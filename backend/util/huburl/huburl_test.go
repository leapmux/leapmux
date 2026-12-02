package huburl

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

func TestEffectivePort(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", EffectivePort(nil))

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "http default", raw: "http://hub.example", want: "80"},
		{name: "ws default", raw: "ws://hub.example/ws", want: "80"},
		{name: "https default", raw: "https://hub.example", want: "443"},
		{name: "wss default", raw: "wss://hub.example/ws", want: "443"},
		{name: "uppercase scheme", raw: "HTTPS://hub.example", want: "443"},
		{name: "explicit port", raw: "https://hub.example:8443", want: "8443"},
		{name: "leading zeros normalized", raw: "https://hub.example:00443", want: "443"},
		{name: "port zero preserved", raw: "http://127.0.0.1:0", want: "0"},
		{name: "unknown scheme without port", raw: "ftp://hub.example", want: ""},
		{name: "unknown scheme with explicit port", raw: "ftp://hub.example:21", want: "21"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, EffectivePort(mustParseURL(t, tc.raw)))
		})
	}
}

func TestOrigin(t *testing.T) {
	t.Parallel()

	t.Run("valid origins", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			raw  string
			want string
		}{
			{name: "https default port", raw: "HTTPS://Hub.Example.COM/path?q=1", want: "https://hub.example.com:443"},
			{name: "http default port", raw: "http://hub.example.com", want: "http://hub.example.com:80"},
			{name: "ws default port", raw: "ws://hub.example.com/ws", want: "ws://hub.example.com:80"},
			{name: "wss default port", raw: "wss://hub.example.com/ws", want: "wss://hub.example.com:443"},
			{name: "trailing DNS dot stripped", raw: "https://hub.example.com.:443/", want: "https://hub.example.com:443"},
			{name: "IDNA host normalized to ASCII lowercase", raw: "https://BÜCHER.EXAMPLE./", want: "https://xn--bcher-kva.example:443"},
			{name: "IPv6 literal normalized", raw: "https://[2001:0DB8::0001]/", want: "https://[2001:db8::1]:443"},
			{name: "IPv6 loopback explicit port", raw: "http://[0:0:0:0:0:0:0:1]:08080/api", want: "http://[::1]:8080"},
			{name: "IPv4 explicit port", raw: "http://127.0.0.1:9000", want: "http://127.0.0.1:9000"},
			{name: "unknown scheme with explicit port", raw: "ftp://hub.example:21", want: "ftp://hub.example:21"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got, err := Origin(mustParseURL(t, tc.raw))
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("invalid origins rejected", func(t *testing.T) {
		t.Parallel()
		_, err := Origin(nil)
		require.Error(t, err)

		for _, tc := range []struct {
			name string
			u    *url.URL
		}{
			{name: "missing scheme", u: &url.URL{Host: "hub.example:443"}},
			{name: "missing host", u: &url.URL{Scheme: "https", Path: "/api"}},
			{name: "dot-only host", u: &url.URL{Scheme: "https", Host: "."}},
			{name: "unknown scheme without port", u: mustParseURL(t, "ftp://hub.example")},
			{name: "invalid IDNA label", u: &url.URL{Scheme: "https", Host: "-bad.example"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, err := Origin(tc.u)
				require.Error(t, err)
			})
		}
	})
}

func TestSameOrigin(t *testing.T) {
	t.Parallel()

	assert.False(t, SameOrigin(nil, mustParseURL(t, "https://hub.example")))
	assert.False(t, SameOrigin(mustParseURL(t, "https://hub.example"), nil))
	assert.False(t, SameOrigin(nil, nil))

	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "implicit and explicit default https port", a: "https://hub.example/a", b: "https://HUB.EXAMPLE:443/b", want: true},
		{name: "leading zero port matches default", a: "http://hub.example", b: "http://hub.example:0080/", want: true},
		{name: "trailing DNS dot matches", a: "https://hub.example.", b: "https://hub.example", want: true},
		{name: "IDNA unicode matches punycode", a: "https://bücher.example", b: "https://xn--bcher-kva.example:443", want: true},
		{name: "IPv6 expanded matches compressed", a: "http://[0:0:0:0:0:0:0:1]:8080", b: "http://[::1]:8080/path", want: true},
		{name: "scheme difference", a: "http://hub.example", b: "https://hub.example", want: false},
		{name: "port difference", a: "https://hub.example:8443", b: "https://hub.example:9443", want: false},
		{name: "host difference", a: "https://a.example", b: "https://b.example", want: false},
		{name: "unknown scheme without port fails closed", a: "ftp://hub.example", b: "ftp://hub.example", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ua := mustParseURL(t, tc.a)
			ub := mustParseURL(t, tc.b)
			assert.Equal(t, tc.want, SameOrigin(ua, ub))
			assert.Equal(t, tc.want, SameOrigin(ub, ua), "SameOrigin must be symmetric")
		})
	}
}

func TestCanonical(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: "  \t\n ", want: ""},
		{name: "unix socket preserves case and path", in: "  unix:/tmp/MyHub/Hub.sock  ", want: "unix:/tmp/MyHub/Hub.sock"},
		{name: "npipe forward slashes preserved", in: "  npipe://./pipe/LeapMux-Hub  ", want: "npipe://./pipe/LeapMux-Hub"},
		{name: "npipe backslashes preserved", in: `  npipe:\\.\pipe\LeapMux-Hub  `, want: `npipe:\\.\pipe\LeapMux-Hub`},
		{name: "lowercase scheme and host and strip root slash", in: "  HTTPS://HUB.EXAMPLE.COM/  ", want: "https://hub.example.com"},
		{name: "strip trailing DNS dot", in: "https://Hub.Example.COM./", want: "https://hub.example.com"},
		{name: "IDNA host normalized to ASCII lowercase", in: "HTTPS://BÜCHER.EXAMPLE.:443/", want: "https://xn--bcher-kva.example"},
		{name: "strip default https port 443", in: "https://hub.example:443/", want: "https://hub.example"},
		{name: "strip default https port with leading zero", in: "https://hub.example:0443/", want: "https://hub.example"},
		{name: "strip default http port 80", in: "http://hub.example:80/", want: "http://hub.example"},
		{name: "strip default ws port 80", in: "ws://hub.example:80/ws/", want: "ws://hub.example/ws"},
		{name: "strip default wss port 443", in: "wss://hub.example:443/ws/", want: "wss://hub.example/ws"},
		{name: "preserve non-default port for scheme", in: "https://hub.example:80/", want: "https://hub.example:80"},
		{name: "preserve custom port and normalize leading zero", in: "https://hub.example:08443/", want: "https://hub.example:8443"},
		{name: "IPv6 default port stripped with brackets kept", in: "https://[0:0:0:0:0:0:0:1]:443/", want: "https://[::1]"},
		{name: "IPv6 custom port normalized", in: "HTTP://[2001:0DB8::0001]:8080/", want: "http://[2001:db8::1]:8080"},
		{name: "IPv6 zone ID falls back to lowercased host", in: "http://[FE80::1%25en0]:80/", want: "http://[fe80::1%25en0]"},
		{name: "preserve non-root path case and trim trailing slashes", in: "https://HUB.EXAMPLE.COM:8443/App///", want: "https://hub.example.com:8443/App"},
		{name: "percent-encoded path preserves RawPath", in: "https://HUB.EXAMPLE.COM/team%2Fdev///", want: "https://hub.example.com/team%2Fdev"},
		{name: "preserve RawQuery with non-root path", in: "https://HUB.EXAMPLE.COM:443/App/?a=1&b=2", want: "https://hub.example.com/App?a=1&b=2"},
		{name: "preserve RawQuery with root path", in: "https://hub.example.com/?token=1", want: "https://hub.example.com?token=1"},
		{name: "invalid IDNA host falls back to lowercase hostname", in: "https://-BAD.EXAMPLE:443/", want: "https://-bad.example"},
		{name: "hostless string falls back to trimming trailing slashes", in: "hub.example///", want: "hub.example"},
		{name: "unparseable url falls back to trimming trailing slashes", in: "://bad///", want: "://bad"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, Canonical(tc.in))
		})
	}
}

func TestSame(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "both empty", a: "", b: "", want: false},
		{name: "both whitespace", a: "   ", b: "\t\n", want: false},
		{name: "one whitespace", a: "   ", b: "https://hub.example", want: false},
		{name: "host case and trailing slash", a: "https://HUB.EXAMPLE/", b: "https://hub.example", want: true},
		{name: "scheme case and default port", a: "  HTTPS://HUB.EXAMPLE.:443///  ", b: "https://hub.example", want: true},
		{name: "http default port matches implicit", a: "http://hub.example:80", b: "http://hub.example", want: true},
		{name: "IDNA unicode matches punycode", a: "https://bücher.example/App/", b: "https://xn--bcher-kva.example:443/App", want: true},
		{name: "IPv6 expanded matches compressed", a: "https://[0:0:0:0:0:0:0:1]:443", b: "https://[::1]/", want: true},
		{name: "different schemes stay distinct", a: "http://hub.example", b: "https://hub.example", want: false},
		{name: "different custom ports stay distinct", a: "https://hub.example:8443", b: "https://hub.example:9443", want: false},
		{name: "different paths stay distinct", a: "https://hub.example/a", b: "https://hub.example/b", want: false},
		{name: "path case stays distinct", a: "https://hub.example/App", b: "https://hub.example/app", want: false},
		{name: "identical unix socket", a: "  unix:/tmp/hub.sock ", b: "unix:/tmp/hub.sock", want: true},
		{name: "unix socket case stays distinct", a: "unix:/tmp/Hub.sock", b: "unix:/tmp/hub.sock", want: false},
		{name: "unix socket slash vs underscore stays distinct", a: "unix:/tmp/a/b.sock", b: "unix:/tmp/a_b.sock", want: false},
		{name: "unix socket vs remote stays distinct", a: "unix:/tmp/hub.sock", b: "https://hub.example", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, Same(tc.a, tc.b))
			assert.Equal(t, tc.want, Same(tc.b, tc.a), "Same must be symmetric")
		})
	}
}
