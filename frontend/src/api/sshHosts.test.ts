import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshBinarySource,
  SshConfigHostSchema,
  SshErrorCode,
  SshHostConfigSchema,
  SshHostSchema,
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
  setSshUserIsAdmin,
  sshHostsBackend,
  testSshHost,
  updateSshHost,
} from './sshHosts'

const mocks = vi.hoisted(() => ({
  sshHostsEnabled: false,
  soloMode: false,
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

vi.mock('~/lib/systemInfo', () => ({
  isSoloMode: () => mocks.soloMode,
  isSshHostsEnabled: () => mocks.sshHostsEnabled,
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
      stage: 'ready',
      progressPercent: 100,
      errorCode: SshErrorCode.UNSPECIFIED,
    }),
    createdAtMs: 1000n,
    updatedAtMs: 1000n,
    lastConnectedAtMs: 2000n,
  })
}

function sampleDesktopHost(id = 'dh1') {
  return {
    id,
    workerId: 'w-desk',
    config: {
      target: 'devbox',
      displayName: 'Dev Box',
      user: 'alice',
      port: 2222,
      identityFile: '',
      proxyJump: '',
      remoteDataDir: '',
      binarySource: SshBinarySource.AUTO,
      transportMode: SshTransportMode.BRIDGE,
      autoConnect: true,
      forwardAgent: false,
      extraSshOptions: [],
    },
    status: {
      state: SshHostState.CONNECTED,
      stage: 'ready',
      stageDetail: '',
      progressPercent: 100,
      errorCode: SshErrorCode.UNSPECIFIED,
      errorMessage: '',
      hostKeyType: '',
      hostKeyFingerprint: '',
      remoteOs: 'linux',
      remoteArch: 'arm64',
      remoteHostname: 'devbox',
      remoteWorkerVersion: '0.4.0',
      reconnectAttempt: 0,
      nextRetryAtMs: 0,
    },
    createdAtMs: 1000,
    updatedAtMs: 2000,
    lastConnectedAtMs: 3000,
  }
}

describe('sshHosts API facade', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.sshHostsEnabled = false
    mocks.soloMode = false
    mocks.isTauri = false
    mocks.capSshHosts = false
    setSshUserIsAdmin(false)
  })

  it('selects hub, desktop, or unavailable backend from system info, admin role, and platform capabilities', () => {
    expect(sshHostsBackend()).toBe('unavailable')

    mocks.isTauri = true
    mocks.capSshHosts = false
    expect(sshHostsBackend()).toBe('unavailable')

    mocks.capSshHosts = true
    expect(sshHostsBackend()).toBe('desktop')

    // Multi-user Hub with --ssh-enabled falls back to desktop/unavailable for non-admins.
    mocks.sshHostsEnabled = true
    expect(sshHostsBackend()).toBe('desktop')

    mocks.isTauri = false
    expect(sshHostsBackend()).toBe('unavailable')

    // Admin on a multi-user Hub with --ssh-enabled uses Hub SSH.
    setSshUserIsAdmin(true)
    expect(sshHostsBackend()).toBe('hub')

    // Solo mode with --ssh-enabled uses Hub SSH without requiring isAdmin.
    setSshUserIsAdmin(false)
    mocks.soloMode = true
    expect(sshHostsBackend()).toBe('hub')
  })

  it('routes operations to Hub ConnectRPC with 90s test timeout, 60s stop-worker timeout, and async connect', async () => {
    mocks.sshHostsEnabled = true
    mocks.soloMode = true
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

  it('routes operations to Desktop Tauri bridge and converts wire records to protobuf messages', async () => {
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
      mocks.desktopTest.mockResolvedValue({
        reachable: true,
        errorCode: 0,
        errorMessage: '',
        hostKeyType: '',
        hostKeyFingerprint: '',
        remoteOs: 'linux',
        remoteArch: 'arm64',
        remoteHostname: 'devbox',
        existingWorkerVersion: '',
        existingWorkerPath: '',
        detectedAgents: ['claude'],
        latencyMs: 42,
      })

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
