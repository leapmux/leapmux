import type { Accessor } from 'solid-js'
import type { ArtifactOrigin } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createEffect, onCleanup } from 'solid-js'

/** Shows a message of a chat. Answers false when the message is not available. */
export type RevealMessage = (workerId: string, agentId: string, messageSeq: bigint, messageId: string, signal: AbortSignal) => Promise<boolean>

/**
 * The "Back to Message" action of an artifact viewer.
 *
 * The search for a message can load history, so it can take a while. A second click
 * starts it again, and a change of `subject` stops it, such as a switch to another
 * artifact.
 */
export function createBackToMessage(options: {
  workerId: Accessor<string>
  origin: Accessor<ArtifactOrigin | undefined>
  reveal: Accessor<RevealMessage | undefined>
  subject: Accessor<unknown>
  onUnavailable: () => void
}): () => Promise<void> {
  let current: AbortController | undefined
  createEffect(() => {
    void options.subject()
    onCleanup(() => current?.abort())
  })

  return async () => {
    const reveal = options.reveal()
    if (!reveal)
      return
    current?.abort()
    const controller = new AbortController()
    current = controller
    const origin = options.origin()
    try {
      if (origin?.agentId && await reveal(options.workerId(), origin.agentId, origin.messageSeq, origin.messageId, controller.signal))
        return
    }
    catch {
      // A failed history request leaves the viewer selected.
    }
    finally {
      if (current === controller)
        current = undefined
    }
    if (!controller.signal.aborted)
      options.onUnavailable()
  }
}
