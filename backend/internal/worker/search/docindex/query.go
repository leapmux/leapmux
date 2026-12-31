package docindex

import (
	"container/list"
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/query"
)

const commonTermDocFreqCap = 50000

// Candidate represents one matched document from search.db (or live pending
// merge) along with its match tier and per-term statistics for Distributed BM25.
type Candidate struct {
	Domain        leapmuxv1.SearchDocDomain
	SourceID      string
	ParentID      string
	WorkspaceID   string
	Provider      leapmuxv1.AgentProvider
	Flags         int
	SourceVersion string
	CreatedAtMs   int64
	UpdatedAtMs   int64
	TokenLen      uint32
	MatchTier     uint32
	TermFreqs     map[string]uint32
	ExactPhrase   bool
	FromPending   bool
}

// SearchOptions configures a document search over search.db + live pending rows.
type SearchOptions struct {
	Domains         []leapmuxv1.SearchDocDomain
	Parsed          query.ParsedQuery
	WorkspaceID     string
	ParentIDs       []string
	Providers       []leapmuxv1.AgentProvider
	IncludeArchived bool
	IncludeHidden   bool
	IncludeClosed   bool
	AllVersions     bool
	SinceMs         int64
	BeforeMs        int64
	Limit           int
	StatsOnly       bool
}

// SearchResult holds matched candidates, corpus stats, and freshness flags.
type SearchResult struct {
	Candidates   []Candidate
	CorpusStats  *leapmuxv1.SearchCorpusStats
	Approximate  bool
	IndexWarming bool
}

// Search executes the 4-tier query plan against search.db, merges bounded live
// pending rows from worker.db's search_dirty table, and returns corpus stats.
func (s *Store) Search(ctx context.Context, opts SearchOptions) (SearchResult, error) {
	s.mu.RLock()
	r := s.reader
	owner := s.ownerUserID
	paused := s.paused
	backfillDone := s.backfillDone
	s.mu.RUnlock()

	res := SearchResult{
		CorpusStats:  &leapmuxv1.SearchCorpusStats{},
		IndexWarming: !backfillDone || paused,
	}
	if r == nil || owner == "" {
		return res, nil
	}

	queryTerms := normalizedPositiveTerms(opts.Parsed)
	stats, err := s.computeCorpusStats(ctx, r, opts.Domains, queryTerms)
	if err != nil {
		return res, err
	}
	res.CorpusStats = stats
	if opts.StatsOnly {
		return res, nil
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = contracts.SearchDefaultLimit
	}
	fetchLimit := max(limit*4, 128)

	// Check whether any query term exceeds commonTermDocFreqCap; if so, cap scan
	// to the newest commonTermDocFreqCap documents and flag approximate=true.
	useCommonWindowCap := false
	for _, df := range stats.DocFreqs {
		if int(df.Count) > commonTermDocFreqCap {
			useCommonWindowCap = true
			res.Approximate = true
			break
		}
	}

	seen := make(map[string]Candidate)
	if opts.Parsed.Expr == nil {
		// Filter-only search: return newest matching rows directly from search_docs.
		cands, err := s.queryFilterOnly(ctx, r, opts, fetchLimit)
		if err != nil {
			return res, err
		}
		for _, c := range cands {
			seen[c.SourceID] = c
		}
	} else {
		// Tier 1 / Tier 2: exact normalized FTS5 match.
		tier1Expr := buildFTSQuery(ctx, r, s.vocabCache, opts.Parsed.Expr, 1)
		if tier1Expr == "" {
			// Expression cannot be narrowed safely via FTS5 (e.g., alternation/short-literal
			// regex or purely negative query); fall back to bounded metadata-filtered scan
			// for authoritative verification.
			cands, err := s.queryFilterOnly(ctx, r, opts, fetchLimit)
			if err != nil {
				return res, err
			}
			for _, c := range cands {
				seen[c.SourceID] = c
			}
		} else {
			cands, err := s.runFTSQuery(ctx, r, opts, tier1Expr, 1, fetchLimit, useCommonWindowCap)
			if err != nil {
				return res, err
			}
			for _, c := range cands {
				if _, ok := seen[c.SourceID]; !ok {
					seen[c.SourceID] = c
				}
			}
			// Tier 3: stems + Korean particle alternatives + Chinese SC<->TC folding
			if len(seen) < limit {
				if ftsExpr := buildFTSQuery(ctx, r, s.vocabCache, opts.Parsed.Expr, 3); ftsExpr != "" && ftsExpr != tier1Expr {
					cands, err := s.runFTSQuery(ctx, r, opts, ftsExpr, 3, fetchLimit, useCommonWindowCap)
					if err != nil {
						return res, fmt.Errorf("tier 3 query %q: %w", ftsExpr, err)
					}
					for _, c := range cands {
						if _, ok := seen[c.SourceID]; !ok {
							seen[c.SourceID] = c
						}
					}
				}
			}
			// Tier 4: checked-compound trigrams from search_vocab_tri (for terms len >= 5)
			if len(seen) < limit {
				if ftsExpr := buildFTSQuery(ctx, r, s.vocabCache, opts.Parsed.Expr, 4); ftsExpr != "" && ftsExpr != tier1Expr {
					cands, err := s.runFTSQuery(ctx, r, opts, ftsExpr, 4, fetchLimit, useCommonWindowCap)
					if err != nil {
						return res, fmt.Errorf("tier 4 query %q: %w", ftsExpr, err)
					}
					for _, c := range cands {
						if _, ok := seen[c.SourceID]; !ok {
							seen[c.SourceID] = c
						}
					}
				}
			}
		}
	}

	// Merge live pending rows from worker.db search_dirty (bounded by SearchPendingMergeMaxRows).
	if s.workerDB != nil {
		pendingApprox, err := s.mergePendingRows(ctx, owner, opts, seen)
		if err != nil {
			return res, err
		}
		if pendingApprox {
			res.Approximate = true
			res.IndexWarming = true
		}
	}

	out := make([]Candidate, 0, len(seen))
	for _, c := range seen {
		out = append(out, c)
	}
	res.Candidates = out
	return res, nil
}

func (s *Store) computeCorpusStats(ctx context.Context, r *sql.DB, domains []leapmuxv1.SearchDocDomain, terms []string) (*leapmuxv1.SearchCorpusStats, error) {
	stats := &leapmuxv1.SearchCorpusStats{}
	where, args := domainFilterSQL(domains)
	row := r.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(token_len), 0) FROM search_docs WHERE `+where, args...)
	if err := row.Scan(&stats.DocCount, &stats.TotalTokenLen); err != nil {
		return nil, err
	}
	for _, term := range terms {
		var df uint32
		_ = r.QueryRowContext(ctx, `SELECT doc_freq FROM search_vocab WHERE term = ?`, term).Scan(&df)
		stats.DocFreqs = append(stats.DocFreqs, &leapmuxv1.SearchTermCount{
			Term:  term,
			Count: df,
		})
	}
	return stats, nil
}

func (s *Store) queryFilterOnly(ctx context.Context, r *sql.DB, opts SearchOptions, limit int) ([]Candidate, error) {
	where, args := buildMetaWhereSQL(opts, "d")
	args = append(args, limit)
	rows, err := r.QueryContext(ctx, `
		SELECT d.domain, d.source_id, d.parent_id, d.workspace_id, d.provider, d.flags,
		       d.source_version, d.created_at_ms, d.updated_at_ms, d.token_len
		FROM search_docs d
		WHERE `+where+`
		ORDER BY d.updated_at_ms DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanCandidates(rows, 1)
}

func (s *Store) runFTSQuery(ctx context.Context, r *sql.DB, opts SearchOptions, ftsMatch string, tier uint32, limit int, useCommonWindowCap bool) ([]Candidate, error) {
	where, args := buildMetaWhereSQL(opts, "d")
	var querySQL string
	allArgs := make([]any, 0, len(args)+3)
	if useCommonWindowCap {
		// Restrict scan to the newest commonTermDocFreqCap matching metadata rows.
		allArgs = append(allArgs, args...)
		allArgs = append(allArgs, commonTermDocFreqCap, ftsMatch, limit)
		querySQL = `
			WITH recent_docs AS (
				SELECT d.doc_id, d.domain, d.source_id, d.parent_id, d.workspace_id, d.provider, d.flags,
				       d.source_version, d.created_at_ms, d.updated_at_ms, d.token_len
				FROM search_docs d
				WHERE ` + where + `
				ORDER BY d.updated_at_ms DESC
				LIMIT ?
			)
			SELECT d.domain, d.source_id, d.parent_id, d.workspace_id, d.provider, d.flags,
			       d.source_version, d.created_at_ms, d.updated_at_ms, d.token_len
			FROM search_fts f
			JOIN recent_docs d ON d.doc_id = f.rowid
			WHERE search_fts MATCH ?
			ORDER BY d.updated_at_ms DESC
			LIMIT ?`
	} else {
		allArgs = append(allArgs, ftsMatch)
		allArgs = append(allArgs, args...)
		allArgs = append(allArgs, limit)
		querySQL = `
			SELECT d.domain, d.source_id, d.parent_id, d.workspace_id, d.provider, d.flags,
			       d.source_version, d.created_at_ms, d.updated_at_ms, d.token_len
			FROM search_fts f
			JOIN search_docs d ON d.doc_id = f.rowid
			WHERE search_fts MATCH ? AND ` + where + `
			ORDER BY d.updated_at_ms DESC
			LIMIT ?`
	}
	rows, err := r.QueryContext(ctx, querySQL, allArgs...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanCandidates(rows, tier)
}

func scanCandidates(rows *sql.Rows, tier uint32) ([]Candidate, error) {
	var out []Candidate
	for rows.Next() {
		var c Candidate
		var dom, prov int32
		if err := rows.Scan(&dom, &c.SourceID, &c.ParentID, &c.WorkspaceID, &prov,
			&c.Flags, &c.SourceVersion, &c.CreatedAtMs, &c.UpdatedAtMs, &c.TokenLen); err != nil {
			return nil, err
		}
		c.Domain = leapmuxv1.SearchDocDomain(dom)
		c.Provider = leapmuxv1.AgentProvider(prov)
		c.MatchTier = tier
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) mergePendingRows(ctx context.Context, owner string, opts SearchOptions, seen map[string]Candidate) (bool, error) {
	var kinds []int
	for _, d := range opts.Domains {
		switch d {
		case leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT:
			kinds = append(kinds, int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE))
		case leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT:
			kinds = append(kinds, int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_REVISION))
		case leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP:
			kinds = append(kinds, int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP))
		case leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_UNSPECIFIED:
		}
	}
	if len(kinds) == 0 {
		return false, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",")
	args := make([]any, 0, len(kinds)+1)
	for _, k := range kinds {
		args = append(args, k)
	}
	capLimit := contracts.SearchPendingMergeMaxRows + 1
	args = append(args, capLimit)

	rows, err := s.workerDB.QueryContext(ctx,
		`SELECT kind, source_id FROM search_dirty WHERE kind IN (`+placeholders+`) ORDER BY ticket DESC LIMIT ?`, args...)
	if err != nil {
		return false, err
	}
	type pendingItem struct {
		kind     leapmuxv1.SearchDirtyKind
		sourceID string
	}
	var items []pendingItem
	for rows.Next() {
		var k int32
		var id string
		if err := rows.Scan(&k, &id); err != nil {
			_ = rows.Close()
			return false, err
		}
		items = append(items, pendingItem{kind: leapmuxv1.SearchDirtyKind(k), sourceID: id})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, err
	}
	_ = rows.Close()

	overflow := false
	if len(items) > contracts.SearchPendingMergeMaxRows {
		overflow = true
		items = items[:contracts.SearchPendingMergeMaxRows]
	}

	q := gendb.New(s.workerDB)
	for _, it := range items {
		var doc DocInput
		var exists bool
		switch it.kind {
		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE:
			doc, exists, err = s.loadMessageDoc(ctx, it.sourceID)
		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_REVISION:
			doc, _, exists, err = s.loadArtifactRevisionDoc(ctx, owner, it.sourceID)
		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP:
			doc, exists, err = s.loadArtifactGroupDoc(ctx, q, owner, it.sourceID)
		default:
			continue
		}
		if err != nil {
			continue
		}
		if !exists {
			delete(seen, it.sourceID)
			continue
		}
		if !docMatchesMetaFilters(doc, opts) {
			delete(seen, it.sourceID)
			continue
		}
		combined := strings.Join([]string{doc.Title, doc.Path, doc.Identifier, doc.Body, doc.Auxiliary}, "\n")
		if opts.Parsed.Expr != nil && !MatchesExpression(combined, opts.Parsed.Expr, false) {
			delete(seen, it.sourceID)
			continue
		}
		seen[doc.SourceID] = Candidate{
			Domain:        doc.Domain,
			SourceID:      doc.SourceID,
			ParentID:      doc.ParentID,
			WorkspaceID:   doc.WorkspaceID,
			Provider:      doc.Provider,
			Flags:         doc.Flags,
			SourceVersion: doc.SourceVersion,
			CreatedAtMs:   doc.CreatedAtMs,
			UpdatedAtMs:   doc.UpdatedAtMs,
			TokenLen:      uint32(len(analyze.Tokenize(combined))),
			MatchTier:     1,
			FromPending:   true,
		}
	}
	return overflow, nil
}

func docMatchesMetaFilters(doc DocInput, opts SearchOptions) bool {
	if !opts.IncludeArchived && (doc.Flags&FlagArchived) != 0 {
		return false
	}
	if !opts.IncludeHidden && (doc.Flags&FlagHidden) != 0 {
		return false
	}
	if !opts.IncludeClosed && (doc.Flags&FlagClosed) != 0 {
		return false
	}
	if doc.Domain == leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT && !opts.AllVersions && (doc.Flags&FlagLatestVersion) == 0 {
		return false
	}
	if opts.WorkspaceID != "" && doc.WorkspaceID != opts.WorkspaceID {
		return false
	}
	if len(opts.ParentIDs) > 0 && !slices.Contains(opts.ParentIDs, doc.ParentID) {
		return false
	}
	if len(opts.Providers) > 0 && !slices.Contains(opts.Providers, doc.Provider) {
		return false
	}
	if opts.SinceMs > 0 && doc.UpdatedAtMs < opts.SinceMs {
		return false
	}
	if opts.BeforeMs > 0 && doc.UpdatedAtMs > opts.BeforeMs {
		return false
	}
	return true
}

func buildMetaWhereSQL(opts SearchOptions, alias string) (string, []any) {
	where, args := domainFilterSQLWithAlias(opts.Domains, alias)
	clauses := []string{where}
	if !opts.IncludeArchived {
		clauses = append(clauses, fmt.Sprintf("(%s.flags & %d) = 0", alias, FlagArchived))
	}
	if !opts.IncludeHidden {
		clauses = append(clauses, fmt.Sprintf("(%s.flags & %d) = 0", alias, FlagHidden))
	}
	if !opts.IncludeClosed {
		clauses = append(clauses, fmt.Sprintf("(%s.flags & %d) = 0", alias, FlagClosed))
	}
	if !opts.AllVersions && slices.Contains(opts.Domains, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT) {
		clauses = append(clauses, fmt.Sprintf("(%s.domain <> %d OR (%s.flags & %d) <> 0)",
			alias, int(leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT), alias, FlagLatestVersion))
	}
	if opts.WorkspaceID != "" {
		clauses = append(clauses, alias+".workspace_id = ?")
		args = append(args, opts.WorkspaceID)
	}
	if len(opts.ParentIDs) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(opts.ParentIDs)), ",")
		clauses = append(clauses, alias+".parent_id IN ("+ph+")")
		for _, id := range opts.ParentIDs {
			args = append(args, id)
		}
	}
	if len(opts.Providers) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(opts.Providers)), ",")
		clauses = append(clauses, alias+".provider IN ("+ph+")")
		for _, p := range opts.Providers {
			args = append(args, int(p))
		}
	}
	if opts.SinceMs > 0 {
		clauses = append(clauses, alias+".updated_at_ms >= ?")
		args = append(args, opts.SinceMs)
	}
	if opts.BeforeMs > 0 {
		clauses = append(clauses, alias+".updated_at_ms <= ?")
		args = append(args, opts.BeforeMs)
	}
	return strings.Join(clauses, " AND "), args
}

func domainFilterSQL(domains []leapmuxv1.SearchDocDomain) (string, []any) {
	return domainFilterSQLWithAlias(domains, "")
}

func domainFilterSQLWithAlias(domains []leapmuxv1.SearchDocDomain, alias string) (string, []any) {
	col := "domain"
	if alias != "" {
		col = alias + ".domain"
	}
	if len(domains) == 0 {
		return "1=1", nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(domains)), ",")
	args := make([]any, 0, len(domains))
	for _, d := range domains {
		args = append(args, int(d))
	}
	return col + " IN (" + ph + ")", args
}

func normalizedPositiveTerms(parsed query.ParsedQuery) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, raw := range parsed.PositiveTerms {
		for _, tok := range analyze.TokenizeQuery(raw) {
			if _, ok := seen[tok]; !ok {
				seen[tok] = struct{}{}
				out = append(out, tok)
			}
		}
	}
	return out
}

func buildFTSQuery(ctx context.Context, r *sql.DB, cache *termLRU, node *query.Node, tier int) string {
	if node == nil {
		return ""
	}
	switch node.Kind {
	case query.NodeAnd:
		var pos, neg []string
		for _, ch := range node.Children {
			if ch.Kind == query.NodeNot && len(ch.Children) == 1 {
				inner := ch.Children[0]
				switch inner.Kind {
				case query.NodePhrase:
					// Use adjacent phrase match in FTS5 NOT so non-adjacent occurrences are
					// never falsely excluded; authoritative MatchesExpression enforces exactness.
					if toks := analyze.TokenizeQuery(inner.Value); len(toks) > 0 {
						neg = append(neg, quoteFTSPhrase(toks))
					}
				case query.NodeRegex:
					// Regex FTS narrowing is a superset; leave negated regex to MatchesExpression.
				default:
					if sub := buildFTSQuery(ctx, r, cache, inner, 1); sub != "" {
						neg = append(neg, sub)
					}
				}
				continue
			}
			if sub := buildFTSQuery(ctx, r, cache, ch, tier); sub != "" {
				pos = append(pos, "("+sub+")")
			}
		}
		if len(pos) == 0 {
			return ""
		}
		expr := strings.Join(pos, " AND ")
		for _, n := range neg {
			expr = "(" + expr + ") NOT (" + n + ")"
		}
		return expr

	case query.NodeOr:
		var parts []string
		for _, ch := range node.Children {
			sub := buildFTSQuery(ctx, r, cache, ch, tier)
			if sub == "" {
				// Any branch that cannot be narrowed in FTS5 forces the whole OR
				// expression to fall back to bounded metadata scan rather than drop hits.
				return ""
			}
			parts = append(parts, "("+sub+")")
		}
		return strings.Join(parts, " OR ")

	case query.NodeNot:
		return ""

	case query.NodePhrase:
		// Index-time expansions (camelCase parts, German umlaut dual forms, CJK/Hangul
		// bigrams) sit inline in search_fts, so FTS5 adjacent phrase queries miss valid
		// phrases. Match tokens with AND (including query alternatives) in FTS5 and enforce
		// strict ordered/contiguous phrase adjacency in MatchesExpression.
		primary := buildGroupsANDExpr(analyze.TokenizeQueryWithAlternatives(node.Value))
		if tier < 3 {
			return primary
		}
		var branches []string
		seenBranches := map[string]struct{}{}
		addBranch := func(expr string) {
			if expr == "" {
				return
			}
			if _, ok := seenBranches[expr]; ok {
				return
			}
			seenBranches[expr] = struct{}{}
			branches = append(branches, "("+expr+")")
		}
		addBranch(primary)
		for _, variant := range analyze.ChineseScriptVariants(node.Value) {
			addBranch(buildGroupsANDExpr(analyze.TokenizeQueryWithAlternatives(variant)))
		}
		if len(branches) <= 1 {
			return primary
		}
		return strings.Join(branches, " OR ")

	case query.NodeTerm:
		buildTokensExpr := func(raw string, expandTier int) string {
			groups := analyze.TokenizeQueryWithAlternatives(raw)
			if len(groups) == 0 {
				return ""
			}
			var subExprs []string
			for _, grp := range groups {
				seenTok := make(map[string]struct{}, len(grp))
				var expanded []string
				for _, tok := range grp {
					for _, e := range expandTermForTier(ctx, r, cache, tok, expandTier) {
						if _, dup := seenTok[e]; dup {
							continue
						}
						seenTok[e] = struct{}{}
						expanded = append(expanded, e)
					}
				}
				if len(expanded) == 1 {
					subExprs = append(subExprs, quoteFTSToken(expanded[0]))
				} else if len(expanded) > 1 {
					quoted := make([]string, len(expanded))
					for i, e := range expanded {
						quoted[i] = quoteFTSToken(e)
					}
					subExprs = append(subExprs, "("+strings.Join(quoted, " OR ")+")")
				}
			}
			return strings.Join(subExprs, " AND ")
		}

		primary := buildTokensExpr(node.Value, tier)
		if tier < 3 {
			return primary
		}
		var branches []string
		if primary != "" {
			branches = append(branches, "("+primary+")")
		}
		seenBranches := map[string]struct{}{primary: {}}
		addWholeAlt := func(alt string) {
			if alt == "" || alt == node.Value {
				return
			}
			// Build exact bigram+token FTS expression for the whole alternative root/script variant.
			altExpr := buildTokensExpr(alt, 1)
			if altExpr == "" {
				return
			}
			if _, ok := seenBranches[altExpr]; ok {
				return
			}
			seenBranches[altExpr] = struct{}{}
			branches = append(branches, "("+altExpr+")")
		}
		for _, root := range analyze.KoreanParticleAlternatives(node.Value) {
			addWholeAlt(root)
		}
		for _, variant := range analyze.ChineseScriptVariants(node.Value) {
			addWholeAlt(variant)
		}
		if len(branches) == 1 {
			return primary
		}
		return strings.Join(branches, " OR ")

	case query.NodeRegex:
		return buildRegexFTSQuery(ctx, r, node.Value)
	}
	return ""
}

func buildGroupsANDExpr(groups [][]string) string {
	if len(groups) == 0 {
		return ""
	}
	subExprs := make([]string, 0, len(groups))
	for _, grp := range groups {
		if len(grp) == 1 {
			subExprs = append(subExprs, quoteFTSToken(grp[0]))
		} else if len(grp) > 1 {
			quoted := make([]string, len(grp))
			for i, tok := range grp {
				quoted[i] = quoteFTSToken(tok)
			}
			subExprs = append(subExprs, "("+strings.Join(quoted, " OR ")+")")
		}
	}
	return strings.Join(subExprs, " AND ")
}

func expandTermForTier(ctx context.Context, r *sql.DB, cache *termLRU, tok string, tier int) []string {
	if tier <= 2 {
		return []string{tok}
	}
	cacheKey := fmt.Sprintf("%d:%s", tier, tok)
	if cached, ok := cache.Get(cacheKey); ok {
		return cached
	}
	seen := map[string]struct{}{tok: {}}
	out := []string{tok}
	add := func(t string) {
		if t == "" {
			return
		}
		if _, ok := seen[t]; ok || len(out) >= 24 {
			return
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}

	// Tier 3: stems (Korean particle roots and Chinese SC<->TC variants are
	// expanded at the whole-term level in buildFTSQuery so bigrams stay coupled).
	for _, st := range analyze.StemAll(tok) {
		rows, err := r.QueryContext(ctx, `
			SELECT v.term FROM search_vocab_stems s
			JOIN search_vocab v ON v.term_id = s.term_id
			WHERE s.lang = ? AND s.stem = ?
			ORDER BY v.doc_freq DESC LIMIT 12`, st.Lang, st.Stem)
		if err == nil {
			for rows.Next() {
				var term string
				if rows.Scan(&term) == nil {
					add(term)
				}
			}
			_ = rows.Err()
			_ = rows.Close()
		}
	}

	// Tier 4: checked-compound trigrams from search_vocab_tri for Latin words len >= 5.
	// Require the remaining compound portion (prefix or suffix) to ALSO exist in search_vocab
	// so "table" never matches "comfortable" while "datenbank" matches "datenbankverbindung".
	if tier >= 4 && len([]rune(tok)) >= 5 && !analyze.IsCJKOrHangul(tok) {
		rows, err := r.QueryContext(ctx, `
			SELECT v.term FROM search_vocab_tri t
			JOIN search_vocab v ON v.term_id = t.rowid
			WHERE search_vocab_tri MATCH ?
			ORDER BY v.doc_freq DESC LIMIT 32`, quoteFTSToken(tok))
		if err == nil {
			var candidates []string
			for rows.Next() {
				var term string
				if rows.Scan(&term) == nil && term != tok && len(term) > len(tok) {
					candidates = append(candidates, term)
				}
			}
			_ = rows.Err()
			_ = rows.Close()
			for _, cand := range candidates {
				if isCheckedCompound(ctx, r, cand, tok) {
					add(cand)
				}
			}
		}
	}

	cache.Put(cacheKey, out)
	return out
}

func isCheckedCompound(ctx context.Context, r *sql.DB, compound, queryTerm string) bool {
	prefix, suffix, ok := strings.Cut(compound, queryTerm)
	if !ok {
		return false
	}
	// Check that each non-empty remainder is itself a real vocabulary word (or German linking-s + word).
	checkRemainder := func(rem string) bool {
		if rem == "" {
			return true
		}
		if len(rem) < 3 {
			return false
		}
		var exists int
		if err := r.QueryRowContext(ctx, `SELECT 1 FROM search_vocab WHERE term = ? LIMIT 1`, rem).Scan(&exists); err == nil {
			return true
		}
		// German Fugenelement (e.g., verbindungs... -> verbindung + s + ...)
		if strings.HasPrefix(rem, "s") && len(rem) >= 4 {
			if err := r.QueryRowContext(ctx, `SELECT 1 FROM search_vocab WHERE term = ? LIMIT 1`, rem[1:]).Scan(&exists); err == nil {
				return true
			}
		}
		if strings.HasSuffix(rem, "s") && len(rem) >= 4 {
			if err := r.QueryRowContext(ctx, `SELECT 1 FROM search_vocab WHERE term = ? LIMIT 1`, rem[:len(rem)-1]).Scan(&exists); err == nil {
				return true
			}
		}
		return false
	}
	return checkRemainder(prefix) && checkRemainder(suffix)
}

func quoteFTSToken(tok string) string {
	return `"` + strings.ReplaceAll(tok, `"`, `""`) + `"`
}

func quoteFTSPhrase(toks []string) string {
	cleaned := make([]string, len(toks))
	for i, t := range toks {
		cleaned[i] = strings.ReplaceAll(t, `"`, `""`)
	}
	return `"` + strings.Join(cleaned, " ") + `"`
}

const (
	maxRegexVocabTerms  = 32
	maxRegexAltBranches = 16
)

// buildRegexFTSQuery parses pattern with regexp/syntax to build a sound FTS5
// candidate-narrowing expression (via search_vocab_tri for substring safety on
// Latin literals and 2-rune bigrams for CJK/Hangul). Returns "" whenever the
// regex has no safe FTS narrowing, causing Store.Search to fall back to bounded
// metadata-filtered scanning.
func buildRegexFTSQuery(ctx context.Context, r *sql.DB, pattern string) string {
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return ""
	}
	re = re.Simplify()
	return regexNodeToFTS(ctx, r, re)
}

func regexNodeToFTS(ctx context.Context, r *sql.DB, re *syntax.Regexp) string {
	if re == nil {
		return ""
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return ""
		}
		return regexLiteralToFTS(ctx, r, string(re.Rune))
	case syntax.OpCapture, syntax.OpPlus:
		if len(re.Sub) == 1 {
			return regexNodeToFTS(ctx, r, re.Sub[0])
		}
	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return regexNodeToFTS(ctx, r, re.Sub[0])
		}
	case syntax.OpConcat:
		var parts []string
		var cur strings.Builder
		flush := func() {
			if cur.Len() > 0 {
				if sub := regexLiteralToFTS(ctx, r, cur.String()); sub != "" {
					parts = append(parts, "("+sub+")")
				}
				cur.Reset()
			}
		}
		for _, sub := range re.Sub {
			if sub.Op == syntax.OpLiteral && len(sub.Rune) > 0 {
				cur.WriteString(string(sub.Rune))
				continue
			}
			flush()
			if expr := regexNodeToFTS(ctx, r, sub); expr != "" {
				parts = append(parts, "("+expr+")")
			}
		}
		flush()
		return strings.Join(parts, " AND ")
	case syntax.OpAlternate:
		if len(re.Sub) == 0 || len(re.Sub) > maxRegexAltBranches {
			return ""
		}
		parts := make([]string, 0, len(re.Sub))
		for _, sub := range re.Sub {
			expr := regexNodeToFTS(ctx, r, sub)
			if expr == "" {
				return ""
			}
			parts = append(parts, "("+expr+")")
		}
		return strings.Join(parts, " OR ")
	default:
	}
	return ""
}

func regexLiteralToFTS(ctx context.Context, r *sql.DB, lit string) string {
	groups := analyze.TokenizeQueryWithAlternatives(lit)
	if len(groups) == 0 {
		return ""
	}
	var clauses []string
	for _, grp := range groups {
		tok := grp[0]
		if analyze.IsCJKOrHangul(tok) {
			runes := []rune(tok)
			if len(runes) < 2 {
				continue
			}
			if len(runes) == 2 {
				clauses = append(clauses, quoteFTSToken(tok))
				continue
			}
			// Split 3+ rune Hangul literals into 2-rune bigrams so they match inside
			// particle-inflected words too.
			bgs := analyze.CJKBigramTokens(tok)
			for _, bg := range bgs {
				clauses = append(clauses, quoteFTSToken(bg))
			}
			continue
		}
		if len([]rune(tok)) < 3 {
			continue
		}
		// Match any vocabulary token containing tok as a substring via search_vocab_tri
		// so partial-word literals like /colou?r/ ("colo") or /foo(bar)?/ ("foo") match
		// both "color"/"colour" and "foo"/"foobar".
		rows, err := r.QueryContext(ctx, `
			SELECT v.term FROM search_vocab_tri t
			JOIN search_vocab v ON v.term_id = t.rowid
			WHERE search_vocab_tri MATCH ?
			ORDER BY v.doc_freq DESC LIMIT ?`, quoteFTSToken(tok), maxRegexVocabTerms+1)
		if err != nil {
			continue
		}
		var matched []string
		for rows.Next() {
			var term string
			if rows.Scan(&term) == nil {
				matched = append(matched, term)
			}
		}
		_ = rows.Err()
		_ = rows.Close()
		if len(matched) > maxRegexVocabTerms {
			// Too many matching vocab terms to enumerate safely; fall back to metadata scan.
			return ""
		}
		if len(matched) == 0 {
			clauses = append(clauses, quoteFTSToken(tok))
			continue
		}
		if len(matched) == 1 {
			clauses = append(clauses, quoteFTSToken(matched[0]))
		} else {
			quoted := make([]string, len(matched))
			for i, m := range matched {
				quoted[i] = quoteFTSToken(m)
			}
			clauses = append(clauses, "("+strings.Join(quoted, " OR ")+")")
		}
	}
	return strings.Join(clauses, " AND ")
}

// MatchesExpression verifies a parsed query AST against authoritative text.
func MatchesExpression(text string, node *query.Node, caseSensitive bool) bool {
	if node == nil {
		return true
	}
	switch node.Kind {
	case query.NodeAnd:
		for _, ch := range node.Children {
			if !MatchesExpression(text, ch, caseSensitive) {
				return false
			}
		}
		return true
	case query.NodeOr:
		for _, ch := range node.Children {
			if MatchesExpression(text, ch, caseSensitive) {
				return true
			}
		}
		return false
	case query.NodeNot:
		if len(node.Children) == 0 {
			return true
		}
		return !MatchesExpression(text, node.Children[0], caseSensitive)
	case query.NodeTerm:
		if caseSensitive {
			return strings.Contains(text, node.Value)
		}
		if strings.Contains(strings.ToLower(text), strings.ToLower(node.Value)) {
			return true
		}
		return matchesAnalyzedTerm(text, node.Value)
	case query.NodePhrase:
		if caseSensitive {
			return strings.Contains(text, node.Value)
		}
		if strings.Contains(strings.ToLower(text), strings.ToLower(node.Value)) {
			return true
		}
		return matchesAnalyzedPhrase(text, node.Value)
	case query.NodeRegex:
		pat := node.Value
		if !caseSensitive {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return false
		}
		return re.MatchString(text)
	}
	return true
}

func matchesAnalyzedTerm(text, rawTerm string) bool {
	docToks := analyze.Tokenize(text)
	if len(docToks) == 0 {
		return false
	}
	docSet := make(map[string]struct{}, len(docToks))
	for _, dt := range docToks {
		docSet[dt] = struct{}{}
	}

	// Whole-term Korean particle roots and Chinese SC<->TC script variants.
	allTokensPresent := func(raw string) bool {
		toks := analyze.TokenizeQuery(raw)
		if len(toks) == 0 {
			return false
		}
		for _, tok := range toks {
			if _, ok := docSet[tok]; !ok {
				return false
			}
		}
		return true
	}
	if slices.ContainsFunc(analyze.KoreanParticleAlternatives(rawTerm), allTokensPresent) {
		return true
	}
	if slices.ContainsFunc(analyze.ChineseScriptVariants(rawTerm), allTokensPresent) {
		return true
	}

	qGroups := analyze.TokenizeQueryWithAlternatives(rawTerm)
	if len(qGroups) == 0 {
		return false
	}

	var docStems map[analyze.LangStem]struct{}
	ensureDocStems := func() map[analyze.LangStem]struct{} {
		if docStems != nil {
			return docStems
		}
		docStems = make(map[analyze.LangStem]struct{}, len(docToks)*2)
		for _, dt := range docToks {
			for _, st := range analyze.StemAll(dt) {
				docStems[st] = struct{}{}
			}
		}
		return docStems
	}

	for _, grp := range qGroups {
		matched := false
		for _, qt := range grp {
			if _, ok := docSet[qt]; ok {
				matched = true
				break
			}
			for _, alt := range analyze.KoreanParticleAlternatives(qt) {
				if _, ok := docSet[alt]; ok {
					matched = true
					break
				}
			}
			if matched {
				break
			}
			for _, alt := range analyze.ChineseScriptVariants(qt) {
				if _, ok := docSet[alt]; ok {
					matched = true
					break
				}
			}
			if matched {
				break
			}
			if qStems := analyze.StemAll(qt); len(qStems) > 0 {
				dStems := ensureDocStems()
				for _, st := range qStems {
					if _, ok := dStems[st]; ok {
						matched = true
						break
					}
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func matchesAnalyzedPhrase(text, rawPhrase string) bool {
	docSeq := analyze.TokenizeQueryWithAlternatives(text)
	if len(docSeq) == 0 {
		return false
	}
	if qSeq := analyze.TokenizeQueryWithAlternatives(rawPhrase); len(qSeq) > 0 && matchesOrderedPhraseSeq(docSeq, qSeq) {
		return true
	}
	for _, variant := range analyze.ChineseScriptVariants(rawPhrase) {
		if vSeq := analyze.TokenizeQueryWithAlternatives(variant); len(vSeq) > 0 && matchesOrderedPhraseSeq(docSeq, vSeq) {
			return true
		}
	}
	return false
}

func matchesOrderedPhraseSeq(docSeq, qSeq [][]string) bool {
	if len(qSeq) == 0 || len(qSeq) > len(docSeq) {
		return false
	}
	limit := len(docSeq) - len(qSeq)
	for i := 0; i <= limit; i++ {
		matched := true
		for j := range qSeq {
			if !tokenGroupsIntersect(docSeq[i+j], qSeq[j]) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func tokenGroupsIntersect(a, b []string) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			return true
		}
	}
	return false
}

// BuildVerifiedSnippet locates the best match window in authoritative text and
// returns highlighted SearchTextSegments plus exact UTF-8 byte offsets.
func BuildVerifiedSnippet(text string, terms []string, maxChars int, caseSensitive bool) ([]*leapmuxv1.SearchTextSegment, uint64, uint64) {
	if maxChars <= 0 {
		maxChars = contracts.SearchDefaultSnippetChars
	}
	if text == "" {
		return nil, 0, 0
	}

	matchStart, matchEnd := findFirstMatchSpan(text, terms, caseSensitive)
	if matchStart < 0 {
		// No literal span (e.g. stem/normalized match); return clean prefix.
		prefix := truncateRunes(text, maxChars)
		return []*leapmuxv1.SearchTextSegment{{Text: prefix, Matched: false}}, 0, 0
	}

	// Build a rune-safe window centered around [matchStart, matchEnd).
	halfBytes := maxChars
	winStart := max(matchStart-halfBytes/2, 0)
	for winStart > 0 && !utf8.RuneStart(text[winStart]) {
		winStart--
	}
	winEnd := min(matchEnd+halfBytes/2, len(text))
	for winEnd < len(text) && !utf8.RuneStart(text[winEnd]) {
		winEnd++
	}

	window := text[winStart:winEnd]
	var segments []*leapmuxv1.SearchTextSegment
	if winStart > 0 {
		segments = append(segments, &leapmuxv1.SearchTextSegment{Text: "…", Matched: false})
	}
	relStart := matchStart - winStart
	relEnd := matchEnd - winStart
	if relStart > 0 {
		segments = append(segments, &leapmuxv1.SearchTextSegment{Text: window[:relStart], Matched: false})
	}
	segments = append(segments, &leapmuxv1.SearchTextSegment{Text: window[relStart:relEnd], Matched: true})
	if relEnd < len(window) {
		segments = append(segments, &leapmuxv1.SearchTextSegment{Text: window[relEnd:], Matched: false})
	}
	if winEnd < len(text) {
		segments = append(segments, &leapmuxv1.SearchTextSegment{Text: "…", Matched: false})
	}
	return segments, uint64(matchStart), uint64(matchEnd)
}

func findFirstMatchSpan(text string, terms []string, caseSensitive bool) (int, int) {
	haystack := text
	if !caseSensitive {
		haystack = strings.ToLower(text)
	}
	bestStart := -1
	bestEnd := -1
	for _, term := range terms {
		if term == "" {
			continue
		}
		needle := term
		if !caseSensitive {
			needle = strings.ToLower(term)
		}
		if idx := strings.Index(haystack, needle); idx >= 0 {
			// Guard against length mismatch if case folding changed byte length (e.g. Turkish İ).
			end := idx + len(needle)
			if end <= len(text) && (bestStart < 0 || idx < bestStart) {
				bestStart = idx
				bestEnd = end
			}
		}
	}
	return bestStart, bestEnd
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

// Bounded LRU cache for Tier 3/4 vocabulary query expansions.
type termLRU struct {
	mu    sync.Mutex
	cap   int
	ll    *list.List
	items map[string]*list.Element
}

type lruEntry struct {
	key   string
	value []string
}

func newTermLRU(capacity int) *termLRU {
	return &termLRU{
		cap:   capacity,
		ll:    list.New(),
		items: make(map[string]*list.Element, capacity),
	}
}

func (c *termLRU) Get(key string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.ll.MoveToFront(elem)
		return elem.Value.(*lruEntry).value, true
	}
	return nil, false
}

func (c *termLRU) Put(key string, val []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		elem.Value.(*lruEntry).value = val
		c.ll.MoveToFront(elem)
		return
	}
	if c.ll.Len() >= c.cap {
		back := c.ll.Back()
		if back != nil {
			c.ll.Remove(back)
			delete(c.items, back.Value.(*lruEntry).key)
		}
	}
	c.items[key] = c.ll.PushFront(&lruEntry{key: key, value: val})
}

func (c *termLRU) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	clear(c.items)
}

// CountTermFreqs counts analyzed occurrences of normalized queryTerms in text.
func CountTermFreqs(text string, queryTerms []string) map[string]uint32 {
	if len(queryTerms) == 0 || text == "" {
		return nil
	}
	wanted := make(map[string]struct{}, len(queryTerms))
	for _, qt := range queryTerms {
		for _, tok := range analyze.TokenizeQuery(qt) {
			wanted[tok] = struct{}{}
		}
	}
	counts := make(map[string]uint32, len(wanted))
	for _, tok := range analyze.Tokenize(text) {
		if _, ok := wanted[tok]; ok {
			counts[tok]++
		}
	}
	return counts
}
