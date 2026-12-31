import type { CompletionSourceResolver } from '~/lib/completion/controller'
import type { CompletionSourceResult, CompletionTargetContext } from '~/lib/completion/types'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import { create } from '@bufbuild/protobuf'
import { editorViewCtx } from '@milkdown/core'
import { TextSelection } from '@milkdown/prose/state'
import { createEffect, createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { insertMentionOrTextAt } from '~/components/chat/markdownEditor/editorRefHandlers'
import { buildEditor } from '~/components/chat/markdownEditor/editorSetup'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  ListAgentCommandsResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { createCompletionController } from '~/lib/completion/controller'
import { resolveCompletion } from '~/lib/completion/resolveCompletion'
import { loadAgentCommands, resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset, loadEntityDataset, setUnicodeChunkLoadersForTests } from '~/lib/completion/unicodeLoader'
import { exportMarkdown } from '~/lib/editor/documentMarkdown'
import { claudeSettings } from '~/test-support/agentSettings'
import { deferred } from '~/test-support/async'

async function mountCompletionEditor(opts?: {
  leavesEscape?: boolean
  autoReplace?: boolean
  onSend?: () => void
  resolve?: CompletionSourceResolver
  target?: CompletionTargetContext
  initialContent?: string
}) {
  const root = document.createElement('div')
  document.body.appendChild(root)
  const target = opts?.target ?? {}

  const controller = createRoot(() => createCompletionController({
    getTarget: () => target,
    resolve: opts?.resolve ?? (({ match }) => {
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
          insertMention: { id: 'src/app.ts', kind: 'file', href: 'leapmux:file/src/app.ts', label: 'src/app.ts' },
        }],
      }
    }),
  }))

  let anchorRect!: () => PopoverAnchorRect | null
  let acceptRef: ((item: any) => void) | undefined
  const editor = await buildEditor({
    editorRoot: root,
    initialContent: opts?.initialContent ?? '',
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
        getTarget: () => target,
      }),
      getAutoReplaceEnabled: () => opts?.autoReplace ?? true,
      onAnchorRef: (fn) => { anchorRect = fn },
      onAcceptRef: (fn) => { acceptRef = fn },
    },
    draftSaveDebounce: { current: undefined },
    getDocumentDraftKey: () => undefined,
    getEditorInstance: () => undefined,
    onDocument: () => {},
  })

  const view = editor.action(ctx => ctx.get(editorViewCtx))
  return { editor, view, root, controller, acceptRef, anchorRect }
}

describe('completionPlugin (ProseMirror)', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('measures the active token again after the editor moves without a keystroke', async () => {
    const { editor, view, controller, anchorRect } = await mountCompletionEditor()
    try {
      expect(anchorRect()).toBeNull()
      const coords = vi.spyOn(view, 'coordsAtPos').mockReturnValue({ top: 120, bottom: 140, left: 35, right: 35 })
      view.dispatch(view.state.tr.insertText('/rev'))
      expect(anchorRect()?.bottom).toBe(140)
      coords.mockReturnValue({ top: 88, bottom: 108, left: 35, right: 35 })
      expect(anchorRect()?.bottom).toBe(108)
      controller.close()
      expect(anchorRect()).toBeNull()
    }
    finally {
      await editor.destroy()
    }
  })

  it('discards a pending emoji result when the editor loses focus', async () => {
    const pending = deferred<CompletionSourceResult>()
    const { editor, view, controller } = await mountCompletionEditor({ resolve: () => pending.promise })
    try {
      view.dispatch(view.state.tr.insertText(':la'))
      expect(controller.loading()).toBe(true)
      view.dom.dispatchEvent(new FocusEvent('blur'))
      pending.resolve({ items: [{ id: 'laugh', trigger: 'emoji', label: 'laugh', insertText: '😆' }] })
      await pending.promise
      expect(controller.open()).toBe(false)
    }
    finally {
      await editor.destroy()
    }
  })

  it('recognizes mentions after hard breaks but keeps commands out of quotes', async () => {
    const { editor, view, controller } = await mountCompletionEditor()
    try {
      view.dispatch(view.state.tr.insertText('hello'))
      view.dispatch(view.state.tr.replaceSelectionWith(view.state.schema.nodes.hardbreak!.create()))
      view.dispatch(view.state.tr.insertText('@app'))
      expect.soft(controller.match()?.trigger).toBe('mention')
    }
    finally {
      await editor.destroy()
    }
    const quote = await mountCompletionEditor({ initialContent: '> intro' })
    try {
      quote.view.dispatch(quote.view.state.tr.insertText('/re', 2, 7))
      expect(quote.controller.open()).toBe(false)
    }
    finally {
      await quote.editor.destroy()
    }
  })

  it('changes mention category and skin tone without leaving the keyboard', async () => {
    const { editor, view, controller } = await mountCompletionEditor()
    try {
      view.dispatch(view.state.tr.insertText('@'))
      view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', altKey: true, cancelable: true }))
      expect.soft(controller.mentionCategory()).toBe('files')
      view.dispatch(view.state.tr.insertText(':sm', 1, 2))
      const tone = controller.skinTone()
      view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', altKey: true, cancelable: true }))
      expect(controller.skinTone()).toBe((tone + 1) % 6)
    }
    finally {
      await editor.destroy()
    }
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

  it('preserves 1-Backspace atomic revert when closing the popover triggers a synchronous view update during auto-replace', async () => {
    await loadEmojiDataset()
    const { editor, view, controller } = await mountCompletionEditor({ autoReplace: true })
    let disposeEffect: (() => void) | undefined
    try {
      let wasOpen = false
      createRoot((dispose) => {
        disposeEffect = dispose
        createEffect(() => {
          const open = controller.open()
          if (open) {
            wasOpen = true
          }
          else if (wasOpen) {
            wasOpen = false
            // Mirror Chromium flushing view.updateState(view.state) synchronously while
            // CompletionPopover hides the top-layer popover during controller.close().
            view.updateState(view.state)
          }
        })
      })

      view.dispatch(view.state.tr.insertText(':laugh'))
      expect(controller.open()).toBe(true)
      const pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBe(true)
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe('😆')

      const bs = new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true })
      view.dom.dispatchEvent(bs)
      expect(bs.defaultPrevented).toBe(true)
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe(':laugh:')
    }
    finally {
      disposeEffect?.()
      await editor.destroy()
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

  it('reactively syncs combobox ARIA attributes after async resolution and pointer activeIndex changes', async () => {
    const pendingEmpty = deferred<{ items: [] }>()
    const pendingTwo = deferred<{
      items: Array<{ id: string, trigger: 'skill', label: string, insertText: string }>
    }>()
    let call = 0

    const { editor, view, controller } = await mountCompletionEditor({
      resolve: () => {
        call++
        return call === 1 ? pendingEmpty.promise : pendingTwo.promise
      },
    })
    try {
      // Async skill query opens while loading, then closes when resolving to 0 items.
      view.dispatch(view.state.tr.insertText('/zzzz'))
      expect(controller.open()).toBe(true)
      expect(view.dom.getAttribute('role')).toBe('combobox')
      expect(view.dom.getAttribute('aria-expanded')).toBe('true')
      expect(view.dom.getAttribute('aria-controls')).toBe('test-editor-listbox')

      pendingEmpty.resolve({ items: [] })
      await pendingEmpty.promise
      await Promise.resolve()

      expect(controller.open()).toBe(false)
      expect(view.dom.getAttribute('role')).toBe('textbox')
      expect(view.dom.hasAttribute('aria-expanded')).toBe(false)
      expect(view.dom.hasAttribute('aria-controls')).toBe(false)
      expect(view.dom.hasAttribute('aria-activedescendant')).toBe(false)

      // Async skill query resolves to 2 items; pointer hover updating activeIndex syncs aria-activedescendant.
      view.dispatch(view.state.tr.delete(1, view.state.doc.content.size - 1))
      view.dispatch(view.state.tr.insertText('/re'))
      pendingTwo.resolve({
        items: [
          { id: 'skill:/:review', trigger: 'skill', label: '/review', insertText: '/review ' },
          { id: 'skill:/:rebase', trigger: 'skill', label: '/rebase', insertText: '/rebase ' },
        ],
      })
      await pendingTwo.promise
      await Promise.resolve()

      expect(view.dom.getAttribute('role')).toBe('combobox')
      expect(view.dom.getAttribute('aria-activedescendant')).toBe('test-editor-listbox-opt-0')

      controller.setActiveIndex(1)
      expect(view.dom.getAttribute('aria-activedescendant')).toBe('test-editor-listbox-opt-1')
    }
    finally {
      await editor.destroy()
    }
  })

  it('suppresses triggers and closing-delimiter auto-replace inside inlineCode, code_block, and link', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])

    // 1. inlineCode mark
    const inlineMounted = await mountCompletionEditor({ autoReplace: true, initialContent: '`code`' })
    try {
      const { view, controller } = inlineMounted
      // Place caret inside the inlineCode span (`co|de`).
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 3)))
      view.dispatch(view.state.tr.insertText(' @app'))
      expect(controller.open()).toBe(false)

      view.dispatch(view.state.tr.insertText(' :laugh'))
      const pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBeFalsy()

      view.dispatch(view.state.tr.insertText(' &middot'))
      const pos2 = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos2, pos2, ';', () => view.state.tr))).toBeFalsy()
    }
    finally {
      await inlineMounted.editor.destroy()
    }

    // 2. code_block node
    const blockMounted = await mountCompletionEditor({ autoReplace: true, initialContent: '```ts\nconst x = 1\n```' })
    try {
      const { view, controller } = blockMounted
      const endOfCodeBlock = view.state.doc.firstChild!.content.size + 1
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, endOfCodeBlock)))
      view.dispatch(view.state.tr.insertText(' @app'))
      expect(controller.open()).toBe(false)

      view.dispatch(view.state.tr.insertText(' :laugh'))
      const pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBeFalsy()

      view.dispatch(view.state.tr.insertText(' &middot'))
      const pos2 = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos2, pos2, ';', () => view.state.tr))).toBeFalsy()
    }
    finally {
      await blockMounted.editor.destroy()
    }

    // 3. link mark
    const linkMounted = await mountCompletionEditor({ autoReplace: true, initialContent: '[example text](https://leapmux.dev)' })
    try {
      const { view, controller } = linkMounted
      // Place caret strictly inside the linked text ("exam|ple text") so both sides carry the link mark.
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 5)))
      view.dispatch(view.state.tr.insertText(' @app'))
      expect(controller.open()).toBe(false)

      view.dispatch(view.state.tr.insertText(' :laugh'))
      const pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBeFalsy()

      view.dispatch(view.state.tr.insertText(' &middot'))
      const pos2 = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos2, pos2, ';', () => view.state.tr))).toBeFalsy()
    }
    finally {
      await linkMounted.editor.destroy()
    }
  })

  it('suppresses triggers and closing-delimiter auto-replace inside bare URLs, autolinks, and unclosed Markdown link destinations', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    const { editor, view, controller } = await mountCompletionEditor({ autoReplace: true })
    const resetDoc = (text: string) => {
      view.dispatch(view.state.tr.delete(1, view.state.doc.content.size - 1))
      view.dispatch(view.state.tr.insertText(text))
    }

    try {
      // 1. Bare URLs (`https://`, `ftp://`, `mailto:`, `leapmux:`) suppress triggers and auto-replace.
      resetDoc('https://example.com/(:la')
      expect(controller.open()).toBe(false)

      resetDoc('https://example.com/(@app')
      expect(controller.open()).toBe(false)

      resetDoc('https://example.com/(:laugh')
      let pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBeFalsy()

      resetDoc('https://example.com/(&middot')
      pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ';', () => view.state.tr))).toBeFalsy()

      resetDoc('ftp://files.example.com/(:la')
      expect(controller.open()).toBe(false)

      resetDoc('mailto:user@example.com/(:la')
      expect(controller.open()).toBe(false)

      resetDoc('leapmux:file/(:laugh')
      pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBeFalsy()

      // 2. Autolinks (`<https://...>`, `<mailto:...>`) suppress triggers and auto-replace.
      resetDoc('<https://example.com/(:la')
      expect(controller.open()).toBe(false)

      resetDoc('<https://example.com/(:laugh')
      pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBeFalsy()

      resetDoc('<mailto:user@example.com/(@app')
      expect(controller.open()).toBe(false)

      // 3. Unclosed Markdown link destinations (`[label](...`) suppress triggers and auto-replace.
      resetDoc('See [docs](https://example.com/(:la')
      expect(controller.open()).toBe(false)

      resetDoc('See [docs](@app')
      expect(controller.open()).toBe(false)

      resetDoc('See [docs](https://example.com/(:laugh')
      pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBeFalsy()

      resetDoc('See [docs](&middot')
      pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ';', () => view.state.tr))).toBeFalsy()

      // 4. Positive control: normal prose after a URL or closed link still triggers and auto-replaces.
      resetDoc('https://example.com :laugh')
      pos = view.state.selection.from
      expect(view.someProp('handleTextInput', f => f(view, pos, pos, ':', () => view.state.tr))).toBe(true)
      expect(view.state.doc.textContent).toBe('https://example.com 😆')

      resetDoc('See [docs](https://example.com) :sm')
      expect(controller.open()).toBe(true)
    }
    finally {
      await editor.destroy()
    }
  })

  it('displays ghost argument_hint when /review or /btw is prepended into an empty composer and hides it once arguments exist', async () => {
    const target: CompletionTargetContext = {
      workerId: 'wk_1',
      agentId: 'ag_1',
      supportsSideQuestion: true,
      allowClientBuiltins: true,
    }
    resetSkillSourceCacheForTests(async () => create(ListAgentCommandsResponseSchema, {
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/'],
      revision: 1n,
      commands: [
        create(AgentCommandSchema, {
          name: 'review',
          description: 'Review branch diff',
          argumentHint: '[branch]',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/review ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
    }))
    await loadAgentCommands(target)

    const { editor, view } = await mountCompletionEditor({ target })
    try {
      // Prepending /review into an empty composer renders ghost argument_hint from cached catalog.
      insertMentionOrTextAt(view, '/review ', { mode: 'prepend' })
      expect(view.dom.querySelector('[data-testid="completion-argument-hint"]')?.textContent).toBe('[branch]')

      // Typing argument text hides the ghost hint.
      view.dispatch(view.state.tr.insertText('main'))
      expect(view.dom.querySelector('[data-testid="completion-argument-hint"]')).toBeNull()

      // Clear and prepend /btw into an empty composer even with a cold skill cache -> renders LeapMux built-in ghost hint.
      resetSkillSourceCacheForTests()
      view.dispatch(view.state.tr.delete(1, view.state.doc.content.size - 1))
      insertMentionOrTextAt(view, '/btw ', { mode: 'prepend' })
      expect(view.dom.querySelector('[data-testid="completion-argument-hint"]')?.textContent).toBe('[question]')

      // Typing argument text hides the /btw ghost hint.
      view.dispatch(view.state.tr.insertText('why?'))
      expect(view.dom.querySelector('[data-testid="completion-argument-hint"]')).toBeNull()

      // Prepending /review ahead of existing draft text does NOT display ghost argument_hint.
      view.dispatch(view.state.tr.delete(1, view.state.doc.content.size - 1))
      view.dispatch(view.state.tr.insertText('existing draft'))
      insertMentionOrTextAt(view, '/review ', { mode: 'prepend' })
      expect(view.state.doc.textContent).toBe('/review existing draft')
      expect(view.dom.querySelector('[data-testid="completion-argument-hint"]')).toBeNull()
    }
    finally {
      resetSkillSourceCacheForTests()
      await editor.destroy()
    }
  })
})

describe('setting commands in the editor', () => {
  afterEach(() => {
    resetSkillSourceCacheForTests()
    document.body.innerHTML = ''
  })

  async function mountSettings(initialContent = '') {
    const applySetting = vi.fn()
    resetSkillSourceCacheForTests(async () => create(ListAgentCommandsResponseSchema))
    const mounted = await mountCompletionEditor({
      initialContent,
      resolve: resolveCompletion,
      target: { workerId: 'w', agentId: 'a', getAgentSettings: () => claudeSettings({ applySetting }) },
    })
    const press = (key: string) => mounted.view.dom.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }))
    return { ...mounted, applySetting, press }
  }

  it('opens the options right after the command and starts on the present value', async () => {
    const { editor, view, controller, applySetting, press } = await mountSettings()
    try {
      view.dispatch(view.state.tr.insertText('/model'))
      await vi.waitFor(() => expect(controller.activeItem()?.label).toBe('/model'))
      press('Enter')
      expect(view.state.doc.textContent).toBe('/model ')
      expect(controller.items().map(item => item.label)).toEqual(['Claude Sonnet 5.6', 'Claude Opus 5.6'])
      expect(controller.activeItem()?.settingAction?.isCurrent).toBe(true)
      expect(view.dom.querySelector('[data-testid="completion-argument-hint"]')).toBeNull()
      press('ArrowDown')
      press('Enter')
      expect(view.state.doc.textContent).toBe('')
      expect(controller.open()).toBe(false)
      expect(applySetting).toHaveBeenCalledExactlyOnceWith({ sets: { model: 'opus' } })
    }
    finally {
      await editor.destroy()
    }
  })

  it.each([
    ['/model opus', '/model opus fix the bug', 'opus'],
    ['/opus', '/opus fix the bug', 'opus'],
  ])('removes %s and keeps the prompt after it', async (token, content, model) => {
    const { editor, view, controller, applySetting, press } = await mountSettings(content)
    try {
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 1 + token.length)))
      await vi.waitFor(() => expect(controller.activeItem()?.settingAction).toBeDefined())
      press('Tab')
      expect(view.state.doc.textContent).toBe('fix the bug')
      expect(applySetting).toHaveBeenCalledExactlyOnceWith({ sets: { model } })
    }
    finally {
      await editor.destroy()
    }
  })

  it('consumes the token of the present value without a change', async () => {
    const { editor, view, controller, applySetting, press } = await mountSettings()
    try {
      view.dispatch(view.state.tr.insertText('/model sonnet'))
      await vi.waitFor(() => expect(controller.activeItem()?.badge).toBe('Current'))
      press('Enter')
      expect(view.state.doc.textContent).toBe('')
      expect(applySetting).not.toHaveBeenCalled()
    }
    finally {
      await editor.destroy()
    }
  })
})
