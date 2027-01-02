/// <reference types="vitest/globals" />
import type { LocalWorkerStatus, PlatformCapabilities } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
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
  sshInteractiveAuth: true,
  seeThroughWindow: false,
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
    sshInteractiveAuth: true,
    seeThroughWindow: false,
  } as PlatformCapabilities,
}))

const mockGetStatus = vi.hoisted(() => vi.fn())
const mockSetEnabled = vi.hoisted(() => vi.fn())
const mockCheckFda = vi.hoisted(() => vi.fn())
const mockOpenFda = vi.hoisted(() => vi.fn())
const mockConfirmStop = vi.hoisted(() => vi.fn())
const mockStatusState = vi.hoisted(() => ({
  get: (): LocalWorkerStatus | null => null,
  set: (_next: LocalWorkerStatus | null) => {},
}))

const [mockStatus, setMockStatus] = createSignal<LocalWorkerStatus | null>(null)
mockStatusState.get = mockStatus
mockStatusState.set = setMockStatus

vi.mock('~/api/platformBridge', () => ({
  getCapabilities: () => mockCaps.value,
  platformBridge: {
    localWorkerStatus: () => mockStatusState.get(),
    getLocalWorkerStatus: (...a: unknown[]) => mockGetStatus(...a),
    setLocalWorkerEnabled: (...a: unknown[]) => mockSetEnabled(...a),
    checkFullDiskAccess: (...a: unknown[]) => mockCheckFda(...a),
    openFullDiskAccessSettings: (...a: unknown[]) => mockOpenFda(...a),
  },
}))

vi.mock('~/lib/localStopConfirm', () => ({
  requestStopLocalWorkerConfirm: (...a: unknown[]) => mockConfirmStop(...a),
}))

let currentScope: WorkerTrustScope
vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    workerTrustScope: () => currentScope,
  }),
}))

beforeEach(() => {
  vi.clearAllMocks()
  setMockStatus(null)
  mockCaps.value = { ...DISTRIBUTED_CAPS }
  currentScope = {
    userId: 'user-1',
    storageAccount: storageAccountFor(TEST_HUB, 'user-1'),
    generation: 1,
    signal: new AbortController().signal,
  }
  mockGetStatus.mockImplementation(async () => {
    const status: LocalWorkerStatus = {
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    }
    setMockStatus(status)
    return status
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
  })

  it('fetches status, toggles ON without busy confirmation, and updates live from localWorkerStatus signal', async () => {
    mockSetEnabled.mockImplementationOnce(async () => {
      const next: LocalWorkerStatus = {
        enabled: true,
        state: 'starting',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      }
      setMockStatus(next)
      return next
    })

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
    expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Starting…')

    setMockStatus({
      enabled: true,
      state: 'connected',
      workerId: 'wrk_01J9',
      errorMessage: '',
      instanceId: 'run-1',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    await waitFor(() => {
      expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Connected')
      expect(screen.getByTestId('local-worker-id')).toHaveTextContent('(wrk_01J9)')
    })
  })

  it('requires busy-work confirmation before toggling OFF and reverts switch when cancelled', async () => {
    mockGetStatus.mockImplementationOnce(async () => {
      const next: LocalWorkerStatus = {
        enabled: true,
        state: 'connected',
        workerId: 'wrk_01J9',
        errorMessage: '',
        instanceId: 'run-1',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      }
      setMockStatus(next)
      return next
    })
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
    mockSetEnabled.mockImplementationOnce(async () => {
      const next: LocalWorkerStatus = {
        enabled: false,
        state: 'disabled',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      }
      setMockStatus(next)
      return next
    })

    fireEvent.click(toggle)
    await waitFor(() => {
      expect(mockSetEnabled).toHaveBeenCalledExactlyOnceWith(currentScope, false)
      expect(toggle.checked).toBe(false)
    })
  })

  it('renders macOS Full Disk Access notice, opens System Settings, and rechecks on window focus', async () => {
    mockCheckFda.mockResolvedValueOnce(false).mockResolvedValueOnce(true)

    render(() => <LocalWorkerSettingRow />)

    expect(await screen.findByTestId('local-worker-fda-notice')).toHaveTextContent('macOS Full Disk Access not granted')
    expect(screen.getByRole('link', { name: 'Full Disk Access instructions' })).toHaveAttribute(
      'href',
      'https://leapmux.dev/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos',
    )
    fireEvent.click(screen.getByTestId('local-worker-open-fda'))
    expect(mockOpenFda).toHaveBeenCalledOnce()

    // Returning to the app window re-checks FDA and displays manual restart guidance once granted.
    window.dispatchEvent(new Event('focus'))
    expect(await screen.findByTestId('local-worker-fda-restart-notice')).toHaveTextContent('Full Disk Access granted. Quit and reopen LeapMux')
    expect(screen.queryByTestId('local-worker-fda-notice')).not.toBeInTheDocument()
  })

  it('clears prior errors on live status updates and ignores stale getLocalWorkerStatus rejections', async () => {
    const initialStatus = deferred<LocalWorkerStatus>()
    mockGetStatus.mockReturnValueOnce(initialStatus.promise)

    render(() => <LocalWorkerSettingRow />)

    const toggle = await screen.findByTestId('local-worker-toggle') as HTMLInputElement

    // Live status signal reports CONNECTED while initial getLocalWorkerStatus is still pending.
    setMockStatus({
      enabled: true,
      state: 'connected',
      workerId: 'wrk_live',
      errorMessage: '',
      instanceId: 'run-1',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    await waitFor(() => {
      expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Connected')
      expect(toggle.checked).toBe(true)
    })

    // Late initial getLocalWorkerStatus rejects after live status arrived; must not show stale error.
    initialStatus.reject(new Error('stale read error'))
    await flush()
    expect(screen.queryByTestId('local-worker-error')).not.toBeInTheDocument()
    expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Connected')
    expect(screen.getByTestId('local-worker-id')).toHaveTextContent('(wrk_live)')

    // Toggle failure displays error, and a subsequent live status update clears it.
    mockSetEnabled.mockRejectedValueOnce(new Error('sidecar busy'))
    fireEvent.click(toggle)
    expect(await screen.findByTestId('local-worker-error')).toHaveTextContent('sidecar busy')

    setMockStatus({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 2,
      refuseWorkerCalls: false,
    })
    await waitFor(() => {
      expect(screen.queryByTestId('local-worker-error')).not.toBeInTheDocument()
      expect(screen.getByTestId('local-worker-status')).toHaveTextContent('Disabled')
      expect(toggle.checked).toBe(false)
    })
  })
})
