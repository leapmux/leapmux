import type { LayoutState, Projection } from '~/lib/layout'
import type { ClosedTabStore } from '~/stores/closedTabs.store'
import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { createSectionStore } from '~/stores/section.store'
import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { createEffect, createMemo, untrack } from 'solid-js'
import { getLayoutBridge } from '~/lib/layout'
import { sameKeys } from '~/lib/sameKeys'

interface WorkspaceDraftSweepDeps {
  drafts: DraftTabStore
  closedTabs: ClosedTabStore
  titles: Pick<WorkspaceTitlesStore, 'sweep'>
  sectionStore: ReturnType<typeof createSectionStore>
  layoutState: () => LayoutState | null
  projection: () => Projection | null
  layoutStore: Pick<ReturnType<typeof createLayoutStore>, 'tileOrderFor' | 'hasProjectedTreeFor'>
  floatingWindowStore: Pick<ReturnType<typeof createFloatingWindowStore>, 'getAllTileIdsFor'>
  isBootstrapped: () => boolean
}

/**
 * Deletes the drafts, the closed tabs, and the stored title of a deleted workspace, and moves
 * the drafts whose tile is gone.
 *
 * A layout that ends does not mean a deletion, because the Hub pushes no layout for an
 * archived workspace. A section item places each workspace that exists, active or archived,
 * so a workspace is deleted when both are gone.
 */
export function useWorkspaceDraftSweep(deps: WorkspaceDraftSweepDeps): void {
  const { drafts, closedTabs, sectionStore, layoutStore, floatingWindowStore } = deps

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
      const leaves = [
        ...main,
        ...floatingWindowStore.getAllTileIdsFor(id),
      ]
      drafts.reconcileDrafts(id, leaves, tabId => current.tabs[tabId]?.tileId)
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
    const closed = closedTabs.workspaceIds()
    if (closed.length === 0)
      return
    const deleted = closed.filter(id => !isPlaced(id))
    const state = untrack(layouts)
    if (!state)
      return
    for (const id of deleted) {
      if (!state.confirmed.workspaces[id] && !state.current.workspaces[id])
        untrack(() => closedTabs.deleteWorkspace(id))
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
