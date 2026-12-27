/// <reference types="vitest/globals" />
import type { DiscoverSshConfigHostsResult, ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import type { InternalConnectRetryRequest, InternalConnectRunner } from '~/lib/sshKeyLifecycle'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import * as platformBridgeModule from '~/api/platformBridge'
import * as toast from '~/components/common/Toast'
import * as userMenuState from '~/components/shell/UserMenuState'
import {
  SshBinarySource,
  SshConfigHostSchema,
  SshErrorCode,
  SshHostConfigSchema,
  SshHostKeyInfoSchema,
  SshHostSchema,
  SshHostStage,
  SshHostState,
  SshHostStatusSchema,
  SshTestResultSchema,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import * as workerTrustScopeModule from '~/lib/workerTrustScope'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { deferred, flush } from '~/test-support/async'
import { SshHostDialog } from './SshHostDialog'

const mockDiscover = vi.hoisted(() => vi.fn())
const mockTest = vi.hoisted(() => vi.fn())
const mockCreate = vi.hoisted(() => vi.fn())
const mockUpdate = vi.hoisted(() => vi.fn())
const mockConnect = vi.hoisted(() => vi.fn())
const mockGetWorker = vi.hoisted(() => vi.fn())
const mockRevokeKey = vi.hoisted(() => vi.fn())
const mockRenameWorker = vi.hoisted(() => vi.fn())
const unavailableConnectRunner: InternalConnectRunner = () =>
  Promise.reject(new Error('SSH reconnect handler is unavailable.'))
const mockRetryConnect = vi.fn<InternalConnectRunner>()

vi.mock('~/api/sshHosts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/sshHosts')>()
  return {
    ...actual,
    discoverSshConfigHosts: (...a: unknown[]) => mockDiscover(...a),
    testSshHost: (...a: unknown[]) => mockTest(...a),
    createSshHost: (...a: unknown[]) => mockCreate(...a),
    updateSshHost: (...a: unknown[]) => mockUpdate(...a),
    connectSshHost: (...a: unknown[]) => mockConnect(...a),
  }
})

vi.mock('~/api/clients', () => ({
  workerClient: {
    getWorker: (...a: unknown[]) => mockGetWorker(...a),
    revokeRegistrationKey: (...a: unknown[]) => mockRevokeKey(...a),
    createRegistrationKey: vi.fn(async () => ({ registrationKey: 'rk-dialog' })),
    extendRegistrationKey: vi.fn(async () => ({})),
  },
}))

vi.mock('~/api/workerRpc', () => ({
  workerSystem: {
    renameWorker: (...a: unknown[]) => mockRenameWorker(...a),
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

const SINGLE_GATEWAY: SshGatewayWorker[] = [
  { id: 'gw-1', name: 'Work MacBook', isLocal: true },
]

const TWO_GATEWAYS: SshGatewayWorker[] = [
  { id: 'gw-1', name: 'Work MacBook', isLocal: true },
  { id: 'gw-2', name: 'VPC Bastion' },
]

function makeHost(overrides: {
  id?: string
  target?: string
  displayName?: string
  workerId?: string
  state?: SshHostState
  generation?: bigint
  stage?: SshHostStage
  stageDetail?: string
  progressPercent?: number
  errorCode?: SshErrorCode
  errorMessage?: string
  keyType?: string
  fingerprint?: string
  knownHostsEntry?: string
  transportMode?: SshTransportMode
  binarySource?: SshBinarySource
  forwardAgent?: boolean
  autoConnect?: boolean
  nonInteractiveOnly?: boolean
  port?: number
} = {}): SshHost {
  const hasHostKey = overrides.keyType || overrides.fingerprint || overrides.knownHostsEntry
  return create(SshHostSchema, {
    id: overrides.id ?? 'ssh-1',
    workerId: overrides.workerId ?? '',
    config: create(SshHostConfigSchema, {
      target: overrides.target ?? 'gpu-box',
      displayName: overrides.displayName ?? '',
      port: overrides.port ?? 0,
      binarySource: overrides.binarySource ?? SshBinarySource.AUTO,
      transportMode: overrides.transportMode ?? SshTransportMode.AUTO,
      forwardAgent: overrides.forwardAgent ?? false,
      autoConnect: overrides.autoConnect ?? false,
      nonInteractiveOnly: overrides.nonInteractiveOnly ?? false,
    }),
    status: create(SshHostStatusSchema, {
      state: overrides.state ?? SshHostState.DISCONNECTED,
      generation: overrides.generation ?? 1n,
      stage: overrides.stage ?? SshHostStage.UNSPECIFIED,
      stageDetail: overrides.stageDetail ?? '',
      progressPercent: overrides.progressPercent ?? 0,
      errorCode: overrides.errorCode ?? SshErrorCode.UNSPECIFIED,
      errorMessage: overrides.errorMessage ?? '',
      ...(hasHostKey
        ? {
            hostKey: create(SshHostKeyInfoSchema, {
              keyType: overrides.keyType ?? '',
              fingerprint: overrides.fingerprint ?? '',
              knownHostsEntry: overrides.knownHostsEntry ?? '',
            }),
          }
        : {}),
    }),
  })
}

function commitConnect(gatewayWorkerId: string, host: SshHost, registrationKey?: string): SshHost {
  const lease = registrationKey
    ? { registrationKey, expiresAt: Date.now() + 300_000 }
    : undefined
  const handle = sshKeyLifecycle.trackAttempt(gatewayWorkerId, host.id, lease, req => mockRetryConnect(req))
  sshHostsStore.upsertHost(gatewayWorkerId, host)
  handle.commit(host, sshHostsStore.hostById(gatewayWorkerId, host.id))
  return host
}

beforeEach(() => {
  vi.clearAllMocks()
  sshHostsStore.reset()
  mockRetryConnect.mockReset()
  mockRetryConnect.mockImplementation(unavailableConnectRunner)
  mockGetWorker.mockResolvedValue({
    worker: create(WorkerSchema, { id: 'wrk-42', online: true }),
  })
  mockRevokeKey.mockResolvedValue({})
  mockRenameWorker.mockResolvedValue({ name: '' })
  mockDiscover.mockResolvedValue({
    hosts: [
      create(SshConfigHostSchema, {
        alias: 'gpu-box',
        hostname: '10.0.0.42',
        user: 'alice',
        port: 22,
        proxyJump: 'bastion',
      }),
      create(SshConfigHostSchema, {
        alias: 'staging-ml',
        hostname: 'ml.internal',
        user: 'ubuntu',
        port: 0,
      }),
    ],
    sshAvailable: true,
    sshVersion: 'OpenSSH_9.6',
  })
})

afterEach(() => {
  sshHostsStore.reset()
})

describe('SshHostDialog', () => {
  it('discovers ssh config hosts, hides gateway picker at 1 gateway, filters them, and fills target on click', async () => {
    const { container } = render(() => (
      <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />
    ))

    expect(screen.queryByTestId('ssh-gateway-picker')).not.toBeInTheDocument()
    expect(await screen.findByTestId('ssh-config-host-gpu-box')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-config-host-staging-ml')).toBeInTheDocument()
    expect(container.querySelector('select')).toBeNull()
    expect(mockDiscover).toHaveBeenCalledWith('gw-1', expect.objectContaining({
      signal: expect.any(AbortSignal),
    }))

    fireEvent.input(screen.getByTestId('ssh-config-filter'), {
      target: { value: 'gpu' },
    })
    expect(screen.getByTestId('ssh-config-host-gpu-box')).toBeInTheDocument()
    expect(screen.queryByTestId('ssh-config-host-staging-ml')).not.toBeInTheDocument()

    fireEvent.click(screen.getByTestId('ssh-config-host-gpu-box'))
    expect((screen.getByTestId('ssh-host-target-input') as HTMLInputElement).value).toBe('gpu-box')
  })

  it('shows dropdown gateway picker at >=2 gateways and discards stale out-of-order discovery responses', async () => {
    const gw1Deferred = deferred<DiscoverSshConfigHostsResult>()
    const gw2Deferred = deferred<DiscoverSshConfigHostsResult>()
    mockDiscover
      .mockReturnValueOnce(gw1Deferred.promise)
      .mockReturnValueOnce(gw2Deferred.promise)

    const { container } = render(() => (
      <SshHostDialog gatewayWorkers={TWO_GATEWAYS} onClose={vi.fn()} />
    ))

    expect(container.querySelector('select')).toBeNull()
    expect(screen.getByTestId('ssh-gateway-picker-trigger')).toHaveTextContent('Work MacBook (local)')
    expect(screen.getByTestId('ssh-config-heading')).toHaveTextContent('From ~/.ssh/config (on Work MacBook)')

    // Switch to VPC Bastion while gw-1 discovery is still pending.
    fireEvent.click(screen.getByTestId('ssh-gateway-picker-trigger'))
    fireEvent.click(screen.getByTestId('ssh-gateway-option-gw-2'))

    expect(screen.getByTestId('ssh-gateway-picker-trigger')).toHaveTextContent('VPC Bastion')
    expect(screen.getByTestId('ssh-config-heading')).toHaveTextContent('From ~/.ssh/config (on VPC Bastion)')

    // gw-2 resolves first with bastion-only host.
    gw2Deferred.resolve({
      hosts: [
        create(SshConfigHostSchema, { alias: 'bastion-gpu', hostname: '10.9.0.1' }),
      ],
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.8',
    })
    expect(await screen.findByTestId('ssh-config-host-bastion-gpu')).toBeInTheDocument()

    // Stale gw-1 response lands later and MUST be discarded.
    gw1Deferred.resolve({
      hosts: [
        create(SshConfigHostSchema, { alias: 'stale-mac-host', hostname: '10.0.0.1' }),
      ],
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.6',
    })
    await Promise.resolve()
    await Promise.resolve()

    expect(screen.getByTestId('ssh-config-host-bastion-gpu')).toBeInTheDocument()
    expect(screen.queryByTestId('ssh-config-host-stale-mac-host')).not.toBeInTheDocument()
  })

  it('displays a warning when ssh binary is unavailable', async () => {
    mockDiscover.mockResolvedValueOnce({
      hosts: [],
      sshAvailable: false,
      sshVersion: '',
    })
    render(() => <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />)

    expect(await screen.findByTestId('ssh-binary-missing')).toHaveTextContent(/OpenSSH \(ssh\) was not found/)
  })

  it('shows tailored browser zero-gateway setup guidance with register action and collapsible cli bridge', () => {
    const onRegisterWorker = vi.fn()
    render(() => (
      <SshHostDialog
        gatewayWorkers={[]}
        workers={[]}
        workersLoaded={true}
        onRegisterWorker={onRegisterWorker}
        onClose={vi.fn()}
      />
    ))

    const callout = screen.getByTestId('ssh-host-unavailable')
    expect(callout).toHaveTextContent('Browsers cannot run ssh directly')
    expect(callout).toHaveTextContent('Register an SSH-capable Worker')
    expect(screen.queryByTestId('ssh-cli-instructions')).not.toBeInTheDocument()

    fireEvent.click(screen.getByTestId('ssh-cli-disclosure'))
    expect(screen.getByTestId('ssh-cli-bridge-command')).toHaveTextContent('leapmux ssh bridge <host>')

    fireEvent.click(screen.getByTestId('worker-setup-register-worker'))
    expect(onRegisterWorker).toHaveBeenCalledOnce()
    expect(mockDiscover).not.toHaveBeenCalled()
  })

  it('reveals advanced options with SSH bridge pill and forward-agent warning', async () => {
    render(() => <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />)

    fireEvent.click(screen.getByTestId('ssh-host-advanced-toggle'))
    expect(screen.getByTestId('ssh-host-advanced-panel')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'SSH bridge' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Upload' })).toBeInTheDocument()

    expect(screen.queryByTestId('ssh-host-forward-agent-warning')).not.toBeInTheDocument()
    fireEvent.click(screen.getByTestId('ssh-host-forward-agent'))
    expect(screen.getByTestId('ssh-host-forward-agent-warning')).toHaveTextContent(/local SSH agent keys/)
  })

  it('tests connection and shows remote os, bootstrap status, and detected agents', async () => {
    mockTest.mockResolvedValueOnce({
      result: create(SshTestResultSchema, {
        reachable: true,
        remoteOs: 'linux',
        remoteArch: 'arm64',
        existingWorkerVersion: '',
        detectedAgents: ['claude', 'codex'],
      }),
    })
    render(() => <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />)

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-test-button'))

    expect(await screen.findByTestId('ssh-host-test-result')).toHaveTextContent(/linux arm64.*leapmux not installed/)
    expect(screen.getByTestId('ssh-host-detected-agents')).toHaveTextContent('Detected agents: claude, codex')
    expect(mockTest).toHaveBeenCalledWith(expect.objectContaining({ gatewayWorkerId: 'gw-1' }))
  })

  it('opens SshHostKeyDialog on HOST_KEY_UNKNOWN during connect, retries with exact fingerprint, waits for verified Hub online, and fires onConnected', async () => {
    const onClose = vi.fn()
    const onConnected = vi.fn()
    const unknownHost = makeHost({
      id: 'ssh-42',
      target: 'gpu-box',
      state: SshHostState.ERROR,
      generation: 1n,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      errorMessage: 'unknown host key',
      keyType: 'ssh-ed25519',
      fingerprint: 'SHA256:pin1234',
    })
    const connectingHost = makeHost({
      id: 'ssh-42',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 2n,
      stage: SshHostStage.UPLOADING_BINARY,
      stageDetail: 'Uploading LeapMux…',
      progressPercent: 48,
    })
    const connectedHost = makeHost({
      id: 'ssh-42',
      target: 'gpu-box',
      workerId: 'wrk-42',
      state: SshHostState.CONNECTED,
      generation: 2n,
    })

    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', unknownHost))
    mockConnect.mockImplementationOnce(async () => commitConnect('gw-1', connectingHost, 'rk-42'))
    mockGetWorker.mockResolvedValueOnce({
      worker: create(WorkerSchema, { id: 'wrk-42', online: false }),
    })

    const [workers, setWorkers] = createSignal([
      create(WorkerSchema, { id: 'gw-1', online: true }),
    ])
    const getHubWorker = vi.fn().mockResolvedValue({
      worker: { online: false },
    })

    render(() => (
      <SshHostDialog
        gatewayWorkers={SINGLE_GATEWAY}
        workers={workers()}
        getHubWorker={getHubWorker}
        onClose={onClose}
        onConnected={onConnected}
      />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))

    expect(await screen.findByTestId('ssh-host-key-dialog')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-fingerprint')).toHaveTextContent('SHA256:pin1234')

    fireEvent.click(screen.getByTestId('ssh-host-key-trust'))
    await waitFor(() => {
      expect(mockConnect).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        gatewayWorkerId: 'gw-1',
        id: 'ssh-42',
        trustHostKey: true,
        expectedHostKeyFingerprint: 'SHA256:pin1234',
      }))
    })
    expect(await screen.findByTestId('ssh-host-progress-stage')).toHaveTextContent('Uploading LeapMux… (48%)')

    // Store update arrives -> lifecycle verifies -> dialog starts Hub online wait and stays open until online.
    sshHostsStore.upsertHost('gw-1', connectedHost)
    await waitFor(() => {
      expect(getHubWorker).toHaveBeenCalledWith('wrk-42', expect.objectContaining({
        signal: expect.any(AbortSignal),
        timeoutMs: expect.any(Number),
      }))
    })
    expect(onConnected).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()

    // Remote Worker comes online on Hub -> fires onConnected and closes dialog.
    setWorkers([
      create(WorkerSchema, { id: 'gw-1', online: true }),
      create(WorkerSchema, { id: 'wrk-42', online: true }),
    ])
    await waitFor(() => {
      expect(onConnected).toHaveBeenCalledExactlyOnceWith({ gatewayWorkerId: 'gw-1', host: connectedHost }, 'wrk-42')
      expect(onClose).toHaveBeenCalledOnce()
    })
  })

  it('keeps tracked attempt active in sshKeyLifecycle when dialog unmounts mid-upload', async () => {
    const uploading = makeHost({
      id: 'ssh-upload',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.UPLOADING_BINARY,
      progressPercent: 30,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', uploading, 'rk-keep'))

    const { unmount } = render(() => (
      <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(await screen.findByTestId('ssh-host-progress')).toBeInTheDocument()

    unmount()
    expect(sshKeyLifecycle.stateOf('gw-1', 'ssh-upload')).toBe('connecting')
    expect(mockRevokeKey).not.toHaveBeenCalled()
  })

  it('clears waiting state and shows error when gateway goes offline mid-connect', async () => {
    const connecting = makeHost({
      id: 'ssh-drop',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connecting))

    render(() => <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />)

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(await screen.findByTestId('ssh-host-progress')).toBeInTheDocument()

    sshHostsStore.removeGateway('gw-1')
    expect(await screen.findByTestId('ssh-host-form-error')).toHaveTextContent('Gateway Worker went offline while connecting.')
    expect(screen.queryByTestId('ssh-host-progress')).not.toBeInTheDocument()
  })

  it('maps host_removed and disconnected aborts to form errors and stays silent on canceled and reset', async () => {
    const connecting = makeHost({
      id: 'ssh-aborts',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
    })
    mockCreate.mockImplementationOnce(async () => {
      sshHostsStore.setGatewayHosts('gw-1', [connecting])
      return commitConnect('gw-1', connecting)
    })

    render(() => <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />)

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(await screen.findByTestId('ssh-host-progress')).toBeInTheDocument()

    // 1. Remote removal via snapshot reports host_removed message.
    sshHostsStore.setGatewayHosts('gw-1', [])
    expect(await screen.findByTestId('ssh-host-form-error')).toHaveTextContent('SSH host was removed before connection completed.')
    expect(screen.queryByTestId('ssh-host-progress')).not.toBeInTheDocument()

    // 2. DISCONNECTED transition reports disconnected message.
    const connecting2 = makeHost({
      id: 'ssh-aborts',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 2n,
    })
    mockUpdate.mockImplementationOnce(async () => commitConnect('gw-1', connecting2))
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(await screen.findByTestId('ssh-host-progress')).toBeInTheDocument()

    sshHostsStore.upsertHost('gw-1', makeHost({
      id: 'ssh-aborts',
      target: 'gpu-box',
      state: SshHostState.DISCONNECTED,
      generation: 2n,
    }))
    expect(await screen.findByTestId('ssh-host-form-error')).toHaveTextContent('Connection ended before the remote Worker came online.')
    expect(screen.queryByTestId('ssh-host-progress')).not.toBeInTheDocument()

    // 3. Explicit cancel clears waiting state silently without setting a form error.
    const connecting3 = makeHost({
      id: 'ssh-aborts',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 3n,
    })
    mockUpdate.mockImplementationOnce(async () => commitConnect('gw-1', connecting3))
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(await screen.findByTestId('ssh-host-progress')).toBeInTheDocument()

    sshKeyLifecycle.cancelHost('gw-1', 'ssh-aborts')
    await waitFor(() => {
      expect(screen.queryByTestId('ssh-host-progress')).not.toBeInTheDocument()
    })
    expect(screen.queryByTestId('ssh-host-form-error')).not.toBeInTheDocument()

    // 4. Lifecycle reset (sign-out / account switch) clears waiting state silently.
    const connecting4 = makeHost({
      id: 'ssh-aborts',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 4n,
    })
    mockUpdate.mockImplementationOnce(async () => commitConnect('gw-1', connecting4))
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(await screen.findByTestId('ssh-host-progress')).toBeInTheDocument()

    sshKeyLifecycle.resetAll()
    await waitFor(() => {
      expect(screen.queryByTestId('ssh-host-progress')).not.toBeInTheDocument()
    })
    expect(screen.queryByTestId('ssh-host-form-error')).not.toBeInTheDocument()
  })

  it('displays lifecycle errorMessage when Hub GetWorker verification fails with a non-NotFound error', async () => {
    mockGetWorker.mockRejectedValueOnce(new Error('Hub rejected GetWorker'))
    const connecting = makeHost({
      id: 'ssh-ver-err',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
    })
    const connected = makeHost({
      id: 'ssh-ver-err',
      target: 'gpu-box',
      workerId: 'wrk-err',
      state: SshHostState.CONNECTED,
      generation: 1n,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connecting))

    render(() => <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />)

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(await screen.findByTestId('ssh-host-progress')).toBeInTheDocument()

    sshHostsStore.upsertHost('gw-1', connected)
    expect(await screen.findByTestId('ssh-host-form-error')).toHaveTextContent('Hub rejected GetWorker')
    expect(screen.queryByTestId('ssh-host-progress')).not.toBeInTheDocument()
  })

  it('stays in waiting state across dispatching, verifying, and retrying before waiting for verified Hub worker online', async () => {
    const verifyDeadDeferred = deferred<unknown>()
    const verifyFreshDeferred = deferred<unknown>()
    mockGetWorker
      .mockReturnValueOnce(verifyDeadDeferred.promise)
      .mockReturnValueOnce(verifyFreshDeferred.promise)

    const retryGate = deferred<void>()
    mockRetryConnect.mockImplementationOnce(async (req: InternalConnectRetryRequest) => {
      await retryGate.promise
      const retryHandle = sshKeyLifecycle.trackInternalRetry(
        req.gatewayWorkerId,
        req.id,
        req.expectedAttemptId,
        { registrationKey: 'rk-dialog-retry', expiresAt: Date.now() + 300_000 },
      )!
      const retryConnecting = makeHost({
        id: req.id,
        target: 'gpu-box',
        state: SshHostState.CONNECTING,
        generation: 3n,
      })
      sshHostsStore.upsertHost(req.gatewayWorkerId, retryConnecting)
      retryHandle.commit(retryConnecting, sshHostsStore.hostById(req.gatewayWorkerId, req.id))
      return retryConnecting
    })

    const connectingGen1 = makeHost({
      id: 'ssh-lifecycle',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
    })
    const connectingGen2 = makeHost({
      id: 'ssh-lifecycle',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 2n,
    })
    const connectedDead = makeHost({
      id: 'ssh-lifecycle',
      target: 'gpu-box',
      workerId: 'wrk-dead',
      state: SshHostState.CONNECTED,
      generation: 2n,
    })
    const connectedFresh = makeHost({
      id: 'ssh-lifecycle',
      target: 'gpu-box',
      workerId: 'wrk-fresh',
      state: SshHostState.CONNECTED,
      generation: 3n,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connectingGen1))

    const [workers, setWorkers] = createSignal([
      create(WorkerSchema, { id: 'gw-1', online: true }),
      create(WorkerSchema, { id: 'wrk-fresh', online: false }),
    ])
    const getHubWorker = vi.fn().mockResolvedValue({
      worker: { online: false },
    })
    const onClose = vi.fn()
    const onConnected = vi.fn()

    render(() => (
      <SshHostDialog
        gatewayWorkers={SINGLE_GATEWAY}
        workers={workers()}
        getHubWorker={getHubWorker}
        onClose={onClose}
        onConnected={onConnected}
      />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(await screen.findByTestId('ssh-host-progress')).toBeInTheDocument()

    // Superseding trackAttempt enters 'dispatching' while awaitingConnect is active; progress must stay mounted.
    const supersedingHandle = sshKeyLifecycle.trackAttempt('gw-1', 'ssh-lifecycle', undefined, req => mockRetryConnect(req))
    await flush()
    expect(sshKeyLifecycle.stateOf('gw-1', 'ssh-lifecycle')).toBe('dispatching')
    expect(screen.getByTestId('ssh-host-progress')).toBeInTheDocument()
    expect(screen.queryByTestId('ssh-host-form-error')).not.toBeInTheDocument()
    expect(getHubWorker).not.toHaveBeenCalled()
    expect(onConnected).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()

    sshHostsStore.upsertHost('gw-1', connectingGen2)
    supersedingHandle.commit(connectingGen2, sshHostsStore.hostById('gw-1', 'ssh-lifecycle'))
    await flush()

    // CONNECTED arrives -> paused in 'verifying'; progress shows verifying copy and getHubWorker stays uncalled.
    sshHostsStore.upsertHost('gw-1', connectedDead)
    await flush()
    expect(sshKeyLifecycle.stateOf('gw-1', 'ssh-lifecycle')).toBe('verifying')
    expect(screen.getByTestId('ssh-host-progress')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Verifying remote Worker registration…')
    expect(screen.queryByTestId('ssh-host-form-error')).not.toBeInTheDocument()
    expect(getHubWorker).not.toHaveBeenCalled()
    expect(onConnected).not.toHaveBeenCalled()

    // GetWorker returns Code.NotFound -> transitions into 'retrying'; progress shows retrying copy without error or polling wrk-dead.
    verifyDeadDeferred.reject(new ConnectError('not found', Code.NotFound))
    await waitFor(() => {
      expect(mockRetryConnect).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        gatewayWorkerId: 'gw-1',
        id: 'ssh-lifecycle',
        resetStaleRegistration: true,
      }))
    })
    expect(sshKeyLifecycle.stateOf('gw-1', 'ssh-lifecycle')).toBe('retrying')
    expect(screen.getByTestId('ssh-host-progress')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Retrying SSH connection…')
    expect(screen.queryByTestId('ssh-host-form-error')).not.toBeInTheDocument()
    expect(getHubWorker).not.toHaveBeenCalled()
    expect(onConnected).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()

    // Retry commits generation 3n -> fresh CONNECTED -> verifying -> verified -> Hub online wait -> onConnected.
    retryGate.resolve()
    await flush()
    await flush()
    expect(sshKeyLifecycle.stateOf('gw-1', 'ssh-lifecycle')).toBe('connecting')
    expect(getHubWorker).not.toHaveBeenCalled()

    sshHostsStore.upsertHost('gw-1', connectedFresh)
    await flush()
    expect(sshKeyLifecycle.stateOf('gw-1', 'ssh-lifecycle')).toBe('verifying')
    expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Verifying remote Worker registration…')
    expect(getHubWorker).not.toHaveBeenCalled()

    verifyFreshDeferred.resolve({
      worker: create(WorkerSchema, { id: 'wrk-fresh', online: false }),
    })
    await waitFor(() => {
      expect(getHubWorker).toHaveBeenCalledExactlyOnceWith('wrk-fresh', expect.objectContaining({
        signal: expect.any(AbortSignal),
        timeoutMs: expect.any(Number),
      }))
    })
    expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Waiting for remote Worker to come online…')
    expect(onConnected).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()

    setWorkers([
      create(WorkerSchema, { id: 'gw-1', online: true }),
      create(WorkerSchema, { id: 'wrk-fresh', online: true }),
    ])
    await waitFor(() => {
      expect(onConnected).toHaveBeenCalledExactlyOnceWith({ gatewayWorkerId: 'gw-1', host: connectedFresh }, 'wrk-fresh')
      expect(onClose).toHaveBeenCalledOnce()
    })
  })

  it('does not reset Hub online timeout or re-invoke getHubWorker on unrelated workers updates', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T00:00:00Z'))
    try {
      const connecting = makeHost({
        id: 'ssh-slow',
        target: 'gpu-box',
        state: SshHostState.CONNECTING,
        generation: 1n,
      })
      const connected = makeHost({
        id: 'ssh-slow',
        target: 'gpu-box',
        workerId: 'wrk-slow',
        state: SshHostState.CONNECTED,
        generation: 1n,
      })
      mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connecting))
      mockGetWorker.mockResolvedValueOnce({
        worker: create(WorkerSchema, { id: 'wrk-slow', online: false }),
      })

      const [workers, setWorkers] = createSignal([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      const getHubWorker = vi.fn().mockResolvedValue({
        worker: { online: false },
      })
      const onClose = vi.fn()
      const onConnected = vi.fn()

      render(() => (
        <SshHostDialog
          gatewayWorkers={SINGLE_GATEWAY}
          workers={workers()}
          getHubWorker={getHubWorker}
          onClose={onClose}
          onConnected={onConnected}
        />
      ))

      fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
        target: { value: 'gpu-box' },
      })
      fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
      await flush()
      await flush()
      expect(screen.getByTestId('ssh-host-progress')).toBeInTheDocument()

      sshHostsStore.upsertHost('gw-1', connected)
      await flush()
      await flush()

      expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Waiting for remote Worker to come online…')
      expect(getHubWorker).toHaveBeenCalledTimes(1)
      expect(getHubWorker).toHaveBeenCalledWith('wrk-slow', expect.objectContaining({
        signal: expect.any(AbortSignal),
        timeoutMs: expect.any(Number),
      }))

      // Unrelated workers update within a poll window must not re-invoke getHubWorker.
      setWorkers([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-other', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      await flush()
      await flush()
      expect(getHubWorker).toHaveBeenCalledTimes(1)

      // Periodic unrelated workers updates must not reset the 30s deadline.
      await vi.advanceTimersByTimeAsync(10_000)
      const callsAt10s = getHubWorker.mock.calls.length
      setWorkers([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-other-2', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      await flush()
      expect(getHubWorker).toHaveBeenCalledTimes(callsAt10s)

      await vi.advanceTimersByTimeAsync(10_000)
      const callsAt20s = getHubWorker.mock.calls.length
      setWorkers([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-other-3', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      await flush()
      expect(getHubWorker).toHaveBeenCalledTimes(callsAt20s)

      await vi.advanceTimersByTimeAsync(9_000)
      setWorkers([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-other-4', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      await flush()
      expect(screen.queryByTestId('ssh-host-form-error')).not.toBeInTheDocument()

      // Advancing past the original 30s deadline times out instead of resetting to 59s.
      await vi.advanceTimersByTimeAsync(1_500)
      await flush()
      await flush()

      expect(screen.getByTestId('ssh-host-form-error')).toHaveTextContent('Remote Worker did not come online on the Hub in time.')
      expect(screen.queryByTestId('ssh-host-progress')).not.toBeInTheDocument()
      expect(onConnected).not.toHaveBeenCalled()
      expect(onClose).not.toHaveBeenCalled()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('saves edits to an existing SSH host without running discovery', async () => {
    const existingHost = makeHost({
      id: 'ssh-9',
      target: 'build-arm',
      displayName: 'Build ARM',
      port: 2222,
      transportMode: SshTransportMode.BRIDGE,
    })
    const existing: ManagedSshHost = { gatewayWorkerId: 'gw-2', host: existingHost }
    const updated = makeHost({
      id: 'ssh-9',
      target: 'build-arm',
      displayName: 'Build ARM v2',
      port: 2222,
      transportMode: SshTransportMode.BRIDGE,
    })
    mockUpdate.mockResolvedValueOnce(updated)
    const onSaved = vi.fn()
    const onClose = vi.fn()

    render(() => (
      <SshHostDialog
        existingHost={existing}
        gatewayWorkers={TWO_GATEWAYS}
        onSaved={onSaved}
        onClose={onClose}
      />
    ))

    expect(screen.getByText('Edit SSH Host')).toBeInTheDocument()
    expect(screen.queryByTestId('ssh-gateway-picker')).not.toBeInTheDocument()
    expect(mockDiscover).not.toHaveBeenCalled()
    expect(screen.getByTestId('ssh-host-advanced-panel')).toBeInTheDocument()

    fireEvent.input(screen.getByTestId('ssh-host-display-name-input'), {
      target: { value: 'Build ARM v2' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save'))

    await waitFor(() => {
      expect(mockUpdate).toHaveBeenCalledWith(expect.objectContaining({
        gatewayWorkerId: 'gw-2',
        id: 'ssh-9',
        config: expect.objectContaining({
          target: 'build-arm',
          displayName: 'Build ARM v2',
          port: 2222,
          transportMode: SshTransportMode.BRIDGE,
        }),
      }))
      expect(onSaved).toHaveBeenCalledWith({ gatewayWorkerId: 'gw-2', host: updated })
      expect(onClose).toHaveBeenCalledOnce()
    })
  })

  it('says that the Worker kept its old name, and why, when only its rename failed', async () => {
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const linked = (displayName: string) => makeHost({
      id: 'ssh-linked',
      target: 'gpu-box',
      displayName,
      workerId: 'w-gpu',
      state: SshHostState.CONNECTED,
    })
    mockUpdate.mockResolvedValueOnce(linked('New GPU'))
    mockRenameWorker.mockRejectedValueOnce(new Error('remote rejected'))
    render(() => (
      <SshHostDialog
        existingHost={{ gatewayWorkerId: 'gw-1', host: linked('Old GPU') }}
        gatewayWorkers={SINGLE_GATEWAY}
        workers={[
          create(WorkerSchema, { id: 'w-gpu', online: true }),
        ]}
        onClose={vi.fn()}
      />
    ))
    fireEvent.input(screen.getByTestId('ssh-host-display-name-input'), {
      target: { value: 'New GPU' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save'))
    await waitFor(() => expect(warnToast).toHaveBeenCalledExactlyOnceWith('SSH host saved, but the Worker kept its old name. remote rejected'))
  })

  it('syncs displayName changes to the linked remote Worker when online and not reconnecting', async () => {
    const existingHost = makeHost({
      id: 'ssh-linked',
      target: 'gpu-box',
      displayName: 'Old GPU',
      workerId: 'w-gpu',
      state: SshHostState.CONNECTED,
    })
    const updated = makeHost({
      id: 'ssh-linked',
      target: 'gpu-box',
      displayName: 'New GPU',
      workerId: 'w-gpu',
      state: SshHostState.CONNECTED,
    })
    mockUpdate.mockResolvedValueOnce(updated)
    mockRenameWorker.mockResolvedValueOnce({ name: 'New GPU' })
    const onClose = vi.fn()

    render(() => (
      <SshHostDialog
        existingHost={{ gatewayWorkerId: 'gw-1', host: existingHost }}
        gatewayWorkers={SINGLE_GATEWAY}
        workers={[
          create(WorkerSchema, { id: 'w-gpu', online: true }),
        ]}
        onClose={onClose}
      />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-display-name-input'), {
      target: { value: 'New GPU' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save'))

    await waitFor(() => {
      expect(mockRenameWorker).toHaveBeenCalledWith(
        'w-gpu',
        expect.objectContaining({
          name: 'New GPU',
          clientId: expect.stringMatching(/:worker-meta$/),
          clientSeq: expect.any(BigInt),
        }),
      )
      expect(onClose).toHaveBeenCalledOnce()
    })
  })

  it('does not re-run discoverSshConfigHosts when gatewayWorkers emits fresh objects for the same gateway ID', async () => {
    const [gateways, setGateways] = createSignal<SshGatewayWorker[]>([
      { id: 'gw-1', name: 'Work MacBook' },
      { id: 'gw-2', name: 'Linux Bastion' },
    ])

    render(() => (
      <SshHostDialog
        gatewayWorkers={gateways()}
        onClose={vi.fn()}
      />
    ))

    await waitFor(() => {
      expect(mockDiscover).toHaveBeenCalledExactlyOnceWith('gw-1', expect.objectContaining({
        signal: expect.any(AbortSignal),
      }))
    })

    // Simulate unrelated workers/workerInfoStore refresh producing fresh gateway object references.
    setGateways([
      { id: 'gw-1', name: 'Work MacBook' },
      { id: 'gw-2', name: 'Linux Bastion' },
    ])
    await flush()

    expect(mockDiscover).toHaveBeenCalledTimes(1)
  })

  it('disables gateway switching while testing and discards stale testSshHost responses after gateway changes', async () => {
    const firstTest = deferred<{ result: ReturnType<typeof create<typeof SshTestResultSchema>>, desktopAuthGrantId?: string }>()
    mockTest.mockReturnValueOnce(firstTest.promise)

    const [gateways, setGateways] = createSignal<SshGatewayWorker[]>(TWO_GATEWAYS)
    render(() => (
      <SshHostDialog gatewayWorkers={gateways()} onClose={vi.fn()} />
    ))

    await screen.findByTestId('ssh-config-host-gpu-box')
    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    // Open the gateway menu once so its rows mount, then start testing.
    fireEvent.click(screen.getByTestId('ssh-gateway-picker-trigger'))
    fireEvent.click(screen.getByTestId('ssh-host-test-button'))

    // Gateway picker must be disabled while testing() is true.
    expect(screen.getByTestId('ssh-gateway-picker-trigger')).toBeDisabled()
    // Direct option click while testing must not switch gateways either.
    fireEvent.click(screen.getByTestId('ssh-gateway-option-gw-2'))
    expect(screen.getByTestId('ssh-gateway-picker-trigger')).toHaveTextContent('Work MacBook (local)')

    // gw-1 disconnects mid-test: in-flight test cancels and prompts for an explicit replacement gateway.
    setGateways([
      { id: 'gw-2', name: 'VPC Bastion' },
    ])
    await flush()
    expect(screen.getByTestId('ssh-gateway-lost-warning')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-gateway-picker-trigger')).toBeEnabled()
    expect(screen.getByTestId('ssh-host-test-button')).toBeDisabled()

    // Select gw-2 explicitly -> test button re-enables.
    fireEvent.click(screen.getByTestId('ssh-gateway-picker-trigger'))
    fireEvent.click(screen.getByTestId('ssh-gateway-option-gw-2'))
    await flush()
    expect(screen.getByTestId('ssh-host-test-button')).toBeEnabled()

    // Stale gw-1 test response carrying HOST_KEY_UNKNOWN must NOT commit keyPrompt, testResult, or testError.
    firstTest.resolve({
      result: create(SshTestResultSchema, {
        reachable: false,
        errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
        errorMessage: 'unknown host key from gw-1',
        hostKey: create(SshHostKeyInfoSchema, {
          keyType: 'ssh-ed25519',
          fingerprint: 'SHA256:stale-gw1',
        }),
      }),
    })
    await flush()
    await flush()

    expect(screen.queryByTestId('ssh-host-key-dialog')).not.toBeInTheDocument()
    expect(screen.queryByTestId('ssh-host-test-result')).not.toBeInTheDocument()
    expect(screen.queryByTestId('ssh-host-test-error')).not.toBeInTheDocument()
  })

  it('locks the initial selected gateway once gatewayWorkers becomes non-empty so startup reordering does not switch mid-form', async () => {
    const [gateways, setGateways] = createSignal<SshGatewayWorker[]>([
      { id: 'gw-2', name: 'VPC Bastion' },
    ])

    render(() => (
      <SshHostDialog gatewayWorkers={gateways()} onClose={vi.fn()} />
    ))

    await waitFor(() => {
      expect(mockDiscover).toHaveBeenCalledExactlyOnceWith('gw-2', expect.objectContaining({
        signal: expect.any(AbortSignal),
      }))
    })
    expect(screen.getByTestId('ssh-config-heading')).toHaveTextContent('From ~/.ssh/config (on VPC Bastion)')

    // Local gateway hydrates later and shifts to index 0; dialog must stay on gw-2.
    setGateways([
      { id: 'gw-1', name: 'Work MacBook', isLocal: true },
      { id: 'gw-2', name: 'VPC Bastion' },
    ])
    await flush()

    expect(screen.getByTestId('ssh-gateway-picker-trigger')).toHaveTextContent('VPC Bastion')
    expect(screen.getByTestId('ssh-config-heading')).toHaveTextContent('From ~/.ssh/config (on VPC Bastion)')
    expect(mockDiscover).toHaveBeenCalledTimes(1)
  })

  it('caches discovered ssh config hosts per gateway for the dialog session and refreshes on explicit click', async () => {
    mockDiscover.mockImplementation(async (gwId: string) => ({
      hosts: [
        create(SshConfigHostSchema, {
          alias: gwId === 'gw-1'
            ? 'mac-host'
            : 'bastion-host',
          hostname: gwId === 'gw-1'
            ? '10.0.0.1'
            : '10.9.0.1',
        }),
      ],
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.6',
    }))

    render(() => (
      <SshHostDialog gatewayWorkers={TWO_GATEWAYS} onClose={vi.fn()} />
    ))

    expect(await screen.findByTestId('ssh-config-host-mac-host')).toBeInTheDocument()
    expect(mockDiscover).toHaveBeenCalledTimes(1)

    // Switch to gw-2 -> fetches once.
    fireEvent.click(screen.getByTestId('ssh-gateway-picker-trigger'))
    fireEvent.click(screen.getByTestId('ssh-gateway-option-gw-2'))
    expect(await screen.findByTestId('ssh-config-host-bastion-host')).toBeInTheDocument()
    expect(mockDiscover).toHaveBeenCalledTimes(2)

    // Switch back to gw-1 -> served from cache without calling discoverSshConfigHosts again.
    fireEvent.click(screen.getByTestId('ssh-gateway-picker-trigger'))
    fireEvent.click(screen.getByTestId('ssh-gateway-option-gw-1'))
    expect(await screen.findByTestId('ssh-config-host-mac-host')).toBeInTheDocument()
    expect(mockDiscover).toHaveBeenCalledTimes(2)

    // Explicit refresh bypasses the cache.
    fireEvent.click(screen.getByTestId('ssh-config-refresh'))
    await waitFor(() => {
      expect(mockDiscover).toHaveBeenCalledTimes(3)
    })
  })

  it('skips duplicate getHubWorker polling when verifyConnectedWorker already reports online', async () => {
    const onClose = vi.fn()
    const onConnected = vi.fn()
    const connectingHost = makeHost({
      id: 'ssh-fast',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
    })
    const connectedHost = makeHost({
      id: 'ssh-fast',
      target: 'gpu-box',
      workerId: 'wrk-fast',
      state: SshHostState.CONNECTED,
      generation: 1n,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connectingHost, 'rk-fast'))
    mockGetWorker.mockResolvedValueOnce({
      worker: create(WorkerSchema, { id: 'wrk-fast', online: true }),
    })
    const getHubWorker = vi.fn()

    render(() => (
      <SshHostDialog
        gatewayWorkers={SINGLE_GATEWAY}
        workers={[
          create(WorkerSchema, { id: 'gw-1', online: true }),
        ]}
        getHubWorker={getHubWorker}
        onClose={onClose}
        onConnected={onConnected}
      />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    await flush()

    sshHostsStore.upsertHost('gw-1', connectedHost)
    await waitFor(() => {
      expect(onConnected).toHaveBeenCalledExactlyOnceWith({ gatewayWorkerId: 'gw-1', host: connectedHost }, 'wrk-fast')
      expect(onClose).toHaveBeenCalledOnce()
    })
    expect(getHubWorker).not.toHaveBeenCalled()
  })

  it('closes the dialog before opening desktop preferences from the zero-gateway footer', () => {
    const onClose = vi.fn()
    const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue({
      mode: 'tauri-desktop-distributed',
      tunnels: true,
      localWorker: true,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: false,
      sshInteractiveAuth: true,
      seeThroughWindow: false,
    })
    const statusSpy = vi.spyOn(platformBridgeModule.platformBridge, 'localWorkerStatus').mockReturnValue({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    const getStatusSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getLocalWorkerStatus').mockResolvedValue({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    const openPrefsSpy = vi.spyOn(userMenuState, 'openPreferences').mockImplementation(() => {})

    try {
      render(() => (
        <SshHostDialog
          gatewayWorkers={[]}
          workers={[]}
          workersLoaded={true}
          onClose={onClose}
        />
      ))

      fireEvent.click(screen.getByTestId('ssh-host-open-desktop-settings'))
      expect(onClose).toHaveBeenCalledOnce()
      expect(openPrefsSpy).toHaveBeenCalledExactlyOnceWith('desktop')
    }
    finally {
      capsSpy.mockRestore()
      statusSpy.mockRestore()
      getStatusSpy.mockRestore()
      openPrefsSpy.mockRestore()
    }
  })

  it('transitions live into the ssh form, focuses the target input, and announces gateway readiness', async () => {
    const [gateways, setGateways] = createSignal<SshGatewayWorker[]>([])

    render(() => (
      <SshHostDialog
        gatewayWorkers={gateways()}
        workers={[]}
        workersLoaded={true}
        onClose={vi.fn()}
      />
    ))

    expect(screen.getByTestId('ssh-host-unavailable')).toBeInTheDocument()

    setGateways(SINGLE_GATEWAY)

    const targetInput = await screen.findByTestId('ssh-host-target-input')
    await waitFor(() => {
      expect(document.activeElement).toBe(targetInput)
    })
    expect(screen.getByTestId('ssh-host-live-announcement')).toHaveTextContent('SSH gateway Worker is ready.')
  })

  it('keeps local worker startup visible when a competing gateway arrives and lets the user switch explicitly', async () => {
    const scope = {
      userId: 'user-1',
      storageAccount: storageAccountFor(TEST_HUB, 'user-1'),
      generation: 1,
      signal: new AbortController().signal,
    }
    const [localStatus, setLocalStatus] = createSignal<platformBridgeModule.LocalWorkerStatus>({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    const [gateways, setGateways] = createSignal<SshGatewayWorker[]>([])
    const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue({
      mode: 'tauri-desktop-distributed',
      tunnels: true,
      localWorker: true,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: false,
      sshInteractiveAuth: true,
      seeThroughWindow: false,
    })
    const statusState = { get: localStatus }
    const statusSpy = vi.spyOn(platformBridgeModule.platformBridge, 'localWorkerStatus').mockImplementation(() => statusState.get())
    const getStatusSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getLocalWorkerStatus').mockImplementation(async () => untrack(statusState.get))
    const setEnabledSpy = vi.spyOn(platformBridgeModule.platformBridge, 'setLocalWorkerEnabled').mockImplementation(async () => {
      const next: platformBridgeModule.LocalWorkerStatus = {
        enabled: true,
        state: 'starting',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      }
      setLocalStatus(next)
      return next
    })
    const scopeSpy = vi.spyOn(workerTrustScopeModule, 'currentWorkerTrustScope').mockReturnValue(scope)

    try {
      render(() => (
        <SshHostDialog
          gatewayWorkers={gateways()}
          workers={[]}
          workersLoaded={true}
          onClose={vi.fn()}
        />
      ))

      fireEvent.click(await screen.findByTestId('worker-setup-enable-local'))
      await waitFor(() => expect(setEnabledSpy).toHaveBeenCalledExactlyOnceWith(scope, true))

      // Another gateway connects while the local Worker is still starting: stay
      // on the setup view and offer an explicit escape hatch.
      setGateways([
        { id: 'gw-remote', name: 'VPC Bastion' },
      ])
      expect(await screen.findByTestId('worker-setup-competing-gateway')).toHaveTextContent('VPC Bastion came online')
      expect(screen.queryByTestId('ssh-host-target-input')).not.toBeInTheDocument()

      fireEvent.click(screen.getByTestId('worker-setup-use-competing-gateway'))
      expect(await screen.findByTestId('ssh-host-target-input')).toBeInTheDocument()
      expect(mockDiscover).toHaveBeenCalledWith('gw-remote', expect.objectContaining({
        signal: expect.any(AbortSignal),
      }))
    }
    finally {
      capsSpy.mockRestore()
      statusSpy.mockRestore()
      getStatusSpy.mockRestore()
      setEnabledSpy.mockRestore()
      scopeSpy.mockRestore()
    }
  })

  it('warns without silently switching gateways when the selected gateway goes offline mid-draft', async () => {
    const [gateways, setGateways] = createSignal<SshGatewayWorker[]>(TWO_GATEWAYS)

    render(() => (
      <SshHostDialog
        gatewayWorkers={gateways()}
        workers={[
          create(WorkerSchema, { id: 'gw-1', online: true }),
          create(WorkerSchema, { id: 'gw-2', online: true }),
        ]}
        workersLoaded={true}
        onClose={vi.fn()}
      />
    ))

    await waitFor(() => expect(mockDiscover).toHaveBeenCalledExactlyOnceWith('gw-1', expect.objectContaining({
      signal: expect.any(AbortSignal),
    })))
    const targetInput = screen.getByTestId('ssh-host-target-input') as HTMLInputElement
    fireEvent.input(targetInput, {
      target: { value: 'draft-host' },
    })

    // Selected gateway drops offline while gw-2 remains online.
    setGateways([TWO_GATEWAYS[1]!])

    expect(await screen.findByTestId('ssh-gateway-lost-warning')).toHaveTextContent('Work MacBook went offline. Select another gateway Worker below to continue.')
    expect(targetInput.value).toBe('draft-host')
    // Must not silently switch to gw-2 or discover gw-2's ~/.ssh/config.
    expect(mockDiscover).toHaveBeenCalledOnce()
    expect(screen.getByTestId('ssh-host-save-connect')).toBeDisabled()

    // Picking gw-2 explicitly clears the warning and discovers gw-2.
    fireEvent.click(screen.getByTestId('ssh-gateway-picker-trigger'))
    fireEvent.click(screen.getByTestId('ssh-gateway-option-gw-2'))
    await waitFor(() => {
      expect(screen.queryByTestId('ssh-gateway-lost-warning')).not.toBeInTheDocument()
      expect(mockDiscover).toHaveBeenCalledWith('gw-2', expect.objectContaining({
        signal: expect.any(AbortSignal),
      }))
    })
  })

  it('keeps the gateway-offline error visible when the last gateway drops mid-connect', async () => {
    const [gateways, setGateways] = createSignal<SshGatewayWorker[]>(SINGLE_GATEWAY)
    const connectingHost = makeHost({
      id: 'ssh-drop-last',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connectingHost, 'rk-drop'))

    render(() => (
      <SshHostDialog
        gatewayWorkers={gateways()}
        workers={[
          create(WorkerSchema, { id: 'gw-1', online: true }),
        ]}
        workersLoaded={true}
        onClose={vi.fn()}
      />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    await flush()

    // Last gateway goes offline mid-connect: dialog switches to zero-gateway
    // setup view AND preserves the gateway_offline error banner.
    sshHostsStore.removeGateway('gw-1')
    setGateways([])

    expect(await screen.findByTestId('ssh-host-unavailable')).toBeInTheDocument()
    expect(await screen.findByTestId('ssh-host-form-error')).toHaveTextContent('Gateway Worker went offline while connecting.')
  })

  it('wraps form fields and zero-gateway content in a scrollable section with a pinned footer', () => {
    const withGateway = render(() => (
      <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />
    ))

    fireEvent.click(screen.getByTestId('ssh-host-advanced-toggle'))
    const dialog = screen.getByTestId('ssh-host-dialog')
    const form = dialog.querySelector('form')!
    const section = form.querySelector(':scope > section')
    const footer = form.querySelector(':scope > footer')

    expect(section).not.toBeNull()
    expect(footer).not.toBeNull()
    expect(section!.contains(screen.getByTestId('ssh-host-advanced-panel'))).toBe(true)
    expect(section!.contains(screen.getByTestId('ssh-host-forward-agent'))).toBe(true)
    expect(footer!.contains(screen.getByTestId('ssh-host-save-connect'))).toBe(true)
    withGateway.unmount()

    render(() => (
      <SshHostDialog gatewayWorkers={[]} workers={[]} workersLoaded={true} onClose={vi.fn()} />
    ))
    const emptyDialog = screen.getByTestId('ssh-host-dialog')
    const emptySection = emptyDialog.querySelector('section')
    const emptyFooter = emptyDialog.querySelector('footer')
    expect(emptySection).not.toBeNull()
    expect(emptyFooter).not.toBeNull()
    expect(emptySection!.contains(screen.getByTestId('ssh-host-unavailable'))).toBe(true)
    expect(emptyFooter!.parentElement).toBe(emptySection!.parentElement)
  })

  it('keeps display name empty by default with My remote host placeholder and generates random names on refresh click', () => {
    render(() => (
      <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />
    ))

    const input = screen.getByTestId('ssh-host-display-name-input') as HTMLInputElement
    expect(input.value).toBe('')
    expect(input.placeholder).toBe('My remote host')

    const regen = screen.getByTestId('ssh-host-display-name-regenerate')
    fireEvent.click(regen)
    const first = input.value
    expect(first).toMatch(/^[A-Z][a-z]+ [A-Z][a-z]+$/)

    fireEvent.click(regen)
    expect(input.value).toMatch(/^[A-Z][a-z]+ [A-Z][a-z]+$/)
    expect(input.value).not.toBe(first)
  })

  it('labels the host-key dialog action Trust & test when opened from Test connection', async () => {
    mockTest.mockResolvedValueOnce({
      result: create(SshTestResultSchema, {
        reachable: false,
        errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
        errorMessage: 'Unknown host key',
        hostKey: create(SshHostKeyInfoSchema, {
          keyType: 'ssh-ed25519',
          fingerprint: 'SHA256:testonly',
        }),
      }),
    })

    render(() => (
      <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-test-button'))

    expect(await screen.findByTestId('ssh-host-key-dialog')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-trust')).toHaveTextContent('Trust & Test')
  })

  it('advances the progress bar monotonically across stages and holds 100% Connected briefly before closing', async () => {
    const onClose = vi.fn()
    const onConnected = vi.fn()
    const [workers, setWorkers] = createSignal([
      create(WorkerSchema, { id: 'gw-1', online: true }),
    ])
    const probing = makeHost({
      id: 'ssh-progress',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.PROBING,
      progressPercent: -1,
    })
    const uploading = makeHost({
      id: 'ssh-progress',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.UPLOADING_BINARY,
      stageDetail: 'Uploading LeapMux…',
      progressPercent: 50,
    })
    const starting = makeHost({
      id: 'ssh-progress',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.STARTING_WORKER,
      progressPercent: -1,
    })
    const connected = makeHost({
      id: 'ssh-progress',
      target: 'gpu-box',
      workerId: 'wrk-progress',
      state: SshHostState.CONNECTED,
      generation: 1n,
      stage: SshHostStage.READY,
      progressPercent: -1,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', probing, 'rk-progress'))
    mockGetWorker.mockResolvedValueOnce({
      worker: create(WorkerSchema, { id: 'wrk-progress', online: false }),
    })
    const getHubWorker = vi.fn().mockResolvedValue({
      worker: { online: false },
    })

    render(() => (
      <SshHostDialog
        gatewayWorkers={SINGLE_GATEWAY}
        workers={workers()}
        getHubWorker={getHubWorker}
        onClose={onClose}
        onConnected={onConnected}
      />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))

    expect(Number((await screen.findByRole('progressbar')).getAttribute('aria-valuenow'))).toBe(18)

    sshHostsStore.upsertHost('gw-1', uploading)
    await waitFor(() => {
      expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(49)
    })

    sshHostsStore.upsertHost('gw-1', starting)
    await waitFor(() => {
      expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(76)
    })

    sshHostsStore.upsertHost('gw-1', connected)
    await waitFor(() => {
      expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Waiting for remote Worker to come online…')
      expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(92)
    })

    setWorkers([
      create(WorkerSchema, { id: 'gw-1', online: true }),
      create(WorkerSchema, { id: 'wrk-progress', online: true }),
    ])

    await waitFor(() => {
      expect(onConnected).toHaveBeenCalledExactlyOnceWith({ gatewayWorkerId: 'gw-1', host: connected }, 'wrk-progress')
      expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Connected')
      expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(100)
    })
    // Still open briefly at 100% before auto-closing.
    expect(onClose).not.toHaveBeenCalled()

    await waitFor(() => {
      expect(onClose).toHaveBeenCalledOnce()
    })
  })

  it('clamps binary transfer percentages and never moves the progress bar backward on stale stage updates', async () => {
    const probing = makeHost({
      id: 'ssh-clamp',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.PROBING,
      progressPercent: -1,
    })
    const downloadingIndeterminate = makeHost({
      id: 'ssh-clamp',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.DOWNLOADING_BINARY,
      progressPercent: 0,
    })
    const downloading80 = makeHost({
      id: 'ssh-clamp',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.DOWNLOADING_BINARY,
      progressPercent: 80,
    })
    const staleChecking = makeHost({
      id: 'ssh-clamp',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.CHECKING_BINARY,
      progressPercent: -1,
    })
    const uploadingOverflow = makeHost({
      id: 'ssh-clamp',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.UPLOADING_BINARY,
      progressPercent: 150,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', probing, 'rk-clamp'))

    render(() => (
      <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))

    expect(Number((await screen.findByRole('progressbar')).getAttribute('aria-valuenow'))).toBe(18)

    // DOWNLOADING_BINARY with 0% falls back to 40%.
    sshHostsStore.upsertHost('gw-1', downloadingIndeterminate)
    await waitFor(() => {
      expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(40)
    })

    // 80% transfer maps to 30 + round(0.8 * 38) = 60%.
    sshHostsStore.upsertHost('gw-1', downloading80)
    await waitFor(() => {
      expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(60)
    })

    // A stale earlier stage (CHECKING_BINARY -> 28%) must not move the bar backward.
    sshHostsStore.upsertHost('gw-1', staleChecking)
    await waitFor(() => {
      expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Checking remote LeapMux binary…')
    })
    expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(60)

    // Overflowing raw percent (>100) clamps to the 68% ceiling of the transfer range.
    sshHostsStore.upsertHost('gw-1', uploadingOverflow)
    await waitFor(() => {
      expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(68)
    })
  })

  it('resets progress after a connect error so a retry starts cleanly from PROBING', async () => {
    const onClose = vi.fn()
    const starting = makeHost({
      id: 'ssh-retry',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 1n,
      stage: SshHostStage.STARTING_WORKER,
      progressPercent: -1,
    })
    const failed = makeHost({
      id: 'ssh-retry',
      target: 'gpu-box',
      state: SshHostState.ERROR,
      generation: 1n,
      errorCode: SshErrorCode.TIMEOUT,
      errorMessage: 'Connection timed out',
    })
    const retryProbing = makeHost({
      id: 'ssh-retry',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      generation: 2n,
      stage: SshHostStage.PROBING,
      progressPercent: -1,
    })
    mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', starting, 'rk-retry-1'))
    mockUpdate.mockImplementationOnce(async () => commitConnect('gw-1', retryProbing, 'rk-retry-2'))

    render(() => (
      <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={onClose} />
    ))

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))

    expect(Number((await screen.findByRole('progressbar')).getAttribute('aria-valuenow'))).toBe(76)

    sshHostsStore.upsertHost('gw-1', failed)
    await waitFor(() => {
      expect(screen.queryByTestId('ssh-host-progress')).toBeNull()
      expect(screen.getByTestId('ssh-host-form-error')).toHaveTextContent('Connection timed out')
    })
    expect(onClose).not.toHaveBeenCalled()

    // Retrying starts from PROBING (18%), not the prior 76% high-water mark.
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
    expect(Number((await screen.findByRole('progressbar')).getAttribute('aria-valuenow'))).toBe(18)
  })

  it('calls onClose only once when closed manually during the 100% Connected hold', async () => {
    vi.useFakeTimers()
    try {
      const onClose = vi.fn()
      const onConnected = vi.fn()
      const connected = makeHost({
        id: 'ssh-close-early',
        target: 'gpu-box',
        workerId: 'wrk-close-early',
        state: SshHostState.CONNECTED,
        generation: 1n,
        stage: SshHostStage.READY,
        progressPercent: -1,
      })
      mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connected, 'rk-close-early'))
      mockGetWorker.mockResolvedValueOnce({
        worker: create(WorkerSchema, { id: 'wrk-close-early', online: true }),
      })

      render(() => (
        <SshHostDialog
          gatewayWorkers={SINGLE_GATEWAY}
          workers={[
            create(WorkerSchema, { id: 'gw-1', online: true }),
            create(WorkerSchema, { id: 'wrk-close-early', online: true }),
          ]}
          onClose={onClose}
          onConnected={onConnected}
        />
      ))

      fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
        target: { value: 'gpu-box' },
      })
      fireEvent.click(screen.getByTestId('ssh-host-save-connect'))

      await vi.waitFor(() => {
        expect(onConnected).toHaveBeenCalledOnce()
        expect(screen.getByTestId('ssh-host-progress-stage')).toHaveTextContent('Connected')
        expect(Number(screen.getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(100)
      })
      expect(onClose).not.toHaveBeenCalled()

      // Closing manually cancels the pending auto-close timer.
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
      expect(onClose).toHaveBeenCalledOnce()

      await vi.advanceTimersByTimeAsync(1000)
      expect(onClose).toHaveBeenCalledOnce()
    }
    finally {
      vi.useRealTimers()
    }
  })

  describe('interactive SSH auth, parked Test adoption, and diagnostics', () => {
    const LOCAL_SOLO_CAPS: platformBridgeModule.PlatformCapabilities = {
      mode: 'tauri-desktop-solo',
      tunnels: true,
      localWorker: false,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: true,
      sshInteractiveAuth: true,
      seeThroughWindow: false,
    }

    const LOCAL_SOLO_WORKERS = [
      create(WorkerSchema, { id: 'gw-1', online: true, autoRegistered: true }),
      create(WorkerSchema, { id: 'gw-2', online: true, autoRegistered: false }),
    ]

    function defaultDiagnostics(
      overrides: Partial<platformBridgeModule.SshAuthDiagnostics> = {},
    ): platformBridgeModule.SshAuthSettingsState {
      return {
        settings: {
          interactiveAuthEnabled: true,
          idleTimeout: '4h',
          maxLifetime: '12h',
          lockOnSleepOrScreenLock: false,
        },
        diagnostics: {
          sshAvailable: true,
          sshVersion: 'OpenSSH_9.9p1',
          interactiveSupported: true,
          agentSource: 'login_shell',
          agentDetail: '/tmp/agent.sock',
          keyringAvailable: true,
          keyringLabel: 'macOS Keychain',
          keyringUnavailableReason: '',
          unlockedKeyCount: 0,
          sessionPasswordCount: 0,
          ...overrides,
        },
      }
    }

    it('toggles nonInteractiveOnly and auto-expands advanced options in edit mode', async () => {
      mockCreate.mockResolvedValueOnce(makeHost({ id: 'ssh-batch', nonInteractiveOnly: true }))
      const onClose = vi.fn()
      const first = render(() => (
        <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} onClose={onClose} />
      ))

      fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
        target: { value: 'batch-box' },
      })
      fireEvent.click(screen.getByTestId('ssh-host-advanced-toggle'))
      fireEvent.click(screen.getByTestId('ssh-host-non-interactive'))
      fireEvent.click(screen.getByTestId('ssh-host-save'))

      await waitFor(() => {
        expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({
          config: expect.objectContaining({
            target: 'batch-box',
            nonInteractiveOnly: true,
          }),
        }))
      })
      first.unmount()

      const existing: ManagedSshHost = {
        gatewayWorkerId: 'gw-1',
        host: makeHost({ id: 'ssh-batch', target: 'batch-box', nonInteractiveOnly: true }),
      }
      render(() => (
        <SshHostDialog existingHost={existing} gatewayWorkers={SINGLE_GATEWAY} onClose={vi.fn()} />
      ))

      expect(screen.getByTestId('ssh-host-advanced-panel')).toBeInTheDocument()
      expect((screen.getByTestId('ssh-host-non-interactive') as HTMLInputElement).checked).toBe(true)
    })

    it('adopts a parked Test session on create-mode Save & connect without cancelling it on close', async () => {
      const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_SOLO_CAPS)
      const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(defaultDiagnostics())
      const cancelSpy = vi.spyOn(platformBridgeModule.platformBridge, 'cancelSshSignIn').mockResolvedValue(undefined)
      const onClose = vi.fn()
      const connected = makeHost({
        id: 'ssh-parked-create',
        target: 'gpu-box',
        workerId: 'wrk-parked',
        state: SshHostState.CONNECTED,
        generation: 1n,
      })
      mockTest.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: true,
          remoteOs: 'linux',
          remoteArch: 'amd64',
          parkedSessionReady: true,
          parkedSessionExpiresAtMs: BigInt(Date.now() + 58_000),
        }),
        desktopAuthGrantId: 'grant-test-1',
      })
      mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', connected, 'rk-parked'))
      mockGetWorker.mockResolvedValueOnce({
        worker: create(WorkerSchema, { id: 'wrk-parked', online: true }),
      })

      try {
        render(() => (
          <SshHostDialog
            gatewayWorkers={SINGLE_GATEWAY}
            workers={[
              ...LOCAL_SOLO_WORKERS,
              create(WorkerSchema, { id: 'wrk-parked', online: true }),
            ]}
            onClose={onClose}
          />
        ))

        fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
          target: { value: 'gpu-box' },
        })
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))

        expect(await screen.findByTestId('ssh-host-parked-ready')).toHaveTextContent(/Test passed · Ready to connect \(\d+s\)/)
        expect(mockTest).toHaveBeenCalledWith(expect.objectContaining({
          gatewayWorkerId: 'gw-1',
          isLocalGateway: true,
        }))

        fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
        await waitFor(() => {
          expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({
            gatewayWorkerId: 'gw-1',
            connectNow: true,
            isLocalGateway: true,
            linkedTestGrantId: 'grant-test-1',
          }))
        })
        await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
        expect(cancelSpy).not.toHaveBeenCalled()
      }
      finally {
        capsSpy.mockRestore()
        diagSpy.mockRestore()
        cancelSpy.mockRestore()
      }
    })

    it('adopts a parked Test session on edit-mode Save & connect atomically via updateSshHost', async () => {
      const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_SOLO_CAPS)
      const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(defaultDiagnostics())
      const cancelSpy = vi.spyOn(platformBridgeModule.platformBridge, 'cancelSshSignIn').mockResolvedValue(undefined)

      const existing: ManagedSshHost = {
        gatewayWorkerId: 'gw-1',
        host: makeHost({ id: 'ssh-edit-parked', target: 'gpu-box', state: SshHostState.DISCONNECTED }),
      }
      const connecting = makeHost({
        id: 'ssh-edit-parked',
        target: 'gpu-box',
        port: 2222,
        state: SshHostState.CONNECTING,
        generation: 2n,
      })

      mockTest.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: true,
          remoteOs: 'linux',
          remoteArch: 'amd64',
          parkedSessionReady: true,
          parkedSessionExpiresAtMs: BigInt(Date.now() + 55_000),
        }),
        desktopAuthGrantId: 'grant-edit-1',
      })
      mockUpdate.mockImplementationOnce(async () => commitConnect('gw-1', connecting, 'rk-edit'))

      try {
        const first = render(() => (
          <SshHostDialog
            existingHost={existing}
            gatewayWorkers={SINGLE_GATEWAY}
            workers={LOCAL_SOLO_WORKERS}
            onClose={vi.fn()}
          />
        ))

        fireEvent.click(screen.getByTestId('ssh-host-advanced-toggle'))
        fireEvent.input(screen.getByTestId('ssh-host-port-input'), {
          target: { value: '2222' },
        })
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))
        expect(await screen.findByTestId('ssh-host-parked-ready')).toBeInTheDocument()

        fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
        await waitFor(() => {
          expect(mockUpdate).toHaveBeenCalledWith(expect.objectContaining({
            gatewayWorkerId: 'gw-1',
            id: 'ssh-edit-parked',
            connectNow: true,
            isLocalGateway: true,
            linkedTestGrantId: 'grant-edit-1',
          }))
        })
        expect(mockConnect).not.toHaveBeenCalled()
        expect(cancelSpy).not.toHaveBeenCalled()
        first.unmount()

        // When atomic updateSshHost fails, error renders and no separate connectSshHost runs;
        // parked grant ownership was handed off to updateSshHost so dialog close does not double-cancel it.
        mockTest.mockResolvedValueOnce({
          result: create(SshTestResultSchema, {
            reachable: true,
            remoteOs: 'linux',
            remoteArch: 'amd64',
            parkedSessionReady: true,
            parkedSessionExpiresAtMs: BigInt(Date.now() + 55_000),
          }),
          desktopAuthGrantId: 'grant-edit-fail',
        })
        mockUpdate.mockRejectedValueOnce(new Error('save failed'))
        mockConnect.mockClear()

        render(() => (
          <SshHostDialog
            existingHost={existing}
            gatewayWorkers={SINGLE_GATEWAY}
            workers={LOCAL_SOLO_WORKERS}
            onClose={vi.fn()}
          />
        ))
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))
        expect(await screen.findByTestId('ssh-host-parked-ready')).toBeInTheDocument()

        fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
        expect(await screen.findByTestId('ssh-host-form-error')).toHaveTextContent('save failed')
        expect(mockUpdate).toHaveBeenLastCalledWith(expect.objectContaining({
          gatewayWorkerId: 'gw-1',
          id: 'ssh-edit-parked',
          connectNow: true,
          isLocalGateway: true,
          linkedTestGrantId: 'grant-edit-fail',
        }))
        expect(screen.queryByTestId('ssh-host-parked-ready')).not.toBeInTheDocument()
        expect(mockConnect).not.toHaveBeenCalled()
      }
      finally {
        capsSpy.mockRestore()
        diagSpy.mockRestore()
        cancelSpy.mockRestore()
      }
    })

    it('reconnects atomically via updateSshHost on edit-mode Save when an active local host changes connection fields and cancels parked test when saving without reconnect', async () => {
      const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_SOLO_CAPS)
      const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(defaultDiagnostics())
      const cancelSpy = vi.spyOn(platformBridgeModule.platformBridge, 'cancelSshSignIn').mockResolvedValue(undefined)

      const activeHost = makeHost({
        id: 'ssh-active-save',
        target: 'gpu-box',
        state: SshHostState.CONNECTED,
        generation: 2n,
      })
      sshHostsStore.setGatewayHosts('gw-1', [activeHost])
      const reconnecting = makeHost({
        id: 'ssh-active-save',
        target: 'gpu-box',
        nonInteractiveOnly: true,
        state: SshHostState.CONNECTING,
        generation: 3n,
      })
      mockUpdate.mockResolvedValueOnce(reconnecting)

      try {
        const onSaved = vi.fn()
        const onClose = vi.fn()
        const first = render(() => (
          <SshHostDialog
            existingHost={{ gatewayWorkerId: 'gw-1', host: activeHost }}
            gatewayWorkers={SINGLE_GATEWAY}
            workers={LOCAL_SOLO_WORKERS}
            onSaved={onSaved}
            onClose={onClose}
          />
        ))

        // Toggle nonInteractiveOnly (one of the 11 connection fields) and click plain Save.
        fireEvent.click(screen.getByTestId('ssh-host-advanced-toggle'))
        fireEvent.click(screen.getByTestId('ssh-host-non-interactive'))
        fireEvent.click(screen.getByTestId('ssh-host-save'))

        await waitFor(() => {
          expect(mockUpdate).toHaveBeenCalledWith(expect.objectContaining({
            id: 'ssh-active-save',
            connectNow: true,
            isLocalGateway: true,
          }))
          expect(mockConnect).not.toHaveBeenCalled()
          expect(onSaved).toHaveBeenCalledWith({ gatewayWorkerId: 'gw-1', host: reconnecting })
          expect(onClose).toHaveBeenCalledOnce()
        })
        first.unmount()

        // Display-name-only edit on active host does NOT reconnect and cancels any held parked test.
        mockUpdate.mockClear()
        mockConnect.mockClear()
        mockTest.mockResolvedValueOnce({
          result: create(SshTestResultSchema, {
            reachable: true,
            remoteOs: 'linux',
            remoteArch: 'amd64',
            parkedSessionReady: true,
            parkedSessionExpiresAtMs: BigInt(Date.now() + 55_000),
          }),
          desktopAuthGrantId: 'grant-unused-save',
        })
        mockUpdate.mockResolvedValueOnce(makeHost({
          id: 'ssh-active-save',
          target: 'gpu-box',
          displayName: 'Renamed',
          state: SshHostState.CONNECTED,
        }))

        render(() => (
          <SshHostDialog
            existingHost={{ gatewayWorkerId: 'gw-1', host: activeHost }}
            gatewayWorkers={SINGLE_GATEWAY}
            workers={LOCAL_SOLO_WORKERS}
            onClose={vi.fn()}
          />
        ))

        fireEvent.click(screen.getByTestId('ssh-host-test-button'))
        expect(await screen.findByTestId('ssh-host-parked-ready')).toBeInTheDocument()

        // Editing displayName preserves the parked badge until Save without reconnect cancels it.
        fireEvent.input(screen.getByTestId('ssh-host-display-name-input'), {
          target: { value: 'Renamed' },
        })
        expect(screen.getByTestId('ssh-host-parked-ready')).toBeInTheDocument()

        fireEvent.click(screen.getByTestId('ssh-host-save'))
        await waitFor(() => {
          expect(cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-unused-save', true)
          expect(mockUpdate).toHaveBeenCalledOnce()
          expect(mockUpdate).toHaveBeenCalledWith(expect.objectContaining({
            id: 'ssh-active-save',
            connectNow: false,
            isLocalGateway: true,
          }))
          expect(mockConnect).not.toHaveBeenCalled()
        })
      }
      finally {
        capsSpy.mockRestore()
        diagSpy.mockRestore()
        cancelSpy.mockRestore()
      }
    })

    it('cancels late-resolving or superseded Test grants and held parked sessions on edit, gateway switch, close, and unmount', async () => {
      const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_SOLO_CAPS)
      const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(defaultDiagnostics())
      const cancelSpy = vi.spyOn(platformBridgeModule.platformBridge, 'cancelSshSignIn').mockResolvedValue(undefined)

      try {
        // 1. Verify parked-grant cancellation across three triggers:
        // - Re-running Test cancels the prior parked grant.
        // - Editing a connection field cancels the parked grant.
        // - Switching the gateway cancels the parked grant.
        mockTest
          .mockResolvedValueOnce({
            result: create(SshTestResultSchema, {
              reachable: true,
              parkedSessionReady: true,
              parkedSessionExpiresAtMs: BigInt(Date.now() + 55_000),
            }),
            desktopAuthGrantId: 'grant-first',
          })
          .mockResolvedValueOnce({
            result: create(SshTestResultSchema, {
              reachable: true,
              parkedSessionReady: true,
              parkedSessionExpiresAtMs: BigInt(Date.now() + 55_000),
            }),
            desktopAuthGrantId: 'grant-second',
          })
          .mockResolvedValueOnce({
            result: create(SshTestResultSchema, {
              reachable: true,
              parkedSessionReady: true,
              parkedSessionExpiresAtMs: BigInt(Date.now() + 55_000),
            }),
            desktopAuthGrantId: 'grant-third',
          })

        const first = render(() => (
          <SshHostDialog
            gatewayWorkers={TWO_GATEWAYS}
            workers={LOCAL_SOLO_WORKERS}
            onClose={vi.fn()}
          />
        ))

        fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
          target: { value: 'gpu-box' },
        })
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))
        expect(await screen.findByTestId('ssh-host-parked-ready')).toBeInTheDocument()

        // Re-test cancels grant-first before running grant-second.
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))
        await waitFor(() => expect(cancelSpy).toHaveBeenCalledWith('grant-first', true))

        // Editing a connection field cancels grant-second immediately.
        fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
          target: { value: 'gpu-box-2' },
        })
        expect(cancelSpy).toHaveBeenCalledWith('grant-second', true)
        expect(screen.queryByTestId('ssh-host-parked-ready')).not.toBeInTheDocument()

        // Switching gateways cancels grant-third immediately.
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))
        expect(await screen.findByTestId('ssh-host-parked-ready')).toBeInTheDocument()
        fireEvent.click(screen.getByTestId('ssh-gateway-picker-trigger'))
        fireEvent.click(screen.getByTestId('ssh-gateway-option-gw-2'))
        expect(cancelSpy).toHaveBeenCalledWith('grant-third', true)
        first.unmount()

        // 2. Late-resolving runTest after dialog close cancels its parked grant, and unmount cancels held grant.
        cancelSpy.mockClear()
        const lateTest = deferred<{ result: ReturnType<typeof create<typeof SshTestResultSchema>>, desktopAuthGrantId?: string }>()
        mockTest.mockReturnValueOnce(lateTest.promise)
        const onClose = vi.fn()
        const second = render(() => (
          <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} workers={LOCAL_SOLO_WORKERS} onClose={onClose} />
        ))

        fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
          target: { value: 'gpu-box' },
        })
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))
        fireEvent.click(screen.getByTestId('ssh-host-cancel'))
        expect(onClose).toHaveBeenCalledOnce()

        lateTest.resolve({
          result: create(SshTestResultSchema, {
            reachable: true,
            parkedSessionReady: true,
            parkedSessionExpiresAtMs: BigInt(Date.now() + 55_000),
          }),
          desktopAuthGrantId: 'grant-late',
        })
        await flush()
        expect(cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-late', true)
        second.unmount()

        // 3. Unmount while holding a parked grant cancels it in onCleanup.
        cancelSpy.mockClear()
        mockTest.mockResolvedValueOnce({
          result: create(SshTestResultSchema, {
            reachable: true,
            parkedSessionReady: true,
            parkedSessionExpiresAtMs: BigInt(Date.now() + 55_000),
          }),
          desktopAuthGrantId: 'grant-unmount',
        })
        const third = render(() => (
          <SshHostDialog gatewayWorkers={SINGLE_GATEWAY} workers={LOCAL_SOLO_WORKERS} onClose={vi.fn()} />
        ))
        fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
          target: { value: 'gpu-box' },
        })
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))
        expect(await screen.findByTestId('ssh-host-parked-ready')).toBeInTheDocument()

        third.unmount()
        expect(cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-unmount', true)
      }
      finally {
        capsSpy.mockRestore()
        diagSpy.mockRestore()
        cancelSpy.mockRestore()
      }
    })

    it('passes isLocalGateway into connectSshHost from handleTrustHostKey', async () => {
      const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_SOLO_CAPS)
      const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(defaultDiagnostics())
      const unknownHost = makeHost({
        id: 'ssh-trust-local',
        target: 'gpu-box',
        state: SshHostState.ERROR,
        generation: 1n,
        errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
        keyType: 'ssh-ed25519',
        fingerprint: 'SHA256:localpin',
      })
      const connectingHost = makeHost({
        id: 'ssh-trust-local',
        target: 'gpu-box',
        state: SshHostState.CONNECTING,
        generation: 2n,
      })
      mockCreate.mockImplementationOnce(async () => commitConnect('gw-1', unknownHost))
      mockConnect.mockImplementationOnce(async () => commitConnect('gw-1', connectingHost, 'rk-trust-local'))

      try {
        render(() => (
          <SshHostDialog
            gatewayWorkers={SINGLE_GATEWAY}
            workers={LOCAL_SOLO_WORKERS}
            onClose={vi.fn()}
          />
        ))

        fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
          target: { value: 'gpu-box' },
        })
        fireEvent.click(screen.getByTestId('ssh-host-save-connect'))
        expect(await screen.findByTestId('ssh-host-key-dialog')).toBeInTheDocument()

        fireEvent.click(screen.getByTestId('ssh-host-key-trust'))
        await waitFor(() => {
          expect(mockConnect).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
            gatewayWorkerId: 'gw-1',
            id: 'ssh-trust-local',
            isLocalGateway: true,
            trustHostKey: true,
            expectedHostKeyFingerprint: 'SHA256:localpin',
          }))
        })
      }
      finally {
        capsSpy.mockRestore()
        diagSpy.mockRestore()
      }
    })

    it('shows OpenSSH < 8.5 warning alert and guided IdentityAgent snippet with Open ~/.ssh/config on auth failure', async () => {
      const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_SOLO_CAPS)
      const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(defaultDiagnostics({
        sshAvailable: true,
        sshVersion: 'OpenSSH_8.4p1',
        interactiveSupported: false,
        agentSource: 'none',
        agentDetail: '',
      }))
      const openConfigSpy = vi.spyOn(platformBridgeModule.platformBridge, 'openSshConfig').mockResolvedValue(undefined)
      mockTest.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: false,
          errorCode: SshErrorCode.AUTH_FAILED,
          errorMessage: 'Permission denied (publickey).',
        }),
      })

      try {
        render(() => (
          <SshHostDialog
            gatewayWorkers={SINGLE_GATEWAY}
            workers={LOCAL_SOLO_WORKERS}
            onClose={vi.fn()}
          />
        ))

        expect(await screen.findByTestId('ssh-openssh-unsupported-warning')).toHaveTextContent(/OpenSSH_8\.4p1.*OpenSSH 8\.5/)

        fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
          target: { value: 'prod-api' },
        })
        fireEvent.click(screen.getByTestId('ssh-host-test-button'))

        expect(await screen.findByTestId('ssh-host-agent-hint')).toBeInTheDocument()
        expect(screen.getByTestId('ssh-host-agent-hint-code')).toHaveTextContent('Host prod-api')
        expect(screen.getByTestId('ssh-host-agent-hint-code')).toHaveTextContent('IdentityAgent ~/.1password/agent.sock')

        fireEvent.click(screen.getByTestId('ssh-host-open-config'))
        await waitFor(() => expect(openConfigSpy).toHaveBeenCalledOnce())
      }
      finally {
        capsSpy.mockRestore()
        diagSpy.mockRestore()
        openConfigSpy.mockRestore()
      }
    })

    it('formats valid Host patterns in IdentityAgent snippet for bare IPv6 targets and portless ssh:// URLs', async () => {
      const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_SOLO_CAPS)
      const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(defaultDiagnostics({
        sshAvailable: true,
        sshVersion: 'OpenSSH_9.9p1',
        interactiveSupported: true,
        agentSource: 'none',
        agentDetail: '',
      }))
      mockTest
        .mockResolvedValueOnce({
          result: create(SshTestResultSchema, {
            reachable: false,
            errorCode: SshErrorCode.AUTH_FAILED,
            errorMessage: 'Permission denied (publickey).',
          }),
        })
        .mockResolvedValueOnce({
          result: create(SshTestResultSchema, {
            reachable: false,
            errorCode: SshErrorCode.AUTH_FAILED,
            errorMessage: 'Permission denied (publickey).',
          }),
        })

      try {
        render(() => (
          <SshHostDialog
            gatewayWorkers={SINGLE_GATEWAY}
            workers={LOCAL_SOLO_WORKERS}
            onClose={vi.fn()}
          />
        ))

        const targetInput = screen.getByTestId('ssh-host-target-input')
        const testBtn = screen.getByTestId('ssh-host-test-button')

        // Bare IPv6 literal must keep the full address instead of truncating at the first colon.
        fireEvent.input(targetInput, {
          target: { value: '2001:db8::1' },
        })
        fireEvent.click(testBtn)
        expect((await screen.findByTestId('ssh-host-agent-hint-code')).textContent).toBe(
          'Host 2001:db8::1\n  IdentityAgent ~/.1password/agent.sock',
        )

        // Portless ssh:// URL with trailing slash must strip the slash.
        fireEvent.input(targetInput, {
          target: { value: 'ssh://alice@prod.example/' },
        })
        fireEvent.click(testBtn)
        expect((await screen.findByTestId('ssh-host-agent-hint-code')).textContent).toBe(
          'Host prod.example\n  IdentityAgent ~/.1password/agent.sock',
        )
      }
      finally {
        capsSpy.mockRestore()
        diagSpy.mockRestore()
      }
    })
  })
})
