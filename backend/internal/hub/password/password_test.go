package password

import (
	"runtime"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHashProducesArgon2idFormat(t *testing.T) {
	hash, err := Hash("test-password")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(hash, "$argon2id$"), "hash should start with $argon2id$")
}

func TestVerifyCorrectPassword(t *testing.T) {
	hash, err := Hash("my-password")
	require.NoError(t, err)

	match, err := Verify(hash, "my-password")
	require.NoError(t, err)
	assert.True(t, match)
}

func TestVerifyWrongPassword(t *testing.T) {
	hash, err := Hash("correct-password")
	require.NoError(t, err)

	match, err := Verify(hash, "wrong-password")
	require.NoError(t, err)
	assert.False(t, match)
}

func TestDifferentSaltsProduceDifferentHashes(t *testing.T) {
	hash1, err := Hash("same-password")
	require.NoError(t, err)
	hash2, err := Hash("same-password")
	require.NoError(t, err)

	assert.NotEqual(t, hash1, hash2, "same password should produce different hashes due to different salts")
}

func TestVerifyMalformedHashReturnsError(t *testing.T) {
	_, err := Verify("not-a-valid-hash", "password")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid argon2id hash format")
}

func TestVerifyTruncatedArgon2idReturnsError(t *testing.T) {
	_, err := Verify("$argon2id$broken", "password")
	assert.Error(t, err)
}

func TestPlaceholderHashRejectedByVerify(t *testing.T) {
	_, err := Verify(PlaceholderHash, "any-password")
	assert.Error(t, err, "PlaceholderHash must not be accepted by Verify")
}

// parseHash must refuse each stored value that Argon2 cannot compute again. The last three
// have the correct format, but Argon2 panics on their values.
func TestParseHashRefusesAnUnreadableHash(t *testing.T) {
	for name, stored := range map[string]string{
		"the placeholder":      PlaceholderHash,
		"an empty string":      "",
		"too few parts":        "$argon2id$broken",
		"another algorithm":    "$argon2i$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2g",
		"an unreadable number": "$argon2id$v=x$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2g",
		"unknown parameters":   "$argon2id$v=19$m=x,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2g",
		"a broken salt":        "$argon2id$v=19$m=19456,t=2,p=1$!$aGFzaGhhc2g",
		"a broken key":         "$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$!",
		"an empty key":         "$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$",
		"zero iterations":      zeroIterationsHash,
		"zero parallel lanes":  "$argon2id$v=19$m=19456,t=2,p=0$c2FsdHNhbHRzYWx0$aGFzaGhhc2g",
	} {
		_, err := parseHash(stored)
		assert.Error(t, err, name)
	}
	_, err := parseHash("$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2g")
	assert.NoError(t, err, "the unaltered hash")
}

// zeroIterationsHash has the correct format, but no password can match it.
const zeroIterationsHash = "$argon2id$v=19$m=19456,t=0,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2g"

// Verify must do the work of one hash also when it cannot read the stored one. Without
// that, its speed tells a stranger which account has no password. The test counts the
// hashes by the memory that they allocate, because a time is not stable on a busy machine.
func TestVerifyDoesTheWorkOfOneHashForAnUnreadableHash(t *testing.T) {
	allocatedBy := func(f func()) float64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		f()
		runtime.ReadMemStats(&after)
		return float64(after.TotalAlloc - before.TotalAlloc)
	}
	oneHash := allocatedBy(func() {
		_, err := Hash("correct-horse")
		require.NoError(t, err)
	})
	require.Greater(t, oneHash, float64(8<<20), "a hash must allocate far more than the parsing")

	for _, stored := range []string{PlaceholderHash, zeroIterationsHash} {
		allocated := allocatedBy(func() {
			match, err := Verify(stored, "correct-horse")
			assert.Error(t, err, stored)
			assert.False(t, match, stored)
		})
		assert.InDelta(t, 1, allocated/oneHash, 0.1, "the number of hashes for %s", stored)
	}
}

// Each hash holds 19 MiB, so a burst of sign-ins must wait for a slot instead of
// allocating the memory of all of them at once.
func TestEachHashWaitsForASlot(t *testing.T) {
	stored, err := Hash("correct-horse")
	require.NoError(t, err)

	for name, hash := range map[string]func(){
		"Hash":                         func() { _, _ = Hash("correct-horse") },
		"Verify of a readable hash":    func() { _, _ = Verify(stored, "correct-horse") },
		"Verify of an unreadable hash": func() { _, _ = Verify(PlaceholderHash, "correct-horse") },
	} {
		t.Run(name, func(t *testing.T) {
			// The bubble can tell a goroutine that waits for a slot from one that works
			// only when the channel belongs to the bubble.
			synctest.Test(t, func(t *testing.T) {
				original := hashSlots
				defer func() { hashSlots = original }()
				hashSlots = make(chan struct{}, 2)
				hashSlots <- struct{}{}
				hashSlots <- struct{}{}

				finished := false
				go func() {
					hash()
					finished = true
				}()
				synctest.Wait()
				require.False(t, finished, "every slot is taken, so the hash must wait")

				<-hashSlots
				synctest.Wait()
				require.True(t, finished, "a free slot must let the hash run")
				assert.Len(t, hashSlots, 1, "a finished hash must free its slot")
			})
		})
	}
}
