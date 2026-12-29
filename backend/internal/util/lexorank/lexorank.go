// Package lexorank provides lexicographic ranking for ordered items.
// Ranks are strings that sort lexicographically, allowing insertions
// between existing items without renumbering.
package lexorank

import (
	"errors"
	"math"
	"slices"
	"strings"
)

const (
	minChar = 'a'
	maxChar = 'z'
	midChar = 'n'
)

// Valid reports whether rank is a rank that this package can generate: one or
// more letters from a to z, where the last letter is not a. No rank fits between
// a rank and the same rank followed by a, so a final a leaves no space for an
// insertion.
func Valid(rank string) bool {
	if rank == "" || rank[len(rank)-1] == minChar {
		return false
	}
	for i := range len(rank) {
		if rank[i] < minChar || rank[i] > maxChar {
			return false
		}
	}
	return true
}

// First returns an initial rank suitable for the first item.
func First() string {
	return string(midChar)
}

// After returns a rank that sorts after s.
func After(s string) string {
	if s == "" {
		return First()
	}
	// Carry through z and keep the suffix width. The smallest valid
	// nonempty suffix ends in b so another rank can still precede it.
	prefix := strings.TrimRight(s, "z")
	if prefix == "" {
		return s + "aaab"
	}
	i := len(prefix) - 1
	if prefix[i] < minChar || prefix[i] >= maxChar {
		return s + string(midChar)
	}
	next := prefix[:i] + string(rune(prefix[i]+1))
	if len(prefix) == len(s) {
		return next
	}
	return next + strings.Repeat("a", len(s)-len(prefix)-1) + "b"
}

// Mid returns a rank between a and b. If a is empty, it returns a rank
// before b. If b is empty, it returns a rank after a. If both are empty,
// it returns First().
func Mid(a, b string) string {
	if a == "" && b == "" {
		return First()
	}
	if a == "" {
		return before(b)
	}
	if b == "" {
		return After(a)
	}
	return between(a, b)
}

// before returns a rank that sorts before s.
func before(s string) string {
	if len(s) == 0 {
		return First()
	}

	// Try to decrement the last character.
	last := s[len(s)-1]
	if last > minChar+1 {
		mid := (minChar + last) / 2
		return s[:len(s)-1] + string(mid)
	}

	// Last char is 'a' or 'b', insert a mid char before it.
	return s[:len(s)-1] + string(minChar) + string(midChar)
}

// between returns a rank between a and b where a < b.
//
// It normalizes a descending pair rather than trusting the caller. The midpoint
// test below subtracts one byte from another, so a descending pair wrapped the
// unsigned result and the function answered a rank on the wrong side of b -- or,
// for two adjacent characters, a rank EQUAL to b, which collides with the row
// that b identifies. The TypeScript port computes the same subtraction on a signed
// number and did not wrap, so the two implementations also disagreed.
func between(a, b string) string {
	if a >= b {
		a, b = b, a
	}

	// Pad a and b to the same length for comparison.
	maxLen := max(len(b), len(a))

	pa := padRight(a, maxLen)
	pb := padRight(b, maxLen)

	// Find first position where they differ.
	for i := range maxLen {
		ca := pa[i]
		cb := pb[i]

		if ca == cb {
			continue
		}

		// Found difference. Try to find midpoint.
		if cb-ca > 1 {
			mid := (ca + cb) / 2
			return pa[:i] + string(mid)
		}

		// The differing letter already keeps the result below b. A suffix
		// starting with z cannot advance toward z, so extend a directly.
		rest := trimTrailing(pa[i+1:], minChar)
		if len(rest) > 0 && rest[0] >= maxChar {
			return a + string(midChar)
		}
		suffix := between(rest, string(maxChar))
		return pa[:i+1] + suffix
	}

	// Strings are equal (shouldn't happen) - append midChar.
	return a + string(midChar)
}

func padRight(s string, length int) string {
	for len(s) < length {
		s += string(minChar)
	}
	return s
}

func trimTrailing(s string, c byte) string {
	return strings.TrimRight(s, string(c))
}

// InsertAt returns the rank of a new item at index among positions, which are in
// display order. When no rank fits between the two neighbors, respaced holds a
// new rank for each entry of positions. Otherwise respaced is nil.
func InsertAt(positions []string, index int) (rank string, respaced []string, err error) {
	lower, upper := "", ""
	if index > 0 {
		lower = positions[index-1]
	}
	if index < len(positions) {
		upper = positions[index]
	}
	rank = Mid(lower, upper)
	if Valid(rank) && lower < rank && (index == len(positions) || rank < upper) {
		return rank, nil, nil
	}

	ranks, err := Spaced(len(positions) + 1)
	if err != nil {
		return "", nil, err
	}
	rank = ranks[index]
	return rank, slices.Delete(ranks, index, index+1), nil
}

// Spaced leaves gaps on both sides of every rank for later insertions.
func Spaced(count int) ([]string, error) {
	if count <= 0 {
		return nil, errors.New("a positive item count is required")
	}
	width, capacity := 1, uint64(26)
	denominator := uint64(count) + 1
	for capacity/denominator < 2 {
		if capacity > math.MaxUint64/26 {
			return nil, errors.New("too many items to normalize their positions")
		}
		capacity *= 26
		width++
	}
	step := capacity / denominator
	ranks := make([]string, count)
	for i := range ranks {
		value := uint64(i+1) * step
		rank := make([]byte, width+1)
		rank[width] = 'n'
		for digit := width - 1; digit >= 0; digit-- {
			rank[digit] = 'a' + byte(value%26)
			value /= 26
		}
		ranks[i] = string(rank)
	}
	return ranks, nil
}
