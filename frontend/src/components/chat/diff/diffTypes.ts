/** A hunk from the structuredPatch format in tool_use_result. */
export interface StructuredPatchHunk {
  oldStart: number
  oldLines: number
  newStart: number
  newLines: number
  lines: string[]
}

/**
 * What to diff: two texts, or the hunks of a patch that a tool already computed.
 *
 * `drawnLineLimit` is the most diff lines that the view of the diff draws, and
 * DIFF_DRAWN_LINE_LIMIT when absent. It carries the limit to DiffView, which
 * draws those lines only while keeping `hunks` uncut for stats and Copy text.
 *
 * `maxLineEdits` is the most line edits (removals plus additions) that the diff
 * of two texts looks for, and LINE_DIFF_MAX_EDITS when absent. Past it, the diff
 * removes the whole old text and adds the whole new one (see
 * WholeReplacementReason). The search costs O((N + M) * D) for D edits, and the
 * diff worker answers one request at a time, so the limit also caps how long
 * one diff holds every other diff back.
 */
export type DiffInput = TextsDiffInput | PatchDiffInput

/** The diff of two texts (see DiffInput). */
export interface TextsDiffInput {
  kind: 'texts'
  oldText: string
  newText: string
  drawnLineLimit?: number
  maxLineEdits?: number
}

/** The diff of a patch that a tool already computed (see DiffInput). */
export interface PatchDiffInput {
  kind: 'hunks'
  hunks: StructuredPatchHunk[]
  drawnLineLimit?: number
}

/** Available context from the original file and its 1-based starting line. */
export interface DiffOriginalContext {
  startLineNumber: number
  lines: readonly string[]
}
