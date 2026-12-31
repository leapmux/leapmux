import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  SearchCorpusStatsSchema,
  SearchDomain,
  SearchHitSchema,
  SearchHitStatsSchema,
  SearchSort,
  SearchTermCountSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import {
  decodeCompositeCursor,
  encodeCompositeCursor,
  FIELD_MASK_BODY,
  FIELD_MASK_TITLE,
  groupHitsByDomain,
  mergeCorpusStats,
  resolveStableSelectedHitId,
  scoreHit,
  sortHits,
} from './distributedRank'

function makeChatHit(id: string, workerId: string, term: string, tf: number, docLen: number, mask = FIELD_MASK_BODY, tsMs = 1_700_000_000_000n) {
  return create(SearchHitSchema, {
    domain: SearchDomain.CHAT,
    hitId: id,
    workerId,
    title: id,
    timestampMs: tsMs,
    stats: create(SearchHitStatsSchema, {
      matchTier: 1,
      docTokenLen: docLen,
      fieldMask: mask,
      termFreqs: [create(SearchTermCountSchema, { term, count: tf })],
    }),
  })
}

function makeCodeHit(id: string, workerId: string, domainScore: number, workspaceMatch = false, tsMs = 1_700_000_000_000n) {
  return create(SearchHitSchema, {
    domain: SearchDomain.CODE,
    hitId: id,
    workerId,
    title: id,
    timestampMs: tsMs,
    stats: create(SearchHitStatsSchema, {
      domainScore,
      workspaceMatch,
    }),
  })
}

describe('distributedRank', () => {
  it('merges corpus stats identically across Workers and ranks rare terms higher', () => {
    const w1 = create(SearchCorpusStatsSchema, {
      docCount: 100n,
      totalTokenLen: 5000n,
      docFreqs: [
        create(SearchTermCountSchema, { term: 'common', count: 80 }),
        create(SearchTermCountSchema, { term: 'rare', count: 1 }),
      ],
    })
    const w2 = create(SearchCorpusStatsSchema, {
      docCount: 200n,
      totalTokenLen: 10000n,
      docFreqs: [
        create(SearchTermCountSchema, { term: 'common', count: 160 }),
        create(SearchTermCountSchema, { term: 'rare', count: 2 }),
      ],
    })
    const merged = mergeCorpusStats([w1, w2])
    expect(merged.docCount).toBe(300n)
    expect(merged.totalTokenLen).toBe(15000n)
    expect(merged.docFreqs.map(d => [d.term, d.count])).toEqual([
      ['common', 240],
      ['rare', 3],
    ])

    const commonHit = makeChatHit('h-common', 'w1', 'common', 2, 50)
    const rareHit = makeChatHit('h-rare', 'w2', 'rare', 2, 50)
    const ranked = sortHits([commonHit, rareHit], SearchSort.BEST, merged, 1_700_000_000_000, '')
    expect(ranked.map(h => h.hitId)).toEqual(['h-rare', 'h-common'])
  })

  it('uses deterministic non-IDF DomainScore for CODE hits with workspace boost', () => {
    const h1 = makeCodeHit('code-1', 'w1', 14.0, false)
    const h2 = makeCodeHit('code-2', 'w2', 13.0, true) // 13 * 1.15 = 14.95
    expect(scoreHit(h2, undefined, 1_700_000_000_000, '')).toBeGreaterThan(scoreHit(h1, undefined, 1_700_000_000_000, ''))
    const ranked = sortHits([h1, h2], SearchSort.BEST, undefined, 1_700_000_000_000, '')
    expect(ranked.map(h => h.hitId)).toEqual(['code-2', 'code-1'])
  })

  it('round-trips composite cursors preserving per-Worker tokens and globalCorpusStats', () => {
    const stats = create(SearchCorpusStatsSchema, {
      docCount: 420n,
      totalTokenLen: 21000n,
      docFreqs: [
        create(SearchTermCountSchema, { term: 'retry', count: 12 }),
        create(SearchTermCountSchema, { term: '인증', count: 3 }),
      ],
    })
    const encoded = encodeCompositeCursor({ w1: 'cur-1', w2: 'cur-2' }, stats)
    const decoded = decodeCompositeCursor(encoded)
    expect(decoded.workerCursors).toEqual({ w1: 'cur-1', w2: 'cur-2' })
    expect(decoded.globalStats?.docCount).toBe(420n)
    expect(decoded.globalStats?.totalTokenLen).toBe(21000n)
    expect(decoded.globalStats?.docFreqs.map(d => [d.term, d.count])).toEqual([
      ['retry', 12],
      ['인증', 3],
    ])
  })

  it('promotes top-3 Best Matches across multiple domains and preserves selection stability', () => {
    const hits = [
      makeChatHit('chat-1', 'w1', 'retry', 3, 20, FIELD_MASK_TITLE),
      makeCodeHit('code-1', 'w1', 20.0, true),
      makeChatHit('chat-2', 'w2', 'retry', 2, 20),
      makeCodeHit('code-2', 'w2', 12.0, false),
    ]
    const grouped = groupHitsByDomain(hits, 3)
    expect(grouped.bestMatches.map(h => h.hitId)).toEqual(['chat-1', 'code-1', 'chat-2'])
    expect(grouped.groups.map(g => g.domain)).toEqual([SearchDomain.CHAT, SearchDomain.CODE])

    // Single domain produces no Best Matches duplicate header.
    const singleDomain = groupHitsByDomain([hits[0]!, hits[2]!], 3)
    expect(singleDomain.bestMatches).toEqual([])

    // Selection stays pinned when new higher-ranked hits arrive from a slower Worker.
    expect(resolveStableSelectedHitId(hits, 'chat-2')).toBe('chat-2')
    expect(resolveStableSelectedHitId(hits, 'missing')).toBe('chat-1')
    expect(resolveStableSelectedHitId([], 'chat-2')).toBeNull()
  })
})
