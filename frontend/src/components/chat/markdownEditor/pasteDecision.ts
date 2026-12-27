/**
 * Decision returned by `decidePasteHandling`; see the call site for the
 * `tauri-clipboard` rationale.
 */
export type PasteAction
  = | { kind: 'forward', files: File[] }
    | { kind: 'tauri-clipboard' }
    | { kind: 'defer' }

/**
 * Whether pasted HTML shows a text. "Copy Image" of a browser gives HTML too, but it holds
 * only the image. The plain text cannot answer this question: Safari states the address of
 * the image there, and a file manager states the file name.
 */
function showsText(html: string): boolean {
  if (html === '')
    return false
  const { body } = new DOMParser().parseFromString(html, 'text/html')
  return (body.textContent ?? '').trim() !== ''
}

/**
 * What a paste into the editor does: hand its files to the host, read the clipboard of the
 * desktop app, or let the editor insert the text.
 *
 * Office applications put a picture of the copied text beside the text. The user copied the
 * text, so it wins over the picture.
 */
export function decidePasteHandling(dt: DataTransfer, isTauri: boolean): PasteAction {
  const files = dt.files.length > 0
    ? [...dt.files]
    : [...(dt.items ?? [])]
        .filter(item => item.kind === 'file')
        .map(item => item.getAsFile())
        .filter((file): file is File => file !== null)
  if (files.length > 0) {
    return showsText(dt.getData('text/html'))
      ? { kind: 'defer' }
      : { kind: 'forward', files }
  }

  if (isTauri && dt.types.length === 0)
    return { kind: 'tauri-clipboard' }

  return { kind: 'defer' }
}
