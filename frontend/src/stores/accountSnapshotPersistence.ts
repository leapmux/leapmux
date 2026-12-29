import type { AsyncLocalKey, StorageAccount } from '~/lib/browserStorage'
import { createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import {
  flushStorageWrites,
  localStorageDrop,
  localStorageLoad,
  localStorageStore,
  onBeforeStorageFlush,
  onStorageAccountChange,
  storageAccountId,
} from '~/lib/browserStorage'

export interface AccountSnapshotPersistenceConfig<TSnapshot, TDecoded> {
  storageKey: AsyncLocalKey
  debounceMs: number
  onAccountEnd: (fn: () => void) => () => void
  generation: () => number
  /** Reactive read invoked inside `createEffect` to subscribe to persistable mutations. */
  track: () => void
  /** Whether the in-memory store currently holds any persistable data (called untracked). */
  hasLocalData: () => boolean
  serialize: () => TSnapshot
  deserialize: (raw: unknown) => TDecoded
  hydratePersisted: (decoded: TDecoded) => void
  clearAccount: () => void
  isEmptySnapshot: (snapshot: TSnapshot) => boolean
  isEmptyDecoded: (decoded: TDecoded) => boolean
}

/**
 * Shared reactive account-scoped IndexedDB persistence driver for stores that
 * serialize to one account-scoped key (draft tabs, closed tabs).
 *
 * Guarantees:
 * - Hydration ignores stale loads after account switches or `clearAccount()` bumps.
 * - Clean page loads skip redundant rewrites to IndexedDB when nothing changed in flight.
 * - Corrupt non-empty IndexedDB payloads that decode to empty are dropped rather than retained.
 * - Serialization runs inside the debounce timer or unload flush, not synchronously on every mutation.
 *
 * Returns whether the snapshot of the present account is loaded. It is also true after a
 * failed load, because nothing can replace the data in memory then.
 */
export function createAccountSnapshotPersistence<TSnapshot, TDecoded>(
  cfg: AccountSnapshotPersistenceConfig<TSnapshot, TDecoded>,
): () => boolean {
  const [hydrated, setHydrated] = createSignal<{ account: StorageAccount, generation: number } | null>(null)
  let disposed = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let lastPersistedEmpty = true
  let dirty = false
  let skipInitialEffect = false

  const cancelDebounce = () => {
    if (timer !== undefined) {
      clearTimeout(timer)
      timer = undefined
    }
  }

  const canWrite = (): boolean => {
    const h = hydrated()
    return h !== null && storageAccountId() === h.account && cfg.generation() === h.generation
  }

  const writeOrDrop = (snapshot: TSnapshot) => {
    dirty = false
    if (cfg.isEmptySnapshot(snapshot)) {
      lastPersistedEmpty = true
      void localStorageDrop(cfg.storageKey)
    }
    else {
      lastPersistedEmpty = false
      void localStorageStore(cfg.storageKey, snapshot)
    }
  }

  const queueFlush = () => {
    cancelDebounce()
    if (!canWrite() || !dirty)
      return
    const snapshot = untrack(cfg.serialize)
    if (cfg.isEmptySnapshot(snapshot) && lastPersistedEmpty) {
      dirty = false
      return
    }
    writeOrDrop(snapshot)
  }

  const flushNow = () => {
    queueFlush()
    void flushStorageWrites()
  }

  const loadForCurrentAccount = () => {
    cancelDebounce()
    setHydrated(null)
    lastPersistedEmpty = true
    dirty = false
    skipInitialEffect = false
    const account = storageAccountId()
    if (!account)
      return
    const generation = cfg.generation()
    void localStorageLoad<TSnapshot>(cfg.storageKey).then(
      (raw) => {
        if (disposed || storageAccountId() !== account || cfg.generation() !== generation)
          return
        const hadInFlightData = untrack(cfg.hasLocalData)
        if (raw !== null && raw !== undefined) {
          // Record that IndexedDB currently holds a value so an all-corrupt payload
          // that decodes to empty triggers `localStorageDrop` instead of lingering.
          lastPersistedEmpty = false
          const decoded = cfg.deserialize(raw)
          const emptyDecoded = cfg.isEmptyDecoded(decoded)
          cfg.hydratePersisted(decoded)
          if (!hadInFlightData && !emptyDecoded) {
            skipInitialEffect = true
            dirty = false
          }
          else {
            dirty = true
          }
        }
        else if (hadInFlightData) {
          dirty = true
        }
        setHydrated({ account, generation })
      },
      () => {
        if (disposed || storageAccountId() !== account || cfg.generation() !== generation)
          return
        if (untrack(cfg.hasLocalData))
          dirty = true
        setHydrated({ account, generation })
      },
    )
  }

  createEffect(() => {
    const h = hydrated()
    if (h === null || storageAccountId() !== h.account || cfg.generation() !== h.generation)
      return
    cfg.track()
    if (skipInitialEffect) {
      skipInitialEffect = false
      return
    }
    cancelDebounce()
    if (!untrack(cfg.hasLocalData) && lastPersistedEmpty) {
      dirty = false
      return
    }
    dirty = true
    timer = setTimeout(() => {
      timer = undefined
      if (!canWrite())
        return
      const snapshot = untrack(cfg.serialize)
      if (cfg.isEmptySnapshot(snapshot) && lastPersistedEmpty) {
        dirty = false
        return
      }
      writeOrDrop(snapshot)
    }, cfg.debounceMs)
  })

  const stopAccountEnd = cfg.onAccountEnd(() => {
    flushNow()
    setHydrated(null)
    dirty = false
    cfg.clearAccount()
  })

  const stopAccountChange = onStorageAccountChange(() => {
    cancelDebounce()
    setHydrated(null)
    dirty = false
    cfg.clearAccount()
    loadForCurrentAccount()
  })

  const stopUnloadFlush = onBeforeStorageFlush(queueFlush)

  loadForCurrentAccount()

  onCleanup(() => {
    disposed = true
    cancelDebounce()
    stopAccountEnd()
    stopAccountChange()
    stopUnloadFlush()
    cfg.clearAccount()
  })

  return () => {
    const h = hydrated()
    return h !== null && storageAccountId() === h.account && cfg.generation() === h.generation
  }
}
