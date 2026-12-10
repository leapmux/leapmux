/// <reference types="vitest/globals" />
import { clone } from '@bufbuild/protobuf'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { UserCrdtStateSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import {
  hydrateStorageAccount,
  localStorageSet,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  setStorageAccount,
  setStorageAccountForTests,
  storageAccountFor,
  TEST_HUB,
} from '~/lib/browserStorage'
import { getCRDTBridge, setCRDTBridge } from '~/lib/crdt'
import { emitAddFloatingWindow } from '~/stores/floatingWindowOps'
import { emitSplitTile } from '~/stores/layoutOps'
import { emitAddTab } from '~/stores/tabOps'
import { useSelectionSweep } from '~/stores/tabSelection.store'
import { flush, inRoot } from '~/test-support/async'
import { installTestBridge, seedWorkspace, TEST_USER_ID } from '~/test-support/crdtBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { createTabSelectionRestorer } from './restoreTabSelection'
import { activeTabKey, focusedTileKey, tileActiveTabsKey } from './tabPersistenceKeys'
import { focusTile } from './tileLifecycle'

const WS = 'ws-test'
const key = (id: string) => `${TabType.AGENT}:${id}`

beforeEach(() => {
  resetBrowserStorageForTests()
  setStorageAccountForTests(TEST_USER_ID)
})
afterEach(() => {
  resetBrowserStorageForTests()
  setCRDTBridge(null)
})

interface SetupOpts {
  hasWorkspace?: (wsId: string) => boolean
  hasProjectedTree?: (wsId: string) => boolean
  isBootstrapped?: () => boolean
}

/**
 * The read half of the reload-continuity pair.
 *
 * `useTabPersistence` writes these keys on every change; nothing read them back
 * for a while, which made the writer pure overhead and sent every refresh to
 * whichever tab the MRU fallback picked. These tests pin the round trip.
 */
function setup(opts: SetupOpts = {}) {
  const harness = installTestBridge({ workspaceId: WS })
  const stores = createTestTabStores(WS)
  let seq = 0
  const restorer = createTabSelectionRestorer({
    selection: stores.selection,
    layoutStore: stores.layoutStore,
    floatingWindowStore: stores.floatingWindowStore,
    view: stores.view,
    // Same expressions AppShell passes, off the same projection memo.
    hasWorkspace: opts.hasWorkspace ?? (wsId => Boolean(stores.projection()?.workspaces.has(wsId))),
    hasProjectedTree: opts.hasProjectedTree ?? (wsId => stores.layoutStore.hasProjectedTreeFor(wsId)),
    isBootstrapped: opts.isBootstrapped ?? (() => true),
  })
  return {
    ...stores,
    ...restorer,
    harness,
    rootTileId: harness.rootTileId,
    add(id: string, tileId = harness.rootTileId) {
      seq += 1
      emitAddTab({
        type: TabType.AGENT,
        id,
        tileId,
        position: `p${seq}`,
        workerId: 'w',
      })
    },
  }
}

/**
 * Build a 3-tile split layout (`T1`, `T2`, `T3`) and a matching stale-checkpoint
 * `UserState` that contains only `T1` (and only the tabs on `T1`), preserving
 * the exact same tile ID `T1` across both snapshots.
 */
function buildThreeTileStaleAndFullStates(
  s: ReturnType<typeof setup>,
  tabs: { t1: string[], t2: string[], t3: string[] },
) {
  const bridge = getCRDTBridge()!
  const firstSplit = emitSplitTile(bridge, s.rootTileId, 'horizontal')!
  const secondSplit = emitSplitTile(bridge, firstSplit.childB, 'vertical')!
  const t1 = firstSplit.childA
  const t2 = secondSplit.childA
  const t3 = secondSplit.childB
  for (const id of tabs.t1)
    s.add(id, t1)
  for (const id of tabs.t2)
    s.add(id, t2)
  for (const id of tabs.t3)
    s.add(id, t3)

  const fullState = clone(UserCrdtStateSchema, s.harness.pending.state.speculativeState)
  const staleState = clone(UserCrdtStateSchema, fullState)
  staleState.workspaces[WS]!.rootNodeId = t1
  delete staleState.nodes[s.rootTileId]
  delete staleState.nodes[firstSplit.childB]
  delete staleState.nodes[t2]
  delete staleState.nodes[t3]
  staleState.nodes[t1]!.parentId = ''
  const t1Ids = new Set(tabs.t1)
  for (const [tabKey, record] of Object.entries(staleState.tabs)) {
    if (!t1Ids.has(record.tabId))
      delete staleState.tabs[tabKey]
  }

  return { t1, t2, t3, staleState, fullState }
}

function bootstrapState(
  pending: ReturnType<typeof setup>['harness']['pending'],
  state: ReturnType<typeof clone<typeof UserCrdtStateSchema>>,
) {
  pending.bootstrap({
    userId: state.userId,
    nodes: state.nodes,
    tabs: state.tabs,
    floatingWindows: state.floatingWindows,
    workspaces: state.workspaces,
    currentEpoch: state.currentEpoch,
    ...(state.maxHlc !== undefined
      ? { maxHlc: state.maxHlc }
      : {}),
  })
}

describe('createTabSelectionRestorer', () => {
  it('restores the workspace active tab', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      s.add('a2')
      localStorageSet(activeTabKey(WS), key('a2'))

      s.restore(WS)

      expect(s.selection.activeKeyForWorkspace(WS)).toBe(key('a2'))
      expect(s.isSettled(WS)).toBe(true)
      dispose()
    })
  })

  // The sidebar's "click a tab in a non-active workspace" path writes ONLY the
  // workspace-level key and then switches; the tab bar reads the per-TILE
  // pointer. Restoring one without the other lands the user on whichever tab
  // the MRU fallback picks, which is the tab they didn't click.
  it('points the tab own tile at it when restoring the workspace active tab', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      s.add('a2')
      localStorageSet(activeTabKey(WS), key('a2'))

      s.restore(WS)

      expect(s.selection.activeKeyForWorkspace(WS)).toBe(key('a2'))
      expect(s.selection.activeKeyForTile(s.rootTileId)).toBe(key('a2'))
      dispose()
    })
  })

  it('leaves the tile pointer alone when the stored tab no longer exists', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      localStorageSet(activeTabKey(WS), key('closed-elsewhere'))

      expect(() => s.restore(WS)).not.toThrow()
      // Falls through to the healing fallback rather than pinning a dead key.
      expect(s.selection.activeKeyForWorkspace(WS)).toBe(key('a1'))
      dispose()
    })
  })

  it('restores per-tile active tabs', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
        [s.rootTileId]: key('a1'),
      }))

      s.restore(WS)

      expect(s.selection.activeKeyForTile(s.rootTileId)).toBe(key('a1'))
      dispose()
    })
  })

  it('restores the focused tile', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      localStorageSet(focusedTileKey(WS), s.rootTileId)

      s.restore(WS)

      expect(s.layoutStore.focusedTileId()).toBe(s.rootTileId)
      dispose()
    })
  })

  // A second call must not undo selections the user has made since — the
  // stored value is a snapshot of the last session, not a standing preference.
  it('restores a workspace only once', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      s.add('a2')
      localStorageSet(activeTabKey(WS), key('a1'))

      s.restore(WS)
      s.selection.setActiveById(TabType.AGENT, 'a2')
      s.restore(WS)

      expect(s.selection.activeKeyForWorkspace(WS)).toBe(key('a2'))
      dispose()
    })
  })

  // The sidebar's click-into-another-workspace path selects the tab and THEN
  // switches, so the restore effect fires with a choice already made. Restoring
  // over it would send the user to whichever tab was active there last time.
  it('does not override a selection made before the workspace became active', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      s.add('a2')
      localStorageSet(activeTabKey(WS), key('a1'))

      s.selection.setActiveById(TabType.AGENT, 'a2')
      s.restore(WS)

      expect(s.selection.activeKeyForWorkspace(WS)).toBe(key('a2'))
      dispose()
    })
  })

  it('does nothing when nothing was stored', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')

      s.restore(WS)

      // The healing fallback answers instead — not the stored value, because
      // there isn't one.
      expect(s.selection.state.activeByWorkspace[WS]).toBeUndefined()
      expect(s.isSettled(WS)).toBe(true)
      dispose()
    })
  })

  // A hand-edited or half-written entry must not throw during startup: a
  // crash here would take the whole shell down before it rendered.
  it('survives a malformed tileActiveTabs payload', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      localStorageSet(tileActiveTabsKey(WS), '{not json')
      localStorageSet(activeTabKey(WS), key('a1'))

      expect(() => s.restore(WS)).not.toThrow()
      expect(s.selection.activeKeyForWorkspace(WS)).toBe(key('a1'))
      dispose()
    })
  })

  it('ignores a tileActiveTabs payload that is not an object', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      localStorageSet(tileActiveTabsKey(WS), JSON.stringify(['nope']))

      expect(() => s.restore(WS)).not.toThrow()
      dispose()
    })
  })

  it('ignores malformed tileActiveTabs entries and prototype keys', () => {
    createRoot((dispose) => {
      const s = setup()
      const firstSplit = emitSplitTile(getCRDTBridge()!, s.rootTileId, 'horizontal')!
      const secondSplit = emitSplitTile(getCRDTBridge()!, firstSplit.childB, 'vertical')!
      const t1 = firstSplit.childA
      const t2 = secondSplit.childA
      const t3 = secondSplit.childB
      s.add('a3', t3)
      localStorageSet(
        tileActiveTabsKey(WS),
        `{"__proto__":"bad","constructor":"bad","prototype":"bad","${t1}":123,"${t2}":"","${t3}":"${key('a3')}"}`,
      )

      s.restore(WS)

      expect(s.selection.state.activeByTile[t3]).toBe(key('a3'))
      expect(s.selection.state.activeByTile[t1]).toBeUndefined()
      expect(s.selection.state.activeByTile[t2]).toBeUndefined()
      expect(Object.keys(s.selection.state.activeByTile)).toEqual([t3])
      expect(Object.hasOwn(s.selection.state.activeByTile, 'prototype')).toBe(false)
      expect(Object.hasOwn(s.selection.state.activeByTile, 'constructor')).toBe(false)
      expect(Object.hasOwn(s.selection.state.activeByTile, '__proto__')).toBe(false)
      expect(Object.prototype.toString).toBeTypeOf('function')
      dispose()
    })
  })

  it('keeps workspaces independent', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      localStorageSet(activeTabKey(WS), key('a1'))
      localStorageSet(activeTabKey('other-ws'), key('elsewhere'))

      s.restore(WS)

      expect(s.selection.state.activeByWorkspace['other-ws']).toBeUndefined()
      dispose()
    })
  })

  // The stored id can name a tile that a peer closed while this tab was away.
  // `layoutStore`'s own focus invariant is what rejects it; restoring must not
  // assume the id is still live.
  it('does not crash on a focused tile that no longer exists', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      localStorageSet(focusedTileKey(WS), 'tile-that-is-gone')

      expect(() => s.restore(WS)).not.toThrow()
      dispose()
    })
  })

  it('updates floatingWindowStore focus when restoring a non-first split floating tile', () => {
    createRoot((dispose) => {
      const s = setup()
      const bridge = getCRDTBridge()!
      const fw = emitAddFloatingWindow(bridge, {
        x: 10,
        y: 10,
        width: 400,
        height: 300,
      })!
      const split = emitSplitTile(bridge, fw.rootTileId, 'vertical')!
      localStorageSet(focusedTileKey(WS), split.childB)

      s.restore(WS)

      expect(s.layoutStore.focusedTileIdFor(WS)).toBe(split.childB)
      expect(s.floatingWindowStore.getWindow(fw.windowId)?.focusedTileId).toBe(split.childB)
      dispose()
    })
  })

  it('merges untouched sibling tiles and unset focusedTile after a cross-workspace selection', () => {
    createRoot((dispose) => {
      const s = setup()
      const split = emitSplitTile(getCRDTBridge()!, s.rootTileId, 'horizontal')!
      const t1 = split.childA
      const t2 = split.childB
      s.add('b1', t1)
      s.add('b2', t1)
      s.add('b3', t2)

      localStorageSet(activeTabKey(WS), key('b1'))
      localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
        [t1]: key('b1'),
        [t2]: key('b3'),
      }))
      localStorageSet(focusedTileKey(WS), t2)

      // Cross-workspace tab click selects b2 in T1 and focuses T1 before restore runs.
      s.selection.setActive(s.view.get(key('b2'))!)
      focusTile(s.layoutStore, s.floatingWindowStore, t1, WS)

      s.restore(WS)

      expect(s.selection.state.activeByWorkspace[WS]).toBe(key('b2'))
      expect(s.selection.state.activeByTile[t1]).toBe(key('b2'))
      expect(s.layoutStore.focusedTileIdFor(WS)).toBe(t1)
      expect(s.selection.state.activeByTile[t2]).toBe(key('b3'))
      expect(s.isSettled(WS)).toBe(true)
      dispose()
    })

    // Second case: activeByWorkspace and T1 set, but focusedTileIdFor(W) is still null (e.g. moveTabInSidebar).
    createRoot((dispose) => {
      const s = setup()
      const split = emitSplitTile(getCRDTBridge()!, s.rootTileId, 'horizontal')!
      const t1 = split.childA
      const t2 = split.childB
      s.add('b1', t1)
      s.add('b2', t1)
      s.add('b3', t2)

      localStorageSet(activeTabKey(WS), key('b1'))
      localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
        [t1]: key('b1'),
        [t2]: key('b3'),
      }))
      localStorageSet(focusedTileKey(WS), t2)

      s.selection.setActive(s.view.get(key('b2'))!)

      s.restore(WS)

      expect(s.selection.state.activeByWorkspace[WS]).toBe(key('b2'))
      expect(s.selection.state.activeByTile[t1]).toBe(key('b2'))
      expect(s.selection.state.activeByTile[t2]).toBe(key('b3'))
      expect(s.layoutStore.focusedTileIdFor(WS)).toBe(t2)
      dispose()
    })
  })

  /**
   * The restore runs off `activeWorkspaceId`, which comes from the
   * `listWorkspaces` HTTP response; the CRDT bootstrap arrives separately over
   * the userevents socket and normally lands later. Consuming the one-shot flag
   * against an empty projection burned the only attempt and left the user on
   * whatever the fallback picked.
   */
  describe('waits for the projection', () => {
    it('does not consume the attempt before the bootstrap delivers the workspace', () => {
      createRoot((dispose) => {
        const s = setup()
        const LATE = 'ws-late'
        localStorageSet(activeTabKey(LATE), key('a1'))

        // `activeWorkspaceId` comes from the `listWorkspaces` HTTP response,
        // which can name a workspace the CRDT bootstrap has not delivered yet.
        s.restore(LATE)
        expect(s.selection.state.activeByWorkspace[LATE]).toBeUndefined()
        expect(s.isSettled(LATE)).toBe(false)

        // The bootstrap lands; the next pass must still restore.
        seedWorkspace(s.harness, LATE, 'late-tile')
        emitAddTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: 'late-tile',
          position: 'p1',
          workerId: 'w',
        })
        s.restore(LATE)
        expect(s.selection.state.activeByWorkspace[LATE]).toBe(key('a1'))
        expect(s.isSettled(LATE)).toBe(true)
        dispose()
      })
    })

    it('waits until hasProjectedTree is true even when hasWorkspace is already true', () => {
      createRoot((dispose) => {
        const [treeReady, setTreeReady] = createSignal(false)
        const s = setup({
          hasWorkspace: () => true,
          hasProjectedTree: () => treeReady(),
        })
        s.add('a1')
        s.add('a2')
        localStorageSet(activeTabKey(WS), key('a2'))
        localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
          [s.rootTileId]: key('a2'),
        }))
        localStorageSet(focusedTileKey(WS), s.rootTileId)

        s.restore(WS)
        expect(s.isSettled(WS)).toBe(false)
        expect(s.selection.state.activeByWorkspace[WS]).toBeUndefined()
        expect(s.selection.state.activeByTile[s.rootTileId]).toBeUndefined()
        expect(s.layoutStore.focusedTileIdFor(WS)).toBeNull()

        setTreeReady(true)
        s.restore(WS)
        expect(s.isSettled(WS)).toBe(true)
        expect(s.selection.state.activeByWorkspace[WS]).toBe(key('a2'))
        expect(s.selection.state.activeByTile[s.rootTileId]).toBe(key('a2'))
        expect(s.layoutStore.focusedTileIdFor(WS)).toBe(s.rootTileId)
        dispose()
      })
    })

    // The gate asks whether the WORKSPACE arrived, not whether it has tabs.
    // Keying it on the tab count made a workspace whose tabs were all closed
    // last session permanently un-restorable: the early return fired on every
    // tick, the one-shot never ran, and the tile the user deliberately focused
    // before reloading was never restored. `useTabPersistence` deliberately
    // keeps writing `focusedTile` for an empty workspace precisely because it
    // "persists a user CHOICE that outlives the tab set", so the read side has
    // to honour it.
    it('restores the focused tile of a workspace that has no tabs left', () => {
      createRoot((dispose) => {
        const s = setup()
        const split = emitSplitTile(getCRDTBridge()!, s.rootTileId, 'vertical')!
        localStorageSet(focusedTileKey(WS), split.childB)

        s.restore(WS)

        expect(s.layoutStore.focusedTileId()).toBe(split.childB)
        dispose()
      })
    })

    // A workspace with nothing stored has nothing to wait for; it must not
    // retry forever.
    it('settles immediately when there is nothing stored', () => {
      createRoot((dispose) => {
        const s = setup()
        s.restore(WS)
        // A later call is a no-op even once tabs exist, because the workspace
        // was already marked restored.
        s.add('a1')
        localStorageSet(activeTabKey(WS), key('a1'))
        s.restore(WS)
        expect(s.selection.state.activeByWorkspace[WS]).toBeUndefined()
        dispose()
      })
    })
  })

  describe('two-phase bootstrap reconciliation', () => {
    it('reconciles tiles and deferred focusedTile after bootstrap without resurrecting dead tiles', async () => {
      await inRoot(async () => {
        const [bootstrapped, setBootstrapped] = createSignal(false)
        const s = setup({ isBootstrapped: bootstrapped })
        useSelectionSweep(
          s.projection,
          s.selection,
          {
            tileOrderFor: wsId => s.layoutStore.tileOrderFor(wsId),
            getAllTileIdsFor: wsId => s.floatingWindowStore.getAllTileIdsFor(wsId),
          },
          bootstrapped,
        )

        const { t1, t2, t3, staleState, fullState } = buildThreeTileStaleAndFullStates(s, {
          t1: ['a1'],
          t2: ['a2'],
          t3: ['a3'],
        })

        localStorageSet(activeTabKey(WS), key('a2'))
        localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
          [t1]: key('a1'),
          [t2]: key('a2'),
          [t3]: key('a3'),
          T_dead: key('a_dead'),
        }))
        localStorageSet(focusedTileKey(WS), t2)

        // Pass 1: stale checkpoint has only T1:[a1] while not yet bootstrapped.
        bootstrapState(s.harness.pending, staleState)
        s.restore(WS)
        await flush()

        expect(s.isSettled(WS)).toBe(false)
        expect(s.selection.state.activeByTile[t1]).toBe(key('a1'))
        expect(s.layoutStore.focusedTileIdFor(WS)).toBeNull()

        // Pass 2: ResumeDelta delivers T2 and T3 (not T_dead) and flips bootstrapped.
        bootstrapState(s.harness.pending, fullState)
        setBootstrapped(true)
        s.restore(WS)
        await flush()

        expect(s.isSettled(WS)).toBe(true)
        expect(s.selection.state.activeByWorkspace[WS]).toBe(key('a2'))
        expect(s.selection.state.activeByTile[t2]).toBe(key('a2'))
        expect(s.selection.state.activeByTile[t3]).toBe(key('a3'))
        expect(s.selection.state.activeByTile.T_dead).toBeUndefined()
        expect(s.layoutStore.focusedTileId()).toBe(t2)
      })
    })

    it('preserves pre-bootstrap user interactions over Pass 2 while still restoring untouched tiles', () => {
      // Case 1: user clicks a4 in T1, focuses T1, and overrides T2 via setActiveInTile.
      createRoot((dispose) => {
        const [bootstrapped, setBootstrapped] = createSignal(false)
        const s = setup({ isBootstrapped: bootstrapped })
        const { t1, t2, t3, staleState, fullState } = buildThreeTileStaleAndFullStates(s, {
          t1: ['a1', 'a4'],
          t2: ['a2', 'a_override'],
          t3: ['a3'],
        })

        localStorageSet(activeTabKey(WS), key('a2'))
        localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
          [t1]: key('a1'),
          [t2]: key('a2'),
          [t3]: key('a3'),
        }))
        localStorageSet(focusedTileKey(WS), t2)

        const overrideTab = s.view.get(key('a_override'))!
        bootstrapState(s.harness.pending, staleState)
        s.restore(WS)

        // User interacts before bootstrap arrives.
        s.selection.setActiveById(TabType.AGENT, 'a4')
        s.layoutStore.setFocusedTile(t1, WS)
        s.selection.setActiveInTile(overrideTab, t2)

        bootstrapState(s.harness.pending, fullState)
        setBootstrapped(true)
        s.restore(WS)

        expect(s.selection.state.activeByTile[t1]).toBe(key('a4'))
        expect(s.layoutStore.focusedTileIdFor(WS)).toBe(t1)
        expect(s.selection.state.activeByTile[t2]).toBe(key('a_override'))
        expect(s.selection.state.activeByTile[t3]).toBe(key('a3'))
        expect(s.isSettled(WS)).toBe(true)
        dispose()
      })

      // Case 2: activeByWorkspace stays at stored a2 (survivingActiveKey === a2),
      // while user overrides T2 via setActiveInTile — Pass 2 must NOT clobber T2 back to a2.
      createRoot((dispose) => {
        const [bootstrapped, setBootstrapped] = createSignal(false)
        const s = setup({ isBootstrapped: bootstrapped })
        const { t1, t2, t3, staleState, fullState } = buildThreeTileStaleAndFullStates(s, {
          t1: ['a1', 'a4'],
          t2: ['a2', 'a_override'],
          t3: ['a3'],
        })

        localStorageSet(activeTabKey(WS), key('a2'))
        localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
          [t1]: key('a1'),
          [t2]: key('a2'),
          [t3]: key('a3'),
        }))
        localStorageSet(focusedTileKey(WS), t2)

        const a4Tab = s.view.get(key('a4'))!
        const overrideTab = s.view.get(key('a_override'))!
        bootstrapState(s.harness.pending, staleState)
        s.restore(WS)

        s.selection.setActiveInTile(a4Tab, t1)
        s.layoutStore.setFocusedTile(t1, WS)
        s.selection.setActiveInTile(overrideTab, t2)

        bootstrapState(s.harness.pending, fullState)
        setBootstrapped(true)
        s.restore(WS)

        expect(s.selection.state.activeByWorkspace[WS]).toBe(key('a2'))
        expect(s.selection.state.activeByTile[t1]).toBe(key('a4'))
        expect(s.layoutStore.focusedTileIdFor(WS)).toBe(t1)
        expect(s.selection.state.activeByTile[t2]).toBe(key('a_override'))
        expect(s.selection.state.activeByTile[t3]).toBe(key('a3'))
        dispose()
      })
    })

    it('drops pending without settling when workspace disappears before Pass 2', () => {
      createRoot((dispose) => {
        const [bootstrapped, setBootstrapped] = createSignal(false)
        const s = setup({ isBootstrapped: bootstrapped })
        s.add('a1')
        s.add('a3')
        const stateWithWs = clone(UserCrdtStateSchema, s.harness.pending.state.speculativeState)
        localStorageSet(activeTabKey(WS), key('a1'))
        localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
          [s.rootTileId]: key('a1'),
          'tile-deferred': key('a2'),
        }))
        localStorageSet(focusedTileKey(WS), 'tile-deferred')

        s.restore(WS)
        expect(s.isSettled(WS)).toBe(false)
        expect(s.layoutStore.focusedTileIdFor(WS)).toBeNull()

        // Remove workspace from projection and clear selection before bootstrap completes.
        const emptyState = clone(UserCrdtStateSchema, stateWithWs)
        delete emptyState.workspaces[WS]
        bootstrapState(s.harness.pending, emptyState)
        s.selection.retainOnly(new Set(), new Set())
        setBootstrapped(true)
        s.restore(WS)

        expect(s.isSettled(WS)).toBe(false)
        expect(s.selection.state.activeByWorkspace[WS]).toBeUndefined()
        expect(s.selection.state.activeByTile[s.rootTileId]).toBeUndefined()
        expect(s.selection.state.activeByTile['tile-deferred']).toBeUndefined()
        expect(s.layoutStore.focusedTileIdFor(WS)).toBeNull()

        // Confirm `pending` was dropped: if WS reappears with updated storage,
        // restore reads fresh storage rather than replaying the stale Pass 1 snapshot.
        localStorageSet(activeTabKey(WS), key('a3'))
        localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
          [s.rootTileId]: key('a3'),
        }))
        localStorageSet(focusedTileKey(WS), s.rootTileId)
        bootstrapState(s.harness.pending, stateWithWs)
        s.restore(WS)

        expect(s.isSettled(WS)).toBe(true)
        expect(s.selection.state.activeByWorkspace[WS]).toBe(key('a3'))
        expect(s.selection.state.activeByTile[s.rootTileId]).toBe(key('a3'))
        expect(s.layoutStore.focusedTileIdFor(WS)).toBe(s.rootTileId)
        dispose()
      })
    })

    it('applies an already-live focusedTile in Pass 1 and does not re-apply it in Pass 2 after user changes focus', () => {
      createRoot((dispose) => {
        const [bootstrapped, setBootstrapped] = createSignal(false)
        const s = setup({ isBootstrapped: bootstrapped })
        const { t1, t2, staleState, fullState } = buildThreeTileStaleAndFullStates(s, {
          t1: ['a1'],
          t2: ['a2'],
          t3: ['a3'],
        })

        // Focused tile T1 IS already live in the stale checkpoint.
        localStorageSet(focusedTileKey(WS), t1)
        localStorageSet(tileActiveTabsKey(WS), JSON.stringify({
          [t1]: key('a1'),
          [t2]: key('a2'),
        }))

        bootstrapState(s.harness.pending, staleState)
        s.restore(WS)
        expect(s.layoutStore.focusedTileIdFor(WS)).toBe(t1)
        expect(s.isSettled(WS)).toBe(false)

        // Deliver full state; user explicitly clears focus before Pass 2 runs.
        bootstrapState(s.harness.pending, fullState)
        s.layoutStore.setFocusedTile(null, WS)
        setBootstrapped(true)
        s.restore(WS)

        // Because Pass 1 already applied focusedTile (`appliedFocused !== null`),
        // Pass 2 must not re-apply it over the user's cleared focus.
        expect(s.layoutStore.focusedTileIdFor(WS)).toBeNull()
        expect(s.selection.state.activeByTile[t2]).toBe(key('a2'))
        expect(s.isSettled(WS)).toBe(true)
        dispose()
      })
    })

    it('preserves an explicit tile-only selection when activeByWorkspace is unset on first restore', () => {
      createRoot((dispose) => {
        try {
          const s = setup()
          s.add('a1')
          s.add('a2')
          localStorageSet(activeTabKey(WS), key('a2'))
          // Explicit tile-only selection before first visit (activeByWorkspace[WS] stays unset).
          s.selection.setActiveInTile(s.view.get(key('a1'))!, s.rootTileId)
          expect(s.selection.state.activeByWorkspace[WS]).toBeUndefined()

          s.restore(WS)

          expect(s.selection.state.activeByWorkspace[WS]).toBe(key('a2'))
          expect(s.selection.state.activeByTile[s.rootTileId]).toBe(key('a1'))
        }
        finally {
          dispose()
        }
      })
    })

    it('ignores an empty workspace id without settling or reading storage', () => {
      createRoot((dispose) => {
        try {
          const s = setup({
            hasWorkspace: () => true,
            hasProjectedTree: () => true,
          })
          // Clear the storage account after setup so any storage read throws, and
          // both readiness predicates are true so only the empty-id guard blocks settling.
          resetStorageAccountForTests()
          expect(() => s.restore('')).not.toThrow()
          expect(s.isSettled('')).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('storage account resets', () => {
    it('resets settled state on account switch and re-triggers restore on same-account newSession', async () => {
      const accountA = storageAccountFor(TEST_HUB, 'usera')
      const accountB = storageAccountFor(TEST_HUB, 'userb')

      // (a) Switching from Account A to Account B clears settled and restores Account B's keys.
      await hydrateStorageAccount(accountA)
      setStorageAccount(accountA)
      await inRoot(async () => {
        const sA = setup()
        sA.add('a1')
        sA.add('a2')
        localStorageSet(activeTabKey(WS), key('a1'))

        sA.restore(WS)
        expect(sA.isSettled(WS)).toBe(true)
        expect(sA.selection.state.activeByWorkspace[WS]).toBe(key('a1'))

        await hydrateStorageAccount(accountB)
        setStorageAccount(accountB)
        expect(sA.isSettled(WS)).toBe(false)
        localStorageSet(activeTabKey(WS), key('a2'))
        // Clear selection to simulate the fresh workspace/selection state under Account B.
        sA.selection.retainOnly(new Set(), new Set())
        sA.restore(WS)
        expect(sA.isSettled(WS)).toBe(true)
        expect(sA.selection.state.activeByWorkspace[WS]).toBe(key('a2'))
      })

      // (b) Same-account `newSession: true` re-triggers a `createEffect(() => restore(W))` via resetGeneration.
      await hydrateStorageAccount(accountA)
      setStorageAccount(accountA)
      await inRoot(async () => {
        const s = setup()
        s.add('a1')
        localStorageSet(activeTabKey(WS), key('a1'))

        let runs = 0
        createEffect(() => {
          runs += 1
          s.restore(WS)
        })
        await flush()
        expect(s.isSettled(WS)).toBe(true)
        const runsBefore = runs

        setStorageAccount(accountA, { newSession: true })
        await flush()

        expect(runs).toBeGreaterThan(runsBefore)
        expect(s.isSettled(WS)).toBe(true)
      })
    })
  })

  /**
   * The stored tab can be projected in a LATER frame than its workspace's first
   * tab. The emptiness gate is satisfied by whichever tab lands first, so the
   * one-shot is consumed while `selection.restore`'s own-tile back-fill silently
   * no-ops — and the `settled.has` early return then exits before the reactive
   * `forWorkspace` read, so nothing ever runs it again.
   */
  it('back-fills the tab own tile when the stored tab arrives after the first pass', () => {
    createRoot((dispose) => {
      const s = setup()
      const split = emitSplitTile(getCRDTBridge()!, s.rootTileId, 'horizontal')!
      s.add('a1')
      s.add('a3', split.childB)
      localStorageSet(activeTabKey(WS), key('a2'))

      // a2 is not projected yet; a1/a3 are, so the emptiness gate passes.
      s.restore(WS)
      expect(s.selection.activeKeyForTile(split.childB), 'falls through to MRU').toBe(key('a3'))

      s.add('a2', split.childB)
      s.restore(WS)

      expect(s.selection.activeKeyForTile(split.childB)).toBe(key('a2'))
      expect(s.selection.activeKeyForWorkspace(WS)).toBe(key('a2'))
      dispose()
    })
  })

  it('abandons the back-fill once the user has chosen something else', () => {
    createRoot((dispose) => {
      const s = setup()
      const split = emitSplitTile(getCRDTBridge()!, s.rootTileId, 'horizontal')!
      s.add('a1')
      s.add('a3', split.childB)
      localStorageSet(activeTabKey(WS), key('a2'))
      s.restore(WS)

      // The user clicks a3 while the stored tab is still absent.
      s.selection.setActiveById(TabType.AGENT, 'a3')
      s.add('a2', split.childB)
      s.restore(WS)

      expect(s.selection.activeKeyForWorkspace(WS), 'the live choice wins').toBe(key('a3'))
      expect(s.selection.activeKeyForTile(split.childB)).toBe(key('a3'))
      dispose()
    })
  })

  it('preserves an explicit tile-only selection during late own-tile back-fill', () => {
    createRoot((dispose) => {
      const s = setup()
      s.add('a1')
      localStorageSet(activeTabKey(WS), key('a2'))

      s.restore(WS)
      // User explicitly picks a1 in the tile without changing activeByWorkspace[WS].
      s.selection.setActiveInTile(s.view.get(key('a1'))!, s.rootTileId)

      s.add('a2', s.rootTileId)
      s.restore(WS)

      expect(s.selection.state.activeByTile[s.rootTileId]).toBe(key('a1'))
      dispose()
    })
  })
})
