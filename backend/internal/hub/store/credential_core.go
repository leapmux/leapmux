package store

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
)

// CredentialEvent is the dialect-neutral result of a credential mutation.
// SQL adapters normalize generated row types before the shared transaction
// core emits the matching durable lifecycle event.
type CredentialEvent struct {
	// Kind is the durable revocation-event kind the mutation emits.
	Kind      leapmuxv1.RevocationEventKind
	SubjectID string
	UserID    string
	// UserAuthGeneration carries the committed user credential epoch for
	// user-wide (user_tokens) events; it is zero for per-credential events.
	UserAuthGeneration int64
	// PolicyGeneration carries the committed OAuth client policy generation for
	// api_token_narrowed events; it is zero for all other event kinds.
	PolicyGeneration int64
}

// UserInfoEvent builds the durable event that tells every hub to re-read a
// user WITHOUT signing them out. A session elevation grants and drops one.
//
// It lives beside RunCredentialMutation because the shape is an invariant
// rather than four fields a caller fills in: a user_info event's subject IS
// the user, so SubjectID and UserID are the same value, and it carries no
// auth generation. Six dialect call sites retyped that literal, across three
// stores whose Postgres and MySQL suites run only with Docker -- which is
// exactly where a per-dialect typo stays invisible.
func UserInfoEvent(userID string) *CredentialEvent {
	return &CredentialEvent{
		Kind:      RevocationEventKindUserInfo,
		SubjectID: userID,
		UserID:    userID,
	}
}

// UserTokensEvent builds the durable generation-bearing user_tokens event that
// fences every credential of userID minted before authGeneration.
func UserTokensEvent(userID string, authGeneration int64) *CredentialEvent {
	return &CredentialEvent{
		Kind:               RevocationEventKindUserTokens,
		SubjectID:          userID,
		UserID:             userID,
		UserAuthGeneration: authGeneration,
	}
}

// RunRecoveryMutation keeps a recovery-completion row update and its durable
// user_tokens revocation event in one transaction, returning the committed
// RecoveryRevocation.
func RunRecoveryMutation[C any](
	ctx context.Context,
	inTransaction func(context.Context, func(C) error) error,
	mutate func(context.Context, C) (userID string, authGeneration int64, err error),
	emit func(context.Context, C, CredentialEvent) error,
) (*RecoveryRevocation, error) {
	var out *RecoveryRevocation
	err := inTransaction(ctx, func(conn C) error {
		out = nil
		userID, authGen, err := mutate(ctx, conn)
		if err != nil {
			return err
		}
		if err := emit(ctx, conn, *UserTokensEvent(userID, authGen)); err != nil {
			return err
		}
		out = &RecoveryRevocation{AuthGeneration: authGen}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RunCredentialMutation keeps the credential row change and lifecycle event
// in one transaction. A nil event represents a compare-and-swap miss or an
// already-revoked credential and returns zero affected rows.
func RunCredentialMutation[C any](
	ctx context.Context,
	inTransaction func(context.Context, func(C) error) error,
	mutate func(context.Context, C) (*CredentialEvent, error),
	emit func(context.Context, C, CredentialEvent) error,
) (int64, error) {
	affected, _, err := RunCredentialMutationBatch(ctx, inTransaction,
		func(ctx context.Context, conn C) (int64, []CredentialEvent, error) {
			event, err := mutate(ctx, conn)
			if err != nil || event == nil {
				return 0, nil, err
			}
			return 1, []CredentialEvent{*event}, nil
		},
		func(ctx context.Context, conn C, events []CredentialEvent) error {
			return emit(ctx, conn, events[0])
		},
	)
	return affected, err
}

// RunCredentialMutationBatch keeps a multi-row credential or app-policy change
// and all resulting durable lifecycle events in one transaction, returning the
// committed row count and emitted events so callers can drive in-process
// teardown without re-scanning or re-decrypting credentials. When mutate
// returns affected == 0, no events are emitted or returned.
func RunCredentialMutationBatch[C any](
	ctx context.Context,
	inTransaction func(context.Context, func(C) error) error,
	mutate func(context.Context, C) (int64, []CredentialEvent, error),
	emit func(context.Context, C, []CredentialEvent) error,
) (int64, []CredentialEvent, error) {
	var (
		affected int64
		emitted  []CredentialEvent
	)
	err := inTransaction(ctx, func(conn C) error {
		// Reset first. RunInTransaction may run this callback more than once,
		// because a retryable conflict aborts an attempt and the store runs it
		// again. An attempt that set affected > 0 and then lost its commit must
		// not report those rows or events through an attempt that changed nothing.
		affected = 0
		emitted = nil
		n, events, err := mutate(ctx, conn)
		if err != nil || n == 0 {
			return err
		}
		if len(events) > 0 {
			if err := emit(ctx, conn, events); err != nil {
				return err
			}
		}
		affected = n
		emitted = events
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return affected, emitted, nil
}

// OAuthClientTokenOwner identifies a live API token row without its encrypted
// scope payload.
type OAuthClientTokenOwner struct {
	ID     string
	UserID string
}

// OAuthClientScopeToken carries one live API token row for scope-ceiling diff
// computation. ScopeUnreadable marks a row whose granted_scopes ciphertext
// failed decryption; ResolveOAuthClientScopeChangeEvents degrades it
// fail-closed instead of aborting the app update.
type OAuthClientScopeToken struct {
	ID              string
	UserID          string
	GrantedScopes   string
	ScopeUnreadable bool
}

// OAuthClientTokenEvents maps a list of live token owners to uniform durable
// events of the given kind and policyGeneration.
func OAuthClientTokenEvents(
	kind leapmuxv1.RevocationEventKind,
	owners []OAuthClientTokenOwner,
	policyGeneration int64,
) []CredentialEvent {
	if len(owners) == 0 {
		return nil
	}
	events := make([]CredentialEvent, len(owners))
	for i, owner := range owners {
		events[i] = CredentialEvent{
			Kind:             kind,
			SubjectID:        owner.ID,
			UserID:           owner.UserID,
			PolicyGeneration: policyGeneration,
		}
	}
	return events
}

// ResolveOAuthClientScopeChangeEvents computes the per-token durable events to
// emit when an OAuth client's registered scope ceiling moves from beforeScopes
// to afterScopes at policyGeneration. Token rows are loaded lazily only when
// the ceiling change can affect live grants.
//
// When beforeDecryptErr is non-nil or afterScopes fails parsing, the helper
// degrades fail-closed by calling loadOwners (avoiding per-token scope
// decryption) and emitting RevocationEventKindAPITokenNarrowed for every live
// token at policyGeneration. When a specific token's granted_scopes failed
// decryption (ScopeUnreadable), that token alone degrades fail-closed with
// RevocationEventKindAPITokenNarrowed so one corrupted row cannot block
// narrowing the app ceiling.
func ResolveOAuthClientScopeChangeEvents(
	beforeScopes string,
	beforeDecryptErr error,
	afterScopes string,
	policyGeneration int64,
	loadTokens func() ([]OAuthClientScopeToken, error),
	loadOwners func() ([]OAuthClientTokenOwner, error),
) ([]CredentialEvent, error) {
	if beforeDecryptErr != nil {
		owners, err := loadOwners()
		if err != nil {
			return nil, err
		}
		return OAuthClientTokenEvents(RevocationEventKindAPITokenNarrowed, owners, policyGeneration), nil
	}
	if beforeScopes == afterScopes {
		return nil, nil
	}
	beforeSet, beforeErr := authscope.Parse(beforeScopes)
	if beforeErr != nil {
		// The old ceiling decrypted cleanly but was unparseable, so bearer
		// validation already refused every token of this app and nothing could
		// be cached or open.
		return nil, nil
	}
	afterSet, afterErr := authscope.Parse(afterScopes)
	if afterErr != nil {
		// Fail closed: tear down pre-update cached state and channels for every
		// live token at policyGeneration.
		owners, err := loadOwners()
		if err != nil {
			return nil, err
		}
		return OAuthClientTokenEvents(RevocationEventKindAPITokenNarrowed, owners, policyGeneration), nil
	}
	if beforeSet == afterSet {
		return nil, nil
	}
	tokens, err := loadTokens()
	if err != nil {
		return nil, err
	}
	var events []CredentialEvent
	for _, tok := range tokens {
		if tok.ScopeUnreadable {
			events = append(events, CredentialEvent{
				Kind:             RevocationEventKindAPITokenNarrowed,
				SubjectID:        tok.ID,
				UserID:           tok.UserID,
				PolicyGeneration: policyGeneration,
			})
			continue
		}
		granted, err := authscope.Parse(tok.GrantedScopes)
		if err != nil {
			// Unparseable plaintext grants are already refused at validation.
			continue
		}
		beforeEff := granted.NarrowTo(beforeSet)
		afterEff := granted.NarrowTo(afterSet)
		if beforeEff == afterEff {
			continue
		}
		if !afterEff.Contains(beforeEff) {
			events = append(events, CredentialEvent{
				Kind:             RevocationEventKindAPITokenNarrowed,
				SubjectID:        tok.ID,
				UserID:           tok.UserID,
				PolicyGeneration: policyGeneration,
			})
		} else {
			events = append(events, CredentialEvent{
				Kind:      RevocationEventKindAPITokenPolicy,
				SubjectID: tok.ID,
				UserID:    tok.UserID,
			})
		}
	}
	return events, nil
}
