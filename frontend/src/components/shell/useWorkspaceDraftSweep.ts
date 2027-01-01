import type { LayoutState, Projection } from '~/lib/layout'
import type { ClosedTabStore } from '~/stores/closedTabs.store'
import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { createSectionStore } from '~/stores/section.store'
import type { SideChatsStore } from '~/stores/sideChats.store'
import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { createEffect, createMemo, untrack } from 'solid-js'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout'
import { sameKeys } from '~/lib/sameKeys'

interface WorkspaceDraftSweepDeps {
  drafts: DraftTabStore
  closedTabs: ClosedTabStore
  sideChats: Pick<SideChatsStore, 'cardWorkspaceIds' | 'dropWorkspace'>
  titles: Pick<WorkspaceTitlesStore, 'sweep'>
  sectionStore: ReturnType<typeof createSectionStore>
  layoutState: () => LayoutState | null
  projection: () => Projection | null
  layoutStore: Pick<ReturnType<typeof createLayoutStore>, 'tileOrderFor' | 'hasProjectedTreeFor'>
  floatingWindowStore: Pick<ReturnType<typeof createFloatingWindowStore>, 'getAllTileIdsFor'>
  isBootstrapped: () => boolean
}

/**
 * Deletes the drafts, the closed tabs, the cards of side chats, and the stored title of a deleted
 * workspace, and moves the drafts whose tile is gone.
 *
 * A layout that ends does not mean a deletion, because the Hub pushes no layout for an
 * archived workspace. A section item places each workspace that exists, active or archived,
 * so a workspace is deleted when both are gone.
 */
export function useWorkspaceDraftSweep(deps: WorkspaceDraftSweepDeps): void {
  const { drafts, closedTabs, sideChats, sectionStore, layoutStore, floatingWindowStore } = deps

  /** The confirmed and the current layout of one account, or undefined while they do not match. */
  const layouts = () => {
    const confirmed = getLayoutBridge()?.confirmedState()
    const current = deps.layoutState()
    return confirmed && current && confirmed.userId === current.userId
      ? { confirmed, current }
      : undefined
  }
  // Before the items loaded, and after a failed load, nothing says that a workspace is gone.
  const isPlaced = (id: string) => !sectionStore.state.loaded
    || sectionStore.state.error !== null
    || sectionStore.getSectionForWorkspace(id) !== undefined

  createEffect(() => {
    if (!deps.isBootstrapped())
      return
    const state = layouts()
    if (!state)
      return
    const { confirmed, current } = state
    const workspaces = new Set(drafts.all().map(d => d.workspaceId))
    for (const id of workspaces) {
      if (!id)
        continue
      if (!confirmed.workspaces[id]) {
        if (!current.workspaces[id] && !isPlaced(id))
          untrack(() => drafts.deleteWorkspace(id))
        continue
      }
      const main = layoutStore.tileOrderFor(id)
      if (!main.length || !layoutStore.hasProjectedTreeFor(id))
        continue
      const projected = [
        ...main,
        ...floatingWindowStore.getAllTileIdsFor(id),
      ]
      // A temporary disappearance cannot transfer ownership. A newly created
      // draft may still belong to the leaf that a pending command created.
      const leaves = projected.filter(tile => confirmed.nodes[tile]?.kind === NodeKind.LEAF)
      if (current.nodes !== confirmed.nodes) {
        const visible = new Set(leaves)
        for (const node of Object.values(confirmed.nodes)) {
          if (node.workspaceId === id && node.kind === NodeKind.LEAF && !visible.has(node.nodeId))
            leaves.push(node.nodeId)
        }
      }
      drafts.reconcileDrafts(id, leaves, tabId => confirmed.tabs[tabId]?.tileId, tile => current.nodes[tile]?.kind === NodeKind.LEAF)
    }
  })

  const projectedWorkspaceIds = createMemo<Set<string>>(
    () => new Set(deps.projection()?.workspaces.keys()),
    new Set(),
    { equals: sameKeys },
  )
  createEffect(() => {
    if (!deps.isBootstrapped())
      return
    projectedWorkspaceIds()
    const used = new Set([...closedTabs.workspaceIds(), ...sideChats.cardWorkspaceIds()])
    if (used.size === 0)
      return
    const deleted = [...used].filter(id => !isPlaced(id))
    const state = untrack(layouts)
    if (!state)
      return
    for (const id of deleted) {
      if (state.confirmed.workspaces[id] || state.current.workspaces[id])
        continue
      untrack(() => {
        closedTabs.deleteWorkspace(id)
        sideChats.dropWorkspace(id)
      })
    }
  })
  createEffect(() => {
    // Without the items, `isPlaced` says nothing about the workspaces that exist.
    if (!deps.isBootstrapped() || !sectionStore.state.loaded || sectionStore.state.error !== null)
      return
    projectedWorkspaceIds()
    const state = untrack(layouts)
    if (state)
      deps.titles.sweep(id => isPlaced(id) || Boolean(state.confirmed.workspaces[id] ?? state.current.workspaces[id]))
  })
}
