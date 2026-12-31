package rank_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
)

func TestDistributedBM25RareTermBeatsCommonTermAcrossWorkers(t *testing.T) {
	t.Parallel()

	// Worker A has 100 docs, Worker B has 900 docs. "auth" appears in 400 docs total,
	// "kdf_nonce" appears in only 2 docs total.
	merged := rank.MergeCorpusStats([]*leapmuxv1.SearchCorpusStats{
		{
			DocCount:      100,
			TotalTokenLen: 10000,
			DocFreqs: []*leapmuxv1.SearchTermCount{
				{Term: "auth", Count: 50},
				{Term: "kdf_nonce", Count: 1},
			},
		},
		{
			DocCount:      900,
			TotalTokenLen: 90000,
			DocFreqs: []*leapmuxv1.SearchTermCount{
				{Term: "auth", Count: 350},
				{Term: "kdf_nonce", Count: 1},
			},
		},
	})
	assert.Equal(t, uint64(1000), merged.GetDocCount())
	assert.Equal(t, uint64(100000), merged.GetTotalTokenLen())

	commonHit := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
		HitId:       "h-common",
		WorkerId:    "w-a",
		TimestampMs: 1_700_000_000_000,
		Stats: &leapmuxv1.SearchHitStats{
			MatchTier:   1,
			DocTokenLen: 100,
			FieldMask:   rank.FieldMaskBody,
			TermFreqs:   []*leapmuxv1.SearchTermCount{{Term: "auth", Count: 2}},
		},
	}
	rareHit := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
		HitId:       "h-rare",
		WorkerId:    "w-b",
		TimestampMs: 1_700_000_000_000,
		Stats: &leapmuxv1.SearchHitStats{
			MatchTier:   1,
			DocTokenLen: 100,
			FieldMask:   rank.FieldMaskBody,
			TermFreqs:   []*leapmuxv1.SearchTermCount{{Term: "kdf_nonce", Count: 1}},
		},
	}

	hits := []*leapmuxv1.SearchHit{commonHit, rareHit}
	rank.SortHits(hits, leapmuxv1.SearchSort_SEARCH_SORT_BEST, merged, 1_700_000_000_000, "")
	assert.Equal(t, "h-rare", hits[0].GetHitId(), "rare high-IDF term must rank above common term under global BM25")
}

func TestCodeScoreAndCursorRoundTrip(t *testing.T) {
	t.Parallel()

	exactFile := rank.ScoreCodeHit("src/search.go", "func search() {}", "search.go", 5, 11, 3, 1000, 2000)
	nestedSubstr := rank.ScoreCodeHit("src/util/helper.go", "mysearchfunc()", "search", 2, 8, 1, 1000, 2000)
	assert.Greater(t, exactFile, nestedSubstr)

	// Worker cursor round-trip
	cur := rank.EncodeWorkerCursor(42)
	off, err := rank.DecodeWorkerCursor(cur)
	require.NoError(t, err)
	assert.Equal(t, 42, off)
	_, err = rank.DecodeWorkerCursor("%%%not-base64%%%")
	assert.Error(t, err)

	// Composite cursor round-trip preserves global corpus stats
	stats := &leapmuxv1.SearchCorpusStats{
		DocCount:      250,
		TotalTokenLen: 12000,
		DocFreqs:      []*leapmuxv1.SearchTermCount{{Term: "retry", Count: 14}},
	}
	cc := rank.EncodeCompositeCursor(map[string]string{"w1": cur, "w2": rank.EncodeWorkerCursor(10)}, stats)
	wMap, gotStats, err := rank.DecodeCompositeCursor(cc)
	require.NoError(t, err)
	assert.Equal(t, cur, wMap["w1"])
	assert.Equal(t, uint64(250), gotStats.GetDocCount())
	require.Len(t, gotStats.GetDocFreqs(), 1)
	assert.Equal(t, uint32(14), gotStats.GetDocFreqs()[0].GetCount())
}

func TestDistributedBM25ThreeWorkerFiftyQueryParity(t *testing.T) {
	t.Parallel()

	type syntheticDoc struct {
		workerID    string
		id          string
		tokens      []string
		timestampMs int64
		fieldMask   uint32
		matchTier   uint32
	}

	// Build a 120-document corpus split across 3 heterogeneous Workers with
	// sharply skewed vocabulary distributions and document lengths:
	// - w1: 20 short docs skewed toward auth/security
	// - w2: 40 medium docs skewed toward storage/sqlite
	// - w3: 60 long docs skewed toward ui/rendering + shared cross-cutting terms
	authVocab := []string{"oauth", "jwt", "nonce", "cipher", "session", "token", "refresh", "revoke", "scope", "tenant"}
	dbVocab := []string{"sqlite", "wal", "checkpoint", "btree", "vacuum", "cursor", "fts", "trigram", "pragma", "schema"}
	uiVocab := []string{"solid", "canvas", "scroll", "virtual", "highlight", "layout", "popover", "drawer", "shortcut", "focus"}
	sharedVocab := []string{"retry", "timeout", "error", "search", "worker", "sync", "index", "cache", "stream", "cancel"}

	var corpus []syntheticDoc
	baseTS := int64(1_700_000_000_000)

	addWorkerDocs := func(workerID string, count, baseLen int, primary, secondary []string) {
		for i := range count {
			toks := make([]string, 0, baseLen+12)
			// Deterministic primary vocabulary mix.
			for j := range baseLen {
				toks = append(toks, primary[(i*3+j*7)%len(primary)])
			}
			// Inject occasional secondary and shared terms with varying TF.
			if i%2 == 0 {
				toks = append(toks, sharedVocab[i%len(sharedVocab)])
			}
			if i%3 == 0 {
				toks = append(toks, sharedVocab[(i/3)%len(sharedVocab)], sharedVocab[(i/3)%len(sharedVocab)])
			}
			if i%5 == 0 {
				toks = append(toks, secondary[(i/5)%len(secondary)])
			}
			// Rare unique cross-domain pair on specific docs.
			if i == 0 || i == count/2 {
				toks = append(toks, "kdf", "attestation")
			}
			corpus = append(corpus, syntheticDoc{
				workerID:    workerID,
				id:          fmt.Sprintf("%s-doc-%03d", workerID, i),
				tokens:      toks,
				timestampMs: baseTS + int64(i)*1000,
				fieldMask:   rank.FieldMaskBody,
				matchTier:   1,
			})
		}
	}
	addWorkerDocs("w1", 20, 12, authVocab, dbVocab)
	addWorkerDocs("w2", 40, 30, dbVocab, uiVocab)
	addWorkerDocs("w3", 60, 65, uiVocab, authVocab)

	buildStatsAndHits := func(docs []syntheticDoc, qTerms []string) (*leapmuxv1.SearchCorpusStats, []*leapmuxv1.SearchHit) {
		stats := &leapmuxv1.SearchCorpusStats{}
		dfMap := make(map[string]uint32, len(qTerms))
		qSet := make(map[string]struct{}, len(qTerms))
		for _, qt := range qTerms {
			qSet[qt] = struct{}{}
		}
		var hits []*leapmuxv1.SearchHit
		for _, d := range docs {
			stats.DocCount++
			stats.TotalTokenLen += uint64(len(d.tokens))
			tfMap := make(map[string]uint32)
			for _, tok := range d.tokens {
				if _, want := qSet[tok]; want {
					tfMap[tok]++
				}
			}
			if len(tfMap) == 0 {
				continue
			}
			var termFreqs []*leapmuxv1.SearchTermCount
			for qt := range tfMap {
				dfMap[qt]++
				termFreqs = append(termFreqs, &leapmuxv1.SearchTermCount{Term: qt, Count: tfMap[qt]})
			}
			slices.SortFunc(termFreqs, func(a, b *leapmuxv1.SearchTermCount) int {
				return strings.Compare(a.GetTerm(), b.GetTerm())
			})
			hits = append(hits, &leapmuxv1.SearchHit{
				Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
				HitId:       d.id,
				WorkerId:    d.workerID,
				TimestampMs: d.timestampMs,
				Stats: &leapmuxv1.SearchHitStats{
					MatchTier:   d.matchTier,
					DocTokenLen: uint32(len(d.tokens)),
					TermFreqs:   termFreqs,
					FieldMask:   d.fieldMask,
				},
			})
		}
		for _, qt := range qTerms {
			stats.DocFreqs = append(stats.DocFreqs, &leapmuxv1.SearchTermCount{Term: qt, Count: dfMap[qt]})
		}
		return stats, hits
	}

	// Partition corpus by Worker.
	byWorker := map[string][]syntheticDoc{}
	for _, d := range corpus {
		byWorker[d.workerID] = append(byWorker[d.workerID], d)
	}

	// Construct 50 distinct 1-to-3-term queries across all clusters.
	queries := [][]string{
		{"oauth"}, {"jwt"}, {"nonce"}, {"cipher"}, {"session"},
		{"sqlite"}, {"wal"}, {"checkpoint"}, {"btree"}, {"vacuum"},
		{"solid"}, {"canvas"}, {"scroll"}, {"virtual"}, {"highlight"},
		{"retry"}, {"timeout"}, {"error"}, {"search"}, {"worker"},
		{"oauth", "retry"}, {"jwt", "timeout"}, {"nonce", "error"}, {"cipher", "search"}, {"session", "worker"},
		{"sqlite", "retry"}, {"wal", "timeout"}, {"checkpoint", "error"}, {"btree", "search"}, {"vacuum", "worker"},
		{"solid", "retry"}, {"canvas", "timeout"}, {"scroll", "error"}, {"virtual", "search"}, {"highlight", "worker"},
		{"oauth", "sqlite"}, {"jwt", "wal"}, {"nonce", "canvas"}, {"cipher", "solid"}, {"session", "scroll"},
		{"kdf", "oauth"}, {"kdf", "sqlite"}, {"kdf", "solid"}, {"attestation", "retry"}, {"attestation", "error"},
		{"oauth", "wal", "retry"}, {"jwt", "canvas", "timeout"}, {"sqlite", "solid", "search"},
		{"fts", "trigram", "index"}, {"popover", "drawer", "shortcut"},
	}
	require.Len(t, queries, 50)

	nowMs := baseTS + 10_000_000
	top10ExactMatches := 0
	for _, qTerms := range queries {
		combinedStats, combinedHits := buildStatsAndHits(corpus, qTerms)
		rank.SortHits(combinedHits, leapmuxv1.SearchSort_SEARCH_SORT_BEST, combinedStats, nowMs, "")

		var workerStats []*leapmuxv1.SearchCorpusStats
		workerHitsByID := make(map[string][]*leapmuxv1.SearchHit, 3)
		for _, wid := range []string{"w1", "w2", "w3"} {
			st, hs := buildStatsAndHits(byWorker[wid], qTerms)
			workerStats = append(workerStats, st)
			workerHitsByID[wid] = hs
		}
		mergedStats := rank.MergeCorpusStats(workerStats)

		var distributedHits []*leapmuxv1.SearchHit
		for _, wid := range []string{"w1", "w2", "w3"} {
			hs := workerHitsByID[wid]
			rank.SortHits(hs, leapmuxv1.SearchSort_SEARCH_SORT_BEST, mergedStats, nowMs, "")
			distributedHits = append(distributedHits, hs...)
		}
		rank.SortHits(distributedHits, leapmuxv1.SearchSort_SEARCH_SORT_BEST, mergedStats, nowMs, "")

		topN := min(10, len(combinedHits))
		require.Len(t, distributedHits, len(combinedHits))
		same := true
		for i := range topN {
			if combinedHits[i].GetHitId() != distributedHits[i].GetHitId() {
				same = false
				break
			}
		}
		if same {
			top10ExactMatches++
		}
	}

	parity := float64(top10ExactMatches) / float64(len(queries))
	assert.GreaterOrEqual(t, parity, 0.95, "3-Worker distributed BM25 must achieve >=95%% top-10 parity across 50 queries (got %.2f%%)", parity*100)
}

func TestDistributedBM25HeterogeneousIDFPaginationAndCodeOrdering(t *testing.T) {
	t.Parallel()

	nowMs := int64(1_700_000_000_000)

	// Heterogeneous IDF setup:
	// - W1 has 50 docs: "alpha" df=1 (rare locally), "beta" df=40 (common locally).
	// - W2 has 500 docs: "alpha" df=400 (very common globally), "beta" df=0 (rare globally).
	w1Stats := &leapmuxv1.SearchCorpusStats{
		DocCount:      50,
		TotalTokenLen: 5000,
		DocFreqs: []*leapmuxv1.SearchTermCount{
			{Term: "alpha", Count: 1},
			{Term: "beta", Count: 40},
		},
	}
	w2Stats := &leapmuxv1.SearchCorpusStats{
		DocCount:      500,
		TotalTokenLen: 50000,
		DocFreqs: []*leapmuxv1.SearchTermCount{
			{Term: "alpha", Count: 400},
			{Term: "beta", Count: 0},
		},
	}

	makeDocHit := func(workerID, hitID, term string, ts int64) *leapmuxv1.SearchHit {
		return &leapmuxv1.SearchHit{
			Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
			HitId:       hitID,
			WorkerId:    workerID,
			TimestampMs: ts,
			Stats: &leapmuxv1.SearchHitStats{
				MatchTier:   1,
				DocTokenLen: 100,
				FieldMask:   rank.FieldMaskBody,
				TermFreqs:   []*leapmuxv1.SearchTermCount{{Term: term, Count: 1}},
			},
		}
	}

	// Verify W1 local stats alone rank [d1, d2].
	w1Local := []*leapmuxv1.SearchHit{
		makeDocHit("w1", "d1", "alpha", nowMs),
		makeDocHit("w1", "d2", "beta", nowMs),
	}
	rank.SortHits(w1Local, leapmuxv1.SearchSort_SEARCH_SORT_BEST, w1Stats, nowMs, "")
	require.Equal(t, []string{"d1", "d2"}, []string{w1Local[0].GetHitId(), w1Local[1].GetHitId()},
		"under W1 local IDF alone, d1 (alpha) must outrank d2 (beta)")

	// Pre-pass: merge stats_only responses from W1 and W2 into identical globalStats.
	globalStats := rank.MergeCorpusStats([]*leapmuxv1.SearchCorpusStats{w1Stats, w2Stats})

	// Simulate per-Worker serving of a page ranked under globalStats.
	queryWorkerPage := func(workerID string, offset, limit int, stats *leapmuxv1.SearchCorpusStats) []*leapmuxv1.SearchHit {
		var all []*leapmuxv1.SearchHit
		switch workerID {
		case "w1":
			all = []*leapmuxv1.SearchHit{
				makeDocHit("w1", "d1", "alpha", nowMs),
				makeDocHit("w1", "d2", "beta", nowMs),
			}
		case "w2":
			all = []*leapmuxv1.SearchHit{
				makeDocHit("w2", "d3", "alpha", nowMs+1000),
				makeDocHit("w2", "d4", "alpha", nowMs-1000),
			}
		}
		rank.SortHits(all, leapmuxv1.SearchSort_SEARCH_SORT_BEST, stats, nowMs, "")
		if offset >= len(all) {
			return nil
		}
		end := min(offset+limit, len(all))
		return all[offset:end]
	}

	// Verify globalStats reorders W1 from local [d1, d2] to global [d2, d1].
	w1Global := queryWorkerPage("w1", 0, 10, globalStats)
	require.Equal(t, []string{"d2", "d1"}, []string{w1Global[0].GetHitId(), w1Global[1].GetHitId()},
		"under global IDF, d2 (beta) must reorder ahead of d1 (alpha)")

	// Reference full global order across all 4 hits.
	full := append(queryWorkerPage("w1", 0, 10, globalStats), queryWorkerPage("w2", 0, 10, globalStats)...)
	rank.SortHits(full, leapmuxv1.SearchSort_SEARCH_SORT_BEST, globalStats, nowMs, "")
	var expectedIDs []string
	for _, h := range full {
		expectedIDs = append(expectedIDs, h.GetHitId())
	}

	// Page 1 (limit=2) using globalStats from stats_only pre-pass.
	const pageSize = 2
	p1Pool := append(queryWorkerPage("w1", 0, pageSize, globalStats), queryWorkerPage("w2", 0, pageSize, globalStats)...)
	rank.SortHits(p1Pool, leapmuxv1.SearchSort_SEARCH_SORT_BEST, globalStats, nowMs, "")
	page1 := p1Pool[:pageSize]

	consumed := map[string]int{"w1": 0, "w2": 0}
	for _, h := range page1 {
		consumed[h.GetWorkerId()]++
	}
	compositeCursor := rank.EncodeCompositeCursor(map[string]string{
		"w1": rank.EncodeWorkerCursor(consumed["w1"]),
		"w2": rank.EncodeWorkerCursor(consumed["w2"]),
	}, globalStats)

	// Page 2 decodes composite cursor and ranks under identical frozen globalStats.
	workerCursors, decodedStats, err := rank.DecodeCompositeCursor(compositeCursor)
	require.NoError(t, err)
	require.NotNil(t, decodedStats)
	assert.Equal(t, globalStats.GetDocCount(), decodedStats.GetDocCount())
	assert.Equal(t, globalStats.GetTotalTokenLen(), decodedStats.GetTotalTokenLen())

	w1Off, err := rank.DecodeWorkerCursor(workerCursors["w1"])
	require.NoError(t, err)
	w2Off, err := rank.DecodeWorkerCursor(workerCursors["w2"])
	require.NoError(t, err)

	p2Pool := append(queryWorkerPage("w1", w1Off, pageSize, decodedStats), queryWorkerPage("w2", w2Off, pageSize, decodedStats)...)
	rank.SortHits(p2Pool, leapmuxv1.SearchSort_SEARCH_SORT_BEST, decodedStats, nowMs, "")
	page2 := p2Pool[:min(pageSize, len(p2Pool))]

	var combinedPages []string
	seen := make(map[string]bool)
	for _, h := range append(page1, page2...) {
		assert.False(t, seen[h.GetHitId()], "duplicate hit across pages: %s", h.GetHitId())
		seen[h.GetHitId()] = true
		combinedPages = append(combinedPages, h.GetHitId())
	}
	assert.Equal(t, expectedIDs, combinedPages, "page 1 + page 2 must match full global order with zero dropped or duplicate hits")

	// Deterministic CODE ordering without doc_freqs (globalStats = nil).
	codeA := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
		HitId:       "code:a",
		WorkerId:    "w1",
		TimestampMs: nowMs,
		Stats:       &leapmuxv1.SearchHitStats{DomainScore: 18.5, WorkspaceMatch: true},
	}
	codeB := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
		HitId:       "code:b",
		WorkerId:    "w2",
		TimestampMs: nowMs + 500,
		Stats:       &leapmuxv1.SearchHitStats{DomainScore: 18.5, WorkspaceMatch: false},
	}
	codeC := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
		HitId:       "code:c",
		WorkerId:    "w1",
		TimestampMs: nowMs + 500,
		Stats:       &leapmuxv1.SearchHitStats{DomainScore: 18.5, WorkspaceMatch: false},
	}
	order1 := []*leapmuxv1.SearchHit{codeB, codeC, codeA}
	order2 := []*leapmuxv1.SearchHit{codeC, codeA, codeB}
	rank.SortHits(order1, leapmuxv1.SearchSort_SEARCH_SORT_BEST, nil, nowMs, "")
	rank.SortHits(order2, leapmuxv1.SearchSort_SEARCH_SORT_BEST, nil, nowMs, "")
	assert.Equal(t, []string{"code:a", "code:c", "code:b"}, []string{order1[0].GetHitId(), order1[1].GetHitId(), order1[2].GetHitId()})
	assert.Equal(t, []string{"code:a", "code:c", "code:b"}, []string{order2[0].GetHitId(), order2[1].GetHitId(), order2[2].GetHitId()})
}

func TestSortHitsByDomainIsolatesCorpusStatsAcrossDomains(t *testing.T) {
	t.Parallel()

	nowMs := int64(1_700_000_000_000)
	chatStats := &leapmuxv1.SearchCorpusStats{
		DocCount:      100,
		TotalTokenLen: 10000,
		DocFreqs: []*leapmuxv1.SearchTermCount{
			{Term: "rare_chat", Count: 1},
			{Term: "common_chat", Count: 80},
		},
	}
	artifactStats := &leapmuxv1.SearchCorpusStats{
		DocCount:      1000,
		TotalTokenLen: 100000,
		DocFreqs: []*leapmuxv1.SearchTermCount{
			{Term: "rare_chat", Count: 900},
			{Term: "common_chat", Count: 1},
		},
	}

	makeHit := func(domain leapmuxv1.SearchDomain, id, term string, ts int64) *leapmuxv1.SearchHit {
		return &leapmuxv1.SearchHit{
			Domain:      domain,
			HitId:       id,
			WorkerId:    "w1",
			TimestampMs: ts,
			Stats: &leapmuxv1.SearchHitStats{
				MatchTier:   1,
				DocTokenLen: 100,
				FieldMask:   rank.FieldMaskBody,
				TermFreqs:   []*leapmuxv1.SearchTermCount{{Term: term, Count: 1}},
			},
		}
	}

	// Prove merged cross-domain stats invert CHAT hit order.
	merged := rank.MergeCorpusStats([]*leapmuxv1.SearchCorpusStats{chatStats, artifactStats})
	mergedHits := []*leapmuxv1.SearchHit{
		makeHit(leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, "chat-common", "common_chat", nowMs),
		makeHit(leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, "chat-rare", "rare_chat", nowMs),
	}
	rank.SortHits(mergedHits, leapmuxv1.SearchSort_SEARCH_SORT_BEST, merged, nowMs, "")
	require.Equal(t, []string{"chat-common", "chat-rare"}, []string{mergedHits[0].GetHitId(), mergedHits[1].GetHitId()})

	// SortHitsByDomain keeps each domain's stats isolated so chat-rare ranks above chat-common.
	codeHit := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
		HitId:       "code-1",
		WorkerId:    "w1",
		TimestampMs: nowMs,
		Stats:       &leapmuxv1.SearchHitStats{DomainScore: 12.0},
	}
	perDomainHits := []*leapmuxv1.SearchHit{
		makeHit(leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, "chat-common", "common_chat", nowMs),
		makeHit(leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, "chat-rare", "rare_chat", nowMs),
		makeHit(leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT, "art-1", "rare_chat", nowMs),
		codeHit,
	}
	rank.SortHitsByDomain(perDomainHits, leapmuxv1.SearchSort_SEARCH_SORT_BEST, map[leapmuxv1.SearchDomain]*leapmuxv1.SearchCorpusStats{
		leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT:     chatStats,
		leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT: artifactStats,
	}, nowMs, "")

	var chatOrder []string
	for _, h := range perDomainHits {
		if h.GetDomain() == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT {
			chatOrder = append(chatOrder, h.GetHitId())
		}
	}
	assert.Equal(t, []string{"chat-rare", "chat-common"}, chatOrder)
	assert.Equal(t, "code-1", perDomainHits[0].GetHitId(), "CODE hit with higher DomainScore still sorts deterministically alongside BM25 hits")

	// Nil domainStats and non-BEST sort modes remain deterministic.
	byNewest := []*leapmuxv1.SearchHit{
		makeHit(leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, "older", "rare_chat", nowMs-1000),
		makeHit(leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT, "newer", "rare_chat", nowMs+1000),
	}
	rank.SortHitsByDomain(byNewest, leapmuxv1.SearchSort_SEARCH_SORT_NEWEST, nil, nowMs, "")
	assert.Equal(t, []string{"newer", "older"}, []string{byNewest[0].GetHitId(), byNewest[1].GetHitId()})
}

func TestScoreBM25_OrderIndependentWhenDFExceedsDocCountAndWorkspaceBoost(t *testing.T) {
	t.Parallel()

	nowMs := int64(1_700_000_000_000)
	stats := &leapmuxv1.SearchCorpusStats{
		DocCount:      10,
		TotalTokenLen: 1000,
		DocFreqs: []*leapmuxv1.SearchTermCount{
			{Term: "stale_high", Count: 50},
			{Term: "rare_term", Count: 2},
		},
	}
	hitAB := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
		HitId:       "ab",
		TimestampMs: nowMs,
		Stats: &leapmuxv1.SearchHitStats{
			MatchTier:   1,
			DocTokenLen: 100,
			FieldMask:   rank.FieldMaskBody,
			TermFreqs: []*leapmuxv1.SearchTermCount{
				{Term: "stale_high", Count: 1},
				{Term: "rare_term", Count: 1},
			},
		},
	}
	hitBA := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
		HitId:       "ba",
		TimestampMs: nowMs,
		Stats: &leapmuxv1.SearchHitStats{
			MatchTier:   1,
			DocTokenLen: 100,
			FieldMask:   rank.FieldMaskBody,
			TermFreqs: []*leapmuxv1.SearchTermCount{
				{Term: "rare_term", Count: 1},
				{Term: "stale_high", Count: 1},
			},
		},
	}
	scoreAB := rank.ScoreBM25(hitAB, stats, nowMs, "")
	scoreBA := rank.ScoreBM25(hitBA, stats, nowMs, "")
	assert.InDelta(t, scoreAB, scoreBA, 1e-12, "ScoreBM25 must not depend on TermFreqs iteration order when df > n")

	// ALTITUDE-10: Active workspace fallback applies uniformly to Review and Automation hits too.
	reviewMatch := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW,
		HitId:       "rev-ws",
		TimestampMs: nowMs,
		Stats:       &leapmuxv1.SearchHitStats{MatchTier: 1, DocTokenLen: 50, FieldMask: rank.FieldMaskBody, TermFreqs: []*leapmuxv1.SearchTermCount{{Term: "rare_term", Count: 1}}},
		Target:      &leapmuxv1.SearchHit_Review{Review: &leapmuxv1.ReviewHitTarget{WorkspaceId: "ws-active"}},
	}
	reviewOther := &leapmuxv1.SearchHit{
		Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW,
		HitId:       "rev-other",
		TimestampMs: nowMs,
		Stats:       &leapmuxv1.SearchHitStats{MatchTier: 1, DocTokenLen: 50, FieldMask: rank.FieldMaskBody, TermFreqs: []*leapmuxv1.SearchTermCount{{Term: "rare_term", Count: 1}}},
		Target:      &leapmuxv1.SearchHit_Review{Review: &leapmuxv1.ReviewHitTarget{WorkspaceId: "ws-other"}},
	}
	assert.Greater(t, rank.ScoreBM25(reviewMatch, stats, nowMs, "ws-active"), rank.ScoreBM25(reviewOther, stats, nowMs, "ws-active"))
}
