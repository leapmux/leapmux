import type { DefaultTreeAdapterTypes } from 'parse5'
import { parse } from 'parse5'

/**
 * Decision returned by `decidePasteHandling`; see the call site for the
 * `tauri-clipboard` rationale.
 */
export type PasteAction
  = | { kind: 'forward', files: File[] }
    | { kind: 'tauri-clipboard' }
    | { kind: 'defer' }

const NON_VISIBLE_TAGS = new Set(['script', 'style', 'template', 'noscript'])

function findBody(node: DefaultTreeAdapterTypes.Node): DefaultTreeAdapterTypes.Element | undefined {
  if ('tagName' in node && node.tagName === 'body')
    return node
  if (!('childNodes' in node))
    return undefined
  for (const child of node.childNodes) {
    const found = findBody(child)
    if (found)
      return found
  }
  return undefined
}

function hasVisibleText(node: DefaultTreeAdapterTypes.Node): boolean {
  if (node.nodeName === '#text')
    return (node as DefaultTreeAdapterTypes.TextNode).value.trim() !== ''
  if ('tagName' in node && NON_VISIBLE_TAGS.has(node.tagName))
    return false
  if (!('childNodes' in node))
    return false
  return node.childNodes.some(hasVisibleText)
}

/**
 * Whether pasted HTML shows a text. "Copy Image" of a browser gives HTML too, but it holds
 * only the image. The plain text cannot answer this question: Safari states the address of
 * the image there, and a file manager states the file name.
 */
function showsText(html: string): boolean {
  if (html === '')
    return false
  const body = findBody(parse(html))
  return body !== undefined && hasVisibleText(body)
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
