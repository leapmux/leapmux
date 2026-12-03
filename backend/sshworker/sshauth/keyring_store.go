package sshauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/oskeyring"
)

const (
	// KeyringServiceName is the OS keyring service name shared by all LeapMux
	// SSH credentials stored on this device.
	KeyringServiceName = "LeapMux SSH Credentials"

	keyringSecretPrefix         = "lmx-b64-v1:"
	keyringIndexVersion         = 1
	maxKeyringLabelLen          = 120
	maxConcurrentKeyringDeletes = 8
)

// KeyringBackend abstracts OS keyring calls so KeyringStore unit tests can
// inject an in-memory or fault-injecting backend without modifying the host
// OS keychain.
type KeyringBackend interface {
	Get(ctx context.Context, key oskeyring.Key) ([]byte, bool, error)
	Set(ctx context.Context, key oskeyring.Key, secret []byte) error
	Delete(ctx context.Context, key oskeyring.Key) error
	ProbeAccess(key oskeyring.Key) oskeyring.AccessState
	CheckAvailability(ctx context.Context) oskeyring.Status
}

type osKeyringBackend struct{}

func (osKeyringBackend) Get(ctx context.Context, key oskeyring.Key) ([]byte, bool, error) {
	return oskeyring.Get(ctx, key)
}

func (osKeyringBackend) Set(ctx context.Context, key oskeyring.Key, secret []byte) error {
	return oskeyring.Set(ctx, key, secret)
}

func (osKeyringBackend) Delete(ctx context.Context, key oskeyring.Key) error {
	return oskeyring.Delete(ctx, key)
}

func (osKeyringBackend) ProbeAccess(key oskeyring.Key) oskeyring.AccessState {
	return oskeyring.ProbeAccess(key)
}

func (osKeyringBackend) CheckAvailability(ctx context.Context) oskeyring.Status {
	return oskeyring.CheckAvailability(ctx)
}

// PasswordOrigin identifies the full 7-component origin tuple for a host-scoped
// server password or PAM keyboard-interactive response.
type PasswordOrigin struct {
	HubScope                 string
	OwnerUserID              string
	HostRowID                string
	HopTupleHash             string
	HopKnownHostsFingerprint string
	Method                   string
	ExactRawServerPrompt     string
}

func (o PasswordOrigin) validate() error {
	if o.HostRowID == "" {
		return errors.New("host row ID is required for origin-locked password storage")
	}
	if o.HopTupleHash == "" {
		return errors.New("hop tuple hash is required for origin-locked password storage")
	}
	if o.HopKnownHostsFingerprint == "" {
		return errors.New("pinned known_hosts fingerprint is required for origin-locked password storage")
	}
	if o.Method == "" {
		return errors.New("authentication method is required for origin-locked password storage")
	}
	if o.ExactRawServerPrompt == "" {
		return errors.New("exact raw server prompt is required for origin-locked password storage")
	}
	return nil
}

// PasswordLookup holds the origin fields known before matching against a hop's
// set of trusted non-revoked known_hosts fingerprints.
type PasswordLookup struct {
	HubScope             string
	OwnerUserID          string
	HostRowID            string
	HopTupleHash         string
	Method               string
	ExactRawServerPrompt string
}

func (q PasswordLookup) withFingerprint(fp string) PasswordOrigin {
	return PasswordOrigin{
		HubScope:                 q.HubScope,
		OwnerUserID:              q.OwnerUserID,
		HostRowID:                q.HostRowID,
		HopTupleHash:             q.HopTupleHash,
		HopKnownHostsFingerprint: fp,
		Method:                   q.Method,
		ExactRawServerPrompt:     q.ExactRawServerPrompt,
	}
}

// KeyAccount computes the deterministic host-independent OS keyring account key
// for a private key passphrase.
func KeyAccount(canonicalKeyPath, publicKeyFingerprint string) string {
	return "key-v1:" + sha256Hex(canonicalKeyPath+"\x00"+publicKeyFingerprint)
}

// HopTupleHash computes a deterministic SHA-256 hex digest of a resolved hop's
// (user, canonicalHost, port) tuple.
func HopTupleHash(user, canonicalHost string, port int) string {
	return sha256Hex(fmt.Sprintf("%s\x00%s\x00%d", user, strings.ToLower(strings.TrimSpace(canonicalHost)), port))
}

// PasswordAccount computes the deterministic 7-component origin-locked OS
// keyring account key for a server password or PAM response.
func PasswordAccount(o PasswordOrigin) string {
	return "pwd-v1:" + sha256Hex(
		o.HubScope+"\x00"+
			o.OwnerUserID+"\x00"+
			o.HostRowID+"\x00"+
			o.HopTupleHash+"\x00"+
			o.HopKnownHostsFingerprint+"\x00"+
			o.Method+"\x00"+
			o.ExactRawServerPrompt,
	)
}

// PromptHash returns the SHA-256 hex digest of an exact raw server prompt.
// Only this hash (never the raw prompt text) is stored in ssh-keyring-index.json.
func PromptHash(exactRawServerPrompt string) string {
	return sha256Hex(exactRawServerPrompt)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func encodeKeyringSecret(secret []byte) []byte {
	encLen := base64.StdEncoding.EncodedLen(len(secret))
	out := make([]byte, len(keyringSecretPrefix)+encLen)
	copy(out, keyringSecretPrefix)
	base64.StdEncoding.Encode(out[len(keyringSecretPrefix):], secret)
	return out
}

func decodeKeyringSecret(encoded []byte) ([]byte, error) {
	if !bytes.HasPrefix(encoded, []byte(keyringSecretPrefix)) {
		return nil, errors.New("unexpected OS keyring secret envelope prefix")
	}
	payload := encoded[len(keyringSecretPrefix):]
	dst := make([]byte, base64.StdEncoding.DecodedLen(len(payload)))
	n, err := base64.StdEncoding.Decode(dst, payload)
	if err != nil {
		clear(dst)
		return nil, fmt.Errorf("decode OS keyring secret envelope: %w", err)
	}
	out := make([]byte, n)
	copy(out, dst[:n])
	clear(dst)
	return out, nil
}

// sanitizeKeyringLabel strips double quotes, backslashes, and ASCII control
// characters so macOS `/usr/bin/security -i` never rejects or misparses a
// user-facing display label.
func sanitizeKeyringLabel(label string) string {
	var b strings.Builder
	b.Grow(len(label))
	lastSpace := false
	for _, r := range label {
		if r == '"' || r == '\\' || r < 0x20 || r == 0x7f {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if r == ' ' {
			if lastSpace || b.Len() == 0 {
				continue
			}
			lastSpace = true
		} else {
			lastSpace = false
		}
		if b.Len()+len(string(r)) > maxKeyringLabelLen {
			break
		}
		b.WriteRune(r)
	}
	res := strings.TrimSpace(b.String())
	if res == "" {
		return "LeapMux SSH Credential"
	}
	return res
}

// KeyringIndex is the non-secret companion metadata file stored at
// ssh-keyring-index.json (mode 0600) separating shared key-v1: entries from
// host-scoped pwd-v1: entries. Zero secrets and zero raw prompts appear here.
type KeyringIndex struct {
	Version int                                  `json:"version"`
	Keys    map[string]KeyringKeyMeta            `json:"keys"`
	Hosts   map[string][]KeyringHostPasswordMeta `json:"hosts"`
}

// KeyringKeyMeta records non-secret metadata for a saved key passphrase.
type KeyringKeyMeta struct {
	KeyPath              string `json:"key_path"`
	PublicKeyFingerprint string `json:"public_key_fingerprint"`
	SavedAtMs            int64  `json:"saved_at_ms"`
}

// KeyringHostPasswordMeta records non-secret metadata for one saved host
// password or PAM response.
type KeyringHostPasswordMeta struct {
	Account                  string `json:"account"`
	HopLabel                 string `json:"hop_label"`
	HopTupleHash             string `json:"hop_tuple_hash"`
	HopKnownHostsFingerprint string `json:"hop_known_hosts_fingerprint"`
	Method                   string `json:"method"`
	PromptHash               string `json:"prompt_hash"`
	SavedAtMs                int64  `json:"saved_at_ms"`
}

func newEmptyKeyringIndex() *KeyringIndex {
	return &KeyringIndex{
		Version: keyringIndexVersion,
		Keys:    make(map[string]KeyringKeyMeta),
		Hosts:   make(map[string][]KeyringHostPasswordMeta),
	}
}

func cloneKeyringIndex(idx *KeyringIndex) *KeyringIndex {
	if idx == nil {
		return newEmptyKeyringIndex()
	}
	out := &KeyringIndex{
		Version: keyringIndexVersion,
		Keys:    make(map[string]KeyringKeyMeta, len(idx.Keys)),
		Hosts:   make(map[string][]KeyringHostPasswordMeta, len(idx.Hosts)),
	}
	for k, v := range idx.Keys {
		out.Keys[k] = v
	}
	for h, list := range idx.Hosts {
		out.Hosts[h] = append([]KeyringHostPasswordMeta(nil), list...)
	}
	return out
}

// KeyringStoreOptions configures a KeyringStore.
type KeyringStoreOptions struct {
	IndexPath string
	Backend   KeyringBackend
	Now       func() time.Time
}

type scopeLock struct {
	mu   sync.Mutex
	refs int
}

// KeyringStore manages consent-pinned SSH credentials in the OS keyring and
// maintains the non-secret companion metadata file ssh-keyring-index.json.
type KeyringStore struct {
	indexPath string
	backend   KeyringBackend
	now       func() time.Time

	// scopeMu manages ref-counted per-scope locks ("key:<acct>" or "host:<id>")
	// so operations on the same key or host serialize cleanly without holding a
	// global mutex across slow OS keyring subprocesses.
	scopeMu    sync.Mutex
	scopeLocks map[string]*scopeLock

	// indexMu protects cachedIndex and local disk reads/writes of
	// ssh-keyring-index.json. It is never held across backend I/O.
	indexMu      sync.Mutex
	indexLoaded  bool
	indexExists  bool
	indexModTime time.Time
	indexSize    int64
	cachedIndex  *KeyringIndex

	staleMu sync.Mutex
	stale   map[string]struct{}
}

// NewKeyringStore constructs a KeyringStore backed by opts.Backend (defaulting
// to real oskeyring calls) and storing non-secret index metadata at
// opts.IndexPath.
func NewKeyringStore(opts KeyringStoreOptions) *KeyringStore {
	backend := opts.Backend
	if backend == nil {
		backend = osKeyringBackend{}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &KeyringStore{
		indexPath:  opts.IndexPath,
		backend:    backend,
		now:        nowFn,
		scopeLocks: make(map[string]*scopeLock),
		stale:      make(map[string]struct{}),
	}
}

func (s *KeyringStore) lockScope(scope string) func() {
	s.scopeMu.Lock()
	sl := s.scopeLocks[scope]
	if sl == nil {
		sl = &scopeLock{}
		s.scopeLocks[scope] = sl
	}
	sl.refs++
	s.scopeMu.Unlock()

	sl.mu.Lock()
	return func() {
		sl.mu.Unlock()
		s.scopeMu.Lock()
		sl.refs--
		if sl.refs == 0 {
			delete(s.scopeLocks, scope)
		}
		s.scopeMu.Unlock()
	}
}

// CheckAvailability reports OS keyring availability via the configured backend.
func (s *KeyringStore) CheckAvailability(ctx context.Context) oskeyring.Status {
	return s.backend.CheckAvailability(ctx)
}

// ProbeAccess silently checks whether reading account from the OS keyring may
// prompt the user.
func (s *KeyringStore) ProbeAccess(account string) oskeyring.AccessState {
	if account == "" {
		return oskeyring.AccessNotFound
	}
	return s.backend.ProbeAccess(oskeyring.Key{
		Service: KeyringServiceName,
		Account: account,
	})
}

// MarkStale prevents a rejected credential account from being auto-released
// again until a fresh Save replaces it.
func (s *KeyringStore) MarkStale(account string) {
	if account == "" {
		return
	}
	s.staleMu.Lock()
	s.stale[account] = struct{}{}
	s.staleMu.Unlock()
}

// IsStale reports whether account was marked stale after a single-try rejection.
func (s *KeyringStore) IsStale(account string) bool {
	if account == "" {
		return false
	}
	s.staleMu.Lock()
	_, ok := s.stale[account]
	s.staleMu.Unlock()
	return ok
}

// ClearStale clears any stale marker for account.
func (s *KeyringStore) ClearStale(account string) {
	if account == "" {
		return
	}
	s.staleMu.Lock()
	delete(s.stale, account)
	s.staleMu.Unlock()
}

func (s *KeyringStore) saveSecret(
	ctx context.Context,
	scope string,
	account string,
	label string,
	secret []byte,
	applyIndex func(idx *KeyringIndex) (revert func(idx *KeyringIndex)),
) error {
	encoded := encodeKeyringSecret(secret)
	defer clear(encoded)

	unlock := s.lockScope(scope)
	defer unlock()

	s.indexMu.Lock()
	idx, err := s.loadIndexLocked()
	if err != nil {
		s.indexMu.Unlock()
		return err
	}
	revert := applyIndex(idx)
	if err := s.saveIndexLocked(idx); err != nil {
		s.indexMu.Unlock()
		return err
	}
	s.indexMu.Unlock()

	if err := s.backend.Set(ctx, oskeyring.Key{
		Service: KeyringServiceName,
		Account: account,
		Label:   sanitizeKeyringLabel(label),
	}, encoded); err != nil {
		// Restore only this account's prior index state so concurrent saves on
		// unrelated keys or hosts stay intact.
		s.indexMu.Lock()
		if curIdx, loadErr := s.loadIndexLocked(); loadErr == nil {
			revert(curIdx)
			_ = s.saveIndexLocked(curIdx)
		}
		s.indexMu.Unlock()
		return err
	}

	s.ClearStale(account)
	return nil
}

func (s *KeyringStore) loadSecret(ctx context.Context, account string, silentOnly bool) ([]byte, bool, error) {
	if account == "" || s.IsStale(account) {
		return nil, false, nil
	}
	if silentOnly && s.ProbeAccess(account) != oskeyring.AccessSilent {
		return nil, false, nil
	}
	raw, ok, err := s.backend.Get(ctx, oskeyring.Key{
		Service: KeyringServiceName,
		Account: account,
	})
	if err != nil || !ok {
		return nil, false, err
	}
	defer clear(raw)
	secret, err := decodeKeyringSecret(raw)
	if err != nil {
		return nil, false, err
	}
	return secret, true, nil
}

func (s *KeyringStore) isKeyAccountIndexed(account string) bool {
	if s.indexPath == "" {
		return true
	}
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	idx, err := s.refreshCacheLocked()
	if err != nil {
		// Fail open on corrupt index read so existing keyring secrets remain reachable.
		return true
	}
	_, ok := idx.Keys[account]
	return ok
}

func (s *KeyringStore) isHostPasswordAccountIndexed(hostRowID, account string) bool {
	if s.indexPath == "" {
		return true
	}
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	idx, err := s.refreshCacheLocked()
	if err != nil {
		return true
	}
	for _, entry := range idx.Hosts[hostRowID] {
		if entry.Account == account {
			return true
		}
	}
	return false
}

// SaveKeyPassphrase persists a private key passphrase into the OS keyring and
// records its non-secret metadata under "keys" in ssh-keyring-index.json.
// Never falls back to plaintext files on disk.
func (s *KeyringStore) SaveKeyPassphrase(ctx context.Context, canonicalKeyPath, publicKeyFingerprint, label string, passphrase []byte) (string, error) {
	if canonicalKeyPath == "" || publicKeyFingerprint == "" {
		return "", errors.New("key path and public key fingerprint are required")
	}
	account := KeyAccount(canonicalKeyPath, publicKeyFingerprint)
	err := s.saveSecret(ctx, "key:"+account, account, label, passphrase, func(idx *KeyringIndex) func(*KeyringIndex) {
		prev, hadPrev := idx.Keys[account]
		idx.Keys[account] = KeyringKeyMeta{
			KeyPath:              canonicalKeyPath,
			PublicKeyFingerprint: publicKeyFingerprint,
			SavedAtMs:            s.now().UnixMilli(),
		}
		return func(cur *KeyringIndex) {
			if hadPrev {
				cur.Keys[account] = prev
			} else {
				delete(cur.Keys, account)
			}
		}
	})
	if err != nil {
		return "", err
	}
	return account, nil
}

// LoadKeyPassphrase loads a saved private key passphrase from the OS keyring.
// When silentOnly is true, it verifies ProbeAccess returns AccessSilent before
// reading from the backend so unattended reconnects never trigger an OS dialog.
// Returns (nil, "", false, nil) if absent, unindexed, stale, or blocked by
// silentOnly.
func (s *KeyringStore) LoadKeyPassphrase(ctx context.Context, canonicalKeyPath, publicKeyFingerprint string, silentOnly bool) ([]byte, string, bool, error) {
	if canonicalKeyPath == "" || publicKeyFingerprint == "" {
		return nil, "", false, nil
	}
	account := KeyAccount(canonicalKeyPath, publicKeyFingerprint)
	if !s.isKeyAccountIndexed(account) {
		return nil, "", false, nil
	}
	secret, ok, err := s.loadSecret(ctx, account, silentOnly)
	if err != nil || !ok {
		return nil, "", false, err
	}
	return secret, account, true, nil
}

// SaveHostPassword persists an origin-locked host password or PAM response into
// the OS keyring and records its non-secret metadata under "hosts"[hostRowID]
// in ssh-keyring-index.json.
func (s *KeyringStore) SaveHostPassword(ctx context.Context, origin PasswordOrigin, hopLabel, label string, secret []byte) (string, error) {
	if err := origin.validate(); err != nil {
		return "", err
	}
	account := PasswordAccount(origin)
	meta := KeyringHostPasswordMeta{
		Account:                  account,
		HopLabel:                 hopLabel,
		HopTupleHash:             origin.HopTupleHash,
		HopKnownHostsFingerprint: origin.HopKnownHostsFingerprint,
		Method:                   origin.Method,
		PromptHash:               PromptHash(origin.ExactRawServerPrompt),
		SavedAtMs:                s.now().UnixMilli(),
	}
	err := s.saveSecret(ctx, "host:"+origin.HostRowID, account, label, secret, func(idx *KeyringIndex) func(*KeyringIndex) {
		entries := idx.Hosts[origin.HostRowID]
		var (
			prev    KeyringHostPasswordMeta
			hadPrev bool
		)
		for i := range entries {
			if entries[i].Account == account {
				prev = entries[i]
				hadPrev = true
				entries[i] = meta
				break
			}
		}
		if !hadPrev {
			entries = append(entries, meta)
		}
		idx.Hosts[origin.HostRowID] = entries

		return func(cur *KeyringIndex) {
			curEntries := cur.Hosts[origin.HostRowID]
			if hadPrev {
				restored := false
				for i := range curEntries {
					if curEntries[i].Account == account {
						curEntries[i] = prev
						restored = true
						break
					}
				}
				if !restored {
					curEntries = append(curEntries, prev)
				}
				cur.Hosts[origin.HostRowID] = curEntries
				return
			}
			filtered := slices.DeleteFunc(curEntries, func(e KeyringHostPasswordMeta) bool {
				return e.Account == account
			})
			if len(filtered) == 0 {
				delete(cur.Hosts, origin.HostRowID)
			} else {
				cur.Hosts[origin.HostRowID] = filtered
			}
		}
	})
	if err != nil {
		return "", err
	}
	return account, nil
}

// LoadHostPassword looks up a saved origin-locked host password matching query
// and any fingerprint in trustedFingerprints (the hop's current set of trusted,
// non-revoked known_hosts fingerprints). When silentOnly is true, entries whose
// ProbeAccess state is not AccessSilent are skipped without calling Get.
func (s *KeyringStore) LoadHostPassword(ctx context.Context, query PasswordLookup, trustedFingerprints []string, silentOnly bool) ([]byte, string, bool, error) {
	if query.HostRowID == "" || query.HopTupleHash == "" || query.Method == "" || query.ExactRawServerPrompt == "" || len(trustedFingerprints) == 0 {
		return nil, "", false, nil
	}
	for _, fp := range trustedFingerprints {
		if fp == "" {
			continue
		}
		account := PasswordAccount(query.withFingerprint(fp))
		if !s.isHostPasswordAccountIndexed(query.HostRowID, account) {
			continue
		}
		secret, ok, err := s.loadSecret(ctx, account, silentOnly)
		if err != nil {
			return nil, account, false, err
		}
		if !ok {
			continue
		}
		return secret, account, true, nil
	}
	return nil, "", false, nil
}

// ForgetHost deletes ONLY the host-scoped pwd-v1: entries indexed under
// hostRowID in ssh-keyring-index.json (never touching shared key-v1: entries).
// An entry is removed from the index only after oskeyring.Delete succeeds.
func (s *KeyringStore) ForgetHost(ctx context.Context, hostRowID string) error {
	if hostRowID == "" {
		return nil
	}
	unlock := s.lockScope("host:" + hostRowID)
	defer unlock()

	s.indexMu.Lock()
	idx, err := s.loadIndexLocked()
	s.indexMu.Unlock()
	if err != nil {
		return err
	}
	entries := append([]KeyringHostPasswordMeta(nil), idx.Hosts[hostRowID]...)
	if len(entries) == 0 {
		return nil
	}

	delErrs := make([]error, len(entries))
	if len(entries) == 1 {
		delErrs[0] = s.backend.Delete(ctx, oskeyring.Key{
			Service: KeyringServiceName,
			Account: entries[0].Account,
		})
	} else {
		sem := make(chan struct{}, min(len(entries), maxConcurrentKeyringDeletes))
		var wg sync.WaitGroup
		wg.Add(len(entries))
		for i, entry := range entries {
			go func(idx int, acct string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				delErrs[idx] = s.backend.Delete(ctx, oskeyring.Key{
					Service: KeyringServiceName,
					Account: acct,
				})
			}(i, entry.Account)
		}
		wg.Wait()
	}

	deletedAccounts := make(map[string]struct{}, len(entries))
	var errs []error
	for i, entry := range entries {
		if delErrs[i] != nil {
			errs = append(errs, fmt.Errorf("delete keyring entry %s: %w", entry.Account, delErrs[i]))
			continue
		}
		s.ClearStale(entry.Account)
		deletedAccounts[entry.Account] = struct{}{}
	}

	if len(deletedAccounts) > 0 {
		s.indexMu.Lock()
		curIdx, loadErr := s.loadIndexLocked()
		if loadErr != nil {
			s.indexMu.Unlock()
			errs = append(errs, loadErr)
			return errors.Join(errs...)
		}
		remaining := slices.DeleteFunc(curIdx.Hosts[hostRowID], func(e KeyringHostPasswordMeta) bool {
			_, removed := deletedAccounts[e.Account]
			return removed
		})
		if len(remaining) == 0 {
			delete(curIdx.Hosts, hostRowID)
		} else {
			curIdx.Hosts[hostRowID] = remaining
		}
		if saveErr := s.saveIndexLocked(curIdx); saveErr != nil {
			errs = append(errs, saveErr)
		}
		s.indexMu.Unlock()
	}
	return errors.Join(errs...)
}

// ReadIndex returns a cloned snapshot of ssh-keyring-index.json for inspection
// and testing.
func (s *KeyringStore) ReadIndex() (*KeyringIndex, error) {
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	return s.loadIndexLocked()
}

func (s *KeyringStore) loadIndexLocked() (*KeyringIndex, error) {
	idx, err := s.refreshCacheLocked()
	if err != nil {
		return nil, err
	}
	return cloneKeyringIndex(idx), nil
}

// refreshCacheLocked returns the in-memory cached index, reloading from disk
// only if the file has not been loaded yet or its modification time/size changed.
// Caller must hold s.indexMu and must not mutate the returned index.
func (s *KeyringStore) refreshCacheLocked() (*KeyringIndex, error) {
	if s.indexPath == "" {
		return newEmptyKeyringIndex(), nil
	}
	info, statErr := os.Stat(s.indexPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			s.indexLoaded = true
			s.indexExists = false
			s.cachedIndex = newEmptyKeyringIndex()
			return s.cachedIndex, nil
		}
		return nil, fmt.Errorf("stat keyring index %s: %w", s.indexPath, statErr)
	}
	if s.indexLoaded && s.indexExists &&
		s.cachedIndex != nil &&
		info.ModTime().Equal(s.indexModTime) &&
		info.Size() == s.indexSize {
		return s.cachedIndex, nil
	}

	raw, err := os.ReadFile(s.indexPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.indexLoaded = true
			s.indexExists = false
			s.cachedIndex = newEmptyKeyringIndex()
			return s.cachedIndex, nil
		}
		return nil, fmt.Errorf("read keyring index %s: %w", s.indexPath, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		s.indexLoaded = true
		s.indexExists = true
		s.indexModTime = info.ModTime()
		s.indexSize = info.Size()
		s.cachedIndex = newEmptyKeyringIndex()
		return s.cachedIndex, nil
	}
	var idx KeyringIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse keyring index %s: %w", s.indexPath, err)
	}
	if idx.Version == 0 {
		idx.Version = keyringIndexVersion
	}
	if idx.Keys == nil {
		idx.Keys = make(map[string]KeyringKeyMeta)
	}
	if idx.Hosts == nil {
		idx.Hosts = make(map[string][]KeyringHostPasswordMeta)
	}
	s.indexLoaded = true
	s.indexExists = true
	s.indexModTime = info.ModTime()
	s.indexSize = info.Size()
	s.cachedIndex = &idx
	return s.cachedIndex, nil
}

func (s *KeyringStore) saveIndexLocked(idx *KeyringIndex) error {
	if s.indexPath == "" {
		return nil
	}
	idx.Version = keyringIndexVersion
	if idx.Keys == nil {
		idx.Keys = make(map[string]KeyringKeyMeta)
	}
	if idx.Hosts == nil {
		idx.Hosts = make(map[string][]KeyringHostPasswordMeta)
	}
	for hostID, entries := range idx.Hosts {
		slices.SortFunc(entries, func(a, b KeyringHostPasswordMeta) int {
			return strings.Compare(a.Account, b.Account)
		})
		idx.Hosts[hostID] = entries
	}
	if err := atomicfile.MkdirAllPrivate(filepath.Dir(s.indexPath)); err != nil {
		return fmt.Errorf("create keyring index directory: %w", err)
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal keyring index: %w", err)
	}
	data = append(data, '\n')
	if err := atomicfile.WriteFileDurable(s.indexPath, data, 0o600); err != nil {
		return fmt.Errorf("write keyring index %s: %w", s.indexPath, err)
	}
	s.cachedIndex = cloneKeyringIndex(idx)
	s.indexLoaded = true
	s.indexExists = true
	if info, statErr := os.Stat(s.indexPath); statErr == nil {
		s.indexModTime = info.ModTime()
		s.indexSize = info.Size()
	}
	return nil
}
