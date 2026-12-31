import type { LayoutBridge } from '~/lib/layout'
import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { batch, createComputed, createSignal } from 'solid-js'
import { getLayoutBridge } from '~/lib/layout'
import { firstLeafId } from '~/stores/layout.store'
import { focusTile as focusTileShared } from './tileLifecycle'
import { useTileMove } from './useTileMove'

/**
 * Wire up the four detach / attach / toggle / activate flows between
 * the main layout and floating-window stores. Each one mutates the
 * stores in lock-step (move the tab, follow focus to the destination tile
 * only when moving the active uncovered tab from the focused tile, and
 * clean up the source side) and benefits from a single colocated
 * implementation so the order of operations is obvious.
 *
 * The hook also tracks where to restore focus if the Hub cannot confirm a
 * Pop Out. AppShell passes the handlers to TabContext and useTabOperations.
 */
export interface UseFloatingWindowOpsArgs {
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
  view: TabView
  selection: TabSelectionStore
  drafts?: DraftTabStore
  onBeforeFocusTile?: () => void
}

export interface FloatingWindowOps {
  handleDetachTab: (tab: Tab) => void
  handleAttachTab: (tab: Tab) => void
  handleToggleFloatingTab: () => void
  handleActivateFloatingWindow: (windowId: string) => void
}

interface UnresolvedPopOutFocus {
  bridge: LayoutBridge
  tabId: string
  tabType: Tab['type']
  workspaceId: string
  sourceTileId: string
  sourceSelection: string | null | undefined
  destinationTileId: string
}

export function useFloatingWindowOps(args: UseFloatingWindowOpsArgs): FloatingWindowOps {
  const { layoutStore, floatingWindowStore, view, selection, drafts } = args
  const draftStore = drafts ?? layoutStore.drafts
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

  const [unresolvedFocus, setUnresolvedFocus] = createSignal<readonly UnresolvedPopOutFocus[]>([])
  createComputed(() => {
    const pending = unresolvedFocus()
    if (!pending.length)
      return
    const bridge = getLayoutBridge()
    const confirmed = bridge?.confirmedState()
    const remaining = pending.filter((choice) => {
      if (bridge !== choice.bridge || layoutStore.focusedTileIdFor(choice.workspaceId) !== choice.sourceTileId
        || selection.state.activeByTile[choice.sourceTileId] !== choice.sourceSelection || draftStore?.selected(choice.sourceTileId)) {
        return false
      }
      if (!confirmed)
        return true
      const tab = confirmed.tabs[choice.tabId]
      if (tab?.tabType !== choice.tabType || tab.workspaceId !== choice.workspaceId)
        return false
      if (tab.tileId === choice.destinationTileId)
        focusTileShared(layoutStore, floatingWindowStore, choice.destinationTileId, choice.workspaceId)
      return tab.tileId === choice.sourceTileId
    })
    if (remaining.length !== pending.length)
      setUnresolvedFocus(remaining)
  })

  const handleDetachTab = (tab: Tab): void => {
    const follow = tileMove.follows(tab)
    const bridge = getLayoutBridge()
    const source = tab.tileId
    batch(() => {
      // A synchronous settlement precedes the focus change and needs no repair.
      let destinationTileId = ''
      const created = floatingWindowStore.addWindow({ initialTab: tab, onSettled: (outcome) => {
        if (!follow || !source || !destinationTileId || !bridge || bridge !== getLayoutBridge())
          return
        if (layoutStore.focusedTileIdFor(tab.workspaceId) !== destinationTileId)
          return
        const current = bridge.confirmedState()?.tabs[tab.id]
        if (current?.tabType !== tab.type || current.tileId !== source || current.workspaceId !== tab.workspaceId)
          return
        // Restore the source while delivery is uncertain. A later layout can
        // confirm this exact destination until the user makes another choice.
        focusTileShared(layoutStore, floatingWindowStore, source, tab.workspaceId)
        if (outcome.kind === 'unknown') {
          const choice = {
            bridge,
            tabId: tab.id,
            tabType: tab.type,
            workspaceId: tab.workspaceId,
            sourceTileId: source,
            sourceSelection: selection.state.activeByTile[source],
            destinationTileId,
          }
          setUnresolvedFocus(pending => [...pending.filter(choice => choice.workspaceId !== tab.workspaceId), choice])
        }
      } })
      if (created) {
        destinationTileId = created.tileId
        tileMove.selectDestination(tab, destinationTileId, follow)
      }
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
    if (tileId) {
      if (layoutStore.focusedTileId() !== tileId)
        args.onBeforeFocusTile?.()
      focusTile(tileId)
    }
  }

  return {
    handleDetachTab,
    handleAttachTab,
    handleToggleFloatingTab,
    handleActivateFloatingWindow,
  }
}
