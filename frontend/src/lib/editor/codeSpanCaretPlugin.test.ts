import type { Editor } from '@milkdown/core'
import type { EditorView } from '@milkdown/prose/view'
import { defaultValueCtx, Editor as EditorImpl, editorViewCtx, editorViewOptionsCtx, rootCtx } from '@milkdown/core'
import { commonmark } from '@milkdown/preset-commonmark'
import { AllSelection, TextSelection } from '@milkdown/prose/state'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { createCodeSpanCaretPlugin, touchedCharacterAtCodeSpan } from './codeSpanCaretPlugin'
import { makeInlineCodeInclusive } from './keyboardPlugins'

/**
 * The parts of the drawn caret that need no layout. `keyboardPlugins.codeSpan.test.ts`
 * checks the side at each stop, and tests/e2e/markdown-editor-code-span.spec.ts checks
 * the place on the screen.
 */

let editor: Editor | undefined
let host: HTMLDivElement
let editable: boolean

beforeEach(() => {
  installControllableResizeObserver()
  editable = true
  host = document.createElement('div')
  document.body.appendChild(host)
})

afterEach(async () => {
  await editor?.destroy()
  editor = undefined
  host.remove()
  vi.restoreAllMocks()
})

/** An editor with the caret at `pos`. The character before a position ends at x = 10 * position. */
async function makeEditor(markdown: string, pos: number): Promise<EditorView> {
  editor = await EditorImpl.make()
    .config((ctx) => {
      ctx.set(rootCtx, host)
      ctx.set(defaultValueCtx, markdown)
      ctx.update(editorViewOptionsCtx, options => ({
        ...options,
        editable: () => editable,
      }))
      makeInlineCodeInclusive(ctx)
    })
    .use(commonmark)
    .use(createCodeSpanCaretPlugin())
    .create()
  const view = editor.action(ctx => ctx.get(editorViewCtx))
  vi.spyOn(view, 'coordsAtPos').mockImplementation((at, side = 1) => {
    const x = at * 10 + (side > 0
      ? 4
      : 0)
    return {
      left: x,
      right: x,
      top: 20,
      bottom: 36,
    }
  })
  moveTo(view, pos)
  return view
}

function moveTo(view: EditorView, pos: number): void {
  view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, pos)))
}

/** The drawn caret, or null while the native caret shows. */
function drawnCaret(): { left: string, top: string, height: string } | null {
  if (!host.querySelector('.milkdown[data-code-span-caret]'))
    return null
  const { left, top, height } = host.querySelector<HTMLElement>('.milkdown > .code-span-caret')!.style
  return { left, top, height }
}

describe('touchedCharacterAtCodeSpan', () => {
  it('answers null for a range, for the whole document, and in a code block', async () => {
    const view = await makeEditor('a`b`c', 2)
    const { tr, doc } = view.state
    expect(touchedCharacterAtCodeSpan(view.state)).toBe('before')
    expect(touchedCharacterAtCodeSpan(view.state.apply(tr.setSelection(TextSelection.create(doc, 2, 3))))).toBeNull()
    expect(touchedCharacterAtCodeSpan(view.state.apply(view.state.tr.setSelection(new AllSelection(doc))))).toBeNull()
    await editor!.destroy()
    expect(touchedCharacterAtCodeSpan((await makeEditor('```\nab\n```', 2)).state)).toBeNull()
  })
})

describe('createCodeSpanCaretPlugin', () => {
  it('draws the caret at the character on its side of the boundary', async () => {
    const view = await makeEditor('a`b`c', 2)
    expect(drawnCaret()).toEqual({ left: '20px', top: '20px', height: '16px' })
    view.dispatch(view.state.tr.addStoredMark(view.state.schema.marks.inlineCode!.create()))
    expect(drawnCaret()?.left).toBe('24px')
  })

  it('leaves the native caret away from a boundary', async () => {
    const view = await makeEditor('ab`cd`e', 3)
    expect(drawnCaret()).not.toBeNull()
    for (const pos of [1, 2, 4, 6]) {
      moveTo(view, pos)
      expect(drawnCaret(), `position ${pos}`).toBeNull()
    }
  })

  it('touches the background of a span that ends the line', async () => {
    const view = await makeEditor('a`b`', 3)
    expect(drawnCaret()?.left).toBe('30px')
    vi.spyOn(host.querySelector('code')!, 'getClientRects').mockReturnValue([
      { right: 15 },
      { right: 37 },
    ] as unknown as DOMRectList)
    view.dispatch(view.state.tr.setStoredMarks([]))
    expect(drawnCaret()?.left).toBe('37px')
  })

  it('leaves the native caret to an input method', async () => {
    const view = await makeEditor('a`b`c', 2)
    view.dom.dispatchEvent(new Event('compositionstart', { bubbles: true }))
    expect(drawnCaret()).toBeNull()
    view.dom.dispatchEvent(new Event('compositionend', { bubbles: true }))
    expect(drawnCaret()).not.toBeNull()
  })

  it('draws no caret while the editor is not editable', async () => {
    const view = await makeEditor('a`b`c', 2)
    editable = false
    view.updateState(view.state)
    expect(drawnCaret()).toBeNull()
  })

  it('follows the text when only the layout changes', async () => {
    const view = await makeEditor('a`b`c', 2)
    vi.mocked(view.coordsAtPos).mockReturnValue({
      left: 5,
      right: 5,
      top: 40,
      bottom: 56,
    })
    triggerResizeObserverForSync(view.dom)
    expect(drawnCaret()).toEqual({ left: '5px', top: '40px', height: '16px' })
  })

  it('removes the caret with the editor', async () => {
    const view = await makeEditor('a`b`c', 2)
    const container = view.dom.parentElement!
    await editor!.destroy()
    editor = undefined
    expect(container.querySelector('.code-span-caret')).toBeNull()
    expect(container.hasAttribute('data-code-span-caret')).toBe(false)
  })
})
