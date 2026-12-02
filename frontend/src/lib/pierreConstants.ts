/**
 * Lightweight `@pierre/diffs` constants and helpers with zero runtime imports
 * from `@pierre/diffs`, keeping the main `(app)` bundle free of Pierre until a
 * diff or Read view dynamically imports `pierreSurface.ts`.
 */

/** Custom element tag name registered by `@pierre/diffs` (`DIFFS_TAG_NAME`). */
export const PIERRE_DIFFS_TAG_NAME = 'diffs-container'

/** Whether Web Workers exist so `@pierre/diffs`'s worker pool can run. */
export function canUsePierreWorkerPool(): boolean {
  return typeof Worker !== 'undefined'
}

/**
 * Strip embedded CR and LF characters from a single logical line before handing
 * it to `@pierre/diffs`, keeping rendered row counts strictly aligned with
 * LeapMux's line arrays.
 */
export function sanitizePierreLine(line: string): string {
  return line.replace(/[\r\n]/g, '')
}
