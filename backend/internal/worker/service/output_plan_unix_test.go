//go:build unix

package service

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// The saved plan is in the working directory, where an agent can replace it. The Worker
// compares it while it holds the plan mutex of the agent, so a FIFO there must not hold it.
func TestASavedPlanThatIsAFIFOHoldsNothing(t *testing.T) {
	t.Parallel()
	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")
	content := []byte("# Rendering fixes\n\n- item\n")
	updatePlanHelper(t, h, "agent-1", "Rendering fixes", content)
	saved := planPath(workDir, "rendering-fixes.md")
	require.NoError(t, os.Remove(saved))

	var holds bool
	testutil.RequireNoFIFOWait(t, saved, func() {
		holds = holdsPlan(saved, string(content))
		updatePlanHelper(t, h, "agent-1", "Rendering fixes", content)
	})
	assert.False(t, holds)
	row, err := queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	info, err := os.Lstat(row.PlanFilePath)
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular(), "the Worker writes the plan again as a regular file")
	got, err := os.ReadFile(row.PlanFilePath)
	require.NoError(t, err)
	assert.Equal(t, string(content), string(got))
}
