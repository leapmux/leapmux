import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { getLayoutBridge } from '~/lib/layout'
import { emitMoveTabToWorkspace } from '~/stores/tabOps'
import { buildSourceCleanup } from '~/stores/tileOps'

export interface UseCrossWorkspaceMoveArgs {
  getActiveWorkspaceId: () => string | null
  view: TabView
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
  focusTile: (tileId: string, workspaceId?: string) => void
  announceDetachedLinks: (count: number) => void
}

/**
 * Cross-workspace tab move.
 *
 * One MoveTabCommand updates the tile and the position, and clears each parent
 * link that would cross two workspaces.
 *
 * NO WORKER RPC, so the move works while the Worker is offline. The Worker
 * stores no workspace ID: the Hub's layout is the only place that holds the
 * workspace of a tab. When the Hub rejects the command, the sync engine reverts
 * the optimistic move.
 *
 * The tab is wherever its `tileId` resolves, in every workspace. The queued
 * command is the optimistic update, because `speculativeState` already includes
 * it.
 */
export function useCrossWorkspaceMove(args: UseCrossWorkspaceMoveArgs): {
  move: (targetWorkspaceId: string, draggedKey: string, sourceWorkspaceId?: string) => void
} {
  const {
    getActiveWorkspaceId,
    view,
    selection,
    layoutStore,
    focusTile,
    announceDetachedLinks,
  } = args

  const move = (targetWorkspaceId: string, draggedKey: string, sourceWorkspaceId?: string): void => {
    const activeWsId = getActiveWorkspaceId()
    if (!activeWsId)
      return

    const tab = view.get(draggedKey)
    if (!tab)
      return

    const state = getLayoutBridge()?.speculativeState()
    const sourceTileId = tab.tileId
    if (!state || !sourceTileId || (sourceWorkspaceId && sourceWorkspaceId !== tab.workspaceId) || tab.workspaceId === targetWorkspaceId)
      return
    const resolvedTargetTileId = layoutStore.focusedLeafIdFor(targetWorkspaceId) ?? layoutStore.firstLeafIdFor(targetWorkspaceId)
    if (!resolvedTargetTileId)
      return
    const cleanup = buildSourceCleanup(state, sourceTileId, 'window', !!layoutStore.drafts?.hasLiveDraftsOnTile(sourceTileId))
    const seq = emitMoveTabToWorkspace(tab.type, tab.id, resolvedTargetTileId, announceDetachedLinks, {
      sourceWorkspaceId: tab.workspaceId,
      sourceTileId,
      targetWorkspaceId,
      cleanup,
    })
    if (!seq)
      return

    // Focus the destination tile in the DESTINATION workspace's slot. The
    // user may still be looking at the source workspace (dropping a tab onto
    // another workspace's sidebar row does not switch), and filing this under
    // the active workspace would point it at a tile outside its own tree —
    // which `useFocusInvariant` then resets to the first leaf, moving the
    // user's focus for them.
    focusTile(resolvedTargetTileId, targetWorkspaceId)
    selection.setActiveById(tab.type, tab.id)
  }

  return { move }
}
