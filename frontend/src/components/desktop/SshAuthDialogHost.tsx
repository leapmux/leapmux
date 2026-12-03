import type { Component } from 'solid-js'
import type { SshAuthPromptClosedEvent, SshAuthPromptEvent, SshCredentialPersistence } from '~/api/platformBridge'
import { createSignal, onCleanup, onMount, Show, untrack } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { createModalCover } from '~/components/common/modalCover'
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
  let unlistenPrompt: (() => void) | null = null
  let unlistenClosed: (() => void) | null = null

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
    }).catch((err) => {
      log.warn('failed to cancel SSH auth prompt', err)
    })
  }

  const teardown = () => {
    if (disposed)
      return
    disposed = true
    if (typeof window !== 'undefined')
      window.removeEventListener('pagehide', teardown)
    const stopPrompt = unlistenPrompt
    const stopClosed = unlistenClosed
    unlistenPrompt = null
    unlistenClosed = null
    stopPrompt?.()
    stopClosed?.()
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
    window.addEventListener('pagehide', teardown)
    platformBridge.onSshAuthPrompt(handlePromptEvent)
      .then((stop) => {
        if (disposed) {
          stop()
          return
        }
        unlistenPrompt = stop
      })
      .catch((err) => {
        log.warn('failed to subscribe to ssh-auth:prompt', err)
      })
    platformBridge.onSshAuthPromptClosed(handlePromptClosed)
      .then((stop) => {
        if (disposed) {
          stop()
          return
        }
        unlistenClosed = stop
      })
      .catch((err) => {
        log.warn('failed to subscribe to ssh-auth:prompt-closed', err)
      })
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
