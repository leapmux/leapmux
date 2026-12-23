import type { ManagedSshHost } from '~/api/sshHosts'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import * as platformBridgeModule from '~/api/platformBridge'
import { SshHostSchema, SshHostState, SshHostStatusSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import {
  buildSshHostByWorkerId,
  deriveCurrentSshGatewayWorkers,
  deriveSshGatewayWorkers,
  deriveWorkerSetupState,
  hasMultipleSshGateways,
  isCurrentLocalWorker,
  managedSshHostKey,
  resolveGatewayName,
} from './sshGateways'

function makeManagedHost(gatewayWorkerId: string, id: string, workerId: string, state: SshHostState): ManagedSshHost {
  return {
    gatewayWorkerId,
    host: create(SshHostSchema, {
      id,
      workerId,
      status: create(SshHostStatusSchema, { state }),
    }),
  }
}

describe('buildSshHostByWorkerId', () => {
  it('prefers CONNECTED over in-progress over error and disconnected regardless of input order', () => {
    const disconnected = makeManagedHost('gw-a', 'h1', 'w-shared', SshHostState.DISCONNECTED)
    const failed = makeManagedHost('gw-b', 'h2', 'w-shared', SshHostState.ERROR)
    const connecting = makeManagedHost('gw-c', 'h3', 'w-shared', SshHostState.CONNECTING)
    const connected = makeManagedHost('gw-d', 'h4', 'w-shared', SshHostState.CONNECTED)

    expect(buildSshHostByWorkerId([
      disconnected,
      failed,
      connecting,
      connected,
    ]).get('w-shared')).toBe(connected)
    expect(buildSshHostByWorkerId([
      connected,
      connecting,
      failed,
      disconnected,
    ]).get('w-shared')).toBe(connected)
    expect(buildSshHostByWorkerId([disconnected, failed, connecting]).get('w-shared')).toBe(connecting)
    expect(buildSshHostByWorkerId([connecting, disconnected, failed]).get('w-shared')).toBe(connecting)
  })

  it('breaks equal-state ties deterministically by gatewayWorkerId and host id', () => {
    const a = makeManagedHost('gw-1', 'h-b', 'w-1', SshHostState.CONNECTED)
    const b = makeManagedHost('gw-2', 'h-a', 'w-1', SshHostState.CONNECTED)

    expect(buildSshHostByWorkerId([b, a]).get('w-1')).toBe(a)
    expect(buildSshHostByWorkerId([a, b]).get('w-1')).toBe(a)
  })
})

describe('deriveSshGatewayWorkers', () => {
  it('filters online SSH-capable workers and places the local worker first', () => {
    const workers = [
      create(WorkerSchema, { id: 'gw-remote', online: true }),
      create(WorkerSchema, { id: 'gw-offline', online: false }),
      create(WorkerSchema, { id: 'gw-disabled', online: true }),
      create(WorkerSchema, { id: 'gw-local', online: true }),
    ]
    const infos: Record<string, { name: string, sshHostsEnabled?: boolean }> = {
      'gw-remote': { name: 'VPC Bastion', sshHostsEnabled: true },
      'gw-offline': { name: 'Offline Box', sshHostsEnabled: true },
      'gw-disabled': { name: 'Remote SSH Worker', sshHostsEnabled: false },
      'gw-local': { name: 'Work MacBook', sshHostsEnabled: true },
    }
    const result = deriveSshGatewayWorkers(
      workers,
      id => (infos[id]
        ? {
            name: infos[id].name,
            os: 'darwin',
            arch: 'arm64',
            homeDir: '/Users/dev',
            version: '0.5.0',
            commitHash: '',
            buildTime: '',
            updatedAt: 0,
            ...(infos[id].sshHostsEnabled !== undefined
              ? { sshHostsEnabled: infos[id].sshHostsEnabled }
              : {}),
          }
        : null),
      { localSolo: false, localWorkerId: 'gw-local' },
    )
    expect(result).toEqual([
      { id: 'gw-local', name: 'Work MacBook', isLocal: true },
      { id: 'gw-remote', name: 'VPC Bastion' },
    ])
  })
})

describe('hasMultipleSshGateways', () => {
  it('returns true only when distinct gateways across online gateways and hosts exceed one', () => {
    const hostGw1 = makeManagedHost('gw-1', 'h1', '', SshHostState.DISCONNECTED)
    const hostGw2 = makeManagedHost('gw-2', 'h2', '', SshHostState.DISCONNECTED)

    expect(hasMultipleSshGateways([], [])).toBe(false)
    expect(hasMultipleSshGateways(['gw-1'], [hostGw1])).toBe(false)
    expect(hasMultipleSshGateways(['gw-1', 'gw-2'], [])).toBe(true)
    expect(hasMultipleSshGateways(['gw-1'], [hostGw2])).toBe(true)
    expect(hasMultipleSshGateways([], [hostGw1, hostGw2])).toBe(true)
  })
})

describe('resolveGatewayName', () => {
  it('returns the cached worker name and falls back to the gateway id when absent', () => {
    expect(resolveGatewayName('gw-1', () => ({
      name: 'Work MacBook',
      os: 'darwin',
      arch: 'arm64',
      homeDir: '/Users/dev',
      version: '0.5.0',
      commitHash: '',
      buildTime: '',
      updatedAt: 0,
    }))).toBe('Work MacBook')
    expect(resolveGatewayName('gw-missing', () => null)).toBe('gw-missing')
  })
})

describe('managedSshHostKey', () => {
  it('encodes gateway and host ids unambiguously with colons escaped', () => {
    expect(managedSshHostKey('gw:1', 'host:2')).toBe('gw%3A1:host%3A2')
  })
})

describe('deriveCurrentSshGatewayWorkers', () => {
  it('reads current platform capabilities and reactive localWorkerId to order the local gateway first', () => {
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
    const localIdSpy = vi.spyOn(platformBridgeModule, 'localWorkerId').mockReturnValue('gw-local')
    try {
      const workers = [
        create(WorkerSchema, { id: 'gw-remote', online: true }),
        create(WorkerSchema, { id: 'gw-local', online: true }),
      ]
      const result = deriveCurrentSshGatewayWorkers(workers, id => ({
        name: id === 'gw-local'
          ? 'Local Mac'
          : 'Remote Box',
        os: 'darwin',
        arch: 'arm64',
        homeDir: '/Users/dev',
        version: '0.5.0',
        commitHash: '',
        buildTime: '',
        updatedAt: 0,
        sshHostsEnabled: true,
      }))
      expect(result).toEqual([
        { id: 'gw-local', name: 'Local Mac', isLocal: true },
        { id: 'gw-remote', name: 'Remote Box' },
      ])
      expect(isCurrentLocalWorker(workers, 'gw-local')).toBe(true)
      expect(isCurrentLocalWorker(workers, 'gw-remote')).toBe(false)
      expect(isCurrentLocalWorker(workers, '')).toBe(false)
    }
    finally {
      capsSpy.mockRestore()
      localIdSpy.mockRestore()
    }
  })
})

describe('deriveWorkerSetupState', () => {
  const baseInfo = (name: string, sshHostsEnabled?: boolean) => ({
    name,
    os: 'linux',
    arch: 'amd64',
    homeDir: '/home/dev',
    version: '0.5.0',
    commitHash: '',
    buildTime: '',
    updatedAt: 0,
    ...(sshHostsEnabled !== undefined
      ? { sshHostsEnabled }
      : {}),
  })

  it('returns loading until the worker list has loaded', () => {
    expect(deriveWorkerSetupState({
      purpose: 'ssh',
      workers: [],
      workersLoaded: false,
      gatewayWorkers: [],
      workerInfo: () => null,
      capabilities: { localWorker: false, localSolo: false },
      soloMode: false,
    })).toEqual({ kind: 'loading' })
  })

  it('returns loading for ssh while online workers have unhydrated workerInfo', () => {
    const online = create(WorkerSchema, { id: 'w-1', online: true })
    expect(deriveWorkerSetupState({
      purpose: 'ssh',
      workers: [online],
      workersLoaded: true,
      gatewayWorkers: [],
      workerInfo: () => null,
      hydratingWorkerInfo: true,
      capabilities: { localWorker: false, localSolo: false },
      soloMode: false,
    })).toEqual({ kind: 'loading' })
  })

  it('returns ready when an ssh gateway or workspace online worker is available', () => {
    const online = create(WorkerSchema, { id: 'w-1', online: true })
    expect(deriveWorkerSetupState({
      purpose: 'ssh',
      workers: [online],
      workersLoaded: true,
      gatewayWorkers: [
        { id: 'w-1', name: 'Dev Box' },
      ],
      workerInfo: () => baseInfo('Dev Box', true),
      capabilities: { localWorker: false, localSolo: false },
      soloMode: false,
    })).toEqual({ kind: 'ready' })

    expect(deriveWorkerSetupState({
      purpose: 'workspace',
      workers: [online],
      workersLoaded: true,
      gatewayWorkers: [],
      workerInfo: () => null,
      capabilities: { localWorker: false, localSolo: false },
      soloMode: false,
    })).toEqual({ kind: 'ready' })
  })

  it('returns bundled-offline in solo or desktop local-solo mode', () => {
    expect(deriveWorkerSetupState({
      purpose: 'ssh',
      workers: [],
      workersLoaded: true,
      gatewayWorkers: [],
      workerInfo: () => null,
      capabilities: { localWorker: false, localSolo: true },
      soloMode: false,
    })).toEqual({ kind: 'bundled-offline' })

    expect(deriveWorkerSetupState({
      purpose: 'workspace',
      workers: [],
      workersLoaded: true,
      gatewayWorkers: [],
      workerInfo: () => null,
      capabilities: { localWorker: false, localSolo: false },
      soloMode: true,
    })).toEqual({ kind: 'bundled-offline' })
  })

  it('returns local-worker on desktop distributed when no suitable worker is online', () => {
    expect(deriveWorkerSetupState({
      purpose: 'ssh',
      workers: [],
      workersLoaded: true,
      gatewayWorkers: [],
      workerInfo: () => null,
      capabilities: { localWorker: true, localSolo: false },
      soloMode: false,
    })).toEqual({ kind: 'local-worker', variant: 'no-workers', offlineWorkerNames: [] })
  })

  it('distinguishes no-workers, all-offline, and ssh-disabled browser states', () => {
    expect(deriveWorkerSetupState({
      purpose: 'ssh',
      workers: [],
      workersLoaded: true,
      gatewayWorkers: [],
      workerInfo: () => null,
      capabilities: { localWorker: false, localSolo: false },
      soloMode: false,
    })).toEqual({ kind: 'register', variant: 'no-workers', offlineWorkerNames: [] })

    const offline = [
      create(WorkerSchema, { id: 'w-off-1', online: false }),
      create(WorkerSchema, { id: 'w-off-2', online: false }),
    ]
    expect(deriveWorkerSetupState({
      purpose: 'workspace',
      workers: offline,
      workersLoaded: true,
      gatewayWorkers: [],
      workerInfo: id => (id === 'w-off-1'
        ? baseInfo('Build Box')
        : null),
      capabilities: { localWorker: false, localSolo: false },
      soloMode: false,
    })).toEqual({
      kind: 'register',
      variant: 'all-offline',
      offlineWorkerNames: ['Build Box'],
    })

    const onlineNoSsh = create(WorkerSchema, { id: 'w-no-ssh', online: true })
    expect(deriveWorkerSetupState({
      purpose: 'ssh',
      workers: [onlineNoSsh],
      workersLoaded: true,
      gatewayWorkers: [],
      workerInfo: () => baseInfo('No SSH Worker', false),
      capabilities: { localWorker: false, localSolo: false },
      soloMode: false,
    })).toEqual({ kind: 'register', variant: 'ssh-disabled', offlineWorkerNames: [] })
  })
})
