import { editorViewCtx, serializerCtx } from '@milkdown/core'
import { undo } from '@milkdown/prose/history'
import { DOMParser } from '@milkdown/prose/model'
import { NodeSelection, TextSelection } from '@milkdown/prose/state'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { readDraftFromEditor } from '~/components/chat/markdownEditor/draftManagement'
import { insertMentionOrTextAt } from '~/components/chat/markdownEditor/editorRefHandlers'
import { buildEditor, computeDocStats } from '~/components/chat/markdownEditor/editorSetup'
import { MENTION_CHIP_ICON_ATTRIBUTE } from '~/components/chat/markdownMentionChips'
import { flushStorageWrites } from '~/lib/browserStorage'
import { exportMarkdown, isBlankEditorDocument, serializeEditorDocument } from '~/lib/editor/documentMarkdown'
import { clearDraft, invalidateDraftCache, loadDraft, saveDraft } from '~/lib/editor/draftPersistence'
import { hasMarkdownSyntax } from '~/lib/editor/inputPlugins'
import { pasteEvent } from '~/test-support/pasteEvent'
import { useTestStorage } from '~/test-support/persistentStorage'
import { MENTION_CHIP_ATTR, MENTION_HREF_ATTR, MENTION_NODE_NAME } from './mentionNode'

useTestStorage()

async function createTestEditor(
  initialContent: string,
  opts?: { onActivateMention?: (href: string) => void, keepSource?: boolean },
) {
  const root = document.createElement('div')
  document.body.appendChild(root)
  const editor = await buildEditor({
    editorRoot: root,
    initialContent,
    ...(opts?.keepSource ? { keepSource: true } : {}),
    pluginRefs: {
      getEnterMode: () => 'enter-sends',
      onSend: () => {},
      getPlaceholder: () => '',
      getDisabled: () => false,
      getDisabledPlaceholder: () => '',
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
    ...(opts?.onActivateMention ? { getOnActivateMention: () => opts.onActivateMention } : {}),
    draftSaveDebounce: { current: undefined },
    getDocumentDraftKey: () => undefined,
    getEditorInstance: () => undefined,
    onDocument: () => {},
  })
  return { editor, root }
}

describe('mentionNode (Milkdown atomic inline node)', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('keeps selected draft text when inserting a mention from a menu', async () => {
    const { editor } = await createTestEditor('keep this')
    try {
      const view = editor.action(ctx => ctx.get(editorViewCtx))
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 1, 10)))
      insertMentionOrTextAt(view, '[app](leapmux:file/app)')
      expect(editor.action(exportMarkdown)).toContain('keep this [app](leapmux:file/app)')
    }
    finally {
      await editor.destroy()
    }
  })

  it('parses validated leapmux: links into atomic mention nodes while keeping https links as link marks', async () => {
    const md = 'Check [ChatInput.tsx](leapmux:file/src/ChatInput.tsx) and [docs](https://leapmux.dev)'
    const { editor, root } = await createTestEditor(md)
    try {
      const view = editor.action(ctx => ctx.get(editorViewCtx))
      const mentions: Array<{ kind: string, href: string, label: string }> = []
      view.state.doc.descendants((node) => {
        if (node.type.name === MENTION_NODE_NAME) {
          mentions.push({
            kind: String(node.attrs.kind),
            href: String(node.attrs.href),
            label: String(node.attrs.label),
          })
        }
      })

      expect(mentions).toEqual([
        { kind: 'file', href: 'leapmux:file/src/ChatInput.tsx', label: 'ChatInput.tsx' },
      ])

      const chipEl = root.querySelector(`[${MENTION_CHIP_ATTR}="file"]`)
      expect(chipEl).not.toBeNull()
      expect(chipEl?.getAttribute(MENTION_HREF_ATTR)).toBe('leapmux:file/src/ChatInput.tsx')

      // Regular https link remains a standard <a> link mark, not a mention chip.
      const regularLink = root.querySelector('a[href="https://leapmux.dev"]')
      expect(regularLink).not.toBeNull()

      // computeDocStats includes the mention label via leafText.
      const stats = computeDocStats(view.state.doc)
      expect(stats.multiLine).toBe(false)
      expect(stats.text).toContain('ChatInput.tsx')

      // Serializes back cleanly to CommonMark.
      const exported = editor.action(ctx => exportMarkdown(ctx))
      expect(exported).toBe(md)
    }
    finally {
      await editor.destroy()
    }
  })

  it('treats a document with only a mention atom as non-blank and supports single-step delete and undo', async () => {
    const md = '[Agent 1](leapmux:agent/ag_1,worker=wk_1)'
    const { editor } = await createTestEditor(md)
    try {
      const view = editor.action(ctx => ctx.get(editorViewCtx))
      expect(isBlankEditorDocument(view.state.doc)).toBe(false)

      // Delete the single atomic mention node in one transaction.
      view.dispatch(view.state.tr.delete(1, 2))
      expect(isBlankEditorDocument(view.state.doc)).toBe(true)

      // Undo restores the full mention atom in one step.
      undo(view.state, view.dispatch)
      expect(isBlankEditorDocument(view.state.doc)).toBe(false)
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe(md)
    }
    finally {
      await editor.destroy()
    }
  })

  it('opens the selected chip actions from the keyboard', async () => {
    const { editor } = await createTestEditor('[app](leapmux:file/app)', { onActivateMention: vi.fn() })
    try {
      const view = editor.action(ctx => ctx.get(editorViewCtx))
      view.dispatch(view.state.tr.setSelection(NodeSelection.create(view.state.doc, 1)))
      view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'F10', shiftKey: true, cancelable: true }))
      expect(document.activeElement?.textContent).toBe('Open')
    }
    finally {
      await editor.destroy()
    }
  })

  it('opens action strip on click with Open and Remove actions, omitting Open for skill chips', async () => {
    const onActivate = vi.fn()
    const { editor, root } = await createTestEditor('[Agent 1](leapmux:agent/ag_1) [review](leapmux:skill/review)', { onActivateMention: onActivate })
    try {
      const chip = root.querySelector(`[${MENTION_CHIP_ATTR}="agent"]`) as HTMLElement
      expect(chip).not.toBeNull()

      chip.click()
      const buttons = Array.from(root.querySelectorAll('button'))
      expect(buttons.map(b => b.textContent)).toEqual(['Open', 'Remove'])

      buttons[0]!.click()
      expect(onActivate).toHaveBeenCalledWith('leapmux:agent/ag_1')

      // Skill chips omit the inert Open button and offer only Remove.
      const skillChip = root.querySelector(`[${MENTION_CHIP_ATTR}="skill"]`) as HTMLElement
      expect(skillChip).not.toBeNull()
      skillChip.click()
      const skillButtons = Array.from(root.querySelectorAll('button'))
      expect(skillButtons.map(b => b.textContent)).toEqual(['Remove'])

      // Re-open agent chip and click Remove to delete the atom.
      chip.click()
      const removeBtn = Array.from(root.querySelectorAll('button')).find(b => b.textContent === 'Remove')
      expect(removeBtn).toBeDefined()
      removeBtn!.click()
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe(' [review](leapmux:skill/review)')
    }
    finally {
      await editor.destroy()
    }
  })

  it('renders cached SVG entity icons instead of ASCII letters and never prepends icon text on DOM paste', async () => {
    const { editor, root } = await createTestEditor('[app.ts](leapmux:file/src/app.ts) [Tab 1](leapmux:tab/tb_1)')
    try {
      const view = editor.action(ctx => ctx.get(editorViewCtx))
      const fileChip = root.querySelector(`[${MENTION_CHIP_ATTR}="file"]`) as HTMLElement
      const tabChip = root.querySelector(`[${MENTION_CHIP_ATTR}="tab"]`) as HTMLElement
      expect(fileChip).not.toBeNull()
      expect(tabChip).not.toBeNull()

      const fileSvg = fileChip.querySelector(`svg[${MENTION_CHIP_ICON_ATTRIBUTE}="file"]`)
      const tabSvg = tabChip.querySelector(`svg[${MENTION_CHIP_ICON_ATTRIBUTE}="tab"]`)
      expect(fileSvg).not.toBeNull()
      expect(tabSvg).not.toBeNull()
      expect(fileChip.textContent).toBe('app.ts')
      expect(tabChip.textContent).toBe('Tab 1')

      // DOM paste of a chip containing decorative icon text inside [aria-hidden="true"] keeps clean label.
      const domParser = DOMParser.fromSchema(view.state.schema)
      const wrapper = document.createElement('div')
      const span = document.createElement('span')
      span.setAttribute(MENTION_CHIP_ATTR, 'file')
      span.setAttribute(MENTION_HREF_ATTR, 'leapmux:file/src/app.ts')
      const decorative = document.createElement('span')
      decorative.setAttribute('aria-hidden', 'true')
      decorative.textContent = 'F'
      const label = document.createElement('span')
      label.setAttribute('data-mention-label', '')
      label.textContent = 'app.ts'
      span.append(decorative, label)
      wrapper.appendChild(span)

      const parsedSlice = domParser.parseSlice(wrapper)
      const parsedNode = parsedSlice.content.firstChild?.firstChild ?? parsedSlice.content.firstChild
      expect(parsedNode?.type.name).toBe(MENTION_NODE_NAME)
      expect(parsedNode?.attrs.label).toBe('app.ts')

      // Also verify legacy/external chip DOM without data-mention-label still strips [aria-hidden="true"] icon text.
      const wrapper2 = document.createElement('div')
      const span2 = document.createElement('span')
      span2.setAttribute(MENTION_CHIP_ATTR, 'file')
      span2.setAttribute(MENTION_HREF_ATTR, 'leapmux:file/src/index.ts')
      const decorative2 = document.createElement('span')
      decorative2.setAttribute('aria-hidden', 'true')
      decorative2.textContent = 'F'
      span2.append(decorative2, document.createTextNode('index.ts'))
      wrapper2.appendChild(span2)

      const parsedSlice2 = domParser.parseSlice(wrapper2)
      const parsedNode2 = parsedSlice2.content.firstChild?.firstChild ?? parsedSlice2.content.firstChild
      expect(parsedNode2?.type.name).toBe(MENTION_NODE_NAME)
      expect(parsedNode2?.attrs.label).toBe('index.ts')
    }
    finally {
      await editor.destroy()
    }
  })

  it('serializes NodeSelection and TextSelection copies of mention atoms to canonical Markdown', async () => {
    const md = 'See [ChatInput.tsx](leapmux:file/src/ChatInput.tsx) here'
    const { editor } = await createTestEditor(md)
    try {
      const view = editor.action(ctx => ctx.get(editorViewCtx))
      let mentionPos = -1
      view.state.doc.descendants((node, pos) => {
        if (node.type.name === MENTION_NODE_NAME)
          mentionPos = pos
      })
      expect(mentionPos).toBeGreaterThan(0)

      const serializer = view.someProp('clipboardTextSerializer')
      expect(serializer).toBeTypeOf('function')

      // NodeSelection on the atomic mention node must copy as Markdown, not "".
      view.dispatch(view.state.tr.setSelection(NodeSelection.create(view.state.doc, mentionPos)))
      const nodeCopied = serializer!(view.state.selection.content(), view)
      expect(nodeCopied).toBe('[ChatInput.tsx](leapmux:file/src/ChatInput.tsx)')

      // Partial TextSelection spanning text + mention copies as Markdown.
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 1, mentionPos + 1)))
      const textCopied = serializer!(view.state.selection.content(), view)
      expect(textCopied).toBe('See [ChatInput.tsx](leapmux:file/src/ChatInput.tsx)')
    }
    finally {
      await editor.destroy()
    }
  })

  it('round-trips mentions through serializeEditorDocument, exportEditedSource, draftPersistence, paste, and Backspace', async () => {
    const draftKey = 'mention-node-roundtrip-test'
    clearDraft(draftKey)
    const initialSource = 'Check [app.ts](leapmux:file/src/app.ts)\n\n*untouched*\n'
    const { editor } = await createTestEditor(initialSource, { keepSource: true })
    try {
      const view = editor.action(ctx => ctx.get(editorViewCtx))
      const serialized = editor.action(ctx => serializeEditorDocument(ctx.get(editorViewCtx).state.doc, ctx.get(serializerCtx)))
      expect(serialized).toContain('[app.ts](leapmux:file/src/app.ts)')

      // Edit first paragraph while keepSource: true preserves the untouched second paragraph verbatim.
      view.dispatch(view.state.tr.insertText('Now ', 1))
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe('Now Check [app.ts](leapmux:file/src/app.ts)\n\n*untouched*\n')

      // Save via draftPersistence, evict cache, reload from IndexedDB, and rebuild editor.
      const draft = readDraftFromEditor(editor)
      saveDraft(draftKey, draft.content, draft.cursor)
      await flushStorageWrites()
      invalidateDraftCache(draftKey)
      const reloaded = await loadDraft(draftKey)
      expect(reloaded.content).toContain('[app.ts](leapmux:file/src/app.ts)')

      const rebuilt = await createTestEditor(reloaded.content)
      try {
        const rebuiltView = rebuilt.editor.action(ctx => ctx.get(editorViewCtx))
        const kinds: string[] = []
        rebuiltView.state.doc.descendants((node) => {
          if (node.type.name === MENTION_NODE_NAME)
            kinds.push(String(node.attrs.kind))
        })
        expect(kinds).toEqual(['file'])
        expect(rebuilt.editor.action(ctx => exportMarkdown(ctx))).toContain('[app.ts](leapmux:file/src/app.ts)')
      }
      finally {
        await rebuilt.editor.destroy()
      }

      // Paste plain-text Markdown mention link into an empty editor.
      const pasteTarget = await createTestEditor('')
      try {
        const pasteView = pasteTarget.editor.action(ctx => ctx.get(editorViewCtx))
        const event = pasteEvent({ data: { 'text/plain': 'See [main.go](leapmux:file/cmd/main.go)' } })
        pasteView.dom.dispatchEvent(event)
        expect(pasteTarget.editor.action(ctx => exportMarkdown(ctx))).toBe('See [main.go](leapmux:file/cmd/main.go)')

        // Parse <a href="leapmux:..."> DOM paste into atomic mention node.
        const aWrapper = document.createElement('div')
        const anchor = document.createElement('a')
        anchor.setAttribute('href', 'leapmux:agent/ag_42')
        anchor.textContent = 'Worker Agent'
        aWrapper.appendChild(anchor)
        const htmlSlice = DOMParser.fromSchema(pasteView.state.schema).parseSlice(aWrapper)
        pasteView.dispatch(pasteView.state.tr.replaceSelection(htmlSlice))
        expect(pasteTarget.editor.action(ctx => exportMarkdown(ctx))).toContain('[Worker Agent](leapmux:agent/ag_42)')

        // Backspace on a selected mention atom deletes it in one keystroke.
        let agentPos = -1
        pasteView.state.doc.descendants((node, pos) => {
          if (node.type.name === MENTION_NODE_NAME && node.attrs.kind === 'agent')
            agentPos = pos
        })
        expect(agentPos).toBeGreaterThan(0)
        pasteView.dispatch(pasteView.state.tr.setSelection(NodeSelection.create(pasteView.state.doc, agentPos)))
        pasteView.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true }))
        expect(pasteTarget.editor.action(ctx => exportMarkdown(ctx))).not.toContain('leapmux:agent/ag_42')

        // Backspace with caret directly after a mention atom also removes it cleanly.
        let filePos = -1
        pasteView.state.doc.descendants((node, pos) => {
          if (node.type.name === MENTION_NODE_NAME && node.attrs.kind === 'file')
            filePos = pos
        })
        expect(filePos).toBeGreaterThan(0)
        pasteView.dispatch(pasteView.state.tr.setSelection(TextSelection.create(pasteView.state.doc, filePos + 1)))
        pasteView.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true }))
        expect(pasteTarget.editor.action(ctx => exportMarkdown(ctx))).not.toContain('leapmux:file/cmd/main.go')
      }
      finally {
        await pasteTarget.editor.destroy()
      }
    }
    finally {
      clearDraft(draftKey)
      await editor.destroy()
    }
  })

  it('detects leapmux: mention links as markdown syntax on paste', () => {
    expect(hasMarkdownSyntax('see [app.ts](leapmux:file/src/app.ts)')).toBe(true)
  })
})
