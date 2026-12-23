/// <reference types="vitest/globals" />
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { WorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { DialogFormFooter } from './WorkerDialogShell'
import { WorkerLaunchPanel } from './WorkerLaunchPanel'
import { setupPanel } from './WorkerLaunchPanel.css'

const mockOpenPreferences = vi.hoisted(() => vi.fn())
vi.mock('~/components/shell/UserMenuState', () => ({
  openPreferences: (...a: unknown[]) => mockOpenPreferences(...a),
}))

const mockLocalWorkerCap = vi.hoisted(() => vi.fn(() => false))
vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    getCapabilities: () => ({
      mode: mockLocalWorkerCap()
        ? 'tauri-desktop-distributed'
        : 'web',
      tunnels: false,
      localWorker: mockLocalWorkerCap(),
      appControl: false,
      windowControl: false,
      systemPermissions: false,
      localSolo: false,
    }),
    platformBridge: {
      ...actual.platformBridge,
      localWorkerStatus: () => ({
        enabled: false,
        state: 'disabled',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      }),
      getLocalWorkerStatus: vi.fn().mockResolvedValue({
        enabled: false,
        state: 'disabled',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      }),
      setLocalWorkerEnabled: vi.fn().mockResolvedValue({
        enabled: true,
        state: 'starting',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      }),
    },
  }
})

beforeAll(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  })
})

beforeEach(() => {
  vi.clearAllMocks()
  mockLocalWorkerCap.mockReturnValue(false)
})

afterEach(() => {
  cleanup()
})

function makeWorkerCtx(
  workers: () => Worker[],
  workersLoaded: () => boolean,
): WorkerDialogContext {
  return {
    workerId: () => workers()[0]?.id ?? '',
    setWorkerId: vi.fn(),
    workers,
    allWorkers: workers,
    workersLoaded,
    workersRefreshing: () => false,
    refreshWorkers: vi.fn().mockResolvedValue(undefined),
    prefetchOnlineWorkerInfos: vi.fn(),
    sshHosts: () => [],
    sshGatewayWorkers: () => [],
    sshAvailable: () => false,
    onSshWorkerConnected: vi.fn().mockResolvedValue(undefined),
    workingDir: () => '',
    setWorkingDir: vi.fn(),
    getHomeDir: () => '',
  }
}

describe('WorkerLaunchPanel', () => {
  it('shrinks to compact setup layout with zero online workers and expands when a worker comes online', () => {
    const [workers, setWorkers] = createSignal<Worker[]>([])
    const [loaded] = createSignal(true)
    const onClose = vi.fn()
    const openRegisterWorker = vi.fn()
    const registry: WorkerRegistry = {
      workers,
      sshGatewayWorkers: () => [],
      loaded,
      error: () => null,
      refetch: vi.fn().mockResolvedValue(undefined),
      openRegisterWorker,
      openConnectSsh: vi.fn(),
    }

    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <WorkerLaunchPanel
          title="New Workspace"
          worker={makeWorkerCtx(workers, loaded)}
          submitting={false}
          error={null}
          onSubmit={vi.fn()}
          setupNotice={<div data-testid="setup-notice">Blocked notice</div>}
          footer={(
            <DialogFormFooter
              submitting={false}
              submitLabel="Create"
              onClose={onClose}
            />
          )}
        >
          <div data-testid="creation-form-body">Form controls</div>
        </WorkerLaunchPanel>
      </WorkerRegistryProvider>
    ))

    const dialog = screen.getByTestId('worker-launch-panel')
    expect(dialog.classList.contains(setupPanel)).toBe(true)
    expect(document.querySelector('form')).toBeNull()
    expect(screen.getByTestId('setup-notice')).toBeInTheDocument()
    expect(screen.getByTestId('worker-setup-panel')).toBeInTheDocument()
    expect(screen.queryByTestId('creation-form-body')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Create' })).not.toBeInTheDocument()
    expect(document.querySelector('dialog')).toBeNull()

    // Registration opens separately while the draft stays mounted.
    fireEvent.click(screen.getByTestId('worker-setup-register-worker'))
    expect(onClose).not.toHaveBeenCalled()
    expect(openRegisterWorker).toHaveBeenCalledOnce()

    // The form becomes available as soon as a Worker connects.
    setWorkers([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    expect(dialog.classList.contains(setupPanel)).toBe(false)
    expect(document.querySelector('form')).toBeTruthy()
    expect(screen.getByTestId('creation-form-body')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Create' })).toBeInTheDocument()
  })

  it('keeps the draft when opening desktop preferences from the setup footer', () => {
    mockLocalWorkerCap.mockReturnValue(true)
    const onClose = vi.fn()
    render(() => (
      <WorkerLaunchPanel
        title="New Agent"
        worker={makeWorkerCtx(() => [], () => true)}
        submitting={false}
        error={null}
        onSubmit={vi.fn()}
        footer={<DialogFormFooter submitting={false} submitLabel="Create" onClose={onClose} />}
      >
        <div data-testid="creation-form-body">Form controls</div>
      </WorkerLaunchPanel>
    ))

    fireEvent.click(screen.getByTestId('worker-setup-desktop-settings'))
    expect(onClose).not.toHaveBeenCalled()
    expect(mockOpenPreferences).toHaveBeenCalledExactlyOnceWith('desktop')
  })
})
