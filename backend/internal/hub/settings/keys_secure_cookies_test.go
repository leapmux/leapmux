package settings

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/peer"
)

// The rule: the configured key, OR the protocol a trusted proxy verified. The
// verified protocol only ever turns the policy ON.
//
// It exists because the hub terminates no TLS. An operator who put a hub
// behind a TLS proxy had to know to set `secure_cookies` by hand, and until
// they did, a hub answering every request over verified HTTPS still wrote
// session cookies with no Secure attribute.
func TestSecureCookiesFor(t *testing.T) {
	t.Parallel()
	manager := NewManager(newSettingsTestStore(t), CoreDescriptors())
	require.NoError(t, manager.Load(context.Background()))
	snap := manager.Snapshot(context.Background())

	plain := context.Background()
	verified := peer.WithHTTPS(context.Background(), true)

	assert.False(t, SecureCookiesFor(plain, snap),
		"the shipped default writes a plain cookie over plain HTTP")
	assert.True(t, SecureCookiesFor(verified, snap),
		"a trusted proxy that verified TLS turns the policy on with no setting")

	require.NoError(t, manager.Update(context.Background(), KeySecureCookies, []byte(`true`)))
	on := manager.Snapshot(context.Background())
	assert.True(t, SecureCookiesFor(plain, on),
		"the setting still decides on its own")
	assert.True(t, SecureCookiesFor(verified, on))
}

// public_url wins whenever it is set, so an operator who stated the address a
// browser really uses keeps that answer whatever a proxy reports.
func TestBaseURLFor(t *testing.T) {
	t.Parallel()
	manager := NewManager(newSettingsTestStore(t), CoreDescriptors())
	require.NoError(t, manager.Load(context.Background()))
	snap := manager.Snapshot(context.Background())

	assert.Equal(t, "http://127.0.0.1:4327",
		BaseURLFor(context.Background(), snap, "127.0.0.1:4327"))
	assert.Equal(t, "https://127.0.0.1:4327",
		BaseURLFor(peer.WithHTTPS(context.Background(), true), snap, "127.0.0.1:4327"),
		"a verified TLS request builds https links without a second setting")

	require.NoError(t, manager.Update(context.Background(), KeyPublicURL, []byte(`"https://hub.example.test"`)))
	published := manager.Snapshot(context.Background())
	assert.Equal(t, "https://hub.example.test",
		BaseURLFor(context.Background(), published, "127.0.0.1:4327"),
		"public_url outranks the per-request scheme")
}

func TestBrowserURLFor(t *testing.T) {
	t.Parallel()
	const listen = ":4327"
	manager := NewManager(newSettingsTestStore(t), CoreDescriptors())
	require.NoError(t, manager.Load(t.Context()))
	snap := manager.Snapshot(t.Context())
	request := peer.WithRequestHost(t.Context(), "192.168.1.5:4327")

	assert.Equal(t, "http://192.168.1.5:4327", BrowserURLFor(request, snap, listen))
	assert.Equal(t, "https://192.168.1.5:4327", BrowserURLFor(peer.WithHTTPS(request, true), snap, listen))
	assert.Equal(t, "http://localhost:4327", BrowserURLFor(t.Context(), snap, listen), "a request without a host")
	assert.Equal(t, "http://localhost:4327", BrowserURLFor(peer.WithLocalIPC(request), snap, listen),
		"the host of a request over the local socket is no address of the Hub")

	require.NoError(t, manager.Update(t.Context(), KeySecureCookies, []byte(`true`)))
	assert.Equal(t, "https://192.168.1.5:4327", BrowserURLFor(request, manager.Snapshot(t.Context()), listen))

	require.NoError(t, manager.Update(t.Context(), KeyPublicURL, []byte(`"https://hub.example.test"`)))
	assert.Equal(t, "https://hub.example.test", BrowserURLFor(request, manager.Snapshot(t.Context()), listen))
}

// An HTTPS public_url turns the policy on for the requests that ask for its host,
// and for no other request: a browser refuses a Secure cookie at a plain HTTP
// address, so a Hub that also answers in the LAN must not write one there.
func TestSecureCookiesFor_HTTPSPublicURL(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		public, host string
		secure       bool
	}{
		"the host of the public URL":             {"https://hub.example.test", "hub.example.test", true},
		"another letter case":                    {"https://hub.example.test", "Hub.Example.Test", true},
		"the default port":                       {"https://hub.example.test", "hub.example.test:443", true},
		"the public port":                        {"https://hub.example.test:8443", "hub.example.test:8443", true},
		"a proxy that drops the port":            {"https://hub.example.test:8443", "hub.example.test", true},
		"the port of the Hub, without the proxy": {"https://hub.example.test", "hub.example.test:4327", false},
		"an address in the LAN":                  {"https://hub.example.test", "192.168.1.5:4327", false},
		"a public URL without HTTPS":             {"http://hub.example.test", "hub.example.test", false},
		"no public URL":                          {"", "hub.example.test", false},
		"a request that no middleware marked":    {"https://hub.example.test", "", false},
		"an IPv6 public URL":                     {"https://[2001:db8::1]", "[2001:db8::1]", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			manager := NewManager(newSettingsTestStore(t), CoreDescriptors())
			require.NoError(t, manager.Load(t.Context()))
			require.NoError(t, KeyPublicURL.Set(t.Context(), manager, tc.public))
			ctx := t.Context()
			if tc.host != "" {
				ctx = peer.WithRequestHost(ctx, tc.host)
			}
			assert.Equal(t, tc.secure, SecureCookiesFor(ctx, manager.Snapshot(ctx)))
		})
	}
}
