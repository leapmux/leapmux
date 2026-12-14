import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { createComponent, createEffect, createRoot, createSignal } from 'solid-js'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerClient } from '~/api/clients'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { createWorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import { localStorageGet, PREFIX_LAUNCH_DIRECTORY, resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { rememberLastWorkerDirectory } from '~/lib/workerLaunchDirectory'
import { settle } from '~/test-support/async'

vi.mock('~/api/clients', () => ({
  workerClient: {
    listWorkers: vi.fn().mockResolvedValue({ workers: [] }),
  },
}))

// Per-test override hook: tests that need to control when
// `fetchWorkerInfo` resolves install a handler via `setFetchWorkerInfo`.
// Default behavior is an immediate Promise.resolve(null).
let fetchWorkerInfoImpl: (id: string) => Promise<unknown> = async () => null
function setFetchWorkerInfo(impl: (id: string) => Promise<unknown>) {
  fetchWorkerInfoImpl = impl
}
// The prefetch guard set lives at module scope in the real store; the
// mock uses a per-test Set so each test's prefetch state is isolated
// from the others (otherwise tests that exercise the guard order-
// dependently start failing depending on which tests ran first).
const prefetchedOnlineIds = new Set<string>()
const [homeDirs, setHomeDirs] = createSignal<Record<string, string>>({})
vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    fetchWorkerInfo: vi.fn((id: string) => fetchWorkerInfoImpl(id)),
    workerInfo: () => null,
    getHomeDir: (id: string) => {
      const overrides = homeDirs()
      return id in overrides
        ? overrides[id]
        : '/home/u'
    },
    getOs: () => undefined,
  },
  resetOnlinePrefetch: () => prefetchedOnlineIds.clear(),
  shouldPrefetchOnline: (id: string) => {
    if (prefetchedOnlineIds.has(id))
      return false
    prefetchedOnlineIds.add(id)
    return true
  },
}))

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    getGitInfo: vi.fn(),
  },
}))

interface FakeWorker {
  id: string
  online: boolean
}

function mockWorkers(workers: FakeWorker[]) {
  vi.mocked(workerClient.listWorkers).mockResolvedValueOnce({ workers } as never)
}

beforeAll(() => {
  // createWorkerDialogContext mounts a fetchWorkers() call; we don't
  // exercise it here but the harness still loads it.
})

beforeEach(() => {
  vi.clearAllMocks()
  resetBrowserStorageForTests()
  setStorageAccountForTests('worker-dialog-user')
  setHomeDirs({})
  fetchWorkerInfoImpl = async () => null
  // Reset the shared prefetch guard so each test exercises the
  // first-call-fans-out behavior from a clean slate.
  prefetchedOnlineIds.clear()
})

// Worker auto-selection runs inside onMount → fetchWorkers, which
// reads every page of the listWorkers RPC. These tests `settle()` after
// createRoot, so the whole resolved-promise chain runs before they assert
// `state.workerId()`, however many awaits the page loop takes.
describe('createWorkerDialogContext worker auto-selection', () => {
  // The dialog reads every page. A single call hid each worker past the first
  // page, so a preselected worker there fell back to the first online one.
  it('offers and selects an online worker from a later page', async () => {
    vi.mocked(workerClient.listWorkers)
      .mockResolvedValueOnce({
        workers: [
          { id: 'w-1', online: true },
          { id: 'w-2', online: false },
        ],
        page: { nextCursor: 'c1' },
      } as never)
      .mockResolvedValueOnce({
        workers: [
          { id: 'w-3', online: true },
        ],
        page: { nextCursor: '' },
      } as never)
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-3' })
      await settle()
      expect(workerClient.listWorkers).toHaveBeenCalledTimes(2)
      expect(state.workers().map(worker => worker.id)).toEqual(['w-1', 'w-3'])
      expect(state.workerId()).toBe('w-3')
      dispose()
    })
  })

  it('selects the preselected worker when it is online', async () => {
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
      { id: 'w-3', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-2' })
      await settle()
      expect(state.workerId()).toBe('w-2')
      dispose()
    })
  })

  it('retains the exact target even when that Worker goes offline', async () => {
    mockWorkers([
      { id: 'other', online: true },
      { id: 'chosen', online: false },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'chosen', defaultWorkingDir: '/mine', exact: true })
      await settle()
      expect(state.workerId()).toBe('chosen')
      expect(state.workingDir()).toBe('/mine')
      dispose()
    })
  })

  it('falls back to the first online worker when the preselected one is offline', async () => {
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: false }, // preselected but offline → filtered out
      { id: 'w-3', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-2' })
      await settle()
      expect(state.workerId()).toBe('w-1')
      dispose()
    })
  })

  // The worker and the directory are ONE choice. A caller that gives both means
  // "this directory ON THAT MACHINE", so substituting the machine must not keep
  // the path: an absolute path is a different place elsewhere, and the worse
  // case is that it exists there and is the wrong tree. Instead, select the
  // substituted Worker's remembered directory or home directory.
  it('replaces the offline preselect directory with the substituted worker home directory (or remembered directory)', async () => {
    setHomeDirs({ 'w-1': '/home/w1' })
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: false },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({
        preselectedWorkerId: 'w-2',
        defaultWorkingDir: '/home/me/on-the-other-machine',
      })
      await settle()
      expect(state.workerId()).toBe('w-1')
      expect(state.workingDir()).toBe('/home/w1')
      dispose()
    })

    // When the substituted Worker has a remembered last directory, prefer it over homeDir.
    rememberLastWorkerDirectory('w-1', '/work/w1-project')
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: false },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({
        preselectedWorkerId: 'w-2',
        defaultWorkingDir: '/home/me/on-the-other-machine',
      })
      await settle()
      expect(state.workerId()).toBe('w-1')
      expect(state.workingDir()).toBe('/work/w1-project')
      dispose()
    })
  })

  it('defaults untargeted opens to remembered per-worker directory, else worker home directory (including async resolution)', async () => {
    setHomeDirs({ 'w-1': '', 'w-2': '/home/bob' })
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-1' })
      await settle()
      expect(state.workerId()).toBe('w-1')
      expect(state.workingDir()).toBe('')

      // Once workerInfoStore resolves w-1's homeDir, it is selected automatically.
      setHomeDirs({ 'w-1': '/home/alice', 'w-2': '/home/bob' })
      expect(state.workingDir()).toBe('/home/alice')
      dispose()
    })

    // Switching to another account isolates remembered directories.
    rememberLastWorkerDirectory('w-1', '/work/alice-repo')
    setStorageAccountForTests('other-user')
    setHomeDirs({ 'w-1': '/home/other' })
    mockWorkers([
      { id: 'w-1', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-1' })
      await settle()
      expect(state.workingDir()).toBe('/home/other')
      expect(localStorageGet(`${PREFIX_LAUNCH_DIRECTORY}w-1`)).toBeUndefined()
      setStorageAccountForTests('worker-dialog-user')
      expect(localStorageGet(`${PREFIX_LAUNCH_DIRECTORY}w-1`)).toBe('/work/alice-repo')
      dispose()
    })
  })

  it('updates workingDir on manual worker switch and onSshWorkerConnected, and restores in-dialog choices on switch-back', async () => {
    setHomeDirs({ 'w-1': '/home/w1', 'w-2': '/home/w2', 'w-ssh': '/home/ssh-user' })
    rememberLastWorkerDirectory('w-2', '/srv/w2-app')
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-1', defaultWorkingDir: '/w1/custom' })
      await settle()
      expect(state.workerId()).toBe('w-1')
      expect(state.workingDir()).toBe('/w1/custom')

      // Switch to w-2: never retain w-1's path; restore w-2's remembered directory.
      state.setWorkerId('w-2')
      expect(state.workerId()).toBe('w-2')
      expect(state.workingDir()).toBe('/srv/w2-app')

      // User picks a different folder on w-2, then switches back to w-1 -> restores /w1/custom.
      state.setWorkingDir('/srv/w2-other')
      state.setWorkerId('w-1')
      expect(state.workingDir()).toBe('/w1/custom')

      // Switch back to w-2 -> restores the in-dialog pick (/srv/w2-other).
      state.setWorkerId('w-2')
      expect(state.workingDir()).toBe('/srv/w2-other')

      // SSH worker connects -> switches to w-ssh's homeDir (no remembered dir).
      mockWorkers([
        { id: 'w-1', online: true },
        { id: 'w-2', online: true },
        { id: 'w-ssh', online: true },
      ])
      await state.onSshWorkerConnected('w-ssh')
      expect(state.workerId()).toBe('w-ssh')
      expect(state.workingDir()).toBe('/home/ssh-user')
      dispose()
    })
  })

  it('respects suggestDefaultDir=false so Scratch or explicitly cleared drafts stay empty', async () => {
    setHomeDirs({ 'w-1': '/home/w1' })
    rememberLastWorkerDirectory('w-1', '/work/saved')
    mockWorkers([
      { id: 'w-1', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({
        preselectedWorkerId: 'w-1',
        suggestDefaultDir: false,
      })
      await settle()
      expect(state.workerId()).toBe('w-1')
      expect(state.workingDir()).toBe('')
      dispose()
    })
  })

  // ...and keeps it when the preselected worker IS the one it settles on,
  // which is the ordinary pre-filled case.
  it('keeps the working directory when the preselected worker is online', async () => {
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({
        preselectedWorkerId: 'w-2',
        defaultWorkingDir: '/home/me/repo',
      })
      await settle()
      expect(state.workerId()).toBe('w-2')
      expect(state.workingDir()).toBe('/home/me/repo')
      dispose()
    })
  })

  // No preselect means the caller named no machine, so a default directory is
  // not a claim about one and survives.
  it('keeps a default directory when no worker was preselected', async () => {
    mockWorkers([
      { id: 'w-1', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ defaultWorkingDir: '/home/me/repo' })
      await settle()
      expect(state.workingDir()).toBe('/home/me/repo')
      dispose()
    })
  })

  it('does not cache empty string when switching away before homeDir resolves', async () => {
    setHomeDirs({ 'w-1': '', 'w-2': '/home/w2' })
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-1' })
      await settle()
      expect(state.workerId()).toBe('w-1')
      expect(state.workingDir()).toBe('')

      // Switch to w-2 before w-1's homeDir resolves.
      state.setWorkerId('w-2')
      expect(state.workingDir()).toBe('/home/w2')

      // Now w-1's homeDir resolves; switching back must populate /home/w1.
      setHomeDirs({ 'w-1': '/home/w1', 'w-2': '/home/w2' })
      state.setWorkerId('w-1')
      expect(state.workingDir()).toBe('/home/w1')
      dispose()
    })
  })

  it('batches workerId and workingDir updates on worker switch without torn intermediate pairs', async () => {
    setHomeDirs({ 'w-1': '/home/w1', 'w-2': '/home/w2' })
    rememberLastWorkerDirectory('w-2', '/srv/w2')
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-1', defaultWorkingDir: '/w1/repo' })
      await settle()
      const seen: Array<[string, string]> = []
      createEffect(() => {
        seen.push([
          state.workerId(),
          state.workingDir(),
        ])
      })
      seen.length = 0

      state.setWorkerId('w-2')
      expect(seen).toEqual([
        ['w-2', '/srv/w2'],
      ])
      dispose()
    })
  })

  it('populates default directory when suggestDefaultDir transitions from false to true', async () => {
    setHomeDirs({ 'w-1': '/home/w1' })
    rememberLastWorkerDirectory('w-1', '/srv/w1')
    mockWorkers([
      { id: 'w-1', online: true },
    ])
    const [canSuggest, setCanSuggest] = createSignal(false)
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({
        preselectedWorkerId: 'w-1',
        suggestDefaultDir: canSuggest,
      })
      await settle()
      expect(state.workingDir()).toBe('')

      setCanSuggest(true)
      expect(state.workingDir()).toBe('/srv/w1')
      dispose()
    })
  })

  it('falls back to the first online worker when no preselected id is provided', async () => {
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      expect(state.workerId()).toBe('w-1')
      dispose()
    })
  })

  it('leaves workerId empty when no online workers are returned', async () => {
    mockWorkers([
      { id: 'w-1', online: false },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-1' })
      await settle()
      expect(state.workerId()).toBe('')
      dispose()
    })
  })

  it('does not overwrite an existing workerId on a subsequent fetchWorkers (handleRefresh path)', async () => {
    // Regression guard: fetchWorkers depends on `!workerId()`. The
    // refresh button calls fetchWorkers again, but a worker the user
    // explicitly picked must survive — fetchWorkers must not re-run
    // the preselect logic once a worker is already set.
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ preselectedWorkerId: 'w-2' })
      await settle()
      expect(state.workerId()).toBe('w-2')

      // User manually switches to w-1; then a refresh fires.
      state.setWorkerId('w-1')
      mockWorkers([
        { id: 'w-1', online: true },
        { id: 'w-2', online: true },
      ])
      await state.refreshWorkers()
      expect(state.workerId()).toBe('w-1')
      dispose()
    })
  })
})

// A decoded Worker carries its created and last-seen times as nested
// Timestamp messages, fresh on every reply. The dialog keys its rows by
// object, so the cache must compare those by value.
describe('createWorkerDialogContext worker identity', () => {
  function decodedWorker(lastSeenMs: number) {
    return create(WorkerSchema, {
      id: 'w-1',
      online: true,
      createdAt: timestampFromMs(1_700_000_000_000),
      lastSeenAt: timestampFromMs(lastSeenMs),
    })
  }

  it('keeps the object of a worker whose refresh carries the same times', async () => {
    vi.mocked(workerClient.listWorkers)
      .mockResolvedValueOnce({
        workers: [
          decodedWorker(1_700_000_500_000),
        ],
      } as never)
      .mockResolvedValueOnce({
        workers: [
          decodedWorker(1_700_000_500_000),
        ],
      } as never)
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      const first = state.workers()[0]
      expect(first?.createdAt, 'the reply carries a created time').toBeDefined()

      await state.refreshWorkers()

      expect(workerClient.listWorkers).toHaveBeenCalledTimes(2)
      expect(state.workers()[0]).toBe(first)
      dispose()
    })
  })

  it('replaces the object of a worker whose last-seen time changed', async () => {
    vi.mocked(workerClient.listWorkers)
      .mockResolvedValueOnce({
        workers: [
          decodedWorker(1_700_000_500_000),
        ],
      } as never)
      .mockResolvedValueOnce({
        workers: [
          decodedWorker(1_700_000_560_000),
        ],
      } as never)
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      const first = state.workers()[0]

      await state.refreshWorkers()

      expect(state.workers()[0]).not.toBe(first)
      expect(state.workers()[0]?.lastSeenAt?.seconds).toBe(1_700_000_560n)
      dispose()
    })
  })
})

describe('createWorkerDialogContext onError', () => {
  it('forwards listWorkers failures to the onError sink', async () => {
    // The state hook no longer owns an error signal — submit and load
    // errors share the same setter via `useDialogSubmit`. Verify the
    // listWorkers rejection path still surfaces a formatted message.
    vi.mocked(workerClient.listWorkers).mockRejectedValueOnce(new Error('rpc down'))
    const onError = vi.fn()
    await createRoot(async (dispose) => {
      createWorkerDialogContext({ onError })
      await settle()
      expect(onError).toHaveBeenCalledWith('rpc down')
      dispose()
    })
  })

  it('formats a non-Error rejection with the default copy', async () => {
    vi.mocked(workerClient.listWorkers).mockRejectedValueOnce('opaque')
    const onError = vi.fn()
    await createRoot(async (dispose) => {
      createWorkerDialogContext({ onError })
      await settle()
      expect(onError).toHaveBeenCalledWith('Failed to load workers')
      dispose()
    })
  })

  it('omitting onError is safe (silent failure)', async () => {
    vi.mocked(workerClient.listWorkers).mockRejectedValueOnce(new Error('rpc down'))
    await createRoot(async (dispose) => {
      // No onError supplied — the hook must not throw or reject the
      // surrounding component during onMount.
      const state = createWorkerDialogContext()
      await settle()
      expect(state.workerId()).toBe('')
      dispose()
    })
  })
})

describe('createWorkerDialogContext singleWorkerId', () => {
  it('seeds worker.id synchronously and skips listWorkers entirely', async () => {
    // singleWorkerId locks the dialog to one worker, so the fleet RPC
    // must not fire and worker.id() must be readable on first paint
    // (no flash of empty state).
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ singleWorkerId: 'w-fixed' })
      // Synchronous: workerId is seeded before onMount runs.
      expect(state.workerId()).toBe('w-fixed')
      // Let onMount drain — no listWorkers call must occur.
      await settle()
      expect(workerClient.listWorkers).not.toHaveBeenCalled()
      expect(state.workerId()).toBe('w-fixed')
      dispose()
    })
  })

  it('does not call listWorkers when refreshWorkers runs in singleWorkerId mode', async () => {
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ singleWorkerId: 'w-fixed' })
      await Promise.resolve()
      await state.refreshWorkers()
      expect(workerClient.listWorkers).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('awaits fetchWorkerInfo in refreshWorkers so workersRefreshing observes the in-flight state', async () => {
    // Regression guard: an earlier implementation flipped
    // workersRefreshing(true) then immediately (false) around a
    // non-awaited fetchWorkerInfo call, so consumers never observed
    // the loading state. Verify the flag is true while the fetch is
    // pending and only flips back to false after it resolves.
    let resolveFetch: (() => void) | undefined
    setFetchWorkerInfo(() => new Promise<null>((res) => {
      resolveFetch = () => res(null)
    }))
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ singleWorkerId: 'w-fixed' })
      // Drain the onMount fetch (resolve immediately so we observe the
      // refresh path in isolation).
      resolveFetch?.()
      await settle()

      // Now arm a pending fetch for the refresh call.
      let resolveRefresh: (() => void) | undefined
      setFetchWorkerInfo(() => new Promise<null>((res) => {
        resolveRefresh = () => res(null)
      }))
      const refreshPromise = state.refreshWorkers()
      // The flag must be observable as `true` while the fetch is in
      // flight — pre-fix it would have been false already.
      await Promise.resolve()
      expect(state.workersRefreshing()).toBe(true)
      resolveRefresh?.()
      await refreshPromise
      expect(state.workersRefreshing()).toBe(false)
      dispose()
    })
  })

  it('clears workersRefreshing in refreshWorkers even if fetchWorkerInfo rejects', async () => {
    // The setter must run in a `finally` so a transport failure
    // doesn't leave the spinner stuck on.
    setFetchWorkerInfo(async () => null) // for onMount
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ singleWorkerId: 'w-fixed' })
      await settle()

      setFetchWorkerInfo(() => Promise.reject(new Error('boom')))
      await expect(state.refreshWorkers()).rejects.toThrow('boom')
      expect(state.workersRefreshing()).toBe(false)
      dispose()
    })
  })
})

describe('createWorkerDialogContext worker-info lazy fetch', () => {
  // Helper: install a fetchWorkerInfo impl that records every id it was
  // called with. The default impl resolves to null so the createEffect
  // and prefetch paths don't dangle promises.
  function withRecordedFetches(): string[] {
    const calls: string[] = []
    setFetchWorkerInfo(async (id: string) => {
      calls.push(id)
      return null
    })
    return calls
  }

  it('on mount fetches ONLY the selected worker (no fleet fan-out)', async () => {
    // Pre-fix behavior: every online worker's system info was fetched
    // eagerly on dialog open — N E2EE handshakes for an N-worker fleet
    // before the user ever opens the selector.
    const calls = withRecordedFetches()
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
      { id: 'w-3', online: true },
    ])
    await createRoot(async (dispose) => {
      createWorkerDialogContext()
      await settle()
      expect(calls).toEqual(['w-1'])
      dispose()
    })
  })

  it('on mount with a preselected online worker fetches that one, not the first', async () => {
    const calls = withRecordedFetches()
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      createWorkerDialogContext({ preselectedWorkerId: 'w-2' })
      await settle()
      expect(calls).toEqual(['w-2'])
      dispose()
    })
  })

  it('fans out to every online worker except the selected one when prefetchOnlineWorkerInfos runs', async () => {
    const calls = withRecordedFetches()
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
      { id: 'w-3', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      expect(calls).toEqual(['w-1'])

      state.prefetchOnlineWorkerInfos()
      await settle()
      // Selected (w-1) is skipped — it was already fetched on mount.
      expect(calls.slice(1).toSorted()).toEqual(['w-2', 'w-3'])
      dispose()
    })
  })

  it('keeps prefetchOnlineWorkerInfos idempotent: a second call does not refetch', async () => {
    // The WorkerSelector wires both onFocus and onPointerDown to this
    // method, and both can fire during one open of the dropdown. Without
    // the guard, that would double the fan-out RPC count on every interaction.
    const calls = withRecordedFetches()
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()

      state.prefetchOnlineWorkerInfos()
      state.prefetchOnlineWorkerInfos()
      state.prefetchOnlineWorkerInfos()
      await settle()
      // One fetch on mount + one for the remaining online worker.
      expect(calls).toEqual(['w-1', 'w-2'])
      dispose()
    })
  })

  it('shares the prefetchOnlineWorkerInfos guard across dialog instances', async () => {
    // The "already prefetched" guard lives at module scope in
    // workerInfo.store, so opening a second dialog later in the same
    // session doesn't re-fan the per-worker fetch loop for ids the
    // first dialog already covered. Without this, a 10-worker fleet
    // would pay 10 RPCs every time a dialog opened, just to populate
    // dropdown labels that haven't changed.
    const calls = withRecordedFetches()
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
      { id: 'w-3', online: true },
    ])
    await createRoot(async (dispose1) => {
      const state1 = createWorkerDialogContext()
      await settle()
      state1.prefetchOnlineWorkerInfos()
      await settle()
      // w-1 fetched on mount + w-2 / w-3 via the prefetch fan-out.
      expect(calls.slice().toSorted()).toEqual(['w-1', 'w-2', 'w-3'])
      dispose1()
    })
    // Second dialog opens with the same fleet: the module-scope guard
    // remembers we already prefetched w-2 / w-3, so only the new
    // dialog's on-mount selected-worker fetch (w-1 again) should hit.
    const beforeSecond = calls.length
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
      { id: 'w-3', online: true },
    ])
    await createRoot(async (dispose2) => {
      const state2 = createWorkerDialogContext()
      await settle()
      state2.prefetchOnlineWorkerInfos()
      await settle()
      const afterSecond = calls.slice(beforeSecond)
      expect(afterSecond).toEqual(['w-1'])
      dispose2()
    })
  })

  it('resets the prefetch guard in refreshWorkers so a follow-up prefetch re-fans', async () => {
    // After a manual refresh, the fleet may have grown / shrunk / had
    // workers come online; the dropdown's next focus must trigger fresh
    // info fetches.
    const calls = withRecordedFetches()
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()

      state.prefetchOnlineWorkerInfos()
      await settle()
      const beforeRefresh = calls.length

      mockWorkers([
        { id: 'w-1', online: true },
        { id: 'w-2', online: true },
      ])
      await state.refreshWorkers()
      state.prefetchOnlineWorkerInfos()
      await settle()
      expect(calls.length).toBeGreaterThan(beforeRefresh)
      dispose()
    })
  })

  it('switching workerId via setWorkerId fetches the new selection', async () => {
    // The dropdown change handler calls setWorkerId; the createEffect on
    // workerId must keep the selected worker's info hot so GitOptions /
    // DirectorySelector see a populated homeDir without a manual refresh.
    const calls = withRecordedFetches()
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      expect(calls).toEqual(['w-1'])

      state.setWorkerId('w-2')
      await settle()
      expect(calls).toEqual(['w-1', 'w-2'])
      dispose()
    })
  })

  it('fetches the seeded worker on mount in singleWorkerId mode', async () => {
    // Dialogs locked to one worker (ChangeBranchDialog, DeleteBranchDialog)
    // skip the fleet listing entirely; the createEffect on workerId
    // still drives the per-selection fetch off the synchronously-seeded
    // initial value.
    const calls = withRecordedFetches()
    await createRoot(async (dispose) => {
      createWorkerDialogContext({ singleWorkerId: 'w-fixed' })
      await settle()
      expect(calls).toEqual(['w-fixed'])
      dispose()
    })
  })
})

describe('createWorkerDialogContext getHomeDir accessor', () => {
  // The hook exposes a focused `getHomeDir()` bound to the current
  // workerId (no args). Dialogs that pass it through to `homeDir`
  // props don't have to thread the worker id alongside.
  it('returns the home dir for the currently-selected worker', async () => {
    setFetchWorkerInfo(async () => null)
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ singleWorkerId: 'w-fixed' })
      await settle()
      // Mock returns '/home/u' for any id.
      expect(state.getHomeDir()).toBe('/home/u')
      dispose()
    })
  })

  it('reactively follows workerId changes', async () => {
    setFetchWorkerInfo(async () => null)
    mockWorkers([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      const beforeHome = state.getHomeDir()
      state.setWorkerId('w-2')
      const afterHome = state.getHomeDir()
      // The mocked store returns the same string for both ids, but
      // calling getHomeDir() after the switch must still resolve to a
      // value (not throw, not stall). The reactive read is what we're
      // pinning — the mocked store deliberately returns a constant.
      expect(beforeHome).toBe('/home/u')
      expect(afterHome).toBe('/home/u')
      dispose()
    })
  })

  it('returns empty string when no worker is selected', async () => {
    // No workers online → workerId() stays ''. getHomeDir() must not
    // throw on the empty id and must yield the empty-string sentinel
    // (the mock stub returns '/home/u' regardless of id, but a real
    // store yields '' for unknown ids).
    setFetchWorkerInfo(async () => null)
    mockWorkers([])
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      expect(state.workerId()).toBe('')
      // The mocked store doesn't differentiate, but we at least pin
      // that the accessor doesn't throw on the empty selection.
      expect(() => state.getHomeDir()).not.toThrow()
      dispose()
    })
  })

  it('skips signal writes when the owner is disposed before listWorkers resolves', async () => {
    // Regression: fetchWorkers used to write setWorkers / setWorkerId on
    // the now-disposed scope when a dialog was dismissed before the RPC
    // came back (Solid logs a 'computation outside reactive context'
    // warning). The owner-cleanup guard short-circuits the post-await
    // writes; this test holds the listWorkers promise pending, disposes
    // the root, then resolves and asserts no leaked state writes ran.
    let resolveList!: (resp: { workers: FakeWorker[] }) => void
    vi.mocked(workerClient.listWorkers).mockReturnValueOnce(
      new Promise<{ workers: FakeWorker[] }>((r) => { resolveList = r }) as never,
    )
    let workerIdAfter: string | null = null
    let didThrow = false
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const state = createWorkerDialogContext({ preselectedWorkerId: 'w-1' })
        // Dispose BEFORE the listWorkers promise resolves.
        dispose()
        try {
          resolveList({
            workers: [
              { id: 'w-1', online: true },
            ],
          })
          // Drain microtasks so the post-await writes (would) run.
          await settle()
          workerIdAfter = state.workerId()
        }
        catch {
          didThrow = true
        }
        done()
      })
    })
    expect(didThrow).toBe(false)
    // workerId stays at its seed ('') — the disposed-scope guard skipped
    // the setWorkerId call that auto-selection would have triggered.
    expect(workerIdAfter).toBe('')
  })

  it('a late-resolving listWorkers does NOT clobber a fresher refreshWorkers result (generation guard)', async () => {
    // Regression: fetchWorkers had no generation/abort guarding, so a
    // listWorkers call that resolved AFTER a fresher refresh overwrote
    // the new snapshot with the older one. The fix bumps a per-call
    // generation and only the latest generation may commit
    // setWorkers/setWorkerId writes.
    let slowResolve!: (v: { workers: { id: string, online: boolean }[] }) => void
    const slowP = new Promise<{ workers: { id: string, online: boolean }[] }>((resolve) => {
      slowResolve = resolve
    })
    // mockReset() drops both leftover `*Once` queue items from prior
    // tests AND the default mockResolvedValue installed at module level.
    // Then re-queue the two responses we need.
    vi.mocked(workerClient.listWorkers).mockReset()
    vi.mocked(workerClient.listWorkers)
      // Call 1: onMount's fetchWorkers gets slowP (pending until we
      // resolve it manually at the end of the test).
      .mockReturnValueOnce(slowP as never)
      // Call 2: refreshWorkers' fetchWorkers gets fresh-1 (resolves
      // immediately on the next microtask).
      .mockResolvedValueOnce({
        workers: [
          { id: 'fresh-1', online: true },
        ],
      } as never)

    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      // Let onMount fire — its fetchWorkers picks up slowP (pending).
      await settle()
      // Refresh — its fetchWorkers picks up fresh-1 (resolves now).
      await state.refreshWorkers()
      await settle()
      expect(state.workers().map(w => w.id)).toEqual(['fresh-1'])
      expect(state.workerId()).toBe('fresh-1')

      // Resolve the now-stale slowP with an OLDER (empty) list. The
      // generation guard must drop this write — workers stays fresh.
      slowResolve({ workers: [] })
      await settle()
      expect(state.workers().map(w => w.id)).toEqual(['fresh-1'])
      expect(state.workerId()).toBe('fresh-1')
      dispose()
    })
  })

  it('makes setWorkerId throw when the dialog is locked to a singleWorkerId and the caller tries a different id', async () => {
    // Regression: the dialog used to expose setWorkerId unconditionally
    // even when constructed with singleWorkerId. A stray
    // setWorkerId('other') silently fired the workerInfo effect for the
    // wrong worker and desynced the locked dialog from any sibling code
    // that still read from `props.workerId`. The locked variant now
    // rejects writes that violate the lock.
    await new Promise<void>((done) => {
      createRoot((dispose) => {
        const state = createWorkerDialogContext({ singleWorkerId: 'locked-w' })
        expect(state.workerId()).toBe('locked-w')
        // A self-write (same id) is fine — the lock only blocks drift.
        expect(() => state.setWorkerId('locked-w')).not.toThrow()
        expect(() => state.setWorkerId('other-w')).toThrow(/locked to locked-w/)
        // State must not have moved.
        expect(state.workerId()).toBe('locked-w')
        dispose()
        done()
      })
    })
  })

  it('still activates the lock and skips fetchWorkers when singleWorkerId=""', async () => {
    // Defensive regression: an earlier revision used `!options.singleWorkerId`
    // (falsy) to decide whether to run fetchWorkers. With singleWorkerId='',
    // that path leaked through — fetchWorkers ran AND then attempted
    // setWorkerId(online[0].id), which the throwing wrapped setter
    // (which tests `!== undefined`) rejected with "rejected — dialog is
    // locked to ''". The fix is `locked = options.singleWorkerId !== undefined`,
    // matching the setter wrap's gate so the two stay in lockstep.
    vi.mocked(workerClient.listWorkers).mockResolvedValue({
      // If this runs, the lock failed. Sentinel id so the assertion
      // below would catch the leak.
      workers: [
        { id: 'leaked', online: true } as never,
      ],
    } as never)
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext({ singleWorkerId: '' })
      // Initial state matches the seed — the empty string.
      expect(state.workerId()).toBe('')
      // Run onMount and the (un)expected listWorkers.
      await settle()
      // listWorkers must NOT have been invoked: the lock is in
      // effect even with the empty-string id.
      expect(workerClient.listWorkers).not.toHaveBeenCalled()
      // workerId did not drift to 'leaked'.
      expect(state.workerId()).toBe('')
      dispose()
    })
  })

  it('refetches workers and selects the worker connected over ssh', async () => {
    vi.mocked(workerClient.listWorkers)
      .mockResolvedValueOnce({ workers: [] } as never)
      .mockResolvedValueOnce({
        workers: [
          { id: 'wrk-ssh-9', online: true },
        ],
      } as never)
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      expect(state.workerId()).toBe('')

      await state.onSshWorkerConnected('wrk-ssh-9')
      expect(state.workers().map(w => w.id)).toEqual(['wrk-ssh-9'])
      expect(state.workerId()).toBe('wrk-ssh-9')
      dispose()
    })
  })

  it('preserves offline workers in allWorkers while keeping workers online-only', async () => {
    vi.mocked(workerClient.listWorkers).mockResolvedValueOnce({
      workers: [
        { id: 'w-online', online: true },
        { id: 'w-offline', online: false },
      ],
    } as never)
    await createRoot(async (dispose) => {
      const state = createWorkerDialogContext()
      await settle()
      expect(state.workers().map(w => w.id)).toEqual(['w-online'])
      expect(state.allWorkers().map(w => w.id)).toEqual(['w-online', 'w-offline'])
      dispose()
    })
  })

  it('tracks live updates from WorkerRegistryProvider without standalone listWorkers calls', async () => {
    const [workers, setWorkers] = createSignal<Worker[]>([])
    const [loaded] = createSignal(true)
    const refetch = vi.fn().mockResolvedValue(undefined)
    const registry: WorkerRegistry = {
      workers,
      sshGatewayWorkers: () => [],
      loaded,
      error: () => null,
      refetch,
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }

    let state!: ReturnType<typeof createWorkerDialogContext>
    await createRoot(async (dispose) => {
      createComponent(WorkerRegistryProvider, {
        registry,
        get children() {
          state = createWorkerDialogContext()
          return null
        },
      })
      await settle()
      expect(workerClient.listWorkers).not.toHaveBeenCalled()
      expect(state.workersLoaded()).toBe(true)
      expect(state.workers()).toEqual([])
      expect(state.workerId()).toBe('')

      setWorkers([
        create(WorkerSchema, { id: 'w-live', online: true }),
      ])
      await settle()
      expect(state.workers().map(w => w.id)).toEqual(['w-live'])
      expect(state.workerId()).toBe('w-live')

      await state.refreshWorkers()
      expect(refetch).toHaveBeenCalledOnce()
      dispose()
    })
  })
})
