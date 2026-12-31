import type { Editor } from '@milkdown/core'
import type { Ctx } from '@milkdown/ctx'
import type { EditorView } from '@milkdown/prose/view'
import { editorViewCtx } from '@milkdown/core'
import { closeHistory } from '@milkdown/prose/history'
import { TextSelection } from '@milkdown/prose/state'
import { replaceAll } from '@milkdown/utils'
import { exportMarkdown } from '~/lib/editor/documentMarkdown'
import { MENTION_NODE_NAME } from '~/lib/editor/mentionNode'
import { formatLeapMuxMentionHref, parseLeapMuxMentionHref } from '~/lib/mentions/mentionUri'

const SINGLE_MENTION_LINK_RE = /^\[((?:\\.|[^\]\\])*)\]\((leapmux:[^\s)]+)\)$/

/**
 * Parse a single canonical `[label](leapmux:...)` string into its mention node
 * attributes, unescaping Markdown link label escapes (`\]`, `\\`, etc.).
 */
function parseMentionMarkdownToken(text: string): { kind: string, id: string, href: string, label: string } | null {
  const trimmed = text.trim()
  const match = SINGLE_MENTION_LINK_RE.exec(trimmed)
  if (!match)
    return null
  const rawLabel = match[1]!.replace(/\\([\\`*_[\]~<>&|])/g, '$1')
  const parsed = parseLeapMuxMentionHref(match[2]!)
  if (!parsed)
    return null
  try {
    const canonical = formatLeapMuxMentionHref(parsed.kind, parsed.id, parsed.params)
    return {
      kind: parsed.kind,
      id: parsed.id,
      href: canonical,
      label: rawLabel || parsed.id,
    }
  }
  catch {
    return null
  }
}

/**
 * Insert either a parsed atomic `mention` node + trailing space or literal text
 * at `pos` (or the current selection when `pos` is omitted) in one undoable
 * ProseMirror transaction.
 */
export function insertMentionOrTextAt(
  view: EditorView,
  text: string,
  opts?: { pos?: number | undefined, mode?: 'inline' | 'prepend' | undefined },
): void {
  const { state } = view
  const mode = opts?.mode ?? 'inline'
  const mentionAttrs = parseMentionMarkdownToken(text)
  const mentionType = state.schema.nodes[MENTION_NODE_NAME]

  if (mode === 'prepend') {
    const firstParagraphPos = state.doc.childCount > 0 && state.doc.firstChild?.type === state.schema.nodes.paragraph
      ? 1
      : 0
    const tr = state.tr
    if (firstParagraphPos === 0 && state.schema.nodes.paragraph) {
      const p = state.schema.nodes.paragraph.create()
      tr.insert(0, p)
    }
    const insertPos = 1
    if (mentionAttrs && mentionType) {
      const mentionNode = mentionType.create(mentionAttrs)
      tr.insert(insertPos, [mentionNode, state.schema.text(' ')])
      tr.setSelection(TextSelection.create(tr.doc, insertPos + mentionNode.nodeSize + 1))
    }
    else {
      const firstChar = tr.doc.textBetween(insertPos, Math.min(insertPos + 1, tr.doc.content.size), '', '\uFFFC')
      const needsSpace = firstChar.length > 0 && !/[\s]$/.test(text) && !/^\s/.test(firstChar)
      const insertText = needsSpace ? `${text} ` : text
      tr.insertText(insertText, insertPos)
      tr.setSelection(TextSelection.create(tr.doc, insertPos + insertText.length))
    }
    view.dispatch(closeHistory(tr).scrollIntoView())
    return
  }

  const from = opts?.pos ?? state.selection.to
  const prevChar = from > 1 ? state.doc.textBetween(Math.max(1, from - 1), from, '') : ''
  const needsLeadingSpace = prevChar.length > 0 && !/\s/.test(prevChar)

  if (mentionAttrs && mentionType) {
    const mentionNode = mentionType.create(mentionAttrs)
    const tr = state.tr
    let cursor = from
    if (needsLeadingSpace) {
      tr.insertText(' ', cursor)
      cursor += 1
    }
    tr.insert(cursor, [mentionNode, state.schema.text(' ')])
    tr.setSelection(TextSelection.create(tr.doc, cursor + mentionNode.nodeSize + 1))
    view.dispatch(closeHistory(tr).scrollIntoView())
    return
  }

  const insertText = needsLeadingSpace && !/^\s/.test(text) ? ` ${text}` : text
  const tr = state.tr.insertText(insertText, from, from)
  view.dispatch(closeHistory(tr).scrollIntoView())
}

export type EditorInsert = (text: string, mode?: 'inline' | 'prepend' | 'replaceSelection') => boolean

/** Options for setting up the ref callbacks exposed to the parent component. */
export interface EditorRefHandlersOptions {
  editor: Editor
  /** Reports the document after a programmatic `set`: see `EditorSetupOptions`. */
  onDocument: (markdown: string) => void
  /** Runs right after `replaceAll` updates ProseMirror DOM, before `onDocument`. */
  onDocumentReplaced?: () => void
  sendRef?: (send: () => void | Promise<void>) => void
  focusRef?: (focus: () => void) => void
  contentRef?: (get: () => string, set: (text: string) => boolean) => void
  insertRef?: (insert: EditorInsert) => void
  handleSend: () => void | Promise<void>
}

/**
 * Wire up the ref callbacks (`contentRef`, `sendRef`, `focusRef`) that expose
 * editor operations to the parent component.
 */
export function setupEditorRefHandlers(opts: EditorRefHandlersOptions): void {
  const { editor } = opts

  // Expose get/set content functions to parent component (e.g. for save/restore per-question text)
  opts.contentRef?.(
    () => {
      let text = ''
      try {
        text = editor.action(exportMarkdown).trim()
      }
      catch { /* editor may not be ready */ }
      return text
    },
    (text: string) => {
      try {
        editor.action(replaceAll(text))
        // The Markdown parser drops trailing blank lines. Add a paragraph
        // after a structured block so the user can continue typing below it.
        editor.action((ctx: Ctx) => {
          const view = ctx.get(editorViewCtx)
          const { doc, schema } = view.state
          const lastChild = doc.lastChild
          if (lastChild && lastChild.type !== schema.nodes.paragraph) {
            const insertPos = doc.content.size
            // The prose schema always registers `paragraph` for this editor;
            // `?.` is the type-level guard alone.
            const paragraph = schema.nodes.paragraph?.create()
            if (paragraph) {
              const tr = view.state.tr.insert(insertPos, paragraph)
              tr.setSelection(TextSelection.create(tr.doc, insertPos + 1))
              view.dispatch(tr)
            }
          }
          else {
            const endPos = doc.content.size - 1
            if (endPos > 0) {
              const tr = view.state.tr.setSelection(TextSelection.create(doc, endPos))
              view.dispatch(tr)
            }
          }
        })
        opts.onDocumentReplaced?.()
        // Report what the DOCUMENT now holds, not the argument that seeded it.
        // The two can differ: the round trip through ProseMirror turns an
        // indented code block into a fenced one and renumbers an ordered list.
        // Reporting the input made the host's mirror briefly disagree with the
        // text a send would submit -- the goal dialog opened a near-cap
        // objective showing one byte count and then changed it, with no
        // keystroke, when the debounced listener reported the real one.
        opts.onDocument(editor.action(exportMarkdown))
        return true
      }
      catch {
        return false
      }
    },
  )

  // Expose handleSend to parent component (e.g. for external send button)
  opts.sendRef?.(opts.handleSend)

  // Expose focus function to parent component (e.g. for tab selection)
  opts.focusRef?.(() => {
    try {
      editor.action((ctx: Ctx) => {
        ctx.get(editorViewCtx).focus()
      })
    }
    catch { /* editor may not be ready */ }
  })

  opts.insertRef?.((text, mode) => {
    try {
      editor.action((ctx: Ctx) => {
        const view = ctx.get(editorViewCtx)
        if (mode === 'replaceSelection') {
          // Insert the exact text at the saved selection, without the spacing used for mentions.
          view.dispatch(closeHistory(view.state.tr.insertText(text)).scrollIntoView())
        }
        else {
          view.focus()
          insertMentionOrTextAt(view, text, { mode })
        }
      })
      return true
    }
    catch {
      return false
    }
  })
}
