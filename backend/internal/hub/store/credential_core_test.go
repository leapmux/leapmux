package store

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunCredentialMutation(t *testing.T) {
	t.Parallel()

	t.Run("emits in transaction", func(t *testing.T) {
		inTransaction := false
		emitted := false
		n, err := RunCredentialMutation(context.Background(), func(_ context.Context, fn func(int) error) error {
			inTransaction = true
			defer func() { inTransaction = false }()
			return fn(1)
		}, func(context.Context, int) (*CredentialEvent, error) {
			return &CredentialEvent{SubjectID: "token", UserID: "user"}, nil
		}, func(_ context.Context, _ int, event CredentialEvent) error {
			assert.True(t, inTransaction)
			assert.Equal(t, "token", event.SubjectID)
			emitted = true
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)
		assert.True(t, emitted)
	})

	// The retry contract: the postgres and mysql dialects repeat the WHOLE
	// transaction when the backend aborts it, so this callback can run more
	// than once. A first attempt that wrote its row and then lost its commit
	// must not report that row through an attempt that changed nothing.
	t.Run("a failed retry reports no affected row", func(t *testing.T) {
		attempts := 0
		aborted := errors.New("conflict on the second attempt")
		n, err := RunCredentialMutation(context.Background(), func(_ context.Context, fn func(int) error) error {
			// Attempt one runs to the end and then loses its commit.
			attempts++
			if err := fn(1); err != nil {
				return err
			}
			// Attempt two fails before the mutation reports an event.
			attempts++
			return fn(1)
		}, func(context.Context, int) (*CredentialEvent, error) {
			if attempts > 1 {
				return nil, aborted
			}
			return &CredentialEvent{SubjectID: "token", UserID: "user"}, nil
		}, func(context.Context, int, CredentialEvent) error { return nil })
		require.ErrorIs(t, err, aborted)
		assert.Equal(t, 2, attempts, "the harness must have run the callback twice")
		assert.Zero(t, n, "a rolled-back attempt's row must not be reported")
	})

	t.Run("skips event on no-op", func(t *testing.T) {
		n, err := RunCredentialMutation(context.Background(), func(_ context.Context, fn func(int) error) error { return fn(1) },
			func(context.Context, int) (*CredentialEvent, error) { return nil, nil },
			func(context.Context, int, CredentialEvent) error { return errors.New("must not emit") })
		require.NoError(t, err)
		assert.Zero(t, n)
	})
}

func TestRunCredentialMutationBatch(t *testing.T) {
	t.Parallel()

	t.Run("emits and returns all events in transaction", func(t *testing.T) {
		var emitted []CredentialEvent
		want := []CredentialEvent{
			{Kind: RevocationEventKindAPIToken, SubjectID: "tok-1", UserID: "u-1"},
			{Kind: RevocationEventKindAPITokenPolicy, SubjectID: "tok-2", UserID: "u-2"},
		}
		n, got, err := RunCredentialMutationBatch(context.Background(),
			func(_ context.Context, fn func(int) error) error { return fn(1) },
			func(context.Context, int) (int64, []CredentialEvent, error) {
				return 2, want, nil
			},
			func(_ context.Context, _ int, events []CredentialEvent) error {
				emitted = append(emitted, events...)
				return nil
			})
		require.NoError(t, err)
		assert.EqualValues(t, 2, n)
		assert.Equal(t, want, emitted)
		assert.Equal(t, want, got)
	})

	t.Run("skips emit when zero rows affected", func(t *testing.T) {
		n, got, err := RunCredentialMutationBatch(context.Background(),
			func(_ context.Context, fn func(int) error) error { return fn(1) },
			func(context.Context, int) (int64, []CredentialEvent, error) {
				return 0, []CredentialEvent{{Kind: RevocationEventKindAPIToken, SubjectID: "tok-1", UserID: "u-1"}}, nil
			},
			func(context.Context, int, []CredentialEvent) error { return errors.New("must not emit") })
		require.NoError(t, err)
		assert.Zero(t, n)
		assert.Nil(t, got)
	})

	t.Run("skips emit when event slice is empty", func(t *testing.T) {
		n, got, err := RunCredentialMutationBatch(context.Background(),
			func(_ context.Context, fn func(int) error) error { return fn(1) },
			func(context.Context, int) (int64, []CredentialEvent, error) {
				return 1, nil, nil
			},
			func(context.Context, int, []CredentialEvent) error { return errors.New("must not emit") })
		require.NoError(t, err)
		assert.EqualValues(t, 1, n)
		assert.Nil(t, got)
	})

	t.Run("resets affected and events on failed retry", func(t *testing.T) {
		attempts := 0
		aborted := errors.New("retry conflict")
		n, got, err := RunCredentialMutationBatch(context.Background(),
			func(_ context.Context, fn func(int) error) error {
				attempts++
				if err := fn(1); err != nil {
					return err
				}
				attempts++
				return fn(1)
			},
			func(context.Context, int) (int64, []CredentialEvent, error) {
				if attempts > 1 {
					return 0, nil, aborted
				}
				return 3, []CredentialEvent{{Kind: RevocationEventKindAPIToken, SubjectID: "tok-1", UserID: "u-1"}}, nil
			},
			func(context.Context, int, []CredentialEvent) error { return nil })
		require.ErrorIs(t, err, aborted)
		assert.Zero(t, n)
		assert.Nil(t, got)
	})

	t.Run("propagates emit error and reports zero affected and nil events", func(t *testing.T) {
		emitErr := errors.New("emit failed")
		n, got, err := RunCredentialMutationBatch(context.Background(),
			func(_ context.Context, fn func(int) error) error { return fn(1) },
			func(context.Context, int) (int64, []CredentialEvent, error) {
				return 1, []CredentialEvent{{Kind: RevocationEventKindAPIToken, SubjectID: "tok-1", UserID: "u-1"}}, nil
			},
			func(context.Context, int, []CredentialEvent) error { return emitErr })
		require.ErrorIs(t, err, emitErr)
		assert.Zero(t, n)
		assert.Nil(t, got)
	})
}

func TestResolveOAuthClientScopeChangeEvents(t *testing.T) {
	t.Parallel()

	tokens := []OAuthClientScopeToken{
		{ID: "tok-read", UserID: "u-1", GrantedScopes: "workspace:read"},
		{ID: "tok-rw", UserID: "u-2", GrantedScopes: "workspace:read workspace:write"},
		{ID: "tok-bad", UserID: "u-3", GrantedScopes: "invented:scope"},
		{ID: "tok-unreadable", UserID: "u-4", ScopeUnreadable: true},
	}
	owners := []OAuthClientTokenOwner{
		{ID: "tok-read", UserID: "u-1"},
		{ID: "tok-rw", UserID: "u-2"},
		{ID: "tok-bad", UserID: "u-3"},
		{ID: "tok-unreadable", UserID: "u-4"},
	}
	forbidTokens := func() ([]OAuthClientScopeToken, error) {
		return nil, errors.New("loadTokens must not be called")
	}
	forbidOwners := func() ([]OAuthClientTokenOwner, error) {
		return nil, errors.New("loadOwners must not be called")
	}
	returnTokens := func() ([]OAuthClientScopeToken, error) { return tokens, nil }
	returnOwners := func() ([]OAuthClientTokenOwner, error) { return owners, nil }

	t.Run("skips token loading when scope ceiling is unchanged", func(t *testing.T) {
		events, err := ResolveOAuthClientScopeChangeEvents("workspace:read", nil, "workspace:read", 3, forbidTokens, forbidOwners)
		require.NoError(t, err)
		assert.Nil(t, events)

		events, err = ResolveOAuthClientScopeChangeEvents("workspace:read workspace:write", nil, "workspace:write workspace:read", 3, forbidTokens, forbidOwners)
		require.NoError(t, err)
		assert.Nil(t, events)
	})

	t.Run("narrowing emits generation-tagged events for lost scopes and unreadable tokens", func(t *testing.T) {
		// Narrowing affects tok-rw (lost workspace:write) and degrades tok-unreadable
		// fail-closed. tok-read is unaffected and tok-bad is skipped.
		events, err := ResolveOAuthClientScopeChangeEvents("workspace:read workspace:write", nil, "workspace:read", 5, returnTokens, forbidOwners)
		require.NoError(t, err)
		assert.Equal(t, []CredentialEvent{
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-rw", UserID: "u-2", PolicyGeneration: 5},
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-unreadable", UserID: "u-4", PolicyGeneration: 5},
		}, events)
	})

	t.Run("widening emits policy refresh for gained scopes and fails closed on unreadable tokens", func(t *testing.T) {
		events, err := ResolveOAuthClientScopeChangeEvents("workspace:read", nil, "workspace:read workspace:write", 6, returnTokens, forbidOwners)
		require.NoError(t, err)
		assert.Equal(t, []CredentialEvent{
			{Kind: RevocationEventKindAPITokenPolicy, SubjectID: "tok-rw", UserID: "u-2"},
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-unreadable", UserID: "u-4", PolicyGeneration: 6},
		}, events)
	})

	t.Run("unparseable old ceiling emits nothing without loading tokens", func(t *testing.T) {
		events, err := ResolveOAuthClientScopeChangeEvents("invented:old", nil, "workspace:read", 7, forbidTokens, forbidOwners)
		require.NoError(t, err)
		assert.Nil(t, events)
	})

	t.Run("undecryptable prior ceiling fails closed across all token owners", func(t *testing.T) {
		events, err := ResolveOAuthClientScopeChangeEvents("", errors.New("decrypt failed"), "workspace:read", 8, forbidTokens, returnOwners)
		require.NoError(t, err)
		assert.Equal(t, []CredentialEvent{
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-read", UserID: "u-1", PolicyGeneration: 8},
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-rw", UserID: "u-2", PolicyGeneration: 8},
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-bad", UserID: "u-3", PolicyGeneration: 8},
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-unreadable", UserID: "u-4", PolicyGeneration: 8},
		}, events)
	})

	t.Run("unparseable new ceiling fails closed across all token owners", func(t *testing.T) {
		events, err := ResolveOAuthClientScopeChangeEvents("workspace:read", nil, "invented:new", 9, forbidTokens, returnOwners)
		require.NoError(t, err)
		assert.Equal(t, []CredentialEvent{
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-read", UserID: "u-1", PolicyGeneration: 9},
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-rw", UserID: "u-2", PolicyGeneration: 9},
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-bad", UserID: "u-3", PolicyGeneration: 9},
			{Kind: RevocationEventKindAPITokenNarrowed, SubjectID: "tok-unreadable", UserID: "u-4", PolicyGeneration: 9},
		}, events)
	})

	t.Run("propagates loader errors", func(t *testing.T) {
		loadErr := errors.New("db failure")
		_, err := ResolveOAuthClientScopeChangeEvents("workspace:read workspace:write", nil, "workspace:read", 1,
			func() ([]OAuthClientScopeToken, error) { return nil, loadErr }, forbidOwners)
		require.ErrorIs(t, err, loadErr)

		_, err = ResolveOAuthClientScopeChangeEvents("", errors.New("decrypt failed"), "workspace:read", 1,
			forbidTokens, func() ([]OAuthClientTokenOwner, error) { return nil, loadErr })
		require.ErrorIs(t, err, loadErr)
	})
}
