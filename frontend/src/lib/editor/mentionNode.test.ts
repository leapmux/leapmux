import { editorViewCtx } from '@milkdown/core'
import { undo } from '@milkdown/prose/history'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { buildEditor, computeDocStats } from '~/components/chat/markdownEditor/editorSetup'
import { exportMarkdown, isBlankEditorDocument } from '~/lib/editor/documentMarkdown'
import { hasMarkdownSyntax } from '~/lib/editor/inputPlugins'
import { MENTION_CHIP_ATTR, MENTION_HREF_ATTR, MENTION_NODE_NAME } from './mentionNode'

async function createTestEditor(initialContent: string, onActivateMention?: (href: string) => void) {
  const root = document.createElement('div')
  document.body.appendChild(root)
  const editor = await buildEditor({
    editorRoot: root,
    initialContent,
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
    ...(onActivateMention ? { getOnActivateMention: () => onActivateMention } : {}),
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

  it('opens action strip on click with Open and Remove actions', async () => {
    const onActivate = vi.fn()
    const { editor, root } = await createTestEditor('[Agent 1](leapmux:agent/ag_1)', onActivate)
    try {
      const chip = root.querySelector(`[${MENTION_CHIP_ATTR}="agent"]`) as HTMLElement
      expect(chip).not.toBeNull()

      chip.click()
      const buttons = Array.from(root.querySelectorAll('button'))
      expect(buttons.map(b => b.textContent)).toEqual(['Open', 'Remove'])

      buttons[0]!.click()
      expect(onActivate).toHaveBeenCalledWith('leapmux:agent/ag_1')

      // Re-open and click Remove to delete the atom.
      chip.click()
      const removeBtn = Array.from(root.querySelectorAll('button')).find(b => b.textContent === 'Remove')
      expect(removeBtn).toBeDefined()
      removeBtn!.click()
      expect(editor.action(ctx => exportMarkdown(ctx))).toBe('')
    }
    finally {
      await editor.destroy()
    }
  })

  it('detects leapmux: mention links as markdown syntax on paste', () => {
    expect(hasMarkdownSyntax('see [app.ts](leapmux:file/src/app.ts)')).toBe(true)
  })
})
