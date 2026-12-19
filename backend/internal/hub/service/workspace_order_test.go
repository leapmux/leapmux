package service

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkspaceAppendRanksStayCompact(t *testing.T) {
	t.Parallel()

	// Every append must advance the order without retaining every earlier
	// workspace's six-letter tiebreaker in the next position.
	last := ""
	for i := range 500 {
		next := appendPositionAfter(last, strconv.Itoa(i))
		require.Greater(t, next, last)
		last = next
	}
	require.Less(t, len(last), 64)
}
