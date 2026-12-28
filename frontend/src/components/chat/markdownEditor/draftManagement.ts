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
}

/**
 * Read the document of the editor and save it as a draft.
 *
 * When `options.dirty === false` and a verified cached draft exists for
 * `draftKey`, skip `serializeEditorDocument` and persist only when the cursor
 * actually moved on a non-empty draft. When the cache evicted the key, fall
 * back to `serializeEditorDocument` so a non-empty editor is never saved as `''`.
 */
export function saveDraftFromEditor(
  editor: Editor,
  draftKey: string,
  metadata?: readonly DraftMetadataRecord[],
  options?: SaveDraftFromEditorOptions,
): void {
  if (options?.dirty === false) {
    const cached = getCachedDraft(draftKey)
    if (cached !== undefined) {
      const cursor = editor.action((ctx: Ctx) => ctx.get(editorViewCtx).state.selection.from)
      // An empty cached draft stores `cursor: -1`, while ProseMirror places the
      // selection at position `1` inside the empty `<p>`. Treat that default
      // position as unchanged so clean switches off empty drafts do no storage I/O.
      const cursorUnchanged = cached.cursor === cursor || (cached.content === '' && cached.cursor === -1)
      if (cursorUnchanged)
        return
      saveDraft(draftKey, cached.content, cursor, metadata)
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
 *
 * `onAsyncStart`, when supplied, runs synchronously only on an async cache miss
 * before `read(draftKey)` resolves, so callers probe `tryReadSync` once.
 */
export function createDraftSwapper(
  read: (key: string) => Promise<Draft> = loadDraft,
  tryReadSync?: (key: string) => Draft | undefined,
): (draftKey: string | null, apply: (draft: Draft) => void, onAsyncStart?: () => void) => Promise<void> {
  let token = 0
  return (draftKey, apply, onAsyncStart) => {
    const mine = ++token
    const syncDraft = draftKey === null
      ? EMPTY_DRAFT
      : tryReadSync?.(draftKey)
    if (syncDraft !== undefined) {
      try {
        apply(syncDraft)
        return Promise.resolve()
      }
      catch (error) {
        return Promise.reject(error)
      }
    }
    onAsyncStart?.()
    return read(draftKey as string).then((draft) => {
      // A later swap won. Replacing the document now would install an older key's
      // prose over the one the user is looking at.
      if (mine !== token)
        return
      apply(draft)
    })
  }
}

export { clearDraft }
