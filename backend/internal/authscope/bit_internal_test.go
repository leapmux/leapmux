package authscope

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// The set is a 64-bit bitmask. A scope past the width used to shift silently
// to zero, which made the scope allow nothing everywhere with no failure;
// the guard makes the vocabulary's growth past the width a loud one instead.
func TestBitPanicsOutsideTheSetWidth(t *testing.T) {
	require.Panics(t, func() { bit(leapmuxv1.Scope(64)) })
	require.Panics(t, func() { bit(leapmuxv1.Scope(-1)) })
	assert.Equal(t, uint64(1)<<63, bit(leapmuxv1.Scope(63)), "the largest number that fits keeps its bit")
	for number := range leapmuxv1.Scope_name {
		assert.NotZero(t, bit(leapmuxv1.Scope(number)), "%s must keep its bit", leapmuxv1.Scope(number))
	}
}
