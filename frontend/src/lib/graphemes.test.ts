import { afterEach, describe, expect, it } from 'vitest'
import { __setGraphemeSegmenterForTest, firstGrapheme, graphemes, lastGrapheme } from './graphemes'

const FAMILY = '👨‍👩‍👧'
const FLAG = '🇰🇷'
/** 한 as three conjoining jamo. */
const DECOMPOSED_SYLLABLE = '한'.normalize('NFD')

afterEach(() => __setGraphemeSegmenterForTest(undefined))

describe('graphemes', () => {
  it('yields each grapheme once', () => {
    expect([
      ...graphemes(`a${FAMILY}${DECOMPOSED_SYLLABLE}\r\n`),
    ]).toEqual([
      'a',
      FAMILY,
      DECOMPOSED_SYLLABLE,
      '\r\n',
    ])
  })

  it('yields code points and whole CRLF pairs without Intl.Segmenter', () => {
    __setGraphemeSegmenterForTest(null)
    expect([
      ...graphemes('a🙂\r\n\r'),
    ]).toEqual(['a', '🙂', '\r\n', '\r'])
  })
})

describe('lastGrapheme', () => {
  it.each([
    ['', ''],
    ['a', 'a'],
    ['ab', 'b'],
    ['a🙂', '🙂'],
    ['🙂a', 'a'],
    [`a${FAMILY}`, FAMILY],
    [`${FLAG}${FLAG}`, FLAG],
    [`가${DECOMPOSED_SYLLABLE}`, DECOMPOSED_SYLLABLE],
    ['a\r\n', '\r\n'],
  ])('returns the end of %j', (text, expected) => {
    expect(lastGrapheme(text)).toBe(expected)
  })

  it.each([
    ['', ''],
    ['a', 'a'],
    ['🙂', '🙂'],
    ['a🙂', '🙂'],
    ['🙂a', 'a'],
    ['a\r\n', '\r\n'],
  ])('returns the last code point or CRLF pair of %j without Intl.Segmenter', (text, expected) => {
    __setGraphemeSegmenterForTest(null)
    expect(lastGrapheme(text)).toBe(expected)
  })
})

describe('firstGrapheme', () => {
  it.each([
    ['', ''],
    ['ab', 'a'],
    ['🙂a', '🙂'],
    [`${FAMILY}a`, FAMILY],
    [`${DECOMPOSED_SYLLABLE}가`, DECOMPOSED_SYLLABLE],
  ])('returns the start of %j', (text, expected) => {
    expect(firstGrapheme(text)).toBe(expected)
  })
})
