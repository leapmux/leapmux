import type { Component } from 'solid-js'
import type { PreferencesDialog } from '~/components/settings/PreferencesDialog'
import type { MemoryStore } from '~/stores/memory.store'
import { createEffect, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { Portal } from 'solid-js/web'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { showWarnToast } from '~/components/common/Toast'
import { closeMemory, closeNoticeReview, closeQuestion, memoryShell, memoryTarget, noticeTarget, questionTarget } from '~/components/memory/memoryShell'
import { useAuth } from '~/context/AuthContext'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import { formatErrorMessage } from '~/lib/errors'
import { registerTestResetHook } from '~/lib/testResetHooks'
import { memory } from '~/stores/memory.store'
import { preferencesCommandTerminals, preferencesHost } from './PreferencesTab'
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
const noticeReviewDialog = createLazyDialog(async () => (await import('~/components/memory/MemoryNoticeReviewDialog')).MemoryNoticeReviewDialog)

/** Visible for testing. */
export function _resetPreferencesDialogLoaderForTest(loader?: () => Promise<{ PreferencesDialog: typeof PreferencesDialog }>): void {
  preferencesDialog.reset(loader && (async () => (await loader()).PreferencesDialog))
}

registerTestResetHook(() => {
  preferencesDialog.reset()
  memoryDialog.reset()
  questionDialog.reset()
  noticeReviewDialog.reset()
})

/** The memory view, question dialog, and notice review dialog for one account. All close with the account and shell. */
const MemoryHost: Component<{ store: MemoryStore }> = (props) => {
  onCleanup(closeMemory)
  onCleanup(closeQuestion)
  onCleanup(closeNoticeReview)
  return (
    <ContextSelectionComposer.Provider value={source => memoryShell()?.resolveSelectionDestination?.(source)}>
      <Show when={memoryTarget()}>
        {target => (
          <Show keyed when={memoryDialog.loaded()}>
            {DialogComponent => <DialogComponent store={props.store} target={target()} onClose={closeMemory} />}
          </Show>
        )}
      </Show>
      {/* Keyed, because the dialog of another question must not keep state from this one. */}
      <Show keyed when={questionTarget()}>
        {target => (
          <Show keyed when={questionDialog.loaded()}>
            {DialogComponent => <DialogComponent store={props.store} target={target} onClose={closeQuestion} />}
          </Show>
        )}
      </Show>
      {/* Keyed, so switching notices resets loaded versions and pagination state. */}
      <Show keyed when={noticeTarget()}>
        {target => (
          <Show keyed when={noticeReviewDialog.loaded()}>
            {DialogComponent => <DialogComponent store={props.store} target={target} onClose={closeNoticeReview} />}
          </Show>
        )}
      </Show>
    </ContextSelectionComposer.Provider>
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
  useLazyDialog(noticeReviewDialog, () => hasAccount() && Boolean(memory() && noticeTarget()), 'the review', closeNoticeReview)

  return (
    <Show keyed when={auth.isAuthenticated() && auth.workerTrustScope()}>
      <Show when={showPreferencesDialog()}>
        {category => (
          <Show keyed when={preferencesDialog.loaded()}>
            {DialogComponent => (
              <Show when={preferencesHost()} keyed fallback={<DialogComponent category={category()} onCategory={openPreferences} onClose={closePreferences} />}>
                {host => (
                  <Portal mount={host} ref={el => el.style.display = 'contents'}>
                    <CommandTerminalContext.Provider value={preferencesCommandTerminals()}>
                      <DialogComponent inTab category={category()} onCategory={openPreferences} onClose={closePreferences} />
                    </CommandTerminalContext.Provider>
                  </Portal>
                )}
              </Show>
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
