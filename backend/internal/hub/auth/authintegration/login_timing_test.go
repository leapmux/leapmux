package authintegration_test

import (
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
)

// The time of a refused sign-in must not tell a stranger which usernames exist.
//
// The test compares the FASTEST of several attempts, which load on the machine can
// only slow down. Without the equal work, an unknown username answers about a
// hundred times sooner, so half is a wide margin.
func TestLogin_AnUnknownUsernameTakesTheTimeOfAWrongPassword(t *testing.T) {
	st := newTestStore(t)
	create := func(username, hash string, hasPassword bool) {
		require.NoError(t, st.Users().Create(t.Context(), store.CreateUserParams{
			ID: id.Generate(), Username: username, PasswordHash: hash, FirstCredentialExempt: hasPassword,
		}))
	}
	hash, err := password.Hash("correct-horse")
	require.NoError(t, err)
	create("alice", hash, true)
	create("passkey-only", password.PlaceholderHash, false)
	create("no-hash", password.PlaceholderHash, true)

	fastest := func(username string) time.Duration {
		best := time.Hour
		for range 5 {
			start := time.Now()
			_, _, err := auth.Login(t.Context(), st, hubtestutil.TestSecretHasher(), username, "wrong-password", time.Hour)
			best = min(best, time.Since(start))
			require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
			require.ErrorContains(t, err, "invalid credentials")
		}
		return best
	}
	known := fastest("alice")
	for _, username := range []string{"nobody", "passkey-only", "no-hash"} {
		assert.Greater(t, fastest(username), known/2, username)
	}
}
