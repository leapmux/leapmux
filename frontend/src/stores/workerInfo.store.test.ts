import type { WorkerInfo } from '~/lib/workerInfoCache'
import { createEffect, createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerProjectionsEqual } from '~/components/workspace/workspaceTabTree.model'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { KEY_WORKER_APPEARANCES, KEY_WORKER_NAMES, localStorageGet, localStorageSet, setStorageAccountForTests, storedKeyFor } from '~/lib/browserStorage'
import { runTestResetHooks } from '~/lib/testResetHooks'
import { createWorkerMetaSyncRegistry } from '~/lib/workerMetaSync'
import { deferred, flush, inRoot } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'

// Worker info is on the ASYNCHRONOUS storage tier -- one row per worker the
// user has ever reached, so the family is unbounded and deliberately not
// mirrored in memory. These round-trips therefore need a database.
useTestStorage()

const mockGetWorkerSystemInfo = vi.fn()
vi.mock('~/api/workerRpc', () => ({
  workerSystem: {
    getWorkerSystemInfo: (...args: unknown[]) => mockGetWorkerSystemInfo(...args),
  },
}))

// Imported after the mock so the store closure binds to the mocked RPC.
const { createWorkerInfoStore, workerInfoStore, resetOnlinePrefetch } = await import('~/stores/workerInfo.store')
const workerInfoCache = await import('~/lib/workerInfoCache')
const { getWorkerInfo, setWorkerInfo, clearWorkerInfo } = workerInfoCache

/** A GetWorkerSystemInfo reply: the identity fields, and the build in its own message. */
function makeRespFor(id: string, overrides: Partial<WorkerInfo> = {}) {
  const { version = '1.0.0', commitHash = 'deadbeef', commitTime = '', branch = '', buildTime = '2026-01-01', ...identity } = overrides
  return {
    name: `worker-${id}`,
    os: 'linux',
    arch: 'x64',
    homeDir: `/home/${id}`,
    ...identity,
    build: {
      version,
      commitHash,
      commitTime,
      branch,
      buildTime,
    },
  }
}

// Each test uses a fresh workerId so the module-scope sharedPending / stored
// rows don't carry state across runs.
let nextId = 0
function uniqueWorkerId(): string {
  nextId++
  return `wid-${nextId}-${Math.random().toString(36).slice(2, 8)}`
}

beforeEach(() => {
  vi.clearAllMocks()
  // Module-scope `processSession.prefetched` Set persists across tests
  // and is the only cross-test leak the per-id `uniqueWorkerId` mitigation
  // doesn't cover (it survives even when each test allocates its own id).
  // Reset explicitly so the next test starts from a clean prefetch gate.
  resetOnlinePrefetch()
})

describe('workerInfoStore', () => {
  it('issues the RPC when nothing is stored and caches the result', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id))

      const store = createWorkerInfoStore()
      const info = await store.fetchWorkerInfo(id)

      expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1)
      expect(info?.homeDir).toBe(`/home/${id}`)
      // Reactive accessor reflects the fetched info.
      expect(store.workerInfo(id)?.homeDir).toBe(`/home/${id}`)
      // The stored row is written for cross-store sharing.
      expect((await getWorkerInfo(id))?.homeDir).toBe(`/home/${id}`)
      dispose()
    })
  })

  // GetWorkerSystemInfo reports the worker's build in one BuildInfo message,
  // the same message the hub's system info carries.
  it('reads the worker\'s build from the build message', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id, {
        version: '2.0.0',
        commitHash: 'f00dcafe',
        commitTime: '2026-10-01T00:00:00Z',
        branch: 'main',
        buildTime: '2026-10-31',
      }))

      const info = await createWorkerInfoStore().fetchWorkerInfo(id)

      expect(info).toMatchObject({
        version: '2.0.0',
        commitHash: 'f00dcafe',
        commitTime: '2026-10-01T00:00:00Z',
        branch: 'main',
        buildTime: '2026-10-31',
      })
      expect(await getWorkerInfo(id)).toEqual(info)
      dispose()
    })
  })

  it('keeps process attempts and operation identifiers out of both caches', async () => {
    const id = uniqueWorkerId()
    mockGetWorkerSystemInfo.mockResolvedValueOnce({
      ...makeRespFor(id),
      attemptId: 'attempt',
      restartOperationId: 'operation',
      launchKind: 3,
    })
    const store = createWorkerInfoStore()
    await store.fetchWorkerInfo(id)
    for (const cached of [
      store.workerInfo(id),
      await getWorkerInfo(id),
    ]) {
      expect(cached?.name).toBe(`worker-${id}`)
      expect(cached).not.toHaveProperty('attemptId')
      expect(cached).not.toHaveProperty('restartOperationId')
      expect(cached).not.toHaveProperty('launchKind')
    }
  })

  it('hydrates sshHostsEnabled, sshAvailable, and sshManaged from GetWorkerSystemInfoResponse', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id, {
        sshHostsEnabled: true,
        sshAvailable: true,
        sshManaged: true,
      }))

      const store = createWorkerInfoStore()
      const info = await store.fetchWorkerInfo(id)

      expect(info?.sshHostsEnabled).toBe(true)
      expect(info?.sshAvailable).toBe(true)
      expect(info?.sshManaged).toBe(true)
      expect(store.workerInfo(id)?.sshHostsEnabled).toBe(true)
      expect(store.workerInfo(id)?.sshAvailable).toBe(true)
      expect(store.workerInfo(id)?.sshManaged).toBe(true)
      expect((await getWorkerInfo(id))?.sshHostsEnabled).toBe(true)
      expect((await getWorkerInfo(id))?.sshAvailable).toBe(true)
      expect((await getWorkerInfo(id))?.sshManaged).toBe(true)
      dispose()
    })
  })

  it('asks again after a fetch that started before a forced call', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      const before = deferred<ReturnType<typeof makeRespFor>>()
      mockGetWorkerSystemInfo.mockReturnValueOnce(before.promise)
      mockGetWorkerSystemInfo.mockResolvedValueOnce({
        ...makeRespFor(id),
        name: 'after the change',
      })

      const store = createWorkerInfoStore()
      const earlier = store.fetchWorkerInfo(id)
      // The unforced fetch reads the stored reading first; wait until its
      // round trip is in flight.
      await vi.waitFor(() => expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1))
      const forced = store.fetchWorkerInfo(id, { force: true })
      const forcedToo = store.fetchWorkerInfo(id, { force: true })
      await flush()
      expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1)
      before.resolve({
        ...makeRespFor(id),
        name: 'before the change',
      })
      expect((await earlier)?.name).toBe('before the change')
      expect((await forced)?.name).toBe('after the change')
      expect((await forcedToo)?.name).toBe('after the change')
      expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(2)
      dispose()
    })
  })

  // The fetch that a forced call waits for may fail. Its failure is no answer
  // either, so the forced call still asks the Worker itself.
  it('asks again after a failed fetch that started before a forced call', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      const before = deferred<ReturnType<typeof makeRespFor>>()
      mockGetWorkerSystemInfo.mockReturnValueOnce(before.promise)
      mockGetWorkerSystemInfo.mockResolvedValueOnce({
        ...makeRespFor(id),
        name: 'after the failure',
      })

      const store = createWorkerInfoStore()
      const earlier = store.fetchWorkerInfo(id)
      await vi.waitFor(() => expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1))
      const forced = store.fetchWorkerInfo(id, { force: true })
      await flush()
      expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1)
      before.reject(new Error('the channel closed'))
      expect(await earlier).toBeNull()
      expect((await forced)?.name).toBe('after the failure')
      expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(2)
      expect(store.workerInfo(id)?.name).toBe('after the failure')
      dispose()
    })
  })

  it('discards an in-flight result when the storage account changes', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      const oldReply = deferred<ReturnType<typeof makeRespFor>>()
      mockGetWorkerSystemInfo.mockReturnValueOnce(oldReply.promise)
      const store = createWorkerInfoStore()
      const old = store.fetchWorkerInfo(id, { force: true })
      expect(mockGetWorkerSystemInfo).toHaveBeenCalledOnce()

      setStorageAccountForTests('another-account')
      oldReply.resolve(makeRespFor(id, { name: 'previous account worker' }))
      await expect(old).resolves.toBeNull()
      expect(store.workerInfo(id)).toBeNull()
      expect(await getWorkerInfo(id)).toBeNull()

      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id, { name: 'current account worker' }))
      expect((await store.fetchWorkerInfo(id))?.name).toBe('current account worker')
      dispose()
    })
  })

  it('keeps a forced refresh that completed before an older storage read', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      const oldRead = deferred<WorkerInfo | null>()
      const persisted = vi.spyOn(workerInfoCache, 'getWorkerInfo').mockReturnValueOnce(oldRead.promise)
      const store = createWorkerInfoStore()
      const early = store.fetchWorkerInfo(id)
      expect(persisted).toHaveBeenCalledWith(id)
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id, { name: 'fresh' }))
      const fresh = await store.fetchWorkerInfo(id, { force: true })
      oldRead.resolve({ ...fresh!, updatedAt: fresh!.updatedAt - 1, name: 'old' })

      expect(await early).toEqual(fresh)
      expect(store.workerInfo(id)).toEqual(fresh)
      expect(mockGetWorkerSystemInfo).toHaveBeenCalledOnce()
      persisted.mockRestore()
      dispose()
    })
  })

  // Nothing stored and nothing in flight: a forced call is one plain fetch.
  it('fetches once when forced with nothing stored and nothing in flight', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id))

      const info = await createWorkerInfoStore().fetchWorkerInfo(id, { force: true })

      expect(mockGetWorkerSystemInfo).toHaveBeenCalledOnce()
      expect(info?.name).toBe(makeRespFor(id).name)
      dispose()
    })
  })

  it('stores an empty build when the reply has no build message', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      mockGetWorkerSystemInfo.mockResolvedValueOnce({
        ...makeRespFor(id),
        build: undefined,
      })

      const info = await createWorkerInfoStore().fetchWorkerInfo(id)

      expect(info).toMatchObject({
        name: `worker-${id}`,
        version: '',
        commitHash: '',
        buildTime: '',
      })
      expect((await getWorkerInfo(id))?.version).toBe('')
      dispose()
    })
  })

  it('skips the RPC when the stored row is within the freshness TTL', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      // Seed a fresh snapshot straight into storage.
      setWorkerInfo(id, {
        name: 'cached',
        os: 'darwin',
        arch: 'arm64',
        homeDir: '/home/cached',
        version: '0.9',
        commitHash: 'cafefeed',
        buildTime: '2025-12-01',
        updatedAt: Date.now(),
      })

      const store = createWorkerInfoStore()
      const info = await store.fetchWorkerInfo(id)

      expect(mockGetWorkerSystemInfo).not.toHaveBeenCalled()
      expect(info?.homeDir).toBe('/home/cached')
      // Reactive map is hydrated from the stored row so downstream reads
      // pick up the cached value without an extra dance.
      expect(store.workerInfo(id)?.homeDir).toBe('/home/cached')
      dispose()
    })
  })

  it('issues the RPC when the stored row is past the freshness TTL', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      // Snapshot older than the 60 000 ms freshness window.
      setWorkerInfo(id, {
        name: 'stale',
        os: 'linux',
        arch: 'x64',
        homeDir: '/home/stale',
        version: '0.1',
        commitHash: 'old',
        buildTime: '2024-01-01',
        updatedAt: Date.now() - 5 * 60 * 1000,
      })
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id, { homeDir: '/home/fresh' }))

      const store = createWorkerInfoStore()
      const info = await store.fetchWorkerInfo(id)

      expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1)
      expect(info?.homeDir).toBe('/home/fresh')
      // The stored row is overwritten so the next dialog within the
      // freshness window will see the refreshed payload.
      expect((await getWorkerInfo(id))?.homeDir).toBe('/home/fresh')
      dispose()
    })
  })

  it('collapses concurrent fetches across stores onto a single RPC', async () => {
    // The shared in-flight map lives at module scope: two dialogs each
    // with their own store closure must not duplicate the round trip.
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      clearWorkerInfo(id)
      let resolveRpc: (v: ReturnType<typeof makeRespFor>) => void = () => {}
      mockGetWorkerSystemInfo.mockReturnValueOnce(
        new Promise((r) => { resolveRpc = r }),
      )

      const storeA = createWorkerInfoStore()
      const storeB = createWorkerInfoStore()
      const fetchA = storeA.fetchWorkerInfo(id)
      const fetchB = storeB.fetchWorkerInfo(id)

      // Only one RPC is in flight even though both stores called fetch.
      // Polled, because each fetch first reads the persisted cache to decide
      // whether the round trip is needed at all.
      await vi.waitFor(() => expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1))

      resolveRpc(makeRespFor(id))
      const [infoA, infoB] = await Promise.all([fetchA, fetchB])

      // Both stores receive the same payload and update their own
      // reactive infoMap.
      expect(infoA?.homeDir).toBe(`/home/${id}`)
      expect(infoB?.homeDir).toBe(`/home/${id}`)
      expect(storeA.workerInfo(id)?.homeDir).toBe(`/home/${id}`)
      expect(storeB.workerInfo(id)?.homeDir).toBe(`/home/${id}`)
      dispose()
    })
  })

  it('returns null on RPC failure and does not poison the stored cache', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      clearWorkerInfo(id)
      mockGetWorkerSystemInfo.mockRejectedValueOnce(new Error('worker offline'))

      const store = createWorkerInfoStore()
      const info = await store.fetchWorkerInfo(id)

      expect(info).toBeNull()
      // No write on failure — a future fetch attempt must
      // still hit the RPC instead of falling for a stale "success".
      expect((await getWorkerInfo(id))).toBeNull()
      dispose()
    })
  })

  it('hydrates a fresh store from the stored row on the first workerInfo() access', async () => {
    // Across a page reload (or a new dialog opening with a fresh store),
    // the reactive infoMap starts empty but storage already holds
    // the prior snapshot — workerInfo() must surface it transparently
    // (via its non-reactive hydration cache).
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      setWorkerInfo(id, {
        name: 'persisted',
        os: 'linux',
        arch: 'x64',
        homeDir: '/home/persisted',
        version: '1.2',
        commitHash: 'abc',
        buildTime: '2026-02-01',
        updatedAt: Date.now(),
      })

      const store = createWorkerInfoStore()
      expect(mockGetWorkerSystemInfo).not.toHaveBeenCalled()
      // `workerInfo` stays SYNCHRONOUS for the reactive readers that call it,
      // so a cold store answers null and starts the read; the row arrives
      // through `infoMap`, which is what re-renders the readers.
      expect(store.workerInfo(id)).toBeNull()
      await vi.waitFor(() => expect(store.workerInfo(id)?.homeDir).toBe('/home/persisted'))
      expect(store.getHomeDir(id)).toBe('/home/persisted')
      expect(store.getName(id)).toBe('persisted')
      dispose()
    })
  })

  it('answers an empty name and home directory for a worker it holds no info for', () => {
    createRoot((dispose) => {
      const store = createWorkerInfoStore()
      const id = uniqueWorkerId()
      expect(store.getName(id)).toBe('')
      expect(store.getHomeDir(id)).toBe('')
      dispose()
    })
  })

  // The module-scope `workerInfoStore` is the singleton every production
  // consumer (AppShell, dialog contexts, tile renderer) reads through.
  // Two import paths must converge to the same object so a fetch
  // initiated by one consumer warms the cache for every other.
  it('module-scope workerInfoStore singleton is stable across imports', async () => {
    const a = workerInfoStore
    const b = (await import('~/stores/workerInfo.store')).workerInfoStore
    expect(a).toBe(b)
    // And the factory always builds a fresh, distinct instance — test
    // isolation must not see the singleton.
    expect(createWorkerInfoStore()).not.toBe(a)
  })

  it('singleton fetchWorkerInfo routes through the shared in-flight cache (no duplicate RPC)', async () => {
    // Two concurrent fetches against the singleton must collapse onto
    // one RPC; the in-flight cache lives at module scope.
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      clearWorkerInfo(id)
      let resolveRpc: (v: ReturnType<typeof makeRespFor>) => void = () => {}
      mockGetWorkerSystemInfo.mockReturnValueOnce(
        new Promise((r) => { resolveRpc = r }),
      )

      const [fetchA, fetchB] = [
        workerInfoStore.fetchWorkerInfo(id),
        workerInfoStore.fetchWorkerInfo(id),
      ]
      await vi.waitFor(() => expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1))

      resolveRpc(makeRespFor(id))
      const [infoA, infoB] = await Promise.all([fetchA, fetchB])
      expect(infoA?.homeDir).toBe(`/home/${id}`)
      expect(infoB?.homeDir).toBe(`/home/${id}`)
      // The singleton's reactive map also reflects the result, so a
      // dialog opened after this fetch reads through the cache.
      expect(workerInfoStore.workerInfo(id)?.homeDir).toBe(`/home/${id}`)
      dispose()
    })
  })

  it('makes fetchWorkerInfo() still notify subscribers after a workerInfo() read hydrated from storage', async () => {
    // Regression guard for the non-reactive hydration cache. workerInfo()
    // now routes stored hits through a non-reactive Map, so a
    // careless refactor could end up shadowing future writes (subscriber
    // reads stale cached value forever). This test pins that:
    //   1. The initial workerInfo() read returns the stored value.
    //   2. The reactive subscription is still live — when fetchWorkerInfo
    //      lands a fresh payload, the subscriber re-runs and sees the new
    //      value from `infoMap`, not the cached one.
    await inRoot(async () => {
      const id = uniqueWorkerId()
      setWorkerInfo(id, {
        name: 'stale-cached',
        os: 'linux',
        arch: 'x64',
        homeDir: '/home/stale',
        version: '1.0',
        commitHash: 'old',
        buildTime: '2025-01-01',
        // Past the freshness TTL so fetchWorkerInfo will fire an RPC.
        updatedAt: Date.now() - 5 * 60 * 1000,
      })

      const store = createWorkerInfoStore()
      const observed: (string | null | undefined)[] = []
      createEffect(() => {
        observed.push(store.workerInfo(id)?.homeDir)
      })
      // TWO observations, and the first is the cold answer. `workerInfo` is
      // synchronous, so the effect runs once before the persisted row has
      // been read and once after this worker's revision signal announces it
      // -- which is precisely the reactive notification this test exists to
      // prove is still live.
      await vi.waitFor(() => expect(observed).toEqual([undefined, '/home/stale']))

      mockGetWorkerSystemInfo.mockResolvedValueOnce(
        makeRespFor(id, { homeDir: '/home/fresh' }),
      )
      await store.fetchWorkerInfo(id)
      await flush()

      // Subscriber observed the post-fetch value: the non-reactive
      // hydration cache did not block the reactive `infoMap` write.
      expect(observed).toEqual([undefined, '/home/stale', '/home/fresh'])
    })
  })

  it('makes fetchWorkerInfo populate the hydrated cache so a later workerInfo() read survives a storage wipe', async () => {
    // The `hydrated` cache is shared between workerInfo() and
    // fetchWorkerInfo. A successful fetch must seed the cache so a
    // subsequent workerInfo() — say, after a sweep wiped the row
    // — still surfaces the prior result instead of re-hitting
    // storage and observing the gap. Pairs with the in-memory
    // short-circuit test below, which covers the reactive infoMap;
    // this one specifically covers the non-reactive hydration cache.
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      clearWorkerInfo(id)
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id))

      const store = createWorkerInfoStore()
      await store.fetchWorkerInfo(id)

      // Wipe the stored row. workerInfo() must still return the value
      // (it goes through `infoMap` first, which is reactive and held).
      clearWorkerInfo(id)
      expect(store.workerInfo(id)?.homeDir).toBe(`/home/${id}`)
      dispose()
    })
  })

  it('makes fetchWorkerInfo short-circuit on the in-memory map without re-reading storage', async () => {
    // The warm path: an entry that's already in the reactive `infoMap`
    // (a sibling dialog just fetched it) must not trigger a stored read
    // — the in-memory check happens first. The `clearWorkerInfo`
    // call between the two fetches pins this: if the code re-reads
    // storage, the second fetch would fall through to the RPC.
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      clearWorkerInfo(id)
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id))

      const store = createWorkerInfoStore()
      await store.fetchWorkerInfo(id)
      expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1)

      // Wipe the stored row. The in-memory map is the only remaining
      // source of truth for this id.
      clearWorkerInfo(id)

      const info = await store.fetchWorkerInfo(id)
      expect(info?.homeDir).toBe(`/home/${id}`)
      // No second RPC — the in-memory check returned first.
      expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  it('does not subscribe a reactive caller of fetchWorkerInfo to infoMap (untrack guard)', async () => {
    // A `createEffect` that awaits `fetchWorkerInfo` would otherwise
    // pick up an implicit subscription via the in-memory check — every
    // subsequent infoMap mutation (including writes for unrelated ids)
    // would re-run the effect. The `untrack(infoMap)` read inside
    // fetchWorkerInfo prevents that.
    await inRoot(async () => {
      const id = uniqueWorkerId()
      const other = uniqueWorkerId()
      clearWorkerInfo(id)
      clearWorkerInfo(other)
      mockGetWorkerSystemInfo
        .mockResolvedValueOnce(makeRespFor(id))
        .mockResolvedValueOnce(makeRespFor(other))

      const store = createWorkerInfoStore()
      let runs = 0
      createEffect(() => {
        runs++
        void store.fetchWorkerInfo(id)
      })
      await flush()
      // Effect ran once (mount). The first fetchWorkerInfo wrote to
      // infoMap; if that read subscribed via tracked-infoMap, the
      // effect would re-fire.
      expect(runs).toBe(1)

      // A second fetch for an unrelated id also writes to infoMap.
      await store.fetchWorkerInfo(other)
      await flush()
      // Untracked: the effect must NOT re-fire.
      expect(runs).toBe(1)
    })
  })

  it('does NOT cache null reads in workerInfo() — a sibling store writing to storage is visible on the next call', async () => {
    // Regression: an earlier revision cached null returns from the
    // stored probe in a per-store `hydrated` Map forever. Once a
    // store had observed "no cached info" for a worker id, a sibling
    // store's successful fetchWorkerInfo (which writes the row)
    // could not reach the original store's read — the poisoned null
    // pinned `workerInfo(id) === null` for the lifetime of the store.
    // The fix caches only positive hits; negative reads re-check
    // storage on every call.
    await inRoot(async () => {
      const id = uniqueWorkerId()
      clearWorkerInfo(id)
      const storeA = createWorkerInfoStore()
      // First read sees nothing — the poisoned-null bug would cache
      // this verdict forever.
      expect(storeA.workerInfo(id)).toBeNull()

      // Sibling write to storage (simulating storeB.fetchWorkerInfo
      // landing while storeA was idle).
      const fresh = {
        name: 'sibling-write',
        os: 'linux' as const,
        arch: 'x64',
        homeDir: '/home/sibling',
        version: '1.0',
        commitHash: 'feed',
        buildTime: '2026-05-01',
        updatedAt: Date.now(),
      }
      setWorkerInfo(id, fresh)

      // storeA must now see the sibling-written value. Polled, because the
      // re-read is asynchronous; the invariant is that it happens AT ALL --
      // a cached null would pin `workerInfo(id)` at null forever.
      await vi.waitFor(() => expect(storeA.workerInfo(id)?.homeDir).toBe('/home/sibling'))
    })
  })

  // THE LATE-FILL GUARD. `workerInfo()` starts a persisted read and answers
  // null for now, so a fetch can land while that read is still in flight -- and
  // the fetch is newer than anything on disk BY CONSTRUCTION. The stored row
  // must lose.
  //
  // What this pins is the PUBLISHING CHANNEL, which is where the mistake is
  // easy to make: a late read that published through `infoMap` -- the obvious
  // reading of "so the rows re-render" -- would replace the fetched value with
  // the older stored one. It publishes through the worker's own revision signal
  // instead, and `workerInfo` reads `infoMap` ahead of it.
  //
  // The read is held open by hand. Left to real timing the fetch is the slower
  // of the two -- it reads the same row before it decides to spend an RPC -- so
  // this ordering would never occur here.
  it('drops a persisted read that lands after a fresher fetch', async () => {
    await inRoot(async () => {
      const id = uniqueWorkerId()
      const held = deferred<WorkerInfo | null>()
      const read = vi.spyOn(workerInfoCache, 'getWorkerInfo').mockReturnValueOnce(held.promise)

      const store = createWorkerInfoStore()
      const observed: (string | null | undefined)[] = []
      createEffect(() => observed.push(store.workerInfo(id)?.homeDir ?? null))
      await flush()
      expect(observed).toEqual([null])

      // The fetch overtakes the held read. Only this call reaches the real
      // reader, which is what `mockReturnValueOnce` leaves behind.
      read.mockRestore()
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id, { homeDir: '/home/fresh' }))
      await store.fetchWorkerInfo(id)
      await flush()
      expect(observed).toEqual([null, '/home/fresh'])

      // The read finally answers, with what was on disk BEFORE the fetch.
      held.resolve({
        name: 'stale-on-disk',
        os: 'linux',
        arch: 'x64',
        homeDir: '/home/stale',
        version: '1.0',
        commitHash: 'old',
        buildTime: '2025-01-01',
        updatedAt: Date.now() - 5 * 60 * 1000,
      })
      await flush()
      await flush()

      // Unchanged, and NOT re-notified: a third entry here would be a
      // re-render of every row showing this worker, for the same value.
      expect(observed).toEqual([null, '/home/fresh'])
      expect(store.workerInfo(id)?.homeDir).toBe('/home/fresh')
    })
  })

  it('never writes to infoMap on workerInfo() reads, so subscribers to unrelated entries stay quiet', async () => {
    // Storage-hydrated reads route through a non-reactive cache.
    // A subscriber tracking `getHomeDir(unrelated)` (an entry the read
    // never touches) must not re-fire when an unrelated worker is hydrated
    // — otherwise a workspace full of tabs reading per-id `workerInfo`
    // cascade-notifies every other consumer on initial render.
    await inRoot(async () => {
      const id = uniqueWorkerId()
      const unrelated = uniqueWorkerId()
      setWorkerInfo(id, {
        name: 'persisted',
        os: 'linux',
        arch: 'x64',
        homeDir: '/home/persisted',
        version: '1.2',
        commitHash: 'abc',
        buildTime: '2026-02-01',
        updatedAt: Date.now(),
      })

      const store = createWorkerInfoStore()
      let unrelatedRuns = 0
      createEffect(() => {
        void store.getHomeDir(unrelated)
        unrelatedRuns++
      })
      await flush()
      expect(unrelatedRuns).toBe(1)

      // Hydrating THIS worker must not re-fire the unrelated subscriber, and
      // repeated reads must not either: the persisted row lands in a
      // non-reactive cache plus a revision signal scoped to its own id, never
      // in `infoMap`, whose identity every consumer shares.
      await vi.waitFor(() => expect(store.workerInfo(id)?.homeDir).toBe('/home/persisted'))
      expect(store.workerInfo(id)?.homeDir).toBe('/home/persisted')
      expect(store.workerInfo(id)?.homeDir).toBe('/home/persisted')
      await flush()
      expect(unrelatedRuns).toBe(1)
    })
  })
})

// THE CONTRACT `WorkspaceTabTree` RESTS ON, pinned at the store rather than at
// the component that consumes it.
//
// `workersProjection` builds `{ id, info: workerInfo(id) }` per worker and gates
// its own recompute on `workerProjectionsEqual`. So a worker's info changing
// must make the OLD and NEW reads compare UNEQUAL -- otherwise the memo keeps
// its previous value, `buildTree` never re-runs, and the tree shows the stale
// record. That is the exact freeze the memo's comment records fixing: every row
// reads `homeDir` to shorten its directory, and the system info arrives on its
// own RPC after the first paint.
//
// It holds today because `workerInfo` answers with a plain record and each write
// installs a new one. It would STOP holding the moment the store handed out a
// live reference into its own state -- both sides of the comparison would then
// be the same object, every field would compare equal, and the tree would freeze
// with nothing to show for it.
describe('workerInfo feeds a projection that can tell a change happened', () => {
  it('compares unequal after the worker info changes', async () => {
    await createRoot(async (dispose) => {
      const id = uniqueWorkerId()
      // ONE store, because that is what `workersProjection` holds: a single
      // `workerInfoFn` it calls before and after. Two instances would compare
      // two separate caches and could not see a shared reference at all.
      const store = createWorkerInfoStore()

      // The first reading arrives from disk, which is how a worker's info shows
      // up before any RPC. Stamped past the freshness window, so the fetch below
      // actually spends its round trip instead of answering from the row.
      setWorkerInfo(id, {
        name: `worker-${id}`,
        os: 'linux',
        arch: 'x64',
        homeDir: '/home/before',
        version: '1.0.0',
        commitHash: 'deadbeef',
        buildTime: '2026-01-01',
        updatedAt: Date.now() - 10 * 60_000,
      })
      expect(store.workerInfo(id)).toBeNull()
      await flush()
      const before = store.workerInfo(id)
      expect(before?.homeDir).toBe('/home/before')

      // The system-info RPC then lands with a different home directory, which is
      // the case the tree froze on: every row shortens its directory with it.
      mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id, { homeDir: '/home/after' }))
      const after = await store.fetchWorkerInfo(id)
      expect(after?.homeDir).toBe('/home/after')

      expect(
        workerProjectionsEqual([
          { id, info: before },
        ], [
          { id, info: after },
        ]),
        'the projection must see the change, or the tab tree freezes on the stale record',
      ).toBe(false)
      dispose()
    })
  })

  it('refreshes freshness TTL on an expired equal refetch without notifying subscribers or repeating RPCs', async () => {
    let now = Date.parse('2026-12-01T00:00:00Z')
    const nowSpy = vi.spyOn(Date, 'now').mockImplementation(() => now)
    try {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        const payload = makeRespFor(id, { sshHostsEnabled: true, sshAvailable: true })
        mockGetWorkerSystemInfo
          .mockResolvedValueOnce(payload)
          .mockResolvedValueOnce(payload)
          .mockResolvedValueOnce(makeRespFor(id, { sshHostsEnabled: false, sshAvailable: true }))

        const store = createWorkerInfoStore()
        await store.fetchWorkerInfo(id)
        expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(1)

        let notifications = 0
        createEffect(() => {
          void store.workerInfo(id)
          notifications++
        })
        expect(notifications).toBe(1)

        // Advance past FRESH_TTL_MS (60s) and refetch identical payload.
        now += 65_000
        await store.fetchWorkerInfo(id)
        expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(2)
        // Identical system info must not re-notify reactive subscribers.
        expect(notifications).toBe(1)

        // Subsequent fetch 1s later must hit the refreshed freshness window instead of firing a 3rd RPC.
        now += 1_000
        await store.fetchWorkerInfo(id)
        expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(2)

        // After another TTL expiration, a capability change (sshHostsEnabled: true -> false) updates and notifies.
        now += 65_000
        const updated = await store.fetchWorkerInfo(id)
        expect(mockGetWorkerSystemInfo).toHaveBeenCalledTimes(3)
        expect(updated?.sshHostsEnabled).toBe(false)
        expect(store.workerInfo(id)?.sshHostsEnabled).toBe(false)
        expect(notifications).toBe(2)

        dispose()
      })
    }
    finally {
      nowSpy.mockRestore()
    }
  })

  describe('sync worker-name cache (KEY_WORKER_NAMES)', () => {
    it('keeps fallback names across reloads without creating Worker info or replacing a reported name', async () => {
      await inRoot(async () => {
        setStorageAccountForTests('ssh-fallbacks')
        const id = uniqueWorkerId()
        const other = uniqueWorkerId()
        const store = createWorkerInfoStore()
        store.applyIdentity(other, 'Renamed Worker')
        store.cacheMissingNames(new Map([
          [id, '  Build box  '],
          [other, 'Old SSH label'],
          ['empty', '  '],
          ['__proto__', 'Invalid'],
        ]))
        expect(localStorageGet(KEY_WORKER_NAMES)).toEqual({ [id]: 'Build box', [other]: 'Renamed Worker' })
        const reloaded = createWorkerInfoStore()
        expect(reloaded.getName(id)).toBe('Build box')
        expect(reloaded.workerInfo(id)).toBeNull()
        expect(await getWorkerInfo(id)).toBeNull()
        setStorageAccountForTests('different-account')
        expect(reloaded.getName(id)).toBe('')
        setStorageAccountForTests('ssh-fallbacks')
        expect(reloaded.getName(id)).toBe('Build box')
        reloaded.pruneNames(new Set([other]))
        expect(reloaded.getName(id)).toBe('')
        expect(localStorageGet(KEY_WORKER_NAMES)).toEqual({ [other]: 'Renamed Worker' })
      })
    })

    it('lets the Worker report its own name while the gateway supplies a fallback', async () => {
      await inRoot(async () => {
        setStorageAccountForTests('ssh-pending')
        const id = uniqueWorkerId()
        const store = createWorkerInfoStore()
        const rpc = deferred<ReturnType<typeof makeRespFor>>()
        mockGetWorkerSystemInfo.mockReturnValueOnce(rpc.promise)
        const pending = store.fetchWorkerInfo(id, { force: true })
        await vi.waitFor(() => expect(mockGetWorkerSystemInfo).toHaveBeenCalledOnce())
        store.cacheMissingNames(new Map([[id, 'SSH alias']]))
        expect(store.getName(id)).toBe('SSH alias')
        rpc.resolve(makeRespFor(id, { name: 'Worker name' }))
        await pending
        expect(store.getName(id)).toBe('Worker name')
        expect(localStorageGet(KEY_WORKER_NAMES)).toEqual({ [id]: 'Worker name' })
      })
    })

    it('serves cached worker names synchronously on frame 0 and isolates accounts', async () => {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        setStorageAccountForTests('user-a')
        localStorageSet(KEY_WORKER_NAMES, { [id]: 'Studio Mac' })

        const store = createWorkerInfoStore()
        expect(store.getName(id)).toBe('Studio Mac')
        expect(store.workerInfo(id)).toBeNull()

        // Switching accounts replaces the cached names and never leaks user-a's entry.
        setStorageAccountForTests('user-b')
        expect(store.getName(id)).toBe('')
        localStorageSet(KEY_WORKER_NAMES, { [id]: 'Linux Workstation' })
        const storeB = createWorkerInfoStore()
        expect(storeB.getName(id)).toBe('Linux Workstation')

        setStorageAccountForTests('user-a')
        expect(store.getName(id)).toBe('Studio Mac')
        dispose()
      })
    })

    it('persists fetched names, applies live renames ahead of stale disk info, and prunes removed workers', async () => {
      await createRoot(async (dispose) => {
        const idA = uniqueWorkerId()
        const idB = uniqueWorkerId()
        setStorageAccountForTests('user-cache')

        mockGetWorkerSystemInfo
          .mockResolvedValueOnce(makeRespFor(idA, { name: 'Alpha' }))
          .mockResolvedValueOnce(makeRespFor(idB, { name: 'Beta' }))

        const store = createWorkerInfoStore()
        await store.fetchWorkerInfo(idA)
        await store.fetchWorkerInfo(idB)
        expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)).toEqual({
          [idA]: 'Alpha',
          [idB]: 'Beta',
        })

        // Live rename updates reactive state, sync cache, and persisted WorkerInfo.
        store.applyIdentity(idA, 'Alpha Renamed')
        expect(store.getName(idA)).toBe('Alpha Renamed')
        expect(store.workerInfo(idA)?.name).toBe('Alpha Renamed')
        expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)).toEqual({
          [idA]: 'Alpha Renamed',
          [idB]: 'Beta',
        })

        // Pruning drops absent workers; removeName removes the last one cleanly.
        store.pruneNames(new Set([idA]))
        expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)).toEqual({
          [idA]: 'Alpha Renamed',
        })
        store.removeName(idA)
        expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)).toBeUndefined()
        dispose()
      })
    })

    it('preserves a live rename when a stale persisted WorkerInfo read lands afterwards', async () => {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        setStorageAccountForTests('user-stale-race')
        setWorkerInfo(id, {
          name: 'Stale Disk Name',
          os: 'linux',
          arch: 'amd64',
          homeDir: '/home/dev',
          version: '1.0.0',
          commitHash: 'abc',
          buildTime: '2026-01-01',
          updatedAt: Date.now() - 60_000,
        })

        const store = createWorkerInfoStore()
        // Trigger the async persisted read, then apply a live rename before the read resolves.
        expect(store.workerInfo(id)).toBeNull()
        store.applyIdentity(id, 'Fresh Live Name')
        await flush()

        expect(store.getName(id)).toBe('Fresh Live Name')
        expect(store.workerInfo(id)?.name).toBe('Fresh Live Name')
        dispose()
      })
    })

    it('keeps a live rename when an earlier in-flight fetchWorkerInfo resolves and clears info on removeName', async () => {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        setStorageAccountForTests('user-inflight-rename')
        let resolveRpc!: (v: ReturnType<typeof makeRespFor>) => void
        mockGetWorkerSystemInfo.mockImplementationOnce(() => new Promise((r) => {
          resolveRpc = r
        }))

        const store = createWorkerInfoStore()
        const pending = store.fetchWorkerInfo(id, { force: true })
        await vi.waitFor(() => {
          expect(resolveRpc).toBeTypeOf('function')
        })
        store.applyIdentity(id, 'Renamed In Flight')
        resolveRpc(makeRespFor(id, { name: 'Old RPC Name', os: 'darwin' }))
        const fetched = await pending

        expect(fetched?.name).toBe('Renamed In Flight')
        expect(fetched?.os).toBe('darwin')
        expect(store.getName(id)).toBe('Renamed In Flight')
        expect(store.workerInfo(id)?.name).toBe('Renamed In Flight')

        store.removeName(id)
        expect(store.getName(id)).toBe('')
        expect(store.workerInfo(id)).toBeNull()
        expect(store.getName('toString')).toBe('')
        dispose()
      })
    })

    it('adopts WorkerIdentityState via applyIdentity and blocks stale in-flight GetWorkerSystemInfo even when cached name matches', async () => {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        setStorageAccountForTests('user-identity-epoch')
        mockGetWorkerSystemInfo.mockResolvedValueOnce(makeRespFor(id, { name: 'Canonical Box', os: 'linux' }))

        const store = createWorkerInfoStore()
        await store.fetchWorkerInfo(id, { force: true })
        expect(store.getName(id)).toBe('Canonical Box')

        let resolveStale!: (v: ReturnType<typeof makeRespFor>) => void
        mockGetWorkerSystemInfo.mockImplementationOnce(() => new Promise((r) => {
          resolveStale = r
        }))
        const staleFetch = store.fetchWorkerInfo(id, { force: true })
        await vi.waitFor(() => {
          expect(resolveStale).toBeTypeOf('function')
        })

        // WorkerIdentityState arrives with the same name already in cache;
        // bumping the mutation epoch still protects against the stale RPC.
        store.applyIdentity(id, 'Canonical Box')
        resolveStale(makeRespFor(id, { name: 'Stale Pre-Rename Name', os: 'linux' }))
        const fetched = await staleFetch

        expect(fetched?.name).toBe('Canonical Box')
        expect(store.getName(id)).toBe('Canonical Box')
        expect(store.workerInfo(id)?.name).toBe('Canonical Box')

        // Live WorkerIdentityState rename updates both namesByWorker and infoByWorker.
        store.applyIdentity(id, 'Live Identity Name')
        expect(store.getName(id)).toBe('Live Identity Name')
        expect(store.workerInfo(id)?.name).toBe('Live Identity Name')
        expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)?.[id]).toBe('Live Identity Name')
        dispose()
      })
    })

    it('overlays pending workerMetaSync renames on workerInfo() and getName() without waking unrelated workers', async () => {
      await createRoot(async (dispose) => {
        const idA = uniqueWorkerId()
        const idB = uniqueWorkerId()
        setStorageAccountForTests('user-meta-overlay')
        mockGetWorkerSystemInfo
          .mockResolvedValueOnce(makeRespFor(idA, { name: 'Alpha' }))
          .mockResolvedValueOnce(makeRespFor(idB, { name: 'Beta' }))

        const rpc = deferred<void>()
        const metaSync = createWorkerMetaSyncRegistry({
          send: async (_workerId, entries) => {
            await rpc.promise
            return entries.map(() => ({
              kind: 'rejected' as const,
              reason: new Error('denied'),
            }))
          },
        })
        const store = createWorkerInfoStore({ metaSync })
        await store.fetchWorkerInfo(idA, { force: true })
        await store.fetchWorkerInfo(idB, { force: true })

        let bRuns = 0
        createEffect(() => {
          void store.workerInfo(idB)?.name
          bRuns++
        })
        await flush()
        expect(bRuns).toBe(1)

        const pending = metaSync.engineFor(idA).commit({ kind: 'renameWorker', name: 'Alpha Speculative' })
        expect(store.getName(idA)).toBe('Alpha Speculative')
        expect(store.workerInfo(idA)?.name).toBe('Alpha Speculative')
        expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)?.[idA]).toBe('Alpha')
        await flush()
        expect(bRuns).toBe(1)

        rpc.resolve()
        await pending
        expect(store.getName(idA)).toBe('Alpha')
        expect(store.workerInfo(idA)?.name).toBe('Alpha')
        metaSync.resetAll()
        dispose()
      })
    })
  })

  describe('worker appearance caching and sync', () => {
    it('hydrates appearance synchronously from KEY_WORKER_APPEARANCES on cold start and prunes deregistered workers', async () => {
      await inRoot(async () => {
        const idA = uniqueWorkerId()
        const idB = uniqueWorkerId()
        setStorageAccountForTests('user-appearance-hydrate')
        localStorageSet(KEY_WORKER_APPEARANCES, {
          [idA]: { icon: 'os:macos', color: WorkerColor.TEAL },
          [idB]: { icon: 'lucide:rocket', color: WorkerColor.ORANGE },
        })

        const store = createWorkerInfoStore()
        expect(store.getAppearance(idA)).toEqual({ icon: 'os:macos', color: WorkerColor.TEAL })
        expect(store.getAppearance(idB)).toEqual({ icon: 'lucide:rocket', color: WorkerColor.ORANGE })

        store.pruneNames(new Set([idA]))
        expect(store.getAppearance(idA)).toEqual({ icon: 'os:macos', color: WorkerColor.TEAL })
        expect(store.getAppearance(idB)).toBeNull()
        expect(localStorageGet<Record<string, unknown>>(KEY_WORKER_APPEARANCES)?.[idB]).toBeUndefined()
      })
    })

    it('blocks stale in-flight GetWorkerSystemInfo from clobbering a newer applyIdentity appearance edit', async () => {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        setStorageAccountForTests('user-appearance-race')
        const rpc = deferred<ReturnType<typeof makeRespFor>>()
        mockGetWorkerSystemInfo.mockImplementationOnce(() => rpc.promise)

        const store = createWorkerInfoStore()
        const fetchPromise = store.fetchWorkerInfo(id, { force: true })

        store.applyIdentity(id, { icon: 'lucide:cpu', color: WorkerColor.INDIGO })
        rpc.resolve(makeRespFor(id, { name: 'GPU Box', icon: 'os:linux', color: WorkerColor.RED }))
        await fetchPromise

        expect(store.getAppearance(id)).toEqual({ icon: 'lucide:cpu', color: WorkerColor.INDIGO })
        expect(store.workerInfo(id)?.icon).toBe('lucide:cpu')
        expect(store.workerInfo(id)?.color).toBe(WorkerColor.INDIGO)
        dispose()
      })
    })

    it('overlays pending workerMetaSync appearance updates at 0 ms and rolls back on rejection', async () => {
      await createRoot(async (dispose) => {
        const idA = uniqueWorkerId()
        setStorageAccountForTests('user-appearance-overlay')
        mockGetWorkerSystemInfo.mockResolvedValueOnce(
          makeRespFor(idA, { name: 'Alpha', icon: 'os:linux', color: WorkerColor.GREEN }),
        )

        const rpc = deferred<void>()
        const metaSync = createWorkerMetaSyncRegistry({
          send: async (_workerId, entries) => {
            await rpc.promise
            return entries.map(() => ({ kind: 'rejected' as const, reason: new Error('rejected') }))
          },
        })
        const store = createWorkerInfoStore({ metaSync })
        await store.fetchWorkerInfo(idA, { force: true })
        expect(store.getAppearance(idA)).toEqual({ icon: 'os:linux', color: WorkerColor.GREEN })

        const pending = metaSync.engineFor(idA).commit({
          kind: 'updateWorkerAppearance',
          icon: 'lucide:flame',
          color: WorkerColor.RED,
        })
        expect(store.getAppearance(idA)).toEqual({ icon: 'lucide:flame', color: WorkerColor.RED })
        expect(store.workerInfo(idA)?.icon).toBe('lucide:flame')

        rpc.resolve()
        await pending
        expect(store.getAppearance(idA)).toEqual({ icon: 'os:linux', color: WorkerColor.GREEN })
        metaSync.resetAll()
        dispose()
      })
    })

    it('keeps fresh remote display name when only appearance mutated during an in-flight GetWorkerSystemInfo', async () => {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        setStorageAccountForTests('user-per-field-epoch')
        localStorageSet(KEY_WORKER_NAMES, { [id]: 'Stale Cached Name' })

        const rpc = deferred<ReturnType<typeof makeRespFor>>()
        mockGetWorkerSystemInfo.mockImplementationOnce(() => rpc.promise)

        const store = createWorkerInfoStore()
        const fetchPromise = store.fetchWorkerInfo(id, { force: true })

        // Mutate appearance ONLY while the fetch is in flight.
        store.applyIdentity(id, { icon: 'lucide:rocket', color: WorkerColor.BLUE })
        rpc.resolve(makeRespFor(id, { name: 'Fresh Remote Name', icon: 'os:linux', color: WorkerColor.RED }))
        await fetchPromise

        // Appearance edit wins over stale RPC appearance, AND fresh remote name is NOT clobbered by stale KEY_WORKER_NAMES.
        expect(store.getName(id)).toBe('Fresh Remote Name')
        expect(store.getAppearance(id)).toEqual({ icon: 'lucide:rocket', color: WorkerColor.BLUE })
        expect(store.workerInfo(id)?.name).toBe('Fresh Remote Name')
        expect(store.workerInfo(id)?.icon).toBe('lucide:rocket')
        dispose()
      })
    })

    it('combines back-to-back cold-cache partial applyIdentity calls without reverting the earlier field', async () => {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        setStorageAccountForTests('user-cold-partial-identity')
        setWorkerInfo(id, {
          name: 'Original Name',
          icon: 'os:linux',
          color: WorkerColor.RED,
          os: 'linux',
          arch: 'x64',
          homeDir: '/home/dev',
          version: '1.0.0',
          commitHash: 'abc',
          commitTime: '',
          branch: '',
          buildTime: '',
          sshHostsEnabled: false,
          sshAvailable: false,
          sshManaged: false,
          updatedAt: Date.now(),
        })

        // Fresh cold-cache store: infoByWorker[id] is empty while IDB holds the record.
        const store = createWorkerInfoStore()
        store.applyIdentity(id, { name: 'Updated Name' })
        store.applyIdentity(id, { icon: 'lucide:flame', color: WorkerColor.ORANGE })
        await flush()

        const persisted = await getWorkerInfo(id)
        expect(persisted?.name).toBe('Updated Name')
        expect(persisted?.icon).toBe('lucide:flame')
        expect(persisted?.color).toBe(WorkerColor.ORANGE)
        expect(store.workerInfo(id)?.name).toBe('Updated Name')
        expect(store.workerInfo(id)?.icon).toBe('lucide:flame')
        expect(store.workerInfo(id)?.color).toBe(WorkerColor.ORANGE)
        dispose()
      })
    })

    it('bumps appearance epoch on cold-cache cross-tab storage sync so an in-flight fetch cannot overwrite it', async () => {
      await createRoot(async (dispose) => {
        const id = uniqueWorkerId()
        setStorageAccountForTests('user-cold-cross-tab-sync')
        const rpc = deferred<ReturnType<typeof makeRespFor>>()
        mockGetWorkerSystemInfo.mockImplementationOnce(() => rpc.promise)

        const store = createWorkerInfoStore()
        const fetchPromise = store.fetchWorkerInfo(id, { force: true })

        // Simulate a sibling tab updating KEY_WORKER_APPEARANCES while infoByWorker[id] is still cold.
        const storedKey = storedKeyFor(KEY_WORKER_APPEARANCES)!
        const peer = new BroadcastChannel('leapmux:browser-storage')
        try {
          peer.postMessage({
            from: 'sibling-tab',
            changes: [{
              k: storedKey,
              v: { [id]: { icon: 'lucide:cpu', color: WorkerColor.TEAL } },
            }],
          })
          await vi.waitFor(() => {
            expect(store.getAppearance(id)).toEqual({ icon: 'lucide:cpu', color: WorkerColor.TEAL })
          })
        }
        finally {
          peer.close()
        }

        rpc.resolve(makeRespFor(id, { name: 'GPU Box', icon: 'os:linux', color: WorkerColor.RED }))
        await fetchPromise

        expect(store.getAppearance(id)).toEqual({ icon: 'lucide:cpu', color: WorkerColor.TEAL })
        expect(store.workerInfo(id)?.icon).toBe('lucide:cpu')
        expect(store.workerInfo(id)?.color).toBe(WorkerColor.TEAL)
        dispose()
      })
    })

    it('clears the singleton workerInfoStore when afterStorageAccount test reset hooks run', () => {
      const id = uniqueWorkerId()
      setStorageAccountForTests('user-singleton-reset')
      workerInfoStore.applyIdentity(id, { name: 'Leaked Box', icon: 'lucide:rocket', color: WorkerColor.BLUE })
      expect(workerInfoStore.getName(id)).toBe('Leaked Box')
      expect(workerInfoStore.getAppearance(id)).toEqual({ icon: 'lucide:rocket', color: WorkerColor.BLUE })

      setStorageAccountForTests('user-singleton-reset-clean')
      runTestResetHooks('afterStorageAccount')
      expect(workerInfoStore.getName(id)).toBe('')
      expect(workerInfoStore.getAppearance(id)).toBeNull()
    })
  })
})
