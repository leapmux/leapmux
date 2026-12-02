// Serialized arrival-order message queue shared by budgeted Web Workers.
//
// `createWorkerClient` charges its per-request time budget to the request at
// the front of its queue, so a worker must process one request at a time and
// post replies strictly in arrival order. A rejection on one request leaves
// that request without a reply without stalling the requests queued behind it.

export function installSerializedWorkerHandler<TReq extends { type: string }, TRes>(
  expectedType: TReq['type'],
  workerLabel: string,
  answer: (msg: TReq) => Promise<TRes>,
): void {
  let previousReply: Promise<void> = Promise.resolve()

  globalThis.onmessage = (e: MessageEvent<TReq>): Promise<void> | undefined => {
    const msg = e.data
    if (msg?.type !== expectedType)
      return undefined
    const reply = previousReply.then(async () => {
      globalThis.postMessage(await answer(msg))
    })
    previousReply = reply.catch((error: unknown) => {
      console.error(`[${workerLabel}] a render failed before its reply was posted:`, error)
    })
    return reply
  }
}
