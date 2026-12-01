import type { ManagedSshHost } from '~/api/sshHosts'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { SshHostSchema, SshHostStage, SshHostState, SshHostStatusSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import {
  buildSshHostByWorkerId,
  decodeManagedSshHostMenuValue,
  deriveSshGatewayWorkers,
  encodeManagedSshHostMenuValue,
  formatKeygenRemoveCommand,
  formatSshEndpoint,
  formatSshProgress,
  sshHostStageLabel,
  waitForHubWorkerOnline,
} from './sshHostFormat'

describe('formatSshEndpoint', () => {
  it('appends separate user and port onto aliases, ssh:// URLs, and IPv6 addresses', () => {
    expect(formatSshEndpoint({ target: 'gpu-box', user: 'alice', port: 2222 })).toBe('alice@gpu-box:2222')
    expect(formatSshEndpoint({ target: 'ssh://gpu-box', user: 'alice', port: 2222 })).toBe('alice@gpu-box:2222')
    expect(formatSshEndpoint({ target: 'SSH://bob@[::1]', port: 2200 })).toBe('bob@[::1]:2200')
    expect(formatSshEndpoint({ target: '::1', port: 2222 })).toBe('[::1]:2222')
    expect(formatSshEndpoint({ target: '[::1]:2222', user: 'root' })).toBe('root@[::1]:2222')
    expect(formatSshEndpoint({ target: 'alice@10.0.0.42:2222', user: 'bob', port: 22 })).toBe('alice@10.0.0.42:2222')
    expect(formatSshEndpoint({ target: 'gpu-box' })).toBe('gpu-box')
    expect(formatSshEndpoint(undefined, 'fallback-id')).toBe('fallback-id')
  })
})

describe('formatKeygenRemoveCommand', () => {
  it('handles default ports, custom ports, uppercase SSH://, and portless bracketed IPv6', () => {
    expect(formatKeygenRemoveCommand('10.0.0.42:22')).toBe('ssh-keygen -R 10.0.0.42')
    expect(formatKeygenRemoveCommand('alice@10.0.0.42:2222')).toBe('ssh-keygen -R \'[10.0.0.42]:2222\'')
    expect(formatKeygenRemoveCommand('ssh://bob@[::1]:2200')).toBe('ssh-keygen -R \'[::1]:2200\'')
    expect(formatKeygenRemoveCommand('SSH://bob@[::1]')).toBe('ssh-keygen -R ::1')
    expect(formatKeygenRemoveCommand('SSH://bob@[::1]:22')).toBe('ssh-keygen -R ::1')
    expect(formatKeygenRemoveCommand('gpu-box')).toBe('ssh-keygen -R gpu-box')
  })
})

describe('sshHostStageLabel', () => {
  it('returns an empty string for unspecified and human-readable labels for every defined stage', () => {
    expect(sshHostStageLabel(undefined)).toBe('')
    expect(sshHostStageLabel(SshHostStage.UNSPECIFIED)).toBe('')
    const definedStages = [
      SshHostStage.PROBING,
      SshHostStage.CHECKING_BINARY,
      SshHostStage.UPLOADING_BINARY,
      SshHostStage.DOWNLOADING_BINARY,
      SshHostStage.REGISTERING,
      SshHostStage.STARTING_WORKER,
      SshHostStage.CONNECTING_CHANNEL,
      SshHostStage.READY,
      SshHostStage.RECONNECTING,
      SshHostStage.WORKER_DELETED,
    ]
    for (const stage of definedStages)
      expect(sshHostStageLabel(stage).length).toBeGreaterThan(0)
  })
})

describe('formatSshProgress', () => {
  it('prefers stageDetail, falls back to the stage enum label, and appends progress percentages', () => {
    const withEnumStage = create(SshHostSchema, {
      id: 'h1',
      status: create(SshHostStatusSchema, {
        state: SshHostState.CONNECTING,
        stage: SshHostStage.UPLOADING_BINARY,
        progressPercent: 45,
      }),
    })
    expect(formatSshProgress(withEnumStage)).toBe('Uploading LeapMux... (45%)')

    const withDetail = create(SshHostSchema, {
      id: 'h1',
      status: create(SshHostStatusSchema, {
        state: SshHostState.CONNECTING,
        stage: SshHostStage.DOWNLOADING_BINARY,
        stageDetail: 'Downloading release 0.5.0',
        progressPercent: 80,
      }),
    })
    expect(formatSshProgress(withDetail)).toBe('Downloading release 0.5.0 (80%)')

    const reconnecting = create(SshHostSchema, {
      id: 'h1',
      status: create(SshHostStatusSchema, {
        state: SshHostState.RECONNECTING,
        stage: SshHostStage.UNSPECIFIED,
        progressPercent: -1,
      }),
    })
    expect(formatSshProgress(reconnecting)).toBe('Reconnecting...')
    expect(formatSshProgress(undefined, 'Starting...')).toBe('Starting...')
  })
})

describe('buildSshHostByWorkerId', () => {
  function entry(gatewayWorkerId: string, id: string, workerId: string, state: SshHostState): ManagedSshHost {
    return {
      gatewayWorkerId,
      host: create(SshHostSchema, {
        id,
        workerId,
        status: create(SshHostStatusSchema, { state }),
      }),
    }
  }

  it('prefers CONNECTED over in-progress over error and disconnected regardless of input order', () => {
    const disconnected = entry('gw-a', 'h1', 'w-shared', SshHostState.DISCONNECTED)
    const errored = entry('gw-b', 'h2', 'w-shared', SshHostState.ERROR)
    const connecting = entry('gw-c', 'h3', 'w-shared', SshHostState.CONNECTING)
    const connected = entry('gw-d', 'h4', 'w-shared', SshHostState.CONNECTED)

    expect(buildSshHostByWorkerId([
      disconnected,
      errored,
      connecting,
      connected,
    ]).get('w-shared')).toBe(connected)
    expect(buildSshHostByWorkerId([
      connected,
      connecting,
      errored,
      disconnected,
    ]).get('w-shared')).toBe(connected)
    expect(buildSshHostByWorkerId([disconnected, errored, connecting]).get('w-shared')).toBe(connecting)
    expect(buildSshHostByWorkerId([connecting, disconnected, errored]).get('w-shared')).toBe(connecting)
  })

  it('breaks equal-state ties deterministically by gatewayWorkerId and host id', () => {
    const a = entry('gw-1', 'h-b', 'w-1', SshHostState.CONNECTED)
    const b = entry('gw-2', 'h-a', 'w-1', SshHostState.CONNECTED)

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

describe('waitForHubWorkerOnline', () => {
  it('returns true immediately when the worker is already known online', async () => {
    const getWorker = vi.fn()
    const online = await waitForHubWorkerOnline('w-1', {
      isKnownOnline: id => id === 'w-1',
      getWorker,
    })
    expect(online).toBe(true)
    expect(getWorker).not.toHaveBeenCalled()
  })

  it('polls getWorker until online becomes true and respects timeout and abort', async () => {
    vi.useFakeTimers()
    try {
      const getWorker = vi.fn()
        .mockResolvedValueOnce({
          worker: { online: false },
        })
        .mockResolvedValueOnce({
          worker: { online: true },
        })

      const promise = waitForHubWorkerOnline('w-2', {
        getWorker,
        timeoutMs: 5_000,
        pollIntervalMs: 500,
      })
      await vi.advanceTimersByTimeAsync(500)
      await expect(promise).resolves.toBe(true)
      expect(getWorker).toHaveBeenCalledTimes(2)

      // Abort cancels immediately.
      const abort = new AbortController()
      const slowGet = vi.fn().mockResolvedValue({
        worker: { online: false },
      })
      const abortedPromise = waitForHubWorkerOnline('w-3', {
        signal: abort.signal,
        getWorker: slowGet,
        timeoutMs: 30_000,
        pollIntervalMs: 500,
      })
      await Promise.resolve()
      abort.abort()
      await expect(abortedPromise).resolves.toBe(false)
    }
    finally {
      vi.useRealTimers()
    }
  })
})
