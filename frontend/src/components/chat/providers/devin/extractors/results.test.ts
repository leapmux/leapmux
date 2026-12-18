import { describe, expect, it } from 'vitest'
import { devinCommandOutput, devinFileView, devinGlobResult, devinGrepResult, devinWebSearchResult } from './results'

describe('devinFileView', () => {
  it('reads the numbered lines of one file', () => {
    const text = '<file-view path="/p/a.txt" start_line="9" end_line="11" total_lines="3000">\n   9|row 9\n  10|\n  11|a|b\n</file-view>'
    expect(devinFileView(text)).toEqual({
      lines: [
        { num: 9, text: 'row 9' },
        { num: 10, text: '' },
        { num: 11, text: 'a|b' },
      ],
      fallbackContent: text,
    })
  })

  it('reads an empty file as a file without lines', () => {
    expect(devinFileView('<file-view path="/p/e.txt" start_line="1" end_line="1" total_lines="0">\n\n</file-view>')).toEqual({ lines: [], fallbackContent: '' })
  })

  it.each([
    ['a notebook', '<cell 0><cell_type>code</cell_type><language>python</language>1+1</cell 0>\n'],
    ['a view that ends early', '<file-view path="/p/a.txt" start_line="1" end_line="2" total_lines="2">\n  1|a'],
    ['a view with a line of another form', '<file-view path="/p/a.txt" start_line="1" end_line="2" total_lines="2">\n  1|a\nnot numbered\n</file-view>'],
    ['an empty text', ''],
  ])('keeps the text of %s', (_name, text) => {
    expect(devinFileView(text)).toEqual({ lines: null, fallbackContent: text })
  })
})

describe('devinGrepResult', () => {
  it('reads the matches under the heading of each file', () => {
    const text = 'Found 3 match(es) for pattern \'needle\' in /p:\n-- 2 matches in /p/sub/b.txt\n2|needle two\n3|needle: three\n-- 1 matches in /p/a.txt\n2|beta needle'
    expect(devinGrepResult(text, undefined)).toEqual({
      filenames: ['/p/sub/b.txt', '/p/a.txt'],
      lines: [
        { filePath: '/p/sub/b.txt', lineNumber: 2, text: 'needle two' },
        { filePath: '/p/sub/b.txt', lineNumber: 3, text: 'needle: three' },
        { filePath: '/p/a.txt', lineNumber: 2, text: 'beta needle' },
      ],
      content: text.split('\n').slice(1).join('\n'),
      numFiles: 2,
      numLines: 3,
      matchCount: 3,
      truncated: false,
      fallbackContent: text,
      empty: false,
    })
  })

  it('counts only the marked lines of a search with context', () => {
    const result = devinGrepResult('Found 1 match(es) for pattern \'b\' in /p:\n-- 1 matches in /p/a.txt\n 1|alpha\n>2|beta\n 3|gamma', 'content')
    expect(result?.lines).toEqual([
      { filePath: '/p/a.txt', lineNumber: 2, text: 'beta' },
    ])
    expect(result?.mode).toBe('content')
  })

  it('reads the list of the files', () => {
    const result = devinGrepResult('Found 2 file(s) with matches for pattern \'needle\' in /p:\n/p/sub/b.txt (2 matches at lines: 2, 3)\n/p/a (1).txt (1 matches at lines: 2)\n\n', 'files_with_matches')
    expect(result).toMatchObject({
      filenames: ['/p/sub/b.txt', '/p/a (1).txt'],
      numFiles: 2,
      numLines: 0,
      mode: 'files_with_matches',
      empty: false,
    })
    expect(result).not.toHaveProperty('matchCount')
  })

  it('reads the count alone', () => {
    expect(devinGrepResult('Found 3 match(es) for pattern \'needle\' in /p', 'count')).toMatchObject({
      matchCount: 3,
      numFiles: 0,
      mode: 'count',
      empty: false,
    })
  })

  it('states that the limit of the search cut the matches', () => {
    expect(devinGrepResult('Found 3 match(es) (limited by max_results) for pattern \'row\' in /p/a.txt:\n-- 3 matches in /p/a.txt\n1|row 1', undefined)?.truncated).toBe(true)
  })

  it('recognizes a search that found nothing', () => {
    expect(devinGrepResult('No matches found for pattern \'absent\' in /p', undefined)).toMatchObject({ empty: true, numFiles: 0, numLines: 0 })
  })

  it.each(['', 'rg: regex parse error', 'Found many matches'])('reads no search result from %j', (text) => {
    expect(devinGrepResult(text, undefined)).toBeNull()
  })
})

describe('devinGlobResult', () => {
  it('reads one path for each line', () => {
    expect(devinGlobResult('/p/a.txt\n/p/new file.txt\n')).toMatchObject({
      filenames: ['/p/a.txt', '/p/new file.txt'],
      numFiles: 2,
      empty: false,
    })
  })

  it.each(['No files found', '', ' \n'])('reads %j as a search that found nothing', (text) => {
    expect(devinGlobResult(text)).toMatchObject({ filenames: [], numFiles: 0, empty: true })
  })
})

describe('devinWebSearchResult', () => {
  it('reads the title and the address of each page', () => {
    const text = '# Web Search Results for "mock query"\n\n## 1. Mock result\nURL: https://example.invalid/a\n\nA mock summary.\n\n## 2. \nURL: https://example.invalid/b\n\nMore.\n'
    const result = devinWebSearchResult(text, ['https://example.invalid/ignored'])
    expect(result.links).toEqual([
      { title: 'Mock result', url: 'https://example.invalid/a' },
      { title: 'https://example.invalid/b', url: 'https://example.invalid/b' },
    ])
    expect(result.summary).toContain('A mock summary.')
    expect(result.summary).not.toContain('Web Search Results for')
  })

  it('takes the addresses of the closing line before the text arrives', () => {
    expect(devinWebSearchResult('Found 1 result(s) for "mock query"', ['https://example.invalid/a'])).toEqual({
      links: [
        { title: 'https://example.invalid/a', url: 'https://example.invalid/a' },
      ],
      summary: 'Found 1 result(s) for "mock query"',
    })
  })
})

describe('devinCommandOutput', () => {
  it.each(['Exited with code 0', 'Exited with code 3', 'Exited with code -1\n'])('reads %j as a command that printed nothing', (text) => {
    expect(devinCommandOutput(text)).toBe('')
  })

  it('keeps an output that mentions an exit', () => {
    expect(devinCommandOutput('Exited with code 0\nand more')).toBe('Exited with code 0\nand more')
  })
})
