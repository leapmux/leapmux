/// <reference types="vitest/globals" />
import { createMemo, createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setLayoutBridge } from '~/lib/layout'
import { flush } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { tabKey } from './tab.helpers'
import { commitMoveTab, emitRemoveTab } from './tabOps'
import { createTabSelectionStore, useSelectionSweep } from './tabSelection.store'

afterEach(() => setLayoutBridge(null))

const WS = 'ws-test'

function withStores<T>(
  body: (ctx: ReturnType<typeof createTestTabStores> & {
    rootTileId: string
    harness: ReturnType<typeof installTestLayoutBridge>
  }) => T,
): T {
  return createRoot((dispose) => {
    const harness = installTestLayoutBridge({ workspaceId: WS })
    try {
      return body({
        ...createTestTabStores(WS),
        rootTileId: harness.rootTileId,
        harness,
      })
    }
    finally {
      dispose()
    }
  })
}

let seq = 0
/** The next position in the strip. A position sorts as text, so `p10` would come before `p9`. */
function nextPosition(): string {
  seq += 1
  return `p${String(seq).padStart(4, '0')}`
}

function add(id: string, tileId: string) {
  addTestTab({
    type: TabType.AGENT,
    id,
    tileId,
    position: nextPosition(),
    workerId: 'w-1',
  })
}

const key = (id: string) => tabKey({ type: TabType.AGENT, id })

describe('tabSelection', () => {
  it('scans a tile once across visibility checks until recency or membership changes', () => {
    withStores(({ selection, metadata, rootTileId }) => {
      for (let i = 0; i < 50; i++)
        add(String(i), rootTileId)
      const reads = vi.spyOn(metadata, 'getMru')
      for (let i = 0; i < 50; i++)
        expect(selection.activeKeyForTile(rootTileId)).toBe(key('0'))
      expect(reads.mock.calls.length).toBeLessThanOrEqual(100)
      metadata.touchMru('49')
      expect(selection.activeKeyForTile(rootTileId)).toBe(key('49'))
      emitRemoveTab(TabType.AGENT, '49')
      expect(selection.activeKeyForTile(rootTileId)).toBe(key('0'))
    })
  })

  it('distinguishes explicit same-key selection from healing', () => {
    withStores(({ view, metadata, rootTileId }) => {
      add('real', rootTileId)
      let active: string | undefined
      const selection = createTabSelectionStore(view, metadata, (tile) => {
        active = tile
      })
      const tab = view.getAgentTab('real')!
      selection.setActive(tab)
      active = undefined
      expect(selection.activeKeyForTile(rootTileId)).toBe(key('real'))
      expect(active).toBeUndefined()
      selection.setActive(tab)
      expect(active).toBe(rootTileId)
    })
  })
  describe('setActive', () => {
    it('reads the workspace and tile off the tab itself', () => {
      withStores(({ selection, view, rootTileId }) => {
        add('a', rootTileId)
        selection.setActive(view.getById(TabType.AGENT, 'a')!)
        expect(selection.activeKeyForWorkspace(WS)).toBe(key('a'))
        expect(selection.activeKeyForTile(rootTileId)).toBe(key('a'))
      })
    })

    it('ignores an id that resolves to no tab', () => {
      withStores(({ selection }) => {
        selection.setActiveById(TabType.AGENT, 'ghost')
        expect(selection.activeKeyForWorkspace(WS)).toBeNull()
      })
    })

    it('does not locally clear attention metadata when activating a tab (visible+focused auto-ack owns clearing)', () => {
      withStores(({ selection, metadata, view, rootTileId }) => {
        add('a', rootTileId)
        metadata.patch('a', {
          attentionEvent: { kind: 'completed', at: 42 },
        })
        expect(view.getAgentTab('a')?.attentionEvent).toEqual({ kind: 'completed', at: 42 })
        expect(view.getAgentTab('a')?.hasNotification).toBe(true)

        selection.setActive(view.getById(TabType.AGENT, 'a')!)

        expect(view.getAgentTab('a')?.hasNotification).toBe(true)
        expect(view.getAgentTab('a')?.attentionEvent).toEqual({ kind: 'completed', at: 42 })
      })
    })
  })

  /**
   * The pointers name a tab by key, and a tab can vanish underneath them at any
   * time — closed here, closed on another device, or tombstoned by a peer's op.
   * Nothing writes to `tabSelection` on those paths (a tombstone is a CRDT op,
   * not a store call), so a stored key that no longer resolves has to heal on
   * read or the shell renders an empty pane with tabs still in the bar.
   */
  describe('dangling pointers', () => {
    it('falls back to the MRU survivor when the active tab is closed', () => {
      withStores(({ selection, metadata, view, rootTileId }) => {
        add('a', rootTileId)
        add('b', rootTileId)
        metadata.touchMru('b')
        selection.setActiveById(TabType.AGENT, 'a')

        emitRemoveTab(TabType.AGENT, 'a')

        expect(view.getById(TabType.AGENT, 'a'), 'the tab really is gone').toBeUndefined()
        expect(selection.activeKeyForWorkspace(WS)).toBe(key('b'))
        expect(selection.activeTabForWorkspace(WS)?.id).toBe('b')
      })
    })

    it('picks the highest-MRU survivor, not the first', () => {
      withStores(({ selection, metadata, view, rootTileId }) => {
        add('a', rootTileId)
        add('b', rootTileId)
        add('c', rootTileId)
        metadata.touchMru('b')
        metadata.touchMru('c')
        metadata.touchMru('b')
        selection.setActiveById(TabType.AGENT, 'a')

        emitRemoveTab(TabType.AGENT, 'a')

        expect(selection.activeTabForWorkspace(WS)?.id).toBe('b')
        expect(view.forWorkspace(WS).map(t => t.id)).toEqual(['b', 'c'])
      })
    })

    it('reports null when the last tab in the workspace is closed', () => {
      withStores(({ selection, rootTileId }) => {
        add('only', rootTileId)
        selection.setActiveById(TabType.AGENT, 'only')

        emitRemoveTab(TabType.AGENT, 'only')

        expect(selection.activeKeyForWorkspace(WS)).toBeNull()
        expect(selection.activeTabForWorkspace(WS)).toBeUndefined()
      })
    })

    it('heals the per-tile pointer independently of the workspace pointer', () => {
      withStores(({ selection, layoutStore, view, rootTileId }) => {
        const otherTile = layoutStore.splitTile(rootTileId, 'horizontal')!
        const homeTile = layoutStore.getAllTileIds().find(id => id !== otherTile)!
        add('a', homeTile)
        add('b', homeTile)
        add('elsewhere', otherTile)
        selection.setActiveById(TabType.AGENT, 'a')
        selection.setActiveById(TabType.AGENT, 'elsewhere')

        emitRemoveTab(TabType.AGENT, 'a')

        // The home tile's pointer named the closed tab; it promotes its own
        // survivor rather than borrowing the other tile's.
        expect(selection.activeKeyForTile(homeTile)).toBe(key('b'))
        expect(selection.activeKeyForTile(otherTile)).toBe(key('elsewhere'))
        expect(view.forTile(homeTile).map(t => t.id)).toEqual(['b'])
      })
    })

    // A move within one workspace keeps the WORKSPACE pointer valid — the tab
    // is still in that workspace — but the SOURCE TILE's pointer must stop
    // claiming it, or the tile renders a tab that is not on it (no pane
    // matches, so it goes blank with its tab bar still populated).
    it('releases the source tile pointer when its tab moves away, but keeps the workspace one', () => {
      withStores(({ selection, layoutStore, rootTileId }) => {
        const otherTile = layoutStore.splitTile(rootTileId, 'horizontal')!
        const homeTile = layoutStore.getAllTileIds().find(id => id !== otherTile)!
        add('a', homeTile)
        add('b', homeTile)
        selection.setActiveById(TabType.AGENT, 'a')
        expect(selection.activeKeyForTile(homeTile)).toBe(key('a'))

        void commitMoveTab({ type: TabType.AGENT, id: 'a' }, otherTile)

        // Same workspace, so this pointer is still correct.
        expect(selection.activeKeyForWorkspace(WS)).toBe(key('a'))
        // The source tile promotes its own survivor instead of naming a tab
        // that now lives on `otherTile`.
        expect(selection.activeKeyForTile(homeTile)).toBe(key('b'))
        expect(selection.activeTabForTile(homeTile)?.tileId).toBe(homeTile)
      })
    })

    // The last tab leaving a tile leaves it with nothing to promote — the
    // pointer must resolve to null rather than to the departed tab.
    it('resolves to null when the moved tab was the tile last tab', () => {
      withStores(({ selection, layoutStore, rootTileId }) => {
        const otherTile = layoutStore.splitTile(rootTileId, 'horizontal')!
        const homeTile = layoutStore.getAllTileIds().find(id => id !== otherTile)!
        add('a', homeTile)
        selection.setActiveById(TabType.AGENT, 'a')

        void commitMoveTab({ type: TabType.AGENT, id: 'a' }, otherTile)

        expect(selection.activeKeyForTile(homeTile)).toBeNull()
        expect(selection.activeKeyForTile(otherTile)).toBe(key('a'))
      })
    })

    it('does not let one workspace heal into another workspace tabs', () => {
      withStores(({ selection, rootTileId }) => {
        add('a', rootTileId)
        selection.setActiveById(TabType.AGENT, 'a')
        emitRemoveTab(TabType.AGENT, 'a')

        // `ws-other` has no tabs at all; the healed lookup must not reach
        // across into this workspace's survivors.
        expect(selection.activeKeyForWorkspace('ws-other')).toBeNull()
      })
    })
  })

  /**
   * `restore` reads the stored key through `view.get`, which spans EVERY
   * workspace. A key persisted for workspace A can therefore identify a tab that
   * has since moved to B — a cross-workspace move here, or one from another
   * device, outliving the reload in IndexedDB. Writing that tab's tile
   * pointer would make B's tile jump to it while restoring A.
   */
  describe('restore does not reach across workspaces', () => {
    it('ignores the tile of a stored tab that now lives in another workspace', () => {
      withStores(({ selection, harness }) => {
        seedWorkspace(harness, 'ws-other', 'other-root')
        addTestTab({
          type: TabType.AGENT,
          id: 'moved',
          tileId: 'other-root',
          position: nextPosition(),
          workerId: 'w-1',
        })

        selection.restore(WS, key('moved'), {})

        expect(
          selection.state.activeByTile['other-root'],
          'the other workspace\'s tile must not be repointed',
        ).toBeUndefined()
        // The workspace pointer is still written; `resolve` heals it on read
        // because the tab fails the `belongs` check for this workspace.
        expect(selection.state.activeByWorkspace[WS]).toBe(key('moved'))
        expect(selection.activeKeyForWorkspace(WS), 'healed to null - no tabs here').toBeNull()
      })
    })

    it('still back-fills the tile when the stored tab is in this workspace', () => {
      withStores(({ selection, rootTileId }) => {
        add('a', rootTileId)

        selection.restore(WS, key('a'), {})

        expect(selection.state.activeByTile[rootTileId]).toBe(key('a'))
      })
    })
  })

  /**
   * Tile ids and workspace ids are never reused, so a deleted workspace's
   * pointers would sit here for the life of the page. Harmless per entry --
   * `resolve` heals them to null -- but this is the same unbounded-growth class
   * the join's `assembled`/`lastResolved` caches went out of their way to bound.
   */
  describe('cleanupWorkspaces', () => {
    it('drops the workspace pointer and the tiles it names', () => {
      withStores(({ selection, rootTileId }) => {
        add('a', rootTileId)
        selection.setActiveById(TabType.AGENT, 'a')
        expect(selection.state.activeByWorkspace[WS]).toBeDefined()
        expect(selection.state.activeByTile[rootTileId]).toBeDefined()

        // The workspace and its tile have left the projection.
        selection.retainOnly(new Set(), new Set())

        expect(selection.state.activeByWorkspace[WS]).toBeUndefined()
        expect(selection.state.activeByTile[rootTileId]).toBeUndefined()
      })
    })

    it('leaves other workspaces alone', () => {
      withStores(({ selection, rootTileId }) => {
        add('a', rootTileId)
        selection.setActiveById(TabType.AGENT, 'a')

        // This workspace and tile are still live; only some OTHER workspace
        // disappeared, which the sweep expresses by simply not listing it.
        selection.retainOnly(new Set([WS]), new Set([rootTileId]))

        expect(selection.state.activeByWorkspace[WS], 'unrelated pointer survives').toBeDefined()
        expect(selection.state.activeByTile[rootTileId]).toBeDefined()
      })
    })
  })

  /**
   * Reclamation is a sweep off the projection, not a duty of whichever handler
   * happened to close something. The version this replaced ran from exactly one
   * call site — the LOCAL workspace delete — so a workspace or tile closed on
   * another device arrived as a pure CRDT tombstone with no local handler and
   * leaked its pointers for the life of the page.
   */
  describe('useSelectionSweep', () => {
    it('reclaims pointers for a workspace deleted on another device', async () => {
      await createRoot(async (dispose) => {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        seedWorkspace(harness, 'ws-remote', 'remote-tile')
        useSelectionSweep(stores.projection, stores.selection, {
          tileOrderFor: wsId => stores.layoutStore.tileOrderFor(wsId),
          getAllTileIdsFor: wsId => stores.floatingWindowStore.getAllTileIdsFor(wsId),
        }, () => true)

        addTestTab({
          type: TabType.AGENT,
          id: 'r1',
          tileId: 'remote-tile',
          position: 'a',
        })
        stores.selection.setActiveById(TabType.AGENT, 'r1')
        await flush()
        expect(stores.selection.state.activeByWorkspace['ws-remote']).toBeDefined()
        expect(stores.selection.state.activeByTile['remote-tile']).toBeDefined()

        // A peer deletes it. Nothing local runs; the deletion just lands.
        harness.mutateConfirmed((state) => {
          const workspaces = { ...state.workspaces }
          delete workspaces['ws-remote']
          return { ...state, workspaces }
        })
        // Any op re-derives the projection, as a live client would see.
        addTestTab({
          type: TabType.AGENT,
          id: 'local',
          tileId: harness.rootTileId,
          position: 'a',
        })
        await flush()

        expect(stores.selection.state.activeByWorkspace['ws-remote'], 'workspace pointer reclaimed')
          .toBeUndefined()
        expect(stores.selection.state.activeByTile['remote-tile'], 'and its tile pointer')
          .toBeUndefined()
        dispose()
      })
    })

    /**
     * Floating tiles are real `activeByTile` keys, and they reach the sweep by a
     * different accessor than main-tree tiles do. The live set is composed from
     * the two stores that already index them rather than re-walked here, so
     * dropping either half silently reclaims pointers for tiles that are very
     * much alive -- and the user's selection inside a floating window vanishes.
     */
    it('keeps the pointer for a live FLOATING tile', async () => {
      await createRoot(async (dispose) => {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        useSelectionSweep(stores.projection, stores.selection, {
          tileOrderFor: wsId => stores.layoutStore.tileOrderFor(wsId),
          getAllTileIdsFor: wsId => stores.floatingWindowStore.getAllTileIdsFor(wsId),
        }, () => true)

        const created = stores.floatingWindowStore.addWindow({
          x: 0.1,
          y: 0.1,
          width: 0.3,
          height: 0.3,
        })!
        addTestTab({
          type: TabType.AGENT,
          id: 'fw',
          tileId: created.tileId,
          position: 'a',
        })
        stores.selection.setActiveById(TabType.AGENT, 'fw')
        await flush()

        // Churn the projection so the sweep actually runs.
        addTestTab({
          type: TabType.AGENT,
          id: 'main',
          tileId: harness.rootTileId,
          position: 'b',
        })
        await flush()

        expect(
          stores.selection.state.activeByTile[created.tileId],
          'a floating tile is not a dead tile',
        ).toBeDefined()
        dispose()
      })
    })

    it('does not sweep before the bootstrap lands', async () => {
      await createRoot(async (dispose) => {
        try {
          setLayoutBridge(null)
          const stores = createTestTabStores(WS)
          useSelectionSweep(stores.projection, stores.selection, {
            tileOrderFor: wsId => stores.layoutStore.tileOrderFor(wsId),
            getAllTileIdsFor: wsId => stores.floatingWindowStore.getAllTileIdsFor(wsId),
          }, () => true)
          // A restore ran from IndexedDB before any projection existed.
          stores.selection.restore(WS, key('a'), {
            'some-tile': key('a'),
          })
          await flush()

          // Projection is null, so the sweep must stay its hand -- wiping here
          // would destroy a restore that cannot run twice.
          expect(stores.selection.state.activeByWorkspace[WS], 'restored pointer survives').toBeDefined()
          expect(stores.selection.state.activeByTile['some-tile']).toBeDefined()
        }
        finally {
          dispose()
        }
      })
    })

    it('preserves unseen tile pointers during a stale pre-bootstrap projection and sweeps dead tiles after bootstrap', async () => {
      await createRoot(async (dispose) => {
        try {
          const harness = installTestLayoutBridge({ workspaceId: WS })
          const stores = createTestTabStores(WS)
          const [bootstrapped, setBootstrapped] = createSignal(false)
          useSelectionSweep(stores.projection, stores.selection, {
            tileOrderFor: wsId => stores.layoutStore.tileOrderFor(wsId),
            getAllTileIdsFor: wsId => stores.floatingWindowStore.getAllTileIdsFor(wsId),
          }, bootstrapped)

          const futureTileId = 'tile-future'
          stores.selection.restore(WS, key('a'), {
            [harness.rootTileId]: key('a'),
            [futureTileId]: key('b'),
            'tile-dead': key('c'),
          })
          await flush()

          // While unbootstrapped, even non-null projection must NOT sweep.
          expect(stores.selection.state.activeByWorkspace[WS]).toBe(key('a'))
          expect(stores.selection.state.activeByTile[harness.rootTileId]).toBe(key('a'))
          expect(stores.selection.state.activeByTile[futureTileId]).toBe(key('b'))
          expect(stores.selection.state.activeByTile['tile-dead']).toBe(key('c'))

          // Now deliver a new workspace containing futureTileId and flip bootstrapped.
          seedWorkspace(harness, 'ws-2', futureTileId)
          setBootstrapped(true)
          await flush()

          expect(stores.selection.state.activeByTile[harness.rootTileId]).toBe(key('a'))
          expect(stores.selection.state.activeByTile[futureTileId]).toBe(key('b'))
          expect(stores.selection.state.activeByTile['tile-dead']).toBeUndefined()
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('retainOnly', () => {
    it('drops entries for tiles that no longer exist', () => {
      withStores(({ selection, rootTileId }) => {
        add('a', rootTileId)
        selection.setActiveById(TabType.AGENT, 'a')
        selection.restore(WS, null, {
          'dead-tile': key('a'),
        })

        selection.retainOnly(new Set([WS]), new Set([rootTileId]))

        expect(selection.state.activeByTile['dead-tile']).toBeUndefined()
        expect(selection.activeKeyForTile(rootTileId)).toBe(key('a'))
      })
    })
  })

  /**
   * Activating a tab stamps MRU alongside the workspace and tile pointers so
   * every MRU consumer stays ordered. Needs Attention clearing is intentionally
   * NOT performed here — `useVisibleFocusedAttentionAutoAck` owns cross-device
   * clearing once the tab is visible in a focused window.
   */
  describe('setActive side effects', () => {
    it('stamps MRU so the most recently activated tab wins', () => {
      withStores(({ selection, metadata, rootTileId }) => {
        add('a', rootTileId)
        add('b', rootTileId)

        selection.setActiveById(TabType.AGENT, 'a')
        selection.setActiveById(TabType.AGENT, 'b')

        const mruA = metadata.getMru('a') ?? 0
        const mruB = metadata.getMru('b') ?? 0
        expect(mruB).toBeGreaterThan(mruA)
      })
    })

    // Without the MRU stamp `mruHead` degenerates to `tabs[0]` — the leftmost
    // tab — so closing the active tab promotes the wrong one.
    it('promotes the most recently used survivor, not the leftmost', () => {
      withStores(({ selection, rootTileId }) => {
        add('a', rootTileId)
        add('b', rootTileId)
        add('c', rootTileId)
        selection.setActiveById(TabType.AGENT, 'b')
        selection.setActiveById(TabType.AGENT, 'c')

        emitRemoveTab(TabType.AGENT, 'c')

        expect(selection.activeKeyForTile(rootTileId)).toBe(key('b'))
      })
    })

    it('leaves Worker attention metadata untouched when activating a tab in an unfocused selection call', () => {
      withStores(({ selection, metadata, view, rootTileId }) => {
        add('a', rootTileId)
        add('b', rootTileId)
        metadata.patch('a', {
          attentionEvent: { kind: 'completed', at: 1 },
        })
        metadata.patch('b', {
          attentionEvent: { kind: 'completed', at: 2 },
        })

        selection.setActiveById(TabType.AGENT, 'a')

        expect(metadata.get('a')?.attentionEvent).toEqual({ kind: 'completed', at: 1 })
        expect(view.getAgentTab('a')?.hasNotification).toBe(true)
        expect(view.getAgentTab('b')?.hasNotification).toBe(true)
      })
    })
  })
})

/**
 * The "only if unclaimed" rule the close flows share. It used to be copied into
 * three callbacks in `TileRenderer`, each reaching into `state.activeByTile`
 * directly to check it.
 */
describe('claimTileIfUnclaimed', () => {
  it('claims an unclaimed tile for the tab', () => {
    withStores(({ selection, view, layoutStore, rootTileId }) => {
      const heir = layoutStore.splitTile(rootTileId, 'horizontal')!
      // The close flow MOVES the tabs onto the heir and then claims, so the tab
      // is already there by the time the pointer is written -- `activeKeyForTile`
      // heals against the tile's real occupants and would drop a pointer naming
      // a tab that is somewhere else.
      add('a', heir)

      expect(selection.claimTileIfUnclaimed(view.getById(TabType.AGENT, 'a')!, heir)).toBe(true)
      expect(selection.activeKeyForTile(heir)).toBe(key('a'))
    })
  })

  it('leaves a tile that already has a selection alone', () => {
    withStores(({ selection, view, layoutStore, rootTileId }) => {
      const heir = layoutStore.splitTile(rootTileId, 'horizontal')!
      const source = layoutStore.getAllTileIds().find(id => id !== heir)!
      add('held', heir)
      add('incoming', source)
      selection.setActiveInTile(view.getById(TabType.AGENT, 'held')!, heir)

      expect(selection.claimTileIfUnclaimed(view.getById(TabType.AGENT, 'incoming')!, heir)).toBe(false)
      expect(
        selection.activeKeyForTile(heir),
        'a merge must not overwrite a choice the user made',
      ).toBe(key('held'))
    })
  })

  it('never claims the WORKSPACE pointer', () => {
    withStores(({ selection, view, layoutStore, rootTileId }) => {
      const heir = layoutStore.splitTile(rootTileId, 'horizontal')!
      const source = layoutStore.getAllTileIds().find(id => id !== heir)!
      add('reading', source)
      add('arriving', source)
      selection.setActive(view.getById(TabType.AGENT, 'reading')!)

      selection.claimTileIfUnclaimed(view.getById(TabType.AGENT, 'arriving')!, heir)

      expect(
        selection.activeKeyForWorkspace(WS),
        'badging what the user is reading is the whole hazard',
      ).toBe(key('reading'))
    })
  })

  it('is a no-op for a missing tab', () => {
    withStores(({ selection, layoutStore, rootTileId }) => {
      const heir = layoutStore.splitTile(rootTileId, 'horizontal')!
      expect(selection.claimTileIfUnclaimed(undefined, heir)).toBe(false)
      expect(selection.activeKeyForTile(heir)).toBeNull()
    })
  })

  it('notifies onSelect when setActiveInTile activates a real tab on a tile', () => {
    const onSelect = vi.fn()
    withStores(({ view, metadata, rootTileId }) => {
      const selection = createTabSelectionStore(view, metadata, onSelect)
      add('a', rootTileId)
      selection.setActiveInTile(view.getById(TabType.AGENT, 'a')!, rootTileId)
      expect(onSelect).toHaveBeenCalledWith(rootTileId, key('a'))
    })
  })

  it('re-evaluates mruHead fallback reactively when metadata MRU stamps change', () => {
    withStores(({ selection, metadata, rootTileId }) => {
      add('a', rootTileId)
      add('b', rootTileId)
      const activeKey = createMemo(() => selection.activeKeyForTile(rootTileId))
      expect(activeKey()).toBe(key('a'))

      metadata.touchMru('b')
      expect(activeKey()).toBe(key('b'))
    })
  })

  it('prunes stale projected selection entries when retainOnly drops their workspace or tile', () => {
    withStores(({ selection, view, rootTileId }) => {
      add('a', rootTileId)
      const tab = view.getById(TabType.AGENT, 'a')!
      selection.projectActive(tab, WS, rootTileId)
      expect(selection.hasPendingSelection(WS)).toBe(true)

      selection.retainOnly(new Set(['other-ws']), new Set(['other-tile']))
      expect(selection.hasPendingSelection(WS)).toBe(false)
    })
  })

  it('invokes onBeforeSelect before setActive, setActiveById, and setActiveInTile mutate selection, and skips restore/retainOnly', () => {
    const observedActiveDuringHook: Array<string | null> = []
    withStores(({ view, metadata, rootTileId }) => {
      add('a', rootTileId)
      add('b', rootTileId)
      let selection!: ReturnType<typeof createTabSelectionStore>
      const onBeforeSelect = vi.fn(() => {
        observedActiveDuringHook.push(selection.activeKeyForWorkspace(WS))
      })
      selection = createTabSelectionStore(view, metadata, undefined, onBeforeSelect)

      // restore() does not invoke onBeforeSelect.
      selection.restore(WS, key('a'), { [rootTileId]: key('a') })
      expect(onBeforeSelect).not.toHaveBeenCalled()

      // setActive invokes onBeforeSelect while old tab is still active.
      selection.setActive(view.getById(TabType.AGENT, 'b')!)
      expect(observedActiveDuringHook).toEqual([key('a')])
      expect(selection.activeKeyForWorkspace(WS)).toBe(key('b'))

      // setActiveById delegates to setActive and invokes onBeforeSelect before mutating.
      selection.setActiveById(TabType.AGENT, 'a')
      expect(observedActiveDuringHook).toEqual([key('a'), key('b')])
      expect(selection.activeKeyForWorkspace(WS)).toBe(key('a'))

      // setActiveInTile invokes onBeforeSelect before mutating tile pointer.
      selection.setActiveInTile(view.getById(TabType.AGENT, 'b')!, rootTileId)
      expect(onBeforeSelect).toHaveBeenCalledTimes(3)

      // Re-activating an already-active tab (e.g. Tile onFocus -> activateTile) does not fire onBeforeSelect.
      selection.setActive(view.getById(TabType.AGENT, 'b')!)
      expect(onBeforeSelect).toHaveBeenCalledTimes(4)
      selection.setActive(view.getById(TabType.AGENT, 'b')!)
      selection.setActiveInTile(view.getById(TabType.AGENT, 'b')!, rootTileId)
      expect(onBeforeSelect).toHaveBeenCalledTimes(4)

      // retainOnly does not invoke onBeforeSelect.
      selection.retainOnly(new Set([WS]), new Set([rootTileId]))
      expect(onBeforeSelect).toHaveBeenCalledTimes(4)
    })
  })
})
