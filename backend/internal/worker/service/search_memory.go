package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
)

type cachedMemoryDoc struct {
	entryID       string
	changeID      string
	level         memory.Level
	levelLabel    string
	roleName      string
	isRole        bool
	isInstruction bool
	isDeleted     bool
	title         string
	body          string
	analyzed      string
	tokenLen      uint32
	timestampMs   int64
}

type cachedMemoryCorpus struct {
	docs          []cachedMemoryDoc
	docFreqs      map[string]uint32
	totalTokenLen uint64
}

func formatMemoryLevelLabel(lvl memory.Level) string {
	switch lvl.Kind {
	case memory.LevelUser:
		return "user"
	case memory.LevelRepository:
		return "repository:" + lvl.ID
	case memory.LevelWorkspace:
		return "workspace:" + lvl.ID
	case memory.LevelRole:
		return "role:" + lvl.ID
	default:
		return lvl.ID
	}
}

func buildMemoryCacheKey(view accountstore.View, owner string) string {
	var b strings.Builder
	b.WriteString(owner)
	b.WriteByte('|')
	fmt.Fprintf(&b, "%d", view.Level().GetMemoryPosition())
	for _, ch := range view.Waiting() {
		b.WriteByte('|')
		b.WriteString(ch.ChangeID)
		if ch.Confirmed {
			b.WriteString(":1")
		} else {
			b.WriteString(":0")
		}
	}
	return b.String()
}

func (svc *Service) getOrBuildMemoryCorpus(m memoryView, owner string) *cachedMemoryCorpus {
	key := buildMemoryCacheKey(m.store, owner)
	if svc.Search != nil {
		svc.Search.memCacheMu.Lock()
		if svc.Search.memCacheKey == key && svc.Search.memCache != nil {
			cached := svc.Search.memCache
			svc.Search.memCacheMu.Unlock()
			return cached
		}
		svc.Search.memCacheMu.Unlock()
	}

	corpus := &cachedMemoryCorpus{
		docFreqs: make(map[string]uint32),
	}
	addDoc := func(d cachedMemoryDoc) {
		combined := d.title + "\n" + d.body
		toks := analyze.Tokenize(combined)
		d.analyzed = " " + strings.Join(toks, " ") + " "
		d.tokenLen = uint32(len(toks))
		corpus.totalTokenLen += uint64(d.tokenLen)
		seen := make(map[string]struct{}, len(toks))
		for _, tok := range toks {
			if _, ok := seen[tok]; !ok {
				seen[tok] = struct{}{}
				corpus.docFreqs[tok]++
			}
		}
		corpus.docs = append(corpus.docs, d)
	}

	for _, v := range m.Entries() {
		entry := v.Entry()
		if entry == nil {
			continue
		}
		lvl, ok := memory.LevelOf(entry.GetLevel())
		if !ok {
			continue
		}
		addDoc(cachedMemoryDoc{
			entryID:     v.ID(),
			changeID:    v.ChangeID,
			level:       lvl,
			levelLabel:  formatMemoryLevelLabel(lvl),
			title:       entry.GetTitle(),
			body:        entry.GetText(),
			timestampMs: v.ChangedAt.UnixMilli(),
		})
	}
	for _, v := range m.Deleted() {
		entry := v.Entry()
		if entry == nil {
			continue
		}
		lvl, ok := memory.LevelOf(entry.GetLevel())
		if !ok {
			continue
		}
		addDoc(cachedMemoryDoc{
			entryID:     v.ID(),
			changeID:    v.ChangeID,
			level:       lvl,
			levelLabel:  formatMemoryLevelLabel(lvl),
			isDeleted:   true,
			title:       entry.GetTitle(),
			body:        entry.GetText(),
			timestampMs: v.ChangedAt.UnixMilli(),
		})
	}
	for _, lvl := range m.LevelsWithInstructions() {
		ins := m.InstructionsOf(lvl)
		if strings.TrimSpace(ins.Text) == "" {
			continue
		}
		lbl := formatMemoryLevelLabel(lvl)
		addDoc(cachedMemoryDoc{
			entryID:       "instructions:" + lbl,
			changeID:      ins.ChangeID,
			level:         lvl,
			levelLabel:    lbl,
			isInstruction: true,
			title:         "Instructions (" + lbl + ")",
			body:          ins.Text,
		})
	}
	for _, role := range m.Roles() {
		rObj := role.Object.GetMemoryRole()
		if rObj == nil {
			continue
		}
		addDoc(cachedMemoryDoc{
			entryID:     "role:" + role.ID(),
			changeID:    role.ChangeID,
			roleName:    rObj.GetName(),
			levelLabel:  "role:" + rObj.GetName(),
			isRole:      true,
			title:       rObj.GetName(),
			body:        rObj.GetInstructions(),
			timestampMs: role.ChangedAt.UnixMilli(),
		})
	}

	if svc.Search != nil {
		svc.Search.memCacheMu.Lock()
		svc.Search.memCacheKey = key
		svc.Search.memCache = corpus
		svc.Search.memCacheMu.Unlock()
	}
	return corpus
}

func sendSearchMemoryStreamError(stream *searchStream, err error, fallbackCode codes.Code, fallbackMsg string) {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || stream.ctx.Err() != nil {
		stream.SendContextOrError(err, fallbackCode, fallbackMsg)
		return
	}
	var refusal *memory.Refusal
	switch {
	case errors.As(err, &refusal):
		stream.SendError(refusal.Code, refusal.Text)
	case errors.Is(err, accountstore.ErrOffline):
		stream.SendError(codes.Unavailable, "This machine does not reach the Hub, so it can only save new entries.")
	case errors.Is(err, accountstore.ErrWaitsForCopy):
		stream.SendError(codes.FailedPrecondition, "This machine waits for a copy of the shared memory, so it can only save new entries.")
	default:
		stream.SendError(fallbackCode, fallbackMsg)
	}
}

func (svc *Service) handleSearchMemory(parentCtx context.Context, caller channel.Caller, r *leapmuxv1.SearchMemoryRequest, sender channel.ResponseWriter) {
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
	parsed := plan.parsed

	// Read memory snapshot via the same loadMemory + admits path as handleListMemory.
	if svc.AccountStore == nil {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{Complete: true})
		return
	}
	m, readErr := svc.loadMemory(stream.ctx, caller, memoryView.admits, false)
	if readErr != nil {
		sendSearchMemoryStreamError(stream, readErr, codes.Internal, "failed to read shared memory")
		return
	}

	// Evaluate per-query level visibility against current worker.db.
	listReq := &leapmuxv1.ListMemoryRequest{
		AgentId:        r.GetAgentId(),
		IncludeDeleted: r.GetIncludeDeleted(),
	}
	for _, lvlStr := range r.GetLevels() {
		lvl, parseErr := parseMemoryLevelString(lvlStr)
		if parseErr != nil {
			stream.SendError(codes.InvalidArgument, parseErr.Error())
			return
		}
		listReq.Levels = append(listReq.Levels, lvl)
	}
	requested, err := svc.withOwnWorkspace(stream.ctx, caller, listReq.GetLevels())
	var stated, lists func(memory.Level) bool
	if err == nil {
		_, stated, err = svc.statedLevels(stream.ctx, m, requested)
	}
	if err == nil {
		lists, err = svc.listedLevels(stream.ctx, m, caller, listReq, stated)
	}
	if err != nil {
		sendSearchMemoryStreamError(stream, err, codes.InvalidArgument, err.Error())
		return
	}

	corpus := svc.getOrBuildMemoryCorpus(m, caller.UserID.String())
	stats := &leapmuxv1.SearchCorpusStats{
		DocCount:      uint64(len(corpus.docs)),
		TotalTokenLen: corpus.totalTokenLen,
		DocFreqs:      buildDocFreqs(parsed.PositiveTerms, corpus.docFreqs),
	}
	if common.GetStatsOnly() {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{
			Complete:    true,
			CorpusStats: stats,
		})
		return
	}

	activeWS := common.GetActiveWorkspaceId()
	var hits []*leapmuxv1.SearchHit
	for _, d := range corpus.docs {
		if d.isDeleted && !r.GetIncludeDeleted() {
			continue
		}
		if d.isRole && !r.GetIncludeRoles() {
			continue
		}
		if d.isInstruction && !r.GetIncludeInstructions() {
			continue
		}
		if !d.isRole && !lists(d.level) {
			continue
		}
		if meta.sinceMs > 0 && d.timestampMs > 0 && d.timestampMs < meta.sinceMs {
			continue
		}
		if meta.beforeMs > 0 && d.timestampMs > 0 && d.timestampMs > meta.beforeMs {
			continue
		}
		combined := d.title + "\n" + d.body
		if parsed.Expr != nil && !plan.matches(combined) {
			continue
		}

		snippetTarget := d.body
		if snippetTarget == "" {
			snippetTarget = d.title
		}
		segs, startByte, endByte := plan.buildSnippet(snippetTarget, meta.snippetChars)
		termFreqs := buildTermFreqs(combined, parsed.PositiveTerms)
		fieldMask := rank.FieldMaskBody
		if parsed.Expr != nil && plan.matchesAnyPositive(d.title) {
			fieldMask |= rank.FieldMaskTitle
		}
		wsMatch := activeWS != "" && d.level.Kind == memory.LevelWorkspace && d.level.ID == activeWS
		hits = append(hits, &leapmuxv1.SearchHit{
			Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY,
			HitId:              "memory:" + d.entryID + ":" + d.changeID,
			WorkerId:           svc.WorkerID,
			Title:              d.title,
			Subtitle:           d.levelLabel,
			Snippet:            segs,
			TimestampMs:        d.timestampMs,
			TotalMatchesInItem: plan.countMatches(combined),
			Locator: &leapmuxv1.SearchSourceLocator{
				StartByte:     startByte,
				EndByte:       endByte,
				SourceVersion: d.changeID,
			},
			Stats: &leapmuxv1.SearchHitStats{
				MatchTier:      1,
				DocTokenLen:    d.tokenLen,
				TermFreqs:      termFreqs,
				FieldMask:      fieldMask,
				WorkspaceMatch: wsMatch,
			},
			Target: &leapmuxv1.SearchHit_Memory{
				Memory: &leapmuxv1.MemoryHitTarget{
					EntryId:       d.entryID,
					Level:         d.levelLabel,
					ChangeId:      d.changeID,
					RoleName:      d.roleName,
					IsRole:        d.isRole,
					IsInstruction: d.isInstruction,
				},
			},
		})
	}

	sendRankedSearchPage(stream, common, hits, stats, svc.Clock.Now().UnixMilli(), meta.offset, meta.limit, nil)
}

func looksLikeFilesystemPath(v string) bool {
	if v == "" {
		return false
	}
	if strings.HasPrefix(v, "/") || strings.HasPrefix(v, `\`) || strings.HasPrefix(v, "~") || strings.HasPrefix(v, ".") {
		return true
	}
	if len(v) >= 2 && ((v[0] >= 'a' && v[0] <= 'z') || (v[0] >= 'A' && v[0] <= 'Z')) && v[1] == ':' {
		return true
	}
	return false
}

func parseMemoryLevelString(raw string) (*leapmuxv1.MemoryLevel, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty memory level")
	}
	lower := strings.ToLower(trimmed)
	switch {
	case lower == "user":
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_User{User: &emptypb.Empty{}}}, nil
	case strings.HasPrefix(lower, "role:"):
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RoleId{RoleId: trimmed[5:]}}, nil
	case strings.HasPrefix(lower, "workspace:"):
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_WorkspaceId{WorkspaceId: trimmed[10:]}}, nil
	case strings.HasPrefix(lower, "repository_path:") || strings.HasPrefix(lower, "repo_path:"):
		p := trimmed[strings.IndexByte(trimmed, ':')+1:]
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryPath{RepositoryPath: p}}, nil
	case strings.HasPrefix(lower, "repo:") || strings.HasPrefix(lower, "repository:"):
		id := trimmed[strings.IndexByte(trimmed, ':')+1:]
		if looksLikeFilesystemPath(id) {
			return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryPath{RepositoryPath: id}}, nil
		}
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryKey{RepositoryKey: id}}, nil
	default:
		return nil, fmt.Errorf("unknown memory level %q", raw)
	}
}
