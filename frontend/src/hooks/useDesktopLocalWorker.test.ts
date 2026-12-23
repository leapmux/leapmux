/// <reference types="vitest/globals" />
import type { LocalWorkerStatus, PlatformCapabilities } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { deferred, settle } from '~/test-support/async'
import { captureLoggerOutput } from '~/test-support/loggerCapture'
import { useDesktopLocalWorker } from './useDesktopLocalWorker'

const DISTRIBUTED_CAPS: PlatformCapabilities = {
  mode: 'tauri-desktop-distributed',
  tunnels: true,
  localWorker: true,
  appControl: true,
  windowControl: true,
  systemPermissions: true,
  localSolo: false,
  sshInteractiveAuth: true,
  seeThroughWindow: false,
}

const mockIsTauri = vi.hoisted(() => ({ value: true }))
const mockCaps = vi.hoisted(() => ({
  value: {
    mode: 'tauri-desktop-distributed',
    tunnels: true,
    localWorker: true,
    appControl: true,
    windowControl: true,
    systemPermissions: true,
    localSolo: false,
    sshInteractiveAuth: true,
    seeThroughWindow: false,
  } as PlatformCapabilities,
}))

const mockReconcile = vi.hoisted(() => vi.fn())
const mockSetEnabled = vi.hoisted(() => vi.fn())

vi.mock('~/api/platformBridge', () => ({
  isTauriApp: () => mockIsTauri.value,
  getCapabilities: () => mockCaps.value,
  platformBridge: {
    reconcileLocalWorker: (...a: unknown[]) => mockReconcile(...a),
    setLocalWorkerEnabled: (...a: unknown[]) => mockSetEnabled(...a),
  },
}))

const authMocks = vi.hoisted(() => ({
  loading: (): boolean => false,
  user: () => null as { id: string } | null,
  workerTrustScope: () => ({
    userId: null,
    storageAccount: null,
    generation: 1,
    signal: new AbortController().signal,
  } as WorkerTrustScope),
}))

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    loading: () => authMocks.loading(),
    user: () => authMocks.user(),
    workerTrustScope: () => authMocks.workerTrustScope(),
  }),
}))

beforeEach(() => {
  vi.clearAllMocks()
  mockIsTauri.value = true
  mockCaps.value = { ...DISTRIBUTED_CAPS }
  mockReconcile.mockResolvedValue({
    enabled: false,
    state: 'disabled',
    workerId: '',
    errorMessage: '',
    instanceId: '',
    resetEpoch: 0,
    refuseWorkerCalls: false,
  } satisfies LocalWorkerStatus)
})

describe('useDesktopLocalWorker', () => {
  it('never calls reconcileLocalWorker before auth.user is adopted and calls it once adopted', async () => {
    const [loading, setLoading] = createSignal(true)
    const [user, setUser] = createSignal<{ id: string } | null>(null)
    const [scope, setScope] = createSignal<WorkerTrustScope>({
      userId: null,
      storageAccount: null,
      generation: 1,
      signal: new AbortController().signal,
    })
    authMocks.loading = loading
    authMocks.user = user
    authMocks.workerTrustScope = scope

    await createRoot(async (dispose) => {
      const result = useDesktopLocalWorker()
      expect(result).toBeUndefined()
      await settle()
      expect(mockReconcile).not.toHaveBeenCalled()

      // Finish loading with no user (login screen) -> still must not reconcile.
      setLoading(false)
      await settle()
      expect(mockReconcile).not.toHaveBeenCalled()

      // Adopt user identity -> reconciles once with the adopted scope and never writes enabled.
      const adoptedScope: WorkerTrustScope = {
        userId: 'u-1',
        storageAccount: storageAccountFor(TEST_HUB, 'u-1'),
        generation: 2,
        signal: new AbortController().signal,
      }
      mockReconcile.mockResolvedValueOnce({
        enabled: true,
        state: 'connected',
        workerId: 'wrk-local-1',
        errorMessage: '',
        instanceId: 'run-1',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      } satisfies LocalWorkerStatus)
      setUser({ id: 'u-1' })
      setScope(adoptedScope)
      await settle()

      expect(mockReconcile).toHaveBeenCalledExactlyOnceWith(adoptedScope)
      expect(mockSetEnabled).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('suppresses warnings for in-flight reconcileLocalWorker rejections after WorkerTrustScope.signal aborts', async () => {
    const pending = deferred<LocalWorkerStatus>()
    mockReconcile.mockReturnValueOnce(pending.promise)

    const abort = new AbortController()
    const [user] = createSignal<{ id: string } | null>({ id: 'u-1' })
    const [scope] = createSignal<WorkerTrustScope>({
      userId: 'u-1',
      storageAccount: storageAccountFor(TEST_HUB, 'u-1'),
      generation: 1,
      signal: abort.signal,
    })
    authMocks.loading = () => false
    authMocks.user = user
    authMocks.workerTrustScope = scope

    const logs = captureLoggerOutput()
    try {
      await createRoot(async (dispose) => {
        useDesktopLocalWorker()
        await settle()
        expect(mockReconcile).toHaveBeenCalledOnce()

        abort.abort()
        pending.reject(new Error('account changed'))
        await settle()

        expect(logs.messages('warn', 'desktopLocalWorker')).toEqual([])
        dispose()
      })
    }
    finally {
      logs.restore()
    }
  })

  it('does nothing when capabilities.localWorker is false', async () => {
    mockCaps.value = { ...mockCaps.value, localWorker: false }
    authMocks.loading = () => false
    authMocks.user = () => ({ id: 'u-1' })
    authMocks.workerTrustScope = () => ({
      userId: 'u-1',
      storageAccount: storageAccountFor(TEST_HUB, 'u-1'),
      generation: 1,
      signal: new AbortController().signal,
    })

    await createRoot(async (dispose) => {
      useDesktopLocalWorker()
      await settle()
      expect(mockReconcile).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('keeps in-flight reconcileLocalWorker active when auth.user refreshes for the same WorkerTrustScope', async () => {
    const pending = deferred<LocalWorkerStatus>()
    mockReconcile.mockReturnValueOnce(pending.promise)

    const abort = new AbortController()
    const removeListenerSpy = vi.spyOn(abort.signal, 'removeEventListener')
    const [user, setUser] = createSignal<{ id: string } | null>({ id: 'u-1' })
    const [scope] = createSignal<WorkerTrustScope>({
      userId: 'u-1',
      storageAccount: storageAccountFor(TEST_HUB, 'u-1'),
      generation: 1,
      signal: abort.signal,
    })
    authMocks.loading = () => false
    authMocks.user = user
    authMocks.workerTrustScope = scope

    const logs = captureLoggerOutput()
    try {
      await createRoot(async (dispose) => {
        const result = useDesktopLocalWorker()
        expect(result).toBeUndefined()
        await settle()
        expect(mockReconcile).toHaveBeenCalledTimes(1)

        // Refreshing auth.user with a new object for the same scope must NOT run onCleanup or cancel the in-flight reconcile.
        setUser({ id: 'u-1' })
        await settle()
        expect(removeListenerSpy).not.toHaveBeenCalled()
        expect(mockReconcile).toHaveBeenCalledTimes(1)

        // A real rejection still logs a warning instead of being swallowed as canceled.
        pending.reject(new Error('sidecar unavailable'))
        await settle()
        expect(logs.messages('warn', 'desktopLocalWorker')).toHaveLength(1)
        dispose()
      })
    }
    finally {
      logs.restore()
    }
  })
})
