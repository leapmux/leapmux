package query

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
)

// Filter represents a structured key:value filter extracted from a query.
type Filter struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Negated bool   `json:"negated,omitempty"`
}

// NodeKind discriminates query AST expression nodes.
type NodeKind string

const (
	NodeAnd    NodeKind = "and"
	NodeOr     NodeKind = "or"
	NodeNot    NodeKind = "not"
	NodeTerm   NodeKind = "term"
	NodePhrase NodeKind = "phrase"
	NodeRegex  NodeKind = "regex"
)

// Node is one AST node in a parsed boolean search query.
type Node struct {
	Kind     NodeKind `json:"kind"`
	Value    string   `json:"value,omitempty"`
	Children []*Node  `json:"children,omitempty"`
}

// ParsedQuery holds the structured filters, boolean AST, and diagnostics
// produced by Parse.
type ParsedQuery struct {
	Raw           string   `json:"raw"`
	Filters       []Filter `json:"filters"`
	Expr          *Node    `json:"expr"`
	PositiveTerms []string `json:"positive_terms"`
	HasPositive   bool     `json:"has_positive"`
	Error         string   `json:"error,omitempty"`
}

var knownFilterKeys map[string]struct{}

func init() {
	knownFilterKeys = make(map[string]struct{}, len(contracts.SearchFilterKeys))
	for _, k := range contracts.SearchFilterKeys {
		knownFilterKeys[k] = struct{}{}
	}
}

type tokenKind uint8

const (
	tokWord tokenKind = iota
	tokPhrase
	tokRegex
	tokFilter
	tokLParen
	tokRParen
	tokOr
)

type token struct {
	kind    tokenKind
	key     string
	value   string
	negated bool
}

// Parse parses a LeapMux search query string into structured filters and a
// boolean expression tree, matching frontend/src/lib/search/queryParser.ts.
func Parse(raw string) ParsedQuery {
	res := ParsedQuery{
		Raw:     raw,
		Filters: []Filter{},
	}
	if strings.TrimSpace(raw) == "" {
		return res
	}
	tokens, lexErr := lex(raw)
	if lexErr != "" {
		res.Error = lexErr
		return res
	}

	// Extract top-level filters while keeping boolean expression tokens in order.
	exprTokens := make([]token, 0, len(tokens))
	for _, tok := range tokens {
		if tok.kind == tokFilter {
			res.Filters = append(res.Filters, Filter{
				Key:     tok.key,
				Value:   tok.value,
				Negated: tok.negated,
			})
			continue
		}
		exprTokens = append(exprTokens, tok)
	}

	if len(exprTokens) == 0 {
		return res
	}

	p := &parser{tokens: exprTokens}
	expr, err := p.parseOr(false)
	if err != "" {
		res.Error = err
		return res
	}
	res.Expr = expr
	res.PositiveTerms = collectPositiveTerms(expr)
	res.HasPositive = len(res.PositiveTerms) > 0
	return res
}

func lex(raw string) ([]token, string) {
	var tokens []token
	n := len(raw)
	i := 0
	for i < n {
		// Skip whitespace (ASCII and Unicode spaces such as U+3000).
		for i < n {
			if ok, w := spaceWidthAt(raw, i); ok {
				i += w
				continue
			}
			break
		}
		if i >= n {
			break
		}

		// Parentheses
		if raw[i] == '(' {
			tokens = append(tokens, token{kind: tokLParen})
			i++
			continue
		}
		if raw[i] == ')' {
			tokens = append(tokens, token{kind: tokRParen})
			i++
			continue
		}

		// Leading negation prefix (only when followed immediately by non-whitespace
		// and not "--flag" or bare "-").
		negated := false
		if raw[i] == '-' && i+1 < n && !isSpaceAt(raw, i+1) && raw[i+1] != '-' && raw[i+1] != ')' {
			negated = true
			i++
			if raw[i] == '(' {
				// Represent -(...) by emitting a negated marker on LParen.
				tokens = append(tokens, token{kind: tokLParen, negated: true})
				i++
				continue
			}
		}

		// Quoted phrase
		if raw[i] == '"' {
			phrase, next := readQuoted(raw, i)
			i = next
			if phrase != "" {
				tokens = append(tokens, token{kind: tokPhrase, value: phrase, negated: negated})
			}
			continue
		}

		// Regex literal /pattern/
		if raw[i] == '/' {
			if pattern, next, ok := tryReadRegex(raw, i); ok {
				if _, err := regexp.Compile(pattern); err != nil {
					return nil, fmt.Sprintf("invalid regular expression /%s/: %v", pattern, err)
				}
				tokens = append(tokens, token{kind: tokRegex, value: pattern, negated: negated})
				i = next
				continue
			}
		}

		// Read raw word up to whitespace or unquoted paren.
		start := i
		for i < n && !isSpaceAt(raw, i) && raw[i] != '(' && raw[i] != ')' {
			if raw[i] == '"' {
				// Handle key:"quoted value"
				if colonIdx := strings.IndexByte(raw[start:i], ':'); colonIdx > 0 {
					key := strings.ToLower(raw[start : start+colonIdx])
					if _, ok := knownFilterKeys[key]; ok && start+colonIdx+1 == i {
						val, next := readQuoted(raw, i)
						i = next
						if val != "" {
							tokens = append(tokens, token{kind: tokFilter, key: key, value: val, negated: negated})
						}
						start = -1
						break
					}
				}
			}
			_, w := utf8.DecodeRuneInString(raw[i:])
			if w <= 0 {
				w = 1
			}
			i += w
		}
		if start == -1 {
			continue
		}
		word := raw[start:i]
		if !negated && word == "OR" {
			tokens = append(tokens, token{kind: tokOr})
			continue
		}
		// Check structured filter key:value
		if colonIdx := strings.IndexByte(word, ':'); colonIdx > 0 && colonIdx+1 < len(word) {
			key := strings.ToLower(word[:colonIdx])
			val := word[colonIdx+1:]
			// Guard against URLs (http://...), C++ scope (std::vector), or unknown filter keys.
			if _, ok := knownFilterKeys[key]; ok && !strings.HasPrefix(val, "//") && !strings.HasPrefix(val, ":") {
				tokens = append(tokens, token{kind: tokFilter, key: key, value: val, negated: negated})
				continue
			}
		}
		tokens = append(tokens, token{kind: tokWord, value: word, negated: negated})
	}
	return tokens, ""
}

func readQuoted(raw string, start int) (string, int) {
	var b strings.Builder
	i := start + 1
	n := len(raw)
	for i < n {
		c := raw[i]
		if c == '\\' && i+1 < n {
			next := raw[i+1]
			if next == '"' || next == '\\' {
				b.WriteByte(next)
				i += 2
				continue
			}
		}
		if c == '"' {
			return b.String(), i + 1
		}
		b.WriteByte(c)
		i++
	}
	// Forgiving fallback for unclosed quotes while typing.
	return b.String(), n
}

func tryReadRegex(raw string, start int) (string, int, bool) {
	var b strings.Builder
	i := start + 1
	n := len(raw)
	for i < n {
		if isSpaceAt(raw, i) {
			return "", start, false
		}
		c := raw[i]
		if c == '\\' && i+1 < n {
			if raw[i+1] == '/' {
				b.WriteByte('/')
				i += 2
				continue
			}
			b.WriteByte(c)
			b.WriteByte(raw[i+1])
			i += 2
			continue
		}
		if c == '/' {
			// Must end at whitespace, end of input, or ')'.
			if i+1 < n && !isSpaceAt(raw, i+1) && raw[i+1] != ')' {
				return "", start, false
			}
			pattern := b.String()
			if pattern == "" {
				return "", start, false
			}
			return pattern, i + 1, true
		}
		r, w := utf8.DecodeRuneInString(raw[i:])
		if w <= 0 {
			w = 1
			b.WriteByte(c)
		} else {
			b.WriteRune(r)
		}
		i += w
	}
	return "", start, false
}

func spaceWidthAt(s string, i int) (bool, int) {
	if i >= len(s) {
		return false, 0
	}
	b := s[i]
	if b < utf8.RuneSelf {
		return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v', 1
	}
	r, w := utf8.DecodeRuneInString(s[i:])
	if r == utf8.RuneError && w == 1 {
		return false, 1
	}
	return unicode.IsSpace(r), w
}

func isSpaceAt(s string, i int) bool {
	ok, _ := spaceWidthAt(s, i)
	return ok
}

type parser struct {
	tokens []token
	pos    int
}

func (p *parser) parseOr(stopOnRParen bool) (*Node, string) {
	left, err := p.parseAnd(stopOnRParen)
	if err != "" {
		return nil, err
	}
	if left == nil {
		return nil, ""
	}
	children := []*Node{left}
	for p.pos < len(p.tokens) && p.tokens[p.pos].kind == tokOr {
		p.pos++
		right, err := p.parseAnd(stopOnRParen)
		if err != "" {
			return nil, err
		}
		if right == nil {
			// Trailing OR treated as literal word "OR".
			children = append(children, &Node{Kind: NodeTerm, Value: "OR"})
			break
		}
		children = append(children, right)
	}
	if len(children) == 1 {
		return children[0], ""
	}
	return &Node{Kind: NodeOr, Children: children}, ""
}

func (p *parser) parseAnd(stopOnRParen bool) (*Node, string) {
	var children []*Node
	for p.pos < len(p.tokens) {
		tok := p.tokens[p.pos]
		if tok.kind == tokOr {
			break
		}
		if tok.kind == tokRParen {
			if stopOnRParen {
				break
			}
			// Ignore stray unmatched closing parentheses at top level instead of truncating remaining tokens.
			p.pos++
			continue
		}
		atom, err := p.parseAtom()
		if err != "" {
			return nil, err
		}
		if atom != nil {
			children = append(children, atom)
		}
	}
	switch len(children) {
	case 0:
		return nil, ""
	case 1:
		return children[0], ""
	default:
		return &Node{Kind: NodeAnd, Children: children}, ""
	}
}

func (p *parser) parseAtom() (*Node, string) {
	if p.pos >= len(p.tokens) {
		return nil, ""
	}
	tok := p.tokens[p.pos]
	p.pos++
	var node *Node
	switch tok.kind {
	case tokLParen:
		inner, err := p.parseOr(true)
		if err != "" {
			return nil, err
		}
		if p.pos < len(p.tokens) && p.tokens[p.pos].kind == tokRParen {
			p.pos++
		}
		if inner == nil {
			return nil, ""
		}
		node = inner
	case tokRParen:
		return nil, ""
	case tokWord:
		node = &Node{Kind: NodeTerm, Value: tok.value}
	case tokPhrase:
		node = &Node{Kind: NodePhrase, Value: tok.value}
	case tokRegex:
		node = &Node{Kind: NodeRegex, Value: tok.value}
	case tokOr:
		node = &Node{Kind: NodeTerm, Value: "OR"}
	default:
		return nil, ""
	}
	if tok.negated {
		return &Node{Kind: NodeNot, Children: []*Node{node}}, ""
	}
	return node, ""
}

func collectPositiveTerms(node *Node) []string {
	if node == nil {
		return nil
	}
	var out []string
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil {
			return
		}
		switch n.Kind {
		case NodeNot:
			return
		case NodeTerm, NodePhrase, NodeRegex:
			if n.Value != "" && !slices.Contains(out, n.Value) {
				out = append(out, n.Value)
			}
		case NodeAnd, NodeOr:
			for _, child := range n.Children {
				walk(child)
			}
		}
	}
	walk(node)
	return out
}
