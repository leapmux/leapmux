/**
 * Reactive multi-Worker Usage store.
 *
 * Holds live quota snapshots, accounts, burning tabs, and scheduled usage-limit
 * retries pushed over `WatchWorkerPrivateEvents`, caches per-Worker summaries
 * and quotas in account-scoped IndexedDB (`PREFIX_USAGE_WORKER_CACHE`) for
 * offline fallback, persists user-confirmed account links in
 * `KEY_USAGE_ACCOUNT_LINKS`, and orchestrates multi-Worker E2EE fan-out RPCs
 * (`QueryUsageOverview`, `QueryUsageSessions`, `QueryUsageSessionTurns`,
 * `RefreshUsageQuotas`, `GetUsageConfig`, `UpdateUsageConfig`,
 * `ListUsagePriceOverrides`, `SetUsagePriceOverride`).
 */

import type { JsonObject, MessageInitShape } from '@bufbuild/protobuf'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ModelCatalogStatus, RefreshModelCatalogResponse } from '~/generated/proto/leapmux/v1/model_catalog_pb'
import type {
  GetUsageConfigResponse,
  ListUsagePriceOverridesResponse,
  QueryUsageOverviewResponse,
  SetUsagePriceOverrideRequestSchema,
  SetUsagePriceOverrideResponse,
  UpdateUsageConfigRequestSchema,
  UpdateUsageConfigResponse,
  UsageAccount,
  UsageBurningTab,
  UsageLiveActivityLevel,
  UsageQuotaRefreshStatus,
  UsageQuotaSnapshot,
  UsageQuotaStateLevel,
  UsageScheduledRetry,
  UsageSessionSummary,
  UsageTurnEvent,
} from '~/generated/proto/leapmux/v1/usage_pb'
import type { UsagePaceMode } from '~/lib/browserPreferences'
import type { ModelCatalog } from '~/lib/modelCatalog'
import type {
  DeduplicatedQuotaResult,
  MergedUsageOverview,
  UsageAccountLinkMap,
  WorkerOverviewEntry,
  WorkerQuotaEntry,
} from '~/lib/usageAggregation'
import { create, fromJson, toJson } from '@bufbuild/protobuf'
import { batch, createSignal, getOwner, onCleanup, untrack } from 'solid-js'
import { createStore, produce, reconcile, unwrap } from 'solid-js/store'
import { workerPrivate } from '~/api/workerRpc'
import {
  QueryUsageOverviewResponseSchema,
  UsageFilterSchema,
  UsageQuotaStateLevelSchema,
  UsageSourceOrigin,
} from '~/generated/proto/leapmux/v1/usage_pb'
import {
  hasStorageAccount,
  KEY_USAGE_ACCOUNT_LINKS,
  localStorageLoad,
  localStorageStore,
  onStorageAccountChange,
  onStorageChanged,
  PREFIX_USAGE_WORKER_CACHE,
  storageAccountId,
  storedKeyFor,
} from '~/lib/browserStorage'
import { unpackModelCatalog } from '~/lib/modelCatalog'
import { isSafeRecordKey, loadStringRecord, persistStringRecord } from '~/lib/persistedStringMap'
import {
  accountCompositeKey,
  deduplicateQuotas,
  detectOverlappingWorkers,
  mergeUsageOverviews,
} from '~/lib/usageAggregation'
import { workerInfoStore } from '~/stores/workerInfo.store'

export interface UsageWorkerTarget {
  id: string
  name: string
  online: boolean
}

export interface WorkerQuotaRecord {
  workerId: string
  online: boolean
  snapshots: UsageQuotaSnapshot[]
  accounts: UsageAccount[]
  updatedAt: string
  cachedAt?: string
}

export interface WorkerLiveActivityRecord {
  workerId: string
  burningTabs: UsageBurningTab[]
  scheduledRetries: UsageScheduledRetry[]
  updatedAt: string
}

export interface WorkerBurningTabItem {
  workerId: string
  workerName: string
  tab: UsageBurningTab
}

export interface WorkerScheduledRetryItem {
  workerId: string
  workerName: string
  retry: UsageScheduledRetry
}

export interface WorkerUsageSessionItem {
  workerId: string
  workerName: string
  session: UsageSessionSummary
}

export interface QueryOverviewOptions {
  workers: readonly UsageWorkerTarget[]
  includePriorPeriod?: boolean
  includeOfflineCached?: boolean
  granularity?: 'day' | 'hour'
  signal?: AbortSignal
}

export interface QuerySessionsOptions {
  workers: readonly UsageWorkerTarget[]
  limit?: number
  cursorByWorker?: Readonly<Record<string, string>>
  searchQuery?: string
  signal?: AbortSignal
}

export interface MergedUsageSessionsResult {
  sessions: WorkerUsageSessionItem[]
  nextCursorByWorker: Record<string, string>
  hasMore: boolean
  errors: Record<string, unknown>
}

export interface RefreshQuotasOptions {
  scanHistory?: boolean
  workers?: readonly UsageWorkerTarget[]
  signal?: AbortSignal
}

export interface RefreshQuotasResult {
  providerStatusesByWorker: Record<string, UsageQuotaRefreshStatus[]>
  refreshedWorkerIds: string[]
  offlineWorkerIds: string[]
  errors: Record<string, unknown>
}

export interface MultiWorkerFanoutResult<T> {
  updatedWorkerIds: string[]
  offlineWorkerIds: string[]
  responses: Record<string, T>
  errors: Record<string, unknown>
}

/** The model catalog of a Worker, unpacked. */
export interface LoadedModelCatalog {
  catalog: ModelCatalog
  status: ModelCatalogStatus
}

export interface UsageStoreDeps {
  rpc?: Pick<
    typeof workerPrivate,
    | 'queryUsageOverview'
    | 'queryUsageSessions'
    | 'queryUsageSessionTurns'
    | 'listUsageQuotas'
    | 'refreshUsageQuotas'
    | 'listUsagePriceOverrides'
    | 'setUsagePriceOverride'
    | 'getUsageConfig'
    | 'updateUsageConfig'
    | 'getModelCatalog'
    | 'refreshModelCatalog'
  > | undefined
  getWorkerName?: ((workerId: string) => string) | undefined
  now?: (() => Date) | undefined
}

// ---------------------------------------------------------------------------
// Shared Worker target & fan-out summary helpers
// ---------------------------------------------------------------------------

/** Resolves explicit Worker targets, falling back to Workers tracked in `quotaByWorker`. */
export function resolveUsageWorkerTargets(
  explicit: readonly UsageWorkerTarget[] | undefined,
  quotaByWorker: Readonly<Record<string, Pick<WorkerQuotaRecord, 'workerId' | 'online'> | undefined>>,
  getWorkerName?: (workerId: string) => string,
): UsageWorkerTarget[] {
  if (explicit && explicit.length > 0)
    return [...explicit]
  const resolveName = getWorkerName ?? (id => workerInfoStore.getName(id) || id)
  return Object.values(quotaByWorker)
    .filter((r): r is Pick<WorkerQuotaRecord, 'workerId' | 'online'> => Boolean(r))
    .map(r => ({
      id: r.workerId,
      name: resolveName(r.workerId),
      online: r.online,
    }))
}

/** Builds a `{ [workerId]: name }` lookup map from a Worker target list. */
export function buildWorkerNameMap(workers: readonly UsageWorkerTarget[]): Record<string, string> {
  const map: Record<string, string> = {}
  for (const w of workers)
    map[w.id] = w.name
  return map
}

/**
 * Formats a concise multi-Worker fan-out status summary for banners and toasts.
 * `verb` is a past-tense verb such as `'Saved'`, `'Applied'`, or `'Removed'`.
 */
export function formatWorkerFanoutSummary(
  verb: string,
  result: Pick<MultiWorkerFanoutResult<unknown>, 'updatedWorkerIds' | 'offlineWorkerIds' | 'errors'>,
  opts?: { emptyMessage?: string, workers?: readonly UsageWorkerTarget[] },
): { tone: 'success' | 'warn', message: string } {
  const updated = result.updatedWorkerIds.length
  const offline = result.offlineWorkerIds.length
  const failed = Object.keys(result.errors).length
  const offlineNames = opts?.workers
    ? result.offlineWorkerIds.map(id => opts.workers!.find(w => w.id === id)?.name || id)
    : []
  if (updated === 0 && failed === 0) {
    return {
      tone: 'warn',
      message: opts?.emptyMessage ?? (offlineNames.length > 0
        ? `No online Workers available (offline: ${offlineNames.join(', ')}).`
        : 'No online Workers were updated.'),
    }
  }
  const parts: string[] = []
  if (updated > 0) {
    parts.push(`${verb} on ${updated} online ${updated === 1
      ? 'Worker'
      : 'Workers'}`)
  }
  if (offline > 0) {
    parts.push(offlineNames.length > 0
      ? `Skipped offline: ${offlineNames.join(', ')}`
      : `${offline} offline skipped`)
  }
  if (failed > 0)
    parts.push(`${failed} failed`)
  return {
    tone: failed > 0
      ? 'warn'
      : 'success',
    message: `${parts.join('. ')}.`,
  }
}

// ---------------------------------------------------------------------------
// Protobuf JSON cache serialization (zero Solid proxies, zero BigInts)
// ---------------------------------------------------------------------------

interface CachedWorkerUsageRecord {
  version: 3
  cachedAt: string
  quotas?: JsonObject
  overview?: { query: string, cachedAt: string, response: JsonObject }
}

const QUOTA_CACHE_DEBOUNCE_MS = 250

function serializeQuotasForCache(
  snapshots: readonly UsageQuotaSnapshot[],
  accounts: readonly UsageAccount[],
): JsonObject {
  const msg = create(UsageQuotaStateLevelSchema, {
    snapshots: snapshots.map(s => unwrap(s)),
    accounts: accounts.map(a => unwrap(a)),
  })
  return toJson(UsageQuotaStateLevelSchema, msg) as JsonObject
}

function deserializeQuotasFromCache(raw: JsonObject): { snapshots: UsageQuotaSnapshot[], accounts: UsageAccount[] } {
  const level = fromJson(UsageQuotaStateLevelSchema, raw, { ignoreUnknownFields: true })
  return {
    snapshots: level.snapshots,
    accounts: level.accounts,
  }
}

function serializeOverviewForCache(resp: QueryUsageOverviewResponse): JsonObject {
  const plain = unwrap(resp)
  const compact = create(QueryUsageOverviewResponseSchema, {
    buckets: plain.buckets,
    accounts: plain.accounts,
    distinctSessions: plain.distinctSessions,
    distinctSubagentRuns: plain.distinctSubagentRuns,
    priorPeriodTotalTokens: plain.priorPeriodTotalTokens,
    priorPeriodCostUsdMicros: plain.priorPeriodCostUsdMicros,
    retentionDays: plain.retentionDays,
    generatedAt: plain.generatedAt,
    sessionKeys: [...plain.sessionKeys],
  })
  return toJson(QueryUsageOverviewResponseSchema, compact) as JsonObject
}

function deserializeOverviewFromCache(raw: JsonObject): QueryUsageOverviewResponse {
  return fromJson(QueryUsageOverviewResponseSchema, raw, { ignoreUnknownFields: true })
}

export function createUsageStore(deps?: UsageStoreDeps) {
  // Resolve the default workerPrivate client lazily so importing `usageStore`
  // never dereferences `workerPrivate` at module evaluation time (which breaks
  // unrelated test suites that partially mock `~/api/workerRpc`).
  const getRpc = () => deps?.rpc ?? workerPrivate
  const getWorkerName = deps?.getWorkerName ?? (id => workerInfoStore.getName(id) || id)
  const nowFn = deps?.now ?? (() => new Date())

  let accountGeneration = 0
  const [quotaByWorker, setQuotaByWorker] = createStore<Record<string, WorkerQuotaRecord>>({})
  const [liveByWorker, setLiveByWorker] = createStore<Record<string, WorkerLiveActivityRecord>>({})
  const [accountLinks, setAccountLinks] = createSignal<UsageAccountLinkMap>(loadStringRecord(KEY_USAGE_ACCOUNT_LINKS))
  const cachedOverviewByWorker = new Map<string, { query: string, cachedAt: string, response: QueryUsageOverviewResponse }>()
  const cacheRecordByWorker = new Map<string, CachedWorkerUsageRecord>()
  const pendingCacheTimers = new Map<string, ReturnType<typeof setTimeout>>()

  function clearPendingCacheTimers(): void {
    for (const timer of pendingCacheTimers.values())
      clearTimeout(timer)
    pendingCacheTimers.clear()
  }

  function flushWorkerCacheWrite(workerId: string): void {
    const timer = pendingCacheTimers.get(workerId)
    if (timer === undefined)
      return
    clearTimeout(timer)
    pendingCacheTimers.delete(workerId)
    if (!hasStorageAccount())
      return
    const record = cacheRecordByWorker.get(workerId)
    if (record)
      localStorageStore(`${PREFIX_USAGE_WORKER_CACHE}${workerId}`, record)
  }

  function flushPendingCacheWrites(): void {
    if (!hasStorageAccount()) {
      clearPendingCacheTimers()
      return
    }
    for (const workerId of [
      ...pendingCacheTimers.keys(),
    ])
      flushWorkerCacheWrite(workerId)
  }

  function isSameAccount(generation: number, expectedAccount: string | null): boolean {
    return generation === accountGeneration && storageAccountId() === expectedAccount
  }

  function resetForAccountChange(): void {
    accountGeneration++
    clearPendingCacheTimers()
    cachedOverviewByWorker.clear()
    cacheRecordByWorker.clear()
    batch(() => {
      setQuotaByWorker(reconcile({}))
      setLiveByWorker(reconcile({}))
      setAccountLinks(loadStringRecord(KEY_USAGE_ACCOUNT_LINKS))
    })
  }

  const unsubscribeAccount = onStorageAccountChange(() => {
    resetForAccountChange()
  })
  const unsubscribeStorage = onStorageChanged((keys) => {
    if (!hasStorageAccount())
      return
    if (keys === null) {
      setAccountLinks(loadStringRecord(KEY_USAGE_ACCOUNT_LINKS))
      return
    }
    const storedKey = storedKeyFor(KEY_USAGE_ACCOUNT_LINKS)
    if (storedKey !== null && keys.has(storedKey))
      setAccountLinks(loadStringRecord(KEY_USAGE_ACCOUNT_LINKS))
  })
  if (getOwner()) {
    onCleanup(() => {
      flushPendingCacheWrites()
      unsubscribeAccount()
      unsubscribeStorage()
    })
  }

  function persistWorkerCache(
    workerId: string,
    patch: {
      quotas?: { snapshots: readonly UsageQuotaSnapshot[], accounts: readonly UsageAccount[] }
      overview?: { query: string, response: QueryUsageOverviewResponse }
    },
    opts?: { debounce?: boolean },
  ): void {
    if (!isSafeRecordKey(workerId) || !hasStorageAccount())
      return
    const nowIso = nowFn().toISOString()
    const prev = cacheRecordByWorker.get(workerId)
    const next: CachedWorkerUsageRecord = {
      version: 3,
      cachedAt: nowIso,
      ...(patch.quotas !== undefined
        ? {
            quotas: serializeQuotasForCache(patch.quotas.snapshots, patch.quotas.accounts),
          }
        : prev?.quotas !== undefined
          ? { quotas: prev.quotas }
          : {}),
      ...(patch.overview !== undefined
        ? {
            overview: { query: patch.overview.query, cachedAt: nowIso, response: serializeOverviewForCache(patch.overview.response) },
          }
        : prev?.overview !== undefined
          ? { overview: prev.overview }
          : {}),
    }
    cacheRecordByWorker.set(workerId, next)

    const existingTimer = pendingCacheTimers.get(workerId)
    if (existingTimer !== undefined) {
      clearTimeout(existingTimer)
      pendingCacheTimers.delete(workerId)
    }
    if (opts?.debounce) {
      const gen = accountGeneration
      const account = storageAccountId()
      const timer = setTimeout(() => {
        pendingCacheTimers.delete(workerId)
        if (!isSameAccount(gen, account))
          return
        const latest = cacheRecordByWorker.get(workerId)
        if (latest)
          localStorageStore(`${PREFIX_USAGE_WORKER_CACHE}${workerId}`, latest)
      }, QUOTA_CACHE_DEBOUNCE_MS)
      pendingCacheTimers.set(workerId, timer)
      return
    }
    localStorageStore(`${PREFIX_USAGE_WORKER_CACHE}${workerId}`, next)
  }

  async function loadWorkerCache(workerId: string): Promise<CachedWorkerUsageRecord | null> {
    if (!isSafeRecordKey(workerId) || !hasStorageAccount())
      return null
    const existing = cacheRecordByWorker.get(workerId)
    if (existing)
      return existing
    const gen = accountGeneration
    const account = storageAccountId()
    try {
      const stored = await localStorageLoad<CachedWorkerUsageRecord>(`${PREFIX_USAGE_WORKER_CACHE}${workerId}`)
      if (!stored || stored.version !== 3 || !isSameAccount(gen, account))
        return null
      cacheRecordByWorker.set(workerId, stored)
      return stored
    }
    catch {
      return null
    }
  }

  function applyQuotaState(workerId: string, level: UsageQuotaStateLevel): void {
    if (!isSafeRecordKey(workerId))
      return
    const nowIso = nowFn().toISOString()
    const snapshots = [...level.snapshots]
    const accounts = [...level.accounts]
    setQuotaByWorker(workerId, reconcile({
      workerId,
      online: true,
      snapshots,
      accounts,
      updatedAt: nowIso,
    }))
    persistWorkerCache(workerId, {
      quotas: { snapshots, accounts },
    }, { debounce: true })
  }

  function applyLiveActivity(workerId: string, level: UsageLiveActivityLevel): void {
    if (!isSafeRecordKey(workerId))
      return
    setLiveByWorker(workerId, reconcile({
      workerId,
      burningTabs: [...level.burningTabs],
      scheduledRetries: [...level.scheduledRetries],
      updatedAt: nowFn().toISOString(),
    }))
  }

  function markWorkerOffline(workerId: string): void {
    if (!isSafeRecordKey(workerId))
      return
    flushWorkerCacheWrite(workerId)
    const nowIso = nowFn().toISOString()
    batch(() => {
      if (Object.hasOwn(unwrap(liveByWorker), workerId)) {
        setLiveByWorker(produce((draft) => {
          delete draft[workerId]
        }))
      }
      const existing = untrack(() => quotaByWorker[workerId])
      if (existing) {
        setQuotaByWorker(workerId, 'online', false)
        if (!existing.cachedAt)
          setQuotaByWorker(workerId, 'cachedAt', existing.updatedAt || nowIso)
      }
    })
  }

  async function hydrateOfflineCache(workerIds: readonly string[]): Promise<void> {
    if (!hasStorageAccount() || workerIds.length === 0)
      return
    const gen = accountGeneration
    const account = storageAccountId()
    await Promise.all(workerIds.map(async (workerId) => {
      if (!isSafeRecordKey(workerId))
        return
      const cached = await loadWorkerCache(workerId)
      if (!cached || !isSameAccount(gen, account))
        return
      if (cached.overview && !cachedOverviewByWorker.has(workerId)) {
        cachedOverviewByWorker.set(workerId, {
          query: cached.overview.query,
          cachedAt: cached.overview.cachedAt,
          response: deserializeOverviewFromCache(cached.overview.response),
        })
      }
      const current = untrack(() => quotaByWorker[workerId])
      if (cached.quotas && (!current || (!current.online && current.snapshots.length === 0))) {
        const hydrated = deserializeQuotasFromCache(cached.quotas)
        setQuotaByWorker(workerId, reconcile({
          workerId,
          online: false,
          snapshots: hydrated.snapshots,
          accounts: hydrated.accounts,
          updatedAt: cached.cachedAt,
          cachedAt: cached.cachedAt,
        }))
      }
    }))
  }

  function burningTabs(): WorkerBurningTabItem[] {
    const items: WorkerBurningTabItem[] = []
    for (const [workerId, record] of Object.entries(liveByWorker)) {
      if (!record)
        continue
      const workerName = getWorkerName(workerId)
      for (const tab of record.burningTabs)
        items.push({ workerId, workerName, tab })
    }
    return items.sort((a, b) => {
      if (b.tab.tokensPerMin !== a.tab.tokensPerMin) {
        return b.tab.tokensPerMin > a.tab.tokensPerMin
          ? 1
          : -1
      }
      return a.tab.agentId.localeCompare(b.tab.agentId)
    })
  }

  function scheduledRetries(): WorkerScheduledRetryItem[] {
    const items: WorkerScheduledRetryItem[] = []
    for (const [workerId, record] of Object.entries(liveByWorker)) {
      if (!record)
        continue
      const workerName = getWorkerName(workerId)
      for (const retry of record.scheduledRetries)
        items.push({ workerId, workerName, retry })
    }
    return items.sort((a, b) => a.retry.scheduledAt.localeCompare(b.retry.scheduledAt))
  }

  function getDeduplicatedQuotas(opts?: {
    workerNames?: Readonly<Record<string, string>>
    paceMode?: UsagePaceMode
    now?: Date | number
    workerIds?: readonly string[]
    providers?: readonly AgentProvider[]
  }): DeduplicatedQuotaResult {
    const entries: WorkerQuotaEntry[] = []
    for (const [workerId, record] of Object.entries(quotaByWorker)) {
      if (!record)
        continue
      const workerName = opts?.workerNames?.[workerId] || getWorkerName(workerId)
      entries.push({
        workerId,
        workerName,
        online: record.online,
        ...(record.cachedAt !== undefined
          ? { cachedAt: record.cachedAt }
          : {}),
        snapshots: record.snapshots,
        accounts: record.accounts,
      })
    }
    return deduplicateQuotas(entries, {
      accountLinks: accountLinks(),
      ...(opts?.paceMode !== undefined
        ? { paceMode: opts.paceMode }
        : {}),
      workerIds: opts?.workerIds,
      providers: opts?.providers,
      now: opts?.now ?? nowFn(),
    })
  }

  async function queryOverview(
    filter: MessageInitShape<typeof UsageFilterSchema>,
    opts: QueryOverviewOptions,
  ): Promise<MergedUsageOverview> {
    const gen = accountGeneration
    const account = storageAccountId()
    const includePriorPeriod = opts.includePriorPeriod ?? true
    const includeOfflineCached = opts.includeOfflineCached ?? true
    // The Worker computes distinct sessions and prior totals for the entire query.
    // A cached result cannot be narrowed to a different set of filters locally.
    const query = JSON.stringify([toJson(UsageFilterSchema, create(UsageFilterSchema, filter)), includePriorPeriod])

    const entriesByWorker = new Map<string, WorkerOverviewEntry>()
    const onlineWorkers: UsageWorkerTarget[] = []
    const offlineWorkers: UsageWorkerTarget[] = []

    for (const w of opts.workers) {
      if (w.online)
        onlineWorkers.push(w)
      else
        offlineWorkers.push(w)
    }

    // Step 1: Fast-path parallel query across all online Workers (`includeDedupDigests: false`).
    const failedOnlineWorkers: UsageWorkerTarget[] = []
    await Promise.all(onlineWorkers.map(async (w) => {
      try {
        const resp = await getRpc().queryUsageOverview(
          w.id,
          {
            filter,
            includePriorPeriod,
            includeDedupDigests: false,
          },
          opts.signal
            ? { signal: opts.signal }
            : undefined,
        )
        if (!isSameAccount(gen, account))
          return
        entriesByWorker.set(w.id, {
          workerId: w.id,
          workerName: w.name || getWorkerName(w.id),
          online: true,
          response: resp,
        })
        const nowIso = nowFn().toISOString()
        if (opts.signal?.aborted)
          return
        cachedOverviewByWorker.set(w.id, { query, cachedAt: nowIso, response: resp })
        persistWorkerCache(w.id, { overview: { query, response: resp } })
      }
      catch {
        failedOnlineWorkers.push(w)
      }
    }))

    // Step 2: Hydrate offline or unreachable Workers from cached summaries when enabled.
    if (includeOfflineCached) {
      const cacheTargets = [
        ...offlineWorkers,
        ...failedOnlineWorkers,
      ]
      await Promise.all(cacheTargets.map(async (w) => {
        const memCached = cachedOverviewByWorker.get(w.id)
        if (memCached) {
          if (memCached.query !== query)
            return
          entriesByWorker.set(w.id, {
            workerId: w.id,
            workerName: w.name || getWorkerName(w.id),
            online: false,
            cachedAt: memCached.cachedAt,
            response: memCached.response,
          })
          return
        }
        const stored = await loadWorkerCache(w.id)
        if (stored?.overview?.query !== query || !isSameAccount(gen, account))
          return
        const response = deserializeOverviewFromCache(stored.overview.response)
        cachedOverviewByWorker.set(w.id, { query, cachedAt: stored.overview.cachedAt, response })
        entriesByWorker.set(w.id, {
          workerId: w.id,
          workerName: w.name || getWorkerName(w.id),
          online: false,
          cachedAt: stored.overview.cachedAt,
          response,
        })
      }))
    }

    // Step 3: Shared-FS overlap detection across online Workers only (offline cache omits digests).
    const onlineEntries = opts.workers
      .map(w => entriesByWorker.get(w.id))
      .filter((e): e is WorkerOverviewEntry => e !== undefined && e.online)
    const overlapping = detectOverlappingWorkers(onlineEntries)
    if (overlapping.size > 0 && isSameAccount(gen, account)) {
      const onlineToRequery = onlineWorkers.filter(
        w => overlapping.has(w.id) && entriesByWorker.get(w.id)?.online === true,
      )
      await Promise.all(onlineToRequery.map(async (w) => {
        try {
          const resp = await getRpc().queryUsageOverview(
            w.id,
            {
              filter,
              includePriorPeriod,
              includeDedupDigests: true,
              digestsOnly: true,
            },
            opts.signal
              ? { signal: opts.signal }
              : undefined,
          )
          if (!isSameAccount(gen, account))
            return
          const existing = entriesByWorker.get(w.id)
          if (!existing)
            return
          const mergedResponse = create(QueryUsageOverviewResponseSchema, {
            ...unwrap(existing.response),
            dedupDigests: resp.dedupDigests,
            priorPeriodDedupDigests: resp.priorPeriodDedupDigests,
          })
          entriesByWorker.set(w.id, {
            workerId: w.id,
            workerName: w.name || getWorkerName(w.id),
            online: true,
            response: mergedResponse,
          })
        }
        catch {
          // Keep the fast-path response if the digest re-query fails.
        }
      }))
    }

    const finalEntries = opts.workers
      .map(w => entriesByWorker.get(w.id))
      .filter((e): e is WorkerOverviewEntry => e !== undefined)

    return mergeUsageOverviews(finalEntries, {
      ...(opts.granularity !== undefined
        ? { granularity: opts.granularity }
        : {}),
      accountLinks: accountLinks(),
    })
  }

  async function querySessions(
    filter: MessageInitShape<typeof UsageFilterSchema>,
    opts: QuerySessionsOptions,
  ): Promise<MergedUsageSessionsResult> {
    const limit = opts.limit ?? 50
    const searchQuery = opts.searchQuery ?? ''
    const onlineWorkers = opts.workers.filter(w => w.online)
    // On subsequent pages (cursorByWorker supplied), query only Workers that
    // returned a non-empty cursor so exhausted Workers never loop from page 1.
    const workersToQuery = opts.cursorByWorker !== undefined
      ? onlineWorkers.filter(w => Boolean(opts.cursorByWorker?.[w.id]))
      : onlineWorkers
    const nextCursorByWorker: Record<string, string> = {}
    const errors: Record<string, unknown> = {}
    const deduped = new Map<string, WorkerUsageSessionItem>()

    await Promise.all(workersToQuery.map(async (w) => {
      try {
        const resp = await getRpc().queryUsageSessions(
          w.id,
          {
            filter,
            limit,
            cursor: opts.cursorByWorker?.[w.id] ?? '',
            searchQuery,
          },
          opts.signal
            ? { signal: opts.signal }
            : undefined,
        )
        if (resp.nextCursor)
          nextCursorByWorker[w.id] = resp.nextCursor
        const workerName = w.name || getWorkerName(w.id)
        for (const session of resp.sessions) {
          const key = `${session.agentProvider}:${session.agentSessionId}`
          const existing = deduped.get(key)
          if (!existing) {
            deduped.set(key, { workerId: w.id, workerName, session })
            continue
          }
          // Prefer live tab first, then LEAPMUX_LIVE origin, then freshest lastOccurredAt.
          const preferIncoming = (session.isLiveTab && !existing.session.isLiveTab)
            || (session.isLiveTab === existing.session.isLiveTab
              && session.sourceOrigin === UsageSourceOrigin.LEAPMUX_LIVE
              && existing.session.sourceOrigin !== UsageSourceOrigin.LEAPMUX_LIVE)
            || (session.isLiveTab === existing.session.isLiveTab
              && session.sourceOrigin === existing.session.sourceOrigin
              && session.lastOccurredAt > existing.session.lastOccurredAt)
          if (preferIncoming)
            deduped.set(key, { workerId: w.id, workerName, session })
        }
      }
      catch (err) {
        errors[w.id] = err
      }
    }))

    const sessions = [
      ...deduped.values(),
    ].sort((a, b) =>
      b.session.lastOccurredAt.localeCompare(a.session.lastOccurredAt)
      || a.session.agentSessionId.localeCompare(b.session.agentSessionId),
    )

    return {
      sessions,
      nextCursorByWorker,
      hasMore: Object.keys(nextCursorByWorker).length > 0,
      errors,
    }
  }

  async function querySessionTurns(
    workerId: string,
    provider: AgentProvider,
    sessionId: string,
    signal?: AbortSignal,
  ): Promise<UsageTurnEvent[]> {
    const resp = await getRpc().queryUsageSessionTurns(
      workerId,
      { agentProvider: provider, agentSessionId: sessionId },
      signal
        ? { signal }
        : undefined,
    )
    return resp.turns
  }

  async function refreshQuotas(
    providers?: readonly AgentProvider[],
    force = false,
    opts?: RefreshQuotasOptions,
  ): Promise<RefreshQuotasResult> {
    const gen = accountGeneration
    const account = storageAccountId()
    const targets: UsageWorkerTarget[] = opts?.workers
      ? [...opts.workers]
      : Object.values(unwrap(quotaByWorker))
          .filter((r): r is WorkerQuotaRecord => Boolean(r))
          .map(r => ({
            id: r.workerId,
            name: getWorkerName(r.workerId),
            online: r.online,
          }))

    const providerStatusesByWorker: Record<string, UsageQuotaRefreshStatus[]> = {}
    const refreshedWorkerIds: string[] = []
    const offlineWorkerIds: string[] = []
    const errors: Record<string, unknown> = {}

    const onlineTargets = targets.filter((w) => {
      if (!w.online) {
        offlineWorkerIds.push(w.id)
        return false
      }
      return true
    })

    await Promise.all(onlineTargets.map(async (w) => {
      try {
        const resp = await getRpc().refreshUsageQuotas(
          w.id,
          {
            providers: [
              ...(providers ?? []),
            ],
            force,
            ...(opts?.scanHistory ? { scanHistory: true } : {}),
          },
          opts?.signal
            ? { signal: opts.signal }
            : undefined,
        )
        if (!isSameAccount(gen, account))
          return
        // A filtered refresh returns all accounts but only the requested
        // agents' snapshots. Other views still need the rest of the snapshots.
        const merge = <T extends { agentProvider: AgentProvider }>(previous: T[] | undefined, updated: T[]) =>
          providers?.length && previous
            ? [...previous.filter(s => !providers.includes(s.agentProvider)), ...updated]
            : [...updated]
        const snapshots = merge(unwrap(quotaByWorker[w.id])?.snapshots, resp.snapshots)
        const accounts = [...resp.accounts]
        setQuotaByWorker(w.id, reconcile({
          workerId: w.id,
          online: true,
          snapshots,
          accounts,
          updatedAt: nowFn().toISOString(),
        }))
        persistWorkerCache(w.id, { quotas: { snapshots, accounts } })
        if (force) {
          const activity = unwrap(liveByWorker[w.id])
          setLiveByWorker(w.id, reconcile({
            workerId: w.id,
            burningTabs: merge(activity?.burningTabs, resp.burningTabs),
            scheduledRetries: merge(activity?.scheduledRetries, resp.scheduledRetries),
            updatedAt: nowFn().toISOString(),
          }))
        }
        providerStatusesByWorker[w.id] = resp.providerStatuses
        refreshedWorkerIds.push(w.id)
      }
      catch (err) {
        errors[w.id] = err
      }
    }))

    return {
      providerStatusesByWorker,
      refreshedWorkerIds,
      offlineWorkerIds,
      errors,
    }
  }

  async function getConfig(workerId: string, signal?: AbortSignal): Promise<GetUsageConfigResponse> {
    return getRpc().getUsageConfig(
      workerId,
      {},
      signal
        ? { signal }
        : undefined,
    )
  }

  async function updateConfig(
    workerId: string,
    req: MessageInitShape<typeof UpdateUsageConfigRequestSchema>,
    signal?: AbortSignal,
  ): Promise<UpdateUsageConfigResponse> {
    return getRpc().updateUsageConfig(
      workerId,
      req,
      signal
        ? { signal }
        : undefined,
    )
  }

  async function fanoutOnlineWorkers<TResp>(
    workers: readonly UsageWorkerTarget[],
    call: (workerId: string) => Promise<TResp>,
  ): Promise<MultiWorkerFanoutResult<TResp>> {
    const updatedWorkerIds: string[] = []
    const offlineWorkerIds: string[] = []
    const responses: Record<string, TResp> = {}
    const errors: Record<string, unknown> = {}

    const onlineWorkers = workers.filter((w) => {
      if (!w.online) {
        offlineWorkerIds.push(w.id)
        return false
      }
      return true
    })

    await Promise.all(onlineWorkers.map(async (w) => {
      try {
        responses[w.id] = await call(w.id)
        updatedWorkerIds.push(w.id)
      }
      catch (err) {
        errors[w.id] = err
      }
    }))

    return {
      updatedWorkerIds,
      offlineWorkerIds,
      responses,
      errors,
    }
  }

  async function updateConfigAllOnline(
    req: MessageInitShape<typeof UpdateUsageConfigRequestSchema>,
    workers: readonly UsageWorkerTarget[],
    signal?: AbortSignal,
  ): Promise<MultiWorkerFanoutResult<UpdateUsageConfigResponse>> {
    const rpcOpts = signal
      ? { signal }
      : undefined
    return fanoutOnlineWorkers(workers, workerId => getRpc().updateUsageConfig(workerId, req, rpcOpts))
  }

  async function listPriceOverrides(
    workerId: string,
    signal?: AbortSignal,
  ): Promise<ListUsagePriceOverridesResponse> {
    return getRpc().listUsagePriceOverrides(
      workerId,
      {},
      signal
        ? { signal }
        : undefined,
    )
  }

  // The last catalog that a Worker sent. Most Workers have the same one, and it takes a while to unpack.
  let unpackedCatalog: ModelCatalog | undefined

  /** Read the model catalog of a Worker, and what the Worker knows about its age. */
  async function loadModelCatalog(workerId: string, signal?: AbortSignal): Promise<LoadedModelCatalog> {
    const known = unpackedCatalog
    const { status, catalogJsonGzip } = await getRpc().getModelCatalog(
      workerId,
      { knownVersion: known?.version ?? '' },
      signal
        ? { signal }
        : undefined,
    )
    // The Worker sends no bytes for the version that this store has.
    const catalog = catalogJsonGzip.length > 0
      ? await unpackModelCatalog(catalogJsonGzip)
      : known
    if (!status || catalog?.version !== status.version)
      throw new Error('The Worker sent a model catalog that does not match its version.')
    unpackedCatalog = catalog
    return { catalog, status }
  }

  /** Let each online Worker check for newer prices now. A Worker checks at most once a minute. */
  async function refreshModelCatalogAllOnline(
    workers: readonly UsageWorkerTarget[],
  ): Promise<MultiWorkerFanoutResult<RefreshModelCatalogResponse>> {
    return fanoutOnlineWorkers(workers, workerId => getRpc().refreshModelCatalog(workerId, {}))
  }

  async function setPriceOverrideAllOnline(
    req: MessageInitShape<typeof SetUsagePriceOverrideRequestSchema>,
    workers: readonly UsageWorkerTarget[],
    signal?: AbortSignal,
  ): Promise<MultiWorkerFanoutResult<SetUsagePriceOverrideResponse>> {
    const rpcOpts = signal
      ? { signal }
      : undefined
    return fanoutOnlineWorkers(workers, workerId => getRpc().setUsagePriceOverride(workerId, req, rpcOpts))
  }

  function linkAccounts(
    provider: AgentProvider,
    canonicalIdentityKey: string,
    aliasIdentityKey: string,
  ): void {
    const canonical = canonicalIdentityKey.trim()
    const alias = aliasIdentityKey.trim()
    if (!canonical || !alias || canonical === alias)
      return
    const compositeAlias = accountCompositeKey(provider, alias)
    const compositeCanonical = accountCompositeKey(provider, canonical)
    const next: Record<string, string> = {
      ...accountLinks(),
      [compositeAlias]: compositeCanonical,
    }
    setAccountLinks(next)
    persistStringRecord(KEY_USAGE_ACCOUNT_LINKS, next)
  }

  function unlinkAccount(provider: AgentProvider, aliasIdentityKey: string): void {
    const alias = aliasIdentityKey.trim()
    if (!alias)
      return
    const compositeAlias = accountCompositeKey(provider, alias)
    const current = accountLinks()
    if (!Object.hasOwn(current, compositeAlias) && !Object.hasOwn(current, alias))
      return
    const next: Record<string, string> = { ...current }
    delete next[compositeAlias]
    delete next[alias]
    setAccountLinks(next)
    persistStringRecord(KEY_USAGE_ACCOUNT_LINKS, next)
  }

  function dispose(): void {
    flushPendingCacheWrites()
    unsubscribeAccount()
    unsubscribeStorage()
  }

  return {
    quotaByWorker,
    liveByWorker,
    accountLinks,
    burningTabs,
    scheduledRetries,
    getDeduplicatedQuotas,
    applyQuotaState,
    applyLiveActivity,
    markWorkerOffline,
    hydrateOfflineCache,
    queryOverview,
    querySessions,
    querySessionTurns,
    refreshQuotas,
    getConfig,
    updateConfig,
    updateConfigAllOnline,
    listPriceOverrides,
    setPriceOverrideAllOnline,
    loadModelCatalog,
    refreshModelCatalogAllOnline,
    linkAccounts,
    unlinkAccount,
    dispose,
  }
}

export type UsageStore = ReturnType<typeof createUsageStore>

/** Shared process-wide Usage store singleton. */
export const usageStore: UsageStore = createUsageStore()
