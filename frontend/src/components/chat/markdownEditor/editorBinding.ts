import type { MarkdownEditorImperative } from './MarkdownEditor'
import { createEffect, createMemo, createSignal, untrack } from 'solid-js'

/**
 * Keeps one mounted `MarkdownEditor` equal to a text that its host holds.
 *
 * The editor reads its text only when it mounts. So two editors of one text, or one editor whose host
 * changes the text, need the other direction too: a text that differs from the live document goes into
 * the document. An undefined `value` leaves the editor alone.
 */
export function createEditorBinding(opts: { value: () => string | undefined, onChange: (markdown: string) => void }) {
  // A memo, because the host often derives the text from a larger state. Every other change of that state would
  // otherwise put an old text over the one that the user just typed.
  const value = createMemo(() => opts.value())
  const initial = untrack(value)?.trim() ?? ''
  const [content, setContent] = createSignal<{ get: () => string, set: (text: string) => boolean }>()
  let read: (() => string) | undefined
  let applying = false
  /** The text that the host has. Undefined until the document is known. */
  let reported: string | undefined
  const live = (get: () => string) => read?.() ?? get()

  /**
   * Reports the live document. The text that a callback brings can be older, because its listener waits.
   * A document that this binding does not know yet still has the text of the mount, which can be old also.
   *
   * The editor reports once more while it goes away. The host then gets nothing that it has already, because its
   * callback can read state that is gone, and SolidJS fails when a cleanup makes it dispose the same owner again.
   */
  const report = () => {
    const document = untrack(content)
    if (!document || applying)
      return
    const text = live(document.get)
    if (text === reported)
      return
    reported = text
    opts.onChange(text)
  }

  createEffect(() => {
    const document = content()
    const text = value()
    // Each change of the document sets `reported`, so an equal text means an equal document. That check is first,
    // because `get` exports the whole document.
    if (!document || text === undefined || text === reported || document.get() === text.trim())
      return
    applying = true
    try {
      document.set(text)
      reported = live(document.get)
    }
    finally {
      applying = false
    }
  })

  return {
    onMarkdownChange: report,
    // The listener of `onMarkdownChange` waits, and a host can need the text at once.
    onDocChange: report,
    contentRef: ((get, set) => {
      // The user can type before the editor gives this reference. That text is newer than the one of the host.
      const text = get()
      if (text !== initial)
        opts.onChange(text)
      reported = live(get)
      setContent({ get, set })
    }) satisfies NonNullable<MarkdownEditorImperative['contentRef']>,
    readRef: ((reader) => {
      read = reader
      if (reported !== undefined)
        reported = reader()
    }) satisfies NonNullable<MarkdownEditorImperative['readRef']>,
  }
}
