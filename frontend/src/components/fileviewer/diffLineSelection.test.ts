import type { DiffRow } from './diffLineSelection'
import { describe, expect, it } from 'vitest'
import { diffLineExcerpt, diffRows } from './diffLineSelection'

// The old version has 6 lines. The hunk replaces line 3 with two lines and deletes line 5.
const ORIGINAL = 'one\ntwo\nthree\nfour\nfive\nsix\n'
const HUNKS = [
  {
    oldStart: 2,
    oldLines: 4,
    newStart: 2,
    newLines: 4,
    lines: [
      ' two',
      '-three',
      '+THREE',
      '+three and a half',
      ' four',
      '-five',
    ],
  },
]

describe('diffRows', () => {
  it('numbers every row of both versions, including the unchanged lines around the hunk', () => {
    expect(diffRows(HUNKS, ORIGINAL)).toEqual<DiffRow[]>([
      {
        kind: 'context',
        oldLine: 1,
        newLine: 1,
        text: 'one',
      },
      {
        kind: 'context',
        oldLine: 2,
        newLine: 2,
        text: 'two',
      },
      { kind: 'deletion', oldLine: 3, text: 'three' },
      { kind: 'addition', newLine: 3, text: 'THREE' },
      { kind: 'addition', newLine: 4, text: 'three and a half' },
      {
        kind: 'context',
        oldLine: 4,
        newLine: 5,
        text: 'four',
      },
      { kind: 'deletion', oldLine: 5, text: 'five' },
      {
        kind: 'context',
        oldLine: 6,
        newLine: 6,
        text: 'six',
      },
    ])
  })

  it('reads a new file, whose hunk starts at line 0 of an empty old version', () => {
    expect(diffRows([
      {
        oldStart: 0,
        oldLines: 0,
        newStart: 1,
        newLines: 2,
        lines: ['+a', '+b'],
      },
    ], '')).toEqual<DiffRow[]>([
      { kind: 'addition', newLine: 1, text: 'a' },
      { kind: 'addition', newLine: 2, text: 'b' },
    ])
  })

  it('skips the note of a missing final newline', () => {
    const rows = diffRows([
      {
        oldStart: 1,
        oldLines: 1,
        newStart: 1,
        newLines: 1,
        lines: ['-a', '\\ No newline at end of file', '+b'],
      },
    ], 'a')
    expect(rows.map(row => row.text)).toEqual(['a', 'b'])
  })

  it('makes no row for an empty diff of an empty file', () => {
    expect(diffRows([], '')).toEqual([])
  })
})

describe('diffLineExcerpt', () => {
  const rows = diffRows(HUNKS, ORIGINAL)

  it('quotes added and unchanged lines as code, with the line numbers of the new version', () => {
    expect(diffLineExcerpt(rows, { start: 3, side: 'additions', end: 5 }, 'go')).toEqual({
      text: 'THREE\nthree and a half\nfour',
      language: 'go',
      lines: { startLine: 3, endLine: 5 },
      beforeChange: false,
      newLines: { startLine: 3, endLine: 5 },
    })
  })

  it('reads a range that a drag made upward', () => {
    expect(diffLineExcerpt(rows, { start: 5, side: 'additions', end: 3 }, 'go')).toEqual(
      diffLineExcerpt(rows, { start: 3, side: 'additions', end: 5 }, 'go'),
    )
  })

  it('quotes a range with a deleted and an added line as a diff that preserves both old and new line ranges', () => {
    expect(diffLineExcerpt(rows, {
      start: 2,
      side: 'additions',
      end: 4,
      endSide: 'additions',
    }, 'go')).toEqual({
      text: ' two\n-three\n+THREE\n+three and a half',
      language: 'diff',
      lines: undefined,
      beforeChange: false,
      patch: true,
      oldLines: { startLine: 2, endLine: 3 },
      newLines: { startLine: 2, endLine: 4 },
    })
  })

  it('reads an end on the old version, as the left column of a split diff states it', () => {
    expect(diffLineExcerpt(rows, {
      start: 3,
      side: 'deletions',
      end: 3,
      endSide: 'additions',
    }, 'go')).toEqual({
      text: '-three\n+THREE',
      language: 'diff',
      lines: undefined,
      beforeChange: false,
      patch: true,
      oldLines: { startLine: 3, endLine: 3 },
      newLines: { startLine: 3, endLine: 3 },
    })
  })

  it('quotes deleted and unchanged lines as code, with the line numbers of the old version, before change', () => {
    expect(diffLineExcerpt(rows, { start: 4, side: 'deletions', end: 5 }, 'go')).toEqual({
      text: 'four\nfive',
      language: 'go',
      lines: { startLine: 4, endLine: 5 },
      beforeChange: true,
      oldLines: { startLine: 4, endLine: 5 },
    })
  })

  it('counts unchanged lines in the version of the column that the range starts in', () => {
    expect(diffLineExcerpt(rows, { start: 1, side: 'deletions', end: 2 }, 'go')).toMatchObject({
      lines: { startLine: 1, endLine: 2 },
      beforeChange: true,
      oldLines: { startLine: 1, endLine: 2 },
    })
    expect(diffLineExcerpt(rows, { start: 1, side: 'additions', end: 2 }, 'go')).toMatchObject({
      text: 'one\ntwo',
      lines: { startLine: 1, endLine: 2 },
      beforeChange: false,
      newLines: { startLine: 1, endLine: 2 },
    })
  })

  it('selects the deleted rows that a unified range passes, and quotes from the old version', () => {
    // From "four" to "six" in the unified view, the range passes the deleted "five".
    expect(diffLineExcerpt(rows, { start: 5, side: 'additions', end: 6 }, 'go')).toEqual({
      text: 'four\nfive\nsix',
      language: 'go',
      lines: { startLine: 4, endLine: 6 },
      beforeChange: true,
      oldLines: { startLine: 4, endLine: 6 },
    })
  })

  it('quotes nothing for an end that is no row of the diff', () => {
    expect(diffLineExcerpt(rows, { start: 3, side: 'additions', end: 99 }, 'go')).toBeUndefined()
    expect(diffLineExcerpt(rows, { start: 0, side: 'additions', end: 3 }, 'go')).toBeUndefined()
    expect(diffLineExcerpt([], { start: 1, end: 1 }, 'go')).toBeUndefined()
  })
})
