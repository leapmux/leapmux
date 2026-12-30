import type { SelectedLineRange } from '@pierre/diffs'
import type { StructuredPatchHunk } from '~/components/chat/diff'
import type { LineRange } from '~/lib/linkFragments'

/**
 * One row of a diff in display order. A context row has both line numbers, a deletion has the line
 * number of the old version, and an addition has the line number of the new version.
 */
export interface DiffRow {
  kind: 'context' | 'deletion' | 'addition'
  oldLine?: number
  newLine?: number
  text: string
}

/**
 * Every row of the diff of `originalFile`, including the unchanged lines between and after the hunks,
 * which a gap separator reveals. A line of a hunk starts with ` `, `-`, or `+`. A line that starts
 * with `\` notes a missing final newline and is no row.
 */
export function diffRows(hunks: readonly StructuredPatchHunk[], originalFile: string): DiffRow[] {
  const oldLines = originalFile === ''
    ? []
    : originalFile.replace(/\n$/, '').split('\n')
  const rows: DiffRow[] = []
  let oldLine = 1
  let newLine = 1
  const pushContext = (untilOldLine: number) => {
    for (; oldLine < untilOldLine && oldLine <= oldLines.length; oldLine++, newLine++) {
      rows.push({
        kind: 'context',
        oldLine,
        newLine,
        text: oldLines[oldLine - 1]!,
      })
    }
  }
  for (const hunk of hunks) {
    // A hunk that adds lines to an empty side starts at line 0 of that side.
    pushContext(Math.max(hunk.oldStart, 1))
    for (const line of hunk.lines) {
      const text = line.slice(1)
      switch (line[0]) {
        case ' ':
          rows.push({
            kind: 'context',
            oldLine: oldLine++,
            newLine: newLine++,
            text,
          })
          break
        case '-':
          rows.push({ kind: 'deletion', oldLine: oldLine++, text })
          break
        case '+':
          rows.push({ kind: 'addition', newLine: newLine++, text })
          break
        default:
          break
      }
    }
  }
  pushContext(oldLines.length + 1)
  return rows
}

/** What the toolbar quotes and comments on for a line range of a diff. */
export interface DiffLineExcerpt {
  text: string
  language: string
  /** Single-version lines for Quote/Copy/Paste, or undefined for a mixed `diff` block. */
  lines: LineRange | undefined
  /** Whether single-version `lines` count the old version. */
  beforeChange: boolean
  /** True when the selection spans both deletions and additions. */
  patch?: boolean | undefined
  /** Old-version line span covered by the selection (populated for OLD and BOTH selections). */
  oldLines?: LineRange | undefined
  /** New-version line span covered by the selection (populated for NEW and BOTH selections). */
  newLines?: LineRange | undefined
}

/** The index of the row that Pierre identifies by a line number and a side. */
function rowIndex(rows: readonly DiffRow[], line: number, side: SelectedLineRange['side']): number {
  // Pierre states a deletion and a row of the old version's column by the old line number, and every
  // other row by the new line number.
  return side === 'deletions'
    ? rows.findIndex(row => row.kind !== 'addition' && row.oldLine === line)
    : rows.findIndex(row => row.kind !== 'deletion' && row.newLine === line)
}

function lineBounds(numbers: readonly (number | undefined)[]): LineRange | undefined {
  let first: number | undefined
  let last: number | undefined
  for (const num of numbers) {
    if (num === undefined)
      continue
    if (first === undefined)
      first = num
    last = num
  }
  return first !== undefined && last !== undefined
    ? { startLine: first, endLine: last }
    : undefined
}

/**
 * The lines that a gutter selection of a diff quotes and anchors comments to, matching
 * `diffSelectionRuns` in ~/lib/selectionDiff.ts:
 * - Rows of the new version alone quote as code in `language`, with `newLines`.
 * - Rows of the old version alone quote as code, with `oldLines` and `beforeChange: true`.
 *   Unchanged rows belong to the version of the column that the range starts in.
 * - A range with both deleted and added rows quotes as a `diff` block (`patch: true`,
 *   `lines: undefined` for Quote/Copy/Paste) while also providing both `oldLines` and `newLines`
 *   so draft comments can anchor to mixed diff hunks (`REVIEW_COMMENT_SIDE_BOTH`).
 */
export function diffLineExcerpt(rows: readonly DiffRow[], range: SelectedLineRange, language: string): DiffLineExcerpt | undefined {
  const from = rowIndex(rows, range.start, range.side)
  const to = rowIndex(rows, range.end, range.endSide ?? range.side)
  if (from < 0 || to < 0)
    return undefined
  const selected = rows.slice(Math.min(from, to), Math.max(from, to) + 1)
  const hasDeletion = selected.some(row => row.kind === 'deletion')
  const hasAddition = selected.some(row => row.kind === 'addition')
  if (hasDeletion && hasAddition) {
    const mark = { context: ' ', deletion: '-', addition: '+' } as const
    const oldLines = lineBounds(selected.map(row => row.oldLine))
    const newLines = lineBounds(selected.map(row => row.newLine))
    return {
      text: selected.map(row => `${mark[row.kind]}${row.text}`).join('\n'),
      language: 'diff',
      lines: undefined,
      beforeChange: false,
      patch: true,
      ...(oldLines ? { oldLines } : {}),
      ...(newLines ? { newLines } : {}),
    }
  }
  const beforeChange = hasDeletion || (!hasAddition && range.side === 'deletions')
  const numbers = selected.map(row => beforeChange
    ? row.oldLine!
    : row.newLine!)
  const singleLines: LineRange = {
    startLine: numbers[0]!,
    endLine: numbers.at(-1)!,
  }
  return {
    text: selected.map(row => row.text).join('\n'),
    language,
    lines: singleLines,
    beforeChange,
    ...(beforeChange ? { oldLines: singleLines } : { newLines: singleLines }),
  }
}
