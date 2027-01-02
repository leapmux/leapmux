import { isImeKeyEvent } from '~/lib/imeKeyEvent'

export interface RemoteTextInputOptions {
  /** The element around the textarea. It also receives hardware keys while it has the focus. */
  viewport: HTMLElement
  isMac: () => boolean
  /**
   * A key press that no input method took. Return true when the remote side took
   * it. The local browser and the shortcuts of LeapMux then do not act on it.
   */
  onKey: (e: KeyboardEvent) => boolean
  /** Text to insert at the caret of the remote side: a paste, a committed composition, or an edit of an input method. */
  onText: (text: string) => void
  /** An input method removed one character that it inserted before. */
  onBackspace: () => void
}

/**
 * Send the keys of a viewport and the text of its hidden textarea to a remote side.
 *
 * The textarea gives an input method, a dead key and a paste an editable target.
 * Its text goes to the remote side and never stays in it, because it can be a part
 * of a password.
 *
 * - A key that `onKey` takes types nothing into the textarea.
 * - A dead key and a key of an input method stay with the browser. The composition
 *   goes to the remote side as text when the user commits it.
 * - WKWebView drives an input method with `input` events alone, and replaces what it
 *   inserted a moment before. Each such edit goes as its difference from the last
 *   value of the textarea. The value stays until the next key that `onKey` takes.
 * - The paste chord goes nowhere. The paste event after it holds the clipboard of
 *   the user, and the clipboard of the remote side is a different one.
 *
 * Returns a function that detaches every listener and empties the textarea.
 */
export function attachRemoteTextInput(textarea: HTMLTextAreaElement, opts: RemoteTextInputOptions): () => void {
  const { viewport } = opts
  let composing = false
  // The value of the textarea that the remote side already received.
  let sent = ''

  const clear = () => {
    textarea.value = ''
    sent = ''
  }

  const reset = () => {
    composing = false
    clear()
  }

  // A control inside the viewport handles its own keys.
  const targetsRemote = (e: Event) => e.target === textarea || e.target === viewport

  const isPasteChord = (e: KeyboardEvent) => (opts.isMac()
    ? e.metaKey
    : e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'v'

  const startsComposition = (e: KeyboardEvent) => isImeKeyEvent(e) || e.key === 'Process'
    || (e.key === 'Dead' && !e.ctrlKey && !e.metaKey)

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.defaultPrevented || !targetsRemote(e) || startsComposition(e))
      return
    if (isPasteChord(e)) {
      clear()
      return
    }
    if (!opts.onKey(e))
      return
    e.preventDefault()
    e.stopPropagation()
    clear()
  }

  const onCompositionStart = () => {
    composing = true
  }

  const onCompositionEnd = (e: CompositionEvent) => {
    composing = false
    if (e.data)
      opts.onText(e.data)
    clear()
  }

  const onInput = (e: Event) => {
    if (composing || (e as InputEvent).isComposing)
      return
    const before = Array.from(sent)
    const after = Array.from(textarea.value)
    let common = 0
    while (common < before.length && common < after.length && before[common] === after[common])
      common++
    for (let i = common; i < before.length; i++)
      opts.onBackspace()
    const inserted = after.slice(common).join('')
    if (inserted)
      opts.onText(inserted)
    sent = textarea.value
  }

  const onPaste = (e: ClipboardEvent) => {
    if (!targetsRemote(e))
      return
    e.preventDefault()
    clear()
    const text = e.clipboardData?.getData('text/plain') ?? ''
    if (text)
      opts.onText(text)
  }

  viewport.addEventListener('keydown', onKeyDown)
  viewport.addEventListener('paste', onPaste)
  textarea.addEventListener('compositionstart', onCompositionStart)
  textarea.addEventListener('compositionend', onCompositionEnd)
  textarea.addEventListener('input', onInput)
  textarea.addEventListener('blur', reset)
  return () => {
    viewport.removeEventListener('keydown', onKeyDown)
    viewport.removeEventListener('paste', onPaste)
    textarea.removeEventListener('compositionstart', onCompositionStart)
    textarea.removeEventListener('compositionend', onCompositionEnd)
    textarea.removeEventListener('input', onInput)
    textarea.removeEventListener('blur', reset)
    reset()
  }
}
