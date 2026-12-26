import type { Component } from 'solid-js'
import type { PreferencesDialog } from '~/components/settings/PreferencesDialog'
import type { MemoryStore } from '~/stores/memory.store'
import { createEffect, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { closeMemory, closeQuestion, memoryTarget, questionTarget } from '~/components/memory/memoryShell'
import { useAuth } from '~/context/AuthContext'
import { formatErrorMessage } from '~/lib/errors'
import { registerTestResetHook } from '~/lib/testResetHooks'
import { memory } from '~/stores/memory.store'
import { closePreferences, openPreferences, showPreferencesDialog } from './UserMenuState'

/** A dialog whose module loads with its first opening. */
function createLazyDialog<T>(defaultLoader: () => Promise<T>) {
  const [loaded, setLoaded] = createSignal<T>()
  let loader = defaultLoader
  let pending: Promise<T> | undefined
  let epoch = 0
  return {
    loaded,
    load: (): Promise<T> => {
      const existing = untrack(loaded)
      if (existing)
        return Promise.resolve(existing)
      if (pending)
        return pending
      const started = epoch
      const load = loader()
        .then((component) => {
          if (started === epoch)
            setLoaded(() => component)
          return component
        })
        .finally(() => {
          if (pending === load)
            pending = undefined
        })
      pending = load
      return load
    },
    reset: (next = defaultLoader) => {
      epoch++
      loader = next
      pending = undefined
      setLoaded(undefined)
    },
  }
}

/** Load the module of a dialog while the dialog is asked for. A failure closes it with a message. */
function useLazyDialog(dialog: Pick<ReturnType<typeof createLazyDialog>, 'loaded' | 'load'>, isAsked: () => boolean, name: string, close: () => void): void {
  createEffect(() => {
    if (!isAsked() || dialog.loaded())
      return
    let cancelled = false
    onCleanup(() => {
      cancelled = true
    })
    dialog.load().catch((err: unknown) => {
      if (cancelled)
        return
      showWarnToast(`Failed to open ${name}: ${formatErrorMessage(err) || 'Unknown error'}`)
      close()
    })
  })
}

const preferencesDialog = createLazyDialog(async () => (await import('~/components/settings/PreferencesDialog')).PreferencesDialog)
const memoryDialog = createLazyDialog(async () => (await import('~/components/memory/MemoryDialog')).MemoryDialog)
const questionDialog = createLazyDialog(async () => (await import('~/components/memory/MemoryQuestionDialog')).MemoryQuestionDialog)

/** Visible for testing. */
export function _resetPreferencesDialogLoaderForTest(loader?: () => Promise<{ PreferencesDialog: typeof PreferencesDialog }>): void {
  preferencesDialog.reset(loader && (async () => (await loader()).PreferencesDialog))
}

registerTestResetHook(() => {
  preferencesDialog.reset()
  memoryDialog.reset()
  questionDialog.reset()
})

/** The memory view and the dialog of a question, for one account. Both close with the account and with the shell. */
const MemoryHost: Component<{ store: MemoryStore }> = (props) => {
  onCleanup(closeMemory)
  onCleanup(closeQuestion)
  return (
    <>
      <Show when={memoryTarget()}>
        {target => (
          <Show keyed when={memoryDialog.loaded()}>
            {DialogComponent => <DialogComponent store={props.store} target={target()} onClose={closeMemory} />}
          </Show>
        )}
      </Show>
      {/* Keyed, because the dialog of another question must not keep what the user wrote for this one. */}
      <Show keyed when={questionTarget()}>
        {target => (
          <Show keyed when={questionDialog.loaded()}>
            {DialogComponent => <DialogComponent store={props.store} target={target} onClose={closeQuestion} />}
          </Show>
        )}
      </Show>
    </>
  )
}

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

  const hasAccount = () => Boolean(auth.isAuthenticated() && auth.workerTrustScope())
  useLazyDialog(preferencesDialog, () => hasAccount() && Boolean(showPreferencesDialog()), 'Preferences', closePreferences)
  useLazyDialog(memoryDialog, () => hasAccount() && Boolean(memory() && memoryTarget()), 'the memory', closeMemory)
  useLazyDialog(questionDialog, () => hasAccount() && Boolean(memory() && questionTarget()), 'the question', closeQuestion)

  return (
    <Show keyed when={auth.isAuthenticated() && auth.workerTrustScope()}>
      <Show when={showPreferencesDialog()}>
        {category => (
          <Show keyed when={preferencesDialog.loaded()}>
            {DialogComponent => (
              <DialogComponent category={category()} onCategory={openPreferences} onClose={closePreferences} />
            )}
          </Show>
        )}
      </Show>
      <Show keyed when={memory()}>
        {store => <MemoryHost store={store} />}
      </Show>
    </Show>
  )
}
