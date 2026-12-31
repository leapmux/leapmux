import type { Accessor } from 'solid-js'
import type { OwnedTimers } from '~/lib/ownedTimers'
import type { NavigationHistoryStore } from '~/stores/navigationHistory.store'
import { createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { GO_BACK_MENU_ID, GO_FORWARD_MENU_ID } from '~/api/platformBridge'
import { loadNavigationHistory, saveNavigationHistory } from '~/stores/navigationHistory.persistence'

export interface NavigationHistoryPersistenceDeps {
  store: Pick<NavigationHistoryStore, 'entries' | 'committedIndex' | 'exportPersisted' | 'hydratePersisted' | 'reset'>
  timers: OwnedTimers
  browserTabId: Accessor<string>
  isBootstrapped: Accessor<boolean>
  isDisposed: () => boolean
  saveDebounceMs: number
  onBrowserTabIdentityChanged: () => void
  canGoBack: Accessor<boolean>
  canGoForward: Accessor<boolean>
  isDesktopApp: () => boolean
  isMacPlatform: () => boolean
  syncMenuItemEnabled: (itemId: string, enabled: boolean) => void | Promise<void>
}

export interface NavigationHistoryPersistence {
  ensureHydrated: (tabId: string) => boolean
  flushSaveNow: () => void
  reset: (disableMacMenu: boolean) => void
}

/**
 * Owns browser-tab hydration, debounced sessionStorage persistence with
 * `pagehide`/`visibilitychange` flushes, and per-direction macOS Go menu sync.
 */
export function createNavigationHistoryPersistence(
  deps: NavigationHistoryPersistenceDeps,
): NavigationHistoryPersistence {
  const [hydratedBrowserTabId, setHydratedBrowserTabId] = createSignal<string | null>(null)
  let cancelSave: (() => void) | null = null
  let syncedBackEnabled: boolean | undefined
  let syncedForwardEnabled: boolean | undefined

  const clearSaveTimer = () => {
    cancelSave?.()
    cancelSave = null
  }

  const flushSaveNow = () => {
    clearSaveTimer()
    if (deps.isDisposed())
      return
    const tabId = untrack(deps.browserTabId)
    if (!untrack(deps.isBootstrapped) || !tabId || untrack(hydratedBrowserTabId) !== tabId)
      return
    saveNavigationHistory(deps.store.exportPersisted(tabId))
  }

  const scheduleSave = () => {
    clearSaveTimer()
    const tabId = untrack(deps.browserTabId)
    if (deps.isDisposed() || !untrack(deps.isBootstrapped) || !tabId || untrack(hydratedBrowserTabId) !== tabId)
      return
    cancelSave = deps.timers.after(deps.saveDebounceMs, () => {
      cancelSave = null
      flushSaveNow()
    })
  }

  const ensureHydrated = (tabId: string): boolean => {
    if (deps.isDisposed() || !untrack(deps.isBootstrapped) || !tabId)
      return false
    const currentHydrated = untrack(hydratedBrowserTabId)
    if (currentHydrated === tabId)
      return true
    const wasHydratedBefore = currentHydrated !== null
    setHydratedBrowserTabId(tabId)
    if (wasHydratedBefore) {
      // Duplicated browser tab regenerated its identity after initial load:
      // drop the inherited trail rather than overwriting the original tab's key.
      clearSaveTimer()
      deps.onBrowserTabIdentityChanged()
    }
    const loaded = loadNavigationHistory(tabId)
    if (loaded)
      deps.store.hydratePersisted(loaded, tabId)
    return true
  }

  const reset = (disableMacMenu: boolean) => {
    clearSaveTimer()
    setHydratedBrowserTabId(null)
    if (disableMacMenu && deps.isDesktopApp() && deps.isMacPlatform()) {
      syncedBackEnabled = false
      syncedForwardEnabled = false
      void deps.syncMenuItemEnabled(GO_BACK_MENU_ID, false)
      void deps.syncMenuItemEnabled(GO_FORWARD_MENU_ID, false)
    }
  }

  // Debounced persistence effect.
  createEffect(() => {
    const bootstrapped = deps.isBootstrapped()
    const tabId = deps.browserTabId()
    const hydratedId = hydratedBrowserTabId()
    deps.store.entries()
    deps.store.committedIndex()
    if (!bootstrapped || !tabId || hydratedId !== tabId)
      return
    scheduleSave()
  })

  // macOS native Go menu enabled-state sync (independent per direction to skip redundant IPC calls).
  createEffect(() => {
    const back = deps.canGoBack()
    if (!deps.isDesktopApp() || !deps.isMacPlatform() || syncedBackEnabled === back)
      return
    syncedBackEnabled = back
    void deps.syncMenuItemEnabled(GO_BACK_MENU_ID, back)
  })
  createEffect(() => {
    const forward = deps.canGoForward()
    if (!deps.isDesktopApp() || !deps.isMacPlatform() || syncedForwardEnabled === forward)
      return
    syncedForwardEnabled = forward
    void deps.syncMenuItemEnabled(GO_FORWARD_MENU_ID, forward)
  })

  if (typeof window !== 'undefined' && typeof document !== 'undefined') {
    const handlePageHide = () => {
      if (cancelSave !== null)
        flushSaveNow()
    }
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'hidden' && cancelSave !== null)
        flushSaveNow()
    }
    window.addEventListener('pagehide', handlePageHide)
    document.addEventListener('visibilitychange', handleVisibilityChange)
    onCleanup(() => {
      window.removeEventListener('pagehide', handlePageHide)
      document.removeEventListener('visibilitychange', handleVisibilityChange)
    })
  }

  return {
    ensureHydrated,
    flushSaveNow,
    reset,
  }
}
