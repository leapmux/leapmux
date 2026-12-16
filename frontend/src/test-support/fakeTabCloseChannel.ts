import type { DescMethod, MessageInitShape } from '@bufbuild/protobuf'
import type { WorkerPrivateEvent } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { create } from '@bufbuild/protobuf'
import { TabCloseFinishedSchema, WorkerPrivateEventSchema, WorkerStateUpdateSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { CloseTabRequestSchema, CloseTabResponseSchema, TabCloseOutcomeSchema, WorkerTabService } from '~/generated/proto/leapmux/v1/worker_tab_pb'

type CallWorker = (workerId: string, method: DescMethod, request: unknown) => Promise<unknown>

/**
 * A fake of the test channel for an E2E helper that closes a tab.
 *
 * It answers each Worker call with `callWorker`. It answers CloseTab as a
 * Worker does: it acknowledges the request, and then streams the answer of
 * `callWorker` as the outcome of a TabCloseFinished with the request's
 * close_id on every open WatchWorkerPrivateEvents stream. A test therefore
 * states the outcome of a close as the answer of `callWorker`.
 */
export function fakeTabCloseChannel(callWorker: CallWorker) {
  const listeners = new Set<(event: WorkerPrivateEvent) => void>()
  return {
    callWorker: async (workerId: string, method: DescMethod, request: unknown) => {
      const answer = await callWorker(workerId, method, request)
      if (method !== WorkerTabService.method.closeTab)
        return answer
      const closing = create(CloseTabRequestSchema, request as MessageInitShape<typeof CloseTabRequestSchema>)
      const finished = create(TabCloseFinishedSchema, {
        closeId: closing.closeId,
        outcome: create(TabCloseOutcomeSchema, answer as MessageInitShape<typeof TabCloseOutcomeSchema>),
      })
      if (closing.tab)
        finished.tab = closing.tab
      const event = create(WorkerPrivateEventSchema, {
        payload: {
          case: 'stateUpdate',
          value: create(WorkerStateUpdateSchema, {
            update: { case: 'tabCloseFinished', value: finished },
          }),
        },
      })
      queueMicrotask(() => {
        for (const listener of [...listeners])
          listener(event)
      })
      return create(CloseTabResponseSchema)
    },
    getOrOpenChannel: async (workerId: string) => `channel-${workerId}`,
    stream: () => {
      let listener: ((event: WorkerPrivateEvent) => void) | undefined
      return {
        requestId: 0,
        onMessage: (cb: (event: WorkerPrivateEvent) => void) => {
          listener = cb
          listeners.add(cb)
        },
        onEnd: () => {},
        onError: () => {},
        send: () => {},
        cancel: () => {
          if (listener)
            listeners.delete(listener)
        },
      }
    },
  }
}
