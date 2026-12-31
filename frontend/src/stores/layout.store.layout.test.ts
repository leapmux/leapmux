import { create } from '@bufbuild/protobuf'
import { createEffect, createMemo, createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { LayoutCommandCommittedSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge, setLayoutBridge } from '~/lib/layout'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createLayoutStore, useLayoutFocusSweep } from '~/stores/layout.store'
import { emitSplitTile, submitLayout } from '~/stores/layoutOps'
import { seedWorkspace, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestLayoutStore, createTestTabStores } from '~/test-support/tabStores'
import { buildCloseTileCommand } from './tileOps'
import { createTilePlacement } from './tilePlacement'

describe('createLayoutStore (projection-driven)', () => {
  it('renders the seeded root tile from the layout projection', () => {
    withTestLayoutBridge((_harness) => {
      const store = createTestLayoutStore()
      expect(store.state.root.type).toBe('leaf')
      expect(store.state.root.id).toBe('root-leaf')
      expect(store.getAllTileIds()).toEqual(['root-leaf'])
    }, { rootTileId: 'root-leaf' })
  })

  it('emits a SplitTileCommand that flips T LEAF→SPLIT in the projection when splitTile runs', () => {
    withTestLayoutBridge((harness) => {
      const store = createTestLayoutStore()
      const childB = store.splitTile('root-leaf', 'horizontal')
      expect(childB).toBeTruthy()
      const lastCmd = harness.submittedCommands.at(-1)
      expect(lastCmd?.kind.case).toBe('splitTile')
      // Projection should show T as a SPLIT now.
      expect(store.state.root.type).toBe('split')
      expect(store.state.root.id).toBe('root-leaf')
      if (store.state.root.type === 'split') {
        expect(store.state.root.direction).toBe('horizontal')
        expect(store.state.root.children).toHaveLength(2)
        expect(store.state.root.children[1]?.id).toBe(childB)
      }
    }, { rootTileId: 'root-leaf' })
  })

  it('emits a MakeGridCommand with R*C cells under T when makeGrid runs', () => {
    withTestLayoutBridge((harness) => {
      const store = createTestLayoutStore()
      const result = store.makeGrid('root-leaf', 2, 3)
      expect(result.cellTileIds).toHaveLength(6)
      const lastCmd = harness.submittedCommands.at(-1)
      expect(lastCmd?.kind.case).toBe('makeGrid')
      if (lastCmd?.kind.case === 'makeGrid')
        expect(lastCmd.kind.value.cells).toHaveLength(6)
      expect(store.state.root.type).toBe('grid')
      if (store.state.root.type === 'grid') {
        expect(store.state.root.rows).toBe(2)
        expect(store.state.root.cols).toBe(3)
        expect(store.state.root.cells).toHaveLength(6)
      }
    }, { rootTileId: 'root-leaf' })
  })

  it('collapses the projection back to a single leaf after splitTile then closeTile on a child sibling', () => {
    withTestLayoutBridge((harness) => {
      const store = createTestLayoutStore()
      const childB = store.splitTile('root-leaf', 'horizontal')!
      harness.bridge.enqueue(buildCloseTileCommand(harness.speculativeState, childB, { expectedWorkspaceId: harness.workspaceId, close: { enforceExpectedPhysicalTabs: true } }))
      expect(store.state.root.type).toBe('leaf')
      expect(store.state.root.id).toBe('root-leaf')
    }, { rootTileId: 'root-leaf' })
  })

  it('emits a single UpdateSplitRatiosCommand when updateRatios runs', () => {
    withTestLayoutBridge((harness) => {
      const store = createTestLayoutStore()
      store.splitTile('root-leaf', 'horizontal')
      const before = harness.submittedCommands.length
      const ok = store.updateRatios('root-leaf', [0.3, 0.7])
      expect(ok).toBe(true)
      expect(harness.submittedCommands.length - before).toBe(1)
      expect(harness.submittedCommands.at(-1)?.kind.case).toBe('updateSplitRatios')
    }, { rootTileId: 'root-leaf' })
  })

  it('without a wired bridge, mutators are no-ops', () => {
    createRoot((dispose) => {
      setLayoutBridge(null)
      const store = createTestLayoutStore()
      // splitTile under a null bridge should be a no-op (returns null).
      expect(store.splitTile('whatever', 'horizontal')).toBeNull()
      expect(store.makeGrid('whatever', 2, 2)).toEqual({ gridId: '', cellTileIds: [] })
      dispose()
    })
  })

  it('closing one of two SPLIT children flips the parent back to LEAF', () => {
    withTestLayoutBridge((harness) => {
      const store = createTestLayoutStore()
      const childB = store.splitTile('root-leaf', 'horizontal')!

      harness.bridge.enqueue(buildCloseTileCommand(harness.speculativeState, childB, { expectedWorkspaceId: harness.workspaceId, close: { enforceExpectedPhysicalTabs: true } }))

      const lastCmd = harness.submittedCommands.at(-1)
      expect(lastCmd?.kind.case).toBe('closeTile')
      expect(lastCmd?.kind.value).toMatchObject({ enforceExpectedPhysicalTabs: true, expectedPhysicalTabs: [] })
      // Projection collapses to the root LEAF.
      expect(store.state.root.type).toBe('leaf')
      expect(store.state.root.id).toBe('root-leaf')
    }, { rootTileId: 'root-leaf' })
  })
})

/**
 * Two accessors the cross-workspace move depends on, both reading a workspace
 * OTHER than the one this store projects.
 */
describe('cross-workspace accessors', () => {
  /**
   * `focusedTileIdFor` returns the raw stored pointer, which has no liveness
   * guarantee: `useFocusInvariant` repairs only the ACTIVE workspace, so
   * another workspace's remembered tile can name one another client has since
   * closed. Feeding that to `tile_id` is a batch the hub rejects, which
   * silently reverts the user's drag. `focusedLeafIdFor` is what makes the
   * validation unforgettable instead of a caller's duty.
   */
  describe('focusedLeafIdFor', () => {
    it('returns null for a remembered tile that is no longer in the tree', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const store = createTestLayoutStore()
          store.setFocusedTile('tile-closed-by-another-client', 'ws-test')

          expect(store.focusedTileIdFor('ws-test'), 'the raw pointer still holds it')
            .toBe('tile-closed-by-another-client')
          expect(store.focusedLeafIdFor('ws-test'), 'but the validated read refuses it').toBeNull()
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })

    it('returns the tile when it IS a live leaf', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const store = createTestLayoutStore()
          store.setFocusedTile('root-leaf', 'ws-test')
          expect(store.focusedLeafIdFor('ws-test')).toBe('root-leaf')
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })

    it('returns null when nothing has been focused', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const store = createTestLayoutStore()
          expect(store.focusedLeafIdFor('ws-test')).toBeNull()
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })

    it('refuses a tile that is a SPLIT rather than a leaf', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const store = createTestLayoutStore()
          // Splitting turns `root-leaf` into a SPLIT; `tile_id` may only name a
          // leaf, and the hub rejects anything else.
          store.splitTile('root-leaf', 'horizontal')
          store.setFocusedTile('root-leaf', 'ws-test')
          expect(store.focusedLeafIdFor('ws-test')).toBeNull()
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })
  })

  /**
   * `tileOrderFor` must hand back the SAME array while the order is unchanged,
   * or `WorkspaceTabTree`'s `buildTree` memo invalidates for every sidebar row
   * on every CRDT tick. It rides on `localTrees`' per-workspace identity --
   * supplied by `ProjectionCache` plus `renderTreeToLocal`'s memo, backstopped
   * by `sameLayoutNode` -- rather than caching anything itself.
   */
  describe('tileOrderFor', () => {
    it('preserves array identity while the order is unchanged', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const store = createTestLayoutStore()
          const first = store.tileOrderFor('ws-test')
          expect(first).toEqual(['root-leaf'])
          expect(store.tileOrderFor('ws-test'), 'same reference, or the sidebar memo re-runs each tick')
            .toBe(first)
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })

    /**
     * The regression that made #336: with every workspace live at once, a ratio
     * drag in one of them used to re-derive every other workspace's tree and hand
     * the sidebar a fresh array per row per frame. `ProjectionCache` +
     * `renderTreeToLocal`'s memo are what keep the untouched workspaces still.
     */
    it('leaves another workspace untouched across a ratio drag', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          seedWorkspace(harness, 'ws-other', 'other-leaf')
          const store = createTestLayoutStore()
          store.splitTile('root-leaf', 'horizontal')
          const otherBefore = store.tileOrderFor('ws-other')
          const activeBefore = store.state.root
          const orderBefore = [
            ...store.tileOrderFor('ws-test'),
          ]

          // What a divider drag emits, once per frame.
          for (const r of [
            [0.4, 0.6],
            [0.35, 0.65],
            [0.3, 0.7],
          ])
            store.updateRatios('root-leaf', r)

          expect(store.tileOrderFor('ws-other'), 'the other workspace never moved').toBe(otherBefore)
          const activeAfter = store.state.root
          expect(activeAfter, 'the dragged tree did').not.toBe(activeBefore)
          expect((activeAfter as { ratios: number[] }).ratios).toEqual([0.3, 0.7])
          // The leaves under it are untouched objects too, so `TileRenderer`'s
          // per-root predicate memos stay quiet.
          expect((activeAfter as { children: unknown[] }).children[1])
            .toBe((activeBefore as { children: unknown[] }).children[1])
          expect(store.tileOrderFor('ws-test'), 'and the leaf order is unchanged')
            .toEqual(orderBefore)
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })

    // Every reader of one node shares one array, so a reader that sorted it in
    // place would reorder every other reader's answer: the array is frozen.
    it('hands the active workspace\'s readers one frozen array', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const store = createTestLayoutStore()
          store.splitTile('root-leaf', 'horizontal')

          const order = store.tileOrderFor('ws-test')
          const before = [...order]
          expect(before).toHaveLength(2)
          expect(store.getAllTileIds(), 'the active workspace shares the entry of its node').toBe(order)
          expect(Object.isFrozen(order)).toBe(true)
          expect(() => (order as string[]).reverse()).toThrow(TypeError)
          expect(store.tileOrderFor('ws-test')).toEqual(before)
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })

    it('hands back a new array once the order actually changes', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const store = createTestLayoutStore()
          const before = store.tileOrderFor('ws-test')
          store.splitTile('root-leaf', 'horizontal')
          const after = store.tileOrderFor('ws-test')
          expect(after).not.toBe(before)
          expect(after, 'the split produced two leaves').toHaveLength(2)
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })

    // Entries for workspaces that leave the projection are dropped, so this
    // cannot grow one row per workspace ever viewed. The sweep has moved twice:
    // it first sat BELOW two early returns that each skipped exactly the case
    // it exists for, and then rode inside `tileOrderFor` -- a read accessor, so
    // it both wrote a signal mid-render and subscribed every sidebar row's
    // tile-order memo to the focus map. It is now a projection-gated effect
    // (`useLayoutFocusSweep`), like its two siblings.
    it('drops cached rows and remembered focus for a workspace that left the projection', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          seedWorkspace(harness, 'ws-doomed', 'doomed-tile')
          const store = createTestLayoutStore()

          expect(store.tileOrderFor('ws-doomed')).toEqual(['doomed-tile'])
          store.setFocusedTile('doomed-tile', 'ws-doomed')
          expect(store.focusedTileIdFor('ws-doomed')).toBe('doomed-tile')

          harness.mutateConfirmed((state) => {
            const workspaces = { ...state.workspaces }
            delete workspaces['ws-doomed']
            return { ...state, workspaces }
          })
          emitSplitTile(getLayoutBridge()!, 'root-leaf', 'horizontal')

          // The sweep is a projection-gated effect now, not a side effect of a
          // read accessor: nothing has to ASK for a tile order for the entry to
          // go. That is the point -- the deleted workspace is gone from the
          // sidebar, so nothing would ask.
          store.retainFocusOnly(new Set(['ws-test']))

          expect(store.focusedTileIdFor('ws-doomed'), 'the focus entry must not outlive the workspace')
            .toBeNull()
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })

    it('returns empty for a workspace the projection does not have', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const store = createTestLayoutStore()
          expect(store.tileOrderFor('ws-never-existed')).toEqual([])
          dispose()
        })
      }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
    })
  })
})

/**
 * The tile-order read must not be coupled to remembered focus.
 *
 * Draft relocation and selection persistence enumerate a workspace's tiles.
 * A focus change must leave those lists intact.
 */
describe('tileOrderFor reactivity', () => {
  it('does not subscribe a tile-order reader to remembered focus', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        const store = createTestLayoutStore()
        let runs = 0
        const order = createMemo(() => {
          runs++
          return store.tileOrderFor('ws-test')
        })
        order()
        expect(runs).toBe(1)

        store.setFocusedTile('root-leaf', 'ws-test')
        order()

        expect(runs, 'a focus write must not invalidate a tile-order read').toBe(1)
        dispose()
      })
    }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
  })
})

/**
 * `focusedTileId()` falls back to the first projected leaf until the user
 * focuses a tile. Focusing that same leaf later (for example when opening the
 * mobile `+` tab-bar menu calls `activateTile`) must not notify subscribers
 * such as `MobileLayout`'s `tabBarElement` or `tileContent`, which would
 * remount `<TabBar>` and detach the open menu popover mid-click.
 */
describe('focusedTileId reactivity', () => {
  it('does not re-emit when focusing the leaf already returned by fallback', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        const store = createTestLayoutStore()
        let runs = 0
        const focused = createMemo(() => {
          runs++
          return store.focusedTileId()
        })
        expect(focused()).toBe('root-leaf')
        expect(runs).toBe(1)

        store.setFocusedTile('root-leaf', 'ws-test')
        expect(focused()).toBe('root-leaf')
        expect(runs, 'confirming the fallback leaf must not invalidate focusedTileId subscribers').toBe(1)

        store.setFocusedTile(null, 'ws-test')
        expect(focused()).toBe('root-leaf')
        expect(runs, 'clearing focus back to the same fallback leaf must not invalidate focusedTileId subscribers').toBe(1)

        const secondLeaf = store.splitTile('root-leaf', 'horizontal')
        expect(secondLeaf).toBeTruthy()
        expect(focused()).not.toBe('root-leaf')
        expect(runs, 'splitting the fallback leaf changes firstLeafId and invalidates subscribers').toBe(2)

        store.setFocusedTile(secondLeaf!, 'ws-test')
        expect(focused()).toBe(secondLeaf)
        expect(runs, 'switching to a different leaf must invalidate focusedTileId subscribers').toBe(3)
        dispose()
      })
    }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
  })
})

describe('hasProjectedTreeFor', () => {
  it('tracks projection presence per workspace and memoizes hasProjectedTree across sibling workspace splits', async () => {
    await withTestLayoutBridge(async (harness) => {
      await createRoot(async (dispose) => {
        try {
          const store = createTestLayoutStore('ws-active')
          expect(store.hasProjectedTree()).toBe(true)
          expect(store.hasProjectedTreeFor('ws-active')).toBe(true)
          expect(store.hasProjectedTreeFor('ws-missing')).toBe(false)
          expect(store.hasProjectedTreeFor('ws-other')).toBe(false)

          let runs = 0
          createEffect(() => {
            void store.hasProjectedTree()
            runs++
          })
          await new Promise<void>(queueMicrotask)
          expect(runs).toBe(1)

          seedWorkspace(harness, 'ws-other', 'other-root')
          expect(store.hasProjectedTreeFor('ws-other')).toBe(true)

          const bridge = getLayoutBridge()!
          emitSplitTile(bridge, 'other-root', 'horizontal')
          await new Promise<void>(queueMicrotask)
          expect(runs, 'mutating another workspace must not wake active hasProjectedTree observers').toBe(1)
        }
        finally {
          dispose()
        }
      })
    }, { workspaceId: 'ws-active', rootTileId: 'active-root' })
  })
})

describe('useLayoutFocusSweep', () => {
  it('preserves remembered focus before bootstrap and sweeps absent workspaces once bootstrapped', async () => {
    await withTestLayoutBridge(async (harness) => {
      await createRoot(async (dispose) => {
        try {
          const stores = createTestTabStores('ws-seed')
          const [bootstrapped, setBootstrapped] = createSignal(false)
          useLayoutFocusSweep(stores.projection, stores.layoutStore, bootstrapped)

          stores.layoutStore.setFocusedTile('tile-w1', 'W1')
          stores.layoutStore.setFocusedTile('tile-gone', 'W_gone')
          await new Promise<void>(queueMicrotask)

          // Non-null projection lacking W1 must not wipe focus while unbootstrapped.
          expect(stores.layoutStore.focusedTileIdFor('W1')).toBe('tile-w1')
          expect(stores.layoutStore.focusedTileIdFor('W_gone')).toBe('tile-gone')

          // Deliver W1 (still without W_gone) and flip bootstrapped.
          seedWorkspace(harness, 'W1', 'tile-w1')
          setBootstrapped(true)
          await new Promise<void>(queueMicrotask)

          expect(stores.layoutStore.focusedTileIdFor('W1')).toBe('tile-w1')
          expect(stores.layoutStore.focusedTileIdFor('W_gone')).toBeNull()
        }
        finally {
          dispose()
        }
      })
    }, { workspaceId: 'ws-seed', rootTileId: 'seed-root' })
  })
})

describe('submitLayout draft restoration', () => {
  it.each(['unknown', 'rejected', 'committed'] as const)('projects the draft before the split outcome is %s', async (kind) => {
    await withTestLayoutBridge(async (harness) => {
      const placement = createTilePlacement()
      const drafts = createDraftTabStore({ placement })
      const draft = drafts.openDraft({ workspaceId: 'ws-test', tileId: 'root-leaf' })
      harness.onCommit = async () => kind === 'committed'
        ? { kind, value: create(LayoutCommandCommittedSchema, { rev: 7n }) }
        : kind === 'unknown' ? { kind, idempotencyKey: 'split' } : { kind, reason: 'changed' }
      const split = emitSplitTile(harness.bridge, 'root-leaf', 'horizontal', placement, drafts)!
      expect(drafts.effectiveTileId(draft)).toBe(split.childA)
      expect(draft.tileId).toBe('root-leaf')
      await Promise.resolve()
      const actual = kind === 'committed' ? split.childA : 'root-leaf'
      expect(draft.tileId).toBe(actual)
      expect(drafts.effectiveTileId(draft)).toBe(actual)
    }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
  })

  it('invokes onSettled even when placement or moves are absent for non-floating commands', async () => {
    await withTestLayoutBridge(async (harness) => {
      const store = createTestLayoutStore()
      const childB = store.splitTile('root-leaf', 'horizontal')!
      harness.ackPending()
      const settled: string[] = []
      const closeCmd = buildCloseTileCommand(harness.speculativeState, childB)
      submitLayout(harness.bridge, closeCmd, undefined, new Map(), { onSettled: outcome => settled.push(outcome.kind) })
      await Promise.resolve()
      expect(settled).toEqual(['committed'])
    }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
  })

  it('projects focused tile on a pending split in standalone createLayoutStore without DraftTabStore', async () => {
    await withTestLayoutBridge(async (harness) => {
      const store = createTestLayoutStore()
      store.setFocusedTile('root-leaf')
      let resolveCommit!: (outcome: import('~/lib/layout').LayoutCommandOutcome) => void
      harness.onCommit = () => new Promise((resolve) => {
        resolveCommit = resolve
      })
      const childB = store.splitTile('root-leaf', 'horizontal')!
      const childA = store.getAllTileIds().find(id => id !== childB)
      expect(store.drafts).toBeUndefined()
      expect(store.hasPendingFocusPlacement()).toBe(true)
      expect(store.focusedTileId()).toBe(childA)
      expect(store.focusedLeafIdFor('ws-test')).toBe(childA)
      resolveCommit({ kind: 'rejected', reason: 'changed' })
      await Promise.resolve()
      expect(store.hasPendingFocusPlacement()).toBe(false)
      expect(store.focusedTileId()).toBe('root-leaf')
    }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
  })

  it('invokes onBeforeFocusChange before changing the active workspace focused tile and skips unchanged or background-workspace updates', async () => {
    await withTestLayoutBridge(async () => {
      const stores = createTestTabStores('ws-test')
      const observedFocus: Array<string | null> = []
      let store!: ReturnType<typeof createLayoutStore>
      const onBeforeFocusChange = vi.fn(() => {
        observedFocus.push(store.focusedTileId())
      })
      store = createLayoutStore({
        getWorkspaceId: () => 'ws-test',
        projection: stores.projection,
        onBeforeFocusChange,
      })
      const childB = store.splitTile('root-leaf', 'horizontal')!
      const childA = store.getAllTileIds().find(id => id !== childB)!
      store.setFocusedTile(childA)
      onBeforeFocusChange.mockClear()
      observedFocus.length = 0

      // Switching active workspace focus fires hook before updating focusedTileId.
      store.setFocusedTile(childB)
      expect(onBeforeFocusChange).toHaveBeenCalledTimes(1)
      expect(observedFocus).toEqual([childA])
      expect(store.focusedTileId()).toBe(childB)

      // Focusing the already-focused tile is a no-op.
      store.setFocusedTile(childB)
      expect(onBeforeFocusChange).toHaveBeenCalledTimes(1)

      // Focusing a tile in a background workspace does not invoke onBeforeFocusChange.
      store.setFocusedTile('other-tile', 'ws-other')
      expect(onBeforeFocusChange).toHaveBeenCalledTimes(1)
    }, { workspaceId: 'ws-test', rootTileId: 'root-leaf' })
  })
})
