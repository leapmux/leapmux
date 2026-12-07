/**
 * Shared bootstrap for module Web Workers that dynamically import chunks.
 *
 * Buffers incoming `message` events (both `data` and transferred
 * `MessagePort`s) until `load()` resolves, then replays them in arrival order.
 *
 * Why a thin entry + dynamic import is required: under WebKit Bug #324459
 * (Safari / macOS WKWebView), if any dynamically imported chunk inside a
 * module worker statically imports back from the worker's entry URL, WebKit
 * fails to reuse the entry module from the worker's module map and evaluates
 * the entry script a second time with fresh module state (splitting singletons
 * such as `@pierre/highlights`'s initialized WASM module or Pele's runtime).
 * Keeping each affected worker entry to a thin call to
 * `bootstrapModuleWorker(() => import('./…Main'))` guarantees the entry chunk
 * exports nothing and is never imported by any child chunk.
 */

export interface BootstrapModuleWorkerOptions {
  /**
   * Event target receiving worker `message` events. Defaults to `globalThis`.
   * Overridden in unit tests to isolate buffering and replay from test globals.
   */
  target?: EventTarget
  /**
   * Optional failure handler invoked for every buffered message and every
   * subsequent message when `load()` throws or rejects. When omitted, the
   * failure is rethrown asynchronously so the worker raises an uncaught error
   * event and notifies the parent's `worker.onerror` handler immediately
   * instead of waiting for a client watchdog timeout.
   */
  onLoadFailure?: (event: MessageEvent, error: unknown) => void
  /**
   * Optional hook for surfacing an uncaught failure when `onLoadFailure` is
   * omitted. Defaults to rethrowing in a macrotask (`setTimeout(..., 0)`).
   */
  reportUncaughtError?: (error: unknown) => void
}

interface BufferedMessage {
  data: unknown
  ports: MessagePort[]
  event: MessageEvent
}

function defaultReportUncaughtError(error: unknown): void {
  setTimeout(() => {
    throw error
  }, 0)
}

export function bootstrapModuleWorker(
  load: () => Promise<unknown>,
  options?: BootstrapModuleWorkerOptions,
): Promise<boolean> {
  const target = options?.target ?? globalThis
  const onLoadFailure = options?.onLoadFailure
  const reportUncaughtError = options?.reportUncaughtError ?? defaultReportUncaughtError

  const queued: BufferedMessage[] = []

  function bufferMessage(rawEvent: Event): void {
    const event = rawEvent as MessageEvent
    // Prevent a listener registered midway through `load()` from observing a
    // live message ahead of earlier buffered messages.
    event.stopImmediatePropagation()
    queued.push({
      data: event.data,
      ports: event.ports
        ? Array.from(event.ports)
        : [],
      event,
    })
  }

  target.addEventListener('message', bufferMessage)

  let loadPromise: Promise<unknown>
  try {
    loadPromise = Promise.resolve(load())
  }
  catch (error: unknown) {
    loadPromise = Promise.reject(error)
  }

  return loadPromise.then(
    () => {
      target.removeEventListener('message', bufferMessage)
      for (const { data, ports } of queued.splice(0)) {
        // Construct a fresh MessageEvent preserving transferred MessagePorts
        // (for example, `artifactHtmlWorker`'s initial connect port).
        target.dispatchEvent(new MessageEvent('message', {
          data,
          ports,
        }))
      }
      return true
    },
    (error: unknown) => {
      target.removeEventListener('message', bufferMessage)
      const buffered = queued.splice(0)
      if (onLoadFailure !== undefined) {
        target.addEventListener('message', (rawEvent: Event) => {
          onLoadFailure(rawEvent as MessageEvent, error)
        })
        for (const { event } of buffered)
          onLoadFailure(event, error)
      }
      else {
        reportUncaughtError(error)
      }
      return false
    },
  )
}
