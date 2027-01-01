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

  /**
   * Reports the live document. The text that a callback brings can be older, because its listener waits.
   * A document that this binding does not know yet still has the text of the mount, which can be old also.
   */
  const report = () => {
    const document = untrack(content)
    if (document && !applying)
      opts.onChange(read?.() ?? document.get())
  }

  createEffect(() => {
    const document = content()
    const text = value()
    if (!document || text === undefined || document.get() === text.trim())
      return
    applying = true
    try {
      document.set(text)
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
      const live = get()
      if (live !== initial)
        opts.onChange(live)
      setContent({ get, set })
    }) satisfies NonNullable<MarkdownEditorImperative['contentRef']>,
    readRef: ((reader) => { read = reader }) satisfies NonNullable<MarkdownEditorImperative['readRef']>,
  }
}
