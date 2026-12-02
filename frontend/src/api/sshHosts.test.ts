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
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { deferred, flush } from '~/test-support/async'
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
  } = {},
): SshHost {
  return create(SshHostSchema, {
    id,
    workerId: opts.workerId ?? '',
    config: create(SshHostConfigSchema, {
      target: 'gpu-box',
      displayName: 'GPU Box',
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

describe('sshHosts gateway-Worker API', () => {
  beforeEach(() => {
    vi.clearAllMocks()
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
    })
    expect(mocks.workerUpdate).toHaveBeenCalledWith('gw-1', expect.objectContaining({ id: 'h1' }))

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
    })
    expect(testRes.reachable).toBe(true)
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
      undefined,
    )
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
      undefined,
    )
  })

  it('deduplicates non-superseding connectSshHost calls during dispatching and connecting without a second RPC', async () => {
    const connectDeferred = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockReturnValueOnce(connectDeferred.promise)

    const p1 = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1' })
    await vi.waitFor(() => expect(mocks.workerConnect).toHaveBeenCalledTimes(1))

    // Second non-superseding call during dispatching awaits the same dispatchPromise.
    const p2 = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1' })
    expect(mocks.workerConnect).toHaveBeenCalledTimes(1)

    const connectingHost = makeHost('h1', { state: SshHostState.CONNECTING, generation: 2n })
    connectDeferred.resolve({ host: connectingHost })
    const [r1, r2] = await Promise.all([p1, p2])
    expect(r1).toBe(connectingHost)
    expect(r2).toBe(connectingHost)

    // Third non-superseding call while connecting returns active host without issuing a second RPC.
    const r3 = await connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1' })
    expect(r3.id).toBe('h1')
    expect(mocks.workerConnect).toHaveBeenCalledTimes(1)
  })

  it('restores prior attempt and revokes only newly minted key when superseding connectSshHost rejects', async () => {
    mocks.workerConnect.mockResolvedValueOnce({
      host: makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n }),
    })
    await connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1' })
    const firstAttemptId = sshKeyLifecycle.activeAttemptOf('gw-1', 'h1')?.attemptId

    mocks.workerConnect.mockRejectedValueOnce(new Error('trust check failed'))
    await expect(connectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h1',
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:bad',
      forceMintKey: true,
    })).rejects.toThrow('trust check failed')

    expect(sshKeyLifecycle.activeAttemptOf('gw-1', 'h1')?.attemptId).toBe(firstAttemptId)
    expect(mocks.revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith({ registrationKey: 'reg-key-2' })
  })

  it('merges fast push completions before commit without letting pre-connect store entries abort the attempt', async () => {
    // Pre-connect store holds generation=1n ERROR.
    sshHostsStore.setGatewayHosts('gw-1', [
      makeHost('h1', { state: SshHostState.ERROR, generation: 1n }),
    ])

    const connectDeferred = deferred<{ host: SshHost }>()
    mocks.workerConnect.mockReturnValueOnce(connectDeferred.promise)

    const pending = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h1' })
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

    const p1 = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-concurrent' })
    const p2 = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-concurrent' })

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

    const pendingConnect = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-del' })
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

    const first = connectSshHost({ gatewayWorkerId: 'gw-1', id: 'h-sup-mint' })
    const second = connectSshHost({
      gatewayWorkerId: 'gw-1',
      id: 'h-sup-mint',
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:trusted',
      forceMintKey: true,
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
})
