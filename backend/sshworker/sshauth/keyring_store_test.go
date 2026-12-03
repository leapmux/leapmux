package sshauth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/util/oskeyring"
)

type memKeyringBackend struct {
	mu          sync.Mutex
	items       map[string][]byte
	labels      map[string]string
	setErr      error
	deleteErrs  map[string]error
	onSet       func(oskeyring.Key, []byte) error
	onDelete    func(oskeyring.Key) error
	availStatus oskeyring.Status
}

func newMemKeyringBackend() *memKeyringBackend {
	return &memKeyringBackend{
		items:       make(map[string][]byte),
		labels:      make(map[string]string),
		deleteErrs:  make(map[string]error),
		availStatus: oskeyring.Status{Available: true, Label: "Test Keyring"},
	}
}

func (m *memKeyringBackend) mapKey(k oskeyring.Key) string {
	return k.Service + "\x00" + k.Account
}

func (m *memKeyringBackend) Get(_ context.Context, key oskeyring.Key) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	val, ok := m.items[m.mapKey(key)]
	if !ok {
		return nil, false, nil
	}
	cp := make([]byte, len(val))
	copy(cp, val)
	return cp, true, nil
}

func (m *memKeyringBackend) Set(_ context.Context, key oskeyring.Key, secret []byte) error {
	if m.onSet != nil {
		if err := m.onSet(key, secret); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.setErr != nil {
		return m.setErr
	}
	cp := make([]byte, len(secret))
	copy(cp, secret)
	m.items[m.mapKey(key)] = cp
	m.labels[key.Account] = key.Label
	return nil
}

func (m *memKeyringBackend) Delete(_ context.Context, key oskeyring.Key) error {
	if m.onDelete != nil {
		if err := m.onDelete(key); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err, ok := m.deleteErrs[key.Account]; ok && err != nil {
		return err
	}
	delete(m.items, m.mapKey(key))
	delete(m.labels, key.Account)
	return nil
}

func (m *memKeyringBackend) ProbeAccess(key oskeyring.Key) oskeyring.AccessState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[m.mapKey(key)]; ok {
		return oskeyring.AccessSilent
	}
	return oskeyring.AccessNotFound
}

func (m *memKeyringBackend) CheckAvailability(_ context.Context) oskeyring.Status {
	return m.availStatus
}

func TestKeyringStoreBase64EnvelopeRoundTrip(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	backend := newMemKeyringBackend()
	indexPath := filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json")
	store := NewKeyringStore(KeyringStoreOptions{
		IndexPath: indexPath,
		Backend:   backend,
	})

	secrets := []string{
		"pässwörd-한글",
		"deadbeef12345678",
		"secret\n",
		"password",
		"line1\r\nline2\n",
	}

	for i, secret := range secrets {
		path := filepath.Join("/home/alice/.ssh", "id_test")
		fp := "SHA256:fp" + string(rune('a'+i))
		acct, err := store.SaveKeyPassphrase(ctx, path, fp, "Test Key", []byte(secret))
		require.NoError(t, err)

		// Verify raw stored bytes use printable ASCII "lmx-b64-v1:" envelope.
		raw, ok, err := backend.Get(ctx, oskeyring.Key{Service: KeyringServiceName, Account: acct})
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, bytes.HasPrefix(raw, []byte("lmx-b64-v1:")))
		for _, b := range raw {
			assert.True(t, b >= 0x20 && b < 0x7f, "encoded keyring payload must be printable ASCII")
		}

		got, gotAcct, found, err := store.LoadKeyPassphrase(ctx, path, fp)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, acct, gotAcct)
		assert.Equal(t, []byte(secret), got)
	}
}

func TestKeyringStoreOriginTupleIsolationAndMultiKeyLookup(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	backend := newMemKeyringBackend()
	indexPath := filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json")
	store := NewKeyringStore(KeyringStoreOptions{
		IndexPath: indexPath,
		Backend:   backend,
	})

	base := PasswordOrigin{
		HubScope:                 "https://hub.example.test",
		OwnerUserID:              "usr-1",
		HostRowID:                "host-uuid-1",
		HopTupleHash:             HopTupleHash("alice", "10.0.0.42", 22),
		HopKnownHostsFingerprint: "SHA256:fp-ed25519",
		Method:                   "keyboard-interactive",
		ExactRawServerPrompt:     "Password: ",
	}
	acct, err := store.SaveHostPassword(ctx, base, "alice@10.0.0.42", "Prod API", []byte("hunter2"))
	require.NoError(t, err)

	// Helper to convert PasswordOrigin -> PasswordLookup.
	toLookup := func(o PasswordOrigin) PasswordLookup {
		return PasswordLookup{
			HubScope:             o.HubScope,
			OwnerUserID:          o.OwnerUserID,
			HostRowID:            o.HostRowID,
			HopTupleHash:         o.HopTupleHash,
			Method:               o.Method,
			ExactRawServerPrompt: o.ExactRawServerPrompt,
		}
	}

	// Multi-key lookup (e.g. UpdateHostKeys appended a second RSA key alongside
	// the pinned Ed25519 key) still matches as long as the pinned key stays trusted.
	got, matchedAcct, ok, err := store.LoadHostPassword(ctx, toLookup(base), []string{"SHA256:fp-rsa-new", "SHA256:fp-ed25519"})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, acct, matchedAcct)
	assert.Equal(t, []byte("hunter2"), got)

	// Changing ANY of the 7 origin-key components must cause a cache miss.
	mutations := []struct {
		name  string
		query PasswordLookup
		fps   []string
	}{
		{"hubScope", func() PasswordLookup { o := base; o.HubScope = "https://other.example.test"; return toLookup(o) }(), []string{base.HopKnownHostsFingerprint}},
		{"ownerUserID", func() PasswordLookup { o := base; o.OwnerUserID = "usr-2"; return toLookup(o) }(), []string{base.HopKnownHostsFingerprint}},
		{"hostRowID", func() PasswordLookup { o := base; o.HostRowID = "host-uuid-2"; return toLookup(o) }(), []string{base.HopKnownHostsFingerprint}},
		{"hopTupleHash", func() PasswordLookup {
			o := base
			o.HopTupleHash = HopTupleHash("bob", "10.0.0.42", 22)
			return toLookup(o)
		}(), []string{base.HopKnownHostsFingerprint}},
		{"hopKnownHostsFingerprint_rotated_or_revoked", toLookup(base), []string{"SHA256:fp-rotated"}},
		{"hopKnownHostsFingerprint_empty", toLookup(base), nil},
		{"method", func() PasswordLookup { o := base; o.Method = "password"; return toLookup(o) }(), []string{base.HopKnownHostsFingerprint}},
		{"exactRawServerPrompt", func() PasswordLookup { o := base; o.ExactRawServerPrompt = "Password:"; return toLookup(o) }(), []string{base.HopKnownHostsFingerprint}},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			sec, _, found, loadErr := store.LoadHostPassword(ctx, tc.query, tc.fps)
			require.NoError(t, loadErr)
			assert.False(t, found)
			assert.Nil(t, sec)
		})
	}

	// Single-try stale marking blocks lookup until overwritten by a fresh Save.
	store.MarkStale(acct)
	_, _, found, err := store.LoadHostPassword(ctx, toLookup(base), []string{base.HopKnownHostsFingerprint})
	require.NoError(t, err)
	assert.False(t, found)

	_, err = store.SaveHostPassword(ctx, base, "alice@10.0.0.42", "Prod API", []byte("new-secret"))
	require.NoError(t, err)
	sec, _, found, err := store.LoadHostPassword(ctx, toLookup(base), []string{base.HopKnownHostsFingerprint})
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, []byte("new-secret"), sec)
}

func TestKeyringStoreForgetHostIsolationPartialFailureRollbackAndLabelSanitization(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	backend := newMemKeyringBackend()
	indexPath := filepath.Join(t.TempDir(), "nested", "ssh-keyring-index.json")
	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	store := NewKeyringStore(KeyringStoreOptions{
		IndexPath: indexPath,
		Backend:   backend,
		Now:       func() time.Time { return fixedNow },
	})

	// Save shared key passphrase + two passwords for host-A + one password for host-B.
	keyAcct, err := store.SaveKeyPassphrase(ctx, "/Users/alice/.ssh/id_ed25519", "SHA256:keyfp", `Key "evil"\n\tLabel`, []byte("key-pass"))
	require.NoError(t, err)
	assert.NotContains(t, backend.labels[keyAcct], `"`)
	assert.NotContains(t, backend.labels[keyAcct], `\`)
	assert.NotContains(t, backend.labels[keyAcct], "\n")

	origA1 := PasswordOrigin{
		HubScope:                 "https://hub.example.test",
		OwnerUserID:              "usr-1",
		HostRowID:                "host-A",
		HopTupleHash:             HopTupleHash("alice", "10.0.0.1", 22),
		HopKnownHostsFingerprint: "SHA256:fpA1",
		Method:                   "password",
		ExactRawServerPrompt:     "alice@10.0.0.1's password: ",
	}
	origA2 := origA1
	origA2.ExactRawServerPrompt = "Password: "
	origA2.Method = "keyboard-interactive"

	origB := origA1
	origB.HostRowID = "host-B"
	origB.HopTupleHash = HopTupleHash("alice", "10.0.0.2", 22)

	acctA1, err := store.SaveHostPassword(ctx, origA1, "alice@10.0.0.1", "Host \"A\"\\\x07", []byte("pass-A1"))
	require.NoError(t, err)
	assert.Equal(t, "Host A", backend.labels[acctA1])

	acctA2, err := store.SaveHostPassword(ctx, origA2, "alice@10.0.0.1", "Host A PAM", []byte("pass-A2"))
	require.NoError(t, err)

	acctB, err := store.SaveHostPassword(ctx, origB, "alice@10.0.0.2", "Host B", []byte("pass-B"))
	require.NoError(t, err)

	// Verify ssh-keyring-index.json permissions (0600 on Unix) and zero secrets/raw prompts on disk.
	info, err := os.Stat(indexPath)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	rawIndex, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	assert.NotContains(t, string(rawIndex), "key-pass")
	assert.NotContains(t, string(rawIndex), "pass-A1")
	assert.NotContains(t, string(rawIndex), "pass-A2")
	assert.NotContains(t, string(rawIndex), "pass-B")
	assert.NotContains(t, string(rawIndex), origA1.ExactRawServerPrompt)

	// Partial delete failure on acctA2 must delete acctA1, keep acctA2 in index,
	// leave host-B and shared key-v1: untouched, and return error.
	backend.mu.Lock()
	backend.deleteErrs[acctA2] = errors.New("keychain locked")
	backend.mu.Unlock()

	err = store.ForgetHost(ctx, "host-A")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keychain locked")

	idx, err := store.ReadIndex()
	require.NoError(t, err)
	require.Contains(t, idx.Keys, keyAcct, "ForgetHost must never touch shared key-v1: entries")
	require.Len(t, idx.Hosts["host-B"], 1, "ForgetHost must never touch other hosts")
	require.Len(t, idx.Hosts["host-A"], 1, "failed delete must remain in index for later retry")
	assert.Equal(t, acctA2, idx.Hosts["host-A"][0].Account)

	// Clear injected delete error and retry ForgetHost: host-A is fully removed.
	backend.mu.Lock()
	delete(backend.deleteErrs, acctA2)
	backend.mu.Unlock()
	require.NoError(t, store.ForgetHost(ctx, "host-A"))

	idx, err = store.ReadIndex()
	require.NoError(t, err)
	assert.NotContains(t, idx.Hosts, "host-A")
	assert.Contains(t, idx.Keys, keyAcct)
	assert.Len(t, idx.Hosts["host-B"], 1)
	assert.Equal(t, acctB, idx.Hosts["host-B"][0].Account)

	// Overwrite failure in backend.Set must roll back to the previous index
	// snapshot (preserving existing host-B metadata) and write zero secrets to disk.
	backend.mu.Lock()
	backend.setErr = errors.New("keyring unavailable")
	backend.mu.Unlock()

	fixedNow = fixedNow.Add(time.Hour)
	_, err = store.SaveHostPassword(ctx, origB, "alice@10.0.0.2", "Host B updated", []byte("should-not-persist"))
	require.Error(t, err)

	idxAfterFail, err := store.ReadIndex()
	require.NoError(t, err)
	require.Len(t, idxAfterFail.Hosts["host-B"], 1, "overwrite failure must preserve prior index entry")
	assert.Equal(t, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).UnixMilli(), idxAfterFail.Hosts["host-B"][0].SavedAtMs)

	// New-entry failure must also roll back completely without leaving orphan metadata.
	origC := origB
	origC.HostRowID = "host-C"
	_, err = store.SaveHostPassword(ctx, origC, "alice@10.0.0.3", "Host C", []byte("no-fallback-secret"))
	require.Error(t, err)

	idxAfterNewFail, err := store.ReadIndex()
	require.NoError(t, err)
	assert.NotContains(t, idxAfterNewFail.Hosts, "host-C")

	rawIndexAfterFail, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	assert.NotContains(t, string(rawIndexAfterFail), "should-not-persist")
	assert.NotContains(t, string(rawIndexAfterFail), "no-fallback-secret")

	// Verify concurrent Save and ForgetHost serialize cleanly under opMu without data races.
	backend.mu.Lock()
	backend.setErr = nil
	backend.mu.Unlock()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			o := origB
			o.HostRowID = "host-race"
			o.ExactRawServerPrompt = strings.Repeat("p", n+1)
			_, _ = store.SaveHostPassword(ctx, o, "alice@10.0.0.2", "Race", []byte("secret"))
		}(i)
		go func() {
			defer wg.Done()
			_ = store.ForgetHost(ctx, "host-race")
		}()
	}
	wg.Wait()
}
