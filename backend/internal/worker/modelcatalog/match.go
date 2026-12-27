package modelcatalog

import (
	"regexp"
	"slices"
	"strings"
)

// An agent seldom reports the exact key of the catalog. The matching has two steps:
//
//  1. Forms removes what an agent adds to the ID of a model, until the catalog lists the rest.
//  2. Match gives the models of each form: the one of the agent's own provider, the one with this key, the one with this
//     other name, and last the one of a vendor whose ID has another spelling.
//
// The rules were measured on 2026-12-23. They match every model of Devin that the catalog lists, such as
// gpt-5-6-terra-medium and claude-5-fable-medium. models.dev states the vendor of 6,263 models of resellers. By their
// IDs alone, the rules find no model for 844 of them, and a model with another price than the one of the vendor for 25.

var (
	// addedSuffix is a part that an agent or a gateway adds to an ID, and that changes neither the price nor the window:
	// a tag in brackets, a release date, an alias, a reasoning effort, or a mark for the context window. An ID that the
	// catalog lists with such a part, such as qwen3-max, matches before Forms removes it.
	addedSuffix = regexp.MustCompile(`(?:\[[^\]]+\]|[-@](?:20\d{6}|20\d{2}-\d{2}-\d{2})|[-:](?:latest|none|minimal|low|medium|high|xhigh|max|ultra|thinking|1m))$`)
)

// NormalizeKey returns the form of a model name that the catalog uses for its keys.
func NormalizeKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// nameForms returns the names under which the catalog can list a model that an agent reports. Each list starts with one
// reading of the name, and each next form lacks one more suffix. The first reading is the most specific one.
func nameForms(name string) [][]string {
	var readings [][]string
	add := func(form string) {
		form = NormalizeKey(form)
		if form == "" || slices.ContainsFunc(readings, func(forms []string) bool { return slices.Contains(forms, form) }) {
			return
		}
		forms := []string{form}
		for {
			shorter := addedSuffix.ReplaceAllString(form, "")
			if shorter == form || shorter == "" {
				break
			}
			form = shorter
			forms = append(forms, form)
		}
		readings = append(readings, forms)
	}
	afterSlash := func(name string) string { return name[strings.LastIndex(name, "/")+1:] }
	add(name)
	// A gateway puts its providers before the ID, as in openrouter/anthropic/claude-sonnet-4-6.
	id := afterSlash(name)
	add(id)
	add(id[strings.LastIndex(id, ":")+1:])
	// Some agents separate the provider with a colon, as in anthropic:claude-sonnet-4-6.
	if _, rest, ok := strings.Cut(name, ":"); ok {
		add(rest)
		add(afterSlash(rest))
	}
	return readings
}

// Forms returns the names that a reported name can mean, the most specific one first. A suffix can belong to the ID of a
// model, as in gpt-5.1-codex-max. So a form without the suffix is no form of a name that the catalog lists with it.
func (c *Catalog) Forms(provider, name string) []string {
	var result []string
	for _, forms := range nameForms(name) {
		for _, form := range forms {
			result = append(result, form)
			if len(c.keysOf(provider, form)) > 0 {
				break
			}
		}
	}
	return result
}

// keysOf returns the keys of the models that the catalog lists under one form. Each source of a key is less certain than
// the one before it.
func (c *Catalog) keysOf(provider, form string) []string {
	var keys []string
	for _, key := range []string{provider + "/" + form, form, c.names[form], c.vendorSpellings[fingerprint(form)]} {
		if _, ok := c.models[key]; ok && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// fingerprint returns the same text for the spellings of one ID: 4.6, 4-6, and 4p6 are one version, and the parts can
// have any order, as in claude-4-6-opus.
func fingerprint(id string) string {
	parts := strings.FieldsFunc(id, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
	joined := parts[:0:0]
	for i := 0; i < len(parts); i++ {
		part := withPoint(parts[i])
		if startsVersion(parts, i) {
			i++
			part += "." + parts[i]
		}
		joined = append(joined, part)
	}
	slices.Sort(joined)
	return strings.Join(joined, "-")
}

// startsVersion reports whether the parts i and i+1 are the two numbers of a version, as in opus-4-6 and k3-1. The parts
// of a date, as in 2026-03-05, are no version.
func startsVersion(parts []string, i int) bool {
	isMinor := func(i int) bool {
		return i < len(parts) && len(parts[i]) <= 2 && trailingDigits(parts[i]) == len(parts[i])
	}
	part := parts[i]
	digits := trailingDigits(part)
	if digits == 0 || digits > 2 || strings.HasSuffix(part[:len(part)-digits], ".") || !isMinor(i+1) {
		return false
	}
	afterNumber := i > 0 && trailingDigits(parts[i-1]) == len(parts[i-1])
	return !afterNumber && !isMinor(i+2)
}

// trailingDigits returns the number of digits at the end of part.
func trailingDigits(part string) int {
	n := 0
	for n < len(part) && isDigit(part[len(part)-1-n]) {
		n++
	}
	return n
}

// withPoint writes a version that has a "p" for the point, as in 5p3, with the point.
func withPoint(part string) string {
	for i := 1; i+1 < len(part); i++ {
		if part[i] == 'p' && isDigit(part[i-1]) && isDigit(part[i+1]) {
			return part[:i] + "." + part[i+1:]
		}
	}
	return part
}

func isDigit(b byte) bool { return '0' <= b && b <= '9' }

// vendorSpellings returns the fingerprint of each ID that a vendor uses for its own model, and the key of the model. A
// fingerprint of two models identifies neither, so the map has no entry for it.
func vendorSpellings(names map[string]string) map[string]string {
	spellings := make(map[string]string, len(names))
	for name, key := range names {
		if strings.ContainsAny(name, "/:") {
			continue
		}
		spelling := fingerprint(name)
		if other, ok := spellings[spelling]; ok && other != key {
			key = ""
		}
		spellings[spelling] = key
	}
	for spelling, key := range spellings {
		if key == "" {
			delete(spellings, spelling)
		}
	}
	return spellings
}

// commonWindows returns the context window of each ID that more than half of its providers agree on. It answers for a
// model whose vendor the catalog does not list. A price has no such answer, because each provider sets its own.
func commonWindows(models map[string]model) map[string]int64 {
	votes := make(map[string]map[int64]int)
	for key, m := range models {
		if m.contextWindow == 0 {
			continue
		}
		spelling := fingerprint(key[strings.LastIndex(key, "/")+1:])
		if votes[spelling] == nil {
			votes[spelling] = make(map[int64]int, 1)
		}
		votes[spelling][m.contextWindow]++
	}
	windows := make(map[string]int64, len(votes))
	for spelling, counts := range votes {
		total := 0
		for _, count := range counts {
			total += count
		}
		for window, count := range counts {
			if count*2 > total {
				windows[spelling] = window
			}
		}
	}
	return windows
}

// Match returns the keys of the models that a reported name can mean, the best one first. The provider is the one that
// the agent buys all of its models from, or empty. Its models come first, because its prices and its limits differ from
// those of the vendor.
func (c *Catalog) Match(provider, name string) []string {
	var own, others []string
	for _, form := range c.Forms(provider, name) {
		for _, key := range c.keysOf(provider, form) {
			switch {
			case slices.Contains(own, key) || slices.Contains(others, key):
			case provider != "" && strings.HasPrefix(key, provider+"/"):
				own = append(own, key)
			default:
				others = append(others, key)
			}
		}
	}
	return append(own, others...)
}

// ContextWindow returns the size of the context window of a reported model in tokens, or 0 when the catalog does not know
// it. See Match for the arguments.
func (c *Catalog) ContextWindow(provider, name string) int64 {
	type query struct{ provider, name string }
	if window, ok := c.windows.Load(query{provider, name}); ok {
		return window.(int64)
	}
	window := c.contextWindow(provider, name)
	c.windows.Store(query{provider, name}, window)
	return window
}

func (c *Catalog) contextWindow(provider, name string) int64 {
	for _, key := range c.Match(provider, name) {
		if window := c.models[key].contextWindow; window > 0 {
			return window
		}
	}
	for _, form := range c.Forms(provider, name) {
		if window := c.commonWindows[fingerprint(form)]; window > 0 {
			return window
		}
	}
	return 0
}

// Vendor returns the vendor of the first key of Match("", name) whose prefix is
// in the catalog's vendors set, or "" when no vendor matches.
func (c *Catalog) Vendor(name string) string {
	if vendor, ok := c.vendorCache.Load(name); ok {
		return vendor.(string)
	}
	vendor := c.vendor(name)
	c.vendorCache.Store(name, vendor)
	return vendor
}

func (c *Catalog) vendor(name string) string {
	for _, key := range c.Match("", name) {
		prefix, _, ok := strings.Cut(key, "/")
		if !ok {
			continue
		}
		if _, isVendor := c.vendors[prefix]; isVendor {
			return prefix
		}
	}
	return ""
}
