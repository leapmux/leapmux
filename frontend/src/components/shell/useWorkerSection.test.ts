import type { KeyPinConfirmState } from './AppShellDialogs'
import type { TunnelInfo } from '~/api/platformBridge'
/// <reference types="vitest/globals" />
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { KeyPinConfirmFn } from '~/lib/keyPinStore'
import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import { createComponent, createMemo, createRoot, createSignal } from 'solid-js'
import { render } from 'solid-js/web'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerBrands } from '~/components/common/workerBrands'
import { SshConnectKeyDialog } from '~/components/workers/SshHostKeyDialog'
import { RpcErrorReason, RpcErrorSchema } from '~/generated/proto/leapmux/v1/channel_pb'
import { SshBinarySource, SshErrorCode, SshHostConfigSchema, SshHostKeyInfoSchema, SshHostSchema, SshHostState, SshHostStatusSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { GetWorkerSystemInfoResponseSchema, WorkerLaunchKind, WorkerLifecycleAction } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { createDialogState } from '~/hooks/createDialogState'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import * as systemInfo from '~/lib/systemInfo'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { createTunnelStore } from '~/stores/tunnel.store'
import { deferred } from '~/test-support/async'
import { captureLoggerOutput } from '~/test-support/loggerCapture'
import { useWorkerSection } from './useWorkerSection'

const mockShowInfoToast = vi.fn()
const mockShowWarnToast = vi.fn()
vi.mock('~/components/common/Toast', () => ({
  showInfoToast: (...a: unknown[]) => mockShowInfoToast(...a),
  showWarnToast: (...a: unknown[]) => mockShowWarnToast(...a),
}))

vi.mock('~/components/workers/SshHostKeyDialog', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/workers/SshHostKeyDialog')>()
  return {
    ...actual,
    SshConnectKeyDialog: vi.fn(actual.SshConnectKeyDialog),
  }
})

const mockConnectSshHost = vi.fn()
const mockDeleteSshHost = vi.fn()
const mockUpdateSshHost = vi.fn()
vi.mock('~/api/sshHosts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/sshHosts')>()
  return {
    ...actual,
    deleteSshHost: (...a: unknown[]) => mockDeleteSshHost(...a),
    connectSshHost: (...a: unknown[]) => mockConnectSshHost(...a),
    disconnectSshHost: vi.fn(),
    createSshHost: vi.fn(),
    updateSshHost: (...a: unknown[]) => mockUpdateSshHost(...a),
    testSshHost: vi.fn(),
    discoverSshConfigHosts: vi.fn(),
  }
})

const mockListWorkers = vi.fn()
const mockDeregisterWorker = vi.fn()
const mockGetWorker = vi.fn()
vi.mock('~/api/clients', () => ({
  workerClient: {
    listWorkers: (...a: unknown[]) => mockListWorkers(...a),
    deregisterWorker: (...a: unknown[]) => mockDeregisterWorker(...a),
    getWorker: (...a: unknown[]) => mockGetWorker(...a),
    revokeRegistrationKey: vi.fn(async () => ({})),
    createRegistrationKey: vi.fn(async () => ({ registrationKey: 'rk-test' })),
    extendRegistrationKey: vi.fn(async () => ({})),
  },
}))

let refused = false
const fatalListeners = new Set<() => void>()
const mockSetConfirmKeyPin = vi.fn()
const mockUnregisterKeyPin = vi.fn()
const mockRenameWorker = vi.fn()
vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    fatalCloseInfo: () => refused
      ? {}
      : null,
    onFatalClose: (listener: () => void) => {
      fatalListeners.add(listener)
      return () => fatalListeners.delete(listener)
    },
  },
  // Returns a disposer, like the real `setConfirmKeyPin`. A double that
  // returned nothing would make `onCleanup(...)` throw on dispose AND would let
  // a regression that drops the unregister pass silently.
  setConfirmKeyPin: (fn: unknown) => {
    mockSetConfirmKeyPin(fn)
    return mockUnregisterKeyPin
  },
  workerSystem: {
    renameWorker: (...a: unknown[]) => mockRenameWorker(...a),
  },
}))

const mockWorkerInfo = vi.fn()
const mockFetchWorkerInfo = vi.fn()
const mockApplyRenamed = vi.fn()
const mockRemoveName = vi.fn()
const mockPruneNames = vi.fn()
vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    workerInfo: (...a: unknown[]) => mockWorkerInfo(...a),
    fetchWorkerInfo: (...a: unknown[]) => mockFetchWorkerInfo(...a),
    getName: (id: string) => (mockWorkerInfo(id) as { name?: string } | null)?.name ?? '',
    getOs: (id: string) => (mockWorkerInfo(id) as { os?: string } | null)?.os ?? '',
    getAppearance: (id: string) => mockWorkerInfo(id),
    applyIdentity: (...a: unknown[]) => mockApplyRenamed(...a),
    removeName: (...a: unknown[]) => mockRemoveName(...a),
    pruneNames: (...a: unknown[]) => mockPruneNames(...a),
  },
}))

const mockTunnelRows = vi.fn(() => [] as Array<{ keyMismatch?: object }>)
const mockTunnelRefresh = vi.fn()
const mockOnEvent = vi.fn()
const mockListTunnels = vi.fn()
const mockForgetSshHostCredentials = vi.fn()
const mockLocalWorkerState = vi.hoisted(() => ({
  get: (): import('~/api/platformBridge').LocalWorkerStatus | null => null,
  set: (_next: import('~/api/platformBridge').LocalWorkerStatus | null) => {},
}))
const [mockLocalWorkerStatus, setMockLocalWorkerStatus] = createSignal<import('~/api/platformBridge').LocalWorkerStatus | null>(null)
mockLocalWorkerState.get = mockLocalWorkerStatus
mockLocalWorkerState.set = setMockLocalWorkerStatus

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    isTunnelAvailable: () => true,
    platformBridge: {
      ...actual.platformBridge,
      localWorkerStatus: () => mockLocalWorkerState.get(),
      onEvent: (...a: unknown[]) => mockOnEvent(...a),
      listTunnels: (...a: unknown[]) => mockListTunnels(...a),
      forgetSshHostCredentials: (...a: unknown[]) => mockForgetSshHostCredentials(...a),
    },
  }
})
vi.mock('~/stores/tunnel.store', () => ({
  createTunnelStore: vi.fn(() => ({
    tunnels: () => mockTunnelRows(),
    tunnelsForWorker: vi.fn(() => []),
    refresh: (...a: unknown[]) => mockTunnelRefresh(...a),
    add: vi.fn(),
    remove: vi.fn(),
    removeAllForWorker: vi.fn(),
  })),
}))

function trustScope(userId: string): WorkerTrustScope {
  return {
    userId: userId || null,
    storageAccount: userId
      ? storageAccountFor(TEST_HUB, userId)
      : null,
    generation: 1,
    signal: new AbortController().signal,
  }
}

const flush = () => new Promise<void>(resolve => setTimeout(resolve, 0))

/**
 * A decoded Worker, as the hub client hands one over. A plain object would
 * not exercise the cache's comparison, which reads the message schema.
 */
const onWorkerLifecycle = vi.fn()

function worker(id: string, online = true) {
  return create(WorkerSchema, { id, online })
}

beforeEach(() => {
  refused = false
  mockShowWarnToast.mockReset()
  mockListWorkers.mockReset()
  mockDeleteSshHost.mockReset()
  mockDeleteSshHost.mockResolvedValue(undefined)
  mockConnectSshHost.mockReset()
  mockGetWorker.mockReset()
  mockGetWorker.mockResolvedValue({
    worker: worker('w1', true),
  })
  mockWorkerInfo.mockReset()
  mockWorkerInfo.mockReturnValue(null)
  mockListWorkers.mockResolvedValue({
    workers: [
      worker('w1'),
    ],
  })
  mockDeregisterWorker.mockReset()
  mockDeregisterWorker.mockResolvedValue({})
  mockFetchWorkerInfo.mockReset()
  mockSetConfirmKeyPin.mockReset()
  mockUnregisterKeyPin.mockReset()
  mockTunnelRows.mockReset()
  mockTunnelRows.mockReturnValue([])
  mockTunnelRefresh.mockReset()
  mockTunnelRefresh.mockResolvedValue(undefined)
  mockListTunnels.mockReset()
  mockOnEvent.mockReset()
  mockOnEvent.mockResolvedValue(() => {})
  sshHostsStore.reset()
})

/**
 * The worker registry, lifted out of `AppShell`. It shares nothing with the
 * rest of that component — no tabs, no layout, no projection — so it is
 * testable on its own, which it was not while it lived inline.
 */
describe('useWorkerSection', () => {
  const wakeWorkerStreams = vi.fn()
  beforeEach(() => {
    wakeWorkerStreams.mockClear()
    setMockLocalWorkerStatus(null)
  })

  function mount(getUserId: () => string = () => 'u1') {
    const scope = createMemo(() => trustScope(getUserId()))
    return useWorkerSection({
      onWorkerLifecycle,
      inspectLaunch: async id => create(GetWorkerSystemInfoResponseSchema, {
        launchKind: id === 'w-ssh'
          ? WorkerLaunchKind.SSH
          : WorkerLaunchKind.LOGIN,
        reviewableLifecycleActions: [WorkerLifecycleAction.REFRESH_AND_RESTART],
      }),
      wakeWorkerStreams,
      workerTrustScope: scope,
      keyPinConfirmDialog: createDialogState(),
    })
  }

  it('fetches workers once the user id is known', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(1)
      expect(s.workers().map(w => w.id)).toEqual(['w1'])
      dispose()
    })
  })

  it('preloads the assigned icon of a listed Worker before the sidebar renders', async () => {
    const assigned = vi.spyOn(workerBrands['os:nixos'], 'load')
    const unused = vi.spyOn(workerBrands['os:debian'], 'load')
    const [appearance, setAppearance] = createSignal<{ icon: string }>()
    mockWorkerInfo.mockImplementation(appearance)
    await createRoot(async (dispose) => {
      try {
        mount()
        await flush()
        expect(assigned).not.toHaveBeenCalled()
        setAppearance({ icon: 'os:nixos' })
        expect(assigned).toHaveBeenCalledOnce()
        expect(unused).not.toHaveBeenCalled()
      }
      finally {
        assigned.mockRestore()
        unused.mockRestore()
        dispose()
      }
    })
  })

  // The tunnel list is the sidecar's, and it answers only the rows one
  // identity owns — so the listing specifies that identity, and it is read as
  // soon as the identity is known.
  it('lists the tunnels for the identity', async () => {
    await createRoot(async (dispose) => {
      mount(() => 'u9')
      await flush()
      expect(mockTunnelRefresh).toHaveBeenCalledWith(expect.objectContaining({ userId: 'u9' }), 'coalesce')
      dispose()
    })
  })

  it('waits for native listener registration before reading the first snapshot', async () => {
    const registration = deferred<() => void>()
    mockOnEvent.mockReturnValue(registration.promise)
    await createRoot(async (dispose) => {
      mount()
      await flush()
      try {
        expect(mockTunnelRefresh).not.toHaveBeenCalled()
      }
      finally {
        dispose()
        registration.resolve(() => {})
      }
    })
  })

  // The native hint carries no tunnel data: re-reading the list is how the
  // page learns that a tunnel stopped on a Worker key mismatch.
  it('re-reads the tunnels when the sidecar announces a change', async () => {
    await createRoot(async (dispose) => {
      let announce: (() => void) | undefined
      mockOnEvent.mockImplementation((_event: string, handler: () => void) => {
        announce = handler
        return Promise.resolve(() => {})
      })
      mount()
      await flush()
      mockTunnelRefresh.mockClear()

      announce?.()
      expect(mockTunnelRefresh).toHaveBeenCalledWith(expect.objectContaining({ userId: 'u1' }), 'invalidate')
      dispose()
    })
  })

  it('disposes a native listener that registers after the shell is gone', async () => {
    const registration = deferred<() => void>()
    const unlisten = vi.fn()
    mockOnEvent.mockReturnValue(registration.promise)
    const dispose = createRoot((dispose) => {
      mount()
      return dispose
    })
    dispose()
    registration.resolve(unlisten)
    await flush()

    expect(unlisten).toHaveBeenCalledOnce()
    expect(mockTunnelRefresh).not.toHaveBeenCalled()
  })

  it('refreshes on return to view and polls only while visible with an active tunnel', async () => {
    vi.useFakeTimers()
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
    mockTunnelRows.mockReturnValue([{}])
    const unlisten = vi.fn()
    mockOnEvent.mockResolvedValue(unlisten)
    const dispose = createRoot((dispose) => {
      mount()
      return dispose
    })

    try {
      await vi.advanceTimersByTimeAsync(0)
      expect(mockTunnelRefresh).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(29_999)
      expect(mockTunnelRefresh).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(mockTunnelRefresh).toHaveBeenCalledTimes(2)

      visibility.mockReturnValue('hidden')
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(60_000)
      expect(mockTunnelRefresh).toHaveBeenCalledTimes(2)

      visibility.mockReturnValue('visible')
      document.dispatchEvent(new Event('visibilitychange'))
      expect(mockTunnelRefresh).toHaveBeenLastCalledWith(expect.any(Object), 'invalidate')
      expect(mockTunnelRefresh).toHaveBeenCalledTimes(3)

      mockTunnelRows.mockReturnValue([
        { keyMismatch: {} },
      ])
      visibility.mockReturnValue('hidden')
      document.dispatchEvent(new Event('visibilitychange'))
      visibility.mockReturnValue('visible')
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(60_000)
      expect(mockTunnelRefresh).toHaveBeenCalledTimes(4)
    }
    finally {
      dispose()
      visibility.mockRestore()
      vi.useRealTimers()
    }
    expect(unlisten).toHaveBeenCalledOnce()
  })

  it('publishes stopped status after a poll when a native hint is lost', async () => {
    const actual = await vi.importActual<typeof import('~/stores/tunnel.store')>('~/stores/tunnel.store')
    vi.mocked(createTunnelStore).mockImplementationOnce(actual.createTunnelStore)
    const live: TunnelInfo = {
      id: 'tunnel',
      workerId: 'w1',
      type: 'socks5',
      bindAddr: '127.0.0.1',
      bindPort: 1080,
      targetAddr: '',
      targetPort: 0,
    }
    const stopped = {
      ...live,
      keyMismatch: { expectedPublicKeyHex: 'expected', presentedPublicKeyHex: 'presented' },
    }
    mockListTunnels
      .mockResolvedValueOnce({
        tunnels: [live],
        channelEpoch: 'epoch',
      })
      .mockResolvedValueOnce({
        tunnels: [stopped],
        channelEpoch: 'epoch',
      })
    vi.useFakeTimers()
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
    try {
      await createRoot(async (dispose) => {
        try {
          const section = mount()
          await vi.advanceTimersByTimeAsync(0)
          expect(section.tunnelStore.tunnels()).toEqual([live])

          await vi.advanceTimersByTimeAsync(30_000)
          expect(mockListTunnels).toHaveBeenCalledTimes(2)
          expect(section.tunnelStore.tunnels()).toEqual([stopped])
          await vi.advanceTimersByTimeAsync(60_000)
          expect(mockListTunnels).toHaveBeenCalledTimes(2)
        }
        finally {
          dispose()
        }
      })
    }
    finally {
      visibility.mockRestore()
      vi.useRealTimers()
    }
  })

  // The hub answers one page per call. A sidebar that read only the first page
  // hid every worker past it, with no sign that more existed.
  it('lists every worker across pages', async () => {
    await createRoot(async (dispose) => {
      mockListWorkers.mockImplementation(async (req: { page?: { cursor?: string } }) => (
        req.page?.cursor === 'next'
          ? {
              workers: [
                worker('w2'),
              ],
              page: { nextCursor: '' },
            }
          : {
              workers: [
                worker('w1'),
              ],
              page: { nextCursor: 'next' },
            }
      ))
      const s = mount()
      await flush()
      await flush()
      expect(s.workers().map(w => w.id)).toEqual(['w1', 'w2'])
      expect(mockListWorkers).toHaveBeenCalledTimes(2)
      dispose()
    })
  })

  it('does not fetch before the session restores a user', async () => {
    await createRoot(async (dispose) => {
      mount(() => '')
      await flush()
      // A blank user id means the session has not restored yet; listing then
      // would be an unauthenticated round-trip on every cold load.
      expect(mockListWorkers).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('keeps worker object identity stable across refetches', async () => {
    await createRoot(async (dispose) => {
      // listWorkers deserializes FRESH objects every call, so the mock must
      // too -- `mockResolvedValue` hands back one shared object, which would
      // preserve identity on its own and make this assertion vacuous.
      mockListWorkers.mockImplementation(async () => ({
        workers: [
          worker('w1'),
        ],
      }))
      const s = mount()
      await flush()
      const first = s.workers()[0]

      void s.refetchWorkers()
      await flush()

      expect(mockListWorkers).toHaveBeenCalledTimes(2)
      expect(s.workers()[0], 'same reference, so the sidebar row is not re-created').toBe(first)
      dispose()
    })
  })

  // A decoded Worker carries its created and last-seen times as nested
  // Timestamp messages, fresh on every reply. The sidebar keys its rows by
  // object, so a cache that compared those by reference re-created every
  // worker row on every refetch, and an open row menu closed with it.
  it('keeps the object of a worker whose refetch carries the same times', async () => {
    await createRoot(async (dispose) => {
      mockListWorkers.mockImplementation(async () => ({
        workers: [
          create(WorkerSchema, {
            id: 'w1',
            online: true,
            createdAt: timestampFromMs(1_700_000_000_000),
            lastSeenAt: timestampFromMs(1_700_000_500_000),
          }),
        ],
      }))
      const s = mount()
      await flush()
      const first = s.workers()[0]
      expect(first?.createdAt, 'the reply carries a created time').toBeDefined()

      void s.refetchWorkers()
      await flush()

      expect(mockListWorkers).toHaveBeenCalledTimes(2)
      expect(s.workers()[0]).toBe(first)
      dispose()
    })
  })

  it('replaces the object of a worker whose last-seen time changed', async () => {
    await createRoot(async (dispose) => {
      const lastSeen = { ms: 1_700_000_500_000 }
      mockListWorkers.mockImplementation(async () => ({
        workers: [
          create(WorkerSchema, {
            id: 'w1',
            online: true,
            createdAt: timestampFromMs(1_700_000_000_000),
            lastSeenAt: timestampFromMs(lastSeen.ms),
          }),
        ],
      }))
      const s = mount()
      await flush()
      const first = s.workers()[0]

      lastSeen.ms += 60_000
      void s.refetchWorkers()
      await flush()

      expect(s.workers()[0]).not.toBe(first)
      expect(s.workers()[0]?.lastSeenAt?.seconds).toBe(1_700_000_560n)
      dispose()
    })
  })

  it('coalesces refetches requested during a fetch into exactly one more fetch', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(1)

      let release!: () => void
      mockListWorkers.mockImplementationOnce(() => new Promise((resolve) => {
        release = () => resolve({
          workers: [
            worker('w1'),
            worker('w2'),
          ],
        })
      }))
      void s.refetchWorkers()
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(2)

      // Three events arrive while that fetch is in flight.
      void s.refetchWorkers()
      void s.refetchWorkers()
      void s.refetchWorkers()
      expect(mockListWorkers, 'nothing starts while a fetch runs').toHaveBeenCalledTimes(2)

      release()
      await flush()
      await flush()
      expect(mockListWorkers, 'one more fetch covers all three events').toHaveBeenCalledTimes(3)
      expect(s.workers().map(w => w.id)).toEqual(['w1'])
      dispose()
    })
  })

  it('starts a new fetch for a refetch requested after the previous one settled', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      await flush()
      void s.refetchWorkers()
      await flush()
      void s.refetchWorkers()
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(3)
      dispose()
    })
  })

  it('refreshes the worker list after successive same-user trust scope changes', async () => {
    const outgoing = deferred<{ workers: ReturnType<typeof worker>[] }>()
    const intermediate = deferred<{ workers: ReturnType<typeof worker>[] }>()
    mockListWorkers
      .mockReturnValueOnce(outgoing.promise)
      .mockReturnValueOnce(intermediate.promise)
      .mockResolvedValueOnce({
        workers: [
          worker('current'),
        ],
      })

    await createRoot(async (dispose) => {
      try {
        const [scope, setScope] = createSignal(trustScope('u1'))
        const section = useWorkerSection({
          onWorkerLifecycle,
          wakeWorkerStreams,
          workerTrustScope: scope,
          keyPinConfirmDialog: createDialogState(),
        })
        await flush()
        expect(mockListWorkers).toHaveBeenCalledTimes(1)

        const first = scope()
        setScope({
          ...trustScope('u1'),
          generation: 2,
        })
        await flush()
        expect(mockListWorkers).toHaveBeenCalledTimes(2)
        expect(mockListWorkers.mock.calls[0]![1].signal).toBe(first.signal)
        setScope({
          ...trustScope('u1'),
          generation: 3,
        })
        await flush()
        expect(mockListWorkers).toHaveBeenCalledTimes(3)
        expect(section.workers().map(w => w.id)).toEqual(['current'])
        expect(section.workersRefreshing()).toBe(false)
        outgoing.resolve({
          workers: [
            worker('outgoing'),
          ],
        })
        intermediate.resolve({
          workers: [
            worker('intermediate'),
          ],
        })
        await flush()
        expect(section.workers().map(w => w.id)).toEqual(['current'])
      }
      finally {
        dispose()
      }
    })
  })

  it('keeps refetching after a failed fetch', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      await flush()
      mockListWorkers.mockRejectedValueOnce(new Error('offline'))
      void s.refetchWorkers()
      await flush()
      void s.refetchWorkers()
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(3)
      expect(s.workers().map(w => w.id)).toEqual(['w1'])
      dispose()
    })
  })

  it('warms worker info only for ONLINE workers', async () => {
    await createRoot(async (dispose) => {
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('up', true),
          worker('down', false),
        ],
      })
      mount()
      await flush()

      expect(mockFetchWorkerInfo).toHaveBeenCalledTimes(1)
      expect(mockFetchWorkerInfo).toHaveBeenCalledWith('up')
      dispose()
    })
  })

  // The count alone proves nothing -- the hook calls `setConfirmKeyPin` once,
  // unconditionally, in its body, so `toHaveBeenCalledTimes(1)` after a single
  // mount holds for every implementation that registers at all. What has to be
  // pinned is the DISPOSE half: the registration outlives the mount otherwise,
  // and a prompt closed over a dead mount's dialog never settles --
  // `KeyPinStore` awaits it with no timeout and queues every later prompt
  // behind it, so one TOFU mismatch in that window deadlocks key-pinning for
  // the whole page.
  it('registers the key-pin prompt for the live mount and drops it on dispose', async () => {
    await createRoot(async (dispose) => {
      mount()
      await flush()
      expect(mockSetConfirmKeyPin).toHaveBeenCalledTimes(1)
      expect(mockUnregisterKeyPin, 'still mounted, so still registered').not.toHaveBeenCalled()

      dispose()

      expect(mockUnregisterKeyPin, 'the registration must not outlive the mount').toHaveBeenCalledTimes(1)
    })
  })

  it('retires a displayed key confirmation with its owner and preserves the next dialog', async () => {
    const dialog = createDialogState<KeyPinConfirmState>()
    const outgoing = new AbortController()
    const successor = new AbortController()
    mockUnregisterKeyPin.mockImplementationOnce(() => outgoing.abort())
    const mountPrompt = () => createRoot((dispose) => {
      const scope = trustScope('u1')
      useWorkerSection({
        onWorkerLifecycle,
        wakeWorkerStreams,
        workerTrustScope: () => scope,
        keyPinConfirmDialog: dialog,
      })
      return dispose
    })

    const disposeFirst = mountPrompt()
    const first = mockSetConfirmKeyPin.mock.lastCall![0] as KeyPinConfirmFn
    const stale = first('worker', 'first', 'second', outgoing.signal, 'browser-pin')
    const cancelled = expect(stale).rejects.toMatchObject({ name: 'AbortError' })
    const outgoingDialog = dialog.value()!
    expect(outgoingDialog.workerId).toBe('worker')

    disposeFirst()
    await cancelled
    expect(dialog.value()).toBeNull()

    const disposeSecond = mountPrompt()
    try {
      const second = mockSetConfirmKeyPin.mock.lastCall![0] as KeyPinConfirmFn
      const pending = second('worker', 'first', 'third', successor.signal, 'browser-pin')
      const current = dialog.value()!
      outgoingDialog.resolve('accept')
      expect(dialog.value()).toBe(current)
      current.resolve('reject')
      await expect(pending).resolves.toBe('reject')
      expect(dialog.value()).toBeNull()
    }
    finally {
      disposeSecond()
    }
  })

  // The queued fetch must survive a failure of the fetch it waited behind:
  // the event that queued it still describes a change the list lacks.
  it('runs the queued fetch after the in-flight fetch fails', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(1)

      let fail!: () => void
      mockListWorkers.mockImplementationOnce(() => new Promise((_resolve, reject) => {
        fail = () => reject(new Error('offline'))
      }))
      mockListWorkers.mockResolvedValueOnce({
        workers: [
          worker('w1'),
          worker('w3'),
        ],
      })
      void s.refetchWorkers()
      await flush()
      void s.refetchWorkers()
      expect(mockListWorkers).toHaveBeenCalledTimes(2)

      fail()
      await flush()
      await flush()
      expect(mockListWorkers, 'the queued fetch runs once the failed one settles').toHaveBeenCalledTimes(3)
      expect(s.workers().map(w => w.id)).toEqual(['w1', 'w3'])
      dispose()
    })
  })

  // A new account can load immediately even if the old request ignores cancellation.
  it('fetches again for a user who signs in while a fetch runs', async () => {
    await createRoot(async (dispose) => {
      const [userId, setUserId] = createSignal('u1')
      let release!: () => void
      mockListWorkers.mockImplementationOnce(() => new Promise((resolve) => {
        release = () => resolve({
          workers: [
            worker('w-old'),
          ],
        })
      }))
      mockListWorkers.mockResolvedValueOnce({
        workers: [
          worker('w-new'),
        ],
      })
      const s = mount(userId)
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(1)

      setUserId('u2')
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(2)
      expect(s.workers().map(w => w.id)).toEqual(['w-new'])

      release()
      await flush()
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(2)
      expect(s.workers().map(w => w.id)).toEqual(['w-new'])
      dispose()
    })
  })

  it('survives a failed listWorkers with an empty list', async () => {
    const logs = captureLoggerOutput()
    try {
      await createRoot(async (dispose) => {
        mockListWorkers.mockRejectedValue(new Error('offline'))
        const s = mount()
        await flush()
        expect(s.workers()).toEqual([])
        dispose()
      })
    }
    finally {
      logs.restore()
    }
  })

  // A dialog compares each later list with the first one, so an empty list that says
  // nothing about the account must not look like the first one.
  it('states no workers until a list arrived, also after a failed first read', async () => {
    mockListWorkers.mockRejectedValueOnce(new Error('unreachable'))
    await createRoot(async (dispose) => {
      const s = mount()
      expect(s.listedWorkers()).toBeUndefined()
      await flush()
      expect(s.workersLoaded()).toBe(true)
      expect(s.listedWorkers()).toBeUndefined()

      await s.refetchWorkers()
      expect(s.listedWorkers()?.map(w => w.id)).toEqual(['w1'])

      mockListWorkers.mockRejectedValueOnce(new Error('unreachable'))
      await s.refetchWorkers()
      expect(s.listedWorkers()?.map(w => w.id)).toEqual(['w1'])
      dispose()
    })
  })

  it('states an empty list of an account that has no workers', async () => {
    mockListWorkers.mockResolvedValue({ workers: [] })
    await createRoot(async (dispose) => {
      const s = mount()
      await flush()
      expect(s.listedWorkers()).toEqual([])
      dispose()
    })
  })

  // A failed read keeps the last list, and says so in the log: the sidebar
  // shows nothing to explain a worker that is missing from it.
  it('logs a failed listing and keeps the last successful list', async () => {
    const logs = captureLoggerOutput()
    try {
      await createRoot(async (dispose) => {
        const s = mount()
        await flush()
        expect(logs.messages('warn', 'workerSection')).toEqual([])

        mockListWorkers.mockRejectedValueOnce(new Error('page 2 unavailable'))
        void s.refetchWorkers()
        await flush()

        expect(logs.messages('warn', 'workerSection')).toEqual(['Failed to list the workers; keeping the last list'])
        expect(s.workers().map(w => w.id)).toEqual(['w1'])
        dispose()
      })
    }
    finally {
      logs.restore()
    }
  })

  /**
   * Deregistration removes the worker from the list, and NOTHING else.
   *
   * It used to clear the worker's keyed git state too. That left every tab of
   * the worker under its repo with no branch name, for the life of the page:
   * nothing removes those tab rows, they keep `gitToplevel`, the sidebar groups
   * a tab by that field, and the branch label comes from the store. It is the
   * same defect the worker-offline sweep used to cause, from the other trigger.
   */
  it('removes the worker from the list and leaves its keyed git state alone', async () => {
    await createRoot(async (dispose) => {
      const s = mount(() => 'u1')
      await flush()

      s.openWorkerSettings(worker('w1') as never)
      const host = document.createElement('div')
      document.body.appendChild(host)
      const unmount = render(() => createComponent(s.Dialogs, {}), host)
      await flush()

      host.querySelector<HTMLButtonElement>('[data-testid="deregister-confirm"]')!.click()
      await flush()

      expect(mockDeregisterWorker).toHaveBeenCalledWith({ workerId: 'w1', acceptLastCopy: false })
      expect(s.workers().map(w => w.id)).toEqual([])

      unmount()
      host.remove()
      dispose()
    })
  })

  it('derives sshGatewayWorkers from online sshHostsEnabled workers without subscribing to native ssh events', async () => {
    await createRoot(async (dispose) => {
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw-1', true),
          worker('gw-off', false),
          worker('remote-1', true),
        ],
      })
      mockWorkerInfo.mockImplementation((id: string) => {
        if (id === 'gw-1')
          return { name: 'VPC Bastion', sshHostsEnabled: true }
        if (id === 'gw-off')
          return { name: 'Offline GW', sshHostsEnabled: true }
        if (id === 'remote-1')
          return { name: 'Remote Box', sshHostsEnabled: false }
        return null
      })

      const s = mount(() => 'u1')
      await flush()

      expect(s.sshGatewayWorkers()).toEqual([
        { id: 'gw-1', name: 'VPC Bastion' },
      ])
      // Only the tunnel event listener is registered; no native ssh-hosts event.
      expect(mockOnEvent).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  it('forwards remove ssh host confirmation checkboxes, gatewayWorkerId, and workerId to deleteSshHost', async () => {
    await createRoot(async (dispose) => {
      const targetEntry = {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-rm-1',
          workerId: 'w1',
          config: create(SshHostConfigSchema, {
            target: '10.0.0.42',
            displayName: 'gpu-box',
            user: 'alice',
          }),
          status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
        }),
      }
      const s = mount(() => 'u1')
      await flush()

      s.sshHostActions.onRemove(targetEntry)
      const hostEl = document.createElement('div')
      document.body.appendChild(hostEl)
      const unmount = render(() => createComponent(s.Dialogs, {}), hostEl)
      await flush()

      const deregisterBox = hostEl.querySelector<HTMLInputElement>('[data-testid="remove-ssh-deregister-worker"]')!
      const stopRemoteBox = hostEl.querySelector<HTMLInputElement>('[data-testid="remove-ssh-stop-remote-worker"]')!
      expect(deregisterBox.checked).toBe(true)
      expect(stopRemoteBox.checked).toBe(false)

      // Toggle stop_remote_worker on and keep deregister_worker on.
      stopRemoteBox.click()
      expect(stopRemoteBox.checked).toBe(true)

      const confirmBtn = hostEl.querySelector<HTMLButtonElement>('[data-testid="confirm-remove-ssh-host"]')!
      mockListWorkers.mockResolvedValueOnce({ workers: [] })
      confirmBtn.click() // arm danger ConfirmButton
      confirmBtn.click() // confirm
      await flush()

      expect(mockDeleteSshHost).toHaveBeenCalledExactlyOnceWith({
        gatewayWorkerId: 'gw-1',
        id: 'ssh-rm-1',
        workerId: 'w1',
        deregisterWorker: true,
        stopRemoteWorker: true,
        acceptLastCopy: false,
      })
      expect(s.workers().map(w => w.id)).toEqual([])

      unmount()
      hostEl.remove()
      dispose()
    })
  })

  it('asks before it removes the only copy with an SSH host, and only while the Worker goes also', async () => {
    await createRoot(async (dispose) => {
      const s = mount(() => 'u1')
      await flush()
      s.sshHostActions.onRemove({ gatewayWorkerId: 'gw-1', host: create(SshHostSchema, { id: 'ssh-1', workerId: 'w1', config: { target: 'gpu-box' } }) })
      const hostEl = document.createElement('div')
      document.body.appendChild(hostEl)
      const unmount = render(() => createComponent(s.Dialogs, {}), hostEl)
      const find = <T extends HTMLElement>(testId: string) => hostEl.querySelector<T>(`[data-testid="${testId}"]`)
      const confirm = () => find<HTMLButtonElement>('confirm-remove-ssh-host')!
      const press = async () => {
        confirm().click() // Arms the button.
        confirm().click()
        await flush()
      }

      // No machine is online, so only the Hub can say that this is the only copy.
      mockDeleteSshHost.mockRejectedValueOnce(new ConnectError('no other machine has a copy', Code.FailedPrecondition, undefined, [
        { desc: RpcErrorSchema, value: { reason: RpcErrorReason.LAST_ACCOUNT_COPY } },
      ]))
      await press()
      expect(find('removal-only-copy')).not.toBeNull()
      expect(find('remove-ssh-host-error'), 'the warning stands in place of the error').toBeNull()
      expect(confirm().disabled).toBe(true)

      const deregister = find<HTMLInputElement>('remove-ssh-deregister-worker')!
      deregister.click()
      expect(find('removal-only-copy'), 'the Worker stays, so nothing gets lost').toBeNull()
      expect(confirm().disabled).toBe(false)
      deregister.click()

      mockDeleteSshHost.mockRejectedValueOnce(new ConnectError('no other machine has a copy', Code.FailedPrecondition, undefined, [
        { desc: RpcErrorSchema, value: { reason: RpcErrorReason.LAST_ACCOUNT_COPY } },
      ]))
      await press()
      find<HTMLInputElement>('removal-accept-only-copy')!.click()
      expect(confirm().disabled).toBe(false)
      mockDeleteSshHost.mockResolvedValueOnce(undefined)
      await press()
      expect(mockDeleteSshHost.mock.calls.map(([params]) => params.acceptLastCopy)).toEqual([false, false, true])

      unmount()
      hostEl.remove()
      dispose()
    })
  })

  it.each([false, true])('observes equal host IDs on independent gateways with force %s', async (force) => {
    await createRoot(async (dispose) => {
      const ids = ['gw-1', 'gw-2']
      mockListWorkers.mockResolvedValue({
        workers: ids.map(id => worker(id)),
      })
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const s = mount()
      await flush()
      const replies = ids.map(() => deferred<void>())
      const entries = ids.map((gatewayWorkerId, index) => {
        const host = create(SshHostSchema, {
          id: 'same',
          workerId: `wrk-${index}`,
          status: { state: SshHostState.CONNECTED, generation: 1n },
        })
        sshHostsStore.setGatewayHosts(gatewayWorkerId, [host])
        mockConnectSshHost.mockImplementationOnce(async (params) => {
          const handle = sshKeyLifecycle.trackAttempt(gatewayWorkerId, host.id)
          params.onAttempt?.(handle.attemptId)
          await replies[index]!.promise
          handle.commit(host)
          return host
        })
        return { gatewayWorkerId, host }
      })
      for (const entry of entries) {
        if (force)
          void s.sshHostActions.onReconnect(entry)
        else
          s.sshHostActions.onConnect(entry)
      }
      for (const reply of replies.reverse()) {
        reply.resolve()
        await flush()
      }
      expect(mockListWorkers).toHaveBeenCalledTimes(3)
      expect(wakeWorkerStreams.mock.calls.flat()).toEqual(['wrk-1', 'wrk-0'])
      expect(mockConnectSshHost.mock.calls.map(([p]) => [p.gatewayWorkerId, !!p.forceReconnect])).toEqual(ids.map(id => [id, force]))
      dispose()
    })
  })

  it.each([
    'cancel',
    'confirm',
    'found',
    'error',
    'edit',
    'remove',
    'offline',
    'refusal',
    'switch',
    'escape',
    'failed',
    'runtime replaced during recheck',
    'target edited during recheck',
    'account retired during recheck',
    'relay refused during recheck',
  ])('checks separate sidebar reset consent on %s', async (action) => {
    await createRoot(async (dispose) => {
      const [user, setUser] = createSignal('u')
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw'),
        ],
      })
      mockWorkerInfo.mockReturnValue({ name: 'Bastion', sshHostsEnabled: true })
      const host = create(SshHostSchema, {
        id: 'h',
        workerId: 'old',
        config: { target: 'alice@gpu', displayName: 'GPU lab' },
        status: { state: SshHostState.CONNECTED, generation: 4n, runtimeId: 'live' },
      })
      sshHostsStore.setGatewayHosts('gw', [host])
      const missing = new ConnectError('missing', Code.NotFound)
      mockGetWorker.mockRejectedValueOnce(missing)
      const automaticReset = vi.fn()
      mockConnectSshHost.mockImplementationOnce(async (params) => {
        const handle = sshKeyLifecycle.trackAttempt('gw', 'h', undefined, automaticReset, params)
        handle.commit(host)
        return host
      })
      const s = mount(user)
      const el = document.createElement('div')
      document.body.appendChild(el)
      const unmount = render(() => createComponent(s.Dialogs, {}), el)
      try {
        await flush()
        s.sshHostActions.onConnect({ gatewayWorkerId: 'gw', host })
        await flush()
        expect(automaticReset).not.toHaveBeenCalled()
        const dialog = () => el.querySelector('[data-testid="reset-ssh-registration-dialog"]')
        expect(dialog()?.querySelector('h2')?.textContent).toBe('Reset SSH Worker registration?')
        for (const text of [
          'GPU lab',
          'alice@gpu',
          'Bastion',
          'running agents and shells',
          'may stay stopped',
          'SSH credentials',
        ])
          expect(dialog()?.textContent).toContain(text)
        // The alert lays out its children in columns. Keep the warning in one column.
        expect(dialog()?.querySelector('[role="alert"] > :first-child')?.textContent).toContain('may stay stopped')
        const button = el.querySelector<HTMLButtonElement>('[data-testid="confirm-ssh-registration-reset"]')!
        expect(button.textContent).toContain('Reset Registration')
        expect(document.activeElement).toBe(dialog()?.querySelector('[tabindex="-1"]'))
        button.click()
        expect(button.textContent).toContain('Confirm?')
        expect(mockConnectSshHost).toHaveBeenCalledOnce()
        if (action === 'cancel') {
          el.querySelector<HTMLButtonElement>('[data-testid="cancel-ssh-registration-reset"]')!.click()
        }
        else if (action === 'escape') {
          el.querySelector('dialog')!.dispatchEvent(new Event('cancel', { cancelable: true }))
        }
        else if (action === 'edit') {
          sshHostsStore.setGatewayHosts('gw', [
            create(SshHostSchema, {
              ...host,
              config: create(SshHostConfigSchema, { target: 'other' }),
            }),
          ])
        }
        else if (action === 'remove') {
          sshHostsStore.removeHostLocal('gw', host.id)
        }
        else if (action === 'offline') {
          mockListWorkers.mockResolvedValue({
            workers: [
              worker('gw', false),
            ],
          })
          await s.refetchWorkers()
        }
        else if (action === 'refusal') {
          refused = true
          fatalListeners.forEach(listener => listener())
        }
        else if (action === 'switch') {
          setUser('other')
        }
        else {
          const lookup = deferred<unknown>()
          mockGetWorker.mockReturnValueOnce(lookup.promise)
          mockConnectSshHost.mockImplementationOnce(async (params) => {
            if (action === 'failed')
              throw new Error('reply lost')
            const next = create(SshHostSchema, {
              ...host,
              workerId: 'new',
              status: { ...host.status!, generation: 5n },
            })
            const handle = sshKeyLifecycle.trackAttempt('gw', 'h', undefined, undefined, params)
            sshHostsStore.upsertHost('gw', next)
            handle.commit(next)
            return next
          })
          button.click()
          button.click()
          expect(mockGetWorker).toHaveBeenCalledTimes(2)
          expect(button.disabled).toBe(true)
          expect(mockConnectSshHost).toHaveBeenCalledOnce()
          if (action === 'runtime replaced during recheck') {
            sshHostsStore.setGatewayHosts('gw', [
              create(SshHostSchema, {
                ...host,
                status: create(SshHostStatusSchema, { ...host.status!, runtimeId: 'replacement' }),
              }),
            ])
          }
          else if (action === 'target edited during recheck') {
            sshHostsStore.setGatewayHosts('gw', [
              create(SshHostSchema, {
                ...host,
                config: create(SshHostConfigSchema, { ...host.config!, remoteDataDir: '/other' }),
              }),
            ])
          }
          else if (action === 'account retired during recheck') {
            setUser('other')
          }
          else if (action === 'relay refused during recheck') {
            refused = true
            fatalListeners.forEach(listener => listener())
          }
          if (action.endsWith('during recheck'))
            expect(dialog()).toBeNull()
          if (action === 'found') {
            lookup.resolve({
              worker: worker('old'),
            })
          }
          else {
            lookup.reject(action === 'error'
              ? new Error('offline')
              : missing)
          }
        }
        await flush()
        await vi.waitFor(() => expect(dialog()).toBeNull())
        if (action === 'confirm' || action === 'failed') {
          expect(mockConnectSshHost).toHaveBeenCalledTimes(2)
          expect(mockConnectSshHost.mock.calls[1]![0]).toMatchObject({
            gatewayWorkerId: 'gw',
            id: 'h',
            host,
            registrationRecovery: 'confirmed',
            forceReconnect: true,
            resetStaleRegistration: true,
          })
          if (action === 'failed')
            expect(mockShowWarnToast).toHaveBeenCalledOnce()
          else
            expect(mockGetWorker).toHaveBeenLastCalledWith({ workerId: 'new' })
        }
        else {
          expect(mockConnectSshHost).toHaveBeenCalledOnce()
          if (action.endsWith('during recheck')) {
            expect(mockShowWarnToast).not.toHaveBeenCalled()
            expect(wakeWorkerStreams).not.toHaveBeenCalled()
          }
        }
      }
      finally {
        unmount()
        el.remove()
        dispose()
      }
    })
  })

  it.each(['restored', 'superseded', 'disposed'])('reports only the original connection after rollback with grant cleanup %s', async (outcome) => {
    await createRoot(async (dispose) => {
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw'),
          worker('online'),
        ],
      })
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const host = create(SshHostSchema, {
        id: 'h',
        workerId: 'online',
        status: { generation: 1n, state: SshHostState.CONNECTED },
      })
      const entry = { gatewayWorkerId: 'gw', host }
      sshHostsStore.setGatewayHosts('gw', [host])
      const section = mount()
      await flush()
      const lookup = deferred<unknown>()
      mockGetWorker.mockReturnValueOnce(lookup.promise)
      const cleanup = deferred<void>()
      mockConnectSshHost.mockImplementationOnce(async (params) => {
        sshKeyLifecycle.trackAttempt('gw', 'h', undefined, undefined, params).commit(host)
        return host
      }).mockImplementationOnce(async (params) => {
        const attempt = sshKeyLifecycle.trackAttempt('gw', 'h', undefined, undefined, params)
        lookup.resolve({
          worker: worker('online'),
        })
        await flush()
        attempt.rollback(host)
        await cleanup.promise
        throw new Error('force failed')
      })
      section.sshHostActions.onConnect(entry)
      await flush()
      const replacing = section.sshHostActions.onReconnect(entry)
      await flush()
      if (outcome === 'superseded') {
        const next = create(SshHostSchema, {
          id: 'h',
          workerId: 'next',
          status: { generation: 2n, state: SshHostState.CONNECTED },
        })
        const attempt = sshKeyLifecycle.trackAttempt('gw', 'h')
        sshHostsStore.upsertHost('gw', next)
        attempt.commit(next)
        await flush()
      }
      if (outcome === 'disposed')
        dispose()
      cleanup.resolve()
      await replacing
      await flush()
      expect(wakeWorkerStreams.mock.calls.flat()).toEqual(outcome === 'restored'
        ? ['online']
        : [])
      expect(mockListWorkers).toHaveBeenCalledTimes(outcome === 'restored'
        ? 2
        : 1)
      expect(mockShowWarnToast).toHaveBeenCalledTimes(outcome === 'disposed'
        ? 0
        : 1)
      if (outcome !== 'disposed')
        dispose()
    })
  })

  it('keeps consent separate across dialogs and withdraws connection controls on refusal', async () => {
    await createRoot(async (dispose) => {
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw'),
        ],
      })
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const entries = ['one', 'two'].map(id => ({
        gatewayWorkerId: 'gw',
        host: create(SshHostSchema, {
          id,
          workerId: id,
          config: { target: id },
          status: { state: SshHostState.CONNECTED, generation: 2n, runtimeId: id },
        }),
      }))
      sshHostsStore.setGatewayHosts('gw', entries.map(e => e.host))
      const missing = new ConnectError('missing', Code.NotFound)
      const delayedLookup = deferred<unknown>()
      mockGetWorker.mockReturnValueOnce(delayedLookup.promise).mockRejectedValueOnce(missing)
      mockConnectSshHost.mockImplementation(async (params) => {
        sshKeyLifecycle.trackAttempt('gw', params.id, undefined, undefined, params).commit(params.host)
        return params.host
      })
      const [user, setUser] = createSignal('u')
      const before = fatalListeners.size
      const s = mount(user)
      const el = document.createElement('div')
      document.body.appendChild(el)
      const unmount = render(() => createComponent(s.Dialogs, {}), el)
      await flush()
      await s.sshHostActions.onReconnect(entries[0]!)
      await s.sshHostActions.onReconnect(entries[1]!)
      await flush()
      const dialog = () => el.querySelector<HTMLDialogElement>('[data-testid="reset-ssh-registration-dialog"]')
      const confirm = () => el.querySelector<HTMLButtonElement>('[data-testid="confirm-ssh-registration-reset"]')!
      expect(dialog()?.textContent).toContain('(two)')
      expect(document.activeElement).toBe(dialog()?.querySelector('[tabindex="-1"]'))
      const visibleConfirm = confirm()
      visibleConfirm.focus()
      visibleConfirm.click()
      expect(visibleConfirm.textContent).toContain('Confirm?')
      delayedLookup.reject(missing)
      await flush()
      expect(el.querySelectorAll('dialog')).toHaveLength(1)
      expect(dialog()?.textContent).toContain('(two)')
      expect(confirm()).toBe(visibleConfirm)
      expect(document.activeElement).toBe(visibleConfirm)
      expect(visibleConfirm.textContent).toContain('Confirm?')
      el.querySelector<HTMLButtonElement>('[data-testid="cancel-ssh-registration-reset"]')!.click()
      expect(dialog()?.textContent).toContain('(one)')
      expect(document.activeElement).toBe(dialog()?.querySelector('[tabindex="-1"]'))
      expect(confirm().textContent).toContain('Reset Registration')
      confirm().click()
      expect(confirm().textContent).toContain('Confirm?')
      expect(mockGetWorker).toHaveBeenCalledTimes(2)
      refused = true
      fatalListeners.forEach(listener => listener())
      expect(s.relayRefused()).toBe(true)
      expect(confirm()).toBeNull()
      const first = entries[0]!
      s.sshHostActions.onConnect(first)
      await s.sshHostActions.onReconnect(first)
      s.sshHostActions.onVerifyKey(first)
      expect(mockConnectSshHost).toHaveBeenCalledTimes(2)
      expect(el.querySelector('dialog')).toBeNull()
      refused = false
      setUser('u2')
      expect(s.relayRefused()).toBe(false)
      unmount()
      el.remove()
      dispose()
      expect(fatalListeners.size).toBe(before)
    })
  })

  it('opens SshHostKeyDialog when reconnecting a disconnected host fails asynchronously with HOST_KEY_CHANGED', async () => {
    await createRoot(async (dispose) => {
      sshHostsStore.reset()
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw-1'),
        ],
      })
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const disconnectedHost = create(SshHostSchema, {
        id: 'ssh-rot-1',
        workerId: 'w1',
        config: create(SshHostConfigSchema, {
          target: 'gpu-box',
          displayName: 'GPU Resilient',
        }),
        status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED, generation: 1n }),
      })
      const connectingHost = create(SshHostSchema, {
        ...disconnectedHost,
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTING, generation: 2n }),
      })
      const changedKeyHost = create(SshHostSchema, {
        ...disconnectedHost,
        status: create(SshHostStatusSchema, {
          state: SshHostState.ERROR,
          generation: 2n,
          errorCode: SshErrorCode.HOST_KEY_CHANGED,
          hostKey: create(SshHostKeyInfoSchema, {
            keyType: 'ssh-ed25519',
            fingerprint: 'SHA256:rotated-key',
          }),
        }),
      })
      sshHostsStore.setGatewayHosts('gw-1', [disconnectedHost])
      mockConnectSshHost.mockImplementationOnce(async (params) => {
        const handle = sshKeyLifecycle.trackAttempt('gw-1', connectingHost.id)
        params.onAttempt(handle.attemptId)
        sshHostsStore.upsertHost('gw-1', connectingHost)
        handle?.commit(connectingHost, sshHostsStore.hostById('gw-1', connectingHost.id))
        return connectingHost
      })

      const s = mount(() => 'u1')
      const hostEl = document.createElement('div')
      document.body.appendChild(hostEl)
      const unmount = render(() => createComponent(s.Dialogs, {}), hostEl)
      await flush()

      // Clicking Connect SSH while the store still holds DISCONNECTED must not clear pendingConnect before CONNECTING arrives.
      s.sshHostActions.onConnect({ gatewayWorkerId: 'gw-1', host: disconnectedHost })
      await flush()

      // Simulate the asynchronous sshHostsChanged update arriving with HOST_KEY_CHANGED.
      sshHostsStore.upsertHost('gw-1', changedKeyHost)
      await flush()

      expect(hostEl.querySelector('[data-testid="ssh-host-key-dialog"]')).not.toBeNull()
      expect(hostEl.querySelector('[data-testid="ssh-host-key-changed-warning"]')).not.toBeNull()
      expect(hostEl.querySelector('[data-testid="ssh-host-key-trust"]')).toBeNull()

      unmount()
      hostEl.remove()
      sshHostsStore.reset()
      dispose()
    })
  })

  it('closes an open unknown SSH host key prompt and blocks its retained trust handler on relay refusal', async () => {
    await createRoot(async (dispose) => {
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw'),
        ],
      })
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const fingerprint = 'SHA256:unknown-key'
      const host = create(SshHostSchema, {
        id: 'unverified',
        config: { target: 'server' },
        status: {
          state: SshHostState.ERROR,
          errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
          hostKey: { fingerprint, keyType: 'ssh-ed25519' },
        },
      })
      sshHostsStore.setGatewayHosts('gw', [host])
      const section = mount()
      const container = document.createElement('div')
      document.body.appendChild(container)
      const unmount = render(() => createComponent(section.Dialogs, {}), container)
      try {
        await flush()
        const entry = { gatewayWorkerId: 'gw', host }
        section.sshHostActions.onVerifyKey(entry)
        const dialog = container.querySelector('[data-testid="ssh-host-key-dialog"]')
        expect(dialog?.querySelector('[data-testid="ssh-host-key-trust"]')).toBeEnabled()
        const controller = vi.mocked(SshConnectKeyDialog).mock.lastCall![0].controller
        const target = controller.keyDialogHost()
        expect(target).toEqual(entry)
        const trust = () => controller.trustHostKey(target!, fingerprint)

        refused = true
        fatalListeners.forEach(listener => listener())
        expect(section.relayRefused()).toBe(true)
        expect(container.querySelector('[data-testid="ssh-host-key-dialog"]')).toBeNull()
        await trust()
        expect(mockConnectSshHost).not.toHaveBeenCalled()
        expect(controller.keyDialogHost()).toBeNull()
        expect(container.querySelector('[data-testid="ssh-host-key-dialog"]')).toBeNull()
      }
      finally {
        unmount()
        container.remove()
        dispose()
      }
    })
  })

  it('ignores stale ERROR while reconnecting and closes SSH dialogs on account change', async () => {
    await createRoot(async (dispose) => {
      sshHostsStore.reset()
      const [userId, setUserId] = createSignal('u1')
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw-1'),
        ],
      })
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const staleErrorHost = create(SshHostSchema, {
        id: 'ssh-stale-1',
        workerId: 'w1',
        config: create(SshHostConfigSchema, { target: 'gpu-box', displayName: 'GPU Stale' }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.ERROR,
          generation: 1n,
          errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
          hostKey: create(SshHostKeyInfoSchema, {
            keyType: 'ssh-ed25519',
            fingerprint: 'SHA256:stale-key',
          }),
        }),
      })
      const connectingHost = create(SshHostSchema, {
        ...staleErrorHost,
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTING, generation: 2n }),
      })
      sshHostsStore.setGatewayHosts('gw-1', [staleErrorHost])
      const staleHandle = sshKeyLifecycle.trackAttempt('gw-1', staleErrorHost.id)
      staleHandle?.commit(staleErrorHost, staleErrorHost)

      const connectDeferred = deferred<typeof connectingHost>()
      mockConnectSshHost.mockReturnValueOnce(connectDeferred.promise)

      const s = mount(userId)
      const hostEl = document.createElement('div')
      document.body.appendChild(hostEl)
      const unmount = render(() => createComponent(s.Dialogs, {}), hostEl)
      await flush()

      // TRAPS-11: starting reconnect on a host in stale ERROR must not immediately
      // reopen SshHostKeyDialog before connectSshHost settles.
      s.sshHostActions.onConnect({ gatewayWorkerId: 'gw-1', host: staleErrorHost })
      await flush()
      expect(hostEl.querySelector('[data-testid="ssh-host-key-dialog"]')).toBeNull()

      const nextHandle = sshKeyLifecycle.trackAttempt('gw-1', connectingHost.id)
      mockConnectSshHost.mock.calls[0]![0].onAttempt(nextHandle.attemptId)
      sshHostsStore.upsertHost('gw-1', connectingHost)
      nextHandle?.commit(connectingHost, connectingHost)
      connectDeferred.resolve(connectingHost)
      await flush()

      // Open remove dialog and switch user identity; SWEEP-17 must dismiss all SSH dialogs.
      s.sshHostActions.onRemove({ gatewayWorkerId: 'gw-1', host: staleErrorHost })
      await flush()
      expect(hostEl.querySelector('[data-testid="remove-ssh-host-dialog"]')).not.toBeNull()

      setUserId('u2')
      await flush()
      expect(hostEl.querySelector('[data-testid="remove-ssh-host-dialog"]')).toBeNull()
      expect(hostEl.querySelector('[data-testid="ssh-host-key-dialog"]')).toBeNull()

      unmount()
      hostEl.remove()
      sshHostsStore.reset()
      dispose()
    })
  })

  it('ignores deleteSshHost settlement after an account switch without mutating successor state', async () => {
    await createRoot(async (dispose) => {
      sshHostsStore.reset()
      const [userId, setUserId] = createSignal('u1')
      const deleteGate = deferred<void>()
      mockDeleteSshHost.mockReturnValueOnce(deleteGate.promise)

      const sharedHost = create(SshHostSchema, {
        id: 'ssh-rm-race',
        workerId: 'w1',
        config: create(SshHostConfigSchema, { target: 'gpu-box', displayName: 'GPU Race' }),
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
      })
      sshHostsStore.setGatewayHosts('gw-1', [sharedHost])

      const s = mount(userId)
      const hostEl = document.createElement('div')
      document.body.appendChild(hostEl)
      const unmount = render(() => createComponent(s.Dialogs, {}), hostEl)
      await flush()

      // u1 opens and confirms removal; RPC stays in flight.
      s.sshHostActions.onRemove({ gatewayWorkerId: 'gw-1', host: sharedHost })
      await flush()
      const confirmBtn = hostEl.querySelector<HTMLButtonElement>('[data-testid="confirm-remove-ssh-host"]')!
      confirmBtn.click()
      confirmBtn.click()
      await flush()
      expect(mockDeleteSshHost).toHaveBeenCalledTimes(1)

      // Account switches to u2 while u1's deleteSshHost is still in flight.
      setUserId('u2')
      await flush()
      sshHostsStore.setGatewayHosts('gw-1', [sharedHost])
      // u2 opens its own remove dialog.
      s.sshHostActions.onRemove({ gatewayWorkerId: 'gw-1', host: sharedHost })
      await flush()
      expect(hostEl.querySelector('[data-testid="remove-ssh-host-dialog"]')).not.toBeNull()

      // u1's deleteSshHost now resolves; u2's store, workers, and open dialog MUST stay intact.
      deleteGate.resolve()
      await flush()
      expect(sshHostsStore.hostById('gw-1', 'ssh-rm-race')).toBeDefined()
      expect(s.workers().map(w => w.id)).toEqual(['w1'])
      expect(hostEl.querySelector('[data-testid="remove-ssh-host-dialog"]')).not.toBeNull()

      // Also verify a rejecting stale delete does not leak an error into u2's dialog.
      const rejectGate = deferred<void>()
      mockDeleteSshHost.mockReturnValueOnce(rejectGate.promise)
      const u2ConfirmBtn = hostEl.querySelector<HTMLButtonElement>('[data-testid="confirm-remove-ssh-host"]')!
      u2ConfirmBtn.click()
      u2ConfirmBtn.click()
      await flush()

      setUserId('u3')
      await flush()
      s.sshHostActions.onRemove({ gatewayWorkerId: 'gw-1', host: sharedHost })
      await flush()

      rejectGate.reject(new Error('u2 delete failed'))
      await flush()
      expect(hostEl.querySelector('[data-testid="remove-ssh-host-error"]')).toBeNull()

      unmount()
      hostEl.remove()
      sshHostsStore.reset()
      dispose()
    })
  })

  it('surfaces post-dispatch SSH connect failures through showWarnToast', async () => {
    await createRoot(async (dispose) => {
      sshHostsStore.reset()
      mockGetWorker.mockRejectedValueOnce(new Error('Hub verification unavailable'))

      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw-1'),
        ],
      })
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const connectingHost = create(SshHostSchema, {
        id: 'ssh-toast-1',
        workerId: '',
        config: create(SshHostConfigSchema, { target: 'gpu-box', displayName: 'GPU Toast' }),
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTING, generation: 1n }),
      })
      const connectedHost = create(SshHostSchema, {
        ...connectingHost,
        workerId: 'w-verify-fail',
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED, generation: 1n }),
      })
      mockConnectSshHost.mockImplementationOnce(async (params) => {
        const handle = sshKeyLifecycle.trackAttempt('gw-1', connectingHost.id)
        params.onAttempt(handle.attemptId)
        sshHostsStore.upsertHost('gw-1', connectingHost)
        handle?.commit(connectingHost, sshHostsStore.hostById('gw-1', connectingHost.id))
        return connectingHost
      })

      const s = mount(() => 'u1')
      await flush()

      s.sshHostActions.onConnect({ gatewayWorkerId: 'gw-1', host: connectingHost })
      await flush()

      sshHostsStore.upsertHost('gw-1', connectedHost)
      await flush()

      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(
        'Failed to connect SSH host "GPU Toast": Hub verification unavailable',
      )

      // Mid-connect gateway disconnect also surfaces a user-visible warning toast.
      mockShowWarnToast.mockReset()
      const dropHost = create(SshHostSchema, {
        id: 'ssh-toast-drop',
        workerId: '',
        config: create(SshHostConfigSchema, { target: 'drop-box', displayName: 'Drop Box' }),
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTING, generation: 1n }),
      })
      mockConnectSshHost.mockImplementationOnce(async (params) => {
        const handle = sshKeyLifecycle.trackAttempt('gw-1', dropHost.id)
        params.onAttempt(handle.attemptId)
        sshHostsStore.upsertHost('gw-1', dropHost)
        handle?.commit(dropHost, sshHostsStore.hostById('gw-1', dropHost.id))
        return dropHost
      })
      s.sshHostActions.onConnect({ gatewayWorkerId: 'gw-1', host: dropHost })
      await flush()
      sshHostsStore.removeGateway('gw-1')
      await flush()

      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(
        'Failed to connect SSH host "Drop Box": Gateway Worker went offline while connecting.',
      )

      sshHostsStore.reset()
      dispose()
    })
  })

  it('wakes only explicit returns observed in a live scope', async () => {
    await createRoot(async (dispose) => {
      const [user, setUser] = createSignal('one')
      mockListWorkers.mockResolvedValueOnce({
        workers: [
          worker('a', false),
          worker('b'),
          worker('gone', false),
        ],
      })
      const s = mount(user)
      await flush()
      mockListWorkers.mockRejectedValueOnce(new Error('lost'))
      await s.refetchWorkers()
      mockListWorkers.mockResolvedValueOnce({
        workers: [
          worker('a'),
          worker('b', false),
        ],
      })
      await s.refetchWorkers()
      expect(wakeWorkerStreams).toHaveBeenCalledExactlyOnceWith('a')
      mockListWorkers.mockResolvedValueOnce({
        workers: [
          worker('a'),
          worker('b'),
          worker('gone'),
        ],
      })
      await s.refetchWorkers()
      expect(wakeWorkerStreams.mock.calls.flat()).toEqual(['a', 'b'])
      mockListWorkers.mockResolvedValueOnce({
        workers: [
          worker('a', false),
        ],
      })
      await s.refetchWorkers()
      const old = deferred<unknown>()
      mockListWorkers.mockReturnValueOnce(old.promise).mockResolvedValue({
        workers: [
          worker('a'),
        ],
      })
      const stale = s.refetchWorkers()
      setUser('two')
      old.resolve({
        workers: [
          worker('a'),
        ],
      })
      await stale
      expect(wakeWorkerStreams).toHaveBeenCalledTimes(2)
      dispose()
    })
  })

  it.each([true, false])('returns the failure of each list batch when the first fails %s', async (firstFails) => {
    await createRoot(async (dispose) => {
      const s = mount()
      await flush()
      const first = deferred<unknown>()
      const second = deferred<unknown>()
      mockListWorkers.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
      const a = s.refreshWorkerList()
      const b = s.refreshWorkerList()
      const c = s.refreshWorkerList()
      if (firstFails)
        first.reject(new Error('first'))
      else
        first.resolve({ workers: [] })
      expect(await a).toEqual(firstFails ? 'first' : null)
      expect(s.workersRefreshing()).toBe(true)
      if (firstFails)
        second.resolve({ workers: [] })
      else
        second.reject(new Error('second'))
      const expected = firstFails ? null : 'second'
      expect(await Promise.all([b, c])).toEqual([expected, expected])
      expect(s.registry.error()).toBe(expected)
      expect(mockListWorkers).toHaveBeenCalledTimes(3)
      dispose()
    })
  })

  it('drops the offline gateway hint permanently on capability loss', async () => {
    await createRoot(async (dispose) => {
      const [capable, setCapable] = createSignal(true)
      mockWorkerInfo.mockImplementation(() => ({
        sshHostsEnabled: capable(),
      }))
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw'),
          worker('w', false),
        ],
      })
      const section = mount()
      await flush()
      sshHostsStore.setGatewayHosts('gw', [
        create(SshHostSchema, { id: 'host', workerId: 'w' }),
      ])
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('gw', false),
          worker('w', false),
        ],
      })
      await section.refetchWorkers()
      sshHostsStore.removeGateway('gw')
      expect(section.offlineGatewayFor('w')).toBe('gw')
      setCapable(false)
      expect(section.offlineGatewayFor('w')).toBeUndefined()
      setCapable(true)
      expect(section.offlineGatewayFor('w')).toBeUndefined()
      dispose()
    })
  })

  it('retains only lost links while the gateway stays offline and both IDs remain listed', async () => {
    await createRoot(async (dispose) => {
      const rows = (online: boolean) => ({
        workers: [
          worker('a', online),
          worker('b', online),
          worker('target', false),
        ],
      })
      mockListWorkers.mockResolvedValue(rows(true))
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const s = mount()
      await flush()
      for (const gw of ['b', 'a']) {
        sshHostsStore.setGatewayHosts(gw, [
          create(SshHostSchema, { id: 'same', workerId: 'target' }),
          create(SshHostSchema, { id: 'unlinked' }),
        ])
      }
      mockListWorkers.mockResolvedValue(rows(false))
      await s.refetchWorkers()
      for (const gw of ['a', 'b'])
        sshHostsStore.removeGateway(gw)
      expect(s.offlineGatewayFor('target')).toBe('a')
      expect(s.offlineGatewayFor('')).toBeUndefined()
      mockListWorkers.mockResolvedValue({
        workers: [
          worker('b', false),
          worker('target', false),
        ],
      })
      await s.refetchWorkers()
      expect(s.offlineGatewayFor('target')).toBe('b')
      mockListWorkers.mockResolvedValue(rows(true))
      await s.refetchWorkers()
      expect(s.offlineGatewayFor('target')).toBeUndefined()
      mockListWorkers.mockResolvedValue(rows(false))
      await s.refetchWorkers()
      expect(s.offlineGatewayFor('target')).toBeUndefined()
      dispose()
    })
  })

  it.each(['empty snapshot', 'local deletion'] as const)('ignores links removed before departure by %s and clears recorded links on scope retirement', async (removal) => {
    await createRoot(async (dispose) => {
      const [user, setUser] = createSignal('first')
      const rows = (online: boolean) => ({
        workers: [
          worker('gateway', online),
          worker('removed', false),
          worker('retained', false),
        ],
      })
      mockListWorkers.mockResolvedValue(rows(true))
      mockWorkerInfo.mockReturnValue({ sshHostsEnabled: true })
      const removed = create(SshHostSchema, { id: 'removed-host', workerId: 'removed' })
      const retained = create(SshHostSchema, { id: 'retained-host', workerId: 'retained' })
      const section = mount(user)
      try {
        await flush()
        sshHostsStore.setGatewayHosts('gateway', [removed, retained])
        if (removal === 'empty snapshot') {
          sshHostsStore.setGatewayHosts('gateway', [])
          sshHostsStore.setGatewayHosts('gateway', [retained])
        }
        else {
          sshHostsStore.removeHostLocal('gateway', removed.id)
        }
        mockListWorkers.mockResolvedValue(rows(false))
        await section.refetchWorkers()
        sshHostsStore.removeGateway('gateway')
        expect(section.offlineGatewayFor('retained')).toBe('gateway')
        expect(section.offlineGatewayFor('removed')).toBeUndefined()

        setUser('second')
        await section.refetchWorkers()
        expect(section.workers().map(w => w.id)).toContain('retained')
        expect(section.offlineGatewayFor('retained')).toBeUndefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('wakes on accepted local admission without inferring success from initial hydration', async () => {
    await createRoot(async (dispose) => {
      const [user, setUser] = createSignal('one')
      mount(user)
      await flush()
      const connected = {
        enabled: true,
        state: 'connected' as const,
        workerId: 'w1',
        instanceId: 'run',
        resetEpoch: 1,
        refuseWorkerCalls: false,
        errorMessage: '',
      }
      setMockLocalWorkerStatus(connected)
      expect(wakeWorkerStreams).not.toHaveBeenCalled()
      setMockLocalWorkerStatus({ ...connected, state: 'reconnecting' })
      setMockLocalWorkerStatus(connected)
      setMockLocalWorkerStatus({ ...connected })
      expect(wakeWorkerStreams).toHaveBeenCalledExactlyOnceWith('w1')
      setMockLocalWorkerStatus({
        ...connected,
        state: 'error',
        workerId: '',
        instanceId: '',
      })
      setMockLocalWorkerStatus({ ...connected, workerId: 'new', instanceId: 'run-2' })
      expect(wakeWorkerStreams.mock.calls.flat()).toEqual(['w1', 'new'])
      setMockLocalWorkerStatus({ ...connected, state: 'reconnecting' })
      setUser('two')
      setMockLocalWorkerStatus(connected)
      expect(wakeWorkerStreams).toHaveBeenCalledTimes(2)
      dispose()
    })
  })

  it('coalesces overlapping refetchWorkers calls and resolves awaiters after the trailing fetch finishes', async () => {
    const first = deferred<{ workers: Array<ReturnType<typeof create<typeof WorkerSchema>>> }>()
    const second = deferred<{ workers: Array<ReturnType<typeof create<typeof WorkerSchema>>> }>()
    mockListWorkers
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)

    await createRoot(async (dispose) => {
      const s = mount(() => 'u1')
      // Mount schedules the initial fetch via createEffect.
      await Promise.resolve()
      expect(mockListWorkers).toHaveBeenCalledTimes(1)
      expect(s.workersLoaded()).toBe(false)

      // Two overlapping refetch callers share one trailing fetch.
      let awaited1 = false
      let awaited2 = false
      const p1 = s.refetchWorkers().then(() => {
        awaited1 = true
      })
      const p2 = s.refetchWorkers().then(() => {
        awaited2 = true
      })

      first.resolve({ workers: [] })
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(2)
      expect(awaited1).toBe(false)
      expect(awaited2).toBe(false)

      second.resolve({
        workers: [
          create(WorkerSchema, { id: 'w-new', online: true }),
        ],
      })
      await Promise.all([p1, p2])
      expect(awaited1).toBe(true)
      expect(awaited2).toBe(true)
      expect(s.workersLoaded()).toBe(true)
      expect(s.workers().map(w => w.id)).toEqual(['w-new'])
      dispose()
    })
  })

  it('refetches workers and hydrates info when desktop local worker reports connected', async () => {
    mockListWorkers.mockResolvedValue({ workers: [] })
    setMockLocalWorkerStatus(null)

    await createRoot(async (dispose) => {
      mount(() => 'u1')
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(1)

      mockListWorkers.mockResolvedValueOnce({
        workers: [
          create(WorkerSchema, { id: 'w-local', online: true }),
        ],
      })
      setMockLocalWorkerStatus({
        enabled: true,
        state: 'connected',
        workerId: 'w-local',
        errorMessage: '',
        instanceId: 'run-1',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      })
      await flush()
      expect(mockListWorkers).toHaveBeenCalledTimes(2)
      expect(mockFetchWorkerInfo).toHaveBeenCalledWith('w-local')

      setMockLocalWorkerStatus(null)
      dispose()
    })
  })

  it('wires onForgetPassword on sshHostActions to platformBridge.forgetSshHostCredentials with toast feedback', async () => {
    mockShowInfoToast.mockReset()
    mockShowWarnToast.mockReset()
    mockForgetSshHostCredentials.mockReset()
    mockForgetSshHostCredentials.mockResolvedValueOnce({
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.9p1',
      interactiveSupported: true,
      agentSource: 'none',
      agentDetail: '',
      keyringAvailable: true,
      keyringLabel: 'macOS Keychain',
      keyringUnavailableReason: '',
      unlockedKeyCount: 0,
      sessionPasswordCount: 0,
    })

    const entry = {
      gatewayWorkerId: 'gw-1',
      host: create(SshHostSchema, {
        id: 'ssh-forget-1',
        workerId: '',
        config: create(SshHostConfigSchema, { target: 'prod-api', displayName: 'Prod API' }),
        status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
      }),
    }

    await createRoot(async (dispose) => {
      const s = mount(() => 'u1')
      await flush()

      s.sshHostActions.onForgetPassword?.(entry)
      await flush()
      expect(mockForgetSshHostCredentials).toHaveBeenCalledExactlyOnceWith('ssh-forget-1')
      expect(mockShowInfoToast).toHaveBeenCalledExactlyOnceWith('Cleared saved SSH passwords for "Prod API".')

      mockForgetSshHostCredentials.mockRejectedValueOnce(new Error('keychain locked'))
      s.sshHostActions.onForgetPassword?.(entry)
      await flush()
      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to clear saved SSH passwords for "Prod API": keychain locked')

      dispose()
    })
  })

  describe('renameWorker', () => {
    it('renames a plain online worker via WorkerSystemService.RenameWorker and updates the name cache', async () => {
      mockRenameWorker.mockReset().mockResolvedValueOnce({ name: 'Build Box' })
      mockApplyRenamed.mockReset()
      mockRemoveName.mockReset()
      mockShowWarnToast.mockReset()

      await createRoot(async (dispose) => {
        const s = mount(() => 'u1')
        await flush()

        await s.renameWorker({
          kind: 'worker',
          worker: worker('w-1', true),
          name: '  Build   Box  ',
        })

        expect(mockRenameWorker).toHaveBeenCalledExactlyOnceWith(
          'w-1',
          expect.objectContaining({
            name: 'Build Box',
            clientId: expect.stringMatching(/:worker-meta$/),
            clientSeq: expect.any(BigInt),
          }),
        )
        expect(mockApplyRenamed).toHaveBeenLastCalledWith('w-1', 'Build Box')
        expect(mockShowWarnToast).not.toHaveBeenCalled()
        dispose()
      })
    })

    it('syncs gateway SSH displayName and online remote worker name when renaming an SSH-linked worker', async () => {
      mockUpdateSshHost.mockReset().mockResolvedValue({})
      mockRenameWorker.mockReset().mockResolvedValueOnce({ name: 'GPU Box' })
      mockApplyRenamed.mockReset()
      mockRemoveName.mockReset()
      mockShowWarnToast.mockReset()

      const sshEntry = {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-1',
          workerId: 'w-ssh-1',
          config: create(SshHostConfigSchema, { target: 'alice@gpu', displayName: 'Old GPU' }),
          status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
        }),
      }

      await createRoot(async (dispose) => {
        const s = mount(() => 'u1')
        await flush()

        await s.renameWorker({
          kind: 'worker',
          worker: worker('w-ssh-1', true),
          name: 'GPU Box',
          sshHost: sshEntry,
        })

        expect(mockUpdateSshHost).toHaveBeenCalledOnce()
        expect(mockUpdateSshHost.mock.calls[0]?.[0]).toMatchObject({
          gatewayWorkerId: 'gw-1',
          id: 'ssh-1',
          connectNow: false,
          config: expect.objectContaining({ target: 'alice@gpu', displayName: 'GPU Box' }),
        })
        expect(mockRenameWorker).toHaveBeenCalledExactlyOnceWith(
          'w-ssh-1',
          expect.objectContaining({
            name: 'GPU Box',
            clientId: expect.stringMatching(/:worker-meta$/),
            clientSeq: expect.any(BigInt),
          }),
        )
        expect(mockApplyRenamed).toHaveBeenLastCalledWith('w-ssh-1', 'GPU Box')
        dispose()
      })
    })

    it('updates gateway SSH displayName without calling RenameWorker when an SSH-linked worker is offline', async () => {
      mockUpdateSshHost.mockReset().mockResolvedValue({})
      mockRenameWorker.mockReset()
      mockApplyRenamed.mockReset()

      const sshEntry = {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-off',
          workerId: 'w-ssh-off',
          config: create(SshHostConfigSchema, { target: 'bob@off', displayName: 'Old Off' }),
          status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
        }),
      }

      await createRoot(async (dispose) => {
        const s = mount(() => 'u1')
        await flush()

        await s.renameWorker({
          kind: 'worker',
          worker: worker('w-ssh-off', false),
          name: 'Renamed Off',
          sshHost: sshEntry,
        })

        expect(mockUpdateSshHost).toHaveBeenCalledOnce()
        expect(mockRenameWorker).not.toHaveBeenCalled()
        expect(mockApplyRenamed).toHaveBeenCalledExactlyOnceWith('w-ssh-off', 'Renamed Off')
        dispose()
      })
    })

    it('renames an unlinked SSH host without calling RenameWorker and surfaces errors via warning toast', async () => {
      mockUpdateSshHost.mockReset().mockResolvedValueOnce({}).mockRejectedValueOnce(new Error('gateway rejected'))
      mockRenameWorker.mockReset()
      mockApplyRenamed.mockReset()
      mockRemoveName.mockReset()
      mockShowWarnToast.mockReset()

      const sshEntry = {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-unlinked',
          workerId: '',
          config: create(SshHostConfigSchema, { target: 'alice@staging', displayName: 'Old Staging' }),
          status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
        }),
      }

      await createRoot(async (dispose) => {
        const s = mount(() => 'u1')
        await flush()

        await s.renameWorker({
          kind: 'sshHost',
          sshHost: sshEntry,
          name: 'Staging Box',
        })
        expect(mockUpdateSshHost).toHaveBeenCalledOnce()
        expect(mockRenameWorker).not.toHaveBeenCalled()
        expect(mockApplyRenamed).not.toHaveBeenCalled()
        expect(mockShowWarnToast).not.toHaveBeenCalled()

        await s.renameWorker({
          kind: 'sshHost',
          sshHost: sshEntry,
          name: 'Failing Rename',
        })
        // The toast shows the message of an error that it gets as the second argument.
        expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to rename the Worker', expect.objectContaining({ message: 'gateway rejected' }))
        dispose()
      })
    })

    it('does not update gateway SSH host when renaming an online linked worker fails', async () => {
      mockUpdateSshHost.mockReset().mockResolvedValue({})
      mockRenameWorker.mockReset().mockRejectedValueOnce(new Error('remote rejected'))
      mockApplyRenamed.mockReset()
      mockRemoveName.mockReset()
      mockShowWarnToast.mockReset()

      const sshEntry = {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-fail',
          workerId: 'w-ssh-fail',
          config: create(SshHostConfigSchema, { target: 'alice@gpu', displayName: 'Old GPU' }),
          status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
        }),
      }

      await createRoot(async (dispose) => {
        const s = mount(() => 'u1')
        await flush()

        await s.renameWorker({
          kind: 'worker',
          worker: worker('w-ssh-fail', true),
          name: 'New GPU',
          sshHost: sshEntry,
        })

        expect(mockRenameWorker).toHaveBeenCalledExactlyOnceWith(
          'w-ssh-fail',
          expect.objectContaining({
            name: 'New GPU',
            clientId: expect.stringMatching(/:worker-meta$/),
            clientSeq: expect.any(BigInt),
          }),
        )
        expect(mockUpdateSshHost).not.toHaveBeenCalled()
        expect(mockApplyRenamed).not.toHaveBeenCalled()
        expect(mockRemoveName).not.toHaveBeenCalled()
        expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to rename the Worker', expect.objectContaining({ message: 'remote rejected' }))
        dispose()
      })
    })

    it('fans out worker inline rename across all online gateways linked to the worker and warns on sibling failure', async () => {
      mockUpdateSshHost.mockReset().mockResolvedValueOnce({}).mockRejectedValueOnce(new Error('gw-2 busy'))
      mockRenameWorker.mockReset().mockResolvedValueOnce({ name: 'Multi GPU' })
      mockApplyRenamed.mockReset()
      mockRemoveName.mockReset()
      mockShowWarnToast.mockReset()

      const primaryEntry = {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-primary',
          workerId: 'w-multi',
          config: create(SshHostConfigSchema, { target: 'alice@gpu', displayName: 'Old GPU' }),
          status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
        }),
      }
      const siblingEntry = {
        gatewayWorkerId: 'gw-2',
        host: create(SshHostSchema, {
          id: 'ssh-sibling',
          workerId: 'w-multi',
          config: create(SshHostConfigSchema, { target: 'alice@gpu', displayName: 'Old GPU' }),
          status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
        }),
      }
      sshHostsStore.setGatewayHosts('gw-1', [primaryEntry.host])
      sshHostsStore.setGatewayHosts('gw-2', [siblingEntry.host])

      await createRoot(async (dispose) => {
        try {
          const s = mount(() => 'u1')
          await flush()

          await s.renameWorker({
            kind: 'worker',
            worker: worker('w-multi', true),
            name: 'Multi GPU',
            sshHost: primaryEntry,
          })

          expect(mockRenameWorker).toHaveBeenCalledExactlyOnceWith(
            'w-multi',
            expect.objectContaining({
              name: 'Multi GPU',
              clientId: expect.stringMatching(/:worker-meta$/),
              clientSeq: expect.any(BigInt),
            }),
          )
          expect(mockUpdateSshHost).toHaveBeenCalledTimes(2)
          expect(mockUpdateSshHost.mock.calls[0]?.[0]).toMatchObject({ gatewayWorkerId: 'gw-1', id: 'ssh-primary' })
          expect(mockUpdateSshHost.mock.calls[1]?.[0]).toMatchObject({ gatewayWorkerId: 'gw-2', id: 'ssh-sibling' })
          expect(mockApplyRenamed).toHaveBeenLastCalledWith('w-multi', 'Multi GPU')
          expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Renamed the Worker, but some SSH gateways still show the old name. gw-2 busy')
        }
        finally {
          sshHostsStore.reset()
          dispose()
        }
      })
    })
  })

  describe('update and version mismatch remediation dialogs', () => {
    it('routes both SSH update entries to a fresh Worker review and drops stale host clicks', async () => {
      mockConnectSshHost.mockReset()
      mockListWorkers.mockReset().mockResolvedValue({
        workers: [
          create(WorkerSchema, { id: 'gw-1', online: true, registeredBy: 'u1' }),
          create(WorkerSchema, { id: 'w-ssh', online: true, registeredBy: 'u1' }),
        ],
      })
      mockWorkerInfo.mockImplementation((id: string) => {
        if (id === 'gw-1') {
          return {
            name: 'Local GW',
            sshHostsEnabled: true,
            sshAvailable: true,
            version: '0.0.1-dev',
            commitHash: 'fad9377',
          }
        }
        if (id === 'w-ssh') {
          return {
            name: 'devbox',
            version: '0.0.1-dev',
            commitHash: 'f9a8603',
            commitTime: '2026-12-18T00:00:00Z',
          }
        }
        return null
      })

      const hubSpy = vi.spyOn(systemInfo, 'getBackendBuildInfo').mockReturnValue({
        version: '0.0.1-dev',
        commitHash: '2222222',
        commitTime: '2026-12-20T00:00:00Z',
        buildTime: '',
        branch: '',
      })
      const sshHost = create(SshHostSchema, {
        id: 'ssh-upd-1',
        workerId: 'w-ssh',
        config: create(SshHostConfigSchema, { target: 'devbox', displayName: 'devbox' }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.CONNECTED,
          runtimeId: 'session',
          generation: 1n,
          refreshBuild: { version: '0.0.1-dev', commitHash: 'fad9377', commitTime: '2026-12-19T00:00:00Z' },
        }),
      })
      mockConnectSshHost.mockResolvedValue(sshHost)

      const container = document.createElement('div')
      document.body.appendChild(container)
      let disposeRender: (() => void) | undefined
      await createRoot(async (dispose) => {
        try {
          sshHostsStore.setGatewayHosts('gw-1', [sshHost])
          const s = mount(() => 'u1')
          await flush()
          disposeRender = render(() => createComponent(s.Dialogs, {}), container)

          expect(s.buildNoticeFor('w-ssh')).toBe('update_available')
          expect(s.buildNoticeFor('w-standalone')).toBeUndefined()

          // openWorkerRemediation routes an SSH Worker with an online gateway to the update dialog.
          s.openWorkerRemediation('w-ssh')
          await flush()
          expect(onWorkerLifecycle).toHaveBeenCalledExactlyOnceWith('w-ssh')
          expect(mockConnectSshHost).not.toHaveBeenCalled()

          // Standalone Worker routes to the standalone version mismatch details dialog.
          s.openWorkerRemediation('w-standalone')
          await flush()
          const detailsDialog = document.body.querySelector('[data-testid="worker-version-mismatch-dialog"]')
          expect(detailsDialog).not.toBeNull()
          expect(detailsDialog?.textContent).toContain('leapmux daemon worker restart')
          document.body.querySelector<HTMLButtonElement>('[data-testid="close-version-mismatch-dialog"]')?.click()
          await flush()
          expect(document.body.querySelector('[data-testid="worker-version-mismatch-dialog"]')).toBeNull()

          s.openWorkerRemediation('w-ssh')
          await flush()
          expect(onWorkerLifecycle).toHaveBeenCalledTimes(2)
          const olderTarget = create(SshHostSchema, {
            ...sshHost,
            status: create(SshHostStatusSchema, {
              state: SshHostState.CONNECTED,
              runtimeId: 'session',
              generation: 1n,
              refreshBuild: { version: '0.0.1-dev', commitHash: 'fffffff', commitTime: '2026-12-17T00:00:00Z' },
            }),
          })
          sshHostsStore.setGatewayHosts('gw-1', [olderTarget])
          await flush()
          s.sshHostActions.onUpdateWorker?.({ gatewayWorkerId: 'gw-1', host: sshHost })
          expect(onWorkerLifecycle).toHaveBeenCalledTimes(2)

          // Ambiguous, disconnected and host-managed routes cannot stage an update.
          const inactive = create(SshHostSchema, {
            ...sshHost,
            id: 'inactive',
            status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED, refreshBuild: sshHost.status?.refreshBuild }),
          })
          const existing = create(SshHostSchema, {
            ...sshHost,
            config: { ...sshHost.config!, binarySource: SshBinarySource.EXISTING },
          })
          for (const hosts of [
            [inactive, olderTarget],
            [inactive],
            [existing],
          ]) {
            sshHostsStore.setGatewayHosts('gw-1', hosts)
            s.openWorkerRemediation('w-ssh')
            await flush()
            const dialog = container.querySelector('[data-testid="worker-version-mismatch-dialog"]')
            expect(dialog).not.toBeNull()
            expect(dialog?.querySelector('[data-testid="review-ssh-refresh"]')).toBeNull()
            expect(dialog?.textContent).toContain(hosts[0] === existing
              ? 'on the SSH host'
              : 'leapmux ssh update devbox')
            dialog?.querySelector<HTMLButtonElement>('[data-testid="close-version-mismatch-dialog"]')?.click()
            await flush()
          }
          sshHostsStore.setGatewayHosts('gw-1', [olderTarget])
          expect(s.buildNoticeFor('w-ssh')).toBe('version_mismatch')
          s.openWorkerRemediation('w-ssh')
          await flush()
          const review = document.body.querySelector<HTMLButtonElement>('[data-testid="review-ssh-refresh"]')
          expect(review).not.toBeNull()
          review?.click()
          await flush()
          expect(onWorkerLifecycle).toHaveBeenCalledTimes(3)
          expect(mockConnectSshHost).not.toHaveBeenCalled()

          // SSH Worker whose gateway goes offline routes to the SSH-specific version mismatch details dialog.
          s.applyWorkersDelta([
            worker('gw-1', false),
            worker('w-ssh', true),
          ])
          await flush()
          expect(s.buildNoticeFor('w-ssh')).toBe('version_mismatch')
          s.openWorkerRemediation('w-ssh')
          await flush()
          const sshDetailsDialog = document.body.querySelector('[data-testid="worker-version-mismatch-dialog"]')
          expect(sshDetailsDialog).not.toBeNull()
          expect(sshDetailsDialog?.textContent).toContain('managed over SSH via Local GW')
          expect(sshDetailsDialog?.textContent).toContain('leapmux ssh update devbox')
          expect(sshDetailsDialog?.textContent).not.toContain('leapmux daemon worker restart')
          document.body.querySelector<HTMLButtonElement>('[data-testid="close-version-mismatch-dialog"]')?.click()
          await flush()
          expect(document.body.querySelector('[data-testid="worker-version-mismatch-dialog"]')).toBeNull()
        }
        finally {
          hubSpy.mockRestore()
          disposeRender?.()
          container.remove()
          sshHostsStore.reset()
          dispose()
        }
      })
    })
  })
})
