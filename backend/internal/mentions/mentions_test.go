package mentions

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type conformanceFixture struct {
	Valid []struct {
		Name         string            `json:"name"`
		URI          string            `json:"uri"`
		CanonicalURI string            `json:"canonicalUri"`
		Kind         string            `json:"kind"`
		ID           string            `json:"id"`
		Params       map[string]string `json:"params"`
	} `json:"valid"`
	Invalid []struct {
		Name string `json:"name"`
		URI  string `json:"uri"`
	} `json:"invalid"`
	Labels []struct {
		Name     string `json:"name"`
		Raw      string `json:"raw"`
		Expected string `json:"expected"`
	} `json:"labels"`
}

func loadConformanceFixture(t *testing.T) conformanceFixture {
	t.Helper()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "mentions_conformance.json"))
	require.NoError(t, err)
	var fixture conformanceFixture
	require.NoError(t, json.Unmarshal(raw, &fixture))
	return fixture
}

func TestMentionsConformance(t *testing.T) {
	t.Parallel()
	fixture := loadConformanceFixture(t)

	for _, tc := range fixture.Valid {
		t.Run("valid/"+tc.Name, func(t *testing.T) {
			t.Parallel()
			parsed, err := Parse(tc.URI)
			require.NoError(t, err, "uri=%q", tc.URI)
			assert.Equal(t, tc.Kind, parsed.Kind)
			assert.Equal(t, tc.ID, parsed.ID)
			if len(tc.Params) == 0 {
				assert.Empty(t, parsed.Params)
			} else {
				assert.Equal(t, tc.Params, parsed.Params)
			}

			formatted, err := Format(parsed)
			require.NoError(t, err)
			wantCanonical := tc.CanonicalURI
			if wantCanonical == "" {
				wantCanonical = tc.URI
			}
			assert.Equal(t, wantCanonical, formatted)

			reparsed, err := Parse(formatted)
			require.NoError(t, err)
			assert.Equal(t, parsed, reparsed)
		})
	}

	for _, tc := range fixture.Invalid {
		t.Run("invalid/"+tc.Name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse(tc.URI)
			assert.Error(t, err, "expected error for invalid URI %q", tc.URI)
		})
	}

	for _, tc := range fixture.Labels {
		t.Run("label/"+tc.Name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.Expected, SanitizeLabel(tc.Raw))
		})
	}
}

func TestMentionsMaxLengths(t *testing.T) {
	t.Parallel()

	oversizedURI := "leapmux:file/" + strings.Repeat("a", contracts.MentionMaxURILength)
	_, err := Parse(oversizedURI)
	assert.Error(t, err)

	_, err = Format(Mention{Kind: "file", ID: strings.Repeat("a", contracts.MentionMaxURILength)})
	assert.Error(t, err)

	longLabel := strings.Repeat("x", contracts.MentionMaxLabelLength+20)
	sanitized := SanitizeLabel(longLabel)
	assert.Len(t, []rune(sanitized), contracts.MentionMaxLabelLength)
	assert.True(t, strings.HasSuffix(sanitized, "…"))
}
