import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshBinarySource,
  SshConfigHostSchema,
  SshErrorCode,
  SshHostConfigSchema,
  SshHostSchema,
  SshHostStage,
  SshHostState,
  SshHostStatusSchema,
  SshTestResultSchema,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { ChannelError } from '~/lib/channelError'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { deferred, flush, settle } from '~/test-support/async'
import * as platformBridgeModule from './platformBridge'
import {
  connectSshHost,
  createSshHost,
  deleteSshHost,
  disconnectSshHost,
  discoverSshConfigHosts,
  testSshHost,
  updateSshHost,
} from './sshHosts'

const mocks = vi.hoisted(() => ({
  fatalCloseInfo: vi.fn((): import('~/lib/wsCloseCodes').FatalCloseInfo | null => null),
  workerCreate: vi.fn(),
  workerUpdate: vi.fn(),
  workerDelete: vi.fn(),
  workerConnect: vi.fn(),
  workerDisconnect: vi.fn(),
  workerTest: vi.fn(),
  workerDiscover: vi.fn(),
  createRegistrationKey: vi.fn(),
  extendRegistrationKey: vi.fn(),
  revokeRegistrationKey: vi.fn(),
  getWorker: vi.fn(),
  deregisterWorker: vi.fn(),
}))

vi.mock('./workerRpc', () => ({
  channelManager: { fatalCloseInfo: mocks.fatalCloseInfo },
  workerSshHost: {
    createSshHost: (...args: unknown[]) => mocks.workerCreate(...args),
    updateSshHost: (...args: unknown[]) => mocks.workerUpdate(...args),
    deleteSshHost: (...args: unknown[]) => mocks.workerDelete(...args),
    connectSshHost: (...args: unknown[]) => mocks.workerConnect(...args),
    disconnectSshHost: (...args: unknown[]) => mocks.workerDisconnect(...args),
    testSshHost: (...args: unknown[]) => mocks.workerTest(...args),
    discoverSshConfigHosts: (...args: unknown[]) => mocks.workerDiscover(...args),
  },
}))

vi.mock('./clients', () => ({
  workerClient: {
    createRegistrationKey: (...args: unknown[]) => mocks.createRegistrationKey(...args),
    extendRegistrationKey: (...args: unknown[]) => mocks.extendRegistrationKey(...args),
    revokeRegistrationKey: (...args: unknown[]) => mocks.revokeRegistrationKey(...args),
    getWorker: (...args: unknown[]) => mocks.getWorker(...args),
    deregisterWorker: (...args: unknown[]) => mocks.deregisterWorker(...args),
  },
}))

function makeHost(
  id = 'h1',
  opts: {
    workerId?: string
    state?: SshHostState
    stage?: SshHostStage
    errorCode?: SshErrorCode
    generation?: bigint
    target?: string
    user?: string
    port?: number
  } = {},
): SshHost {
  return create(SshHostSchema, {
    id,
    workerId: opts.workerId ?? '',
    config: create(SshHostConfigSchema, {
      target: opts.target ?? 'gpu-box',
      displayName: 'GPU Box',
      user: opts.user ?? '',
      port: opts.port ?? 0,
      binarySource: SshBinarySource.AUTO,
      transportMode: SshTransportMode.AUTO,
    }),
    status: create(SshHostStatusSchema, {
      state: opts.state ?? SshHostState.CONNECTING,
      stage: opts.stage ?? SshHostStage.PROBING,
      errorCode: opts.errorCode ?? SshErrorCode.UNSPECIFIED,
      generation: opts.generation ?? 1n,
    }),
    createdAtMs: 1000n,
    updatedAtMs: 1000n,
    lastConnectedAtMs: 0n,
  })
}

function mockDesktopSshAuthBridge() {
  const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue({
    mode: 'tauri-desktop-solo',
    tunnels: true,
    localWorker: false,
    appControl: true,
    windowControl: true,
    systemPermissions: true,
    localSolo: true,
    sshInteractiveAuth: true,
    seeThroughWindow: false,
  })
  let grantSeq = 0
  const beginSpy = vi.spyOn(platformBridgeModule.platformBridge, 'beginSshSignIn').mockImplementation(async () => ({
    grantId: `grant-${++grantSeq}`,
    expiresAtMs: Date.now() + 30_000,
  }))
  const cancelSpy = vi.spyOn(platformBridgeModule.platformBridge, 'cancelSshSignIn').mockResolvedValue(undefined)
  return {
    capsSpy,
    beginSpy,
    cancelSpy,
    restore() {
      capsSpy.mockRestore()
      beginSpy.mockRestore()
      cancelSpy.mockRestore()
    },
  }
}

describe('sshHosts gateway-Worker API', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    mocks.fatalCloseInfo.mockReturnValue(null)
    sshHostsStore.reset()
    let keySeq = 0
    mocks.createRegistrationKey.mockImplementation(async () => ({
      registrationKey: `reg-key-${++keySeq}`,
      expiresAt: timestampFromDate(new Date(Date.now() + 5 * 60_000)),
    }))
    mocks.revokeRegistrationKey.mockResolvedValue({})
    mocks.extendRegistrationKey.mockResolvedValue({
      expiresAt: timestampFromDate(new Date(Date.now() + 5 * 60_000)),
    })
    mocks.getWorker.mockResolvedValue({
      worker: { id: 'wrk-1' },
    })
    mocks.deregisterWorker.mockResolvedValue({})
  })

  afterEach(() => {
    sshHostsStore.reset()
  })

  it('routes CRUD, test, discover, and disconnect to gateway Worker with explicit timeouts', async () => {
    const host = makeHost('h1', { state: SshHostState.DISCONNECTED })
    mocks.workerCreate.mockResolvedValue({ host })
    mocks.workerUpdate.mockResolvedValue({ host })
    mocks.workerDisconnect.mockResolvedValue({ host })
    mocks.workerTest.mockResolvedValue({
      result: create(SshTestResultSchema, { reachable: true, remoteOs: 'linux', remoteArch: 'amd64' }),
    })
    mocks.workerDiscover.mockResolvedValue({
      hosts: [
        create(SshConfigHostSchema, { alias: 'gpu-box' }),
      ],
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.9',
    })

    const created = await createSshHost({
      gatewayWorkerId: 'gw-1',
      config: { target: 'gpu-box' },
      connectNow: false,
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:ignored-when-not-connecting',
      isLocalGateway: false,
    })
    expect(created.id).toBe('h1')
    expect(mocks.createRegistrationKey).not.toHaveBeenCalled()
    expect(mocks.workerCreate).toHaveBeenCalledWith(
      'gw-1',
      expect.objectContaining({ connectNow: false }),
      undefined,
    )
    expect(mocks.workerCreate.mock.calls[0]?.[1]).not.toHaveProperty('options')

    await updateSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h1',
      config: { target: 'gpu-box', displayName: 'Renamed' },
      isLocalGateway: false,
    })
    expect(mocks.workerUpdate).toHaveBeenCalledWith('gw-1', expect.objectContaining({ id: 'h1', connectNow: false }))
    expect(mocks.workerUpdate.mock.calls[0]?.[1]).not.toHaveProperty('options')

    await disconnectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', stopRemoteWorker: false })
    expect(mocks.workerDisconnect).toHaveBeenCalledWith('gw-1', { id: 'h1', stopRemoteWorker: false }, undefined)

    await disconnectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', stopRemoteWorker: true })
    expect(mocks.workerDisconnect).toHaveBeenLastCalledWith(
      'gw-1',
      { id: 'h1', stopRemoteWorker: true },
      { timeoutMs: 60_000 },
    )

    const testRes = await testSshHost({
      gatewayWorkerId: 'gw-1',
      config: { target: 'gpu-box' },
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:abc',
      isLocalGateway: false,
    })
    expect(testRes.result.reachable).toBe(true)
    expect(testRes.desktopAuthGrantId).toBeUndefined()
    expect(mocks.workerTest).toHaveBeenCalledWith(
      'gw-1',
      expect.objectContaining({ trustHostKey: true, expectedHostKeyFingerprint: 'SHA256:abc' }),
      { timeoutMs: 90_000 },
    )

    const discovered = await discoverSshConfigHosts('gw-1')
    expect(discovered.sshAvailable).toBe(true)
    expect(discovered.hosts.map(h => h.alias)).toEqual(['gpu-box'])
  })

  it('revokes freshly minted key on createSshHost(connectNow) rejection or concurrent gateway clear without masking error', async () => {
    mocks.workerCreate.mockRejectedValueOnce(new Error('ssh target already exists'))
    mocks.revokeRegistrationKey.mockRejectedValueOnce(new ConnectError('not found', Code.NotFound))

    await expect(createSshHost({
      gatewayWorkerId: 'gw-1',
      config: { target: 'gpu-box' },
      connectNow: true,
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:create-fp',
      isLocalGateway: false,
    })).rejects.toThrow('ssh target already exists')
    expect(mocks.workerCreate).toHaveBeenCalledWith(
      'gw-1',
      expect.objectContaining({
        connectNow: true,
        options: expect.objectContaining({
          trustHostKey: true,
          expectedHostKeyFingerprint: 'SHA256:create-fp',
          registrationKey: 'reg-key-1',
        }),
      }),
      { timeoutMs: 90_000 },
    )
    expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-1' })

    // Concurrent clearGateway while createSshHost is in flight revokes the freshly minted key and skips trackAttempt.
    const createDeferred = deferred<{ host: SshHost }>()
    mocks.workerCreate.mockReturnValueOnce(createDeferred.promise)
    const pending = createSshHost({
      gatewayWorkerId: 'gw-1',
      config: { target: 'gpu-box' },
      connectNow: true,
      isLocalGateway: false,
    })
    await vi.waitFor(() => expect(mocks.workerCreate).toHaveBeenCalledTimes(2))
    sshKeyLifecycle.clearGateway('gw-1')
    createDeferred.resolve({
      host: makeHost('h-cleared', { generation: 1n }),
    })
    await pending

    expect(mocks.revokeRegistrationKey).toHaveBeenCalledWith({ registrationKey: 'reg-key-2' })
    expect(sshKeyLifecycle.activeAttemptOf('gw-1', 'h-cleared')).toBeUndefined()
  })

  it('speculatively mints a key when absent from knownHubWorkerIds without setting resetStaleRegistration', async () => {
    const existing = makeHost('h1', { workerId: 'wrk-missing', state: SshHostState.DISCONNECTED, generation: 1n })
    sshHostsStore.setGatewayHosts('gw-1', [existing])
    mocks.workerConnect.mockResolvedValueOnce({
      host: makeHost('h1', { workerId: 'wrk-missing', state: SshHostState.CONNECTING, generation: 2n }),
    })

    await connectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h1',
      knownHubWorkerIds: new Set(['wrk-other']),
      isLocalGateway: false,
    })

    expect(mocks.createRegistrationKey).toHaveBeenCalledTimes(1)
    expect(mocks.workerConnect).toHaveBeenCalledWith(
      'gw-1',
      expect.objectContaining({
        id: 'h1',
        options: expect.objectContaining({
          waitBootstrapped: false,
          registrationKey: 'reg-key-1',
          resetStaleRegistration: false,
        }),
      }),
      {
        assertBeforeSend: expect.any(Function),
      },
    )
  })

  it('ignores a retired metadata reply while a cold runtime admits a replacement', async () => {
    const old = makeHost('h1', { workerId: 'old', state: SshHostState.CONNECTED, generation: 9n })
    old.status!.runtimeId = 'retired'
    sshHostsStore.setGatewayHosts('gw', [old])
    const update = deferred<{ host: SshHost }>()
    const admission = deferred<{ host: SshHost }>()
    mocks.workerUpdate.mockReturnValueOnce(update.promise)
    mocks.workerConnect.mockReturnValueOnce(admission.promise)
    const params = { gatewayWorkerId: 'gw', id: 'h1', isLocalGateway: false }
    const editing = updateSshHost({
      ...params,
      config: { ...old.config!, displayName: 'Old edit' },
    })
    const connecting = connectSshHost({ ...params, forceReconnect: true })
    await flush()
    expect(mocks.workerConnect).toHaveBeenCalledOnce()
    const cold = makeHost('h1', { generation: 0n, state: SshHostState.DISCONNECTED })
    sshHostsStore.setGatewayHosts('gw', [cold])
    update.resolve({ host: old })
    await editing
    expect(sshHostsStore.hostById('gw', 'h1')).toEqual(cold)
    const admitted = makeHost('h1', { generation: 1n, workerId: 'new', state: SshHostState.CONNECTED })
    admitted.status!.runtimeId = 'replacement'
    admission.resolve({ host: admitted })
    await connecting
    expect(sshHostsStore.hostById('gw', 'h1')).toEqual(admitted)
    expect(mocks.getWorker).toHaveBeenCalledExactlyOnceWith({ workerId: 'new' })
  })

  it.each([
    'only before dispatch',
    'changed during dispatch',
    'repeated during dispatch',
  ])('orders a connect reply against a same-generation reconnect snapshot %s', async (snapshot) => {
    const duringRpc = snapshot !== 'only before dispatch'
    const reconnecting = makeHost('h1', { state: SshHostState.RECONNECTING, workerId: 'remote' })
    const connected = makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'remote' })
    reconnecting.status!.runtimeId = connected.status!.runtimeId = 'runtime'
    reconnecting.status!.nextRetryAtMs = 2500n
    reconnecting.lastConnectedAtMs = 1400n
    connected.lastConnectedAtMs = 1200n
    connected.config!.displayName = 'Saved on another client'
    connected.config!.autoConnect = true
    connected.updatedAtMs = 2000n
    const before = snapshot === 'changed during dispatch'
      ? makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'remote' })
      : reconnecting
    before.status!.runtimeId = 'runtime'
    sshHostsStore.setGatewayHosts('gw', [before])
    const reply = deferred<{ host: SshHost }>()
    const dispatched = deferred<void>()
    mocks.workerConnect.mockImplementationOnce(() => {
      dispatched.resolve()
      return reply.promise
    })

    const pending = connectSshHost({ gatewayWorkerId: 'gw', id: 'h1', isLocalGateway: false })
    await dispatched.promise
    if (duringRpc)
      sshHostsStore.setGatewayHosts('gw', [reconnecting])
    reply.resolve({ host: connected })
    await pending

    expect(sshHostsStore.hostById('gw', 'h1')).toMatchObject({
      config: connected.config!,
      updatedAtMs: connected.updatedAtMs,
      status: duringRpc ? reconnecting.status! : connected.status!,
      workerId: 'remote',
      lastConnectedAtMs: duringRpc ? 1400n : 1200n,
    })
    expect(mocks.getWorker).toHaveBeenCalledTimes(duringRpc ? 0 : 1)
  })

  it.each(['connect', 'update', 'update without connect'] as const)('keeps saved host edits when the %s acknowledgment arrives after a private snapshot', async (operation) => {
    const { old, edited, reply } = {
      old: makeHost('h1', { generation: 3n, workerId: 'remote', state: SshHostState.CONNECTING }),
      edited: makeHost('h1', {
        generation: 3n,
        workerId: 'remote',
        state: SshHostState.CONNECTING,
        stage: SshHostStage.UPLOADING_BINARY,
      }),
      reply: makeHost('h1', { generation: 3n, workerId: 'remote', state: SshHostState.CONNECTING }),
    }
    old.status!.runtimeId = edited.status!.runtimeId = reply.status!.runtimeId = 'runtime'
    edited.config!.displayName = 'Newer edit'
    edited.config!.autoConnect = true
    edited.updatedAtMs = reply.updatedAtMs = 2000n
    if (operation !== 'connect')
      reply.config!.displayName = 'My edit'
    sshHostsStore.setGatewayHosts('gw', [old])
    const acknowledgment = deferred<{ host: SshHost }>()
    const dispatched = deferred<void>()
    const rpc = operation === 'connect'
      ? mocks.workerConnect
      : mocks.workerUpdate
    rpc.mockImplementationOnce(() => {
      dispatched.resolve()
      return acknowledgment.promise
    })
    const pending = operation === 'connect'
      ? connectSshHost({ gatewayWorkerId: 'gw', id: 'h1', isLocalGateway: false })
      : updateSshHost({
          gatewayWorkerId: 'gw',
          id: 'h1',
          config: { ...reply.config! },
          connectNow: operation === 'update',
          isLocalGateway: false,
        })
    await dispatched.promise
    sshHostsStore.setGatewayHosts('gw', [edited])
    acknowledgment.resolve({ host: reply })
    await pending

    expect(sshHostsStore.hostById('gw', 'h1')).toEqual(edited)
  })

  it('applies an update reply’s saved edits after a push that only changes connection progress', async () => {
    const host = makeHost('h1', { workerId: 'remote' })
    const uploading = makeHost('h1', { workerId: 'remote', stage: SshHostStage.UPLOADING_BINARY })
    const reply = makeHost('h1', { workerId: 'remote' })
    reply.config!.displayName = 'My edit'
    reply.config!.autoConnect = true
    sshHostsStore.setGatewayHosts('gw', [host])
    const acknowledgment = deferred<{ host: SshHost }>()
    const dispatched = deferred<void>()
    mocks.workerUpdate.mockImplementationOnce(() => {
      dispatched.resolve()
      return acknowledgment.promise
    })
    const pending = updateSshHost({
      gatewayWorkerId: 'gw',
      id: 'h1',
      config: { ...reply.config! },
      connectNow: true,
      isLocalGateway: false,
    })
    await dispatched.promise
    sshHostsStore.setGatewayHosts('gw', [uploading])
    acknowledgment.resolve({ host: reply })
    await pending

    expect(sshHostsStore.hostById('gw', 'h1')).toEqual({ ...reply, status: uploading.status })
  })

  it.each([SshTransportMode.DIRECT, SshTransportMode.BRIDGE])('guards confirmed reset and leaves the submitted key usable after reply loss on %s', async (transportMode) => {
    const host = makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'old' })
    host.config!.transportMode = transportMode
    host.status!.runtimeId = 'live'
    sshHostsStore.setGatewayHosts('gw', [host])
    let valid = true
    const params = {
      gatewayWorkerId: 'gw',
      id: 'h1',
      host,
      isLocalGateway: false,
      registrationRecovery: 'confirmed' as const,
      forceReconnect: true as const,
      resetStaleRegistration: true as const,
      validateResetTarget: () => valid,
    }
    const available = new Set<string>()
    const releaseRegistration = deferred<void>()
    const submitted = deferred<string>()
    const reply = deferred<{ host: SshHost }>()
    mocks.createRegistrationKey.mockImplementationOnce(async () => {
      available.add('submitted')
      return { registrationKey: 'submitted' }
    })
    mocks.revokeRegistrationKey.mockImplementation(({ registrationKey }) => available.delete(registrationKey))
    mocks.workerConnect.mockImplementationOnce(async (_, request, opts) => {
      opts.assertBeforeSend()
      submitted.resolve(request.options.registrationKey)
      return reply.promise
    })
    const registration = submitted.promise.then(async (key) => {
      await releaseRegistration.promise
      return available.delete(key)
    })
    const pending = connectSshHost(params)
    await submitted.promise
    reply.reject(new ChannelError('transport', 'reply lost', { code: Code.FailedPrecondition }))
    await expect(pending).rejects.toThrow(/reply lost/)
    expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
    expect(mocks.getWorker).not.toHaveBeenCalled()
    releaseRegistration.resolve()
    await expect(registration).resolves.toBe(true)
    expect(mocks.workerConnect).toHaveBeenCalledExactlyOnceWith('gw', {
      id: 'h1',
      forceReconnect: true,
      expectedResetTarget: {
        config: host.config,
        generation: 1n,
        runtimeId: 'live',
        workerId: 'old',
      },
      options: expect.objectContaining({
        registrationKey: 'submitted',
        resetStaleRegistration: true,
        requireResetConfirmation: true,
        trustHostKey: false,
      }),
    }, {
      retryUnavailable: false,
      assertBeforeSend: expect.any(Function),
    })
    expect(sshKeyLifecycle.activeAttemptOf('gw', 'h1')).toBeUndefined()
    mocks.workerConnect.mockImplementationOnce(async (_, __, opts) => {
      valid = false
      opts.assertBeforeSend()
      throw new Error('unexpected send')
    })
    await expect(connectSshHost(params)).rejects.toThrow(/changed/)
    expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-1' })
  })

  it('uses a fresh Desktop connect grant for a confirmed reset even with a linked Test grant supplied by JavaScript', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      const host = makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'old' })
      host.status!.runtimeId = 'live'
      sshHostsStore.setGatewayHosts('gw', [host])
      mocks.workerConnect.mockResolvedValueOnce({ host })
      await Reflect.apply(connectSshHost, undefined, [
        {
          gatewayWorkerId: 'gw',
          id: host.id,
          host,
          registrationRecovery: 'confirmed',
          validateResetTarget: () => true,
          forceReconnect: true,
          resetStaleRegistration: true,
          isLocalGateway: true,
          linkedTestGrantId: 'parked',
        },
      ])

      expect(bridge.beginSpy).toHaveBeenCalledExactlyOnceWith({
        gatewayWorkerId: 'gw',
        hostId: host.id,
        target: 'gpu-box',
        action: 'connect',
      })
      expect(mocks.workerConnect).toHaveBeenCalledExactlyOnceWith(
        'gw',
        expect.objectContaining({
          options: expect.objectContaining({ desktopAuthGrantId: 'grant-1' }),
        }),
        expect.objectContaining({ retryUnavailable: false }),
      )
    }
    finally {
      bridge.restore()
    }
  })

  it('lets an unacknowledged reset key expire and sends no second request after registration refusal', async () => {
    vi.useFakeTimers()
    try {
      const host = makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'old' })
      host.status!.runtimeId = 'runtime'
      sshHostsStore.setGatewayHosts('gw', [host])
      const registrationReleased = deferred<void>()
      const submitted = deferred<string>()
      const reply = deferred<{ host: SshHost }>()
      const expiresAt = Date.now() + 60_000
      let revoked = false
      const register = vi.fn(async (key: string) => {
        expect(key).toBe('expiring-key')
        if (revoked || Date.now() >= expiresAt)
          throw new ConnectError('registration key expired', Code.FailedPrecondition)
        return 'replacement-worker'
      })
      mocks.createRegistrationKey.mockResolvedValueOnce({
        registrationKey: 'expiring-key',
        expiresAt: timestampFromDate(new Date(expiresAt)),
      })
      mocks.revokeRegistrationKey.mockImplementation(async () => {
        revoked = true
      })
      mocks.workerConnect.mockImplementationOnce(async (_, request, opts) => {
        opts.assertBeforeSend()
        submitted.resolve(request.options.registrationKey)
        return reply.promise
      })
      const registration = submitted.promise.then(async (key) => {
        await registrationReleased.promise
        return register(key)
      })
      const pending = connectSshHost({
        gatewayWorkerId: 'gw',
        id: 'h1',
        host,
        isLocalGateway: false,
        registrationRecovery: 'confirmed',
        forceReconnect: true,
        resetStaleRegistration: true,
        validateResetTarget: () => true,
      })
      await submitted.promise
      reply.reject(new ChannelError('transport', 'reply lost'))
      await expect(pending).rejects.toThrow('reply lost')
      await vi.advanceTimersByTimeAsync(60_000)
      registrationReleased.resolve()
      await expect(registration).rejects.toMatchObject({ code: Code.FailedPrecondition, rawMessage: 'registration key expired' })
      const failed = makeHost('h1', { state: SshHostState.ERROR, errorCode: SshErrorCode.REGISTRATION_FAILED, generation: 2n })
      failed.status!.runtimeId = 'runtime'
      sshHostsStore.setGatewayHosts('gw', [failed])
      expect(register).toHaveBeenCalledExactlyOnceWith('expiring-key')
      expect(revoked).toBe(false)
      expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
      expect(mocks.extendRegistrationKey).not.toHaveBeenCalled()
      expect(mocks.workerConnect).toHaveBeenCalledOnce()
      expect(mocks.getWorker).not.toHaveBeenCalled()
      expect(sshKeyLifecycle.stateOf('gw', 'h1')).toBe('idle')
      expect(sshHostsStore.hostById('gw', 'h1')?.status?.errorCode).toBe(SshErrorCode.REGISTRATION_FAILED)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it.each(['confirm', 'automatic'] as const)('rejects competing registration policies during %s dispatch', async (registrationRecovery) => {
    const other = registrationRecovery === 'automatic'
      ? 'confirm'
      : 'automatic'
    const host = makeHost()
    const params = {
      gatewayWorkerId: 'gw',
      id: 'h1',
      isLocalGateway: false,
      host,
    }
    const reply = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockReturnValueOnce(reply.promise)
    const pinned = { trustHostKey: true, expectedHostKeyFingerprint: 'SHA256:pinned' }
    const pending = connectSshHost({
      ...params,
      ...pinned,
      registrationRecovery,
    })
    await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledOnce())
    for (const extra of [
      {},
      pinned,
      { registrationKey: 'supplied' },
    ]) {
      await expect(connectSshHost({
        ...params,
        ...extra,
        registrationRecovery: other,
      })).rejects.toThrow(/in progress/)
    }
    if (registrationRecovery === 'confirm') {
      const bridge = mockDesktopSshAuthBridge()
      try {
        await expect(updateSshHost({
          ...params,
          config: host.config!,
          connectNow: true,
          linkedTestGrantId: 'unused',
        })).rejects.toThrow(/in progress/)
        expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('unused', true)
        expect(mocks.workerUpdate).not.toHaveBeenCalled()
      }
      finally {
        bridge.restore()
      }
    }
    expect(mocks.workerConnect).toHaveBeenCalledOnce()
    expect(mocks.createRegistrationKey).toHaveBeenCalledOnce()
    reply.resolve({ host })
    await pending
    expect(sshKeyLifecycle.activeAttemptOf('gw', 'h1')?.registrationRecovery).toBe(registrationRecovery)
  })

  it('keeps confirmation through registration-required retry and never sends force on that retry', async () => {
    const host = makeHost('h1', { workerId: 'old' })
    const next = makeHost('h1', { workerId: 'old', generation: 2n, state: SshHostState.CONNECTED })
    mocks.getWorker.mockRejectedValueOnce(new ConnectError('missing', Code.NotFound))
    mocks.workerConnect.mockResolvedValueOnce({ host }).mockResolvedValueOnce({ host: next })
    await connectSshHost({
      gatewayWorkerId: 'gw',
      id: 'h1',
      host,
      isLocalGateway: false,
      registrationRecovery: 'confirm',
      forceReconnect: true,
    })
    sshHostsStore.setGatewayHosts('gw', [
      makeHost('h1', { state: SshHostState.ERROR, errorCode: SshErrorCode.REGISTRATION_REQUIRED }),
    ])
    await vi.waitFor(() => expect(sshKeyLifecycle.stateOf('gw', 'h1')).toMatchObject({ registrationMissing: true }))
    expect(mocks.workerConnect).toHaveBeenCalledTimes(2)
    for (const [, req] of mocks.workerConnect.mock.calls) {
      expect(req.options.requireResetConfirmation).toBe(true)
      expect(req.options.resetStaleRegistration).toBe(false)
      expect(req.expectedResetTarget).toBeUndefined()
    }
    expect(mocks.workerConnect.mock.calls[1]![1].forceReconnect).toBeUndefined()
  })

  it.each([
    'edit',
    'refusal',
    'scope',
    'remove',
    'replace',
    'grant',
    'mint',
  ])('checks a confirmed reset again before wire admission on %s', async (change) => {
    const bridge = mockDesktopSshAuthBridge()
    const host = makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'old' })
    host.status!.runtimeId = 'current'
    sshHostsStore.setGatewayHosts('gw', [host])
    const guard = deferred<void>()
    const entered = deferred<void>()
    let valid = true
    const send = vi.fn()
    if (change === 'mint')
      mocks.createRegistrationKey.mockRejectedValueOnce(new Error('mint failed'))
    if (change === 'grant') {
      bridge.beginSpy.mockImplementationOnce(async () => {
        entered.resolve()
        await guard.promise
        return { grantId: 'grant', expiresAtMs: Date.now() + 30_000 }
      })
    }
    if (change !== 'grant' && change !== 'mint') {
      mocks.workerConnect.mockImplementationOnce(async (_, __, opts) => {
        entered.resolve()
        await guard.promise
        opts.assertBeforeSend()
        send()
        return { host }
      })
    }
    try {
      const pending = connectSshHost({
        gatewayWorkerId: 'gw',
        id: 'h1',
        host,
        isLocalGateway: true,
        forceReconnect: true,
        registrationRecovery: 'confirmed',
        resetStaleRegistration: true,
        validateResetTarget: () => valid && sshHostsStore.hostById('gw', 'h1')?.config?.target === host.config?.target,
      })
      if (change === 'mint') {
        await expect(pending).rejects.toThrow('mint failed')
        expect(bridge.beginSpy).not.toHaveBeenCalled()
        return
      }
      await entered.promise
      if (change === 'remove' || change === 'grant') {
        sshHostsStore.removeHostLocal('gw', 'h1')
      }
      else if (change === 'replace') {
        sshKeyLifecycle.trackAttempt('gw', 'h1')
      }
      else if (change === 'edit') {
        sshHostsStore.setGatewayHosts('gw', [
          {
            ...host,
            config: { ...host.config!, target: 'changed' },
          },
        ])
      }
      else if (change === 'refusal') {
        mocks.fatalCloseInfo.mockReturnValue({ code: 4003, reason: 'refused' })
      }
      else {
        valid = false
      }
      guard.resolve()
      if (change === 'refusal')
        await expect(pending).rejects.toMatchObject({ source: 'transport', fatal: true })
      else if (change === 'edit' || change === 'scope')
        await expect(pending).rejects.toThrow('The SSH connection changed')
      else
        await expect(pending).rejects.toThrow('SSH connect attempt was canceled or superseded')
      expect(send).not.toHaveBeenCalled()
      expect(bridge.cancelSpy).toHaveBeenCalledOnce()
      expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-1' })
    }
    finally {
      bridge.restore()
    }
  })

  it.each([
    SshErrorCode.HOST_KEY_CHANGED,
    SshErrorCode.HOST_KEY_UNKNOWN,
    SshErrorCode.AUTH_REQUIRED,
    SshErrorCode.AUTH_FAILED,
    SshErrorCode.BRIDGE_DISCONNECTED,
  ])('retires a reset key only for a definitive SSH refusal %s', async (errorCode) => {
    const host = makeHost('h1', { workerId: 'old', state: SshHostState.CONNECTED })
    host.status!.runtimeId = 'current'
    const admitted = makeHost('h1', { generation: 2n })
    admitted.status!.runtimeId = 'current'
    sshHostsStore.setGatewayHosts('gw', [host])
    mocks.workerConnect.mockImplementationOnce(async (_, __, opts) => {
      opts.assertBeforeSend()
      return { host: admitted }
    })
    await connectSshHost({
      gatewayWorkerId: 'gw',
      id: host.id,
      host,
      isLocalGateway: false,
      forceReconnect: true,
      registrationRecovery: 'confirmed',
      resetStaleRegistration: true,
      validateResetTarget: () => true,
    })
    const failure = makeHost('h1', { state: SshHostState.ERROR, generation: 2n, errorCode })
    failure.status!.runtimeId = 'current'
    sshHostsStore.setGatewayHosts('gw', [failure])
    if (errorCode === SshErrorCode.BRIDGE_DISCONNECTED)
      expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
    else
      expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-1' })
  })

  it('stops a canceled forced reconnect after the channel handshake', async () => {
    const handshake = deferred<void>()
    const started = deferred<void>()
    const sent = vi.fn()
    mocks.workerConnect.mockImplementationOnce(async (_, __, opts) => {
      started.resolve()
      await handshake.promise
      opts?.assertBeforeSend?.()
      sent()
      return {
        host: makeHost(),
      }
    })
    const pending = connectSshHost({
      gatewayWorkerId: 'gw',
      id: 'h1',
      forceReconnect: true,
      isLocalGateway: false,
    })
    await started.promise
    mocks.workerDisconnect.mockResolvedValueOnce({
      host: makeHost('h1', { state: SshHostState.DISCONNECTED }),
    })
    await disconnectSshHost({ gatewayWorkerId: 'gw', id: 'h1' })
    handshake.resolve()
    await expect(pending).rejects.toThrow(/canceled/)
    expect(sent).not.toHaveBeenCalled()
  })

  it.each(['rollback', 'commit', 'cancel'])('handles an internal key mint displaced until replacement %s', async (outcome) => {
    const host = makeHost('h1', { workerId: 'old' })
    const opts = {
      gatewayWorkerId: 'gw',
      id: host.id,
      host,
      isLocalGateway: false,
    }
    const key = deferred<{ registrationKey: string }>()
    const reply = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockResolvedValueOnce({ host })
    await connectSshHost(opts)
    mocks.createRegistrationKey.mockReturnValueOnce(key.promise)
    sshHostsStore.setGatewayHosts('gw', [
      makeHost('h1', { state: SshHostState.ERROR, errorCode: SshErrorCode.REGISTRATION_REQUIRED }),
    ])
    expect(mocks.createRegistrationKey).toHaveBeenCalledOnce()
    mocks.workerConnect.mockReturnValueOnce(reply.promise)
    const replacing = connectSshHost({ ...opts, forceReconnect: true })
    await settle()
    key.resolve({ registrationKey: 'internal' })
    await settle()
    expect(mocks.workerConnect).toHaveBeenCalledTimes(2)
    if (outcome === 'rollback') {
      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h1', { generation: 2n }),
      })
      reply.reject(new Error('force failed'))
      await expect(replacing).rejects.toThrow('force failed')
      await settle()
      expect(mocks.workerConnect).toHaveBeenCalledTimes(3)
      expect(mocks.workerConnect.mock.calls[2]![1].options.registrationKey).toBe('internal')
      expect(sshKeyLifecycle.stateOf('gw', 'h1')).toBe('connecting')
      expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
    }
    else {
      if (outcome === 'cancel')
        sshKeyLifecycle.cancelHost('gw', host.id)
      reply.resolve({
        host: makeHost('h1', { generation: 3n }),
      })
      await replacing
      await settle()
      expect(mocks.workerConnect).toHaveBeenCalledTimes(2)
      expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'internal' })
    }
  })

  it('accepts the first acknowledgment from a replacement before its private snapshot', async () => {
    const old = makeHost('h1', { generation: 20n })
    old.status!.runtimeId = 'old'
    const fresh = makeHost('h1', { generation: 1n })
    fresh.status!.runtimeId = 'new'
    sshHostsStore.setGatewayHosts('gw', [old])
    mocks.workerConnect.mockResolvedValueOnce({ host: fresh })
    await connectSshHost({
      gatewayWorkerId: 'gw',
      id: 'h1',
      forceReconnect: true,
      isLocalGateway: false,
    })
    expect(sshHostsStore.hostById('gw', 'h1')).toEqual(fresh)
    expect(sshKeyLifecycle.stateOf('gw', 'h1')).toBe('connecting')
    expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
  })

  it.each([false, true])('ignores a create acknowledgment after observed deletion with connect %s', async (connectNow) => {
    const host = makeHost()
    const reply = deferred<{ host: SshHost }>()
    mocks.workerCreate.mockReturnValueOnce(reply.promise)
    const pending = createSshHost({
      gatewayWorkerId: 'gw',
      config: { target: 'box' },
      connectNow,
      isLocalGateway: false,
    })
    await settle()
    sshHostsStore.setGatewayHosts('gw', [host])
    sshHostsStore.setGatewayHosts('gw', [])
    reply.resolve({ host })
    await pending
    expect(sshHostsStore.hostById('gw', host.id)).toBeUndefined()
    expect(sshKeyLifecycle.activeAttemptOf('gw', host.id)).toBeUndefined()
    expect(mocks.revokeRegistrationKey).toHaveBeenCalledTimes(Number(connectNow))
  })

  it.each([false, true])('preserves the newer saved edit during disconnect with stop %s', async (stopRemoteWorker) => {
    const old = makeHost()
    sshHostsStore.setGatewayHosts('gw', [old])
    const reply = deferred<{ host: SshHost }>()
    mocks.workerDisconnect.mockReturnValueOnce(reply.promise)
    const pending = disconnectSshHost({ gatewayWorkerId: 'gw', id: old.id, stopRemoteWorker })
    const edited = makeHost('h1', { generation: 2n, state: SshHostState.DISCONNECTED })
    edited.config!.displayName = 'Renamed'
    edited.config!.autoConnect = true
    sshHostsStore.setGatewayHosts('gw', [edited])
    reply.resolve({
      host: makeHost('h1', { generation: 2n, state: SshHostState.DISCONNECTED }),
    })
    await pending
    expect(sshHostsStore.hostById('gw', old.id)).toEqual(edited)
  })

  it('revokes a fresh key when the gateway definitively refuses reset admission', async () => {
    const host = makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'old' })
    host.status!.runtimeId = 'current'
    sshHostsStore.setGatewayHosts('gw', [host])
    const refusal = new ChannelError('rpc', 'target changed', { code: Code.FailedPrecondition })
    mocks.workerConnect.mockImplementationOnce(async (_, __, opts) => {
      opts.assertBeforeSend()
      throw refusal
    })
    await expect(connectSshHost({
      gatewayWorkerId: 'gw',
      id: 'h1',
      host,
      isLocalGateway: false,
      forceReconnect: true,
      registrationRecovery: 'confirmed',
      resetStaleRegistration: true,
      validateResetTarget: () => true,
    })).rejects.toBe(refusal)
    expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-1' })
  })

  it('auto-mints on explicit resetStaleRegistration when no key is supplied', async () => {
    const existing = makeHost('h1', { workerId: 'wrk-1', state: SshHostState.CONNECTED, generation: 1n })
    sshHostsStore.setGatewayHosts('gw-1', [existing])
    mocks.workerConnect.mockResolvedValueOnce({
      host: makeHost('h1', { workerId: '', state: SshHostState.CONNECTING, generation: 2n }),
    })

    await connectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h1',
      knownHubWorkerIds: new Set(['wrk-1']),
      resetStaleRegistration: true,
      isLocalGateway: false,
    })

    expect(mocks.createRegistrationKey).toHaveBeenCalledTimes(1)
    expect(mocks.workerConnect).toHaveBeenCalledWith(
      'gw-1',
      expect.objectContaining({
        options: expect.objectContaining({
          registrationKey: 'reg-key-1',
          resetStaleRegistration: true,
        }),
      }),
      {
        assertBeforeSend: expect.any(Function),
      },
    )
  })

  it.each([
    'dispatch',
    'connecting',
    'mint',
    'internal',
  ])('forces a separate request during %s without replaying or disconnecting', async (phase) => {
    const firstReply = deferred<{ host: SshHost }>()
    const key = deferred<{ registrationKey: string }>()
    const host = makeHost('h1', { workerId: 'w' })
    const params = {
      gatewayWorkerId: 'gw',
      id: 'h1',
      host,
      isLocalGateway: false,
      knownHubWorkerIds: new Set(['w']),
    }
    const started = vi.fn()
    if (phase === 'mint')
      mocks.createRegistrationKey.mockReturnValueOnce(key.promise)
    else
      mocks.workerConnect.mockReturnValueOnce(firstReply.promise)
    const first = connectSshHost({ ...params, forceMintKey: phase === 'mint', onAttempt: started })
    await flush()
    if (phase === 'connecting' || phase === 'internal') {
      firstReply.resolve({ host })
      await first
    }
    const internal = deferred<{ host: SshHost }>()
    if (phase === 'internal') {
      mocks.workerConnect.mockReturnValueOnce(internal.promise)
      sshHostsStore.setGatewayHosts('gw', [
        makeHost('h1', { state: SshHostState.ERROR, errorCode: SshErrorCode.REGISTRATION_REQUIRED }),
      ])
      await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(2))
      expect(mocks.workerConnect.mock.calls[1]![1].forceReconnect).toBeUndefined()
    }
    const before = mocks.workerConnect.mock.calls.length
    const replacement = makeHost('h1', { generation: 3n })
    mocks.workerConnect.mockResolvedValueOnce({ host: replacement })
    const forced = connectSshHost({ ...params, forceReconnect: true, onAttempt: started })
    await flush()
    expect(mocks.workerConnect).toHaveBeenCalledTimes(before + 1)
    expect(mocks.workerConnect).toHaveBeenLastCalledWith('gw', expect.objectContaining({
      id: 'h1',
      forceReconnect: true,
      options: expect.objectContaining({ registrationKey: '', waitBootstrapped: false }),
    }), {
      assertBeforeSend: expect.any(Function),
      retryUnavailable: false,
    })
    await forced
    expect(started).toHaveBeenCalledTimes(2)
    expect(started.mock.calls[0]![0]).not.toBe(started.mock.calls[1]![0])
    key.resolve({ registrationKey: 'late' })
    firstReply.resolve({ host })
    internal.resolve({
      host: makeHost('h1', { generation: 2n }),
    })
    if (phase === 'mint')
      await expect(first).rejects.toThrow(/superseded/)
    else
      await first
    await flush()
    expect(sshHostsStore.hostById('gw', 'h1')).toEqual(replacement)
    expect(mocks.workerDisconnect).not.toHaveBeenCalled()
  })

  it('propagates a forced Worker refusal and cancels the Desktop grant once', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      const err = new ChannelError('rpc', 'unavailable', { code: Code.Unavailable })
      mocks.workerConnect.mockRejectedValueOnce(err)
      await expect(connectSshHost({
        gatewayWorkerId: 'gw',
        id: 'h1',
        host: makeHost(),
        isLocalGateway: true,
        forceReconnect: true,
      })).rejects.toBe(err)
      expect(mocks.workerConnect.mock.calls[0]![2]).toEqual({
        assertBeforeSend: expect.any(Function),
        retryUnavailable: false,
      })
      expect(bridge.cancelSpy).toHaveBeenCalledOnce()
    }
    finally {
      bridge.restore()
    }
  })

  it('deduplicates non-superseding connectSshHost calls during dispatching and connecting without a second RPC', async () => {
    const connectDeferred = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockReturnValueOnce(connectDeferred.promise)

    const p1 = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', isLocalGateway: false })
    await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(1))

    // Second non-superseding call during dispatching awaits the same dispatchPromise.
    const p2 = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', isLocalGateway: false })
    expect(mocks.workerConnect).toHaveBeenCalledTimes(1)

    const connectingHost = makeHost('h1', { state: SshHostState.CONNECTING, generation: 2n })
    connectDeferred.resolve({ host: connectingHost })
    const [r1, r2] = await Promise.all([p1, p2])
    expect(r1).toBe(connectingHost)
    expect(r2).toBe(connectingHost)

    // Third non-superseding call while connecting returns active host without issuing a second RPC.
    const r3 = await connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', isLocalGateway: false })
    expect(r3.id).toBe('h1')
    expect(mocks.workerConnect).toHaveBeenCalledTimes(1)
  })

  it.each([
    'before',
    'during',
    'error',
    'newer',
    'superseded',
  ])('restores prior progress after displacement %s', async (order) => {
    const a = deferred<{ host: SshHost }>()
    const b = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
    const params = { gatewayWorkerId: 'gw', id: 'h1', isLocalGateway: false }
    const first = connectSshHost({ ...params, registrationKey: 'a' })
    await flush()
    if (order === 'before') {
      a.resolve({
        host: makeHost(),
      })
      await first
    }
    const second = connectSshHost({ ...params, registrationKey: 'b' })
    await flush()
    if (order === 'superseded') {
      b.resolve({
        host: makeHost('h1', { generation: 2n }),
      })
      await second
    }
    const latest = makeHost('h1', {
      state: order === 'error'
        ? SshHostState.ERROR
        : SshHostState.CONNECTED,
      workerId: 'w',
      generation: ['newer', 'superseded'].includes(order)
        ? 2n
        : 1n,
    })
    sshHostsStore.setGatewayHosts('gw', [latest])
    a.resolve({
      host: makeHost(),
    })
    await first
    if (order !== 'superseded') {
      b.reject(new Error('denied'))
      await expect(second).rejects.toThrow('denied')
    }
    await flush()
    expect(sshHostsStore.hostById('gw', 'h1')).toEqual(latest)
    if (order === 'error')
      expect(sshKeyLifecycle.stateOf('gw', 'h1')).toMatchObject({ kind: 'error' })
    else if (order === 'newer')
      expect(mocks.getWorker).not.toHaveBeenCalled()
    else
      expect(mocks.getWorker).toHaveBeenCalledExactlyOnceWith({ workerId: 'w' })
    expect(mocks.revokeRegistrationKey).toHaveBeenCalledTimes(2)
  })

  it('ignores a late NotFound for a superseded generation', async () => {
    const lookup = deferred<unknown>()
    mocks.getWorker.mockReturnValueOnce(lookup.promise)
    mocks.workerConnect.mockResolvedValueOnce({
      host: makeHost('h1', { workerId: 'old', state: SshHostState.CONNECTED }),
    })
    await connectSshHost({ gatewayWorkerId: 'gw', id: 'h1', isLocalGateway: false })
    sshHostsStore.setGatewayHosts('gw', [
      makeHost('h1', { workerId: 'new', state: SshHostState.CONNECTED, generation: 2n }),
    ])
    lookup.reject(new ConnectError('missing', Code.NotFound))
    await flush()
    expect(mocks.workerConnect).toHaveBeenCalledTimes(1)
    expect(mocks.getWorker).toHaveBeenCalledExactlyOnceWith({ workerId: 'old' })
  })

  it('restores prior attempt and revokes only newly minted key when superseding connectSshHost rejects', async () => {
    mocks.workerConnect.mockResolvedValueOnce({
      host: makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n }),
    })
    await connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', isLocalGateway: false })
    const firstAttemptId = sshKeyLifecycle.activeAttemptOf('gw-1', 'h1')?.attemptId

    mocks.workerConnect.mockRejectedValueOnce(new Error('trust check failed'))
    await expect(connectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h1',
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:bad',
      forceMintKey: true,
      isLocalGateway: false,
    })).rejects.toThrow('trust check failed')

    expect(sshKeyLifecycle.activeAttemptOf('gw-1', 'h1')?.attemptId).toBe(firstAttemptId)
    expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-2' })
  })

  it.each(['progress', 'restart'])('preserves pushed %s over delayed connect acknowledgments', async (kind) => {
    const reply = deferred<{ host: SshHost }>()
    const host = makeHost('h1', { generation: 4n })
    host.status!.runtimeId = 'first'
    sshHostsStore.setGatewayHosts('gw', [host])
    mocks.workerConnect.mockReturnValueOnce(reply.promise)
    const pending = connectSshHost({ gatewayWorkerId: 'gw', id: 'h1', isLocalGateway: false })
    await flush()
    const pushed = makeHost('h1', {
      stage: SshHostStage.UPLOADING_BINARY,
      generation: kind === 'restart'
        ? 1n
        : 5n,
    })
    pushed.status!.runtimeId = kind === 'restart'
      ? 'second'
      : 'first'
    pushed.status!.progressPercent = 64
    sshHostsStore.setGatewayHosts('gw', [pushed])
    host.status!.generation = 5n
    reply.resolve({ host })
    await pending
    expect(sshHostsStore.hostById('gw', 'h1')).toEqual(pushed)
    if (kind === 'restart')
      expect(sshKeyLifecycle.activeAttemptOf('gw', 'h1')).toBeUndefined()
  })

  it.each([
    { acknowledgmentRuntime: 'old', cold: false, removed: false },
    { acknowledgmentRuntime: 'replacement', cold: false, removed: false },
    { acknowledgmentRuntime: 'old', cold: true, removed: false },
    { acknowledgmentRuntime: 'replacement', cold: true, removed: false },
    { acknowledgmentRuntime: 'replacement', cold: false, removed: true },
  ] as const)('validates the $acknowledgmentRuntime runtime acknowledgment after a replacement push (cold: $cold, removed: $removed)', async ({ acknowledgmentRuntime, cold, removed }) => {
    const old = makeHost('h1', { workerId: 'old-worker', state: SshHostState.CONNECTED, generation: 9n })
    old.status!.runtimeId = 'old'
    sshHostsStore.setGatewayHosts('gw', [old])
    const admitted = makeHost('h1', { workerId: 'new-worker', state: SshHostState.CONNECTED, generation: 2n })
    admitted.status!.runtimeId = 'replacement'
    const snapshot = cold
      ? makeHost('h1', { state: SshHostState.DISCONNECTED, generation: 0n })
      : admitted
    const acknowledgment = deferred<{ host: SshHost }>()
    const dispatched = deferred<void>()
    const verified = deferred<{ worker: { online: boolean } }>()
    mocks.getWorker.mockReturnValue(verified.promise)
    mocks.workerConnect.mockImplementationOnce(() => {
      dispatched.resolve()
      return acknowledgment.promise
    })

    const pending = connectSshHost({
      gatewayWorkerId: 'gw',
      id: 'h1',
      isLocalGateway: false,
      forceReconnect: true,
      forceMintKey: true,
    })
    await dispatched.promise
    sshHostsStore.setGatewayHosts('gw', [snapshot])
    expect(sshKeyLifecycle.stateOf('gw', 'h1')).toBe('dispatching')
    expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
    if (removed)
      sshHostsStore.setGatewayHosts('gw', [])
    acknowledgment.resolve({
      host: acknowledgmentRuntime === 'old'
        ? old
        : admitted,
    })
    await pending

    const verifies = acknowledgmentRuntime === 'replacement' && !removed
    if (verifies) {
      expect(mocks.getWorker).toHaveBeenCalledExactlyOnceWith({ workerId: 'new-worker' })
      expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
      verified.resolve({
        worker: { online: true },
      })
      await flush()
      expect(sshKeyLifecycle.stateOf('gw', 'h1')).toEqual({ kind: 'verified', workerId: 'new-worker', online: true })
    }
    else {
      expect(mocks.getWorker).not.toHaveBeenCalled()
      expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-1' })
      expect(sshKeyLifecycle.activeAttemptOf('gw', 'h1')).toBeUndefined()
    }
    expect(sshHostsStore.hostById('gw', 'h1')?.status).toEqual(removed
      ? undefined
      : verifies
        ? admitted.status
        : snapshot.status)
  })

  it('merges fast push completions before commit without letting pre-connect store entries abort the attempt', async () => {
    // Pre-connect store holds generation=1n ERROR.
    sshHostsStore.setGatewayHosts('gw-1', [
      makeHost('h1', { state: SshHostState.ERROR, generation: 1n }),
    ])

    const connectDeferred = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockReturnValueOnce(connectDeferred.promise)

    const pending = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', isLocalGateway: false })
    await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(1))

    // Fast WatchWorkerPrivateEvents push arrives with generation=2n CONNECTED before unary returns.
    sshHostsStore.setGatewayHosts('gw-1', [
      makeHost('h1', { workerId: 'wrk-fast', state: SshHostState.CONNECTED, generation: 2n }),
    ])
    expect(sshKeyLifecycle.stateOf('gw-1', 'h1')).toBe('dispatching')

    // Unary returns generation=2n CONNECTING; upsertHost preserves CONNECTED and commit verifies wrk-fast.
    connectDeferred.resolve({
      host: makeHost('h1', { state: SshHostState.CONNECTING, generation: 2n }),
    })
    await pending
    await flush()

    expect(mocks.getWorker).toHaveBeenCalledWith({ workerId: 'wrk-fast' })
    expect(sshKeyLifecycle.stateOf('gw-1', 'h1')).toEqual({ kind: 'verified', workerId: 'wrk-fast' })
  })

  it('calls Hub deregisterWorker before workerSshHost.deleteSshHost and tolerates Code.NotFound on retry', async () => {
    const order: string[] = []
    mocks.deregisterWorker.mockImplementationOnce(async () => {
      order.push('deregister')
    })
    mocks.workerDelete.mockImplementationOnce(async () => {
      order.push('delete')
    })

    await deleteSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h1',
      workerId: 'wrk-1',
      deregisterWorker: true,
      stopRemoteWorker: true,
    })
    expect(order).toEqual(['deregister', 'delete'])
    expect(mocks.workerDelete).toHaveBeenCalledWith(
      'gw-1',
      { id: 'h1', stopRemoteWorker: true },
      { timeoutMs: 60_000 },
    )

    // Partial-failure retry where worker is already deregistered on Hub still deletes SSH host on gateway.
    mocks.deregisterWorker.mockRejectedValueOnce(new ConnectError('not found', Code.NotFound))
    mocks.workerDelete.mockResolvedValueOnce({})
    await deleteSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h1',
      workerId: 'wrk-1',
      deregisterWorker: true,
      stopRemoteWorker: false,
    })
    expect(mocks.workerDelete).toHaveBeenCalledTimes(2)
  })

  it('accepts the loss of the only copy only when the user did, and keeps the host after a refusal', async () => {
    const refused = new ConnectError('no other machine has a copy', Code.FailedPrecondition)
    mocks.deregisterWorker.mockRejectedValueOnce(refused)
    await expect(deleteSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', workerId: 'wrk-1' })).rejects.toBe(refused)
    expect(mocks.workerDelete).not.toHaveBeenCalled()
    mocks.deregisterWorker.mockResolvedValueOnce({})
    mocks.workerDelete.mockResolvedValueOnce({})
    await deleteSshHost({ gatewayWorkerId: 'gw-1', id: 'h1', workerId: 'wrk-1', acceptLastCopy: true })
    expect(mocks.deregisterWorker.mock.calls.map(([req]) => req)).toEqual([
      { workerId: 'wrk-1', acceptLastCopy: false },
      { workerId: 'wrk-1', acceptLastCopy: true },
    ])
    expect(mocks.workerDelete).toHaveBeenCalledOnce()
  })

  it('revokes freshly minted key and skips connect RPC when cancelHost races internalRetry key minting', async () => {
    const mintDeferred = deferred<{ registrationKey: string, expiresAt: ReturnType<typeof timestampFromDate> }>()
    const existing = makeHost('h-race', { workerId: 'wrk-existing', state: SshHostState.DISCONNECTED, generation: 0n })
    sshHostsStore.setGatewayHosts('gw-1', [existing])
    mocks.workerConnect.mockResolvedValueOnce({
      host: makeHost('h-race', { workerId: 'wrk-existing', state: SshHostState.CONNECTING, generation: 1n }),
    })
    await connectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-race',
      knownHubWorkerIds: new Set(['wrk-existing']),
      isLocalGateway: false,
    })
    mocks.workerConnect.mockClear()

    mocks.createRegistrationKey.mockReturnValueOnce(mintDeferred.promise)
    // Trigger REGISTRATION_REQUIRED internal retry while mint is held pending.
    sshKeyLifecycle.observeHostUpdate('gw-1', makeHost('h-race', {
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.REGISTRATION_REQUIRED,
      generation: 1n,
    }))
    await vi.waitFor(() => expect(mocks.createRegistrationKey).toHaveBeenCalledTimes(1))
    expect(sshKeyLifecycle.stateOf('gw-1', 'h-race')).toBe('retrying')

    // User cancels host mid-mint.
    sshKeyLifecycle.cancelHost('gw-1', 'h-race')
    expect(sshKeyLifecycle.stateOf('gw-1', 'h-race')).toBe('idle')

    mintDeferred.resolve({
      registrationKey: 'reg-raced',
      expiresAt: timestampFromDate(new Date(Date.now() + 5 * 60_000)),
    })
    await flush()

    expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-raced' })
    expect(mocks.workerConnect).not.toHaveBeenCalled()
    expect(sshKeyLifecycle.stateOf('gw-1', 'h-race')).toBe('idle')
  })

  it('skips upserting stale updateSshHost and disconnectSshHost replies after gateway removal or reset', async () => {
    const updateDeferred = deferred<{ host: SshHost }>()
    mocks.workerUpdate.mockReturnValueOnce(updateDeferred.promise)

    const pendingUpdate = updateSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-upd',
      config: { target: 'gpu-1' },
      isLocalGateway: false,
    })
    await vi.waitFor(() => expect(mocks.workerUpdate).toHaveBeenCalledTimes(1))

    // Gateway goes offline while updateSshHost is in flight.
    sshHostsStore.removeGateway('gw-1')

    updateDeferred.resolve({
      host: makeHost('h-upd'),
    })
    await pendingUpdate
    expect(sshHostsStore.hostById('gw-1', 'h-upd')).toBeUndefined()

    // Identity transition (reset) while disconnectSshHost is in flight.
    const disconnectDeferred = deferred<{ host: SshHost }>()
    mocks.workerDisconnect.mockReturnValueOnce(disconnectDeferred.promise)

    const pendingDisconnect = disconnectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-disc',
      stopRemoteWorker: true,
    })
    await vi.waitFor(() => expect(mocks.workerDisconnect).toHaveBeenCalledTimes(1))

    sshHostsStore.reset()

    disconnectDeferred.resolve({
      host: makeHost('h-disc', { state: SshHostState.DISCONNECTED }),
    })
    await pendingDisconnect
    expect(sshHostsStore.hostById('gw-1', 'h-disc')).toBeUndefined()
  })

  it('coalesces concurrent connectSshHost calls during key minting without minting or revoking a duplicate key', async () => {
    const mintDeferred = deferred<{ registrationKey: string, expiresAt: ReturnType<typeof timestampFromDate> }>()
    mocks.createRegistrationKey.mockReturnValueOnce(mintDeferred.promise)
    const connectDeferred = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockReturnValueOnce(connectDeferred.promise)

    const p1 = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-concurrent', isLocalGateway: false })
    const p2 = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-concurrent', isLocalGateway: false })

    await vi.waitFor(() => expect(mocks.createRegistrationKey).toHaveBeenCalledTimes(1))
    expect(mocks.createRegistrationKey).toHaveBeenCalledTimes(1)

    mintDeferred.resolve({
      registrationKey: 'reg-shared-1',
      expiresAt: timestampFromDate(new Date(Date.now() + 5 * 60_000)),
    })
    await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(1))

    const connectingHost = makeHost('h-concurrent', { state: SshHostState.CONNECTING, generation: 1n })
    connectDeferred.resolve({ host: connectingHost })
    const [r1, r2] = await Promise.all([p1, p2])

    expect(r1).toBe(connectingHost)
    expect(r2).toBe(connectingHost)
    expect(mocks.createRegistrationKey).toHaveBeenCalledTimes(1)
    expect(mocks.workerConnect).toHaveBeenCalledTimes(1)
    expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
  })

  it('skips upserting late connectSshHost and updateSshHost replies after deleteSshHost cancels the host', async () => {
    const existing = makeHost('h-del', { state: SshHostState.DISCONNECTED, generation: 1n })
    sshHostsStore.setGatewayHosts('gw-1', [existing])

    const connectDeferred = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockReturnValueOnce(connectDeferred.promise)
    mocks.workerDelete.mockResolvedValue({})

    const pendingConnect = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-del', isLocalGateway: false })
    await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(1))

    await deleteSshHost({ gatewayWorkerId: 'gw-1', id: 'h-del', deregisterWorker: false })
    sshHostsStore.removeHostLocal('gw-1', 'h-del')

    connectDeferred.resolve({
      host: makeHost('h-del', { state: SshHostState.CONNECTING, generation: 2n }),
    })
    await pendingConnect
    expect(sshHostsStore.hostById('gw-1', 'h-del')).toBeUndefined()

    // Same guard for updateSshHost racing deleteSshHost.
    sshHostsStore.setGatewayHosts('gw-1', [
      makeHost('h-del-upd', { state: SshHostState.DISCONNECTED, generation: 1n }),
    ])
    const updateDeferred = deferred<{ host: SshHost }>()
    mocks.workerUpdate.mockReturnValueOnce(updateDeferred.promise)

    const pendingUpdate = updateSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-del-upd',
      config: { target: 'gpu-updated' },
      isLocalGateway: false,
    })
    await vi.waitFor(() => expect(mocks.workerUpdate).toHaveBeenCalledTimes(1))

    await deleteSshHost({ gatewayWorkerId: 'gw-1', id: 'h-del-upd', deregisterWorker: false })
    sshHostsStore.removeHostLocal('gw-1', 'h-del-upd')

    updateDeferred.resolve({
      host: makeHost('h-del-upd', { state: SshHostState.DISCONNECTED, generation: 2n }),
    })
    await pendingUpdate
    expect(sshHostsStore.hostById('gw-1', 'h-del-upd')).toBeUndefined()

    // Same guard for disconnectSshHost racing deleteSshHost.
    sshHostsStore.setGatewayHosts('gw-1', [
      makeHost('h-del-disc', { state: SshHostState.CONNECTED, generation: 1n }),
    ])
    const disconnectDeferred = deferred<{ host: SshHost }>()
    mocks.workerDisconnect.mockReturnValueOnce(disconnectDeferred.promise)

    const pendingDisconnect = disconnectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-del-disc' })
    await vi.waitFor(() => expect(mocks.workerDisconnect).toHaveBeenCalledTimes(1))

    await deleteSshHost({ gatewayWorkerId: 'gw-1', id: 'h-del-disc', deregisterWorker: false })
    sshHostsStore.removeHostLocal('gw-1', 'h-del-disc')

    disconnectDeferred.resolve({
      host: makeHost('h-del-disc', { state: SshHostState.DISCONNECTED, generation: 2n }),
    })
    await pendingDisconnect
    expect(sshHostsStore.hostById('gw-1', 'h-del-disc')).toBeUndefined()
  })

  it('revokes unattached minted key and skips stale RPC when superseded during key minting', async () => {
    const firstMint = deferred<{ registrationKey: string, expiresAt: ReturnType<typeof timestampFromDate> }>()
    const secondMint = deferred<{ registrationKey: string, expiresAt: ReturnType<typeof timestampFromDate> }>()
    mocks.createRegistrationKey
      .mockReturnValueOnce(firstMint.promise)
      .mockReturnValueOnce(secondMint.promise)
    mocks.workerConnect.mockResolvedValueOnce({
      host: makeHost('h-sup-mint', { state: SshHostState.CONNECTING, generation: 2n }),
    })

    const first = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-sup-mint', isLocalGateway: false })
    const second = connectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-sup-mint',
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:trusted',
      forceMintKey: true,
      isLocalGateway: false,
    })

    // Superseding connect mints and dispatches first.
    secondMint.resolve({
      registrationKey: 'reg-sup-2',
      expiresAt: timestampFromDate(new Date(Date.now() + 5 * 60_000)),
    })
    const secondHost = await second
    expect(secondHost.status?.generation).toBe(2n)

    // Displaced first connect's mint resolves late -> must revoke its unused key and never send workerConnect.
    firstMint.resolve({
      registrationKey: 'reg-displaced-1',
      expiresAt: timestampFromDate(new Date(Date.now() + 5 * 60_000)),
    })
    await expect(first).rejects.toThrow(/canceled or superseded/)
    expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-displaced-1' })
    expect(mocks.workerConnect).toHaveBeenCalledTimes(1)
  })

  it('mints and cancels Desktop auth grants for local gateways while skipping remote and browser sessions', async () => {
    const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue({
      mode: 'tauri-desktop-solo',
      tunnels: true,
      localWorker: false,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: true,
      sshInteractiveAuth: true,
      seeThroughWindow: false,
    })
    let grantSeq = 0
    const beginSpy = vi.spyOn(platformBridgeModule.platformBridge, 'beginSshSignIn').mockImplementation(async () => ({
      grantId: `grant-${++grantSeq}`,
      expiresAtMs: Date.now() + 30_000,
    }))
    const cancelSpy = vi.spyOn(platformBridgeModule.platformBridge, 'cancelSshSignIn').mockResolvedValue(undefined)

    try {
      // 1. Local testSshHost with parkedSessionReady keeps the grant ID and does not cancel.
      mocks.workerTest.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: true,
          parkedSessionReady: true,
          parkedSessionExpiresAtMs: BigInt(Date.now() + 60_000),
        }),
      })
      const parked = await testSshHost({
        gatewayWorkerId: 'gw-local',
        config: {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          nonInteractiveOnly: true,
        },
        isLocalGateway: true,
      })
      expect(parked.desktopAuthGrantId).toBe('grant-1')
      expect(beginSpy).toHaveBeenLastCalledWith({
        gatewayWorkerId: 'gw-local',
        hostId: '',
        target: 'prod.example',
        action: 'test',
        user: 'alice',
        port: 2222,
      })
      expect(mocks.workerTest).toHaveBeenLastCalledWith(
        'gw-local',
        expect.objectContaining({
          desktopAuthGrantId: 'grant-1',
          config: expect.objectContaining({ nonInteractiveOnly: true }),
        }),
        { timeoutMs: 90_000 },
      )
      expect(cancelSpy).not.toHaveBeenCalled()

      // 2. Local testSshHost without parkedSessionReady cancels the grant with closeParkedTest=false.
      mocks.workerTest.mockResolvedValueOnce({
        result: create(SshTestResultSchema, { reachable: false, parkedSessionReady: false }),
      })
      const unparked = await testSshHost({
        gatewayWorkerId: 'gw-local',
        config: { target: 'prod.example' },
        isLocalGateway: true,
      })
      expect(unparked.desktopAuthGrantId).toBeUndefined()
      expect(cancelSpy).toHaveBeenLastCalledWith('grant-2', false)

      // 3. Local createSshHost adopting a parked Test mints ADOPT_TEST and cleans up with closeParkedTest=true in finally.
      mocks.workerCreate.mockResolvedValueOnce({
        host: makeHost('h-adopted', { state: SshHostState.CONNECTING, generation: 1n }),
      })
      await createSshHost({
        gatewayWorkerId: 'gw-local',
        config: {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          nonInteractiveOnly: true,
        },
        connectNow: true,
        isLocalGateway: true,
        linkedTestGrantId: 'grant-1',
      })
      expect(beginSpy).toHaveBeenLastCalledWith({
        gatewayWorkerId: 'gw-local',
        hostId: '',
        target: 'prod.example',
        action: 'adopt_test',
        linkedTestGrantId: 'grant-1',
        user: 'alice',
        port: 2222,
      })
      expect(mocks.workerCreate).toHaveBeenLastCalledWith(
        'gw-local',
        expect.objectContaining({
          config: expect.objectContaining({ nonInteractiveOnly: true }),
          options: expect.objectContaining({ desktopAuthGrantId: 'grant-3' }),
        }),
        undefined,
      )
      expect(cancelSpy).toHaveBeenLastCalledWith('grant-3', true)

      // 4. Remote gateway never mints a Desktop grant.
      beginSpy.mockClear()
      mocks.workerTest.mockResolvedValueOnce({
        result: create(SshTestResultSchema, { reachable: true }),
      })
      await testSshHost({
        gatewayWorkerId: 'gw-remote',
        config: { target: 'prod.example' },
        isLocalGateway: false,
      })
      expect(beginSpy).not.toHaveBeenCalled()

      // 5. Browser mode (sshInteractiveAuth: false) never mints a Desktop grant even if isLocalGateway is true.
      capsSpy.mockReturnValue({
        mode: 'web',
        tunnels: false,
        localWorker: false,
        appControl: false,
        windowControl: false,
        systemPermissions: false,
        localSolo: false,
        sshInteractiveAuth: false,
        seeThroughWindow: false,
      })
      mocks.workerTest.mockResolvedValueOnce({
        result: create(SshTestResultSchema, { reachable: true }),
      })
      await testSshHost({
        gatewayWorkerId: 'gw-local',
        config: { target: 'prod.example' },
        isLocalGateway: true,
      })
      expect(beginSpy).not.toHaveBeenCalled()
    }
    finally {
      capsSpy.mockRestore()
      beginSpy.mockRestore()
      cancelSpy.mockRestore()
    }
  })

  it('preserves active lifecycle on non-connection updateSshHost and adopts parked Test atomically on connectNow', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      // Seed an active connecting attempt with a live registration key.
      const connecting = makeHost('h-edit', { state: SshHostState.CONNECTING, generation: 1n })
      sshHostsStore.setGatewayHosts('gw-local', [connecting])
      const handle = sshKeyLifecycle.trackAttempt('gw-local', 'h-edit', {
        registrationKey: 'live-reg-key',
        expiresAt: Date.now() + 300_000,
      })
      handle.commit(connecting)

      // Non-connection edit with connectNow: false returns CONNECTING (generation: 1n) -> keeps lifecycle and live-reg-key.
      mocks.workerUpdate.mockResolvedValueOnce({
        host: makeHost('h-edit', { state: SshHostState.CONNECTING, generation: 1n }),
      })
      await updateSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-edit',
        config: { target: 'gpu-box', displayName: 'Renamed', nonInteractiveOnly: true },
        connectNow: false,
        isLocalGateway: true,
      })
      expect(mocks.workerUpdate).toHaveBeenLastCalledWith(
        'gw-local',
        expect.objectContaining({
          id: 'h-edit',
          connectNow: false,
          config: expect.objectContaining({ nonInteractiveOnly: true }),
        }),
      )
      expect(mocks.workerUpdate.mock.calls[0]?.[1]).not.toHaveProperty('options')
      expect(mocks.revokeRegistrationKey).not.toHaveBeenCalled()
      expect(sshKeyLifecycle.activeAttemptOf('gw-local', 'h-edit')).toBeDefined()

      // Atomic connectNow edit with linkedTestGrantId mints a fresh key + ADOPT_TEST grant,
      // passes both in UpdateSshHostRequest.options, commits the new generation, and revokes the replaced key.
      const reconnecting = makeHost('h-edit', {
        target: 'gpu-box-2',
        user: 'alice',
        port: 2222,
        state: SshHostState.CONNECTING,
        generation: 2n,
      })
      mocks.workerUpdate.mockResolvedValueOnce({ host: reconnecting })
      const updated = await updateSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-edit',
        config: { target: 'gpu-box-2', user: 'alice', port: 2222 },
        connectNow: true,
        isLocalGateway: true,
        linkedTestGrantId: 'grant-test-1',
      })
      expect(updated.status?.generation).toBe(2n)
      expect(bridge.beginSpy).toHaveBeenCalledExactlyOnceWith({
        gatewayWorkerId: 'gw-local',
        hostId: 'h-edit',
        target: 'gpu-box-2',
        user: 'alice',
        port: 2222,
        action: 'adopt_test',
        linkedTestGrantId: 'grant-test-1',
      })
      expect(mocks.workerUpdate).toHaveBeenLastCalledWith(
        'gw-local',
        expect.objectContaining({
          id: 'h-edit',
          connectNow: true,
          options: expect.objectContaining({
            waitBootstrapped: false,
            registrationKey: 'reg-key-1',
            desktopAuthGrantId: 'grant-1',
          }),
        }),
        {
          assertBeforeSend: expect.any(Function),
        },
      )
      expect(mocks.workerConnect).not.toHaveBeenCalled()
      expect(mocks.revokeRegistrationKey).toHaveBeenCalledWith({ registrationKey: 'live-reg-key' })
      expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-1', true)
      expect(sshKeyLifecycle.activeAttemptOf('gw-local', 'h-edit')?.phase).toBe('connecting')
      expect(sshHostsStore.hostById('gw-local', 'h-edit')?.config?.target).toBe('gpu-box-2')
    }
    finally {
      bridge.restore()
    }
  })

  it('auto-mints keys on atomic updateSshHost only when needed, passes trust timeout, and rolls back on failure', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      const existing = makeHost('h-upd-conn', {
        workerId: 'wrk-known',
        target: 'prod.example',
        state: SshHostState.DISCONNECTED,
        generation: 2n,
      })
      sshHostsStore.setGatewayHosts('gw-local', [existing])

      // 1. Display-name-only atomic updateSshHost with a known Hub worker skips minting a registration key.
      mocks.workerUpdate.mockResolvedValueOnce({
        host: makeHost('h-upd-conn', {
          workerId: 'wrk-known',
          target: 'prod.example',
          state: SshHostState.CONNECTING,
          generation: 3n,
        }),
      })
      await updateSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-upd-conn',
        config: { target: 'prod.example', displayName: 'Renamed Only' },
        connectNow: true,
        knownHubWorkerIds: new Set(['wrk-known']),
        isLocalGateway: true,
      })
      expect(mocks.createRegistrationKey).not.toHaveBeenCalled()
      expect(mocks.workerUpdate).toHaveBeenLastCalledWith(
        'gw-local',
        expect.objectContaining({
          id: 'h-upd-conn',
          connectNow: true,
          options: expect.objectContaining({
            registrationKey: '',
            desktopAuthGrantId: 'grant-1',
          }),
        }),
        {
          assertBeforeSend: expect.any(Function),
        },
      )
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-1', false)
      const activeBeforeFail = sshKeyLifecycle.activeAttemptOf('gw-local', 'h-upd-conn')?.attemptId

      // 2. Connection-field atomic updateSshHost with trustHostKey auto-mints a key, sets 90s timeout,
      // and on RPC rejection revokes the minted key, restores prior attempt, and cancels the ADOPT_TEST grant.
      mocks.workerUpdate.mockRejectedValueOnce(new Error('duplicate target'))
      await expect(updateSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-upd-conn',
        config: { target: 'new-prod.example', port: 2222 },
        connectNow: true,
        trustHostKey: true,
        expectedHostKeyFingerprint: 'SHA256:upd-fp',
        knownHubWorkerIds: new Set(['wrk-known']),
        isLocalGateway: true,
        linkedTestGrantId: 'grant-parked-upd',
      })).rejects.toThrow('duplicate target')
      expect(mocks.workerUpdate).toHaveBeenLastCalledWith(
        'gw-local',
        expect.objectContaining({
          id: 'h-upd-conn',
          connectNow: true,
          options: expect.objectContaining({
            trustHostKey: true,
            expectedHostKeyFingerprint: 'SHA256:upd-fp',
            registrationKey: 'reg-key-1',
            desktopAuthGrantId: 'grant-2',
          }),
        }),
        {
          assertBeforeSend: expect.any(Function),
          timeoutMs: 90_000,
        },
      )
      expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-1' })
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-2', true)
      expect(sshKeyLifecycle.activeAttemptOf('gw-local', 'h-upd-conn')?.attemptId).toBe(activeBeforeFail)

      // 3. Early failures before beginSshSignIn completes cancel linkedTestGrantId with closeParkedTest=true.
      bridge.cancelSpy.mockClear()
      mocks.createRegistrationKey.mockRejectedValueOnce(new Error('update key mint failed'))
      await expect(updateSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-upd-conn',
        config: { target: 'another.example' },
        connectNow: true,
        isLocalGateway: true,
        linkedTestGrantId: 'grant-parked-upd-key',
      })).rejects.toThrow('update key mint failed')
      expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-parked-upd-key', true)

      bridge.cancelSpy.mockClear()
      bridge.beginSpy.mockRejectedValueOnce(new Error('update adopt grant failed'))
      await expect(updateSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-upd-conn',
        config: { target: 'another.example' },
        connectNow: true,
        isLocalGateway: true,
        linkedTestGrantId: 'grant-parked-upd-begin',
      })).rejects.toThrow('update adopt grant failed')
      expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-parked-upd-begin', true)
      expect(mocks.revokeRegistrationKey).toHaveBeenCalledWith({ registrationKey: 'reg-key-2' })
    }
    finally {
      bridge.restore()
    }
  })

  it('cancels Desktop auth grants on testSshHost and createSshHost RPC failures without masking errors', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      // 1. testSshHost RPC rejection cancels the TEST grant with closeParkedTest=true and never masks the error.
      mocks.workerTest.mockRejectedValueOnce(new Error('ssh test rpc failed'))
      bridge.cancelSpy.mockRejectedValueOnce(new Error('cancel failed'))
      await expect(testSshHost({
        gatewayWorkerId: 'gw-local',
        config: { target: 'prod.example', user: 'alice', port: 2222 },
        isLocalGateway: true,
      })).rejects.toThrow('ssh test rpc failed')
      expect(bridge.beginSpy).toHaveBeenLastCalledWith({
        gatewayWorkerId: 'gw-local',
        hostId: '',
        target: 'prod.example',
        action: 'test',
        user: 'alice',
        port: 2222,
      })
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-1', true)

      // 2. createSshHost RPC rejection with linkedTestGrantId cancels ADOPT_TEST grant with closeParkedTest=true.
      mocks.workerCreate.mockRejectedValueOnce(new Error('adopt create rpc failed'))
      await expect(createSshHost({
        gatewayWorkerId: 'gw-local',
        config: { target: 'prod.example', user: 'alice', port: 2222 },
        connectNow: true,
        isLocalGateway: true,
        linkedTestGrantId: 'grant-parked-1',
      })).rejects.toThrow('adopt create rpc failed')
      expect(bridge.beginSpy).toHaveBeenLastCalledWith({
        gatewayWorkerId: 'gw-local',
        hostId: '',
        target: 'prod.example',
        action: 'adopt_test',
        linkedTestGrantId: 'grant-parked-1',
        user: 'alice',
        port: 2222,
      })
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-2', true)

      // 3. createSshHost RPC rejection without linkedTestGrantId cancels CONNECT grant with closeParkedTest=false.
      mocks.workerCreate.mockRejectedValueOnce(new Error('plain create rpc failed'))
      await expect(createSshHost({
        gatewayWorkerId: 'gw-local',
        config: { target: 'prod.example', user: 'alice', port: 2222 },
        connectNow: true,
        isLocalGateway: true,
      })).rejects.toThrow('plain create rpc failed')
      expect(bridge.beginSpy).toHaveBeenLastCalledWith({
        gatewayWorkerId: 'gw-local',
        hostId: '',
        target: 'prod.example',
        action: 'connect',
        user: 'alice',
        port: 2222,
      })
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-3', false)

      // 4. Non-local createSshHost never mints or cancels a Desktop grant.
      bridge.beginSpy.mockClear()
      bridge.cancelSpy.mockClear()
      mocks.workerCreate.mockResolvedValueOnce({
        host: makeHost('h-remote-create', { state: SshHostState.CONNECTING, generation: 1n }),
      })
      await createSshHost({
        gatewayWorkerId: 'gw-remote',
        config: { target: 'prod.example', user: 'alice', port: 2222 },
        connectNow: true,
        isLocalGateway: false,
      })
      expect(bridge.beginSpy).not.toHaveBeenCalled()
      expect(bridge.cancelSpy).not.toHaveBeenCalled()
      expect(mocks.workerCreate).toHaveBeenLastCalledWith(
        'gw-remote',
        expect.objectContaining({
          options: expect.objectContaining({ desktopAuthGrantId: '' }),
        }),
        undefined,
      )
    }
    finally {
      bridge.restore()
    }
  })

  it('mints and cancels Desktop auth grants on connectSshHost for local gateways and skips remote gateways', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      // 1. Plain local connectSshHost (no linkedTestGrantId) mints CONNECT and cancels with closeParkedTest=false.
      sshHostsStore.setGatewayHosts('gw-local', [
        makeHost('h-conn', {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          state: SshHostState.DISCONNECTED,
          generation: 0n,
        }),
      ])
      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-conn', {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          state: SshHostState.CONNECTING,
          generation: 1n,
        }),
      })
      await connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-conn',
        isLocalGateway: true,
      })
      expect(bridge.beginSpy).toHaveBeenLastCalledWith({
        gatewayWorkerId: 'gw-local',
        hostId: 'h-conn',
        target: 'prod.example',
        action: 'connect',
        user: 'alice',
        port: 2222,
      })
      expect(mocks.workerConnect).toHaveBeenLastCalledWith(
        'gw-local',
        expect.objectContaining({
          id: 'h-conn',
          options: expect.objectContaining({ desktopAuthGrantId: 'grant-1' }),
        }),
        {
          assertBeforeSend: expect.any(Function),
        },
      )
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-1', false)

      // 2. Local connectSshHost RPC rejection cancels the CONNECT grant with closeParkedTest=false and rolls back.
      sshHostsStore.setGatewayHosts('gw-local', [
        makeHost('h-conn-fail', {
          target: 'fail.example',
          user: 'bob',
          port: 2200,
          state: SshHostState.DISCONNECTED,
          generation: 0n,
        }),
      ])
      mocks.workerConnect.mockRejectedValueOnce(new Error('connect rpc failed'))
      await expect(connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-conn-fail',
        isLocalGateway: true,
      })).rejects.toThrow('connect rpc failed')
      expect(bridge.beginSpy).toHaveBeenLastCalledWith({
        gatewayWorkerId: 'gw-local',
        hostId: 'h-conn-fail',
        target: 'fail.example',
        action: 'connect',
        user: 'bob',
        port: 2200,
      })
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-2', false)
      expect(sshKeyLifecycle.activeAttemptOf('gw-local', 'h-conn-fail')).toBeUndefined()

      // 3. Non-local connectSshHost skips beginSshSignIn and sends an empty desktopAuthGrantId.
      bridge.beginSpy.mockClear()
      bridge.cancelSpy.mockClear()
      sshHostsStore.setGatewayHosts('gw-remote', [
        makeHost('h-conn-remote', {
          target: 'remote.example',
          user: 'carol',
          port: 2222,
          state: SshHostState.DISCONNECTED,
          generation: 0n,
        }),
      ])
      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-conn-remote', {
          target: 'remote.example',
          user: 'carol',
          port: 2222,
          state: SshHostState.CONNECTING,
          generation: 1n,
        }),
      })
      await connectSshHost({
        gatewayWorkerId: 'gw-remote',
        id: 'h-conn-remote',
        isLocalGateway: false,
      })
      expect(bridge.beginSpy).not.toHaveBeenCalled()
      expect(bridge.cancelSpy).not.toHaveBeenCalled()
      expect(mocks.workerConnect).toHaveBeenLastCalledWith(
        'gw-remote',
        expect.objectContaining({
          id: 'h-conn-remote',
          options: expect.objectContaining({ desktopAuthGrantId: '' }),
        }),
        {
          assertBeforeSend: expect.any(Function),
        },
      )
    }
    finally {
      bridge.restore()
    }
  })

  it.each(['ordinary', 'confirmed', 'internal'] as const)('stops the %s connection before creating a Desktop grant when the relay refuses during key mint', async (path) => {
    const bridge = mockDesktopSshAuthBridge()
    const gatewayWorkerId = 'gw-local'
    const id = 'h'
    const host = makeHost(id, {
      workerId: path === 'ordinary'
        ? ''
        : 'remote',
      state: path === 'confirmed'
        ? SshHostState.CONNECTED
        : SshHostState.CONNECTING,
    })
    host.status!.runtimeId = 'runtime'
    sshHostsStore.setGatewayHosts(gatewayWorkerId, [host])
    const params = {
      gatewayWorkerId,
      id,
      host,
      isLocalGateway: true,
    }
    const returnedKey = deferred<{ registrationKey: string }>()
    const mintStarted = deferred<void>()
    mocks.createRegistrationKey.mockImplementationOnce(() => {
      mintStarted.resolve()
      return returnedKey.promise
    })
    try {
      let pending: Promise<SshHost> | undefined
      if (path === 'internal') {
        mocks.workerConnect.mockResolvedValueOnce({ host })
        await connectSshHost({ ...params, registrationRecovery: 'confirm' })
        bridge.beginSpy.mockClear()
        bridge.cancelSpy.mockClear()
        mocks.workerConnect.mockClear()
        sshHostsStore.upsertHost(gatewayWorkerId, {
          ...host,
          status: {
            ...host.status!,
            state: SshHostState.ERROR,
            errorCode: SshErrorCode.REGISTRATION_REQUIRED,
          },
        })
      }
      else if (path === 'confirmed') {
        pending = connectSshHost({
          ...params,
          registrationRecovery: 'confirmed',
          forceReconnect: true,
          resetStaleRegistration: true,
          validateResetTarget: () => !mocks.fatalCloseInfo(),
        })
      }
      else {
        pending = connectSshHost({ ...params, registrationRecovery: 'confirm', linkedTestGrantId: 'parked' })
      }
      const failure = pending?.catch((err: unknown) => err)
      await mintStarted.promise
      mocks.fatalCloseInfo.mockReturnValue({ code: 4003, reason: 'refused' })
      returnedKey.resolve({ registrationKey: 'unused' })
      if (failure)
        expect(await failure).toBeInstanceOf(Error)
      else
        await vi.waitFor(() => expect(sshKeyLifecycle.stateOf(gatewayWorkerId, id)).toMatchObject({ kind: 'error' }))
      expect(bridge.beginSpy).not.toHaveBeenCalled()
      expect(mocks.workerConnect).not.toHaveBeenCalled()
      expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'unused' })
      if (path === 'ordinary')
        expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('parked', true)
      else
        expect(bridge.cancelSpy).not.toHaveBeenCalled()
    }
    finally {
      bridge.restore()
    }
  })

  it('mints and cancels Desktop auth grants on REGISTRATION_REQUIRED retries for local gateways only', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      // 1. Local gateway REGISTRATION_REQUIRED retry mints a fresh CONNECT grant, passes it on retry RPC, and cancels it.
      sshHostsStore.setGatewayHosts('gw-local', [
        makeHost('h-retry', {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          workerId: 'wrk-existing',
          state: SshHostState.DISCONNECTED,
          generation: 0n,
        }),
      ])
      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-retry', {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          workerId: 'wrk-existing',
          state: SshHostState.CONNECTING,
          generation: 1n,
        }),
      })
      await connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-retry',
        knownHubWorkerIds: new Set(['wrk-existing']),
        isLocalGateway: true,
      })
      bridge.beginSpy.mockClear()
      bridge.cancelSpy.mockClear()
      mocks.workerConnect.mockClear()

      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-retry', {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          state: SshHostState.CONNECTING,
          generation: 2n,
        }),
      })
      sshHostsStore.upsertHost('gw-local', makeHost('h-retry', {
        target: 'prod.example',
        user: 'alice',
        port: 2222,
        state: SshHostState.ERROR,
        errorCode: SshErrorCode.REGISTRATION_REQUIRED,
        generation: 1n,
      }))
      await vi.waitFor(() => expect(bridge.cancelSpy).toHaveBeenCalledTimes(1))
      expect(bridge.beginSpy).toHaveBeenCalledExactlyOnceWith({
        gatewayWorkerId: 'gw-local',
        hostId: 'h-retry',
        target: 'prod.example',
        action: 'connect',
        user: 'alice',
        port: 2222,
      })
      expect(mocks.workerConnect).toHaveBeenCalledExactlyOnceWith(
        'gw-local',
        expect.objectContaining({
          id: 'h-retry',
          options: expect.objectContaining({
            desktopAuthGrantId: 'grant-2',
            registrationKey: 'reg-key-1',
          }),
        }),
        {
          assertBeforeSend: expect.any(Function),
        },
      )
      expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-2', false)

      // 2. Local gateway retry RPC failure still cancels the retry grant with closeParkedTest=false.
      sshHostsStore.setGatewayHosts('gw-local', [
        makeHost('h-retry-err', {
          target: 'err.example',
          user: 'bob',
          port: 2200,
          workerId: 'wrk-existing',
          state: SshHostState.DISCONNECTED,
          generation: 0n,
        }),
      ])
      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-retry-err', {
          target: 'err.example',
          user: 'bob',
          port: 2200,
          workerId: 'wrk-existing',
          state: SshHostState.CONNECTING,
          generation: 1n,
        }),
      })
      await connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-retry-err',
        knownHubWorkerIds: new Set(['wrk-existing']),
        isLocalGateway: true,
      })
      bridge.beginSpy.mockClear()
      bridge.cancelSpy.mockClear()
      mocks.workerConnect.mockClear()

      mocks.workerConnect.mockRejectedValueOnce(new Error('retry connect rpc failed'))
      sshHostsStore.upsertHost('gw-local', makeHost('h-retry-err', {
        target: 'err.example',
        user: 'bob',
        port: 2200,
        state: SshHostState.ERROR,
        errorCode: SshErrorCode.REGISTRATION_REQUIRED,
        generation: 1n,
      }))
      await vi.waitFor(() => expect(bridge.cancelSpy).toHaveBeenCalledTimes(1))
      expect(bridge.beginSpy).toHaveBeenCalledExactlyOnceWith({
        gatewayWorkerId: 'gw-local',
        hostId: 'h-retry-err',
        target: 'err.example',
        action: 'connect',
        user: 'bob',
        port: 2200,
      })
      expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-4', false)
      await vi.waitFor(() => expect(sshKeyLifecycle.stateOf('gw-local', 'h-retry-err')).toEqual(
        expect.objectContaining({
          kind: 'error',
          errorMessage: 'retry connect rpc failed',
        }),
      ))

      // 3. Non-local gateway REGISTRATION_REQUIRED retry skips beginSshSignIn and sends empty desktopAuthGrantId.
      sshHostsStore.setGatewayHosts('gw-remote', [
        makeHost('h-retry-remote', {
          target: 'remote.example',
          user: 'carol',
          port: 2222,
          workerId: 'wrk-existing',
          state: SshHostState.DISCONNECTED,
          generation: 0n,
        }),
      ])
      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-retry-remote', {
          target: 'remote.example',
          user: 'carol',
          port: 2222,
          workerId: 'wrk-existing',
          state: SshHostState.CONNECTING,
          generation: 1n,
        }),
      })
      await connectSshHost({
        gatewayWorkerId: 'gw-remote',
        id: 'h-retry-remote',
        knownHubWorkerIds: new Set(['wrk-existing']),
        isLocalGateway: false,
      })
      bridge.beginSpy.mockClear()
      bridge.cancelSpy.mockClear()
      mocks.workerConnect.mockClear()

      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-retry-remote', {
          target: 'remote.example',
          user: 'carol',
          port: 2222,
          state: SshHostState.CONNECTING,
          generation: 2n,
        }),
      })
      sshHostsStore.upsertHost('gw-remote', makeHost('h-retry-remote', {
        target: 'remote.example',
        user: 'carol',
        port: 2222,
        state: SshHostState.ERROR,
        errorCode: SshErrorCode.REGISTRATION_REQUIRED,
        generation: 1n,
      }))
      await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(1))
      await flush()
      expect(bridge.beginSpy).not.toHaveBeenCalled()
      expect(bridge.cancelSpy).not.toHaveBeenCalled()
      expect(mocks.workerConnect).toHaveBeenCalledExactlyOnceWith(
        'gw-remote',
        expect.objectContaining({
          id: 'h-retry-remote',
          options: expect.objectContaining({ desktopAuthGrantId: '' }),
        }),
        {
          assertBeforeSend: expect.any(Function),
        },
      )
    }
    finally {
      bridge.restore()
    }
  })

  it('bypasses active-attempt coalescing when connectSshHost carries linkedTestGrantId', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      // 1. Active connecting attempt: plain connectSshHost coalesces, while linkedTestGrantId dispatches a fresh ADOPT_TEST RPC.
      sshHostsStore.setGatewayHosts('gw-local', [
        makeHost('h-active', {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          state: SshHostState.DISCONNECTED,
          generation: 0n,
        }),
      ])
      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-active', {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          state: SshHostState.CONNECTING,
          generation: 1n,
        }),
      })
      await connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-active',
        isLocalGateway: true,
      })
      expect(sshKeyLifecycle.activeAttemptOf('gw-local', 'h-active')?.phase).toBe('connecting')
      bridge.beginSpy.mockClear()
      bridge.cancelSpy.mockClear()
      mocks.workerConnect.mockClear()

      await connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-active',
        isLocalGateway: true,
      })
      expect(bridge.beginSpy).not.toHaveBeenCalled()
      expect(mocks.workerConnect).not.toHaveBeenCalled()

      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-active', {
          target: 'prod.example',
          user: 'alice',
          port: 2222,
          state: SshHostState.CONNECTING,
          generation: 2n,
        }),
      })
      const adopted = await connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-active',
        isLocalGateway: true,
        linkedTestGrantId: 'grant-test-connecting',
      })
      expect(adopted.status?.generation).toBe(2n)
      expect(bridge.beginSpy).toHaveBeenCalledExactlyOnceWith({
        gatewayWorkerId: 'gw-local',
        hostId: 'h-active',
        target: 'prod.example',
        action: 'adopt_test',
        linkedTestGrantId: 'grant-test-connecting',
        user: 'alice',
        port: 2222,
      })
      expect(mocks.workerConnect).toHaveBeenCalledExactlyOnceWith(
        'gw-local',
        expect.objectContaining({
          id: 'h-active',
          options: expect.objectContaining({ desktopAuthGrantId: 'grant-2' }),
        }),
        {
          assertBeforeSend: expect.any(Function),
        },
      )
      expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-2', true)

      // 2. Active dispatching attempt: linkedTestGrantId bypasses the in-flight dispatchPromise and dispatches a second RPC.
      sshHostsStore.setGatewayHosts('gw-local', [
        makeHost('h-dispatch', {
          target: 'dispatch.example',
          user: 'bob',
          port: 2200,
          state: SshHostState.DISCONNECTED,
          generation: 0n,
        }),
      ])
      const firstConnect = deferred<{ host: SshHost }>()
      mocks.workerConnect.mockClear()
      mocks.workerConnect.mockReturnValueOnce(firstConnect.promise)

      const pendingFirst = connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-dispatch',
        isLocalGateway: true,
      })
      await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(1))
      expect(sshKeyLifecycle.activeAttemptOf('gw-local', 'h-dispatch')?.phase).toBe('dispatching')

      bridge.beginSpy.mockClear()
      bridge.cancelSpy.mockClear()
      mocks.workerConnect.mockResolvedValueOnce({
        host: makeHost('h-dispatch', {
          target: 'dispatch.example',
          user: 'bob',
          port: 2200,
          state: SshHostState.CONNECTING,
          generation: 2n,
        }),
      })
      const adoptedWhileDispatching = await connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-dispatch',
        isLocalGateway: true,
        linkedTestGrantId: 'grant-test-dispatching',
      })
      expect(adoptedWhileDispatching.status?.generation).toBe(2n)
      expect(bridge.beginSpy).toHaveBeenCalledExactlyOnceWith({
        gatewayWorkerId: 'gw-local',
        hostId: 'h-dispatch',
        target: 'dispatch.example',
        action: 'adopt_test',
        linkedTestGrantId: 'grant-test-dispatching',
        user: 'bob',
        port: 2200,
      })
      expect(mocks.workerConnect).toHaveBeenCalledTimes(2)
      expect(mocks.workerConnect).toHaveBeenLastCalledWith(
        'gw-local',
        expect.objectContaining({
          id: 'h-dispatch',
          options: expect.objectContaining({ desktopAuthGrantId: 'grant-4' }),
        }),
        {
          assertBeforeSend: expect.any(Function),
        },
      )
      expect(bridge.cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-4', true)

      firstConnect.resolve({
        host: makeHost('h-dispatch', {
          target: 'dispatch.example',
          user: 'bob',
          port: 2200,
          state: SshHostState.CONNECTING,
          generation: 1n,
        }),
      })
      await pendingFirst
      expect(bridge.cancelSpy).toHaveBeenCalledWith('grant-3', false)
    }
    finally {
      bridge.restore()
    }
  })

  it('cancels linkedTestGrantId with closeParkedTest=true when createSshHost or connectSshHost fails before minting an adopt grant', async () => {
    const bridge = mockDesktopSshAuthBridge()
    try {
      // 1. createSshHost fails during beginSshSignIn before desktopAuthGrantId is minted.
      bridge.beginSpy.mockRejectedValueOnce(new Error('sidecar grant failed'))
      await expect(createSshHost({
        gatewayWorkerId: 'gw-local',
        config: { target: 'prod.example' },
        connectNow: true,
        isLocalGateway: true,
        linkedTestGrantId: 'grant-parked-create-begin',
      })).rejects.toThrow('sidecar grant failed')
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-parked-create-begin', true)

      // 2. createSshHost fails during mintRegistrationKey before entering beginSshSignIn.
      bridge.cancelSpy.mockClear()
      mocks.createRegistrationKey.mockRejectedValueOnce(new Error('hub key mint failed'))
      await expect(createSshHost({
        gatewayWorkerId: 'gw-local',
        config: { target: 'prod.example' },
        connectNow: true,
        isLocalGateway: true,
        linkedTestGrantId: 'grant-parked-create-key',
      })).rejects.toThrow('hub key mint failed')
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-parked-create-key', true)

      // 3. connectSshHost fails during beginSshSignIn before desktopAuthGrantId is minted.
      bridge.cancelSpy.mockClear()
      sshHostsStore.setGatewayHosts('gw-local', [
        makeHost('h-early-fail', { target: 'prod.example', state: SshHostState.DISCONNECTED, generation: 0n }),
      ])
      bridge.beginSpy.mockRejectedValueOnce(new Error('adopt grant rejected'))
      await expect(connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-early-fail',
        isLocalGateway: true,
        linkedTestGrantId: 'grant-parked-connect-begin',
      })).rejects.toThrow('adopt grant rejected')
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-parked-connect-begin', true)

      // 4. connectSshHost fails during mintRegistrationKey before beginSshSignIn.
      bridge.cancelSpy.mockClear()
      mocks.createRegistrationKey.mockRejectedValueOnce(new Error('connect key mint failed'))
      await expect(connectSshHost({
        gatewayWorkerId: 'gw-local',
        id: 'h-early-fail',
        isLocalGateway: true,
        linkedTestGrantId: 'grant-parked-connect-key',
      })).rejects.toThrow('connect key mint failed')
      expect(bridge.cancelSpy).toHaveBeenLastCalledWith('grant-parked-connect-key', true)
    }
    finally {
      bridge.restore()
    }
  })

  it('enforces monotonic generations on updateSshHost replies without allowGenerationReset', async () => {
    const existing = makeHost('h-monotonic', {
      target: 'old.example',
      state: SshHostState.CONNECTED,
      generation: 4n,
    })
    sshHostsStore.setGatewayHosts('gw-1', [existing])

    // Active connection-field edit with connectNow: false: backend bumps generation monotonically to 5n.
    mocks.workerUpdate.mockResolvedValueOnce({
      host: makeHost('h-monotonic', {
        target: 'new.example',
        state: SshHostState.CONNECTING,
        generation: 5n,
      }),
    })
    await updateSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-monotonic',
      config: { target: 'new.example' },
      connectNow: false,
      isLocalGateway: false,
    })
    expect(sshHostsStore.hostById('gw-1', 'h-monotonic')?.config?.target).toBe('new.example')
    expect(sshHostsStore.hostById('gw-1', 'h-monotonic')?.status?.state).toBe(SshHostState.CONNECTING)
    expect(sshHostsStore.hostById('gw-1', 'h-monotonic')?.status?.generation).toBe(5n)

    // Inactive edit with monotonically higher generation 6n updates to DISCONNECTED cleanly.
    mocks.workerUpdate.mockResolvedValueOnce({
      host: makeHost('h-monotonic', {
        target: 'newer.example',
        state: SshHostState.DISCONNECTED,
        generation: 6n,
      }),
    })
    await updateSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-monotonic',
      config: { target: 'newer.example' },
      connectNow: false,
      isLocalGateway: false,
    })
    expect(sshHostsStore.hostById('gw-1', 'h-monotonic')?.config?.target).toBe('newer.example')
    expect(sshHostsStore.hostById('gw-1', 'h-monotonic')?.status?.state).toBe(SshHostState.DISCONNECTED)
    expect(sshHostsStore.hostById('gw-1', 'h-monotonic')?.status?.generation).toBe(6n)

    // Stale lower-generation updateSshHost reply is ignored by strict store monotonicity.
    mocks.workerUpdate.mockResolvedValueOnce({
      host: makeHost('h-monotonic', {
        target: 'stale.example',
        state: SshHostState.DISCONNECTED,
        generation: 2n,
      }),
    })
    await updateSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-monotonic',
      config: { target: 'stale.example' },
      connectNow: false,
      isLocalGateway: false,
    })
    expect(sshHostsStore.hostById('gw-1', 'h-monotonic')?.config?.target).toBe('newer.example')
    expect(sshHostsStore.hostById('gw-1', 'h-monotonic')?.status?.generation).toBe(6n)
  })

  it('never restarts or refreshes during automatic registration retry', async () => {
    const existing = makeHost('h-upd-reg', {
      workerId: 'wrk-known',
      target: 'upd.example',
      state: SshHostState.CONNECTED,
      generation: 1n,
    })
    sshHostsStore.setGatewayHosts('gw-1', [existing])

    mocks.workerConnect
      .mockResolvedValueOnce({
        host: makeHost('h-upd-reg', {
          workerId: 'wrk-known',
          target: 'upd.example',
          state: SshHostState.CONNECTING,
          generation: 2n,
        }),
      })
      .mockResolvedValueOnce({
        host: makeHost('h-upd-reg', {
          workerId: 'wrk-known',
          target: 'upd.example',
          state: SshHostState.CONNECTING,
          generation: 3n,
        }),
      })

    await connectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-upd-reg',
      isLocalGateway: false,
      forceReconnect: true,
    })

    // Gateway emits REGISTRATION_REQUIRED on the reconnect attempt, triggering internal retry.
    const regReqHost = makeHost('h-upd-reg', {
      workerId: 'wrk-known',
      target: 'upd.example',
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.REGISTRATION_REQUIRED,
      generation: 2n,
    })
    sshHostsStore.setGatewayHosts('gw-1', [regReqHost])

    await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(2))
    expect(mocks.workerConnect.mock.calls.at(-1)?.[1]).not.toHaveProperty('restartWorker')
    expect(mocks.workerConnect.mock.calls.at(-1)?.[1]).not.toHaveProperty('refreshBinary')
    expect(mocks.workerConnect).toHaveBeenLastCalledWith(
      'gw-1',
      expect.objectContaining({
        id: 'h-upd-reg',
        options: expect.objectContaining({
          registrationKey: 'reg-key-1',
        }),
      }),
      expect.anything(),
    )
  })
})
