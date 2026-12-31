package agenttest

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

type searchTextExpectedPart struct {
	Field     string `json:"field"`
	Text      string `json:"text"`
	ToolKind  string `json:"tool_kind,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type searchTextCase struct {
	Name           string                   `json:"name"`
	Provider       string                   `json:"provider"`
	Source         string                   `json:"source,omitempty"`
	Content        json.RawMessage          `json:"content"`
	Supplemental   json.RawMessage          `json:"supplemental,omitempty"`
	AgentSessionID string                   `json:"agent_session_id,omitempty"`
	AssembledKind  string                   `json:"assembled_kind,omitempty"`
	Parts          []searchTextExpectedPart `json:"parts"`
}

func loadSearchTextConformance(t *testing.T) []searchTextCase {
	t.Helper()
	data, err := os.ReadFile(testutil.RepoPath(t, "testdata", "search_text_conformance.json"))
	require.NoError(t, err)
	var fixture struct {
		Cases []searchTextCase `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Cases)
	for _, tc := range fixture.Cases {
		_, known := leapmuxv1.AgentProvider_value[tc.Provider]
		require.Truef(t, known, "case %q states unknown provider %q", tc.Name, tc.Provider)
	}
	return fixture.Cases
}

// RunSearchTextConformance replays registration's provider cases from
// testdata/search_text_conformance.json through agent.SearchText.
func RunSearchTextConformance(t *testing.T, registration agent.Registration) {
	t.Helper()
	var withParts, withoutParts int
	for _, tc := range loadSearchTextConformance(t) {
		if tc.Provider != registration.Provider.String() {
			continue
		}
		if len(tc.Parts) > 0 {
			withParts++
		} else {
			withoutParts++
		}
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			kind, _ := agent.MessageMetadata(agent.MessageContent{Original: tc.Content})
			assert.Equal(t, assembledKindToken(tc.AssembledKind), kind,
				"the case states the assembled kind that the Worker stores for its content")
			content, err := agent.DecodeMessageSupplement(tc.Content, tc.Supplemental)
			require.NoError(t, err)
			content.AgentSessionID = tc.AgentSessionID
			source := messageSourceToken(tc.Source)
			got := agent.SearchText(registration.Plugin, content, source)
			actual := make([]searchTextExpectedPart, 0, len(got))
			for _, part := range got {
				actual = append(actual, searchTextExpectedPart{
					Field:     part.Field,
					Text:      part.Text,
					ToolKind:  part.ToolKind,
					Truncated: part.Truncated,
				})
			}
			expected := tc.Parts
			if expected == nil {
				expected = []searchTextExpectedPart{}
			}
			assert.Equal(t, expected, actual)
		})
	}
	assert.Positivef(t, withParts, "testdata/search_text_conformance.json has no positive case for %v", registration.Provider)
	assert.Positivef(t, withoutParts, "testdata/search_text_conformance.json has no negative case for %v", registration.Provider)
}

func messageSourceToken(token string) leapmuxv1.MessageSource {
	switch token {
	case "", "agent":
		return leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
	case "user":
		return leapmuxv1.MessageSource_MESSAGE_SOURCE_USER
	case "leapmux":
		return leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX
	default:
		panic("unknown message source " + token)
	}
}
