import type { SearchCorpusStats, SearchHit } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import {
  SearchCorpusStatsSchema,
  SearchDomain,
  SearchSort,
  SearchTermCountSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { base64ToUint8Array, uint8ArrayToBase64 } from '~/lib/base64'

const BM25_K1 = 1.2
const BM25_B = 0.75

export const FIELD_MASK_TITLE = 1 << 0
export const FIELD_MASK_PATH = 1 << 1
export const FIELD_MASK_IDENTIFIER = 1 << 2
export const FIELD_MASK_BODY = 1 << 3
export const FIELD_MASK_AUXILIARY = 1 << 4

/**
 * Sum docCount, totalTokenLen, and per-term docFreqs across multiple Workers
 * so every hit is ranked on identical global IDF.
 */
export function mergeCorpusStats(statsList: readonly (SearchCorpusStats | undefined)[]): SearchCorpusStats {
  let docCount = 0n
  let totalTokenLen = 0n
  const dfMap = new Map<string, number>()

  for (const st of statsList) {
    if (!st)
      continue
    docCount += st.docCount
    totalTokenLen += st.totalTokenLen
    for (const tc of st.docFreqs) {
      if (!tc.term)
        continue
      dfMap.set(tc.term, (dfMap.get(tc.term) ?? 0) + tc.count)
    }
  }

  const terms = [...dfMap.keys()].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
  return create(SearchCorpusStatsSchema, {
    docCount,
    totalTokenLen,
    docFreqs: terms.map(term => create(SearchTermCountSchema, { term, count: dfMap.get(term) ?? 0 })),
  })
}

function recencyBonus(tsMs: bigint, nowMs: number): number {
  const ts = Number(tsMs)
  if (ts <= 0 || nowMs <= 0)
    return 0
  const ageMs = Math.max(0, nowMs - ts)
  const ageDays = ageMs / (24 * 60 * 60 * 1000)
  return 0.5 / (1.0 + ageDays / 30.0)
}

interface PreparedCorpusStats {
  readonly n: number
  readonly avgDL: number
  readonly dfMap: ReadonlyMap<string, number>
}

function prepareCorpusStats(globalStats: SearchCorpusStats | undefined): PreparedCorpusStats {
  let n = 1
  let avgDL = 64
  const dfMap = new Map<string, number>()
  if (globalStats) {
    const gc = Number(globalStats.docCount)
    const gt = Number(globalStats.totalTokenLen)
    if (gc > 0)
      n = gc
    if (gc > 0 && gt > 0)
      avgDL = gt / gc
    for (const tc of globalStats.docFreqs) {
      dfMap.set(tc.term, tc.count)
    }
  }
  return { n, avgDL, dfMap }
}

function hitWorkspaceId(hit: SearchHit): string {
  switch (hit.target.case) {
    case 'chat':
      return hit.target.value.workspaceId
    case 'review':
      return hit.target.value.workspaceId
    case 'automation':
      return hit.target.value.workspaceId
    default:
      return ''
  }
}

function scoreBM25Prepared(
  hit: SearchHit,
  prepared: PreparedCorpusStats,
  nowMs: number,
  activeWorkspaceId: string,
): number {
  const stats = hit.stats
  if (!stats)
    return recencyBonus(hit.timestampMs, nowMs)

  const { n, avgDL, dfMap } = prepared
  const dl = stats.docTokenLen > 0 ? stats.docTokenLen : avgDL
  let bm25 = 0
  for (const tfItem of stats.termFreqs) {
    const tf = tfItem.count
    if (tf <= 0)
      continue
    const df = Math.max(0, dfMap.get(tfItem.term) ?? 0)
    const effN = Math.max(n, df)
    const idf = Math.log(1.0 + (effN - df + 0.5) / (df + 0.5))
    const denom = tf + BM25_K1 * (1.0 - BM25_B + BM25_B * (dl / avgDL))
    bm25 += (idf * (tf * (BM25_K1 + 1.0))) / denom
  }
  if (bm25 === 0)
    bm25 = 1.0

  let tierMult = 1.0
  switch (stats.matchTier) {
    case 1:
      tierMult = 1.35
      break
    case 2:
      tierMult = 1.15
      break
    case 3:
      tierMult = 0.90
      break
    case 4:
      tierMult = 0.75
      break
  }

  let fieldMult = 1.0
  const mask = stats.fieldMask
  if ((mask & FIELD_MASK_TITLE) !== 0)
    fieldMult += 0.40
  if ((mask & FIELD_MASK_PATH) !== 0)
    fieldMult += 0.30
  if ((mask & FIELD_MASK_IDENTIFIER) !== 0)
    fieldMult += 0.25
  if ((mask & FIELD_MASK_BODY) !== 0)
    fieldMult += 0.10

  let score = bm25 * tierMult * fieldMult
  if (stats.exactPhrase)
    score *= 1.25
  if (stats.workspaceMatch || (activeWorkspaceId !== '' && hitWorkspaceId(hit) === activeWorkspaceId)) {
    score *= 1.15
  }
  score += recencyBonus(hit.timestampMs, nowMs)
  return score
}

/**
 * Compute Distributed Okapi BM25 over globalStats combined with tier, field,
 * exact-phrase, workspace, and recency multipliers — matching Go rank.ScoreBM25.
 */
export function scoreBM25(
  hit: SearchHit,
  globalStats: SearchCorpusStats | undefined,
  nowMs: number,
  activeWorkspaceId: string,
): number {
  return scoreBM25Prepared(hit, prepareCorpusStats(globalStats), nowMs, activeWorkspaceId)
}

function scoreHitPrepared(
  hit: SearchHit,
  prepared: PreparedCorpusStats,
  nowMs: number,
  activeWorkspaceId: string,
): number {
  if (hit.domain === SearchDomain.CODE) {
    let score = hit.stats?.domainScore ?? 0
    if (hit.stats?.workspaceMatch)
      score *= 1.15
    return score
  }
  return scoreBM25Prepared(hit, prepared, nowMs, activeWorkspaceId)
}

/**
 * Compute ranking score for any SearchHit: deterministic non-IDF DomainScore
 * for CODE, Distributed BM25 for inverted-index domains.
 */
export function scoreHit(
  hit: SearchHit,
  globalStats: SearchCorpusStats | undefined,
  nowMs: number,
  activeWorkspaceId: string,
): number {
  return scoreHitPrepared(hit, prepareCorpusStats(globalStats), nowMs, activeWorkspaceId)
}

function hitSortPath(h: SearchHit): string {
  if (h.target.case === 'code')
    return h.target.value.relPath
  if (h.subtitle)
    return h.subtitle
  return h.title
}

function compareStrings(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0
}

function compareBigintsDesc(a: bigint, b: bigint): number {
  return b > a ? 1 : b < a ? -1 : 0
}

function compareBigintsAsc(a: bigint, b: bigint): number {
  return a < b ? -1 : a > b ? 1 : 0
}

/**
 * Sort hits deterministically according to sortMode, matching Go rank.SortHits.
 */
export function sortHits(
  hits: readonly SearchHit[],
  sortMode: SearchSort,
  globalStats: SearchCorpusStats | ReadonlyMap<SearchDomain, SearchCorpusStats> | undefined,
  nowMs: number,
  activeWorkspaceId: string,
): SearchHit[] {
  const out = [...hits]
  if (out.length <= 1)
    return out
  const effectiveSort = sortMode === SearchSort.UNSPECIFIED ? SearchSort.BEST : sortMode
  const scores = new Map<SearchHit, number>()
  if (effectiveSort === SearchSort.BEST) {
    if (globalStats && 'get' in globalStats) {
      const statsMap = globalStats as ReadonlyMap<SearchDomain, SearchCorpusStats>
      const preparedByDomain = new Map<SearchDomain, PreparedCorpusStats>()
      const emptyPrepared = prepareCorpusStats(undefined)
      for (const h of out) {
        let prepared = preparedByDomain.get(h.domain)
        if (!prepared) {
          const statsForDomain = statsMap.get(h.domain)
          prepared = statsForDomain ? prepareCorpusStats(statsForDomain) : emptyPrepared
          preparedByDomain.set(h.domain, prepared)
        }
        scores.set(h, scoreHitPrepared(h, prepared, nowMs, activeWorkspaceId))
      }
    }
    else {
      const prepared = prepareCorpusStats(globalStats)
      for (const h of out) {
        scores.set(h, scoreHitPrepared(h, prepared, nowMs, activeWorkspaceId))
      }
    }
  }
  out.sort((a, b) => {
    switch (effectiveSort) {
      case SearchSort.NEWEST: {
        const c = compareBigintsDesc(a.timestampMs, b.timestampMs)
        if (c !== 0)
          return c
        break
      }
      case SearchSort.OLDEST: {
        const c = compareBigintsAsc(a.timestampMs, b.timestampMs)
        if (c !== 0)
          return c
        break
      }
      case SearchSort.SOURCE: {
        const c = compareStrings(hitSortPath(a), hitSortPath(b))
        if (c !== 0)
          return c
        const lineA = a.locator?.line ?? 0
        const lineB = b.locator?.line ?? 0
        if (lineA !== lineB)
          return lineA - lineB
        break
      }
      default: {
        // Quantize to 1e-9 so comparison is a strict weak ordering without float noise (matching Go rank/bm25.go).
        const qa = Math.round((scores.get(a) ?? 0) * 1e9)
        const qb = Math.round((scores.get(b) ?? 0) * 1e9)
        if (qa !== qb) {
          return qb > qa ? 1 : -1
        }
        break
      }
    }
    const tsCmp = compareBigintsDesc(a.timestampMs, b.timestampMs)
    if (tsCmp !== 0)
      return tsCmp
    const wCmp = compareStrings(a.workerId, b.workerId)
    if (wCmp !== 0)
      return wCmp
    return compareStrings(a.hitId, b.hitId)
  })
  return out
}

export interface SearchDomainGroup {
  readonly domain: SearchDomain
  readonly hits: readonly SearchHit[]
}

export interface GroupedSearchResults {
  readonly bestMatches: readonly SearchHit[]
  readonly groups: readonly SearchDomainGroup[]
}

const DOMAIN_DISPLAY_ORDER: readonly SearchDomain[] = [
  SearchDomain.CHAT,
  SearchDomain.CODE,
  SearchDomain.ARTIFACT,
  SearchDomain.MEMORY,
  SearchDomain.REVIEW,
  SearchDomain.AUTOMATION,
]

/**
 * Group ranked hits by domain and promote the top-3 highest-scoring hits into
 * a Best Matches section when hits span multiple domains.
 */
export function groupHitsByDomain(
  sortedHits: readonly SearchHit[],
  maxBestMatches = 3,
): GroupedSearchResults {
  const byDomain = new Map<SearchDomain, SearchHit[]>()
  for (const h of sortedHits) {
    const list = byDomain.get(h.domain)
    if (list)
      list.push(h)
    else
      byDomain.set(h.domain, [h])
  }

  let domainCount = 0
  for (const domain of DOMAIN_DISPLAY_ORDER) {
    if ((byDomain.get(domain)?.length ?? 0) > 0)
      domainCount++
  }

  const bestMatches = domainCount > 1 && maxBestMatches > 0
    ? sortedHits.slice(0, maxBestMatches)
    : []
  const bestIds = new Set(bestMatches.map(h => h.hitId))

  const groups: SearchDomainGroup[] = []
  for (const domain of DOMAIN_DISPLAY_ORDER) {
    const raw = byDomain.get(domain)
    if (!raw || raw.length === 0)
      continue
    const remaining = bestIds.size > 0 ? raw.filter(h => !bestIds.has(h.hitId)) : raw
    if (remaining.length > 0) {
      groups.push({ domain, hits: remaining })
    }
  }

  return { bestMatches, groups }
}

/**
 * Flatten grouped search results in exact rendered top-to-bottom order so
 * keyboard navigation follows what is visible on screen.
 */
export function flattenGroupedHits(grouped: GroupedSearchResults): SearchHit[] {
  const out: SearchHit[] = [...grouped.bestMatches]
  for (const g of grouped.groups) {
    for (const h of g.hits)
      out.push(h)
  }
  return out
}

/**
 * Visual-stability helper: when a slow Worker streams in new hits, preserve
 * the user's currently selected hit ID if it still exists in the merged list.
 */
export function resolveStableSelectedHitId(
  mergedHits: readonly SearchHit[],
  previousSelectedHitId: string | null,
): string | null {
  if (mergedHits.length === 0)
    return null
  if (previousSelectedHitId && mergedHits.some(h => h.hitId === previousSelectedHitId)) {
    return previousSelectedHitId
  }
  return mergedHits[0]!.hitId
}

// ---------------------------------------------------------------------------
// Composite multi-Worker cursor codec (base64url JSON, matching Go bm25.go)
// ---------------------------------------------------------------------------

interface CompositeCursorPayload {
  w?: Record<string, string>
  n?: number
  l?: number
  df?: Record<string, number>
}

function bytesToBase64Url(bytes: Uint8Array): string {
  return uint8ArrayToBase64(bytes).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '')
}

function base64UrlToBytes(input: string): Uint8Array {
  const normalized = input.replace(/-/g, '+').replace(/_/g, '/')
  return base64ToUint8Array(normalized)
}

export function encodeCompositeCursor(
  workerCursors: Readonly<Record<string, string>>,
  globalStats?: SearchCorpusStats,
): string {
  const payload: CompositeCursorPayload = {}
  const entries = Object.entries(workerCursors).filter(([, v]) => v.length > 0)
  if (entries.length > 0) {
    payload.w = Object.fromEntries(entries)
  }
  if (globalStats) {
    const n = Number(globalStats.docCount)
    const l = Number(globalStats.totalTokenLen)
    if (n > 0)
      payload.n = n
    if (l > 0)
      payload.l = l
    if (globalStats.docFreqs.length > 0) {
      const df: Record<string, number> = {}
      for (const tc of globalStats.docFreqs) {
        if (tc.term)
          df[tc.term] = tc.count
      }
      if (Object.keys(df).length > 0)
        payload.df = df
    }
  }
  const encoded = new TextEncoder().encode(JSON.stringify(payload))
  return bytesToBase64Url(encoded)
}

export function decodeCompositeCursor(raw: string): {
  workerCursors: Record<string, string>
  globalStats?: SearchCorpusStats | undefined
} {
  if (!raw.trim()) {
    return { workerCursors: {} }
  }
  const bytes = base64UrlToBytes(raw.trim())
  const parsed = JSON.parse(new TextDecoder().decode(bytes)) as CompositeCursorPayload
  const workerCursors = parsed.w && typeof parsed.w === 'object' ? { ...parsed.w } : {}
  let globalStats: SearchCorpusStats | undefined
  if ((parsed.n && parsed.n > 0) || (parsed.l && parsed.l > 0) || (parsed.df && Object.keys(parsed.df).length > 0)) {
    const dfEntries = Object.entries(parsed.df ?? {}).sort(([a], [b]) => compareStrings(a, b))
    globalStats = create(SearchCorpusStatsSchema, {
      docCount: BigInt(parsed.n ?? 0),
      totalTokenLen: BigInt(parsed.l ?? 0),
      docFreqs: dfEntries.map(([term, count]) => create(SearchTermCountSchema, { term, count })),
    })
  }
  return { workerCursors, globalStats }
}
