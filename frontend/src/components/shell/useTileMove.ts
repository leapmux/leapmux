import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { batch } from 'solid-js'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout'
import { tabKey } from '~/stores/tab.helpers'
import { commitMoveTab } from '~/stores/tabOps'
import { floatingWindowCleanupId } from '~/stores/tileOps'
import { cleanupDisposedSourceWindow, focusTile } from './tileLifecycle'

export interface UseTileMoveArgs {
  drafts?: DraftTabStore | undefined
  view: TabView
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
}

export function useTileMove({ view, selection, layoutStore, floatingWindowStore, drafts }: UseTileMoveArgs) {
  function follows(tab: Tab) {
    return !!tab.tileId && getLayoutBridge()?.workspaceId() === tab.workspaceId
      && layoutStore.focusedTileId() === tab.tileId && selection.activeKeyForTile(tab.tileId) === tabKey(tab)
      && !(drafts ?? layoutStore.drafts)?.selected(tab.tileId)
  }

  function selectDestination(tab: Tab, destination: string, follow: boolean) {
    const moved = view.getById(tab.type, tab.id)
    if (moved?.tileId !== destination || moved.workspaceId !== tab.workspaceId)
      return
    if (follow) {
      selection.setActive(moved)
      focusTile(layoutStore, floatingWindowStore, destination, tab.workspaceId)
    }
    else if (!(drafts ?? layoutStore.drafts)?.selected(destination)) {
      selection.setActiveInTile(moved, destination)
    }
  }

  function moveTabToTile(tab: Tab, destination: string) {
    const bridge = getLayoutBridge()
    const state = bridge?.speculativeState()
    const source = tab.tileId
    if (!bridge || !state || !source || source === destination || state.tabs[tab.id]?.tileId !== source
      || state.tabs[tab.id]?.workspaceId !== tab.workspaceId || state.nodes[destination]?.workspaceId !== tab.workspaceId
      || state.nodes[destination]?.kind !== NodeKind.LEAF) {
      return
    }
    const cleanupFloatingWindowId = floatingWindowCleanupId(state, source, !!(drafts ?? layoutStore.drafts)?.hasLiveDraftsOnTile(source))
    const follow = follows(tab)
    batch(() => {
      const previous = selection.state.activeByTile[destination] ?? null
      void commitMoveTab(tab, destination, {
        sourceWorkspaceId: tab.workspaceId,
        sourceTileId: source,
        targetWorkspaceId: tab.workspaceId,
        cleanupFloatingWindowId,
      }).then((result) => {
        if (getLayoutBridge() !== bridge)
          return
        if (result.kind === 'committed') {
          cleanupDisposedSourceWindow(layoutStore, cleanupFloatingWindowId, source, tab.workspaceId, result.value.effects, bridge.confirmedState())
          return
        }
        if (view.get(tabKey(tab))?.tileId !== source)
          return
        if (selection.state.activeByTile[destination] === tabKey(tab))
          selection.restore(tab.workspaceId, null, { [destination]: previous })
        if (follow && layoutStore.focusedTileIdFor(tab.workspaceId) === destination)
          focusTile(layoutStore, floatingWindowStore, source, tab.workspaceId)
      })
      selectDestination(tab, destination, follow)
    })
  }

  return { moveTabToTile, follows, selectDestination }
}
