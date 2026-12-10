import type { SyncLocalKey } from '~/lib/browserStorage'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import { createEffect, getOwner, onCleanup } from 'solid-js'
import {
  localStorageHas,
  localStorageRemove,
  localStorageSet,
  onStorageAccountChange,
} from '~/lib/browserStorage'
import { activeTabKey, focusedTileKey, tileActiveTabsKey } from './tabPersistenceKeys'

/**
 * Persists the per-workspace selection pointers to IndexedDB (`LOCAL_KEY_SPECS`)
 * so a page reload, new browser tab, or Desktop restart lands on the tab and
 * tile the user left. Within a session these live in `tabSelection`, which
 * survives a workspace switch on its own; only reloads and restarts, which wipe
 * memory, need this.
 *
 * The CRDT will never carry them — focus and active-tab are per-client by
 * design — so IndexedDB is the only carrier.
 *
 * Keys, as `browserStorage` stores them — every one is scoped to the signed-in
 * account:
 *   - `leapmux:u:<userId>:activeTab:${wsId}`      → the workspace's active tab key
 *   - `leapmux:u:<userId>:tileActiveTabs:${wsId}` → per-tile active tab keys
 *   - `leapmux:u:<userId>:focusedTile:${wsId}`    → `layoutStore.focusedTileIdFor(wsId)`
 *
 * WHICH workspace is active is deliberately not here: `createWorkspaceSwitcher`
 * maintains the workspace MRU stack (`KEY_WORKSPACE_MRU`) at switch time.
 *
 * Every write gates on `isBootstrapped() && hasWorkspace(wsId) &&
 * hasProjectedTree(wsId) && isSettled(wsId)`:
 *   - `isBootstrapped()` prevents a warm-start stale CRDT checkpoint from
 *     overwriting IndexedDB before `/ws/userevents` finishes bootstrapping.
 *   - `hasWorkspace(wsId)` and `hasProjectedTree(wsId)` prevent writing against
 *     a placeholder `FALLBACK_LEAF` before the workspace's real tree arrives.
 *   - `isSettled(wsId)` makes it structurally impossible for persistence to
 *     overwrite IndexedDB before `restoreTabSelection` completes restoration,
 *     regardless of SolidJS observer order.
 */
export interface UseTabPersistenceOpts {
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  /**
   * Floating windows own tiles too. `layoutStore.getAllTileIds()` covers the
   * MAIN tree only, so persisting from it alone drops every floating window's
   * per-tile selection — the window reopens on its first tab after a reload.
   */
  floatingWindowStore: ReturnType<typeof createFloatingWindowStore>
  getActiveWorkspaceId: () => string | null | undefined
  /**
   * True once the CRDT projection contains `workspaceId`.
   */
  hasWorkspace: (workspaceId: string) => boolean
  /**
   * True once `workspaceId`'s real layout tree (not `FALLBACK_LEAF`) is projected.
   */
  hasProjectedTree: (workspaceId: string) => boolean
  /**
   * True once canonical CRDT bootstrap has landed for the current account.
   */
  isBootstrapped: () => boolean
  /**
   * True once `restoreTabSelection` has settled restoration for `workspaceId`.
   */
  isSettled: (workspaceId: string) => boolean
}

/**
 * How long a skipped write may leave a key un-refreshed.
 *
 * Shorter than the 30-day TTL of these keys in `LOCAL_KEY_SPECS` by a wide
 * margin, so the sweep can never reach an entry this writer still believes is
 * stored.
 */
const DEDUP_REFRESH_INTERVAL_MS = 60 * 60 * 1000

/**
 * An IndexedDB (`localStorage*`) writer that skips redundant work.
 *
 * The persistence effects re-fire whenever any tracked dependency changes, but
 * the underlying string is often unchanged (`activeKeyForTile` re-fires on any
 * leaf write). Caching the last value per key avoids re-serialising and
 * re-storing the same JSON payload on every store mutation.
 *
 * The cache lives inside the closure rather than being threaded through every
 * call as a trailing argument, so no call site can be handed the wrong one, and
 * clears automatically on `onStorageAccountChange` so Account B writing the
 * same logical key and value as Account A still writes to Account B's storage.
 *
 * IT DEDUPES THE PAYLOAD, NOT THE TTL. `localStorageSet` re-stamps the
 * expiration on every write, so a key whose value never changes was never
 * re-stamped, while the hourly sweep still measured it against the same 30-day
 * TTL. A tab left open that long lost its stored tab, tile and focus state to
 * the sweep with the cache still reporting them as written, so the effect never
 * wrote them again and the next reload silently reopened on the default tab.
 * A skip therefore expires: past `DEDUP_REFRESH_INTERVAL_MS` the write goes
 * through for the stamp alone.
 *
 * Exported for its own test: the expiry is a property of this cache and of the
 * clock, and reaching it through `useTabPersistence` would need a mounted tree
 * held open across a simulated month.
 */
export function createDedupedStorageWriter() {
  const lastWritten = new Map<string, { value: string, at: number }>()
  const unsubscribe = onStorageAccountChange(() => {
    lastWritten.clear()
  })
  if (getOwner())
    onCleanup(unsubscribe)
  return {
    write(key: SyncLocalKey, value: string) {
      const previous = lastWritten.get(key)
      if (previous?.value === value && Date.now() - previous.at < DEDUP_REFRESH_INTERVAL_MS)
        return
      localStorageSet(key, value)
      lastWritten.set(key, {
        value,
        at: Date.now(),
      })
    },
    clear(key: SyncLocalKey) {
      if (!lastWritten.has(key) && !localStorageHas(key))
        return
      localStorageRemove(key)
      lastWritten.delete(key)
    },
  }
}

export function useTabPersistence(opts: UseTabPersistenceOpts) {
  const {
    selection,
    layoutStore,
    floatingWindowStore,
    getActiveWorkspaceId,
    hasWorkspace,
    hasProjectedTree,
    isBootstrapped,
    isSettled,
  } = opts
  const storage = createDedupedStorageWriter()

  /**
   * Run `write` for the active workspace once bootstrap, projection, tree
   * readiness, and restore settlement all hold.
   */
  function gatedEffect(write: (wsId: string) => void): void {
    createEffect(() => {
      const wsId = getActiveWorkspaceId()
      if (!wsId || !isBootstrapped() || !hasWorkspace(wsId) || !hasProjectedTree(wsId) || !isSettled(wsId))
        return
      write(wsId)
    })
  }

  gatedEffect((wsId) => {
    // Persist the resolved active-tab key. `activeKeyForWorkspace` heals a dead
    // pointer (closed, moved, tombstoned) to the highest-MRU survivor. Null
    // means the workspace has no tabs at all: clear so a future restore does
    // not spend its restore attempt on a pointer to nothing.
    const key = selection.activeKeyForWorkspace(wsId)
    if (key)
      storage.write(activeTabKey(wsId), key)
    else
      storage.clear(activeTabKey(wsId))
  })

  gatedEffect((wsId) => {
    // Narrow to THIS workspace's tiles: `activeByTile` is keyed by globally
    // unique tile id and therefore spans every workspace. Both owners are
    // unioned -- a floating window's tiles are this workspace's too, and
    // leaving them out silently drops their selection across a reload.
    //
    // `getAllTileIdsFor(wsId)`, not `getAllTileIds()`: the latter answers for
    // the RENDERED slice, which is the active workspace only. That happened to
    // be the same set here, but by accident of an undocumented filter inside
    // the store rather than by the narrowing this comment claims -- so the day
    // this effect ran for any other workspace it would silently persist none of
    // its floating tiles.
    const tiles = [
      ...layoutStore.tileOrderFor(wsId),
      ...floatingWindowStore.getAllTileIdsFor(wsId),
    ]
    const key = tileActiveTabsKey(wsId)
    // Same heal-and-persist discipline as the workspace effect, per tile. A tile
    // whose resolved pointer is null (its tab is gone) is dropped from the map
    // rather than cleared, so a tile that has simply never held a tab is left
    // untouched — matching the workspace's clear-when-empty rule at the map
    // level below.
    const live: [string, string][] = []
    for (const tileId of tiles) {
      const healed = selection.activeKeyForTile(tileId)
      if (healed)
        live.push([tileId, healed])
    }
    if (live.length > 0)
      storage.write(key, JSON.stringify(Object.fromEntries(live)))
    // Every tile this workspace owns has lost its tab, so the stored snapshot
    // names nothing that exists — clear rather than leave a stale map.
    else
      storage.clear(key)
  })

  gatedEffect((wsId) => {
    // `focusedTileIdFor`, NOT `focusedTileId()`. The latter falls back to
    // `firstLeafId(projectedRoot())` when the user has not focused anything,
    // and persisting a synthesised answer records a choice the user never made
    // — its own doc says "a synthesised answer would be a wrong yes". On the
    // next load that id is restored as if chosen, and if the real first leaf
    // has since changed (another client split or closed the root tile) it names
    // a tile that no longer exists.
    const focusedTileId = layoutStore.focusedTileIdFor(wsId)
    // Deliberately has no clear branch at all, unlike the two effects above.
    // All three persist a user CHOICE, but only theirs can be told apart from
    // "never chosen": the store answers null for a choice whose TAB is gone,
    // and a tab set can empty. A tile does not disappear when its tabs do, so
    // null here means only "not picked in this session" — never "the stored
    // tile is dead" — and clearing on it would destroy a persisted choice.
    // `useFocusInvariant` is what repairs a focused tile that really did disappear.
    if (!focusedTileId)
      return
    storage.write(focusedTileKey(wsId), focusedTileId)
  })
}
