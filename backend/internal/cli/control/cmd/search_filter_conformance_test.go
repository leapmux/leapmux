package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/search/query"
)

type filterConformanceCorpus struct {
	NowRFC3339 string                  `json:"now_rfc3339"`
	Cases      []filterConformanceCase `json:"cases"`
}

type filterConformanceCase struct {
	Name   string                    `json:"name"`
	Input  string                    `json:"input"`
	Expect filterConformanceExpected `json:"expect"`
}

type filterConformanceExpected struct {
	Domains           []string `json:"domains"`
	UnknownDomains    []string `json:"unknown_domains"`
	Parts             []string `json:"parts"`
	Roles             []string `json:"roles"`
	ExcludeRoles      []string `json:"exclude_roles"`
	InvalidRole       bool     `json:"invalid_role"`
	Workers           []string `json:"workers"`
	Workspace         string   `json:"workspace"`
	Agents            []string `json:"agents"`
	Providers         []string `json:"providers"`
	UnknownProviders  []string `json:"unknown_providers"`
	Repos             []string `json:"repos"`
	RepoRoots         []string `json:"repo_roots"`
	Branch            string   `json:"branch"`
	Paths             []string `json:"paths"`
	IncludeGlobs      []string `json:"include_globs"`
	ExcludeGlobs      []string `json:"exclude_globs"`
	Languages         []string `json:"languages"`
	ArtifactKinds     []string `json:"artifact_kinds"`
	AllVersions       bool     `json:"all_versions"`
	Levels            []string `json:"levels"`
	SinceRFC3339      string   `json:"since_rfc3339"`
	InvalidSince      string   `json:"invalid_since"`
	BeforeRFC3339     string   `json:"before_rfc3339"`
	InvalidBefore     string   `json:"invalid_before"`
	IncludeArchived   bool     `json:"include_archived"`
	IncludeClosed     bool     `json:"include_closed"`
	IncludeHidden     bool     `json:"include_hidden"`
	IncludeDeleted    bool     `json:"include_deleted"`
	IncludeSuperseded bool     `json:"include_superseded"`
	NoIgnore          bool     `json:"no_ignore"`
	IsDefinition      bool     `json:"is_definition"`
	CaseMode          string   `json:"case_mode"`
	WholeWord         bool     `json:"whole_word"`
	Sort              string   `json:"sort"`
	InvalidSort       string   `json:"invalid_sort"`
}

func translatedToExpected(tr TranslatedSearchFilters) filterConformanceExpected {
	var domains []string
	for _, d := range tr.Domains {
		domains = append(domains, searchDomainWireName(d))
	}
	var roles []string
	for _, r := range tr.Roles {
		roles = append(roles, searchRoleWireName(r))
	}
	var excludeRoles []string
	for _, r := range tr.ExcludeRoles {
		excludeRoles = append(excludeRoles, searchRoleWireName(r))
	}
	var providers []string
	for _, p := range tr.Providers {
		providers = append(providers, searchProviderWireName(p))
	}
	var kinds []string
	for _, k := range tr.ArtifactKinds {
		kinds = append(kinds, searchArtifactKindWireName(k))
	}
	return filterConformanceExpected{
		Domains:           domains,
		UnknownDomains:    tr.UnknownDomains,
		Parts:             tr.Parts,
		Roles:             roles,
		ExcludeRoles:      excludeRoles,
		InvalidRole:       tr.InvalidRole,
		Workers:           tr.Workers,
		Workspace:         tr.Workspace,
		Agents:            tr.Agents,
		Providers:         providers,
		UnknownProviders:  tr.UnknownProviders,
		Repos:             tr.Repos,
		RepoRoots:         tr.RepoRoots,
		Branch:            tr.Branch,
		Paths:             tr.Paths,
		IncludeGlobs:      tr.IncludeGlobs,
		ExcludeGlobs:      tr.ExcludeGlobs,
		Languages:         tr.Languages,
		ArtifactKinds:     kinds,
		AllVersions:       tr.AllVersions,
		Levels:            tr.Levels,
		SinceRFC3339:      tr.SinceRFC3339,
		InvalidSince:      tr.InvalidSince,
		BeforeRFC3339:     tr.BeforeRFC3339,
		InvalidBefore:     tr.InvalidBefore,
		IncludeArchived:   tr.IncludeArchived,
		IncludeClosed:     tr.IncludeClosed,
		IncludeHidden:     tr.IncludeHidden,
		IncludeDeleted:    tr.IncludeDeleted,
		IncludeSuperseded: tr.IncludeSuperseded,
		NoIgnore:          tr.NoIgnore,
		IsDefinition:      tr.IsDefinition,
		CaseMode:          searchCaseModeWireName(tr.CaseMode, tr.HasCaseMode),
		WholeWord:         tr.WholeWord,
		Sort:              searchSortWireName(tr.Sort),
		InvalidSort:       tr.InvalidSort,
	}
}

func TestSearchFilterConformance_Altitude9AndDesign15(t *testing.T) {
	t.Parallel()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	fixturePath := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "../../../../../testdata/search_filter_conformance.json"))
	raw, err := os.ReadFile(fixturePath)
	require.NoError(t, err)

	var corpus filterConformanceCorpus
	require.NoError(t, json.Unmarshal(raw, &corpus))
	now, err := time.Parse(time.RFC3339Nano, corpus.NowRFC3339)
	require.NoError(t, err)

	seenKeys := make(map[string]struct{})
	for _, tc := range corpus.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			parsed := query.Parse(tc.Input)
			require.Empty(t, parsed.Error, "input %q", tc.Input)
			for _, f := range parsed.Filters {
				seenKeys[f.Key] = struct{}{}
			}
			got := translatedToExpected(TranslateSearchFilters(parsed.Filters, now))
			assert.Equal(t, tc.Expect, got)
		})
	}

	// ALTITUDE-9: every key in contracts/search.json must be exercised by the conformance corpus.
	for _, key := range contracts.SearchFilterKeys {
		assert.Contains(t, seenKeys, key, "conformance corpus must cover filter key %q from contracts/search.json", key)
	}

	// DESIGN-15: every domain token in contracts/search.json must resolve cleanly.
	for _, tok := range contracts.SearchDomainTokens {
		_, resolved := parseSearchDomainToken(tok)
		assert.True(t, resolved, "searchDomainTable must recognize contract token %q", tok)
	}
}
