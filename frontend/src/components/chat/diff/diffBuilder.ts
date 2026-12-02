import type { StructuredPatchHunk } from './diffTypes'

/** Unchanged lines kept around each change. */
export const DIFF_CONTEXT_LINES = 3

/** Split line-aligned diff text into numbered hunks without changing the alignment. */
export function contextualPatchHunks(lines: readonly string[], startLine: number): StructuredPatchHunk[] {
  const ranges: { start: number, end: number }[] = []
  for (let index = 0; index < lines.length; index++) {
    if (lines[index]![0] === ' ')
      continue
    const start = Math.max(0, index - DIFF_CONTEXT_LINES)
    const end = Math.min(lines.length, index + DIFF_CONTEXT_LINES + 1)
    const last = ranges.at(-1)
    if (last && start <= last.end)
      last.end = end
    else
      ranges.push({ start, end })
  }

  let oldLine = startLine
  let newLine = startLine
  let previousEnd = 0
  return ranges.map(({ start, end }) => {
    // Every omitted line is unchanged and advances both coordinates.
    oldLine += start - previousEnd
    newLine += start - previousEnd
    const hunkLines = lines.slice(start, end)
    let oldLines = 0
    let newLines = 0
    for (const line of hunkLines) {
      if (line[0] !== '+')
        oldLines++
      if (line[0] !== '-')
        newLines++
    }
    const hunk = {
      oldStart: oldLine + (oldLines > 0
        ? 1
        : 0),
      oldLines,
      newStart: newLine + (newLines > 0
        ? 1
        : 0),
      newLines,
      lines: hunkLines,
    }
    oldLine += oldLines
    newLine += newLines
    previousEnd = end
    return hunk
  })
}

/** Format structuredPatch hunks as a unified diff string suitable for copying. */
export function formatUnifiedDiffText(hunks: StructuredPatchHunk[], filePath?: string): string {
  const header = filePath
    ? `--- a/${filePath}\n+++ b/${filePath}\n`
    : ''
  const parts: string[] = [header]
  for (const hunk of hunks) {
    parts.push(`@@ -${hunk.oldStart},${hunk.oldLines} +${hunk.newStart},${hunk.newLines} @@\n`)
    for (const line of hunk.lines) {
      parts.push(`${line}\n`)
    }
  }
  return parts.join('')
}

/** Whether two hunks state the same lines at the same place. */
function sameHunk(a: StructuredPatchHunk, b: StructuredPatchHunk): boolean {
  return a.oldStart === b.oldStart
    && a.oldLines === b.oldLines
    && a.newStart === b.newStart
    && a.newLines === b.newLines
    && a.lines.length === b.lines.length
    && a.lines.every((line, i) => line === b.lines[i])
}

/**
 * Whether two lists of hunks state the same lines, hunk by hunk. Two lists of
 * the same identity answer at once. Otherwise the answer reads every line, so
 * call it only when the hunks change, not when their marks change.
 */
export function sameHunks(a: readonly StructuredPatchHunk[], b: readonly StructuredPatchHunk[]): boolean {
  return a === b || (a.length === b.length && a.every((hunk, i) => hunk === b[i] || sameHunk(hunk, b[i]!)))
}

/** Count the total number of lines across all hunks. */
export function countHunkLines(hunks: StructuredPatchHunk[]): number {
  let count = 0
  for (const hunk of hunks)
    count += hunk.lines.length
  return count
}

/** Sum added and deleted line counts from hunk content (one pass). */
export function diffStatsFromHunks(hunks: StructuredPatchHunk[]): { added: number, deleted: number } {
  let added = 0
  let deleted = 0
  for (const hunk of hunks) {
    for (const line of hunk.lines) {
      if (line.startsWith('+'))
        added++
      else if (line.startsWith('-'))
        deleted++
    }
  }
  return { added, deleted }
}

/** Where one change block of a hunk ends (see changeBlockAt). */
export interface ChangeBlock {
  /** The index of the first addition. The removals run from the block's start to here. */
  addedStart: number
  /** The index after the last addition. */
  end: number
}

/**
 * The change block that starts at `lines[start]`: a run of removals, then the
 * run of additions after it. Either run may be empty. Undefined when that line
 * is neither a removal nor an addition. A view pairs the n-th removal of a
 * block with its n-th addition. The diff worker, the renderer and the line
 * limit all read the blocks here, so they cannot disagree about which lines pair.
 */
export function changeBlockAt(lines: readonly string[], start: number): ChangeBlock | undefined {
  const prefix = lines[start]?.[0]
  if (prefix !== '-' && prefix !== '+')
    return undefined
  let i = start
  while (i < lines.length && lines[i]?.[0] === '-')
    i++
  const addedStart = i
  while (i < lines.length && lines[i]?.[0] === '+')
    i++
  return { addedStart, end: i }
}

/**
 * The most diff lines that a chat row draws. It is the default `drawnLineLimit`
 * of a DiffInput, which the computed diff carries to DiffView. Each line mounts
 * about nine DOM nodes, and a chat row mounts each line twice: in the hidden
 * premeasure copy and in the visible copy. A rewrite of a long file changes
 * every line. The file viewer mounts one copy, so it draws every line.
 */
export const DIFF_DRAWN_LINE_LIMIT = 2000

/**
 * At most `limit` lines of `hunks`, from the start, and how many lines the view
 * does not draw. A hunk that the limit cuts keeps the line counts of its kept lines.
 *
 * The cut keeps both sides of the change block that it falls in, a run of
 * removals and the run of additions after it. Each side keeps its first lines,
 * up to half of what the limit leaves, and a side with fewer lines gives the
 * rest to the other. A rewrite of a long file is one such block, and a cut of
 * its first lines alone would draw only removed lines. The kept lines pair as
 * the uncut block pairs them, so each word diff still applies.
 */
export function limitDiffLines(hunks: StructuredPatchHunk[], limit: number): { hunks: StructuredPatchHunk[], hiddenLines: number } {
  const total = countHunkLines(hunks)
  if (total <= limit)
    return { hunks, hiddenLines: 0 }
  const kept: StructuredPatchHunk[] = []
  let budget = Math.max(limit, 0)
  for (const hunk of hunks) {
    if (budget === 0)
      break
    if (hunk.lines.length <= budget) {
      kept.push(hunk)
      budget -= hunk.lines.length
      continue
    }
    const lines = cutHunkLines(hunk.lines, budget)
    budget = 0
    kept.push({
      oldStart: hunk.oldStart,
      oldLines: lines.filter(line => !line.startsWith('+')).length,
      newStart: hunk.newStart,
      newLines: lines.filter(line => !line.startsWith('-')).length,
      lines,
    })
  }
  return { hunks: kept, hiddenLines: total - countHunkLines(kept) }
}

/** At most `budget` lines of one hunk, cut as {@link limitDiffLines} states. */
function cutHunkLines(lines: readonly string[], budget: number): string[] {
  const kept: string[] = []
  let i = 0
  while (i < lines.length && kept.length < budget) {
    const block = changeBlockAt(lines, i)
    if (block === undefined) {
      kept.push(lines[i]!)
      i++
      continue
    }
    const removed = block.addedStart - i
    const added = block.end - block.addedStart
    const left = budget - kept.length
    const keptRemoved = Math.min(removed, Math.max(Math.ceil(left / 2), left - added))
    const keptAdded = Math.min(added, left - keptRemoved)
    kept.push(
      ...lines.slice(i, i + keptRemoved),
      ...lines.slice(block.addedStart, block.addedStart + keptAdded),
    )
    i = block.end
  }
  return kept
}
