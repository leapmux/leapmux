import type { Tab } from './tab.types'
import type { TestLayoutBridgeHandle } from '~/test-support/layoutBridge'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerGit, workerPrivate } from '~/api/workerRpc'
import { buildTree } from '~/components/workspace/workspaceTabTree.model'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCheckoutDiscovery, ResolveCheckoutRootsResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { ResolveSidebarLocationsResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { getLayoutBridge } from '~/lib/layout'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createRepoGitStore } from './repoGit.store'
import { createSidebarLocationsStore } from './sidebarLocations.store'

const id = (n: number) => new Uint8Array(32).fill(n)
const rank = (workerId: string, n: number) => ({ workerId, locationId: id(n) })
const reply = (...locationIds: Uint8Array[]) => create(ResolveSidebarLocationsResponseSchema, { locationIds })

function setup(h: TestLayoutBridgeHandle, partial = false) {
  const { rootTileId: tileId, workspaceId } = h
  const git = createRepoGitStore()
  const [online, setOnline] = createSignal(true)
  const tabs = ['a', 'b'].map((key, i): Tab => {
    addTestTab({ id: key, workerId: 'A', tileId, type: TabType.AGENT, createdRev: BigInt(2 - i) })
    return { type: TabType.AGENT, workspaceId, id: key, workerId: 'A', tileId, workingDir: `/${key}`, createdRev: BigInt(2 - i) }
  })
  if (partial) {
    addTestTab({ id: 'cold', workerId: 'C', tileId, type: TabType.AGENT })
    tabs.push({ type: TabType.AGENT, workspaceId, id: 'cold', tileId, workerId: 'C' })
  }
  const tree = buildTree(tabs, git)
  const store = createSidebarLocationsStore(workspaceId, () => tree, {
    synced: () => true,
    workers: () => new Set(['A', 'C']),
    online: worker => online() && worker !== 'C',
    hydrated: tab => tab !== 'cold',
    checkoutRoot: () => '',
    setRoot: vi.fn(),
    pinsPending: () => false,
    pins: () => [],
    refreshPins: vi.fn(),
  })
  return { store, setOnline, a: tree.places[0]!.key, b: tree.places[1]!.key }
}

describe('createSidebarLocationsStore', () => {
  afterEach(() => vi.restoreAllMocks())

  it('ignores a late identity reply from the Worker connection that went offline', () => withTestLayoutBridge(async (h) => {
    const old = deferred<ReturnType<typeof reply>>()
    const rpc = vi.spyOn(workerPrivate, 'resolveSidebarLocations')
      .mockReturnValueOnce(old.promise)
      .mockResolvedValueOnce(reply(id(3), id(4)))
    const { store, a, b, setOnline } = setup(h)
    await settle()
    expect(rpc).toHaveBeenCalledOnce()
    setOnline(false)
    expect(store.movable(b)).toBe(false)
    setOnline(true)
    await settle()
    expect(store.movable(b)).toBe(true)
    old.resolve(reply(id(1), id(2)))
    await settle()
    expect(h.submittedCommands).toHaveLength(0)
    expect((await store.move(b, a, false))?.kind).toBe('committed')
    expect(h.confirmedState.workspaces[h.workspaceId]!.locationRanks).toEqual([rank('A', 4), rank('A', 3)])
    expect(rpc).toHaveBeenCalledTimes(2)
  }))

  it('appends new locations by creation revision after a manual list becomes empty', () => withTestLayoutBridge(async (h) => {
    const ws = h.workspaceId
    h.mutateConfirmed(state => ({
      ...state,
      workspaces: { [ws]: { ...state.workspaces[ws]!, locationsArranged: true } },
    }))
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    const { store, a, b } = setup(h)
    await settle()
    // The earlier tab is in /b. Both alphabetical and opaque ID order would put /a first.
    expect(store.order().get(b)).toBe(0)
    expect(store.order().get(a)).toBe(1)
    expect(h.confirmedState.workspaces[ws]!.locationRanks).toEqual([rank('A', 2), rank('A', 1)])
    expect(h.submittedCommands.map(command => command.kind.case)).toEqual(['setLocationOrder'])
  }))

  it('allows initial arrangement when lazy archive merging copies the same rows', () => withTestLayoutBridge(async (h) => {
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    const bridge = getLayoutBridge()!
    const read = bridge.speculativeState
    vi.spyOn(bridge, 'speculativeState').mockImplementation(() => {
      const state = read()!
      return { ...state, tabs: { ...state.tabs } }
    })
    const { store, b, setOnline } = setup(h)
    await settle()
    setOnline(false)
    expect(store.movable(b)).toBe(true)
  }))

  it('resolves once, initializes atomically, then moves known offline slots without another inventory', () => withTestLayoutBridge(async (h) => {
    const rpc = vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    const { store, a, b, setOnline } = setup(h)
    await settle()
    expect(rpc).toHaveBeenCalledOnce()
    expect(h.submittedCommands).toHaveLength(0)
    expect(store.movable(b)).toBe(true)
    expect((await store.move(b, a, false))?.kind).toBe('committed')
    const first = h.submittedCommands[0]!.kind
    expect(first.case).toBe('moveLocation')
    if (first.case !== 'moveLocation')
      throw new Error('Expected a location move')
    expect(first.value.inventory?.addedLocations.map(r => r.locationId[0])).toEqual([1, 2])
    expect(first.value.inventory?.expectedRoots).toHaveLength(2)
    expect(store.order().get(b)).toBe(0)
    setOnline(false)
    await settle()
    await store.move(a, b, false)
    expect(store.order().get(a)).toBe(0)
    const second = h.submittedCommands[1]!.kind
    expect(second.case === 'moveLocation' && second.value.inventory).toBeUndefined()
    expect(rpc).toHaveBeenCalledOnce()
  }))

  it.each([[id(1)], [id(1), id(1)], [id(1), new Uint8Array(31)]])('rejects a malformed batch without publishing a partial map (%#)', (...ids) => withTestLayoutBridge(async (h) => {
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(...ids))
    const { store, a, b } = setup(h)
    await settle()
    expect(store.move(a, b, false)).toBeUndefined()
    expect(h.submittedCommands).toHaveLength(0)
  }))

  it('preserves the unresolved middle slot while removing a retired Worker', () => withTestLayoutBridge(async (h) => {
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    const ws = h.workspaceId
    addTestTab({ type: TabType.AGENT, workerId: 'B', id: 'orphan', tileId: h.rootTileId })
    h.mutateConfirmed(s => ({ ...s, workspaces: { [ws]: { ...s.workspaces[ws]!, locationsArranged: true, pins: [{ pinId: 'old', workerId: 'B' }], locationRanks: [rank('A', 1), rank('B', 9), rank('C', 3), rank('A', 2)] } } }))
    const { store, a, b } = setup(h, true)
    await settle()
    await store.move(b, a, false)
    expect(h.confirmedState.workspaces[ws]!.locationRanks.map(r => r.locationId[0])).toEqual([2, 3, 1])
    expect(h.submittedCommands.at(-1)?.kind.value).toMatchObject({ movableLocationIds: [id(1), id(2)] })
  }))

  it('verifies the working folder inside an older checkout before retiring a nested checkout identity', () => withTestLayoutBridge(async (h) => {
    const { workspaceId, rootTileId: tileId } = h
    addTestTab({ id: 'nested', type: TabType.AGENT, workerId: 'A', tileId })
    h.mutateConfirmed(s => ({ ...s, workspaces: { [workspaceId]: { ...s.workspaces[workspaceId]!, locationsArranged: true, locationRanks: [rank('A', 2)] } } }))
    const [root, setRoot] = createSignal('/outer')
    const git = createRepoGitStore()
    const tree = () => buildTree([{
      type: TabType.AGENT,
      workspaceId,
      id: 'nested',
      workerId: 'A',
      tileId,
      workingDir: '/outer/nested',
      gitToplevel: root(),
    }], git)
    const classify = vi.spyOn(workerGit, 'resolveCheckoutRoots').mockImplementation(async (_, request) =>
      create(ResolveCheckoutRootsResponseSchema, {
        results: request.workingDirs?.map(workingDir => ({
          workingDir,
          discovery: GitCheckoutDiscovery.WORKTREE_FOUND,
          checkoutRoot: workingDir,
        })) ?? [],
      }))
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockImplementation(async (_, request) =>
      reply(...(request.locations ?? []).map(place => id(place.path === '/outer' ? 1 : 2))))
    const store = createSidebarLocationsStore(workspaceId, tree, {
      synced: () => true,
      workers: () => new Set(['A']),
      online: () => true,
      pinsPending: () => false,
      pins: () => [],
      hydrated: () => true,
      checkoutRoot: root,
      setRoot: (_, path) => setRoot(path),
      refreshPins: vi.fn(),
    })
    await settle()
    expect(classify.mock.calls.flatMap(([, request]) => request.workingDirs)).toContain('/outer/nested')
    expect(root()).toBe('/outer/nested')
    expect(store.order().get(tree().places[0]!.key)).toBe(0)
    expect(h.submittedCommands).toHaveLength(0)
  }))

  it('removes an absent Worker group before moving peers with a cold slot', () => withTestLayoutBridge(async (h) => {
    const ws = h.workspaceId
    h.mutateConfirmed(s => ({ ...s, workspaces: { [ws]: { ...s.workspaces[ws]!, locationsArranged: true, locationRanks: [rank('A', 1), rank('B', 9), rank('C', 3), rank('A', 2)] } } }))
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    const { store, a, b } = setup(h, true)
    await settle()
    await store.move(b, a, false)
    const removal = h.submittedCommands[0]?.kind
    expect(removal?.case).toBe('setLocationOrder')
    if (removal?.case !== 'setLocationOrder')
      throw new Error('Expected proven retirement')
    expect(removal.value.removedLocationIds).toEqual([id(9)])
    expect(removal.value.expectedRoots.map(r => r.tab?.tabId).sort()).toEqual(['a', 'b', 'cold'])
    expect(removal.value.expectedPins).toEqual([])
    expect(h.confirmedState.workspaces[ws]!.locationRanks.map(r => r.locationId[0])).toEqual([2, 3, 1])
  }))

  it('keeps the saved slot of an unclassified pin without treating its path as a folder', () => withTestLayoutBridge(async (h) => {
    const ws = h.workspaceId
    const refs = ['one', 'two'].map(pinId => ({ workerId: 'A', pinId }))
    h.mutateConfirmed(s => ({ ...s, workspaces: { [ws]: { ...s.workspaces[ws]!, locationsArranged: true, pins: refs, locationRanks: [rank('A', 1), rank('A', 2)] } } }))
    const [ready, setReady] = createSignal(false)
    const pins = () => refs.map((ref, i) => ({ ...ref, path: i ? '/b' : '/a', state: i && !ready() ? 'unknown' as const : 'ready' as const }))
    const git = createRepoGitStore()
    const tree = () => buildTree([], git, undefined, undefined, undefined, pins())
    const rpc = vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockImplementation(async (_, req) =>
      reply(...(req.locations ?? []).map(loc => id(loc.path === '/a' ? 1 : 2))))
    const order = createSidebarLocationsStore(ws, tree, {
      synced: () => true,
      workers: () => new Set(['A']),
      online: () => true,
      pinsPending: () => false,
      pins,
      hydrated: () => true,
      checkoutRoot: () => undefined,
      setRoot: vi.fn(),
      refreshPins: vi.fn(),
    })
    await settle()
    const key = tree().places[1]!.key
    expect(order.movable(key)).toBe(false)
    expect(rpc.mock.calls.flatMap(([, req]) => req.locations?.map(p => p.path))).toEqual(['/a'])
    setReady(true)
    await settle()
    expect(order.movable(key)).toBe(true)
    expect(order.order().get(key)).toBe(1)
    expect(h.submittedCommands).toHaveLength(0)
  }))
})
