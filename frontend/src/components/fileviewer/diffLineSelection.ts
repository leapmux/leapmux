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

/** What the toolbar quotes for a line range of a diff. */
export interface DiffLineExcerpt {
  text: string
  language: string
  /** The lines that the quote names, or undefined for a `diff` block, which spans both versions. */
  lines: LineRange | undefined
  /** Whether `lines` count the lines of the old version. */
  beforeChange: boolean
}

/** The index of the row that Pierre identifies by a line number and a side. */
function rowIndex(rows: readonly DiffRow[], line: number, side: SelectedLineRange['side']): number {
  // Pierre states a deletion and a row of the old version's column by the old line number, and every
  // other row by the new line number.
  return side === 'deletions'
    ? rows.findIndex(row => row.kind !== 'addition' && row.oldLine === line)
    : rows.findIndex(row => row.kind !== 'deletion' && row.newLine === line)
}

/**
 * The lines that a gutter selection of a diff quotes, by the rules that a text selection of a diff
 * follows (`diffSelectionRuns` in ~/lib/quoteUtils.ts), so that the same lines quote the same way:
 * - Rows of the new version alone quote as code in `language`, with the line numbers of the new version.
 * - Rows of the old version alone quote as code, with the line numbers of the old version, before change.
 *   Unchanged rows belong to the version of the column that the range starts in.
 * - A range with a deleted and an added row quotes as a `diff` block, with a mark on every line and no
 *   line numbers, because its lines are in no single version.
 *
 * The excerpt is undefined when an end of the range is no row of the diff.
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
    return {
      text: selected.map(row => `${mark[row.kind]}${row.text}`).join('\n'),
      language: 'diff',
      lines: undefined,
      beforeChange: false,
    }
  }
  const beforeChange = hasDeletion || (!hasAddition && range.side === 'deletions')
  const numbers = selected.map(row => beforeChange
    ? row.oldLine!
    : row.newLine!)
  return {
    text: selected.map(row => row.text).join('\n'),
    language,
    lines: {
      startLine: numbers[0]!,
      endLine: numbers.at(-1)!,
    },
    beforeChange,
  }
}
