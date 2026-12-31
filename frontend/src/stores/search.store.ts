/**
 * Reactive SolidJS Global Search & Docked Search store.
 *
 * Security / Privacy invariant:
 * - Plaintext query text, recentQueries, and hit snippets live strictly in memory.
 * - `KEY_SEARCH_UI_PREFS` persists ONLY non-sensitive UI preferences (docked width,
 *   default scope, default sort).
 * - Subscribes to `onAccountDataDeleted` and `onStorageAccountChange` to abort
 *   active streams and wipe all in-memory search state on logout or account switch.
 */

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { SearchStreamHandle } from '~/api/workerSearch'
import type {
  SearchArtifactsRequestSchema,
  SearchAutomationsRequestSchema,
  SearchCodeRequestSchema,
  SearchCommonQuerySchema,
  SearchCorpusStats,
  SearchHit,
  SearchMemoryRequestSchema,
  SearchReviewsRequestSchema,
  SearchTranscriptsRequestSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { batch, createMemo, createRoot, createSignal, onCleanup } from 'solid-js'
import {
  collectSearchStream,
  streamSearchArtifacts,
  streamSearchAutomations,
  streamSearchCode,
  streamSearchMemory,
  streamSearchReviews,
  streamSearchTranscripts,
} from '~/api/workerSearch'
import { SEARCH_DEBOUNCE_MS, SEARCH_DEFAULT_LIMIT } from '~/generated/contracts/search'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import {
  SearchCaseMode,
  SearchDomain,
  SearchResultMode,
  SearchSort,
} from '~/generated/proto/leapmux/v1/search_pb'
import {
  KEY_SEARCH_UI_PREFS,
  localStorageGet,
  localStorageSetIfChanged,
  onAccountDataDeleted,
  onStorageAccountChange,
  storageAccountId,
} from '~/lib/browserStorage'
import {
  decodeCompositeCursor,
  encodeCompositeCursor,
  groupHitsByDomain,
  mergeCorpusStats,
  resolveStableSelectedHitId,
  sortHits,
} from '~/lib/search/distributedRank'
import { filterValues, hasFilterValue, hasIsFilter, parseSearchQuery } from '~/lib/search/queryParser'
import { registerTestResetHook } from '~/lib/testResetHooks'
import { accountStore } from '~/stores/accountStore.store'

export type SearchDomainTab = 'all' | 'chat' | 'code' | 'artifact' | 'memory' | 'review' | 'automation'
export type SearchScopeMode = 'workspace' | 'everywhere'

export interface SearchWorkerFailure {
  readonly workerId: string
  readonly domain: SearchDomain
  readonly message: string
}

export interface SearchCoverageState {
  readonly queriedWorkers: readonly string[]
  readonly completedWorkers: readonly string[]
  readonly failedWorkers: readonly SearchWorkerFailure[]
  readonly warmingWorkers: readonly string[]
  readonly warnings: readonly string[]
  readonly approximate: boolean
  readonly complete: boolean
  readonly hasMore: boolean
}

export interface SearchRuntimeContext {
  readonly activeWorkspaceId: string
  readonly activeWorkingDir: string
  readonly onlineWorkerIds: readonly string[]
  readonly offlineWorkerIds: readonly string[]
  readonly workspaceRootsByWorker: ReadonlyMap<string, readonly string[]>
  readonly memoryLeaderWorkerId?: string | undefined
}

export interface SearchTransportDeps {
  readonly streamTranscripts: typeof streamSearchTranscripts
  readonly streamCode: typeof streamSearchCode
  readonly streamArtifacts: typeof streamSearchArtifacts
  readonly streamMemory: typeof streamSearchMemory
  readonly streamReviews: typeof streamSearchReviews
  readonly streamAutomations: typeof streamSearchAutomations
}

interface SearchUiPrefs {
  dockedWidth: number
  scope: SearchScopeMode
  sort: SearchSort
}

const DEFAULT_DOCKED_WIDTH = 420
const MIN_DOCKED_WIDTH = 320
const MAX_DOCKED_WIDTH = 720
const MAX_RECENT_QUERIES = 10

const INVERTED_INDEX_DOMAINS: ReadonlySet<SearchDomain> = new Set([
  SearchDomain.CHAT,
  SearchDomain.ARTIFACT,
  SearchDomain.REVIEW,
  SearchDomain.AUTOMATION,
])

const ALL_DOMAINS: readonly SearchDomain[] = [
  SearchDomain.CHAT,
  SearchDomain.CODE,
  SearchDomain.ARTIFACT,
  SearchDomain.MEMORY,
  SearchDomain.REVIEW,
  SearchDomain.AUTOMATION,
]

function domainTabToDomains(tab: SearchDomainTab, inlineTypes: readonly string[]): SearchDomain[] {
  if (tab !== 'all') {
    switch (tab) {
      case 'chat': return [SearchDomain.CHAT]
      case 'code': return [SearchDomain.CODE]
      case 'artifact': return [SearchDomain.ARTIFACT]
      case 'memory': return [SearchDomain.MEMORY]
      case 'review': return [SearchDomain.REVIEW]
      case 'automation': return [SearchDomain.AUTOMATION]
    }
  }
  if (inlineTypes.length > 0) {
    const out: SearchDomain[] = []
    for (const raw of inlineTypes) {
      let dom: SearchDomain | null = null
      switch (raw.toLowerCase().trim()) {
        case 'chat':
        case 'chats':
          dom = SearchDomain.CHAT
          break
        case 'code':
        case 'file':
        case 'files':
          dom = SearchDomain.CODE
          break
        case 'artifact':
        case 'artifacts':
          dom = SearchDomain.ARTIFACT
          break
        case 'memory':
        case 'memories':
          dom = SearchDomain.MEMORY
          break
        case 'review':
        case 'reviews':
          dom = SearchDomain.REVIEW
          break
        case 'automation':
        case 'automations':
          dom = SearchDomain.AUTOMATION
          break
      }
      if (dom !== null && !out.includes(dom))
        out.push(dom)
    }
    if (out.length > 0)
      return out
  }
  return [...ALL_DOMAINS]
}

function parseArtifactKindTokens(tokens: readonly string[]): ArtifactKind[] {
  const out: ArtifactKind[] = []
  for (const raw of tokens) {
    switch (raw.toLowerCase().trim()) {
      case 'markdown':
      case 'md':
        out.push(ArtifactKind.MARKDOWN)
        break
      case 'html':
        out.push(ArtifactKind.HTML)
        break
      case 'svg':
        out.push(ArtifactKind.SVG)
        break
      case 'mermaid':
        out.push(ArtifactKind.MERMAID)
        break
      case 'table':
        out.push(ArtifactKind.TABLE)
        break
      case 'chart':
        out.push(ArtifactKind.CHART)
        break
      case 'csv':
        out.push(ArtifactKind.CSV)
        break
      case 'tsv':
        out.push(ArtifactKind.TSV)
        break
      case 'image':
        out.push(ArtifactKind.IMAGE)
        break
      case 'pdf':
        out.push(ArtifactKind.PDF)
        break
      case 'carousel':
        out.push(ArtifactKind.CAROUSEL)
        break
      case 'binary':
        out.push(ArtifactKind.BINARY)
        break
    }
  }
  return out
}

function clampDockedWidth(width: number): number {
  if (!Number.isFinite(width))
    return DEFAULT_DOCKED_WIDTH
  return Math.max(MIN_DOCKED_WIDTH, Math.min(MAX_DOCKED_WIDTH, Math.round(width)))
}

function loadUiPrefs(): SearchUiPrefs {
  if (storageAccountId() === null) {
    return { dockedWidth: DEFAULT_DOCKED_WIDTH, scope: 'workspace', sort: SearchSort.BEST }
  }
  const raw = localStorageGet<unknown>(KEY_SEARCH_UI_PREFS)
  if (!raw || typeof raw !== 'object') {
    return { dockedWidth: DEFAULT_DOCKED_WIDTH, scope: 'workspace', sort: SearchSort.BEST }
  }
  const obj = raw as Record<string, unknown>
  const dockedWidth = typeof obj.dockedWidth === 'number' ? clampDockedWidth(obj.dockedWidth) : DEFAULT_DOCKED_WIDTH
  const scope: SearchScopeMode = obj.scope === 'everywhere' ? 'everywhere' : 'workspace'
  const sort: SearchSort = typeof obj.sort === 'number' && obj.sort >= SearchSort.BEST && obj.sort <= SearchSort.SOURCE
    ? (obj.sort as SearchSort)
    : SearchSort.BEST
  return { dockedWidth, scope, sort }
}

function saveUiPrefs(prefs: SearchUiPrefs): void {
  if (storageAccountId() === null)
    return
  localStorageSetIfChanged(KEY_SEARCH_UI_PREFS, {
    dockedWidth: clampDockedWidth(prefs.dockedWidth),
    scope: prefs.scope,
    sort: prefs.sort,
  })
}

function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError'
}

const DEFAULT_TRANSPORT: SearchTransportDeps = {
  streamTranscripts: streamSearchTranscripts,
  streamCode: streamSearchCode,
  streamArtifacts: streamSearchArtifacts,
  streamMemory: streamSearchMemory,
  streamReviews: streamSearchReviews,
  streamAutomations: streamSearchAutomations,
}

const EMPTY_COVERAGE: SearchCoverageState = {
  queriedWorkers: [],
  completedWorkers: [],
  failedWorkers: [],
  warmingWorkers: [],
  warnings: [],
  approximate: false,
  complete: true,
  hasMore: false,
}

export interface CreateSearchStoreOptions {
  readonly transport?: Partial<SearchTransportDeps> | undefined
  readonly debounceMs?: number | undefined
  readonly getContext?: (() => SearchRuntimeContext) | undefined
}

export function createSearchStore(options: CreateSearchStoreOptions = {}) {
  const transport: SearchTransportDeps = {
    ...DEFAULT_TRANSPORT,
    ...options.transport,
  }
  const debounceMs = options.debounceMs ?? SEARCH_DEBOUNCE_MS

  let contextProvider: () => SearchRuntimeContext = options.getContext ?? (() => ({
    activeWorkspaceId: '',
    activeWorkingDir: '',
    onlineWorkerIds: [],
    offlineWorkerIds: [],
    workspaceRootsByWorker: new Map(),
    memoryLeaderWorkerId: accountStore.source()?.workerId,
  }))

  const initialPrefs = loadUiPrefs()

  // Surface state
  const [dialogOpen, setDialogOpen] = createSignal(false)
  const [dockedOpen, setDockedOpen] = createSignal(false)
  const [mobileOpen, setMobileOpen] = createSignal(false)
  const [dockedWidth, setDockedWidthSignal] = createSignal(initialPrefs.dockedWidth)

  // Query & filter state (in-memory only)
  const [rawQuery, setRawQuerySignal] = createSignal('')
  const [isComposing, setIsComposing] = createSignal(false)
  const [activeDomain, setActiveDomainSignal] = createSignal<SearchDomainTab>('all')
  const [scope, setScopeSignal] = createSignal<SearchScopeMode>(initialPrefs.scope)
  const [selectedWorkerId, setSelectedWorkerIdSignal] = createSignal<string | null>(null)
  const [sort, setSortSignal] = createSignal<SearchSort>(initialPrefs.sort)
  const [caseSensitive, setCaseSensitiveSignal] = createSignal(false)
  const [wholeWord, setWholeWordSignal] = createSignal(false)
  const [regexMode, setRegexModeSignal] = createSignal(false)
  const [literalMode, setLiteralModeSignal] = createSignal(false)
  const [includeArchived, setIncludeArchivedSignal] = createSignal(false)
  const [includeClosed, setIncludeClosedSignal] = createSignal(false)
  const [includeHidden, setIncludeHiddenSignal] = createSignal(false)
  const [allVersions, setAllVersionsSignal] = createSignal(false)
  const [recentQueries, setRecentQueries] = createSignal<readonly string[]>([])

  // Results & streaming state
  const [hits, setHits] = createSignal<readonly SearchHit[]>([])
  const [selectedHitId, setSelectedHitId] = createSignal<string | null>(null)
  const [loading, setLoading] = createSignal(false)
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [errorMessage, setErrorMessage] = createSignal<string | null>(null)
  const [coverage, setCoverage] = createSignal<SearchCoverageState>(EMPTY_COVERAGE)

  // Internal streaming/pagination bookkeeping
  let generation = 0
  let activeAbort: AbortController | null = null
  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  const domainCursors = new Map<SearchDomain, string>()
  const domainGlobalStats = new Map<SearchDomain, SearchCorpusStats>()

  const parsedQuery = createMemo(() => parseSearchQuery(rawQuery()))
  const groupedResults = createMemo(() => groupHitsByDomain(hits(), 3))
  const selectedHit = createMemo(() => {
    const id = selectedHitId()
    if (!id)
      return null
    return hits().find(h => h.hitId === id) ?? null
  })
  const selectedHitIndex = createMemo(() => {
    const id = selectedHitId()
    if (!id)
      return -1
    return hits().findIndex(h => h.hitId === id)
  })

  const clearDebounce = (): void => {
    if (debounceTimer !== null) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
  }

  const cancelActiveSearch = (): void => {
    clearDebounce()
    generation++
    if (activeAbort) {
      activeAbort.abort()
      activeAbort = null
    }
    setLoading(false)
    setLoadingMore(false)
  }

  const recordRecentQuery = (q: string): void => {
    const trimmed = q.trim()
    if (!trimmed)
      return
    setRecentQueries((prev) => {
      const next = [trimmed, ...prev.filter(item => item !== trimmed)]
      return next.slice(0, MAX_RECENT_QUERIES)
    })
  }

  const openDomainStream = (
    domain: SearchDomain,
    workerId: string,
    common: MessageInitShape<typeof SearchCommonQuerySchema>,
    ctx: SearchRuntimeContext,
    parsed: ReturnType<typeof parseSearchQuery>,
    signal: AbortSignal,
  ): Promise<SearchStreamHandle> => {
    const archived = includeArchived() || hasIsFilter(parsed, 'archived')
    const closed = includeClosed() || hasIsFilter(parsed, 'closed')
    const hidden = includeHidden() || hasIsFilter(parsed, 'hidden')
    const versionsAll = allVersions() || hasFilterValue(parsed, 'versions', 'all')
    const wsId = scope() === 'workspace' ? ctx.activeWorkspaceId : ''

    switch (domain) {
      case SearchDomain.CHAT: {
        const req: MessageInitShape<typeof SearchTranscriptsRequestSchema> = {
          common,
          workspaceId: wsId,
          parts: filterValues(parsed, 'in').concat(filterValues(parsed, 'part')),
          includeArchived: archived,
          includeClosed: closed,
        }
        return transport.streamTranscripts(workerId, req, signal)
      }
      case SearchDomain.CODE: {
        const roots = scope() === 'workspace'
          ? [...(ctx.workspaceRootsByWorker.get(workerId) ?? [])]
          : []
        const req: MessageInitShape<typeof SearchCodeRequestSchema> = {
          common,
          roots,
          glob: filterValues(parsed, 'path'),
          languages: filterValues(parsed, 'lang'),
        }
        return transport.streamCode(workerId, req, signal)
      }
      case SearchDomain.ARTIFACT: {
        const req: MessageInitShape<typeof SearchArtifactsRequestSchema> = {
          common,
          kinds: parseArtifactKindTokens(filterValues(parsed, 'kind')),
          allVersions: versionsAll,
          includeHidden: hidden,
          includeArchived: archived,
        }
        return transport.streamArtifacts(workerId, req, signal)
      }
      case SearchDomain.MEMORY: {
        const req: MessageInitShape<typeof SearchMemoryRequestSchema> = {
          common,
          levels: filterValues(parsed, 'level'),
          includeRoles: true,
          includeInstructions: true,
        }
        return transport.streamMemory(workerId, req, signal)
      }
      case SearchDomain.REVIEW: {
        const roots = scope() === 'workspace'
          ? [...(ctx.workspaceRootsByWorker.get(workerId) ?? [])]
          : []
        const req: MessageInitShape<typeof SearchReviewsRequestSchema> = {
          common,
          workspaceId: wsId,
          repoRoots: roots,
        }
        return transport.streamReviews(workerId, req, signal)
      }
      case SearchDomain.AUTOMATION: {
        const req: MessageInitShape<typeof SearchAutomationsRequestSchema> = {
          common,
          workspaceId: wsId,
          includeRuns: true,
        }
        return transport.streamAutomations(workerId, req, signal)
      }
      default:
        throw new Error(`Unsupported search domain ${domain}`)
    }
  }

  const resolveWorkersForDomain = (
    domain: SearchDomain,
    ctx: SearchRuntimeContext,
  ): string[] => {
    const explicitWorker = selectedWorkerId()
    const baseWorkers = explicitWorker
      ? ctx.onlineWorkerIds.filter(w => w === explicitWorker)
      : [...ctx.onlineWorkerIds]

    if (domain === SearchDomain.MEMORY) {
      if (explicitWorker)
        return baseWorkers
      const leader = ctx.memoryLeaderWorkerId ?? accountStore.source()?.workerId
      if (leader && baseWorkers.includes(leader))
        return [leader]
      return baseWorkers.length > 0 ? [baseWorkers[0]!] : []
    }

    if (domain === SearchDomain.CODE && scope() === 'workspace' && ctx.activeWorkspaceId) {
      return baseWorkers.filter(wid => (ctx.workspaceRootsByWorker.get(wid)?.length ?? 0) > 0)
    }

    return baseWorkers
  }

  const executeSearch = async (appendPage: boolean): Promise<void> => {
    const q = rawQuery().trim()
    const parsed = parsedQuery()
    if (!q) {
      cancelActiveSearch()
      batch(() => {
        setHits([])
        setSelectedHitId(null)
        setErrorMessage(null)
        setCoverage(EMPTY_COVERAGE)
      })
      domainCursors.clear()
      domainGlobalStats.clear()
      return
    }
    if (parsed.error && !literalMode()) {
      cancelActiveSearch()
      setErrorMessage(parsed.error)
      return
    }

    if (!appendPage) {
      cancelActiveSearch()
      domainCursors.clear()
      domainGlobalStats.clear()
      recordRecentQuery(q)
    }
    else {
      clearDebounce()
      generation++
      if (activeAbort) {
        activeAbort.abort()
        activeAbort = null
      }
    }

    const runGen = generation
    const abortCtrl = new AbortController()
    activeAbort = abortCtrl

    const ctx = contextProvider()
    const domains = domainTabToDomains(activeDomain(), filterValues(parsed, 'type'))
    const effectiveSort = sort()
    const caseMode = caseSensitive() ? SearchCaseMode.SENSITIVE : SearchCaseMode.SMART

    batch(() => {
      setErrorMessage(null)
      if (appendPage) {
        setLoadingMore(true)
      }
      else {
        setLoading(true)
        setHits([])
        setSelectedHitId(null)
      }
    })

    const existingHits: SearchHit[] = appendPage ? [...hits()] : []
    const seenHitIds = new Set(existingHits.map(h => h.hitId))
    const collectedHits: SearchHit[] = [...existingHits]
    const liveDomainStats = new Map<SearchDomain, SearchCorpusStats>(domainGlobalStats)

    const queriedSet = new Set<string>()
    const completedSet = new Set<string>()
    const warmingSet = new Set<string>()
    const failures: SearchWorkerFailure[] = []
    const warnings: string[] = []
    if (ctx.offlineWorkerIds.length > 0 && !selectedWorkerId()) {
      warnings.push(`${ctx.offlineWorkerIds.length} offline Worker(s) not searched`)
    }
    let anyApproximate = false
    let anyMore = false

    const publishState = (finalPass: boolean): void => {
      if (runGen !== generation)
        return
      const ranked = sortHits(collectedHits, effectiveSort, liveDomainStats, Date.now(), ctx.activeWorkspaceId)
      const nextSelected = resolveStableSelectedHitId(ranked, selectedHitId())
      batch(() => {
        setHits(ranked)
        setSelectedHitId(nextSelected)
        setCoverage({
          queriedWorkers: [...queriedSet],
          completedWorkers: [...completedSet],
          failedWorkers: [...failures],
          warmingWorkers: [...warmingSet],
          warnings: [...warnings],
          approximate: anyApproximate,
          complete: finalPass && failures.length === 0 && ctx.offlineWorkerIds.length === 0 && !anyApproximate,
          hasMore: anyMore,
        })
      })
    }

    const buildBaseCommon = (overrides: {
      cursor?: string
      statsOnly?: boolean
      globalCorpusStats?: SearchCorpusStats
    } = {}): MessageInitShape<typeof SearchCommonQuerySchema> => ({
      rawQuery: q,
      literal: literalMode(),
      regex: regexMode(),
      caseMode,
      wholeWord: wholeWord(),
      sort: effectiveSort,
      resultMode: SearchResultMode.RANKED,
      limit: SEARCH_DEFAULT_LIMIT,
      activeWorkspaceId: ctx.activeWorkspaceId,
      activeWorkingDir: ctx.activeWorkingDir,
      queryGeneration: BigInt(runGen),
      ...(overrides.cursor !== undefined ? { cursor: overrides.cursor } : {}),
      ...(overrides.statsOnly !== undefined ? { statsOnly: overrides.statsOnly } : {}),
      ...(overrides.globalCorpusStats !== undefined ? { globalCorpusStats: overrides.globalCorpusStats } : {}),
    })

    const runDomain = async (domain: SearchDomain): Promise<void> => {
      const workers = resolveWorkersForDomain(domain, ctx)
      if (workers.length === 0)
        return
      for (const wid of workers) queriedSet.add(wid)

      let workerCursors: Record<string, string> = {}
      let frozenDomainStats: SearchCorpusStats | undefined

      if (appendPage) {
        const rawCur = domainCursors.get(domain)
        if (!rawCur)
          return
        try {
          const decoded = decodeCompositeCursor(rawCur)
          workerCursors = decoded.workerCursors
          frozenDomainStats = decoded.globalStats ?? domainGlobalStats.get(domain)
          if (frozenDomainStats) {
            domainGlobalStats.set(domain, frozenDomainStats)
            liveDomainStats.set(domain, frozenDomainStats)
          }
        }
        catch {
          return
        }
      }
      else if (
        workers.length > 1
        && effectiveSort === SearchSort.BEST
        && INVERTED_INDEX_DOMAINS.has(domain)
      ) {
        // Multi-Worker SEARCH_SORT_BEST fast stats_only pre-pass so page 1 and page 2+
        // share identical globalCorpusStats across every Worker.
        const statsResults = await Promise.all(workers.map(async (wid) => {
          try {
            const res = await collectSearchStream(
              openDomainStream(domain, wid, buildBaseCommon({ statsOnly: true }), ctx, parsed, abortCtrl.signal),
              undefined,
              abortCtrl.signal,
            )
            return res.end?.corpusStats
          }
          catch {
            return undefined
          }
        }))
        if (runGen !== generation || abortCtrl.signal.aborted)
          return
        const merged = mergeCorpusStats(statsResults)
        if (merged.docCount > 0n) {
          frozenDomainStats = merged
          domainGlobalStats.set(domain, merged)
          liveDomainStats.set(domain, merged)
        }
      }

      const nextWorkerCursors: Record<string, string> = {}
      const domainStatsPerWorker: SearchCorpusStats[] = []

      await Promise.all(workers.map(async (wid) => {
        const cursor = workerCursors[wid] ?? ''
        if (appendPage && !cursor)
          return
        try {
          const common = buildBaseCommon({
            cursor,
            ...(frozenDomainStats ? { globalCorpusStats: frozenDomainStats } : {}),
          })
          const result = await collectSearchStream(
            openDomainStream(domain, wid, common, ctx, parsed, abortCtrl.signal),
            {
              onHits: (batchHits) => {
                if (runGen !== generation)
                  return
                let added = false
                for (const h of batchHits) {
                  if (!seenHitIds.has(h.hitId)) {
                    seenHitIds.add(h.hitId)
                    collectedHits.push(h)
                    added = true
                  }
                }
                if (added)
                  publishState(false)
              },
              onIndexWarming: () => {
                warmingSet.add(wid)
              },
            },
            abortCtrl.signal,
          )
          if (runGen !== generation)
            return
          completedSet.add(wid)
          if (!frozenDomainStats && result.end?.corpusStats) {
            domainStatsPerWorker.push(result.end.corpusStats)
            liveDomainStats.set(domain, mergeCorpusStats(domainStatsPerWorker))
          }
          if (result.end?.approximate)
            anyApproximate = true
          if (result.end?.indexWarming)
            warmingSet.add(wid)
          if (result.end?.warning)
            warnings.push(result.end.warning)
          if (result.end?.hasMore && result.end.nextCursor) {
            nextWorkerCursors[wid] = result.end.nextCursor
            anyMore = true
          }
        }
        catch (err) {
          if (isAbortError(err) || runGen !== generation)
            return
          failures.push({
            workerId: wid,
            domain,
            message: err instanceof Error ? err.message : String(err),
          })
        }
      }))

      if (runGen !== generation)
        return
      const finalDomainStats = frozenDomainStats ?? (domainStatsPerWorker.length > 0 ? mergeCorpusStats(domainStatsPerWorker) : undefined)
      if (finalDomainStats) {
        domainGlobalStats.set(domain, finalDomainStats)
        liveDomainStats.set(domain, finalDomainStats)
      }
      if (Object.keys(nextWorkerCursors).length > 0) {
        domainCursors.set(domain, encodeCompositeCursor(nextWorkerCursors, finalDomainStats))
      }
      else {
        domainCursors.delete(domain)
      }
    }

    try {
      await Promise.all(domains.map(runDomain))
      if (runGen !== generation)
        return
      publishState(true)
    }
    finally {
      if (runGen === generation) {
        if (activeAbort === abortCtrl)
          activeAbort = null
        setLoading(false)
        setLoadingMore(false)
      }
    }
  }

  const scheduleSearch = (immediate = false): void => {
    clearDebounce()
    if (isComposing())
      return
    if (!rawQuery().trim()) {
      void executeSearch(false)
      return
    }
    if (immediate || debounceMs <= 0) {
      void executeSearch(false)
      return
    }
    debounceTimer = setTimeout(() => {
      debounceTimer = null
      void executeSearch(false)
    }, debounceMs)
  }

  const setRawQuery = (next: string, immediate = false): void => {
    setRawQuerySignal(next)
    scheduleSearch(immediate)
  }

  const setComposing = (composing: boolean): void => {
    setIsComposing(composing)
    if (!composing && rawQuery().trim()) {
      scheduleSearch(false)
    }
  }

  const setActiveDomain = (domain: SearchDomainTab): void => {
    if (activeDomain() === domain)
      return
    setActiveDomainSignal(domain)
    if (rawQuery().trim())
      scheduleSearch(true)
  }

  const setScope = (nextScope: SearchScopeMode): void => {
    if (scope() === nextScope)
      return
    setScopeSignal(nextScope)
    saveUiPrefs({ dockedWidth: dockedWidth(), scope: nextScope, sort: sort() })
    if (rawQuery().trim())
      scheduleSearch(true)
  }

  const setSelectedWorkerId = (wid: string | null): void => {
    if (selectedWorkerId() === wid)
      return
    setSelectedWorkerIdSignal(wid)
    if (rawQuery().trim())
      scheduleSearch(true)
  }

  const setSort = (nextSort: SearchSort): void => {
    if (sort() === nextSort)
      return
    setSortSignal(nextSort)
    saveUiPrefs({ dockedWidth: dockedWidth(), scope: scope(), sort: nextSort })
    if (rawQuery().trim())
      scheduleSearch(true)
  }

  const setDockedWidth = (width: number): void => {
    const clamped = clampDockedWidth(width)
    setDockedWidthSignal(clamped)
    saveUiPrefs({ dockedWidth: clamped, scope: scope(), sort: sort() })
  }

  const toggleFlag = (getter: () => boolean, setter: (v: boolean) => void): void => {
    setter(!getter())
    if (rawQuery().trim())
      scheduleSearch(true)
  }

  const openDialog = (initialQuery?: string): void => {
    setDialogOpen(true)
    if (initialQuery !== undefined) {
      setRawQuery(initialQuery, true)
    }
    else if (rawQuery().trim() && hits().length === 0) {
      scheduleSearch(true)
    }
  }

  const closeDialog = (): void => {
    setDialogOpen(false)
    if (!dockedOpen() && !mobileOpen()) {
      cancelActiveSearch()
    }
  }

  const openDocked = (initialQuery?: string): void => {
    setDialogOpen(false)
    setDockedOpen(true)
    if (initialQuery !== undefined) {
      setRawQuery(initialQuery, true)
    }
    else if (rawQuery().trim() && hits().length === 0) {
      scheduleSearch(true)
    }
  }

  const closeDocked = (): void => {
    setDockedOpen(false)
    if (!dialogOpen() && !mobileOpen()) {
      cancelActiveSearch()
    }
  }

  const toggleDocked = (): void => {
    if (dockedOpen())
      closeDocked()
    else
      openDocked()
  }

  const dockDialogToPanel = (): void => {
    setDialogOpen(false)
    setDockedOpen(true)
  }

  const popOutDockedToDialog = (): void => {
    setDockedOpen(false)
    setDialogOpen(true)
  }

  const openMobile = (initialQuery?: string): void => {
    setMobileOpen(true)
    if (initialQuery !== undefined) {
      setRawQuery(initialQuery, true)
    }
  }

  const closeMobile = (): void => {
    setMobileOpen(false)
    if (!dialogOpen() && !dockedOpen()) {
      cancelActiveSearch()
    }
  }

  const stepNextResult = (): SearchHit | null => {
    const list = hits()
    if (list.length === 0)
      return null
    const idx = selectedHitIndex()
    const nextIdx = idx < 0 || idx + 1 >= list.length ? 0 : idx + 1
    const next = list[nextIdx]!
    setSelectedHitId(next.hitId)
    return next
  }

  const stepPreviousResult = (): SearchHit | null => {
    const list = hits()
    if (list.length === 0)
      return null
    const idx = selectedHitIndex()
    const prevIdx = idx <= 0 ? list.length - 1 : idx - 1
    const prev = list[prevIdx]!
    setSelectedHitId(prev.hitId)
    return prev
  }

  const clearInMemoryState = (): void => {
    cancelActiveSearch()
    domainCursors.clear()
    domainGlobalStats.clear()
    batch(() => {
      setDialogOpen(false)
      setDockedOpen(false)
      setMobileOpen(false)
      setRawQuerySignal('')
      setIsComposing(false)
      setHits([])
      setSelectedHitId(null)
      setErrorMessage(null)
      setCoverage(EMPTY_COVERAGE)
      setRecentQueries([])
    })
  }

  const handleAccountChange = (): void => {
    clearInMemoryState()
    const prefs = loadUiPrefs()
    batch(() => {
      setDockedWidthSignal(prefs.dockedWidth)
      setScopeSignal(prefs.scope)
      setSortSignal(prefs.sort)
    })
  }

  const unsubAccount = onStorageAccountChange(handleAccountChange)
  const unsubDelete = onAccountDataDeleted(clearInMemoryState)
  onCleanup(() => {
    clearDebounce()
    if (activeAbort) {
      activeAbort.abort()
      activeAbort = null
    }
    unsubAccount()
    unsubDelete()
  })

  return {
    // Surface state
    dialogOpen,
    dockedOpen,
    mobileOpen,
    dockedWidth,
    openDialog,
    closeDialog,
    openDocked,
    closeDocked,
    toggleDocked,
    dockDialogToPanel,
    popOutDockedToDialog,
    openMobile,
    closeMobile,
    setDockedWidth,

    // Query & filter state
    rawQuery,
    parsedQuery,
    isComposing,
    activeDomain,
    scope,
    selectedWorkerId,
    sort,
    caseSensitive,
    wholeWord,
    regexMode,
    literalMode,
    includeArchived,
    includeClosed,
    includeHidden,
    allVersions,
    recentQueries,

    setRawQuery,
    setComposing,
    setActiveDomain,
    setScope,
    setSelectedWorkerId,
    setSort,
    toggleCaseSensitive: () => toggleFlag(caseSensitive, setCaseSensitiveSignal),
    toggleWholeWord: () => toggleFlag(wholeWord, setWholeWordSignal),
    toggleRegexMode: () => toggleFlag(regexMode, setRegexModeSignal),
    toggleLiteralMode: () => toggleFlag(literalMode, setLiteralModeSignal),
    toggleIncludeArchived: () => toggleFlag(includeArchived, setIncludeArchivedSignal),
    toggleIncludeClosed: () => toggleFlag(includeClosed, setIncludeClosedSignal),
    toggleIncludeHidden: () => toggleFlag(includeHidden, setIncludeHiddenSignal),
    toggleAllVersions: () => toggleFlag(allVersions, setAllVersionsSignal),

    // Results & stepping
    hits,
    groupedResults,
    selectedHitId,
    selectedHit,
    selectedHitIndex,
    selectHit: (hitId: string | null) => setSelectedHitId(hitId),
    stepNextResult,
    stepPreviousResult,
    loading,
    loadingMore,
    errorMessage,
    coverage,

    // Execution & lifecycle
    runSearchNow: () => executeSearch(false),
    loadMore: () => executeSearch(true),
    cancelActiveSearch,
    clearInMemoryState,
    setContextProvider: (provider: () => SearchRuntimeContext) => {
      contextProvider = provider
    },
  }
}

export type SearchStore = ReturnType<typeof createSearchStore>

let singletonDispose: (() => void) | null = null
let singletonInstance: SearchStore | null = null

function createSingleton(): SearchStore {
  return createRoot((dispose) => {
    singletonDispose = dispose
    return createSearchStore()
  })
}

export const searchStore: SearchStore = (() => {
  singletonInstance = createSingleton()
  return singletonInstance
})()

registerTestResetHook(() => {
  singletonInstance?.clearInMemoryState()
  if (singletonDispose) {
    // Keep singleton reactive root alive, just clear state for tests.
  }
})
