package rank

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	bm25K1 = 1.2
	bm25B  = 0.75

	// FieldMask bits stored in SearchHitStats.field_mask.
	FieldMaskTitle      uint32 = 1 << 0
	FieldMaskPath       uint32 = 1 << 1
	FieldMaskIdentifier uint32 = 1 << 2
	FieldMaskBody       uint32 = 1 << 3
	FieldMaskAuxiliary  uint32 = 1 << 4
)

// MergeCorpusStats sums doc_count, total_token_len, and per-term doc_freqs
// across multiple Workers so every hit is ranked on identical global IDF.
func MergeCorpusStats(statsList []*leapmuxv1.SearchCorpusStats) *leapmuxv1.SearchCorpusStats {
	merged := &leapmuxv1.SearchCorpusStats{}
	dfMap := make(map[string]uint32)
	for _, st := range statsList {
		if st == nil {
			continue
		}
		merged.DocCount += st.GetDocCount()
		merged.TotalTokenLen += st.GetTotalTokenLen()
		for _, tc := range st.GetDocFreqs() {
			if tc == nil || tc.GetTerm() == "" {
				continue
			}
			dfMap[tc.GetTerm()] += tc.GetCount()
		}
	}
	if len(dfMap) > 0 {
		terms := make([]string, 0, len(dfMap))
		for t := range dfMap {
			terms = append(terms, t)
		}
		slices.Sort(terms)
		merged.DocFreqs = make([]*leapmuxv1.SearchTermCount, 0, len(terms))
		for _, t := range terms {
			merged.DocFreqs = append(merged.DocFreqs, &leapmuxv1.SearchTermCount{
				Term:  t,
				Count: dfMap[t],
			})
		}
	}
	return merged
}

// ScoreHit computes the ranking score for any SearchHit. CODE hits use their
// deterministic non-IDF DomainScore; inverted-index domains (CHAT, ARTIFACT,
// MEMORY, REVIEW, AUTOMATION) use Distributed BM25 over globalStats.
func ScoreHit(hit *leapmuxv1.SearchHit, globalStats *leapmuxv1.SearchCorpusStats, nowMs int64, activeWorkspaceID string) float64 {
	if hit == nil {
		return 0
	}
	stats := hit.GetStats()
	if hit.GetDomain() == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE {
		score := stats.GetDomainScore()
		if stats.GetWorkspaceMatch() {
			score *= 1.15
		}
		return score
	}
	return ScoreBM25(hit, globalStats, nowMs, activeWorkspaceID)
}

// ScoreBM25 computes Distributed Okapi BM25 over globalStats combined with
// tier, field, exact-phrase, workspace, and recency multipliers.
func ScoreBM25(hit *leapmuxv1.SearchHit, globalStats *leapmuxv1.SearchCorpusStats, nowMs int64, activeWorkspaceID string) float64 {
	stats := hit.GetStats()
	if stats == nil {
		return recencyBonus(hit.GetTimestampMs(), nowMs)
	}
	n := float64(1)
	avgDL := float64(64)
	dfMap := make(map[string]float64)
	if globalStats != nil {
		if globalStats.GetDocCount() > 0 {
			n = float64(globalStats.GetDocCount())
		}
		if globalStats.GetDocCount() > 0 && globalStats.GetTotalTokenLen() > 0 {
			avgDL = float64(globalStats.GetTotalTokenLen()) / float64(globalStats.GetDocCount())
		}
		for _, tc := range globalStats.GetDocFreqs() {
			dfMap[tc.GetTerm()] = float64(tc.GetCount())
		}
	}
	dl := float64(stats.GetDocTokenLen())
	if dl <= 0 {
		dl = avgDL
	}

	bm25 := 0.0
	for _, tfItem := range stats.GetTermFreqs() {
		tf := float64(tfItem.GetCount())
		if tf <= 0 {
			continue
		}
		df := dfMap[tfItem.GetTerm()]
		if df < 0 {
			df = 0
		}
		if df > n {
			n = df
		}
		idf := math.Log(1.0 + (n-df+0.5)/(df+0.5))
		denom := tf + bm25K1*(1.0-bm25B+bm25B*(dl/avgDL))
		bm25 += idf * (tf * (bm25K1 + 1.0)) / denom
	}
	if bm25 == 0 {
		// Filter-only or stem/compound hit without literal TF still gets a base score.
		bm25 = 1.0
	}

	tierMult := 1.0
	switch stats.GetMatchTier() {
	case 1:
		tierMult = 1.35
	case 2:
		tierMult = 1.15
	case 3:
		tierMult = 0.90
	case 4:
		tierMult = 0.75
	}

	fieldMult := 1.0
	mask := stats.GetFieldMask()
	if mask&FieldMaskTitle != 0 {
		fieldMult += 0.40
	}
	if mask&FieldMaskPath != 0 {
		fieldMult += 0.30
	}
	if mask&FieldMaskIdentifier != 0 {
		fieldMult += 0.25
	}
	if mask&FieldMaskBody != 0 {
		fieldMult += 0.10
	}

	score := bm25 * tierMult * fieldMult
	if stats.GetExactPhrase() {
		score *= 1.25
	}
	if stats.GetWorkspaceMatch() || (activeWorkspaceID != "" && hit.GetChat().GetWorkspaceId() == activeWorkspaceID) {
		score *= 1.15
	}
	score += recencyBonus(hit.GetTimestampMs(), nowMs)
	return score
}

// ScoreCodeHit computes a deterministic non-IDF score for a CODE hit using
// exact filename/path match, identifier boundary match, match density, active
// workspace boost, and recency.
func ScoreCodeHit(relPath, lineText, queryText string, matchStart, matchEnd int, totalInFile uint32, workspaceMatch bool, mtimeMs, nowMs int64) float64 {
	score := 10.0
	lowerQ := strings.ToLower(strings.TrimSpace(queryText))
	lowerRel := strings.ToLower(relPath)
	lowerBase := strings.ToLower(filepath.Base(relPath))

	if lowerQ != "" {
		if lowerBase == lowerQ {
			score += 8.0
		} else if strings.Contains(lowerBase, lowerQ) {
			score += 4.5
		} else if strings.Contains(lowerRel, lowerQ) {
			score += 2.5
		}
	}

	// Identifier boundary bonus (whole word or symbol boundary).
	if matchStart >= 0 && matchEnd > matchStart && matchEnd <= len(lineText) {
		if isIdentBoundary(lineText, matchStart, matchEnd) {
			score += 3.0
		}
		if queryText != "" && lineText[matchStart:matchEnd] == queryText {
			score += 1.5 // exact-case bonus
		}
	}

	// Diminishing-returns density bonus for multiple matches in the same file.
	if totalInFile > 1 {
		score += math.Min(3.0, math.Log2(float64(totalInFile)))
	}
	if workspaceMatch {
		score *= 1.15
	}
	score += recencyBonus(mtimeMs, nowMs)
	return score
}

func isIdentBoundary(s string, start, end int) bool {
	isIdent := func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
	}
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		if isIdent(r) {
			return false
		}
	}
	if end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		if isIdent(r) {
			return false
		}
	}
	return true
}

func recencyBonus(tsMs, nowMs int64) float64 {
	if tsMs <= 0 || nowMs <= 0 {
		return 0
	}
	ageMs := max(nowMs-tsMs, 0)
	ageDays := float64(ageMs) / (24 * 60 * 60 * 1000)
	return 0.5 / (1.0 + ageDays/30.0)
}

// SortHits sorts hits deterministically according to sortMode using
// globalStats for SEARCH_SORT_BEST.
func SortHits(hits []*leapmuxv1.SearchHit, sortMode leapmuxv1.SearchSort, globalStats *leapmuxv1.SearchCorpusStats, nowMs int64, activeWorkspaceID string) {
	sortHitsWithStats(hits, sortMode, func(*leapmuxv1.SearchHit) *leapmuxv1.SearchCorpusStats {
		return globalStats
	}, nowMs, activeWorkspaceID)
}

// SortHitsByDomain sorts hits deterministically according to sortMode, scoring
// each hit against its own domain's SearchCorpusStats in domainStats so shared
// vocabularies or differing corpus sizes across domains do not contaminate
// Distributed BM25 IDF.
func SortHitsByDomain(hits []*leapmuxv1.SearchHit, sortMode leapmuxv1.SearchSort, domainStats map[leapmuxv1.SearchDomain]*leapmuxv1.SearchCorpusStats, nowMs int64, activeWorkspaceID string) {
	sortHitsWithStats(hits, sortMode, func(h *leapmuxv1.SearchHit) *leapmuxv1.SearchCorpusStats {
		if domainStats == nil || h == nil {
			return nil
		}
		return domainStats[h.GetDomain()]
	}, nowMs, activeWorkspaceID)
}

func sortHitsWithStats(hits []*leapmuxv1.SearchHit, sortMode leapmuxv1.SearchSort, statsForHit func(*leapmuxv1.SearchHit) *leapmuxv1.SearchCorpusStats, nowMs int64, activeWorkspaceID string) {
	if len(hits) <= 1 {
		return
	}
	if sortMode == leapmuxv1.SearchSort_SEARCH_SORT_UNSPECIFIED {
		sortMode = leapmuxv1.SearchSort_SEARCH_SORT_BEST
	}
	scores := make(map[*leapmuxv1.SearchHit]float64, len(hits))
	if sortMode == leapmuxv1.SearchSort_SEARCH_SORT_BEST {
		for _, h := range hits {
			scores[h] = ScoreHit(h, statsForHit(h), nowMs, activeWorkspaceID)
		}
	}
	slices.SortStableFunc(hits, func(a, b *leapmuxv1.SearchHit) int {
		switch sortMode {
		case leapmuxv1.SearchSort_SEARCH_SORT_NEWEST:
			if c := cmp.Compare(b.GetTimestampMs(), a.GetTimestampMs()); c != 0 {
				return c
			}
		case leapmuxv1.SearchSort_SEARCH_SORT_OLDEST:
			if c := cmp.Compare(a.GetTimestampMs(), b.GetTimestampMs()); c != 0 {
				return c
			}
		case leapmuxv1.SearchSort_SEARCH_SORT_SOURCE:
			pa := hitSortPath(a)
			pb := hitSortPath(b)
			if c := strings.Compare(pa, pb); c != 0 {
				return c
			}
			if c := cmp.Compare(a.GetLocator().GetLine(), b.GetLocator().GetLine()); c != 0 {
				return c
			}
		default: // SEARCH_SORT_BEST
			sa, sb := scores[a], scores[b]
			if math.Abs(sa-sb) > 1e-9 {
				if sb > sa {
					return 1
				}
				return -1
			}
		}
		// Deterministic tie-breakers: timestamp DESC, worker_id ASC, hit_id ASC.
		if c := cmp.Compare(b.GetTimestampMs(), a.GetTimestampMs()); c != 0 {
			return c
		}
		if c := strings.Compare(a.GetWorkerId(), b.GetWorkerId()); c != 0 {
			return c
		}
		return strings.Compare(a.GetHitId(), b.GetHitId())
	})
}

func hitSortPath(h *leapmuxv1.SearchHit) string {
	if c := h.GetCode(); c != nil {
		return c.GetRelPath()
	}
	if h.GetSubtitle() != "" {
		return h.GetSubtitle()
	}
	return h.GetTitle()
}

// WorkerCursor is an opaque per-Worker offset cursor carried in SearchCommonQuery.cursor.
type WorkerCursor struct {
	Offset int `json:"o"`
}

// EncodeWorkerCursor encodes a single-Worker offset cursor.
func EncodeWorkerCursor(offset int) string {
	raw, _ := json.Marshal(WorkerCursor{Offset: offset})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeWorkerCursor parses a single-Worker offset cursor (empty string returns 0).
func DecodeWorkerCursor(raw string) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid search cursor: %w", err)
	}
	var c WorkerCursor
	if err := json.Unmarshal(decoded, &c); err != nil || c.Offset < 0 {
		return 0, fmt.Errorf("invalid search cursor")
	}
	return c.Offset, nil
}

// CompositeCursor stores per-Worker cursors and frozen global_corpus_stats across pages.
type CompositeCursor struct {
	WorkerCursors map[string]string `json:"w,omitempty"`
	DocCount      uint64            `json:"n,omitempty"`
	TotalTokenLen uint64            `json:"l,omitempty"`
	DocFreqs      map[string]uint32 `json:"df,omitempty"`
}

// EncodeCompositeCursor serializes per-Worker cursors and global corpus stats.
func EncodeCompositeCursor(workerCursors map[string]string, globalStats *leapmuxv1.SearchCorpusStats) string {
	c := CompositeCursor{
		WorkerCursors: workerCursors,
	}
	if globalStats != nil {
		c.DocCount = globalStats.GetDocCount()
		c.TotalTokenLen = globalStats.GetTotalTokenLen()
		if len(globalStats.GetDocFreqs()) > 0 {
			c.DocFreqs = make(map[string]uint32, len(globalStats.GetDocFreqs()))
			for _, tc := range globalStats.GetDocFreqs() {
				c.DocFreqs[tc.GetTerm()] = tc.GetCount()
			}
		}
	}
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeCompositeCursor parses a composite multi-Worker cursor.
func DecodeCompositeCursor(raw string) (map[string]string, *leapmuxv1.SearchCorpusStats, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid composite cursor: %w", err)
	}
	var c CompositeCursor
	if err := json.Unmarshal(decoded, &c); err != nil {
		return nil, nil, fmt.Errorf("invalid composite cursor: %w", err)
	}
	var stats *leapmuxv1.SearchCorpusStats
	if c.DocCount > 0 || c.TotalTokenLen > 0 || len(c.DocFreqs) > 0 {
		stats = &leapmuxv1.SearchCorpusStats{
			DocCount:      c.DocCount,
			TotalTokenLen: c.TotalTokenLen,
		}
		terms := make([]string, 0, len(c.DocFreqs))
		for t := range c.DocFreqs {
			terms = append(terms, t)
		}
		slices.Sort(terms)
		for _, t := range terms {
			stats.DocFreqs = append(stats.DocFreqs, &leapmuxv1.SearchTermCount{
				Term:  t,
				Count: c.DocFreqs[t],
			})
		}
	}
	return c.WorkerCursors, stats, nil
}
