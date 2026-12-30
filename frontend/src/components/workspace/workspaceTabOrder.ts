import type { TabNode, TabTree } from './workspaceTabTree.model'
import type { WorkspaceTreeInputs } from './workspaceTree'
import type { LocationSources } from '~/stores/sidebarLocations.store'
import { createMemo } from 'solid-js'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { createSidebarLocationsStore } from '~/stores/sidebarLocations.store'
import { tabKey } from '~/stores/tab.helpers'
import { locationSortOrder } from './workspaceListState'
import { orderLocations } from './workspaceTabTree.model'
import { createWorkspaceTree } from './workspaceTree'

export interface RowMembership {
  parent: string | undefined
  place: string
  siblings: readonly string[]
  pinned: boolean
  known: boolean
}

/** Traverse every sibling list before the renderer folds or windows any rows. */
export function indexWorkspaceTabs(tree: TabTree) {
  const rows = new Map<string, RowMembership>()
  const pinned = new Map<string, string[]>()
  const others = new Map<string, string[]>()
  const stack: { node: TabNode, membership: RowMembership }[] = []
  function schedule(nodes: readonly TabNode[], place: string, known: boolean, parent?: string) {
    const partitions = [nodes.filter(n => n.tab.pinned), nodes.filter(n => !n.tab.pinned)]
    const groups = partitions.map(list => list.map(n => tabKey(n.tab)))
    for (let i = nodes.length - 1; i >= 0; i--) {
      const node = nodes[i]!
      const isPinned = !!node.tab.pinned
      stack.push({ node, membership: { place, parent, known, pinned: isPinned, siblings: groups[isPinned ? 0 : 1]! } })
    }
  }
  for (const place of tree.places) {
    schedule(place.nodes, place.key, place.kind !== 'pending' && place.kind !== 'unavailable')
    while (stack.length) {
      const { node, membership } = stack.pop()!
      const key = tabKey(node.tab)
      rows.set(key, membership)
      const tileId = node.tab.tileId
      if (tileId) {
        const partition = membership.pinned ? pinned : others
        const list = partition.get(tileId)
        if (list)
          list.push(key)
        else
          partition.set(tileId, [key])
      }
      if (node.children.length)
        schedule(node.children, place.key, true, key)
    }
  }
  for (const [tileId, first] of pinned)
    others.set(tileId, first.concat(others.get(tileId) ?? []))
  return { rows, tiles: others }
}

export function createWorkspaceTabOrder(props: WorkspaceTreeInputs, sources?: LocationSources) {
  const base = createWorkspaceTree(props)
  const locations = sources && createSidebarLocationsStore(props.workspaceId, base, sources)
  const tree = createMemo(() => {
    const current = base()
    const groups = current.places.filter(p => p.kind === 'checkout' || p.kind === 'directory')
    const ordered = orderLocations(groups, locationSortOrder(), locations?.order(), props.workerInfoFn, locations?.identity)
    if (shallowEqualArrays(groups, ordered))
      return current
    return { ...current, places: [...ordered, ...current.places.slice(groups.length)] }
  })
  const index = createMemo(() => indexWorkspaceTabs(tree()))
  return {
    tree,
    locations,
    row: (key: string) => index().rows.get(key),
    tabs: () => index().rows.keys(),
    reorderPeers(key: string) {
      const row = index().rows.get(key)
      return row?.known ? row.siblings : undefined
    },
    keysForTile: (id: string) => index().tiles.get(id),
  }
}

export type WorkspaceTabOrder = ReturnType<typeof createWorkspaceTabOrder>
