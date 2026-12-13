import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setCRDTBridge } from '~/lib/crdt'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import { emitAddTab } from '~/stores/tabOps'
import { installTestBridge } from '~/test-support/crdtBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { useFloatingWindowOps } from './useFloatingWindowOps'

afterEach(() => setCRDTBridge(null))

describe('useFloatingWindowOps with draft tabs', () => {
  it('does not detach a hidden real tab when a draft tab covers the focused tile', () => {
    createRoot((dispose) => {
      installTestBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore, projection } = createTestTabStores('ws-test')
      const drafts = createDraftTabStore()
      const floatingWindowStore = createFloatingWindowStore({
        mainLeaf: id => layoutStore.firstLeafIdFor(id),
        drafts,
        getWorkspaceId: () => 'ws-test',
        projection,
      })

      emitAddTab({
        type: TabType.AGENT,
        id: 'bg-agent',
        tileId: 'root-leaf',
        position: 'a',
        workerId: 'w-1',
      })
      selection.setActiveById(TabType.AGENT, 'bg-agent')
      const draft = drafts.openDraft({ workspaceId: 'ws-test', tileId: 'root-leaf' }, view.forTile('root-leaf'))
      drafts.selectDraft(draft.id)
      layoutStore.setFocusedTile('root-leaf')

      const ops = useFloatingWindowOps({
        layoutStore,
        floatingWindowStore,
        view,
        selection,
        drafts,
      })
      ops.handleToggleFloatingTab()

      expect(floatingWindowStore.state.windows).toHaveLength(0)
      expect(view.getAgentTab('bg-agent')?.tileId).toBe('root-leaf')
      dispose()
    })
  })

  it('keeps the source tile open when detaching its last real tab leaves a live draft behind', () => {
    createRoot((dispose) => {
      installTestBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore, projection } = createTestTabStores('ws-test')
      const drafts = createDraftTabStore()
      const floatingWindowStore = createFloatingWindowStore({
        mainLeaf: id => layoutStore.firstLeafIdFor(id),
        drafts,
        getWorkspaceId: () => 'ws-test',
        projection,
      })

      const rightTile = layoutStore.splitTile('root-leaf', 'horizontal')!
      const leftTile = layoutStore.getAllTileIds().find(id => id !== rightTile)!
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: leftTile,
        position: 'a',
        workerId: 'w-1',
      })
      drafts.openDraft({ workspaceId: 'ws-test', tileId: leftTile }, view.forTile(leftTile))
      selection.setActiveById(TabType.AGENT, 'a1')

      const ops = useFloatingWindowOps({
        layoutStore,
        floatingWindowStore,
        view,
        selection,
        drafts,
      })
      ops.handleDetachTab(view.getAgentTab('a1')!)

      expect(layoutStore.getAllTileIds()).toContain(leftTile)
      dispose()
    })
  })

  it('keeps a single-tile floating window open when removing its last real tab leaves a live draft behind', () => {
    createRoot((dispose) => {
      installTestBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore, projection } = createTestTabStores('ws-test')
      const drafts = createDraftTabStore()
      const floatingWindowStore = createFloatingWindowStore({
        mainLeaf: id => layoutStore.firstLeafIdFor(id),
        drafts,
        getWorkspaceId: () => 'ws-test',
        projection,
      })

      const win = floatingWindowStore.addWindow()!
      emitAddTab({
        type: TabType.AGENT,
        id: 'fw-tab',
        tileId: win.tileId,
        position: 'a',
        workerId: 'w-1',
      })
      const draft = drafts.openDraft({ workspaceId: 'ws-test', tileId: win.tileId }, view.forTile(win.tileId))
      selection.setActiveById(TabType.AGENT, 'fw-tab')

      const ops = useFloatingWindowOps({
        layoutStore,
        floatingWindowStore,
        view,
        selection,
        drafts,
      })
      ops.handleAttachTab(view.getAgentTab('fw-tab')!)

      // Direct check on removeIfEmpty: returns false while the live draft remains, true after it closes.
      const removedTiles: string[] = []
      expect(floatingWindowStore.removeIfEmpty(win.windowId, view.forTile, id => removedTiles.push(id))).toBe(false)
      expect(removedTiles).toEqual([])
      expect(floatingWindowStore.getWindow(win.windowId)).toBeDefined()

      drafts.closeDraft(draft.id, view.forTile(win.tileId), () => {})
      expect(floatingWindowStore.removeIfEmpty(win.windowId, view.forTile, id => removedTiles.push(id))).toBe(true)
      expect(removedTiles).toEqual([win.tileId])
      dispose()
    })
  })
})
