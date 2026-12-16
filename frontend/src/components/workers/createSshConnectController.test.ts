/// <reference types="vitest/globals" />
import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { InternalConnectRetryRequest, InternalConnectRunner } from '~/lib/sshKeyLifecycle'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as platformBridgeModule from '~/api/platformBridge'
import {
  SshErrorCode,
  SshHostConfigSchema,
  SshHostKeyInfoSchema,
  SshHostSchema,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { deferred } from '~/test-support/async'
import { createSshConnectController } from './createSshConnectController'

const mockConnectSshHost = vi.fn()
const mockGetWorker = vi.fn()
const mockRevokeKey = vi.fn()
const unavailableConnectRunner: InternalConnectRunner = () =>
  Promise.reject(new Error('SSH reconnect handler is unavailable.'))
const mockRetryConnect = vi.fn<InternalConnectRunner>()

vi.mock('~/api/sshHosts', () => ({
  connectSshHost: (...args: unknown[]) => mockConnectSshHost(...args),
}))

vi.mock('~/api/clients', () => ({
  workerClient: {
    getWorker: (...args: unknown[]) => mockGetWorker(...args),
    revokeRegistrationKey: (...args: unknown[]) => mockRevokeKey(...args),
    createRegistrationKey: vi.fn(async () => ({ registrationKey: 'rk-auto' })),
    extendRegistrationKey: vi.fn(async () => ({})),
  },
}))

function makeHost(overrides: {
  id?: string
  workerId?: string
  state?: SshHostState
  generation?: bigint
  errorCode?: SshErrorCode
  errorMessage?: string
  fingerprint?: string
  knownHostsEntry?: string
} = {}): SshHost {
  return create(SshHostSchema, {
    id: overrides.id ?? 'host-1',
    workerId: overrides.workerId ?? '',
    config: create(SshHostConfigSchema, {
      target: 'devbox',
      displayName: 'Dev Box',
    }),
    status: create(SshHostStatusSchema, {
      state: overrides.state ?? SshHostState.DISCONNECTED,
      generation: overrides.generation ?? 1n,
      errorCode: overrides.errorCode ?? SshErrorCode.UNSPECIFIED,
      errorMessage: overrides.errorMessage ?? '',
      hostKey: create(SshHostKeyInfoSchema, {
        keyType: 'ssh-ed25519',
        fingerprint: overrides.fingerprint ?? '',
        knownHostsEntry: overrides.knownHostsEntry ?? '',
      }),
    }),
  })
}

function managed(host: SshHost, gatewayWorkerId = 'gw-1'): ManagedSshHost {
  return { gatewayWorkerId, host }
}

/** Mirrors real `connectSshHost` commit into `sshHostsStore` and `sshKeyLifecycle`. */
function commitHost(
  gatewayWorkerId: string,
  host: SshHost,
  registrationKey?: string,
  opts?: Parameters<typeof sshKeyLifecycle.trackAttempt>[4],
): SshHost {
  const lease = registrationKey
    ? { registrationKey, expiresAt: Date.now() + 300_000 }
    : undefined
  const handle = sshKeyLifecycle.trackAttempt(gatewayWorkerId, host.id, lease, req => mockRetryConnect(req), opts)
  sshHostsStore.upsertHost(gatewayWorkerId, host)
  handle.commit(host, sshHostsStore.hostById(gatewayWorkerId, host.id))
  return host
}

async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 6; i++)
    await Promise.resolve()
}

describe('createSshConnectController', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockConnectSshHost.mockReset()
    sshHostsStore.reset()
    mockRetryConnect.mockReset()
    mockRetryConnect.mockImplementation(unavailableConnectRunner)
    mockGetWorker.mockResolvedValue({
      worker: create(WorkerSchema, { id: 'wrk-1', online: true }),
    })
    mockRevokeKey.mockResolvedValue({})
  })

  afterEach(() => {
    sshHostsStore.reset()
  })

  it.each([
    'disconnect',
    'generation',
    'worker',
    'unchanged',
  ])('checks verified identity after a Hub wait with %s', async (change) => {
    const pending = deferred<{ worker: { online: boolean } }>()
    const onConnected = vi.fn()
    const host = makeHost({ state: SshHostState.CONNECTED, workerId: 'w' })
    mockGetWorker.mockResolvedValueOnce({
      worker: { online: false },
    })
    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))
    await createRoot(async (dispose) => {
      const controller = createSshConnectController({
        onConnected,
        getHubWorker: () => pending.promise,
      })
      await controller.connect(managed(host))
      await flushMicrotasks()
      expect(controller.waitingHubOnline()).toBe(true)
      sshHostsStore.setGatewayHosts('gw-1', [
        makeHost({
          state: change === 'disconnect'
            ? SshHostState.DISCONNECTED
            : SshHostState.CONNECTED,
          workerId: change === 'worker'
            ? 'other'
            : 'w',
          generation: change === 'generation'
            ? 2n
            : 1n,
        }),
      ])
      pending.resolve({
        worker: { online: true },
      })
      await flushMicrotasks()
      expect(onConnected).toHaveBeenCalledTimes(change === 'unchanged'
        ? 1
        : 0)
      dispose()
    })
  })

  it.each([
    'dispatch',
    'verification',
    'wait',
    'second rejection',
    'key',
    'successor',
    'cancel',
    'dispose',
    'reset',
  ])('resumes only the displaced sidebar attempt on rollback during %s', async (phase) => {
    const host = makeHost({ state: SshHostState.CONNECTED, workerId: 'w' })
    const entry = managed(host)
    const onConnected = vi.fn()
    const onRequestError = vi.fn()
    const lookup = deferred<unknown>()
    const first = deferred<void>()
    const cleanup = deferred<void>()
    const hub = deferred<{ worker: { online: boolean } }>()
    if (phase !== 'key')
      mockGetWorker.mockReturnValueOnce(lookup.promise)
    mockConnectSshHost.mockImplementationOnce(async (params) => {
      const handle = sshKeyLifecycle.trackAttempt('gw-1', host.id, undefined, undefined, params)
      await first.promise
      const accepted = phase === 'key'
        ? makeHost({ state: SshHostState.ERROR, errorCode: SshErrorCode.HOST_KEY_UNKNOWN })
        : host
      sshHostsStore.upsertHost('gw-1', accepted)
      handle.commit(accepted)
      return accepted
    })
    mockConnectSshHost.mockImplementation(async (params) => {
      const handle = sshKeyLifecycle.trackAttempt('gw-1', host.id, undefined, undefined, params)
      await flushMicrotasks()
      handle.rollback(sshHostsStore.hostById('gw-1', host.id))
      await cleanup.promise
      throw new Error('dispatch refused')
    })
    await createRoot(async (dispose) => {
      const controller = createSshConnectController({
        onConnected,
        onRequestError,
        observeDispatchedAttempt: true,
        canConnect: () => true,
        getHubWorker: () => hub.promise,
      })
      const pending = controller.connect(entry)
      if (!['dispatch', 'key'].includes(phase)) {
        first.resolve()
        await pending
      }
      if (phase === 'wait' || phase === 'second rejection') {
        lookup.resolve({
          worker: { online: false },
        })
        await flushMicrotasks()
        expect(controller.waitingHubOnline()).toBe(true)
      }
      const replacing = controller.reconnect(entry)
      expect(mockConnectSshHost.mock.calls[1]![0]).toMatchObject({ forceReconnect: true, isLocalGateway: false })
      first.resolve()
      lookup.resolve({
        worker: { online: true },
      })
      await pending
      await flushMicrotasks()
      if (phase === 'successor')
        commitHost('gw-1', makeHost({ state: SshHostState.CONNECTED, generation: 2n, workerId: 'next' }))
      if (phase === 'cancel')
        controller.cancelPending()
      if (phase === 'reset')
        controller.reset()
      if (phase === 'dispose')
        dispose()
      cleanup.resolve()
      await replacing
      if (phase === 'second rejection') {
        expect(controller.waitingHubOnline()).toBe(true)
        await controller.reconnect(entry)
        expect(controller.waitingHubOnline()).toBe(true)
      }
      hub.resolve({
        worker: { online: true },
      })
      await flushMicrotasks()
      expect(controller.startingHost() && phase !== 'dispose').toBeFalsy()
      expect(onRequestError).toHaveBeenCalledTimes(['cancel', 'reset', 'dispose'].includes(phase)
        ? 0
        : phase === 'second rejection'
          ? 2
          : 1)
      expect(onConnected).toHaveBeenCalledTimes([
        'dispatch',
        'verification',
        'wait',
        'second rejection',
      ].includes(phase)
        ? 1
        : 0)
      expect(Boolean(controller.keyDialogHost())).toBe(phase === 'key')
      if (phase !== 'dispose')
        dispose()
    })
  })

  it('requires confirmation after a sidebar key review, ordinary connect and force', async () => {
    const onRegistrationMissing = vi.fn()
    const entry = managed(makeHost())
    mockConnectSshHost.mockImplementation(async (params) => {
      const host = makeHost({ state: SshHostState.CONNECTED, workerId: 'w' })
      return commitHost('gw-1', host, undefined, params)
    })
    await createRoot(async (dispose) => {
      const c = createSshConnectController({
        observeDispatchedAttempt: true,
        canConnect: () => true,
        registrationRecovery: { mode: 'confirm', onMissing: onRegistrationMissing },
      })
      for (const start of [
        () => c.connect(entry),
        () => c.reconnect(entry),
        () => c.trustHostKey(entry, 'SHA256:pin'),
      ]) {
        mockGetWorker.mockRejectedValueOnce(new ConnectError('missing', Code.NotFound))
        await start()
        await flushMicrotasks()
      }
      expect(onRegistrationMissing).toHaveBeenCalledTimes(3)
      expect(mockConnectSshHost.mock.calls.map(([req]) => [req.registrationRecovery, !!req.forceReconnect, !!req.trustHostKey])).toEqual([
        ['confirm', false, false],
        ['confirm', true, false],
        ['confirm', false, true],
      ])
      dispose()
    })
    mockConnectSshHost.mockReset()
  })

  it.each(['before reply', 'during cleanup'])('reports gateway departure once for an ordinary connection %s', async (phase) => {
    const host = makeHost({ state: SshHostState.CONNECTING })
    const release = deferred<void>()
    const onConnectError = vi.fn()
    mockConnectSshHost.mockImplementationOnce(async (params) => {
      const handle = sshKeyLifecycle.trackAttempt('gw-1', host.id, undefined, undefined, params)
      if (phase === 'during cleanup')
        handle.commit(host)
      await release.promise
      if (phase === 'before reply')
        throw new Error('gateway disconnected')
      return host
    })
    const { controller, dispose } = createRoot(dispose => ({
      controller: createSshConnectController({ onConnectError }),
      dispose,
    }))
    try {
      const pending = controller.connect(managed(host))
      sshHostsStore.removeGateway('gw-1')
      release.resolve()
      await pending
      expect(onConnectError).toHaveBeenCalledExactlyOnceWith(managed(host), 'Gateway Worker went offline while connecting.')
    }
    finally {
      dispose()
    }
  })

  it('ignores stale ERROR snapshot while connectSshHost is in flight', async () => {
    const staleError = makeHost({
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      fingerprint: 'SHA256:stale',
      generation: 1n,
    })
    commitHost('gw-1', staleError)

    let resolveConnect!: (host: SshHost) => void
    mockConnectSshHost.mockReturnValue(new Promise<SshHost>((resolve) => {
      resolveConnect = resolve
    }))

    const onConnected = vi.fn()
    const onConnectError = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnected, onConnectError })
    })

    const connectPromise = controller.connect(managed(staleError))
    await flushMicrotasks()

    expect(controller.startingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-1' })
    expect(controller.connectingHost()).toBeNull()
    expect(controller.keyDialogHost()).toBeNull()
    expect(onConnectError).not.toHaveBeenCalled()

    const connecting = makeHost({ state: SshHostState.CONNECTING, generation: 2n })
    resolveConnect(commitHost('gw-1', connecting))
    await connectPromise
    expect(controller.startingHost()).toBeNull()
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-1' })

    sshHostsStore.upsertHost('gw-1', makeHost({ state: SshHostState.CONNECTED, workerId: 'wrk-1', generation: 2n }))
    await flushMicrotasks()
    expect(controller.connectingHost()).toBeNull()
    expect(onConnected).toHaveBeenCalledOnce()
    expect(onConnected.mock.calls[0]?.[1]).toBe('wrk-1')

    dispose()
  })

  it('opens key dialog on HOST_KEY_UNKNOWN and retries with pinned fingerprint on trustHostKey', async () => {
    const unknownHost = makeHost({
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      fingerprint: 'SHA256:fresh-fp',
      knownHostsEntry: '[10.0.0.42]:2222',
      generation: 1n,
    })
    const connectedHost = makeHost({
      state: SshHostState.CONNECTED,
      workerId: 'wrk-42',
      generation: 2n,
    })
    mockGetWorker.mockResolvedValue({
      worker: create(WorkerSchema, { id: 'wrk-42', online: true }),
    })
    mockConnectSshHost
      .mockImplementationOnce(async () => commitHost('gw-1', unknownHost))
      .mockImplementationOnce(async () => commitHost('gw-1', connectedHost))

    const onConnected = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnected })
    })

    await controller.connect(managed(makeHost()))
    await flushMicrotasks()
    expect(controller.keyDialogHost()?.host.status?.hostKey?.fingerprint).toBe('SHA256:fresh-fp')
    expect(controller.keyDialogHost()?.host.status?.hostKey?.knownHostsEntry).toBe('[10.0.0.42]:2222')

    await controller.trustHostKey(managed(unknownHost), 'SHA256:fresh-fp')
    await flushMicrotasks()
    expect(mockConnectSshHost).toHaveBeenLastCalledWith({
      gatewayWorkerId: 'gw-1',
      id: 'host-1',
      host: unknownHost,
      isLocalGateway: false,
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:fresh-fp',
    })
    expect(controller.keyDialogHost()).toBeNull()
    expect(controller.keyDialogBusy()).toBe(false)
    expect(onConnected).toHaveBeenCalledExactlyOnceWith(managed(connectedHost), 'wrk-42')

    dispose()
  })

  it('ignores in-flight trustHostKey settlement after root disposal', async () => {
    let resolveTrust!: (host: SshHost) => void
    mockConnectSshHost.mockReturnValue(new Promise<SshHost>((resolve) => {
      resolveTrust = resolve
    }))

    const onConnected = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnected })
    })

    const host = makeHost({
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      fingerprint: 'SHA256:fp',
    })
    const trustPromise = controller.trustHostKey(managed(host), 'SHA256:fp')
    dispose()

    resolveTrust(commitHost('gw-1', makeHost({ state: SshHostState.CONNECTED, workerId: 'wrk-9' })))
    await trustPromise
    await flushMicrotasks()
    expect(onConnected).not.toHaveBeenCalled()
  })

  it('leaves another host key attempt running when connecting a second host or unmounting', async () => {
    const hostA = makeHost({ id: 'host-a', state: SshHostState.CONNECTING, generation: 1n })
    const hostB = makeHost({ id: 'host-b', state: SshHostState.CONNECTING, generation: 1n })
    mockConnectSshHost
      .mockImplementationOnce(async () => commitHost('gw-1', hostA, 'rk-host-a'))
      .mockImplementationOnce(async () => commitHost('gw-1', hostB, 'rk-host-b'))

    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController()
    })

    await controller.connect(managed(hostA))
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-a')).toBe('connecting')

    // Connecting a second host switches UI watch without revoking host A's key.
    await controller.connect(managed(hostB))
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-b' })
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-a')).toBe('connecting')
    expect(mockRevokeKey).not.toHaveBeenCalled()

    // Unmounting stops only UI observation; both keys remain tracked.
    dispose()
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-a')).toBe('connecting')
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-b')).toBe('connecting')
    expect(mockRevokeKey).not.toHaveBeenCalled()
  })

  it('waits across dispatching, verifying, and retrying and starts Hub online wait only after verified', async () => {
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
        { registrationKey: 'rk-retry', expiresAt: Date.now() + 300_000 },
      )!
      const retryConnecting = makeHost({ id: req.id, state: SshHostState.CONNECTING, generation: 3n })
      sshHostsStore.upsertHost(req.gatewayWorkerId, retryConnecting)
      retryHandle.commit(retryConnecting, sshHostsStore.hostById(req.gatewayWorkerId, req.id))
      return retryConnecting
    })

    const host = makeHost({ id: 'host-v', state: SshHostState.CONNECTING, generation: 1n })
    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))

    const [workers, setWorkers] = createSignal([
      create(WorkerSchema, { id: 'wrk-fresh', online: false }),
    ])
    const getHubWorker = vi.fn().mockResolvedValue({
      worker: { online: false },
    })
    const onConnected = vi.fn()
    const onConnectError = vi.fn()

    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({
        workers,
        getHubWorker,
        onConnected,
        onConnectError,
      })
    })

    await controller.connect(managed(host))
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-v' })

    // Superseding trackAttempt enters 'dispatching' while controller is watching; must stay waiting.
    const supersedingHandle = sshKeyLifecycle.trackAttempt('gw-1', 'host-v', undefined, req => mockRetryConnect(req))
    await flushMicrotasks()
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-v')).toBe('dispatching')
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-v' })
    expect(controller.waitingHubOnline()).toBe(false)
    expect(getHubWorker).not.toHaveBeenCalled()
    expect(onConnectError).not.toHaveBeenCalled()
    expect(onConnected).not.toHaveBeenCalled()

    const connectingGen2 = makeHost({ id: 'host-v', state: SshHostState.CONNECTING, generation: 2n })
    sshHostsStore.upsertHost('gw-1', connectingGen2)
    supersedingHandle.commit(connectingGen2, sshHostsStore.hostById('gw-1', 'host-v'))
    await flushMicrotasks()
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-v')).toBe('connecting')

    // CONNECTED arrives for a dead Worker -> lifecycle enters 'verifying'; Hub online wait must NOT start yet.
    sshHostsStore.upsertHost('gw-1', makeHost({
      id: 'host-v',
      workerId: 'wrk-dead',
      state: SshHostState.CONNECTED,
      generation: 2n,
    }))
    await flushMicrotasks()
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-v')).toBe('verifying')
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-v' })
    expect(getHubWorker).not.toHaveBeenCalled()
    expect(onConnectError).not.toHaveBeenCalled()
    expect(onConnected).not.toHaveBeenCalled()

    // GetWorker returns Code.NotFound -> lifecycle enters 'retrying' without polling wrk-dead or failing.
    verifyDeadDeferred.reject(new ConnectError('not found', Code.NotFound))
    await flushMicrotasks()
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-v')).toBe('retrying')
    expect(mockRetryConnect).toHaveBeenCalledOnce()
    expect(mockRetryConnect).toHaveBeenCalledWith(expect.objectContaining({
      gatewayWorkerId: 'gw-1',
      id: 'host-v',
      resetStaleRegistration: true,
    }))
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-v' })
    expect(controller.waitingHubOnline()).toBe(false)
    expect(getHubWorker).not.toHaveBeenCalled()
    expect(onConnectError).not.toHaveBeenCalled()
    expect(onConnected).not.toHaveBeenCalled()

    // Retry commits generation 3n CONNECTING -> fresh CONNECTED -> verifying -> verified.
    retryGate.resolve()
    await flushMicrotasks()
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-v')).toBe('connecting')
    expect(getHubWorker).not.toHaveBeenCalled()

    sshHostsStore.upsertHost('gw-1', makeHost({
      id: 'host-v',
      workerId: 'wrk-fresh',
      state: SshHostState.CONNECTED,
      generation: 3n,
    }))
    await flushMicrotasks()
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-v')).toBe('verifying')
    expect(getHubWorker).not.toHaveBeenCalled()

    // Lifecycle verification succeeds -> Hub online wait starts for wrk-fresh (never wrk-dead).
    verifyFreshDeferred.resolve({
      worker: create(WorkerSchema, { id: 'wrk-fresh', online: false }),
    })
    await flushMicrotasks()
    expect(sshKeyLifecycle.stateOf('gw-1', 'host-v')).toEqual({ kind: 'verified', workerId: 'wrk-fresh' })
    expect(getHubWorker).toHaveBeenCalledExactlyOnceWith('wrk-fresh', expect.objectContaining({
      signal: expect.any(AbortSignal),
      timeoutMs: expect.any(Number),
    }))
    expect(controller.waitingHubOnline()).toBe(true)
    expect(onConnected).not.toHaveBeenCalled()

    // Hub worker comes online in reactive workers list -> wakes immediately and fires onConnected.
    setWorkers([
      create(WorkerSchema, { id: 'wrk-fresh', online: true }),
    ])
    await flushMicrotasks()
    expect(controller.waitingHubOnline()).toBe(false)
    expect(controller.connectingHost()).toBeNull()
    expect(onConnected).toHaveBeenCalledOnce()
    expect(onConnected.mock.calls[0]?.[1]).toBe('wrk-fresh')
    expect(onConnectError).not.toHaveBeenCalled()

    dispose()
  })

  it('surfaces lifecycle errorMessage when an internal retry dispatch rejects', async () => {
    const retryDeferred = deferred<SshHost | undefined>()
    mockRetryConnect.mockReturnValueOnce(retryDeferred.promise)

    const host = makeHost({ id: 'host-retry-err', state: SshHostState.CONNECTING, generation: 1n })
    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))

    const onConnected = vi.fn()
    const onConnectError = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnected, onConnectError })
    })

    await controller.connect(managed(host))
    sshHostsStore.upsertHost('gw-1', makeHost({
      id: 'host-retry-err',
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.REGISTRATION_REQUIRED,
      errorMessage: 'missing registration key',
      generation: 1n,
    }))
    await flushMicrotasks()

    expect(sshKeyLifecycle.stateOf('gw-1', 'host-retry-err')).toBe('retrying')
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-retry-err' })
    expect(onConnectError).not.toHaveBeenCalled()

    retryDeferred.reject(new Error('Failed to mint registration key'))
    await flushMicrotasks()

    expect(controller.connectingHost()).toBeNull()
    expect(onConnected).not.toHaveBeenCalled()
    expect(onConnectError).toHaveBeenCalledOnce()
    expect(onConnectError.mock.calls[0]?.[1]).toBe('Failed to mint registration key')

    dispose()
  })

  it('does not reset Hub online timeout or re-invoke getHubWorker on unrelated workers updates', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T00:00:00Z'))
    try {
      const host = makeHost({ id: 'host-slow', state: SshHostState.CONNECTING, generation: 1n })
      mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))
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
      const onConnected = vi.fn()
      const onConnectError = vi.fn()

      let dispose!: () => void
      const controller = createRoot((d) => {
        dispose = d
        return createSshConnectController({
          workers,
          getHubWorker,
          onConnected,
          onConnectError,
        })
      })

      await controller.connect(managed(host))
      sshHostsStore.upsertHost('gw-1', makeHost({
        id: 'host-slow',
        workerId: 'wrk-slow',
        state: SshHostState.CONNECTED,
        generation: 1n,
      }))
      await flushMicrotasks()

      expect(controller.waitingHubOnline()).toBe(true)
      expect(getHubWorker).toHaveBeenCalledTimes(1)
      expect(getHubWorker).toHaveBeenCalledWith('wrk-slow', expect.objectContaining({
        signal: expect.any(AbortSignal),
        timeoutMs: expect.any(Number),
      }))

      // Unrelated workers updates within a poll window must not re-invoke getHubWorker.
      setWorkers([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-other', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      await flushMicrotasks()
      expect(getHubWorker).toHaveBeenCalledTimes(1)

      // Periodic unrelated workers updates must not reset the 30s deadline.
      await vi.advanceTimersByTimeAsync(10_000)
      const callsAt10s = getHubWorker.mock.calls.length
      setWorkers([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-other-2', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      await flushMicrotasks()
      expect(getHubWorker).toHaveBeenCalledTimes(callsAt10s)
      expect(controller.waitingHubOnline()).toBe(true)

      await vi.advanceTimersByTimeAsync(10_000)
      const callsAt20s = getHubWorker.mock.calls.length
      setWorkers([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-other-3', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      await flushMicrotasks()
      expect(getHubWorker).toHaveBeenCalledTimes(callsAt20s)
      expect(controller.waitingHubOnline()).toBe(true)

      await vi.advanceTimersByTimeAsync(9_000)
      setWorkers([
        create(WorkerSchema, { id: 'gw-1', online: true }),
        create(WorkerSchema, { id: 'wrk-other-4', online: true }),
        create(WorkerSchema, { id: 'wrk-slow', online: false }),
      ])
      await flushMicrotasks()
      expect(controller.waitingHubOnline()).toBe(true)
      expect(onConnectError).not.toHaveBeenCalled()

      // Advancing past the original 30s deadline times out instead of resetting to 59s.
      await vi.advanceTimersByTimeAsync(1_500)
      await flushMicrotasks()

      expect(controller.waitingHubOnline()).toBe(false)
      expect(controller.connectingHost()).toBeNull()
      expect(onConnected).not.toHaveBeenCalled()
      expect(onConnectError).toHaveBeenCalledOnce()
      expect(onConnectError.mock.calls[0]?.[1]).toBe('Remote Worker did not come online on the Hub in time.')

      dispose()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('clears connectingHost and reports error when gateway goes offline mid-connect', async () => {
    const host = makeHost({ id: 'host-off', state: SshHostState.CONNECTING, generation: 1n })
    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))

    const onConnectError = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnectError })
    })

    await controller.connect(managed(host))
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-off' })

    // Gateway goes offline -> removeGateway clears lifecycle to 'idle'.
    sshHostsStore.removeGateway('gw-1')
    await flushMicrotasks()

    expect(controller.connectingHost()).toBeNull()
    expect(onConnectError).toHaveBeenCalledOnce()
    expect(onConnectError.mock.calls[0]?.[1]).toBe('Gateway Worker went offline while connecting.')

    dispose()
  })

  it.each([
    'gateway loss',
    'gateway loss during grant cleanup',
    'scope disposal',
  ] as const)('reports an acknowledged reset with unknown completion appropriately on %s', async (outcome) => {
    const host = makeHost({ state: SshHostState.CONNECTED, generation: 1n, workerId: 'old' })
    const connecting = makeHost({ state: SshHostState.CONNECTING, generation: 2n })
    const onConnected = vi.fn()
    const onConnectError = vi.fn()
    sshHostsStore.setGatewayHosts('gw-1', [host])
    const acknowledged = deferred<void>()
    const releaseGrant = deferred<void>()
    mockConnectSshHost.mockImplementationOnce(async (params) => {
      const updated = commitHost('gw-1', connecting, undefined, params)
      acknowledged.resolve()
      if (outcome === 'gateway loss during grant cleanup')
        await releaseGrant.promise
      return updated
    })
    await createRoot(async (dispose) => {
      const controller = createSshConnectController({
        observeDispatchedAttempt: true,
        canConnect: () => true,
        registrationRecovery: {
          mode: 'confirm',
          onMissing: vi.fn(),
        },
        onConnectError,
        onConnected,
      })
      try {
        const pending = controller.resetRegistration(managed(host), () => true)
        await acknowledged.promise
        if (outcome !== 'gateway loss during grant cleanup') {
          await pending
          expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: host.id })
        }
        if (outcome === 'scope disposal')
          dispose()
        sshHostsStore.removeGateway('gw-1')
        sshHostsStore.removeGateway('gw-1')
        releaseGrant.resolve()
        await pending
        await flushMicrotasks()
        expect(onConnected).not.toHaveBeenCalled()
        if (outcome !== 'scope disposal') {
          expect(controller.connectingHost()).toBeNull()
          expect(onConnectError).toHaveBeenCalledExactlyOnceWith(
            expect.objectContaining({ gatewayWorkerId: 'gw-1' }),
            expect.stringMatching(/Gateway Worker went offline.*Registration may be incomplete.*remote Worker may be stopped/),
          )
        }
        else {
          expect(onConnectError).not.toHaveBeenCalled()
        }
      }
      finally {
        dispose()
      }
    })
  })

  it.each([false, true])('reports an interrupted reset RPC once unless disposed (%s)', async (disposeBeforeReply) => {
    const host = makeHost({ state: SshHostState.CONNECTED, workerId: 'old' })
    sshHostsStore.setGatewayHosts('gw-1', [host])
    const dispatched = deferred<void>()
    const acknowledgment = deferred<SshHost>()
    const onConnectError = vi.fn()
    const onConnected = vi.fn()
    mockConnectSshHost.mockImplementationOnce(async (params) => {
      const handle = sshKeyLifecycle.trackAttempt('gw-1', host.id, undefined, undefined, params)
      handle.markResetSubmitted()
      dispatched.resolve()
      return acknowledgment.promise
    })
    await createRoot(async (dispose) => {
      const controller = createSshConnectController({
        observeDispatchedAttempt: true,
        canConnect: () => true,
        onConnectError,
        onConnected,
      })
      try {
        const pending = controller.resetRegistration(managed(host), () => true)
        await dispatched.promise
        sshHostsStore.removeGateway('gw-1')
        if (disposeBeforeReply)
          dispose()
        acknowledgment.reject(new Error('SSH reply was lost'))
        await pending

        expect(onConnected).not.toHaveBeenCalled()
        if (disposeBeforeReply) {
          expect(onConnectError).not.toHaveBeenCalled()
        }
        else {
          expect(controller.startingHost()).toBeNull()
          expect(onConnectError).toHaveBeenCalledExactlyOnceWith(
            managed(host),
            expect.stringMatching(/Gateway Worker went offline.*Registration may be incomplete.*remote Worker may be stopped/),
          )
        }
      }
      finally {
        dispose()
      }
    })
  })

  it.each([
    { lost: false, disposed: false },
    { lost: false, disposed: true },
    { lost: true, disposed: false },
    { lost: true, disposed: true },
  ])('warns once if reset loses Hub admission (gateway lost: $lost, disposed: $disposed)', async ({ lost, disposed }) => {
    vi.useFakeTimers()
    try {
      const old = makeHost({ state: SshHostState.CONNECTED, workerId: 'old' })
      const replacement = makeHost({ state: SshHostState.CONNECTED, generation: 2n, workerId: 'new' })
      const getHubWorker = vi.fn().mockResolvedValue({
        worker: { online: false },
      })
      const onConnected = vi.fn()
      const onConnectError = vi.fn()
      sshHostsStore.setGatewayHosts('gw-1', [old])
      mockConnectSshHost.mockImplementationOnce(async params => commitHost('gw-1', replacement, undefined, params))
      mockGetWorker.mockResolvedValueOnce({
        worker: { online: false },
      })
      await createRoot(async (dispose) => {
        const controller = createSshConnectController({
          observeDispatchedAttempt: true,
          canConnect: () => true,
          onConnectError,
          onConnected,
          getHubWorker,
        })
        try {
          await controller.resetRegistration(managed(old), () => true)
          await flushMicrotasks()
          expect(controller.waitingHubOnline()).toBe(true)
          if (disposed)
            dispose()
          if (lost)
            sshHostsStore.removeGateway('gw-1')
          await vi.advanceTimersByTimeAsync(30_000)

          expect(onConnected).not.toHaveBeenCalled()
          if (disposed) {
            expect(onConnectError).not.toHaveBeenCalled()
          }
          else {
            expect(controller.waitingHubOnline()).toBe(false)
            expect(onConnectError).toHaveBeenCalledExactlyOnceWith(
              managed(replacement),
              expect.stringMatching(lost
                ? /Gateway Worker went offline.*Registration may be incomplete.*remote Worker may be stopped/
                : /did not come online.*Registration may be incomplete.*remote Worker may be stopped/),
            )
          }
        }
        finally {
          dispose()
        }
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('clears connectingHost silently without reporting offline gateway when sshKeyLifecycle.resetAll runs mid-connect', async () => {
    const host = makeHost({ id: 'host-reset', state: SshHostState.CONNECTING, generation: 1n })
    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))

    const onConnectError = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnectError })
    })

    await controller.connect(managed(host))
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-reset' })

    // AuthContext sign-out or account switch resets lifecycle state mid-connect.
    sshKeyLifecycle.resetAll()
    await flushMicrotasks()

    expect(controller.connectingHost()).toBeNull()
    expect(onConnectError).not.toHaveBeenCalled()

    // Default handler also stays silent on canceled, host_removed, and disconnected.
    const host2 = makeHost({ id: 'host-silent', state: SshHostState.CONNECTING, generation: 2n })
    sshHostsStore.setGatewayHosts('gw-1', [host2])
    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host2))
    await controller.connect(managed(host2))
    sshKeyLifecycle.cancelHost('gw-1', 'host-silent')
    await flushMicrotasks()
    expect(controller.connectingHost()).toBeNull()
    expect(onConnectError).not.toHaveBeenCalled()

    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host2))
    await controller.connect(managed(host2))
    sshHostsStore.setGatewayHosts('gw-1', [])
    await flushMicrotasks()
    expect(controller.connectingHost()).toBeNull()
    expect(onConnectError).not.toHaveBeenCalled()

    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host2))
    await controller.connect(managed(host2))
    sshHostsStore.upsertHost('gw-1', makeHost({ id: 'host-silent', state: SshHostState.DISCONNECTED, generation: 2n }))
    await flushMicrotasks()
    expect(controller.connectingHost()).toBeNull()
    expect(onConnectError).not.toHaveBeenCalled()

    dispose()
  })

  it('surfaces lifecycle errorMessage when Hub GetWorker verification fails with a non-NotFound error', async () => {
    mockGetWorker.mockRejectedValueOnce(new Error('Hub verification unavailable'))
    const host = makeHost({ id: 'host-err', state: SshHostState.CONNECTING, generation: 1n })
    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))

    const onConnectError = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnectError })
    })

    await controller.connect(managed(host))
    sshHostsStore.upsertHost('gw-1', makeHost({
      id: 'host-err',
      workerId: 'wrk-err',
      state: SshHostState.CONNECTED,
      generation: 1n,
    }))
    await flushMicrotasks()

    expect(controller.connectingHost()).toBeNull()
    expect(onConnectError).toHaveBeenCalledOnce()
    expect(onConnectError.mock.calls[0]?.[1]).toBe('Hub verification unavailable')

    dispose()
  })

  it('cancels pending watch on cancelPending and clears all state on reset', async () => {
    const host = makeHost({ state: SshHostState.CONNECTING, generation: 1n })
    mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))

    const onConnected = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnected })
    })

    await controller.connect(managed(host))
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-1' })

    controller.cancelPending({ gatewayWorkerId: 'gw-1', hostId: 'host-1' })
    expect(controller.connectingHost()).toBeNull()

    sshHostsStore.upsertHost('gw-1', makeHost({ state: SshHostState.CONNECTED, workerId: 'wrk-1', generation: 1n }))
    await flushMicrotasks()
    expect(onConnected).not.toHaveBeenCalled()

    controller.openKeyDialog(managed(makeHost({ state: SshHostState.ERROR, errorCode: SshErrorCode.HOST_KEY_CHANGED })))
    expect(controller.keyDialogHost()).not.toBeNull()

    controller.reset()
    expect(controller.keyDialogHost()).toBeNull()
    expect(controller.keyDialogBusy()).toBe(false)
    expect(controller.keyDialogError()).toBeNull()
    expect(controller.connectingHost()).toBeNull()
    expect(controller.startingHost()).toBeNull()

    dispose()
  })

  it('catches rejected onConnected callback and reports it through onConnectError without unhandled rejection', async () => {
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason)
    }
    process.on('unhandledRejection', onUnhandled)
    try {
      const host = makeHost({ id: 'host-reject', state: SshHostState.CONNECTING, generation: 1n })
      mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-1', host))

      const onConnected = vi.fn().mockRejectedValueOnce(new Error('Failed to refresh dialog workers'))
      const onConnectError = vi.fn()
      let dispose!: () => void
      const controller = createRoot((d) => {
        dispose = d
        return createSshConnectController({ onConnected, onConnectError })
      })

      await controller.connect(managed(host))
      sshHostsStore.upsertHost('gw-1', makeHost({
        id: 'host-reject',
        workerId: 'wrk-1',
        state: SshHostState.CONNECTED,
        generation: 1n,
      }))
      await flushMicrotasks()
      await new Promise(resolve => setTimeout(resolve, 0))

      expect(onConnected).toHaveBeenCalledOnce()
      expect(onConnectError).toHaveBeenCalledOnce()
      expect(onConnectError.mock.calls[0]?.[1]).toBe('Failed to refresh dialog workers')
      expect(unhandled).toEqual([])
      dispose()
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })

  it('keeps startingHost and keyDialogBusy intact when a superseded connect or trustHostKey settles', async () => {
    const firstConnect = deferred<SshHost>()
    const secondConnect = deferred<SshHost>()
    const firstTrust = deferred<SshHost>()
    const secondTrust = deferred<SshHost>()
    mockConnectSshHost
      .mockReturnValueOnce(firstConnect.promise)
      .mockReturnValueOnce(secondConnect.promise)
      .mockReturnValueOnce(firstTrust.promise)
      .mockReturnValueOnce(secondTrust.promise)

    const host = makeHost({
      id: 'host-race',
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      fingerprint: 'SHA256:fp1',
    })

    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController()
    })

    const p1 = controller.connect(managed(host))
    const p2 = controller.connect(managed(host))
    firstConnect.resolve(makeHost({ id: 'host-race', state: SshHostState.CONNECTING, generation: 1n }))
    await p1
    // Superseded connect attempt 1 must NOT clear attempt 2's startingHost.
    expect(controller.startingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-race' })

    secondConnect.resolve(commitHost('gw-1', makeHost({ id: 'host-race', state: SshHostState.CONNECTING, generation: 2n })))
    await p2
    expect(controller.startingHost()).toBeNull()

    // Now race two trustHostKey calls for the same host.
    const t1 = controller.trustHostKey(managed(host), 'SHA256:fp1')
    const t2 = controller.trustHostKey(managed(host), 'SHA256:fp2')
    firstTrust.resolve(makeHost({ id: 'host-race', state: SshHostState.CONNECTING, generation: 3n }))
    await t1
    // Superseded trustHostKey 1 must NOT clear attempt 2's keyDialogBusy or startingHost.
    expect(controller.keyDialogBusy()).toBe(true)
    expect(controller.startingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-race' })

    secondTrust.resolve(commitHost('gw-1', makeHost({ id: 'host-race', state: SshHostState.CONNECTING, generation: 4n })))
    await t2
    expect(controller.keyDialogBusy()).toBe(false)
    expect(controller.startingHost()).toBeNull()

    dispose()
  })

  it('supports observe with custom onHostKeyError and onAborted callbacks', async () => {
    const onHostKeyError = vi.fn()
    const onAborted = vi.fn()
    const onConnected = vi.fn()

    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({
        workers: () => undefined,
        onHostKeyError,
        onAborted,
        onConnected,
      })
    })

    // 1. Custom onHostKeyError handles HOST_KEY_UNKNOWN without opening keyDialogHost.
    const unknownHost = makeHost({
      id: 'host-obs',
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      fingerprint: 'SHA256:custom-fp',
      generation: 1n,
    })
    commitHost('gw-1', unknownHost)
    controller.observe(managed(unknownHost))
    await flushMicrotasks()
    expect(onHostKeyError).toHaveBeenCalledExactlyOnceWith(managed(unknownHost))
    expect(controller.keyDialogHost()).toBeNull()

    // 2. Custom onAborted receives reason='gateway_offline' when gateway clears mid-connect.
    const connecting = makeHost({ id: 'host-obs', state: SshHostState.CONNECTING, generation: 2n })
    commitHost('gw-1', connecting)
    controller.observe(managed(connecting))
    expect(controller.connectingHost()).toEqual({ gatewayWorkerId: 'gw-1', hostId: 'host-obs' })

    sshHostsStore.removeGateway('gw-1')
    await flushMicrotasks()
    expect(onAborted).toHaveBeenCalledExactlyOnceWith({
      entry: managed(connecting),
      reason: 'gateway_offline',
    })
    expect(controller.connectingHost()).toBeNull()

    // 3. Custom onAborted receives reason='disconnected' when host disconnects while gateway stays online.
    onAborted.mockClear()
    const connecting2 = makeHost({ id: 'host-obs', state: SshHostState.CONNECTING, generation: 3n })
    commitHost('gw-1', connecting2)
    controller.observe(managed(connecting2))
    const disconnected2 = makeHost({ id: 'host-obs', state: SshHostState.DISCONNECTED, generation: 3n })
    sshHostsStore.upsertHost('gw-1', disconnected2)
    await flushMicrotasks()
    expect(onAborted).toHaveBeenCalledExactlyOnceWith({
      entry: managed(disconnected2),
      reason: 'disconnected',
    })

    // 4. Custom onAborted receives reason='host_removed' when host disappears from snapshot.
    onAborted.mockClear()
    const connecting3 = makeHost({ id: 'host-obs', state: SshHostState.CONNECTING, generation: 4n })
    sshHostsStore.setGatewayHosts('gw-1', [connecting3])
    commitHost('gw-1', connecting3)
    controller.observe(managed(connecting3))
    sshHostsStore.setGatewayHosts('gw-1', [])
    await flushMicrotasks()
    expect(onAborted).toHaveBeenCalledExactlyOnceWith({
      entry: managed(connecting3),
      reason: 'host_removed',
    })

    // 5. Custom onAborted receives reason='reset' on resetAll.
    onAborted.mockClear()
    const connecting4 = makeHost({ id: 'host-obs', state: SshHostState.CONNECTING, generation: 5n })
    commitHost('gw-1', connecting4)
    controller.observe(managed(connecting4))
    sshKeyLifecycle.resetAll()
    await flushMicrotasks()
    expect(onAborted).toHaveBeenCalledExactlyOnceWith({
      entry: managed(connecting4),
      reason: 'reset',
    })

    dispose()
  })

  it('computes isLocalGateway for Desktop Solo bundled vs remote workers and suppresses dialog spam on AUTH_REQUIRED', async () => {
    const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue({
      mode: 'tauri-desktop-solo',
      tunnels: true,
      localWorker: false,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: true,
      sshInteractiveAuth: true,
    })
    const localWorker = create(WorkerSchema, { id: 'gw-solo', online: true, autoRegistered: true })
    const remoteWorker = create(WorkerSchema, { id: 'gw-remote', online: true, autoRegistered: false })

    const onConnectError = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({
        workers: () => [localWorker, remoteWorker],
        onConnectError,
      })
    })

    try {
      const localHost = makeHost({ id: 'h-local', state: SshHostState.DISCONNECTED, generation: 1n })
      mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-solo', makeHost({
        id: 'h-local',
        state: SshHostState.CONNECTING,
        generation: 2n,
      })))
      await controller.connect(managed(localHost, 'gw-solo'))
      expect(mockConnectSshHost).toHaveBeenLastCalledWith(expect.objectContaining({
        gatewayWorkerId: 'gw-solo',
        isLocalGateway: true,
      }))

      // Transition to AUTH_REQUIRED must settle cleanly without firing onConnectError.
      sshHostsStore.upsertHost('gw-solo', makeHost({
        id: 'h-local',
        state: SshHostState.ERROR,
        errorCode: SshErrorCode.AUTH_REQUIRED,
        generation: 2n,
      }))
      await flushMicrotasks()
      expect(controller.connectingHost()).toBeNull()
      expect(onConnectError).not.toHaveBeenCalled()

      const remoteHost = makeHost({ id: 'h-remote', state: SshHostState.DISCONNECTED, generation: 1n })
      mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-remote', makeHost({
        id: 'h-remote',
        state: SshHostState.CONNECTING,
        generation: 2n,
      })))
      await controller.connect(managed(remoteHost, 'gw-remote'))
      expect(mockConnectSshHost).toHaveBeenLastCalledWith(expect.objectContaining({
        gatewayWorkerId: 'gw-remote',
        isLocalGateway: false,
      }))

      // Remote gateway cannot launch Desktop interactive sign-in, so AUTH_REQUIRED must fire onConnectError.
      sshHostsStore.upsertHost('gw-remote', makeHost({
        id: 'h-remote',
        state: SshHostState.ERROR,
        errorCode: SshErrorCode.AUTH_REQUIRED,
        errorMessage: 'Remote SSH host requires non-interactive auth.',
        generation: 2n,
      }))
      await flushMicrotasks()
      expect(controller.connectingHost()).toBeNull()
      expect(onConnectError).toHaveBeenCalledTimes(1)
      expect(onConnectError.mock.calls[0]?.[1]).toBe('Remote SSH host requires non-interactive auth.')

      // Browser mode (sshInteractiveAuth: false) also reports AUTH_REQUIRED via onConnectError.
      onConnectError.mockClear()
      capsSpy.mockReturnValue({
        mode: 'web',
        tunnels: false,
        localWorker: false,
        appControl: false,
        windowControl: false,
        systemPermissions: false,
        localSolo: false,
        sshInteractiveAuth: false,
      })
      const browserHost = makeHost({ id: 'h-browser', state: SshHostState.DISCONNECTED, generation: 1n })
      mockConnectSshHost.mockImplementationOnce(async () => commitHost('gw-solo', makeHost({
        id: 'h-browser',
        state: SshHostState.CONNECTING,
        generation: 2n,
      })))
      await controller.connect(managed(browserHost, 'gw-solo'))
      sshHostsStore.upsertHost('gw-solo', makeHost({
        id: 'h-browser',
        state: SshHostState.ERROR,
        errorCode: SshErrorCode.AUTH_REQUIRED,
        generation: 2n,
      }))
      await flushMicrotasks()
      expect(onConnectError).toHaveBeenCalledTimes(1)
      expect(onConnectError.mock.calls[0]?.[1]).toBeTruthy()
    }
    finally {
      dispose()
      capsSpy.mockRestore()
    }
  })

  it('forwards forceReconnect, restartWorker, and refreshBinary on updateAndRestart', async () => {
    const host = makeHost({ id: 'h-upd', workerId: 'wrk-1', state: SshHostState.CONNECTED })
    mockConnectSshHost.mockImplementation(async () => commitHost('gw-1', makeHost({
      id: 'h-upd',
      workerId: 'wrk-1',
      state: SshHostState.CONNECTING,
    })))
    await createRoot(async (dispose) => {
      try {
        const controller = createSshConnectController()
        await controller.updateAndRestart(managed(host))
        expect(mockConnectSshHost).toHaveBeenLastCalledWith(expect.objectContaining({
          gatewayWorkerId: 'gw-1',
          id: 'h-upd',
          forceReconnect: true,
          restartWorker: true,
          refreshBinary: true,
        }))

        await controller.updateAndRestart(managed(host), { refreshBinary: false })
        expect(mockConnectSshHost).toHaveBeenLastCalledWith(expect.objectContaining({
          gatewayWorkerId: 'gw-1',
          id: 'h-upd',
          forceReconnect: true,
          restartWorker: true,
        }))
        expect(mockConnectSshHost.mock.calls[1]?.[0]).not.toHaveProperty('refreshBinary', true)
      }
      finally {
        dispose()
      }
    })
  })

  it('preserves forceReconnect, restartWorker, and refreshBinary across HOST_KEY_UNKNOWN trustHostKey retry', async () => {
    const host = makeHost({ id: 'h-tofu-upd', workerId: 'wrk-1', state: SshHostState.CONNECTED })
    const hostKeyErr = makeHost({
      id: 'h-tofu-upd',
      workerId: 'wrk-1',
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      generation: 2n,
    })
    mockConnectSshHost
      .mockImplementationOnce(async () => commitHost('gw-1', hostKeyErr))
      .mockImplementationOnce(async () => commitHost('gw-1', makeHost({
        id: 'h-tofu-upd',
        workerId: 'wrk-1',
        state: SshHostState.CONNECTING,
        generation: 3n,
      })))

    await createRoot(async (dispose) => {
      try {
        const controller = createSshConnectController()
        await controller.updateAndRestart(managed(host), { refreshBinary: true })
        await controller.trustHostKey(managed(hostKeyErr), 'SHA256:newkey')
        expect(mockConnectSshHost).toHaveBeenLastCalledWith(expect.objectContaining({
          gatewayWorkerId: 'gw-1',
          id: 'h-tofu-upd',
          trustHostKey: true,
          expectedHostKeyFingerprint: 'SHA256:newkey',
          forceReconnect: true,
          restartWorker: true,
          refreshBinary: true,
        }))
      }
      finally {
        dispose()
      }
    })
  })
})
