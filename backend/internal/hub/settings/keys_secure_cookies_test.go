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
