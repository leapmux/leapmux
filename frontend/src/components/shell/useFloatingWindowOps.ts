import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { batch } from 'solid-js'
import { firstLeafId } from '~/stores/layout.store'
import { focusTile as focusTileShared } from './tileLifecycle'
import { useTileMove } from './useTileMove'

/**
 * Wire up the four detach / attach / toggle / activate flows between
 * the main layout and floating-window stores. Each one mutates the
 * stores in lock-step (move the tab, focus the destination tile,
 * clean up the source side) and benefits from a single colocated
 * implementation so the order of operations is obvious.
 *
 * The hook is a thin compositional layer — there's no state of its
 * own. Returning an object lets `AppShell.tsx` thread the handlers
 * into its TabContext and `useTabOperations` adapter without
 * inlining the full bodies.
 */
export interface UseFloatingWindowOpsArgs {
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
  view: TabView
  selection: TabSelectionStore
  drafts?: DraftTabStore
}

export interface FloatingWindowOps {
  handleDetachTab: (tab: Tab) => void
  handleAttachTab: (tab: Tab) => void
  handleToggleFloatingTab: () => void
  handleActivateFloatingWindow: (windowId: string) => void
}

export function useFloatingWindowOps(args: UseFloatingWindowOpsArgs): FloatingWindowOps {
  const { layoutStore, floatingWindowStore, view, selection, drafts } = args
  const tileMove = useTileMove({
    drafts,
    view,
    selection,
    layoutStore,
    floatingWindowStore,
  })

  const focusTile = (tileId: string): void => {
    focusTileShared(layoutStore, floatingWindowStore, tileId)
  }

  const handleDetachTab = (tab: Tab): void => {
    const follow = tileMove.follows(tab)
    batch(() => {
      const created = floatingWindowStore.addWindow({ initialTab: tab })
      if (created)
        tileMove.selectDestination(tab, created.tileId, follow)
    })
  }

  const handleAttachTab = (tab: Tab): void => {
    const sourceTileId = tab.tileId
    if (!sourceTileId || !floatingWindowStore.getWindowForTile(sourceTileId))
      return

    const targetTileId = firstLeafId(layoutStore.state.root)
    if (!targetTileId)
      return

    tileMove.moveTabToTile(tab, targetTileId)
  }

  const handleToggleFloatingTab = (): void => {
    const tileId = layoutStore.focusedTileId()
    if (!tileId)
      return
    const active = selection.activeTabForTile(tileId)
    const displayed = drafts
      ? drafts.displayedItem(tileId, active, view.forTile(tileId))
      : (active
          ? { kind: 'crdt' as const, tab: active }
          : undefined)
    if (displayed?.kind !== 'crdt')
      return
    const tab = displayed.tab
    if (floatingWindowStore.getWindowForTile(tileId))
      handleAttachTab(tab)
    else
      handleDetachTab(tab)
  }

  const handleActivateFloatingWindow = (windowId: string): void => {
    const tileId = floatingWindowStore.getWindow(windowId)?.focusedTileId
    if (tileId)
      focusTile(tileId)
  }

  return {
    handleDetachTab,
    handleAttachTab,
    handleToggleFloatingTab,
    handleActivateFloatingWindow,
  }
}
