import { bootstrapModuleWorker } from './workerBootstrap'

/**
 * Thin module-worker entry for `@pierre/diffs`'s `WorkerPoolManager`.
 *
 * Buffers incoming pool messages until `pierreDiffsWorkerMain.ts` initializes
 * the shared `@pierre/highlights` WASM asset and registers Pierre's worker
 * handlers, then replays queued messages in arrival order. Keeping this entry
 * free of exports avoids WebKit Bug #324459 (double evaluation when a child
 * chunk imports back from the worker entry URL).
 */
function postInitFailure(event: MessageEvent, error: unknown): void {
  const data: unknown = event.data
  if (typeof data !== 'object' || data === null)
    return
  const id = (data as { id?: unknown }).id
  if (typeof id === 'string') {
    globalThis.postMessage({
      type: 'error',
      id,
      error: error instanceof Error
        ? error.message
        : String(error),
    })
  }
}

void bootstrapModuleWorker(
  async () => {
    const { initPierreDiffsWorker } = await import('./pierreDiffsWorkerMain')
    await initPierreDiffsWorker()
  },
  { onLoadFailure: postInitFailure },
)
