import type { Accessor, Setter } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import { batch, createMemo, createSignal, onCleanup } from 'solid-js'

/** The text of a comment that the user has not saved. `Target` is what the comment is about. */
export interface UnsavedComment<Target> {
  /** Undefined while no editor is open. */
  target: Accessor<Target | undefined>
  setTarget: Setter<Target | undefined>
  body: Accessor<string>
  setBody: Setter<string>
  attachments: Accessor<FileAttachment[]>
  setAttachments: Setter<FileAttachment[]>
  /** The files of a saved comment that an edit keeps. */
  keptAttachmentIds: Accessor<string[]>
  setKeptAttachmentIds: Setter<string[]>
  submitting: Accessor<boolean>
  setSubmitting: Setter<boolean>
  error: Accessor<string | undefined>
  setError: Setter<string | undefined>
  /** Closes the editor and drops its text. */
  close: () => void
}

/** What an editor needs of an unsaved comment. */
export type UnsavedCommentContent = Pick<UnsavedComment<unknown>, 'body' | 'setBody' | 'attachments' | 'setAttachments'>

function createUnsavedComment<Target>(): UnsavedComment<Target> {
  const [target, setTarget] = createSignal<Target | undefined>()
  const [body, setBody] = createSignal('')
  const [attachments, setAttachments] = createSignal<FileAttachment[]>([])
  const [keptAttachmentIds, setKeptAttachmentIds] = createSignal<string[]>([])
  const [submitting, setSubmitting] = createSignal(false)
  const [error, setError] = createSignal<string | undefined>()
  return {
    target,
    setTarget,
    body,
    setBody,
    attachments,
    setAttachments,
    keptAttachmentIds,
    setKeptAttachmentIds,
    submitting,
    setSubmitting,
    error,
    setError,
    close: () => batch(() => {
      setTarget(undefined)
      setBody('')
      setAttachments([])
      setKeptAttachmentIds([])
      setError(undefined)
    }),
  }
}

/**
 * Holds the unsaved comments outside of the components that show them. A change between the desktop and the phone
 * layout builds each tab again, and the text must survive that.
 */
export function createUnsavedComments() {
  const entries = new Map<string, { comment: UnsavedComment<unknown>, users: number }>()
  return {
    /** The comment of `key`. Call `release` when the component goes away. */
    acquire<Target>(key: string): UnsavedComment<Target> {
      let entry = entries.get(key)
      if (!entry) {
        entry = { comment: createUnsavedComment<unknown>(), users: 0 }
        entries.set(key, entry)
      }
      entry.users++
      return entry.comment as UnsavedComment<Target>
    },
    /** Forgets a comment that nobody shows and that has no open editor. */
    release(key: string): void {
      const entry = entries.get(key)
      if (entry && --entry.users <= 0 && entry.comment.target() === undefined)
        entries.delete(key)
    },
    clear: () => entries.clear(),
  }
}

export type UnsavedComments = ReturnType<typeof createUnsavedComments>

/** The unsaved comment of the surface `key`. Without a key or a registry, its text ends with the component. */
export function useUnsavedComment<Target>(registry: UnsavedComments | undefined, key: Accessor<string | undefined>): Accessor<UnsavedComment<Target>> {
  const currentKey = createMemo(key)
  return createMemo(() => {
    const id = currentKey()
    if (!registry || !id)
      return createUnsavedComment<Target>()
    onCleanup(() => registry.release(id))
    return registry.acquire<Target>(id)
  })
}
