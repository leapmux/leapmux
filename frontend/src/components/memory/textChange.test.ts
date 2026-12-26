import { describe, expect, it } from 'vitest'
import { fromChange, textChange } from './textChange'

/** The pieces as one line: `-old-`, `+new+`, and the rest as it is. */
const line = (pieces: ReturnType<typeof textChange>) => pieces.map(({ kind, text }) => ({ same: text, old: `-${text}-`, new: `+${text}+` })[kind]).join('')

describe('textChange', () => {
  it.each([
    ['a word', 'Run task test before each push.', 'Run task test-backend before each push.', 'Run task -test -+test-backend +before each push.'],
    ['neighbours as one part', 'one two three four', 'one 2 3 four', 'one -two three -+2 3 +four'],
    ['two changes as one passage', 'one two three four five', 'one 2 three 4 five', 'one -two three four -+2 three 4 +five'],
    ['a word that stands twice', 'very good', 'very very good', 'very +very +good'],
    ['only the white space', 'one  two\nthree', 'one two three ', 'one two three'],
    ['the last word, which has no space after it', 'Answer in English', 'Answer in Korean', 'Answer in -English -+Korean+'],
    ['more text', 'Answer in English.', 'Answer in English.\nAlways.', 'Answer in English.\n+Always.+'],
    ['an empty old text', '', 'New text', '+New text+'],
    ['an empty new text', 'Old text', '', '-Old text-'],
    ['two empty texts', ' ', '', ''],
    ['two texts without a common word', 'one two', 'three', '-one two -+three+'],
  ])('finds %s', (_, before, after, expected) => {
    expect(line(textChange(before, after))).toBe(expected)
  })

  it('starts just before the change when the texts share a long start', () => {
    const start = 'one two three four five six '
    expect(line([...fromChange(textChange(`${start}old end`, `${start}new end`))])).toBe('… three four five six -old -+new +end')
    expect(line([...fromChange(textChange('one old', 'one new'))])).toBe('one -old -+new+')
    const same = textChange(start, start)
    expect(fromChange(same), 'a text without a change stays whole').toBe(same)
    expect(fromChange([])).toEqual([])
  })
})
