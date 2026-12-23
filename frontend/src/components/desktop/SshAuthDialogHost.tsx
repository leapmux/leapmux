import type { Component } from 'solid-js'
import type { SshAuthPromptClosedEvent, SshAuthPromptEvent, SshCredentialPersistence } from '~/api/platformBridge'
import { createSignal, onCleanup, onMount, Show, untrack } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { createModalCover } from '~/components/common/modalCover'
import {
  TAURI_EVENT_SSH_AUTH_PROMPT,
  TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED,
} from '~/generated/contracts/desktop'
import { createLogger } from '~/lib/logger'
import { SshAuthDialog } from './SshAuthDialog'

const log = createLogger('SshAuthDialogHost')

/**
 * App-root host for local Desktop interactive SSH authentication prompts.
 *
 * Mounts beside `LocalStopConfirmHost` so SSH prompts stack cleanly above open
 * dialogs (such as `SshHostDialog`) via `createModalCover()`, queue overlapping
 * prompts FIFO, dismiss immediately on `ssh-auth:prompt-closed`, and cancel
 * active prompts cleanly on `pagehide`/unmount.
 */
export const SshAuthDialogHost: Component = () => {
  const [queue, setQueue] = createSignal<SshAuthPromptEvent[]>([])
  const [submittingPromptId, setSubmittingPromptId] = createSignal<string | null>(null)

  const modalCover = createModalCover()
  let disposed = false
  const unlisteners: Array<() => void> = []

  const activePrompt = () => queue()[0] ?? null

  const syncModalCover = (nextQueue: readonly SshAuthPromptEvent[]) => {
    if (nextQueue.length > 0)
      modalCover.cover()
    else
      modalCover.uncover()
  }

  const removePrompt = (promptId: string) => {
    let nextQueue: SshAuthPromptEvent[] = []
    setQueue((prev) => {
      nextQueue = prev.filter(p => p.promptId !== promptId)
      return nextQueue
    })
    if (untrack(submittingPromptId) === promptId)
      setSubmittingPromptId(null)
    syncModalCover(nextQueue)
  }

  const handlePromptEvent = (event: SshAuthPromptEvent) => {
    if (disposed) {
      void platformBridge.respondSshAuthPrompt({ promptId: event.promptId, cancelled: true }).catch(() => {})
      return
    }
    // Call cover() BEFORE rendering SshAuthDialog so only underlying dialogs are marked inert.
    modalCover.cover()
    setQueue((prev) => {
      const idx = prev.findIndex(p => p.promptId === event.promptId)
      return idx >= 0
        ? prev.map((p, i) => (i === idx
            ? event
            : p))
        : [...prev, event]
    })
  }

  const handlePromptClosed = (event: SshAuthPromptClosedEvent) => {
    removePrompt(event.promptId)
  }

  const handleSubmit = async (
    prompt: SshAuthPromptEvent,
    secret: string,
    persistence: SshCredentialPersistence,
  ) => {
    if (disposed || untrack(submittingPromptId) === prompt.promptId)
      return
    setSubmittingPromptId(prompt.promptId)
    try {
      await platformBridge.respondSshAuthPrompt({
        promptId: prompt.promptId,
        cancelled: false,
        secret,
        persistence,
      })
    }
    catch (err) {
      log.warn('failed to submit SSH auth response', err)
    }
    finally {
      removePrompt(prompt.promptId)
    }
  }

  const handleCancel = (prompt: SshAuthPromptEvent) => {
    removePrompt(prompt.promptId)
    void platformBridge.respondSshAuthPrompt({
      promptId: prompt.promptId,
      cancelled: true,
    }).catch((err: unknown) => {
      log.warn('failed to cancel SSH auth prompt', err)
    })
  }

  const teardown = () => {
    if (disposed)
      return
    disposed = true
    if (typeof window !== 'undefined')
      window.removeEventListener('pagehide', teardown)
    for (const stop of unlisteners.splice(0))
      stop()
    const remaining = untrack(queue)
    setQueue([])
    setSubmittingPromptId(null)
    modalCover.uncover()
    for (const prompt of remaining) {
      void platformBridge.respondSshAuthPrompt({
        promptId: prompt.promptId,
        cancelled: true,
      }).catch(() => {})
    }
  }

  onMount(() => {
    const subscribe = (pending: Promise<() => void>, label: string) => {
      pending
        .then((stop) => {
          if (disposed) {
            stop()
            return
          }
          unlisteners.push(stop)
        })
        .catch((err: unknown) => {
          log.warn(`failed to subscribe to ${label}`, err)
        })
    }

    window.addEventListener('pagehide', teardown)
    subscribe(platformBridge.onSshAuthPrompt(handlePromptEvent), TAURI_EVENT_SSH_AUTH_PROMPT)
    subscribe(platformBridge.onSshAuthPromptClosed(handlePromptClosed), TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED)
    onCleanup(teardown)
  })

  return (
    <Show keyed when={activePrompt()}>
      {current => (
        <SshAuthDialog
          prompt={current}
          busy={submittingPromptId() === current.promptId}
          onSubmit={(secret, persistence) => handleSubmit(current, secret, persistence)}
          onCancel={() => handleCancel(current)}
        />
      )}
    </Show>
  )
}
