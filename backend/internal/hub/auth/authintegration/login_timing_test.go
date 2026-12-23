package authintegration_test

import (
	"runtime"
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

// allocatedBy returns how many bytes f allocated. The test that calls it must not run in
// parallel with another one.
func allocatedBy(f func()) float64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return float64(after.TotalAlloc - before.TotalAlloc)
}

// The time of a refused sign-in must not tell a stranger which usernames exist.
//
// The password hash takes almost all of that time, so each refused sign-in must run
// exactly one. The test counts the hashes by the memory that they allocate, tens of
// megabytes each. A comparison of the times themselves fails on a busy machine.
func TestLogin_AnUnknownUsernameTakesTheTimeOfAWrongPassword(t *testing.T) {
	st := newTestStore(t)
	create := func(username, hash string, hasPassword bool) {
		require.NoError(t, st.Users().Create(t.Context(), store.CreateUserParams{
			ID: id.Generate(), Username: username, PasswordHash: hash, FirstCredentialExempt: hasPassword,
		}))
	}
	var hash string
	oneHash := allocatedBy(func() {
		var err error
		hash, err = password.Hash("correct-horse")
		require.NoError(t, err)
	})
	require.Greater(t, oneHash, float64(8<<20), "a hash must allocate far more than the rest of a sign-in")
	create("alice", hash, true)
	create("passkey-only", password.PlaceholderHash, false)
	create("no-hash", password.PlaceholderHash, true)

	refused := func(st store.Store, username, enteredPassword string) {
		allocated := allocatedBy(func() {
			_, _, err := auth.Login(t.Context(), st, hubtestutil.TestSecretHasher(), username, enteredPassword, time.Hour)
			require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
			require.ErrorContains(t, err, "invalid credentials")
		})
		assert.InDelta(t, 1, allocated/oneHash, 0.2, "the number of hashes for %s", username)
	}
	for _, username := range []string{"alice", "nobody", "passkey-only", "no-hash"} {
		refused(st, username, "wrong-password")
	}
	// The store never writes such a row. A sign-in to it is refused also with the correct
	// password.
	blankID := blankIDUserStore{Store: st, users: blankIDUsers{UserStore: st.Users(), row: &store.User{
		Username: "blank-id", PasswordHash: hash, FirstCredentialExempt: true,
	}}}
	refused(blankID, "blank-id", "correct-horse")
}
