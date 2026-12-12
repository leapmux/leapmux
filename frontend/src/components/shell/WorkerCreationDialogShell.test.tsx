/// <reference types="vitest/globals" />
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { WorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { tall as tallClass, wide as wideClass } from '~/components/common/Dialog.css'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { WorkerCreationDialogShell } from './WorkerCreationDialogShell'
import { setupDialog } from './WorkerCreationDialogShell.css'
import { DialogFormFooter } from './WorkerDialogShell'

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
      }),
      getLocalWorkerStatus: vi.fn().mockResolvedValue({
        enabled: false,
        state: 'disabled',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
      }),
      setLocalWorkerEnabled: vi.fn().mockResolvedValue({
        enabled: true,
        state: 'starting',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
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

describe('WorkerCreationDialogShell', () => {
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
        <WorkerCreationDialogShell
          title="New workspace"
          worker={makeWorkerCtx(workers, loaded)}
          submitting={false}
          error={null}
          onSubmit={vi.fn()}
          onClose={onClose}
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
        </WorkerCreationDialogShell>
      </WorkerRegistryProvider>
    ))

    const dialog = document.querySelector('dialog')!
    expect(dialog.classList.contains(tallClass)).toBe(false)
    expect(dialog.classList.contains(wideClass)).toBe(false)
    expect(dialog.classList.contains(setupDialog)).toBe(true)
    expect(document.querySelector('form')).toBeNull()
    expect(screen.getByTestId('setup-notice')).toBeInTheDocument()
    expect(screen.getByTestId('worker-setup-panel')).toBeInTheDocument()
    expect(screen.queryByTestId('creation-form-body')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Create' })).not.toBeInTheDocument()
    const footer = dialog.querySelector('footer')!
    expect(within(footer).getByRole('button', { name: 'Close' })).toBeInTheDocument()

    // Register button closes the dialog and opens RegisterWorkerDialog via registry.
    fireEvent.click(screen.getByTestId('worker-setup-register-worker'))
    expect(onClose).toHaveBeenCalledOnce()
    expect(openRegisterWorker).toHaveBeenCalledOnce()

    // Once a Worker comes online, the dialog expands to full tall/wide creation form.
    setWorkers([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    expect(dialog.classList.contains(tallClass)).toBe(true)
    expect(dialog.classList.contains(wideClass)).toBe(true)
    expect(dialog.classList.contains(setupDialog)).toBe(false)
    expect(document.querySelector('form')).toBeTruthy()
    expect(screen.getByTestId('creation-form-body')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Create' })).toBeInTheDocument()
  })

  it('closes the dialog before opening desktop preferences from the setup footer', () => {
    mockLocalWorkerCap.mockReturnValue(true)
    const onClose = vi.fn()
    render(() => (
      <WorkerCreationDialogShell
        title="New agent"
        worker={makeWorkerCtx(() => [], () => true)}
        submitting={false}
        error={null}
        onSubmit={vi.fn()}
        onClose={onClose}
        footer={<DialogFormFooter submitting={false} submitLabel="Create" onClose={onClose} />}
      >
        <div data-testid="creation-form-body">Form controls</div>
      </WorkerCreationDialogShell>
    ))

    fireEvent.click(screen.getByTestId('worker-setup-desktop-settings'))
    expect(onClose).toHaveBeenCalledOnce()
    expect(mockOpenPreferences).toHaveBeenCalledExactlyOnceWith('desktop')
  })
})
