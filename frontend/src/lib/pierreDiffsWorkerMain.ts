import { ensureHighlightsWasm } from './highlightsCore'

/**
 * Implementation module for `pierreDiffsWorker.ts`.
 *
 * Loaded dynamically from the thin worker entry (`pierreDiffsWorker.ts`) so
 * `@pierre/diffs`'s dynamically imported `HighlightsHighlighter` chunk imports
 * `@pierre/highlights/core` from this chunk rather than from the worker entry
 * URL (avoiding WebKit Bug #324459 double evaluation).
 *
 * `vite.config.ts` aliases bare `@pierre/highlights` to `@pierre/highlights/core`
 * so this worker does not embed the 530 KB base64 WASM copy or upstream themes.
 */
export async function initPierreDiffsWorker(): Promise<void> {
  const ready = await ensureHighlightsWasm()
  if (!ready)
    throw new Error('Failed to initialize @pierre/highlights WebAssembly in diffs worker')
  await import('@pierre/diffs/worker/worker.js')
}
