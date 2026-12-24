import type { Component } from 'solid-js'
import type { LocalBusyWork, QuitConfirmEvent } from '~/api/platformBridge'
import type { LocalStopPromptIntent } from '~/lib/localStopConfirm'
import { createSignal, onCleanup, onMount, Show, untrack } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { createModalCover } from '~/components/common/modalCover'
import { LocalStopConfirmDialog } from '~/components/desktop/LocalStopConfirmDialog'
import { setLocalStopPrompter } from '~/lib/localStopConfirm'
import { createLogger } from '~/lib/logger'

const log = createLogger('LocalStopConfirmHost')

type ActivePrompt
  = | { intent: 'quit', promptId: number, busyWork: LocalBusyWork }
    | { intent: LocalStopPromptIntent, busyWork: LocalBusyWork, resolve: (confirmed: boolean) => void }

/**
 * App-root host for local-Worker and Solo-mode busy-work confirmation prompts
 * (quit, switch-mode, and stop-worker). `LogOutDialogHost` shows the work that a
 * sign-out stops, because that dialog also asks about the data of the account.
 *
 * Mounts once outside the router and desktop state switch so quit events from
 * Rust are always acknowledged while the webview is alive, and owns modal
 * stacking above any already-open dialog.
 */
export const LocalStopConfirmHost: Component = () => {
  const [activePrompt, setActivePrompt] = createSignal<ActivePrompt | null>(null)

  const modalCover = createModalCover()
  let disposed = false
  let unlisten: (() => void) | null = null

  const settle = (current: ActivePrompt, confirmed: boolean) => {
    if (untrack(activePrompt) !== current)
      return
    setActivePrompt(null)
    modalCover.uncover()
    if (current.intent === 'quit')
      void platformBridge.resolveQuitConfirmation(current.promptId, confirmed)
    else
      current.resolve(confirmed)
  }

  const handleQuitEvent = async (event: QuitConfirmEvent) => {
    // Do not acknowledge after disposal: leaving Rust in `AwaitingAck` lets its
    // native fallback dialog open instead of silently cancelling the quit.
    if (disposed)
      return
    const claimed = await platformBridge.ackQuitConfirmation(event.promptId)
    if (disposed) {
      if (claimed)
        void platformBridge.resolveQuitConfirmation(event.promptId, false)
      return
    }
    if (!claimed)
      return
    const existing = untrack(activePrompt)
    modalCover.cover()
    setActivePrompt({
      intent: 'quit',
      promptId: event.promptId,
      busyWork: event.busyWork,
    })
    if (existing && existing.intent !== 'quit')
      existing.resolve(false)
  }

  const teardown = () => {
    if (disposed)
      return
    disposed = true
    if (typeof window !== 'undefined')
      window.removeEventListener('pagehide', teardown)
    const stop = unlisten
    unlisten = null
    stop?.()
    setLocalStopPrompter(null)
    const current = untrack(activePrompt)
    if (current)
      settle(current, false)
  }

  onMount(() => {
    window.addEventListener('pagehide', teardown)
    setLocalStopPrompter((intent, busyWork) => {
      if (disposed || untrack(activePrompt)?.intent === 'quit')
        return Promise.resolve(false)
      return new Promise<boolean>((resolve) => {
        const existing = untrack(activePrompt)
        modalCover.cover()
        setActivePrompt({
          intent,
          busyWork,
          resolve,
        })
        if (existing && existing.intent !== 'quit')
          existing.resolve(false)
      })
    })
    platformBridge.onQuitConfirmation((event) => {
      void handleQuitEvent(event)
    })
      .then((stop) => {
        if (disposed) {
          stop()
          return
        }
        unlisten = stop
      })
      .catch((err: unknown) => {
        log.warn('failed to subscribe to app:confirm-quit', err)
      })
    onCleanup(teardown)
  })

  return (
    <Show keyed when={activePrompt()}>
      {current => (
        <LocalStopConfirmDialog
          intent={current.intent}
          busyWork={current.busyWork}
          onConfirm={() => settle(current, true)}
          onCancel={() => settle(current, false)}
        />
      )}
    </Show>
  )
}
