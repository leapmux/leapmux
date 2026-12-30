import type { SyncLocalKey } from '~/lib/browserStorage'
import { createSignal, untrack } from 'solid-js'
import {
  hasStorageAccount,
  localStorageGet,
  localStorageSet,
  onStorageAccountChange,
  onStorageChanged,
  STORAGE_DEDUP_REFRESH_INTERVAL_MS,
  storedKeyFor,
} from '~/lib/browserStorage'

/**
 * How a value survives a reload, for {@link createAccountScopedSignal}.
 *
 * Omit it for state that must NOT outlive the page: the signal then keeps the
 * account scoping and the reset, and writes nothing.
 */
export interface AccountScopedPersistence<T> {
  /**
   * Logical `sync` IndexedDB key backing this signal. The signal reads and
   * writes this key directly and re-reads from the mirror whenever a peer tab
   * updates or evicts it so stale in-memory state cannot overwrite another
   * tab's changes.
   */
  storageKey: SyncLocalKey
  /** Decode the raw stored value (or `undefined` when absent) into `T`. */
  decode: (raw: unknown) => T
  /** Encode `T` for storage. Defaults to storing `value` directly. */
  encode?: (value: T) => unknown
}

export interface AccountScopedSignal<T> {
  /** The current value. Reactive. Seeds from storage on the first access. */
  get: () => T
  set: (next: T | ((prev: T) => T)) => void
  /** Drop the mirror and re-read. FOR TESTS ONLY. */
  reset: () => void
  /** Detach storage account and peer-tab change listeners. */
  dispose: () => void
}

/**
 * A module-scope signal that belongs to the signed-in account.
 *
 * Several sidebar modules need the same four things, and each hand-rolled copy
 * was a place to get one of them wrong:
 *
 *  - ONE signal for the whole app, because the value is one document under one
 *    key and several components read it at once. A per-component signal wrote
 *    the whole value back with no merge and erased what the others held.
 *  - A LAZY first read. The module is imported when the bundle loads, and
 *    `AuthContext` calls `setStorageAccount` only once the identity resolves;
 *    an account-scoped read before that throws.
 *  - Persistence ONLY on explicit mutations (`set`), never on read or account
 *    switch, so seeding an account never overwrites stored state or writes a
 *    default into an account that has no stored value.
 *  - A re-read when the account namespace moves or a peer tab commits to the
 *    backing key, because the mirror belongs to the account and tab state can
 *    change remotely.
 *  - A new expiration for the stored row while the signal is in use. The signal
 *    keeps its value in memory, so without this a page that stays open for
 *    weeks would let the row expire, and the next page would not have it.
 */
export function createAccountScopedSignal<T>(
  defaultValue: T,
  persist?: AccountScopedPersistence<T>,
): AccountScopedSignal<T> {
  let seeded = false
  /** When the signal last read the stored row. */
  let readAt = 0
  const [value, setValue] = createSignal<T>(defaultValue)

  function readFromStorage(): T {
    readAt = Date.now()
    return persist
      ? persist.decode(localStorageGet(persist.storageKey))
      : defaultValue
  }

  function ensureSeeded(): void {
    if (seeded || !hasStorageAccount())
      return
    seeded = true
    if (persist)
      setValue(() => readFromStorage())
  }

  /** A read of the row renews its expiration. This one takes no value from it. */
  function renewExpiration(): void {
    if (!persist || !hasStorageAccount() || Date.now() - readAt < STORAGE_DEDUP_REFRESH_INTERVAL_MS)
      return
    readAt = Date.now()
    localStorageGet(persist.storageKey)
  }

  // The namespace moved, so the mirror belongs to the account that left.
  //
  // It re-seeds EAGERLY rather than waiting for the next access. Writing the
  // default alone is a no-op whenever that default is a module-level constant:
  // Solid's default equality is `===`, so the write notifies nobody and every
  // computation already subscribed keeps the previous account's value. Reading
  // the incoming account here notifies whenever the two differ.
  //
  // `setStorageAccount` assigns the account before it notifies, so
  // `hasStorageAccount()` is already true inside this callback.
  const onAccountMoved = () => {
    seeded = false
    setValue(() => defaultValue)
    ensureSeeded()
  }

  const onPeerStorageChanged = (storedKeys: ReadonlySet<string> | null) => {
    if (!persist || !seeded || !hasStorageAccount())
      return
    const expected = storedKeyFor(persist.storageKey)
    if (expected === null)
      return
    if (storedKeys === null || storedKeys.has(expected))
      setValue(() => readFromStorage())
  }

  // Through NAMED functions, so `reset` can register them again and `dispose`
  // can detach them cleanly in tests.
  let unsubAccount = onStorageAccountChange(onAccountMoved)
  let unsubPeer = persist
    ? onStorageChanged(onPeerStorageChanged)
    : undefined

  return {
    get: () => {
      ensureSeeded()
      renewExpiration()
      return value()
    },
    set: (next) => {
      ensureSeeded()
      const prev = untrack(value)
      const candidate = typeof next === 'function'
        ? (next as (prev: T) => T)(prev)
        : next
      if (Object.is(candidate, prev))
        return
      // Persist BEFORE notifying Solid observers so synchronous effects read
      // the new stored value and any re-entrant `set()` writes in causal order.
      if (persist && hasStorageAccount()) {
        const encoded = persist.encode
          ? persist.encode(candidate)
          : candidate
        localStorageSet(persist.storageKey, encoded)
      }
      setValue(() => candidate)
    },
    reset: () => {
      seeded = false
      setValue(() => defaultValue)
      // `resetStorageAccountForTests` CLEARS every account listener, and the
      // suite runs it before each test -- so a module that subscribed at import
      // time is unsubscribed for the whole file, and its account-switch
      // behaviour disappears from every test with no failure to show for it.
      // Registering again here is what makes that behaviour reachable at all.
      // The listeners live in a Set keyed by reference, so this is a no-op in
      // production, where nothing calls `reset`.
      unsubAccount = onStorageAccountChange(onAccountMoved)
      if (persist)
        unsubPeer = onStorageChanged(onPeerStorageChanged)
    },
    dispose: () => {
      unsubAccount()
      unsubPeer?.()
    },
  }
}

export interface AccountScopedStringSet {
  /** Whether `id` is currently in the set. Reactive. */
  has: (id: string) => boolean
  /** Flip `id` in or out of the set. */
  toggle: (id: string) => void
  /** Add or remove every id in `ids`, leaving other entries untouched. */
  setMany: (ids: readonly string[], present: boolean) => void
  /** Drop the mirror and re-read. FOR TESTS ONLY. */
  reset: () => void
  /** Detach storage listeners. */
  dispose: () => void
}

const EMPTY_STRING_SET: ReadonlySet<string> = new Set()

/**
 * Account-scoped persisted string set backed by a `sync` IndexedDB key.
 *
 * Shared by sidebar tree expansion/collapse stores (`expandedWorkspaces`,
 * `collapsedWorkers`) so decoding, serialization, no-op batch guards, and
 * peer-tab sync stay in one place.
 */
export function createAccountScopedStringSet(storageKey: SyncLocalKey): AccountScopedStringSet {
  const signal = createAccountScopedSignal<ReadonlySet<string>>(EMPTY_STRING_SET, {
    storageKey,
    decode: raw => Array.isArray(raw)
      ? new Set(raw.filter((id): id is string => typeof id === 'string'))
      : EMPTY_STRING_SET,
    encode: current => [...current],
  })

  return {
    has: id => signal.get().has(id),
    toggle: (id) => {
      signal.set((prev) => {
        const next = new Set(prev)
        if (next.has(id))
          next.delete(id)
        else
          next.add(id)
        return next
      })
    },
    setMany: (ids, present) => {
      signal.set((prev) => {
        const next = new Set(prev)
        let changed = false
        for (const id of ids) {
          if (present === next.has(id))
            continue
          changed = true
          if (present)
            next.add(id)
          else
            next.delete(id)
        }
        return changed ? next : prev
      })
    },
    reset: () => signal.reset(),
    dispose: () => signal.dispose(),
  }
}
