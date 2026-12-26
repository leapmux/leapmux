import type { EditorView } from '@milkdown/prose/view'
import { editorViewCtx, serializerCtx } from '@milkdown/core'
import { TextSelection } from '@milkdown/prose/state'
import { onTestFinished } from 'vitest'
import { buildEditor } from '~/components/chat/markdownEditor/editorSetup'
import { exportMarkdown, serializeEditorDocument } from '~/lib/editor/documentMarkdown'
import { composerOutlineOf } from './composerOutline'
import { composerSteps } from './composerScenarios'

export interface TestComposer {
  view: EditorView
  /** Type a text of `ComposerScenario.keys`. It fails on a key that the browser handles. */
  enter: (keys: string) => void
  /** The document, as `ComposerScenario.outline` writes it. */
  outline: () => string
  /** The text that a send submits. */
  sent: () => string
  /** The text that a draft saves. */
  draft: () => string
  /** The text of a form that saves the document. An editor with `keepSource` gives each untouched block as it came. */
  saved: () => string
  /** Replace the document with an empty paragraph. */
  clear: () => void
}

/** The composer with all of its plugins and rules, and `initialContent` in it. It goes away with the test. */
export async function makeComposer(initialContent = '', keepSource = false): Promise<TestComposer> {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const editor = await buildEditor({
    editorRoot: host,
    initialContent,
    keepSource,
    pluginRefs: {
      getDisabled: () => false,
      getEnterMode: () => 'cmd-enter-sends',
      getPlaceholder: () => '',
      getDisabledPlaceholder: () => '',
      onSend: () => {},
    },
    codeLangHandlers: {
      setCodeLangNodePos: () => {},
      setCodeLangAnchorEl: () => undefined,
      setCodeLangPopoverOpen: () => {},
      getCodeLangPopoverOpen: () => false,
      getCodeLangNodePos: () => -1,
    },
    linkClickHandlers: {
      setLinkRange: () => {},
      setLinkPopoverOpen: () => {},
      getLinkPopoverOpen: () => false,
      getLinkRange: () => null,
    },
    getOnTogglePlanMode: () => undefined,
    onDocument: () => {},
    getDocumentDraftKey: () => undefined,
    draftSaveDebounce: { current: undefined },
    getEditorInstance: () => undefined,
  })
  onTestFinished(async () => {
    await editor.destroy()
    host.remove()
  })
  const view = editor.action(ctx => ctx.get(editorViewCtx))
  // The DOM of a unit test has no layout to scroll in.
  view.setProps({
    handleScrollToSelection: () => true,
  })
  return {
    view,
    enter: (keys) => {
      for (const step of composerSteps(keys)) {
        if ('press' in step)
          press(view, step.press)
        else
          type(view, step.type)
      }
    },
    outline: () => composerOutlineOf(view.dom),
    sent: () => editor.action(exportMarkdown).trim(),
    saved: () => editor.action(exportMarkdown),
    draft: () => editor.action(ctx => serializeEditorDocument(view.state.doc, ctx.get(serializerCtx))).trim(),
    clear: () => {
      const empty = view.state.schema.nodes.paragraph!.create()
      const tr = view.state.tr.replaceWith(0, view.state.doc.content.size, empty)
      view.dispatch(tr.setSelection(TextSelection.create(tr.doc, 1)).setStoredMarks([]))
    },
  }
}

function press(view: EditorView, chord: string): void {
  const parts = chord.split('+')
  const key = parts.at(-1)!
  const event = new KeyboardEvent('keydown', {
    key,
    shiftKey: parts.includes('Shift'),
    ctrlKey: parts.includes('Mod'),
    bubbles: true,
    cancelable: true,
  })
  if (!view.someProp('handleKeyDown', handle => handle(view, event)))
    throw new Error(`the browser handles ${chord}`)
}

function type(view: EditorView, text: string): void {
  for (const character of text) {
    const { from, to } = view.state.selection
    const insert = () => view.state.tr.insertText(character)
    if (!view.someProp('handleTextInput', handle => handle(view, from, to, character, insert)))
      view.dispatch(insert())
  }
}
