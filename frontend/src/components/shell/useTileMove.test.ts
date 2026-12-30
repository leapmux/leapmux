import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { useTileMove } from '~/components/shell/useTileMove'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutCommandCommittedSchema, LayoutCommandSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge, projectLayoutCommand, setLayoutBridge } from '~/lib/layout'
import { tabKey } from '~/stores/tab.helpers'
import { buildCloseFloatingWindowCommand, buildCloseTileCommand } from '~/stores/tileOps'
import { settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { createTestFloatingWindowStore, createTestTabStores } from '~/test-support/tabStores'

afterEach(() => setLayoutBridge(null))

describe('useTileMove.moveTabToTile', () => {
  function setup() {
    const harness = installTestLayoutBridge({ rootTileId: 'root-leaf' })
    const stores = createTestTabStores('ws-test')
    const floatingWindowStore = createTestFloatingWindowStore()
    const ops = useTileMove({ ...stores, floatingWindowStore })
    return { ...stores, floatingWindowStore, ops, harness }
  }

  /**
   * The seeded root leaf. The bridge installs it, so [0] exists; the
   * fallback is the type-level guard alone.
   */
  function rootTile(layoutStore: ReturnType<typeof setup>['layoutStore']): string {
    return layoutStore.getAllTileIds()[0] ?? 'root-leaf'
  }

  /** Place a tab through the op path and read it back off the projection. */
  function place(view: ReturnType<typeof setup>['view'], id: string, tileId: string, position: string): AgentTab {
    addTestTab({
      type: TabType.AGENT,
      id,
      tileId,
      position,
      workerId: 'w-1',
    })
    return view.getAgentTab(id)!
  }

  it('moves the selected tab and removes its empty floating source', () => {
    createRoot((dispose) => {
      const { view, selection, layoutStore, floatingWindowStore, ops } = setup()
      const win = floatingWindowStore.addWindow()!
      const { windowId, tileId: floatingTile } = win
      const mainTile = rootTile(layoutStore)
      // One tab on the floating window's root tile — moving it out
      // empties the window.
      const tab = place(view, 'agent-1', floatingTile, 'a')
      selection.setActiveById(TabType.AGENT, 'agent-1')
      layoutStore.setFocusedTile(floatingTile)

      ops.moveTabToTile(tab, mainTile)

      // Tab moved.
      expect(view.get(tabKey(tab))?.tileId).toBe(mainTile)
      // Destination tile activated for the moved tab.
      expect(selection.activeKeyForTile(mainTile)).toBe(tabKey(tab))
      // Focus followed.
      expect(layoutStore.focusedTileId()).toBe(mainTile)
      // Empty source floating window was disposed.
      expect(floatingWindowStore.getWindow(windowId)).toBeNull()
      dispose()
    })
  })

  it('leaves focus on the original tile when moving an inactive tab', () => {
    createRoot((dispose) => {
      const { view, selection, layoutStore, ops } = setup()
      const toTile = layoutStore.splitTile('root-leaf', 'horizontal')!
      const [tileA, tileB] = layoutStore.getAllTileIds()
      // The split produced exactly two leaves; the throw is the type-level guard alone.
      if (tileA === undefined || tileB === undefined)
        throw new Error('expected two tiles after split')
      const fromTile = tileB === toTile
        ? tileA
        : tileB
      const tab = place(view, 'a-bg', fromTile, 'a')
      place(view, 'a-active', fromTile, 'b')
      selection.setActiveById(TabType.AGENT, 'a-active')
      layoutStore.setFocusedTile(fromTile)

      ops.moveTabToTile(tab, toTile)

      expect(view.get(tabKey(tab))?.tileId).toBe(toTile)
      expect(selection.activeKeyForTile(toTile)).toBe(tabKey(tab))
      // Focus stayed on source — the bg tab move shouldn't steal it.
      expect(layoutStore.focusedTileId()).toBe(fromTile)
      dispose()
    })
  })

  /**
   * The tile pointer and the WORKSPACE pointer answer different questions, and
   * a focus-less move may only move the first. The workspace pointer feeds the
   * notification-badge suppression in `useWorkspaceConnection`, `activeFilePath`
   * in `AppShell`, and `resolvePreferredProvider`'s seed for a new agent — so a
   * background drag that claimed it would badge the tab the user is reading and
   * seed the next agent from the dragged one.
   */
  it('does not reassign the workspace active tab when moving an inactive tab', () => {
    createRoot((dispose) => {
      const { view, selection, layoutStore, ops } = setup()
      const toTile = layoutStore.splitTile('root-leaf', 'horizontal')!
      const [tileA, tileB] = layoutStore.getAllTileIds()
      // The split produced exactly two leaves; the throw is the type-level guard alone.
      if (tileA === undefined || tileB === undefined)
        throw new Error('expected two tiles after split')
      const fromTile = tileB === toTile
        ? tileA
        : tileB
      const dragged = place(view, 'a-bg', fromTile, 'a')
      const reading = place(view, 'a-active', fromTile, 'b')
      selection.setActiveById(TabType.AGENT, 'a-active')
      expect(selection.activeKeyForWorkspace('ws-test')).toBe(tabKey(reading))

      ops.moveTabToTile(dragged, toTile)

      expect(selection.activeKeyForTile(toTile), 'destination tile fronts it').toBe(tabKey(dragged))
      expect(
        selection.activeKeyForWorkspace('ws-test'),
        'the tab the user is reading keeps the workspace pointer',
      ).toBe(tabKey(reading))
      dispose()
    })
  })

  it('does reassign the workspace active tab when moving the focused tab', () => {
    createRoot((dispose) => {
      const { view, selection, layoutStore, ops } = setup()
      const toTile = layoutStore.splitTile('root-leaf', 'horizontal')!
      const [tileA, tileB] = layoutStore.getAllTileIds()
      // The split produced exactly two leaves; the throw is the type-level guard alone.
      if (tileA === undefined || tileB === undefined)
        throw new Error('expected two tiles after split')
      const fromTile = tileB === toTile
        ? tileA
        : tileB
      const dragged = place(view, 'a-bg', fromTile, 'a')
      place(view, 'a-active', fromTile, 'b')
      selection.setActiveById(TabType.AGENT, 'a-active')

      selection.setActive(dragged)
      layoutStore.setFocusedTile(fromTile)
      ops.moveTabToTile(dragged, toTile)
      expect(layoutStore.focusedTileId()).toBe(toTile)

      expect(selection.activeKeyForWorkspace('ws-test')).toBe(tabKey(dragged))
      dispose()
    })
  })

  it('preserves focus and the draft when moving the tab it covers', async () => {
    const { createDraftTabStore } = await import('~/stores/draftTabs.store')
    createRoot((dispose) => {
      const { view, layoutStore, selection, ops } = setup()
      const destination = layoutStore.splitTile('root-leaf', 'horizontal')!
      const source = layoutStore.getAllTileIds().find(id => id !== destination)!
      const tab = place(view, 'covered', source, 'n')
      layoutStore.drafts = createDraftTabStore({ placement: layoutStore.placement })
      selection.setActive(tab)
      layoutStore.setFocusedTile(source)
      const draft = layoutStore.drafts.openDraft({ workspaceId: 'ws-test', tileId: source }, view.forTile(source))
      ops.moveTabToTile(tab, destination)
      expect(layoutStore.focusedTileId()).toBe(source)
      expect(layoutStore.drafts.selected(source)).toBe(draft)
      expect(view.getAgentTab('covered')).toMatchObject({ tileId: destination, position: 'n' })
      dispose()
    })
  })

  it('preserves an empty main tile on a membership change', () => {
    createRoot((dispose) => {
      const { view, layoutStore, ops } = setup()
      const toTile = layoutStore.splitTile('root-leaf', 'horizontal')!
      const [tileA, tileB] = layoutStore.getAllTileIds()
      // The split produced exactly two leaves; the throw is the type-level guard alone.
      if (tileA === undefined || tileB === undefined)
        throw new Error('expected two tiles after split')
      const fromTile = tileB === toTile
        ? tileA
        : tileB
      const tab = place(view, 'a-1', fromTile, 'a')

      // removeEmptyFloatingWindow short-circuits for main-tree
      // sources (floatingWindowStore.getWindowForTile returns null),
      // so this must complete without throwing or mutating the main
      // tree.
      const beforeMainTiles = layoutStore.getAllTileIds().slice().sort()
      ops.moveTabToTile(tab, toTile)

      expect(view.get(tabKey(tab))?.tileId).toBe(toTile)
      // Main layout structure preserved — fromTile still exists (it
      // just has no tabs anymore).
      expect(layoutStore.getAllTileIds().slice().sort()).toEqual(beforeMainTiles)
      dispose()
    })
  })

  it.each(['reused', 'still split', 'removed', 'transferred'] as const)('rechecks a confirmed destination that was %s after dispatch', scenario => createRoot(async (dispose) => {
    try {
      const { harness, view, layoutStore, floatingWindowStore, ops } = setup()
      seedWorkspace(harness, 'other', 'other-root')
      const { tileId, windowId } = floatingWindowStore.addWindow()!
      harness.ackPending()
      const tab = place(view, 'moving', rootTile(layoutStore), 'n')
      let deliver!: () => void
      harness.onCommit = command => new Promise((resolve) => {
        deliver = () => {
          expect(command.expectedLeaves).toEqual([])
          const actual = projectLayoutCommand(harness.confirmedState, command)
          expect(actual.accepted).toBe(scenario === 'reused')
          resolve(actual.accepted
            ? { kind: 'committed', value: create(LayoutCommandCommittedSchema, { effects: actual.effects! }) }
            : { kind: 'rejected', reason: 'The destination is unavailable' })
        }
      })
      ops.moveTabToTile(tab, tileId)
      expect(view.getAgentTab(tab.id)?.tileId).toBe(tileId)
      if (scenario === 'transferred') {
        harness.applyRemoteCommand(create(LayoutCommandSchema, {
          kind: { case: 'updateFloatingWindow', value: { windowId, workspaceId: 'other' } },
        }))
      }
      else if (scenario === 'removed') {
        harness.applyRemoteCommand(buildCloseFloatingWindowCommand(windowId))
      }
      else {
        const split = create(LayoutCommandSchema, {
          kind: {
            case: 'splitTile',
            value: {
              tileId,
              direction: SplitDirection.HORIZONTAL,
              childAId: 'left',
              childBId: 'right',
              ratios: [0.5, 0.5],
            },
          },
        })
        harness.applyRemoteCommand(split)
        if (scenario === 'reused')
          harness.applyRemoteCommand(buildCloseTileCommand(harness.confirmedState, 'left'))
      }
      deliver()
      await settle()
      expect(view.getAgentTab(tab.id)?.tileId).toBe(scenario === 'reused' ? tileId : 'root-leaf')
    }
    finally {
      dispose()
    }
  }))

  // `Tab.tileId` is optional in the base type even though every tab the
  // projection assembles has one, so a caller can still hand this helper an
  // unplaced tab literal. The `&& sourceTileId` guard is what stops the
  // cleanup sweep from being handed `undefined`.
  it('does not crash when the tab has no source tileId', () => {
    createRoot((dispose) => {
      const { view, selection, layoutStore, ops } = setup()
      const mainTile = rootTile(layoutStore)
      // Seed the tab record as unplaced (`tileId: ''`) while passing a tab
      // literal with `tileId: undefined` so the `&& sourceTileId` guard is
      // exercised and `moveTab` still places the existing record onto mainTile.
      addTestTab({
        type: TabType.AGENT,
        id: 'orphan',
        workspaceId: 'ws-test',
        tileId: '',
        workerId: 'w-1',
      })
      const tab: AgentTab = {
        type: TabType.AGENT,
        id: 'orphan',
        workspaceId: 'ws-test',
        tileId: undefined,
        workerId: 'w-1',
      }

      ops.moveTabToTile(tab, mainTile)

      expect(view.get(tabKey(tab))?.tileId).not.toBe(mainTile)
      expect(selection.activeKeyForTile(mainTile)).toBeNull()
      expect(getLayoutBridge()!.steps()).toHaveLength(0)
      dispose()
    })
  })
})
