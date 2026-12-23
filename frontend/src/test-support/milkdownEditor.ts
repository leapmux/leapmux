import type { Editor } from '@milkdown/core'
import type { MilkdownPlugin } from '@milkdown/ctx'
import type { EditorView } from '@milkdown/prose/view'
import { defaultValueCtx, Editor as EditorImpl, editorViewCtx, editorViewOptionsCtx, rootCtx } from '@milkdown/core'
import { history } from '@milkdown/plugin-history'
import { commonmark } from '@milkdown/preset-commonmark'
import { gfm } from '@milkdown/preset-gfm'
import { TextSelection } from '@milkdown/prose/state'
import { onTestFinished } from 'vitest'

export interface TestEditor {
  editor: Editor
  view: EditorView
}

/**
 * A Milkdown editor with `plugin` before the presets, as in the app, and with the caret
 * at `^` in `markdown`. The editor goes away with the test.
 */
export async function makeEditorAtCaret(markdown: string, plugin: MilkdownPlugin | MilkdownPlugin[]): Promise<TestEditor> {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const editor = await EditorImpl.make()
    .config((ctx) => {
      ctx.set(rootCtx, host)
      ctx.set(defaultValueCtx, markdown)
      // No DOM of a unit test has the layout that the default scroll measures.
      ctx.update(editorViewOptionsCtx, options => ({
        ...options,
        handleScrollToSelection: () => true,
      }))
    })
    .use(plugin)
    .use(commonmark)
    .use(gfm)
    .use(history)
    .create()
  onTestFinished(async () => {
    await editor.destroy()
    host.remove()
  })
  const view = editor.action(ctx => ctx.get(editorViewCtx))
  let caret: number | undefined
  view.state.doc.descendants((node, pos) => {
    if (node.text?.includes('^'))
      caret = pos + node.text.indexOf('^')
  })
  if (caret === undefined)
    throw new Error(`no caret in ${markdown}`)
  const tr = view.state.tr.delete(caret, caret + 1)
  view.dispatch(tr.setSelection(TextSelection.create(tr.doc, caret)).setMeta('addToHistory', false))
  return { editor, view }
}

/** Send a key to the plugins and to the keymaps. False means that the browser gets it. */
export function pressKey(view: EditorView, key: string, modifiers: KeyboardEventInit = {}): boolean {
  const event = new KeyboardEvent('keydown', {
    key,
    bubbles: true,
    cancelable: true,
    ...modifiers,
  })
  return view.someProp('handleKeyDown', handle => handle(view, event)) ?? false
}

const BLOCK_NAMES: Record<string, string> = {
  paragraph: 'p',
  bullet_list: 'ul',
  ordered_list: 'ol',
  list_item: 'li',
  code_block: 'pre',
  blockquote: 'quote',
}

/** The blocks of the document, with `^` at the caret: `ul(li(p(a^)))`. A table shows as `table`. */
export function outlineAtCaret(view: EditorView): string {
  const { selection, tr } = view.state
  const { doc } = tr.insertText('^', selection.from)
  const outline = (node: typeof doc): string => {
    if (node.isText)
      return node.text!
    if (node.type.name === 'table')
      return 'table'
    const children = Array.from({ length: node.childCount }, (_, index) => outline(node.child(index))).join(' ')
    return node === doc
      ? children
      : `${BLOCK_NAMES[node.type.name] ?? node.type.name}(${children})`
  }
  return outline(doc)
}
