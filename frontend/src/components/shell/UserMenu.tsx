import type { Component } from 'solid-js'
import type { PreferencesDialog } from '~/components/settings/PreferencesDialog'
import { createEffect, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { useAuth } from '~/context/AuthContext'
import { formatErrorMessage } from '~/lib/errors'
import { registerTestResetHook } from '~/lib/testResetHooks'
import { closePreferences, openPreferences, showPreferencesDialog } from './UserMenuState'

type PreferencesDialogComponent = typeof PreferencesDialog
type PreferencesDialogLoader = () => Promise<{ PreferencesDialog: PreferencesDialogComponent }>

const defaultPreferencesDialogLoader: PreferencesDialogLoader = () =>
  import('~/components/settings/PreferencesDialog')

let preferencesDialogLoader: PreferencesDialogLoader = defaultPreferencesDialogLoader
const [loadedPreferencesDialog, setLoadedPreferencesDialog] = createSignal<PreferencesDialogComponent>()
let preferencesDialogLoad: Promise<PreferencesDialogComponent> | undefined
let loadEpoch = 0

function loadPreferencesDialog(): Promise<PreferencesDialogComponent> {
  const existing = untrack(loadedPreferencesDialog)
  if (existing)
    return Promise.resolve(existing)
  if (preferencesDialogLoad)
    return preferencesDialogLoad
  const epoch = loadEpoch
  const pending = preferencesDialogLoader()
    .then((mod) => {
      if (epoch === loadEpoch)
        setLoadedPreferencesDialog(() => mod.PreferencesDialog)
      return mod.PreferencesDialog
    })
    .finally(() => {
      if (preferencesDialogLoad === pending)
        preferencesDialogLoad = undefined
    })
  preferencesDialogLoad = pending
  return pending
}

/** Visible for testing. */
export function _resetPreferencesDialogLoaderForTest(loader?: PreferencesDialogLoader): void {
  loadEpoch++
  preferencesDialogLoader = loader ?? defaultPreferencesDialogLoader
  preferencesDialogLoad = undefined
  setLoadedPreferencesDialog(undefined)
}

registerTestResetHook(() => _resetPreferencesDialogLoaderForTest())

/**
 * Renders dialogs triggered from the menu. Mount once in a stable parent so
 * open dialogs survive menu instance recreation (e.g. after a sidebar
 * re-render triggered by `auth.refreshUser()`).
 *
 * IT NEEDS AN IDENTITY, and the guard is here rather than at each caller. The
 * dialog edits one account's preferences: the device tier is stored under that
 * account, so with none set every browser-only row throws on its first write and
 * the key-pin section throws at render. This is the ONE mount of the dialog, so
 * one guard here covers every way it opens -- including the macOS Apple-menu
 * item, which `app.tsx` registers for the whole desktop session and which is
 * therefore live on `/login` and `/setup`. The in-shell callers already sit
 * inside `AuthGuard`, so the guard changes nothing for them.
 *
 * `PreferencesDialog` is loaded on demand so its settings panels, diff viewer,
 * and syntax-highlight dependencies stay out of the root `entry-client` bundle
 * used by auth ceremony routes and initial boot.
 */
export const UserMenuDialogs: Component = () => {
  const auth = useAuth()

  createEffect(() => {
    if (!auth.isAuthenticated() || !auth.workerTrustScope() || !showPreferencesDialog())
      return
    if (loadedPreferencesDialog())
      return
    let cancelled = false
    onCleanup(() => {
      cancelled = true
    })
    void loadPreferencesDialog().catch((err: unknown) => {
      if (cancelled)
        return
      showWarnToast(`Failed to open Preferences: ${formatErrorMessage(err) || 'Unknown error'}`)
      closePreferences()
    })
  })

  return (
    <Show keyed when={auth.isAuthenticated() && auth.workerTrustScope()}>
      <Show when={showPreferencesDialog()}>
        {category => (
          <Show keyed when={loadedPreferencesDialog()}>
            {DialogComponent => (
              <DialogComponent category={category()} onCategory={openPreferences} onClose={closePreferences} />
            )}
          </Show>
        )}
      </Show>
    </Show>
  )
}
