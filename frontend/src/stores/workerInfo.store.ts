/**
 * Reactive store for worker system info fetched via E2EE channel.
 *
 * The module exports a single shared {@link workerInfoStore} singleton —
 * AppShell, dialog contexts, and any other consumer read through it so
 * concurrent fetches collapse onto one reactive `infoMap` and one
 * in-flight cache. {@link createWorkerInfoStore} is exported only so
 * unit tests can build isolated store instances with fresh state.
 */

import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { WorkerMetaSyncRegistry } from '~/lib/workerMetaSync'
import { batch, getOwner, onCleanup, untrack } from 'solid-js'
import { createStore, produce, reconcile, unwrap } from 'solid-js/store'
import { workerSystem } from '~/api/workerRpc'
import {
  KEY_WORKER_NAMES,
  onStorageAccountChange,
  onStorageChanged,
  storageAccountId,
  storedKeyFor,
} from '~/lib/browserStorage'
import { createInflightCache } from '~/lib/inflightCache'
import { isSafeRecordKey, loadStringRecord, ownString, persistStringRecord, reactiveString } from '~/lib/persistedStringMap'
import { shallowEqualExcept } from '~/lib/shallowEqual'
import { clearWorkerInfo, getWorkerInfo, setWorkerInfo } from '~/lib/workerInfoCache'
import { workerMetaSync } from '~/lib/workerMetaSync'

/**
 * How long a cached snapshot stays "fresh enough" to skip the round trip
 * on dialog open. System info (homeDir, OS, version) is slow-changing —
 * a one-minute TTL is short enough to pick up worker restarts but long
 * enough that opening three dialogs back-to-back only forks one RPC per
 * worker. The stored entry survives past this window for offline-
 * display fallback; only the freshness probe gate is bounded here.
 */
const FRESH_TTL_MS = 60_000

// Process-wide coordination state shared across every WorkerInfoStore
// instance — RPC dedup and prefetch idempotency are session invariants
// that must survive store recreation. createWorkerInfoStore() builds a
// fresh reactive `infoMap` per caller (production singleton has one;
// tests build throwaway instances), but both fields below intentionally
// stay at module scope so a fetch initiated by store A still collapses
// with a concurrent fetch initiated by store B, and the prefetch guard
// doesn't lose its "already fanned out" memory on store rebuild.
const processSession = {
  accountGeneration: 0,
  pending: createInflightCache<string, WorkerInfo | null>(),
  prefetched: new Set<string>(),
}

onStorageAccountChange(() => {
  processSession.accountGeneration++
  processSession.pending.clear()
  processSession.prefetched.clear()
})

/** Clears the prefetch guard so the next prefetch fan re-issues RPCs. */
export function resetOnlinePrefetch(): void {
  processSession.prefetched.clear()
}

/**
 * Atomic check-and-mark for the prefetch idempotency guard. Returns
 * true the first time a workerId is seen (caller should fan out an RPC),
 * false on every subsequent call until {@link resetOnlinePrefetch} is
 * invoked.
 */
export function shouldPrefetchOnline(workerId: string): boolean {
  if (processSession.prefetched.has(workerId))
    return false
  processSession.prefetched.add(workerId)
  return true
}

export interface WorkerInfoStore {
  /** Reactive read of cached info for a worker; null if not yet fetched. */
  workerInfo: (workerId: string) => WorkerInfo | null
  /**
   * Refresh via E2EE; honors {@link FRESH_TTL_MS} and the in-flight cache.
   * `force` skips the freshness check, for a user who asks the Worker again
   * after changing it. A forced call never
   * takes the answer of a fetch that started before it: it waits for that
   * fetch to settle, then asks again. Forced calls that wait together share
   * the one fetch that starts after them.
   */
  fetchWorkerInfo: (workerId: string, opts?: { force?: boolean }) => Promise<WorkerInfo | null>
  /** Convenience: cached name, or empty string. */
  getName: (workerId: string) => string
  /** Convenience: cached homeDir, or empty string. */
  getHomeDir: (workerId: string) => string
  /** Convenience: cached OS, or undefined. */
  getOs: (workerId: string) => string | undefined
  /**
   * Adopt an authoritative `WorkerIdentityState` name from the Worker's
   * private event stream (bootstrap or live update) into `namesByWorker` and
   * `infoByWorker`, advancing the mutation epoch so stale `GetWorkerSystemInfo`
   * responses cannot clobber it.
   */
  applyIdentity: (workerId: string, name: string) => void
  /** Forget a deregistered Worker's cached name from the sync name map. */
  removeName: (workerId: string) => void
  /**
   * Prune cached Worker names and info for IDs absent from a complete Hub
   * `ListWorkers` snapshot so deregistered Workers do not linger in IndexedDB.
   */
  pruneNames: (liveWorkerIds: ReadonlySet<string>) => void
}

/**
 * Build a fresh store instance with its own reactive `infoMap`. Use for
 * test isolation; production code reads {@link workerInfoStore} instead.
 */
export function createWorkerInfoStore(opts?: {
  metaSync?: WorkerMetaSyncRegistry
}): WorkerInfoStore {
  const metaSync = opts?.metaSync ?? workerMetaSync
  /**
   * Everything this store knows about a worker, keyed by id.
   *
   * ONE STRUCTURE, and a `createStore` rather than a `createSignal` because the
   * whole difficulty here is per-KEY notification. A signal holding one record
   * notifies every consumer of every OTHER worker on any write, so a workspace
   * full of tabs would re-render each other N times -- which is why this used to
   * be three structures: a signal for fetched rows, a plain Map for rows read
   * off disk, and a signal PER worker to notify about the second without
   * disturbing the first. A store's proxy subscribes a reader to the one key it
   * touched, so the library supplies what those three were built to fake.
   *
   * A row's `updatedAt` is what ranks two readings, so the source no longer has
   * to be tracked separately: a fetch stamps `Date.now()`, and a row read off
   * disk carries the stamp of the fetch that wrote it.
   */
  const [infoByWorker, setInfoByWorker] = createStore<Record<string, WorkerInfo>>({})
  // Account-scoped Worker display names mirrored synchronously from IndexedDB
  // (`KEY_WORKER_NAMES`), so frame 0 and offline Workers paint names without
  // waiting on async `PREFIX_WORKER_INFO` reads.
  const [namesByWorker, setNamesByWorker] = createStore<Record<string, string>>(loadStringRecord(KEY_WORKER_NAMES))
  // Monotonic per-worker mutation epoch bumped on rename, cross-tab name sync,
  // and removal so in-flight `PREFIX_WORKER_INFO` reads, `GetWorkerSystemInfo`
  // RPCs, and overlapping cold-cache renames cannot clobber newer mutations.
  let nextMutationEpoch = 1
  const mutationEpochByWorker = new Map<string, number>()
  const removedEpochByWorker = new Map<string, number>()
  // Latest confirmed fetch timestamp per worker, stored outside Solid's reactive
  // proxy so equal TTL refetches refresh freshness without notifying readers.
  const freshnessByWorker = new Map<string, number>()
  // Workers whose read is in flight, so a column of rows asking for the same
  // id in one render issues ONE read rather than one each.
  const reading = new Set<string>()

  function bumpMutationEpoch(workerId: string): number {
    const epoch = nextMutationEpoch++
    mutationEpochByWorker.set(workerId, epoch)
    return epoch
  }

  function recordCachedName(workerId: string, name: string): void {
    const trimmed = name.trim()
    if (!workerId || !trimmed)
      return
    const current = ownString(unwrap(namesByWorker), workerId)
    if (current === trimmed)
      return
    setNamesByWorker(workerId, trimmed)
    persistStringRecord(KEY_WORKER_NAMES, unwrap(namesByWorker))
  }

  function syncNamesFromStorage(): void {
    const nextNames = loadStringRecord(KEY_WORKER_NAMES)
    const rawInfo = unwrap(infoByWorker)
    batch(() => {
      setNamesByWorker(reconcile(nextNames))
      for (const workerId of Object.keys(rawInfo)) {
        const syncedName = ownString(nextNames, workerId)
        if (syncedName && rawInfo[workerId]?.name !== syncedName) {
          bumpMutationEpoch(workerId)
          setInfoByWorker(workerId, 'name', syncedName)
        }
      }
    })
  }

  // `worker-info:` and `worker-names` are account-scoped families, so this
  // cache belongs to the account it was read for -- the rule `~/lib/browserStorage`
  // states for any module that mirrors one in memory. An in-tab account switch
  // needs no reload, so without this the next account reads the previous one's rows.
  // `reconcile` drops every key and notifies the readers of each, which is what
  // makes a still-mounted consumer re-ask rather than sit on a stale row.
  const unsubscribe = onStorageAccountChange(() => {
    freshnessByWorker.clear()
    mutationEpochByWorker.clear()
    removedEpochByWorker.clear()
    reading.clear()
    batch(() => {
      setInfoByWorker(reconcile({}))
      setNamesByWorker(reconcile(loadStringRecord(KEY_WORKER_NAMES)))
    })
  })
  const unsubscribeChanges = onStorageChanged((keys) => {
    if (storageAccountId() === null)
      return
    if (keys === null) {
      syncNamesFromStorage()
      return
    }
    const storedKey = storedKeyFor(KEY_WORKER_NAMES)
    if (storedKey !== null && keys.has(storedKey))
      syncNamesFromStorage()
  })
  if (getOwner()) {
    onCleanup(() => {
      unsubscribe()
      unsubscribeChanges()
    })
  }

  /**
   * A worker's record as a PLAIN COPY, never the store's own proxy.
   *
   * THE SPREAD IS LOAD-BEARING. `WorkspaceTabTree.workersProjection` holds the
   * previous reading and compares it field by field against the next one
   * (`workerProjectionsEqual`) to decide whether to rebuild the tree. Handing
   * out the proxy makes both sides the SAME live object, so every field compares
   * equal however much the record changed -- and the tree freezes showing the
   * row it first painted, which is exactly the defect that memo's comment
   * records fixing. `workerInfo.store.test.ts` pins it.
   */
  function snapshot(workerId: string): WorkerInfo | null {
    if (!isSafeRecordKey(workerId))
      return null
    const row = infoByWorker[workerId]
    return row && typeof row === 'object'
      ? { ...row }
      : null
  }

  function latestSnapshot(workerId: string): WorkerInfo | null {
    const info = untrack(() => snapshot(workerId))
    const updatedAt = freshnessByWorker.get(workerId) ?? 0
    if (info && info.updatedAt < updatedAt)
      return { ...info, updatedAt }
    return info
  }

  function acceptStoredInfo(workerId: string, stored: WorkerInfo | null, allowStale: boolean, startEpoch: number): WorkerInfo | null {
    if ((removedEpochByWorker.get(workerId) ?? 0) > startEpoch)
      return null
    const current = latestSnapshot(workerId)
    const renamedAfterStart = (mutationEpochByWorker.get(workerId) ?? 0) > startEpoch
    const renamedName = renamedAfterStart
      ? ownString(unwrap(namesByWorker), workerId)
      : undefined
    const effectiveStored = stored && renamedName
      ? { ...stored, name: renamedName }
      : stored
    const next = effectiveStored && (!current || effectiveStored.updatedAt > current.updatedAt)
      ? effectiveStored
      : current
    if (!next || (!allowStale && Date.now() - next.updatedAt >= FRESH_TTL_MS))
      return null
    if (next === effectiveStored) {
      freshnessByWorker.set(workerId, next.updatedAt)
      batch(() => {
        setInfoByWorker(workerId, reconcile({ ...next }))
        if (next.name)
          recordCachedName(workerId, next.name)
      })
    }
    return next
  }

  /**
   * Start a persisted read for `workerId` and publish it when it lands.
   *
   * The read is asynchronous (worker info is an unbounded family on the
   * unmirrored storage tier), so a cached name appears one microtask after the
   * first render rather than during it. Writing the store's own key is what
   * notifies the rows that already rendered without it, and only those: a
   * consumer of another worker is not disturbed.
   */
  function startPersistedRead(workerId: string): void {
    if (reading.has(workerId))
      return
    reading.add(workerId)
    const accountGeneration = processSession.accountGeneration
    const account = storageAccountId()
    const startEpoch = mutationEpochByWorker.get(workerId) ?? 0
    const accountIsCurrent = () => accountGeneration === processSession.accountGeneration && account === storageAccountId()
    void getWorkerInfo(workerId)
      .then((fromStorage) => {
        if (accountIsCurrent())
          acceptStoredInfo(workerId, fromStorage, true, startEpoch)
      })
      // A failed read is a MISS, which this store already has an answer for.
      // `localStorageLoad` resolves the account key synchronously and throws for
      // a name it cannot resolve, which an `async` function turns into a
      // rejection -- so without this it would also be an unhandled one.
      .catch(() => {})
      // In a `finally`, so a rejected read releases the id too. Leaving it in
      // `reading` makes every later `workerInfo(id)` return early and answer
      // null for the rest of the session -- one read poisoning the store for
      // ever, which is the defect the negative-caching rule below exists for.
      .finally(() => {
        if (accountIsCurrent())
          reading.delete(workerId)
      })
  }

  /**
   * Reactive read of cached info. On a miss it starts a persisted read and
   * answers null for now, then re-runs when that read lands.
   *
   * ONLY A POSITIVE HIT SHORT-CIRCUITS. A miss re-checks storage every time,
   * because a sibling store's `fetchWorkerInfo` may have written a fresh row
   * through `setWorkerInfo` since the last look. Caching the miss poisoned this
   * store's read for ever and made the cross-store sharing a lie.
   *
   * Reading `infoByWorker[workerId]` subscribes to THAT WORKER's key and nothing
   * else, so a workspace full of tabs reading distinct ids does not
   * cascade-notify every other consumer.
   */
  function workerInfo(workerId: string): WorkerInfo | null {
    const cached = snapshot(workerId)
    if (cached) {
      const pendingName = metaSync.pendingWorkerName(workerId)
      if (pendingName !== undefined && cached.name !== pendingName)
        return { ...cached, name: pendingName }
      return cached
    }
    startPersistedRead(workerId)
    return null
  }

  async function fetchWorkerInfo(workerId: string, opts?: { force?: boolean }): Promise<WorkerInfo | null> {
    const accountGeneration = processSession.accountGeneration
    const account = storageAccountId()
    const accountIsCurrent = () => accountGeneration === processSession.accountGeneration && account === storageAccountId()
    const pendingKey = JSON.stringify([accountGeneration, account, workerId])
    if (!opts?.force) {
      // Warm path: a reading already in the store is fresh enough (this dialog
      // open, or a sibling dialog open within the TTL window).
      //
      // `untrack` keeps a reactive caller (e.g. `createEffect` →
      // `fetchWorkerInfo`) from subscribing here — only the call sites that
      // explicitly read `workerInfo(id)` should subscribe.
      const inMem = latestSnapshot(workerId)
      if (inMem && Date.now() - inMem.updatedAt < FRESH_TTL_MS)
        return inMem
      // This one AWAITS the persisted read rather than starting it and moving
      // on: it is already an async function, and its answer decides whether to
      // spend a worker round trip.
      if (!inMem) {
        const readEpoch = mutationEpochByWorker.get(workerId) ?? 0
        const stored = await getWorkerInfo(workerId)
        if (!accountIsCurrent())
          return null
        const cached = acceptStoredInfo(workerId, stored, false, readEpoch)
        if (cached)
          return cached
      }
    }
    if (opts?.force) {
      // A fetch that started before this call may have read the Worker before
      // the change that the user asks about, so its answer is no answer here.
      const earlier = processSession.pending.get(pendingKey)
      if (earlier)
        await earlier.catch(() => null)
    }
    if (!accountIsCurrent())
      return null
    const fetchStartEpoch = mutationEpochByWorker.get(workerId) ?? 0
    // `pending.run` lives at module scope; the body runs once even when
    // multiple stores call in parallel. The persisted write happens outside the
    // body after reconciling against any rename or removal that landed while
    // the RPC was in flight.
    const info = await processSession.pending.run(pendingKey, async () => {
      try {
        const resp = await workerSystem.getWorkerSystemInfo(workerId)
        if (!accountIsCurrent())
          return null
        const next: WorkerInfo = {
          name: resp.name,
          os: resp.os,
          arch: resp.arch,
          homeDir: resp.homeDir,
          version: resp.build?.version ?? '',
          commitHash: resp.build?.commitHash ?? '',
          commitTime: resp.build?.commitTime ?? '',
          branch: resp.build?.branch ?? '',
          buildTime: resp.build?.buildTime ?? '',
          sshHostsEnabled: resp.sshHostsEnabled,
          sshAvailable: resp.sshAvailable,
          sshManaged: resp.sshManaged,
          updatedAt: Date.now(),
        }
        return next
      }
      catch {
        return null
      }
    })
    if (!accountIsCurrent())
      return null
    if (!info)
      return null
    if ((removedEpochByWorker.get(workerId) ?? 0) > fetchStartEpoch)
      return null
    // If a live rename landed while `GetWorkerSystemInfo` was in flight, keep
    // the fresher renamed display name while applying the fresh non-name fields.
    const renamedAfterStart = (mutationEpochByWorker.get(workerId) ?? 0) > fetchStartEpoch
    const newerName = renamedAfterStart
      ? ownString(unwrap(namesByWorker), workerId)
      : undefined
    const effective: WorkerInfo = newerName
      ? { ...info, name: newerName }
      : info
    setWorkerInfo(workerId, effective)
    freshnessByWorker.set(workerId, effective.updatedAt)
    // `updatedAt` alone is not a change worth notifying about: a re-fetch that
    // confirms the same system info would otherwise re-run every reader of
    // this worker on the TTL cadence, for a stamp nothing displays.
    const existing = untrack(() => infoByWorker[workerId])
    batch(() => {
      if (!existing || !shallowEqualExcept(existing, effective, ['updatedAt']))
        setInfoByWorker(workerId, reconcile({ ...effective }))
      if (effective.name)
        recordCachedName(workerId, effective.name)
    })
    return effective
  }

  function applyIdentity(workerId: string, name: string): void {
    const trimmed = name.trim()
    if (!workerId || !trimmed)
      return
    // Always advance the mutation epoch and clear any prior removal mark so an
    // earlier in-flight `GetWorkerSystemInfo` RPC cannot overwrite an
    // authoritative `WorkerIdentityState` even when the cached name already matches.
    const myEpoch = bumpMutationEpoch(workerId)
    removedEpochByWorker.delete(workerId)
    const existing = untrack(() => snapshot(workerId))
    const currentCached = ownString(unwrap(namesByWorker), workerId)
    if (existing && existing.name === trimmed && currentCached === trimmed)
      return
    if (existing) {
      // Preserve `existing.updatedAt` and `freshnessByWorker` so identity updates
      // do not mask stale non-name fields (`version`, `os`, `sshHostsEnabled`)
      // from refreshing on the normal TTL cadence.
      const updated: WorkerInfo = { ...existing, name: trimmed }
      batch(() => {
        recordCachedName(workerId, trimmed)
        setInfoByWorker(workerId, reconcile({ ...updated }))
      })
      setWorkerInfo(workerId, updated)
      return
    }
    recordCachedName(workerId, trimmed)
    const accountGeneration = processSession.accountGeneration
    const account = storageAccountId()
    if (account === null)
      return
    const accountIsCurrent = () => accountGeneration === processSession.accountGeneration && account === storageAccountId()
    void getWorkerInfo(workerId)
      .then((stored) => {
        if (!stored || !accountIsCurrent())
          return
        if (mutationEpochByWorker.get(workerId) !== myEpoch)
          return
        if (stored.name === trimmed)
          return
        const updated: WorkerInfo = { ...stored, name: trimmed }
        setWorkerInfo(workerId, updated)
        if (!untrack(() => snapshot(workerId))) {
          freshnessByWorker.set(workerId, updated.updatedAt)
          setInfoByWorker(workerId, reconcile({ ...updated }))
        }
      })
      .catch(() => {})
  }

  function removeName(workerId: string): void {
    if (!workerId)
      return
    const epoch = bumpMutationEpoch(workerId)
    removedEpochByWorker.set(workerId, epoch)
    freshnessByWorker.delete(workerId)
    clearWorkerInfo(workerId)
    const hasName = ownString(unwrap(namesByWorker), workerId) !== undefined
    const hasInfo = Object.hasOwn(unwrap(infoByWorker), workerId)
    if (!hasName && !hasInfo)
      return
    batch(() => {
      if (hasInfo) {
        setInfoByWorker(produce((draft) => {
          delete draft[workerId]
        }))
      }
      if (hasName) {
        setNamesByWorker(produce((draft) => {
          delete draft[workerId]
        }))
      }
    })
    if (hasName)
      persistStringRecord(KEY_WORKER_NAMES, unwrap(namesByWorker))
  }

  function pruneNames(liveWorkerIds: ReadonlySet<string>): void {
    const rawNames = unwrap(namesByWorker)
    const rawInfo = unwrap(infoByWorker)
    const staleNameIds = Object.keys(rawNames).filter(id => !liveWorkerIds.has(id))
    const staleInfoIds = Object.keys(rawInfo).filter(id => !liveWorkerIds.has(id))
    if (staleNameIds.length === 0 && staleInfoIds.length === 0)
      return
    const allStale = new Set<string>([
      ...staleNameIds,
      ...staleInfoIds,
    ])
    for (const id of allStale) {
      const epoch = bumpMutationEpoch(id)
      removedEpochByWorker.set(id, epoch)
      freshnessByWorker.delete(id)
      clearWorkerInfo(id)
    }
    batch(() => {
      if (staleInfoIds.length > 0) {
        setInfoByWorker(produce((draft) => {
          for (const id of staleInfoIds)
            delete draft[id]
        }))
      }
      if (staleNameIds.length > 0) {
        setNamesByWorker(produce((draft) => {
          for (const id of staleNameIds)
            delete draft[id]
        }))
      }
    })
    if (staleNameIds.length > 0)
      persistStringRecord(KEY_WORKER_NAMES, unwrap(namesByWorker))
  }

  const store: WorkerInfoStore = {
    workerInfo,
    fetchWorkerInfo,
    getName(workerId: string): string {
      if (!isSafeRecordKey(workerId))
        return ''
      const pendingName = metaSync.pendingWorkerName(workerId)
      if (pendingName)
        return pendingName
      const infoRow = infoByWorker[workerId]
      const infoName = infoRow && typeof infoRow === 'object'
        ? infoRow.name
        : undefined
      if (infoName)
        return infoName
      const cachedName = reactiveString(namesByWorker, workerId)
      if (cachedName)
        return cachedName
      return store.workerInfo(workerId)?.name ?? ''
    },
    getHomeDir(workerId: string): string {
      return store.workerInfo(workerId)?.homeDir ?? ''
    },
    getOs(workerId: string): string | undefined {
      return store.workerInfo(workerId)?.os
    },
    applyIdentity,
    removeName,
    pruneNames,
  }

  return store
}

/**
 * Process-wide singleton: every production consumer (AppShell, dialog
 * contexts, tile renderer) reads through this instance so a fetch
 * initiated by one consumer warms the cache for every other.
 */
export const workerInfoStore: WorkerInfoStore = createWorkerInfoStore()
