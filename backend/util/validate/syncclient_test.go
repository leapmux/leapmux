package validate

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSyncClientMeta(t *testing.T) {
	t.Parallel()

	require.NoError(t, SyncClientMeta("", 0))
	require.NoError(t, SyncClientMeta("tab-1:prefs", 42))
	require.NoError(t, SyncClientMeta(strings.Repeat("a", MaxSyncClientIDBytes), math.MaxInt64))

	require.Error(t, SyncClientMeta(strings.Repeat("a", MaxSyncClientIDBytes+1), 1))
	require.Error(t, SyncClientMeta("bad\x00id", 1))
	require.Error(t, SyncClientMeta(string([]byte{0xff, 0xfe}), 1))
	require.Error(t, SyncClientMeta("tab-1:prefs", math.MaxInt64+1))
}
