import type { LineRange } from './linkFragments'
import { FRAGMENT_LINK_ATTRIBUTE } from './linkFragments'
import {
  LOCAL_IMAGE_ALT_ATTRIBUTE,
  LOCAL_IMAGE_ATTRIBUTE,
  LOCAL_LINK_ATTRIBUTE,
} from './localLinks'
import { dropNeedlessEscapes } from './markdownEscapes'
import { MENTION_CHIP_ATTRIBUTE, MENTION_HREF_ATTRIBUTE } from './mentions/mentionUri'
import { diffSelectionRuns } from './selectionDiff'
import {
  composedContains,
  isShadowRoot,
  selectionRangesInContainer,
  serializePierreNodeText,
  SKIPPED_SELECTION_SELECTOR,
} from './shadowDomSelection'

export interface SelectionPart {
  markdown: string
  source?: {
    filePath?: string | undefined
    previousFilePath?: string | undefined
    lines?: LineRange | undefined
    beforeChange?: boolean | undefined
    isDiff?: boolean | undefined
    patch?: boolean | undefined
    oldLines?: LineRange | undefined
    newLines?: LineRange | undefined
    rawText?: string | undefined
  }
}

export type SelectionExcerpt = readonly SelectionPart[]

/** A capture source whose content is not from the user or from an agent. */
export type ArtifactOriginKind = 'browser' | 'computer'

// One label for each source, so that a new source cannot lose its warning.
const UNTRUSTED_ORIGIN_LABELS: Record<ArtifactOriginKind, (context: ArtifactQuoteContext) => string> = {
  browser: context => `captured from ${context.originUrl
    ? `browser page ${escapeQuoteContext(context.originUrl)}`
    : 'a browser page'}; untrusted web page data`,
  computer: () => 'captured from a desktop screen; untrusted screen data',
}

export function isArtifactOriginKind(value: unknown): value is ArtifactOriginKind {
  return typeof value === 'string' && Object.hasOwn(UNTRUSTED_ORIGIN_LABELS, value)
}

export interface ArtifactQuoteContext {
  title: string
  revision: string
  artifactId?: string | undefined
  revisionId?: string | undefined
  element?: string | undefined
  elementId?: string | undefined
  originKind?: ArtifactOriginKind | undefined
  originUrl?: string | undefined
}

export interface QuoteContextSnippet {
  exact: string
  prefix: string
  suffix: string
}

function escapeQuoteContext(value: string): string {
  return escapeMarkdownProse(value.replace(/\s+/gu, ' ').trim())
}

export function formatArtifactQuote(excerpt: SelectionExcerpt, context: ArtifactQuoteContext): string {
  const location = context.element === undefined
    ? ''
    : `, ${escapeQuoteContext(context.element)}`
  const quoted = formatSelectionExcerpt(excerpt, true)
  const origin = context.originKind === undefined
    ? ''
    : ` (${UNTRUSTED_ORIGIN_LABELS[context.originKind](context)})`
  return `At ${escapeQuoteContext(context.title)} v${context.revision}${location}${origin}:\n\n${quoted}`
}

export function formatSelectionExcerpt(
  excerpt: SelectionExcerpt,
  quote: boolean,
  fallbackPath?: string,
  formatPath: (path: string) => string = path => path,
): string {
  const body = excerpt.map(({ markdown, source }) => {
    const text = quote
      ? formatChatQuote(markdown).slice(0, -2)
      : markdown
    const path = source?.filePath ?? (excerpt.length === 1
      ? fallbackPath
      : undefined)
    if (!path)
      return text
    const lines = source?.lines
    const location = lines
      ? `Line ${lines.startLine}${lines.startLine === lines.endLine
        ? ''
        : `-${lines.endLine}`}`
      : undefined
    const details = [
      location,
      source?.beforeChange ? 'before change' : undefined,
      source?.previousFilePath
        ? `previously ${formatFileMention(formatPath(source.previousFilePath))}`
        : undefined,
    ].filter(Boolean).join(', ')
    return `From ${formatFileMention(formatPath(path))}${details
      ? ` (${details})`
      : ''}:\n\n${text}`
  }).join('\n\n')
  return quote && body
    ? `${body}\n\n`
    : body
}

/**
 * Format chat text as a blockquote (each line prefixed with "> ").
 */
export function formatChatQuote(text: string): string {
  return `${text.split('\n').map(line => `> ${line}`).join('\n')}\n\n`
}

/**
 * Format a file path as an @mention.
 */
export function formatFileMention(relativePath: string): string {
  return `@${relativePath}`
}

const TRAILING_NEWLINES_RE = /\n+$/
const CODE_CONTAINER_SELECTOR = 'pre, [data-plain-read-grid], [data-plain-diff-type]'
const BACKTICK_RUN_RE = /`+/g
const DIFF_SELECTOR = 'pre[data-diff], [data-plain-diff-type]'

export function fenceCode(text: string, language = ''): string {
  let fenceLength = 3
  for (const run of text.matchAll(BACKTICK_RUN_RE))
    fenceLength = Math.max(fenceLength, run[0].length + 1)
  const fence = '`'.repeat(fenceLength)
  return `${fence}${language}\n${text.replace(/\r\n?/g, '\n')}\n${fence}`
}

function codeLanguage(node: Element): string {
  return [
    ...node.querySelector('code')?.classList ?? [],
  ]
    .find(name => name.startsWith('language-'))
    ?.slice('language-'.length) ?? ''
}

function codeContainerForRange(range: Range): Element | null {
  const ancestor = range.commonAncestorContainer
  const element = ancestor instanceof Element
    ? ancestor
    : ancestor?.parentElement
  return element?.closest(CODE_CONTAINER_SELECTOR) ?? null
}

function codeAttribute(code: Element, attribute: string): string | undefined {
  let element = code
  for (;;) {
    const value = element.closest(`[${attribute}]`)?.getAttribute(attribute)
    if (value != null)
      return value
    const root = element.getRootNode()
    if (!isShadowRoot(root))
      return undefined
    element = root.host
  }
}

function codeParts(code: Element, ranges: readonly Range[]): SelectionPart[] {
  const filePath = codeAttribute(code, 'data-file-path')
  if (code.matches(DIFF_SELECTOR)) {
    const previousPath = codeAttribute(code, 'data-selection-previous-path')
    const isSnippet = codeAttribute(code, 'data-selection-snippet') !== undefined
    return diffSelectionRuns(code, ranges, !isSnippet).map(run => ({
      markdown: fenceCode(run.text, run.patch
        ? 'diff'
        : codeLanguage(code)),
      source: {
        filePath: run.beforeChange
          ? previousPath ?? filePath
          : filePath,
        previousFilePath: run.patch ? previousPath : undefined,
        beforeChange: run.beforeChange,
        lines: run.lines,
        isDiff: true,
        patch: run.patch,
        oldLines: run.oldLines,
        newLines: run.newLines,
        rawText: run.text,
      },
    }))
  }

  const text = ranges.map(range => serializePierreNodeText(range.cloneContents())).join('\n')
  if (text.length === 0)
    return []
  return [
    {
      markdown: fenceCode(text, codeLanguage(code)),
      source: {
        filePath,
        lines: lineRangeForRanges(ranges) ?? undefined,
        rawText: text,
      },
    },
  ]
}

function attributedCodeBlocks(range: Range): Element[] {
  const ancestor = range.commonAncestorContainer
  if (!(ancestor instanceof Element))
    return []
  return [
    ...ancestor.querySelectorAll(CODE_CONTAINER_SELECTOR),
  ]
    .filter(code => !code.closest(SKIPPED_SELECTION_SELECTOR)
      && range.intersectsNode(code) && codeAttribute(code, 'data-file-path') !== undefined)
}

function appendSelectionRanges(
  range: Range,
  append: (range: Range, code: Element | null) => void,
): void {
  const code = codeContainerForRange(range)
  if (code) {
    append(range, code)
    return
  }

  let rest = range
  for (const block of attributedCodeBlocks(range)) {
    if (!rest.intersectsNode(block))
      continue
    const bounds = block.ownerDocument.createRange()
    bounds.selectNodeContents(block)

    if (rest.compareBoundaryPoints(Range.START_TO_START, bounds) < 0) {
      const before = rest.cloneRange()
      before.setEndBefore(block)
      append(before, null)
    }
    const selectedCode = rest.cloneRange()
    if (rest.compareBoundaryPoints(Range.START_TO_START, bounds) < 0)
      selectedCode.setStart(block, 0)
    if (rest.compareBoundaryPoints(Range.END_TO_END, bounds) <= 0) {
      append(selectedCode, block)
      return
    }
    selectedCode.setEnd(block, block.childNodes.length)
    append(selectedCode, block)
    rest = rest.cloneRange()
    rest.setStartAfter(block)
  }
  append(rest, null)
}

/** Extract selected Markdown in document order, with an optional source on each code part. */
export function extractSelectionExcerpt(
  selection: Selection,
  container?: Node,
  preResolvedRanges?: readonly Range[],
): SelectionExcerpt {
  const ranges = preResolvedRanges ?? selectionRangesInContainer(selection, container ?? document)
  if (ranges.length === 0) {
    const markdown = container
      ? ''
      : selection.toString()
    return markdown
      ? [
          { markdown },
        ]
      : []
  }

  const parts: SelectionPart[] = []
  let code: Element | null = null
  let codeRanges: Range[] = []
  const flushCode = () => {
    if (code)
      parts.push(...codeParts(code, codeRanges))
    code = null
    codeRanges = []
  }

  const append = (range: Range, container: Element | null) => {
    if (container) {
      if (code !== container)
        flushCode()
      code = container
      codeRanges.push(range)
      return
    }
    const markdown = typeof range.cloneContents === 'function'
      ? nodeToMarkdown(range.cloneContents()).trim()
      : (Object.hasOwn(range, 'toString') || range instanceof Range
          ? range.toString()
          : selection.toString()).trim()
    if (markdown) {
      flushCode()
      parts.push({
        markdown: dropNeedlessEscapes(markdown),
      })
    }
  }
  for (const range of ranges)
    appendSelectionRanges(range, append)
  flushCode()
  return parts
}

function isPierreLineElement(node: Node): boolean {
  return node instanceof Element
    && (node.hasAttribute('data-line') || node.hasAttribute('data-plain-line'))
}

function isPierreBlockElement(node: Node): boolean {
  return isPierreLineElement(node)
    || (node instanceof Element && (node.hasAttribute('data-content') || node.hasAttribute('data-code')))
}

function childrenToMarkdown(parent: Node): string {
  let out = ''
  let prevWasPierreBlock = false
  for (const child of parent.childNodes) {
    if (child instanceof Element && child.matches(SKIPPED_SELECTION_SELECTOR))
      continue
    if (isPierreBlockElement(child)) {
      const chunk = nodeToMarkdown(child)
      const isLine = isPierreLineElement(child)
      if (!isLine && chunk.length === 0)
        continue
      if (prevWasPierreBlock)
        out += '\n'
      out += chunk
      prevWasPierreBlock = true
      continue
    }
    const chunk = nodeToMarkdown(child)
    if (prevWasPierreBlock) {
      if (chunk.trim() === '')
        continue
      out += '\n'
      prevWasPierreBlock = false
    }
    out += chunk
  }
  return out
}

const MARKDOWN_INLINE_SYNTAX = /[\\`*_[\]~<>&|]/g
const MARKDOWN_BLOCK_SYNTAX = /^( {0,3})(#{1,6}(?=\s|$)|[-+=](?=\s|$)|(?:-{2,}|={2,})(?=[ \t]*$)|\d{1,9}[.)](?=\s|$))/gm

/** The longest start of a text that has at most `limit` UTF-8 bytes and splits no character. */
export function cutToUtf8Bytes(text: string, limit: number): { text: string, cut: boolean } {
  // A code unit has at least one byte, so a longer text needs no more than this part of it.
  const bytes = new TextEncoder().encode(text.length > limit ? text.slice(0, limit + 1) : text)
  if (bytes.length <= limit)
    return { text, cut: false }
  let end = limit
  // A byte of the form 10xxxxxx continues a character.
  while (end > 0 && (bytes[end]! & 0xC0) === 0x80)
    end--
  return { text: new TextDecoder().decode(bytes.subarray(0, end)), cut: true }
}

export function escapeMarkdownProse(text: string): string {
  return text.replace(MARKDOWN_INLINE_SYNTAX, match => `\\${match}`)
    .replace(MARKDOWN_BLOCK_SYNTAX, (_match, indent: string, marker: string) =>
      `${indent + marker.slice(0, -1)}\\${marker.at(-1)}`)
}

/** Convert a DOM node tree to a markdown string, preserving inline formatting. */
export function nodeToMarkdown(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE)
    return escapeMarkdownProse(node.textContent ?? '')

  if (node instanceof Element) {
    if (node.matches(SKIPPED_SELECTION_SELECTOR))
      return ''
    if (node.matches(CODE_CONTAINER_SELECTOR)) {
      const range = node.ownerDocument.createRange()
      range.selectNodeContents(node)
      return codeParts(node, [range]).map(part => `\n${part.markdown}\n`).join('\n')
    }
    if (isPierreBlockElement(node))
      return serializePierreNodeText(node)
  }
  else if (!(node instanceof DocumentFragment)) {
    return node.textContent ?? ''
  }

  const tag = node instanceof Element
    ? node.tagName.toLowerCase()
    : ''
  const childMd = () => childrenToMarkdown(node)

  switch (tag) {
    case 'strong':
    case 'b':
      return `**${childMd()}**`
    case 'em':
    case 'i':
      return `*${childMd()}*`
    case 'code': {
      // Inline code (not inside <pre> and not Pierre's <code data-code>)
      const text = node.textContent ?? ''
      return `\`${text}\``
    }
    case 'a': {
      const href = (node as HTMLAnchorElement).getAttribute('href') ?? ''
      return href
        ? `[${childMd()}](${href})`
        : childMd()
    }
    case 'span': {
      const el = node as HTMLElement
      const localImage = el.getAttribute(LOCAL_IMAGE_ATTRIBUTE)
      if (localImage) {
        const alt = el.getAttribute(LOCAL_IMAGE_ALT_ATTRIBUTE) ?? ''
        return `![${alt}](${localImage})`
      }
      const mentionHref = el.hasAttribute(MENTION_CHIP_ATTRIBUTE)
        ? el.getAttribute(MENTION_HREF_ATTRIBUTE)
        : null
      if (mentionHref)
        return `[${childMd()}](${mentionHref})`
      const localLink = el.getAttribute(LOCAL_LINK_ATTRIBUTE)
      if (localLink)
        return `[${childMd()}](${localLink})`
      const fragmentLink = el.getAttribute(FRAGMENT_LINK_ATTRIBUTE)
      if (fragmentLink)
        return `[${childMd()}](${fragmentLink})`
      return childMd()
    }
    case 'img': {
      const el = node as HTMLImageElement
      const alt = el.getAttribute('alt') ?? ''
      const src = el.getAttribute('src') ?? ''
      if (!src || src.startsWith('blob:') || src.startsWith('data:'))
        return alt
      return `![${alt}](${src})`
    }
    case 'br':
      return '\n'
    case 'p':
      return `${childMd()}\n\n`
    case 'blockquote': {
      const inner = childMd().replace(TRAILING_NEWLINES_RE, '')
      return `${inner.split('\n').map(line => `> ${line}`).join('\n')}\n`
    }
    case 'ul':
    case 'ol':
      return `${childMd()}\n`
    case 'li': {
      const parent = node instanceof Element
        ? node.parentElement
        : null
      if (parent?.tagName.toLowerCase() === 'ol') {
        const idx = [...parent.children].indexOf(node as Element) + 1
        return `${idx}. ${childMd().trim()}\n`
      }
      return `- ${childMd().trim()}\n`
    }
    case 'h1': return `# ${childMd()}\n\n`
    case 'h2': return `## ${childMd()}\n\n`
    case 'h3': return `### ${childMd()}\n\n`
    case 'h4': return `#### ${childMd()}\n\n`
    case 'h5': return `##### ${childMd()}\n\n`
    case 'h6': return `###### ${childMd()}\n\n`
    case 'hr': return '\n---\n'
    case 'del':
    case 's':
      return `~~${childMd()}~~`
    case 'details':
    case 'dl':
    case 'figure':
      return `${childMd().replace(TRAILING_NEWLINES_RE, '')}\n\n`
    case 'summary':
    case 'figcaption':
    case 'caption':
      return `${childMd().trim()}\n\n`
    case 'dt':
      return `**${childMd().trim()}**\n`
    case 'dd':
      return `${childMd().trim()}\n\n`
    case 'table':
      return `${childMd().replace(TRAILING_NEWLINES_RE, '')}\n\n`
    case 'tr': {
      const cells = [...(node as Element).children]
        .filter(child => child.tagName.toLowerCase() === 'th' || child.tagName.toLowerCase() === 'td')
        .map(cell => nodeToMarkdown(cell).trim())
      return cells.length > 0
        ? `| ${cells.join(' | ')} |\n`
        : `${childMd()}\n`
    }
    case 'div':
      return `${childMd()}\n`
    default:
      return childMd()
  }
}

function lineRangeForRanges(ranges: readonly Range[]): LineRange | null {
  const first = ranges[0]
  const last = ranges.at(-1)
  if (!first || !last)
    return null
  const startLine = resolveStartLine(first)
  const endLine = resolveEndLine(last)
  if (startLine === null || endLine === null)
    return null
  return {
    startLine: Math.min(startLine, endLine),
    endLine: Math.max(startLine, endLine),
  }
}

function parseLineNumAttr(el: Element): number | null {
  const attr = el.getAttribute('data-line-num')
  if (attr == null)
    return null
  const num = Number.parseInt(attr, 10)
  return Number.isNaN(num)
    ? null
    : num
}

function findAncestorLineNum(node: Node | null): number | null {
  let el: Element | null = node instanceof Element
    ? node
    : (node?.parentElement ?? null)
  while (el) {
    const num = parseLineNumAttr(el)
    if (num !== null)
      return num
    if (el.hasAttribute('data-plain-row')) {
      const rowNum = findBoundaryLineNumInNode(el, 'first')
      if (rowNum !== null)
        return rowNum
    }
    el = el.parentElement
  }
  return null
}

function findChildIndexContaining(parent: Element, descendant: Node): number {
  let current: Node | null = descendant
  while (current && current.parentNode !== parent)
    current = current.parentNode
  if (!current)
    return -1
  return Array.prototype.indexOf.call(parent.childNodes, current)
}

function findBoundaryLineNumInNode(node: Node, direction: 'first' | 'last'): number | null {
  if (!(node instanceof Element))
    return null
  const own = parseLineNumAttr(node)
  if (own !== null)
    return own
  if (direction === 'first') {
    const first = node.querySelector('[data-line-num]')
    if (first === null)
      return null
    const parsed = parseLineNumAttr(first)
    if (parsed !== null)
      return parsed
  }
  const matches = node.querySelectorAll('[data-line-num]')
  if (direction === 'first') {
    for (let i = 0; i < matches.length; i++) {
      const num = parseLineNumAttr(matches[i]!)
      if (num !== null)
        return num
    }
  }
  else {
    for (let i = matches.length - 1; i >= 0; i--) {
      const num = parseLineNumAttr(matches[i]!)
      if (num !== null)
        return num
    }
  }
  return null
}

function resolveStartLine(range: Range): number | null {
  const direct = findAncestorLineNum(range.startContainer)
  if (direct !== null)
    return direct
  if (!(range.startContainer instanceof Element))
    return null
  const parent = range.startContainer
  const children = parent.childNodes
  let upperBound: number
  if (range.endContainer === parent) {
    upperBound = Math.min(range.endOffset, children.length)
  }
  else {
    const childIndex = findChildIndexContaining(parent, range.endContainer)
    upperBound = childIndex >= 0
      ? Math.min(childIndex + 1, children.length)
      : children.length
  }
  for (let i = Math.max(0, range.startOffset); i < upperBound; i++) {
    const num = findBoundaryLineNumInNode(children[i]!, 'first')
    if (num !== null)
      return num
  }
  return null
}

function resolveEndLine(range: Range): number | null {
  const direct = findAncestorLineNum(range.endContainer)
  if (direct !== null)
    return direct
  if (!(range.endContainer instanceof Element) || range.endOffset <= 0)
    return null
  const parent = range.endContainer
  const children = parent.childNodes
  let lowerBound: number
  if (range.startContainer === parent) {
    lowerBound = Math.max(0, range.startOffset)
  }
  else {
    const childIndex = findChildIndexContaining(parent, range.startContainer)
    lowerBound = childIndex >= 0
      ? childIndex
      : 0
  }
  const lastIndex = Math.min(range.endOffset, children.length) - 1
  for (let i = lastIndex; i >= lowerBound; i--) {
    const num = findBoundaryLineNumInNode(children[i]!, 'last')
    if (num !== null)
      return num
  }
  return null
}

function nearestElement(node: Node | null): Element | null {
  if (!node)
    return null
  return node instanceof Element ? node : node.parentElement
}

/**
 * Reports whether `node` is a non-quoteable chrome or non-text element.
 * Shared between quote extraction and quote matching so both skip identical subtrees.
 */
export function isSkippedQuoteElement(node: Node): boolean {
  if (!(node instanceof Element))
    return false
  if (node.hasAttribute('data-inline-comment-overlay') || node.hasAttribute('data-selection-skip'))
    return true
  const tag = node.tagName
  if (tag === 'SCRIPT' || tag === 'STYLE' || tag === 'NOSCRIPT' || tag === 'TEMPLATE')
    return true
  try {
    return node.matches(SKIPPED_SELECTION_SELECTOR)
  }
  catch {
    return false
  }
}

function isSkippedNode(node: Node, stopRoot?: Node): boolean {
  let current: Node | null = nearestElement(node)
  while (current && current !== stopRoot) {
    if (isSkippedQuoteElement(current))
      return true
    if (current.parentNode) {
      current = current.parentNode
    }
    else if (isShadowRoot(current)) {
      current = current.host
    }
    else {
      break
    }
  }
  return false
}

function createVisibleTextWalker(doc: Document, root: Node): TreeWalker {
  return doc.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      return isSkippedNode(node)
        ? NodeFilter.FILTER_SKIP
        : NodeFilter.FILTER_ACCEPT
    },
  })
}

function extractRangeText(range: Range): string {
  if (range.collapsed || isSkippedNode(range.commonAncestorContainer))
    return ''
  if (typeof range.cloneContents !== 'function')
    return range.toString()
  const fragment = range.cloneContents()
  const doc = range.startContainer.ownerDocument ?? document
  const walker = createVisibleTextWalker(doc, fragment)
  let out = ''
  for (let node = walker.nextNode(); node !== null; node = walker.nextNode())
    out += node.textContent ?? ''
  return out
}

function rightmostComposedChild(node: Node): Node | null {
  if (node instanceof Element && node.shadowRoot)
    return node.shadowRoot.lastChild
  return node.lastChild
}

function leftmostComposedChild(node: Node): Node | null {
  if (node instanceof Element && node.shadowRoot)
    return node.shadowRoot.firstChild
  return node.firstChild
}

function rightmostNonSkippedLeaf(node: Node): Node {
  let cur = node
  while (!isSkippedQuoteElement(cur)) {
    const child = rightmostComposedChild(cur)
    if (!child)
      break
    cur = child
  }
  return cur
}

function leftmostNonSkippedLeaf(node: Node): Node {
  let cur = node
  while (!isSkippedQuoteElement(cur)) {
    const child = leftmostComposedChild(cur)
    if (!child)
      break
    cur = child
  }
  return cur
}

function previousVisibleTextNode(start: Node, stopRoot: Node): Text | null {
  let node: Node | null = start
  while (node && node !== stopRoot) {
    if (node.previousSibling) {
      node = node.previousSibling
      if (isSkippedQuoteElement(node))
        continue
      node = rightmostNonSkippedLeaf(node)
      if (node.nodeType === Node.TEXT_NODE && !isSkippedNode(node, stopRoot))
        return node as Text
    }
    else if (node.parentNode) {
      node = node.parentNode
    }
    else if (isShadowRoot(node)) {
      node = node.host
    }
    else {
      break
    }
  }
  return null
}

function nextVisibleTextNode(start: Node, stopRoot: Node): Text | null {
  let node: Node | null = start
  while (node && node !== stopRoot) {
    if (node.nextSibling) {
      node = node.nextSibling
      if (isSkippedQuoteElement(node))
        continue
      node = leftmostNonSkippedLeaf(node)
      if (node.nodeType === Node.TEXT_NODE && !isSkippedNode(node, stopRoot))
        return node as Text
    }
    else if (node.parentNode) {
      node = node.parentNode
    }
    else if (isShadowRoot(node)) {
      node = node.host
    }
    else {
      break
    }
  }
  return null
}

function extractPrefixForRange(range: Range, stopRoot: Node, maxContextChars: number): string {
  if (maxContextChars <= 0 || !composedContains(stopRoot, range.startContainer))
    return ''
  let prefix = ''
  let lastRoot: Node = range.startContainer.getRootNode()
  let cur: Node
  if (range.startContainer.nodeType === Node.TEXT_NODE) {
    if (!isSkippedNode(range.startContainer, stopRoot))
      prefix = (range.startContainer.textContent ?? '').slice(0, range.startOffset)
    cur = range.startContainer
  }
  else if (range.startOffset > 0 && range.startContainer.childNodes.length > 0) {
    const prevChild = range.startContainer.childNodes[Math.min(range.startOffset - 1, range.startContainer.childNodes.length - 1)]!
    cur = isSkippedQuoteElement(prevChild) ? prevChild : rightmostNonSkippedLeaf(prevChild)
    if (cur.nodeType === Node.TEXT_NODE && !isSkippedNode(cur, stopRoot)) {
      const text = cur.textContent ?? ''
      if (text) {
        const curRoot = cur.getRootNode()
        prefix = curRoot !== lastRoot ? `${text}\n` : text
        lastRoot = curRoot
      }
    }
  }
  else {
    cur = range.startContainer
  }
  while (prefix.length < maxContextChars) {
    const prev = previousVisibleTextNode(cur, stopRoot)
    if (!prev)
      break
    cur = prev
    const text = prev.textContent ?? ''
    if (!text)
      continue
    const prevRoot = prev.getRootNode()
    if (prevRoot !== lastRoot)
      prefix = `\n${prefix}`
    prefix = text + prefix
    lastRoot = prevRoot
  }
  return prefix.slice(-maxContextChars)
}

function extractSuffixForRange(range: Range, stopRoot: Node, maxContextChars: number): string {
  if (maxContextChars <= 0 || !composedContains(stopRoot, range.endContainer))
    return ''
  let suffix = ''
  let lastRoot: Node = range.endContainer.getRootNode()
  let cur: Node
  if (range.endContainer.nodeType === Node.TEXT_NODE) {
    if (!isSkippedNode(range.endContainer, stopRoot))
      suffix = (range.endContainer.textContent ?? '').slice(range.endOffset)
    cur = range.endContainer
  }
  else if (range.endOffset < range.endContainer.childNodes.length) {
    const nextChild = range.endContainer.childNodes[range.endOffset]!
    cur = isSkippedQuoteElement(nextChild) ? nextChild : leftmostNonSkippedLeaf(nextChild)
    if (cur.nodeType === Node.TEXT_NODE && !isSkippedNode(cur, stopRoot)) {
      const text = cur.textContent ?? ''
      if (text) {
        const curRoot = cur.getRootNode()
        suffix = curRoot !== lastRoot ? `\n${text}` : text
        lastRoot = curRoot
      }
    }
  }
  else {
    cur = range.endContainer
  }
  while (suffix.length < maxContextChars) {
    const next = nextVisibleTextNode(cur, stopRoot)
    if (!next)
      break
    cur = next
    const text = next.textContent ?? ''
    if (!text)
      continue
    const nextRoot = next.getRootNode()
    if (nextRoot !== lastRoot)
      suffix += '\n'
    suffix += text
    lastRoot = nextRoot
  }
  return suffix.slice(0, maxContextChars)
}

/**
 * Extracts exact selected text plus up to `maxContextChars` (default 64) of surrounding prefix
 * and suffix text across Light DOM and open ShadowRoots within `fallbackContainer`, inserting
 * `'\n'` at root boundaries to match `textQuoteMatcher` and skipping non-quoteable chrome.
 */
export function extractQuoteContextFromRanges(
  ranges: readonly Range[],
  fallbackContainer: Node,
  maxContextChars = 64,
): QuoteContextSnippet {
  const first = ranges[0]
  const last = ranges.at(-1)
  if (!first || !last)
    return { exact: '', prefix: '', suffix: '' }

  const exact = ranges.map(extractRangeText).filter(Boolean).join('\n').trim()
  return {
    exact,
    prefix: extractPrefixForRange(first, fallbackContainer, maxContextChars),
    suffix: extractSuffixForRange(last, fallbackContainer, maxContextChars),
  }
}

/**
 * Extracts optional 1-based Markdown source line numbers from `data-md-line-start` /
 * `data-md-line-end` attributes around the selection ranges.
 */
export function extractMarkdownSourceLines(ranges: readonly Range[]): LineRange | undefined {
  const first = ranges[0]
  const last = ranges.at(-1)
  if (!first || !last)
    return undefined
  const findStart = (node: Node): number | undefined => {
    const el = nearestElement(node)?.closest('[data-md-line-start]')
    const raw = el?.getAttribute('data-md-line-start')
    const parsed = raw ? Number.parseInt(raw, 10) : Number.NaN
    return Number.isInteger(parsed) && parsed >= 1 ? parsed : undefined
  }
  const findEnd = (node: Node): number | undefined => {
    const el = nearestElement(node)?.closest('[data-md-line-end], [data-md-line-start]')
    const raw = el?.getAttribute('data-md-line-end') ?? el?.getAttribute('data-md-line-start')
    const parsed = raw ? Number.parseInt(raw, 10) : Number.NaN
    return Number.isInteger(parsed) && parsed >= 1 ? parsed : undefined
  }
  const start = findStart(first.startContainer)
  const end = findEnd(last.endContainer) ?? start
  if (start === undefined || end === undefined)
    return undefined
  return {
    startLine: Math.min(start, end),
    endLine: Math.max(start, end),
  }
}
