import { editorViewCtx } from '@milkdown/core'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { buildEditor } from '~/components/chat/markdownEditor/editorSetup'
import { createCompletionController } from '~/lib/completion/controller'
import { loadEmojiDataset, loadEntityDataset, setUnicodeChunkLoadersForTests } from '~/lib/completion/unicodeLoader'
import { exportMarkdown } from '~/lib/editor/documentMarkdown'

async function mountCompletionEditor(opts?: {
  leavesEscape?: boolean
  autoReplace?: boolean
  onSend?: () => void
}) {
  const root = document.createElement('div')
  document.body.appendChild(root)

  const controller = createRoot(() => createCompletionController({
    getTarget: () => ({}),
    resolve: ({ match }) => {
      if (match.trigger === 'skill') {
        return {
          items: [{
            id: 'skill:/:review',
            trigger: 'skill',
            label: '/review',
            argumentHint: '[branch]',
            insertText: '/review ',
          }],
        }
      }
      if (match.trigger === 'emoji') {
        return {
          items: [{
            id: 'emoji:smile',
            trigger: 'emoji',
            label: ':smile:',
            glyph: '😄',
            insertText: '😄',
          }],
        }
      }
      return {
        items: [{
          id: 'mention:file:app',
          trigger: 'mention',
          label: 'src/app.ts',
          insertText: '[src/app.ts](leapmux:file/src/app.ts) ',
          insertMention: { kind: 'file', href: 'leapmux:file/src/app.ts', label: 'src/app.ts' },
        }],
      }
    },
  }))

  let acceptRef: ((item: any) => void) | undefined
  const editor = await buildEditor({
    editorRoot: root,
    initialContent: '',
    leavesEscape: opts?.leavesEscape ?? true,
    pluginRefs: {
      getEnterMode: () => 'enter-sends',
      getDisabled: () => false,
      getDisabledPlaceholder: () => '',
      getPlaceholder: () => '',
      onSend: opts?.onSend ?? (() => {}),
    },
    getOnTogglePlanMode: () => undefined,
    codeLangHandlers: {
      setCodeLangNodePos: () => 0,
      setCodeLangAnchorEl: () => undefined,
      setCodeLangPopoverOpen: () => false,
      getCodeLangPopoverOpen: () => false,
      getCodeLangNodePos: () => 0,
    },
    linkClickHandlers: {
      setLinkRange: () => undefined,
      setLinkPopoverOpen: () => false,
      getLinkPopoverOpen: () => false,
      getLinkRange: () => null,
    },
    completion: {
      controller,
      listboxId: 'test-editor-listbox',
      getConfig: () => ({
        triggers: ['skill', 'mention', 'emoji', 'character'],
        getTarget: () => ({}),
      }),
      getAutoReplaceEnabled: () => opts?.autoReplace ?? true,
      onAnchorRect: () => {},
      onAcceptRef: (fn) => { acceptRef = fn },
    },
    draftSaveDebounce: { current: undefined },
    getDocumentDraftKey: () => undefined,
    getEditorInstance: () => undefined,
    onDocument: () => {},
  })

  const view = editor.action(ctx => ctx.get(editorViewCtx))
  return { editor, view, root, controller, acceptRef }
}

describe('completionPlugin (ProseMirror)', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('intercepts Escape in handleDOMEvents.keydown with preventDefault + stopPropagation without bubbling to enclosing dialog', async () => {
    const parentEscape = vi.fn()
    const { editor, view, root, controller } = await mountCompletionEditor({ leavesEscape: true })
    root.addEventListener('keydown', (e) => {
      if (e.key === 'Escape')
        parentEscape()
    })
    try {
      view.dispatch(view.state.tr.insertText('/rev'))
      expect(controller.open()).toBe(true)
      expect(view.dom.getAttribute('role')).toBe('combobox')
      expect(view.dom.getAttribute('aria-expanded')).toBe('true')

      const esc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      view.dom.dispatchEvent(esc)
      expect(esc.defaultPrevented).toBe(true)
      expect(parentEscape).not.toHaveBeenCalled()
      expect(controller.open()).toBe(false)
      expect(view.dom.getAttribute('role')).toBe('textbox')
    }
    finally {
      await editor.destroy()
    }
  })

  it('keeps Enter passive on emoji trigger until arrowed and inserts ghost argument_hint after leading skill', async () => {
    const onSend = vi.fn()
    const { editor, view, controller } = await mountCompletionEditor({ onSend })
    try {
      view.dispatch(view.state.tr.insertText('Note :sm'))
      expect(controller.open()).toBe(true)
      expect(controller.shouldEnterAccept()).toBe(false)

      // Enter without arrowing does NOT steal Enter from sendPlugin.
      const enterPassive = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
      view.dom.dispatchEvent(enterPassive)
      expect(onSend).toHaveBeenCalledTimes(1)

      // After ArrowDown, Enter accepts the emoji.
      view.dispatch(view.state.tr.insertText('', 1, view.state.doc.content.size - 1))
      view.dispatch(view.state.tr.insertText('Hi :sm'))
      view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }))
      expect(controller.shouldEnterAccept()).toBe(true)
      view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe('Hi 😄')

      // Accepting a leading skill renders ghost argument_hint widget.
      view.dispatch(view.state.tr.delete(1, view.state.doc.content.size - 1))
      view.dispatch(view.state.tr.insertText('/rev'))
      view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe('/review')
      expect(view.dom.querySelector('[data-testid="completion-argument-hint"]')?.textContent).toBe('[branch]')
    }
    finally {
      await editor.destroy()
    }
  })

  it('auto-replaces :laugh: and &middot; on closing delimiter with 1-Backspace atomic revert, never auto-replaces &nbsp;, and respects IME/disabled pref', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    const { editor, view, controller } = await mountCompletionEditor({ autoReplace: true })
    try {
      view.dispatch(view.state.tr.insertText(':laugh'))
      const pos = view.state.selection.from
      // Trigger handleTextInput directly as ProseMirror does on user typing ':'.
      const handled = view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))
      expect(handled).toBe(true)
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe('😆')

      // Immediate single Backspace reverts atomically to literal ':laugh:'.
      view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true }))
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe(':laugh:')

      // &middot; auto-replaces to '·'.
      view.dispatch(view.state.tr.insertText(' &middot'))
      const pos2 = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos2, pos2, ';', () => view.state.tr))).toBe(true)
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe(':laugh: ·')

      // &nbsp; (invisible) NEVER auto-replaces.
      view.dispatch(view.state.tr.insertText(' &nbsp'))
      const pos3 = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos3, pos3, ';', () => view.state.tr))).toBeFalsy()

      // IME keyCode 229 and isComposing are ignored by completionPlugin while popup is open.
      view.dispatch(view.state.tr.delete(1, view.state.doc.content.size - 1))
      view.dispatch(view.state.tr.insertText('/rev'))
      expect(controller.open()).toBe(true)
      const imeArrow = new KeyboardEvent('keydown', { key: 'ArrowDown', isComposing: true, bubbles: true, cancelable: true })
      view.dom.dispatchEvent(imeArrow)
      expect(imeArrow.defaultPrevented).toBe(false)
      expect(controller.open()).toBe(true)

      const imeEsc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      Object.defineProperty(imeEsc, 'keyCode', { value: 229 })
      view.dom.dispatchEvent(imeEsc)
      expect(imeEsc.defaultPrevented).toBe(false)
      expect(controller.open()).toBe(true)
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe('/rev')
    }
    finally {
      await editor.destroy()
    }

    // Disabled autoReplace preference prevents closing-delimiter replacement.
    const disabledMounted = await mountCompletionEditor({ autoReplace: false })
    try {
      disabledMounted.view.dispatch(disabledMounted.view.state.tr.insertText(':laugh'))
      const pos = disabledMounted.view.state.selection.from
      expect(disabledMounted.view.someProp('handleTextInput', f => f(disabledMounted.view, pos, pos, ':', () => disabledMounted.view.state.tr))).toBeFalsy()
    }
    finally {
      await disabledMounted.editor.destroy()
    }
  })

  it('completes deferred cold-chunk auto-replace when caret stays untouched and aborts if caret moves before chunk resolves', async () => {
    const actualEntities = await loadEntityDataset()
    let resolveChunk!: (data: typeof actualEntities) => void
    setUnicodeChunkLoadersForTests({
      entity: () => new Promise((resolve) => {
        resolveChunk = resolve
      }),
    })

    const { editor, view } = await mountCompletionEditor({ autoReplace: true })
    try {
      // Simulate typing '&middot;' before the lazy entity chunk has resolved.
      view.dispatch(view.state.tr.insertText('&middot'))
      const pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ';', () => view.state.tr))).toBeFalsy()
      view.dispatch(view.state.tr.insertText(';', pos, pos))
      expect(view.state.doc.textContent).toBe('&middot;')

      resolveChunk(actualEntities)
      await loadEntityDataset()
      await Promise.resolve()
      expect(view.state.doc.textContent).toBe('·')

      // Deferred replacement still arms 1-Backspace atomic revert.
      view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true }))
      expect(view.state.doc.textContent).toBe('&middot;')
    }
    finally {
      await editor.destroy()
    }

    // Now verify that editing after ';' cancels the deferred replacement when the chunk resolves later.
    let resolveChunk2!: (data: typeof actualEntities) => void
    setUnicodeChunkLoadersForTests({
      entity: () => new Promise((resolve) => {
        resolveChunk2 = resolve
      }),
    })

    const mounted2 = await mountCompletionEditor({ autoReplace: true })
    try {
      mounted2.view.dispatch(mounted2.view.state.tr.insertText('&middot'))
      const pos = mounted2.view.state.selection.from
      expect(mounted2.view.someProp('handleTextInput', f => f(mounted2.view, pos, pos, ';', () => mounted2.view.state.tr))).toBeFalsy()
      mounted2.view.dispatch(mounted2.view.state.tr.insertText('; more', pos, pos))
      resolveChunk2(actualEntities)
      await loadEntityDataset()
      await Promise.resolve()
      expect(mounted2.view.state.doc.textContent).toBe('&middot; more')
    }
    finally {
      setUnicodeChunkLoadersForTests()
      await mounted2.editor.destroy()
    }
  })
})
