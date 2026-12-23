package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// TokenPrefix is the canonical leading marker for LeapMux bearer tokens
// (CLI api_tokens and worker-minted delegation_tokens). It exists for
// log/grep ergonomics — the verifier doesn't trust the prefix and re-
// derives the (kind, id, secret) from the body of the bearer.
const TokenPrefix = "lmx_"

// BearerKind is the type tag embedded after the prefix so the
// validator knows which table to query — one PK lookup, not two.
// The kind character is part of the bearer string but NOT part of
// the stored row id, so existing rows remain valid without
// migration: the validator strips the kind before passing the id
// to the store.
type BearerKind byte

const (
	// BearerKindAPI marks bearers backed by api_tokens (durable CLI
	// / integration tokens). Wire form: "lmx_a<id>_<secret>".
	BearerKindAPI BearerKind = 'a'
	// BearerKindDelegation marks worker-minted delegation_tokens
	// (one-per-spawn ephemeral bearers). Wire form
	// "lmx_d<id>_<secret>".
	BearerKindDelegation BearerKind = 'd'
)

// AccessTokenTTL is the lifetime of a freshly minted CLI access token.
const AccessTokenTTL = 1 * time.Hour

// RefreshTokenTTL is how far a refresh moves the refresh window forward.
const RefreshTokenTTL = 90 * 24 * time.Hour

// AbsoluteTokenLifetime caps a CLI credential's whole life, measured from
// created_at rather than from the last rotation.
//
// Without it a refresh window that slides by RefreshTokenTTL on EVERY
// rotation is unlimited: a CLI that refreshes weekly keeps one browser
// consent alive for ever, and the consent is what the user actually gave.
// The cap turns "90 days since you last used it" into "one year since you
// authorized it", after which the device signs in again.
//
// Deliberately far longer than the refresh window, so it applies only to a
// credential in continuous use for a year -- an idle one expires
// on RefreshTokenTTL first.
const AbsoluteTokenLifetime = 365 * 24 * time.Hour

// RefreshWindowFor returns the refresh expiry to write for a token created at
// createdAt, refreshing at now: the ordinary window, clipped to the absolute
// lifetime. A non-positive result means the credential reached its ceiling and
// must not refresh again.
//
// One function, so the mint and the rotation cannot disagree about when a
// credential dies. A zero createdAt (a caller that did not load the row)
// yields the ordinary window rather than an instantly-expired token: failing
// closed here would revoke every live credential on a mapping slip, and the
// mint path legitimately has no row yet.
func RefreshWindowFor(createdAt, now time.Time) time.Duration {
	window := RefreshTokenTTL
	if createdAt.IsZero() {
		return window
	}
	if remaining := createdAt.Add(AbsoluteTokenLifetime).Sub(now); remaining < window {
		return remaining
	}
	return window
}

// AccessWindowFor returns the access-token lifetime to mint for a token
// created at createdAt, at now: the ordinary hour, clipped to the same
// absolute lifetime the refresh window respects.
//
// Clipping keeps the minted access expiry within the credential's absolute
// lifetime. loadBearer independently enforces that lifetime during bearer
// validation, even when the stored expires_at extends past it.
func AccessWindowFor(createdAt, now time.Time) time.Duration {
	return min(AccessTokenTTL, RefreshWindowFor(createdAt, now))
}

// DelegationTokenTTL is the window of one renewal of a worker-minted
// delegation token, and the longest lifetime that a mint grants. Each
// renewal moves the expiry to one DelegationTokenTTL after the hub's clock and
// keeps the secret, so a token lives for as long as its Worker renews it.
const DelegationTokenTTL = 1 * time.Hour

// RefreshReuseGrace is how long a previously-rotated refresh token is
// honoured as a benign retry after rotation. Reuse outside this window
// triggers compromise revocation.
const RefreshReuseGrace = 60 * time.Second

// The validator returns ErrInvalidToken for malformed bearer strings or a
// secret mismatch. After a secret matches, revoked credentials return
// ErrTokenRevoked and expired credentials return ErrTokenExpired.
var (
	ErrInvalidToken  = errors.New("invalid token")
	ErrTokenExpired  = errors.New("token expired")
	ErrTokenRevoked  = errors.New("token revoked")
	ErrRefreshReused = errors.New("refresh token reused")
)

// TokenValidator verifies api_token / delegation_token bearers against
// the hub store using peppered HMAC-SHA256 hashes. Request interceptors
// cache successful validations. The same validator serves the request
// interceptor and the WebSocket relay upgrade path.
type TokenValidator struct {
	store  store.Store
	hasher SecretHasher
	// Now is the clock seam. Every deadline this validator compares reads it,
	// so a test that expires a credential moves one field instead of waiting.
	//
	// It carried none, and it is the one deadline no other seam could move: a
	// bearer's own expiry, its absolute ceiling, and the refresh window all
	// read the wall clock here, while the services around it read their own
	// seam. Nil means time.Now, so production wires nothing -- the same
	// default the service-side clockSeam takes.
	Now func() time.Time
}

// now returns the validator's notion of the current instant.
func (v *TokenValidator) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

// SecretHasher computes the peppered HMAC-SHA256 digest of a bearer secret.
// Its zero value cannot hash a secret; construct it with NewSecretHasher.
type SecretHasher struct{ pepper []byte }

// NewSecretHasher copies a pepper of at least 16 bytes.
func NewSecretHasher(pepper []byte) (SecretHasher, error) {
	if len(pepper) < 16 {
		return SecretHasher{}, fmt.Errorf("server pepper must be at least 16 bytes")
	}
	return SecretHasher{pepper: slices.Clone(pepper)}, nil
}

// IsZero reports whether the hasher lacks its required pepper.
func (h SecretHasher) IsZero() bool { return len(h.pepper) == 0 }

// Hash returns the secret's digest. A zero hasher is a programming error.
func (h SecretHasher) Hash(secret string) []byte {
	if h.IsZero() {
		panic("auth: zero SecretHasher; construct it with NewSecretHasher")
	}
	mac := hmac.New(sha256.New, h.pepper)
	mac.Write([]byte(secret))
	return mac.Sum(nil)
}

// NewTokenValidator returns a validator. Pepper must be at least 16 bytes;
// callers usually source it from the Hub's encryption key material.
func NewTokenValidator(st store.Store, pepper []byte) (*TokenValidator, error) {
	hasher, err := NewSecretHasher(pepper)
	if err != nil {
		return nil, err
	}
	return &TokenValidator{store: st, hasher: hasher}, nil
}

// Hasher returns the hasher shared by the Hub's credential handlers.
func (v *TokenValidator) Hasher() SecretHasher { return v.hasher }

// HashSecret returns the canonical secret_hash for a given raw secret
// (HMAC-SHA256 keyed by the server pepper). Exported so issuance code
// (handlers, admin CLI) can compute hashes the same way the validator
// does.
func (v *TokenValidator) HashSecret(secret string) []byte { return v.hasher.Hash(secret) }

// FormatBearer returns "lmx_<kind><id>_<secret>". The kind char is
// transport-only — the stored row id is just <id>.
func FormatBearer(kind BearerKind, tokenID, secret string) string {
	return TokenPrefix + string(byte(kind)) + tokenID + "_" + secret
}

// IsLeapMuxBearer is a cheap shape check: returns true if header value
// starts with "lmx_". Intended as a router-level discriminator before
// running the full validator.
func IsLeapMuxBearer(token string) bool {
	return strings.HasPrefix(token, TokenPrefix)
}

// ParseBearer splits "lmx_<kind><id>_<secret>" into its components.
// Returns ErrInvalidToken when the kind is unknown — that lets the
// validator reject malformed bearers without doing a DB lookup at
// all.
func ParseBearer(bearer string) (kind BearerKind, tokenID, secret string, err error) {
	if !strings.HasPrefix(bearer, TokenPrefix) {
		return 0, "", "", ErrInvalidToken
	}
	rest := bearer[len(TokenPrefix):]
	if rest == "" {
		return 0, "", "", ErrInvalidToken
	}
	k := BearerKind(rest[0])
	if !k.IsValid() {
		return 0, "", "", ErrInvalidToken
	}
	rest = rest[1:]
	idx := strings.Index(rest, "_")
	if idx <= 0 || idx >= len(rest)-1 {
		return 0, "", "", ErrInvalidToken
	}
	return k, rest[:idx], rest[idx+1:], nil
}

// IsValid reports whether kind is one of the registered bearer kinds.
// The validator rejects a bearer with an unrecognised kind char
// outright — it never queries the DB for tokens it doesn't know
// how to look up.
func (k BearerKind) IsValid() bool {
	switch k {
	case BearerKindAPI, BearerKindDelegation:
		return true
	default:
		return false
	}
}

// MintAccessSecret returns a fresh secret suitable for api_token /
// delegation_token issuance. The exposed bearer the user sees is
// FormatBearer(kind, tokenID, secret).
func MintAccessSecret() string { return id.Generate() }

// MintedAccessBearer carries the access-only outputs of one mint call for
// credentials that do not carry a refresh token (such as delegation tokens).
type MintedAccessBearer struct {
	AccessBearer    string
	AccessHash      []byte
	AccessExpiresAt time.Time
}

// MintAccessBearer generates a fresh access-only bearer bound to tokenID for
// the given BearerKind.
func (v *TokenValidator) MintAccessBearer(kind BearerKind, tokenID string, now time.Time, accessTTL time.Duration) (MintedAccessBearer, error) {
	if !kind.IsValid() {
		return MintedAccessBearer{}, fmt.Errorf("invalid bearer kind %d", kind)
	}
	if tokenID == "" {
		return MintedAccessBearer{}, errors.New("token ID must not be empty")
	}
	if accessTTL <= 0 {
		return MintedAccessBearer{}, errors.New("access TTL must be positive")
	}
	return v.newAccessBearer(kind, tokenID, MintAccessSecret(), now, accessTTL), nil
}

func (v *TokenValidator) newAccessBearer(kind BearerKind, tokenID, secret string, now time.Time, ttl time.Duration) MintedAccessBearer {
	return MintedAccessBearer{
		AccessBearer:    FormatBearer(kind, tokenID, secret),
		AccessHash:      v.HashSecret(secret),
		AccessExpiresAt: now.Add(ttl),
	}
}

// MintedBearerPair carries the (access, refresh) outputs of one mint
// call. Hashes are what the row stores; bearers are what the client
// receives.
type MintedBearerPair struct {
	AccessBearer     string
	RefreshBearer    string
	AccessHash       []byte
	RefreshHash      []byte
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
}

// MintBearerPair generates a fresh (access, refresh) pair bound to
// tokenID for the given BearerKind, sharing bearer formatting, secret
// hashing, and TTL derivation with MintAccessBearer and DeriveRefreshBearerPair.
func (v *TokenValidator) MintBearerPair(kind BearerKind, tokenID string, now time.Time, accessTTL, refreshTTL time.Duration) MintedBearerPair {
	return v.newBearerPair(kind, tokenID, MintAccessSecret(), MintAccessSecret(), now, accessTTL, refreshTTL)
}

// newBearerPair assembles a MintedBearerPair from already-chosen access and
// refresh secrets. Both the fresh-mint (random secrets) and the deterministic
// refresh-derivation (pepper-derived secrets) paths funnel through here so the
// bearer wire format, secret hashing, and TTL derivation live in one place and
// cannot drift between them.
//
// It seals the refresh secret, so every refresh token that the hub issues proves its
// origin. See sealRefreshSecret.
func (v *TokenValidator) newBearerPair(kind BearerKind, tokenID, access, refresh string, now time.Time, accessTTL, refreshTTL time.Duration) MintedBearerPair {
	accessHalf := v.newAccessBearer(kind, tokenID, access, now, accessTTL)
	refreshHalf := v.newAccessBearer(kind, tokenID, v.sealRefreshSecret(kind, tokenID, refresh), now, refreshTTL)
	return MintedBearerPair{
		AccessBearer:     accessHalf.AccessBearer,
		RefreshBearer:    refreshHalf.AccessBearer,
		AccessHash:       accessHalf.AccessHash,
		RefreshHash:      refreshHalf.AccessHash,
		AccessExpiresAt:  accessHalf.AccessExpiresAt,
		RefreshExpiresAt: refreshHalf.AccessExpiresAt,
	}
}

// DeriveRefreshBearerPair deterministically derives the next bearer pair from
// the submitted refresh hash. Every Hub with the same pepper derives the same
// pair, so a retry of a successfully rotated refresh can recover after process
// failure, or after the hub stopped and its successor serves the retry.
func (v *TokenValidator) DeriveRefreshBearerPair(
	kind BearerKind,
	tokenID string,
	refreshHash []byte,
	now time.Time,
	accessTTL, refreshTTL time.Duration,
) MintedBearerPair {
	access := v.deriveRefreshSecret("access", kind, tokenID, refreshHash)
	refresh := v.deriveRefreshSecret("refresh", kind, tokenID, refreshHash)
	return v.newBearerPair(kind, tokenID, access, refresh, now, accessTTL, refreshTTL)
}

// refreshSealLength is the length of the seal at the end of a refresh secret.
var refreshSealLength = base64.RawURLEncoding.EncodedLen(sha256.Size)

// sealRefreshSecret returns secret with a seal at its end: a MAC that only a holder of
// the server pepper can calculate, for this secret and this credential.
//
// The seal lets issuedRefreshSecret recognize every refresh token that the hub ever
// issued for a credential, so the row needs no history of old digests. The seal depends
// on nothing else, so each hub derives the same token for a retry.
func (v *TokenValidator) sealRefreshSecret(kind BearerKind, tokenID, secret string) string {
	return secret + v.deriveRefreshSecret("seal", kind, tokenID, []byte(secret))
}

// issuedRefreshSecret reports whether the hub issued sealed as a refresh secret of the
// credential tokenID, now or at any time before.
func (v *TokenValidator) issuedRefreshSecret(kind BearerKind, tokenID, sealed string) bool {
	if len(sealed) <= refreshSealLength {
		return false
	}
	secret := sealed[:len(sealed)-refreshSealLength]
	return hmac.Equal([]byte(sealed), []byte(v.sealRefreshSecret(kind, tokenID, secret)))
}

// deriveRefreshSecret returns the MAC of input under the server pepper, for one purpose
// and one credential. Two purposes, or two credentials, never share a value.
func (v *TokenValidator) deriveRefreshSecret(purpose string, kind BearerKind, tokenID string, input []byte) string {
	mac := hmac.New(sha256.New, v.hasher.pepper)
	mac.Write([]byte("leapmux-refresh-pair-v1"))
	mac.Write([]byte{0, byte(kind), 0})
	mac.Write([]byte(tokenID))
	mac.Write([]byte{0})
	mac.Write([]byte(purpose))
	mac.Write([]byte{0})
	mac.Write(input)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyBearerSecret confirms a bearer's secret matches a stored access,
// current-refresh, or previous-refresh hash, *without* rejecting already-
// revoked or already-expired rows.
// It is the primitive RFC 7009-style revocation needs: the revocation
// endpoint must reject callers who don't hold the secret (so a leaked
// token_id alone can't tear down a victim's session), but should still
// succeed idempotently when revoking a token that's already revoked /
// expired.
//
// On success returns the kind tag and the stored row id (with the kind
// char stripped, matching ValidateBearer). On parse failure, missing
// row, or secret mismatch returns ErrInvalidToken — never leaking
// which check failed, so the response can't be used to enumerate
// existing token_ids.
func (v *TokenValidator) VerifyBearerSecret(ctx context.Context, bearer string) (BearerKind, string, error) {
	kind, tokenID, secret, err := ParseBearer(bearer)
	if err != nil {
		return 0, "", ErrInvalidToken
	}
	id, hashes, lerr := v.lookupRowSecretHashes(ctx, kind, tokenID)
	if lerr != nil {
		if errors.Is(lerr, store.ErrNotFound) {
			return 0, "", ErrInvalidToken
		}
		return 0, "", lerr
	}
	presentedHash := v.HashSecret(secret)
	matched := false
	for _, hash := range hashes {
		if len(hash) > 0 && hmac.Equal(presentedHash, hash) {
			matched = true
		}
	}
	if !matched {
		return 0, "", ErrInvalidToken
	}
	return kind, id, nil
}

// lookupRowSecretHashes fetches every access/refresh secret that is entitled
// to revoke the bearer row, without applying revocation or expiry checks.
func (v *TokenValidator) lookupRowSecretHashes(ctx context.Context, kind BearerKind, tokenID string) (string, [][]byte, error) {
	switch kind {
	case BearerKindAPI:
		row, err := v.store.APITokens().GetByID(ctx, tokenID)
		if err != nil {
			return "", nil, err
		}
		return row.ID, [][]byte{row.SecretHash, row.RefreshHash, row.PreviousRefreshHash}, nil
	case BearerKindDelegation:
		row, err := v.store.DelegationTokens().GetByID(ctx, tokenID)
		if err != nil {
			return "", nil, err
		}
		return row.ID, [][]byte{row.SecretHash}, nil
	}
	return "", nil, ErrInvalidToken
}

// ValidateBearer resolves a "lmx_<kind><id>_<secret>" bearer into a
// UserInfo. The kind tag (one char immediately after the `lmx_`
// prefix) tells the validator which table holds the row, so this is
// always a single PK lookup rather than the older "try
// api_tokens, fall back to delegation_tokens" pattern.
//
// Request interceptors cache successful bearer validations. Revocation
// paths apply CredentialLifecycleEffects to invalidate every cached secret and
// terminate work authorized by the token row.
func (v *TokenValidator) ValidateBearer(ctx context.Context, bearer string) (*UserInfo, error) {
	kind, tokenID, secret, err := ParseBearer(bearer)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	loaded, err := v.loadBearer(ctx, kind, tokenID)
	if err != nil {
		return nil, err
	}
	user, err := v.validateRow(ctx, loaded.fields, secret)
	if err != nil {
		return nil, err
	}
	user.Credential = loaded.credential
	loaded.touch()
	return user, nil
}

type loadedBearer struct {
	fields     validateRowFields
	touch      func()
	credential CredentialIdentity
}

// apiTokenExpired reports whether a CLI credential expired at now, by either
// of the two deadlines that limit it. See loadBearer.
//
// A nil expiresAt means a credential that never expires on its own; the
// ceiling still applies to it. A zero createdAt means a row the caller did not
// load a creation instant for, and this function skips the ceiling rather than
// treating the row as "created at the epoch, therefore expired" -- failing closed on a mapping
// slip would refuse every live credential at once.
func apiTokenExpired(expiresAt *time.Time, createdAt, now time.Time) bool {
	deadline, finite := apiTokenDeadline(expiresAt, createdAt)
	return finite && IsExpired(now, deadline)
}

// apiTokenDeadline returns the earliest applicable expiry and whether a deadline
// exists. An explicitly stored zero expiry remains an expired credential.
func apiTokenDeadline(expiresAt *time.Time, createdAt time.Time) (time.Time, bool) {
	deadline := ptrconv.DerefTime(expiresAt)
	finite := expiresAt != nil
	if !createdAt.IsZero() {
		absolute := createdAt.Add(AbsoluteTokenLifetime)
		if !finite || absolute.Before(deadline) {
			deadline = absolute
			finite = true
		}
	}
	return deadline, finite
}

// loadBearer projects each persisted bearer type into explicit shared
// validation data plus its post-validation touch operation.
func (v *TokenValidator) loadBearer(ctx context.Context, kind BearerKind, tokenID string) (loadedBearer, error) {
	switch kind {
	case BearerKindAPI:
		api, err := v.store.APITokens().GetByID(ctx, tokenID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return loadedBearer{}, connect.NewError(connect.CodeUnauthenticated, ErrInvalidToken.Error()).WithCause(ErrInvalidToken)
			}
			return loadedBearer{}, connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
		}
		// The APP's own retirement, joined onto the row. A hub that died
		// part-way through a disconnect would otherwise leave a live
		// credential on an app nobody can see any more; this refuses it at the
		// next request rather than waiting for the cascade to be retried.
		//
		// It is carried as a FIELD and refused after the secret check in
		// validateRow, exactly like the row's own Revoked: answering it here,
		// before the secret verifies, let a caller holding only a victim's
		// non-secret token_id distinguish a live row on a retired app from a
		// missing one -- the probe validateRow's uniform ErrInvalidToken
		// exists to refuse.
		clientRevoked := api.ClientRevokedAt != nil
		// The stored grant, NARROWED at the moment the row is READ by BOTH
		// ceilings that govern it. A mint bug, a hand-edited row or a restored
		// backup therefore cannot produce an over-scoped credential that
		// authenticates, and neither can a registration whose owner has since
		// taken a permission back.
		//
		// An UNKNOWN scope token refuses the whole credential. Dropping it is
		// the failure that looks safe: a row holding two scopes whose second
		// became unknown would keep working as a narrower app, and nobody
		// would notice the vocabulary drifted.
		scopes, err := authscope.Parse(api.GrantedScopes)
		if err != nil {
			slog.WarnContext(ctx, "api token carries an unreadable grant",
				"token_id", api.ID, "err", err)
			return loadedBearer{}, connect.NewError(connect.CodeUnauthenticated, ErrInvalidToken.Error()).WithCause(ErrInvalidToken)
		}
		// The KIND's ceiling: a property of what kind of credential this is,
		// at every validation rather than of the stage that happened to mint it.
		scopes = scopes.NarrowTo(CeilingFor(BearerKindAPI))
		// The APP's ceiling: what its registration says it may ask for.
		//
		// Read HERE and not only at the consent, for the reason
		// ClientElevationAllowed is read here one line down -- the two are the
		// same rule over two columns. An owner who removes a permission from a
		// registration means the app should no longer have it, and a ceiling
		// applied only at the mint would make that edit a silent no-op for
		// every credential already issued: their only remedy would be to
		// disconnect the app entirely.
		//
		// It NARROWS and never widens, so putting a permission back does not
		// hand it to a credential whose owner never consented to it -- the
		// stored grant is still the other half of the intersection.
		//
		// An unreadable registration refuses the credential rather than
		// admitting it, on the same argument as the grant above: a ceiling
		// nobody can parse is not a ceiling.
		clientCeiling, err := authscope.Parse(api.ClientScopes)
		if err != nil {
			slog.WarnContext(ctx, "api token identifies an app whose registered scopes are unreadable",
				"token_id", api.ID, "client_id", api.ClientID, "err", err)
			return loadedBearer{}, connect.NewError(connect.CodeUnauthenticated, ErrInvalidToken.Error()).WithCause(ErrInvalidToken)
		}
		scopes = scopes.NarrowTo(clientCeiling)
		elevation := NewElevation(api.ElevationProvenAt, api.ElevationExpiresAt)
		if !api.ClientElevationAllowed {
			elevation = Elevation{}
		}
		deadline, finite := apiTokenDeadline(api.ExpiresAt, api.CreatedAt)
		return loadedBearer{
			fields: validateRowFields{
				Revoked: api.RevokedAt != nil,
				// ClientRevoked: the app's retirement, joined onto the row.
				// Refused beside Revoked below -- after the secret verifies --
				// so a wrong secret stays uniform across every row state.
				ClientRevoked: clientRevoked,
				// TWO deadlines, and the credential expires at whichever comes
				// first: its own expires_at, and the ceiling
				// AbsoluteTokenLifetime puts on created_at.
				//
				// The ceiling used to be arithmetic at the mint and the
				// rotation alone -- AccessWindowFor and RefreshWindowFor -- so
				// it held only for a credential whose windows those two
				// functions wrote. A mint path that wrote its own expiry, and
				// there is one on the admin surface, put a row past the
				// ceiling that nothing afterwards re-read. Reading it HERE
				// makes the ceiling a property of the credential at every
				// validation rather than of the stage that happens to compute a
				// window, so no present or future issuer can write past it.
				//
				// The arithmetic stays as well: the refresh stage must still
				// answer "this credential reached its maximum lifetime" and
				// revoke the row, which is a better answer than a silent
				// expiry.
				//
				// This is the API-token branch alone. AbsoluteTokenLifetime is
				// a rule about a CLI credential's consent, and a worker mints a
				// delegation token for one spawn.
				Expired:                finite && IsExpired(v.now(), deadline),
				SecretHash:             api.SecretHash,
				UserID:                 api.UserID,
				RowID:                  api.ID,
				CreatedAt:              api.CreatedAt,
				ExpiresAt:              deadline,
				AuthGeneration:         api.AuthGeneration,
				ClientPolicyGeneration: api.ClientPolicyGeneration,
				Scopes:                 scopes,
				// Through NewElevation, which refuses half a stored pair --
				// the same read the session path uses, so a repaired or
				// restored row cannot admit a restricted action on a factor
				// that was never proven.
				//
				// ZEROED when the app may not elevate. Reading the flag HERE,
				// at every validation, is what makes turning it off close a
				// live window on the next request rather than at the next
				// write -- the same argument apiTokenExpired makes for
				// AbsoluteTokenLifetime: read the ceiling at validation, so no
				// issuer, present or future, can write past it.
				Elevation: elevation,
			},
			touch:      func() { _ = v.store.APITokens().Touch(ctx, api.ID) },
			credential: APICredentialWithClientPolicy(tokenID, api.ClientID, api.ClientElevationAllowed),
		}, nil

	case BearerKindDelegation:
		del, err := v.store.DelegationTokens().GetByID(ctx, tokenID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return loadedBearer{}, connect.NewError(connect.CodeUnauthenticated, ErrInvalidToken.Error()).WithCause(ErrInvalidToken)
			}
			return loadedBearer{}, connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
		}
		if del.WorkerID == "" {
			// A delegation row must always carry the worker that minted it: it
			// is the one limit on where the token may be used
			// (DelegationWorkerScope). An empty one is a data-integrity slip
			// that would make DelegationCredential panic -- and this runs as the
			// singleflight leader, so the panic re-fires into every follower
			// collapsed onto the same bearer key. Treat the malformed row as an
			// invalid token (permanent, not a retryable 500) instead.
			return loadedBearer{}, connect.NewError(connect.CodeUnauthenticated, ErrInvalidToken.Error()).WithCause(ErrInvalidToken)
		}
		// The same read-time narrowing the api_tokens branch performs, and
		// here it carries the guarantee the deleted delegationAllowedProcedures
		// allowlist used to: a bearer minted for a process that reads untrusted
		// input can never administer the hub, whatever the row says.
		delScopes, err := authscope.Parse(del.GrantedScopes)
		if err != nil {
			slog.WarnContext(ctx, "delegation token carries an unreadable grant",
				"token_id", del.ID, "err", err)
			return loadedBearer{}, connect.NewError(connect.CodeUnauthenticated, ErrInvalidToken.Error()).WithCause(ErrInvalidToken)
		}
		return loadedBearer{
			fields: validateRowFields{
				Revoked:        del.RevokedAt != nil,
				Expired:        IsExpired(v.now(), del.ExpiresAt),
				SecretHash:     del.SecretHash,
				UserID:         del.UserID,
				RowID:          del.ID,
				CreatedAt:      del.CreatedAt,
				ExpiresAt:      del.ExpiresAt,
				AuthGeneration: del.AuthGeneration,
				Scopes:         delScopes.NarrowTo(CeilingFor(BearerKindDelegation)),
			},
			touch:      func() { _ = v.store.DelegationTokens().Touch(ctx, del.ID) },
			credential: DelegationCredential(tokenID, del.WorkerID),
		}, nil
	}

	// parseBearer rejects unknown kinds; this case is unreachable but
	// kept as defence-in-depth so a future kind addition surfaces here
	// instead of silently falling through.
	return loadedBearer{}, connect.NewError(connect.CodeUnauthenticated, ErrInvalidToken.Error()).WithCause(ErrInvalidToken)
}

// IsExpired treats expiry timestamps as exclusive upper limits: a credential
// is invalid at the recorded instant, not one clock tick afterward.
func IsExpired(now, expiresAt time.Time) bool {
	return !now.Before(expiresAt)
}

// validateRowFields is the union of fields ValidateBearer needs to
// classify a token row (whether it lives in api_tokens or
// delegation_tokens). loadBearer projects the per-table row into this
// shape so validateRow can stay table-agnostic.
type validateRowFields struct {
	Revoked bool
	// ClientRevoked reports the APP's retirement (api_tokens rows only). The
	// delegation branch leaves it false: a delegation bearer has no app.
	ClientRevoked bool
	Expired       bool
	SecretHash    []byte
	UserID        string
	RowID         string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	// Scopes is the credential's grant, already narrowed to its kind's
	// ceiling by loadBearer. The zero value reaches nothing, so a branch that
	// forgets to fill it denies rather than grants.
	Scopes                 authscope.ScopeSet
	AuthGeneration         int64
	ClientPolicyGeneration int64
	// Elevation is the api_tokens step-up window. A delegation row has no
	// such pair and leaves it zero, which is the answer ElevationDeadline
	// needs anyway: it refuses a delegation credential on the kind first.
	Elevation Elevation
}

// validateRow runs the shared secret-match/revoked/expired/load-user path.
//
// validateRow verifies the secret FIRST, before it surfaces any revoked or
// expired state.
// token_id is non-secret (returned in JSON to /oauth/token, /oauth/token,
// and the worker delegation-mint endpoint), so a caller who knows only a victim's
// token_id must not be able to probe its existence or lifecycle: a wrong secret
// yields a uniform ErrInvalidToken, indistinguishable from loadBearer's not-found
// path. This mirrors the sibling VerifyBearerSecret, which deliberately never
// leaks which check failed. A legitimate secret-holder still learns
// revoked/expired below -- revocation and expiry leave secret_hash intact, so the
// access secret keeps matching -- so refresh-on-expiry is unaffected.
func (v *TokenValidator) validateRow(ctx context.Context, f validateRowFields, secret string) (*UserInfo, error) {
	if !hmac.Equal(v.HashSecret(secret), f.SecretHash) {
		return nil, connect.NewError(connect.CodeUnauthenticated, ErrInvalidToken.Error()).WithCause(ErrInvalidToken)
	}
	if f.Revoked {
		return nil, connect.NewError(connect.CodeUnauthenticated, ErrTokenRevoked.Error()).WithCause(ErrTokenRevoked)
	}
	if f.ClientRevoked {
		return nil, connect.NewError(connect.CodeUnauthenticated, ErrTokenRevoked.Error()).WithCause(ErrTokenRevoked)
	}
	if f.Expired {
		return nil, connect.NewError(connect.CodeUnauthenticated, ErrTokenExpired.Error()).WithCause(ErrTokenExpired)
	}
	user, err := v.loadUser(ctx, f.UserID)
	if err != nil {
		return nil, err
	}
	if f.AuthGeneration < user.UserAuthGeneration {
		return nil, connect.NewError(connect.CodeUnauthenticated, ErrTokenRevoked.Error()).WithCause(ErrTokenRevoked)
	}
	user.AuthenticatedAt = f.CreatedAt.UTC()
	user.CredentialExpiresAt = DeadlineAt(f.ExpiresAt.UTC())
	user.Scopes = f.Scopes
	user.Elevation = f.Elevation
	user.ClientPolicyGeneration = f.ClientPolicyGeneration
	return user, nil
}

func (v *TokenValidator) loadUser(ctx context.Context, userID string) (*UserInfo, error) {
	u, err := v.store.Users().GetAuthIdentity(ctx, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.Errorf(connect.CodeUnauthenticated, "user not found")
		}
		cause := fmt.Errorf("query user: %w", err)
		return nil, connect.NewError(connect.CodeInternal, cause.Error()).WithCause(cause)
	}
	if u.DeletedAt != nil {
		return nil, connect.Errorf(connect.CodeUnauthenticated, "user deleted")
	}
	// A blank users.id fails closed in the same shape as the two rejections
	// above, rather than panicking: this runs per bearer validation, so corrupt
	// store data must deny the request, not crash the handler goroutine.
	id, ok := userid.New(u.ID)
	if !ok {
		return nil, connect.Errorf(connect.CodeUnauthenticated, "user not found")
	}
	return &UserInfo{
		ID:                 id,
		Username:           u.Username,
		IsAdmin:            u.IsAdmin,
		Email:              u.Email,
		EmailVerified:      u.EmailVerified,
		UserAuthGeneration: u.AuthGeneration,
	}, nil
}

// ValidateAPIRefresh validates a presented refresh token against an
// api_tokens row. It distinguishes retries within the grace window from
// reuse after that window, however many rotations ago the token was current.
// On detected reuse, it revokes the row and returns ErrRefreshReused.
//
// A token that carries the seal of this credential, and that is neither the
// current nor the previous one, is an older one. After an operator restores an
// old backup, it can also be a newer one. Both end the credential, and the client
// must ask for access again in either case.
//
// The seal costs one MAC, so a wrong secret stays cheap. That matters because this
// function runs before the client authenticates, and a token ID is not a secret.
//
// It returns the matched row and whether the previous refresh hash matched
// within the grace window. The caller derives and re-emits the rotated
// bearer pair for a grace-window retry. A current-refresh match lets the
// caller rotate the row. This function rejects delegation bearers because
// delegation tokens use a separate mint flow.
func (v *TokenValidator) ValidateAPIRefresh(ctx context.Context, refresh string) (row *store.APIToken, retry bool, err error) {
	kind, tokenID, secret, perr := ParseBearer(refresh)
	if perr != nil {
		return nil, false, perr
	}
	if kind != BearerKindAPI {
		return nil, false, ErrInvalidToken
	}
	row, err = v.store.APITokens().GetByID(ctx, tokenID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, false, ErrInvalidToken
		}
		return nil, false, err
	}
	hashed := v.HashSecret(secret)
	currentMatches := len(row.RefreshHash) > 0 && hmac.Equal(hashed, row.RefreshHash)
	previousMatches := len(row.PreviousRefreshHash) > 0 && hmac.Equal(hashed, row.PreviousRefreshHash)
	if !currentMatches && !previousMatches {
		// An OLDER token of this credential is proof that somebody copied it: the
		// client replaced it long ago.
		if row.RevokedAt == nil && len(row.RefreshHash) > 0 && v.issuedRefreshSecret(kind, row.ID, secret) {
			return nil, false, v.revokeReused(ctx, row.ID)
		}
		return nil, false, ErrInvalidToken
	}
	if row.RevokedAt != nil {
		return nil, false, ErrTokenRevoked
	}
	now := v.now()
	if currentMatches {
		if row.RefreshExpiresAt != nil && IsExpired(now, *row.RefreshExpiresAt) {
			return nil, false, ErrTokenExpired
		}
		if err := v.validateCredentialGeneration(ctx, row.UserID, row.AuthGeneration); err != nil {
			return nil, false, err
		}
		return row, false, nil
	}
	if previousMatches {
		// Within grace window: benign retry; outside: revoke.
		if row.PreviousRefreshExpiresAt != nil && !IsExpired(now, *row.PreviousRefreshExpiresAt) {
			if err := v.validateCredentialGeneration(ctx, row.UserID, row.AuthGeneration); err != nil {
				return nil, false, err
			}
			return row, true, nil
		}
		return nil, false, v.revokeReused(ctx, row.ID)
	}
	return nil, false, ErrInvalidToken
}

// revokeReused revokes the credential of a reused refresh token, and returns
// ErrRefreshReused.
func (v *TokenValidator) revokeReused(ctx context.Context, tokenID string) error {
	if _, err := v.store.APITokens().Revoke(ctx, tokenID); err != nil {
		return fmt.Errorf("revoke reused refresh token: %w", err)
	}
	return ErrRefreshReused
}

func (v *TokenValidator) validateCredentialGeneration(ctx context.Context, userID string, credentialGeneration int64) error {
	u, err := v.store.Users().GetAuthIdentity(ctx, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrTokenRevoked
		}
		return err
	}
	if u.DeletedAt != nil || credentialGeneration < u.AuthGeneration {
		return ErrTokenRevoked
	}
	return nil
}
