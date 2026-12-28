import type { Editor } from '@milkdown/core'
import type { Ctx } from '@milkdown/ctx'
import type { TrailingDebounced } from '~/lib/debounce'
import type { Draft, DraftMetadataRecord } from '~/lib/editor/draftPersistence'
import { editorViewCtx, serializerCtx } from '@milkdown/core'
import { TextSelection } from '@milkdown/prose/state'
import { replaceAll } from '@milkdown/utils'
import { createEffect, createSignal, on, onCleanup, untrack } from 'solid-js'
import {
  hasStorageAccount,
  onAsyncKeyInvalidated,
  onBeforeStorageFlush,
  onStorageAccountChange,
  onStorageChanged,
  PREFIX_EDITOR_DRAFT,
  storageAccountId,
} from '~/lib/browserStorage'
import { serializeEditorDocument } from '~/lib/editor/documentMarkdown'
import { clearDraft, getCachedDraft, loadDraft, onDraftCleared, saveDraft } from '~/lib/editor/draftPersistence'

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

export interface DraftSessionOptions {
  /** Current Milkdown editor instance, or undefined before mount or after teardown. */
  getEditor: () => Editor | undefined
  /** Reactive draft key accessor (undefined when the host has no draft scope). */
  getDraftKey: () => string | undefined
  /** Reactive visibility accessor (false when the enclosing host pane is hidden). */
  isActive: () => boolean
  /** Optional metadata preparation hook before loading an uncached draft. */
  getPrepareDraft?: () => ((key: string) => Promise<void>) | undefined
  /** Synchronous readiness check matching `getPrepareDraft`. */
  isDraftReadySync?: (key: string) => boolean
  /** Optional metadata records attached to saved drafts for `key`. */
  getMetadataRecords?: (key: string) => readonly DraftMetadataRecord[] | undefined
  /** Callback prop getters captured at swap start (tied to that swap's target). */
  getOnDraftKeyChanged?: () => ((key: string | null) => void) | undefined
  getOnDocumentDraftReady?: () => ((key: string | null) => void) | undefined
  /** Flush Milkdown's debounced markdown listener when hiding or unmounting an unscoped editor. */
  flushMarkdownFallback?: (editor: Editor) => void
  /** Called right before a swap replaces the document (clear queued focus, close popovers). */
  onBeforeSwap?: () => void
  /** Called when `isActive` transitions to `false` (close popovers). */
  onHide?: () => void
  /**
   * Called inside the swap's apply `try` block right after the editor document
   * and session flags update (`prevDraftKey`, `docDirty`, `invalidatedByPeer`).
   */
  onDraftApplied?: (editor: Editor, draft: Draft, key: string | null) => void
  /** Called after `loading()` returns to `false` and ready callbacks fire. */
  onSwapSettled?: (key: string | null) => void
  /** Called when applying or loading a draft fails. */
  onSwapError?: (error: unknown, phase: 'apply' | 'load') => void
  /** Injectable editor and persistence operations for unit tests without mounting Milkdown. */
  applyDraftToEditor?: (editor: Editor, draft: Draft) => void
  replaceEditorContent?: (editor: Editor, content: string) => void
  readDraft?: (key: string) => Promise<Draft>
  readCachedDraft?: (key: string) => Draft | undefined
  saveEditorDraft?: typeof saveDraftFromEditor
  readEditorDraft?: typeof readDraftFromEditor
  persistDraft?: typeof saveDraft
}

export interface DraftSession {
  /** True while an asynchronous cache-miss draft swap is in flight. */
  loading: () => boolean
  /** Shared debounce slot populated by `buildEditor` and cancelled on swaps, hides, and peer invalidations. */
  saveDebounce: { current: TrailingDebounced | undefined }
  /** Key whose document the editor currently holds (`undefined` before mount, `null` when unscoped). */
  currentKey: () => string | null | undefined
  /** True when the mounted document key matches the current reactive `getDraftKey()`. */
  matchesTargetKey: () => boolean
  /** Draft key for Milkdown's debounced autosave, or `undefined` when persistence is blocked. */
  getDocumentDraftKey: () => string | undefined
  /** Metadata records for `key`, defaulting to an empty array. */
  getMetadataRecords: (key: string) => readonly DraftMetadataRecord[]
  /** Load the initial draft before constructing the Milkdown editor. */
  loadInitial: (key: string | undefined) => Promise<Draft>
  /**
   * Bind `editor` to `initialDraftKey` after `buildEditor` resolves, running a
   * swap if `getDraftKey()` changed while `buildEditor` was pending. Returns
   * `null` if the session was disposed before completion.
   */
  bindInitialMount: (
    editor: Editor,
    initialDraftKey: string | undefined,
    initialDraft: Draft,
    onReplacementApplied?: (editor: Editor, draft: Draft) => void,
  ) => Promise<Draft | null>
  /** Record initial dirty state after mount seeding and cursor restoration finish. */
  finishInitialMount: (seededDirty: boolean) => void
  /** Mark a user-initiated document transaction (`onDocTransaction`). */
  markUserEdit: () => void
  /** Clear dirty state after Milkdown's debounced markdown emit for unscoped editors (`onDocument`). */
  onDocumentEmitted: () => void
  /** Clear dirty state after debounced autosave completes (`onDraftSaved`). */
  markSaved: () => void
  /** Reset dirty and invalidation flags and cancel pending debounce after a send clears the editor. */
  markCleared: () => void
  /** Persist the current editor document for `key` if all account, invalidation, and loading guards allow it. */
  persistForKey: (key: string, updateMetadata?: () => void) => boolean
  /**
   * Unsubscribe storage listeners, cancel pending debounce, mark disposed, and
   * persist the outgoing document once. Idempotent and also registered via `onCleanup`.
   */
  dispose: () => void
}

/**
 * Own one `MarkdownEditor`'s draft lifecycle: account fencing, dirty and
 * peer-invalidation tracking, storage and flush subscriptions, outgoing draft
 * persistence, and reactive draft-key / visibility swaps.
 *
 * Centralizing these interlocking flags and listeners in one Solid-aware unit
 * prevents persistence paths from drifting on account, loading, or peer
 * invalidation guards, and makes the lifecycle directly unit-testable without
 * mounting Milkdown.
 */
export function createDraftSession(opts: DraftSessionOptions): DraftSession {
  const readDraftImpl = opts.readDraft ?? loadDraft
  const readCachedDraftImpl = opts.readCachedDraft ?? getCachedDraft
  const saveEditorDraftImpl = opts.saveEditorDraft ?? saveDraftFromEditor
  const readEditorDraftImpl = opts.readEditorDraft ?? readDraftFromEditor
  const persistDraftImpl = opts.persistDraft ?? saveDraft
  const replaceEditorContentImpl = opts.replaceEditorContent ?? ((editor: Editor, content: string) => {
    editor.action(replaceAll(content))
  })
  const applyDraftToEditorImpl = opts.applyDraftToEditor ?? ((editor: Editor, draft: Draft) => {
    replaceEditorContentImpl(editor, draft.content)
    restoreCursor(editor, draft.cursor)
  })

  const [loading, setLoading] = createSignal(false)
  const saveDebounce: { current: TrailingDebounced | undefined } = { current: undefined }
  const mountedAccount = storageAccountId()
  let accountChanged = false
  let disposed = false
  let docDirty = false
  let invalidatedByPeer = false
  // The key whose document the editor holds. Undefined before the first effect
  // run, and null when that document has no draft. It moves only when a replace
  // lands, so the debounced save, every swap save, and the save at unmount write
  // under the key that owns the text on screen.
  let prevDraftKey: string | null | undefined

  const canPersistForMountedAccount = () =>
    !accountChanged && storageAccountId() === mountedAccount && hasStorageAccount()

  const getMetadataRecords = (key: string): readonly DraftMetadataRecord[] =>
    untrack(() => opts.getMetadataRecords?.(key)) ?? []

  const loadPreparedDraft = async (key: string): Promise<Draft> => {
    await untrack(() => opts.getPrepareDraft?.()?.(key))
    return readDraftImpl(key)
  }

  const tryReadDraftSync = (key: string): Draft | undefined => {
    const cached = readCachedDraftImpl(key)
    if (cached === undefined)
      return undefined
    const prepare = untrack(() => opts.getPrepareDraft?.())
    if (prepare && untrack(() => opts.isDraftReadySync?.(key)) !== true)
      return undefined
    return cached
  }

  // Owns the generation token that drops a read a newer swap superseded. See
  // `createDraftSwapper` for why the token lives there and not in the component.
  const swapDraft = createDraftSwapper(loadPreparedDraft, tryReadDraftSync)

  const persistOutgoingDraft = (outgoingDirty: boolean, flushMarkdownFallback: boolean) => {
    const editor = opts.getEditor()
    if (!editor || untrack(loading))
      return
    if (prevDraftKey) {
      if (!canPersistForMountedAccount() || invalidatedByPeer)
        return
      try {
        saveEditorDraftImpl(editor, prevDraftKey, getMetadataRecords(prevDraftKey), { dirty: outgoingDirty })
      }
      catch { /* editor may not be ready */ }
    }
    else if (flushMarkdownFallback && opts.flushMarkdownFallback) {
      // Flush Milkdown's debounced markdown listener before destroying or hiding
      // the editor so hosts without IndexedDB draft persistence (such as the
      // launcher) do not lose edits typed right before an unmount or hide.
      try {
        opts.flushMarkdownFallback(editor)
      }
      catch { /* editor may not be ready */ }
    }
  }

  const flushPendingDraftOnHide = () => {
    if (!docDirty || !opts.getEditor() || untrack(loading))
      return
    const outgoingDirty = docDirty
    docDirty = false
    saveDebounce.current?.cancel()
    persistOutgoingDraft(outgoingDirty, true)
  }

  const unsubAccount = onStorageAccountChange(() => {
    accountChanged = true
    saveDebounce.current?.cancel()
  })
  const unsubInvalidated = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (logicalKey) => {
    const key = logicalKey.slice(PREFIX_EDITOR_DRAFT.length)
    if (prevDraftKey === key && (!untrack(opts.isActive) || !docDirty)) {
      invalidatedByPeer = true
      saveDebounce.current?.cancel()
    }
  })
  const unsubStorage = onStorageChanged((storedKeys) => {
    if (storedKeys === null && prevDraftKey && (!untrack(opts.isActive) || !docDirty)) {
      invalidatedByPeer = true
      saveDebounce.current?.cancel()
    }
  })
  const unsubCleared = onDraftCleared((key) => {
    if (!untrack(opts.isActive) && prevDraftKey === key) {
      invalidatedByPeer = true
      saveDebounce.current?.cancel()
    }
  })
  const unsubBeforeFlush = onBeforeStorageFlush(flushPendingDraftOnHide)

  const dispose = () => {
    if (disposed)
      return
    disposed = true
    unsubAccount()
    unsubInvalidated()
    unsubStorage()
    unsubCleared()
    unsubBeforeFlush()
    saveDebounce.current?.cancel()
    // Save the document on screen under the key that owns it. `prevDraftKey`
    // states that key. `getDraftKey()` does not: during disposal (such as an
    // account change, dialog close, or layout teardown) the reactive getters
    // (`props.draftKey`) may already reflect a newer focus, and a key change
    // whose read has not landed also leaves the OUTGOING document on screen
    // while the props specify the incoming key.
    persistOutgoingDraft(docDirty, true)
  }
  onCleanup(dispose)

  const runDraftSwap = (newDraftKey: string | null, saveOutgoing: boolean) => {
    const swapTarget = opts.getEditor()
    if (!swapTarget)
      return
    const outgoingDirty = docDirty
    docDirty = false
    saveDebounce.current?.cancel()
    if (saveOutgoing)
      persistOutgoingDraft(outgoingDirty, false)

    // Close popovers and clear queued focus BEFORE the document is replaced.
    // Popovers hold absolute positions into the OUTGOING document, and this
    // component is reused across draft keys, so a popover left open would act
    // on a document its positions no longer describe.
    opts.onBeforeSwap?.()

    // Load the draft for the new key and replace the editor content.
    //
    // `prevDraftKey` MOVES WITH THE DOCUMENT, inside `apply` below, never here.
    // It identifies the key whose text the editor holds, and the read may be
    // asynchronous -- so until it lands the editor still shows the OUTGOING
    // key's prose. Moving the pointer up front made a second swap arriving
    // during this read save that outgoing prose under the incoming key, which
    // destroys the incoming key's saved draft.
    //
    // Capture `onDraftKeyChanged` and `onDocumentDraftReady` at swap start
    // (their callbacks are tied to this swap's target).
    const notifyDraftKeyChanged = untrack(() => opts.getOnDraftKeyChanged?.())
    const notifyDocumentDraftReady = untrack(() => opts.getOnDocumentDraftReady?.())
    void swapDraft(
      newDraftKey,
      (draft) => {
        // The component may have unmounted while the draft read was in flight.
        // Continuing here would dispatch into a destroyed ProseMirror view,
        // re-arm the save debounce, and hand a dead editor to the host.
        if (disposed)
          return
        try {
          applyDraftToEditorImpl(swapTarget, draft)
          docDirty = false
          invalidatedByPeer = false
          prevDraftKey = newDraftKey
          opts.onDraftApplied?.(swapTarget, draft, newDraftKey)
        }
        catch (error) {
          opts.onSwapError?.(error, 'apply')
          return
        }
        setLoading(false)
        // `notifyDraftKeyChanged` MUST follow `replaceAll`: `AgentEditorPanel`
        // uses it to inject pending queue-edit text into the editor, which an
        // earlier call would have wiped immediately on `replaceAll`.
        notifyDraftKeyChanged?.(newDraftKey)
        notifyDocumentDraftReady?.(newDraftKey)
        opts.onSwapSettled?.(newDraftKey)
      },
      () => {
        setLoading(true)
        notifyDocumentDraftReady?.(null)
      },
    ).catch((error: unknown) => {
      if (disposed || (untrack(opts.getDraftKey) ?? null) !== newDraftKey)
        return
      opts.onSwapError?.(error, 'load')
    })
  }

  // Swap editor content when the effective draft key changes. This covers
  // agent switches, control-request switches, and per-question draft scopes.
  // Deferred so initial mount stays owned by `bindInitialMount` (even when the
  // editor reference is already available before the first effect flush).
  createEffect(on(
    opts.getDraftKey,
    (newDraftKeyRaw) => {
      runDraftSwap(newDraftKeyRaw ?? null, !invalidatedByPeer)
    },
    { defer: true },
  ))

  // Flush dirty drafts and close popovers when hidden; reload without writing
  // stale prose back over IndexedDB if the retained draft was invalidated while hidden.
  createEffect(on(
    opts.isActive,
    (active, wasActive) => {
      if (!active) {
        opts.onHide?.()
        saveDebounce.current?.cancel()
        flushPendingDraftOnHide()
        return
      }
      if (wasActive === false && invalidatedByPeer && opts.getEditor() && prevDraftKey !== undefined) {
        const targetKey = untrack(opts.getDraftKey) ?? null
        // When `active` and `draftKey` change in the same flush (e.g. hidden A
        // directly to active B), leave `invalidatedByPeer` intact so `on(getDraftKey)`
        // skips saving stale outgoing A and loads B instead of reloading A.
        if (targetKey === prevDraftKey)
          runDraftSwap(targetKey, false)
      }
    },
    { defer: true },
  ))

  return {
    loading,
    saveDebounce,
    currentKey: () => prevDraftKey,
    matchesTargetKey: () => (prevDraftKey ?? null) === (untrack(opts.getDraftKey) ?? null),
    getDocumentDraftKey: () => (
      canPersistForMountedAccount() && untrack(opts.isActive) && !invalidatedByPeer && !untrack(loading)
        ? (prevDraftKey ?? undefined)
        : undefined
    ),
    getMetadataRecords,
    loadInitial: (key) => {
      if (!key)
        return Promise.resolve(EMPTY_DRAFT)
      return loadPreparedDraft(key)
    },
    async bindInitialMount(editor, initialDraftKey, initialDraft, onReplacementApplied) {
      if (disposed)
        return null
      // `buildEditor` was handed `initialDraft`, so THIS is the key whose document
      // the editor holds. It moves again below only if a replace actually lands.
      prevDraftKey = initialDraftKey ?? null
      // A one-time snapshot ON PURPOSE: the question is which key the editor
      // should be showing at the instant the build finished, and the swap effect
      // owns every change after that.
      const initialReadyDraftKey = untrack(opts.getDraftKey)
      let readyDraft = initialDraft
      if (initialReadyDraftKey !== initialDraftKey) {
        // THROUGH THE SWAPPER, like every other document replacement. The key
        // changed while `buildEditor` was pending, and the swap effect may already
        // be reading for a THIRD key -- so this replace has to take a token too,
        // or the mount's older prose lands last. Routing it here is also what
        // makes `createDraftSwapper`'s stated invariant true.
        await swapDraft(initialReadyDraftKey ?? null, (draft) => {
          // The read is another await, so it re-opens the window the check above
          // closed: dispatching into an editor `onCleanup` already destroyed
          // throws out of ProseMirror as an unhandled rejection.
          if (disposed)
            return
          readyDraft = draft
          replaceEditorContentImpl(editor, draft.content)
          docDirty = false
          prevDraftKey = initialReadyDraftKey ?? null
          onReplacementApplied?.(editor, draft)
        })
        if (disposed)
          return null
      }
      return readyDraft
    },
    finishInitialMount(seededDirty) {
      docDirty = seededDirty
      invalidatedByPeer = false
    },
    markUserEdit() {
      if (!untrack(loading)) {
        docDirty = true
        invalidatedByPeer = false
      }
    },
    onDocumentEmitted() {
      if (!prevDraftKey)
        docDirty = false
    },
    markSaved() {
      docDirty = false
    },
    markCleared() {
      docDirty = false
      invalidatedByPeer = false
      saveDebounce.current?.cancel()
    },
    persistForKey(key, updateMetadata) {
      const editor = opts.getEditor()
      // Intentionally does NOT reject on `loading()`: while an incoming key's
      // read is pending, the editor still displays `prevDraftKey`'s outgoing
      // document, so callers asking for `prevDraftKey` may persist it while
      // callers asking for the incoming key are rejected by `prevDraftKey !== key`.
      if (disposed || !editor || prevDraftKey !== key
        || !canPersistForMountedAccount() || invalidatedByPeer) {
        return false
      }
      let draft: Draft
      try {
        draft = readEditorDraftImpl(editor)
      }
      catch {
        return false
      }
      updateMetadata?.()
      persistDraftImpl(key, draft.content, draft.cursor, getMetadataRecords(key))
      docDirty = false
      return true
    },
    dispose,
  }
}

export { clearDraft }
