package sshworker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// DefaultParkedTestTTL is the maximum wall-clock lifetime of a parked
	// Test SingleSession awaiting adoption by Save & connect.
	DefaultParkedTestTTL = 60 * time.Second

	// ParkedTestExpiryTimerTag tags the quartz timer that evicts an unadopted
	// parked Test session when its TTL expires.
	ParkedTestExpiryTimerTag = "sshworker.parked_test_expiry"
)

// ParkedTestKey binds a parked Test SingleSession strictly to the caller, Hub
// scope, connection-affecting host configuration, verified hop host-key
// fingerprints, and the linked Desktop TEST grant ID.
type ParkedTestKey struct {
	OwnerUserID             string
	HubScope                string
	ConfigHash              string
	VerifiedHopFingerprints string
	LinkedTestGrantID       string
}

// ParkedTestEntry holds one live SingleSession parked after a granted Test
// call so an immediate Save & connect can adopt it without re-authenticating.
type ParkedTestEntry struct {
	Key        ParkedTestKey
	Session    *SingleSession
	Probe      *RemoteProbe
	UsedKeyIDs []string
	ExpiresAt  time.Time
}

// ParkedTestConfigHash computes a deterministic SHA-256 hex digest over all
// connection-affecting fields of cfg (derived from connectionOnlyConfig so
// ConnectionFieldsChanged and ParkedTestConfigHash never drift).
func ParkedTestConfigHash(cfg *leapmuxv1.SshHostConfig) string {
	h := sha256.New()
	writeField := func(k, v string) {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(strconv.Itoa(len(v))))
		h.Write([]byte{':'})
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	m := connectionOnlyConfig(cfg).ProtoReflect()
	fds := m.Descriptor().Fields()
	for i := range fds.Len() {
		fd := fds.Get(i)
		name := string(fd.Name())
		v := m.Get(fd)
		if fd.IsList() {
			list := v.List()
			writeField(name+":len", strconv.Itoa(list.Len()))
			for j := range list.Len() {
				writeField(name, list.Get(j).String())
			}
			continue
		}
		writeField(name, v.String())
	}
	return hex.EncodeToString(h.Sum(nil))
}

type parkedSlot struct {
	entry  *ParkedTestEntry
	timer  *quartz.Timer
	stopCh chan struct{}
}

// ParkedTestStore holds authenticated SingleSessions parked briefly after a
// granted Test call, enforcing strict binding validation and wall-clock TTL.
type ParkedTestStore struct {
	clock   quartz.Clock
	ttl     time.Duration
	onEvict func(usedKeyIDs []string)

	mu      sync.Mutex
	closed  bool
	entries map[string]*parkedSlot
	wg      sync.WaitGroup
}

// NewParkedTestStore constructs a ParkedTestStore using clk (defaults to real
// wall clock) and ttl (defaults to DefaultParkedTestTTL). onEvict runs outside
// the store mutex whenever an entry expires or is canceled without adoption,
// and may be called concurrently when multiple entries are evicted together.
func NewParkedTestStore(clk quartz.Clock, ttl time.Duration, onEvict func(usedKeyIDs []string)) *ParkedTestStore {
	if clk == nil {
		clk = quartz.NewReal()
	}
	if ttl <= 0 {
		ttl = DefaultParkedTestTTL
	}
	return &ParkedTestStore{
		clock:   clk,
		ttl:     ttl,
		onEvict: onEvict,
		entries: make(map[string]*parkedSlot),
	}
}

// Park stores entry under entry.Key.LinkedTestGrantID and schedules its
// wall-clock TTL eviction timer. Any previous entry for the same grant ID is
// closed cleanly outside the mutex. When Park returns an error, the store does
// not take ownership of entry.Session or invoke onEvict; the caller remains
// responsible for closing the session and releasing any key refcounts.
func (s *ParkedTestStore) Park(entry *ParkedTestEntry) (time.Time, error) {
	if entry == nil || entry.Session == nil {
		return time.Time{}, errors.New("parked test entry requires a live SingleSession")
	}
	grantID := entry.Key.LinkedTestGrantID
	if grantID == "" {
		return time.Time{}, errors.New("parked test entry requires LinkedTestGrantID")
	}

	// Strip monotonic reading so wall-clock sleep advances count toward the
	// 60 s TTL identically to CredentialVault's wall-clock ceiling.
	expiresAt := s.clock.Now().Round(0).Add(s.ttl)
	stored := &ParkedTestEntry{
		Key:        entry.Key,
		Session:    entry.Session,
		Probe:      entry.Probe,
		UsedKeyIDs: append([]string(nil), entry.UsedKeyIDs...),
		ExpiresAt:  expiresAt,
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return time.Time{}, errors.New("parked test store is closed")
	}
	var replaced *parkedSlot
	if prev, ok := s.entries[grantID]; ok {
		replaced = prev
		delete(s.entries, grantID)
	}
	timer := s.clock.NewTimer(s.ttl, ParkedTestExpiryTimerTag)
	stopCh := make(chan struct{})
	slot := &parkedSlot{
		entry:  stored,
		timer:  timer,
		stopCh: stopCh,
	}
	s.entries[grantID] = slot
	s.wg.Add(1)
	s.mu.Unlock()

	if replaced != nil {
		s.stopSlot(replaced)
		s.closeEvictedWithTimeout(replaced.entry, DefaultPersistentCloseTimeout)
	}

	go func() {
		defer s.wg.Done()
		select {
		case <-timer.C:
			s.expireSlot(grantID, slot)
		case <-stopCh:
			timer.Stop()
		}
	}()

	return expiresAt, nil
}

// Adopt removes and returns the parked entry matching every binding field in
// key (OwnerUserID, HubScope, ConfigHash, VerifiedHopFingerprints, and
// LinkedTestGrantID) if not expired. Ownership of Session and UsedKeyIDs passes
// to the caller; onEvict is NOT invoked on adoption.
func (s *ParkedTestStore) Adopt(key ParkedTestKey) (*ParkedTestEntry, bool) {
	if key.LinkedTestGrantID == "" {
		return nil, false
	}
	now := s.clock.Now().Round(0)

	s.mu.Lock()
	slot, ok := s.entries[key.LinkedTestGrantID]
	if !ok {
		s.mu.Unlock()
		return nil, false
	}
	if !now.Before(slot.entry.ExpiresAt) {
		delete(s.entries, key.LinkedTestGrantID)
		s.mu.Unlock()
		s.stopSlot(slot)
		s.closeEvictedWithTimeout(slot.entry, DefaultPersistentCloseTimeout)
		return nil, false
	}
	if slot.entry.Key != key {
		s.mu.Unlock()
		return nil, false
	}
	delete(s.entries, key.LinkedTestGrantID)
	s.mu.Unlock()

	s.stopSlot(slot)
	return slot.entry, true
}

// CancelByGrant removes and gracefully closes the parked entry for grantID.
func (s *ParkedTestStore) CancelByGrant(grantID string) bool {
	if grantID == "" {
		return false
	}
	s.mu.Lock()
	slot, ok := s.entries[grantID]
	if !ok {
		s.mu.Unlock()
		return false
	}
	delete(s.entries, grantID)
	s.mu.Unlock()

	s.stopSlot(slot)
	s.closeEvictedWithTimeout(slot.entry, DefaultPersistentCloseTimeout)
	return true
}

// CancelByConfigHash removes and gracefully closes every parked entry matching
// (ownerUserID, hubScope, configHash), leaving unrelated owners and config
// hashes untouched.
func (s *ParkedTestStore) CancelByConfigHash(ownerUserID, hubScope, configHash string) int {
	if configHash == "" {
		return 0
	}
	evicted := s.evictMatching(func(e *ParkedTestEntry) bool {
		k := e.Key
		return k.OwnerUserID == ownerUserID && k.HubScope == hubScope && k.ConfigHash == configHash
	})
	s.closeEvictedBatch(evicted, DefaultPersistentCloseTimeout)
	return len(evicted)
}

// SweepExpired removes and closes every entry whose wall-clock ExpiresAt is at
// or before clock.Now().Round(0).
func (s *ParkedTestStore) SweepExpired() int {
	now := s.clock.Now().Round(0)
	evicted := s.evictMatching(func(e *ParkedTestEntry) bool {
		return !now.Before(e.ExpiresAt)
	})
	s.closeEvictedBatch(evicted, DefaultPersistentCloseTimeout)
	return len(evicted)
}

// CloseAll cancels and closes every parked session using
// DefaultPersistentCloseTimeout and waits for all expiry goroutines to exit.
// Future Park calls fail once closed.
func (s *ParkedTestStore) CloseAll() {
	s.CloseAllWithTimeout(DefaultPersistentCloseTimeout)
}

// CloseAllWithTimeout cancels and closes every parked session concurrently
// using timeout and waits for all expiry goroutines to exit. Future Park calls
// fail once closed.
func (s *ParkedTestStore) CloseAllWithTimeout(timeout time.Duration) {
	evicted := s.evictMatchingAndMaybeClose(true, func(*ParkedTestEntry) bool { return true })
	s.closeEvictedBatch(evicted, timeout)
	s.wg.Wait()
}

// CloseAllActive cancels and closes every currently parked session without
// permanently closing the store (used by LockCredentials).
func (s *ParkedTestStore) CloseAllActive() {
	evicted := s.evictMatching(func(*ParkedTestEntry) bool { return true })
	s.closeEvictedBatch(evicted, DefaultPersistentCloseTimeout)
}

// Len returns the number of currently parked entries.
func (s *ParkedTestStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func (s *ParkedTestStore) evictMatching(pred func(*ParkedTestEntry) bool) []*ParkedTestEntry {
	return s.evictMatchingAndMaybeClose(false, pred)
}

func (s *ParkedTestStore) evictMatchingAndMaybeClose(markClosed bool, pred func(*ParkedTestEntry) bool) []*ParkedTestEntry {
	s.mu.Lock()
	if markClosed {
		s.closed = true
	}
	var removed []*parkedSlot
	for id, slot := range s.entries {
		if pred(slot.entry) {
			removed = append(removed, slot)
			delete(s.entries, id)
		}
	}
	s.mu.Unlock()

	entries := make([]*ParkedTestEntry, len(removed))
	for i, slot := range removed {
		s.stopSlot(slot)
		entries[i] = slot.entry
	}
	return entries
}

func (s *ParkedTestStore) expireSlot(grantID string, slot *parkedSlot) {
	s.mu.Lock()
	if s.entries[grantID] != slot {
		s.mu.Unlock()
		return
	}
	delete(s.entries, grantID)
	s.mu.Unlock()

	s.closeEvictedWithTimeout(slot.entry, DefaultPersistentCloseTimeout)
}

func (s *ParkedTestStore) stopSlot(slot *parkedSlot) {
	select {
	case <-slot.stopCh:
	default:
		close(slot.stopCh)
	}
	slot.timer.Stop()
}

func (s *ParkedTestStore) closeEvictedBatch(entries []*ParkedTestEntry, timeout time.Duration) {
	switch len(entries) {
	case 0:
		return
	case 1:
		s.closeEvictedWithTimeout(entries[0], timeout)
		return
	}
	var wg sync.WaitGroup
	for _, entry := range entries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.closeEvictedWithTimeout(entry, timeout)
		}()
	}
	wg.Wait()
}

func (s *ParkedTestStore) closeEvictedWithTimeout(entry *ParkedTestEntry, timeout time.Duration) {
	if entry == nil {
		return
	}
	if entry.Session != nil {
		_ = entry.Session.CloseGraceful(timeout)
	}
	if s.onEvict != nil && len(entry.UsedKeyIDs) > 0 {
		s.onEvict(entry.UsedKeyIDs)
	}
}
