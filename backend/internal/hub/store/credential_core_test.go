package store

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunCredentialMutation(t *testing.T) {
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
	t.Run("emits all events in transaction", func(t *testing.T) {
		var emitted []CredentialEvent
		n, err := RunCredentialMutationBatch(context.Background(),
			func(_ context.Context, fn func(int) error) error { return fn(1) },
			func(context.Context, int) (int64, []CredentialEvent, error) {
				return 2, []CredentialEvent{
					{Kind: RevocationEventKindAPIToken, SubjectID: "tok-1", UserID: "u-1"},
					{Kind: RevocationEventKindAPITokenPolicy, SubjectID: "tok-2", UserID: "u-2"},
				}, nil
			},
			func(_ context.Context, _ int, event CredentialEvent) error {
				emitted = append(emitted, event)
				return nil
			})
		require.NoError(t, err)
		assert.EqualValues(t, 2, n)
		assert.Len(t, emitted, 2)
	})

	t.Run("skips emit when zero rows affected", func(t *testing.T) {
		n, err := RunCredentialMutationBatch(context.Background(),
			func(_ context.Context, fn func(int) error) error { return fn(1) },
			func(context.Context, int) (int64, []CredentialEvent, error) {
				return 0, []CredentialEvent{{Kind: RevocationEventKindAPIToken, SubjectID: "tok-1", UserID: "u-1"}}, nil
			},
			func(context.Context, int, CredentialEvent) error { return errors.New("must not emit") })
		require.NoError(t, err)
		assert.Zero(t, n)
	})

	t.Run("resets affected on failed retry", func(t *testing.T) {
		attempts := 0
		aborted := errors.New("retry conflict")
		n, err := RunCredentialMutationBatch(context.Background(),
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
			func(context.Context, int, CredentialEvent) error { return nil })
		require.ErrorIs(t, err, aborted)
		assert.Zero(t, n)
	})

	t.Run("propagates emit error and reports zero affected", func(t *testing.T) {
		emitErr := errors.New("emit failed")
		n, err := RunCredentialMutationBatch(context.Background(),
			func(_ context.Context, fn func(int) error) error { return fn(1) },
			func(context.Context, int) (int64, []CredentialEvent, error) {
				return 1, []CredentialEvent{{Kind: RevocationEventKindAPIToken, SubjectID: "tok-1", UserID: "u-1"}}, nil
			},
			func(context.Context, int, CredentialEvent) error { return emitErr })
		require.ErrorIs(t, err, emitErr)
		assert.Zero(t, n)
	})
}

func TestOAuthClientScopeChangeEvents(t *testing.T) {
	tokens := []APITokenRef{
		{ID: "tok-read", UserID: "u-1", GrantedScopes: "workspace:read"},
		{ID: "tok-rw", UserID: "u-2", GrantedScopes: "workspace:read workspace:write"},
		{ID: "tok-bad", UserID: "u-3", GrantedScopes: "invented:scope"},
	}

	assert.False(t, OAuthClientScopeChangeNeedsTokens("workspace:read", "workspace:read"))
	assert.False(t, OAuthClientScopeChangeNeedsTokens("workspace:read workspace:write", "workspace:write workspace:read"))
	assert.False(t, OAuthClientScopeChangeNeedsTokens("invented:old", "workspace:read"))
	assert.True(t, OAuthClientScopeChangeNeedsTokens("workspace:read", "invented:new"))
	assert.True(t, OAuthClientScopeChangeNeedsTokens("workspace:read workspace:write", "workspace:read"))

	// Narrowing: only tok-rw lost workspace:write; tok-read is unaffected; tok-bad is skipped.
	narrowed := OAuthClientScopeChangeEvents("workspace:read workspace:write", "workspace:read", tokens)
	assert.Equal(t, []CredentialEvent{
		{Kind: RevocationEventKindAPIToken, SubjectID: "tok-rw", UserID: "u-2"},
	}, narrowed)

	// Widening: only tok-rw gains workspace:write; tok-read stays workspace:read.
	widened := OAuthClientScopeChangeEvents("workspace:read", "workspace:read workspace:write", tokens)
	assert.Equal(t, []CredentialEvent{
		{Kind: RevocationEventKindAPITokenPolicy, SubjectID: "tok-rw", UserID: "u-2"},
	}, widened)

	// Unreadable old ceiling emits nothing.
	assert.Nil(t, OAuthClientScopeChangeEvents("invented:old", "workspace:read", tokens))

	// Unreadable new ceiling fails closed across every token.
	failClosed := OAuthClientScopeChangeEvents("workspace:read", "invented:new", tokens)
	assert.Equal(t, []CredentialEvent{
		{Kind: RevocationEventKindAPIToken, SubjectID: "tok-read", UserID: "u-1"},
		{Kind: RevocationEventKindAPIToken, SubjectID: "tok-rw", UserID: "u-2"},
		{Kind: RevocationEventKindAPIToken, SubjectID: "tok-bad", UserID: "u-3"},
	}, failClosed)
}
