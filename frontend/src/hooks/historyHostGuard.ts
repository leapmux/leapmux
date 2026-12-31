import { hasOpenMenuPopover, OPEN_DIALOG_SELECTOR } from '~/lib/textInputBehavior'

export interface HistoryHostGuardCallbacks<E = undefined> {
  onBack: (ev: E) => void
  onForward: (ev: E) => void
  onClosePreferences: () => void
  isPreferencesTopmost: () => boolean
  /** Optional full-workspace overlay guard (for example `OverviewOverlay`) that blocks navigation underneath it. */
  isNavigationBlocked?: () => boolean
}

export function createHistoryHostGuardCallbacks<E = undefined>(
  opts: HistoryHostGuardCallbacks<E>,
): HistoryHostGuardCallbacks<E> {
  return opts
}

/**
 * Shared modal/popover/Preferences dispatch gate for host-level navigation triggers
 * (mouse side buttons, AltGr+Arrow, bubble-phase SPA escape guard, and macOS Go menu).
 *
 * Enforces one consistent priority order:
 * 1. Open menu popover consumes silently (never closes Preferences underneath it).
 * 2. Topmost Preferences dialog closes on Back.
 * 3. Any other open dialog (`<dialog open>`, `role="dialog"`, `role="alertdialog"`) consumes silently.
 * 4. Otherwise invokes `onBack` / `onForward` when `allowNavigate !== false`.
 */
export function dispatchHostHistoryStep<E = undefined>(
  direction: 'back' | 'forward',
  ev: E,
  callbacks: HistoryHostGuardCallbacks<E>,
  opts?: { allowNavigate?: boolean },
): void {
  if (hasOpenMenuPopover())
    return
  if (callbacks.isPreferencesTopmost() && direction === 'back') {
    callbacks.onClosePreferences()
    return
  }
  if (typeof document !== 'undefined' && document.querySelector(OPEN_DIALOG_SELECTOR) !== null)
    return
  if (callbacks.isNavigationBlocked?.())
    return
  if (opts?.allowNavigate !== false) {
    if (direction === 'back')
      callbacks.onBack(ev)
    else
      callbacks.onForward(ev)
  }
}
