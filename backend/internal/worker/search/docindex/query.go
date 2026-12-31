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
	"github.com/leapmux/leapmux/util/pathutil"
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
	Literal         bool
	Regex           bool
	CaseSensitive   bool
	WholeWord       bool
	WorkspaceID     string
	ParentIDs       []string
	Providers       []leapmuxv1.AgentProvider
	ArtifactKinds   []leapmuxv1.ArtifactKind
	AuthorAgentIDs  []string
	WorkingDirs     []string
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

// Search executes the 4-tier query plan against search.db, merges capped live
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
	if opts.Parsed.Expr == nil && !opts.Literal && !opts.Regex {
		// Filter-only search: return newest matching rows directly from search_docs.
		cands, truncated, err := s.queryFilterOnly(ctx, r, opts, fetchLimit)
		if err != nil {
			return res, err
		}
		if truncated {
			res.Approximate = true
		}
		for _, c := range cands {
			seen[c.SourceID] = c
		}
	} else {
		// Tier 1 / Tier 2: exact normalized FTS5 match (or trigram narrowing for literal/regex).
		allowFTSNot := !opts.CaseSensitive && !opts.WholeWord
		var tier1Expr string
		switch {
		case opts.Literal && opts.Parsed.Raw != "":
			tier1Expr = regexLiteralToFTS(ctx, r, opts.Parsed.Raw)
		case opts.Regex && opts.Parsed.Raw != "":
			tier1Expr = buildRegexFTSQuery(ctx, r, opts.Parsed.Raw)
		default:
			tier1Expr = buildFTSQuery(ctx, r, s.vocabCache, opts.Parsed.Expr, 1, allowFTSNot)
		}
		if tier1Expr == "" {
			// Expression cannot be narrowed safely via FTS5 (e.g., alternation/short-literal
			// regex or purely negative query); fall back to a capped metadata-filtered scan
			// for authoritative verification.
			cands, truncated, err := s.queryFilterOnly(ctx, r, opts, fetchLimit)
			if err != nil {
				return res, err
			}
			if truncated {
				res.Approximate = true
			}
			for _, c := range cands {
				seen[c.SourceID] = c
			}
		} else {
			cands, truncated, err := s.runFTSQuery(ctx, r, opts, tier1Expr, 1, fetchLimit, useCommonWindowCap)
			if err != nil {
				return res, err
			}
			if truncated {
				res.Approximate = true
			}
			for _, c := range cands {
				if _, ok := seen[c.SourceID]; !ok {
					seen[c.SourceID] = c
				}
			}
			// Tier 3 and Tier 4 expansions apply only to parsed non-strict queries;
			// literal, regex, case-sensitive, and whole-word queries cannot match
			// stemmed or compound-expanded terms.
			allowExpansions := !opts.Literal && !opts.Regex && !opts.CaseSensitive && !opts.WholeWord
			// Tier 3: stems + Korean particle alternatives + Chinese SC<->TC folding
			if allowExpansions && len(seen) < limit {
				if ftsExpr := buildFTSQuery(ctx, r, s.vocabCache, opts.Parsed.Expr, 3, allowFTSNot); ftsExpr != "" && ftsExpr != tier1Expr {
					cands, truncated, err := s.runFTSQuery(ctx, r, opts, ftsExpr, 3, fetchLimit, useCommonWindowCap)
					if err != nil {
						return res, fmt.Errorf("tier 3 query %q: %w", ftsExpr, err)
					}
					if truncated {
						res.Approximate = true
					}
					for _, c := range cands {
						if _, ok := seen[c.SourceID]; !ok {
							seen[c.SourceID] = c
						}
					}
				}
			}
			// Tier 4: checked-compound trigrams from search_vocab_tri (for terms len >= 5)
			if allowExpansions && len(seen) < limit {
				if ftsExpr := buildFTSQuery(ctx, r, s.vocabCache, opts.Parsed.Expr, 4, allowFTSNot); ftsExpr != "" && ftsExpr != tier1Expr {
					cands, truncated, err := s.runFTSQuery(ctx, r, opts, ftsExpr, 4, fetchLimit, useCommonWindowCap)
					if err != nil {
						return res, fmt.Errorf("tier 4 query %q: %w", ftsExpr, err)
					}
					if truncated {
						res.Approximate = true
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

	// Merge live pending rows from worker.db search_dirty (capped by SearchPendingMergeMaxRows).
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
	where, args := domainFilterSQLWithAlias(domains, "")
	row := r.QueryRowContext(ctx, `SELECT COALESCE(SUM(doc_count), 0), COALESCE(SUM(total_token_len), 0) FROM search_domain_stats WHERE `+where, args...)
	if err := row.Scan(&stats.DocCount, &stats.TotalTokenLen); err != nil {
		return nil, err
	}
	if len(terms) == 0 {
		return stats, nil
	}
	dfByTerm := make(map[string]uint32, len(terms))
	ph := strings.TrimSuffix(strings.Repeat("?,", len(terms)), ",")
	termArgs := make([]any, len(terms))
	for i, term := range terms {
		termArgs[i] = term
	}
	var rows *sql.Rows
	var err error
	if len(domains) == 0 {
		rows, err = r.QueryContext(ctx, `SELECT term, doc_freq FROM search_vocab WHERE term IN (`+ph+`)`, termArgs...)
	} else {
		domPh := strings.TrimSuffix(strings.Repeat("?,", len(domains)), ",")
		queryArgs := make([]any, 0, len(termArgs)+len(domains))
		queryArgs = append(queryArgs, termArgs...)
		for _, dom := range domains {
			queryArgs = append(queryArgs, int(dom))
		}
		rows, err = r.QueryContext(ctx, `
			SELECT v.term, COALESCE(SUM(f.doc_freq), 0)
			FROM search_vocab v
			JOIN search_vocab_domain_freq f ON f.term_id = v.term_id
			WHERE v.term IN (`+ph+`) AND f.domain IN (`+domPh+`)
			GROUP BY v.term`, queryArgs...)
	}
	if err == nil {
		for rows.Next() {
			var term string
			var df uint32
			if rows.Scan(&term, &df) == nil {
				dfByTerm[term] = df
			}
		}
		_ = rows.Err()
		_ = rows.Close()
	}
	for _, term := range terms {
		stats.DocFreqs = append(stats.DocFreqs, &leapmuxv1.SearchTermCount{
			Term:  term,
			Count: dfByTerm[term],
		})
	}
	return stats, nil
}

func (s *Store) queryFilterOnly(ctx context.Context, r *sql.DB, opts SearchOptions, limit int) ([]Candidate, bool, error) {
	where, args := buildMetaWhereSQL(opts, "d")
	args = append(args, limit+1)
	rows, err := r.QueryContext(ctx, `
		SELECT d.domain, d.source_id, d.parent_id, d.workspace_id, d.provider, d.flags,
		       d.source_version, d.created_at_ms, d.updated_at_ms, d.token_len
		FROM search_docs d
		WHERE `+where+`
		ORDER BY d.updated_at_ms DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	cands, err := scanCandidates(rows, 1)
	if err != nil {
		return nil, false, err
	}
	truncated := len(cands) > limit
	if truncated {
		cands = cands[:limit]
	}
	return cands, truncated, nil
}

func (s *Store) runFTSQuery(ctx context.Context, r *sql.DB, opts SearchOptions, ftsMatch string, tier uint32, limit int, useCommonWindowCap bool) ([]Candidate, bool, error) {
	where, args := buildMetaWhereSQL(opts, "d")
	var querySQL string
	allArgs := make([]any, 0, len(args)+3)
	if useCommonWindowCap {
		// Restrict scan to the newest commonTermDocFreqCap matching metadata rows.
		allArgs = append(allArgs, args...)
		allArgs = append(allArgs, commonTermDocFreqCap, ftsMatch, limit+1)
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
		allArgs = append(allArgs, limit+1)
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
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	cands, err := scanCandidates(rows, tier)
	if err != nil {
		return nil, false, err
	}
	truncated := len(cands) > limit
	if truncated {
		cands = cands[:limit]
	}
	return cands, truncated, nil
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
	wantChat := slices.Contains(opts.Domains, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT)
	wantArtifact := slices.Contains(opts.Domains, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT)
	wantGroup := slices.Contains(opts.Domains, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP)
	if len(opts.Domains) == 0 {
		wantChat, wantArtifact, wantGroup = true, true, true
	}

	kindSet := make(map[int]struct{}, 6)
	if wantChat {
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE)] = struct{}{}
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_AGENT)] = struct{}{}
	}
	if wantArtifact {
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_REVISION)] = struct{}{}
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_FAMILY)] = struct{}{}
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_AGENT)] = struct{}{}
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_TERMINAL)] = struct{}{}
	}
	if wantGroup {
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP)] = struct{}{}
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_FAMILY)] = struct{}{}
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_AGENT)] = struct{}{}
		kindSet[int(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_TERMINAL)] = struct{}{}
	}
	if len(kindSet) == 0 {
		return false, nil
	}
	kinds := make([]int, 0, len(kindSet))
	for k := range kindSet {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)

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
	agentCache := make(map[string]cachedAgentMeta)
	artCache := newArtifactLoadCache()
	compiledExpr := CompileExpressionWithOptions(opts.Parsed.Expr, CompileOptions{
		CaseSensitive:  opts.CaseSensitive,
		WholeWord:      opts.WholeWord,
		Literal:        opts.Literal,
		Regex:          opts.Regex,
		Raw:            opts.Parsed.Raw,
		AllowSubstring: false,
		VocabLookup:    s.VocabLookup(ctx),
	})
	evaluatedDocs := 0
	evaluatedIDs := make(map[string]struct{})

	applyDoc := func(sourceID string, doc DocInput, exists bool, loadErr error) error {
		if loadErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			delete(seen, sourceID)
			overflow = true
			return nil
		}
		if !exists {
			delete(seen, sourceID)
			return nil
		}
		if !docMatchesMetaFilters(doc, opts) {
			delete(seen, sourceID)
			return nil
		}
		combined := strings.Join([]string{doc.Title, doc.Path, doc.Identifier, doc.Body, doc.Auxiliary}, "\n")
		var evalState docEvalState
		evalState.text = combined
		if (opts.Parsed.Expr != nil || opts.Literal || opts.Regex) && !compiledExpr.matchesState(&evalState) {
			delete(seen, sourceID)
			return nil
		}
		var tokLen uint32
		if evalState.docToks != nil {
			tokLen = uint32(len(evalState.docToks))
		} else {
			tokLen = uint32(len(analyze.Tokenize(combined)))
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
			TokenLen:      tokLen,
			MatchTier:     1,
			FromPending:   true,
		}
		return nil
	}

	consumeBudget := func(sourceID string) bool {
		if _, dup := evaluatedIDs[sourceID]; dup {
			return false
		}
		if evaluatedDocs >= contracts.SearchPendingMergeMaxRows {
			overflow = true
			return false
		}
		evaluatedIDs[sourceID] = struct{}{}
		evaluatedDocs++
		return true
	}

	for _, it := range items {
		if ctx.Err() != nil {
			return overflow, ctx.Err()
		}
		switch it.kind {
		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE:
			if !wantChat || !consumeBudget("msg:"+it.sourceID) {
				continue
			}
			doc, exists, loadErr := s.loadMessageDocWithCache(ctx, it.sourceID, agentCache)
			if err := applyDoc(it.sourceID, doc, exists, loadErr); err != nil {
				return overflow, err
			}

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_REVISION:
			if !wantArtifact || !consumeBudget("rev:"+it.sourceID) {
				continue
			}
			doc, _, exists, loadErr := s.loadArtifactRevisionDocWithCache(ctx, owner, it.sourceID, artCache)
			if err := applyDoc(it.sourceID, doc, exists, loadErr); err != nil {
				return overflow, err
			}

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP:
			if !wantGroup || !consumeBudget("grp:"+it.sourceID) {
				continue
			}
			doc, exists, loadErr := s.loadArtifactGroupDocWithCache(ctx, q, owner, it.sourceID, artCache)
			if err := applyDoc(it.sourceID, doc, exists, loadErr); err != nil {
				return overflow, err
			}

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_AGENT:
			if wantChat {
				agentIDs := s.collectAffectedAgentIDs(ctx, it.sourceID)
				if len(agentIDs) > 0 {
					ph := strings.TrimSuffix(strings.Repeat("?,", len(agentIDs)), ",")
					mArgs := make([]any, 0, len(agentIDs)+1)
					for _, id := range agentIDs {
						mArgs = append(mArgs, id)
					}
					remaining := contracts.SearchPendingMergeMaxRows - evaluatedDocs
					if remaining <= 0 {
						overflow = true
						break
					}
					mArgs = append(mArgs, remaining+1)
					mRows, mErr := s.workerDB.QueryContext(ctx, `
						SELECT id, CAST(created_at AS TEXT), seq,
						       agent_id, agent_session_id, source, content, content_compression,
						       supplemental_content, supplemental_content_compression, supplemental_revision,
						       completion
						FROM messages
						WHERE agent_id IN (`+ph+`)
						ORDER BY created_at DESC, seq DESC, id DESC
						LIMIT ?`, mArgs...)
					if mErr != nil {
						if ctx.Err() != nil {
							return overflow, ctx.Err()
						}
						overflow = true
					} else {
						var scanned []rawMessageRow
						for mRows.Next() {
							var row rawMessageRow
							if scanErr := mRows.Scan(
								&row.id, &row.createdAt, &row.seq,
								&row.agentID, &row.sessionID, &row.source, &row.rawContent, &row.contentComp,
								&row.rawSupp, &row.suppComp, &row.suppRev, &row.completionNull,
							); scanErr == nil {
								scanned = append(scanned, row)
							}
						}
						_ = mRows.Err()
						_ = mRows.Close()
						if len(scanned) > remaining {
							overflow = true
							scanned = scanned[:remaining]
						}
						// Remove stale indexed messages for any deleted agent in this chain.
						for _, aid := range agentIDs {
							if _, exists, rErr := s.resolveRootAgentMetaCached(ctx, aid, agentCache); rErr == nil && !exists {
								for sid, cand := range seen {
									if cand.Domain == leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT && cand.ParentID == aid {
										delete(seen, sid)
									}
								}
							}
						}
						for _, row := range scanned {
							if !consumeBudget("msg:" + row.id) {
								continue
							}
							doc, exists, buildErr := s.buildMessageDoc(ctx, row, agentCache)
							if err := applyDoc(row.id, doc, exists, buildErr); err != nil {
								return overflow, err
							}
						}
					}
				}
			}
			if wantArtifact || wantGroup {
				if err := s.mergePendingAuthorArtifacts(ctx, q, owner, "author_agent_id", it.sourceID, wantArtifact, wantGroup, artCache, consumeBudget, applyDoc, &overflow); err != nil {
					return overflow, err
				}
			}

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_TERMINAL:
			if wantArtifact || wantGroup {
				if err := s.mergePendingAuthorArtifacts(ctx, q, owner, "author_terminal_id", it.sourceID, wantArtifact, wantGroup, artCache, consumeBudget, applyDoc, &overflow); err != nil {
					return overflow, err
				}
			}

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_FAMILY:
			var curRootGroupID string
			famErr := s.workerDB.QueryRowContext(ctx, `SELECT root_group_id FROM artifact_families WHERE owner_user_id = ? AND id = ?`, owner, it.sourceID).Scan(&curRootGroupID)
			prevRootGroupID := s.lookupArtifactFamilyRootGroup(ctx, it.sourceID)
			if famErr != nil {
				if ctx.Err() != nil {
					return overflow, ctx.Err()
				}
				// Family deleted (or belongs to another owner): remove any seen revisions under it.
				for sid, cand := range seen {
					if cand.Domain == leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT && cand.ParentID == it.sourceID {
						delete(seen, sid)
					}
				}
			} else if wantArtifact {
				revRows, rErr := s.workerDB.QueryContext(ctx, `SELECT id FROM artifact_revisions WHERE artifact_id = ? LIMIT ?`, it.sourceID, contracts.SearchPendingMergeMaxRows)
				if rErr == nil {
					var revIDs []string
					for revRows.Next() {
						var rid string
						if revRows.Scan(&rid) == nil {
							revIDs = append(revIDs, rid)
						}
					}
					_ = revRows.Err()
					_ = revRows.Close()
					for _, rid := range revIDs {
						if !consumeBudget("rev:" + rid) {
							continue
						}
						doc, _, exists, loadErr := s.loadArtifactRevisionDocWithCache(ctx, owner, rid, artCache)
						if err := applyDoc(rid, doc, exists, loadErr); err != nil {
							return overflow, err
						}
					}
				}
			}
			if wantGroup {
				for _, rgid := range []string{curRootGroupID, prevRootGroupID} {
					if rgid == "" {
						continue
					}
					if err := s.mergePendingGroupTree(ctx, q, owner, rgid, artCache, consumeBudget, applyDoc, &overflow); err != nil {
						return overflow, err
					}
				}
			}

		default:
			continue
		}
	}
	return overflow, nil
}

func (s *Store) mergePendingAuthorArtifacts(
	ctx context.Context,
	q *gendb.Queries,
	owner, column, authorID string,
	wantArtifact, wantGroup bool,
	artCache *artifactLoadCache,
	consumeBudget func(string) bool,
	applyDoc func(string, DocInput, bool, error) error,
	overflow *bool,
) error {
	rootGroups := make(map[string]struct{})
	revRows, err := s.workerDB.QueryContext(ctx, `
		SELECT r.id, f.root_group_id
		FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		WHERE f.owner_user_id = ? AND r.`+column+` = ?
		LIMIT ?`, owner, authorID, contracts.SearchPendingMergeMaxRows+1)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		*overflow = true
	} else {
		var revIDs []string
		for revRows.Next() {
			var rid, rgid string
			if revRows.Scan(&rid, &rgid) == nil {
				revIDs = append(revIDs, rid)
				if rgid != "" {
					rootGroups[rgid] = struct{}{}
				}
			}
		}
		_ = revRows.Err()
		_ = revRows.Close()
		if len(revIDs) > contracts.SearchPendingMergeMaxRows {
			*overflow = true
			revIDs = revIDs[:contracts.SearchPendingMergeMaxRows]
		}
		if wantArtifact {
			for _, rid := range revIDs {
				if !consumeBudget("rev:" + rid) {
					continue
				}
				doc, _, exists, loadErr := s.loadArtifactRevisionDocWithCache(ctx, owner, rid, artCache)
				if err := applyDoc(rid, doc, exists, loadErr); err != nil {
					return err
				}
			}
		}
	}
	if !wantGroup {
		return nil
	}
	grpRows, err := s.workerDB.QueryContext(ctx, `
		SELECT DISTINCT root_group_id FROM artifact_groups
		WHERE owner_user_id = ? AND `+column+` = ?`, owner, authorID)
	if err == nil {
		for grpRows.Next() {
			var rgid string
			if grpRows.Scan(&rgid) == nil && rgid != "" {
				rootGroups[rgid] = struct{}{}
			}
		}
		_ = grpRows.Err()
		_ = grpRows.Close()
	}
	for rgid := range rootGroups {
		if err := s.mergePendingGroupTree(ctx, q, owner, rgid, artCache, consumeBudget, applyDoc, overflow); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) mergePendingGroupTree(
	ctx context.Context,
	q *gendb.Queries,
	owner, rootGroupID string,
	artCache *artifactLoadCache,
	consumeBudget func(string) bool,
	applyDoc func(string, DocInput, bool, error) error,
	overflow *bool,
) error {
	rows, err := s.workerDB.QueryContext(ctx, `
		SELECT id FROM artifact_groups WHERE owner_user_id = ? AND root_group_id = ?`, owner, rootGroupID)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		*overflow = true
		return nil
	}
	var grpIDs []string
	for rows.Next() {
		var gid string
		if rows.Scan(&gid) == nil {
			grpIDs = append(grpIDs, gid)
		}
	}
	_ = rows.Err()
	_ = rows.Close()
	for _, gid := range grpIDs {
		if !consumeBudget("grp:" + gid) {
			continue
		}
		doc, exists, loadErr := s.loadArtifactGroupDocWithCache(ctx, q, owner, gid, artCache)
		if err := applyDoc(gid, doc, exists, loadErr); err != nil {
			return err
		}
	}
	return nil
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
	if doc.Domain == leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT {
		if len(opts.ArtifactKinds) > 0 && !slices.Contains(opts.ArtifactKinds, doc.ArtifactKind) {
			return false
		}
		if len(opts.AuthorAgentIDs) > 0 && !slices.Contains(opts.AuthorAgentIDs, doc.AuthorAgentID) {
			return false
		}
		if len(opts.WorkingDirs) > 0 {
			docWD := doc.WorkingDir
			if docWD != "" {
				docWD = pathutil.Canonicalize(docWD)
			}
			matchedWD := false
			for _, wd := range opts.WorkingDirs {
				if wd != "" && pathutil.Canonicalize(wd) == docWD {
					matchedWD = true
					break
				}
			}
			if !matchedWD {
				return false
			}
		}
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
	artDom := int(leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT)
	if len(opts.ArtifactKinds) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(opts.ArtifactKinds)), ",")
		clauses = append(clauses, fmt.Sprintf("(%s.domain <> %d OR %s.artifact_kind IN (%s))", alias, artDom, alias, ph))
		for _, k := range opts.ArtifactKinds {
			args = append(args, int(k))
		}
	}
	if len(opts.AuthorAgentIDs) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(opts.AuthorAgentIDs)), ",")
		clauses = append(clauses, fmt.Sprintf("(%s.domain <> %d OR %s.author_agent_id IN (%s))", alias, artDom, alias, ph))
		for _, id := range opts.AuthorAgentIDs {
			args = append(args, id)
		}
	}
	if len(opts.WorkingDirs) > 0 {
		canonDirs := make([]string, 0, len(opts.WorkingDirs))
		for _, wd := range opts.WorkingDirs {
			if wd != "" {
				canonDirs = append(canonDirs, pathutil.Canonicalize(wd))
			}
		}
		if len(canonDirs) > 0 {
			ph := strings.TrimSuffix(strings.Repeat("?,", len(canonDirs)), ",")
			clauses = append(clauses, fmt.Sprintf("(%s.domain <> %d OR %s.working_dir IN (%s))", alias, artDom, alias, ph))
			for _, wd := range canonDirs {
				args = append(args, wd)
			}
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

func buildFTSQuery(ctx context.Context, r *sql.DB, cache *termLRU, node *query.Node, tier int, allowNot bool) string {
	if node == nil {
		return ""
	}
	switch node.Kind {
	case query.NodeAnd:
		var pos, neg []string
		for _, ch := range node.Children {
			if ch.Kind == query.NodeNot && len(ch.Children) == 1 {
				if !allowNot {
					// Case-sensitive and whole-word NOT cannot be safely evaluated on
					// case-folded, camelCase-split FTS5 tokens; leave to authoritative verification.
					continue
				}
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
					if sub := buildFTSQuery(ctx, r, cache, inner, 1, true); sub != "" {
						neg = append(neg, sub)
					}
				}
				continue
			}
			if sub := buildFTSQuery(ctx, r, cache, ch, tier, allowNot); sub != "" {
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
			sub := buildFTSQuery(ctx, r, cache, ch, tier, allowNot)
			if sub == "" {
				// Any branch that cannot be narrowed in FTS5 forces the whole OR
				// expression to fall back to a capped metadata scan rather than drop hits.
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
					tokExpr := quoteFTSToken(expanded[0])
					if expandTier >= 3 && analyze.IsPureHangul(expanded[0]) && len([]rune(expanded[0])) >= 3 {
						if bgExpr := buildHangulBigramANDExpr(expanded[0]); bgExpr != "" {
							tokExpr = "(" + tokExpr + " OR (" + bgExpr + "))"
						}
					}
					subExprs = append(subExprs, tokExpr)
				} else if len(expanded) > 1 {
					quoted := make([]string, 0, len(expanded)+1)
					for _, e := range expanded {
						quoted = append(quoted, quoteFTSToken(e))
					}
					if expandTier >= 3 && analyze.IsPureHangul(expanded[0]) && len([]rune(expanded[0])) >= 3 {
						if bgExpr := buildHangulBigramANDExpr(expanded[0]); bgExpr != "" {
							quoted = append(quoted, "("+bgExpr+")")
						}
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
		addWholeAlt := func(alt string, altTier int) {
			if alt == "" || alt == node.Value {
				return
			}
			// Build exact bigram+token FTS expression for the whole alternative root/script variant.
			altExpr := buildTokensExpr(alt, altTier)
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
			// Pass Tier 3 so stripped 3+ syllable roots (e.g. "인덱스가" -> "인덱스")
			// also expand to Hangul bigrams and match differently inflected docs ("인덱스를").
			addWholeAlt(root, 3)
		}
		for _, variant := range analyze.ChineseScriptVariants(node.Value) {
			addWholeAlt(variant, 1)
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

func buildHangulBigramANDExpr(hangulWord string) string {
	bgs := analyze.CJKBigramTokens(hangulWord)
	if len(bgs) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(bgs))
	quoted := make([]string, 0, len(bgs))
	for _, bg := range bgs {
		if _, dup := seen[bg]; dup {
			continue
		}
		seen[bg] = struct{}{}
		quoted = append(quoted, quoteFTSToken(bg))
	}
	return strings.Join(quoted, " AND ")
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
			if len(candidates) > 0 {
				needTerms := collectCompoundRemainderLookups(candidates, tok)
				known := existingVocabTerms(ctx, r, needTerms)
				for _, cand := range candidates {
					if isCheckedCompoundWithSet(cand, tok, known) {
						add(cand)
					}
				}
			}
		}
	}

	cache.Put(cacheKey, out)
	return out
}

func collectCompoundRemainderLookups(candidates []string, queryTerm string) []string {
	seen := make(map[string]struct{}, len(candidates)*3)
	var out []string
	addLookup := func(rem string) {
		if len(rem) < 3 {
			return
		}
		if _, dup := seen[rem]; !dup {
			seen[rem] = struct{}{}
			out = append(out, rem)
		}
		if strings.HasPrefix(rem, "s") && len(rem) >= 4 {
			trimmed := rem[1:]
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				out = append(out, trimmed)
			}
		}
		if strings.HasSuffix(rem, "s") && len(rem) >= 4 {
			trimmed := rem[:len(rem)-1]
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				out = append(out, trimmed)
			}
		}
	}
	for _, cand := range candidates {
		prefix, suffix, ok := strings.Cut(cand, queryTerm)
		if !ok {
			continue
		}
		addLookup(prefix)
		addLookup(suffix)
	}
	return out
}

func existingVocabTerms(ctx context.Context, r *sql.DB, terms []string) map[string]struct{} {
	out := make(map[string]struct{}, len(terms))
	if len(terms) == 0 {
		return out
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(terms)), ",")
	args := make([]any, len(terms))
	for i, t := range terms {
		args[i] = t
	}
	rows, err := r.QueryContext(ctx, `SELECT term FROM search_vocab WHERE term IN (`+ph+`)`, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			out[t] = struct{}{}
		}
	}
	_ = rows.Err()
	return out
}

func isCheckedCompoundWithSet(compound, queryTerm string, known map[string]struct{}) bool {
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
		if _, ok := known[rem]; ok {
			return true
		}
		// German Fugenelement (e.g., verbindungs... -> verbindung + s + ...)
		if strings.HasPrefix(rem, "s") && len(rem) >= 4 {
			if _, ok := known[rem[1:]]; ok {
				return true
			}
		}
		if strings.HasSuffix(rem, "s") && len(rem) >= 4 {
			if _, ok := known[rem[:len(rem)-1]]; ok {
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
// regex has no safe FTS narrowing, causing Store.Search to fall back to a
// capped metadata-filtered scan.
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

// VocabLookup returns a query-scoped lookup function against search_vocab for
// Tier 4 checked-compound verification, or nil if search.db is not open.
func (s *Store) VocabLookup(ctx context.Context) func(terms []string) map[string]struct{} {
	s.mu.RLock()
	r := s.reader
	s.mu.RUnlock()
	if r == nil {
		return nil
	}
	return func(terms []string) map[string]struct{} {
		return existingVocabTerms(ctx, r, terms)
	}
}

// CompileOptions configures a CompiledExpression matcher.
type CompileOptions struct {
	CaseSensitive  bool
	WholeWord      bool
	Literal        bool
	Regex          bool
	Raw            string
	AllowSubstring bool
	VocabLookup    func(terms []string) map[string]struct{}
}

// CompiledExpression holds pre-compiled regexes for evaluating a parsed query
// AST across many documents without recompiling patterns per candidate.
type CompiledExpression struct {
	root            *query.Node
	caseSensitive   bool
	wholeWord       bool
	literal         bool
	regex           bool
	raw             string
	allowSubstring  bool
	vocabLookup     func(terms []string) map[string]struct{}
	topRegex        *regexp.Regexp
	regexes         map[*query.Node]*regexp.Regexp
	positiveRegexes []*regexp.Regexp
}

// CompileExpression pre-compiles regex nodes in root for repeated evaluation
// with substring fallback enabled (suitable for small in-memory corpora).
func CompileExpression(root *query.Node, caseSensitive bool) *CompiledExpression {
	return CompileExpressionWithOptions(root, CompileOptions{
		CaseSensitive:  caseSensitive,
		AllowSubstring: true,
	})
}

// CompileExpressionWithOptions pre-compiles a query AST or literal/regex matcher
// with explicit case sensitivity, whole-word, substring, and vocab options.
func CompileExpressionWithOptions(root *query.Node, opts CompileOptions) *CompiledExpression {
	ce := &CompiledExpression{
		root:           root,
		caseSensitive:  opts.CaseSensitive,
		wholeWord:      opts.WholeWord,
		literal:        opts.Literal,
		regex:          opts.Regex,
		raw:            opts.Raw,
		allowSubstring: opts.AllowSubstring,
		vocabLookup:    opts.VocabLookup,
	}
	if opts.Regex && opts.Raw != "" {
		pat := opts.Raw
		if !opts.CaseSensitive {
			pat = "(?i)" + pat
		}
		if re, err := regexp.Compile(pat); err == nil {
			ce.topRegex = re
			ce.positiveRegexes = []*regexp.Regexp{re}
		}
		return ce
	}
	if !opts.Literal && root != nil {
		ce.collectRegexes(root, false)
	}
	return ce
}

// PositiveRegexes returns all pre-compiled non-negated inline regex patterns in
// the expression, for snippet highlighting and match counting.
func (ce *CompiledExpression) PositiveRegexes() []*regexp.Regexp {
	if ce == nil {
		return nil
	}
	return ce.positiveRegexes
}

func (ce *CompiledExpression) collectRegexes(node *query.Node, negated bool) {
	if node == nil {
		return
	}
	switch node.Kind {
	case query.NodeNot:
		if len(node.Children) > 0 {
			ce.collectRegexes(node.Children[0], !negated)
		}
	case query.NodeRegex:
		pat := node.Value
		if !ce.caseSensitive {
			pat = "(?i)" + pat
		}
		if re, err := regexp.Compile(pat); err == nil {
			if ce.regexes == nil {
				ce.regexes = make(map[*query.Node]*regexp.Regexp)
			}
			ce.regexes[node] = re
			if !negated {
				ce.positiveRegexes = append(ce.positiveRegexes, re)
			}
		}
	default:
		for _, ch := range node.Children {
			ce.collectRegexes(ch, negated)
		}
	}
}

// MatchText evaluates the compiled expression against text, reusing lazily
// computed lowercasing, tokenization, stems, and phrase sequences across nodes.
func (ce *CompiledExpression) MatchText(text string) bool {
	if ce == nil {
		return true
	}
	if !ce.literal && !ce.regex && ce.root == nil {
		return true
	}
	state := docEvalState{text: text}
	return ce.matchesState(&state)
}

func (ce *CompiledExpression) matchesState(state *docEvalState) bool {
	if ce == nil {
		return true
	}
	if ce.literal {
		if ce.raw == "" {
			return true
		}
		start, _ := analyze.FindLiteralSpan(state.text, ce.raw, ce.caseSensitive, ce.wholeWord)
		return start >= 0
	}
	if ce.regex {
		return matchesCompiledRegex(state.text, ce.topRegex, ce.wholeWord)
	}
	if ce.root == nil {
		return true
	}
	return ce.evalNode(state, ce.root)
}

func matchesCompiledRegex(text string, re *regexp.Regexp, wholeWord bool) bool {
	if re == nil {
		return false
	}
	if !wholeWord {
		return re.MatchString(text)
	}
	for _, loc := range re.FindAllStringIndex(text, -1) {
		if analyze.IsWordBoundary(text, loc[0], loc[1]) {
			return true
		}
	}
	return false
}

type docEvalState struct {
	text      string
	hasLower  bool
	lowerText string
	docToks   []string
	hasToks   bool
	docSet    map[string]struct{}
	docStems  map[analyze.LangStem]struct{}
	hasDocSeq bool
	docSeq    [][]string
}

func (d *docEvalState) lower() string {
	if !d.hasLower {
		d.lowerText = strings.ToLower(d.text)
		d.hasLower = true
	}
	return d.lowerText
}

func (d *docEvalState) ensureTokens() ([]string, map[string]struct{}) {
	if !d.hasToks {
		d.docToks = analyze.Tokenize(d.text)
		d.docSet = make(map[string]struct{}, len(d.docToks))
		for _, dt := range d.docToks {
			d.docSet[dt] = struct{}{}
		}
		d.hasToks = true
	}
	return d.docToks, d.docSet
}

func (d *docEvalState) ensureStems() map[analyze.LangStem]struct{} {
	if d.docStems != nil {
		return d.docStems
	}
	docToks, _ := d.ensureTokens()
	d.docStems = make(map[analyze.LangStem]struct{}, len(docToks)*2)
	for _, dt := range docToks {
		for _, st := range analyze.StemAll(dt) {
			d.docStems[st] = struct{}{}
		}
	}
	return d.docStems
}

func (d *docEvalState) ensureSeq() [][]string {
	if !d.hasDocSeq {
		d.docSeq = analyze.TokenizeQueryWithAlternatives(d.text)
		d.hasDocSeq = true
	}
	return d.docSeq
}

func (ce *CompiledExpression) evalNode(state *docEvalState, node *query.Node) bool {
	if node == nil {
		return true
	}
	switch node.Kind {
	case query.NodeAnd:
		for _, ch := range node.Children {
			if !ce.evalNode(state, ch) {
				return false
			}
		}
		return true
	case query.NodeOr:
		for _, ch := range node.Children {
			if ce.evalNode(state, ch) {
				return true
			}
		}
		return false
	case query.NodeNot:
		if len(node.Children) == 0 {
			return true
		}
		return !ce.evalNode(state, node.Children[0])
	case query.NodeTerm:
		if ce.wholeWord {
			if node.Value == "" {
				return true
			}
			start, _ := analyze.FindLiteralSpan(state.text, node.Value, ce.caseSensitive, true)
			return start >= 0
		}
		if ce.caseSensitive {
			if ce.allowSubstring {
				return strings.Contains(state.text, node.Value)
			}
			if node.Value == "" {
				return true
			}
			start, _ := analyze.FindLiteralSpan(state.text, node.Value, true, true)
			return start >= 0
		}
		if ce.allowSubstring && strings.Contains(state.lower(), strings.ToLower(node.Value)) {
			return true
		}
		return matchesAnalyzedTermState(state, node.Value, ce.vocabLookup)
	case query.NodePhrase:
		if ce.wholeWord {
			if node.Value == "" {
				return true
			}
			start, _ := analyze.FindLiteralSpan(state.text, node.Value, ce.caseSensitive, true)
			return start >= 0
		}
		if ce.caseSensitive {
			if ce.allowSubstring {
				return strings.Contains(state.text, node.Value)
			}
			if node.Value == "" {
				return true
			}
			start, _ := analyze.FindLiteralSpan(state.text, node.Value, true, true)
			return start >= 0
		}
		if ce.allowSubstring && strings.Contains(state.lower(), strings.ToLower(node.Value)) {
			return true
		}
		return matchesAnalyzedPhraseState(state, node.Value)
	case query.NodeRegex:
		if ce.regexes != nil {
			if re, ok := ce.regexes[node]; ok {
				return matchesCompiledRegex(state.text, re, ce.wholeWord)
			}
			return false
		}
		pat := node.Value
		if !ce.caseSensitive {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return false
		}
		return matchesCompiledRegex(state.text, re, ce.wholeWord)
	}
	return true
}

// MatchesExpression verifies a parsed query AST against authoritative text.
func MatchesExpression(text string, node *query.Node, caseSensitive bool) bool {
	if node == nil {
		return true
	}
	return CompileExpression(node, caseSensitive).MatchText(text)
}

func matchesAnalyzedTermState(state *docEvalState, rawTerm string, vocabLookup func([]string) map[string]struct{}) bool {
	docToks, docSet := state.ensureTokens()
	if len(docToks) == 0 {
		return false
	}

	// Check exact token membership or contiguous substring inside a Hangul word
	// for 3+ syllable Hangul queries (so "인덱스" matches "인덱스를" and "데이터베이스"
	// matches "데이터베이스에서", while rejecting non-contiguous bigram collisions).
	tokenMatchesDoc := func(tok string) bool {
		if _, ok := docSet[tok]; ok {
			return true
		}
		if analyze.IsPureHangul(tok) && len([]rune(tok)) >= 3 {
			for _, dt := range docToks {
				if len(dt) > len(tok) && analyze.IsPureHangul(dt) && strings.Contains(dt, tok) {
					return true
				}
			}
		}
		return false
	}

	// Whole-term Korean particle roots and Chinese SC<->TC script variants.
	allTokensPresent := func(raw string) bool {
		toks := analyze.TokenizeQuery(raw)
		if len(toks) == 0 {
			return false
		}
		for _, tok := range toks {
			if !tokenMatchesDoc(tok) {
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

	for _, grp := range qGroups {
		matched := false
		for _, qt := range grp {
			if tokenMatchesDoc(qt) {
				matched = true
				break
			}
			if slices.ContainsFunc(analyze.KoreanParticleAlternatives(qt), tokenMatchesDoc) {
				matched = true
				break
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
				dStems := state.ensureStems()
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
			// Tier 4 checked-compound parity: match compound tokens containing qt
			// when the remaining prefix/suffix exists in search_vocab.
			if vocabLookup != nil && len([]rune(qt)) >= 5 && !analyze.IsCJKOrHangul(qt) {
				var cands []string
				for _, dt := range docToks {
					if len(dt) > len(qt) && strings.Contains(dt, qt) {
						cands = append(cands, dt)
					}
				}
				if len(cands) > 0 {
					lookups := collectCompoundRemainderLookups(cands, qt)
					if len(lookups) > 0 {
						known := vocabLookup(lookups)
						for _, cand := range cands {
							if isCheckedCompoundWithSet(cand, qt, known) {
								matched = true
								break
							}
						}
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

func matchesAnalyzedPhraseState(state *docEvalState, rawPhrase string) bool {
	docSeq := state.ensureSeq()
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
	if matchStart < 0 && !caseSensitive {
		// Fall back to Korean particle roots and Chinese SC<->TC script variants so
		// Tier 3 hits center and highlight the actual matched root or script form.
		var expanded []string
		for _, term := range terms {
			expanded = append(expanded, analyze.KoreanParticleAlternatives(term)...)
			expanded = append(expanded, analyze.ChineseScriptVariants(term)...)
		}
		if len(expanded) > 0 {
			matchStart, matchEnd = findFirstMatchSpan(text, expanded, false)
		}
	}
	if matchStart < 0 {
		// No literal span (e.g. stem/normalized match); return clean prefix.
		prefix := truncateRunes(text, maxChars)
		return []*leapmuxv1.SearchTextSegment{{Text: prefix, Matched: false}}, 0, 0
	}

	return BuildSnippetForByteSpan(text, matchStart, matchEnd, maxChars)
}

// BuildSnippetForByteSpan builds a rune-safe snippet window around exact UTF-8
// byte offsets [matchStart, matchEnd) in text.
func BuildSnippetForByteSpan(text string, matchStart, matchEnd, maxChars int) ([]*leapmuxv1.SearchTextSegment, uint64, uint64) {
	if maxChars <= 0 {
		maxChars = contracts.SearchDefaultSnippetChars
	}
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
	bestStart := -1
	bestEnd := -1
	for _, term := range terms {
		if term == "" {
			continue
		}
		if start, end := analyze.FindLiteralSpan(text, term, caseSensitive, false); start >= 0 {
			if bestStart < 0 || start < bestStart {
				bestStart = start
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

// Size-limited LRU cache for Tier 3/4 vocabulary query expansions.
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
