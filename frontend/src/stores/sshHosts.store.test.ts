import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshHostConfigSchema,
  SshHostSchema,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { deferred } from '~/test-support/async'
import { createSshHostsStore } from './sshHosts.store'

const apiMocks = vi.hoisted(() => ({
  backend: 'hub' as 'hub' | 'desktop' | 'unavailable',
  listSshHosts: vi.fn(),
}))

vi.mock('~/api/sshHosts', () => ({
  sshHostsBackend: () => apiMocks.backend,
  listSshHosts: () => apiMocks.listSshHosts(),
}))

function makeHost(id: string, workerId: string, state: SshHostState, stage = '') {
  return create(SshHostSchema, {
    id,
    workerId,
    config: create(SshHostConfigSchema, { target: `${id}.example`, displayName: id }),
    status: create(SshHostStatusSchema, { state, stage }),
    createdAtMs: 100n,
    updatedAtMs: 100n,
    lastConnectedAtMs: 0n,
  })
}

describe('createSshHostsStore', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMocks.backend = 'hub'
  })

  it('stabilizes unchanged host references across refetches and indexes by id and workerId', async () => {
    const store = createSshHostsStore()
    apiMocks.listSshHosts.mockResolvedValueOnce([
      makeHost('h1', 'w1', SshHostState.CONNECTED, 'ready'),
    ])
    await store.refetch()
    const firstRef = store.hosts()[0]
    expect(store.hostById('h1')).toBe(firstRef)
    expect(store.hostByWorkerId('w1')).toBe(firstRef)

    // Identical data on a second fetch reuses the exact cached reference.
    apiMocks.listSshHosts.mockResolvedValueOnce([
      makeHost('h1', 'w1', SshHostState.CONNECTED, 'ready'),
    ])
    await store.refetch()
    expect(store.hosts()[0]).toBe(firstRef)

    // A status change produces a fresh reference.
    apiMocks.listSshHosts.mockResolvedValueOnce([
      makeHost('h1', 'w1', SshHostState.RECONNECTING, 'probing'),
    ])
    await store.refetch()
    expect(store.hosts()[0]).not.toBe(firstRef)
    expect(store.hosts()[0]?.status?.state).toBe(SshHostState.RECONNECTING)
  })

  it('coalesces overlapping refetch calls into at most one follow-up fetch', async () => {
    const store = createSshHostsStore()
    const first = deferred<ReturnType<typeof makeHost>[]>()
    const second = deferred<ReturnType<typeof makeHost>[]>()
    apiMocks.listSshHosts
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)

    const p1 = store.refetch()
    const p2 = store.refetch()
    const p3 = store.refetch()

    first.resolve([
      makeHost('h1', '', SshHostState.CONNECTING, 'probing'),
    ])
    await Promise.resolve()
    second.resolve([
      makeHost('h1', 'w1', SshHostState.CONNECTED, 'ready'),
    ])

    await Promise.all([p1, p2, p3])
    expect(apiMocks.listSshHosts).toHaveBeenCalledTimes(2)
    expect(store.hostById('h1')?.workerId).toBe('w1')
  })

  it('discards stale in-flight fetches after reset', async () => {
    const store = createSshHostsStore()
    const inflight = deferred<ReturnType<typeof makeHost>[]>()
    apiMocks.listSshHosts.mockReturnValueOnce(inflight.promise)

    const fetchPromise = store.refetch()
    store.reset()
    inflight.resolve([
      makeHost('stale', 'w-stale', SshHostState.CONNECTED),
    ])
    await fetchPromise

    expect(store.hosts()).toEqual([])
    expect(store.error()).toBeNull()
  })
})
