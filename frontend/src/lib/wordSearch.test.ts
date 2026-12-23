import { describe, expect, it } from 'vitest'
import { matchedPieces, matchesWords, searchWords } from './wordSearch'

describe('matchesWords', () => {
  it.each([
    ['opus', true],
    ['OPUS 5.6', true],
    ['5.6 opus', true],
    ['  opus   anthropic ', true],
    ['', true],
    ['opus 4.6', false],
    ['sonnet', false],
  ])('finds "%s": %s', (query, found) => {
    expect(matchesWords(searchWords(query), 'claude-opus-5-6', undefined, 'Claude Opus 5.6 Anthropic')).toBe(found)
  })
})

describe('matchedPieces', () => {
  /** The text with each matched piece in brackets. */
  const marked = (text: string, query: string) => matchedPieces(text, query).map(piece => piece.matched
    ? `[${piece.text}]`
    : piece.text).join('')

  it.each([
    ['Claude Opus 5.6', 'opus', 'Claude [Opus] 5.6'],
    ['Claude Opus 5.6', 'opus 5.6', 'Claude [Opus 5.6]'],
    ['Claude Opus 5.6', '5.6 claude', '[Claude] Opus [5.6]'],
    ['Claude Opus 5.6', 'opus sonnet', 'Claude [Opus] 5.6'],
    ['aaa', 'a', '[a]aa'],
    ['abcd', 'bc cd', 'a[bcd]'],
    ['Claude', '', 'Claude'],
    ['', 'opus', ''],
  ])('marks "%s" for "%s"', (text, query, expected) => {
    expect(marked(text, query)).toBe(expected)
  })
})
