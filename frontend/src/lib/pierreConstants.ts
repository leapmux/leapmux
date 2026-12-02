/**
 * Lightweight `@pierre/diffs` constants and helpers with zero runtime imports
 * from `@pierre/diffs`, keeping the main `(app)` bundle free of Pierre until a
 * diff or Read view dynamically imports `pierreSurface.ts`.
 */

/** Custom element tag name registered by `@pierre/diffs` (`DIFFS_TAG_NAME`). */
export const PIERRE_DIFFS_TAG_NAME = 'diffs-container'

/** Shared tab width for Pierre Shadow DOM hosts and plain fallback views. */
export const PIERRE_TAB_SIZE = 2

/**
 * Shared maximum rendered line length before Pierre's `LineCuts` truncates a
 * line and appends its inline `[data-expand-line]` button. Plain fallbacks cut
 * at the same length so wrapped height never drifts when upgrading to Pierre.
 */
export const PIERRE_TOKENIZE_MAX_LINE_LENGTH = 1000

/**
 * Shared maximum unmodified-line gap auto-expanded as context lines instead of
 * a hunk separator when full original-file context is available.
 */
export const PIERRE_COLLAPSED_CONTEXT_THRESHOLD = 1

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

/**
 * Truncate a single sanitized line at `limit` code units without splitting a
 * UTF-16 surrogate pair, matching `@pierre/diffs`'s `cutLineLength` helper and
 * its `FileRenderer`/`DiffHunksRenderer` rule that non-positive or `NaN` limits
 * disable cutting.
 */
export function cutPierrePlainLine(
  line: string,
  limit: number = PIERRE_TOKENIZE_MAX_LINE_LENGTH,
): { text: string, cut: boolean } {
  if (!(limit > 0) || line.length <= limit)
    return { text: line, cut: false }
  const last = line.charCodeAt(limit - 1)
  const cutAt = last >= 0xD800 && last <= 0xDBFF
    ? limit - 1
    : limit
  return {
    text: line.slice(0, cutAt),
    cut: true,
  }
}

/**
 * Format a single sanitized plain fallback line (without trailing LF) using
 * `@pierre/diffs` `LineCuts`-compatible raw-length cutting and optional ANSI
 * prefix stripping.
 */
export function formatPierrePlainLine(
  rawLine: string,
  limit: number = PIERRE_TOKENIZE_MAX_LINE_LENGTH,
  stripPrefix?: (text: string, maxLength: number) => string,
): { text: string, cut: boolean } {
  const cutResult = cutPierrePlainLine(rawLine, limit)
  if (stripPrefix === undefined)
    return cutResult
  return {
    text: cutResult.cut
      ? stripPrefix(rawLine, cutResult.text.length)
      : stripPrefix(rawLine, Number.POSITIVE_INFINITY),
    cut: cutResult.cut,
  }
}
