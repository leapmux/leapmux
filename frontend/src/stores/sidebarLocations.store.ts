import type { Accessor } from 'solid-js'
import type { ResolvedPin } from './checkoutPins.store'
import type { SidebarLocation, TabTree } from '~/components/workspace/workspaceTabTree.model'
import type { LayoutLocation, LayoutState } from '~/lib/layout/state'
import { create } from '@bufbuild/protobuf'
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { readCheckoutRoots } from '~/components/shell/fileTabCheckout'
import { effectiveTabDirectory } from '~/components/workspace/workspaceTabTree.model'
import { MAX_ARTIFACT_BATCH } from '~/generated/contracts/artifacts'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutCommandSchema, MoveLocationCommandSchema, SetLocationOrderCommandSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout'
import { locationKey } from '~/lib/layout/state'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { cmpStr } from '~/lib/sync/id'
import { submitLocationOrder } from './tabOps'

export interface LocationSources {
  synced: () => boolean
  workers: () => ReadonlySet<string> | undefined
  online: (worker: string) => boolean
  pinsPending: () => boolean
  pins: () => readonly ResolvedPin[]
  hydrated: (id: string) => boolean
  checkoutRoot: (id: string) => string | undefined
  setRoot: (id: string, root: string) => void
  refreshPins: (ids: string[]) => Promise<void>
}

function pathOf(place: SidebarLocation) {
  return place.kind === 'checkout' ? place.gitToplevel : place.dir
}

function compareNewLocations(a: SidebarLocation, b: SidebarLocation) {
  const oldest = (p: SidebarLocation) => p.nodes.reduce<bigint | undefined>((min, { tab }) =>
    tab.createdRev && (!min || tab.createdRev < min) ? tab.createdRev : min, undefined)
  const left = oldest(a)
  const right = oldest(b)
  if (left !== right)
    return !left ? 1 : !right || left < right ? -1 : 1
  if (!a.nodes.length && !b.nodes.length)
    return cmpStr(a.pinIds?.[0] ?? '', b.pinIds?.[0] ?? '')
  return Number(!a.nodes.length) - Number(!b.nodes.length)
}

function candidateRoots(state: LayoutState, workspaceId: string) {
  return Object.values(state.tabs).filter(tab => tab.workspaceId === workspaceId && !tab.parentTabId)
}

/** Resolve private place keys before a gesture. Only the opaque IDs enter layout commands. */
export function createSidebarLocationsStore(workspaceId: string, tree: Accessor<TabTree>, sources: LocationSources) {
  const [known, setKnown] = createSignal<ReadonlyMap<string, LayoutLocation>>(new Map())
  const [verified, setVerified] = createSignal<string>()
  const registered = (id: string) => sources.workers()?.has(id) !== false
  const places = createMemo(() => {
    // A saved path alone cannot distinguish a folder from a checkout. Keep
    // such a pin visible but leave its slot out of the movable set.
    const classified = new Set(sources.pins().filter(pin => pin.state === 'ready' || pin.classified).map(pin => pin.pinId))
    return tree().places.filter((place): place is SidebarLocation =>
      (place.kind === 'checkout' || place.kind === 'directory') && registered(place.workerId)
      && (place.nodes.length > 0 || !!place.pinIds?.some(id => classified.has(id))))
  })
  const confirmed = () => getLayoutBridge()?.confirmedState()
  const projected = () => getLayoutBridge()?.speculativeState()
  const saved = () => confirmed()?.workspaces[workspaceId]?.locationRanks ?? []
  const roots = createMemo(() => {
    const state = confirmed()
    return state ? candidateRoots(state, workspaceId) : []
  })
  const stable = createMemo(() => {
    const bridge = getLayoutBridge()
    if (!bridge || !sources.synced() || sources.pinsPending())
      return false
    const state = bridge.confirmedState()
    const current = bridge.speculativeState()
    if (!state?.workspaces[workspaceId] || !current?.workspaces[workspaceId])
      return false
    if (current.workspaces[workspaceId] !== state.workspaces[workspaceId])
      return false
    // Each lazy archive merge allocates a new map. Compare only the workspace's candidates.
    if (current.tabs !== state.tabs) {
      const candidates = candidateRoots(current, workspaceId)
      if (candidates.length !== roots().length || candidates.some((row) => {
        const base = state.tabs[row.tabId]
        return base?.workspaceId !== workspaceId || base.tileId !== row.tileId || base.workerId !== row.workerId
          || base.tabType !== row.tabType || base.parentTabId !== row.parentTabId || base.parentRev !== row.parentRev
      })) {
        return false
      }
    }
    return !bridge.steps().some(({ cmd }) => {
      const { kind } = cmd
      return (kind.case === 'addCheckoutPin' || kind.case === 'removeCheckoutPin' || kind.case === 'moveLocation' || kind.case === 'setLocationOrder')
        && kind.value.workspaceId === workspaceId
    })
  })

  // Ignore title, sort order and progress changes. A changed membership or
  // private classification invalidates an outstanding absence check.
  const inputs = createMemo(() => [
    ...places().map(p => JSON.stringify([p.key, sources.online(p.workerId), p.nodes.map(n => JSON.stringify([n.tab.id, effectiveTabDirectory(n.tab)])).sort()])).sort(),
    ...roots().map(r => JSON.stringify([r.tabId, r.workerId, r.parentRev.toString(), sources.hydrated(r.tabId), sources.checkoutRoot(r.tabId)])).sort(),
    ...sources.pins().map(p => JSON.stringify([p.pinId, p.state, p.path, p.gitToplevel, p.classified])).sort(),
  ], [], { equals: shallowEqualArrays })
  const proofKey = () => JSON.stringify([inputs(), saved().map(rank => locationKey(rank.locationId))])

  async function resolve(workerId: string, candidates: SidebarLocation[], signal: AbortSignal) {
    const resolved = new Map<string, LayoutLocation>()
    const ids = new Set<string>()
    for (let i = 0; i < candidates.length; i += MAX_ARTIFACT_BATCH) {
      const chunk = candidates.slice(i, i + MAX_ARTIFACT_BATCH)
      const locations = chunk.map(p => ({ path: pathOf(p), checkout: p.kind === 'checkout' }))
      const response = await workerPrivate.resolveSidebarLocations(workerId, { workspaceId, locations }, { signal }).catch(() => undefined)
      if (signal.aborted || response?.locationIds.length !== chunk.length)
        return
      for (const [index, locationId] of response.locationIds.entries()) {
        if (locationId.length !== 32 || ids.has(locationKey(locationId)))
          return
        ids.add(locationKey(locationId))
        resolved.set(chunk[index]!.key, { workerId, locationId })
      }
    }
    setKnown((previous) => {
      for (const row of previous.values()) {
        if (ids.has(locationKey(row.locationId)))
          return previous
      }
      return new Map([...previous, ...resolved])
    })
  }

  // File and Browser hydration already batches their directory reads. Only
  // classify other ambiguous directories here. A failed chunk proves nothing.
  async function classify(worker: string, group: SidebarLocation[], signal: AbortSignal, fresh: boolean) {
    const folders = new Map<string, { expected: string, tabs: string[] }>()
    for (const place of group) {
      for (const { tab } of place.nodes) {
        if (!fresh && (place.kind === 'checkout' || tab.type === TabType.FILE || tab.type === TabType.BROWSER
          || sources.checkoutRoot(tab.id) !== undefined)) {
          continue
        }
        // A nested folder can become its own checkout while the outer root stays unchanged.
        const path = effectiveTabDirectory(tab)
        if (!path)
          return false
        const expected = place.kind === 'checkout' ? place.gitToplevel : ''
        const existing = folders.get(path)
        if (existing && existing.expected !== expected)
          return false
        if (existing)
          existing.tabs.push(tab.id)
        else
          folders.set(path, { expected, tabs: [tab.id] })
      }
    }
    const results = await readCheckoutRoots(worker, folders.keys(), signal).catch(() => undefined)
    if (!results || signal.aborted)
      return false
    let valid = true
    batch(() => {
      for (const [path, { expected, tabs }] of folders) {
        const root = results.get(path)
        if (root !== expected)
          valid = false
        if (root === undefined)
          continue
        for (const id of tabs) {
          if (sources.checkoutRoot(id) !== root)
            sources.setRoot(id, root)
        }
      }
    })
    return valid
  }

  function groups() {
    const workers = new Map<string, SidebarLocation[]>()
    for (const place of places()) {
      const group = workers.get(place.workerId)
      if (group)
        group.push(place)
      else
        workers.set(place.workerId, [place])
    }
    return workers
  }
  createEffect(() => {
    inputs()
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    untrack(() => {
      const current = new Set(places().map(place => place.key))
      setKnown(previous => [...previous.keys()].every(key => current.has(key))
        ? previous
        : new Map([...previous].filter(([key]) => current.has(key))))
      for (const [worker, group] of groups()) {
        if (!sources.online(worker))
          continue
        void classify(worker, group, controller.signal, false)
        const missing = group.filter(p => !known().has(p.key) && p.nodes.every(({ tab }) =>
          sources.hydrated(tab.id) && (p.kind === 'checkout' || sources.checkoutRoot(tab.id) !== undefined)))
        if (missing.length)
          void resolve(worker, missing, controller.signal)
      }
    })
  })

  const complete = createMemo(() => {
    if (!stable() || !sources.workers())
      return false
    const state = confirmed()!
    const visible = new Set(tree().roots.map(n => n.tab.id))
    return !tree().places.some(p => (p.kind === 'pending' || p.kind === 'unavailable') && registered(p.workerId))
      && sources.pins().every(p => !registered(p.workerId) || p.state === 'ready' || (p.state === 'offline' && p.classified))
      && roots().every(row => !registered(row.workerId) || (sources.hydrated(row.tabId)
        && (row.nativeRootAgentId || visible.has(row.tabId)) && state.tabs[row.tabId]?.tileId === projected()?.tabs[row.tabId]?.tileId))
      && places().every(p => known().has(p.key))
  })

  const candidates = createMemo(() => new Set([...roots(), ...confirmed()?.workspaces[workspaceId]?.pins ?? []].map(row => row.workerId)))
  const absentWorker = (id: string) => !registered(id) || !candidates().has(id)
  const needsProof = createMemo(() => {
    const keys = new Set(Array.from(known().values(), rank => locationKey(rank.locationId)))
    return saved().some(rank => !absentWorker(rank.workerId) && !keys.has(locationKey(rank.locationId)))
  })
  createEffect(() => {
    if (!complete() || !needsProof())
      return
    const key = proofKey()
    onCleanup(() => setVerified(undefined))
    const workers = groups()
    if ([...workers.keys()].some(id => !sources.online(id)))
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    const pinIds = sources.pins().filter(p => registered(p.workerId)).map(p => p.pinId)
    const checks = Array.from(workers, ([worker, group]) => classify(worker, group, controller.signal, true))
    void Promise.all([Promise.all(checks), pinIds.length ? sources.refreshPins(pinIds) : undefined]).then(([results]) => {
      if (!controller.signal.aborted && results.every(Boolean) && key === proofKey())
        setVerified(key)
    }).catch(() => {
      // Preserve every saved slot until discovery succeeds.
    })
  })

  const model = createMemo(() => {
    const ws = projected()?.workspaces[workspaceId]
    const order = new Map<string, number>()
    const movable = new Map<string, Uint8Array>()
    if (!ws)
      return { order, movable }
    const canReplace = complete() && (!needsProof() || verified() === proofKey())
    const existing = new Map(ws.locationRanks.map((r, i) => [locationKey(r.locationId), i]))
    const present = new Set<string>()
    const additions: SidebarLocation[] = []
    for (const p of places()) {
      const rank = known().get(p.key)
      if (!rank)
        continue
      const key = locationKey(rank.locationId)
      present.add(key)
      const index = existing.get(key)
      if (index !== undefined)
        order.set(p.key, index)
      else if (canReplace)
        additions.push(p)
      if (index !== undefined || canReplace)
        movable.set(p.key, rank.locationId)
    }
    if (ws.locationsArranged)
      additions.sort((a, b) => compareNewLocations(a, b) || cmpStr(locationKey(known().get(a.key)!.locationId), locationKey(known().get(b.key)!.locationId)))
    additions.forEach((p, i) => order.set(p.key, existing.size + i))
    const removed = stable() ? ws.locationRanks.filter(r => absentWorker(r.workerId) || (canReplace && !present.has(locationKey(r.locationId)))) : []
    const inventory = removed.length || additions.length
      ? create(SetLocationOrderCommandSchema, {
          workspaceId,
          expectedArranged: ws.locationsArranged,
          expectedLocations: [...ws.locationRanks],
          expectedRoots: roots().map(({ tabId, tabType, workerId, parentRev }) => ({ tab: { tabId, tabType }, workerId, parentRev })),
          expectedPins: [...ws.pins],
          removedLocationIds: removed.map(r => r.locationId),
          addedLocations: additions.map(p => known().get(p.key)!),
        })
      : undefined
    return { order, movable, inventory }
  })

  let lastAttempt: string | undefined
  createEffect(() => {
    const { inventory } = model()
    if (!stable() || !inventory?.expectedArranged)
      return
    const key = proofKey()
    if (key === lastAttempt)
      return
    lastAttempt = key
    const cmd = create(LayoutCommandSchema, { kind: { case: 'setLocationOrder', value: inventory } })
    void getLayoutBridge()?.submitConfirmed(cmd, { requeueOnBootChange: false })
  })

  return {
    order: () => model().order,
    movable: (key: string) => model().movable.size > 1 && model().movable.has(key),
    move(source: string, anchor: string, after: boolean) {
      const { movable, inventory } = model()
      const locationId = movable.get(source)
      const anchorLocationId = movable.get(anchor)
      if (!locationId || !anchorLocationId || source === anchor)
        return undefined
      return submitLocationOrder(create(MoveLocationCommandSchema, {
        workspaceId,
        locationId,
        anchorLocationId,
        after,
        movableLocationIds: [...movable.values()],
        ...(inventory && { inventory }),
      }))
    },
  }
}
