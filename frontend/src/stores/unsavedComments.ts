import type { Accessor, Setter } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import { batch, createMemo, createSignal, onCleanup, untrack } from 'solid-js'

/** The text of a comment that the user has not saved, and its save. */
export interface UnsavedCommentForm {
  body: Accessor<string>
  setBody: Setter<string>
  attachments: Accessor<FileAttachment[]>
  setAttachments: Setter<FileAttachment[]>
  /** The files of a saved comment that an edit keeps. */
  keptAttachmentIds: Accessor<string[]>
  setKeptAttachmentIds: Setter<string[]>
  submitting: Accessor<boolean>
  /** Why the last request failed. */
  error: Accessor<string | undefined>
  /**
   * Sends one request, and closes the editor when it succeeds. Returns whether it succeeded.
   *
   * The state is here and not in the component that shows it, because the layout can build that component again
   * during the request. A second request during the first one is refused.
   *
   * A request that resolves to false did nothing, so the editor stays open. `failure` is the message for an error
   * without one.
   */
  run: (request: () => Promise<unknown>, failure: string) => Promise<boolean>
  /** Closes the editor and drops its text. */
  close: () => void
}

/** An unsaved comment and what it is about. */
export interface UnsavedComment<Target> extends UnsavedCommentForm {
  /** Undefined while no editor is open. */
  target: Accessor<Target | undefined>
  /** Opens the editor. Without `initial`, an open comment keeps its text, because a new selection only moves it. */
  open: (target: Target, initial?: { body: string, keptAttachmentIds?: string[] }) => void
}

export function createUnsavedComment<Target>(): UnsavedComment<Target> {
  const [target, setTarget] = createSignal<Target | undefined>()
  const [body, setBody] = createSignal('')
  const [attachments, setAttachments] = createSignal<FileAttachment[]>([])
  const [keptAttachmentIds, setKeptAttachmentIds] = createSignal<string[]>([])
  const [submitting, setSubmitting] = createSignal(false)
  const [error, setError] = createSignal<string | undefined>()
  // Changes with each open and each close. The target cannot tell two edits apart, because each one has the same target.
  let opening = 0
  const close = () => batch(() => {
    opening++
    setTarget(undefined)
    setBody('')
    setAttachments([])
    setKeptAttachmentIds([])
    setError(undefined)
  })
  return {
    target,
    open: (next, initial) => batch(() => {
      opening++
      if (initial) {
        setBody(initial.body)
        setAttachments([])
        setKeptAttachmentIds(initial.keptAttachmentIds ?? [])
      }
      setError(undefined)
      setTarget(() => next)
    }),
    body,
    setBody,
    attachments,
    setAttachments,
    keptAttachmentIds,
    setKeptAttachmentIds,
    submitting,
    error,
    run: async (request, failure) => {
      if (untrack(submitting))
        return false
      const started = opening
      // The user can close the editor during the request, and open it for something else.
      const isCurrent = () => opening === started
      batch(() => {
        setSubmitting(true)
        setError(undefined)
      })
      try {
        if (await request() === false)
          return false
        if (isCurrent())
          close()
        return true
      }
      catch (cause) {
        if (isCurrent())
          setError(cause instanceof Error ? cause.message : failure)
        return false
      }
      finally {
        setSubmitting(false)
      }
    },
    close,
  }
}

/**
 * What an unsaved comment belongs to, and with that, when it ends.
 *
 * - `new`: a comment that no Worker has. It ends with its tab. A terminal counts as a tab, also one in the quake
 *   panel. `subject` separates the comments of a tab that shows several things, such as the artifacts of a group.
 * - `edit`: the change of a saved comment. It ends with the comment. Each view of the comment shows the same edit.
 */
export type UnsavedCommentKey
  = | { kind: 'new', tabId: string, subject?: string | undefined }
    | { kind: 'edit', workerId: string, commentId: string }

function keyText(key: UnsavedCommentKey): string {
  return JSON.stringify(key.kind === 'new'
    ? [key.kind, key.tabId, key.subject ?? null]
    : [key.kind, key.workerId, key.commentId])
}

/**
 * Holds the unsaved comments outside of the components that show them. A change between the desktop and the phone
 * layout builds each tab again, and the text must survive that.
 */
export function createUnsavedComments() {
  const entries = new Map<string, { key: UnsavedCommentKey, comment: UnsavedComment<unknown>, users: number }>()

  function drop(isEnded: (key: UnsavedCommentKey) => boolean) {
    batch(() => {
      for (const [text, { key, comment }] of entries) {
        if (isEnded(key)) {
          entries.delete(text)
          comment.close()
        }
      }
    })
  }

  return {
    /** The comment of `key`. Call `release` when the component goes away. */
    acquire<Target>(key: UnsavedCommentKey): UnsavedComment<Target> {
      const text = keyText(key)
      let entry = entries.get(text)
      if (!entry) {
        entry = { key, comment: createUnsavedComment<unknown>(), users: 0 }
        entries.set(text, entry)
      }
      entry.users++
      // The key decides what the comment is about, so each user of one key expects the same target.
      return entry.comment as UnsavedComment<Target>
    },
    /** Forgets a comment that nobody shows, and that has no open editor and no request. */
    release(key: UnsavedCommentKey, comment: UnsavedCommentForm): void {
      const text = keyText(key)
      const entry = entries.get(text)
      // A comment that ended and started again is another entry.
      if (entry?.comment !== comment)
        return
      entry.users--
      if (entry.users === 0 && untrack(() => entry.comment.target() === undefined && !entry.comment.submitting()))
        entries.delete(text)
    },
    /** Ends the new comments of tabs that closed. */
    dropTabs: (tabIds: ReadonlySet<string>) => drop(key => key.kind === 'new' && tabIds.has(key.tabId)),
    /** Ends the edits of comments that the Worker deleted. */
    dropEdits: (workerId: string, commentIds: readonly string[]) =>
      drop(key => key.kind === 'edit' && key.workerId === workerId && commentIds.includes(key.commentId)),
    clear: () => drop(() => true),
  }
}

export type UnsavedComments = ReturnType<typeof createUnsavedComments>

/** The unsaved comment of `key`. A preview has no tab and so no key, and without a registry, the text ends with the component. */
export function useUnsavedComment<Target>(registry: UnsavedComments | undefined, key: Accessor<UnsavedCommentKey | undefined>): Accessor<UnsavedComment<Target>> {
  const currentKey = createMemo(key, undefined, {
    equals: (a, b) => a === b || (a !== undefined && b !== undefined && keyText(a) === keyText(b)),
  })
  return createMemo(() => {
    const current = currentKey()
    if (!registry || !current)
      return createUnsavedComment<Target>()
    const comment = registry.acquire<Target>(current)
    onCleanup(() => registry.release(current, comment))
    return comment
  })
}
