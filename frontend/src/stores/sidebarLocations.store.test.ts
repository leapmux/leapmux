import type { Tab } from './tab.types'
import type { LayoutCommandOutcome } from '~/lib/layout'
import type { TestLayoutBridgeHandle } from '~/test-support/layoutBridge'
import { create } from '@bufbuild/protobuf'
import { batch, createEffect, createRoot, createSignal, onCleanup } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerGit, workerPrivate } from '~/api/workerRpc'
import { createCheckoutDiscovery } from '~/components/shell/fileTabCheckout'
import { useTabHydrators } from '~/components/shell/useTabHydrators'
import { buildTree, orderLocations } from '~/components/workspace/workspaceTabTree.model'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCheckoutDiscovery, ResolveCheckoutRootsResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutCommandCommittedSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { CheckoutPinState, ResolveCheckoutPinsResponseSchema, ResolveSidebarLocationsResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { getLayoutBridge, layoutStateFromSnapshot } from '~/lib/layout'
import { generateId } from '~/lib/sync/id'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { snapshotFromLayoutState } from '~/test-support/layoutState'
import { createTestTabStores } from '~/test-support/tabStores'
import { createCheckoutPinsStore } from './checkoutPins.store'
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
  const [visibleTree, setTree] = createSignal(tree)
  const store = createSidebarLocationsStore(workspaceId, visibleTree, {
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
  return { store, setOnline, setTree, tree, a: tree.places[0]!.key, b: tree.places[1]!.key }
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

  it('retries a failed maintenance write after a full read of the same inventory', () => withTestLayoutBridge(async (h) => {
    const ws = h.workspaceId
    h.mutateConfirmed(state => ({
      ...state,
      workspaces: { [ws]: { ...state.workspaces[ws]!, locationsArranged: true } },
    }))
    const failed = deferred<LayoutCommandOutcome>()
    h.onCommit = vi.fn()
      .mockReturnValueOnce(failed.promise)
      .mockResolvedValue({ kind: 'committed', value: create(LayoutCommandCommittedSchema) })
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    setup(h)
    await settle()
    expect(h.submittedCommands.map(cmd => cmd.kind.case)).toEqual(['setLocationOrder'])
    failed.resolve({ kind: 'unknown', idempotencyKey: 'maintenance' })
    await settle()
    expect(h.submittedCommands).toHaveLength(1)

    h.setConfirmedState({ ...h.confirmedState })
    await settle()
    expect(h.submittedCommands.map(cmd => cmd.kind.case)).toEqual(['setLocationOrder', 'setLocationOrder'])
    expect(h.confirmedState.workspaces[ws]!.locationRanks).toEqual([rank('A', 2), rank('A', 1)])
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

  it('retains known identities while an inactive archive has no layout', () => withTestLayoutBridge(async (h) => {
    const rpc = vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    const { store, setOnline, setTree, tree, a, b } = setup(h)
    await settle()
    expect(await store.move(b, a, false)).toMatchObject({ kind: 'committed' })
    const archived = h.confirmedState
    batch(() => {
      h.setConfirmedState({ ...archived, workspaces: {}, tabs: {}, nodes: {} })
      setTree({ ...tree, places: [], roots: [] })
    })
    await settle()
    expect(store.movable(b)).toBe(false)
    expect(h.submittedCommands).toHaveLength(1)
    expect(rpc).toHaveBeenCalledOnce()

    batch(() => {
      setOnline(false)
      h.setConfirmedState(archived)
      setTree(tree)
    })
    await settle()
    expect(store.order().get(b)).toBe(0)
    expect(store.movable(a)).toBe(true)
    expect(await store.move(a, b, false)).toMatchObject({ kind: 'committed' })
    expect(h.submittedCommands.map(command => command.kind.case)).toEqual(['moveLocation', 'moveLocation'])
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

  it.each([true, false])('projects a reorder while the maintenance reply is held (commit: %s)', accepted => withTestLayoutBridge(async (h) => {
    const ws = h.workspaceId
    const ids = [rank('A', 1), rank('B', 9), rank('C', 3), rank('A', 2)]
    h.mutateConfirmed(state => ({
      ...state,
      workspaces: { [ws]: { ...state.workspaces[ws]!, locationsArranged: true, locationRanks: ids } },
    }))
    const maintenance = deferred<LayoutCommandOutcome>()
    const moved = deferred<LayoutCommandOutcome>()
    h.onCommit = vi.fn().mockReturnValueOnce(maintenance.promise).mockReturnValueOnce(moved.promise)
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    const { store, a, b } = setup(h, true)
    await settle()
    expect(h.submittedCommands.map(cmd => cmd.kind.case)).toEqual(['setLocationOrder'])

    const move = store.move(b, a, false)
    const outgoing = h.submittedCommands[1]?.kind
    expect(outgoing?.case).toBe('moveLocation')
    if (outgoing?.case !== 'moveLocation')
      throw new Error('Expected a location move')
    expect(outgoing.value).toMatchObject({
      workspaceId: ws,
      locationId: id(2),
      anchorLocationId: id(1),
      after: false,
      movableLocationIds: [id(1), id(2)],
      inventory: { expectedLocations: ids, expectedPins: [], removedLocationIds: [id(9)], addedLocations: [] },
    })
    expect(outgoing.value.inventory?.expectedRoots.map(r => r.tab?.tabId).sort()).toEqual(['a', 'b', 'cold'])
    expect(h.speculativeState.workspaces[ws]!.locationRanks).toEqual([rank('A', 2), rank('C', 3), rank('A', 1)])
    maintenance.resolve(accepted
      ? { kind: 'committed', value: create(LayoutCommandCommittedSchema) }
      : { kind: 'rejected', reason: new Error('refused') })
    await settle()
    expect(h.speculativeState.workspaces[ws]!.locationRanks).toEqual([rank('A', 2), rank('C', 3), rank('A', 1)])
    moved.resolve({ kind: 'committed', value: create(LayoutCommandCommittedSchema) })
    expect((await move)?.kind).toBe('committed')
    expect(h.confirmedState.workspaces[ws]!.locationRanks).toEqual([rank('A', 2), rank('C', 3), rank('A', 1)])
    expect(h.submittedCommands).toHaveLength(2)
  }))

  it('shares one Worker discovery across an agent, file and pinned path', () => withTestLayoutBridge(async (h) => {
    const { workspaceId, rootTileId: tileId } = h
    setStorageAccountForTests(h.userId)
    const discovery = createCheckoutDiscovery()
    onCleanup(discovery.clear)
    const pinId = generateId()
    const workingDir = '/shared'
    h.mutateConfirmed(state => ({
      ...state,
      workspaces: { [workspaceId]: { ...state.workspaces[workspaceId]!, pins: [{ workerId: 'A', pinId }] } },
    }))
    const held = deferred<ReturnType<typeof checkoutReply>>()
    function checkoutReply() {
      return create(ResolveCheckoutRootsResponseSchema, {
        results: [{ workingDir, discovery: GitCheckoutDiscovery.NO_WORKTREE }],
      })
    }
    const rpc = vi.spyOn(workerGit, 'resolveCheckoutRoots').mockReturnValueOnce(held.promise)
    const unary = vi.spyOn(workerGit, 'getGitInfo')
    vi.spyOn(workerPrivate, 'resolveCheckoutPins').mockResolvedValue(create(ResolveCheckoutPinsResponseSchema, {
      locations: [{ pinId, state: CheckoutPinState.READY, path: workingDir }],
    }))
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1)))
    const stores = createTestTabStores(workspaceId)
    const repoGit = createRepoGitStore()
    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
      discoverCheckouts: discovery.read,
    })
    useTabHydrators({ hubUserId: () => h.userId, catalogFallbackReplayId: () => undefined, view: stores.view, metadata: stores.metadata, discoverCheckouts: discovery.read })
    createSidebarLocationsStore(workspaceId, () => buildTree(stores.view.forWorkspace(workspaceId), repoGit, undefined, undefined, undefined, pins.forWorkspace(workspaceId)), {
      online: () => true,
      synced: () => true,
      pinsPending: () => false,
      workers: () => new Set(['A']),
      pins: () => pins.forWorkspace(workspaceId),
      hydrated: tab => stores.metadata.get(tab)?.hydrated === true,
      checkoutRoot: tab => stores.metadata.get(tab)?.checkoutRoot,
      setRoot: (tab, checkoutRoot) => stores.metadata.patch(tab, { checkoutRoot }),
      refreshPins: pins.resolvePins,
      discoverCheckouts: discovery.read,
    })
    batch(() => {
      for (const [tab, type] of [['agent', TabType.AGENT], ['file', TabType.FILE]] as const) {
        stores.metadata.patch(tab, { hydrated: true, workingDir })
        addTestTab({ id: tab, type, tileId, workerId: 'A' })
      }
    })
    await settle()
    expect(rpc).toHaveBeenCalledExactlyOnceWith('A', { workingDirs: [workingDir] }, expect.anything())
    expect(pins.ready(pinId)).toBe(false)
    held.resolve(checkoutReply())
    await settle()
    expect(stores.metadata.get('agent')?.checkoutRoot).toBe('')
    expect(stores.metadata.get('file')?.checkoutRoot).toBe('')
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({ classified: true, state: 'ready', path: workingDir })
    expect(rpc).toHaveBeenCalledOnce()
    expect(unary).not.toHaveBeenCalled()
  }))

  it('resolves three hydrated terminal folders when the Worker finishes bootstrapping', () => withTestLayoutBridge(async (h) => {
    const { workspaceId, rootTileId: tileId } = h
    const dirs = ['/a', '/b', '/c']
    const tabs = dirs.map((workingDir, i): Tab => {
      const tabId = String(i)
      addTestTab({ id: tabId, type: TabType.TERMINAL, tileId, workerId: 'A' })
      return { id: tabId, type: TabType.TERMINAL, workingDir, workspaceId, tileId, workerId: 'A' }
    })
    const tree = buildTree(tabs, createRepoGitStore())
    const discovery = createCheckoutDiscovery()
    onCleanup(discovery.clear)
    const [ready, setReady] = createSignal(false)
    createEffect((previous: boolean | undefined) => {
      const next = ready()
      if (previous !== undefined && next !== previous)
        discovery.invalidate('A')
      return next
    })
    const [classified, setClassified] = createSignal(new Map<string, string>())
    const first = deferred<ReturnType<typeof checkoutReply>>()
    function checkoutReply(workingDirs = dirs) {
      return create(ResolveCheckoutRootsResponseSchema, {
        results: workingDirs.map(workingDir => ({ workingDir, discovery: GitCheckoutDiscovery.NO_WORKTREE })),
      })
    }
    const rpc = vi.spyOn(workerGit, 'resolveCheckoutRoots')
      .mockReturnValueOnce(first.promise)
      .mockImplementation(async (_worker, req) => checkoutReply(req.workingDirs))
    const identities = vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2), id(3)))
    const store = createSidebarLocationsStore(workspaceId, () => tree, {
      synced: () => true,
      workers: () => new Set(['A']),
      online: () => true,
      pinsPending: () => false,
      pins: () => [],
      hydrated: () => true,
      checkoutRoot: tabId => classified().get(tabId),
      setRoot: (tabId, root) => setClassified(old => new Map(old).set(tabId, root)),
      refreshPins: vi.fn(),
      discoverCheckouts: discovery.read,
      discoveryGeneration: discovery.generation,
    })
    await settle()
    expect(rpc).toHaveBeenCalledOnce()
    expect(identities).not.toHaveBeenCalled()
    setReady(true)
    await settle()
    first.resolve(checkoutReply())
    await settle()
    expect(tree.places.map(place => store.movable(place.key))).toEqual([true, true, true])
    expect(rpc).toHaveBeenCalledTimes(2)
    expect(identities).toHaveBeenCalledOnce()
    expect(h.submittedCommands).toHaveLength(0)
  }))

  it('projects a second gesture against the first arrangement before the Hub replies', () => withTestLayoutBridge(async (h) => {
    vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockResolvedValue(reply(id(1), id(2)))
    const first = deferred<LayoutCommandOutcome>()
    const second = deferred<LayoutCommandOutcome>()
    h.onCommit = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const { store, a, b } = setup(h)
    await settle()
    const moveFirst = store.move(b, a, false)
    expect(store.order().get(b)).toBe(0)
    const moveSecond = store.move(a, b, false)
    expect(store.order().get(a)).toBe(0)
    expect(h.submittedCommands.map(cmd => cmd.kind.case === 'moveLocation' && !!cmd.kind.value.inventory)).toEqual([true, false])
    const committed: LayoutCommandOutcome = { kind: 'committed', value: create(LayoutCommandCommittedSchema) }
    first.resolve(committed)
    expect((await moveFirst)?.kind).toBe('committed')
    expect(store.order().get(a)).toBe(0)
    second.resolve(committed)
    expect((await moveSecond)?.kind).toBe('committed')
    expect(h.confirmedState.workspaces[h.workspaceId]!.locationRanks).toEqual([rank('A', 1), rank('A', 2)])
  }))

  it('keeps the arrangement when only viewers remain and appends by creation order after reload', () => withTestLayoutBridge(async (h) => {
    const { workspaceId, rootTileId: tileId } = h
    const git = createRepoGitStore()
    const [tabs, setTabs] = createSignal<Tab[]>([])
    const tree = () => buildTree(tabs(), git)
    const resp = vi.spyOn(workerPrivate, 'resolveSidebarLocations').mockImplementation(async (_, request) =>
      reply(...(request.locations ?? []).map(location => id(location.path!.charCodeAt(1)))))
    function place(id: string, dir: string, rev: bigint) {
      addTestTab({ type: TabType.AGENT, id, workerId: 'A', tileId, createdRev: rev })
      setTabs(rows => [...rows, { type: TabType.AGENT, workspaceId, workerId: 'A', tileId, id, workingDir: dir, createdRev: rev }])
    }
    function mount() {
      return createRoot(dispose => ({
        dispose,
        store: createSidebarLocationsStore(workspaceId, tree, {
          synced: () => true,
          workers: () => new Set(['A']),
          online: () => true,
          pinsPending: () => false,
          pins: () => [],
          hydrated: () => true,
          checkoutRoot: () => '',
          setRoot: vi.fn(),
          refreshPins: vi.fn(),
        }),
      }))
    }
    const first = mount()
    batch(() => {
      place('a', '/a', 1n)
      place('b', '/b', 2n)
    })
    await settle()
    const [a, b] = tree().places
    await first.store.move(b!.key, a!.key, false)
    expect(h.confirmedState.workspaces[workspaceId]!.locationsArranged).toBe(true)
    batch(() => {
      addTestTab({ type: TabType.IMAGE, id: 'viewer', workerId: 'A', tileId })
      h.mutateConfirmed(state => ({ ...state, tabs: { viewer: state.tabs.viewer! } }))
      setTabs([{ type: TabType.IMAGE, id: 'viewer', workerId: 'A', workspaceId, tileId }])
    })
    await settle()
    expect(tree().places.map(place => place.kind)).toEqual(['viewers'])
    expect(h.confirmedState.workspaces[workspaceId]!.locationRanks).toEqual([])

    const saved = snapshotFromLayoutState(h.confirmedState)!
    first.dispose()
    h.setConfirmedState(layoutStateFromSnapshot(saved))
    const reloaded = mount()
    batch(() => {
      place('z', '/z', 3n)
      place('a2', '/a', 4n)
    })
    await settle()
    const locations = tree().places.filter(p => p.kind === 'directory')
    const manual = { key: 'manual', direction: 'asc' } as const
    expect(orderLocations(locations, manual, reloaded.store.order()).map(p => p.kind === 'directory' && p.dir)).toEqual(['/z', '/a'])
    expect(orderLocations(locations, manual).map(p => p.kind === 'directory' && p.dir)).toEqual(['/a', '/z'])
    expect(h.confirmedState.workspaces[workspaceId]!.locationRanks).toEqual([rank('A', 122), rank('A', 97)])
    expect(resp.mock.calls.flatMap(([, req]) => req.locations?.map(location => location.path))).toContain('/z')
    reloaded.dispose()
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
