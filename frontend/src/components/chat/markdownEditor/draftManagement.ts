import type { Editor } from '@milkdown/core'
import type { Ctx } from '@milkdown/ctx'
import type { Draft, DraftMetadataRecord } from '~/lib/editor/draftPersistence'
import { editorViewCtx, serializerCtx } from '@milkdown/core'
import { TextSelection } from '@milkdown/prose/state'
import { serializeEditorDocument } from '~/lib/editor/documentMarkdown'
import { clearDraft, getCachedDraft, loadDraft, saveDraft } from '~/lib/editor/draftPersistence'

/**
 * Restore a saved cursor position in a ProseMirror editor view.  If the saved
 * position is beyond the document (e.g. the cursor was in a trailing empty
 * paragraph that the markdown parser didn't recreate), re-insert an empty
 * paragraph after a trailing blockquote so the cursor lands outside it.
 */
export function restoreCursor(editor: Editor, savedCursor: number): void {
  editor.action((ctx: Ctx) => {
    const view = ctx.get(editorViewCtx)
    const { doc, schema } = view.state
    const maxPos = doc.content.size - 1

    if (savedCursor > maxPos && doc.lastChild?.type.name === 'blockquote') {
      const insertPos = doc.content.size
      // The prose schema always registers `paragraph` for this editor; `?.` is
      // the type-level guard alone.
      const paragraph = schema.nodes.paragraph?.create()
      if (paragraph) {
        const tr = view.state.tr.insert(insertPos, paragraph)
        tr.setSelection(TextSelection.create(tr.doc, insertPos + 1))
        view.dispatch(tr)
      }
      return
    }

    const pos = savedCursor >= 0
      ? Math.min(savedCursor, maxPos)
      : maxPos
    if (pos > 0) {
      const tr = view.state.tr.setSelection(TextSelection.create(doc, pos))
      view.dispatch(tr)
    }
  })
}

/**
 * Serialize the current ProseMirror document and read the cursor position.
 * The cursor position allows {@link restoreCursor} to reconstruct trailing empty
 * paragraphs that the markdown parser strips.
 *
 * Throws when the editor cannot answer, for example while it is mid-teardown.
 */
export function readDraftFromEditor(editor: Editor): Draft {
  return editor.action((ctx: Ctx) => {
    const serializer = ctx.get(serializerCtx)
    const view = ctx.get(editorViewCtx)
    const raw = serializeEditorDocument(view.state.doc, serializer)
    return {
      content: typeof raw === 'string'
        ? raw.trim()
        : '',
      cursor: view.state.selection.from,
    }
  })
}

export interface SaveDraftFromEditorOptions {
  /** False when no ProseMirror document edit occurred since the last load or save. */
  dirty?: boolean
  /** Verified text for `draftKey` when the document is clean. */
  lastKnownContent?: string | undefined
  /** Cursor corresponding to `lastKnownContent` when the document is clean. */
  lastKnownCursor?: number | undefined
}

/**
 * Read the document of the editor and save it as a draft.
 *
 * When `options.dirty === false` and verified cached or `lastKnownContent` text
 * is available for `draftKey`, skip `serializeEditorDocument` and persist only
 * when the cursor or metadata changed. When the cache evicted the key and no
 * `lastKnownContent` is supplied, fall back to `serializeEditorDocument` so a
 * non-empty editor is never saved as `''`.
 */
export function saveDraftFromEditor(
  editor: Editor,
  draftKey: string,
  metadata?: readonly DraftMetadataRecord[],
  options?: SaveDraftFromEditorOptions,
): void {
  if (options?.dirty === false) {
    const cached = getCachedDraft(draftKey)
    const knownContent = cached?.content ?? options.lastKnownContent
    if (knownContent !== undefined) {
      const cursor = editor.action((ctx: Ctx) => ctx.get(editorViewCtx).state.selection.from)
      const knownCursor = cached?.cursor ?? options.lastKnownCursor
      const hasMetadata = metadata !== undefined && metadata.length > 0
      if (knownCursor === cursor && !hasMetadata)
        return
      saveDraft(draftKey, knownContent, cursor, metadata)
      return
    }
  }
  const { content, cursor } = readDraftFromEditor(editor)
  saveDraft(draftKey, content, cursor, metadata)
}

/** The document an editor shows for a key that has no saved draft. */
const EMPTY_DRAFT: Draft = { content: '', cursor: -1 }

/**
 * Build the draft-key swapper for ONE editor.
 *
 * A swap reads the incoming key's draft and then replaces the document with it.
 * When `tryReadSync` hits, the swap bumps the same generation token and applies
 * synchronously, superseding any earlier in-flight async read.
 *
 * `apply` is per swap because it closes over the editor instance and the
 * content-change handler that were current when the swap STARTED. A null key
 * means "no draft to restore", which shows an empty document.
 */
export function createDraftSwapper(
  read: (key: string) => Promise<Draft> = loadDraft,
  tryReadSync?: (key: string) => Draft | undefined,
): (draftKey: string | null, apply: (draft: Draft) => void) => Promise<void> {
  let token = 0
  return (draftKey, apply) => {
    const mine = ++token
    if (draftKey === null) {
      try {
        apply(EMPTY_DRAFT)
        return Promise.resolve()
      }
      catch (error) {
        return Promise.reject(error)
      }
    }
    const syncDraft = tryReadSync?.(draftKey)
    if (syncDraft !== undefined) {
      try {
        apply(syncDraft)
        return Promise.resolve()
      }
      catch (error) {
        return Promise.reject(error)
      }
    }
    return read(draftKey).then((draft) => {
      // A later swap won. Replacing the document now would install an older key's
      // prose over the one the user is looking at.
      if (mine !== token)
        return
      apply(draft)
    })
  }
}

export { clearDraft }
