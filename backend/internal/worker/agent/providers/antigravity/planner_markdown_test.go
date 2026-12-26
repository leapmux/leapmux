package antigravity

import (
	"encoding/json"
	"os"
	"strings"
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

func TestAntigravityPlannerMarkdownScaleUnclosedBackticksAndManyConversationLinks(t *testing.T) {
	t.Parallel()
	var backticks strings.Builder
	for i := 1; i <= 80; i++ {
		backticks.WriteString(strings.Repeat("`", i))
		backticks.WriteByte(' ')
	}
	backticks.WriteString(`<plugin-card catalog-id="gdrive" />`)
	gotBackticks := preprocessAntigravityPlannerMarkdown(backticks.String())
	assert.True(t, strings.HasSuffix(gotBackticks, "**Plugin:** `gdrive` — sign in via Antigravity `/plugin`."))

	var links strings.Builder
	var wantLinks strings.Builder
	for range 120 {
		links.WriteString("See [Peer](conversation://51d620af-a7ad-4eeb-8103-a4f2760d3312). ")
		wantLinks.WriteString("See Peer (51d620af). ")
	}
	assert.Equal(t, wantLinks.String(), preprocessAntigravityPlannerMarkdown(links.String()))
}
