package cmd

import (
	"slices"
	"strconv"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/search/query"
)

type searchDomainMeta struct {
	domain  leapmuxv1.SearchDomain
	wire    string
	aliases []string
}

var searchDomainTable = []searchDomainMeta{
	{domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, wire: "chat", aliases: []string{"chat", "chats"}},
	{domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE, wire: "code", aliases: []string{"code", "file", "files"}},
	{domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT, wire: "artifact", aliases: []string{"artifact", "artifacts"}},
	{domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY, wire: "memory", aliases: []string{"memory", "memories"}},
	{domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW, wire: "review", aliases: []string{"review", "reviews"}},
	{domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION, wire: "automation", aliases: []string{"automation", "automations"}},
}

func allSearchDomains() []leapmuxv1.SearchDomain {
	out := make([]leapmuxv1.SearchDomain, 0, len(searchDomainTable))
	for _, entry := range searchDomainTable {
		out = append(out, entry.domain)
	}
	return out
}

func parseSearchDomainToken(raw string) (leapmuxv1.SearchDomain, bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	for _, entry := range searchDomainTable {
		if slices.Contains(entry.aliases, norm) {
			return entry.domain, true
		}
	}
	return leapmuxv1.SearchDomain_SEARCH_DOMAIN_UNSPECIFIED, false
}

func searchDomainWireName(d leapmuxv1.SearchDomain) string {
	for _, entry := range searchDomainTable {
		if entry.domain == d {
			return entry.wire
		}
	}
	return "unknown"
}

func parseSearchSortStrict(raw string) (leapmuxv1.SearchSort, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "best":
		return leapmuxv1.SearchSort_SEARCH_SORT_BEST, nil
	case "newest":
		return leapmuxv1.SearchSort_SEARCH_SORT_NEWEST, nil
	case "oldest":
		return leapmuxv1.SearchSort_SEARCH_SORT_OLDEST, nil
	case "source":
		return leapmuxv1.SearchSort_SEARCH_SORT_SOURCE, nil
	default:
		return leapmuxv1.SearchSort_SEARCH_SORT_UNSPECIFIED, cli.Usagef("unknown sort %q (want best, newest, oldest, source)", raw)
	}
}

func searchSortWireName(s leapmuxv1.SearchSort) string {
	switch s {
	case leapmuxv1.SearchSort_SEARCH_SORT_BEST:
		return "best"
	case leapmuxv1.SearchSort_SEARCH_SORT_NEWEST:
		return "newest"
	case leapmuxv1.SearchSort_SEARCH_SORT_OLDEST:
		return "oldest"
	case leapmuxv1.SearchSort_SEARCH_SORT_SOURCE:
		return "source"
	default:
		return ""
	}
}

func parseSearchRoleToken(raw string) (leapmuxv1.MessageSource, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "user":
		return leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, true
	case "agent", "assistant":
		return leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, true
	case "system", "leapmux":
		return leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, true
	default:
		return leapmuxv1.MessageSource_MESSAGE_SOURCE_UNSPECIFIED, false
	}
}

func searchRoleWireName(src leapmuxv1.MessageSource) string {
	switch src {
	case leapmuxv1.MessageSource_MESSAGE_SOURCE_USER:
		return "user"
	case leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT:
		return "agent"
	case leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX:
		return "system"
	default:
		return ""
	}
}

func searchCaseModeWireName(mode leapmuxv1.SearchCaseMode, hasMode bool) string {
	if !hasMode {
		return ""
	}
	switch mode {
	case leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE:
		return "sensitive"
	case leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_INSENSITIVE:
		return "insensitive"
	case leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART:
		return "smart"
	default:
		return ""
	}
}

func searchProviderWireName(p leapmuxv1.AgentProvider) string {
	name := p.String()
	if !strings.HasPrefix(name, "AGENT_PROVIDER_") {
		return strings.ToLower(name)
	}
	return strings.ToLower(strings.TrimPrefix(name, "AGENT_PROVIDER_"))
}

func searchArtifactKindWireName(k leapmuxv1.ArtifactKind) string {
	name := k.String()
	if !strings.HasPrefix(name, artifactKindPrefix) {
		return strings.ToLower(name)
	}
	return strings.ToLower(strings.TrimPrefix(name, artifactKindPrefix))
}

func parseSearchTimeValue(raw string, now time.Time) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", true
	}
	if strings.HasPrefix(v, "+") {
		return "", false
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return timefmt.Format(t.UTC()), true
	}
	if len(v) == len("2006-01-02") {
		if t, err := time.Parse("2006-01-02", v); err == nil {
			return timefmt.Format(t.UTC()), true
		}
	}
	durRaw := strings.TrimPrefix(v, "-")
	if strings.HasPrefix(durRaw, "+") || durRaw == "" {
		return "", false
	}
	if d, ok := parseRelativeDuration(durRaw); ok {
		return timefmt.Format(now.Add(-d).UTC()), true
	}
	if d, err := time.ParseDuration(durRaw); err == nil && d > 0 {
		return timefmt.Format(now.Add(-d).UTC()), true
	}
	return "", false
}

func parseRelativeDuration(raw string) (time.Duration, bool) {
	if len(raw) < 2 {
		return 0, false
	}
	unit := strings.ToLower(raw[len(raw)-1:])
	numStr := raw[:len(raw)-1]
	amount, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil || amount <= 0 {
		return 0, false
	}
	switch unit {
	case "s":
		return time.Duration(amount) * time.Second, true
	case "m":
		return time.Duration(amount) * time.Minute, true
	case "h":
		return time.Duration(amount) * time.Hour, true
	case "d":
		return time.Duration(amount) * 24 * time.Hour, true
	case "w":
		return time.Duration(amount) * 7 * 24 * time.Hour, true
	default:
		return 0, false
	}
}

func parseBoolToken(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}

// TranslatedSearchFilters holds the normalized client-side translation of all
// 23 filter keys in contracts/search.json, matching frontend filterTranslator.ts.
type TranslatedSearchFilters struct {
	Domains           []leapmuxv1.SearchDomain
	UnknownDomains    []string
	Parts             []string
	Roles             []leapmuxv1.MessageSource
	ExcludeRoles      []leapmuxv1.MessageSource
	InvalidRole       bool
	Workers           []string
	Workspace         string
	Agents            []string
	Providers         []leapmuxv1.AgentProvider
	UnknownProviders  []string
	Repos             []string
	RepoRoots         []string
	Branch            string
	Paths             []string
	IncludeGlobs      []string
	ExcludeGlobs      []string
	Languages         []string
	ArtifactKinds     []leapmuxv1.ArtifactKind
	AllVersions       bool
	Levels            []string
	SinceRFC3339      string
	InvalidSince      string
	BeforeRFC3339     string
	InvalidBefore     string
	IncludeArchived   bool
	IncludeClosed     bool
	IncludeHidden     bool
	IncludeDeleted    bool
	IncludeSuperseded bool
	NoIgnore          bool
	IsDefinition      bool
	CaseMode          leapmuxv1.SearchCaseMode
	HasCaseMode       bool
	WholeWord         bool
	Sort              leapmuxv1.SearchSort
	HasSort           bool
	InvalidSort       string
}

// TranslateSearchFilters translates parsed inline query filters into typed
// request parameters. Every key in contracts/search.json is handled here.
func TranslateSearchFilters(filters []query.Filter, now time.Time) TranslatedSearchFilters {
	var tr TranslatedSearchFilters
	var (
		rawSince  string
		rawBefore string
		rawSort   string
		wordBool  bool
		exactBool bool
		extGlobs  []string
		negPaths  []string
		negExts   []string
	)
	for _, f := range filters {
		key := strings.ToLower(strings.TrimSpace(f.Key))
		val := strings.TrimSpace(f.Value)
		if key == "" || val == "" {
			continue
		}
		switch key {
		case "type":
			if f.Negated {
				continue
			}
			if dom, ok := parseSearchDomainToken(val); ok {
				if !slices.Contains(tr.Domains, dom) {
					tr.Domains = append(tr.Domains, dom)
				}
			} else if !slices.Contains(tr.UnknownDomains, val) {
				tr.UnknownDomains = append(tr.UnknownDomains, val)
			}
		case "in", "part":
			if !f.Negated && !slices.Contains(tr.Parts, val) {
				tr.Parts = append(tr.Parts, val)
			}
		case "role":
			src, ok := parseSearchRoleToken(val)
			if !ok {
				if !f.Negated {
					tr.InvalidRole = true
				}
				continue
			}
			if f.Negated {
				if !slices.Contains(tr.ExcludeRoles, src) {
					tr.ExcludeRoles = append(tr.ExcludeRoles, src)
				}
			} else if !slices.Contains(tr.Roles, src) {
				tr.Roles = append(tr.Roles, src)
			}
		case "worker":
			if !f.Negated && !slices.Contains(tr.Workers, val) {
				tr.Workers = append(tr.Workers, val)
			}
		case "workspace":
			if !f.Negated {
				tr.Workspace = val
			}
		case "agent":
			if !f.Negated && !slices.Contains(tr.Agents, val) {
				tr.Agents = append(tr.Agents, val)
			}
		case "provider":
			if f.Negated {
				continue
			}
			if prov, ok := agentlabels.ParseProvider(val); ok && prov != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
				if !slices.Contains(tr.Providers, prov) {
					tr.Providers = append(tr.Providers, prov)
				}
			} else if !slices.Contains(tr.UnknownProviders, val) {
				tr.UnknownProviders = append(tr.UnknownProviders, val)
			}
		case "repo":
			if f.Negated {
				continue
			}
			if !slices.Contains(tr.Repos, val) {
				tr.Repos = append(tr.Repos, val)
			}
			if (strings.HasPrefix(val, "/") || strings.HasPrefix(val, "~") || strings.HasPrefix(val, ".")) && !slices.Contains(tr.RepoRoots, val) {
				tr.RepoRoots = append(tr.RepoRoots, val)
			}
			level := "repo:" + val
			if !slices.Contains(tr.Levels, level) {
				tr.Levels = append(tr.Levels, level)
			}
		case "branch":
			if !f.Negated {
				tr.Branch = val
			}
		case "path":
			if f.Negated {
				if !slices.Contains(negPaths, val) {
					negPaths = append(negPaths, val)
				}
			} else if !slices.Contains(tr.Paths, val) {
				tr.Paths = append(tr.Paths, val)
			}
		case "ext":
			glob := extFilterToGlob(val)
			if glob == "" {
				continue
			}
			if f.Negated {
				if !slices.Contains(negExts, glob) {
					negExts = append(negExts, glob)
				}
			} else if !slices.Contains(extGlobs, glob) {
				extGlobs = append(extGlobs, glob)
			}
		case "lang":
			if !f.Negated && !slices.Contains(tr.Languages, val) {
				tr.Languages = append(tr.Languages, val)
			}
		case "kind":
			if f.Negated {
				continue
			}
			trimmed := strings.ToLower(val)
			if trimmed == "md" {
				trimmed = "markdown"
			}
			if kind, err := parseArtifactKindToken(trimmed); err == nil && !slices.Contains(tr.ArtifactKinds, kind) {
				tr.ArtifactKinds = append(tr.ArtifactKinds, kind)
			}
		case "versions":
			if !f.Negated && strings.EqualFold(val, "all") {
				tr.AllVersions = true
			}
		case "level":
			if !f.Negated && !slices.Contains(tr.Levels, val) {
				tr.Levels = append(tr.Levels, val)
			}
		case "since":
			if !f.Negated {
				rawSince = val
			}
		case "before":
			if !f.Negated {
				rawBefore = val
			}
		case "is":
			if f.Negated {
				continue
			}
			switch strings.ToLower(val) {
			case "archived":
				tr.IncludeArchived = true
			case "closed":
				tr.IncludeClosed = true
			case "hidden":
				tr.IncludeHidden = true
			case "deleted":
				tr.IncludeDeleted = true
			case "superseded":
				tr.IncludeSuperseded = true
			case "noignore", "unignored":
				tr.NoIgnore = true
			case "definition":
				tr.IsDefinition = true
			}
		case "case":
			if f.Negated {
				continue
			}
			switch strings.ToLower(val) {
			case "sensitive", "exact", "true", "yes":
				tr.CaseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE
				tr.HasCaseMode = true
			case "insensitive", "ignore", "false", "no":
				tr.CaseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_INSENSITIVE
				tr.HasCaseMode = true
			case "smart":
				tr.CaseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART
				tr.HasCaseMode = true
			}
		case "word":
			if !f.Negated {
				wordBool = parseBoolToken(val)
			}
		case "exact":
			if !f.Negated {
				exactBool = parseBoolToken(val)
			}
		case "sort":
			if !f.Negated {
				rawSort = val
			}
		}
	}

	tr.IncludeGlobs = appendUniqueStrings(tr.Paths, extGlobs)
	tr.ExcludeGlobs = appendUniqueStrings(negPaths, negExts)
	tr.WholeWord = wordBool || exactBool

	if rawSince != "" {
		if formatted, ok := parseSearchTimeValue(rawSince, now); ok {
			tr.SinceRFC3339 = formatted
		} else {
			tr.InvalidSince = rawSince
		}
	}
	if rawBefore != "" {
		if formatted, ok := parseSearchTimeValue(rawBefore, now); ok {
			tr.BeforeRFC3339 = formatted
		} else {
			tr.InvalidBefore = rawBefore
		}
	}
	if rawSort != "" {
		if s, err := parseSearchSortStrict(rawSort); err == nil {
			tr.Sort = s
			tr.HasSort = true
		} else {
			tr.InvalidSort = rawSort
		}
	}
	return tr
}

func resolveSearchDomains(typesFlag []string, tr TranslatedSearchFilters) ([]leapmuxv1.SearchDomain, error) {
	if len(typesFlag) == 0 && len(tr.Domains) == 0 && len(tr.UnknownDomains) == 0 {
		return allSearchDomains(), nil
	}
	if len(tr.UnknownDomains) > 0 {
		return nil, cli.Usagef("unknown search domain %q (want chat, code, file, artifact, memory, review, automation)", tr.UnknownDomains[0])
	}
	var out []leapmuxv1.SearchDomain
	for _, tok := range typesFlag {
		dom, ok := parseSearchDomainToken(tok)
		if !ok {
			return nil, cli.Usagef("unknown search domain %q (want chat, code, file, artifact, memory, review, automation)", tok)
		}
		if !slices.Contains(out, dom) {
			out = append(out, dom)
		}
	}
	for _, dom := range tr.Domains {
		if !slices.Contains(out, dom) {
			out = append(out, dom)
		}
	}
	return out, nil
}

func parseArtifactKindsFlag(raw []string) []leapmuxv1.ArtifactKind {
	var out []leapmuxv1.ArtifactKind
	for _, k := range raw {
		trimmed := strings.ToLower(strings.TrimSpace(k))
		if trimmed == "md" {
			trimmed = "markdown"
		}
		if kind, err := parseArtifactKindToken(trimmed); err == nil && !slices.Contains(out, kind) {
			out = append(out, kind)
		}
	}
	return out
}

func extFilterToGlob(ext string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(ext), ".")
	if clean == "" {
		return ""
	}
	return "**/*." + clean
}

func appendUniqueStrings(base, extra []string) []string {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, s := range base {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, s := range extra {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
