import { create } from '@bufbuild/protobuf'
import { createEffect, createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshHostConfigSchema,
  SshHostSchema,
  SshHostStage,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { createSshHostsStore } from './sshHosts.store'

function makeHost(
  id: string,
  workerId: string,
  state: SshHostState,
  generation = 1n,
  stage = SshHostStage.READY,
) {
  return create(SshHostSchema, {
    id,
    workerId,
    config: create(SshHostConfigSchema, { target: `${id}.example`, displayName: id }),
    status: create(SshHostStatusSchema, { state, stage, generation }),
    createdAtMs: 100n,
    updatedAtMs: 100n,
    lastConnectedAtMs: 0n,
  })
}

function makeFakeLifecycle() {
  return {
    observeHostUpdate: vi.fn(),
    cancelHost: vi.fn(),
    retireHostRuntime: vi.fn(),
    clearGateway: vi.fn(),
    resetAll: vi.fn(),
  }
}

describe('createSshHostsStore', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('aggregates hosts across gateways without cross-gateway bleed and replaces cleanly across restarts', () => {
    const lifecycle = makeFakeLifecycle()
    const store = createSshHostsStore(lifecycle)

    store.setGatewayHosts('gw-1', [
      makeHost('h1', 'w1', SshHostState.CONNECTED, 1n),
    ])
    store.setGatewayHosts('gw-2', [
      makeHost('h2', 'w2', SshHostState.DISCONNECTED, 1n),
    ])

    expect(store.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['gw-1:h1', 'gw-2:h2'])
    const firstRef = store.hosts()[0]

    // Identical push on gw-1 stabilizes object identity and preserves gw-2.
    store.setGatewayHosts('gw-1', [
      makeHost('h1', 'w1', SshHostState.CONNECTED, 1n),
    ])
    expect(store.hosts()[0]).toBe(firstRef)
    expect(store.hostById('gw-2', 'h2')?.workerId).toBe('w2')

    // Empty-array push clears the last deleted host for gw-1 while preserving gw-2.
    store.setGatewayHosts('gw-1', [])
    expect(store.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['gw-2:h2'])
    expect(lifecycle.cancelHost).toHaveBeenCalledExactlyOnceWith('gw-1', 'h1', 'host_removed')
  })

  it('keeps newly created hosts until their first stream snapshot', () => {
    const lifecycle = makeFakeLifecycle()
    const store = createSshHostsStore(lifecycle)

    // Existing streamed host h-old plus newly created upsert-only host h-new.
    store.setGatewayHosts('gw-1', [
      makeHost('h-old', 'w1', SshHostState.CONNECTED, 1n),
    ])
    store.upsertHost('gw-1', makeHost('h-new', '', SshHostState.CONNECTING, 1n))
    lifecycle.cancelHost.mockClear()

    // Pre-create stream frame omits h-new and drops h-old: only h-old is canceled.
    store.setGatewayHosts('gw-1', [])
    expect(lifecycle.cancelHost).toHaveBeenCalledExactlyOnceWith('gw-1', 'h-old', 'host_removed')
    expect(lifecycle.cancelHost).not.toHaveBeenCalledWith('gw-1', 'h-new', expect.anything())
  })

  it.each([1n, 3n])('retires old ownership before observing a replacement runtime at generation %s', (generation) => {
    const lifecycle = makeFakeLifecycle()
    const store = createSshHostsStore(lifecycle)
    const old = makeHost('h', 'w', SshHostState.CONNECTED, 3n)
    old.status!.runtimeId = 'old'
    const current = makeHost('h', 'w', SshHostState.CONNECTING, generation)
    current.status!.runtimeId = 'current'
    store.setGatewayHosts('gw', [old])
    lifecycle.observeHostUpdate.mockClear()
    store.setGatewayHosts('gw', [current])
    expect(lifecycle.retireHostRuntime).toHaveBeenCalledExactlyOnceWith('gw', 'h', 'old')
    expect(lifecycle.retireHostRuntime).toHaveBeenCalledBefore(lifecycle.observeHostUpdate)
    store.upsertHost('gw', old)
    expect(store.hostById('gw', 'h')).toEqual(current)
  })

  it('rejects retired replies across repeated cold snapshots only on the affected gateway', () => {
    const lifecycle = makeFakeLifecycle()
    const store = createSshHostsStore(lifecycle)
    const retired = makeHost('h', 'old', SshHostState.CONNECTED, 9n)
    retired.status!.runtimeId = 'first'
    const cold = makeHost('h', '', SshHostState.DISCONNECTED, 0n)
    const replacement = makeHost('h', 'new', SshHostState.CONNECTED)
    replacement.status!.runtimeId = 'second'

    store.setGatewayHosts('gw', [retired])
    store.setGatewayHosts('gw', [cold])
    store.setGatewayHosts('gw', [cold])
    store.setGatewayHosts('other', [cold])
    expect(lifecycle.retireHostRuntime).toHaveBeenCalledExactlyOnceWith('gw', 'h', 'first')
    lifecycle.observeHostUpdate.mockClear()
    store.upsertHost('gw', retired)
    expect(store.hostById('gw', 'h')).toEqual(cold)
    expect(lifecycle.observeHostUpdate).not.toHaveBeenCalled()

    store.upsertHost('other', retired)
    store.upsertHost('gw', replacement)
    expect(store.hostById('other', 'h')).toEqual(retired)
    expect(store.hostById('gw', 'h')).toEqual(replacement)
    expect(lifecycle.observeHostUpdate).toHaveBeenCalledTimes(2)
  })

  it('enforces generation-aware monotonicity in upsertHost and refuses equal-generation CONNECTING downgrades', () => {
    const lifecycle = makeFakeLifecycle()
    const store = createSshHostsStore(lifecycle)

    // Seed CONNECTED at generation=2n.
    store.setGatewayHosts('gw-1', [
      makeHost('h1', 'w1', SshHostState.CONNECTED, 2n),
    ])
    lifecycle.observeHostUpdate.mockClear()

    // Older generation is ignored.
    store.upsertHost('gw-1', makeHost('h1', '', SshHostState.ERROR, 1n))
    expect(store.hostById('gw-1', 'h1')?.status?.state).toBe(SshHostState.CONNECTED)
    expect(lifecycle.observeHostUpdate).not.toHaveBeenCalled()

    // Equal generation CONNECTING refuses downgrading CONNECTED, RECONNECTING, DISCONNECTED, and ERROR.
    for (const existingState of [
      SshHostState.CONNECTED,
      SshHostState.RECONNECTING,
      SshHostState.DISCONNECTED,
      SshHostState.ERROR,
    ]) {
      store.setGatewayHosts('gw-1', [
        makeHost('h1', 'w1', existingState, 2n),
      ])
      lifecycle.observeHostUpdate.mockClear()
      store.upsertHost('gw-1', makeHost('h1', 'w1', SshHostState.CONNECTING, 2n))
      expect(store.hostById('gw-1', 'h1')?.status?.state).toBe(existingState)
      expect(lifecycle.observeHostUpdate).not.toHaveBeenCalled()
    }

    // Newer generation CONNECTING replaces older settled state.
    store.upsertHost('gw-1', makeHost('h1', 'w1', SshHostState.CONNECTING, 3n))
    expect(store.hostById('gw-1', 'h1')?.status?.state).toBe(SshHostState.CONNECTING)
    expect(store.hostById('gw-1', 'h1')?.status?.generation).toBe(3n)
    expect(lifecycle.observeHostUpdate).toHaveBeenCalledTimes(1)
  })

  it('cancels tracked attempt on removeHostLocal, clears gateway on removeGateway, and resets all on reset', () => {
    const lifecycle = makeFakeLifecycle()
    const store = createSshHostsStore(lifecycle)

    store.setGatewayHosts('gw-1', [
      makeHost('h1', 'w1', SshHostState.CONNECTED, 1n),
      makeHost('h2', 'w2', SshHostState.DISCONNECTED, 1n),
    ])
    store.setGatewayHosts('gw-2', [
      makeHost('h3', 'w3', SshHostState.CONNECTED, 1n),
    ])

    store.removeHostLocal('gw-1', 'h1')
    expect(lifecycle.cancelHost).toHaveBeenCalledExactlyOnceWith('gw-1', 'h1')
    expect(store.hostById('gw-1', 'h1')).toBeUndefined()
    expect(store.hostById('gw-1', 'h2')).toBeDefined()

    store.removeGateway('gw-1')
    expect(lifecycle.clearGateway).toHaveBeenCalledExactlyOnceWith('gw-1')
    expect(store.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['gw-2:h3'])

    store.reset()
    expect(lifecycle.resetAll).toHaveBeenCalledOnce()
    expect(store.hosts()).toEqual([])
  })

  it('preserves hostsByGateway map identity and skips subscriber recomputation on identical setGatewayHosts and upsertHost', () => {
    const lifecycle = makeFakeLifecycle()
    let effectRuns = 0
    let store!: ReturnType<typeof createSshHostsStore>
    const dispose = createRoot((d) => {
      store = createSshHostsStore(lifecycle)
      createEffect(() => {
        void store.hosts()
        effectRuns++
      })
      return d
    })
    try {
      expect(effectRuns).toBe(1)

      store.setGatewayHosts('gw-1', [
        makeHost('h1', 'w1', SshHostState.CONNECTED, 1n),
      ])
      expect(effectRuns).toBe(2)
      const mapAfterFirst = store.hostsByGateway()

      store.setGatewayHosts('gw-1', [
        makeHost('h1', 'w1', SshHostState.CONNECTED, 1n),
      ])
      expect(store.hostsByGateway()).toBe(mapAfterFirst)
      expect(effectRuns).toBe(2)

      store.upsertHost('gw-1', makeHost('h1', 'w1', SshHostState.CONNECTED, 1n))
      expect(store.hostsByGateway()).toBe(mapAfterFirst)
      expect(effectRuns).toBe(2)
    }
    finally {
      dispose()
    }
  })

  it('creates the module singleton sshHostsStore inside a root without unowned-computation warnings', async () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      vi.resetModules()
      const mod = await import('./sshHosts.store')
      expect(mod.sshHostsStore.hosts()).toEqual([])
      const unownedWarnings = warnSpy.mock.calls.filter(args =>
        args.some(arg => typeof arg === 'string' && arg.includes('createRoot')),
      )
      expect(unownedWarnings).toEqual([])
    }
    finally {
      warnSpy.mockRestore()
    }
  })
})
