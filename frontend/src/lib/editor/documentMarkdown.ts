import type { Ctx } from '@milkdown/ctx'
import type { Node } from '@milkdown/prose/model'
import type { MarkdownSource, SourceBlock } from '@milkdown/transformer'
import type { Nodes, Parents } from 'mdast'
import { editorViewCtx, markdownSourceKey, parserCtx, serializerCtx } from '@milkdown/core'
import { Fragment } from '@milkdown/prose/model'
import { preserveSource } from '@milkdown/transformer'
import { toMarkdown } from 'mdast-util-to-markdown'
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
  const text = writeBlocks(document, blocks, part => writeAsTyped(serialize(part)))
  if (blocks.length === 1)
    exportedBlocks.set(block!, text)
  return text
}

function writeBlocks(document: Node, blocks: readonly Node[], write: (document: Node) => string): string {
  const part = document.copy(Fragment.from(blocks))
  return isBlankEditorDocument(part)
    ? ''
    : writePlainBreaks(write(withoutEditorForms(part))).trimEnd()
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

/** What `exportEditedSource` needs to know about a loaded text. */
interface LoadedSource {
  /** The top-level blocks. For a text without a block, the parser gives an empty paragraph, which is none. */
  nodes: readonly Node[]
  /** The export of each block. */
  keys: readonly string[]
  /** Where each block is in the text. The parser cannot always tell it. */
  places: readonly (SourceBlock | null)[]
  /** The definitions of links inside of a block, by its index. The editor has no node for them. */
  definitions: ReadonlyMap<number, string>
}

const loadedSources = new WeakMap<MarkdownSource, LoadedSource>()

function loadedSourceOf(source: MarkdownSource, serialize: (document: Node) => string): LoadedSource {
  const known = loadedSources.get(source)
  if (known)
    return known
  const nodes = source.blocks?.length === 0
    ? []
    : childrenOf(source.doc)
  const places = source.blocks ?? nodes.map(() => null)
  const loaded = {
    nodes,
    keys: nodes.map(node => exportBlocks(source.doc, [node], serialize)),
    places,
    definitions: definitionsInBlocks(source, places),
  }
  loadedSources.set(source, loaded)
  return loaded
}

/** The definitions that `detached` does not have. The index -1 stands for the blocks without a known place. */
function definitionsInBlocks({ source, detached }: MarkdownSource, places: LoadedSource['places']): Map<number, string> {
  const definitions = new Map<number, string>()
  if (!source.includes(']:'))
    return definitions
  // The parser does not count a byte order mark.
  const shift = source.startsWith('\uFEFF')
    ? 1
    : 0
  const visit = (node: Nodes): void => {
    if ('children' in node)
      node.children.forEach(visit)
    if (node.type !== 'definition')
      return
    const at = node.position!.start.offset! + shift
    const holds = (place: { from: number, to: number } | null) => place !== null && at >= place.from && at < place.to
    if (detached.some(holds))
      return
    const block = places.findIndex(holds)
    const others = definitions.get(block)
    const definition = toMarkdown(node).trimEnd()
    definitions.set(block, others === undefined
      ? definition
      : `${others}\n${definition}`)
  }
  visit(parser.parse(source))
  return definitions
}

/** What stands for a block of the document: the index of a block of the source, or a text. */
type BlockForm = number | string

/** The form of each block, and what stands between each block and the next one. */
interface Layout {
  forms: readonly BlockForm[]
  gaps: readonly string[]
}

/** The text of a layout. Each definition of a link stays: one inside of an edited block goes behind this block. */
function writeLayout({ forms, gaps }: Layout, { source, detached }: MarkdownSource, { places, definitions }: LoadedSource): string {
  const parts: { block?: number, text: string, gap: string }[] = forms.map((form, index) => ({
    ...(typeof form === 'number'
      ? { block: form, text: '' }
      : { text: form }),
    gap: gaps[index] ?? '',
  }))
  // The end of the text counts as an empty block, because `preserveSource` gives up without a block to keep.
  const end = source.trimEnd().length
  parts.push({ block: places.length, text: '', gap: '' })
  for (const [block, text] of definitions) {
    if (forms.includes(block))
      continue
    const next = parts.findIndex(part => part.block !== undefined && part.block > block)
    const before = parts[next - 1]
    if (before?.text) {
      before.text += `\n\n${text}`
      continue
    }
    if (before?.block !== undefined)
      before.gap = '\n\n'
    parts.splice(next, 0, { text, gap: '\n\n' })
  }
  const markdown = preserveSource({
    source,
    // Without `requires`, a definition stays also after the edit of the last block that needs it.
    blocks: [...places, { from: end, to: end }].map(place => place && { ...place, requires: [] }),
    detached,
    tail: end,
    keys: Array.from({ length: places.length + 1 }, (_, index) => String(index)),
    current: {
      full: '',
      texts: parts.map(part => part.text),
      keys: parts.map(({ block }) => block === undefined
        ? 'new'
        : String(block)),
      separators: parts.slice(0, -1).map(part => part.gap),
      nodes: null,
    },
    verify: () => true,
  })!
  // `preserveSource` adds empty lines between a definition and the end of the text.
  return markdown.trimEnd() + source.slice(end)
}

/**
 * The document as Markdown, with the text of `source` in each place that the user did not edit. The editor reads several
 * forms as one, such as the two forms of a heading, so a plain export would rewrite the whole text:
 *
 * - A document without an edit gives the source back, byte for byte.
 * - An edit changes only the top-level blocks that it touches. The empty lines around them stay. Between an edited
 *   block and a definition of a link, there is always one empty line.
 * - Each definition of a link stays, because another block can need it (see `writeLayout`).
 *
 * Milkdown can do this also (`documentSerializerCtx`), but it writes an edited block with the escapes of a draft, and it
 * writes the whole text anew when a block does not read back as itself. So its `preserveSource` only puts the parts
 * together. When a block does not read back, the first of these changes that helps is the answer:
 *
 * 1. An empty line beside it, for example after a heading that is a paragraph now.
 * 2. Another form of an edited block. For example, a typed `[1]` needs an escape when a definition has this name.
 * 3. Another form of an untouched block. For example, two lists that an edit brought together need two markers.
 */
export function exportEditedSource(
  document: Node,
  source: MarkdownSource,
  serialize: (document: Node) => string,
  parse: (markdown: string) => Node,
): string {
  if (document === source.doc)
    return source.source
  const loaded = loadedSourceOf(source, serialize)
  const nodes = withoutNewEmptyEnd(childrenOf(document), loaded.nodes)
  const keys = nodes.map(node => exportBlocks(document, [node], serialize))
  // The plugins of the editor replace a loaded node, for example to give an ID to a heading. So compare the texts.
  if (keys.length === loaded.keys.length && keys.every((key, index) => key === loaded.keys[index]))
    return source.source
  if (isBlankEditorDocument(document))
    return ''

  const untouched = matchBlocks(nodes, keys, loaded)
  // An empty paragraph of the source has a text there, `<br />`, and needs the empty line that each block needs.
  const separators = keys.slice(0, -1).map((key, index) => untouched[index] === undefined
    ? separatorAfter(key)
    : '\n\n')
  const isNewEmptyLine = (index: number) => keys[index] === '' && untouched[index] === undefined
  const initial: Layout = {
    forms: keys.map((key, index) => untouched[index] ?? key),
    gaps: keptGaps(source.source, loaded.places, loaded.keys, keys)
      .map((gap, index) => isNewEmptyLine(index) || isNewEmptyLine(index + 1)
        ? separators[index]!
        : gap || separators[index]!),
  }

  const endOfLine = source.source.includes('\r\n')
    ? '\r\n'
    : '\n'
  const readAlone = new Map<string, readonly Node[]>()
  const readForm = (form: BlockForm): readonly Node[] => {
    if (typeof form === 'number')
      return [loaded.nodes[form]!]
    // The parser gives one empty paragraph for no text, and none for an empty line between two blocks.
    const blocks = readAlone.get(form) ?? childrenOf(parse(form.replace(/\r?\n/g, endOfLine))).filter(node => !isEmptyParagraph(node))
    readAlone.set(form, blocks)
    return blocks
  }
  const isEmpty = (form: BlockForm) => readForm(form).length === 0
  /**
   * Whether a block reads back as itself. It reads the same with and without a part of another block that it needs,
   * because an edit can remove this part, for example a footnote.
   */
  const readsBack = (form: BlockForm, index: number, actual: readonly Node[]): boolean => {
    const expected = readForm(form)
    return actual.length === expected.length
      && actual.every((node, at) => withoutPartners(node).eq(withoutPartners(expected[at]!)))
      // A typed `[^1]` or `<b>` stays a text, also when another block has a partner for it.
      && (typeof form === 'number' || countPartners(actual) <= countPartners([nodes[index]!]))
  }
  /** The blocks without a form that reads back. They stay as they are. */
  const unrepaired = new Set<number>()
  /** The index of the first other block that does not read back as itself. */
  const findMisread = ({ forms, gaps }: Layout): number | undefined => {
    const read = childrenOf(parse(writeLayout({ forms, gaps }, source, loaded)))
    let end = 0
    for (const [index, form] of forms.entries()) {
      const { length } = readForm(form)
      if (!unrepaired.has(index)) {
        if (!readsBack(form, index, read.slice(end, end + length)))
          return index
        end += length
        continue
      }
      // Nobody knows how many blocks this one reads as, so look for the next one that reads back.
      const next = forms.findIndex((other, at) => at > index && !unrepaired.has(at) && !isEmpty(other))
      if (next < 0)
        return undefined
      const rest = read.length - end
      end += [length, ...Array.from({ length: rest + 1 }, (_, count) => count)]
        .find(count => readsBack(forms[next]!, next, read.slice(end + count, end + count + readForm(forms[next]!).length))) ?? length
    }
    return end < read.length
      ? nodes.length - 1
      : undefined
  }

  /** The forms of a block after the present one: first without needless escapes, and then with the escapes of a draft. */
  const formsAfter = (form: BlockForm, index: number): BlockForm[] => {
    const texts = [
      (block: Node) => exportBlocks(document, [block], serialize),
      (block: Node) => writeBlocks(document, [block], serialize),
    ].flatMap(writeBlock => withEachMarker(nodes[index]!).map(writeBlock))
    const forms = [...new Set([initial.forms[index]!, ...texts])]
    return forms.slice(forms.indexOf(form) + 1)
  }
  /** Each layout with one change at a misread block or beside it, in the order of the changes above. */
  const changesAt = (layout: Layout, misread: number): Layout[] => {
    const lines = (gap: string) => gap.split('\n').length
    // An empty paragraph reads as nothing, so the block behind it is a neighbor also.
    const blocks = [
      layout.forms.findIndex((form, index) => index > misread && !isEmpty(form)),
      misread,
      layout.forms.findLastIndex((form, index) => index < misread && !isEmpty(form)),
    ].filter(index => index >= 0)
    return [
      ...[misread, misread - 1]
        .filter(index => index in separators && lines(layout.gaps[index]!) < lines(separators[index]!))
        .map(index => ({ ...layout, gaps: layout.gaps.with(index, separators[index]!) })),
      ...[
        ...blocks.filter(index => typeof layout.forms[index] === 'string'),
        ...blocks.filter(index => typeof layout.forms[index] === 'number'),
      ].flatMap(index => formsAfter(layout.forms[index]!, index)
        .map(form => ({ ...layout, forms: layout.forms.with(index, form) }))),
    ]
  }
  const MAX_REPAIR_ATTEMPTS = 24
  /** The layout in which a misread block reads back, and the next misread one. */
  const repair = (layout: Layout, misread: number): { layout: Layout, misread: number | undefined } | undefined => {
    const triedLayouts = new Set<string>()
    let changes = changesAt(layout, misread)
    let attempts = 0
    while (changes.length > 0 && attempts < MAX_REPAIR_ATTEMPTS) {
      let advanced: Layout | undefined
      for (const change of changes) {
        if (attempts >= MAX_REPAIR_ATTEMPTS)
          break
        const text = writeLayout(change, source, loaded)
        if (triedLayouts.has(text))
          continue
        triedLayouts.add(text)
        attempts++
        advanced ??= change
        const next = findMisread(change)
        if (next === undefined || next > misread)
          return { layout: change, misread: next }
      }
      // No change helps alone, so keep the first untried one and look for another one.
      if (!advanced)
        break
      changes = changesAt(advanced, misread)
    }
    return undefined
  }

  let layout = initial
  let misread = findMisread(layout)
  while (misread !== undefined) {
    const repaired = repair(layout, misread)
    // An HTML block with a typed character before it can have no form that reads back, because it has no escapes.
    if (!repaired)
      unrepaired.add(misread)
    layout = repaired?.layout ?? layout
    misread = repaired
      ? repaired.misread
      : findMisread(layout)
  }
  // The repair of a later block can make the change of an untouched one needless, for example when a definition is back.
  untouched.forEach((form, index) => {
    if (form === undefined || layout.forms[index] === form)
      return
    const restored = { ...layout, forms: layout.forms.with(index, form) }
    if (findMisread(restored) === undefined)
      layout = restored
  })
  return writeLayout(layout, source, loaded)
}

/**
 * The block of the source that each block of the document still is: the same node, or the next one with the same export.
 * A block without a known place has no text to keep.
 */
function matchBlocks(nodes: readonly Node[], keys: readonly string[], loaded: LoadedSource): (number | undefined)[] {
  const free = new Set([...loaded.places.keys()].filter(index => loaded.places[index]))
  const same = nodes.map((node) => {
    const index = loaded.nodes.indexOf(node)
    return free.delete(index)
      ? index
      : undefined
  })
  let last = -1
  return same.map((index, at) => {
    const equal = index === undefined
      ? [...free].filter(other => loaded.keys[other] === keys[at])
      : [index]
    const match = equal.find(other => other > last) ?? equal[0]
    if (match !== undefined) {
      free.delete(match)
      last = match
    }
    return match
  })
}

/** A block in each form of its marker. Markdown reads two lists in a row as one when they have the same marker. */
function withEachMarker(node: Node): Node[] {
  const { bullet_list, ordered_list } = node.type.schema.nodes
  const withAttribute = (attribute: string, values: readonly string[]) => values
    .map(value => node.type.create({ ...node.attrs, [attribute]: value }, node.content, node.marks))
  switch (node.type) {
    case bullet_list:
      return [node, ...withAttribute('marker', ['-', '*', '+'])]
    case ordered_list:
      return [node, ...withAttribute('delimiter', ['.', ')'])]
    default:
      return [node]
  }
}

/** The text of a node that Markdown reads only with a part of another block: a footnote, or the end of a tag. */
function textWithoutPartner(node: Node): string | undefined {
  const { footnote_reference, html } = node.type.schema.nodes
  switch (node.type) {
    case footnote_reference:
      return `[^${node.attrs.label}]`
    case html:
      return node.attrs.value
    default:
      return undefined
  }
}

/** The block as Markdown reads it alone. */
function withoutPartners(node: Node): Node {
  const text = textWithoutPartner(node)
  if (text !== undefined)
    return node.type.schema.text(text, node.marks)
  return node.isLeaf
    ? node
    : node.copy(Fragment.from(childrenOf(node).map(withoutPartners)))
}

/** How many footnote references and tags in the blocks are more than a text. One node can hold several tags. */
function countPartners(blocks: readonly Node[]): number {
  let count = 0
  for (const block of blocks) {
    block.descendants((node) => {
      count += textWithoutPartner(node)?.match(/\[\^|<\/?[a-z]/gi)?.length ?? 0
    })
  }
  return count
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
  blocks: readonly (SourceBlock | null)[],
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
 * - A paragraph can hold a text with empty lines (see `withoutEmptyLines`).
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
  let children = childrenOf(node).map(withoutEditorForms).flatMap(withoutEmptyLines)
  if (children.length === 0 || node.type !== node.type.schema.nodes.list_item)
    return node.copy(Fragment.from(children))
  const isParagraph = (child?: Node) => child?.type === node.type.schema.nodes.paragraph
  while (children.length > 1 && isParagraph(children[0]) && children[0]!.content.size === 0 && isParagraph(children[1]))
    children = children.slice(1)
  const needsEmptyLine = children.some((child, index) => isParagraph(child) && isParagraph(children[index + 1]))
  return node.type.create({ ...node.attrs, spread: needsEmptyLine }, children, node.marks)
}

/** An empty line inside a text. */
const EMPTY_LINE = /\n[ \t]*(?=\n)/

/**
 * What Markdown has for a paragraph whose text has empty lines. An HTML block that the editor shows as text gives such a
 * paragraph, for example a comment. A paragraph of Markdown has no empty line, so the serializer would write `&#xA;`.
 *
 * - A text that still is an HTML block stays one.
 * - Each part of every other text is a paragraph of its own.
 */
function withoutEmptyLines(node: Node): Node[] {
  const { paragraph, html } = node.type.schema.nodes
  if (node.type !== paragraph || !EMPTY_LINE.test(node.textContent))
    return [node]
  const [first, ...others] = childrenOf(node)
  if (first?.isText && first.marks.length === 0 && others.length === 0 && isHtmlBlock(first.text!))
    return [node.copy(Fragment.from(html!.create({ value: first.text })))]
  const parts: Node[][] = [[]]
  for (const child of childrenOf(node)) {
    const texts = child.text?.split(EMPTY_LINE) ?? []
    if (texts.length < 2) {
      parts.at(-1)!.push(child)
      continue
    }
    texts.forEach((text, index) => {
      if (index > 0)
        parts.push([])
      const line = index > 0
        ? text.replace(/^\n/, '')
        : text
      if (line !== '')
        parts.at(-1)!.push(node.type.schema.text(line, child.marks))
    })
  }
  return parts.map(part => node.copy(Fragment.from(part)))
}

/** Whether Markdown reads `text` as one HTML block, and a paragraph after it as another block. */
function isHtmlBlock(text: string): boolean {
  const { children } = parser.parse(`${text}\n\nend`)
  return children.length === 2 && children[0]!.type === 'html' && children[0]!.value === text
}

function childrenOf(node: Node): Node[] {
  return Array.from({ length: node.childCount }, (_, index) => node.child(index))
}

/** How the serializer writes an empty paragraph. */
const EMPTY_PARAGRAPH = '<br />'

/** Whether a node is an empty paragraph of the serializer. A `<br />` beside another text is a line break of the user. */
function isWrittenEmptyParagraph(node: Nodes, parent: Parents | undefined): boolean {
  if (node.type !== 'html' || node.value !== EMPTY_PARAGRAPH)
    return false
  switch (parent?.type) {
    case 'paragraph':
    case 'tableCell':
      return parent.children.length === 1
    case 'root':
    case 'blockquote':
    case 'listItem':
    case 'footnoteDefinition':
      return true
    default:
      return false
  }
}

/** Marks an empty paragraph until its line goes away. No text of a user holds this character. */
const EMPTY_MARK = '\uFDD0'

/** A line that holds only the mark, and the prefix of a quote or an indentation. */
const EMPTY_MARK_LINE = new RegExp(`^[>\\s]*${EMPTY_MARK}\\s*$`)

/** Write each hard break as two spaces, and each empty paragraph as one more empty line. */
function writePlainBreaks(markdown: string): string {
  if (!markdown.includes('\\\n') && !markdown.includes(EMPTY_PARAGRAPH))
    return markdown
  const edits: { start: number, end: number, text: string }[] = []
  const visit = (node: Nodes, parent?: Parents): void => {
    const start = node.position?.start.offset
    const end = node.position?.end.offset
    if (start !== undefined && end !== undefined) {
      if (node.type === 'break' && markdown[start] === '\\')
        edits.push({ start, end: start + 1, text: '  ' })
      else if (isWrittenEmptyParagraph(node, parent))
        edits.push({ start, end, text: EMPTY_MARK })
    }
    if ('children' in node)
      node.children.forEach(child => visit(child, node))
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
