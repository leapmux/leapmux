package service

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
)

type transcriptRoleFilter struct {
	positive       []leapmuxv1.MessageSource
	negated        []leapmuxv1.MessageSource
	unknownInclude bool
}

func buildTranscriptRoleFilter(r *leapmuxv1.SearchTranscriptsRequest, filters []query.Filter) transcriptRoleFilter {
	if len(r.GetRoles()) > 0 || len(r.GetExcludeRoles()) > 0 {
		var rf transcriptRoleFilter
		for _, src := range r.GetRoles() {
			if src == leapmuxv1.MessageSource_MESSAGE_SOURCE_UNSPECIFIED {
				rf.unknownInclude = true
				continue
			}
			rf.positive = append(rf.positive, src)
		}
		for _, src := range r.GetExcludeRoles() {
			if src == leapmuxv1.MessageSource_MESSAGE_SOURCE_UNSPECIFIED {
				continue
			}
			rf.negated = append(rf.negated, src)
		}
		return rf
	}
	return parseTranscriptRoleFilter(filters)
}

func parseTranscriptRoleFilter(filters []query.Filter) transcriptRoleFilter {
	var rf transcriptRoleFilter
	for _, f := range filters {
		if f.Key != "role" {
			continue
		}
		src, ok := parseRoleMessageSource(f.Value)
		if !ok {
			if !f.Negated {
				rf.unknownInclude = true
			}
			continue
		}
		if f.Negated {
			rf.negated = append(rf.negated, src)
		} else {
			rf.positive = append(rf.positive, src)
		}
	}
	return rf
}

func parseRoleMessageSource(raw string) (leapmuxv1.MessageSource, bool) {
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

func (rf transcriptRoleFilter) matches(src leapmuxv1.MessageSource) bool {
	if rf.unknownInclude {
		return false
	}
	if len(rf.positive) > 0 && !slices.Contains(rf.positive, src) {
		return false
	}
	if len(rf.negated) > 0 && slices.Contains(rf.negated, src) {
		return false
	}
	return true
}

func (svc *Service) handleSearchTranscripts(parentCtx context.Context, caller channel.Caller, r *leapmuxv1.SearchTranscriptsRequest, sender channel.ResponseWriter) {
	common := r.GetCommon()
	stream, ok := svc.openSearchStream(parentCtx, sender, common.GetQueryGeneration())
	if !ok {
		return
	}
	defer stream.Close()

	meta, metaErr := parseSearchRequestMeta(common, true, true)
	if metaErr != nil {
		stream.SendError(codes.InvalidArgument, metaErr.Error())
		return
	}
	plan := meta.plan
	partFilter := normalizeLowerSet(r.GetParts())
	roleFilter := buildTranscriptRoleFilter(r, plan.parsed.Filters)
	useIndex := svc.ensureSearchOwnerReady(stream.ctx, caller)

	if useIndex {
		svc.Search.ownerMu.RLock()
		defer svc.Search.ownerMu.RUnlock()
		if !svc.Search.ownerMatchesLocked(caller.UserID) {
			stream.SendError(codes.PermissionDenied, workerOwnerDenial)
			return
		}
	}

	var vocabLookup func(terms []string) map[string]struct{}
	if useIndex && svc.Search.Docs != nil {
		vocabLookup = svc.Search.Docs.VocabLookup(stream.ctx)
	}
	plan = plan.withDocIndexMatcher(vocabLookup)

	opts := plan.docindexOptions(docindex.SearchOptions{
		Domains:         []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		WorkspaceID:     r.GetWorkspaceId(),
		ParentIDs:       r.GetAgentIds(),
		Providers:       r.GetProviders(),
		IncludeArchived: r.GetIncludeArchived(),
		IncludeHidden:   true,
		IncludeClosed:   r.GetIncludeClosed(),
		SinceMs:         meta.sinceMs,
		BeforeMs:        meta.beforeMs,
		Limit:           max(meta.offset+meta.limit*4, 256),
		StatsOnly:       common.GetStatsOnly(),
	})

	var (
		cands        []docindex.Candidate
		preloaded    map[string]*verifiedMessageContext
		corpusStats  *leapmuxv1.SearchCorpusStats
		approximate  bool
		indexWarming bool
	)
	agentCache := docindex.NewAgentMetaCache()

	if useIndex && svc.Search.Docs != nil {
		res, searchErr := svc.Search.Docs.Search(stream.ctx, opts)
		if searchErr != nil {
			stream.SendContextOrError(searchErr, codes.Internal, "transcript search failed")
			return
		}
		cands = res.Candidates
		corpusStats = res.CorpusStats
		approximate = res.Approximate
		indexWarming = res.IndexWarming
	} else {
		// Fallback direct worker.db scan when search engine is not attached (e.g. minimal unit tests).
		var fbErr error
		cands, preloaded, corpusStats, fbErr = svc.fallbackTranscriptCandidates(stream.ctx, opts, plan, agentCache)
		if fbErr != nil {
			stream.SendContextOrError(fbErr, codes.Internal, "transcript search failed")
			return
		}
	}

	if common.GetStatsOnly() {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{
			Complete:     true,
			CorpusStats:  corpusStats,
			Approximate:  approximate,
			IndexWarming: indexWarming,
		})
		return
	}

	// Verify EVERY candidate against current authoritative worker.db rows & visibility.
	nowMs := svc.Clock.Now().UnixMilli()

	// MATCH_LOCATIONS mode: return all matching (seq, part_id, part_field) locations for in-chat Find.
	if common.GetResultMode() == leapmuxv1.SearchResultMode_SEARCH_RESULT_MODE_MATCH_LOCATIONS {
		locs := svc.verifyTranscriptMatchLocations(stream.ctx, cands, preloaded, agentCache, r, plan, partFilter, roleFilter, meta.snippetChars)
		if !stream.SendMatchLocations(locs) {
			return
		}
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{
			Complete:       true,
			TotalEstimated: uint64(len(locs)),
			CorpusStats:    corpusStats,
			Approximate:    approximate,
			IndexWarming:   indexWarming,
		})
		return
	}

	hits := svc.verifyTranscriptHits(stream.ctx, cands, preloaded, agentCache, r, plan, partFilter, roleFilter, meta.snippetChars, common.GetActiveWorkspaceId())
	sendRankedSearchPage(stream, common, hits, corpusStats, nowMs, meta.offset, meta.limit, &leapmuxv1.SearchStreamEnd{
		Approximate:  approximate,
		IndexWarming: indexWarming,
	})
}

type verifiedMessageContext struct {
	msg                 db.Message
	agentID             string
	rootAgentID         string
	workspaceID         string
	title               string
	provider            leapmuxv1.AgentProvider
	archived            bool
	closed              bool
	isHistoricalAttempt bool
	liveAgentID         string
	agentCreatedAt      string
	parts               []agent.SearchPart
}

func (svc *Service) loadAuthoritativeMessage(ctx context.Context, messageID string) (*verifiedMessageContext, bool) {
	return svc.loadAuthoritativeMessageCached(ctx, messageID, nil)
}

func (svc *Service) loadAuthoritativeMessageCached(ctx context.Context, messageID string, agentCache docindex.AgentMetaCache) (*verifiedMessageContext, bool) {
	if svc.DB == nil {
		return nil, false
	}
	var m db.Message
	var completionNull sql.NullInt32
	err := svc.DB.QueryRowContext(ctx, `
		SELECT id, agent_id, artifact_original_message_id, artifact_original_agent_id,
		       seq, agent_session_id, source, content, content_compression,
		       supplemental_content, supplemental_content_compression, supplemental_revision,
		       completion, created_at
		FROM messages WHERE id = ?`, messageID).Scan(
		&m.ID, &m.AgentID, &m.ArtifactOriginalMessageID, &m.ArtifactOriginalAgentID,
		&m.Seq, &m.AgentSessionID, &m.Source, &m.Content, &m.ContentCompression,
		&m.SupplementalContent, &m.SupplementalContentCompression, &m.SupplementalRevision,
		&completionNull, &m.CreatedAt)
	if err != nil {
		return nil, false
	}
	if completionNull.Valid {
		c := leapmuxv1.MessageCompletion(completionNull.Int32)
		m.Completion = &c
	}

	meta, ok, err := docindex.ResolveRootAgentMeta(ctx, svc.DB, m.AgentID, agentCache)
	if err != nil || !ok {
		return nil, false
	}
	var registry *agent.Registry
	if svc.Agents != nil {
		registry = svc.Agents.Registry()
	}
	parts, ok := docindex.DecodeMessageSearchParts(
		registry,
		m.Content, m.ContentCompression,
		m.SupplementalContent, m.SupplementalContentCompression,
		m.AgentSessionID, m.Completion,
		meta.Provider, m.Source,
	)
	if !ok {
		return nil, false
	}
	return &verifiedMessageContext{
		msg:                 m,
		agentID:             m.AgentID,
		rootAgentID:         meta.RootID,
		workspaceID:         meta.WorkspaceID,
		title:               meta.Title,
		provider:            meta.Provider,
		archived:            meta.Archived,
		closed:              meta.Closed,
		isHistoricalAttempt: meta.IsHistoricalAttempt,
		liveAgentID:         meta.LiveAgentID,
		agentCreatedAt:      meta.AgentCreatedAt,
		parts:               parts,
	}, true
}

type transcriptHitEntry struct {
	hit            *leapmuxv1.SearchHit
	origKey        string
	isClone        bool
	agentCreatedAt string
}

func (svc *Service) verifyTranscriptHits(
	ctx context.Context,
	cands []docindex.Candidate,
	preloaded map[string]*verifiedMessageContext,
	agentCache docindex.AgentMetaCache,
	r *leapmuxv1.SearchTranscriptsRequest,
	plan searchQueryPlan,
	partFilter map[string]struct{},
	roleFilter transcriptRoleFilter,
	snippetChars int,
	activeWorkspaceID string,
) []*leapmuxv1.SearchHit {
	parsed := plan.parsed
	queryTerms := parsed.PositiveTerms
	exactPhraseNeedle := buildExactPhraseNeedle(plan)
	entries := make([]transcriptHitEntry, 0, len(cands))
	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		vm, ok := preloaded[c.SourceID]
		if !ok || vm == nil {
			vm, ok = svc.loadAuthoritativeMessageCached(ctx, c.SourceID, agentCache)
		}
		if !ok {
			continue
		}
		if !transcriptVisibilityMatches(vm, r, roleFilter) {
			continue
		}
		matchedPart, matchedCount, ok := selectBestMatchingPart(vm.parts, vm.title, partFilter, plan)
		if !ok {
			continue
		}

		// Compute authoritative snippet & UTF-8 byte offsets.
		segs, startByte, endByte := plan.buildSnippet(matchedPart.Text, snippetChars)
		fullText := vm.title + "\n" + matchedPart.Text
		termFreqs := buildTermFreqs(fullText, queryTerms)
		fieldMask := rank.FieldMaskBody
		if matchedPart.Field == agent.SearchFieldThinking || matchedPart.Field == agent.SearchFieldToolOutput || matchedPart.Field == agent.SearchFieldToolCall {
			fieldMask = rank.FieldMaskAuxiliary
		}
		if parsed.Expr != nil && plan.matchesAnyPositive(vm.title) {
			fieldMask |= rank.FieldMaskTitle
		}
		exactPhrase := false
		if exactPhraseNeedle != "" {
			start, _ := analyze.FindLiteralSpan(matchedPart.Text, exactPhraseNeedle, plan.caseSensitive, plan.wholeWord)
			exactPhrase = start >= 0
		}

		tsMs := c.UpdatedAtMs
		if tsMs == 0 && !vm.msg.CreatedAt.IsZero() {
			tsMs = vm.msg.CreatedAt.UnixMilli()
		}

		title := vm.title
		if title == "" {
			title = vm.agentID
		}
		hit := &leapmuxv1.SearchHit{
			Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
			HitId:              fmt.Sprintf("chat:%s:%d:%s", vm.agentID, vm.msg.Seq, matchedPart.PartID),
			WorkerId:           svc.WorkerID,
			Title:              title,
			Subtitle:           fmt.Sprintf("#%d · %s", vm.msg.Seq, matchedPart.Field),
			Snippet:            segs,
			TimestampMs:        tsMs,
			TotalMatchesInItem: matchedCount,
			IsArchived:         vm.archived,
			IsClosed:           vm.closed,
			ContentTruncated:   matchedPart.Truncated,
			Locator: &leapmuxv1.SearchSourceLocator{
				PartId:        matchedPart.PartID,
				StartByte:     startByte,
				EndByte:       endByte,
				SourceVersion: c.SourceVersion,
			},
			Stats: &leapmuxv1.SearchHitStats{
				MatchTier:      c.MatchTier,
				DocTokenLen:    c.TokenLen,
				TermFreqs:      termFreqs,
				FieldMask:      fieldMask,
				ExactPhrase:    exactPhrase,
				WorkspaceMatch: activeWorkspaceID != "" && vm.workspaceID == activeWorkspaceID,
			},
			Target: &leapmuxv1.SearchHit_Chat{
				Chat: &leapmuxv1.ChatHitTarget{
					AgentId:             vm.agentID,
					WorkspaceId:         vm.workspaceID,
					MessageId:           vm.msg.ID,
					Seq:                 vm.msg.Seq,
					Provider:            vm.provider,
					PartField:           matchedPart.Field,
					ToolKind:            string(matchedPart.ToolKind),
					SpanId:              matchedPart.SpanID,
					IsHistoricalAttempt: vm.isHistoricalAttempt,
					LiveAgentId:         vm.liveAgentID,
				},
			},
		}

		origMsgID := vm.msg.ArtifactOriginalMessageID
		origAgentID := vm.msg.ArtifactOriginalAgentID
		isClone := origMsgID != ""
		if !isClone {
			origMsgID = vm.msg.ID
			origAgentID = vm.msg.AgentID
		}
		entries = append(entries, transcriptHitEntry{
			hit:            hit,
			origKey:        origAgentID + "\x00" + origMsgID,
			isClone:        isClone,
			agentCreatedAt: vm.agentCreatedAt,
		})
	}
	if r.GetIncludeSuperseded() {
		hits := make([]*leapmuxv1.SearchHit, len(entries))
		for i, e := range entries {
			hits[i] = e.hit
		}
		return hits
	}
	return collapseSupersededTranscriptHits(entries)
}

func buildExactPhraseNeedle(plan searchQueryPlan) string {
	if plan.regex {
		return ""
	}
	if plan.literal {
		return strings.TrimSpace(plan.parsed.Raw)
	}
	if len(plan.parsed.PositiveTerms) == 0 {
		return ""
	}
	if len(plan.parsed.PositiveTerms) == 1 {
		return strings.TrimSpace(plan.parsed.PositiveTerms[0])
	}
	return strings.TrimSpace(strings.Join(plan.parsed.PositiveTerms, " "))
}

func collapseSupersededTranscriptHits(entries []transcriptHitEntry) []*leapmuxv1.SearchHit {
	type group struct {
		best  transcriptHitEntry
		count int
	}
	groups := make(map[string]*group, len(entries))
	order := make([]string, 0, len(entries))
	for _, e := range entries {
		g, ok := groups[e.origKey]
		if !ok {
			groups[e.origKey] = &group{best: e, count: 1}
			order = append(order, e.origKey)
			continue
		}
		g.count++
		if isBetterCanonicalTranscriptCopy(e, g.best) {
			g.best = e
		}
	}
	hits := make([]*leapmuxv1.SearchHit, 0, len(order))
	for _, key := range order {
		g := groups[key]
		if g.count == 2 {
			g.best.hit.DuplicateSummary = "Also in 1 earlier copy"
		} else if g.count > 2 {
			g.best.hit.DuplicateSummary = fmt.Sprintf("Also in %d copies", g.count-1)
		}
		hits = append(hits, g.best.hit)
	}
	return hits
}

func isBetterCanonicalTranscriptCopy(a, b transcriptHitEntry) bool {
	if a.hit.GetIsClosed() != b.hit.GetIsClosed() {
		return !a.hit.GetIsClosed()
	}
	if a.hit.GetChat().GetIsHistoricalAttempt() != b.hit.GetChat().GetIsHistoricalAttempt() {
		return !a.hit.GetChat().GetIsHistoricalAttempt()
	}
	if a.hit.GetIsArchived() != b.hit.GetIsArchived() {
		return !a.hit.GetIsArchived()
	}
	if a.hit.GetTimestampMs() != b.hit.GetTimestampMs() {
		return a.hit.GetTimestampMs() > b.hit.GetTimestampMs()
	}
	if a.agentCreatedAt != b.agentCreatedAt {
		return a.agentCreatedAt > b.agentCreatedAt
	}
	if a.isClone != b.isClone {
		return a.isClone
	}
	return a.hit.GetHitId() > b.hit.GetHitId()
}

func (svc *Service) verifyTranscriptMatchLocations(
	ctx context.Context,
	cands []docindex.Candidate,
	preloaded map[string]*verifiedMessageContext,
	agentCache docindex.AgentMetaCache,
	r *leapmuxv1.SearchTranscriptsRequest,
	plan searchQueryPlan,
	partFilter map[string]struct{},
	roleFilter transcriptRoleFilter,
	snippetChars int,
) []*leapmuxv1.SearchMatchLocation {
	var locs []*leapmuxv1.SearchMatchLocation
	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		vm, ok := preloaded[c.SourceID]
		if !ok || vm == nil {
			vm, ok = svc.loadAuthoritativeMessageCached(ctx, c.SourceID, agentCache)
		}
		if !ok || !transcriptVisibilityMatches(vm, r, roleFilter) {
			continue
		}
		for _, p := range vm.parts {
			if len(partFilter) > 0 {
				if _, want := partFilter[p.Field]; !want {
					continue
				}
			}
			if plan.parsed.Expr != nil && !plan.matches(p.Text) {
				continue
			}
			segs, _, _ := plan.buildSnippet(p.Text, min(snippetChars, 140))
			locs = append(locs, &leapmuxv1.SearchMatchLocation{
				AgentId:    vm.agentID,
				Seq:        vm.msg.Seq,
				MessageId:  vm.msg.ID,
				PartId:     p.PartID,
				PartField:  p.Field,
				MatchCount: plan.countMatches(p.Text),
				Preview:    segs,
			})
		}
	}
	slices.SortFunc(locs, func(a, b *leapmuxv1.SearchMatchLocation) int {
		if a.GetSeq() != b.GetSeq() {
			if a.GetSeq() < b.GetSeq() {
				return -1
			}
			return 1
		}
		return strings.Compare(a.GetPartId(), b.GetPartId())
	})
	return locs
}

func transcriptVisibilityMatches(vm *verifiedMessageContext, r *leapmuxv1.SearchTranscriptsRequest, roleFilter transcriptRoleFilter) bool {
	if vm.archived && !r.GetIncludeArchived() {
		return false
	}
	if vm.closed && !r.GetIncludeClosed() {
		return false
	}
	if r.GetWorkspaceId() != "" && vm.workspaceID != r.GetWorkspaceId() {
		return false
	}
	if len(r.GetAgentIds()) > 0 && !slices.Contains(r.GetAgentIds(), vm.agentID) {
		return false
	}
	if len(r.GetProviders()) > 0 && !slices.Contains(r.GetProviders(), vm.provider) {
		return false
	}
	return roleFilter.matches(vm.msg.Source)
}

func selectBestMatchingPart(parts []agent.SearchPart, title string, partFilter map[string]struct{}, plan searchQueryPlan) (agent.SearchPart, uint32, bool) {
	eligible := make([]agent.SearchPart, 0, len(parts))
	for _, p := range parts {
		if len(partFilter) > 0 {
			if _, ok := partFilter[p.Field]; !ok {
				continue
			}
		}
		eligible = append(eligible, p)
	}
	if len(eligible) == 0 {
		return agent.SearchPart{}, 0, false
	}

	if plan.parsed.Expr != nil {
		var combined strings.Builder
		if len(partFilter) == 0 && title != "" {
			combined.WriteString(title)
		}
		for _, p := range eligible {
			if combined.Len() > 0 {
				combined.WriteByte('\n')
			}
			combined.WriteString(p.Text)
		}
		if !plan.matches(combined.String()) {
			return agent.SearchPart{}, 0, false
		}
	}

	var best agent.SearchPart
	var total uint32
	found := false
	for _, p := range eligible {
		if plan.parsed.Expr == nil || plan.matches(p.Text) {
			total++
			if !found {
				best = p
				found = true
			}
		}
	}
	if found {
		return best, total, true
	}
	// Combined document matched (e.g. cross-part AND or title + part): pick the
	// first eligible part containing a positive term/regex, or fall back to eligible[0].
	for _, p := range eligible {
		if plan.matchesAnyPositive(p.Text) {
			total++
			if !found {
				best = p
				found = true
			}
		}
	}
	if found {
		return best, total, true
	}
	return eligible[0], 1, true
}

func (svc *Service) fallbackTranscriptCandidates(
	ctx context.Context,
	opts docindex.SearchOptions,
	plan searchQueryPlan,
	agentCache docindex.AgentMetaCache,
) ([]docindex.Candidate, map[string]*verifiedMessageContext, *leapmuxv1.SearchCorpusStats, error) {
	stats := &leapmuxv1.SearchCorpusStats{}
	if svc.DB == nil {
		return nil, nil, stats, nil
	}
	rows, err := svc.DB.QueryContext(ctx, `SELECT id, agent_id, CAST(created_at AS TEXT) FROM messages ORDER BY created_at DESC, seq DESC LIMIT ?`, max(opts.Limit, 500))
	if err != nil {
		return nil, nil, stats, err
	}
	type msgStub struct {
		id        string
		agentID   string
		createdAt string
	}
	var stubs []msgStub
	for rows.Next() {
		var s msgStub
		if rows.Scan(&s.id, &s.agentID, &s.createdAt) == nil {
			stubs = append(stubs, s)
		}
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return nil, nil, stats, rowsErr
	}

	var out []docindex.Candidate
	preloaded := make(map[string]*verifiedMessageContext, len(stubs))
	for _, stub := range stubs {
		if ctx.Err() != nil {
			return nil, nil, stats, ctx.Err()
		}
		tsMs := parseWorkerTimeMs(stub.createdAt)
		if opts.SinceMs > 0 && tsMs > 0 && tsMs < opts.SinceMs {
			continue
		}
		if opts.BeforeMs > 0 && tsMs > 0 && tsMs > opts.BeforeMs {
			continue
		}
		vm, ok := svc.loadAuthoritativeMessageCached(ctx, stub.id, agentCache)
		if !ok {
			continue
		}
		if tsMs == 0 && !vm.msg.CreatedAt.IsZero() {
			tsMs = vm.msg.CreatedAt.UnixMilli()
		}
		if opts.SinceMs > 0 && tsMs > 0 && tsMs < opts.SinceMs {
			continue
		}
		if opts.BeforeMs > 0 && tsMs > 0 && tsMs > opts.BeforeMs {
			continue
		}
		stats.DocCount++
		var combined strings.Builder
		combined.WriteString(vm.title)
		for _, p := range vm.parts {
			combined.WriteByte('\n')
			combined.WriteString(p.Text)
		}
		tokLen := uint32(len(analyze.Tokenize(combined.String())))
		stats.TotalTokenLen += uint64(tokLen)
		if plan.parsed.Expr != nil && !plan.matches(combined.String()) {
			continue
		}
		preloaded[stub.id] = vm
		out = append(out, docindex.Candidate{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    stub.id,
			ParentID:    stub.agentID,
			WorkspaceID: vm.workspaceID,
			Provider:    vm.provider,
			UpdatedAtMs: tsMs,
			TokenLen:    tokLen,
			MatchTier:   1,
		})
	}
	return out, preloaded, stats, nil
}
