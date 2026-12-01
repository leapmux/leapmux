/// <reference types="vitest/globals" />
import type { WorkerSelectorState } from './WorkerSelector'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshErrorCode,
  SshHostConfigSchema,
  SshHostSchema,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { openMenu, pickMenuValue } from '~/test-support/menu'
import { WorkerSelector } from './WorkerSelector'

const mockBackend = vi.hoisted(() => vi.fn<() => 'hub' | 'desktop' | 'unavailable'>(() => 'hub'))
const mockConnect = vi.hoisted(() => vi.fn())
const mockCreate = vi.hoisted(() => vi.fn())
const mockDiscover = vi.hoisted(() => vi.fn())
const mockList = vi.hoisted(() => vi.fn())

vi.mock('~/api/sshHosts', () => ({
  sshHostsBackend: () => mockBackend(),
  connectSshHost: (...a: unknown[]) => mockConnect(...a),
  createSshHost: (...a: unknown[]) => mockCreate(...a),
  discoverSshConfigHosts: (...a: unknown[]) => mockDiscover(...a),
  listSshHosts: (...a: unknown[]) => mockList(...a),
  testSshHost: vi.fn(),
  updateSshHost: vi.fn(),
}))

beforeAll(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  })
})

function makeWorker(id: string): Worker {
  return create(WorkerSchema, { id, online: true })
}

function makeSshHost(overrides: {
  id: string
  target: string
  displayName?: string
  workerId?: string
  state?: SshHostState
  errorCode?: SshErrorCode
  hostKeyType?: string
  hostKeyFingerprint?: string
}): SshHost {
  return create(SshHostSchema, {
    id: overrides.id,
    workerId: overrides.workerId ?? '',
    config: create(SshHostConfigSchema, {
      target: overrides.target,
      displayName: overrides.displayName ?? '',
    }),
    status: create(SshHostStatusSchema, {
      state: overrides.state ?? SshHostState.DISCONNECTED,
      errorCode: overrides.errorCode ?? SshErrorCode.UNSPECIFIED,
      hostKeyType: overrides.hostKeyType ?? '',
      hostKeyFingerprint: overrides.hostKeyFingerprint ?? '',
    }),
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  sshHostsStore.reset()
  mockBackend.mockReturnValue('hub')
  mockDiscover.mockResolvedValue({ hosts: [], sshAvailable: true, sshVersion: 'OpenSSH_9.6' })
  mockList.mockResolvedValue([])
})

describe('WorkerSelector', () => {
  it('stays compatible with minimal WorkerSelectorState stubs without SSH fields', () => {
    mockBackend.mockReturnValue('unavailable')
    const [workerId, setWorkerId] = createSignal('w-1')
    const stub: WorkerSelectorState = {
      workerId,
      setWorkerId,
      workers: () => [
        makeWorker('w-1'),
      ],
      workersRefreshing: () => false,
      refreshWorkers: vi.fn(),
      prefetchOnlineWorkerInfos: vi.fn(),
    }

    render(() => <WorkerSelector state={stub} />)
    expect(screen.getByTestId('worker-select-menu-trigger')).toHaveTextContent('w-1')
  })

  it('connects an offline saved ssh host with host-key verification and selects its worker', async () => {
    const [workerId, setWorkerId] = createSignal('w-local')
    const [workers, setWorkers] = createSignal<Worker[]>([
      makeWorker('w-local'),
    ])
    const savedOffline = makeSshHost({
      id: 'ssh-ml',
      target: 'staging-ml',
      displayName: 'staging-ml',
      state: SshHostState.DISCONNECTED,
    })
    sshHostsStore.upsertHost(savedOffline)

    const unknownHost = makeSshHost({
      id: 'ssh-ml',
      target: 'staging-ml',
      displayName: 'staging-ml',
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      hostKeyType: 'ssh-ed25519',
      hostKeyFingerprint: 'SHA256:mlkey',
    })
    const connectedHost = makeSshHost({
      id: 'ssh-ml',
      target: 'staging-ml',
      displayName: 'staging-ml',
      workerId: 'w-ml',
      state: SshHostState.CONNECTED,
    })
    mockConnect
      .mockResolvedValueOnce(unknownHost)
      .mockResolvedValueOnce(connectedHost)

    const onSshWorkerConnected = vi.fn(async (id: string) => {
      setWorkers(prev => [
        ...prev,
        makeWorker(id),
      ])
      setWorkerId(id)
    })

    render(() => (
      <WorkerSelector
        state={{
          workerId,
          setWorkerId,
          workers,
          workersRefreshing: () => false,
          refreshWorkers: vi.fn(),
          prefetchOnlineWorkerInfos: vi.fn(),
          sshHosts: sshHostsStore.hosts,
          sshAvailable: () => true,
          onSshWorkerConnected,
        }}
      />
    ))

    // Open the menu so options mount.
    openMenu('worker-select-menu')
    expect(screen.getByText('SAVED SSH HOSTS')).toBeInTheDocument()
    pickMenuValue('worker-select-menu', '__ssh_connect__:ssh-ml')

    // Unknown host key opens SshHostKeyDialog inline.
    expect(await screen.findByTestId('ssh-host-key-dialog')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-fingerprint')).toHaveTextContent('SHA256:mlkey')

    fireEvent.click(screen.getByTestId('ssh-host-key-trust'))
    await waitFor(() => {
      expect(mockConnect).toHaveBeenLastCalledWith({
        id: 'ssh-ml',
        trustHostKey: true,
        expectedHostKeyFingerprint: 'SHA256:mlkey',
      })
      expect(onSshWorkerConnected).toHaveBeenCalledExactlyOnceWith('w-ml')
      expect(untrack(workerId)).toBe('w-ml')
    })
  })

  it('opens SshHostDialog from + Connect SSH host... and selects the newly connected worker', async () => {
    const [workerId, setWorkerId] = createSignal('')
    const [workers, setWorkers] = createSignal<Worker[]>([])
    const connected = makeSshHost({
      id: 'ssh-new',
      target: 'gpu-box',
      workerId: 'w-gpu',
      state: SshHostState.CONNECTED,
    })
    mockCreate.mockResolvedValueOnce(connected)
    mockList.mockResolvedValueOnce([connected])

    const onSshWorkerConnected = vi.fn(async (id: string) => {
      setWorkers([
        makeWorker(id),
      ])
      setWorkerId(id)
    })

    render(() => (
      <WorkerSelector
        state={{
          workerId,
          setWorkerId,
          workers,
          workersRefreshing: () => false,
          refreshWorkers: vi.fn(),
          prefetchOnlineWorkerInfos: vi.fn(),
          sshHosts: sshHostsStore.hosts,
          sshAvailable: () => true,
          onSshWorkerConnected,
        }}
      />
    ))

    pickMenuValue('worker-select-menu', '__ssh_connect_new__')

    expect(await screen.findByTestId('ssh-host-dialog')).toBeInTheDocument()
    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))

    await waitFor(() => {
      expect(onSshWorkerConnected).toHaveBeenCalledExactlyOnceWith('w-gpu')
      expect(untrack(workerId)).toBe('w-gpu')
    })
  })

  it('prefers ssh host display name over cached remote worker hostname in the selector', () => {
    const infoSpy = vi.spyOn(workerInfoStore, 'workerInfo').mockReturnValue({
      name: 'remote-hostname',
      os: 'linux',
      arch: 'amd64',
      homeDir: '/home/dev',
      version: '0.5.0',
      commitHash: '',
      buildTime: '',
      updatedAt: Date.now(),
    })
    try {
      const onlineSsh = makeSshHost({
        id: 'ssh-online',
        target: 'gpu-box',
        displayName: 'GPU Selector Name',
        workerId: 'w-online',
        state: SshHostState.CONNECTED,
      })
      render(() => (
        <WorkerSelector
          state={{
            workerId: () => 'w-online',
            setWorkerId: vi.fn(),
            workers: () => [
              makeWorker('w-online'),
            ],
            workersRefreshing: () => false,
            refreshWorkers: vi.fn(),
            prefetchOnlineWorkerInfos: vi.fn(),
            sshHosts: () => [onlineSsh],
            sshAvailable: () => true,
          }}
        />
      ))

      expect(screen.getByTestId('worker-select-menu-trigger')).toHaveTextContent('GPU Selector Name (0.5.0, linux, amd64)')
      openMenu('worker-select-menu')
      expect(screen.getByTestId('loading-menu-option-w-online')).toHaveTextContent('GPU Selector Name (0.5.0, linux, amd64)')
      expect(screen.getByTestId('loading-menu-option-w-online')).toHaveTextContent('SSH')
    }
    finally {
      infoSpy.mockRestore()
    }
  })

  it('portals SshHostDialog outside an enclosing form and ignores stale ERROR before connectSshHost settles', async () => {
    const outerSubmit = vi.fn((e: SubmitEvent) => e.preventDefault())
    const staleErrHost = makeSshHost({
      id: 'ssh-stale',
      target: 'stale-box',
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.UNREACHABLE,
    })
    sshHostsStore.upsertHost(staleErrHost)

    let resolveConnect!: (host: SshHost) => void
    mockConnect.mockImplementationOnce(() => new Promise<SshHost>((resolve) => {
      resolveConnect = resolve
    }))

    const connected = makeSshHost({
      id: 'ssh-new',
      target: 'gpu-box',
      workerId: 'w-gpu',
      state: SshHostState.CONNECTED,
    })
    mockCreate.mockResolvedValueOnce(connected)
    mockList.mockResolvedValueOnce([connected])

    render(() => (
      <form data-testid="outer-worker-form" onSubmit={outerSubmit}>
        <WorkerSelector
          state={{
            workerId: () => '',
            setWorkerId: vi.fn(),
            workers: () => [],
            workersRefreshing: () => false,
            refreshWorkers: vi.fn(),
            prefetchOnlineWorkerInfos: vi.fn(),
            sshHosts: sshHostsStore.hosts,
            sshAvailable: () => true,
            onSshWorkerConnected: vi.fn(),
          }}
        />
      </form>
    ))

    // TRAPS-10: selecting a failed host must NOT immediately show its stale error
    // while connectSshHost is still in flight.
    openMenu('worker-select-menu')
    pickMenuValue('worker-select-menu', '__ssh_connect__:ssh-stale')
    expect(screen.queryByText('Failed to connect SSH host.')).not.toBeInTheDocument()

    resolveConnect(makeSshHost({
      id: 'ssh-stale',
      target: 'stale-box',
      workerId: 'w-stale',
      state: SshHostState.CONNECTED,
    }))
    await waitFor(() => expect(mockConnect).toHaveBeenCalledOnce())

    // RIPPLE-3: SshHostDialog is portaled outside the enclosing <form>, so
    // submitting it must never trigger outerSubmit.
    pickMenuValue('worker-select-menu', '__ssh_connect_new__')
    const sshDialog = await screen.findByTestId('ssh-host-dialog')
    const outerForm = screen.getByTestId('outer-worker-form')
    expect(outerForm.contains(sshDialog)).toBe(false)

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    await waitFor(() => expect(mockCreate).toHaveBeenCalledOnce())
    expect(outerSubmit).not.toHaveBeenCalled()
  })
})
