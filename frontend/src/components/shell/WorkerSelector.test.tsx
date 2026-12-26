/// <reference types="vitest/globals" />
import type { WorkerSelectorState } from './WorkerSelector'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshErrorCode,
  SshHostConfigSchema,
  SshHostKeyInfoSchema,
  SshHostSchema,
  SshHostStage,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { openMenu, pickMenuValue } from '~/test-support/menu'
import {
  decodeManagedSshHostMenuValue,
  encodeManagedSshHostMenuValue,
  WorkerSelector,
} from './WorkerSelector'

const mockConnect = vi.hoisted(() => vi.fn())
const mockCreate = vi.hoisted(() => vi.fn())
const mockDiscover = vi.hoisted(() => vi.fn())
const mockGetWorker = vi.hoisted(() => vi.fn())

vi.mock('~/api/sshHosts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/sshHosts')>()
  return {
    ...actual,
    connectSshHost: (...a: unknown[]) => mockConnect(...a),
    createSshHost: (...a: unknown[]) => mockCreate(...a),
    discoverSshConfigHosts: (...a: unknown[]) => mockDiscover(...a),
    testSshHost: vi.fn(),
    updateSshHost: vi.fn(),
  }
})

vi.mock('~/api/clients', () => ({
  workerClient: {
    getWorker: (...a: unknown[]) => mockGetWorker(...a),
    revokeRegistrationKey: vi.fn(async () => ({})),
    createRegistrationKey: vi.fn(async () => ({ registrationKey: 'rk-sel' })),
    extendRegistrationKey: vi.fn(async () => ({})),
  },
}))

beforeAll(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  })
})

function makeWorker(id: string, online = true): Worker {
  return create(WorkerSchema, { id, online })
}

function makeSshHost(overrides: {
  id: string
  target: string
  displayName?: string
  workerId?: string
  state?: SshHostState
  stage?: SshHostStage
  progressPercent?: number
  generation?: bigint
  errorCode?: SshErrorCode
  keyType?: string
  fingerprint?: string
}): SshHost {
  const hasHostKey = overrides.keyType || overrides.fingerprint
  return create(SshHostSchema, {
    id: overrides.id,
    workerId: overrides.workerId ?? '',
    config: create(SshHostConfigSchema, {
      target: overrides.target,
      displayName: overrides.displayName ?? '',
    }),
    status: create(SshHostStatusSchema, {
      state: overrides.state ?? SshHostState.DISCONNECTED,
      stage: overrides.stage ?? SshHostStage.UNSPECIFIED,
      progressPercent: overrides.progressPercent ?? 0,
      generation: overrides.generation ?? 1n,
      errorCode: overrides.errorCode ?? SshErrorCode.UNSPECIFIED,
      ...(hasHostKey
        ? {
            hostKey: create(SshHostKeyInfoSchema, {
              keyType: overrides.keyType ?? '',
              fingerprint: overrides.fingerprint ?? '',
            }),
          }
        : {}),
    }),
  })
}

function commitConnect(gatewayWorkerId: string, host: SshHost): SshHost {
  const handle = sshKeyLifecycle.trackAttempt(gatewayWorkerId, host.id)
  sshHostsStore.upsertHost(gatewayWorkerId, host)
  handle?.commit(host, sshHostsStore.hostById(gatewayWorkerId, host.id))
  return host
}

beforeEach(() => {
  vi.clearAllMocks()
  sshHostsStore.reset()
  mockDiscover.mockResolvedValue({ hosts: [], sshAvailable: true, sshVersion: 'OpenSSH_9.6' })
  mockGetWorker.mockImplementation(async (req: { workerId: string }) => ({
    worker: create(WorkerSchema, { id: req.workerId, online: true }),
  }))
})

afterEach(() => {
  sshHostsStore.reset()
})

describe('WorkerSelector', () => {
  it('stays compatible with minimal WorkerSelectorState stubs without SSH fields', () => {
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
      generation: 1n,
    })
    sshHostsStore.setGatewayHosts('w-local', [savedOffline])

    const unknownHost = makeSshHost({
      id: 'ssh-ml',
      target: 'staging-ml',
      displayName: 'staging-ml',
      state: SshHostState.ERROR,
      generation: 2n,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      keyType: 'ssh-ed25519',
      fingerprint: 'SHA256:mlkey',
    })
    const connectedHost = makeSshHost({
      id: 'ssh-ml',
      target: 'staging-ml',
      displayName: 'staging-ml',
      workerId: 'w-ml',
      state: SshHostState.CONNECTED,
      generation: 3n,
    })
    mockConnect
      .mockImplementationOnce(async () => commitConnect('w-local', unknownHost))
      .mockImplementationOnce(async () => commitConnect('w-local', connectedHost))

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
          sshGatewayWorkers: () => [
            { id: 'w-local', name: 'Work MacBook', isLocal: true },
          ],
          sshAvailable: () => true,
          onSshWorkerConnected,
        }}
      />
    ))

    // Open the menu so options mount.
    openMenu('worker-select-menu')
    expect(screen.getByText('Saved SSH Hosts')).toBeInTheDocument()
    pickMenuValue('worker-select-menu', encodeManagedSshHostMenuValue('w-local', 'ssh-ml'))

    // Unknown host key opens SshHostKeyDialog inline.
    expect(await screen.findByTestId('ssh-host-key-dialog')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-fingerprint')).toHaveTextContent('SHA256:mlkey')

    fireEvent.click(screen.getByTestId('ssh-host-key-trust'))
    await waitFor(() => {
      expect(mockConnect).toHaveBeenLastCalledWith(expect.objectContaining({
        gatewayWorkerId: 'w-local',
        id: 'ssh-ml',
        trustHostKey: true,
        expectedHostKeyFingerprint: 'SHA256:mlkey',
      }))
      expect(onSshWorkerConnected).toHaveBeenCalledExactlyOnceWith('w-ml')
      expect(untrack(workerId)).toBe('w-ml')
    })
  })

  it('disambiguates saved ssh hosts with gateway labels when >1 gateway exists and routes connect to the chosen gateway', async () => {
    const infoSpy = vi.spyOn(workerInfoStore, 'workerInfo').mockImplementation((id: string) => {
      if (id === 'gw-mac') {
        return {
          name: 'Work MacBook',
          os: 'darwin',
          arch: 'arm64',
          homeDir: '/Users/dev',
          version: '0.5.0',
          commitHash: '',
          buildTime: '',
          updatedAt: Date.now(),
          sshHostsEnabled: true,
        }
      }
      if (id === 'gw-bastion') {
        return {
          name: 'VPC Bastion',
          os: 'linux',
          arch: 'amd64',
          homeDir: '/home/ops',
          version: '0.5.0',
          commitHash: '',
          buildTime: '',
          updatedAt: Date.now(),
          sshHostsEnabled: true,
        }
      }
      return null
    })

    try {
      const macHost = makeSshHost({ id: 'ssh-same', target: 'gpu-box', displayName: 'gpu-box' })
      const bastionHost = makeSshHost({ id: 'ssh-same', target: 'gpu-box', displayName: 'gpu-box' })
      sshHostsStore.setGatewayHosts('gw-mac', [macHost])
      sshHostsStore.setGatewayHosts('gw-bastion', [bastionHost])

      mockConnect.mockImplementationOnce(async () => commitConnect('gw-bastion', makeSshHost({
        id: 'ssh-same',
        target: 'gpu-box',
        workerId: 'w-bastion-gpu',
        state: SshHostState.CONNECTED,
        generation: 2n,
      })))
      const onSshWorkerConnected = vi.fn()

      render(() => (
        <WorkerSelector
          state={{
            workerId: () => 'gw-mac',
            setWorkerId: vi.fn(),
            workers: () => [
              makeWorker('gw-mac'),
              makeWorker('gw-bastion'),
            ],
            workersRefreshing: () => false,
            refreshWorkers: vi.fn(),
            prefetchOnlineWorkerInfos: vi.fn(),
            sshHosts: sshHostsStore.hosts,
            onSshWorkerConnected,
          }}
        />
      ))

      openMenu('worker-select-menu')
      expect(screen.getByText('gpu-box \u00B7 via Work MacBook')).toBeInTheDocument()
      expect(screen.getByText('gpu-box \u00B7 via VPC Bastion')).toBeInTheDocument()

      pickMenuValue('worker-select-menu', encodeManagedSshHostMenuValue('gw-bastion', 'ssh-same'))
      await waitFor(() => {
        expect(mockConnect).toHaveBeenCalledWith(expect.objectContaining({
          gatewayWorkerId: 'gw-bastion',
          id: 'ssh-same',
        }))
        expect(onSshWorkerConnected).toHaveBeenCalledExactlyOnceWith('w-bastion-gpu')
      })
    }
    finally {
      infoSpy.mockRestore()
    }
  })

  it('opens SshHostDialog from + Connect SSH Host… and selects the newly connected worker', async () => {
    const [workerId, setWorkerId] = createSignal('')
    const [workers, setWorkers] = createSignal<Worker[]>([
      makeWorker('gw-1'),
    ])
    const connected = makeSshHost({
      id: 'ssh-new',
      target: 'gpu-box',
      workerId: 'w-gpu',
      state: SshHostState.CONNECTED,
      generation: 1n,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connected))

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
          sshGatewayWorkers: () => [
            { id: 'gw-1', name: 'Work MacBook', isLocal: true },
          ],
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
      const onlineSsh = {
        gatewayWorkerId: 'gw-1',
        host: makeSshHost({
          id: 'ssh-online',
          target: 'gpu-box',
          displayName: 'GPU Selector Name',
          workerId: 'w-online',
          state: SshHostState.CONNECTED,
        }),
      }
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
      generation: 1n,
      errorCode: SshErrorCode.UNREACHABLE,
    })
    commitConnect('gw-1', staleErrHost)

    let resolveConnect!: (host: SshHost) => void
    mockConnect.mockImplementationOnce(() => new Promise<SshHost>((resolve) => {
      resolveConnect = resolve
    }))

    const connected = makeSshHost({
      id: 'ssh-new',
      target: 'gpu-box',
      workerId: 'w-gpu',
      state: SshHostState.CONNECTED,
      generation: 1n,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connected))

    render(() => (
      <form data-testid="outer-worker-form" onSubmit={outerSubmit}>
        <WorkerSelector
          state={{
            workerId: () => '',
            setWorkerId: vi.fn(),
            workers: () => [
              makeWorker('gw-1'),
            ],
            workersRefreshing: () => false,
            refreshWorkers: vi.fn(),
            prefetchOnlineWorkerInfos: vi.fn(),
            sshHosts: sshHostsStore.hosts,
            sshGatewayWorkers: () => [
              { id: 'gw-1', name: 'Work MacBook', isLocal: true },
            ],
            sshAvailable: () => true,
            onSshWorkerConnected: vi.fn(),
          }}
        />
      </form>
    ))

    // TRAPS-10: selecting a failed host must NOT immediately show its stale error
    // while connectSshHost is still in flight.
    openMenu('worker-select-menu')
    pickMenuValue('worker-select-menu', encodeManagedSshHostMenuValue('gw-1', 'ssh-stale'))
    expect(screen.queryByText('Failed to connect SSH host.')).not.toBeInTheDocument()

    resolveConnect(commitConnect('gw-1', makeSshHost({
      id: 'ssh-stale',
      target: 'stale-box',
      workerId: 'w-stale',
      state: SshHostState.CONNECTED,
      generation: 2n,
    })))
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

  it('passes offline known hub worker IDs to connectSshHost on warm reconnect', async () => {
    const offlineHost = makeSshHost({
      id: 'ssh-warm',
      target: 'warm-box',
      displayName: 'Warm Box',
      workerId: 'w-offline-known',
      state: SshHostState.DISCONNECTED,
      generation: 1n,
    })
    sshHostsStore.setGatewayHosts('gw-1', [offlineHost])
    mockConnect.mockImplementationOnce(async () => commitConnect('gw-1', makeSshHost({
      id: 'ssh-warm',
      target: 'warm-box',
      displayName: 'Warm Box',
      workerId: 'w-offline-known',
      state: SshHostState.CONNECTING,
      generation: 2n,
    })))

    render(() => (
      <WorkerSelector
        state={{
          workerId: () => 'gw-1',
          setWorkerId: vi.fn(),
          workers: () => [
            makeWorker('gw-1', true),
          ],
          allWorkers: () => [
            makeWorker('gw-1', true),
            makeWorker('w-offline-known', false),
          ],
          workersRefreshing: () => false,
          refreshWorkers: vi.fn(),
          prefetchOnlineWorkerInfos: vi.fn(),
          sshHosts: sshHostsStore.hosts,
        }}
      />
    ))

    openMenu('worker-select-menu')
    pickMenuValue('worker-select-menu', encodeManagedSshHostMenuValue('gw-1', 'ssh-warm'))

    await waitFor(() => expect(mockConnect).toHaveBeenCalledOnce())
    const call = mockConnect.mock.calls[0]?.[0] as { knownHubWorkerIds?: ReadonlySet<string> }
    expect(call.knownHubWorkerIds?.has('gw-1')).toBe(true)
    expect(call.knownHubWorkerIds?.has('w-offline-known')).toBe(true)
  })

  it('keeps SelectMenu row DOM nodes and focus stable across SshHostsChanged progress ticks', async () => {
    const host = makeSshHost({
      id: 'ssh-tick',
      target: 'tick-box',
      displayName: 'Tick Box',
      state: SshHostState.DISCONNECTED,
      generation: 1n,
    })
    sshHostsStore.setGatewayHosts('gw-1', [host])

    render(() => (
      <WorkerSelector
        state={{
          workerId: () => 'gw-1',
          setWorkerId: vi.fn(),
          workers: () => [
            makeWorker('gw-1', true),
          ],
          workersRefreshing: () => false,
          refreshWorkers: vi.fn(),
          prefetchOnlineWorkerInfos: vi.fn(),
          sshHosts: sshHostsStore.hosts,
          sshAvailable: () => true,
        }}
      />
    ))

    openMenu('worker-select-menu')
    const sshValue = encodeManagedSshHostMenuValue('gw-1', 'ssh-tick')
    const onlineRowBefore = screen.getByTestId('loading-menu-option-gw-1')
    const sshRowBefore = screen.getByTestId(`loading-menu-option-${sshValue}`)
    expect(sshRowBefore).toHaveTextContent('Connect')
    sshRowBefore.focus()
    expect(document.activeElement).toBe(sshRowBefore)

    // Emit progress ticks through sshHostsStore as SshHostsChanged would.
    sshHostsStore.setGatewayHosts('gw-1', [
      makeSshHost({
        id: 'ssh-tick',
        target: 'tick-box',
        displayName: 'Tick Box',
        state: SshHostState.CONNECTING,
        stage: SshHostStage.UPLOADING_BINARY,
        progressPercent: 25,
        generation: 2n,
      }),
    ])
    sshHostsStore.setGatewayHosts('gw-1', [
      makeSshHost({
        id: 'ssh-tick',
        target: 'tick-box',
        displayName: 'Tick Box',
        state: SshHostState.CONNECTING,
        stage: SshHostStage.UPLOADING_BINARY,
        progressPercent: 75,
        generation: 2n,
      }),
    ])

    await waitFor(() => {
      expect(screen.getByTestId(`loading-menu-option-${sshValue}`)).toHaveTextContent('Connecting…')
    })
    expect(screen.getByTestId('loading-menu-option-gw-1')).toBe(onlineRowBefore)
    expect(screen.getByTestId(`loading-menu-option-${sshValue}`)).toBe(sshRowBefore)
    expect(document.activeElement).toBe(sshRowBefore)
  })

  it('surfaces errors when selecting a newly connected SSH worker rejects without unhandled rejection', async () => {
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason)
    }
    process.on('unhandledRejection', onUnhandled)
    try {
      const connected = makeSshHost({
        id: 'ssh-dialog-err',
        target: 'gpu-box',
        workerId: 'w-gpu-err',
        state: SshHostState.CONNECTED,
        generation: 1n,
      })
      mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connected))
      const onSshWorkerConnected = vi.fn().mockRejectedValueOnce(new Error('Failed to refresh worker selection'))

      render(() => (
        <WorkerSelector
          state={{
            workerId: () => '',
            setWorkerId: vi.fn(),
            workers: () => [
              makeWorker('gw-1'),
            ],
            workersRefreshing: () => false,
            refreshWorkers: vi.fn(),
            prefetchOnlineWorkerInfos: vi.fn(),
            sshHosts: sshHostsStore.hosts,
            sshGatewayWorkers: () => [
              { id: 'gw-1', name: 'Work MacBook', isLocal: true },
            ],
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
        expect(screen.getByText('Failed to refresh worker selection')).toBeInTheDocument()
      })
      await new Promise(resolve => setTimeout(resolve, 0))
      expect(unhandled).toEqual([])
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })

  it('shows Loading workers while unloaded and hides Connect SSH Host at zero gateways', () => {
    const [loaded, setLoaded] = createSignal(false)
    render(() => (
      <WorkerSelector
        state={{
          workerId: () => '',
          setWorkerId: vi.fn(),
          workers: () => [],
          workersLoaded: loaded,
          workersRefreshing: () => false,
          refreshWorkers: vi.fn(),
          prefetchOnlineWorkerInfos: vi.fn(),
          sshHosts: () => [],
          sshGatewayWorkers: () => [],
          sshAvailable: () => false,
          onSshWorkerConnected: vi.fn(),
        }}
      />
    ))

    const trigger = screen.getByRole('button', { name: 'Worker' })
    expect(trigger).toHaveTextContent('Loading Workers…')
    setLoaded(true)
    expect(trigger).toHaveTextContent('No Workers online')
    openMenu('worker-select-menu')
    expect(screen.queryByText('+ Connect SSH Host…')).not.toBeInTheDocument()
  })

  it('assigns unique SSH error IDs across two mounted WorkerSelector instances', async () => {
    mockConnect.mockRejectedValue(new Error('SSH failed'))
    const host = makeSshHost({ id: 'h-1', target: 'dev@box', state: SshHostState.DISCONNECTED })
    const makeState = (): WorkerSelectorState => ({
      workerId: () => 'w-1',
      setWorkerId: vi.fn(),
      workers: () => [
        makeWorker('w-1'),
      ],
      workersRefreshing: () => false,
      refreshWorkers: vi.fn(),
      prefetchOnlineWorkerInfos: vi.fn(),
      sshHosts: () => [
        { gatewayWorkerId: 'w-1', host },
      ],
      sshGatewayWorkers: () => [
        { id: 'w-1', name: 'gw' },
      ],
      sshAvailable: () => true,
      onSshWorkerConnected: vi.fn(),
    })
    render(() => (
      <>
        <WorkerSelector state={makeState()} />
        <WorkerSelector state={makeState()} />
      </>
    ))
    for (const trigger of screen.getAllByTestId('worker-select-menu-trigger'))
      fireEvent.click(trigger)
    const items = screen.getAllByRole('menuitemradio', { name: /dev@box/, hidden: true })
    fireEvent.click(items[0]!)
    fireEvent.click(items[1]!)
    const alerts = await screen.findAllByRole('alert')
    expect(alerts).toHaveLength(2)
    expect(alerts[0]!.id).toBeTruthy()
    expect(alerts[1]!.id).toBeTruthy()
    expect(alerts[0]!.id).not.toBe(alerts[1]!.id)
  })

  it('renders a compact chip trigger with Refresh Workers inside the menu in chip variant', () => {
    const refreshWorkers = vi.fn()
    const setWorkerId = vi.fn()
    render(() => (
      <WorkerSelector
        variant="chip"
        state={{
          workerId: () => 'w-1',
          setWorkerId,
          workers: () => [
            makeWorker('w-1'),
            makeWorker('w-2'),
          ],
          workersRefreshing: () => false,
          refreshWorkers,
          prefetchOnlineWorkerInfos: vi.fn(),
        }}
      />
    ))
    const trigger = screen.getByTestId('worker-select-menu-trigger')
    expect(trigger).toHaveAttribute('data-value', 'w-1')
    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Workers' }))
    expect(refreshWorkers).toHaveBeenCalledOnce()
    pickMenuValue('worker-select-menu', 'w-2')
    expect(setWorkerId).toHaveBeenCalledWith('w-2')
  })

  it('keeps loaded worker options visible in chip variant while refreshing', () => {
    render(() => (
      <WorkerSelector
        variant="chip"
        state={{
          workerId: () => 'w-1',
          setWorkerId: vi.fn(),
          workers: () => [
            makeWorker('w-1'),
            makeWorker('w-2'),
          ],
          workersRefreshing: () => true,
          refreshWorkers: vi.fn(),
          prefetchOnlineWorkerInfos: vi.fn(),
        }}
      />
    ))
    const trigger = screen.getByTestId('worker-select-menu-trigger')
    expect(trigger).not.toHaveTextContent('Loading Workers…')
    openMenu('worker-select-menu')
    expect(screen.getByTestId('loading-menu-option-w-1')).toBeInTheDocument()
    expect(screen.getByTestId('loading-menu-option-w-2')).toBeInTheDocument()
  })

  it('updates offline SSH host leading icon reactively and preserves Monitor fallback icon on chip when workerId is not in options', () => {
    workerInfoStore.applyIdentity('w-linked', { icon: 'lucide:cpu', color: WorkerColor.TEAL })
    sshHostsStore.setGatewayHosts('gw-1', [
      makeSshHost({
        id: 'ssh-reactive',
        target: 'gpu@host',
        displayName: 'GPU Host',
        workerId: '',
        state: SshHostState.DISCONNECTED,
        generation: 1n,
      }),
    ])

    const [selectedId, setSelectedId] = createSignal('w-offline-missing')
    const { container } = render(() => (
      <WorkerSelector
        variant="chip"
        state={{
          workerId: selectedId,
          setWorkerId: setSelectedId,
          workers: () => [makeWorker('gw-1')],
          workersRefreshing: () => false,
          refreshWorkers: vi.fn(),
          prefetchOnlineWorkerInfos: vi.fn(),
          sshHosts: sshHostsStore.hosts,
          sshGatewayWorkers: () => [{ id: 'gw-1', name: 'Local GW', isLocal: true }],
          sshAvailable: () => true,
        }}
      />
    ))

    // Chip has a selected workerId not present in options() -> keeps fallback Monitor icon.
    const trigger = screen.getByTestId('worker-select-menu-trigger')
    expect(trigger.querySelector('svg')).toBeTruthy()

    // Open menu: offline SSH host initially has no remoteOs/workerId -> fallback server + neutral.
    openMenu('worker-select-menu')
    const optVal = encodeManagedSshHostMenuValue('gw-1', 'ssh-reactive')
    const optionEl = container.querySelector(`[data-testid="loading-menu-option-${CSS.escape(optVal)}"]`)
      ?? document.querySelector(`[data-testid="loading-menu-option-${CSS.escape(optVal)}"]`)
    expect(optionEl?.querySelector('[data-testid="worker-icon"]')?.getAttribute('data-worker-color')).toBe('neutral')

    // Update SSH host with linked workerId and remoteOs -> leading WorkerIcon updates reactively.
    sshHostsStore.setGatewayHosts('gw-1', [
      makeSshHost({
        id: 'ssh-reactive',
        target: 'gpu@host',
        displayName: 'GPU Host',
        workerId: 'w-linked',
        state: SshHostState.DISCONNECTED,
        generation: 2n,
      }),
    ])
    const updatedIcon = document.querySelector(`[data-testid="loading-menu-option-${CSS.escape(optVal)}"] [data-testid="worker-icon"]`)
    expect(updatedIcon?.getAttribute('data-worker-icon')).toBe('lucide:cpu')
    expect(updatedIcon?.getAttribute('data-worker-color')).toBe('teal')
  })
})

describe('encodeManagedSshHostMenuValue', () => {
  it('round-trips gateway and host ids containing colons and rejects malformed values', () => {
    const encoded = encodeManagedSshHostMenuValue('gw:1/a', 'host:2/b')
    expect(decodeManagedSshHostMenuValue(encoded)).toEqual({
      gatewayWorkerId: 'gw:1/a',
      hostId: 'host:2/b',
    })
    expect(decodeManagedSshHostMenuValue('w-plain')).toBeNull()
    expect(decodeManagedSshHostMenuValue('__ssh_connect__:missing-sep')).toBeNull()
  })
})
