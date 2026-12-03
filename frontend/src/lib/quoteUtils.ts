import {
  LOCAL_IMAGE_ALT_ATTRIBUTE,
  LOCAL_IMAGE_ATTRIBUTE,
  LOCAL_LINK_ATTRIBUTE,
} from './localLinks'
import {
  isShadowRoot,
  selectionRangesInContainer,
  serializePierreNodeText,
  SKIPPED_SELECTION_SELECTOR,
} from './shadowDomSelection'

interface LineRange {
  startLine: number
  endLine: number
  beforeChange?: boolean
}

export interface SelectionExcerpt {
  markdown: string
  source?: {
    filePath?: string | undefined
    lines?: LineRange | undefined
  }
}

export function formatSelectionExcerpt(
  excerpt: SelectionExcerpt,
  quote: boolean,
  filePath?: string,
): string {
  const body = quote
    ? formatChatQuote(excerpt.markdown)
    : excerpt.markdown
  const path = filePath ?? excerpt.source?.filePath
  if (!path)
    return body
  const lines = excerpt.source?.lines
  const location = lines
    ? ` (Line ${lines.startLine}${lines.startLine === lines.endLine
      ? ''
      : `-${lines.endLine}`}${lines.beforeChange ? ', before change' : ''})`
    : ''
  return `From ${formatFileMention(path)}${location}:\n\n${body}`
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

function fenceCode(text: string, language = ''): string {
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

function codeFilePath(code: Element): string | undefined {
  let element = code
  for (;;) {
    const path = element.closest('[data-file-path]')?.getAttribute('data-file-path')
    if (path)
      return path
    const root = element.getRootNode()
    if (!isShadowRoot(root))
      return undefined
    element = root.host
  }
}

function diffChangeMarker(line: Element): string {
  const kind = line.getAttribute('data-line-type') ?? line.getAttribute('data-plain-diff-change')
  if (kind === 'change-deletion' || kind === 'deletion')
    return '-'
  if (kind === 'change-addition' || kind === 'addition')
    return '+'
  return ' '
}

function diffLineSide(line: Element): 'before' | 'after' | undefined {
  const marker = diffChangeMarker(line)
  if (marker === '-' || line.closest('[data-deletions], [data-selection-diff-side="before"]'))
    return 'before'
  if (marker === '+' || line.closest('[data-additions], [data-selection-diff-side="after"]'))
    return 'after'
  return undefined
}

/** Intersect the browser's ranges with each code line, excluding diff chrome. */
function selectedDiffLines(code: Element, ranges: readonly Range[]) {
  const rows = code.querySelectorAll('[data-line], [data-plain-line][data-line-num]')
  const selected = []
  for (const row of rows) {
    if (row.closest(SKIPPED_SELECTION_SELECTOR))
      continue
    for (const range of ranges) {
      if (!range.intersectsNode(row))
        continue
      const rowRange = row.ownerDocument.createRange()
      rowRange.selectNodeContents(row)
      const clipped = range.cloneRange()
      if (range.compareBoundaryPoints(Range.START_TO_START, rowRange) < 0)
        clipped.setStart(row, 0)
      if (range.compareBoundaryPoints(Range.END_TO_END, rowRange) > 0)
        clipped.setEnd(row, row.childNodes.length)
      if (!clipped.collapsed) {
        selected.push({
          row,
          range: clipped,
          side: diffLineSide(row),
        })
      }
    }
  }
  return selected
}

function diffLineRange(lines: ReturnType<typeof selectedDiffLines>, beforeChange: boolean): LineRange | undefined {
  const numbers = lines.map(({ row, side }) => {
    const alternate = beforeChange && side === undefined
      ? row.getAttribute('data-alt-line')
      : null
    return Number(alternate ?? row.getAttribute('data-line-num') ?? row.getAttribute('data-line'))
  })
  const first = numbers[0]
  if (first === undefined || first <= 0 || numbers.some((line, index) => !Number.isSafeInteger(line) || line !== first + index))
    return undefined
  return { startLine: first, endLine: first + numbers.length - 1, beforeChange }
}

function codeExcerpt(code: Element, ranges: readonly Range[]): SelectionExcerpt {
  const source = {
    filePath: codeFilePath(code),
  }
  let lines: LineRange | undefined
  if (code.matches(DIFF_SELECTOR)) {
    const selected = selectedDiffLines(code, ranges)
    const sides = new Set(selected.map(line => line.side))
    if (sides.has('before') && sides.has('after')) {
      const text = selected.map(({ row, range }) =>
        diffChangeMarker(row) + serializePierreNodeText(range.cloneContents()).replace(/\n$/, ''),
      ).join('\n')
      return {
        markdown: fenceCode(text, 'diff'),
        source,
      }
    }
    lines = diffLineRange(selected, sides.has('before'))
  }
  else {
    lines = lineRangeForRanges(ranges) ?? undefined
  }
  const text = ranges.map(range => serializePierreNodeText(range.cloneContents())).join('\n')
  return {
    markdown: fenceCode(text, codeLanguage(code)),
    source: { ...source, lines },
  }
}

/**
 * Extract markdown-like text from a DOM selection, preserving inline formatting
 * and serializing open Shadow DOM segments in document order.
 * Falls back to plain `selection.toString()` when no container is passed and
 * no range is available.
 */
export function extractSelectionExcerpt(
  selection: Selection,
  container?: Node,
  preResolvedRanges?: readonly Range[],
): SelectionExcerpt {
  const ranges = preResolvedRanges ?? selectionRangesInContainer(selection, container ?? document)
  if (ranges.length === 0) {
    return {
      markdown: container
        ? ''
        : selection.toString(),
    }
  }

  const firstCode = codeContainerForRange(ranges[0]!)
  if (firstCode && ranges.every(range => codeContainerForRange(range) === firstCode))
    return codeExcerpt(firstCode, ranges)

  const parts: string[] = []
  for (const range of ranges) {
    if (typeof range.cloneContents === 'function') {
      const fragment = range.cloneContents()
      const code = codeContainerForRange(range)
      const md = code
        ? codeExcerpt(code, [range]).markdown
        : nodeToMarkdown(fragment).trim()
      if (md)
        parts.push(md)
    }
    else {
      const text = (Object.hasOwn(range, 'toString') || range instanceof Range)
        ? range.toString().trim()
        : selection.toString().trim()
      if (text)
        parts.push(text)
    }
  }
  return {
    markdown: parts.join('\n\n'),
  }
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

/** Convert a DOM node tree to a markdown string, preserving inline formatting. */
export function nodeToMarkdown(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE)
    return node.textContent ?? ''

  if (node instanceof Element) {
    if (node.matches(SKIPPED_SELECTION_SELECTOR))
      return ''
    if (node.matches(CODE_CONTAINER_SELECTOR)) {
      if (node.matches(DIFF_SELECTOR)) {
        const range = node.ownerDocument.createRange()
        range.selectNodeContents(node)
        return `\n${codeExcerpt(node, [range]).markdown}\n`
      }
      const code = node.querySelector('code')
      const text = node.matches('pre:not([data-file], [data-diff])')
        ? code?.textContent ?? node.textContent ?? ''
        : serializePierreNodeText(node)
      return text.length > 0
        ? `\n${fenceCode(text, codeLanguage(node))}\n`
        : ''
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
      const localLink = el.getAttribute(LOCAL_LINK_ATTRIBUTE)
      if (localLink)
        return `[${childMd()}](${localLink})`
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
    case 'div':
      return `${childMd()}\n`
    default:
      return childMd()
  }
}

/**
 * Extract line range from a DOM selection by inspecting the first segment's
 * start boundary and the last segment's end boundary for `data-line-num`.
 */
export function extractLineRange(
  selection: Selection,
  container?: Node,
  preResolvedRanges?: readonly Range[],
): { startLine: number, endLine: number } | null {
  const ranges = preResolvedRanges ?? selectionRangesInContainer(selection, container ?? document)
  return lineRangeForRanges(ranges, selection)
}

function lineRangeForRanges(ranges: readonly Range[], selection?: Selection): LineRange | null {
  const first = ranges[0]
  const last = ranges.at(-1)
  if (!first || !last)
    return null
  const startLine = first.startContainer
    ? resolveStartLine(first)
    : findAncestorLineNum(selection?.anchorNode ?? null)
  const endLine = last.endContainer
    ? resolveEndLine(last)
    : findAncestorLineNum(selection?.focusNode ?? null)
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
