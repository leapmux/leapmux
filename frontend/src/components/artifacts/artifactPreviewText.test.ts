import { describe, expect, it } from 'vitest'
import { markdownPreviewLines, markdownTableRows } from './artifactPreviewText'

describe('markdownPreviewLines', () => {
  it('gives the readable words of the first lines, without the markup', () => {
    const text = [
      '# Audit **result**',
      '',
      '---',
      'All `six` captures [passed](https://example.com/a_b).',
      '![A screenshot](shot.png)',
      '- [x] Desktop',
      '* Mobile',
      '> Quoted',
    ].join('\r\n')
    expect(markdownPreviewLines(text, 10)).toEqual([
      { text: 'Audit result', heading: true },
      { text: 'All six captures passed.', heading: false },
      { text: 'A screenshot', heading: false },
      { text: '• Desktop', heading: false },
      { text: '• Mobile', heading: false },
      { text: 'Quoted', heading: false },
    ])
  })

  it('stops at the maximum, and gives nothing for an empty file', () => {
    expect(markdownPreviewLines('one\ntwo\nthree', 2)).toHaveLength(2)
    expect(markdownPreviewLines('one', 0)).toEqual([])
    expect(markdownPreviewLines('', 5)).toEqual([])
    expect(markdownPreviewLines('\n\n```\n', 5)).toEqual([])
  })

  it('keeps a hash that starts no heading and an underscore inside a word', () => {
    expect(markdownPreviewLines('#hashtag\nsnake_case_name', 5)).toEqual([
      { text: '#hashtag', heading: false },
      { text: 'snake_case_name', heading: false },
    ])
  })
})

describe('markdownTableRows', () => {
  it('gives the header and the first rows of the first table', () => {
    const text = 'Intro\n\n| Name | Count |\n| :--- | ---: |\n| a \\| b | **7** |\n| c | 8 |\n\n| Other |\n| --- |\n| x |\n'
    expect(markdownTableRows(text, 10)).toEqual([['Name', 'Count'], ['a | b', '7'], ['c', '8']])
    expect(markdownTableRows(text, 2)).toEqual([['Name', 'Count'], ['a | b', '7']])
  })

  it('reads a table without the outer pipes', () => {
    expect(markdownTableRows('Name | Count\n--- | ---\na | 7', 5)).toEqual([['Name', 'Count'], ['a', '7']])
  })

  it('keeps an empty cell, and gives nothing without a table', () => {
    expect(markdownTableRows('| a |  | c |', 5)).toEqual([['a', '', 'c']])
    expect(markdownTableRows('No table here.', 5)).toEqual([])
    expect(markdownTableRows('', 5)).toEqual([])
  })
})
