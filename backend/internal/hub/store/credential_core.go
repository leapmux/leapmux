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

// RunCredentialMutation keeps the credential row change and lifecycle event
// in one transaction. A nil event represents a compare-and-swap miss or an
// already-revoked credential and returns zero affected rows.
func RunCredentialMutation[C any](
	ctx context.Context,
	inTransaction func(context.Context, func(C) error) error,
	mutate func(context.Context, C) (*CredentialEvent, error),
	emit func(context.Context, C, CredentialEvent) error,
) (int64, error) {
	var affected int64
	err := inTransaction(ctx, func(conn C) error {
		// Reset first. RunInTransaction may run this callback more than once,
		// because a retryable conflict aborts an attempt and the store runs it
		// again. An attempt that set affected = 1 and then lost its commit must
		// not report that row to an attempt that changed nothing.
		affected = 0
		event, err := mutate(ctx, conn)
		if err != nil || event == nil {
			return err
		}
		if err := emit(ctx, conn, *event); err != nil {
			return err
		}
		affected = 1
		return nil
	})
	return affected, err
}

// RunCredentialMutationBatch keeps a multi-row credential or app-policy change
// and all resulting durable lifecycle events in one transaction. When mutate
// returns affected == 0, no events are emitted.
func RunCredentialMutationBatch[C any](
	ctx context.Context,
	inTransaction func(context.Context, func(C) error) error,
	mutate func(context.Context, C) (int64, []CredentialEvent, error),
	emit func(context.Context, C, CredentialEvent) error,
) (int64, error) {
	var affected int64
	err := inTransaction(ctx, func(conn C) error {
		affected = 0
		n, events, err := mutate(ctx, conn)
		if err != nil || n == 0 {
			return err
		}
		for _, event := range events {
			if err := emit(ctx, conn, event); err != nil {
				return err
			}
		}
		affected = n
		return nil
	})
	return affected, err
}

// OAuthClientScopeChangeNeedsTokens reports whether changing an OAuth client's
// registered scope ceiling from beforeScopes to afterScopes can alter any live
// API token's effective scopes. When false, store adapters skip reading
// api_tokens altogether.
func OAuthClientScopeChangeNeedsTokens(beforeScopes, afterScopes string) bool {
	if beforeScopes == afterScopes {
		return false
	}
	beforeSet, beforeErr := authscope.Parse(beforeScopes)
	if beforeErr != nil {
		// The old ceiling was unreadable, so bearer validation already refused
		// every token of this app and nothing could be cached or open.
		return false
	}
	afterSet, afterErr := authscope.Parse(afterScopes)
	if afterErr != nil {
		// Fail closed: revoke cached state and live channels for every token.
		return true
	}
	return beforeSet != afterSet
}

// OAuthClientScopeChangeEvents returns the per-token durable events to emit
// when an OAuth client's registered scope ceiling moves from beforeScopes to
// afterScopes.
//
// Tokens whose effective grant (granted narrowed by ceiling) did not change
// emit nothing. Tokens that lost any effective scope emit
// RevocationEventKindAPIToken (cache eviction, lease cancel, channel close).
// Tokens whose effective grant strictly widened emit
// RevocationEventKindAPITokenPolicy (cache-only invalidation).
func OAuthClientScopeChangeEvents(beforeScopes, afterScopes string, tokens []APITokenRef) []CredentialEvent {
	if beforeScopes == afterScopes || len(tokens) == 0 {
		return nil
	}
	beforeSet, beforeErr := authscope.Parse(beforeScopes)
	if beforeErr != nil {
		return nil
	}
	afterSet, afterErr := authscope.Parse(afterScopes)
	if afterErr != nil {
		events := make([]CredentialEvent, len(tokens))
		for i, tok := range tokens {
			events[i] = CredentialEvent{
				Kind:      RevocationEventKindAPIToken,
				SubjectID: tok.ID,
				UserID:    tok.UserID,
			}
		}
		return events
	}
	if beforeSet == afterSet {
		return nil
	}
	var events []CredentialEvent
	for _, tok := range tokens {
		granted, err := authscope.Parse(tok.GrantedScopes)
		if err != nil {
			// Unreadable token grants are already refused at validation.
			continue
		}
		beforeEff := granted.NarrowTo(beforeSet)
		afterEff := granted.NarrowTo(afterSet)
		if beforeEff == afterEff {
			continue
		}
		kind := RevocationEventKindAPITokenPolicy
		if !afterEff.Contains(beforeEff) {
			kind = RevocationEventKindAPIToken
		}
		events = append(events, CredentialEvent{
			Kind:      kind,
			SubjectID: tok.ID,
			UserID:    tok.UserID,
		})
	}
	return events
}
