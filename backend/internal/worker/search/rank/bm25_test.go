package rank_test

import (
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

	exactFile := rank.ScoreCodeHit("src/search.go", "func search() {}", "search.go", 5, 11, 3, true, 1000, 2000)
	nestedSubstr := rank.ScoreCodeHit("src/util/helper.go", "mysearchfunc()", "search", 2, 8, 1, false, 1000, 2000)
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
