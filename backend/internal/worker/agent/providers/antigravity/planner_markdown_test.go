package antigravity

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type antigravityPlannerMarkdownFixture struct {
	Cases []struct {
		Name     string `json:"name"`
		Input    string `json:"input"`
		Expected string `json:"expected"`
		Why      string `json:"why"`
	} `json:"cases"`
}

func TestAntigravityPlannerMarkdownConformance(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "antigravity_planner_markdown_conformance.json"))
	require.NoError(t, err)
	var fixture antigravityPlannerMarkdownFixture
	require.NoError(t, json.Unmarshal(raw, &fixture))
	require.NotEmpty(t, fixture.Cases)

	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.Expected, preprocessAntigravityPlannerMarkdown(tc.Input))
		})
	}
}
