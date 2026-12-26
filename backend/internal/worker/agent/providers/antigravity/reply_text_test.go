package antigravity

import (
	"encoding/json"
	"testing"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplyTextConformance(t *testing.T) {
	agenttest.RunReplyTextConformance(t, Registration())
}

func TestAntigravityReplyTextEdgeCases(t *testing.T) {
	provider := antigravityProvider{}
	for _, tc := range []struct {
		name     string
		original string
		wantText string
		wantOK   bool
	}{
		{
			name:     "interaction frame ignored even with planner step type",
			original: `{"name":"` + contracts.AntigravityFrameInteraction + `","type":"` + contracts.AntigravityStepTypePlannerResponse + `","plannerResponse":{"response":"ignored"}}`,
		},
		{
			name:     "turn end frame ignored even with planner step type",
			original: `{"name":"` + contracts.AntigravityFrameTurnEnd + `","type":"` + contracts.AntigravityStepTypePlannerResponse + `","plannerResponse":{"response":"ignored"}}`,
		},
		{
			name:     "non-string modifiedResponse and response",
			original: `{"type":"` + contracts.AntigravityStepTypePlannerResponse + `","plannerResponse":{"modifiedResponse":123,"response":{"nested":true}}}`,
		},
		{
			name:     "non-string modifiedResponse falls back to string response",
			original: `{"type":"` + contracts.AntigravityStepTypePlannerResponse + `","plannerResponse":{"modifiedResponse":["bad"],"response":"fallback text"}}`,
			wantText: "fallback text",
			wantOK:   true,
		},
		{
			name:     "malformed json",
			original: `{"type":`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := provider.ReplyText(agent.MessageContent{Original: []byte(tc.original)})
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantText, got)
		})
	}
}

func TestAntigravityReplyTextPreprocessedPlannerMarkdown(t *testing.T) {
	t.Parallel()
	provider := antigravityProvider{}
	makePlannerFrame := func(t *testing.T, planner map[string]any) []byte {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"type":            contracts.AntigravityStepTypePlannerResponse,
			"plannerResponse": planner,
		})
		require.NoError(t, err)
		return raw
	}

	for _, tc := range []struct {
		name     string
		planner  map[string]any
		wantText string
		wantOK   bool
	}{
		{
			name:    "goal-marker-only GOAL_COMPLETE returns empty",
			planner: map[string]any{"modifiedResponse": "<!-- GOAL_COMPLETE -->"},
		},
		{
			name:    "goal-marker-only GOAL_CANCELLED with padding returns empty",
			planner: map[string]any{"modifiedResponse": "  <!-- GOAL_CANCELLED -->  "},
		},
		{
			name: "modifiedResponse with only goal marker does not fall back to response",
			planner: map[string]any{
				"modifiedResponse": "<!-- GOAL_COMPLETE -->",
				"response":         "raw fallback",
			},
		},
		{
			name:     "rewrites plugin-card, credential-card, automation-card, links, and strips goal marker",
			planner:  map[string]any{"modifiedResponse": "<plugin-card catalog-id=\"antigravity-plugins-official/plugin/gdrive\"></plugin-card> <credential-card kind=\"env\" env-var=\"API_KEY\" /> <automation-card sidecar-id=\"nightly\" /> [row.ts](cci:7://file:///a/row.ts:1:0-1:0) [Researcher](conversation://51d620af-a7ad-4eeb-8103-a4f2760d3312)\n\n<!-- GOAL_COMPLETE -->"},
			wantText: "**Plugin:** `antigravity-plugins-official/plugin/gdrive` — install via Antigravity `/plugin`. **Credential:** `API_KEY` — add this environment secret via Antigravity `/credentials`. **Automation:** `nightly` — manage in the Antigravity Automations dashboard. [row.ts](file:///a/row.ts:1:0-1:0) Researcher (51d620af)",
			wantOK:   true,
		},
		{
			name:     "preserves valid UTF-8 on invalid percent-encoded agent-embed filename",
			planner:  map[string]any{"modifiedResponse": `<agent-embed src="file:///tmp/report%FF.html" />`},
			wantText: "Embedded view ([report%FF.html](file:///tmp/report%FF.html))",
			wantOK:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := provider.ReplyText(agent.MessageContent{Original: makePlannerFrame(t, tc.planner)})
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantText, got)
			assert.True(t, utf8.ValidString(got))
		})
	}
}
