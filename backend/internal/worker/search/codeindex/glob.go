package codeindex

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type globTokenKind uint8

const (
	globTokLit globTokenKind = iota
	globTokAnyOne
	globTokAnyMany
	globTokClass
)

type globRange struct {
	lo, hi rune
}

type globToken struct {
	kind    globTokenKind
	lit     rune
	negated bool
	ranges  []globRange
}

func (tok globToken) matchesRune(r rune) bool {
	switch tok.kind {
	case globTokLit:
		return r == tok.lit
	case globTokAnyOne:
		return true
	case globTokClass:
		inClass := false
		for _, rg := range tok.ranges {
			if r >= rg.lo && r <= rg.hi {
				inClass = true
				break
			}
		}
		if tok.negated {
			return !inClass
		}
		return inClass
	default:
		return false
	}
}

func (tok globToken) matchesRuneFold(r rune) bool {
	switch tok.kind {
	case globTokLit:
		return runeEqualsFold(r, tok.lit)
	case globTokAnyOne:
		return true
	case globTokClass:
		inClass := false
		for _, rg := range tok.ranges {
			if runeInRangeFold(r, rg.lo, rg.hi) {
				inClass = true
				break
			}
		}
		if tok.negated {
			return !inClass
		}
		return inClass
	default:
		return false
	}
}

func runeEqualsFold(a, b rune) bool {
	if a == b {
		return true
	}
	if a < utf8.RuneSelf && b < utf8.RuneSelf {
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		return a == b
	}
	for f := unicode.SimpleFold(a); f != a; f = unicode.SimpleFold(f) {
		if f == b {
			return true
		}
	}
	return false
}

func runeInRangeFold(r, lo, hi rune) bool {
	if r >= lo && r <= hi {
		return true
	}
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		if f >= lo && f <= hi {
			return true
		}
	}
	return false
}

type globSegment struct {
	doublestar bool
	tokens     []globToken
}

func compileGlobSegment(seg string) (globSegment, error) {
	if seg == "**" {
		return globSegment{doublestar: true}, nil
	}
	runes := []rune(seg)
	tokens := make([]globToken, 0, len(runes))
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '*':
			// Collapse adjacent '*' within a single segment.
			if len(tokens) == 0 || tokens[len(tokens)-1].kind != globTokAnyMany {
				tokens = append(tokens, globToken{kind: globTokAnyMany})
			}
		case '?':
			tokens = append(tokens, globToken{kind: globTokAnyOne})
		case '[':
			start := i + 1
			negated := false
			if start < len(runes) && (runes[start] == '!' || runes[start] == '^') {
				negated = true
				start++
			}
			scan := start
			// A leading ']' right after '[' or '[!' / '[^' is a literal member.
			if scan < len(runes) && runes[scan] == ']' {
				scan++
			}
			closeIdx := -1
			for j := scan; j < len(runes); j++ {
				if runes[j] == ']' {
					closeIdx = j
					break
				}
			}
			if closeIdx < 0 {
				return globSegment{}, errors.New("unclosed character class '['")
			}
			cls := runes[start:closeIdx]
			if len(cls) == 0 {
				return globSegment{}, errors.New("empty character class '[]'")
			}
			ranges := make([]globRange, 0, len(cls))
			for j := 0; j < len(cls); j++ {
				if j+2 < len(cls) && cls[j+1] == '-' {
					lo, hi := cls[j], cls[j+2]
					if lo > hi {
						return globSegment{}, fmt.Errorf("invalid character range '%c-%c'", lo, hi)
					}
					ranges = append(ranges, globRange{lo: lo, hi: hi})
					j += 2
				} else {
					ranges = append(ranges, globRange{lo: cls[j], hi: cls[j]})
				}
			}
			tokens = append(tokens, globToken{kind: globTokClass, negated: negated, ranges: ranges})
			i = closeIdx
		default:
			tokens = append(tokens, globToken{kind: globTokLit, lit: runes[i]})
		}
	}
	return globSegment{tokens: tokens}, nil
}

func matchGlobSegment(tokens []globToken, seg string, ignoreCase bool) bool {
	ti, bi := 0, 0
	starIdx, matchByte := -1, 0
	for bi < len(seg) {
		if ti < len(tokens) && tokens[ti].kind == globTokAnyMany {
			starIdx = ti
			matchByte = bi
			ti++
			continue
		}
		var r rune
		var sz int
		if seg[bi] < utf8.RuneSelf {
			r = rune(seg[bi])
			sz = 1
		} else {
			r, sz = utf8.DecodeRuneInString(seg[bi:])
		}
		matched := false
		if ti < len(tokens) {
			if ignoreCase {
				matched = tokens[ti].matchesRuneFold(r)
			} else {
				matched = tokens[ti].matchesRune(r)
			}
		}
		if matched {
			ti++
			bi += sz
		} else if starIdx >= 0 {
			ti = starIdx + 1
			if seg[matchByte] < utf8.RuneSelf {
				matchByte++
			} else {
				_, msz := utf8.DecodeRuneInString(seg[matchByte:])
				matchByte += msz
			}
			bi = matchByte
		} else {
			return false
		}
	}
	for ti < len(tokens) && tokens[ti].kind == globTokAnyMany {
		ti++
	}
	return ti == len(tokens)
}

// CompileGlobPattern compiles a slash-separated glob pattern supporting `*`,
// `?`, character classes `[...]`, and `**` multi-segment wildcards.
func CompileGlobPattern(pattern string) (func(string) bool, error) {
	return compilePathGlob(strings.TrimSpace(pattern), false)
}

// CompileGlobPatternCaseInsensitive compiles a case-insensitive glob pattern,
// validating character-class ranges `[lo-hi]` before case-folding.
func CompileGlobPatternCaseInsensitive(pattern string) (func(string) bool, error) {
	return compilePathGlob(strings.TrimSpace(pattern), true)
}

// CompilePathGlobPattern compiles a slash-separated path glob pattern without
// trimming surrounding whitespace (preserving exact callers in service).
func CompilePathGlobPattern(pattern string) (func(string) bool, error) {
	return compilePathGlob(pattern, false)
}

func compilePathGlob(pattern string, ignoreCase bool) (func(string) bool, error) {
	if pattern == "" {
		return nil, errors.New("empty pattern")
	}
	rawSegs := strings.Split(pattern, "/")
	segs := make([]globSegment, len(rawSegs))
	for i, raw := range rawSegs {
		compiled, err := compileGlobSegment(raw)
		if err != nil {
			return nil, err
		}
		segs[i] = compiled
	}
	trailingDoublestar := len(segs) > 1 && segs[len(segs)-1].doublestar

	return func(candidate string) bool {
		var stackBuf [16]string
		pathSegs := stackBuf[:0]
		rest := candidate
		for {
			idx := strings.IndexByte(rest, '/')
			if idx < 0 {
				pathSegs = append(pathSegs, rest)
				break
			}
			pathSegs = append(pathSegs, rest[:idx])
			rest = rest[idx+1:]
		}
		pi, si := 0, 0
		starPi, starSi := -1, 0
		for si < len(pathSegs) {
			if pi < len(segs) && segs[pi].doublestar {
				if pi == len(segs)-1 && trailingDoublestar {
					return true
				}
				starPi = pi
				starSi = si
				pi++
			} else if pi < len(segs) && matchGlobSegment(segs[pi].tokens, pathSegs[si], ignoreCase) {
				pi++
				si++
			} else if starPi >= 0 {
				pi = starPi + 1
				starSi++
				si = starSi
			} else {
				return false
			}
		}
		for pi < len(segs) && segs[pi].doublestar {
			if pi == len(segs)-1 && trailingDoublestar {
				return false
			}
			pi++
		}
		return pi == len(segs)
	}, nil
}
