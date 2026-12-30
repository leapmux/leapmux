/// <reference types="vitest/globals" />
import type { LayoutCommandOutcome } from '~/lib/layout'
import type { TestLayoutBridgeHandle } from '~/test-support/layoutBridge'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { activeTabKey, focusedTileKey, tileActiveTabsKey } from '~/components/shell/tabPersistenceKeys'
import { useCrossWorkspaceMove } from '~/components/shell/useCrossWorkspaceMove'
import { createDedupedStorageWriter, useTabPersistence } from '~/components/shell/useTabPersistence'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  deliverStorageChangeForTests,
  hydrateStorageAccount,
  installStorageFlushListeners,
  KEY_TAB_MRU,
  localStorageGet,
  localStorageRemove,
  localStorageSet,
  mirrorEntryForTests,
  resetBrowserStorageForTests,
  setStorageAccount,
  setStorageAccountForTests,
  storageAccountFor,
  storedKeyFor,
  TEST_HUB,
} from '~/lib/browserStorage'
import { setLayoutBridge } from '~/lib/layout'
import { commitMoveTab, emitRemoveTab } from '~/stores/tabOps'
import { deferred, flush, inRoot } from '~/test-support/async'
import { addTestTab, seedWorkspace, TEST_USER_ID, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'

beforeEach(() => {
  resetBrowserStorageForTests()
  setStorageAccountForTests(TEST_USER_ID)
})

afterEach(() => {
  resetBrowserStorageForTests()
  setLayoutBridge(null)
})

const WS = 'ws-persist'

interface WithPersistenceOpts {
  loading?: boolean
  hasWorkspace?: () => boolean
  hasProjectedTree?: () => boolean
  isBootstrapped?: () => boolean
  isSettled?: () => boolean
}

const flushAnimationFrame = () => new Promise<void>(resolve => requestAnimationFrame(() => resolve()))

/**
 * Mount the persistence writers over a real bridge, run `body`, then flush
 * microtasks and the deferred post-paint frame so effects have written before assertions run.
 */
async function withPersistence(
  body: (ctx: ReturnType<typeof createTestTabStores> & {
    rootTileId: string
    harness: TestLayoutBridgeHandle
  }) => void,
  opts: WithPersistenceOpts = {},
): Promise<void> {
  await withTestLayoutBridge(async (harness) => {
    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        const stores = createTestTabStores(WS)
        // `loading` here means "the bootstrap has not delivered this workspace
        // yet", which is exactly what the writers require.
        const [ready] = createSignal(!(opts.loading ?? false))
        useTabPersistence({
          selection: stores.selection,
          layoutStore: stores.layoutStore,
          floatingWindowStore: stores.floatingWindowStore,
          getActiveWorkspaceId: () => WS,
          hasWorkspace: opts.hasWorkspace ?? (() => ready()),
          hasProjectedTree: opts.hasProjectedTree ?? (() => ready()),
          isBootstrapped: opts.isBootstrapped ?? (() => ready()),
          isSettled: opts.isSettled ?? (() => ready()),
        })
        try {
          body({ ...stores, rootTileId: harness.rootTileId, harness })
        }
        catch (err) {
          dispose()
          reject(err)
          return
        }
        // Let the persistence effects and their deferred animation frame run.
        queueMicrotask(() => {
          void flushAnimationFrame().then(() => {
            dispose()
            resolve()
          })
        })
      })
    })
  }, { workspaceId: WS })
}

/**
 * These three pointers are per-client and never enter the CRDT, so IndexedDB
 * is the only thing carrying them across a reload, new browser tab, or Desktop
 * restart. Within a session `tabSelection` holds them and they survive a
 * workspace switch on their own.
 *
 * Which workspace is active is NOT persisted here; `createWorkspaceSwitcher`
 * writes the workspace MRU stack (`KEY_WORKSPACE_MRU`).
 */
describe('useTabPersistence', () => {
  it('persists the workspace active tab key', async () => {
    await withPersistence(({ selection, view, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'first',
        tileId: rootTileId,
        position: 'a',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'second',
        tileId: rootTileId,
        position: 'b',
      })
      selection.setActiveById(TabType.AGENT, 'second')
      expect(view.forWorkspace(WS)).toHaveLength(2)
    })
    expect(localStorageGet<string>(activeTabKey(WS))).toBe(`${TabType.AGENT}:second`)
  })

  it('keeps confirmed focus and selection in storage while a split is pending', async () => {
    localStorageSet(focusedTileKey(WS), 'main-tile')
    localStorageSet(tileActiveTabsKey(WS), JSON.stringify({ 'main-tile': '1:a' }))
    const pendingSplit = deferred<LayoutCommandOutcome>()
    await withPersistence(({ selection, rootTileId, layoutStore, harness }) => {
      addTestTab({ type: TabType.AGENT, id: 'a', tileId: rootTileId })
      selection.setActiveById(TabType.AGENT, 'a')
      harness.onCommit = () => pendingSplit.promise
      const other = layoutStore.splitTile(rootTileId, 'horizontal')!
      expect(harness.pendingCommands).toHaveLength(1)
      layoutStore.setFocusedTile(other)
      expect(layoutStore.focusedTileId()).toBe(other)
    })
    expect(localStorageGet(focusedTileKey(WS))).toBe('main-tile')
    expect(localStorageGet(tileActiveTabsKey(WS))).toBe(JSON.stringify({ 'main-tile': '1:a' }))
  })

  it('retains the initially displayed tab when a new row sorts ahead of it', async () => {
    await withTestLayoutBridge(async (harness) => {
      const stores = createTestTabStores(WS)
      const tileId = harness.rootTileId
      addTestTab({ type: TabType.AGENT, id: 'initial', tileId, position: 'n' })
      useTabPersistence({
        ...stores,
        getActiveWorkspaceId: () => WS,
        hasWorkspace: () => true,
        hasProjectedTree: () => true,
        isBootstrapped: () => true,
        isSettled: () => true,
      })
      await flushAnimationFrame()
      expect(stores.selection.activeKeyForTile(tileId)).toBe('1:initial')
      addTestTab({ type: TabType.AGENT, id: 'new', tileId, position: 'b' })
      expect(stores.selection.activeKeyForTile(tileId)).toBe('1:initial')
    }, { workspaceId: WS })
  })

  it('persists per-tile active tabs', async () => {
    await withPersistence(({ selection, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'a',
        tileId: rootTileId,
        position: 'a',
      })
      selection.setActiveById(TabType.AGENT, 'a')
    })
    const raw = localStorageGet<string>(tileActiveTabsKey(WS))
    expect(raw, 'tileActiveTabs key present').toBeDefined()
    expect(Object.values(JSON.parse(raw!))).toContain(`${TabType.AGENT}:a`)
  })

  it('persists the focused tile', async () => {
    let rootTileId = ''
    await withPersistence((ctx) => {
      rootTileId = ctx.rootTileId
      ctx.layoutStore.setFocusedTile(ctx.rootTileId)
    })
    expect(localStorageGet<string>(focusedTileKey(WS))).toBe(rootTileId)
  })

  /**
   * `focusedTileId()` synthesises `firstLeafId(projectedRoot())` when nothing
   * has been focused; `focusedTileIdFor` deliberately does not, because — in
   * its own words — "a synthesised answer would be a wrong yes". Persisting the
   * synthesised one records a choice the user never made, and restores it next
   * load as though they had.
   */
  it('writes nothing when the user has not focused a tile', async () => {
    await withPersistence(({ selection, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'a',
        tileId: rootTileId,
        position: 'a',
      })
      selection.setActiveById(TabType.AGENT, 'a')
      // Deliberately no setFocusedTile: `focusedTileId()` would still answer
      // with the first leaf, which is exactly what must not be persisted.
    })
    expect(localStorageGet(activeTabKey(WS)), 'the active tab IS a real choice').toBeDefined()
    expect(localStorageGet(focusedTileKey(WS)), 'focus was never chosen').toBeUndefined()
  })

  // The restore path is mid-clear while a workspace loads; writing then would
  // stomp the very keys it is about to read back.
  it('does not write before the bootstrap delivers the workspace', async () => {
    await withPersistence(({ selection, layoutStore, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'a',
        tileId: rootTileId,
        position: 'a',
      })
      selection.setActiveById(TabType.AGENT, 'a')
      layoutStore.setFocusedTile(rootTileId)
    }, { loading: true })
    expect(localStorageGet(activeTabKey(WS))).toBeUndefined()
    expect(localStorageGet(focusedTileKey(WS))).toBeUndefined()
    expect(localStorageGet(tileActiveTabsKey(WS))).toBeUndefined()
  })

  // Regression: the writers used to share `workspaceLoading` with the paint
  // gate, which a watchdog clears on a timer when the bootstrap is slow or never
  // arrives. That timer then authorised these writes against an EMPTY
  // projection, and both derived effects fell through to their clear branch --
  // deleting last session's keys while `restoreTabSelection`, gated on the
  // projection, had not yet spent its one attempt to read them.
  it('does not delete a previous session\'s keys when the bootstrap has not landed', async () => {
    localStorageSet(activeTabKey(WS), `${TabType.AGENT}:from-last-session`)
    localStorageSet(tileActiveTabsKey(WS), JSON.stringify({ 'tile-1': `${TabType.AGENT}:from-last-session` }))
    // No tabs and no projection for this workspace -- exactly the state the
    // watchdog used to open the writers against.
    await withPersistence(({ view }) => {
      expect(view.forWorkspace(WS), 'the projection really is empty').toHaveLength(0)
    }, { loading: true })
    expect(localStorageGet(activeTabKey(WS))).toBe(`${TabType.AGENT}:from-last-session`)
    expect(localStorageGet(tileActiveTabsKey(WS))).toBeDefined()
  })

  it.each([
    {
      label: 'isBootstrapped is false',
      overrides: {
        isBootstrapped: () => false,
      },
    },
    {
      label: 'hasProjectedTree is false',
      overrides: {
        hasProjectedTree: () => false,
      },
    },
  ])('does not clobber IndexedDB while $label', async ({ overrides }) => {
    const savedTileActives = JSON.stringify({
      'main-tile': `${TabType.AGENT}:a1`,
      'tile-2': `${TabType.AGENT}:a2`,
    })
    localStorageSet(activeTabKey(WS), `${TabType.AGENT}:a2`)
    localStorageSet(tileActiveTabsKey(WS), savedTileActives)
    localStorageSet(focusedTileKey(WS), 'tile-2')

    await withPersistence(({ layoutStore, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: rootTileId,
        position: 'a',
      })
      layoutStore.setFocusedTile(rootTileId, WS)
    }, {
      isBootstrapped: () => true,
      hasWorkspace: () => true,
      hasProjectedTree: () => true,
      isSettled: () => true,
      ...overrides,
    })

    expect(localStorageGet<string>(activeTabKey(WS))).toBe(`${TabType.AGENT}:a2`)
    expect(localStorageGet<string>(tileActiveTabsKey(WS))).toBe(savedTileActives)
    expect(localStorageGet<string>(focusedTileKey(WS))).toBe('tile-2')
  })

  it('blocks persistence while isSettled is false and writes once restore settles', async () => {
    const savedTileActives = JSON.stringify({ 'main-tile': `${TabType.AGENT}:a2` })
    localStorageSet(activeTabKey(WS), `${TabType.AGENT}:a2`)
    localStorageSet(tileActiveTabsKey(WS), savedTileActives)
    localStorageSet(focusedTileKey(WS), 'tile-2')

    await withTestLayoutBridge(async (harness) => {
      const [settled, setSettled] = createSignal(false)
      await inRoot(async () => {
        const stores = createTestTabStores(WS)
        const rootTileId = harness.rootTileId
        useTabPersistence({
          selection: stores.selection,
          layoutStore: stores.layoutStore,
          floatingWindowStore: stores.floatingWindowStore,
          getActiveWorkspaceId: () => WS,
          hasWorkspace: () => true,
          hasProjectedTree: () => true,
          isBootstrapped: () => true,
          isSettled: () => settled(),
        })

        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: rootTileId,
          position: 'a',
        })
        stores.layoutStore.setFocusedTile(rootTileId, WS)
        await flush()

        // Still unsettled: IndexedDB must stay untouched.
        expect(localStorageGet<string>(activeTabKey(WS))).toBe(`${TabType.AGENT}:a2`)
        expect(localStorageGet<string>(tileActiveTabsKey(WS))).toBe(savedTileActives)
        expect(localStorageGet<string>(focusedTileKey(WS))).toBe('tile-2')

        // Once settled flips true, persistence writes on the deferred post-paint frame.
        setSettled(true)
        await flush()
        await flushAnimationFrame()

        expect(localStorageGet<string>(activeTabKey(WS))).toBe(`${TabType.AGENT}:a1`)
        expect(JSON.parse(localStorageGet<string>(tileActiveTabsKey(WS))!))
          .toEqual({ [rootTileId]: `${TabType.AGENT}:a1` })
        expect(localStorageGet<string>(focusedTileKey(WS))).toBe(rootTileId)
      })
    }, { workspaceId: WS })
  })

  // Closing the LAST tab must erase the pointer, not leave it identifying a dead
  // tab: the next load's `restoreTabSelection` reads the stored key and spends
  // its restore pass applying a previous session's selection.
  //
  // The tab has to be genuinely chosen and then genuinely closed. Nothing in
  // the store rewrites `activeByWorkspace` on a close -- a tombstone is a CRDT
  // op, not a store call -- so the pointer outlives its own tab, and a version
  // of this test that only asserted on an empty workspace with nothing ever
  // chosen would pass against a writer that never reclaims anything.
  it('clears the workspace active-tab key when the last tab is closed', async () => {
    await withPersistence(({ selection, view, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'only',
        tileId: rootTileId,
        position: 'a',
      })
      selection.setActiveById(TabType.AGENT, 'only')
      emitRemoveTab(TabType.AGENT, 'only')
      expect(view.forWorkspace(WS), 'the workspace really is empty now').toHaveLength(0)
      expect(selection.state.activeByWorkspace[WS], 'but the pointer outlived its tab')
        .toBe(`${TabType.AGENT}:only`)
    })
    expect(localStorageGet(activeTabKey(WS))).toBeUndefined()
  })

  // The per-tile half of the same reclamation. `activeByTile` is swept only for
  // dead TILES, so a tile that outlives its tabs keeps pointing at one of them.
  it('clears the per-tile keys when the last tab is closed', async () => {
    await withPersistence(({ selection, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'only',
        tileId: rootTileId,
        position: 'a',
      })
      selection.setActiveById(TabType.AGENT, 'only')
      emitRemoveTab(TabType.AGENT, 'only')
      expect(selection.state.activeByTile[rootTileId], 'the tile pointer outlived its tab')
        .toBe(`${TabType.AGENT}:only`)
    })
    expect(localStorageGet(tileActiveTabsKey(WS))).toBeUndefined()
  })

  // Closing the ACTIVE tab of a workspace that still has others. The pointer is
  // now dead, but a choice WAS made, so the resolver's promotion is a real
  // answer rather than an invented one -- and it is the tab the user is looking
  // at. Persisting the dead key instead would send the next load through
  // `mruHead` with every stamp back at zero, i.e. to the FIRST tab.
  it('persists the promoted survivor when the active tab is closed', async () => {
    await withPersistence(({ selection, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'first',
        tileId: rootTileId,
        position: 'a',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'second',
        tileId: rootTileId,
        position: 'b',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'third',
        tileId: rootTileId,
        position: 'c',
      })
      selection.setActiveById(TabType.AGENT, 'second')
      selection.setActiveById(TabType.AGENT, 'third')
      emitRemoveTab(TabType.AGENT, 'third')
      expect(selection.state.activeByWorkspace[WS], 'the raw pointer is dead')
        .toBe(`${TabType.AGENT}:third`)
    })
    // 'second' -- the most recently used survivor. NOT 'third' (dead), and not
    // 'first', which is what a zero-MRU fallback picks.
    expect(localStorageGet(activeTabKey(WS))).toBe(`${TabType.AGENT}:second`)
  })

  // A tab dragged to another workspace is still LIVE, so a liveness check alone
  // keeps satisfying the pointer of the workspace it left. `belongs` is what
  // makes it a real check; without it this workspace persists a key naming a tab
  // that is now somebody else's, and the next load heals it to the first tab.
  it('does not persist a pointer to a tab that moved to another workspace', async () => {
    await withPersistence(({ selection, view, rootTileId, harness }) => {
      const elsewhere = seedWorkspace(harness, 'other-ws', 'other-tile')
      addTestTab({
        type: TabType.AGENT,
        id: 'stays',
        tileId: rootTileId,
        position: 'a',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'moves',
        tileId: rootTileId,
        position: 'b',
      })
      selection.setActiveById(TabType.AGENT, 'stays')
      selection.setActiveById(TabType.AGENT, 'moves')
      void commitMoveTab({ type: TabType.AGENT, id: 'moves' }, elsewhere)
      harness.ackPending()
      expect(view.get(`${TabType.AGENT}:moves`)?.workspaceId, 'the tab really did move').toBe('other-ws')
      expect(selection.state.activeByWorkspace[WS], 'the pointer still names the departed tab')
        .toBe(`${TabType.AGENT}:moves`)
    })
    expect(localStorageGet(activeTabKey(WS))).toBe(`${TabType.AGENT}:stays`)
  })

  it('keeps destination selection storage unchanged while a transfer receipt is held after a covering snapshot', async () => {
    const resident = `${TabType.AGENT}:resident`
    localStorageSet(activeTabKey(WS), resident)
    const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
    await withPersistence((h) => {
      const source = seedWorkspace(h.harness, 'other-ws', 'other-tile')
      addTestTab({ type: TabType.AGENT, id: 'resident', tileId: h.rootTileId, position: 'a' })
      addTestTab({ type: TabType.AGENT, id: 'arriving', tileId: source, position: 'a' })
      h.selection.setActiveById(TabType.AGENT, 'resident')
      h.harness.onCommit = () => reply.promise
      useCrossWorkspaceMove({ ...h, getActiveWorkspaceId: () => WS, focusTile: h.layoutStore.setFocusedTile, announceDetachedLinks: vi.fn() })
        .move(WS, `${TabType.AGENT}:arriving`, 'other-ws')
      h.harness.ackPending()
      expect(h.harness.pendingCommands).toHaveLength(0)
      expect(h.selection.activeKeyForWorkspace(WS)).toBe(`${TabType.AGENT}:arriving`)
    })
    expect(localStorageGet(activeTabKey(WS))).toBe(resident)
    reply.resolve({ kind: 'rejected', reason: 'The stream included an independent move' })
  })

  // The reload window: the workspace is projected with its tabs, but nothing has
  // been chosen yet because `restoreTabSelection` had nothing stored. The MRU
  // stamps ARE persisted (`KEY_TAB_MRU`, seeded eagerly by
  // `createTabMetadataStore`), so `activeKeyForWorkspace`'s healed `mruHead` is
  // the genuinely most-recent tab rather than a synthesised first-tab.
  it('persists the healed MRU head when nothing has been chosen, seeded from the prior session', async () => {
    // Seed the prior session's MRU (keyed by raw tab id, like `byTabId`):
    // 'second' was touched last (higher stamp).
    localStorageSet(KEY_TAB_MRU, { first: 1, second: 2 })
    await withPersistence(({ selection, view, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'first',
        tileId: rootTileId,
        position: 'a',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'second',
        tileId: rootTileId,
        position: 'b',
      })
      expect(view.forWorkspace(WS), 'the tabs really are projected').toHaveLength(2)
      expect(selection.state.activeByWorkspace[WS], 'nothing chosen yet').toBeUndefined()
      // The healed head is the MRU tab, NOT position-order `first`.
      expect(selection.activeKeyForWorkspace(WS)).toBe(`${TabType.AGENT}:second`)
    })
    expect(localStorageGet(activeTabKey(WS))).toBe(`${TabType.AGENT}:second`)
  })

  // Same window, per-tile half. The healed per-tile pointer is persisted too.
  it('persists the healed per-tile pointer when nothing has been chosen', async () => {
    localStorageSet(KEY_TAB_MRU, { first: 1 })
    await withPersistence(({ selection, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'first',
        tileId: rootTileId,
        position: 'a',
      })
      expect(selection.state.activeByTile[rootTileId], 'nothing chosen yet').toBeUndefined()
    })
    const raw = localStorageGet<string>(tileActiveTabsKey(WS))
    expect(raw, 'tileActiveTabs key present').toBeDefined()
    expect(Object.values(JSON.parse(raw!))).toContain(`${TabType.AGENT}:first`)
  })

  // The focus pointer is a user CHOICE that outlives the tab set -- tiles do not
  // vanish when their tabs do -- so "nothing focused this session" must not
  // delete what the previous session recorded. Pins the asymmetry above so a
  // later "make them all symmetric" pass cannot silently break it.
  it('does NOT clear the focused-tile key just because nothing is focused yet', async () => {
    localStorageSet(focusedTileKey(WS), 'tile-from-last-session')
    await withPersistence(() => {})
    expect(localStorageGet(focusedTileKey(WS))).toBe('tile-from-last-session')
  })

  // `activeByTile` is keyed by globally-unique tile id and therefore now spans
  // every workspace at once. Persisting it unnarrowed would write other
  // workspaces' tiles under this workspace's key, and the reader would restore
  // them into a tree that has no such tile.
  it('persists only the tiles belonging to this workspace', async () => {
    await withPersistence(({ selection, rootTileId }) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'a',
        tileId: rootTileId,
        position: 'a',
      })
      selection.setActiveById(TabType.AGENT, 'a')
      // A tile id from some other workspace's tree.
      selection.restore('other-ws', null, { 'tile-elsewhere': `${TabType.AGENT}:elsewhere` })
    })
    const parsed = JSON.parse(localStorageGet<string>(tileActiveTabsKey(WS))!)
    expect(parsed['tile-elsewhere']).toBeUndefined()
  })

  // Floating windows own tiles too, and they belong to THIS workspace.
  // Narrowing to `layoutStore.getAllTileIds()` alone (the main tree) dropped
  // them, so a window reopened on its first tab after a reload.
  it('persists a floating window tile active tab', async () => {
    let windowTileId = ''
    await withPersistence(({ selection, floatingWindowStore, rootTileId, harness }) => {
      const win = floatingWindowStore.addWindow()
      harness.ackPending()
      expect(win, 'the test bridge must mint a floating window').toBeTruthy()
      windowTileId = win!.tileId
      addTestTab({
        type: TabType.AGENT,
        id: 'main',
        tileId: rootTileId,
        position: 'a',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'floating',
        tileId: windowTileId,
        position: 'b',
      })
      selection.setActiveById(TabType.AGENT, 'main')
      selection.setActiveById(TabType.AGENT, 'floating')
    })
    const parsed = JSON.parse(localStorageGet<string>(tileActiveTabsKey(WS))!)
    expect(parsed[windowTileId]).toBe(`${TabType.AGENT}:floating`)
  })

  it('defers storage writes until the post-paint frame, flushes outgoing workspace synchronously on rapid switch, flushes on pagehide, and cancels on account switch', async () => {
    const rafCallbacks: FrameRequestCallback[] = []
    const origRaf = globalThis.requestAnimationFrame
    const origCancelRaf = globalThis.cancelAnimationFrame
    let nextId = 1
    const activeRafs = new Map<number, FrameRequestCallback>()
    globalThis.requestAnimationFrame = (cb) => {
      const id = nextId++
      activeRafs.set(id, cb)
      rafCallbacks.push(cb)
      return id
    }
    globalThis.cancelAnimationFrame = (id) => {
      activeRafs.delete(id)
    }
    const runAllRafs = () => {
      for (const [id, cb] of [...activeRafs]) {
        activeRafs.delete(id)
        cb(16)
      }
    }
    const stopFlush = installStorageFlushListeners()
    try {
      await withTestLayoutBridge(async (harness) => {
        const ws2Tile = seedWorkspace(harness, 'ws-2', 'ws-2-tile')
        const [activeWs, setActiveWs] = createSignal<string>(WS)
        const [ws2Settled, setWs2Settled] = createSignal(false)
        await inRoot(async () => {
          const stores = createTestTabStores(WS)
          useTabPersistence({
            selection: stores.selection,
            layoutStore: stores.layoutStore,
            floatingWindowStore: stores.floatingWindowStore,
            getActiveWorkspaceId: activeWs,
            hasWorkspace: () => true,
            hasProjectedTree: () => true,
            isBootstrapped: () => true,
            isSettled: id => id === WS || ws2Settled(),
          })
          addTestTab({ type: TabType.AGENT, id: 'a1', tileId: harness.rootTileId, position: 'a' })
          addTestTab({ type: TabType.AGENT, id: 'a2', tileId: harness.rootTileId, position: 'b' })
          addTestTab({ type: TabType.AGENT, id: 'b1', tileId: ws2Tile, position: 'a' })
          stores.selection.setActiveById(TabType.AGENT, 'a1')
          await flush()
          // Not written synchronously before the animation frame fires.
          expect(localStorageGet(activeTabKey(WS))).toBeUndefined()

          // Rapidly switch to unsettled ws-2 before rAF fires: outgoing WS must flush synchronously!
          stores.selection.setActiveById(TabType.AGENT, 'a2')
          setActiveWs('ws-2')
          await flush()
          expect(localStorageGet(activeTabKey(WS))).toBe(`${TabType.AGENT}:a2`)

          // Settle ws-2 and trigger pagehide before rAF fires: ws-2 flushes synchronously via onBeforeStorageFlush.
          setWs2Settled(true)
          stores.selection.setActiveById(TabType.AGENT, 'b1')
          await flush()
          expect(localStorageGet(activeTabKey('ws-2'))).toBeUndefined()
          window.dispatchEvent(new Event('pagehide'))
          expect(localStorageGet(activeTabKey('ws-2'))).toBe(`${TabType.AGENT}:b1`)

          // Account switch cancels any pending deferred frame without writing into the incoming account.
          setActiveWs(WS)
          stores.selection.setActiveById(TabType.AGENT, 'a1')
          await flush()
          setStorageAccountForTests('other-persist-user')
          runAllRafs()
          expect(localStorageGet(activeTabKey(WS))).toBeUndefined()
        })
      }, { workspaceId: WS })
    }
    finally {
      stopFlush()
      globalThis.requestAnimationFrame = origRaf
      globalThis.cancelAnimationFrame = origCancelRaf
    }
  })

  it('drops pending deferred writes when a workspace is removed on switch or loses readiness', async () => {
    vi.useRealTimers()
    const rafQueue: FrameRequestCallback[] = []
    const origRaf = globalThis.requestAnimationFrame
    const origCancelRaf = globalThis.cancelAnimationFrame
    globalThis.requestAnimationFrame = (cb) => {
      rafQueue.push(cb)
      return rafQueue.length
    }
    globalThis.cancelAnimationFrame = (id) => {
      rafQueue[id - 1] = () => {}
    }
    const runAllRafs = () => {
      while (rafQueue.length > 0) {
        const cb = rafQueue.shift()!
        cb(performance.now())
      }
    }

    try {
      await withTestLayoutBridge(async (harness) => {
        const ws2Tile = seedWorkspace(harness, 'ws-2', 'ws-2-tile')
        const [activeWs, setActiveWs] = createSignal<string>(WS)
        const [bootstrapped, setBootstrapped] = createSignal(true)
        const [wsExists, setWsExists] = createSignal(true)
        await inRoot(async () => {
          const stores = createTestTabStores(WS)
          useTabPersistence({
            selection: stores.selection,
            layoutStore: stores.layoutStore,
            floatingWindowStore: stores.floatingWindowStore,
            getActiveWorkspaceId: activeWs,
            hasWorkspace: id => id !== WS || wsExists(),
            hasProjectedTree: () => true,
            isBootstrapped: bootstrapped,
            isSettled: () => true,
          })
          addTestTab({ type: TabType.AGENT, id: 'a1', tileId: harness.rootTileId, position: 'a' })
          addTestTab({ type: TabType.AGENT, id: 'b1', tileId: ws2Tile, position: 'a' })

          // Case 1: WS loses readiness before the deferred frame fires -> pending write must cancel.
          stores.selection.setActiveById(TabType.AGENT, 'a1')
          await flush()
          setBootstrapped(false)
          await flush()
          runAllRafs()
          expect(localStorageGet(activeTabKey(WS))).toBeUndefined()

          // Case 2: WS is removed right as active workspace switches to ws-2 -> removed WS must NOT flush.
          setBootstrapped(true)
          await flush()
          setWsExists(false)
          setActiveWs('ws-2')
          await flush()
          runAllRafs()
          expect(localStorageGet(activeTabKey(WS))).toBeUndefined()
        })
      }, { workspaceId: WS })
    }
    finally {
      globalThis.requestAnimationFrame = origRaf
      globalThis.cancelAnimationFrame = origCancelRaf
    }
  })
})

// The cache is a second record of what is stored, so it can disagree with the
// store. `localStorageSet` re-stamps the TTL on every write, and a skipped
// write skipped the stamp too: a tab open past the key's 30-day TTL had its
// entry collected by the sweep while the cache still reported it as written, so
// the effect never wrote it again and the next reload reopened on the default
// tab with no error anywhere.
describe('createDedupedStorageWriter', () => {
  const KEY = activeTabKey(WS)
  const storedAt = () => mirrorEntryForTests(storedKeyFor(KEY)!)!.e

  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('skips the repeated write of an unchanged value', () => {
    createRoot((dispose) => {
      const storage = createDedupedStorageWriter()
      storage.write(KEY, 'a')
      const first = storedAt()

      vi.advanceTimersByTime(1000)
      storage.write(KEY, 'a')

      expect(storedAt()).toBe(first)
      dispose()
    })
  })

  it('writes again once the skip has gone stale, to re-stamp the TTL', () => {
    createRoot((dispose) => {
      const storage = createDedupedStorageWriter()
      storage.write(KEY, 'a')
      const first = storedAt()

      vi.advanceTimersByTime(60 * 60 * 1000 + 1)
      storage.write(KEY, 'a')

      expect(storedAt()).toBeGreaterThan(first)
      expect(localStorageGet<string>(KEY)).toBe('a')
      dispose()
    })
  })

  it('writes a changed value at once, whatever the clock says', () => {
    createRoot((dispose) => {
      const storage = createDedupedStorageWriter()
      storage.write(KEY, 'a')
      storage.write(KEY, 'b')
      expect(localStorageGet<string>(KEY)).toBe('b')
      dispose()
    })
  })

  it('resets its dedupe cache on storage account change so Account B writes the same value', async () => {
    vi.useRealTimers()
    const accountA = storageAccountFor(TEST_HUB, 'usera')
    const accountB = storageAccountFor(TEST_HUB, 'userb')

    await hydrateStorageAccount(accountA)
    setStorageAccount(accountA)

    await inRoot(async () => {
      const writer = createDedupedStorageWriter()

      writer.write(KEY, 'a')
      expect(localStorageGet<string>(KEY)).toBe('a')

      await hydrateStorageAccount(accountB)
      setStorageAccount(accountB)
      expect(localStorageGet<string>(KEY)).toBeUndefined()

      writer.write(KEY, 'a')
      expect(localStorageGet<string>(KEY)).toBe('a')
    })
  })

  it('re-writes an unchanged value within an hour after another tab overwrites or removes the key', () => {
    createRoot((dispose) => {
      try {
        const storage = createDedupedStorageWriter()
        storage.write(KEY, 'a')
        expect(localStorageGet<string>(KEY)).toBe('a')

        // Peer tab overwrites the key in shared IndexedDB.
        localStorageSet(KEY, 'b')
        deliverStorageChangeForTests(new Set([
          storedKeyFor(KEY)!,
        ]))
        vi.advanceTimersByTime(1000)

        storage.write(KEY, 'a')
        expect(localStorageGet<string>(KEY)).toBe('a')

        // Peer tab removes the key in shared IndexedDB.
        localStorageRemove(KEY)
        deliverStorageChangeForTests(new Set([
          storedKeyFor(KEY)!,
        ]))
        vi.advanceTimersByTime(1000)

        storage.write(KEY, 'a')
        expect(localStorageGet<string>(KEY)).toBe('a')
      }
      finally {
        dispose()
      }
    })
  })
})
