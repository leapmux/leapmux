import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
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
import { setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import {
  connectSshHost,
  createSshHost,
  deleteSshHost,
  disconnectSshHost,
  discoverSshConfigHosts,
  listSshHosts,
  setHubCanManageSshHosts,
  sshHostsBackend,
  testSshHost,
  updateSshHost,
} from './sshHosts'

const mocks = vi.hoisted(() => ({
  isTauri: false,
  capSshHosts: false,
  hubList: vi.fn(),
  hubCreate: vi.fn(),
  hubUpdate: vi.fn(),
  hubDelete: vi.fn(),
  hubConnect: vi.fn(),
  hubDisconnect: vi.fn(),
  hubTest: vi.fn(),
  hubDiscover: vi.fn(),
  desktopList: vi.fn(),
  desktopCreate: vi.fn(),
  desktopUpdate: vi.fn(),
  desktopDelete: vi.fn(),
  desktopConnect: vi.fn(),
  desktopDisconnect: vi.fn(),
  desktopTest: vi.fn(),
  desktopDiscover: vi.fn(),
}))

vi.mock('./clients', () => ({
  sshHostClient: {
    listSshHosts: (...args: unknown[]) => mocks.hubList(...args),
    createSshHost: (...args: unknown[]) => mocks.hubCreate(...args),
    updateSshHost: (...args: unknown[]) => mocks.hubUpdate(...args),
    deleteSshHost: (...args: unknown[]) => mocks.hubDelete(...args),
    connectSshHost: (...args: unknown[]) => mocks.hubConnect(...args),
    disconnectSshHost: (...args: unknown[]) => mocks.hubDisconnect(...args),
    testSshHost: (...args: unknown[]) => mocks.hubTest(...args),
    discoverSshConfigHosts: (...args: unknown[]) => mocks.hubDiscover(...args),
  },
}))

vi.mock('./platformBridge', () => ({
  isTauriApp: () => mocks.isTauri,
  getCapabilities: () => ({
    mode: mocks.isTauri ? 'tauri-desktop-distributed' : 'web',
    tunnels: mocks.isTauri,
    sshHosts: mocks.capSshHosts,
    appControl: mocks.isTauri,
    windowControl: mocks.isTauri,
    systemPermissions: mocks.isTauri,
    localSolo: false,
  }),
  platformBridge: {
    listSshHosts: (...args: unknown[]) => mocks.desktopList(...args),
    createSshHost: (...args: unknown[]) => mocks.desktopCreate(...args),
    updateSshHost: (...args: unknown[]) => mocks.desktopUpdate(...args),
    deleteSshHost: (...args: unknown[]) => mocks.desktopDelete(...args),
    connectSshHost: (...args: unknown[]) => mocks.desktopConnect(...args),
    disconnectSshHost: (...args: unknown[]) => mocks.desktopDisconnect(...args),
    testSshHost: (...args: unknown[]) => mocks.desktopTest(...args),
    discoverSshConfigHosts: (...args: unknown[]) => mocks.desktopDiscover(...args),
    resetSshHosts: vi.fn().mockResolvedValue(undefined),
  },
}))

function sampleHubHost(id = 'h1') {
  return create(SshHostSchema, {
    id,
    workerId: 'w1',
    config: create(SshHostConfigSchema, {
      target: 'gpu-box',
      displayName: 'GPU Box',
      binarySource: SshBinarySource.AUTO,
      transportMode: SshTransportMode.AUTO,
    }),
    status: create(SshHostStatusSchema, {
      state: SshHostState.CONNECTED,
      stage: SshHostStage.READY,
      progressPercent: 100,
      errorCode: SshErrorCode.UNSPECIFIED,
    }),
    createdAtMs: 1000n,
    updatedAtMs: 1000n,
    lastConnectedAtMs: 2000n,
  })
}

function sampleDesktopHost(id = 'dh1') {
  return create(SshHostSchema, {
    id,
    workerId: 'w-desk',
    config: create(SshHostConfigSchema, {
      target: 'devbox',
      displayName: 'Dev Box',
      user: 'alice',
      port: 2222,
      binarySource: SshBinarySource.AUTO,
      transportMode: SshTransportMode.BRIDGE,
      autoConnect: true,
    }),
    status: create(SshHostStatusSchema, {
      state: SshHostState.CONNECTED,
      stage: SshHostStage.READY,
      progressPercent: 100,
      errorCode: SshErrorCode.UNSPECIFIED,
      remoteOs: 'linux',
      remoteArch: 'arm64',
      remoteHostname: 'devbox',
      remoteWorkerVersion: '0.4.0',
    }),
    createdAtMs: 1000n,
    updatedAtMs: 2000n,
    lastConnectedAtMs: 3000n,
  })
}

describe('sshHosts API facade', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.isTauri = false
    mocks.capSshHosts = false
    setHubCanManageSshHosts(false)
  })

  it('selects hub, desktop, or unavailable backend from server session permission and platform capabilities', () => {
    expect(sshHostsBackend()).toBe('unavailable')

    mocks.isTauri = true
    mocks.capSshHosts = false
    expect(sshHostsBackend()).toBe('unavailable')

    mocks.capSshHosts = true
    expect(sshHostsBackend()).toBe('desktop')

    // Server-computed canManageSshHosts takes precedence over desktop fallback.
    setHubCanManageSshHosts(true)
    expect(sshHostsBackend()).toBe('hub')

    mocks.isTauri = false
    expect(sshHostsBackend()).toBe('hub')

    setHubCanManageSshHosts(false)
    expect(sshHostsBackend()).toBe('unavailable')
  })

  it('routes operations to Hub ConnectRPC with 90s test timeout, 60s stop-worker timeout, and async connect', async () => {
    setHubCanManageSshHosts(true)
    const host = sampleHubHost()
    mocks.hubList.mockResolvedValue({
      hosts: [host],
    })
    mocks.hubCreate.mockResolvedValue({ host })
    mocks.hubUpdate.mockResolvedValue({ host })
    mocks.hubDelete.mockResolvedValue({})
    mocks.hubConnect.mockResolvedValue({ host })
    mocks.hubDisconnect.mockResolvedValue({ host })
    mocks.hubTest.mockResolvedValue({
      result: create(SshTestResultSchema, { reachable: true, remoteOs: 'linux', remoteArch: 'amd64' }),
    })
    mocks.hubDiscover.mockResolvedValue({
      hosts: [
        create(SshConfigHostSchema, { alias: 'gpu-box' }),
      ],
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.9',
    })

    expect(await listSshHosts()).toEqual([host])
    expect(await createSshHost({
      config: { target: 'gpu-box' },
      connectNow: true,
    })).toEqual(host)
    expect(await updateSshHost({
      id: 'h1',
      config: { target: 'gpu-box', displayName: 'New' },
    })).toEqual(host)
    await deleteSshHost({ id: 'h1', deregisterWorker: true, stopRemoteWorker: false })
    expect(mocks.hubDelete).toHaveBeenCalledWith(
      { id: 'h1', deregisterWorker: true, stopRemoteWorker: false },
      undefined,
    )

    await deleteSshHost({ id: 'h1', deregisterWorker: true, stopRemoteWorker: true })
    expect(mocks.hubDelete).toHaveBeenLastCalledWith(
      { id: 'h1', deregisterWorker: true, stopRemoteWorker: true },
      { timeoutMs: 60_000 },
    )

    await connectSshHost({ id: 'h1' })
    expect(mocks.hubConnect).toHaveBeenCalledWith(expect.objectContaining({ id: 'h1', waitOnline: false }))

    await disconnectSshHost({ id: 'h1' })
    expect(mocks.hubDisconnect).toHaveBeenCalledWith({ id: 'h1', stopRemoteWorker: false }, undefined)

    await disconnectSshHost({ id: 'h1', stopRemoteWorker: true })
    expect(mocks.hubDisconnect).toHaveBeenLastCalledWith(
      { id: 'h1', stopRemoteWorker: true },
      { timeoutMs: 60_000 },
    )
    const res = await testSshHost({
      config: { target: 'gpu-box' },
    })
    expect(res.reachable).toBe(true)
    expect(mocks.hubTest).toHaveBeenCalledWith(expect.anything(), { timeoutMs: 90_000 })

    const discovered = await discoverSshConfigHosts()
    expect(discovered.sshAvailable).toBe(true)
    expect(discovered.hosts).toHaveLength(1)
  })

  it('routes operations to Desktop Tauri bridge with protobuf messages directly', async () => {
    mocks.isTauri = true
    mocks.capSshHosts = true
    const scope = {
      userId: 'user-1',
      storageAccount: null,
      generation: 1,
      signal: new AbortController().signal,
    }
    const dispose = setWorkerTrustScopeReader(() => scope)
    try {
      const dh = sampleDesktopHost()
      mocks.desktopList.mockResolvedValue({
        hosts: [dh],
        resetEpoch: 1,
      })
      mocks.desktopConnect.mockResolvedValue(dh)
      mocks.desktopTest.mockResolvedValue(create(SshTestResultSchema, {
        reachable: true,
        remoteOs: 'linux',
        remoteArch: 'arm64',
        remoteHostname: 'devbox',
        detectedAgents: ['claude'],
        latencyMs: 42n,
      }))

      const hosts = await listSshHosts()
      expect(hosts).toHaveLength(1)
      expect(hosts[0]!.id).toBe('dh1')
      expect(hosts[0]!.createdAtMs).toBe(1000n)
      expect(hosts[0]!.config?.target).toBe('devbox')

      const connected = await connectSshHost({ id: 'dh1' })
      expect(connected.workerId).toBe('w-desk')
      expect(mocks.desktopConnect).toHaveBeenCalledWith(scope, expect.objectContaining({ id: 'dh1', waitOnline: false }))

      const testRes = await testSshHost({
        config: { target: 'devbox' },
      })
      expect(testRes.detectedAgents).toEqual(['claude'])
      expect(testRes.latencyMs).toBe(42n)
    }
    finally {
      dispose()
    }
  })

  it('returns empty list and rejects mutations with guidance when unavailable', async () => {
    expect(await listSshHosts()).toEqual([])
    await expect(createSshHost({
      config: { target: 'box' },
    })).rejects.toThrow(/LeapMux Desktop/)
    await expect(testSshHost({
      config: { target: 'box' },
    })).rejects.toThrow(/leapmux ssh connect/)
  })
})
