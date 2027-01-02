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
import type { SearchDomainTabKey, TranslatedSearchFilters } from '~/lib/search/filterTranslator'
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
import { MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  SearchCaseMode,
  SearchDomain,
  SearchQueryMode,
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
  flattenGroupedHits,
  groupHitsByDomain,
  mergeCorpusStats,
  resolveStableSelectedHitId,
  sortHits,
} from '~/lib/search/distributedRank'
import {
  ALL_SEARCH_DOMAINS,
  parseSearchDomainToken,
  translateSearchFilters,
} from '~/lib/search/filterTranslator'
import {
  parseSearchQuery,
  validateSearchRegex,
} from '~/lib/search/queryParser'
import { registerTestResetHook } from '~/lib/testResetHooks'
import { accountStore } from '~/stores/accountStore.store'

export type SearchDomainTab = 'all' | SearchDomainTabKey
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

function domainTabToDomains(tab: SearchDomainTab, inlineDomains: readonly SearchDomain[]): SearchDomain[] {
  if (tab !== 'all') {
    const resolved = parseSearchDomainToken(tab)
    return resolved !== undefined ? [resolved] : [...ALL_SEARCH_DOMAINS]
  }
  if (inlineDomains.length > 0)
    return [...inlineDomains]
  return [...ALL_SEARCH_DOMAINS]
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

export interface SearchSeed {
  rawQuery: string
  activeDomain: SearchDomainTab
  scope: SearchScopeMode
  selectedWorkerId: string | null
  sort: SearchSort
  caseSensitive: boolean
  wholeWord: boolean
  regexMode: boolean
  literalMode: boolean
  includeArchived: boolean
  includeClosed: boolean
  includeHidden: boolean
  allVersions: boolean
}

export interface CreateSearchStoreOptions {
  readonly seed?: SearchSeed | undefined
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

  const defaultContextProvider: () => SearchRuntimeContext = options.getContext ?? (() => ({
    activeWorkspaceId: '',
    activeWorkingDir: '',
    onlineWorkerIds: [],
    offlineWorkerIds: [],
    workspaceRootsByWorker: new Map(),
    memoryLeaderWorkerId: accountStore.source()?.workerId,
  }))
  let contextProvider: () => SearchRuntimeContext = defaultContextProvider

  const initialPrefs = loadUiPrefs()

  // Surface state (single union prevents multiple surfaces being open simultaneously)
  const [activeSurface, setActiveSurface] = createSignal<'none' | 'dialog' | 'docked' | 'mobile'>('none')
  const dialogOpen = (): boolean => activeSurface() === 'dialog'
  const dockedOpen = (): boolean => activeSurface() === 'docked'
  const mobileOpen = (): boolean => activeSurface() === 'mobile'
  const [dockedWidth, setDockedWidthSignal] = createSignal(initialPrefs.dockedWidth)

  // Query & filter state (in-memory only)
  const [rawQuery, setRawQuerySignal] = createSignal(options.seed?.rawQuery ?? '')
  const [isComposing, setIsComposing] = createSignal(false)
  const [activeDomain, setActiveDomainSignal] = createSignal<SearchDomainTab>(options.seed?.activeDomain ?? 'all')
  const [scope, setScopeSignal] = createSignal<SearchScopeMode>(options.seed?.scope ?? initialPrefs.scope)
  const [selectedWorkerId, setSelectedWorkerIdSignal] = createSignal<string | null>(options.seed?.selectedWorkerId ?? null)
  const [sort, setSortSignal] = createSignal<SearchSort>(options.seed?.sort ?? initialPrefs.sort)
  const [caseSensitive, setCaseSensitiveSignal] = createSignal(options.seed?.caseSensitive ?? false)
  const [wholeWord, setWholeWordSignal] = createSignal(options.seed?.wholeWord ?? false)
  const [regexMode, setRegexModeSignal] = createSignal(options.seed?.regexMode ?? false)
  const [literalMode, setLiteralModeSignal] = createSignal(options.seed?.literalMode ?? false)
  const [includeArchived, setIncludeArchivedSignal] = createSignal(options.seed?.includeArchived ?? false)
  const [includeClosed, setIncludeClosedSignal] = createSignal(options.seed?.includeClosed ?? false)
  const [includeHidden, setIncludeHiddenSignal] = createSignal(options.seed?.includeHidden ?? false)
  const [allVersions, setAllVersionsSignal] = createSignal(options.seed?.allVersions ?? false)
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
  let selectionPinnedByUser = false
  let activeAbort: AbortController | null = null
  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  const domainCursors = new Map<SearchDomain, string>()
  const domainGlobalStats = new Map<SearchDomain, SearchCorpusStats>()

  const parsedQuery = createMemo(() => parseSearchQuery(rawQuery()))
  const groupedResults = createMemo(() => groupHitsByDomain(hits(), 3))
  const orderedHits = createMemo(() => (activeDomain() === 'all' ? flattenGroupedHits(groupedResults()) : hits()))
  const selectedHit = createMemo(() => {
    const id = selectedHitId()
    if (!id)
      return null
    return orderedHits().find(h => h.hitId === id) ?? null
  })
  const selectedHitIndex = createMemo(() => {
    const id = selectedHitId()
    if (!id)
      return -1
    return orderedHits().findIndex(h => h.hitId === id)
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
    tr: TranslatedSearchFilters,
    signal: AbortSignal,
  ): Promise<SearchStreamHandle> => {
    const archived = includeArchived() || tr.includeArchived
    const closed = includeClosed() || tr.includeClosed
    const hidden = includeHidden() || tr.includeHidden
    const versionsAll = allVersions() || tr.allVersions
    const wsId = tr.workspace || (scope() === 'workspace' ? ctx.activeWorkspaceId : '')
    const agentIds = [...tr.agents]

    switch (domain) {
      case SearchDomain.CHAT: {
        const roles = tr.invalidRole ? [MessageSource.UNSPECIFIED] : [...tr.roles]
        const req: MessageInitShape<typeof SearchTranscriptsRequestSchema> = {
          common,
          agentIds,
          workspaceId: wsId,
          providers: [...tr.providers],
          parts: [...tr.parts],
          roles,
          excludeRoles: [...tr.excludeRoles],
          includeArchived: archived,
          includeClosed: closed,
          includeSuperseded: tr.includeSuperseded,
        }
        return transport.streamTranscripts(workerId, req, signal)
      }
      case SearchDomain.CODE: {
        const roots = tr.repoRoots.length > 0
          ? [...tr.repoRoots]
          : (scope() === 'workspace'
              ? [...(ctx.workspaceRootsByWorker.get(workerId) ?? [])]
              : [])
        const req: MessageInitShape<typeof SearchCodeRequestSchema> = {
          common,
          roots,
          glob: [...tr.includeGlobs],
          excludeGlob: [...tr.excludeGlobs],
          languages: [...tr.languages],
          includeHidden: hidden,
          noIgnore: tr.noIgnore,
        }
        return transport.streamCode(workerId, req, signal)
      }
      case SearchDomain.ARTIFACT: {
        const req: MessageInitShape<typeof SearchArtifactsRequestSchema> = {
          common,
          kinds: [...tr.artifactKinds],
          agentIds,
          sourcePath: tr.paths[0] ?? '',
          allVersions: versionsAll,
          includeHidden: hidden,
          includeArchived: archived,
        }
        return transport.streamArtifacts(workerId, req, signal)
      }
      case SearchDomain.MEMORY: {
        const req: MessageInitShape<typeof SearchMemoryRequestSchema> = {
          common,
          levels: [...tr.levels],
          agentId: agentIds[0] ?? '',
          includeDeleted: tr.includeDeleted,
          includeRoles: true,
          includeInstructions: true,
        }
        return transport.streamMemory(workerId, req, signal)
      }
      case SearchDomain.REVIEW: {
        const roots = tr.repoRoots.length > 0
          ? [...tr.repoRoots]
          : (scope() === 'workspace'
              ? [...(ctx.workspaceRootsByWorker.get(workerId) ?? [])]
              : [])
        const req: MessageInitShape<typeof SearchReviewsRequestSchema> = {
          common,
          workspaceId: wsId,
          repoRoots: roots,
          branch: tr.branch,
          pathGlob: tr.includeGlobs[0] ?? '',
        }
        return transport.streamReviews(workerId, req, signal)
      }
      case SearchDomain.AUTOMATION: {
        const req: MessageInitShape<typeof SearchAutomationsRequestSchema> = {
          common,
          workspaceId: wsId,
          includeRuns: !tr.isDefinition,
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
    inlineWorkers: readonly string[],
  ): string[] => {
    const explicitWorker = selectedWorkerId()
    let baseWorkers = explicitWorker
      ? ctx.onlineWorkerIds.filter(w => w === explicitWorker)
      : [...ctx.onlineWorkerIds]
    if (inlineWorkers.length > 0) {
      const allowed = new Set(inlineWorkers)
      baseWorkers = baseWorkers.filter(w => allowed.has(w))
    }

    if (domain === SearchDomain.MEMORY) {
      if (explicitWorker || inlineWorkers.length > 0)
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
    if (regexMode()) {
      const regexErr = validateSearchRegex(q)
      if (regexErr !== undefined) {
        cancelActiveSearch()
        setErrorMessage(`invalid regular expression /${q}/: ${regexErr}`)
        return
      }
    }
    else if (parsed.error && !literalMode()) {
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
    const queryMode = regexMode()
      ? SearchQueryMode.REGEX
      : (literalMode() ? SearchQueryMode.LITERAL : SearchQueryMode.QUERY)
    const tr = translateSearchFilters(queryMode === SearchQueryMode.QUERY ? parsed.filters : [])
    const domains = domainTabToDomains(activeDomain(), tr.domains)
    const effectiveSort = tr.sort ?? sort()
    const caseMode = caseSensitive()
      ? SearchCaseMode.SENSITIVE
      : (tr.caseMode ?? SearchCaseMode.SMART)
    const effectiveWholeWord = wholeWord() || tr.wholeWord

    batch(() => {
      setErrorMessage(null)
      if (appendPage) {
        setLoadingMore(true)
      }
      else {
        selectionPinnedByUser = false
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
    const inlineWorkers = tr.workers
    const explicitWorker = selectedWorkerId()
    const relevantOfflineWorkers = explicitWorker
      ? ctx.offlineWorkerIds.filter(w => w === explicitWorker)
      : (inlineWorkers.length > 0
          ? ctx.offlineWorkerIds.filter(w => inlineWorkers.includes(w))
          : ctx.offlineWorkerIds)
    if (relevantOfflineWorkers.length > 0) {
      warnings.push(`${relevantOfflineWorkers.length} offline Worker(s) not searched`)
    }
    let anyApproximate = false
    let anyIncomplete = false
    let anyMore = false
    let publishQueued = false

    const publishState = (finalPass: boolean): void => {
      if (runGen !== generation)
        return
      publishQueued = false
      const ranked = sortHits(collectedHits, effectiveSort, liveDomainStats, Date.now(), ctx.activeWorkspaceId)
      const visualOrder = activeDomain() === 'all' ? flattenGroupedHits(groupHitsByDomain(ranked, 3)) : ranked
      const nextSelected = selectionPinnedByUser
        ? resolveStableSelectedHitId(visualOrder, selectedHitId())
        : (visualOrder[0]?.hitId ?? null)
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
          complete: finalPass
            && failures.length === 0
            && relevantOfflineWorkers.length === 0
            && !anyApproximate
            && !anyIncomplete,
          hasMore: anyMore,
        })
      })
    }

    const scheduleStreamPublish = (): void => {
      if (publishQueued)
        return
      publishQueued = true
      queueMicrotask(() => {
        if (publishQueued && runGen === generation)
          publishState(false)
      })
    }

    const sinceRfc3339 = tr.sinceRfc3339
    const beforeRfc3339 = tr.beforeRfc3339

    const buildBaseCommon = (overrides: {
      cursor?: string
      statsOnly?: boolean
      globalCorpusStats?: SearchCorpusStats
    } = {}): MessageInitShape<typeof SearchCommonQuerySchema> => ({
      rawQuery: q,
      queryMode,
      caseMode,
      wholeWord: effectiveWholeWord,
      sort: effectiveSort,
      resultMode: SearchResultMode.RANKED,
      limit: SEARCH_DEFAULT_LIMIT,
      contextLines: 3,
      activeWorkspaceId: ctx.activeWorkspaceId,
      activeWorkingDir: ctx.activeWorkingDir,
      queryGeneration: BigInt(runGen),
      ...(sinceRfc3339 ? { sinceRfc3339 } : {}),
      ...(beforeRfc3339 ? { beforeRfc3339 } : {}),
      ...(overrides.cursor !== undefined ? { cursor: overrides.cursor } : {}),
      ...(overrides.statsOnly !== undefined ? { statsOnly: overrides.statsOnly } : {}),
      ...(overrides.globalCorpusStats !== undefined ? { globalCorpusStats: overrides.globalCorpusStats } : {}),
    })

    const runDomain = async (domain: SearchDomain): Promise<void> => {
      const workers = resolveWorkersForDomain(domain, ctx, inlineWorkers)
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
              openDomainStream(domain, wid, buildBaseCommon({ statsOnly: true }), ctx, tr, abortCtrl.signal),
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
            openDomainStream(domain, wid, common, ctx, tr, abortCtrl.signal),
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
                  scheduleStreamPublish()
              },
              onIndexWarming: () => {
                warmingSet.add(wid)
              },
            },
            abortCtrl.signal,
          )
          if (runGen !== generation)
            return
          if (!result.end) {
            anyIncomplete = true
            failures.push({
              workerId: wid,
              domain,
              message: 'Search stream closed before completion',
            })
            return
          }
          completedSet.add(wid)
          if (!result.end.complete)
            anyIncomplete = true
          if (!frozenDomainStats && result.end.corpusStats) {
            domainStatsPerWorker.push(result.end.corpusStats)
          }
          if (result.end.approximate)
            anyApproximate = true
          if (result.end.indexWarming)
            warmingSet.add(wid)
          if (result.end.warning)
            warnings.push(result.end.warning)
          if (result.end.hasMore && result.end.nextCursor) {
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
    if (!composing) {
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

  const toggleRegexMode = (): void => {
    const next = !regexMode()
    batch(() => {
      setRegexModeSignal(next)
      if (next && literalMode())
        setLiteralModeSignal(false)
    })
    if (rawQuery().trim())
      scheduleSearch(true)
  }

  const toggleLiteralMode = (): void => {
    const next = !literalMode()
    batch(() => {
      setLiteralModeSignal(next)
      if (next && regexMode())
        setRegexModeSignal(false)
    })
    if (rawQuery().trim())
      scheduleSearch(true)
  }

  const openSurface = (surface: 'dialog' | 'docked' | 'mobile', initialQuery?: string): void => {
    const wasClosed = activeSurface() === 'none'
    setActiveSurface(surface)
    if (initialQuery !== undefined) {
      setRawQuery(initialQuery, true)
    }
    else if (surface !== 'mobile' && rawQuery().trim() && hits().length === 0) {
      scheduleSearch(true)
    }
    else if (surface === 'mobile' && wasClosed) {
      selectionPinnedByUser = false
      const first = orderedHits()[0]
      if (first)
        setSelectedHitId(first.hitId)
    }
  }

  const closeSurface = (surface: 'dialog' | 'docked' | 'mobile'): void => {
    if (activeSurface() === surface) {
      setActiveSurface('none')
      cancelActiveSearch()
    }
  }

  const openDialog = (initialQuery?: string): void => openSurface('dialog', initialQuery)
  const closeDialog = (): void => closeSurface('dialog')
  const openDocked = (initialQuery?: string): void => openSurface('docked', initialQuery)
  const closeDocked = (): void => closeSurface('docked')
  const toggleDocked = (): void => {
    if (dockedOpen())
      closeDocked()
    else
      openDocked()
  }
  const dockDialogToPanel = (): void => {
    setActiveSurface('docked')
  }
  const popOutDockedToDialog = (): void => {
    setActiveSurface('dialog')
  }
  const openMobile = (initialQuery?: string): void => openSurface('mobile', initialQuery)
  const closeMobile = (): void => closeSurface('mobile')

  const stepResult = (delta: 1 | -1): SearchHit | null => {
    const list = orderedHits()
    if (list.length === 0)
      return null
    const idx = selectedHitIndex()
    const nextIdx = delta > 0
      ? (idx < 0 || idx + 1 >= list.length ? 0 : idx + 1)
      : (idx <= 0 ? list.length - 1 : idx - 1)
    const next = list[nextIdx]!
    selectionPinnedByUser = true
    setSelectedHitId(next.hitId)
    return next
  }

  const stepNextResult = (): SearchHit | null => stepResult(1)
  const stepPreviousResult = (): SearchHit | null => stepResult(-1)

  const clearInMemoryState = (): void => {
    cancelActiveSearch()
    selectionPinnedByUser = false
    domainCursors.clear()
    domainGlobalStats.clear()
    batch(() => {
      setActiveSurface('none')
      setRawQuerySignal('')
      setIsComposing(false)
      setActiveDomainSignal('all')
      setSelectedWorkerIdSignal(null)
      setCaseSensitiveSignal(false)
      setWholeWordSignal(false)
      setRegexModeSignal(false)
      setLiteralModeSignal(false)
      setIncludeArchivedSignal(false)
      setIncludeClosedSignal(false)
      setIncludeHiddenSignal(false)
      setAllVersionsSignal(false)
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

    snapshot: (): SearchSeed => ({
      rawQuery: rawQuery(),
      activeDomain: activeDomain(),
      scope: scope(),
      selectedWorkerId: selectedWorkerId(),
      sort: sort(),
      caseSensitive: caseSensitive(),
      wholeWord: wholeWord(),
      regexMode: regexMode(),
      literalMode: literalMode(),
      includeArchived: includeArchived(),
      includeClosed: includeClosed(),
      includeHidden: includeHidden(),
      allVersions: allVersions(),
    }),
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
    toggleRegexMode,
    toggleLiteralMode,
    toggleIncludeArchived: () => toggleFlag(includeArchived, setIncludeArchivedSignal),
    toggleIncludeClosed: () => toggleFlag(includeClosed, setIncludeClosedSignal),
    toggleIncludeHidden: () => toggleFlag(includeHidden, setIncludeHiddenSignal),
    toggleAllVersions: () => toggleFlag(allVersions, setAllVersionsSignal),

    // Results & stepping
    hits,
    orderedHits,
    groupedResults,
    selectedHitId,
    selectedHit,
    selectedHitIndex,
    selectHit: (hitId: string | null) => {
      selectionPinnedByUser = hitId !== null
      setSelectedHitId(hitId)
    },
    stepResult,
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
    setContextProvider: (provider: () => SearchRuntimeContext): (() => void) => {
      contextProvider = provider
      return () => {
        if (contextProvider === provider)
          contextProvider = defaultContextProvider
      }
    },
  }
}

export type SearchStore = ReturnType<typeof createSearchStore>

export const searchStore: SearchStore = createRoot(() => createSearchStore())

registerTestResetHook(() => {
  searchStore.clearInMemoryState()
})
