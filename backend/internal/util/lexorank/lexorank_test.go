package lexorank

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
	for i := 0; i < 20; i++ {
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
	for i := 0; i < 20; i++ {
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
	for i := 0; i < 10; i++ {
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
//
// SectionService.CreateSection reached this whenever a user dragged a section
// past another, because MoveSection writes any position a client asks for.
func TestMidNormalizesADescendingPair(t *testing.T) {
	pairs := [][2]string{
		{"nng", "nn"}, // a custom section dragged below Archived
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
