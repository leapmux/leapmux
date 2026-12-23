import type { Ctx } from '@milkdown/ctx'
import type { Node } from '@milkdown/prose/model'
import type { Nodes } from 'mdast'
import { editorViewCtx, serializerCtx } from '@milkdown/core'
import { Fragment } from '@milkdown/prose/model'
import { writeAsTyped } from '~/lib/markdownEscapes'
import { createMarkdownParser } from '~/lib/markdownParse'

/** Recognize blank paragraphs without treating empty structured blocks as blank prose. */
export function isBlankEditorDocument(document: Node): boolean {
  const schema = document.type.schema
  if (document.type !== schema.topNodeType)
    throw new Error('Editor content requires the schema document root.')
  const isBlank = (node: Node): boolean => {
    if (node.isText)
      return !node.text?.trim()
    if (node.type !== schema.topNodeType && node.type !== schema.nodes.paragraph && node.type !== schema.nodes.hardbreak)
      return false
    for (let index = 0; index < node.childCount; index++) {
      if (!isBlank(node.child(index)))
        return false
    }
    return true
  }
  return isBlank(document)
}

/**
 * The document as Markdown that restores the same document. A draft uses this form.
 *
 * It writes an empty paragraph as `<br />` and escapes each character that could be
 * markup, so nobody but the editor should read it. Use `exportEditorDocument` for text
 * that leaves the editor.
 */
export function serializeEditorDocument(document: Node, serialize: (document: Node) => string): string {
  // Empty paragraphs can serialize as HTML breaks. They still contain no message.
  return isBlankEditorDocument(document)
    ? ''
    : serialize(document)
}

/** The export of each block. A block that an edit did not touch is the same object in the next document. */
const exportedBlocks = new WeakMap<Node, string>()

/**
 * The document as Markdown for a reader outside the editor, such as the agent or the
 * clipboard. It has the same rendered result, without the forms that only a Markdown
 * parser needs:
 *
 * - No escape that changes nothing (see `writeAsTyped`).
 * - Two spaces at the end of a line for a hard break, not a backslash.
 * - An empty line for an empty paragraph, not a `<br />`.
 *
 * It runs at each pause while the user types, so it exports each block on its own and only
 * once. No block of the editor can change how another one reads. Lists in a row are the
 * exception, because the serializer must keep them apart, so they go together.
 */
export function exportEditorDocument(document: Node, serialize: (document: Node) => string): string {
  if (isBlankEditorDocument(document))
    return ''
  const blocks = childrenOf(document)
  const isList = (node?: Node) => node?.firstChild?.type.name === 'list_item'
  let out = ''
  for (let index = 0; index < blocks.length;) {
    let end = index + 1
    while (isList(blocks[end - 1]) && isList(blocks[end]))
      end++
    const text = exportBlocks(document, blocks.slice(index, end), serialize)
    // An empty paragraph is one more empty line, and the next block starts after it.
    out += text === ''
      ? '\n'
      : `${text}\n\n`
    index = end
  }
  return out.trimEnd()
}

function exportBlocks(document: Node, blocks: Node[], serialize: (document: Node) => string): string {
  const [block] = blocks
  const cached = blocks.length === 1
    ? exportedBlocks.get(block!)
    : undefined
  if (cached !== undefined)
    return cached
  const part = document.copy(Fragment.from(blocks))
  const text = isBlankEditorDocument(part)
    ? ''
    : writePlainBreaks(writeAsTyped(serialize(withoutEditorForms(part)))).trimEnd()
  if (blocks.length === 1)
    exportedBlocks.set(block!, text)
  return text
}

/** The document that an editor holds now, as `exportEditorDocument` writes it. Use it with `editor.action`. */
export function exportMarkdown(ctx: Ctx): string {
  return exportEditorDocument(ctx.get(editorViewCtx).state.doc, ctx.get(serializerCtx))
}

/**
 * The document without what only the editor needs:
 *
 * - A hard break at the end of a paragraph shows nothing.
 * - An empty paragraph at the start of a list item holds the caret. Without its text, the
 *   blocks after it would no longer belong to the item.
 * - A typed list item asks for empty lines between its blocks. Only two paragraphs in a
 *   row need one.
 */
function withoutEditorForms(node: Node): Node {
  if (node.isTextblock) {
    let end = node.childCount
    while (end > 0 && node.child(end - 1).type === node.type.schema.nodes.hardbreak)
      end--
    return end === node.childCount
      ? node
      : node.copy(Fragment.from(childrenOf(node).slice(0, end)))
  }
  let children = childrenOf(node).map(withoutEditorForms)
  if (children.length === 0 || node.type !== node.type.schema.nodes.list_item)
    return node.copy(Fragment.from(children))
  const isParagraph = (child?: Node) => child?.type === node.type.schema.nodes.paragraph
  while (children.length > 1 && isParagraph(children[0]) && children[0]!.content.size === 0 && isParagraph(children[1]))
    children = children.slice(1)
  const needsEmptyLine = children.some((child, index) => isParagraph(child) && isParagraph(children[index + 1]))
  return node.type.create({ ...node.attrs, spread: needsEmptyLine }, children, node.marks)
}

function childrenOf(node: Node): Node[] {
  return Array.from({ length: node.childCount }, (_, index) => node.child(index))
}

const parser = createMarkdownParser()

/** How the serializer writes an empty paragraph. A literal `<br />` of the user differs in its parent. */
const EMPTY_PARAGRAPH = '<br />'

/** Marks an empty paragraph until its line goes away. No text of a user holds this character. */
const EMPTY_MARK = '\uFDD0'

/** A line that holds only the mark, and the prefix of a quote or an indentation. */
const EMPTY_MARK_LINE = new RegExp(`^[>\\s]*${EMPTY_MARK}\\s*$`)

/** Write each hard break as two spaces, and each empty paragraph as one more empty line. */
function writePlainBreaks(markdown: string): string {
  if (!markdown.includes('\\\n') && !markdown.includes(EMPTY_PARAGRAPH))
    return markdown
  const edits: { start: number, end: number, text: string }[] = []
  const visit = (node: Nodes): void => {
    const start = node.position?.start.offset
    const end = node.position?.end.offset
    if (start !== undefined && end !== undefined) {
      if (node.type === 'break' && markdown[start] === '\\')
        edits.push({ start, end: start + 1, text: '  ' })
      else if (node.type === 'html' && node.value === EMPTY_PARAGRAPH)
        edits.push({ start, end, text: EMPTY_MARK })
    }
    if ('children' in node)
      node.children.forEach(visit)
  }
  visit(parser.parse(markdown))

  let out = ''
  let from = 0
  for (const { start, end, text } of edits) {
    out += markdown.slice(from, start) + text
    from = end
  }
  return (out + markdown.slice(from))
    .split('\n')
    .filter(line => !EMPTY_MARK_LINE.test(line))
    .map(line => line.includes(EMPTY_MARK)
      ? line.replaceAll(EMPTY_MARK, '').trimEnd()
      : line)
    .join('\n')
}
