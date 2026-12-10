/// <reference types="vitest/globals" />
import type { TestBridgeHandle } from '~/test-support/crdtBridge'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { activeTabKey, focusedTileKey, tileActiveTabsKey } from '~/components/shell/tabPersistenceKeys'
import { createDedupedStorageWriter, useTabPersistence } from '~/components/shell/useTabPersistence'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  hydrateStorageAccount,
  KEY_TAB_MRU,
  localStorageGet,
  localStorageSet,
  mirrorEntryForTests,
  resetBrowserStorageForTests,
  setStorageAccount,
  setStorageAccountForTests,
  storageAccountFor,
  storedKeyFor,
  TEST_HUB,
} from '~/lib/browserStorage'
import { setCRDTBridge } from '~/lib/crdt'
import { emitAddTab, emitMoveTabToWorkspace, emitRemoveTab } from '~/stores/tabOps'
import { seedWorkspace, TEST_USER_ID, withTestBridge } from '~/test-support/crdtBridge'
import { createTestTabStores } from '~/test-support/tabStores'

beforeEach(() => {
  resetBrowserStorageForTests()
  setStorageAccountForTests(TEST_USER_ID)
})

afterEach(() => {
  resetBrowserStorageForTests()
  setCRDTBridge(null)
})

const WS = 'ws-persist'

interface WithPersistenceOpts {
  loading?: boolean
  hasWorkspace?: () => boolean
  hasProjectedTree?: () => boolean
  isBootstrapped?: () => boolean
  isSettled?: () => boolean
}

/**
 * Mount the persistence writers over a real bridge, run `body`, then flush a
 * microtask so the effects have written before the assertions run.
 */
async function withPersistence(
  body: (ctx: ReturnType<typeof createTestTabStores> & {
    rootTileId: string
    harness: TestBridgeHandle
  }) => void,
  opts: WithPersistenceOpts = {},
): Promise<void> {
  await withTestBridge(async (harness) => {
    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        const stores = createTestTabStores(WS)
        // `loading` here means "the bootstrap has not delivered this workspace
        // yet", which is exactly what the writers gate on.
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
        // Let the persistence effects run before we read IndexedDB mirror.
        queueMicrotask(() => {
          dispose()
          resolve()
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
      emitAddTab({
        type: TabType.AGENT,
        id: 'first',
        tileId: rootTileId,
        position: 'a',
      })
      emitAddTab({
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

  it('persists per-tile active tabs', async () => {
    await withPersistence(({ selection, rootTileId }) => {
      emitAddTab({
        type: TabType.AGENT,
        id: 'a',
        tileId: rootTileId,
        position: 'a',
      })
      selection.setActiveById(TabType.AGENT, 'a')
    })
    const raw = localStorageGet<string>(tileActiveTabsKey(WS))
    expect(raw, 'tileActiveTabs key present').not.toBeUndefined()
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
      emitAddTab({
        type: TabType.AGENT,
        id: 'a',
        tileId: rootTileId,
        position: 'a',
      })
      selection.setActiveById(TabType.AGENT, 'a')
      // Deliberately no setFocusedTile: `focusedTileId()` would still answer
      // with the first leaf, which is exactly what must not be persisted.
    })
    expect(localStorageGet(activeTabKey(WS)), 'the active tab IS a real choice').not.toBeUndefined()
    expect(localStorageGet(focusedTileKey(WS)), 'focus was never chosen').toBeUndefined()
  })

  // The restore path is mid-clear while a workspace loads; writing then would
  // stomp the very keys it is about to read back.
  it('does not write before the bootstrap delivers the workspace', async () => {
    await withPersistence(({ selection, layoutStore, rootTileId }) => {
      emitAddTab({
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
    expect(localStorageGet(tileActiveTabsKey(WS))).not.toBeUndefined()
  })

  it('does not clobber IndexedDB on a stale checkpoint while isBootstrapped is false', async () => {
    const savedTileActives = JSON.stringify({
      'main-tile': `${TabType.AGENT}:a1`,
      'tile-2': `${TabType.AGENT}:a2`,
    })
    localStorageSet(activeTabKey(WS), `${TabType.AGENT}:a2`)
    localStorageSet(tileActiveTabsKey(WS), savedTileActives)
    localStorageSet(focusedTileKey(WS), 'tile-2')

    await withPersistence(({ layoutStore, rootTileId }) => {
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: rootTileId,
        position: 'a',
      })
      layoutStore.setFocusedTile(rootTileId, WS)
    }, {
      hasWorkspace: () => true,
      hasProjectedTree: () => true,
      isSettled: () => true,
      isBootstrapped: () => false,
    })

    expect(localStorageGet<string>(activeTabKey(WS))).toBe(`${TabType.AGENT}:a2`)
    expect(localStorageGet<string>(tileActiveTabsKey(WS))).toBe(savedTileActives)
    expect(localStorageGet<string>(focusedTileKey(WS))).toBe('tile-2')
  })

  it('does not clobber IndexedDB while hasProjectedTree is false', async () => {
    const savedTileActives = JSON.stringify({
      'main-tile': `${TabType.AGENT}:a1`,
      'tile-2': `${TabType.AGENT}:a2`,
    })
    localStorageSet(activeTabKey(WS), `${TabType.AGENT}:a2`)
    localStorageSet(tileActiveTabsKey(WS), savedTileActives)
    localStorageSet(focusedTileKey(WS), 'tile-2')

    await withPersistence(({ layoutStore, rootTileId }) => {
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: rootTileId,
        position: 'a',
      })
      layoutStore.setFocusedTile(rootTileId, WS)
    }, {
      isBootstrapped: () => true,
      hasWorkspace: () => true,
      isSettled: () => true,
      hasProjectedTree: () => false,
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

    await withTestBridge(async (harness) => {
      let dispose!: () => void
      const [settled, setSettled] = createSignal(false)
      let rootTileId = ''

      await new Promise<void>((resolve, reject) => {
        createRoot((d) => {
          dispose = d
          ;(async () => {
            const stores = createTestTabStores(WS)
            rootTileId = harness.rootTileId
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

            emitAddTab({
              type: TabType.AGENT,
              id: 'a1',
              tileId: rootTileId,
              position: 'a',
            })
            stores.layoutStore.setFocusedTile(rootTileId, WS)
            await new Promise<void>(queueMicrotask)

            // Still unsettled: IndexedDB must stay untouched.
            expect(localStorageGet<string>(activeTabKey(WS))).toBe(`${TabType.AGENT}:a2`)
            expect(localStorageGet<string>(tileActiveTabsKey(WS))).toBe(savedTileActives)
            expect(localStorageGet<string>(focusedTileKey(WS))).toBe('tile-2')

            // Once settled flips true, persistence writes current state.
            setSettled(true)
            await new Promise<void>(queueMicrotask)

            expect(localStorageGet<string>(activeTabKey(WS))).toBe(`${TabType.AGENT}:a1`)
            expect(JSON.parse(localStorageGet<string>(tileActiveTabsKey(WS))!))
              .toEqual({ [rootTileId]: `${TabType.AGENT}:a1` })
            expect(localStorageGet<string>(focusedTileKey(WS))).toBe(rootTileId)
          })().then(resolve, reject)
        })
      })
      dispose()
    }, { workspaceId: WS })
  })

  // Closing the LAST tab must erase the pointer, not leave it naming a dead tab:
  // the next load's `restoreTabSelection` reads `hasStoredState` off it and
  // spends its one restore attempt applying a previous session's selection.
  //
  // The tab has to be genuinely chosen and then genuinely closed. Nothing in
  // the store rewrites `activeByWorkspace` on a close -- a tombstone is a CRDT
  // op, not a store call -- so the pointer outlives its own tab, and a version
  // of this test that only asserted on an empty workspace with nothing ever
  // chosen would pass against a writer that never reclaims anything.
  it('clears the workspace active-tab key when the last tab is closed', async () => {
    await withPersistence(({ selection, view, rootTileId }) => {
      emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
        type: TabType.AGENT,
        id: 'first',
        tileId: rootTileId,
        position: 'a',
      })
      emitAddTab({
        type: TabType.AGENT,
        id: 'second',
        tileId: rootTileId,
        position: 'b',
      })
      emitAddTab({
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
      emitAddTab({
        type: TabType.AGENT,
        id: 'stays',
        tileId: rootTileId,
        position: 'a',
      })
      emitAddTab({
        type: TabType.AGENT,
        id: 'moves',
        tileId: rootTileId,
        position: 'b',
      })
      selection.setActiveById(TabType.AGENT, 'stays')
      selection.setActiveById(TabType.AGENT, 'moves')
      emitMoveTabToWorkspace(TabType.AGENT, 'moves', elsewhere, 'a')
      expect(view.get(`${TabType.AGENT}:moves`)?.workspaceId, 'the tab really did move').toBe('other-ws')
      expect(selection.state.activeByWorkspace[WS], 'the pointer still names the departed tab')
        .toBe(`${TabType.AGENT}:moves`)
    })
    expect(localStorageGet(activeTabKey(WS))).toBe(`${TabType.AGENT}:stays`)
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
      emitAddTab({
        type: TabType.AGENT,
        id: 'first',
        tileId: rootTileId,
        position: 'a',
      })
      emitAddTab({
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
      emitAddTab({
        type: TabType.AGENT,
        id: 'first',
        tileId: rootTileId,
        position: 'a',
      })
      expect(selection.state.activeByTile[rootTileId], 'nothing chosen yet').toBeUndefined()
    })
    const raw = localStorageGet<string>(tileActiveTabsKey(WS))
    expect(raw, 'tileActiveTabs key present').not.toBeUndefined()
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
      emitAddTab({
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
    await withPersistence(({ selection, floatingWindowStore, rootTileId }) => {
      const win = floatingWindowStore.addWindow()
      expect(win, 'the test bridge must mint a floating window').toBeTruthy()
      windowTileId = win!.tileId
      emitAddTab({
        type: TabType.AGENT,
        id: 'main',
        tileId: rootTileId,
        position: 'a',
      })
      emitAddTab({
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

    let dispose!: () => void
    const writer = createRoot((d) => {
      dispose = d
      return createDedupedStorageWriter()
    })

    writer.write(KEY, 'a')
    expect(localStorageGet<string>(KEY)).toBe('a')

    await hydrateStorageAccount(accountB)
    setStorageAccount(accountB)
    expect(localStorageGet<string>(KEY)).toBeUndefined()

    writer.write(KEY, 'a')
    expect(localStorageGet<string>(KEY)).toBe('a')
    dispose()
  })
})
