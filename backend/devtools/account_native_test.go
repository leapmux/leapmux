//go:build !setup_e2e

package devtools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The account of the developer who runs the tests is out of reach for every
// test: a Worker that a test starts refreshes the skills and the shell files
// of its account.
func TestATestBinaryHasNoNativeAccount(t *testing.T) {
	t.Parallel()
	account, err := nativeAccount(t.Context())
	require.ErrorIs(t, err, errNativeAccountInTest)
	assert.Empty(t, account)

	_, err = New(Config{}).resolveAccount(t.Context())
	require.ErrorIs(t, err, errNativeAccountInTest, "a host without an explicit account must not fall back to the real one")
}
