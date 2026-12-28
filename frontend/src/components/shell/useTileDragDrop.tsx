import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { emitReorderTabs, emitSetTabPosition, partitionedInsertPosition } from '~/stores/tabOps'
import { clippedText } from '~/styles/shared.css'
import * as styles from './AppShell.css'
import { useTileMove } from './useTileMove'

interface UseTileDragDropOpts {
  view: TabView
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
  drafts?: DraftTabStore
}

export function useTileDragDrop(opts: UseTileDragDropOpts) {
  const { view, selection, layoutStore, floatingWindowStore, drafts } = opts
  const tileMove = useTileMove({
    view,
    selection,
    layoutStore,
    floatingWindowStore,
  })

  const handleIntraTileReorder = (_tileId: string, fromKey: string, toKey: string) => {
    emitReorderTabs(view.forTile(view.get(fromKey)?.tileId ?? ''), fromKey, toKey)
  }

  const handleCrossTileMove = (fromTileId: string, toTileId: string, draggedTabKey: string, nearTabKey: string | null) => {
    const draggedTab = view.get(draggedTabKey)
    if (!draggedTab)
      return
    // Capture BEFORE the move: was this the active tab on the source?
    // If yes, the user is "carrying" what they were working on across
    // panes and focus should follow — keeping focus on the source
    // tile after the move would leave the user clicking back to where
    // their tab no longer is. If the dragged tab was inactive in its
    // source tile when the drag started (for example, a sidebar tab drag
    // or a touch-grip drag while reading tab X; fine-pointer desktop strip
    // drags activate on pointerdown), the user's attention is still on X —
    // leave focus alone.
    const activeOnSource = selection.activeKeyForTile(fromTileId) === draggedTabKey
    const coveredByDraft = drafts
      ? drafts.displayedItem(fromTileId, selection.activeTabForTile(fromTileId), view.forTile(fromTileId))?.kind === 'draft'
      : false
    const wasActiveOnSource = activeOnSource && !coveredByDraft

    // Read the destination's tabs before the move, so that the list does not hold
    // the dragged tab. `moveTabToTile` updates `speculativeState` synchronously, and
    // `partitionedInsertPosition` treats a list that holds the dragged tab as a
    // reorder inside one tile.
    const targetTabs = view.forTile(toTileId)

    tileMove.moveTabToTile(draggedTab, toTileId, { takeFocus: wasActiveOnSource, cleanupSource: true })

    // The dragged tab takes the slot of the near tab and moves that tab right.
    // Without a near tab, it goes to the end. Both stay inside its pinned or
    // unpinned partition.
    emitSetTabPosition(draggedTab.type, draggedTab.id, partitionedInsertPosition(targetTabs, draggedTab, nearTabKey ?? undefined))
  }

  const lookupTileIdForTab = (key: string): string | undefined => {
    return view.get(key)?.tileId
  }

  const renderDragOverlay = (key: string) => {
    const tab = view.get(key)
    if (!tab)
      return <></>
    // The raw style, not `ClippedText`: this is the drag image, which follows
    // the pointer and is destroyed when the drag ends. A tooltip needs 700ms of
    // still hover to appear, so one here could never show.
    return (
      <div class={styles.dragPreviewTooltip}>
        <span class={clippedText}>{tabDisplayLabel(tab)}</span>
      </div>
    )
  }

  return {
    handleIntraTileReorder,
    handleCrossTileMove,
    lookupTileIdForTab,
    renderDragOverlay,
  }
}
