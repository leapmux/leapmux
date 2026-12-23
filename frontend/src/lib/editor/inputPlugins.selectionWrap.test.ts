// @vitest-environment jsdom
import type { Editor } from '@milkdown/core'
import type { EditorView } from '@milkdown/prose/view'
import { defaultValueCtx, Editor as EditorImpl, editorViewCtx, editorViewOptionsCtx, rootCtx, serializerCtx } from '@milkdown/core'
import { commonmark } from '@milkdown/preset-commonmark'
import { gfm } from '@milkdown/preset-gfm'
import { AllSelection, TextSelection } from '@milkdown/prose/state'
import { afterEach, describe, expect, it } from 'vitest'
import { createSelectionWrapPlugin } from './inputPlugins'

/**
 * Tests of the selection wrap against a real editor. Each helper changes the DOM
 * and the DOM selection as a browser does, and ProseMirror reads the change back.
 * The text, the range, and the metadata that the plugin receives are therefore
 * ProseMirror's own. The order of the events is the order that Chromium reports
 * in tests/e2e/markdown-editor-ime.spec.ts.
 *
 * jsdom, because the tests dispatch CompositionEvent.
 */

let editor: Editor | undefined
let host: HTMLDivElement | undefined

afterEach(async () => {
  await editor?.destroy()
  editor = undefined
  host?.remove()
  host = undefined
})

async function makeEditor(initialMarkdown: string): Promise<EditorView> {
  host = document.createElement('div')
  document.body.appendChild(host)
  editor = await EditorImpl.make()
    .config((ctx) => {
      ctx.set(rootCtx, host!)
      ctx.set(defaultValueCtx, initialMarkdown)
      // jsdom has no layout, so the default scroll to the selection fails there.
      ctx.set(editorViewOptionsCtx, {
        handleScrollToSelection: () => true,
      })
    })
    .use(createSelectionWrapPlugin())
    .use(commonmark)
    .use(gfm)
    .create()
  const view = editor.action(ctx => ctx.get(editorViewCtx))
  view.focus()
  return view
}

function markdownOf(view: EditorView): string {
  return editor!.action(ctx => ctx.get(serializerCtx))(view.state.doc).trimEnd()
}

/** The text that the selection covers. */
function selectedText(view: EditorView): string {
  const { from, to } = view.state.selection
  return view.state.doc.textBetween(from, to)
}

function select(view: EditorView, from: number, to: number): void {
  view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, from, to)))
}

/** Lets the MutationObserver of ProseMirror report the DOM changes. */
async function readDom(): Promise<void> {
  await new Promise(resolve => setTimeout(resolve))
}

/**
 * Replaces `[from, to)` of the document with `text` in the DOM, then selects the
 * new text or puts the caret after it.
 */
function replaceInDom(view: EditorView, from: number, to: number, text: string, selected: boolean): void {
  // At a caret, the text node before it holds the new text.
  const { node, offset } = view.domAtPos(from, from === to
    ? -1
    : 1)
  if (!(node instanceof Text))
    throw new TypeError(`no text node at position ${from}`)
  node.replaceData(offset, to - from, text)
  const end = offset + text.length
  const anchor = selected
    ? offset
    : end
  document.getSelection()!.setBaseAndExtent(node, anchor, node, end)
}

/** Types `text` over the selection, or at the caret, without an input method. */
async function type(view: EditorView, text: string): Promise<void> {
  const { from, to } = view.state.selection
  replaceInDom(view, from, to, text, false)
  await readDom()
}

/**
 * An input method that selects the text that it composes, as the Korean input
 * method of macOS does. The composition starts at the current selection.
 */
function startComposition(view: EditorView) {
  const from = view.state.selection.from
  let to = view.state.selection.to
  const send = (type: string, data: string) =>
    view.dom.dispatchEvent(new CompositionEvent(type, { bubbles: true, data }))
  const replace = (text: string, selected: boolean) => {
    replaceInDom(view, from, to, text, selected)
    to = from + text.length
  }
  send('compositionstart', '')
  return {
    async compose(...steps: string[]) {
      for (const text of steps) {
        send('compositionupdate', text)
        replace(text, true)
        await readDom()
      }
    },
    /**
     * Replaces the composed text with `text`, and ends the composition. A text that
     * does not change causes no mutation, so ProseMirror does not read the caret yet.
     */
    commit(text: string) {
      send('compositionupdate', text)
      if (view.state.doc.textBetween(from, to) === text) {
        const { focusNode, focusOffset } = document.getSelection()!
        document.getSelection()!.collapse(focusNode, focusOffset)
      }
      else {
        replace(text, false)
      }
      send('compositionend', text)
    },
    /** Inserts `text` after the committed text, in the same task as the commit. */
    insertAfterCommit(text: string) {
      const node = document.getSelection()!.focusNode as Text
      const offset = document.getSelection()!.focusOffset
      node.insertData(offset, text)
      document.getSelection()!.collapse(node, offset + text.length)
    },
  }
}

const WRAP_CHARACTERS = [
  '(',
  ')',
  '[',
  ']',
  '{',
  '}',
  '`',
  '*',
  '_',
  '~',
]

describe('createSelectionWrapPlugin', () => {
  describe('with a selection of the user', () => {
    it.each([
      ['(', '(world)'],
      [')', '(world)'],
      ['[', '[world]'],
      [']', '[world]'],
      ['{', '{world}'],
      ['}', '{world}'],
    ])('wraps the selection when the user types %s', async (character, wrapped) => {
      const view = await makeEditor('hello world')
      select(view, 7, 12)
      await type(view, character)
      expect(view.state.doc.textContent).toBe(`hello ${wrapped}`)
      expect(selectedText(view)).toBe('world')
    })

    it.each([
      ['`', 'hello `world`'],
      ['*', 'hello **world**'],
      ['_', 'hello *world*'],
      ['~', 'hello ~~world~~'],
    ])('toggles the mark of the selection when the user types %s', async (character, marked) => {
      const view = await makeEditor('hello world')
      select(view, 7, 12)
      await type(view, character)
      expect(markdownOf(view)).toBe(marked)
      expect(selectedText(view)).toBe('world')

      await type(view, character)
      expect(markdownOf(view)).toBe('hello world')
      expect(selectedText(view)).toBe('world')
    })

    it('wraps a bracket that is the same as the selected text', async () => {
      const view = await makeEditor('a ( b')
      select(view, 3, 4)
      await type(view, '(')
      expect(view.state.doc.textContent).toBe('a (() b')
    })

    it('replaces the selection with a letter', async () => {
      const view = await makeEditor('hello world')
      select(view, 7, 12)
      await type(view, 'x')
      expect(view.state.doc.textContent).toBe('hello x')
    })

    it.each(['constructor', 'toString', '()'])('replaces the selection with the text %s', async (text) => {
      const view = await makeEditor('hello world')
      select(view, 7, 12)
      await type(view, text)
      expect(view.state.doc.textContent).toBe(`hello ${text}`)
    })

    it('wraps in a code block, and types a mark character there', async () => {
      const view = await makeEditor('```\ncode\n```')
      select(view, 1, 5)
      await type(view, '(')
      expect(view.state.doc.textContent).toBe('(code)')
      await type(view, '*')
      expect(view.state.doc.textContent).toBe('(*)')
    })

    it('inserts a bracket at a caret', async () => {
      const view = await makeEditor('hello')
      select(view, 6, 6)
      await type(view, '(')
      expect(view.state.doc.textContent).toBe('hello(')
    })
  })

  describe('with a selection of an input method', () => {
    it.each(WRAP_CHARACTERS)('types %s after the syllable that it commits', async (character) => {
      const view = await makeEditor('안')
      select(view, 2, 2)
      const ime = startComposition(view)
      await ime.compose('ㄴ', '녀', '녕')
      expect(selectedText(view)).toBe('녕')

      ime.commit(`녕${character}`)
      await readDom()
      expect(view.state.doc.textContent).toBe(`안녕${character}`)
      expect(view.dom.querySelector('code, strong, em, del')).toBeNull()
      expect(view.state.selection.empty).toBe(true)
    })

    it.each(WRAP_CHARACTERS)('types %s when it arrives after the commit', async (character) => {
      const view = await makeEditor('안')
      select(view, 2, 2)
      const ime = startComposition(view)
      await ime.compose('ㄴ', '녀', '녕')

      ime.commit('녕')
      ime.insertAfterCommit(character)
      await readDom()
      expect(view.state.doc.textContent).toBe(`안녕${character}`)
      expect(view.dom.querySelector('code, strong, em, del')).toBeNull()
    })

    it.each(WRAP_CHARACTERS)('composes %s as a candidate for the text', async (character) => {
      const view = await makeEditor('x')
      select(view, 2, 2)
      const ime = startComposition(view)
      await ime.compose('かっこ', character)
      expect(view.state.doc.textContent).toBe(`x${character}`)

      ime.commit(character)
      await readDom()
      expect(view.state.doc.textContent).toBe(`x${character}`)
      expect(view.dom.querySelector('code, strong, em, del')).toBeNull()
    })

    it('does not wrap after another plugin changes the document around the selection', async () => {
      const view = await makeEditor('안')
      select(view, 2, 2)
      await startComposition(view).compose('녕')
      view.dispatch(view.state.tr.addMark(1, 2, view.state.schema.marks.strong!.create()))
      expect(selectedText(view)).toBe('녕')
      expect(view.someProp('handleTextInput', f => f(view, 3, 3, '(', () => view.state.tr))).toBeFalsy()
    })

    it('types the character in a code block', async () => {
      const view = await makeEditor('```\n안\n```')
      select(view, 2, 2)
      const ime = startComposition(view)
      await ime.compose('녕')
      ime.commit('녕(')
      await readDom()
      expect(view.state.doc.textContent).toBe('안녕(')
    })
  })

  describe('with a selection of the user after a composition', () => {
    it('wraps the composed text', async () => {
      const view = await makeEditor('안')
      select(view, 2, 2)
      const ime = startComposition(view)
      await ime.compose('ㄴ', '녀', '녕')
      ime.commit('녕')
      await readDom()

      select(view, 1, 3)
      await type(view, '(')
      expect(view.state.doc.textContent).toBe('(안녕)')
    })

    it('wraps all of the text', async () => {
      const view = await makeEditor('안')
      select(view, 2, 2)
      const ime = startComposition(view)
      await ime.compose('녕')
      ime.commit('녕')
      await readDom()

      view.dispatch(view.state.tr.setSelection(new AllSelection(view.state.doc)))
      expect(view.someProp('handleTextInput', f => f(view, 0, view.state.doc.content.size, '`', () => view.state.tr))).toBe(true)
      expect(markdownOf(view)).toBe('`안녕`')
    })
  })
})
