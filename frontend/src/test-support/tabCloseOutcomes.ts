import type { MessageInitShape } from '@bufbuild/protobuf'
import type { CloseTabRequestSchema } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { create } from '@bufbuild/protobuf'
import { CloseTabResponseSchema, TabCloseOutcomeSchema } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { deliverTabCloseOutcome } from '~/lib/tabCloseOutcomes'

/**
 * A mock implementation of `workerTab.closeTab` that answers as a Worker does:
 * it acknowledges the request at once, and then, in a microtask, delivers
 * `outcome` as the `TabCloseFinished` of the request's `closeId`.
 */
export function answerCloseTab(outcome?: MessageInitShape<typeof TabCloseOutcomeSchema>) {
  return async (workerId: string, request: MessageInitShape<typeof CloseTabRequestSchema>) => {
    const closeId = request.closeId ?? ''
    queueMicrotask(() => deliverTabCloseOutcome(workerId, closeId, create(TabCloseOutcomeSchema, outcome)))
    return create(CloseTabResponseSchema)
  }
}

/**
 * A mock implementation of `workerTab.closeTab` that acknowledges the request
 * at once and holds its outcome until the test calls `deliver`, as a Worker
 * does while the close still runs.
 */
export function holdCloseTab() {
  let sent: { workerId: string, closeId: string } | undefined
  return {
    implementation: async (workerId: string, request: MessageInitShape<typeof CloseTabRequestSchema>) => {
      sent = { workerId, closeId: request.closeId ?? '' }
      return create(CloseTabResponseSchema)
    },
    deliver(outcome?: MessageInitShape<typeof TabCloseOutcomeSchema>) {
      if (!sent)
        throw new Error('no CloseTab request was sent')
      deliverTabCloseOutcome(sent.workerId, sent.closeId, create(TabCloseOutcomeSchema, outcome))
    },
  }
}
