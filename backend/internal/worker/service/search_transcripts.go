package service

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
)

func (svc *Service) handleSearchTranscripts(parentCtx context.Context, caller channel.Caller, r *leapmuxv1.SearchTranscriptsRequest, sender channel.ResponseWriter) {
	common := r.GetCommon()
	stream, ok := svc.openSearchStream(parentCtx, sender, common.GetQueryGeneration())
	if !ok {
		return
	}
	defer stream.Close()

	plan, planErr := buildSearchQueryPlan(common)
	if planErr != nil {
		stream.SendError(codes.InvalidArgument, planErr.Error())
		return
	}
	parsed := plan.parsed
	offset, err := resolveSearchOffset(common, rank.DecodeWorkerCursor)
	if err != nil {
		stream.SendError(codes.InvalidArgument, err.Error())
		return
	}
	sinceMs, err := parseRFC3339Ms(common.GetSinceRfc3339())
	if err != nil {
		stream.SendError(codes.InvalidArgument, "invalid since_rfc3339: "+err.Error())
		return
	}
	beforeMs, err := parseRFC3339Ms(common.GetBeforeRfc3339())
	if err != nil {
		stream.SendError(codes.InvalidArgument, "invalid before_rfc3339: "+err.Error())
		return
	}
	limit := clampSearchLimit(common.GetLimit())
	snippetChars := clampSnippetChars(common.GetMaxSnippetChars())
	partFilter := normalizeLowerSet(r.GetParts())
	roleFilter := ""
	for _, f := range parsed.Filters {
		if f.Key == "role" && !f.Negated {
			roleFilter = strings.ToLower(strings.TrimSpace(f.Value))
		}
	}
	useIndex := svc.ensureSearchOwnerReady(stream.ctx, caller)

	if useIndex {
		svc.Search.ownerMu.RLock()
		defer svc.Search.ownerMu.RUnlock()
		if !svc.Search.owner.MatchesUser(caller.UserID) {
			stream.SendError(codes.PermissionDenied, workerOwnerDenial)
			return
		}
	}

	opts := plan.docindexOptions(docindex.SearchOptions{
		Domains:         []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		WorkspaceID:     r.GetWorkspaceId(),
		ParentIDs:       r.GetAgentIds(),
		Providers:       r.GetProviders(),
		IncludeArchived: r.GetIncludeArchived(),
		IncludeHidden:   true,
		IncludeClosed:   r.GetIncludeClosed(),
		SinceMs:         sinceMs,
		BeforeMs:        beforeMs,
		Limit:           max(offset+limit*4, 256),
		StatsOnly:       common.GetStatsOnly(),
	})

	var (
		cands        []docindex.Candidate
		corpusStats  *leapmuxv1.SearchCorpusStats
		approximate  bool
		indexWarming bool
	)

	if useIndex && svc.Search.Docs != nil {
		res, searchErr := svc.Search.Docs.Search(stream.ctx, opts)
		if searchErr != nil {
			stream.SendError(codes.Internal, "transcript search failed")
			return
		}
		cands = res.Candidates
		corpusStats = res.CorpusStats
		approximate = res.Approximate
		indexWarming = res.IndexWarming
	} else {
		// Fallback direct worker.db scan when search engine is not attached (e.g. minimal unit tests).
		var fbErr error
		cands, corpusStats, fbErr = svc.fallbackTranscriptCandidates(stream.ctx, opts, plan)
		if fbErr != nil {
			stream.SendError(codes.Internal, "transcript search failed")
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
		locs := svc.verifyTranscriptMatchLocations(stream.ctx, cands, r, plan, partFilter, roleFilter, snippetChars)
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

	hits := svc.verifyTranscriptHits(stream.ctx, cands, r, plan, partFilter, roleFilter, snippetChars, common.GetActiveWorkspaceId())
	rankStats := common.GetGlobalCorpusStats()
	if rankStats == nil {
		rankStats = corpusStats
	}
	rank.SortHits(hits, common.GetSort(), rankStats, nowMs, common.GetActiveWorkspaceId())

	total := uint64(len(hits))
	if offset > len(hits) {
		offset = len(hits)
	}
	pageEnd := min(offset+limit, len(hits))
	pageHits := hits[offset:pageEnd]
	hasMore := pageEnd < len(hits)
	nextCursor := ""
	if hasMore {
		nextCursor = rank.EncodeWorkerCursor(pageEnd)
	}

	if !stream.SendHits(pageHits) {
		return
	}
	stream.SendEnd(&leapmuxv1.SearchStreamEnd{
		Complete:       true,
		HasMore:        hasMore,
		NextCursor:     nextCursor,
		TotalEstimated: total,
		CorpusStats:    corpusStats,
		Approximate:    approximate,
		IndexWarming:   indexWarming,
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

	rootID, wsID, title, prov, archived, closed, isHistorical, liveAgentID, agentCreatedAt, ok := svc.resolveAuthoritativeAgent(ctx, m.AgentID)
	if !ok {
		return nil, false
	}
	raw, err := msgcodec.Decompress(m.Content, m.ContentCompression)
	if err != nil {
		return nil, false
	}
	var rawSupp []byte
	if len(m.SupplementalContent) > 0 {
		rawSupp, err = msgcodec.Decompress(m.SupplementalContent, m.SupplementalContentCompression)
		if err != nil {
			return nil, false
		}
	}
	decoded, err := agent.DecodeMessageForSearch(raw, rawSupp, m.AgentSessionID, m.Completion)
	if err != nil {
		return nil, false
	}
	var plugin agent.Provider = agent.ProviderDefaults{}
	if svc.Agents != nil {
		if p := svc.Agents.Registry().Plugin(prov); p != nil {
			plugin = p
		}
	}
	parts := agent.SearchText(plugin, decoded, m.Source)
	if len(parts) == 0 {
		return nil, false
	}
	return &verifiedMessageContext{
		msg:                 m,
		agentID:             m.AgentID,
		rootAgentID:         rootID,
		workspaceID:         wsID,
		title:               title,
		provider:            prov,
		archived:            archived,
		closed:              closed,
		isHistoricalAttempt: isHistorical,
		liveAgentID:         liveAgentID,
		agentCreatedAt:      agentCreatedAt,
		parts:               parts,
	}, true
}

func (svc *Service) resolveAuthoritativeAgent(ctx context.Context, agentID string) (rootID, wsID, title string, prov leapmuxv1.AgentProvider, archived, closed, isHistoricalAttempt bool, liveAgentID, agentCreatedAt string, ok bool) {
	curr := agentID
	var firstTitle string
	var firstProv leapmuxv1.AgentProvider
	var firstCreatedAt string
	for depth := range 16 {
		var (
			parentID     sql.NullString
			rowWS        string
			rowTitle     string
			planTitle    string
			rowProv      int32
			rowArch      int
			closedAt     sql.NullString
			replacedByID sql.NullString
			rowCreatedAt string
		)
		err := svc.DB.QueryRowContext(ctx, `
			SELECT parent_agent_id, workspace_id, title, plan_title, agent_provider, workspace_archived, closed_at, replaced_by_agent_id, created_at
			FROM agents WHERE id = ?`, curr).Scan(&parentID, &rowWS, &rowTitle, &planTitle, &rowProv, &rowArch, &closedAt, &replacedByID, &rowCreatedAt)
		if err != nil {
			return "", "", "", 0, false, false, false, "", "", false
		}
		if depth == 0 {
			firstTitle = strings.TrimSpace(rowTitle)
			if firstTitle == "" {
				firstTitle = strings.TrimSpace(planTitle)
			}
			firstProv = leapmuxv1.AgentProvider(rowProv)
			firstCreatedAt = rowCreatedAt
		}
		if !parentID.Valid || parentID.String == "" {
			effTitle := firstTitle
			if effTitle == "" {
				effTitle = strings.TrimSpace(rowTitle)
			}
			if effTitle == "" {
				effTitle = strings.TrimSpace(planTitle)
			}
			effWS := rowWS
			effArchived := rowArch != 0
			effClosed := closedAt.Valid && closedAt.String != ""
			hist := false
			liveID := ""

			if replacedByID.Valid && replacedByID.String != "" {
				hist = true
				visited := map[string]struct{}{curr: {}}
				nextID := replacedByID.String
				for range 16 {
					if nextID == "" {
						break
					}
					if _, seen := visited[nextID]; seen {
						break
					}
					visited[nextID] = struct{}{}
					var (
						succWS         string
						succArch       int
						succClosedAt   sql.NullString
						succReplacedBy sql.NullString
					)
					succErr := svc.DB.QueryRowContext(ctx, `
						SELECT workspace_id, workspace_archived, closed_at, replaced_by_agent_id
						FROM agents WHERE id = ?`, nextID).Scan(&succWS, &succArch, &succClosedAt, &succReplacedBy)
					if succErr != nil {
						effClosed = true
						liveID = ""
						break
					}
					effWS = succWS
					effArchived = succArch != 0
					if !succReplacedBy.Valid || succReplacedBy.String == "" {
						if !succClosedAt.Valid || succClosedAt.String == "" {
							effClosed = false
							liveID = nextID
						} else {
							effClosed = true
							liveID = ""
						}
						break
					}
					nextID = succReplacedBy.String
				}
			}
			return curr, effWS, effTitle, firstProv, effArchived, effClosed, hist, liveID, firstCreatedAt, true
		}
		curr = parentID.String
	}
	return "", "", "", 0, false, false, false, "", "", false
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
	r *leapmuxv1.SearchTranscriptsRequest,
	plan searchQueryPlan,
	partFilter map[string]struct{},
	roleFilter string,
	snippetChars int,
	activeWorkspaceID string,
) []*leapmuxv1.SearchHit {
	parsed := plan.parsed
	queryTerms := parsed.PositiveTerms
	entries := make([]transcriptHitEntry, 0, len(cands))
	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		vm, ok := svc.loadAuthoritativeMessage(ctx, c.SourceID)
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
		tfMap := docindex.CountTermFreqs(fullText, queryTerms)
		termFreqs := make([]*leapmuxv1.SearchTermCount, 0, len(tfMap))
		for term, cnt := range tfMap {
			termFreqs = append(termFreqs, &leapmuxv1.SearchTermCount{Term: term, Count: cnt})
		}
		fieldMask := rank.FieldMaskBody
		if matchedPart.Field == agent.SearchFieldThinking || matchedPart.Field == agent.SearchFieldToolOutput || matchedPart.Field == agent.SearchFieldToolCall {
			fieldMask = rank.FieldMaskAuxiliary
		}
		if parsed.Expr != nil && plan.matches(vm.title) {
			fieldMask |= rank.FieldMaskTitle
		}
		exactPhrase := false
		if len(queryTerms) > 0 && strings.Contains(strings.ToLower(matchedPart.Text), strings.ToLower(strings.TrimSpace(parsed.Raw))) {
			exactPhrase = true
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
					ToolKind:            matchedPart.ToolKind,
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
	r *leapmuxv1.SearchTranscriptsRequest,
	plan searchQueryPlan,
	partFilter map[string]struct{},
	roleFilter string,
	snippetChars int,
) []*leapmuxv1.SearchMatchLocation {
	var locs []*leapmuxv1.SearchMatchLocation
	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		vm, ok := svc.loadAuthoritativeMessage(ctx, c.SourceID)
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

func transcriptVisibilityMatches(vm *verifiedMessageContext, r *leapmuxv1.SearchTranscriptsRequest, roleFilter string) bool {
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
	switch roleFilter {
	case "user":
		return vm.msg.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_USER
	case "agent", "assistant":
		return vm.msg.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
	case "system", "leapmux":
		return vm.msg.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX
	}
	return true
}

func selectBestMatchingPart(parts []agent.SearchPart, title string, partFilter map[string]struct{}, plan searchQueryPlan) (agent.SearchPart, uint32, bool) {
	var best agent.SearchPart
	var total uint32
	found := false
	for _, p := range parts {
		if len(partFilter) > 0 {
			if _, ok := partFilter[p.Field]; !ok {
				continue
			}
		}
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
	// If the title matched and no part filter excluded it, return the first eligible part.
	if plan.parsed.Expr != nil && len(partFilter) == 0 && plan.matches(title) && len(parts) > 0 {
		return parts[0], 1, true
	}
	return agent.SearchPart{}, 0, false
}

func countLiteralOccurrences(text string, terms []string, caseSensitive bool) uint32 {
	if len(terms) == 0 || text == "" {
		return 1
	}
	hay := text
	if !caseSensitive {
		hay = strings.ToLower(text)
	}
	var total uint32
	for _, t := range terms {
		if t == "" {
			continue
		}
		needle := t
		if !caseSensitive {
			needle = strings.ToLower(t)
		}
		total += uint32(strings.Count(hay, needle))
	}
	if total == 0 {
		return 1
	}
	return total
}

func (svc *Service) fallbackTranscriptCandidates(ctx context.Context, opts docindex.SearchOptions, plan searchQueryPlan) ([]docindex.Candidate, *leapmuxv1.SearchCorpusStats, error) {
	stats := &leapmuxv1.SearchCorpusStats{}
	if svc.DB == nil {
		return nil, stats, nil
	}
	rows, err := svc.DB.QueryContext(ctx, `SELECT id, agent_id, created_at FROM messages ORDER BY created_at DESC, seq DESC LIMIT ?`, max(opts.Limit, 500))
	if err != nil {
		return nil, stats, err
	}
	defer func() { _ = rows.Close() }()
	var out []docindex.Candidate
	for rows.Next() {
		var id, agentID, createdAt string
		if rows.Scan(&id, &agentID, &createdAt) != nil {
			continue
		}
		vm, ok := svc.loadAuthoritativeMessage(ctx, id)
		if !ok {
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
		out = append(out, docindex.Candidate{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    id,
			ParentID:    agentID,
			WorkspaceID: vm.workspaceID,
			Provider:    vm.provider,
			TokenLen:    tokLen,
			MatchTier:   1,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, stats, err
	}
	return out, stats, nil
}
