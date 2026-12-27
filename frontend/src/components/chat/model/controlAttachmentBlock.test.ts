import { describe, expect, it } from 'vitest'
import { CONTROL_ANSWER_ATTACHMENT_HEADING } from '~/generated/contracts/control-answer'
import { controlAnswerMarkdown, controlAnswerPlainText, splitControlAnswerText } from './controlAttachmentBlock'

const { One, Many } = CONTROL_ANSWER_ATTACHMENT_HEADING

describe('splitControlAnswerText', () => {
  it.each<{ name: string, text: string, typed: string, files: Array<{ filename: string, mimeType?: string }> }>([
    {
      name: 'a list with no typed text',
      text: `${One}\n- /w/.leapmux/uploads/ab12/err.png`,
      typed: '',
      files: [
        { filename: 'err.png', mimeType: 'image/png' },
      ],
    },
    {
      name: 'two files after the typed text',
      text: `Match this.\n\n${Many}\n- /w/.leapmux/uploads/ab12/shot 1.png\n- /w/.leapmux/uploads/ab12/spec.pdf`,
      typed: 'Match this.',
      files: [
        { filename: 'shot 1.png', mimeType: 'image/png' },
        { filename: 'spec.pdf' },
      ],
    },
    {
      name: 'a typed text of several paragraphs',
      text: `First.\n\n- a list item\n\n${One}\n- /w/__init__.py`,
      typed: 'First.\n\n- a list item',
      files: [
        { filename: '__init__.py' },
      ],
    },
    {
      name: 'a path of a Windows Worker',
      text: `${One}\n- C:\\src\\app\\.leapmux\\uploads\\ab12\\err.png`,
      typed: '',
      files: [
        { filename: 'err.png', mimeType: 'image/png' },
      ],
    },
    {
      name: 'the last list, when the typed text quotes another one',
      text: `${One}\n- /w/quoted.txt\n\n${One}\n- /w/real.txt`,
      typed: `${One}\n- /w/quoted.txt`,
      files: [
        { filename: 'real.txt' },
      ],
    },
  ])('splits $name', ({ text, typed, files }) => {
    expect(splitControlAnswerText(text)).toEqual({ text: typed, attachments: files })
  })

  it.each([
    ['an empty text', ''],
    ['a text without a list', 'Use the other file.'],
    ['a list in the middle', `${One}\n- /w/err.png\n\nUse this.`],
    ['a heading without a path', `See this.\n\n${One}`],
    ['a list item without a path', `See this.\n\n${One}\n- `],
    ['a heading inside a paragraph', `The agent wrote ${One}\n- /w/err.png`],
  ])('keeps %s', (_name, text) => {
    expect(splitControlAnswerText(text)).toEqual({ text, attachments: [] })
  })
})

describe('controlAnswerMarkdown', () => {
  it.each([
    ['a text without a list', 'Use *that*.', 'Use *that*.'],
    ['the names after the typed text', `See this.\n\n${Many}\n- /w/__init__.py\n- /w/b.txt`, 'See this.\n\n`__init__.py`, `b.txt`'],
    ['the names alone', `${One}\n- /w/a.txt`, '`a.txt`'],
    ['a name with a backtick', `${One}\n- /w/a\`b.txt`, '``a`b.txt``'],
    ['a name that starts with a backtick', `${One}\n- /w/\`a.txt`, '`` `a.txt ``'],
  ])('states %s', (_name, answer, markdown) => {
    expect(controlAnswerMarkdown(answer)).toBe(markdown)
  })
})

describe('controlAnswerPlainText', () => {
  it.each([
    ['a text without a list', ' Use that. ', ' Use that. '],
    ['the names after the typed text', `See this.\n\n${Many}\n- /w/__init__.py\n- /w/b.txt`, 'See this.\n\nAttached files: __init__.py, b.txt'],
    ['one name alone', `${One}\n- /w/a.txt`, 'Attached file: a.txt'],
  ])('states %s', (_name, answer, text) => {
    expect(controlAnswerPlainText(answer)).toBe(text)
  })
})
