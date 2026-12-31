package query_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/search/query"
)

type queryConformanceCase struct {
	Name          string         `json:"name"`
	Input         string         `json:"input"`
	Filters       []query.Filter `json:"filters"`
	Expr          *query.Node    `json:"expr"`
	PositiveTerms []string       `json:"positive_terms"`
	HasPositive   bool           `json:"has_positive"`
	ExpectError   bool           `json:"expect_error,omitempty"`
}

func TestParse_Conformance(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(testutil.RepoPath(t, "testdata", "search_query_conformance.json"))
	require.NoError(t, err)
	var fixture struct {
		Cases []queryConformanceCase `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Cases)

	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			got := query.Parse(tc.Input)
			if tc.ExpectError {
				assert.NotEmpty(t, got.Error)
				return
			}
			assert.Empty(t, got.Error)
			wantFilters := tc.Filters
			if wantFilters == nil {
				wantFilters = []query.Filter{}
			}
			assert.Equal(t, wantFilters, got.Filters)
			assert.Equal(t, tc.Expr, got.Expr)
			if len(tc.PositiveTerms) == 0 {
				assert.Empty(t, got.PositiveTerms)
			} else {
				assert.Equal(t, tc.PositiveTerms, got.PositiveTerms)
			}
			assert.Equal(t, tc.HasPositive, got.HasPositive)
		})
	}
}

func TestParse_EmptyQuotedFilterEdgeCases(t *testing.T) {
	t.Parallel()

	negated := query.Parse(`-workspace:"" token`)
	assert.Empty(t, negated.Error)
	assert.Empty(t, negated.Filters)
	assert.Equal(t, &query.Node{Kind: query.NodeTerm, Value: "token"}, negated.Expr)
	assert.Equal(t, []string{"token"}, negated.PositiveTerms)
	assert.True(t, negated.HasPositive)

	adjacent := query.Parse(`workspace:""path:foo.go`)
	assert.Empty(t, adjacent.Error)
	assert.Equal(t, []query.Filter{{Key: "path", Value: "foo.go"}}, adjacent.Filters)
	assert.Nil(t, adjacent.Expr)
	assert.False(t, adjacent.HasPositive)
}

func TestParse_UnmatchedClosingParenDoesNotTruncate(t *testing.T) {
	t.Parallel()

	after := query.Parse(`foo) bar`)
	assert.Empty(t, after.Error)
	assert.Equal(t, &query.Node{
		Kind: query.NodeAnd,
		Children: []*query.Node{
			{Kind: query.NodeTerm, Value: "foo"},
			{Kind: query.NodeTerm, Value: "bar"},
		},
	}, after.Expr)
	assert.Equal(t, []string{"foo", "bar"}, after.PositiveTerms)

	leading := query.Parse(`) bar`)
	assert.Empty(t, leading.Error)
	assert.Equal(t, &query.Node{Kind: query.NodeTerm, Value: "bar"}, leading.Expr)
	assert.Equal(t, []string{"bar"}, leading.PositiveTerms)

	doubleNeg := query.Parse(`-(-foo)`)
	assert.Empty(t, doubleNeg.Error)
	assert.Empty(t, doubleNeg.PositiveTerms)
	assert.False(t, doubleNeg.HasPositive)
}
