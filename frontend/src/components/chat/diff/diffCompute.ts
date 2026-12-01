import type { DiffInput, PatchDiffInput, StructuredPatchHunk, TextsDiffInput } from './diffTypes'
import { DIFF_DRAWN_LINE_LIMIT } from './diffBuilder'

// ---------------------------------------------------------------------------
// What a diff view draws, and the diffs that need no search
//
// The types of a computed diff, its limits, and every diff that is linear in its
// input: a created, a deleted or an unchanged file, a pre-parsed patch, and the
// fallback of a diff that the worker could not compute. The main thread computes
// these itself (see diffWorkerClient).
//
// The line-level search itself is in diffSearch, which only the diff worker
// loads. jsdiff declares no `sideEffects` in its package.json, so the bundler
// keeps the whole library in every chunk that imports it, used or not. A jsdiff
// import here would put it back in the main chunk.
// ---------------------------------------------------------------------------

/**
 * Why the hunks of a diff remove the whole old text and add the whole new one in
 * place of the changed lines:
 *
 * - `too-many-edits`: the texts need more line edits than the `maxLineEdits` of
 *   the input (see DiffInput).
 * - `not-computed`: the diff worker failed, or it ran past its time budget.
 */
export type WholeReplacementReason = 'too-many-edits' | 'not-computed'

/** What a diff view draws: full uncut hunks, whole-replacement flag, and draw limit. */
export interface ComputedDiff {
  hunks: StructuredPatchHunk[]
  /**
   * Why the hunks replace the whole old text in place of the changed lines, or
   * null when they state the changed lines. The replacement draws every line as
   * changed, so a view states the reason.
   */
  wholeReplacement: WholeReplacementReason | null
  /**
   * The most diff lines that a view draws: the `drawnLineLimit` of the input (see
   * DiffInput). DiffView limits display via `limitDiffLines` while keeping
   * `hunks` uncut for `+N -M` counts and Copy text.
   */
  drawnLineLimit: number
}

/**
 * The most line edits (removals plus additions) that the diff of a chat row looks
 * for, and the default `maxLineEdits` of a DiffInput. Past it the edit is a
 * rewrite, which a minimal diff does not make easier to read, and the search
 * would cost O((N + M) * D): it gives up after 46 ms on 10,000 lines.
 */
export const LINE_DIFF_MAX_EDITS = 1000

const TRAILING_NEWLINE_RE = /\n$/

/** The lines of `text`, without the empty entry that a final newline leaves. */
function textLines(text: string): string[] {
  return text === ''
    ? []
    : text.replace(TRAILING_NEWLINE_RE, '').split('\n')
}

/** One hunk that removes every line of `oldText` and adds every line of `newText`; none when they are equal. */
export function replacedWholeHunks(oldText: string, newText: string): StructuredPatchHunk[] {
  if (oldText === newText)
    return []
  const removed = textLines(oldText)
  const added = textLines(newText)
  return [
    {
      oldStart: 1,
      oldLines: removed.length,
      newStart: 1,
      newLines: added.length,
      lines: [
        ...removed.map(line => `-${line}`),
        ...added.map(line => `+${line}`),
      ],
    },
  ]
}

/**
 * Whether removing the whole old text and adding the whole new one is itself the
 * minimal diff: one side is empty, or the two are equal.
 */
function wholeReplacementIsMinimal(oldText: string, newText: string): boolean {
  return oldText === '' || newText === '' || oldText === newText
}

/**
 * The diff that removes the whole old text and adds the whole new one, which
 * states `reason` unless that replacement is the minimal diff.
 */
export function wholeReplacementDiff(input: TextsDiffInput, reason: WholeReplacementReason): ComputedDiff {
  const { oldText, newText } = input
  return {
    hunks: replacedWholeHunks(oldText, newText),
    wholeReplacement: wholeReplacementIsMinimal(oldText, newText)
      ? null
      : reason,
    drawnLineLimit: drawnLineLimitOf(input),
  }
}

/**
 * The diff of a pre-parsed patch: keeps `input.hunks` uncut with its draw limit.
 */
export function computedPatchDiff(input: PatchDiffInput): ComputedDiff {
  return {
    hunks: input.hunks,
    wholeReplacement: null,
    drawnLineLimit: drawnLineLimitOf(input),
  }
}

/**
 * The diff of `input` when it needs no search, or undefined.
 *
 * Pre-parsed patches (`kind: 'hunks'`) already carry their hunks and need no
 * line search (word-level diffs run in `@pierre/diffs`'s worker pool). Two
 * texts whose whole replacement is the minimal diff (one side empty or both
 * equal) also answer synchronously without invoking the diff worker.
 */
export function diffWithoutSearch(input: DiffInput): ComputedDiff | undefined {
  if (input.kind === 'hunks')
    return computedPatchDiff(input)
  if (!wholeReplacementIsMinimal(input.oldText, input.newText))
    return undefined
  return {
    hunks: replacedWholeHunks(input.oldText, input.newText),
    wholeReplacement: null,
    drawnLineLimit: drawnLineLimitOf(input),
  }
}

/** The most diff lines that the view of `input` draws (see DiffInput). */
export function drawnLineLimitOf(input: DiffInput): number {
  return input.drawnLineLimit ?? DIFF_DRAWN_LINE_LIMIT
}

/** The most line edits that the diff of `input` looks for (see DiffInput). */
export function maxLineEditsOf(input: TextsDiffInput): number {
  return input.maxLineEdits ?? LINE_DIFF_MAX_EDITS
}

/**
 * The diff to draw when the worker could not compute one: the whole old text
 * replaced, or the given patch hunks. Linear in the input.
 */
export function fallbackDiff(input: DiffInput): ComputedDiff {
  return input.kind === 'texts'
    ? wholeReplacementDiff(input, 'not-computed')
    : computedPatchDiff(input)
}
