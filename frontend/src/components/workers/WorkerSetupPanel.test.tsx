/// <reference types="vitest/globals" />
import type { LocalWorkerStatus, PlatformCapabilities } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { flush } from '~/test-support/async'
import { LocalWorkerOffer, WorkerSetupPanel } from './WorkerSetupPanel'

const BROWSER_CAPS: PlatformCapabilities = {
  mode: 'web',
  tunnels: false,
  localWorker: false,
  appControl: false,
  windowControl: false,
  systemPermissions: false,
  localSolo: false,
  sshInteractiveAuth: false,
  seeThroughWindow: false,
}

const DESKTOP_DISTRIBUTED_CAPS: PlatformCapabilities = {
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
    mode: 'web',
    tunnels: false,
    localWorker: false,
    appControl: false,
    windowControl: false,
    systemPermissions: false,
    localSolo: false,
    sshInteractiveAuth: false,
    seeThroughWindow: false,
  } as PlatformCapabilities,
}))
const mockGetStatus = vi.hoisted(() => vi.fn())
const mockSetEnabled = vi.hoisted(() => vi.fn())
const mockFetchWorkerInfo = vi.hoisted(() => vi.fn())
const mockSoloMode = vi.hoisted(() => vi.fn(() => false))
const mockHubOrigin = vi.hoisted(() => vi.fn(() => 'https://hub.example.com'))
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
  },
}))

vi.mock('~/lib/systemInfo', () => ({
  isSoloMode: () => mockSoloMode(),
}))

vi.mock('~/lib/hubSite', () => ({
  hubOrigin: () => mockHubOrigin(),
}))

let currentScope: WorkerTrustScope
vi.mock('~/lib/workerTrustScope', () => ({
  currentWorkerTrustScope: () => currentScope,
}))

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    workerInfo: () => null,
    fetchWorkerInfo: (...a: unknown[]) => mockFetchWorkerInfo(...a),
  },
}))

beforeAll(() => {
  Object.defineProperty(navigator, 'clipboard', {
    value: {
      writeText: vi.fn().mockResolvedValue(undefined),
    },
    configurable: true,
  })
})

beforeEach(() => {
  vi.clearAllMocks()
  mockCaps.value = { ...BROWSER_CAPS }
  mockSoloMode.mockReturnValue(false)
  mockHubOrigin.mockReturnValue('https://hub.example.com')
  setMockStatus(null)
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
    instanceId: '',
    resetEpoch: 1,
    refuseWorkerCalls: false,
  })
  mockSetEnabled.mockResolvedValue({
    enabled: true,
    state: 'starting',
    workerId: '',
    errorMessage: '',
    instanceId: '',
    resetEpoch: 1,
    refuseWorkerCalls: false,
  })
  mockFetchWorkerInfo.mockResolvedValue(null)
})

afterEach(() => {
  cleanup()
})

describe('WorkerSetupPanel', () => {
  it('renders loading and bundled-offline states before falling back to setup guidance', () => {
    const first = render(() => (
      <WorkerSetupPanel purpose="ssh" workers={[]} workersLoaded={false} gatewayWorkers={[]} />
    ))
    expect(screen.getByTestId('worker-setup-loading')).toHaveTextContent('Checking for SSH-capable Workers…')
    first.unmount()

    mockSoloMode.mockReturnValue(true)
    render(() => (
      <WorkerSetupPanel purpose="workspace" workers={[]} workersLoaded={true} gatewayWorkers={[]} />
    ))
    expect(screen.getByTestId('worker-setup-bundled-offline')).toHaveTextContent('Waiting for the local Worker to come online…')
  })

  it('renders tailored desktop local-worker consent copy, enables on click, and handles error retry and competing gateway', async () => {
    mockCaps.value = { ...DESKTOP_DISTRIBUTED_CAPS }
    setMockStatus({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    const onEnableRequested = vi.fn()
    const onRegisterWorker = vi.fn()
    const onOpenDesktopSettings = vi.fn()
    const onUseCompeting = vi.fn()
    const [competing, setCompeting] = createSignal<{ id: string, name: string } | null>(null)

    render(() => (
      <WorkerSetupPanel
        purpose="ssh"
        workers={[]}
        workersLoaded={true}
        gatewayWorkers={[]}
        competingGateway={competing()}
        onUseCompetingGateway={onUseCompeting}
        onLocalWorkerEnableRequested={onEnableRequested}
        onRegisterWorker={onRegisterWorker}
        onOpenDesktopSettings={onOpenDesktopSettings}
      />
    ))

    const consent = await screen.findByTestId('local-worker-consent-copy')
    expect(consent).toHaveTextContent('hub.example.com')
    expect(consent).toHaveTextContent('~/.ssh/config')

    fireEvent.click(screen.getByTestId('worker-setup-desktop-prefs-link'))
    expect(onOpenDesktopSettings).toHaveBeenCalledOnce()

    fireEvent.click(screen.getByTestId('worker-setup-enable-local'))
    await waitFor(() => {
      expect(onEnableRequested).toHaveBeenCalledOnce()
      expect(mockSetEnabled).toHaveBeenCalledExactlyOnceWith(currentScope, true)
    })

    // Starting state with competing gateway escape hatch.
    setMockStatus({
      enabled: true,
      state: 'starting',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    setCompeting({ id: 'gw-2', name: 'VPC Bastion' })
    expect(await screen.findByTestId('local-worker-setup-starting')).toHaveTextContent('Starting local Worker…')
    expect(screen.getByTestId('worker-setup-competing-gateway')).toHaveTextContent('VPC Bastion came online')
    fireEvent.click(screen.getByTestId('worker-setup-use-competing-gateway'))
    expect(onUseCompeting).toHaveBeenCalledExactlyOnceWith({ id: 'gw-2', name: 'VPC Bastion' })

    // Error state offers retry via setLocalWorkerEnabled(true).
    setMockStatus({
      enabled: true,
      state: 'error',
      workerId: '',
      errorMessage: 'sidecar exited',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    expect(await screen.findByTestId('local-worker-setup-error')).toHaveTextContent('sidecar exited')
    fireEvent.click(screen.getByTestId('worker-setup-enable-local'))
    await waitFor(() => expect(mockSetEnabled).toHaveBeenCalledTimes(2))

    fireEvent.click(screen.getByRole('button', { name: 'Register Another Machine…' }))
    expect(onRegisterWorker).toHaveBeenCalledOnce()
  })

  it('triggers refresh and check-again escape hatch when connected local worker has not hydrated yet', async () => {
    mockCaps.value = { ...DESKTOP_DISTRIBUTED_CAPS }
    const onRefreshWorkers = vi.fn().mockResolvedValue(undefined)
    setMockStatus({
      enabled: true,
      state: 'connected',
      workerId: 'w-local',
      errorMessage: '',
      instanceId: 'run-1',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })

    render(() => (
      <WorkerSetupPanel
        purpose="ssh"
        workers={[]}
        workersLoaded={true}
        gatewayWorkers={[]}
        onRefreshWorkers={onRefreshWorkers}
      />
    ))

    expect(await screen.findByTestId('local-worker-setup-syncing')).toHaveTextContent('checking SSH availability')
    expect(await screen.findByTestId('local-worker-sync-error')).toHaveTextContent('could not read capabilities')
    expect(onRefreshWorkers).toHaveBeenCalledOnce()

    fireEvent.click(screen.getByTestId('local-worker-check-again'))
    await waitFor(() => expect(onRefreshWorkers).toHaveBeenCalledTimes(2))
  })

  it('renders web ssh register card, offline/ssh-disabled copy, and copyable cli disclosure', async () => {
    const onRegisterWorker = vi.fn()
    render(() => (
      <WorkerSetupPanel
        purpose="ssh"
        workers={[]}
        workersLoaded={true}
        gatewayWorkers={[]}
        onRegisterWorker={onRegisterWorker}
      />
    ))

    expect(screen.getByTestId('worker-setup-web-card')).toHaveTextContent('Register an SSH-capable Worker')
    fireEvent.click(screen.getByRole('button', { name: 'Register a Worker…' }))
    expect(onRegisterWorker).toHaveBeenCalledOnce()

    expect(screen.queryByTestId('ssh-cli-instructions')).not.toBeInTheDocument()
    fireEvent.click(screen.getByTestId('ssh-cli-disclosure'))
    expect(screen.getByTestId('ssh-cli-auth-command')).toHaveTextContent(`leapmux auth login --hub 'https://hub.example.com'`)
    expect(screen.getByTestId('ssh-cli-bridge-command')).toHaveTextContent('leapmux ssh bridge <host>')

    fireEvent.click(screen.getByRole('button', { name: 'Copy the SSH Bridge Command' }))
    await waitFor(() => expect(navigator.clipboard.writeText).toHaveBeenCalledWith('leapmux ssh bridge <host>'))
    cleanup()

    // All-offline variant lists offline SSH-capable worker names.
    const offlineWorker = create(WorkerSchema, { id: 'w-off', online: false })
    const offlineSshInfo: WorkerInfo = {
      name: 'Build Box',
      os: 'linux',
      arch: 'amd64',
      homeDir: '/home/dev',
      version: '0.5.0',
      commitHash: '',
      buildTime: '',
      updatedAt: 0,
      sshHostsEnabled: true,
    }
    render(() => (
      <WorkerSetupPanel
        purpose="ssh"
        workers={[offlineWorker]}
        workersLoaded={true}
        gatewayWorkers={[]}
        workerInfo={() => offlineSshInfo}
        onRegisterWorker={vi.fn()}
      />
    ))
    expect(screen.getByTestId('worker-setup-web-card')).toHaveTextContent('Offline: Build Box')
    expect(screen.getByRole('button', { name: 'Register Another Worker…' })).toBeVisible()
    cleanup()

    // ssh-disabled variant for online worker with ssh_enabled: false.
    const noSshInfo: WorkerInfo = { ...offlineSshInfo, sshHostsEnabled: false }
    const onlineNoSsh = create(WorkerSchema, { id: 'w-no-ssh', online: true })
    render(() => (
      <WorkerSetupPanel
        purpose="ssh"
        workers={[onlineNoSsh]}
        workersLoaded={true}
        gatewayWorkers={[]}
        workerInfo={() => noSshInfo}
      />
    ))
    expect(screen.getByTestId('worker-setup-panel')).toHaveTextContent('ssh_enabled: false')
  })

  it('omits the cli ssh bridge disclosure when purpose is workspace', () => {
    render(() => (
      <WorkerSetupPanel purpose="workspace" workers={[]} workersLoaded={true} gatewayWorkers={[]} />
    ))
    expect(screen.queryByTestId('ssh-cli-disclosure')).not.toBeInTheDocument()
  })
})

describe('LocalWorkerOffer', () => {
  it('stays hidden outside desktop distributed mode or when local worker is already enabled', async () => {
    const web = render(() => <LocalWorkerOffer />)
    expect(screen.queryByTestId('register-worker-local-offer')).not.toBeInTheDocument()
    web.unmount()

    mockCaps.value = { ...DESKTOP_DISTRIBUTED_CAPS }
    setMockStatus({
      enabled: true,
      state: 'connected',
      workerId: 'w-1',
      errorMessage: '',
      instanceId: 'run-1',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    render(() => <LocalWorkerOffer />)
    await flush()
    expect(screen.queryByTestId('register-worker-local-offer')).not.toBeInTheDocument()
  })

  it('renders on desktop distributed when disabled and tracks starting, connected, and error states after activation', async () => {
    mockCaps.value = { ...DESKTOP_DISTRIBUTED_CAPS }
    setMockStatus({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })

    render(() => <LocalWorkerOffer />)

    expect(await screen.findByTestId('register-worker-local-offer')).toHaveTextContent('Use this computer instead?')
    fireEvent.click(screen.getByTestId('register-local-offer-enable'))
    await waitFor(() => expect(mockSetEnabled).toHaveBeenCalledExactlyOnceWith(currentScope, true))

    setMockStatus({
      enabled: true,
      state: 'starting',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    expect(await screen.findByTestId('register-local-offer-starting')).toHaveTextContent('Starting…')

    setMockStatus({
      enabled: true,
      state: 'connected',
      workerId: 'w-local',
      errorMessage: '',
      instanceId: 'run-1',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    expect(await screen.findByTestId('register-local-offer-connected')).toHaveTextContent('Local Worker running')

    setMockStatus({
      enabled: true,
      state: 'error',
      workerId: '',
      errorMessage: 'failed to boot',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    expect(await screen.findByTestId('register-local-offer-error')).toHaveTextContent('failed to boot')
    expect(screen.getByTestId('register-local-offer-enable')).toHaveTextContent('Retry Local Worker')
  })
})
