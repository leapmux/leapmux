import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { batch } from 'solid-js'
import { getLayoutBridge } from '~/lib/layout'
import { commitMoveTab } from '~/stores/tabOps'
import { floatingWindowCleanupId } from '~/stores/tileOps'
import { cleanupDisposedSourceWindow } from './tileLifecycle'
import { useTileMove } from './useTileMove'

export interface UseCrossWorkspaceMoveArgs {
  getActiveWorkspaceId: () => string | null
  view: TabView
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
  focusTile: (tileId: string, workspaceId?: string) => void
  canWriteWorkspace?: (id: string) => boolean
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
  canMove: (targetWorkspaceId: string, draggedKey: string, sourceWorkspaceId: string) => boolean
} {
  const {
    getActiveWorkspaceId,
    view,
    selection,
    layoutStore,
    focusTile,
    announceDetachedLinks,
  } = args
  const { follows } = useTileMove(args)

  function destination(targetWorkspaceId: string, draggedKey: string, sourceWorkspaceId?: string) {
    const tab = view.get(draggedKey)
    const bridge = getLayoutBridge()
    const state = bridge?.speculativeState()
    const sourceTileId = tab?.tileId
    if (!getActiveWorkspaceId() || !tab || !bridge || !state || !sourceTileId
      || (sourceWorkspaceId && sourceWorkspaceId !== tab.workspaceId) || tab.workspaceId === targetWorkspaceId
      || args.canWriteWorkspace?.(tab.workspaceId) === false || args.canWriteWorkspace?.(targetWorkspaceId) === false) {
      return
    }
    const resolvedTargetTileId = layoutStore.focusedLeafIdFor(targetWorkspaceId) ?? layoutStore.firstLeafIdFor(targetWorkspaceId)
    return resolvedTargetTileId ? { tab, sourceTileId, resolvedTargetTileId, state, bridge } : undefined
  }

  const move = (targetWorkspaceId: string, draggedKey: string, sourceWorkspaceId?: string): void => {
    const target = destination(targetWorkspaceId, draggedKey, sourceWorkspaceId)
    if (!target)
      return
    const { tab, sourceTileId, resolvedTargetTileId, state, bridge } = target
    const cleanupFloatingWindowId = floatingWindowCleanupId(state, sourceTileId, !!layoutStore.drafts?.hasLiveDraftsOnTile(sourceTileId))
    const followFocus = follows(tab)
    const previousFocus = layoutStore.focusedTileIdFor(targetWorkspaceId)
    let settle: ReturnType<TabSelectionStore['projectActive']> | undefined
    batch(() => {
      void commitMoveTab(tab, resolvedTargetTileId, {
        sourceWorkspaceId: tab.workspaceId,
        sourceTileId,
        targetWorkspaceId,
        cleanupFloatingWindowId,
        reportRejection: true,
        onAllocated: () => {
          settle = selection.projectActive(tab, targetWorkspaceId, resolvedTargetTileId)
        },
        onSettled: (outcome) => {
          const confirmed = bridge.confirmedState()
          if (outcome.kind !== 'committed' || getLayoutBridge() !== bridge || confirmed?.userId !== state.userId) {
            settle?.(undefined)
            return
          }
          const row = confirmed.tabs[tab.id]
          const moved = row?.tabType === tab.type ? row : undefined
          settle?.(moved)
          cleanupDisposedSourceWindow(layoutStore, cleanupFloatingWindowId, sourceTileId, tab.workspaceId, outcome.value.effects, confirmed)
          if (followFocus && moved?.workspaceId === targetWorkspaceId && moved.tileId === resolvedTargetTileId
            && layoutStore.focusedTileIdFor(targetWorkspaceId) === previousFocus) {
            focusTile(resolvedTargetTileId, targetWorkspaceId)
          }
          announceDetachedLinks(outcome.value.detachedLinkCount)
        },
      })
    })
  }

  return {
    move,
    canMove: (targetWorkspaceId, key, sourceWorkspaceId) => !!destination(targetWorkspaceId, key, sourceWorkspaceId),
  }
}
