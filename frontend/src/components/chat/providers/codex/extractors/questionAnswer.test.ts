import { describe, expect, it } from 'vitest'
import { CODEX_CONTROL_TOOL } from '~/generated/contracts/codex-protocol'
import { codexQuestionAnswerRow } from './questionAnswer'

function question(title: unknown) {
  return {
    request: {
      tool_name: CODEX_CONTROL_TOOL.AsyncQuestion,
      input: { title },
    },
  }
}

describe('codexQuestionAnswerRow', () => {
  it('preserves the full title and both source objects', () => {
    const title = `${'Long title '.repeat(100)}\r\nSecond line\n`
    const payload = {
      content: 'Red',
      attachments: [
        { filename: 'sample.png', mime_type: 'image/png' },
      ],
    }
    const source = question(title)
    const before = structuredClone({ payload, source })
    expect(codexQuestionAnswerRow(payload, source)).toEqual({
      kind: 'user',
      text: `> ${title.replace(/\r\n/g, '\n').split('\n').join('\n> ')}\n\nRed`,
      attachments: [
        { filename: 'sample.png', mimeType: 'image/png' },
      ],
    })
    expect({ payload, source }).toEqual(before)
  })

  it('retains the question for an attachment-only answer', () => {
    expect(codexQuestionAnswerRow({
      content: '',
      attachments: [
        { filename: 'choice.txt' },
      ],
    }, question('Which file?'))).toEqual({
      kind: 'user',
      text: '> Which file?\n\n',
      attachments: [
        { filename: 'choice.txt' },
      ],
    })
  })

  it.each([
    null,
    undefined,
    [],
    0,
    {},
    question(null),
    question(' '),
    {
      request: {
        tool_name: 'other',
        input: { title: 'Wrong question' },
      },
    },
  ])('keeps the answer unchanged for an unrelated source %j', (source) => {
    expect(codexQuestionAnswerRow({ content: 'Red' }, source)).toEqual({ kind: 'user', text: 'Red', attachments: [] })
  })

  it('formats grouped async question answers in order', () => {
    const source = {
      request: {
        tool_name: CODEX_CONTROL_TOOL.AsyncQuestion,
        input: {
          answers: [
            { title: 'Which color?', answer: 'Red' },
            { title: 'Which shape?\nPick one.', answer: 'Round' },
          ],
        },
      },
    }
    expect(codexQuestionAnswerRow({ content: 'Red\n\nRound' }, source)).toEqual({
      kind: 'user',
      text: '> Which color?\n\nRed\n\n> Which shape?\n> Pick one.\n\nRound',
      attachments: [],
    })
  })

  it('states the files of each grouped answer by name, beside their question', () => {
    const source = {
      request: {
        tool_name: CODEX_CONTROL_TOOL.AsyncQuestion,
        input: {
          answers: [
            { title: 'Which layout?', answer: 'Match this.\n\nAttached files (read with your tools):\n- /w/shot 1.png\n- /w/spec.pdf' },
            { title: 'Which module?', answer: 'Attached file (read with your tools):\n- /w/__init__.py' },
          ],
        },
      },
    }
    expect(codexQuestionAnswerRow({ content: 'grouped' }, source)).toEqual({
      kind: 'user',
      text: '> Which layout?\n\nMatch this.\n\n`shot 1.png`, `spec.pdf`\n\n> Which module?\n\n`__init__.py`',
      attachments: [],
    })
  })

  it('skips malformed grouped answer entries and falls back when none remain', () => {
    const partial = {
      request: {
        tool_name: CODEX_CONTROL_TOOL.AsyncQuestion,
        input: {
          answers: [
            null,
            { title: '   ', answer: 'Ignored' },
            { title: 'Missing answer', answer: 42 },
            { title: 'Valid question?', answer: 'Yes' },
          ],
        },
      },
    }
    expect(codexQuestionAnswerRow({ content: 'Fallback' }, partial)).toEqual({
      kind: 'user',
      text: '> Valid question?\n\nYes',
      attachments: [],
    })

    const allInvalid = {
      request: {
        tool_name: CODEX_CONTROL_TOOL.AsyncQuestion,
        input: {
          answers: [
            null,
            { title: '', answer: 'No title' },
            { title: 'Bad answer', answer: null },
          ],
        },
      },
    }
    expect(codexQuestionAnswerRow({ content: 'Fallback' }, allInvalid)).toEqual({
      kind: 'user',
      text: 'Fallback',
      attachments: [],
    })
  })

  it('preserves absent and empty user rows', () => {
    expect(codexQuestionAnswerRow(null, question('Which?'))).toBeNull()
    expect(codexQuestionAnswerRow({ content: '' }, question('Which?'))).toEqual({ kind: 'hidden' })
  })
})
