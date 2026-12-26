import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { useTileDragDrop } from '~/components/shell/useTileDragDrop'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setLayoutBridge } from '~/lib/layout'
import { tabKey } from '~/stores/tab.helpers'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestFloatingWindowStore, createTestTabStores } from '~/test-support/tabStores'

afterEach(() => setLayoutBridge(null))

/**
 * Set up two sibling tiles under the seeded root and return both ids.
 * `splitTile` returns the NEW leaf; the other one keeps the source's tabs.
 * The split produced exactly two leaves, so the throw is the type-level
 * guard alone.
 */
function twoTiles(layoutStore: ReturnType<typeof createTestTabStores>['layoutStore']) {
  const toTile = layoutStore.splitTile('root-leaf', 'horizontal')!
  const [tileA, tileB] = layoutStore.getAllTileIds()
  if (tileA === undefined || tileB === undefined)
    throw new Error('expected two tiles after split')
  return {
    fromTile: tileB === toTile
      ? tileA
      : tileB,
    toTile,
  }
}

// Regression: dragging the active tab across tiles used to leave the
// focused tile pointed at the source — so after dropping the agent
// onto a sibling tile, the user was still "in" the (now-empty or
// stale) source tile. handleCrossTileMove now captures
// `wasActiveOnSource` BEFORE the move and, when true, follows the
// dragged tab to its new tile via `layoutStore.setFocusedTile`.
//
// Inverse: dragging an inactive tab (user is reading tab X, dragging
// tab Y) must NOT steal focus — the user's attention is still on X.
describe('useTileDragDrop.handleCrossTileMove focus follows active tab', () => {
  it('moves focusedTileId to the destination when the dragged tab was active on the source', () => {
    createRoot((dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore } = createTestTabStores('ws-test')
      const floatingWindowStore = createTestFloatingWindowStore()
      const { fromTile, toTile } = twoTiles(layoutStore)

      addTestTab({
        type: TabType.AGENT,
        id: 'a-active',
        tileId: fromTile,
        position: 'a',
        workerId: 'w-1',
      })
      selection.setActiveById(TabType.AGENT, 'a-active')
      // A sibling tab on the destination so the drop has context.
      addTestTab({
        type: TabType.AGENT,
        id: 'a-dest',
        tileId: toTile,
        position: 'a',
        workerId: 'w-1',
      })
      layoutStore.setFocusedTile(fromTile)

      const ops = useTileDragDrop({
        view,
        selection,
        layoutStore,
        floatingWindowStore,
      })
      ops.handleCrossTileMove(fromTile, toTile, tabKey({ type: TabType.AGENT, id: 'a-active' }), null)

      expect(layoutStore.focusedTileId()).toBe(toTile)
      dispose()
    })
  })

  it('leaves focusedTileId alone when the dragged tab was not active on the source', () => {
    createRoot((dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore } = createTestTabStores('ws-test')
      const floatingWindowStore = createTestFloatingWindowStore()
      const { fromTile, toTile } = twoTiles(layoutStore)

      // Two tabs on the source: a-active is the visible one; the
      // user is dragging the inactive a-bg without leaving their
      // current attention.
      addTestTab({
        type: TabType.AGENT,
        id: 'a-active',
        tileId: fromTile,
        position: 'a',
        workerId: 'w-1',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'a-bg',
        tileId: fromTile,
        position: 'b',
        workerId: 'w-1',
      })
      selection.setActiveById(TabType.AGENT, 'a-active')
      layoutStore.setFocusedTile(fromTile)

      const ops = useTileDragDrop({
        view,
        selection,
        layoutStore,
        floatingWindowStore,
      })
      ops.handleCrossTileMove(fromTile, toTile, tabKey({ type: TabType.AGENT, id: 'a-bg' }), null)

      // Focus stays on the source — the active tab is unchanged on
      // that tile and the user's attention should follow it.
      expect(layoutStore.focusedTileId()).toBe(fromTile)
      dispose()
    })
  })

  it('does not steal focus from a draft tab covering the dragged real tab on the source tile', async () => {
    const { createDraftTabStore } = await import('~/stores/draftTabs.store')
    createRoot((dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore } = createTestTabStores('ws-test')
      const drafts = createDraftTabStore()
      const floatingWindowStore = createTestFloatingWindowStore()
      const { fromTile, toTile } = twoTiles(layoutStore)

      addTestTab({
        type: TabType.AGENT,
        id: 'covered-tab',
        tileId: fromTile,
        position: 'a',
        workerId: 'w-1',
      })
      selection.setActiveById(TabType.AGENT, 'covered-tab')
      const draft = drafts.openDraft({ workspaceId: 'ws-test', tileId: fromTile }, view.forTile(fromTile))
      drafts.selectDraft(draft.id)
      layoutStore.setFocusedTile(fromTile)

      const ops = useTileDragDrop({
        view,
        selection,
        layoutStore,
        floatingWindowStore,
        drafts,
      })
      ops.handleCrossTileMove(fromTile, toTile, tabKey({ type: TabType.AGENT, id: 'covered-tab' }), null)

      expect(layoutStore.focusedTileId()).toBe(fromTile)
      dispose()
    })
  })
})

// Regression: `moveTabToTile` applies its op to `speculativeState`
// synchronously, so reading `view.forTile(toTileId)` after the move
// returned a list that ALREADY contained the dragged tab — carrying its
// stale SOURCE position, because only `tile_id` changed. The dragged tab
// then acted as one of its own boundary neighbours and
// `positionAtInsertIdx` minted a rank against itself.
//
// The canonical break is the commonest drop there is: both tiles' first
// tabs share the seed rank `'n'`, so `mid('n','n')` returns `'nn'` — the
// dragged tab lands AFTER its drop target and tied with that target's
// neighbour, instead of before the target.
describe('useTileDragDrop.handleCrossTileMove drop position', () => {
  it('positions the dragged tab against the destination as it was BEFORE the move', () => {
    createRoot((dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore } = createTestTabStores('ws-test')
      const floatingWindowStore = createTestFloatingWindowStore()
      const { fromTile, toTile } = twoTiles(layoutStore)

      // Source holds one tab at the same seed rank the destination's
      // head uses — the collision that makes the stale read observable.
      addTestTab({
        type: TabType.AGENT,
        id: 'a-dragged',
        tileId: fromTile,
        position: 'n',
        workerId: 'w-1',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'b-head',
        tileId: toTile,
        position: 'n',
        workerId: 'w-1',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'c-next',
        tileId: toTile,
        position: 'nn',
        workerId: 'w-1',
      })

      const ops = useTileDragDrop({
        view,
        selection,
        layoutStore,
        floatingWindowStore,
      })
      // Drop onto the destination's HEAD: the dragged tab must take that
      // slot and displace `b-head` right.
      ops.handleCrossTileMove(
        fromTile,
        toTile,
        tabKey({ type: TabType.AGENT, id: 'a-dragged' }),
        tabKey({ type: TabType.AGENT, id: 'b-head' }),
      )

      const order = view.forTile(toTile).map(t => t.id)
      expect(order).toEqual(['a-dragged', 'b-head', 'c-next'])
      // No tie: a rank equal to a sibling's leaves the pair ordered by id,
      // which is arbitrary from the user's point of view.
      const positions = view.forTile(toTile).map(t => t.position)
      expect(new Set(positions).size).toBe(positions.length)
      dispose()
    })
  })

  it('clamps cross-tile drops to the dragged tab partition', () => {
    createRoot((dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore } = createTestTabStores('ws-test')
      const floatingWindowStore = createTestFloatingWindowStore()
      const { fromTile, toTile } = twoTiles(layoutStore)

      // Use inverted cross-partition positions with multiple peers so unpartitioned
      // positionAtInsertIdx would place dropped tabs at the wrong rank/slot.
      addTestTab({ type: TabType.AGENT, id: 'src-unpinned', tileId: fromTile, position: 'n', workerId: 'w-1', pinned: false })
      addTestTab({ type: TabType.AGENT, id: 'src-pinned', tileId: fromTile, position: 'a', workerId: 'w-1', pinned: true })
      addTestTab({ type: TabType.AGENT, id: 'dst-pinned-1', tileId: toTile, position: 'm', workerId: 'w-1', pinned: true })
      addTestTab({ type: TabType.AGENT, id: 'dst-pinned-2', tileId: toTile, position: 'z', workerId: 'w-1', pinned: true })
      addTestTab({ type: TabType.AGENT, id: 'dst-unpinned-1', tileId: toTile, position: 'b', workerId: 'w-1', pinned: false })
      addTestTab({ type: TabType.AGENT, id: 'dst-unpinned-2', tileId: toTile, position: 'd', workerId: 'w-1', pinned: false })

      const ops = useTileDragDrop({ view, selection, layoutStore, floatingWindowStore })

      // Drop unpinned tab onto destination's second pinned tab -> clamps to start of unpinned partition (before dst-unpinned-1).
      ops.handleCrossTileMove(
        fromTile,
        toTile,
        tabKey({ type: TabType.AGENT, id: 'src-unpinned' }),
        tabKey({ type: TabType.AGENT, id: 'dst-pinned-2' }),
      )
      const afterUnpinnedDrop = view.forTile(toTile)
      expect(afterUnpinnedDrop.map(t => t.id)).toEqual(['dst-pinned-1', 'dst-pinned-2', 'src-unpinned', 'dst-unpinned-1', 'dst-unpinned-2'])
      const movedUnpinned = afterUnpinnedDrop.find(t => t.id === 'src-unpinned')!
      expect(movedUnpinned.position! < 'b').toBe(true)

      // Drop pinned tab onto destination's first unpinned tab -> clamps to end of pinned partition (after dst-pinned-2).
      ops.handleCrossTileMove(
        fromTile,
        toTile,
        tabKey({ type: TabType.AGENT, id: 'src-pinned' }),
        tabKey({ type: TabType.AGENT, id: 'dst-unpinned-1' }),
      )
      const afterPinnedDrop = view.forTile(toTile)
      expect(afterPinnedDrop.map(t => t.id)).toEqual(['dst-pinned-1', 'dst-pinned-2', 'src-pinned', 'src-unpinned', 'dst-unpinned-1', 'dst-unpinned-2'])
      const movedPinned = afterPinnedDrop.find(t => t.id === 'src-pinned')!
      expect(movedPinned.position! > 'z').toBe(true)
      dispose()
    })
  })
})
