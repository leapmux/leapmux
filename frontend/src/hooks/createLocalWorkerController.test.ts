/// <reference types="vitest/globals" />
import type { LocalWorkerStatus } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { deferred, flush } from '~/test-support/async'
import { createLocalWorkerController, formatLocalWorkerStatus } from './createLocalWorkerController'

const mockGetStatus = vi.hoisted(() => vi.fn())
const mockSetEnabled = vi.hoisted(() => vi.fn())
const mockConfirmStop = vi.hoisted(() => vi.fn())
const mockStatusState = vi.hoisted(() => ({
  get: (): LocalWorkerStatus | null => null,
  set: (_next: LocalWorkerStatus | null) => {},
}))

const [mockStatus, setMockStatus] = createSignal<LocalWorkerStatus | null>(null)
mockStatusState.get = mockStatus
mockStatusState.set = setMockStatus

vi.mock('~/api/platformBridge', () => ({
  getCapabilities: () => ({
    mode: 'tauri-desktop-distributed',
    tunnels: true,
    localWorker: true,
    appControl: true,
    windowControl: true,
    systemPermissions: true,
    localSolo: false,
  }),
  platformBridge: {
    localWorkerStatus: () => mockStatusState.get(),
    getLocalWorkerStatus: (...a: unknown[]) => mockGetStatus(...a),
    setLocalWorkerEnabled: (...a: unknown[]) => mockSetEnabled(...a),
  },
}))

vi.mock('~/lib/localStopConfirm', () => ({
  requestStopLocalWorkerConfirm: (...a: unknown[]) => mockConfirmStop(...a),
}))

function makeScope(userId = 'user-1'): { scope: WorkerTrustScope, controller: AbortController } {
  const controller = new AbortController()
  return {
    controller,
    scope: {
      userId,
      storageAccount: storageAccountFor(TEST_HUB, userId),
      generation: 1,
      signal: controller.signal,
    },
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  setMockStatus(null)
  mockGetStatus.mockResolvedValue({
    enabled: false,
    state: 'disabled',
    workerId: '',
    errorMessage: '',
    instanceId: '',
    resetEpoch: 1,
  })
  mockSetEnabled.mockResolvedValue({
    enabled: true,
    state: 'starting',
    workerId: '',
    errorMessage: '',
    instanceId: '',
    resetEpoch: 1,
  })
  mockConfirmStop.mockResolvedValue(true)
})

describe('formatLocalWorkerStatus', () => {
  it('formats each status state for display', () => {
    expect(formatLocalWorkerStatus(null)).toEqual({
      label: 'Checking status...',
      tone: 'warning',
      spinning: true,
      statusToken: 'loading',
    })
    expect(formatLocalWorkerStatus({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
    }).label).toBe('Disabled')
    expect(formatLocalWorkerStatus({
      enabled: true,
      state: 'starting',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
    }).label).toBe('Starting...')
    expect(formatLocalWorkerStatus({
      enabled: true,
      state: 'connected',
      workerId: 'w-1',
      errorMessage: '',
      instanceId: 'run-1',
      resetEpoch: 1,
    }).label).toBe('Connected')
    expect(formatLocalWorkerStatus({
      enabled: true,
      state: 'reconnecting',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
    }).label).toBe('Reconnecting...')
    expect(formatLocalWorkerStatus({
      enabled: false,
      state: 'stopping',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
    }).label).toBe('Stopping...')
    expect(formatLocalWorkerStatus({
      enabled: true,
      state: 'error',
      workerId: '',
      errorMessage: 'port busy',
      instanceId: '',
      resetEpoch: 1,
    }).label).toBe('Error: port busy')
  })
})

describe('createLocalWorkerController', () => {
  it('skips fetching when inactive and fetches once when active', async () => {
    const { scope } = makeScope()
    const [active, setActive] = createSignal(false)

    await createRoot(async (dispose) => {
      createLocalWorkerController({
        scope: () => scope,
        active,
      })
      await flush()
      expect(mockGetStatus).not.toHaveBeenCalled()

      setActive(true)
      await flush()
      expect(mockGetStatus).toHaveBeenCalledOnce()
      dispose()
    })
  })

  it('enables without stop confirmation and clears prior errors on live status updates', async () => {
    const { scope } = makeScope()
    await createRoot(async (dispose) => {
      const ctrl = createLocalWorkerController({
        scope: () => scope,
      })
      await flush()

      mockSetEnabled.mockRejectedValueOnce(new Error('sidecar failed'))
      expect(await ctrl.enable()).toBe(false)
      expect(ctrl.error()).toBe('sidecar failed')
      expect(mockConfirmStop).not.toHaveBeenCalled()

      setMockStatus({
        enabled: true,
        state: 'starting',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
      })
      await flush()
      expect(ctrl.error()).toBeNull()

      expect(await ctrl.enable()).toBe(true)
      expect(mockSetEnabled).toHaveBeenLastCalledWith(scope, true)
      dispose()
    })
  })

  it('requires busy-work confirmation before disabling and aborts when cancelled', async () => {
    const { scope } = makeScope()
    mockConfirmStop.mockResolvedValueOnce(false)

    await createRoot(async (dispose) => {
      const ctrl = createLocalWorkerController({
        scope: () => scope,
      })
      await flush()

      expect(await ctrl.setEnabled(false)).toBe(false)
      expect(mockConfirmStop).toHaveBeenCalledOnce()
      expect(mockSetEnabled).not.toHaveBeenCalled()

      mockConfirmStop.mockResolvedValueOnce(true)
      expect(await ctrl.setEnabled(false)).toBe(true)
      expect(mockSetEnabled).toHaveBeenCalledExactlyOnceWith(scope, false)
      dispose()
    })
  })

  it('ignores actions on an aborted or empty scope and discards stale rejections after scope switch', async () => {
    const first = makeScope('user-1')
    const second = makeScope('user-2')
    const [scope, setScope] = createSignal<WorkerTrustScope | undefined>(first.scope)
    const pendingEnable = deferred<LocalWorkerStatus>()
    mockSetEnabled.mockReturnValueOnce(pendingEnable.promise)

    await createRoot(async (dispose) => {
      const ctrl = createLocalWorkerController({ scope })
      await flush()

      const enablePromise = ctrl.enable()
      first.controller.abort()
      setScope(second.scope)
      pendingEnable.reject(new Error('aborted user error'))

      expect(await enablePromise).toBe(false)
      expect(ctrl.error()).toBeNull()
      expect(ctrl.pending()).toBe(false)

      // Refuses acting when scope has no userId.
      setScope(undefined)
      expect(await ctrl.enable()).toBe(false)
      expect(mockSetEnabled).toHaveBeenCalledOnce()
      dispose()
    })
  })
})
