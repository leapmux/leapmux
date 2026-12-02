/** The number of rows a collapsed tool result shows before its expand control. */
export const COLLAPSED_RESULT_ROWS = 3

/** Whether text holds more lines than one collapsed surface shows. */
export function hasMoreLinesThan(text: string, threshold: number): boolean {
  let needed = threshold
  let index = 0
  while (needed > 0) {
    const next = text.indexOf('\n', index)
    if (next === -1)
      return false
    needed--
    index = next + 1
  }
  return true
}

/** Count lines without allocating an array of them. */
export function countLines(text: string): number {
  if (text === '')
    return 0
  let lines = 1
  for (let index = text.indexOf('\n'); index !== -1; index = text.indexOf('\n', index + 1))
    lines++
  return text.endsWith('\n')
    ? lines - 1
    : lines
}

/**
 * Default size caps above which light-DOM code surfaces skip syntax
 * highlighting and render plain instead: highlighting a huge body floods the
 * main thread and DOM with token spans. Single-sourced here for light-DOM
 * surfaces (Bash/JSON tool bodies and ANSI output); Pierre Shadow DOM views
 * (`ReadResultView` and `DiffView`) use `@pierre/diffs`'s built-in limits.
 */
export const HIGHLIGHT_LINE_LIMIT = 1000
export const HIGHLIGHT_CHAR_LIMIT = 20000

/** Per-surface overrides for {@link canHighlightBySize}; absent fields use the defaults above. */
export interface HighlightSizeLimits {
  maxChars?: number
  maxLines?: number
}

/**
 * Whether `text` is small enough to syntax-highlight on a light-DOM surface,
 * against the char + line caps (per-surface overridable). Shared by the
 * Bash/JSON tool bodies and the light-DOM ANSI body so their limits never drift.
 */
export function canHighlightBySize(text: string, limits: HighlightSizeLimits = {}): boolean {
  return text.length <= (limits.maxChars ?? HIGHLIGHT_CHAR_LIMIT)
    && !hasMoreLinesThan(text, limits.maxLines ?? HIGHLIGHT_LINE_LIMIT)
}
