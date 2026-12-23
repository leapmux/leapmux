import type { EditorView } from '@milkdown/prose/view'
import { undoCommand } from '@milkdown/plugin-history'
import { TextSelection } from '@milkdown/prose/state'
import { callCommand } from '@milkdown/utils'
import { describe, expect, it } from 'vitest'
import { makeEditorAtCaret, outlineAtCaret, pressKey } from '~/test-support/milkdownEditor'
import { createCodeBlockEscapePlugin } from './keyboardPlugins'

describe('createCodeBlockEscapePlugin', () => {
  const CODE = '```\na^\n```'

  it.each([
    ['at the end of the document', CODE, 'pre(a) p(^)'],
    ['before another code block', `${CODE}\n\n\`\`\`\nb\n\`\`\``, 'pre(a) p(^) pre(b)'],
    ['before a divider', `${CODE}\n\n---`, 'pre(a) p(^) hr()'],
    ['before a table', `${CODE}\n\n| b |\n| - |`, 'pre(a) p(^) table'],
    ['between code blocks of a list item', '- x\n\n  ```\n  a^\n  ```\n\n  ```\n  b\n  ```', 'ul(li(p(x) pre(a) p(^) pre(b)))'],
  ])('inserts a line below a code block %s', async (_name, markdown, expected) => {
    const { view } = await makeEditorAtCaret(markdown, createCodeBlockEscapePlugin())
    expect(pressKey(view, 'ArrowDown')).toBe(true)
    expect(outlineAtCaret(view)).toBe(expected)
  })

  it.each([
    ['a paragraph follows', `${CODE}\n\nb`],
    ['a heading follows', `${CODE}\n\n# b`],
    ['a list follows', `${CODE}\n\n- b`],
    ['another line of code follows', '```\na^\nc\n```\n\n```\nb\n```'],
  ])('leaves the key to the browser when %s', async (_name, markdown) => {
    const { view } = await makeEditorAtCaret(markdown, createCodeBlockEscapePlugin())
    const before = outlineAtCaret(view)
    expect(pressKey(view, 'ArrowDown')).toBe(false)
    expect(outlineAtCaret(view)).toBe(before)
  })

  describe('with the inserted line', () => {
    const makeInserted = async () => {
      const { editor, view } = await makeEditorAtCaret(`${CODE}\n\n\`\`\`\nb\n\`\`\``, createCodeBlockEscapePlugin())
      pressKey(view, 'ArrowDown')
      expect(outlineAtCaret(view)).toBe('pre(a) p(^) pre(b)')
      return { editor, view }
    }
    const moveTo = (view: EditorView, pos: number) =>
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, pos)))

    it.each([
      ['up', 2, 'pre(a^) pre(b)'],
      ['down', 6, 'pre(a) pre(^b)'],
    ])('removes it when the caret leaves %s and it is empty', async (_name, pos, expected) => {
      const { view } = await makeInserted()
      moveTo(view, pos)
      expect(outlineAtCaret(view)).toBe(expected)
    })

    it('keeps it when it has text', async () => {
      const { view } = await makeInserted()
      view.dispatch(view.state.tr.insertText('x'))
      moveTo(view, 2)
      expect(outlineAtCaret(view)).toBe('pre(a^) p(x) pre(b)')
    })

    it('keeps an empty line after Enter', async () => {
      const { view } = await makeInserted()
      pressKey(view, 'Enter')
      moveTo(view, 2)
      expect(outlineAtCaret(view)).toBe('pre(a^) p() pre(b)')
    })

    it('leaves no step to undo when it is gone', async () => {
      const { editor, view } = await makeInserted()
      moveTo(view, 2)
      editor.action(callCommand(undoCommand.key))
      expect(outlineAtCaret(view)).toBe('pre(a^) pre(b)')
    })

    it('follows it when the text before it changes', async () => {
      const { view } = await makeInserted()
      view.dispatch(view.state.tr.insertText('long ', 1))
      moveTo(view, 2)
      expect(outlineAtCaret(view)).toBe('pre(l^ong a) pre(b)')
    })
  })

  it('keeps an empty paragraph that the user made', async () => {
    const { view } = await makeEditorAtCaret(`${CODE}\n\nx\n\n\`\`\`\nb\n\`\`\``, createCodeBlockEscapePlugin())
    view.dispatch(view.state.tr.delete(4, 5))
    expect(outlineAtCaret(view)).toBe('pre(a^) p() pre(b)')
  })
})
