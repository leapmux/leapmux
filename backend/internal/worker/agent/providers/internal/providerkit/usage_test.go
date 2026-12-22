package providerkit

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeCacheInclusiveInput(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int64(250), NormalizeCacheInclusiveInput(1000, 600, 150))
	assert.Equal(t, int64(0), NormalizeCacheInclusiveInput(500, 400, 200))
	assert.Equal(t, int64(0), NormalizeCacheInclusiveInput(0, 100, 0))
	assert.Equal(t, int64(0), NormalizeCacheInclusiveInput(-10, 5, 5))
	assert.Equal(t, int64(100), NormalizeCacheInclusiveInput(100, -50, -25))
}

func TestNormalizeReasoningInclusiveOutput(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int64(300), NormalizeReasoningInclusiveOutput(1000, 700))
	assert.Equal(t, int64(0), NormalizeReasoningInclusiveOutput(400, 900))
	assert.Equal(t, int64(0), NormalizeReasoningInclusiveOutput(0, 100))
	assert.Equal(t, int64(0), NormalizeReasoningInclusiveOutput(-5, 10))
	assert.Equal(t, int64(250), NormalizeReasoningInclusiveOutput(250, -30))
}

func TestHashEmailForIdentity(t *testing.T) {
	t.Parallel()

	assert.Empty(t, HashEmailForIdentity(""))
	assert.Empty(t, HashEmailForIdentity("   "))
	h1 := HashEmailForIdentity("Trustin@Company.com")
	h2 := HashEmailForIdentity("  trustin@company.com ")
	h3 := HashEmailForIdentity("other@company.com")
	assert.Equal(t, h1, h2)
	assert.NotEqual(t, h1, h3)
	assert.Len(t, h1, 16)
}

func TestRedactEmail(t *testing.T) {
	t.Parallel()

	assert.Empty(t, RedactEmail(""))
	assert.Empty(t, RedactEmail("   "))
	assert.Equal(t, "t***@company.com", RedactEmail("trustin@company.com"))
	assert.Equal(t, "A***@example.org", RedactEmail("  A@EXAMPLE.ORG  "))
	assert.Equal(t, "u***", RedactEmail("username-only"))
}

func TestFileGuardHash(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	initial := strings.Repeat("a", 5000)
	require.NoError(t, os.WriteFile(path, []byte(initial), 0o600))

	h1, err := FileGuardHash(path)
	require.NoError(t, err)
	assert.Len(t, h1, 64)

	// Appending past 4 KiB must keep the guard hash identical.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString("appended-tail\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	h2, err := FileGuardHash(path)
	require.NoError(t, err)
	assert.Equal(t, h1, h2)

	// Rewriting the first 4 KiB (truncation/rotation) must change the hash.
	require.NoError(t, os.WriteFile(path, []byte("rotated-header\n"), 0o600))
	h3, err := FileGuardHash(path)
	require.NoError(t, err)
	assert.NotEqual(t, h1, h3)

	_, err = FileGuardHash(filepath.Join(dir, "missing.jsonl"))
	require.Error(t, err)
}

func TestFileGuardHashPrefixAndNumericSafety(t *testing.T) {
	t.Parallel()

	// ALTITUDE-1: Hashing up to consumed offset prevents false resets when bytes
	// are appended after offset in files smaller than 4 KiB.
	dir := t.TempDir()
	path := filepath.Join(dir, "short.jsonl")
	line1 := "{\"turn\":1}\n"
	require.NoError(t, os.WriteFile(path, []byte(line1), 0o600))
	offset := int64(len(line1))
	h1, err := FileGuardHashPrefix(path, offset)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(path, []byte(line1+"{\"turn\":2}\n"), 0o600))
	fullHash, err := FileGuardHash(path)
	require.NoError(t, err)
	assert.True(t, FileGuardMatches(path, offset, h1, fullHash))

	// Modifying bytes before offset must mismatch.
	require.NoError(t, os.WriteFile(path, []byte("{\"turn\":9}\n{\"turn\":2}\n"), 0o600))
	fullHash2, err := FileGuardHash(path)
	require.NoError(t, err)
	assert.False(t, FileGuardMatches(path, offset, h1, fullHash2))

	// TRAPS-10 / DUPLICATION-4: FloatToMicros, SafeUtilization, UnixFloatToTime, UnixIntToTime.
	assert.Equal(t, int64(0), FloatToMicros(math.NaN()))
	assert.Equal(t, int64(0), FloatToMicros(math.Inf(1)))
	assert.Equal(t, int64(0), FloatToMicros(-5.0))
	assert.Equal(t, int64(math.MaxInt64), FloatToMicros(1e20))
	assert.Equal(t, int64(1_250_000), FloatToMicros(1.25))

	_, ok := SafeUtilization(1, 0)
	assert.False(t, ok)
	_, ok = SafeUtilization(math.Inf(1), 10)
	assert.False(t, ok)
	u, ok := SafeUtilization(3, 4)
	require.True(t, ok)
	assert.InDelta(t, 0.75, u, 1e-9)

	tsSec, ok := UnixFloatToTime(1700000000)
	require.True(t, ok)
	assert.Equal(t, time.Unix(1700000000, 0).UTC(), tsSec)
	tsMs, ok := UnixFloatToTime(1700000000123)
	require.True(t, ok)
	assert.Equal(t, time.UnixMilli(1700000000123).UTC(), tsMs)
	_, ok = UnixFloatToTime(1e30)
	assert.False(t, ok)
	_, ok = UnixIntToTime(0)
	assert.False(t, ok)
	tsIntMs, ok := UnixIntToTime(1700000000500)
	require.True(t, ok)
	assert.Equal(t, time.UnixMilli(1700000000500).UTC(), tsIntMs)
}
