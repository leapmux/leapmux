import type { Ctx } from '@milkdown/ctx'
import type { Node } from '@milkdown/prose/model'
import type { MarkdownSource, SerializedSegments } from '@milkdown/transformer'
import type { Nodes } from 'mdast'
import { editorViewCtx, markdownSourceKey, parserCtx, serializerCtx } from '@milkdown/core'
import { Fragment } from '@milkdown/prose/model'
import { preserveSource } from '@milkdown/transformer'
import { writeAsTyped } from '~/lib/markdownEscapes'
import { createMarkdownParser } from '~/lib/markdownParse'

const parser = createMarkdownParser()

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
  return runsOf(childrenOf(document))
    .map(run => exportBlocks(document, run, serialize))
    .map(text => text + separatorAfter(text))
    .join('')
    .trimEnd()
}

/** The blocks to export together: each one alone, and lists in a row in one run. */
function runsOf(blocks: readonly Node[]): Node[][] {
  const isList = (node?: Node) => node?.firstChild?.type.name === 'list_item'
  const runs: Node[][] = []
  for (const block of blocks) {
    const run = runs.at(-1)
    if (isList(block) && isList(run?.[0]))
      run!.push(block)
    else
      runs.push([block])
  }
  return runs
}

/** An empty paragraph is one more empty line, and the next block starts after it. */
function separatorAfter(text: string): string {
  return text === ''
    ? '\n'
    : '\n\n'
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

/**
 * The document that an editor holds now, as `exportEditorDocument` writes it. An editor that keeps its source gives each
 * untouched block as it was loaded (see `exportEditedSource`). Use it with `editor.action`.
 */
export function exportMarkdown(ctx: Ctx): string {
  const { state } = ctx.get(editorViewCtx)
  const source = markdownSourceKey.getState(state)?.current
  return source
    ? exportEditedSource(state.doc, source, ctx.get(serializerCtx), ctx.get(parserCtx))
    : exportEditorDocument(state.doc, ctx.get(serializerCtx))
}

/** The export of the loaded document of each source. */
const loadedSegments = new WeakMap<MarkdownSource, SerializedSegments>()

/**
 * The document as Markdown, with the text of `source` in each place that the user did not edit. The editor reads several
 * forms as one, such as the two forms of a heading, so a plain export would rewrite the whole text:
 *
 * - A document without an edit gives the source back, byte for byte.
 * - An edit changes only the top-level blocks that it touches. The empty lines around them stay, and so do the
 *   definitions of links between two blocks.
 *
 * Milkdown can do this also (`documentSerializerCtx`), but it writes an edited block with the escapes of a draft. Its
 * `preserveSource` takes our export of the blocks. A result counts only when it reads back as the document. Without such
 * a result, the plain export is the answer: it has another form, and the same meaning.
 */
export function exportEditedSource(
  document: Node,
  source: MarkdownSource,
  serialize: (document: Node) => string,
  parse: (markdown: string) => Node,
): string {
  if (document === source.doc)
    return source.source
  const loadedNodes = childrenOf(source.doc)
  const loaded = loadedSegments.get(source) ?? segmentsOf(source.doc, loadedNodes, serialize)
  loadedSegments.set(source, loaded)
  const nodes = withoutNewEmptyEnd(childrenOf(document), loadedNodes)
  const current = segmentsOf(document, nodes, serialize)
  // The plugins of the editor replace a loaded node, for example to give an ID to a heading. So compare the texts.
  if (current.keys.length === loaded.keys.length && current.keys.every((key, index) => key === loaded.keys[index]))
    return source.source
  if (isBlankEditorDocument(document))
    return ''

  const endOfLine = source.source.includes('\r\n')
    ? '\r\n'
    : '\n'
  const verify = (markdown: string, reused: readonly (number | null)[]): boolean => {
    const expected = reused.flatMap((index, at) => index === null
      ? childrenOf(parse(current.texts[at]!.replace(/\r?\n/g, endOfLine)))
      : [loadedNodes[index]!])
      // The parser gives one empty paragraph for no text, and none for an empty line between two blocks.
      .filter(node => !isEmptyParagraph(node) || loadedNodes.includes(node))
    const read = childrenOf(parse(markdown))
    return read.length === expected.length && read.every((node, index) => node.eq(expected[index]!))
  }
  const { blocks, detached } = source
  if (blocks) {
    const loadedIndex = new Map(loadedNodes.map((node, index) => [node, index]))
    // An empty paragraph of the source has a text there, `<br />`, and needs the empty line that each block needs.
    const separators = current.separators.map((separator, index) => loadedIndex.has(nodes[index]!)
      ? '\n\n'
      : separator)
    const isNewEmptyLine = (index: number) => current.texts[index] === '' && !loadedIndex.has(nodes[index]!)
    const kept = keptGaps(source.source, blocks, loaded.keys, current.keys)
      .map((gap, index) => isNewEmptyLine(index) || isNewEmptyLine(index + 1)
        ? separators[index]!
        : gap || separators[index]!)
    // The empty lines of the source first. Beside an edited block, they can be too few to keep two blocks apart.
    for (const attempt of [kept, separators]) {
      const text = preserveSource({
        source: source.source,
        // Without `requires`, a definition stays also after the edit of the last block that needs it.
        blocks: blocks.map(block => block && { ...block, requires: [] }),
        detached,
        tail: Math.max(blocks.findLast(Boolean)?.to ?? 0, detached.at(-1)?.to ?? 0),
        keys: loaded.keys,
        current: { ...current, separators: attempt },
        sameBlock: index => loadedIndex.get(nodes[index]!),
        verify,
      })
      if (text !== null)
        return text
    }
  }
  const [start] = /^\s*/.exec(source.source)!
  const [end] = /\s*$/.exec(source.source)!
  return start + exportEditorDocument(document, serialize).trimStart().replace(/\r?\n/g, endOfLine) + end
}

/** The export of each block, in the form that `preserveSource` takes. */
function segmentsOf(document: Node, nodes: readonly Node[], serialize: (document: Node) => string): SerializedSegments {
  const texts = runsOf(nodes).flatMap((run) => {
    const text = exportBlocks(document, run, serialize)
    if (run.length === 1)
      return [text]
    // The serializer keeps lists in a row apart with another marker, so one list alone can differ.
    const parts = parser.parse(text).children.map(({ position }) => text.slice(position!.start.offset, position!.end.offset))
    return parts.length === run.length
      ? parts
      : run.map(list => exportBlocks(document, [list], serialize))
  })
  const separators = texts.slice(0, -1).map(separatorAfter)
  return {
    full: texts.map((text, index) => text + (separators[index] ?? '')).join(''),
    texts,
    keys: nodes.map(node => exportBlocks(document, [node], serialize)),
    separators,
    nodes,
  }
}

function isEmptyParagraph(node: Node): boolean {
  return node.type === node.type.schema.nodes.paragraph && node.content.size === 0
}

/** The blocks without the empty paragraphs that the user or the editor added at the end. */
function withoutNewEmptyEnd(blocks: Node[], loaded: readonly Node[]): Node[] {
  const end = blocks.findLastIndex(block => !isEmptyParagraph(block) || loaded.includes(block)) + 1
  return blocks.slice(0, end)
}

/**
 * The empty lines between each block of the document and the next one, as the source has them at this place, or an empty
 * text when it has none there. An edited block stands for the block of the source at its place, when the edit neither
 * added nor removed one. The empty lines after a block belong before the next one, so a new block goes before them.
 */
function keptGaps(
  source: string,
  blocks: NonNullable<MarkdownSource['blocks']>,
  loadedKeys: readonly string[],
  keys: readonly string[],
): string[] {
  const shorter = Math.min(keys.length, loadedKeys.length)
  let start = 0
  while (start < shorter && keys[start] === loadedKeys[start])
    start++
  let end = 0
  while (end < shorter - start && keys.at(-1 - end) === loadedKeys.at(-1 - end))
    end++
  const added = keys.length - loadedKeys.length
  const isInsertion = start + end === loadedKeys.length
  const loadedIndexOf = (index: number) => index < start || added === 0
    ? index
    : index >= keys.length - end
      ? index - added
      : undefined
  const gapBetween = (left: number, right: number): string => {
    const before = blocks[left]
    const after = blocks[right]
    const gap = before && after
      ? source.slice(before.to, after.from)
      : ''
    // A definition of a link stands there also. `preserveSource` takes care of it.
    return gap.trim() === ''
      ? gap
      : ''
  }
  return keys.slice(1).map((_, index) => {
    const left = loadedIndexOf(index)
    const right = loadedIndexOf(index + 1)
    const afterLeft = left === undefined || (isInsertion && index === start - 1)
      ? ''
      : gapBetween(left, left + 1)
    const beforeRight = right === undefined ? '' : gapBetween(right - 1, right)
    return afterLeft.length > beforeRight.length
      ? afterLeft
      : beforeRight
  })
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
