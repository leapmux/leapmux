import type { ComputedDiff } from './diffCompute'
import type { DiffInput, StructuredPatchHunk, TextsDiffInput } from './diffTypes'
import { structuredPatch } from 'diff'
import { DIFF_CONTEXT_LINES } from './diffBuilder'
import { diffWithoutSearch, drawnLineLimitOf, maxLineEditsOf, wholeReplacementDiff } from './diffCompute'
import { isNoNewlineMarker } from './unifiedDiffParser'

// ---------------------------------------------------------------------------
// The line-level diff search, which only the diff worker runs
//
// The Myers diff costs O((N + M) * D), and nothing limited it: 5,000 re-indented
// lines took 2.2 s. The diff worker runs this module (see diffWorkerClient).
// Nothing on the main thread may import it: jsdiff declares no `sideEffects`,
// so one import keeps the whole library in the main chunk (see diffCompute).
// Inline word-level diffing (`word-alt`) runs in `@pierre/diffs`'s worker pool.
// ---------------------------------------------------------------------------

/**
 * The hunks between two texts, with DIFF_CONTEXT_LINES of context, or undefined
 * when they need more line edits than the `maxLineEdits` of the input.
 */
function textHunks(input: TextsDiffInput): StructuredPatchHunk[] | undefined {
  const patch = structuredPatch('', '', input.oldText, input.newText, '', '', {
    context: DIFF_CONTEXT_LINES,
    maxEditLength: maxLineEditsOf(input),
  })
  if (patch === undefined)
    return undefined
  return patch.hunks.map(hunk => ({
    oldStart: hunk.oldStart,
    oldLines: hunk.oldLines,
    newStart: hunk.newStart,
    newLines: hunk.newLines,
    lines: hunk.lines.filter(line => !isNoNewlineMarker(line)),
  }))
}

/** Compute what a diff view draws for `input`. */
export function computeDiff(input: DiffInput): ComputedDiff {
  const known = diffWithoutSearch(input)
  if (known !== undefined)
    return known
  // `diffWithoutSearch` handles every `PatchDiffInput`, leaving only `TextsDiffInput`.
  const textsInput = input as TextsDiffInput
  const hunks = textHunks(textsInput)
  if (hunks === undefined)
    return wholeReplacementDiff(textsInput, 'too-many-edits')
  return {
    hunks,
    wholeReplacement: null,
    drawnLineLimit: drawnLineLimitOf(textsInput),
  }
}
