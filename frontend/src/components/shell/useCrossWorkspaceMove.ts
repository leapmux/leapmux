import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { emitMoveTabToWorkspace } from '~/stores/tabOps'
import { removeEmptyFloatingWindow } from './tileLifecycle'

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
  move: (targetWorkspaceId: string, draggedKey: string, sourceWorkspaceId?: string, targetTileId?: string) => void
} {
  const {
    getActiveWorkspaceId,
    view,
    selection,
    layoutStore,
    floatingWindowStore,
    focusTile,
    announceDetachedLinks,
  } = args

  /**
   * Leaf tile in `workspaceId` a moved tab should land on: the caller's choice,
   * else that workspace's focused tile, else its first leaf.
   *
   * The fallback matters because dragging onto a sidebar row is often the
   * user's first interaction with the destination, so there is no remembered
   * focus to use. It resolves through the projected TREE rather than reading
   * `rootNodeId` off the state: a workspace whose root has been split has a
   * SPLIT at that id, and a `tile_id` naming a non-leaf is a command that the Hub
   * rejects, which reverts the optimistic move and shows a warning.
   *
   * The remembered focus comes through `focusedLeafIdFor`, which returns it
   * only while it is still a live leaf. The raw pointer has no such guarantee —
   * `useFocusInvariant` repairs only the ACTIVE workspace — so a destination the
   * user last visited before another client closed that tile would otherwise
   * hand the hub a dead id.
   */
  function resolveTargetTile(workspaceId: string, explicit: string | undefined): string {
    if (explicit)
      return explicit
    return layoutStore.focusedLeafIdFor(workspaceId) ?? layoutStore.firstLeafIdFor(workspaceId) ?? ''
  }

  const move = (targetWorkspaceId: string, draggedKey: string, sourceWorkspaceId?: string, targetTileId?: string): void => {
    const activeWsId = getActiveWorkspaceId()
    if (!activeWsId)
      return

    const tab = view.get(draggedKey)
    if (!tab)
      return

    // The tab knows its own workspace — resolved from tile_id by the
    // projection — so the caller's hint is only a fallback.
    const resolvedSourceWsId = tab.workspaceId || sourceWorkspaceId || activeWsId
    const resolvedTargetWsId = targetWorkspaceId === '__active__'
      ? activeWsId
      : targetWorkspaceId
    if (resolvedSourceWsId === resolvedTargetWsId)
      return

    const sourceTileId = tab.tileId

    const resolvedTargetTileId = resolveTargetTile(resolvedTargetWsId, targetTileId)
    if (!resolvedTargetTileId)
      return

    // This command IS the optimistic update: speculativeState includes it
    // synchronously, so the views of both workspaces show the move at once,
    // whether or not the tab's Worker is reachable. The command carries no
    // position, so the reducer and the Hub both append the tab to its pinned or
    // unpinned partition. Confirmed DELEGATED -> NORMAL transitions ack prior
    // Worker attention in `useConfirmedAttentionPromotionAck`.
    emitMoveTabToWorkspace(tab.type, tab.id, resolvedTargetTileId, '', announceDetachedLinks)

    // Focus the destination tile in the DESTINATION workspace's slot. The
    // user may still be looking at the source workspace (dropping a tab onto
    // another workspace's sidebar row does not switch), and filing this under
    // the active workspace would point it at a tile outside its own tree —
    // which `useFocusInvariant` then resets to the first leaf, moving the
    // user's focus for them.
    focusTile(resolvedTargetTileId, resolvedTargetWsId)
    selection.setActiveById(tab.type, tab.id)

    // The source floating window may now be empty. Named with the SOURCE
    // workspace for the same reason `focusTile` above is named with the
    // destination: neither is necessarily the one on screen, and the focus
    // pointer this repairs belongs to the workspace the tile left.
    if (sourceTileId)
      removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, sourceTileId, resolvedSourceWsId)
  }

  return { move }
}
