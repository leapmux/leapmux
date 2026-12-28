import type { StorageAccount, SyncLocalKey } from '~/lib/browserStorage'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import { createEffect, onCleanup } from 'solid-js'
import { scheduleDeferredFrame } from '~/lib/animationFrame'
import {
  localStorageHas,
  localStorageRemove,
  localStorageSetIfChanged,
  onBeforeStorageFlush,
  onStorageAccountChange,
  STORAGE_DEDUP_REFRESH_INTERVAL_MS,
  storageAccountId,
} from '~/lib/browserStorage'
import { activeTabKey, focusedTileKey, tileActiveTabsKey } from './tabPersistenceKeys'

/**
 * Persists the per-workspace selection pointers to IndexedDB (`LOCAL_KEY_SPECS`)
 * so a page reload, new browser tab, or Desktop restart lands on the tab and
 * tile the user left. Within a session these live in `tabSelection`, which
 * survives a workspace switch on its own; only reloads and restarts, which wipe
 * memory, need this.
 *
 * Writes are scheduled onto a post-paint animation frame via
 * `scheduleDeferredFrame` so tab switches paint first. Switching to another
 * workspace flushes any pending write for the outgoing workspace synchronously
 * within the same account; `onBeforeStorageFlush` flushes synchronously on
 * `pagehide`/`visibilitychange`; `onStorageAccountChange` cancels pending
 * writes without leaking them into the incoming account.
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

export function createDedupedStorageWriter() {
  return {
    write(key: SyncLocalKey, value: string) {
      localStorageSetIfChanged(key, value, STORAGE_DEDUP_REFRESH_INTERVAL_MS)
    },
    clear(key: SyncLocalKey) {
      if (!localStorageHas(key))
        return
      localStorageRemove(key)
    },
  }
}

interface PendingDeferredWrite {
  accountId: StorageAccount | null
  wsId: string
  cancel: () => void
  run: () => void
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
   * Schedule a post-paint write for the active workspace once bootstrap,
   * projection, tree readiness, and restore settlement all hold.
   */
  function gatedEffect(prepareWrite: (wsId: string) => (() => void) | null): void {
    let pending: PendingDeferredWrite | undefined

    const cancelPending = () => {
      if (!pending)
        return
      pending.cancel()
      pending = undefined
    }

    const flushPending = () => {
      if (!pending)
        return
      const task = pending
      pending = undefined
      task.cancel()
      if (task.accountId !== null && storageAccountId() === task.accountId)
        task.run()
    }

    onCleanup(onStorageAccountChange(cancelPending))
    onCleanup(onBeforeStorageFlush(flushPending))
    onCleanup(cancelPending)

    createEffect(() => {
      const wsId = getActiveWorkspaceId()
      // Before readiness checks: if a pending deferred write belongs to a
      // different workspace within the same account, flush it synchronously so
      // rapid switches (including to an unsettled or removed workspace) never
      // drop the outgoing workspace's selection.
      if (pending && pending.wsId !== wsId) {
        if (pending.accountId !== null && storageAccountId() === pending.accountId)
          flushPending()
        else
          cancelPending()
      }
      if (!wsId || !isBootstrapped() || !hasWorkspace(wsId) || !hasProjectedTree(wsId) || !isSettled(wsId))
        return
      const run = prepareWrite(wsId)
      cancelPending()
      if (!run)
        return
      const accountId = storageAccountId()
      const entry: PendingDeferredWrite = {
        accountId,
        wsId,
        run,
        cancel: () => {},
      }
      pending = entry
      entry.cancel = scheduleDeferredFrame(() => {
        if (pending !== entry)
          return
        pending = undefined
        if (entry.accountId !== null && storageAccountId() === entry.accountId)
          entry.run()
      })
    })
  }

  gatedEffect((wsId) => {
    const key = selection.activeKeyForWorkspace(wsId)
    return () => {
      if (key)
        storage.write(activeTabKey(wsId), key)
      else
        storage.clear(activeTabKey(wsId))
    }
  })

  gatedEffect((wsId) => {
    const tiles = [
      ...layoutStore.tileOrderFor(wsId),
      ...floatingWindowStore.getAllTileIdsFor(wsId),
    ]
    const key = tileActiveTabsKey(wsId)
    const live: [string, string][] = []
    for (const tileId of tiles) {
      const healed = selection.activeKeyForTile(tileId)
      if (healed)
        live.push([tileId, healed])
    }
    const serialized = live.length > 0
      ? JSON.stringify(Object.fromEntries(live))
      : null
    return () => {
      if (serialized !== null)
        storage.write(key, serialized)
      else
        storage.clear(key)
    }
  })

  gatedEffect((wsId) => {
    const focusedTileId = layoutStore.focusedTileIdFor(wsId)
    if (!focusedTileId)
      return null
    return () => {
      storage.write(focusedTileKey(wsId), focusedTileId)
    }
  })
}
