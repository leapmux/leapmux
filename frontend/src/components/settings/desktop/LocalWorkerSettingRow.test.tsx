/// <reference types="vitest/globals" />
import type { LocalWorkerStatus, PlatformCapabilities } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { deferred, flush } from '~/test-support/async'
import { LocalWorkerSettingRow } from './LocalWorkerSettingRow'

const DISTRIBUTED_CAPS: PlatformCapabilities = {
  mode: 'tauri-desktop-distributed',
  tunnels: true,
  localWorker: true,
  appControl: true,
  windowControl: true,
  systemPermissions: true,
  localSolo: false,
}

const mockCaps = vi.hoisted(() => ({
  value: {
    mode: 'tauri-desktop-distributed',
    tunnels: true,
    localWorker: true,
    appControl: true,
    windowControl: true,
    systemPermissions: true,
    localSolo: false,
  } as PlatformCapabilities,
}))

const mockGetStatus = vi.hoisted(() => vi.fn())
const mockSetEnabled = vi.hoisted(() => vi.fn())
const mockOnStatusChanged = vi.hoisted(() => vi.fn())
const mockCheckFda = vi.hoisted(() => vi.fn())
const mockOpenFda = vi.hoisted(() => vi.fn())
const mockConfirmStop = vi.hoisted(() => vi.fn())

vi.mock('~/api/platformBridge', () => ({
  getCapabilities: () => mockCaps.value,
  platformBridge: {
    getLocalWorkerStatus: (...a: unknown[]) => mockGetStatus(...a),
    setLocalWorkerEnabled: (...a: unknown[]) => mockSetEnabled(...a),
    onLocalWorkerStatusChanged: (...a: unknown[]) => mockOnStatusChanged(...a),
    checkFullDiskAccess: (...a: unknown[]) => mockCheckFda(...a),
    openFullDiskAccessSettings: (...a: unknown[]) => mockOpenFda(...a),
  },
}))

vi.mock('~/lib/soloStopConfirm', () => ({
  requestStopLocalWorkerConfirm: (...a: unknown[]) => mockConfirmStop(...a),
}))

let currentScope: WorkerTrustScope
vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    workerTrustScope: () => currentScope,
  }),
}))

let statusListener: ((status: LocalWorkerStatus) => void) | undefined
let unlistenMock: ReturnType<typeof vi.fn<() => void>>

beforeEach(() => {
  vi.clearAllMocks()
  statusListener = undefined
  unlistenMock = vi.fn<() => void>()
  mockCaps.value = { ...DISTRIBUTED_CAPS }
  currentScope = {
    userId: 'user-1',
    storageAccount: storageAccountFor(TEST_HUB, 'user-1'),
    generation: 1,
    signal: new AbortController().signal,
  }
  mockGetStatus.mockResolvedValue({
    enabled: false,
    state: 'disabled',
    workerId: '',
    errorMessage: '',
    resetEpoch: 0,
  } satisfies LocalWorkerStatus)
  mockOnStatusChanged.mockImplementation(async (cb: (status: LocalWorkerStatus) => void) => {
    statusListener = cb
    return unlistenMock
  })
  mockCheckFda.mockResolvedValue(true)
  mockOpenFda.mockResolvedValue(undefined)
  mockConfirmStop.mockResolvedValue(true)
})

afterEach(() => {
  cleanup()
})

describe('LocalWorkerSettingRow', () => {
  it('stays hidden when capabilities.localWorker is false', () => {
    mockCaps.value = { ...mockCaps.value, localWorker: false }
    const { container } = render(() => <LocalWorkerSettingRow />)
    expect(container.firstChild).toBeNull()
    expect(mockGetStatus).not.toHaveBeenCalled()
    expect(mockOnStatusChanged).not.toHaveBeenCalled()
  })

  it('fetches status, toggles ON without busy confirmation, and updates live from status events', async () => {
    mockSetEnabled.mockResolvedValueOnce({
      enabled: true,
      state: 'starting',
      workerId: '',
      errorMessage: '',
      resetEpoch: 0,
    } satisfies LocalWorkerStatus)

    render(() => <LocalWorkerSettingRow />)

    const toggle = await screen.findByTestId('local-worker-toggle') as HTMLInputElement
    await waitFor(() => expect(toggle).not.toBeDisabled())
    expect(toggle.checked).toBe(false)
    expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Disabled')

    fireEvent.click(toggle)
    await waitFor(() => {
      expect(mockSetEnabled).toHaveBeenCalledExactlyOnceWith(currentScope, true)
    })
    expect(mockConfirmStop).not.toHaveBeenCalled()
    expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Starting...')

    statusListener?.({
      enabled: true,
      state: 'connected',
      workerId: 'wrk_01J9',
      errorMessage: '',
      resetEpoch: 0,
    })
    await waitFor(() => {
      expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Connected')
      expect(screen.getByTestId('local-worker-id')).toHaveTextContent('(wrk_01J9)')
    })
  })

  it('requires busy-work confirmation before toggling OFF and reverts switch when cancelled', async () => {
    mockGetStatus.mockResolvedValueOnce({
      enabled: true,
      state: 'connected',
      workerId: 'wrk_01J9',
      errorMessage: '',
      resetEpoch: 0,
    } satisfies LocalWorkerStatus)
    mockConfirmStop.mockResolvedValueOnce(false)

    render(() => <LocalWorkerSettingRow />)

    const toggle = await screen.findByTestId('local-worker-toggle') as HTMLInputElement
    await waitFor(() => expect(toggle.checked).toBe(true))

    // Cancel busy confirmation -> must not call setLocalWorkerEnabled and must restore checked=true.
    fireEvent.click(toggle)
    await waitFor(() => expect(mockConfirmStop).toHaveBeenCalledOnce())
    await waitFor(() => expect(toggle.checked).toBe(true))
    expect(mockSetEnabled).not.toHaveBeenCalled()

    // Confirm busy confirmation -> stops local Worker.
    mockConfirmStop.mockResolvedValueOnce(true)
    mockSetEnabled.mockResolvedValueOnce({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      resetEpoch: 0,
    } satisfies LocalWorkerStatus)

    fireEvent.click(toggle)
    await waitFor(() => {
      expect(mockSetEnabled).toHaveBeenCalledExactlyOnceWith(currentScope, false)
      expect(toggle.checked).toBe(false)
    })
  })

  it('renders macOS Full Disk Access notice and opens System Settings on click', async () => {
    mockCheckFda.mockResolvedValueOnce(false)

    render(() => <LocalWorkerSettingRow />)

    expect(await screen.findByTestId('local-worker-fda-notice')).toHaveTextContent('macOS Full Disk Access not granted')
    fireEvent.click(screen.getByTestId('local-worker-open-fda'))
    expect(mockOpenFda).toHaveBeenCalledOnce()
  })

  it('ignores stale getLocalWorkerStatus and setLocalWorkerEnabled replies after a newer status push event', async () => {
    const initialStatus = deferred<LocalWorkerStatus>()
    mockGetStatus.mockReturnValueOnce(initialStatus.promise)

    render(() => <LocalWorkerSettingRow />)

    const toggle = await screen.findByTestId('local-worker-toggle') as HTMLInputElement
    await waitFor(() => expect(statusListener).toBeDefined())

    // Live push event reports CONNECTED while initial getLocalWorkerStatus is still pending.
    statusListener?.({
      enabled: true,
      state: 'connected',
      workerId: 'wrk_live',
      errorMessage: '',
      resetEpoch: 1,
    })
    await waitFor(() => {
      expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Connected')
      expect(toggle.checked).toBe(true)
    })

    // Late initial getLocalWorkerStatus resolves with stale STARTING; must not overwrite CONNECTED.
    initialStatus.resolve({
      enabled: true,
      state: 'starting',
      workerId: '',
      errorMessage: '',
      resetEpoch: 1,
    })
    await flush()
    expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Connected')
    expect(screen.getByTestId('local-worker-id')).toHaveTextContent('(wrk_live)')

    // Toggle OFF starts pending setLocalWorkerEnabled; while pending, push event reports CONNECTED (or DISABLED).
    const toggleDeferred = deferred<LocalWorkerStatus>()
    mockSetEnabled.mockReturnValueOnce(toggleDeferred.promise)

    fireEvent.click(toggle)
    await waitFor(() => expect(mockSetEnabled).toHaveBeenCalledExactlyOnceWith(currentScope, false))

    // Newer push event arrives while setLocalWorkerEnabled is pending (e.g. re-enabled or deregistered).
    statusListener?.({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      resetEpoch: 2,
    })
    await waitFor(() => {
      expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Disabled')
      expect(toggle.checked).toBe(false)
    })

    // Stale setLocalWorkerEnabled resolves with an outdated status; must not overwrite DISABLED.
    toggleDeferred.resolve({
      enabled: true,
      state: 'stopping',
      workerId: 'wrk_live',
      errorMessage: '',
      resetEpoch: 1,
    })
    await flush()
    expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Disabled')
    expect(toggle.checked).toBe(false)
  })
})
