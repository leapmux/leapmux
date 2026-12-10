import type { StorageBroadcast, StorageChange } from '~/lib/browserStorageDb'
import { IDBDatabase, IDBFactory, IDBObjectStore } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { activeTabKey, focusedTileKey, tileActiveTabsKey } from '~/components/shell/tabPersistenceKeys'
import {
  accountStorageKey,
  discardCorruptKeyPinMap,
  flushStorageWrites,
  hydrateStorageAccount,
  installStorageFlushListeners,
  KEY_BROWSER_PREFS,
  KEY_CHANNEL_RELAY_SEQ,
  KEY_KEY_PINS,
  KEY_KEY_PINS_REMOVAL_REVISION,
  KEY_TAB_MRU,
  KEY_WORKSPACE_MRU,
  KeyPinMissingReviewError,
  LOCAL_KEY_SPECS,
  localStorageGet,
  localStorageLoad,
  localStorageRemove,
  localStorageSet,
  localStorageStore,
  localStorageStoreMany,
  mirrorEntryForTests,
  onKeyPinsInvalidated,
  onStorageChanged,
  PREFIX_EDITOR_DRAFT,
  PREFIX_FILES_SHOW_HIDDEN,
  prepareStorageAccount,
  readKeyPinState,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  runCleanup,
  sessionStorageClearForTests,
  setStorageAccount,
  setStorageAccountForTests,
  STORAGE_HYDRATION_TIMEOUT_MS,
  storageAccountFor,
  storedKeyFor,
  TEST_HUB,
  updateKeyPinState,
} from '~/lib/browserStorage'
import { enqueueKvPut, enqueueKvTransform, KV_OPEN_TIMEOUT_MS, kvInstanceIdForTests, peekKvPending, readKvRow, readTrustRowForTests, updateKvTransaction, writeTrustRowForTests } from '~/lib/browserStorageDb'
import { IDB_NATIVE_SCHEMA_VERSION, IDB_TRUST_DATABASE_NAME } from '~/lib/idb'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/crdtBridge'
import { seedKeyPin, testKeyPinHex } from '~/test-support/keyPins'

// The IndexedDB half of the storage gateway: what the mirror loads, what the
// write queue commits, what a refused write reports, and what crosses to
// another tab.
//
// A file of its own rather than more cases in `browserStorage.test.ts`, which
// runs on fake timers for its TTL arithmetic. fake-indexeddb schedules its
// request callbacks on `setImmediate`, so a frozen clock leaves every read
// pending -- and these cases are exactly the ones that must reach a database.

const ACCOUNT = TEST_ACCOUNT
const OTHER_USER = 'otheraccount'
const OTHER = storageAccountFor(TEST_HUB, OTHER_USER)

function createHangingIdbFactory(): IDBFactory {
  return {
    open: () => Object.assign(new EventTarget(), {
      onblocked: null,
      onupgradeneeded: null,
      onsuccess: null,
      onerror: null,
      readyState: 'pending',
      source: null,
      transaction: null,
      error: null,
    }),
    deleteDatabase: () => Object.assign(new EventTarget(), {
      onblocked: null,
      onsuccess: null,
      onerror: null,
      readyState: 'pending',
    }),
  } as unknown as IDBFactory
}

// The worker segment is UNIQUE TO THIS FILE, and that is load-bearing rather
// than cosmetic. A BroadcastChannel bus is shared by every test file running in
// one process, so a sibling file writing the same key delivers a change
// notification here -- with a different `from`, so the echo check does not
// suppress it -- and the cross-tab cases below would count it as their own.
const WORKER = 'w-browserstoragedb'

/** A `sync`-tier key, so the mirror answers for it. */
const SYNC_KEY = `${PREFIX_FILES_SHOW_HIDDEN}${WORKER}:/repo` as const
/** A second `sync`-tier key for multi-key and concurrent-batch queue tests. */
const OTHER_SYNC_KEY = `${PREFIX_FILES_SHOW_HIDDEN}${WORKER}:/other` as const
/** An `async`-tier key, so nothing is mirrored and every read reaches the store. */
const ASYNC_KEY = `${PREFIX_EDITOR_DRAFT}${WORKER}-agent-1` as const
/**
 * A `sync`-tier key this file moves only to prove that a delivery already
 * happened. No case asserts on it: every recorder below filters it out, so a
 * barrier cannot change what a case observes.
 */
const SENTINEL_KEY = `${PREFIX_FILES_SHOW_HIDDEN}${WORKER}:/sentinel` as const

/** Distinct per barrier, so one cannot be mistaken for the one before it. */
let sentinelValue = 0

beforeEach(() => {
  vi.stubGlobal('indexedDB', new IDBFactory())
  resetBrowserStorageForTests()
  setStorageAccountForTests(TEST_USER_ID)
})

afterEach(() => {
  resetBrowserStorageForTests()
  vi.unstubAllGlobals()
})

function idbRequestResult<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
}

describe('hydrateStorageAccount', () => {
  it('loads the account\'s stored rows into the mirror', async () => {
    localStorageSet(SYNC_KEY, true)
    await flushStorageWrites()

    // A fresh page: the mirror is empty until the rows are read back.
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    expect(localStorageGet(SYNC_KEY)).toBe(true)
  })

  it('answers a mirrored read without touching the database', async () => {
    localStorageSet(SYNC_KEY, true)
    await flushStorageWrites()
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    // Take the database away entirely. A synchronous read is a Map lookup, so
    // it must not notice -- that is the whole reason the tier exists.
    vi.stubGlobal('indexedDB', undefined)
    expect(localStorageGet(SYNC_KEY)).toBe(true)
  })

  // The unbounded families are the reason the tier split exists: reading them
  // here would put every draft and row-height blob on the sign-in path.
  it('does not load an unmirrored key', async () => {
    localStorageStore(ASYNC_KEY, { content: 'draft', cursor: 0 })
    await flushStorageWrites()
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    // Still on disk, and still readable through the asynchronous accessor...
    expect(await localStorageLoad(ASYNC_KEY)).toEqual({ content: 'draft', cursor: 0 })
    // ...but it was not pulled into the mirror. With the database gone, a
    // mirrored key would still answer and this one cannot.
    vi.stubGlobal('indexedDB', undefined)
    expect(await localStorageLoad(ASYNC_KEY)).toBeUndefined()
  })

  it('leaves another account\'s rows on disk and out of the mirror', async () => {
    setStorageAccountForTests(OTHER_USER)
    localStorageSet(SYNC_KEY, true)
    await flushStorageWrites()

    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    expect(localStorageGet(SYNC_KEY)).toBeUndefined()
    expect(await readKvRow(accountStorageKey(OTHER, SYNC_KEY))).toBeDefined()
  })

  it('does not install a hydration a newer one superseded', async () => {
    setStorageAccountForTests(OTHER_USER)
    localStorageSet(SYNC_KEY, 'theirs')
    setStorageAccountForTests(TEST_USER_ID)
    localStorageSet(SYNC_KEY, 'mine')
    await flushStorageWrites()
    resetBrowserStorageForTests()

    // Both start; the OTHER account's finishes last. Installing it then would
    // put its rows under the incoming account's namespace.
    const stale = hydrateStorageAccount(OTHER)
    const winner = hydrateStorageAccount(ACCOUNT)
    await Promise.all([stale, winner])
    setStorageAccount(ACCOUNT)

    expect(localStorageGet(SYNC_KEY)).toBe('mine')
  })

  // `AuthContext.setUser` awaits this on EVERY call, and ten settings call sites
  // reach it through `refreshUser` for the account that is already signed in. A
  // re-read would rebuild the mirror from disk and discard whatever this tab has
  // written but not yet flushed -- and the next read-modify-write of the
  // preferences document would then merge onto the rolled-back copy.
  it('does not re-read the database for the account it already holds', async () => {
    localStorageSet(SYNC_KEY, 'first')
    await flushStorageWrites()
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    // A write this tab has NOT flushed. A re-read would replace it with the row
    // still on disk.
    localStorageSet(SYNC_KEY, 'not flushed yet')
    await hydrateStorageAccount(ACCOUNT)

    expect(localStorageGet(SYNC_KEY)).toBe('not flushed yet')
  })

  // The same window, reached from the other side: a write issued WHILE the
  // hydration read is in flight. `installMirror` replaces the whole map, so
  // without this the write reaches disk and vanishes from memory, and the two
  // disagree for the rest of the session.
  it('keeps a write issued while the hydration read was in flight', async () => {
    localStorageSet(SYNC_KEY, 'on disk')
    await flushStorageWrites()
    resetBrowserStorageForTests()

    const hydrating = hydrateStorageAccount(ACCOUNT)
    localStorageSet(SYNC_KEY, 'written during hydration')
    await hydrating
    setStorageAccount(ACCOUNT)

    expect(localStorageGet(SYNC_KEY)).toBe('written during hydration')
    await flushStorageWrites()
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toMatchObject({ v: 'written during hydration' })
  })

  it('preserves a brand-new sync key written mid-hydration whether still queued or already committed', async () => {
    // Still queued when prepared.commit() runs:
    resetBrowserStorageForTests()
    const pendingQueued = prepareStorageAccount(ACCOUNT)
    localStorageSet(SYNC_KEY, 'queued')
    const preparedQueued = await pendingQueued
    preparedQueued.commit()
    setStorageAccount(ACCOUNT)
    expect(localStorageGet(SYNC_KEY)).toBe('queued')
    await flushStorageWrites()

    // Already flushed and committed after rows were fetched, before prepared.commit():
    resetBrowserStorageForTests()
    const pendingCommitted = prepareStorageAccount(ACCOUNT)
    const preparedCommitted = await pendingCommitted
    localStorageSet(OTHER_SYNC_KEY, 'committed-mid-hydration')
    await flushStorageWrites()
    preparedCommitted.commit()
    setStorageAccount(ACCOUNT)
    expect(localStorageGet(OTHER_SYNC_KEY)).toBe('committed-mid-hydration')
  })

  it('replays a queued write absent from both fetched rows and syncHydration on commit', async () => {
    resetBrowserStorageForTests()
    const prepared = await prepareStorageAccount(ACCOUNT)
    // Enqueue directly into the write queue after rows were fetched so neither
    // fetched `rows` nor `syncHydration` holds this key; only `listKvPendingForMirror()` does.
    enqueueKvPut({
      k: accountStorageKey(ACCOUNT, KEY_WORKSPACE_MRU),
      v: ['ws-queued'],
      e: Date.now() + 60_000,
    }, { publish: true })
    prepared.commit()
    setStorageAccount(ACCOUNT)

    expect(localStorageGet(KEY_WORKSPACE_MRU)).toEqual(['ws-queued'])
    await flushStorageWrites()
  })

  it('does not resurrect a sync key removed mid-hydration before prepared.commit', async () => {
    localStorageSet(SYNC_KEY, 'on-disk')
    await flushStorageWrites()

    resetBrowserStorageForTests()
    const pending = prepareStorageAccount(ACCOUNT)
    const prepared = await pending
    // Remove after rows were fetched and flush so the delete leaves the write queue
    // before prepared.commit() runs — only syncHydration remembers the removal.
    localStorageRemove(SYNC_KEY)
    await flushStorageWrites()
    prepared.commit()
    setStorageAccount(ACCOUNT)

    expect(localStorageGet(SYNC_KEY)).toBeUndefined()
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toBeUndefined()
  })

  it('does not let a lower mid-hydration monotonic write overwrite a higher unexpired disk value', async () => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 50)
    await flushStorageWrites()

    resetBrowserStorageForTests()
    const pending = prepareStorageAccount(ACCOUNT)
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 10)
    const prepared = await pending
    prepared.commit()
    setStorageAccount(ACCOUNT)

    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(50)
  })

  it('preserves a mid-hydration monotonic reset-after-delete across queued and already-committed flushes', async () => {
    // Still queued when prepared.commit() runs:
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 999_999)
    await flushStorageWrites()

    resetBrowserStorageForTests()
    const preparedQueued = await prepareStorageAccount(ACCOUNT)
    localStorageRemove(KEY_CHANNEL_RELAY_SEQ)
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 1)
    preparedQueued.commit()
    setStorageAccount(ACCOUNT)
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(1)
    await flushStorageWrites()
    expect(await readKvRow(storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!)).toMatchObject({ v: 1 })

    // Already committed to disk after rows were fetched, before prepared.commit():
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 999_999)
    await flushStorageWrites()

    resetBrowserStorageForTests()
    const preparedCommitted = await prepareStorageAccount(ACCOUNT)
    localStorageRemove(KEY_CHANNEL_RELAY_SEQ)
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 1)
    await flushStorageWrites()
    preparedCommitted.commit()
    setStorageAccount(ACCOUNT)
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(1)
  })

  it('ignores NaN writes and broadcasts on a monotonic key', async () => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 50)
    await flushStorageWrites()

    localStorageSet(KEY_CHANNEL_RELAY_SEQ, Number.NaN)
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(50)
    await flushStorageWrites()
    expect(await readKvRow(storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!)).toMatchObject({ v: 50 })

    // Direct queue put with NaN must also be rejected by applyBatchOnTransaction.
    enqueueKvPut({
      k: storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!,
      v: Number.NaN,
      e: Date.now() + 60_000,
    }, { publish: false, monotonic: true })
    await flushStorageWrites()
    expect(await readKvRow(storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!)).toMatchObject({ v: 50 })
  })

  it('hydrates all sync exact keys and prefix families in a single readonly IndexedDB transaction', async () => {
    const wsId = 'ws-tx-count'
    localStorageSet(KEY_WORKSPACE_MRU, [wsId])
    localStorageSet(activeTabKey(wsId), '1:a1')
    localStorageSet(tileActiveTabsKey(wsId), JSON.stringify({ 'tile-1': '1:a1' }))
    localStorageSet(focusedTileKey(wsId), 'tile-1')
    await flushStorageWrites()

    // Install the spy before opening the connection (Dexie wraps `idbdb.transaction`
    // at open time), warm the connection on `OTHER`, then clear so we count only
    // `readSyncRows(ACCOUNT)`.
    resetBrowserStorageForTests()
    const txSpy = vi.spyOn(IDBDatabase.prototype, 'transaction')
    try {
      await hydrateStorageAccount(OTHER)
      txSpy.mockClear()

      await hydrateStorageAccount(ACCOUNT)
      setStorageAccount(ACCOUNT)
      expect(localStorageGet(KEY_WORKSPACE_MRU)).toEqual([wsId])
      expect(localStorageGet(activeTabKey(wsId))).toBe('1:a1')
      expect(localStorageGet(tileActiveTabsKey(wsId))).toBe(JSON.stringify({ 'tile-1': '1:a1' }))
      expect(localStorageGet(focusedTileKey(wsId))).toBe('tile-1')
      const readonlyTxs = txSpy.mock.calls.filter(call => call[1] === undefined || call[1] === 'readonly')
      expect(readonlyTxs).toHaveLength(1)
    }
    finally {
      txSpy.mockRestore()
    }
  })

  it('releases mid-hydration tracking and invalidates commit when prepared.cancel() is called', async () => {
    localStorageSet(SYNC_KEY, 'on-disk')
    await flushStorageWrites()

    resetBrowserStorageForTests()
    const prepared = await prepareStorageAccount(ACCOUNT)
    prepared.cancel()

    // A cancelled preparation cannot commit later and calling cancel() twice is a no-op.
    expect(prepared.commit()).toBe(false)
    prepared.cancel()
    expect(mirrorEntryForTests(accountStorageKey(ACCOUNT, SYNC_KEY))).toBeUndefined()
  })

  it('preserves a readMirror TTL refresh and does not delete the key on prepared.commit', async () => {
    const nowSpy = vi.spyOn(Date, 'now')
    try {
      const base = 1_700_000_000_000
      nowSpy.mockReturnValue(base)
      const deviceKey = storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!
      await updateKvTransaction(tx => tx.put({
        k: deviceKey,
        v: 42,
        e: base + 1_000,
      }))
      resetBrowserStorageForTests()
      await hydrateStorageAccount(ACCOUNT)
      setStorageAccount(ACCOUNT)

      // Snapshot captures the nearly-expired row before readMirror refreshes it.
      const prepared = await prepareStorageAccount(OTHER)
      expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(42)
      await flushStorageWrites()

      // Advance past the stale snapshot's expiration, then commit.
      nowSpy.mockReturnValue(base + 2_000)
      prepared.commit()
      setStorageAccount(OTHER)
      await flushStorageWrites()

      expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(42)
      expect(await readKvRow(deviceKey)).toMatchObject({ v: 42 })
    }
    finally {
      nowSpy.mockRestore()
    }
  })

  it('does not resurrect a device key deleted on expiry by readMirror during prepareStorageAccount', async () => {
    const nowSpy = vi.spyOn(Date, 'now')
    try {
      const base = 1_700_000_000_000
      nowSpy.mockReturnValue(base)
      const deviceKey = storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!
      await updateKvTransaction(tx => tx.put({
        k: deviceKey,
        v: 42,
        e: base + 1_000,
      }))
      resetBrowserStorageForTests()
      await hydrateStorageAccount(ACCOUNT)
      setStorageAccount(ACCOUNT)

      // Disk has a later expiration (e.g., refreshed by a peer with publish: false),
      // while this tab's mirror still holds e = base + 1_000.
      await updateKvTransaction(tx => tx.put({
        k: deviceKey,
        v: 42,
        e: base + 60_000,
      }))
      const prepared = await prepareStorageAccount(OTHER)

      // Local mirror expires; readMirror deletes from mirror and disk before commit.
      nowSpy.mockReturnValue(base + 2_000)
      expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBeUndefined()
      await flushStorageWrites()
      expect(await readKvRow(deviceKey)).toBeUndefined()

      prepared.commit()
      setStorageAccount(OTHER)

      expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBeUndefined()
    }
    finally {
      nowSpy.mockRestore()
    }
  })

  it('round-trips workspace MRU, tab MRU, and per-tile selection keys across a simulated restart with empty sessionStorage', async () => {
    const wsId = 'ws-restart'
    const tileActives = JSON.stringify({ 'tile-1': '1:a1', 'tile-2': '1:a2' })
    localStorageSet(KEY_WORKSPACE_MRU, [wsId, 'ws-prev'])
    localStorageSet(KEY_TAB_MRU, { a1: 1, a2: 2 })
    localStorageSet(activeTabKey(wsId), '1:a2')
    localStorageSet(tileActiveTabsKey(wsId), tileActives)
    localStorageSet(focusedTileKey(wsId), 'tile-2')
    await flushStorageWrites()

    sessionStorageClearForTests()
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    expect(sessionStorage.length).toBe(0)
    expect(localStorageGet(KEY_WORKSPACE_MRU)).toEqual([wsId, 'ws-prev'])
    expect(localStorageGet(KEY_TAB_MRU)).toEqual({ a1: 1, a2: 2 })
    expect(localStorageGet(activeTabKey(wsId))).toBe('1:a2')
    expect(localStorageGet(tileActiveTabsKey(wsId))).toBe(tileActives)
    expect(localStorageGet(focusedTileKey(wsId))).toBe('tile-2')
  })

  // Signing in must never fail on storage. A profile with no IndexedDB, or one
  // whose open fails, runs on defaults instead.
  it('resolves with an empty mirror when there is no database at all', async () => {
    resetBrowserStorageForTests()
    vi.stubGlobal('indexedDB', undefined)

    await expect(hydrateStorageAccount(ACCOUNT)).resolves.toBeUndefined()
    expect(() => setStorageAccount(ACCOUNT)).not.toThrow()
    expect(localStorageGet(SYNC_KEY)).toBeUndefined()
  })

  // A hydration is a read, and a read is where an expired value has always been
  // noticed and removed. Installing it instead would serve it synchronously for
  // the rest of the page's life, because nothing re-checks the mirror after this.
  it('neither installs nor keeps a row that expired before it was read', async () => {
    const stored = storedKeyFor(SYNC_KEY)!
    enqueueKvPut({ k: stored, v: 'stale', e: Date.now() - 1 }, { publish: false })
    await flushStorageWrites()

    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)

    // Checked BEFORE any read, so this is the hydration's own doing. A later
    // `localStorageGet` would refuse the value too, which is why asserting only
    // through the accessor would pass with this branch deleted.
    expect(mirrorEntryForTests(stored)).toBeUndefined()
    setStorageAccount(ACCOUNT)
    expect(localStorageGet(SYNC_KEY)).toBeUndefined()
    await flushStorageWrites()
    expect(await readKvRow(stored)).toBeUndefined()
  })

  // The `catch` inside `hydrateStorageAccount`, which no failing OPEN can reach:
  // every read below it answers empty rather than rejecting. What reaches it is
  // an environment where merely TOUCHING the global throws, which Firefox's
  // private windows did for years. A rejection here would land in
  // `AuthContext.setUser` and turn a storage fault into a failed sign-in.
  it('resolves with an empty mirror when reading the database throws', async () => {
    resetBrowserStorageForTests()
    const original = Object.getOwnPropertyDescriptor(globalThis, 'indexedDB')
    Object.defineProperty(globalThis, 'indexedDB', {
      configurable: true,
      get() {
        throw new Error('IndexedDB is disabled in this context')
      },
    })
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      await expect(hydrateStorageAccount(ACCOUNT)).resolves.toBeUndefined()
    }
    finally {
      warn.mockRestore()
      if (original)
        Object.defineProperty(globalThis, 'indexedDB', original)
      else
        Reflect.deleteProperty(globalThis, 'indexedDB')
    }

    expect(() => setStorageAccount(ACCOUNT)).not.toThrow()
    expect(localStorageGet(SYNC_KEY)).toBeUndefined()
  })

  // WebKit's IndexedDB can leave open() pending without firing success, error,
  // or blocked. Without a deadline, AuthContext.setUser awaits this forever and
  // wedges both BrowserSignIn (completing) and BootSplash (Restoring session).
  it('resolves with an empty mirror when opening the database hangs past its deadline', async () => {
    resetBrowserStorageForTests()
    vi.useFakeTimers()
    vi.stubGlobal('indexedDB', createHangingIdbFactory())

    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const pending = prepareStorageAccount(ACCOUNT)
      // openKv's own deadline (KV_OPEN_TIMEOUT_MS) settles before the outer
      // STORAGE_HYDRATION_TIMEOUT_MS watchdog.
      await vi.advanceTimersByTimeAsync(KV_OPEN_TIMEOUT_MS)
      const prepared = await pending
      expect(prepared.commit()).toBe(true)
      expect(() => setStorageAccount(ACCOUNT)).not.toThrow()
      expect(localStorageGet(SYNC_KEY)).toBeUndefined()
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }

    // Recovery after the transient hang clears: the timed-out open attempt was
    // evicted, so a later healthy hydration loads stored rows normally.
    vi.stubGlobal('indexedDB', new IDBFactory())
    setStorageAccountForTests(TEST_USER_ID)
    localStorageSet(SYNC_KEY, true)
    await flushStorageWrites()
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)
    expect(localStorageGet(SYNC_KEY)).toBe(true)
  })

  // Even after open() succeeds, a wedged IDB transaction must not hold the
  // sign-in / session-restore path open indefinitely.
  it('resolves with an empty mirror when a storage read transaction hangs past its deadline', async () => {
    // Open the database cleanly first while fake-indexeddb uses real timers.
    localStorageSet(SYNC_KEY, true)
    await flushStorageWrites()
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)

    resetBrowserStorageForTests()
    // Keep setImmediate real so fake-indexeddb completes open() normally and
    // reaches our hung transaction spies, while setTimeout drives the deadline.
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout'],
    })
    const getSpy = vi.spyOn(IDBObjectStore.prototype, 'get').mockImplementation(() => Object.assign(new EventTarget(), {
      onsuccess: null,
      onerror: null,
      readyState: 'pending',
      source: null,
      transaction: null,
      error: null,
    }) as unknown as IDBRequest<unknown>)
    const openCursorSpy = vi.spyOn(IDBObjectStore.prototype, 'openCursor').mockImplementation(() => Object.assign(new EventTarget(), {
      onsuccess: null,
      onerror: null,
      readyState: 'pending',
      source: null,
      transaction: null,
      error: null,
    }) as unknown as IDBRequest<IDBCursorWithValue | null>)
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const pending = prepareStorageAccount(ACCOUNT)
      await vi.advanceTimersByTimeAsync(STORAGE_HYDRATION_TIMEOUT_MS)
      const prepared = await pending
      expect(prepared.commit()).toBe(true)
      expect(() => setStorageAccount(ACCOUNT)).not.toThrow()
      expect(localStorageGet(SYNC_KEY)).toBeUndefined()
    }
    finally {
      getSpy.mockRestore()
      openCursorSpy.mockRestore()
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  // The invariant every synchronous reader rests on, checked at the one writer
  // rather than discovered at a random later read.
  it('is required before setStorageAccount', () => {
    resetBrowserStorageForTests()
    resetStorageAccountForTests()
    expect(() => setStorageAccount(ACCOUNT)).toThrow(/not hydrated/)
  })
})

// The tier is a COMPILE error before it is a runtime one, and `tsc --noEmit`
// runs in `bun run typecheck`, so a `@ts-expect-error` that stops erroring
// fails the build. That makes this block a real guard rather than a comment.
describe('the tier is enforced by the types', () => {
  it('refuses an asynchronous key to a synchronous accessor', () => {
    // @ts-expect-error `editor-draft:` is registered as access: 'async'.
    expect(() => localStorageGet(ASYNC_KEY)).toThrow(/localStorageLoad/)
    // @ts-expect-error same, for the writer.
    expect(() => localStorageSet(ASYNC_KEY, 'x')).toThrow(/localStorageLoad/)
  })

  it('refuses a synchronous key to an asynchronous accessor', async () => {
    // @ts-expect-error `files-show-hidden:` is registered as access: 'sync'.
    await expect(localStorageLoad(SYNC_KEY)).rejects.toThrow(/localStorageGet/)
    // @ts-expect-error same, for the writer.
    expect(() => localStorageStore(SYNC_KEY, 'x')).toThrow(/localStorageGet/)
  })

  it('refuses a name no table registers', () => {
    // @ts-expect-error nothing registers this name.
    expect(() => localStorageGet('not-a-registered-key')).toThrow(/Unknown localStorage key/)
  })
})

describe('the write queue', () => {
  it('reports a committed write as durable', async () => {
    const write = localStorageSet(SYNC_KEY, true)
    await expect(write.durable).resolves.toBe(true)
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toMatchObject({ v: true })
  })

  it('reports a write it cannot commit, and keeps the value readable', async () => {
    vi.stubGlobal('indexedDB', undefined)
    const write = localStorageSet(SYNC_KEY, true)
    await expect(write.durable).resolves.toBe(false)
    // Not rolled back: a refused write used to leave the caller's own copy
    // alone, and it still does.
    expect(localStorageGet(SYNC_KEY)).toBe(true)
  })

  // A burst inside one turn is one transaction. Three relay ids minted in a
  // tick must not be three commits.
  it('coalesces repeated writes to one key into a single row', async () => {
    localStorageSet(SYNC_KEY, 1)
    localStorageSet(SYNC_KEY, 2)
    const last = localStorageSet(SYNC_KEY, 3)
    await expect(last.durable).resolves.toBe(true)
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toMatchObject({ v: 3 })
  })

  it('settles every superseded write on the one commit that stored the later value', async () => {
    const first = localStorageSet(SYNC_KEY, 1)
    const second = localStorageSet(SYNC_KEY, 2)
    await expect(Promise.all([first.durable, second.durable])).resolves.toEqual([true, true])
  })

  it('commits a delete', async () => {
    localStorageSet(SYNC_KEY, true)
    await flushStorageWrites()
    localStorageRemove(SYNC_KEY)
    await flushStorageWrites()
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toBeUndefined()
  })

  // The relay marks are high-water marks, so a smaller one must never win the
  // row: the next reload would seed below the owner the live sidecar holds.
  it('refuses to let a smaller monotonic mark overwrite a larger one', async () => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 10)
    await flushStorageWrites()

    // A second tab's slower, smaller mark.
    const smaller = localStorageSet(KEY_CHANNEL_RELAY_SEQ, 4)
    await expect(smaller.durable).resolves.toBe(true)
    expect(await readKvRow('leapmux:channel-relay-seq')).toMatchObject({ v: 10 })
  })

  // The MIRROR obeys the same merge the transaction does. Asserting only the row
  // passed while `localStorageGet` answered 4 against a disk row of 10 -- and a
  // synchronous reader is what `persistedSeq` seeds its mark from, so the split
  // is the wedge itself: this session mints ids from a mark the disk has already
  // moved past.
  it('leaves the mirror at the larger mark when a smaller one is refused', async () => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 10)
    await flushStorageWrites()

    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 4)
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(10)
    await flushStorageWrites()
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(10)
    expect(await readKvRow('leapmux:channel-relay-seq')).toMatchObject({ v: 10 })
  })

  // The expiry refresh writes the SAME ROW `localStorageSet` writes, so it has to
  // carry the same merge policy. Without it an ordinary READ of a mark whose
  // mirror sits below disk writes the smaller value back and un-fences the relay.
  it('refreshes a monotonic mark without lowering the stored row', async () => {
    // A row whose expiration is far short of the registered year, so the next
    // read decides to refresh it.
    const stored = 'leapmux:channel-relay-seq'
    enqueueKvPut({ k: stored, v: 4, e: Date.now() + 60_000 }, { publish: false })
    await flushStorageWrites()

    // A fresh page reads that row into the mirror...
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(4)

    // ...and another tab then commits a LARGER mark, which this tab's mirror
    // does not hear about (no BroadcastChannel in this environment reaches it).
    enqueueKvPut({ k: stored, v: 10, e: Date.now() + 60_000 }, { publish: false })
    await flushStorageWrites()

    // The refresh this read issues must not carry the mirror's smaller value
    // back onto a row that has moved past it.
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(4)
    await flushStorageWrites()

    expect(await readKvRow(stored)).toMatchObject({ v: 10 })
  })

  // A stored value that is not a usable mark compares GREATER than every real
  // one, so no ordinary write could ever replace it and the sequence stayed
  // poisoned for the life of the profile. A delete is what releases it.
  it('lets a delete clear a monotonic row so a smaller mark can land', async () => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 10)
    await flushStorageWrites()

    localStorageRemove(KEY_CHANNEL_RELAY_SEQ)
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 1)
    await flushStorageWrites()

    expect(await readKvRow('leapmux:channel-relay-seq')).toMatchObject({ v: 1 })
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(1)
  })

  it.each([false, true])('keeps a reset through later sequence writes when the batch is split=%s', async (splitBatch) => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, Number.POSITIVE_INFINITY)
    await flushStorageWrites()

    const removed = localStorageRemove(KEY_CHANNEL_RELAY_SEQ)
    const first = localStorageSet(KEY_CHANNEL_RELAY_SEQ, 1)
    if (splitBatch)
      await Promise.resolve()
    const second = localStorageSet(KEY_CHANNEL_RELAY_SEQ, 2)
    const third = localStorageSet(KEY_CHANNEL_RELAY_SEQ, 3)
    await expect(Promise.all([
      removed.durable,
      first.durable,
      second.durable,
      third.durable,
    ])).resolves.toEqual([true, true, true, true])
    await flushStorageWrites()

    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(3)
    expect(await readKvRow('leapmux:channel-relay-seq')).toMatchObject({ v: 3 })
  })

  it('lets a larger monotonic mark through', async () => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 10)
    await flushStorageWrites()
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 11)
    await flushStorageWrites()
    expect(await readKvRow('leapmux:channel-relay-seq')).toMatchObject({ v: 11 })
  })

  // A read's own housekeeping must never discard a write the caller made while
  // that read was in flight. `enqueue` supersedes by key, so the refresh put or
  // the expiry delete REPLACES the caller's row -- and the appended settle still
  // reports it durable, so nothing anywhere says the value was dropped.
  it('does not let a read\'s expiry refresh discard a write issued during it', async () => {
    const stored = accountStorageKey(ACCOUNT, ASYNC_KEY)
    // Written with an expiration well short of the registered TTL, so the read
    // below decides to refresh it.
    enqueueKvPut({
      k: stored,
      v: { content: 'on disk', cursor: 0 },
      e: Date.now() + 60_000,
    }, { publish: false })
    await flushStorageWrites()

    const read = localStorageLoad<{ content: string }>(ASYNC_KEY)
    localStorageStore(ASYNC_KEY, { content: 'written during the read', cursor: 1 })
    await read
    await flushStorageWrites()

    expect(await readKvRow(stored)).toMatchObject({
      v: { content: 'written during the read', cursor: 1 },
    })
    expect(await localStorageLoad(ASYNC_KEY)).toEqual({ content: 'written during the read', cursor: 1 })
  })

  it('does not let a read\'s expiry delete discard a write issued during it', async () => {
    const stored = accountStorageKey(ACCOUNT, ASYNC_KEY)
    enqueueKvPut({
      k: stored,
      v: { content: 'expired', cursor: 0 },
      e: Date.now() - 1,
    }, { publish: false })
    await flushStorageWrites()

    const read = localStorageLoad(ASYNC_KEY)
    localStorageStore(ASYNC_KEY, { content: 'written during the read', cursor: 1 })
    // The read answers with the value the caller just wrote, which is the same
    // read-after-write rule the queued fast path follows -- not with the expired
    // row it happened to fetch.
    await expect(read).resolves.toEqual({ content: 'written during the read', cursor: 1 })
    await flushStorageWrites()

    // And the expiry delete this read would otherwise have issued did not take
    // the caller's write with it.
    expect(await readKvRow(stored)).toMatchObject({
      v: { content: 'written during the read', cursor: 1 },
    })
  })

  // `runFlush` swaps its batch out of `pending` before its first await, so an
  // abandoned flush's writes are reachable only through the in-flight handle. A
  // `durable` promise nobody settles never resolves and never rejects, so a
  // caller awaiting one hangs in whatever test runs next.
  it('settles the in-flight batch when the queue is reset underneath it', async () => {
    localStorageSet(SYNC_KEY, true)
    const write = localStorageSet(KEY_CHANNEL_RELAY_SEQ, 7)
    // Let `runFlush` take the batch, then pull the queue out from under it.
    await Promise.resolve()
    resetBrowserStorageForTests()

    await expect(write.durable).resolves.toBe(false)
  })

  // The THIRD side of that fact, and the one a read cannot reach on its own: a
  // batch `runFlush` already swapped out of `pending` is in neither the queue nor
  // the database until its transaction commits. `peekKvPending` consults it, which
  // is what lets the read answer without waiting for any commit.
  it('lets an unmirrored read see a write that is mid-flush', async () => {
    localStorageStore(ASYNC_KEY, { content: 'draining', cursor: 1 })
    // One microtask: `scheduleFlush` has run, so the batch is in flight and out
    // of `pending`, and its transaction has not committed.
    await Promise.resolve()
    expect(peekKvPending(accountStorageKey(ACCOUNT, ASYNC_KEY))).toBeDefined()

    expect(await localStorageLoad(ASYNC_KEY)).toEqual({ content: 'draining', cursor: 1 })
  })

  // The asynchronous tier has no mirror, so a read issued after a write has to
  // find it either in the queue or on disk. Both sides are the same fact.
  it('lets an unmirrored read see a write that has not flushed', async () => {
    localStorageStore(ASYNC_KEY, { content: 'unflushed', cursor: 1 })
    expect(await localStorageLoad(ASYNC_KEY)).toEqual({ content: 'unflushed', cursor: 1 })
  })

  it('lets an unmirrored read see a write that has flushed', async () => {
    localStorageStore(ASYNC_KEY, { content: 'flushed', cursor: 1 })
    await flushStorageWrites()
    expect(await localStorageLoad(ASYNC_KEY)).toEqual({ content: 'flushed', cursor: 1 })
  })

  // The unmirrored tier has no `readMirror` to notice an expiration for it, so
  // the read is where an expired row is both refused and removed. Without the
  // removal a draft nobody can read would occupy the quota until the hourly
  // sweep came round.
  it('refuses an expired unmirrored row and deletes it', async () => {
    const stored = storedKeyFor(ASYNC_KEY)!
    enqueueKvPut({
      k: stored,
      v: { content: 'stale' },
      e: Date.now() - 1,
    }, { publish: false })
    await flushStorageWrites()
    expect(await readKvRow(stored)).toBeDefined()

    expect(await localStorageLoad(ASYNC_KEY)).toBeUndefined()
    await flushStorageWrites()
    expect(await readKvRow(stored)).toBeUndefined()
  })

  // A value read out of the queue is the object the queue is about to write, so
  // handing out the reference would let a read-modify-write mutate it underneath
  // the flush -- which is exactly what a list-shaped value does.
  it('does not hand out a reference into the pending write', async () => {
    localStorageStore(ASYNC_KEY, { content: 'original', cursor: 0 })
    const read = await localStorageLoad<{ content: string }>(ASYNC_KEY)
    read!.content = 'mutated by the caller'
    await flushStorageWrites()
    expect(await localStorageLoad(ASYNC_KEY)).toEqual({ content: 'original', cursor: 0 })
  })

  // A value read out of a Solid store carries proxies, which structured clone
  // refuses. It is ordinary data, not a mistake, so it must still store.
  it('stores a value structured clone refuses', async () => {
    const proxied = new Proxy({
      nested: { count: 1 },
    }, {})
    localStorageSet(SYNC_KEY, proxied)
    await flushStorageWrites()
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toMatchObject({
      v: {
        nested: { count: 1 },
      },
    })
  })

  it('starts a native transaction synchronously on flushStorageWrites when the database is already open', async () => {
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    const putSpy = vi.spyOn(IDBObjectStore.prototype, 'put')
    try {
      localStorageSet(SYNC_KEY, 'fast-reload')
      const flushing = flushStorageWrites()
      expect(putSpy.mock.calls.length).toBeGreaterThanOrEqual(1)
      await flushing
    }
    finally {
      putSpy.mockRestore()
    }

    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)
    expect(localStorageGet(SYNC_KEY)).toBe('fast-reload')
  })

  it('dispatches a second batch synchronously during flushStorageWrites while an earlier native batch is in flight', async () => {
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    localStorageSet(SYNC_KEY, 'first')
    // Let scheduleFlush's microtask open Batch 1's native IDBTransaction while
    // fake-indexeddb's setImmediate completion is still pending.
    await Promise.resolve()

    const putSpy = vi.spyOn(IDBObjectStore.prototype, 'put')
    try {
      localStorageSet(OTHER_SYNC_KEY, 'second')
      const flushing = flushStorageWrites()
      expect(putSpy.mock.calls.length).toBeGreaterThanOrEqual(1)
      await flushing
    }
    finally {
      putSpy.mockRestore()
    }

    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toMatchObject({ v: 'first' })
    expect(await readKvRow(storedKeyFor(OTHER_SYNC_KEY)!)).toMatchObject({ v: 'second' })
  })

  it('preserves FIFO order when a flush arrives while an earlier batch is awaiting cold open', async () => {
    resetBrowserStorageForTests()
    setStorageAccountForTests(TEST_USER_ID)

    localStorageSet(SYNC_KEY, 'first')
    await Promise.resolve()
    localStorageSet(SYNC_KEY, 'second')
    await flushStorageWrites()

    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toMatchObject({ v: 'second' })
  })

  it('does not dispatch a hot flush ahead of an earlier batch suspended in openKv when peek is already non-null', async () => {
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    const originalTx = IDBDatabase.prototype.transaction
    let txCalls = 0
    const txSpy = vi.spyOn(IDBDatabase.prototype, 'transaction').mockImplementation(function (this: IDBDatabase, ...args) {
      txCalls++
      if (txCalls === 1)
        throw new Error('simulated transient transaction open failure')
      return originalTx.apply(this, args)
    })
    const putSpy = vi.spyOn(IDBObjectStore.prototype, 'put')
    try {
      // Batch 1 enters the cold-open fallback (`awaitingOpen === 1`) even though
      // `connection.peek()` is already non-null.
      localStorageSet(SYNC_KEY, 'first')
      await Promise.resolve()

      localStorageSet(SYNC_KEY, 'second')
      const flushing = flushStorageWrites()
      // Because `awaitingOpen > 0`, Batch 2 must NOT open a native transaction
      // synchronously ahead of Batch 1.
      expect(putSpy).not.toHaveBeenCalled()
      await flushing
    }
    finally {
      putSpy.mockRestore()
      txSpy.mockRestore()
    }

    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toMatchObject({ v: 'second' })
  })

  it('aborts the native transaction atomically on a synchronous put throw and falls back if opening the transaction throws', async () => {
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    const originalPut = IDBObjectStore.prototype.put
    let putCalls = 0
    const putSpy = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(function (this: IDBObjectStore, ...args) {
      putCalls++
      if (putCalls === 2)
        throw new Error('boom')
      return originalPut.apply(this, args)
    })
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const w1 = localStorageSet(SYNC_KEY, 'should-rollback')
      const w2 = localStorageSet(OTHER_SYNC_KEY, 'throws')
      await flushStorageWrites()
      await expect(Promise.all([w1.durable, w2.durable])).resolves.toEqual([false, false])
      expect(warn).toHaveBeenCalled()
    }
    finally {
      putSpy.mockRestore()
      warn.mockRestore()
    }
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toBeUndefined()
    expect(await readKvRow(storedKeyFor(OTHER_SYNC_KEY)!)).toBeUndefined()

    // Fallback when db.backendDB().transaction() throws synchronously on the hot path.
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    const originalTx = IDBDatabase.prototype.transaction
    let threwOnce = false
    const txSpy = vi.spyOn(IDBDatabase.prototype, 'transaction').mockImplementation(function (this: IDBDatabase, ...args) {
      if (!threwOnce) {
        threwOnce = true
        throw new Error('transient transaction open error')
      }
      return originalTx.apply(this, args)
    })
    try {
      const write = localStorageSet(SYNC_KEY, 'fallback-ok')
      await flushStorageWrites()
      await expect(write.durable).resolves.toBe(true)
    }
    finally {
      txSpy.mockRestore()
    }
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toMatchObject({ v: 'fallback-ok' })
  })

  it('aborts the whole transaction when a transform reducer throws inside req.onsuccess', async () => {
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const siblingWrite = localStorageSet(SYNC_KEY, 'should-roll-back')
      const badTransform = enqueueKvTransform(
        storedKeyFor(OTHER_SYNC_KEY)!,
        () => {
          throw new Error('reducer boom')
        },
        { publish: true },
        () => {},
      )
      await flushStorageWrites()
      await expect(siblingWrite.durable).resolves.toBe(false)
      await expect(badTransform.durable).resolves.toBe(false)
      expect(warn).toHaveBeenCalled()
    }
    finally {
      warn.mockRestore()
    }
    expect(await readKvRow(storedKeyFor(SYNC_KEY)!)).toBeUndefined()
    expect(await readKvRow(storedKeyFor(OTHER_SYNC_KEY)!)).toBeUndefined()
  })

  it('settles concurrent hot batches strictly in FIFO order even when a later batch fails first', async () => {
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    const order: string[] = []
    const key = storedKeyFor(KEY_BROWSER_PREFS)!
    const origPut = IDBObjectStore.prototype.put
    let failSecondBatch = false
    const putSpy = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(function (this: IDBObjectStore, value, ...rest) {
      if (failSecondBatch && (value as { k?: string })?.k === storedKeyFor(OTHER_SYNC_KEY))
        throw new Error('sync batch2 failure')
      return origPut.call(this, value, ...rest)
    })
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      // Batch 1: slow transform (reads then writes on IDBObjectStore).
      const b1 = enqueueKvTransform(
        key,
        row => ({
          k: key,
          v: { step: 1, prev: row?.v ?? null },
          e: Date.now() + 60_000,
        }),
        { publish: false },
        (result) => {
          order.push(result ? 'b1-ok' : 'b1-fail')
        },
      )
      // Start Batch 1 immediately on the warm DB.
      const p1 = flushStorageWrites()

      // Batch 2: transform + sibling write that throws synchronously in applyBatchOnTransaction.
      failSecondBatch = true
      const b2 = enqueueKvTransform(
        key,
        row => ({
          k: key,
          v: { step: 2, prev: row?.v ?? null },
          e: Date.now() + 60_000,
        }),
        { publish: false },
        (result) => {
          order.push(result ? 'b2-ok' : 'b2-fail')
        },
      )
      const b2Sibling = localStorageSet(OTHER_SYNC_KEY, 'boom')
      const p2 = flushStorageWrites()

      await Promise.all([p1, p2])
      await expect(b1.durable).resolves.toBe(true)
      await expect(b2.durable).resolves.toBe(false)
      await expect(b2Sibling.durable).resolves.toBe(false)
      expect(order).toEqual(['b1-ok', 'b2-fail'])
    }
    finally {
      putSpy.mockRestore()
      warn.mockRestore()
    }
  })

  it('still settles remaining ops durable promises when a settleRow callback throws', async () => {
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const throwingOp = enqueueKvTransform(
        storedKeyFor(KEY_BROWSER_PREFS)!,
        () => {
          throw new Error('bad reducer')
        },
        { publish: false },
        (_result, applyBatch) => {
          applyBatch(undefined)
        },
      )
      const sibling = localStorageSet(SYNC_KEY, 'alongside')
      await flushStorageWrites()
      await expect(throwingOp.durable).resolves.toBe(false)
      await expect(sibling.durable).resolves.toBe(false)
    }
    finally {
      warn.mockRestore()
    }
  })

  it('flushes synchronously on visibilitychange hidden via installStorageFlushListeners and stops after cleanup', async () => {
    resetBrowserStorageForTests()
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)

    const stop = installStorageFlushListeners()
    const putSpy = vi.spyOn(IDBObjectStore.prototype, 'put')
    let visibility: DocumentVisibilityState = 'visible'
    const visSpy = vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
    try {
      localStorageSet(SYNC_KEY, 'v-visible')
      document.dispatchEvent(new Event('visibilitychange'))
      expect(putSpy.mock.calls.length).toBe(0)

      visibility = 'hidden'
      document.dispatchEvent(new Event('visibilitychange'))
      expect(putSpy.mock.calls.length).toBeGreaterThanOrEqual(1)
      await flushStorageWrites()

      putSpy.mockClear()
      stop()

      localStorageSet(SYNC_KEY, 'v-after-stop')
      document.dispatchEvent(new Event('visibilitychange'))
      expect(putSpy.mock.calls.length).toBe(0)
      await flushStorageWrites()
    }
    finally {
      stop()
      visSpy.mockRestore()
      putSpy.mockRestore()
    }
  })
})

describe('cross-tab changes', () => {
  /**
   * Wait until `ready` answers true, and fail the case if it never does.
   *
   * A FIXED WAIT IS NOT A BARRIER, which is the whole reason this exists. jsdom
   * implements no BroadcastChannel, so the class is Node's: a message crosses a
   * MessagePort and is dispatched on the event loop's message phase, while
   * `setTimeout` here is jsdom's window timer. Nothing orders those two. An idle
   * machine delivers first every time, so a `setTimeout(0)` looks like a barrier
   * and is not one -- the macOS and linux-arm64 CI runners each failed one
   * arrival case that passes locally on every run.
   */
  async function until(what: string, ready: () => boolean): Promise<void> {
    for (let i = 0; i < 400 && !ready(); i++)
      await new Promise(resolve => setTimeout(resolve, 5))
    if (!ready())
      throw new Error(`timed out waiting for ${what}`)
  }

  /**
   * Record what THIS module instance publishes, and supply the barrier for it.
   *
   * The channel name is a module constant and a BroadcastChannel bus is shared
   * by every test FILE in one process, so a sibling file's sweep publishes onto
   * the same channel while this one listens -- for the same keys, since both
   * files exercise the same registry. Matching the sender is what keeps these
   * cases about this tab's own writes instead of about who runs beside them.
   *
   * `drain` writes the sentinel key and returns once THIS channel received the
   * publish it caused. That publish leaves the same sender and arrives at the
   * same receiver as every publish under test, and one queue delivers in post
   * order -- so anything published before the sentinel already arrived. It is
   * the only way to state "and nothing else was published", because no length
   * of wait can prove that a message will never come.
   */
  function recordPublished(): { seen: StorageBroadcast[], drain: () => Promise<void>, stop: () => void } {
    const mine = kvInstanceIdForTests()
    const sentinel = storedKeyFor(SENTINEL_KEY)!
    const seen: StorageBroadcast[] = []
    let barriers = 0
    const channel = new BroadcastChannel('leapmux:browser-storage')
    channel.onmessage = (event: MessageEvent<StorageBroadcast>) => {
      if (event.data.from !== mine)
        return
      if (event.data.changes?.some(change => change.k === sentinel))
        barriers++
      else
        seen.push(event.data)
    }
    return {
      seen,
      drain: async () => {
        const mark = barriers
        localStorageSet(SENTINEL_KEY, ++sentinelValue)
        await flushStorageWrites()
        await until('this tab\'s own publish', () => barriers > mark)
      },
      stop: () => channel.close(),
    }
  }

  /**
   * Record the change notifications that name one of `keys`.
   *
   * Same isolation problem as {@link recordPublished}, reached from the
   * receiving side: this module's own `onKvBroadcast` handler answers a sibling
   * file's publish too. A `null` set means "the whole store changed" and is
   * always kept, because every entry has to answer for it.
   */
  function recordHeard(...keys: readonly string[]): { heard: Array<ReadonlySet<string> | null>, stop: () => void } {
    const wanted = new Set(keys)
    const heard: Array<ReadonlySet<string> | null> = []
    const stop = onStorageChanged((notified) => {
      if (notified === null) {
        heard.push(null)
        return
      }
      const mine = new Set([...notified].filter(key => wanted.has(key)))
      if (mine.size > 0)
        heard.push(mine)
    })
    return { heard, stop }
  }

  /**
   * Deliver `changes` as a peer tab would, and return once the module has them.
   *
   * THE WAIT IS A SENTINEL, NOT A TIMER. A second announcement follows on the
   * SAME channel, identifying the sentinel key, and this returns once the module
   * applied that one. One channel delivers to one receiver in post order, so
   * the sentinel's arrival proves the announcement under test arrived first --
   * including where the module must IGNORE that announcement, which no
   * observable effect of its own could ever prove.
   */
  async function announce(changes: readonly StorageChange[] | null, from = 'another-tab'): Promise<void> {
    const value = ++sentinelValue
    const channel = new BroadcastChannel('leapmux:browser-storage')
    channel.postMessage({ from, changes })
    channel.postMessage({
      from,
      changes: [
        {
          k: storedKeyFor(SENTINEL_KEY)!,
          v: value,
          e: Date.now() + 60_000,
        },
      ],
    })
    await until('the peer tab\'s announcement', () => mirrorEntryForTests(storedKeyFor(SENTINEL_KEY)!)?.v === value)
    channel.close()
  }

  it('publishes a committed write to the other tabs', async () => {
    const { seen, drain, stop } = recordPublished()

    localStorageSet(SYNC_KEY, true)
    await flushStorageWrites()
    await drain()
    stop()

    // The VALUE travels, unwrapped. A receiver installs it without re-reading,
    // which is why the publish happens after the transaction commits.
    expect(seen).toEqual([
      {
        from: expect.any(String),
        changes: [
          {
            k: storedKeyFor(SYNC_KEY),
            v: true,
            e: expect.any(Number),
          },
        ],
      },
    ])
  })

  it('does not publish an unmirrored write', async () => {
    const { seen, drain, stop } = recordPublished()

    // No other tab holds a copy of a draft, and publishing one would put the
    // user's prose on a channel every tab receives.
    localStorageStore(ASYNC_KEY, { content: 'private', cursor: 0 })
    await flushStorageWrites()
    await drain()
    stop()

    expect(seen).toEqual([])
  })

  it('applies another tab\'s change to the mirror and notifies', async () => {
    const stored = storedKeyFor(SYNC_KEY)!
    const { heard, stop } = recordHeard(stored)
    await announce([
      { k: stored, v: 'from the other tab', e: Date.now() + 60_000 },
    ])
    stop()

    expect(localStorageGet(SYNC_KEY)).toBe('from the other tab')
    expect(heard).toEqual([
      new Set([stored]),
    ])
  })

  it('applies another tab\'s removal', async () => {
    localStorageSet(SYNC_KEY, true)
    await flushStorageWrites()
    const stored = storedKeyFor(SYNC_KEY)!

    await announce([
      { k: stored, removed: true },
    ])

    expect(localStorageGet(SYNC_KEY)).toBeUndefined()
  })

  it('ignores its own echo', async () => {
    const { heard, stop } = recordHeard(storedKeyFor(SYNC_KEY)!)
    const published = recordPublished()

    localStorageSet(SYNC_KEY, 'mine')
    await flushStorageWrites()
    // The barrier proves the write REACHED the channel, so the case cannot pass
    // because nothing was ever published for the sender check to suppress.
    await published.drain()
    published.stop()
    stop()

    // Without the sender check the two tabs would notify each other forever.
    expect(heard).toEqual([])
  })

  it('ignores a change identifying another account\'s key', async () => {
    const { heard, stop } = recordHeard(accountStorageKey(OTHER, KEY_BROWSER_PREFS))

    await announce([
      {
        k: accountStorageKey(OTHER, KEY_BROWSER_PREFS),
        v: { diffView: 'split' },
        e: Date.now() + 60_000,
      },
    ])
    stop()

    expect(heard).toEqual([])
  })

  it('reconciles a deletion that arrives after the next account snapshot was read', async () => {
    const stored = accountStorageKey(OTHER, KEY_BROWSER_PREFS)
    await updateKvTransaction(tx => tx.put({
      k: stored,
      v: { terminalFontSize: 16.75 },
      e: Date.now() + 365 * 24 * 60 * 60_000,
    }))
    const prepared = await prepareStorageAccount(OTHER)
    await updateKvTransaction(tx => tx.delete(stored))
    await announce([
      { k: stored, invalidate: true },
    ])

    expect(prepared.commit()).toBe(true)
    setStorageAccount(OTHER)
    await until('the current preferences row', () => localStorageGet(KEY_BROWSER_PREFS) === undefined)
  })

  it('preserves a preference when a peer reread fails and clears it after a confirmed deletion', async () => {
    const key = storedKeyFor(KEY_BROWSER_PREFS)!
    localStorageSet(KEY_BROWSER_PREFS, { terminalFontSize: 16.75 })
    await flushStorageWrites()
    const get = vi.spyOn(IDBObjectStore.prototype, 'get').mockImplementationOnce(() => {
      throw new DOMException('Could not read preferences', 'UnknownError')
    })
    try {
      await announce([
        { k: key, invalidate: true },
      ])
      await until('the attempted preference reread', () => get.mock.calls.length > 0)
      // The read error is delivered to the mirror before the next IndexedDB
      // request completes. The existing value must survive that attempt.
      expect(await readKvRow(key)).toBeDefined()
      expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({ terminalFontSize: 16.75 })
    }
    finally {
      get.mockRestore()
    }

    await updateKvTransaction(tx => tx.delete(key))
    await announce([
      { k: key, invalidate: true },
    ])
    await until('the committed deletion', () => localStorageGet(KEY_BROWSER_PREFS) === undefined)
  })

  it('settles preference writes and notifies peers when a local listener throws', async () => {
    setStorageAccountForTests('preference-listener')
    const key = storedKeyFor(KEY_BROWSER_PREFS)!
    const fail = onStorageChanged((keys) => {
      if (keys?.has(key))
        throw new Error('Preference listener failed')
    })
    const heard = recordHeard(key)
    const published = recordPublished()
    try {
      const preference = localStorageSet(KEY_BROWSER_PREFS, { terminalFontSize: 16.75 })
      const independent = localStorageSet(SYNC_KEY, 'also committed')
      await expect(Promise.all([preference.durable, independent.durable])).resolves.toEqual([true, true])
      await published.drain()
      expect(heard.heard).toContainEqual(new Set([key]))
      expect(published.seen.flatMap(event => event.changes ?? [])).toContainEqual({ k: key, invalidate: true })
    }
    finally {
      published.stop()
      heard.stop()
      fail()
    }
  })

  it('ignores a change identifying an unmirrored or unregistered key', async () => {
    const { heard, stop } = recordHeard(accountStorageKey(ACCOUNT, ASYNC_KEY), 'leapmux:not-a-registered-key')

    await announce([
      {
        k: accountStorageKey(ACCOUNT, ASYNC_KEY),
        v: 'draft',
        e: Date.now() + 60_000,
      },
      { k: 'leapmux:not-a-registered-key', v: 1, e: Date.now() + 60_000 },
    ])
    stop()

    expect(heard).toEqual([])
  })

  it('does not let a peer broadcast clobber a pending local write or lower a monotonic key', async () => {
    // Pending local write wins while IndexedDB open is stalled:
    resetBrowserStorageForTests()
    vi.stubGlobal('indexedDB', createHangingIdbFactory())
    setStorageAccountForTests(TEST_USER_ID)
    localStorageSet(SYNC_KEY, 'local')
    expect(peekKvPending(storedKeyFor(SYNC_KEY)!)).toBeDefined()

    await announce([
      {
        k: storedKeyFor(SYNC_KEY)!,
        v: 'peer-older',
        e: Date.now() + 60_000,
      },
    ])
    expect(localStorageGet(SYNC_KEY)).toBe('local')

    // Lower monotonic broadcast must not lower an existing higher numeric mirror value:
    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    setStorageAccountForTests(TEST_USER_ID)
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 20)
    await flushStorageWrites()

    await announce([
      {
        k: storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!,
        v: 5,
        e: Date.now() + 60_000,
      },
    ])
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(20)

    // NaN broadcast must also be rejected for monotonic keys:
    await announce([
      {
        k: storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!,
        v: Number.NaN,
        e: Date.now() + 60_000,
      },
    ])
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(20)
  })

  it('preserves device-scoped and incoming-account peer broadcasts arriving during prepareStorageAccount', async () => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, 10)
    localStorageSet(KEY_WORKSPACE_MRU, ['ws-old'])
    await flushStorageWrites()

    resetBrowserStorageForTests()
    const prepared = await prepareStorageAccount(ACCOUNT)
    // Peer updates arrive after rows were fetched, before prepared.commit().
    // Use a probe channel on the same bus to wait for broadcast delivery since
    // `mirroredAccount` is still null until `commit()`.
    let delivered = false
    const probe = new BroadcastChannel('leapmux:browser-storage')
    probe.onmessage = (event: MessageEvent<StorageBroadcast>) => {
      if (event.data?.from === 'mid-hydration-probe')
        delivered = true
    }
    const sender = new BroadcastChannel('leapmux:browser-storage')
    try {
      sender.postMessage({
        from: 'another-tab',
        changes: [
          {
            k: storedKeyFor(KEY_CHANNEL_RELAY_SEQ)!,
            v: 15,
            e: Date.now() + 60_000,
          },
          {
            k: accountStorageKey(ACCOUNT, KEY_WORKSPACE_MRU),
            v: ['ws-new'],
            e: Date.now() + 60_000,
          },
        ],
      })
      sender.postMessage({ from: 'mid-hydration-probe', changes: [] })
      await until('mid-hydration peer broadcast delivery', () => delivered)
    }
    finally {
      probe.close()
      sender.close()
    }
    prepared.commit()
    setStorageAccount(ACCOUNT)

    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(15)
    expect(localStorageGet(KEY_WORKSPACE_MRU)).toEqual(['ws-new'])
  })

  it('allows a peer non-monotonic reset-after-delete broadcast to replace a corrupt high monotonic mirror value', async () => {
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, Number.POSITIVE_INFINITY)
    await flushStorageWrites()
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(Number.POSITIVE_INFINITY)

    // Simulate a peer tab resetting via localStorageRemove + localStorageSet(1)
    // in one coalesced batch (which publishes replace: true).
    const { seen, drain, stop } = recordPublished()
    try {
      localStorageRemove(KEY_CHANNEL_RELAY_SEQ)
      localStorageSet(KEY_CHANNEL_RELAY_SEQ, 1)
      await flushStorageWrites()
      await drain()
    }
    finally {
      stop()
    }
    const resetMsg = seen.find(msg => msg.changes?.some(c => c.k === storedKeyFor(KEY_CHANNEL_RELAY_SEQ)))
    expect(resetMsg?.changes).toBeDefined()

    // Now seed Tab A with corrupt Infinity and replay Tab B's published change.
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, Number.POSITIVE_INFINITY)
    await flushStorageWrites()
    await announce(resetMsg!.changes!)
    expect(localStorageGet(KEY_CHANNEL_RELAY_SEQ)).toBe(1)
  })

  // Some embedded webviews expose the constructor and then refuse to construct
  // one, which `~/lib/crdt/clientIdentity` documents at length. Losing cross-tab
  // sync there is acceptable; throwing at module evaluation, which would take
  // the whole app down, is not.
  it('loads and stores with no BroadcastChannel at all', async () => {
    // A FRESH module graph, because the channel is constructed once at module
    // evaluation. The gateway this returns is a second instance of the one
    // imported at the top of the file, which is why every call below goes
    // through it rather than through the static bindings.
    vi.resetModules()
    vi.stubGlobal('BroadcastChannel', undefined)
    vi.stubGlobal('indexedDB', new IDBFactory())
    const storage = await import('~/lib/browserStorage')
    try {
      storage.setStorageAccountForTests(TEST_USER_ID)
      const stop = storage.onStorageChanged(() => {})
      storage.localStorageSet(SYNC_KEY, true)
      await storage.flushStorageWrites()

      expect(storage.localStorageGet(SYNC_KEY)).toBe(true)
      stop()
    }
    finally {
      storage.resetBrowserStorageForTests()
      vi.resetModules()
    }
  })

  // A clear, or a database the scaffold had to rebuild: no key list describes
  // it, so every subscriber has to answer for it.
  it('passes a whole-store change through as null', async () => {
    // Through the recorder, so the barrier's own key-set notification is
    // filtered out and only the whole-store null remains.
    const { heard, stop } = recordHeard()

    await announce(null)
    stop()

    expect(heard).toEqual([null])
  })

  // The pin rows carry key material, so their values never travel on the
  // channel: a committed change publishes a key-only hint and the receiver
  // re-reads. The hint identifies the stored row and nothing else.
  it('broadcasts key-only invalidation hints after both a pin write and a removal', async () => {
    const { seen, drain, stop } = recordPublished()

    await seedKeyPin('w-hint', {
      publicKeyHex: testKeyPinHex('aa'),
      firstSeen: 1,
    })
    await updateKeyPinState({ kind: 'remove', workerId: 'w-hint' })
    await drain()
    stop()

    const broadcast = {
      from: kvInstanceIdForTests(),
      changes: [
        {
          k: storedKeyFor(KEY_KEY_PINS),
          invalidate: true,
        },
      ],
    }
    expect(seen).toEqual([broadcast, broadcast])
  })

  it('delivers a pin hint from another tab and ignores another account\'s', async () => {
    const hints: string[] = []
    const stop = onKeyPinsInvalidated(change => hints.push(change.k))

    await announce([
      {
        k: storedKeyFor(KEY_KEY_PINS)!,
        invalidate: true,
      },
    ])
    expect(hints).toEqual([
      storedKeyFor(KEY_KEY_PINS)!,
    ])

    hints.length = 0
    await announce([
      {
        k: accountStorageKey('someone-else', KEY_KEY_PINS),
        invalidate: true,
      },
    ])
    expect(hints).toEqual([])
    stop()
  })

  // The sweep's expiry of a pin map is a committed change like any other, and
  // takes the pin notification path -- including toward this tab's own
  // subscribers, since this tab is the one sweeping.
  it('routes a swept pin map through the pin notification path', async () => {
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    const revisionKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION)
    await writeTrustRowForTests({
      k: mapKey,
      v: {
        w1: {
          publicKeyHex: testKeyPinHex('aa'),
          firstSeen: 1,
        },
      },
      e: Date.now() - 1000,
    })
    await writeTrustRowForTests({ k: revisionKey, v: 7, e: Date.now() - 1000 })

    const hints: string[] = []
    const stopHint = onKeyPinsInvalidated(change => hints.push(change.k))
    const { seen, drain, stop } = recordPublished()

    await runCleanup()
    await drain()
    stopHint()
    stop()

    // Both delivery paths: this tab's subscribers and the broadcast.
    expect(hints).toEqual([mapKey])
    expect(seen).toEqual([
      {
        from: kvInstanceIdForTests(),
        changes: [
          { k: mapKey, invalidate: true },
        ],
      },
    ])
    // Inspect the physical rows before a gateway read can expire the map itself.
    const db = await idbRequestResult(indexedDB.open(IDB_TRUST_DATABASE_NAME))
    try {
      const store = db.transaction('entries', 'readonly').objectStore('entries')
      const [map, revision] = await Promise.all([
        idbRequestResult(store.get(mapKey)),
        idbRequestResult(store.get(revisionKey)),
      ])
      expect(map).toBeUndefined()
      expect(revision).toMatchObject({ v: 7 })
    }
    finally {
      db.close()
    }
  })

  it('finishes preference cleanup when the strict trust database is malformed', async () => {
    const stored = storedKeyFor(SYNC_KEY)!
    localStorageSet(SYNC_KEY, 'cached')
    await flushStorageWrites()
    enqueueKvPut({ k: stored, v: 'cached', e: Date.now() - 1 }, { publish: false })
    await flushStorageWrites()
    expect(mirrorEntryForTests(stored)?.v).toBe('cached')

    await new Promise<void>((resolve, reject) => {
      const request = indexedDB.open(IDB_TRUST_DATABASE_NAME, IDB_NATIVE_SCHEMA_VERSION)
      request.onerror = () => reject(request.error)
      request.onupgradeneeded = () => {
        request.result.createObjectStore('wrong-store')
      }
      request.onsuccess = () => {
        request.result.close()
        resolve()
      }
    })

    const { seen, drain, stop } = recordPublished()
    try {
      await expect(runCleanup()).resolves.toBeUndefined()
      await drain()
      expect(await readKvRow(stored)).toBeUndefined()
      expect(mirrorEntryForTests(stored)).toBeUndefined()
      expect(seen).toEqual([
        {
          from: kvInstanceIdForTests(),
          changes: [
            { k: stored, removed: true },
          ],
        },
      ])
    }
    finally {
      stop()
    }
  })
})

describe('localStorageStoreMany', () => {
  it('stores related records with one captured expiration time', async () => {
    const first = `${PREFIX_EDITOR_DRAFT}${WORKER}-batch-text` as const
    const second = `${PREFIX_EDITOR_DRAFT}${WORKER}-batch-metadata` as const
    let instant = Date.now()
    const clock = vi.spyOn(Date, 'now').mockImplementation(() => instant++)
    const write = localStorageStoreMany([
      {
        name: first,
        value: { content: 'text' },
      },
      { name: second, value: '' },
    ])
    clock.mockRestore()
    await flushStorageWrites()
    expect(await write.durable).toBe(true)
    const rows = await Promise.all([
      readKvRow(accountStorageKey(ACCOUNT, first)),
      readKvRow(accountStorageKey(ACCOUNT, second)),
    ])
    expect(rows[0]?.e).toBe(rows[1]?.e)
    expect(rows[0]?.v).toEqual({ content: 'text' })
    expect(rows[1]?.v).toBe('')
  })

  it('enqueues nothing when any record cannot be cloned', async () => {
    const first = `${PREFIX_EDITOR_DRAFT}${WORKER}-rejected-first` as const
    const second = `${PREFIX_EDITOR_DRAFT}${WORKER}-rejected-second` as const
    const write = localStorageStoreMany([
      { name: first, value: 'must not persist' },
      {
        name: second,
        value: () => {},
      },
    ])
    expect(await write.durable).toBe(false)
    expect(peekKvPending(accountStorageKey(ACCOUNT, first))).toBeUndefined()
    await flushStorageWrites()
    expect(await localStorageLoad(first)).toBeUndefined()
    expect(await localStorageLoad(second)).toBeUndefined()
  })

  it('keeps the complete collection in the account that issued it', async () => {
    const first = `${PREFIX_EDITOR_DRAFT}${WORKER}-account-first` as const
    const second = `${PREFIX_EDITOR_DRAFT}${WORKER}-account-second` as const
    localStorageStoreMany([
      { name: first, value: 'old text' },
      { name: second, value: 'old metadata' },
    ])
    setStorageAccountForTests(OTHER_USER)
    localStorageStore(first, 'new text')
    await flushStorageWrites()
    expect(await localStorageLoad(first)).toBe('new text')
    expect(await localStorageLoad(second)).toBeUndefined()
    setStorageAccountForTests(TEST_USER_ID)
    expect(await localStorageLoad(first)).toBe('old text')
    expect(await localStorageLoad(second)).toBe('old metadata')
  })

  it('rejects an account change during value preparation without a partial write', async () => {
    const first = `${PREFIX_EDITOR_DRAFT}${WORKER}-preparation-first` as const
    const second = `${PREFIX_EDITOR_DRAFT}${WORKER}-preparation-second` as const
    const value = {
      get changed() {
        setStorageAccountForTests(OTHER_USER)
        return true
      },
    }
    expect(() => localStorageStoreMany([
      { name: first, value: 'old' },
      { name: second, value },
    ])).toThrow('storage account changes')
    await flushStorageWrites()
    expect(await localStorageLoad(first)).toBeUndefined()
    setStorageAccountForTests(TEST_USER_ID)
    expect(await localStorageLoad(first)).toBeUndefined()
    expect(await localStorageLoad(second)).toBeUndefined()
  })
})

// The pin gateway: the two pin rows, their expiry policies, and the strict
// transactional access that makes a pin decision durable or refused.
describe('the pin gateway', () => {
  const firstContact = {
    kind: 'record',
    workerId: WORKER,
    pin: {
      publicKeyHex: testKeyPinHex('aa'),
      firstSeen: 1,
    },
    expectRevision: 0,
    expectPin: null,
  } as const

  it('treats missing pin rows as confirmed empty state', async () => {
    expect(await readKeyPinState()).toEqual({ pins: {}, removalRevision: 0 })
  })

  it('treats an inherited property as an absent worker ID', async () => {
    const workerId = 'constructor'
    await updateKeyPinState({ ...firstContact, workerId })
    expect((await readKeyPinState()).pins[workerId]).toEqual(firstContact.pin)
    await updateKeyPinState({ kind: 'remove', workerId })
    expect(await readKeyPinState()).toEqual({ pins: {}, removalRevision: 1 })
  })

  it('uses the captured namespace for a deferred pin decision', async () => {
    setStorageAccountForTests(OTHER)
    await updateKeyPinState(firstContact, { accountId: ACCOUNT })

    expect(await readKeyPinState()).toEqual({ pins: {}, removalRevision: 0 })
    expect((await readKeyPinState({ accountId: ACCOUNT })).pins[WORKER]).toEqual(firstContact.pin)
  })

  it.each(['get', 'put'] as const)('rolls back when the opening retires on a live %s request', async (method) => {
    const controller = new AbortController()
    const retirement = new Error('the opening retired')
    const original = IDBObjectStore.prototype[method]
    const request = vi.spyOn(IDBObjectStore.prototype, method).mockImplementation(function (
      this: IDBObjectStore,
      ...args: Parameters<typeof original>
    ) {
      const result = Reflect.apply(original, this, args) as IDBRequest
      result.addEventListener('success', () => controller.abort(retirement), { once: true })
      return result
    })
    try {
      await expect(updateKeyPinState(firstContact, { signal: controller.signal })).rejects.toThrow('the opening retired')
    }
    finally {
      request.mockRestore()
    }
    expect(await readKeyPinState()).toEqual({ pins: {}, removalRevision: 0 })
  })

  it('rolls back the pin deletion and revision write when retirement aborts a live transaction', async () => {
    await updateKeyPinState(firstContact)
    const before = await readKeyPinState()
    const revisionKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION)
    const controller = new AbortController()
    const retirement = new Error('the opening retired after both mutations')
    const originalPut = IDBObjectStore.prototype.put
    const txAborted = vi.fn()
    const put = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(function (this: IDBObjectStore, ...args) {
      const request = originalPut.apply(this, args)
      if (args[0]?.k === revisionKey) {
        this.transaction.addEventListener('abort', txAborted, { once: true })
        request.addEventListener('success', () => controller.abort(retirement), { once: true })
      }
      return request
    })
    const invalidation = vi.fn()
    const stop = onKeyPinsInvalidated(invalidation)
    try {
      await expect(updateKeyPinState({ kind: 'removeAll' }, { signal: controller.signal })).rejects.toThrow(retirement)
      expect(await readKeyPinState()).toEqual(before)
      expect(txAborted).toHaveBeenCalledOnce()
      expect(invalidation).not.toHaveBeenCalled()
    }
    finally {
      put.mockRestore()
      stop()
    }
  })

  it('keeps a committed pin when the opening retires afterward', async () => {
    const controller = new AbortController()
    await updateKeyPinState(firstContact, { signal: controller.signal })
    controller.abort()

    expect((await readKeyPinState()).pins[WORKER]).toEqual(firstContact.pin)
  })

  it('keeps the committed pin and publishes its hint when retirement precedes Dexie completion', async () => {
    const controller = new AbortController()
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    const revisionKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION)
    const revision = { k: revisionKey, v: 7, e: Number.POSITIVE_INFINITY }
    await writeTrustRowForTests(revision)
    const invalidation = vi.fn()
    const stop = onKeyPinsInvalidated(invalidation)
    const originalPut = IDBObjectStore.prototype.put
    const retired = vi.fn()
    const put = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(function (this: IDBObjectStore, ...args) {
      if (args[0]?.k === mapKey) {
        const tx = this.transaction
        const oncomplete = tx.oncomplete
        tx.oncomplete = (event) => {
          retired()
          controller.abort(new Error('the opening retired at native completion'))
          oncomplete?.call(tx, event)
        }
      }
      return originalPut.apply(this, args)
    })

    try {
      await expect(updateKeyPinState({ ...firstContact, expectRevision: revision.v }, { signal: controller.signal }))
        .resolves
        .toEqual({
          pins: { [WORKER]: firstContact.pin },
          removalRevision: revision.v,
        })
      expect(retired).toHaveBeenCalledOnce()
      expect(await readKeyPinState()).toEqual({
        pins: { [WORKER]: firstContact.pin },
        removalRevision: revision.v,
      })
      expect(await readTrustRowForTests(revisionKey)).toEqual(revision)
      expect(invalidation).toHaveBeenCalledExactlyOnceWith({ k: mapKey, invalidate: true })
    }
    finally {
      put.mockRestore()
      stop()
    }
  })

  it.each([
    {
      description: 'an empty key',
      record: { publicKeyHex: '' },
    },
    {
      description: 'a shortened key',
      record: { publicKeyHex: 'aa' },
    },
    {
      description: 'a key with an extra byte',
      record: { publicKeyHex: `${testKeyPinHex('aa')}aa` },
    },
    {
      description: 'an uppercase key',
      record: {
        publicKeyHex: testKeyPinHex('aa').toUpperCase(),
      },
    },
    {
      description: 'a nonhex key of the correct length',
      record: {
        publicKeyHex: `gg${testKeyPinHex('aa').slice(2)}`,
      },
    },
    {
      description: 'a key ending in a newline',
      record: { publicKeyHex: `${testKeyPinHex('aa').slice(1)}\n` },
    },
    {
      description: 'a fractional timestamp',
      record: { firstSeen: 1.25 },
    },
    {
      description: 'an unrepresentable timestamp',
      record: { firstSeen: 8_640_000_000_000_001 },
    },
    {
      description: 'a nonfinite timestamp',
      record: { firstSeen: Number.POSITIVE_INFINITY },
    },
  ])('refuses $description on write and keeps an expired corrupt row visible', async ({ record }) => {
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    const otherMapKey = accountStorageKey(OTHER, KEY_KEY_PINS)
    const pin = {
      ...firstContact.pin,
      ...record,
    }
    const invalidation = vi.fn()
    const stop = onKeyPinsInvalidated(invalidation)
    try {
      await expect(updateKeyPinState({ ...firstContact, pin })).rejects.toThrow(/invalid pin record/)
      expect(await readTrustRowForTests(mapKey)).toBeUndefined()
      expect(invalidation).not.toHaveBeenCalled()

      const expiration = Date.now() - 1
      const corrupt = {
        k: mapKey,
        v: { [WORKER]: pin },
        e: expiration,
      }
      const valid = {
        k: otherMapKey,
        v: { [WORKER]: firstContact.pin },
        e: expiration,
      }
      await Promise.all([
        writeTrustRowForTests(corrupt),
        writeTrustRowForTests(valid),
      ])

      await expect(readKeyPinState()).rejects.toThrow(/corrupt/)
      await expect(updateKeyPinState({ kind: 'removeAll' })).rejects.toThrow(/corrupt/)
      await runCleanup()
      expect(await readTrustRowForTests(otherMapKey)).toBeUndefined()
      expect(await readTrustRowForTests(mapKey)).toEqual(corrupt)
      await expect(readKeyPinState()).rejects.toThrow(/corrupt/)
      expect(invalidation).not.toHaveBeenCalled()
    }
    finally {
      stop()
    }
  })

  it.each([0, -8_640_000_000_000_000, 8_640_000_000_000_000])('accepts the representable timestamp %s', async (firstSeen) => {
    const pin = { ...firstContact.pin, firstSeen }
    await updateKeyPinState({ ...firstContact, pin })
    expect((await readKeyPinState()).pins[WORKER]).toEqual(pin)
  })

  it('discards a still-corrupt account pin map and advances its valid revision', async () => {
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    const revisionKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION)
    await writeTrustRowForTests({ k: mapKey, v: 'corrupt', e: Date.now() + 60_000 })
    await writeTrustRowForTests({ k: revisionKey, v: 6, e: Number.POSITIVE_INFINITY })

    await discardCorruptKeyPinMap()
    await expect(readKeyPinState()).resolves.toEqual({ pins: {}, removalRevision: 7 })
    expect(await readTrustRowForTests(mapKey)).toBeUndefined()
  })

  it('preserves a corrupt pin map when its identity scope has retired', async () => {
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    const revisionKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION)
    const corrupt = { k: mapKey, v: 'corrupt', e: Date.now() + 60_000 }
    const revision = { k: revisionKey, v: 6, e: Number.POSITIVE_INFINITY }
    await Promise.all([
      writeTrustRowForTests(corrupt),
      writeTrustRowForTests(revision),
    ])
    const lifetime = new AbortController()
    lifetime.abort()

    await expect(discardCorruptKeyPinMap({ accountId: ACCOUNT, signal: lifetime.signal })).rejects.toMatchObject({ name: 'AbortError' })
    expect(await readTrustRowForTests(mapKey)).toEqual(corrupt)
    expect(await readTrustRowForTests(revisionKey)).toEqual(revision)
  })

  it('rolls back corrupt-map discard when the identity retires during its reads', async () => {
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    const revisionKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION)
    const corrupt = { k: mapKey, v: 'corrupt', e: Date.now() + 60_000 }
    const revision = { k: revisionKey, v: 6, e: Number.POSITIVE_INFINITY }
    await Promise.all([
      writeTrustRowForTests(corrupt),
      writeTrustRowForTests(revision),
    ])
    const lifetime = new AbortController()
    const retired = new Error('the account retired during discard')
    const originalGet = IDBObjectStore.prototype.get
    const get = vi.spyOn(IDBObjectStore.prototype, 'get').mockImplementation(function (this: IDBObjectStore, ...args) {
      const request = originalGet.apply(this, args)
      if (args[0] === mapKey)
        request.addEventListener('success', () => lifetime.abort(retired), { once: true })
      return request
    })
    try {
      await expect(discardCorruptKeyPinMap({ accountId: ACCOUNT, signal: lifetime.signal })).rejects.toThrow(retired)
    }
    finally {
      get.mockRestore()
    }
    expect(await readTrustRowForTests(mapKey)).toEqual(corrupt)
    expect(await readTrustRowForTests(revisionKey)).toEqual(revision)
  })

  it.each([
    'read',
    'revalidate',
    'refresh',
    'record',
  ] as const)(
    'uses the clock after both native reads for %s',
    async (operation) => {
      const initialTime = Date.now()
      const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
      const revisionKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION)
      const pin = { ...firstContact.pin, firstSeen: initialTime }
      const expiration = initialTime + (operation === 'refresh'
        ? 3
        : 1)
      const read = vi.fn()
      const now = vi.spyOn(Date, 'now').mockReturnValue(initialTime)
      const originalGet = IDBObjectStore.prototype.get
      if (operation !== 'record') {
        await writeTrustRowForTests({
          k: mapKey,
          v: { [WORKER]: pin },
          e: expiration,
        })
      }
      const diskRead = vi.spyOn(IDBObjectStore.prototype, 'get').mockImplementation(function (this: IDBObjectStore, ...args) {
        const request = originalGet.apply(this, args)
        if (args[0] === mapKey || args[0] === revisionKey) {
          request.addEventListener('success', () => {
            read(args[0])
            if (read.mock.calls.length === 2)
              now.mockReturnValue(initialTime + 2)
          }, { once: true })
        }
        return request
      })

      try {
        if (operation === 'read') {
          await expect(readKeyPinState()).resolves.toEqual({ pins: {}, removalRevision: 0 })
        }
        else if (operation === 'revalidate') {
          await expect(updateKeyPinState({
            kind: 'revalidate',
            workerId: WORKER,
            expectRevision: 0,
            expectPin: pin,
          })).rejects.toBeInstanceOf(KeyPinMissingReviewError)
        }
        else if (operation === 'refresh') {
          await expect(readKeyPinState()).resolves.toEqual({
            pins: { [WORKER]: pin },
            removalRevision: 0,
          })
        }
        else {
          await updateKeyPinState({ ...firstContact, pin })
        }
        expect(read.mock.calls).toEqual([
          [mapKey],
          [revisionKey],
        ])
      }
      finally {
        diskRead.mockRestore()
        now.mockRestore()
      }
      if (operation === 'revalidate') {
        expect(await readTrustRowForTests(mapKey)).toEqual({
          k: mapKey,
          v: { [WORKER]: pin },
          e: expiration,
        })
      }
      else if (operation === 'record' || operation === 'refresh') {
        expect((await readTrustRowForTests(mapKey))?.e).toBe(initialTime + 2 + LOCAL_KEY_SPECS[KEY_KEY_PINS].ttlMs)
      }
      else {
        expect(await readTrustRowForTests(mapKey)).toBeUndefined()
      }
    },
  )

  it('rejects a stored pin map that does not parse instead of reading it as empty', async () => {
    await writeTrustRowForTests({
      k: accountStorageKey(ACCOUNT, KEY_KEY_PINS),
      v: 'nonsense',
      e: Date.now() + 60_000,
    })
    await expect(readKeyPinState()).rejects.toThrow(/corrupt/)
  })

  it('rejects a stored pin map holding a record that does not parse', async () => {
    await writeTrustRowForTests({
      k: accountStorageKey(ACCOUNT, KEY_KEY_PINS),
      v: { w1: 'pin' },
      e: Date.now() + 60_000,
    })
    await expect(readKeyPinState()).rejects.toThrow(/corrupt/)
  })

  it.each([
    {
      description: 'a Map',
      v: new Map(),
      expiration: (now: number) => now + 60_000,
    },
    {
      description: 'a Date',
      v: new Date(1),
      expiration: (now: number) => now + 60_000,
    },
    {
      description: 'an expired invalid map',
      v: 'not a map',
      expiration: (now: number) => now - 1,
    },
    ...[
      undefined,
      '0',
      Number.NaN,
      Number.POSITIVE_INFINITY,
      Number.NEGATIVE_INFINITY,
    ].map(expiration => ({
      description: `an invalid expiration (${expiration})`,
      v: {
        w1: {
          publicKeyHex: testKeyPinHex('aa'),
          firstSeen: 1,
        },
      },
      expiration: () => expiration,
    })),
  ])('rejects $description before and after the expiry sweep', async ({ v, expiration }) => {
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    await writeTrustRowForTests({
      k: mapKey,
      v,
      e: expiration(Date.now()) as number,
    })

    await expect(readKeyPinState()).rejects.toThrow(/corrupt/)
    await runCleanup()
    await expect(readKeyPinState()).rejects.toThrow(/corrupt/)
  })

  it.each([
    [
      1,
      { name: 'AbortError' },
    ],
    [
      10,
      { name: 'AbortError' },
    ],
    [
      11,
      { message: `IndexedDB schema does not match the declaration for ${IDB_TRUST_DATABASE_NAME}.` },
    ],
  ] as const)('leaves pin rows intact when hydration opens an incoherent database at native version %i', async (version, refusal) => {
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    const row = {
      k: mapKey,
      v: {
        w1: {
          publicKeyHex: testKeyPinHex('aa'),
          firstSeen: 1,
        },
      },
      e: Date.now() + 60_000,
    }
    const request = indexedDB.open(IDB_TRUST_DATABASE_NAME, version)
    request.onupgradeneeded = () => {
      const db = request.result
      const store = db.createObjectStore('entries', { keyPath: 'k' })
      if (version !== 10)
        store.createIndex('e', 'e')
      if (version === 1)
        db.createObjectStore('extra')
      store.put(row)
    }
    const seedDb = await idbRequestResult(request)
    seedDb.close()

    await expect(hydrateStorageAccount(OTHER)).resolves.toBeUndefined()
    setStorageAccount(OTHER)
    expect(await localStorageLoad(ASYNC_KEY)).toBeUndefined()
    await expect(readKeyPinState({ accountId: ACCOUNT })).rejects.toMatchObject(refusal)
    await expect(updateKeyPinState(firstContact, { accountId: ACCOUNT })).rejects.toMatchObject(refusal)

    const db = await idbRequestResult(indexedDB.open(IDB_TRUST_DATABASE_NAME))
    try {
      expect(db.version).toBe(version)
      expect(db.objectStoreNames.contains('extra')).toBe(version === 1)
      const store = db.transaction('entries', 'readonly').objectStore('entries')
      expect(store.indexNames.contains('e')).toBe(version !== 10)
      expect(await idbRequestResult(store.get(mapKey))).toEqual(row)
    }
    finally {
      db.close()
    }
  })

  it('repairs the preferences database without changing strict trust rows', async () => {
    await updateKeyPinState(firstContact)
    const request = indexedDB.open('leapmux-kv', 1)
    request.onupgradeneeded = () => request.result.createObjectStore('wrong')
    const broken = await idbRequestResult(request)
    broken.close()

    setStorageAccountForTests(OTHER)
    await hydrateStorageAccount(ACCOUNT)
    setStorageAccount(ACCOUNT)
    expect((await readKeyPinState()).pins[WORKER]).toEqual(firstContact.pin)
    const repaired = await idbRequestResult(indexedDB.open('leapmux-kv'))
    try {
      expect(Array.from(repaired.objectStoreNames)).toEqual(['entries'])
    }
    finally {
      repaired.close()
    }
  })

  it('rejects a stored removal revision that does not parse', async () => {
    await writeTrustRowForTests({
      k: accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION),
      v: -1,
      e: Number.POSITIVE_INFINITY,
    })
    await expect(readKeyPinState()).rejects.toThrow(/corrupt/)
  })

  it('rejects a read and a write when storage is unavailable', async () => {
    await seedKeyPin('w1', {
      publicKeyHex: testKeyPinHex('aa'),
      firstSeen: 1,
    })
    vi.unstubAllGlobals()
    await expect(readKeyPinState()).rejects.toThrow('Browser storage is unavailable.')
    await expect(updateKeyPinState({ kind: 'removeAll' })).rejects.toThrow('Browser storage is unavailable.')
  })

  it('refuses a commit whose removal revision moved and writes nothing', async () => {
    await seedKeyPin('w1', {
      publicKeyHex: testKeyPinHex('aa'),
      firstSeen: 1,
    })
    const before = await readKeyPinState()
    await expect(updateKeyPinState({
      kind: 'record',
      workerId: 'w2',
      pin: {
        publicKeyHex: testKeyPinHex('bb'),
        firstSeen: 2,
      },
      expectRevision: before.removalRevision + 1,
      expectPin: null,
    })).rejects.toThrow(/revision changed/)
    expect(await readKeyPinState()).toEqual(before)
  })

  it('refuses a commit whose observed pin changed and writes nothing', async () => {
    await seedKeyPin('w1', {
      publicKeyHex: testKeyPinHex('aa'),
      firstSeen: 1,
    })
    const before = await readKeyPinState()
    await expect(updateKeyPinState({
      kind: 'revalidate',
      workerId: 'w1',
      expectRevision: before.removalRevision,
      expectPin: {
        publicKeyHex: testKeyPinHex('aa'),
        firstSeen: 2,
      },
    })).rejects.toThrow(/changed since the decision/)
    expect(await readKeyPinState()).toEqual(before)
  })

  it('keeps the first firstSeen when two first contacts carry the same key', async () => {
    await updateKeyPinState({
      kind: 'record',
      workerId: 'w1',
      pin: {
        publicKeyHex: testKeyPinHex('aa'),
        firstSeen: 1000,
      },
      expectRevision: 0,
      expectPin: null,
    })
    await updateKeyPinState({
      kind: 'record',
      workerId: 'w1',
      pin: {
        publicKeyHex: testKeyPinHex('aa'),
        firstSeen: 2000,
      },
      expectRevision: 0,
      expectPin: null,
    })
    expect((await readKeyPinState()).pins.w1).toEqual({
      publicKeyHex: testKeyPinHex('aa'),
      firstSeen: 1000,
    })
  })

  it('refuses a first contact that finds a different key installed', async () => {
    await updateKeyPinState({
      kind: 'record',
      workerId: 'w1',
      pin: {
        publicKeyHex: testKeyPinHex('aa'),
        firstSeen: 1,
      },
      expectRevision: 0,
      expectPin: null,
    })
    await expect(updateKeyPinState({
      kind: 'record',
      workerId: 'w1',
      pin: {
        publicKeyHex: testKeyPinHex('bb'),
        firstSeen: 2,
      },
      expectRevision: 0,
      expectPin: null,
    })).rejects.toThrow(/different key/)
  })

  it('refuses a removal that would overflow the removal revision', async () => {
    await writeTrustRowForTests({
      k: accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION),
      v: Number.MAX_SAFE_INTEGER,
      e: Number.POSITIVE_INFINITY,
    })
    await seedKeyPin('w1', {
      publicKeyHex: testKeyPinHex('aa'),
      firstSeen: 1,
    })
    await expect(updateKeyPinState({ kind: 'remove', workerId: 'w1' })).rejects.toThrow(/maximum/)
    await expect(updateKeyPinState({ kind: 'remove', workerId: 'absent' })).rejects.toThrow(/maximum/)
    await expect(updateKeyPinState({ kind: 'removeAll' })).rejects.toThrow(/maximum/)
    const state = await readKeyPinState()
    expect(state.removalRevision).toBe(Number.MAX_SAFE_INTEGER)
    expect(state.pins.w1).toBeDefined()
  })

  it('treats an expired pin map as confirmed absence and notices the expiry', async () => {
    const mapKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS)
    const revisionKey = accountStorageKey(ACCOUNT, KEY_KEY_PINS_REMOVAL_REVISION)
    await writeTrustRowForTests({
      k: mapKey,
      v: {
        w1: {
          publicKeyHex: testKeyPinHex('aa'),
          firstSeen: 1,
        },
      },
      e: Date.now() - 1000,
    })
    await writeTrustRowForTests({ k: revisionKey, v: 3, e: Number.POSITIVE_INFINITY })

    const hints: string[] = []
    const stop = onKeyPinsInvalidated(change => hints.push(change.k))
    expect(await readKeyPinState()).toEqual({ pins: {}, removalRevision: 3 })
    stop()

    expect(await readTrustRowForTests(mapKey)).toBeUndefined()
    expect(hints).toEqual([mapKey])
  })

  it('delivers same-tab hints with no pin bytes on writes and removals', async () => {
    const seen: Array<{ k: string, invalidate: true }> = []
    const stop = onKeyPinsInvalidated(change => seen.push(change))
    await seedKeyPin('w1', {
      publicKeyHex: testKeyPinHex('aa'),
      firstSeen: 1,
    })
    await updateKeyPinState({ kind: 'remove', workerId: 'w1' })
    stop()

    const mapKey = storedKeyFor(KEY_KEY_PINS)!
    // `toEqual` on the exact shape is the "no pin bytes" assertion: a hint that
    // carried a value would not match.
    expect(seen).toEqual([
      { k: mapKey, invalidate: true },
      { k: mapKey, invalidate: true },
    ])
  })

  it('keeps a committed pin update successful when one observer throws', async () => {
    const refusal = new Error('observer failed')
    const stopFailure = onKeyPinsInvalidated(() => {
      throw refusal
    })
    const seen: string[] = []
    const stopHealthy = onKeyPinsInvalidated(change => seen.push(change.k))
    try {
      await expect(updateKeyPinState(firstContact)).resolves.toMatchObject({
        pins: { [WORKER]: firstContact.pin },
        removalRevision: 0,
      })
      expect(seen).toEqual([
        storedKeyFor(KEY_KEY_PINS),
      ])
      expect((await readKeyPinState()).pins[WORKER]).toEqual(firstContact.pin)
    }
    finally {
      stopHealthy()
      stopFailure()
    }
  })
})
