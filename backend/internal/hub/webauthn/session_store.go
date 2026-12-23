package webauthn

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	gowebauthn "github.com/go-webauthn/webauthn/webauthn"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// maxAnonymousSessions limits the open ceremonies of callers without an account:
// the sign-ins and the sign-ups. A newer one replaces the oldest one.
//
// Each Begin of such a caller stores a ceremony, so the traffic of a stranger must
// not exhaust the memory of the hub. The store never refuses a ceremony instead,
// because a stranger could then fill it once in every CeremonyTTL and stop every
// passkey sign-in. To end the ceremony of somebody else, a stranger must start this
// many while that person answers the prompt of the browser.
const maxAnonymousSessions = 16384

// CeremonySession holds one in-flight WebAuthn ceremony in memory. UserID is zero
// exactly for the anonymous kinds.
type CeremonySession struct {
	ID                 string
	Kind               Kind
	UserID             userid.UserID
	UserAuthGeneration int64
	SessionData        *gowebauthn.SessionData
	SignupDraft        SignupDraft
	TokenHash          string
	ExpiresAt          time.Time
	CreatedAt          time.Time
}

type userKindKey struct {
	userID string
	kind   Kind
}

// SessionStore holds in-flight WebAuthn ceremonies in memory.
//
// Neither class of ceremonies can take the place of the other one:
//
//   - An account has at most one ceremony of each kind. Create replaces the prior one.
//   - The anonymous ceremonies share maxAnonymousSessions places.
type SessionStore struct {
	mu         sync.Mutex
	byID       map[string]*CeremonySession
	byUserKind map[userKindKey]*CeremonySession
	// anonymous is a ring of the IDs of the newest anonymous ceremonies, also of the
	// ones that ended since. oldest is the place of the next ID once the ring is full.
	anonymous    []string
	oldest       int
	maxAnonymous int
}

// NewSessionStore returns an empty SessionStore.
func NewSessionStore() *SessionStore {
	return &SessionStore{
		byID:         make(map[string]*CeremonySession),
		byUserKind:   make(map[userKindKey]*CeremonySession),
		maxAnonymous: maxAnonymousSessions,
	}
}

// Create stores one ceremony session. It atomically replaces the prior ceremony of the
// same account and kind, or the oldest anonymous ceremony when all places are taken.
func (s *SessionStore) Create(sess CeremonySession) error {
	if sess.ID == "" {
		return fmt.Errorf("webauthn ceremony id is required: %w", store.ErrInvalidArgument)
	}
	if !sess.Kind.IsValid() {
		return fmt.Errorf("invalid webauthn ceremony kind %d: %w", sess.Kind, store.ErrInvalidArgument)
	}
	if sess.SessionData == nil {
		return fmt.Errorf("webauthn session data is required: %w", store.ErrInvalidArgument)
	}
	if sess.Kind.anonymous() != sess.UserID.IsZero() {
		return fmt.Errorf("a webauthn %s ceremony has a user exactly when it is not anonymous: %w", sess.Kind, store.ErrInvalidArgument)
	}

	stored := cloneCeremonySession(&sess)
	stored.ExpiresAt = stored.ExpiresAt.UTC()
	stored.CreatedAt = stored.CreatedAt.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.byID[stored.ID]; exists {
		return store.ErrConflict
	}
	if stored.Kind.anonymous() {
		s.takeAnonymousPlaceLocked(stored.ID)
	} else {
		key := stored.userKindKey()
		if previous := s.byUserKind[key]; previous != nil {
			delete(s.byID, previous.ID)
		}
		s.byUserKind[key] = stored
	}
	s.byID[stored.ID] = stored
	return nil
}

// takeAnonymousPlaceLocked records id as the newest anonymous ceremony, and ends the
// oldest one when its place is needed.
func (s *SessionStore) takeAnonymousPlaceLocked(id string) {
	if len(s.anonymous) < s.maxAnonymous {
		s.anonymous = append(s.anonymous, id)
		return
	}
	delete(s.byID, s.anonymous[s.oldest])
	s.anonymous[s.oldest] = id
	s.oldest = (s.oldest + 1) % len(s.anonymous)
}

func (sess *CeremonySession) userKindKey() userKindKey {
	return userKindKey{userID: sess.UserID.String(), kind: sess.Kind}
}

// Get returns a defensive copy of the stored ceremony session without
// consuming it. Intended for tests that inspect ceremony state.
func (s *SessionStore) Get(id string) (*CeremonySession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byID[id]
	if !ok {
		return nil, false
	}
	return cloneCeremonySession(sess), true
}

// Consume verifies the ceremony's kind, optional recovery token hash, and
// expiry BEFORE deleting it so a kind or token mismatch never consumes an
// in-flight ceremony.
func (s *SessionStore) Consume(id string, kind Kind, expectedTokenHash string, now time.Time) (*CeremonySession, error) {
	nowUTC := now.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.byID[id]
	if !ok {
		return nil, fmt.Errorf("%w", ErrCeremonyInvalid)
	}
	if sess.Kind != kind {
		return nil, fmt.Errorf("%w: wrong kind", ErrCeremonyInvalid)
	}
	if expectedTokenHash != "" && (sess.TokenHash == "" || sess.TokenHash != expectedTokenHash) {
		return nil, fmt.Errorf("%w: recovery token mismatch", ErrCeremonyInvalid)
	}
	if !sess.ExpiresAt.After(nowUTC) {
		return nil, fmt.Errorf("%w", ErrCeremonyInvalid)
	}

	s.deleteLocked(sess)
	return cloneCeremonySession(sess), nil
}

// DeleteByUserBeforeGeneration removes every ceremony for userID whose
// recorded UserAuthGeneration is older than userAuthGeneration per
// auth.ShouldEvictForUserGeneration. When userAuthGeneration <= 0, every
// ceremony for userID is removed.
func (s *SessionStore) DeleteByUserBeforeGeneration(userID userid.UserID, userAuthGeneration int64) int64 {
	if userID.IsZero() {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var deleted int64
	for _, sess := range s.byID {
		if sess.UserID.MatchesUser(userID) && auth.ShouldEvictForUserGeneration(sess.UserAuthGeneration, userAuthGeneration) {
			s.deleteLocked(sess)
			deleted++
		}
	}
	return deleted
}

// DeleteExpired removes every ceremony whose ExpiresAt is strictly before now.
func (s *SessionStore) DeleteExpired(now time.Time) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	var deleted int64
	for _, sess := range s.byID {
		if sess.ExpiresAt.Before(now) {
			s.deleteLocked(sess)
			deleted++
		}
	}
	return deleted
}

func (s *SessionStore) deleteLocked(sess *CeremonySession) {
	delete(s.byID, sess.ID)
	if sess.Kind.anonymous() {
		return
	}
	if key := sess.userKindKey(); s.byUserKind[key] == sess {
		delete(s.byUserKind, key)
	}
}

func cloneCeremonySession(src *CeremonySession) *CeremonySession {
	if src == nil {
		return nil
	}
	cp := *src
	cp.SessionData = cloneSessionData(src.SessionData)
	return &cp
}

func cloneSessionData(src *gowebauthn.SessionData) *gowebauthn.SessionData {
	if src == nil {
		return nil
	}
	cp := *src
	cp.UserID = bytes.Clone(src.UserID)
	if src.AllowedCredentialIDs != nil {
		cp.AllowedCredentialIDs = make([][]byte, len(src.AllowedCredentialIDs))
		for i, credID := range src.AllowedCredentialIDs {
			cp.AllowedCredentialIDs[i] = bytes.Clone(credID)
		}
	}
	cp.CredParams = slices.Clone(src.CredParams)
	cp.Extensions.Requested = slices.Clone(src.Extensions.Requested)
	if src.Extensions.Extra != nil {
		cp.Extensions.Extra = maps.Clone(src.Extensions.Extra)
		for k, v := range cp.Extensions.Extra {
			if b, ok := v.([]byte); ok {
				cp.Extensions.Extra[k] = bytes.Clone(b)
			}
		}
	}
	return &cp
}
