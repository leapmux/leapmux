package lexorank

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpaced(t *testing.T) {
	t.Parallel()

	for _, count := range []int{-1, 0} {
		_, err := Spaced(count)
		assert.Error(t, err)
	}
	for _, count := range []int{1, 12, 13, 500} {
		ranks, err := Spaced(count)
		if !assert.NoError(t, err) || !assert.Len(t, ranks, count) {
			continue
		}
		previous := ""
		for _, rank := range ranks {
			mid := Mid(previous, rank)
			assert.Greater(t, mid, previous)
			assert.Less(t, mid, rank)
			previous = rank
		}
	}
}

func TestValid(t *testing.T) {
	t.Parallel()

	for rank, want := range map[string]bool{
		"b": true, "n": true, "z": true, "an": true, "ab": true, "zz": true,
		"": false, "a": false, "na": false, "A": false, "nN": false,
		"0": false, "n1": false, "n ": false, "`n": false, "n{": false, "é": false,
	} {
		assert.Equal(t, want, Valid(rank), "%q", rank)
	}
}

// Every rank that comes from valid ranks is valid, so the Hub accepts each
// position that a client of this package calculates.
func TestGeneratedRanksAreValid(t *testing.T) {
	t.Parallel()

	ranks, err := Spaced(300)
	require.NoError(t, err)
	ranks = append(ranks, "b", "z", "zz", "an", "ab", "nb", "nnnb", First())
	slices.Sort(ranks)
	for i, rank := range ranks {
		assert.True(t, Valid(rank), "%q", rank)
		assert.True(t, Valid(After(rank)), "after %q", rank)
		assert.True(t, Valid(Mid("", rank)), "before %q", rank)
		for _, upper := range ranks[i+1:] {
			if upper != rank {
				assert.True(t, Valid(Mid(rank, upper)), "between %q and %q", rank, upper)
			}
		}
	}
}

func TestFirst(t *testing.T) {
	f := First()
	assert.NotEmpty(t, f)
}

func TestAfter(t *testing.T) {
	a := First()
	b := After(a)
	assert.Greater(t, b, a)

	c := After(b)
	assert.Greater(t, c, b)
}

// A rank that grew with each append would make the layout snapshot of a tile
// larger each time a tab opens last.
func TestAfterCarriesThroughTrailingZ(t *testing.T) {
	t.Parallel()

	for rank, want := range map[string]string{"": "n", "n": "o", "nn": "no", "y": "z", "z": "zaaab", "zz": "zzaaab", "nz": "ob", "naz": "nbb", "yzz": "zab", "zaazz": "zabab"} {
		assert.Equal(t, want, After(rank), "%q", rank)
	}
	last := ""
	for range 10000 {
		next := After(last)
		require.Greater(t, next, last)
		require.True(t, Valid(next))
		require.LessOrEqual(t, len(next), 5)
		between := Mid(last, next)
		require.True(t, Valid(between) && last < between && between < next)
		last = next
	}
	assert.LessOrEqual(t, len(last), 5)
}

func TestInsertAt(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		positions []string
		index     int
		want      string
		respaced  bool
	}{
		{name: "an empty list", want: "n"},
		{name: "first", positions: []string{"n", "o"}, index: 0, want: "g"},
		{name: "between", positions: []string{"b", "y"}, index: 1, want: "m"},
		{name: "last", positions: []string{"n", "o"}, index: 2, want: "p"},
		{name: "no space between equal ranks", positions: []string{"n", "n"}, index: 1, respaced: true},
		{name: "no space before the lowest rank", positions: []string{"a", "b"}, index: 0, respaced: true},
		{name: "a rank outside the alphabet", positions: []string{"é"}, index: 0, respaced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := slices.Clone(tc.positions)

			rank, respaced, err := InsertAt(tc.positions, tc.index)

			require.NoError(t, err)
			assert.Equal(t, before, tc.positions, "the function keeps its input")
			ordered := tc.positions
			if tc.respaced {
				require.Len(t, respaced, len(tc.positions))
				ordered = respaced
			} else {
				assert.Nil(t, respaced)
				assert.Equal(t, tc.want, rank)
			}
			ordered = slices.Insert(slices.Clone(ordered), tc.index, rank)
			for i, position := range ordered {
				assert.True(t, Valid(position), "%q", position)
				if i > 0 {
					assert.Less(t, ordered[i-1], position)
				}
			}
		})
	}
}

// The frontend checks the same Go-derived ranks before prefix compression.
func TestInsertAtConformance(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(testutil.RepoPath(t, "testdata", "lexorank_insert_at.json"))
	require.NoError(t, err)
	var cases []struct {
		Name      string
		Positions []string
		Spaced    bool
		Ranks     []string
		Respaced  map[int][]string
	}
	require.NoError(t, json.Unmarshal(data, &cases))
	require.NotEmpty(t, cases)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			if tc.Spaced {
				positions, err := Spaced(len(tc.Positions))
				require.NoError(t, err)
				require.Equal(t, tc.Positions, positions)
			}
			require.Len(t, tc.Ranks, len(tc.Positions)+1)
			input := slices.Clone(tc.Positions)
			for index, expected := range tc.Ranks {
				rank, respaced, err := InsertAt(input, index)
				require.NoError(t, err)
				assert.Equal(t, expected, rank, "index %d", index)
				assert.Equal(t, tc.Respaced[index], respaced, "index %d", index)
				assert.Equal(t, tc.Positions, input, "index %d", index)
			}
		})
	}
}

func TestMid(t *testing.T) {
	tests := []struct {
		name string
		a, b string
	}{
		{"both empty", "", ""},
		{"a empty", "", "n"},
		{"b empty", "n", ""},
		{"simple", "a", "z"},
		{"adjacent", "a", "b"},
		{"close", "a", "c"},
		{"mid range", "m", "o"},
		{"multi char", "abc", "abd"},
		{"different lengths", "a", "bb"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Mid(tt.a, tt.b)
			assert.NotEmpty(t, result)
			if tt.a != "" {
				assert.Greater(t, result, tt.a)
			}
			if tt.b != "" {
				assert.Less(t, result, tt.b)
			}
		})
	}
}

func TestMidSequential(t *testing.T) {
	// Generate a sequence of ranks by repeatedly inserting at the end.
	ranks := []string{First()}
	for i := range 20 {
		next := After(ranks[len(ranks)-1])
		assert.Greater(t, next, ranks[len(ranks)-1], "iteration %d", i)
		ranks = append(ranks, next)
	}

	// Verify all ranks are strictly increasing.
	for i := 1; i < len(ranks); i++ {
		assert.Greater(t, ranks[i], ranks[i-1], "ranks[%d]=%q should be > ranks[%d]=%q", i, ranks[i], i-1, ranks[i-1])
	}
}

func TestMidInsertBetween(t *testing.T) {
	// Create two ranks and repeatedly insert between them.
	a := "b"
	b := "y"
	for i := range 20 {
		m := Mid(a, b)
		assert.Greater(t, m, a, "iteration %d", i)
		assert.Less(t, m, b, "iteration %d", i)
		// Alternate inserting before and after the midpoint.
		if i%2 == 0 {
			b = m
		} else {
			a = m
		}
	}
}

func TestBefore(t *testing.T) {
	s := "n"
	b := before(s)
	assert.Less(t, b, s)

	// Repeatedly insert before.
	for i := range 10 {
		prev := before(b)
		assert.Less(t, prev, b, "iteration %d", i)
		b = prev
	}
}

// Mid takes a DESCENDING pair without answering a rank that collides with one
// of its arguments, or one that sits outside them.
//
// between's midpoint test subtracts one byte from another. A descending pair
// wrapped the unsigned result, so the function reported a gap where there was
// none: it answered a rank on the wrong side of b, and for two adjacent
// characters a rank EQUAL to b -- which collides with the row b identifies, and two
// rows that share a rank are ordered by whatever the SQL planner picks.
func TestMidNormalizesADescendingPair(t *testing.T) {
	pairs := [][2]string{
		{"nng", "nn"}, // a panel dragged below Archived
		{"o", "n"},    // adjacent characters: the collision case
		{"n", "a"},
		{"zz", "aa"},
		{"nn", "n"},
	}

	for _, p := range pairs {
		hi, lo := p[0], p[1]
		m := Mid(hi, lo)

		assert.Greater(t, m, lo, "Mid(%q, %q) must sort after the lower bound", hi, lo)
		assert.Less(t, m, hi, "Mid(%q, %q) must sort before the upper bound", hi, lo)
		// Mid is symmetric now, so neither caller order can produce a
		// different answer.
		assert.Equal(t, Mid(lo, hi), m, "Mid(%q, %q) must not depend on the argument order", hi, lo)
	}
}
