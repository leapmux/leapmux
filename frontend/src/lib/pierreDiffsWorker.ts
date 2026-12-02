import { ensureHighlightsWasm } from './highlightsCore'

/**
 * Worker entry for `@pierre/diffs`'s `WorkerPoolManager`.
 *
 * `vite.config.ts` aliases bare `@pierre/highlights` to `@pierre/highlights/core`
 * so this worker does not embed the 530 KB base64 WASM copy or upstream themes.
 * Buffer incoming pool messages while `ensureHighlightsWasm()` fetches and
 * stream-compiles the shared `.wasm` asset, then register Pierre's handlers and
 * replay queued messages in arrival order.
 */

const queued: unknown[] = []

function postInitFailure(data: unknown, message: string): void {
  if (typeof data !== 'object' || data === null)
    return
  const id = (data as { id?: unknown }).id
  if (typeof id === 'string') {
    self.postMessage({
      type: 'error',
      id,
      error: message,
    })
  }
}

function bufferMessage(event: MessageEvent): void {
  queued.push(event.data)
}

self.addEventListener('message', bufferMessage)

void ensureHighlightsWasm().then(
  async (ready) => {
    if (!ready) {
      self.removeEventListener('message', bufferMessage)
      const failMessage = 'Failed to initialize @pierre/highlights WebAssembly in diffs worker'
      self.addEventListener('message', (event: MessageEvent) => {
        postInitFailure(event.data, failMessage)
      })
      for (const data of queued.splice(0))
        postInitFailure(data, failMessage)
      return
    }
    await import('@pierre/diffs/worker/worker.js')
    self.removeEventListener('message', bufferMessage)
    for (const data of queued.splice(0))
      self.dispatchEvent(new MessageEvent('message', { data }))
  },
  (error: unknown) => {
    self.removeEventListener('message', bufferMessage)
    const failMessage = error instanceof Error
      ? error.message
      : String(error)
    self.addEventListener('message', (event: MessageEvent) => {
      postInitFailure(event.data, failMessage)
    })
    for (const data of queued.splice(0))
      postInitFailure(data, failMessage)
  },
)
