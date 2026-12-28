import { createStore, reconcile } from 'solid-js/store'
import { onAccountDataDeleted } from '~/lib/browserStorage'

export type EditorInsertMode = 'block' | 'inline'

export interface EditorRef {
  get: () => string
  set: (value: string) => boolean | void
  focus: () => void
  insert: (text: string) => void
  /**
   * Whether this composer accepts input at all. A thunk, not a boolean: a
   * subagent tab starts out on its provider plugin's guess and flips once the
   * worker's authoritative `acceptsMessages` hydrates.
   *
   * The EDITOR declares this, rather than each writer looking the tab up,
   * because the registry is the only route to a composer -- so refusing here is
   * what makes a write to a read-only one impossible rather than merely
   * unusual. A read-only subagent's composer is mounted and registered like any
   * other (it is disabled, not absent), so without this every writer would land
   * text in it, and the draft layer would persist that text under the
   * subagent's own key where it survives a reload.
   */
  writable: () => boolean
}

const registry = new Map<string, EditorRef>()
const [registryVersions, setRegistryVersions] = createStore<Record<string, number>>({})
/** Pending inserts to flush when an editor ref is registered. */
const pendingInserts = new Map<string, PendingInsert[]>()

// The text belongs to an editor of the account.
onAccountDataDeleted(() => {
  pendingInserts.clear()
  setRegistryVersions(reconcile({}))
})

interface PendingInsert {
  text: string
  mode: EditorInsertMode
  options: InsertOptions
}

interface InsertOptions {
  /** Recheck that the requested input still belongs in this editor. */
  canInsert?: () => boolean
  /**
   * Called when the flush DROPS this entry, because the editor turned out to
   * refuse input. Queueing happens before the destination can answer, so the
   * drop is the only moment the caller learns its target was wrong -- and
   * without a hook the user's text vanished with no message and no fallback.
   */
  onDropped?: (reason: 'unavailable' | 'read-only') => void
}

/**
 * A ref whose writes are dropped while the editor refuses input, but whose reads
 * and focus still work.
 *
 * The registry STORES this, so every route to a composer is guarded by
 * construction. Direct writes and queued delivery read the same guarded handle.
 */
function guarded(ref: EditorRef): EditorRef {
  return {
    get: ref.get,
    focus: ref.focus,
    writable: ref.writable,
    set: value => ref.writable() && ref.set(value),
    insert: (text) => {
      if (ref.writable())
        ref.insert(text)
    },
  }
}

/** Compute the separator to join `text` after `current` content. */
export function computeSeparator(current: string, mode: EditorInsertMode): string {
  if (!current)
    return ''
  if (mode === 'block')
    return '\n\n'
  return current.endsWith('\n')
    ? ''
    : ' '
}

export function registerEditorRef(agentId: string, ref: EditorRef): () => void {
  const editor: EditorRef = guarded({
    ...ref,
    writable: () => registry.get(agentId) === editor && ref.writable(),
  })
  registry.set(agentId, editor)
  setRegistryVersions(agentId, v => (v ?? 0) + 1)
  const release = () => {
    if (registry.get(agentId) === editor)
      unregisterEditorRef(agentId)
  }
  // Registration publishes a fully restored draft. Apply its queued text
  // before a control prompt, queue edit, or tab change can replace that draft.
  const pending = pendingInserts.get(agentId)
  if (!pending)
    return release
  pendingInserts.delete(agentId)
  if (!editor.writable()) {
    for (const { options } of pending)
      options.onDropped?.('read-only')
    return release
  }
  const accepted = pending.filter(({ options }) => {
    if (options.canInsert?.() !== false)
      return true
    options.onDropped?.('unavailable')
    return false
  })
  if (accepted.length > 0 && !appendToDraft(editor, accepted)) {
    for (const { options } of accepted)
      options.onDropped?.('unavailable')
  }
  return release
}

export function unregisterEditorRef(agentId: string): void {
  if (registry.delete(agentId))
    setRegistryVersions(agentId, v => (v ?? 0) + 1)
}

export function getEditorRef(agentId: string): EditorRef | undefined {
  void registryVersions[agentId]
  return registry.get(agentId)
}

/**
 * What `insertIntoAgentEditor` did with the text.
 *
 * - `inserted` means the editor accepted the text.
 * - `queued` means the editor has yet to register a ready draft.
 * - `refused` means the destination policy or editor rejected the insertion.
 */
export type InsertOutcome = 'inserted' | 'queued' | 'refused'

/**
 * Insert text into a registered editor or queue it until its draft is ready.
 * The caller activates the tab after this returns so registration can see
 * any text that activation needs to deliver.
 */
export function insertIntoAgentEditor(
  agentId: string,
  text: string,
  mode: EditorInsertMode = 'block',
  options: InsertOptions = {},
): InsertOutcome {
  if (options.canInsert?.() === false)
    return 'refused'
  const ref = registry.get(agentId)
  if (ref === undefined) {
    const pending = pendingInserts.get(agentId) ?? []
    pending.push({ text, mode, options })
    pendingInserts.set(agentId, pending)
    return 'queued'
  }
  return appendToDraft(ref, [
    { text, mode },
  ])
    ? 'inserted'
    : 'refused'
}

function appendToDraft(ref: EditorRef, inserts: readonly Pick<PendingInsert, 'text' | 'mode'>[]): boolean {
  if (!ref.writable())
    return false
  let draft = ref.get()
  for (const { text, mode } of inserts)
    draft += computeSeparator(draft, mode) + text
  if (ref.set(draft) === false)
    return false
  if (ref.writable())
    ref.focus()
  return true
}
