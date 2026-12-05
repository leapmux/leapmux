import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { PreviewSetupResponseSchema, SetupIntentSchema } from '~/generated/proto/leapmux/v1/setup_pb'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/developerTools'
import { inspectDestinations, reconcileSetupRoutes, reviewedRequest } from './developerTools'

const { inspect, list, isDesktop, inspectWorker, info } = vi.hoisted(() => ({
  isDesktop: vi.fn(() => true),
  inspectWorker: vi.fn(),
  inspect: vi.fn(),
  list: vi.fn(),
  info: vi.fn(),
}))
vi.mock('./platformBridge', () => ({
  desktopSetup: { inspectSetup: inspect },
  isTauriApp: isDesktop,
}))
vi.mock('~/lib/listAllWorkers', () => ({ listAllWorkers: list }))
vi.mock('./workerRpc', () => ({
  workerSystem: { inspectSetup: inspectWorker, getWorkerSystemInfo: info },
}))

describe('inspectDestinations', () => {
  it('keeps the authenticated native machine usable when the Hub cannot list remote Workers', async () => {
    isDesktop.mockReturnValue(true)
    list.mockRejectedValue(new Error('The Hub is unavailable'))
    inspect.mockResolvedValue(setupHost('local'))
    const { destinations: rows, listingError } = await inspectDestinations(new AbortController().signal)
    expect(rows[0]?.inventory?.destinationId).toBe('local')
    expect(rows).toHaveLength(1)
    expect(listingError).toBe('The Hub is unavailable')
  })
  it('inspects only authorized Workers in a browser and rejects a mismatched returned Worker ID', async () => {
    isDesktop.mockReturnValue(false)
    inspect.mockClear()
    list.mockResolvedValue([
      { id: 'one', online: true },
      { id: 'two', online: false },
    ])
    inspectWorker.mockResolvedValue(setupHost('unexpected'))
    const { destinations: rows } = await inspectDestinations(new AbortController().signal)
    expect(rows.map(r => r.route)).toEqual(['one', 'two'])
    expect(rows[0]?.error).toMatch(/identity changed/)
    expect(rows[1]?.online).toBe(false)
    expect(inspect).not.toHaveBeenCalled()
  })
  it('publishes a ready Worker with its configured name while another inspection is still pending', async () => {
    const slow = deferred<ReturnType<typeof setupHost>>()
    const ready = deferred<string>()
    isDesktop.mockReturnValue(false)
    list.mockResolvedValue([
      { id: 'staging', online: true },
      { id: 'prod', online: true },
    ])
    const sameHost = { account: 'dev', hostname: 'host' }
    inspectWorker.mockImplementation((id: string) => id === 'prod'
      ? slow.promise
      : {
          ...setupHost(id),
          ...sameHost,
        })
    info.mockImplementation((id: string) => ({
      name: id === 'staging'
        ? 'Staging'
        : 'Production',
    }))
    const complete = inspectDestinations(new AbortController().signal, ({ destinations }) => {
      const row = destinations.find(d => d.route === 'staging' && d.inventory)
      if (row)
        ready.resolve(row.label)
    })
    await expect(ready.promise).resolves.toBe('Staging · dev@host')
    slow.resolve({
      ...setupHost('prod'),
      ...sameHost,
    })
    expect((await complete).destinations.map(d => d.label)).toEqual(['Staging · dev@host', 'Production · dev@host'])
  })
})

describe('reconcileSetupRoutes', () => {
  it('keeps both authenticated routes for a shared installation and rejects reassociation', () => {
    const local = setupHost('one')
    const desktop = {
      route: 'desktop',
      label: 'This computer',
      online: true,
      inventory: local,
    }
    const worker = {
      route: 'one',
      workerId: 'one',
      label: local.hostname,
      online: true,
      inventory: local,
    }
    const second = {
      ...worker,
      route: 'two',
      workerId: 'two',
      inventory: { ...local, workerId: 'two', destinationId: 'two' },
    }
    expect(reconcileSetupRoutes([desktop, worker, second])).toEqual([desktop, worker, second])
    const changed = {
      ...worker,
      inventory: { ...local, destinationId: 'changed' },
    }
    expect(reconcileSetupRoutes([desktop, changed])[1]?.error).toMatch(/association/)
  })
})

describe('reviewedRequest', () => {
  it('preserves the reviewed order and preconditions, skips information, and refuses another destination', () => {
    const intent = create(SetupIntentSchema, { destinationId: 'one' })
    const p = create(PreviewSetupResponseSchema, {
      destinationId: 'one',
      reviewDigest: 'envelope',
      recoveryScopeId: 'review-scope',
      changes: [
        {
          id: 'two',
          precondition: 'p2',
          unitId: 'shared',
          actionable: true,
        },
        { id: 'note' },
        {
          id: 'one',
          precondition: 'p1',
          unitId: 'shared',
          actionable: true,
        },
      ],
    })
    expect(reviewedRequest(intent, p, 'operation').approved.map(a => [a.changeId, a.precondition, a.unitId])).toEqual([
      ['two', 'p2', 'shared'],
      ['one', 'p1', 'shared'],
    ])
    expect(reviewedRequest(intent, p, 'operation').recoveryScopeId).toBe('review-scope')
    expect(() => reviewedRequest(intent, { ...p, destinationId: 'two' }, 'operation')).toThrow(/destination/)
  })
})
