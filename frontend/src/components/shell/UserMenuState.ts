import type { Component } from 'solid-js'
import { useNavigate, useSearchParams } from '@solidjs/router'
import { createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { topmostModalDialog } from '~/components/common/toastLayer'
import { DEFAULT_NAV_GROUP_ID } from '~/components/settings/navGroups'
import { OPEN_DIALOG_SELECTOR } from '~/lib/textInputBehavior'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'

/**
 * The prefs parameter opens Preferences at the specified category. A workspace shows
 * the tab beside its tiles. Other pages can show the same settings in a dialog.
 *
 * PREFERENCES HAS AN ADDRESS, and the address is the one source of truth for
 * both facts. Three things follow, and a signal supplied none of them:
 *
 *   - The Back button closes Preferences, because opening it pushes a history
 *     entry.
 *   - A pasted link opens Preferences on the section it specifies.
 *   - The OAuth step-up leg has a real target to return the browser to. It is
 *     a full-document navigation out of the app, and it used to come back to
 *     "/" with the panel gone. An account that holds no password and no
 *     passkey elevates ONLY through its identity provider, so for that account
 *     changing the email or detaching a provider could not be completed at
 *     all.
 *
 * Keeping the current route preserves the mounted workspace and lets the
 * desktop Apple menu open Preferences on any page with a signed-in account.
 */
const PREFERENCES_PARAM = 'prefs'

/**
 * The router, as the Preferences state needs it.
 *
 * `openPreferences` is a module-level function because one of its three
 * callers -- the desktop Apple-menu item that `app.tsx` registers -- sits
 * OUTSIDE the Router, where `useNavigate` throws. So the router reaches this
 * module the same way the step-up prompt reaches `~/lib/elevationPrompt`:
 * one component inside the Router registers it.
 */
interface PreferencesAddressHandle {
  /** The category the current address asks for, or null for none. */
  category: () => string | null
  /** Writes the category onto the current address. */
  write: (category: string, replace: boolean) => void
  /** Removes the parameter from the current address, in place. */
  clear: () => void
  /** Steps back over the entry that `write` pushed. */
  back: () => void
}

/**
 * A SIGNAL rather than a plain variable, so that a read taken before the
 * Router mounts re-runs once it does. `UserMenuDialogs` and this registration
 * are siblings under the same root, and neither one may depend on which of
 * them renders first.
 */
const [address, setAddress] = createSignal<PreferencesAddressHandle | null>(null)

/**
 * Whether Preferences owns a history entry that this app pushed.
 *
 * The address cannot carry this, and the two cases need different closes.
 * `/?prefs=account` reads the same whether `openPreferences` pushed it or the
 * user pasted it. A pushed entry must be stepped back over, or every open and
 * close leaves a copy of the current page in the history for the Back button
 * to walk through. A pasted address must NOT be stepped back over, because the
 * entry before it belongs to another site, or does not exist.
 *
 * It goes stale in one direction only, and harmlessly. The user can press Back
 * themselves, or Forward again, which opens and closes Preferences without
 * calling either function here. The next open pushes and writes the flag
 * again; a close that finds it false replaces instead, which leaves one extra
 * entry and never leaves the app.
 */
let openedByPush = false

export type PreferencesTargetCategory = 'devtools' | 'agents'

interface PreferencesTarget {
  category: PreferencesTargetCategory
  route: string
}

const [targetSignal, setTargetSignal] = createSignal<PreferencesTarget | null>(null)
let targetScopeCleanup: (() => void) | null = null

export function preferencesTarget(category: PreferencesTargetCategory): string | null {
  const current = targetSignal()
  return current?.category === category
    ? current.route
    : null
}

export function clearPreferencesTarget(): void {
  targetScopeCleanup?.()
  targetScopeCleanup = null
  setTargetSignal(null)
}

/**
 * Registers the router with the Preferences state. Mounts once, at the app
 * root, inside the Router.
 *
 * It renders nothing. A second mount replaces the first registration, exactly
 * as a second `ElevationPromptHost` replaces the first prompter.
 */
export const PreferencesAddress: Component = () => {
  const [params, setParams] = useSearchParams<{ prefs?: string }>()
  const navigate = useNavigate()

  setAddress({
    // An empty value ('?prefs=') means the same as an absent one. The router
    // never writes it -- it drops an empty parameter -- so it can only arrive
    // from a hand-typed address.
    category: () => params[PREFERENCES_PARAM] || null,
    write: (category, replace) => setParams({ [PREFERENCES_PARAM]: category }, { replace }),
    clear: () => setParams({ [PREFERENCES_PARAM]: null }, { replace: true }),
    back: () => navigate(-1),
  })
  createEffect(() => {
    const param = params[PREFERENCES_PARAM]
    const current = untrack(targetSignal)
    if (current && param !== current.category)
      clearPreferencesTarget()
  })
  onCleanup(() => {
    setAddress(null)
    clearPreferencesTarget()
    // The claim goes with the tree that made it. This unmounts under a running
    // app -- the app-root ErrorBoundary tears its subtree down when it catches,
    // and the desktop launcher does the same when the connection drops -- and
    // the rebuilt tree pushed nothing. A stale claim would make the next close
    // step back over an entry that this app never wrote.
    openedByPush = false
  })

  return null
}

const [showAboutDialog, setShowAboutDialog] = createSignal(false)
const [showTroubleshootingDialog, setShowTroubleshootingDialog] = createSignal(false)

function openPreferencesTarget(category: PreferencesTargetCategory, route?: string): void {
  clearPreferencesTarget()
  if (route) {
    const signal = currentWorkerTrustScope()?.signal
    if (signal?.aborted) {
      setTargetSignal(null)
    }
    else {
      setTargetSignal({ category, route })
      if (signal) {
        const onAbort = () => clearPreferencesTarget()
        signal.addEventListener('abort', onAbort, { once: true })
        targetScopeCleanup = () => signal.removeEventListener('abort', onAbort)
      }
    }
  }
  openPreferences(category)
}

export function openDevtools(targetRoute?: string): void {
  openPreferencesTarget('devtools', targetRoute)
}

export function openAgentDiagnostics(workerId?: string): void {
  openPreferencesTarget('agents', workerId)
}

/**
 * The category Preferences shows, or null while it is closed.
 *
 * The name predates the address: the value is the category, and "null means
 * closed" is what makes it read as a condition at the one mount.
 */
export function showPreferencesDialog(): string | null {
  return address()?.category() ?? null
}

/** Whether Back or Close should dismiss Preferences in this window. */
export function isPreferencesTopmostDialog(): boolean {
  if (showPreferencesDialog() === null || typeof document === 'undefined')
    return false
  // Any non-native ARIA dialog (such as mobile TabSheet) opened above Preferences blocks dismissal.
  if (document.querySelector('[role="dialog"]:not(dialog):not([aria-hidden="true"]), [role="alertdialog"]:not(dialog):not([aria-hidden="true"])') !== null)
    return false
  // Prefer toastLayer's open-order modal stack (mirrors browser top-layer order across arbitrary DOM positions).
  const trackedTopmost = topmostModalDialog()
  if (trackedTopmost !== undefined)
    return trackedTopmost.matches('[data-testid="preferences-dialog"]')
  // Fallback when dialogs were mounted without hostToasts (e.g. lightweight DOM tests).
  const openDialogs = document.querySelectorAll(OPEN_DIALOG_SELECTOR)
  if (!openDialogs.length && document.activeElement?.closest('[data-testid="preferences-tab"]'))
    return true
  const topmost = openDialogs.length > 0
    ? openDialogs[openDialogs.length - 1]
    : null
  return topmost?.matches('[data-testid="preferences-dialog"]') ?? false
}

/**
 * Puts Preferences on `category`, from any entry point (the app menu, the
 * shortcut, the desktop menu item) or the navigation inside Preferences.
 *
 * Opening Preferences pushes a history entry so Back closes it. Browsing
 * sections replaces that entry to keep the history short.
 *
 * Before the desktop launcher connects, it has no Router. Preferences
 * needs the Router to open and to render.
 */
export function openPreferences(category: string = DEFAULT_NAV_GROUP_ID): void {
  const current = targetSignal()
  if (current && category !== current.category)
    clearPreferencesTarget()
  const here = address()
  if (!here)
    return
  const alreadyOpen = here.category() !== null
  here.write(category, alreadyOpen)
  if (!alreadyOpen)
    openedByPush = true
}

export function openDevtoolsFromNativeMenu(): void {
  if (address())
    openPreferences('devtools')
  else
    showWarnToast('Open a connected workspace to use developer tools')
}

/** Close Preferences. */
export function closePreferences(): void {
  clearPreferencesTarget()
  const here = address()
  if (!here)
    return
  const pushed = openedByPush
  openedByPush = false
  if (pushed)
    here.back()
  else
    here.clear()
}

export {
  setShowAboutDialog,
  setShowTroubleshootingDialog,
  showAboutDialog,
  showTroubleshootingDialog,
}
