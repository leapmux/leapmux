package providerkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestSavePlanStoresTheWholePlanWithItsTitle(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	plan := "# Plan: Ship it\n\n1. Build. \n"
	SavePlan(sink, plan)
	require.Equal(t, 1, sink.PlanUpdateCount())
	saved := sink.LastPlanUpdate()
	content, err := msgcodec.Decompress(saved.Content, saved.Compression)
	require.NoError(t, err)
	assert.Equal(t, plan, string(content))
	assert.Equal(t, "Ship it", saved.Title)
}

func TestSavePlanSavesNoBlankPlan(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	for _, plan := range []string{"", " \n\t"} {
		SavePlan(sink, plan)
	}
	assert.Zero(t, sink.PlanUpdateCount())
}

func TestReadPlanFileLimitsItsLength(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "plan.md")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("a", PlanReadLimit)), 0o600))
	plan, err := ReadPlanFile(path)
	require.NoError(t, err)
	assert.Len(t, plan, PlanReadLimit)
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("a", PlanReadLimit+1)), 0o600))
	_, err = ReadPlanFile(path)
	assert.ErrorIs(t, err, regularfile.ErrTooLarge)
}

func TestReadPlanFileRefusesWhatIsNoPlanFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, path := range map[string]string{"no path": "", "a relative path": "plan.md", "a missing file": filepath.Join(dir, "none.md"), "a directory": dir} {
		_, err := ReadPlanFile(path)
		assert.Error(t, err, name)
	}
}
