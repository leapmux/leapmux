import { describe, expect, it } from 'vitest'
import { MAX_ARTIFACT_DELIMITED_COLUMNS } from '~/generated/contracts/artifacts'
import { parseDelimitedTable } from './parseDelimitedTable'

describe('parseDelimitedTable', () => {
  it('parses CSV preserving leading zeros, quoted commas, and escaped quotes', () => {
    const table = parseDelimitedTable('csv', 'Task,Seconds,Note\nPackage,0042,"a, ""quoted""\nline"\n')
    expect(table).toBeDefined()
    expect(table!.columns.map(column => column.label)).toEqual(['Task', 'Seconds', 'Note'])
    expect(table!.rows).toHaveLength(1)
    expect(table!.rows[0]!.cells.map(cell => cell.value.value)).toEqual([
      'Package',
      '0042',
      'a, "quoted"\nline',
    ])
  })

  it('parses TSV with UTF-8 BOM and CRLF line endings', () => {
    const table = parseDelimitedTable('tsv', '\uFEFFName\tValue\r\nAlpha\t007\r\nBeta\t=SUM(A1:A2)\r\n')
    expect(table).toBeDefined()
    expect(table!.columns.map(column => column.label)).toEqual(['Name', 'Value'])
    expect(table!.rows.map(row => row.cells.map(cell => cell.value.value))).toEqual([
      ['Alpha', '007'],
      ['Beta', '=SUM(A1:A2)'],
    ])
  })

  it('returns undefined for empty input, ragged rows, or unclosed quotes', () => {
    expect(parseDelimitedTable('csv', '')).toBeUndefined()
    expect(parseDelimitedTable('csv', 'a,b\nonly-one')).toBeUndefined()
    expect(parseDelimitedTable('csv', 'a,b\n"unterminated,2')).toBeUndefined()
    expect(parseDelimitedTable('csv', 'a,b\nfoo"bar,2')).toBeUndefined()
    expect(parseDelimitedTable('csv', 'a,b\n"foo"bar,2')).toBeUndefined()
  })

  it('accepts a header-only table, skips blank lines, and enforces column and size limits', () => {
    const headerOnly = parseDelimitedTable('csv', '\n\nCol1,Col2\n\n')
    expect(headerOnly).toBeDefined()
    expect(headerOnly!.columns.map(column => column.label)).toEqual(['Col1', 'Col2'])
    expect(headerOnly!.rows).toHaveLength(0)

    const withBlankLine = parseDelimitedTable('csv', 'A,B\n\n1,2\r\n\r\n3,4\n')
    expect(withBlankLine!.rows).toHaveLength(2)

    const maxCols = Array.from({ length: MAX_ARTIFACT_DELIMITED_COLUMNS }, (_, i) => `c${i}`).join(',')
    expect(parseDelimitedTable('csv', `${maxCols}\n`)?.columns).toHaveLength(MAX_ARTIFACT_DELIMITED_COLUMNS)

    const tooManyCols = Array.from({ length: MAX_ARTIFACT_DELIMITED_COLUMNS + 1 }, (_, i) => `c${i}`).join(',')
    expect(parseDelimitedTable('csv', `${tooManyCols}\n`)).toBeUndefined()
  })
})
