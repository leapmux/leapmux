// Worker-side remark plugin that turns matched `<details>` / `<summary>` HTML
// blocks into safe MDAST container nodes while keeping `allowDangerousHtml`
// disabled. Every other raw HTML tag and every unmatched `<details>` or
// `<summary>` tag remains an `html` node so `remarkHtmlAsText` renders it as
// literal escaped text.
//
// Kept strictly worker-only (`workerOnlyCode.test.ts`) because compact
// `<details>` blocks without blank lines re-parse their inner Markdown body
// through `createMarkdownParser`.

import type { Html, Root as MdastRoot, PhrasingContent, RootContent } from 'mdast'
import type { Position } from 'unist'
import { createMarkdownParser } from './markdownParse'

const DETAILS_OR_SUMMARY_RE = /<\/?(?:details|summary)(?=[\s/>]|$)/i
const MAX_DETAILS_DEPTH = 16

/** Singleton parser reused for compact `<details>` bodies and `<summary>` phrasing. */
const detailsMarkdownParser = createMarkdownParser()

type TagKind = 'details-open' | 'details-close' | 'summary-open' | 'summary-close'

interface SourceSlicePosition {
  baseLine: number
  baseColumn: number
  baseOffset: number
}

interface TagToken {
  kind: TagKind
  open?: boolean
  raw: string
  sourceIndex: number
  start: number
  end: number
}

interface ChunkToken {
  kind: 'chunk'
  value: string
  sourceIndex: number
  start: number
  end: number
}

interface NodeToken {
  kind: 'node'
  node: RootContent
  sourceIndex?: number
}

type StreamToken = TagToken | ChunkToken | NodeToken

interface DetailsFrame {
  openToken: TagToken
  items: StreamToken[]
}

interface SourceInfo {
  node: Html
  exactSlice: boolean
  lineStarts: number[]
}

function isAsciiWhitespace(code: number): boolean {
  return code === 0x20 || code === 0x09 || code === 0x0A || code === 0x0D || code === 0x0C
}

function isAttrNameStart(code: number): boolean {
  return (code >= 0x41 && code <= 0x5A) // A-Z
    || (code >= 0x61 && code <= 0x7A) // a-z
    || code === 0x5F // _
    || code === 0x3A // :
}

function isAttrNameChar(code: number): boolean {
  return isAttrNameStart(code)
    || (code >= 0x30 && code <= 0x39) // 0-9
    || code === 0x2E // .
    || code === 0x2D // -
}

function isUnquotedAttrChar(code: number): boolean {
  return !isAsciiWhitespace(code)
    && code !== 0x22 // "
    && code !== 0x27 // '
    && code !== 0x3D // =
    && code !== 0x3C // <
    && code !== 0x3E // >
    && code !== 0x60 // `
}

/**
 * Try to parse an HTML opening tag `<details ...>` or `<summary ...>` at
 * `input[index]`. Rejects self-closing syntax (`/>`) and malformed attributes.
 * Returns the end offset (exclusive) and whether a boolean `open` attribute was
 * present.
 */
function scanOpenTag(
  input: string,
  index: number,
  tagName: 'details' | 'summary',
): { end: number, hasOpen: boolean } | null {
  const len = input.length
  const nameEnd = index + 1 + tagName.length
  if (nameEnd > len || input[index] !== '<')
    return null
  if (input.slice(index + 1, nameEnd).toLowerCase() !== tagName)
    return null

  let pos = nameEnd
  if (pos < len) {
    const afterName = input.charCodeAt(pos)
    if (afterName !== 0x3E && !isAsciiWhitespace(afterName))
      return null
  }

  let hasOpen = false
  while (pos < len) {
    const wsStart = pos
    while (pos < len && isAsciiWhitespace(input.charCodeAt(pos)))
      pos++
    if (pos >= len)
      return null

    const ch = input.charCodeAt(pos)
    if (ch === 0x3E) // >
      return { end: pos + 1, hasOpen }
    if (pos === wsStart)
      return null
    if (!isAttrNameStart(ch))
      return null

    const attrStart = pos
    pos++
    while (pos < len && isAttrNameChar(input.charCodeAt(pos)))
      pos++
    const attrName = input.slice(attrStart, pos).toLowerCase()
    if (attrName === 'open')
      hasOpen = true

    // Optional `= value`.
    const beforeEq = pos
    while (pos < len && isAsciiWhitespace(input.charCodeAt(pos)))
      pos++
    if (pos < len && input.charCodeAt(pos) === 0x3D) {
      pos++
      while (pos < len && isAsciiWhitespace(input.charCodeAt(pos)))
        pos++
      if (pos >= len)
        return null
      const quote = input.charCodeAt(pos)
      if (quote === 0x22 || quote === 0x27) {
        pos++
        const closeQuote = input.indexOf(String.fromCharCode(quote), pos)
        if (closeQuote === -1)
          return null
        pos = closeQuote + 1
      }
      else {
        const valStart = pos
        while (pos < len && isUnquotedAttrChar(input.charCodeAt(pos)))
          pos++
        if (pos === valStart)
          return null
      }
    }
    else {
      pos = beforeEq
    }
  }
  return null
}

/** Try to parse an HTML closing tag `</details>` or `</summary>` at `input[index]`. */
function scanCloseTag(
  input: string,
  index: number,
  tagName: 'details' | 'summary',
): number | null {
  const len = input.length
  const nameEnd = index + 2 + tagName.length
  if (nameEnd > len || input[index] !== '<' || input[index + 1] !== '/')
    return null
  if (input.slice(index + 2, nameEnd).toLowerCase() !== tagName)
    return null

  let pos = nameEnd
  while (pos < len && isAsciiWhitespace(input.charCodeAt(pos)))
    pos++
  if (pos < len && input.charCodeAt(pos) === 0x3E)
    return pos + 1
  return null
}

function tryMatchTag(input: string, index: number): { kind: TagKind, end: number, open?: boolean } | null {
  if (input.charCodeAt(index) !== 0x3C) // <
    return null
  const next = input.charCodeAt(index + 1)
  if (next === 0x2F) { // /
    const detailsClose = scanCloseTag(input, index, 'details')
    if (detailsClose !== null)
      return { kind: 'details-close', end: detailsClose }
    const summaryClose = scanCloseTag(input, index, 'summary')
    if (summaryClose !== null)
      return { kind: 'summary-close', end: summaryClose }
    return null
  }
  const detailsOpen = scanOpenTag(input, index, 'details')
  if (detailsOpen !== null)
    return { kind: 'details-open', end: detailsOpen.end, open: detailsOpen.hasOpen }
  const summaryOpen = scanOpenTag(input, index, 'summary')
  if (summaryOpen !== null)
    return { kind: 'summary-open', end: summaryOpen.end }
  return null
}

function matchFenceOpen(line: string): { char: string, length: number } | null {
  let pos = 0
  while (pos < line.length && pos < 3 && line.charCodeAt(pos) === 0x20)
    pos++
  if (pos >= line.length)
    return null
  const markerChar = line[pos]
  if (markerChar !== '`' && markerChar !== '~')
    return null
  const start = pos
  while (pos < line.length && line[pos] === markerChar)
    pos++
  const length = pos - start
  if (length < 3)
    return null
  if (markerChar === '`' && line.includes('`', pos))
    return null
  return { char: markerChar, length }
}

function isClosingFenceLine(line: string, fenceChar: string, fenceLen: number): boolean {
  let pos = 0
  let spaces = 0
  while (pos < line.length && line.charCodeAt(pos) === 0x20 && spaces < 3) {
    pos++
    spaces++
  }
  let count = 0
  while (pos < line.length && line[pos] === fenceChar) {
    pos++
    count++
  }
  if (count < fenceLen)
    return false
  while (pos < line.length) {
    const ch = line.charCodeAt(pos)
    if (ch !== 0x20 && ch !== 0x09)
      return false
    pos++
  }
  return true
}

/**
 * Find the closing run of exactly `tickCount` backticks starting at or after
 * `from`, returning the index immediately after the closing run, or `-1`.
 */
function findClosingCodeSpan(input: string, from: number, tickCount: number): number {
  let pos = from
  const len = input.length
  while (pos < len) {
    const nextTick = input.indexOf('`', pos)
    if (nextTick === -1)
      return -1
    let runEnd = nextTick + 1
    while (runEnd < len && input.charCodeAt(runEnd) === 0x60)
      runEnd++
    if (runEnd - nextTick === tickCount)
      return runEnd
    pos = runEnd
  }
  return -1
}

/**
 * Tokenize an `html` block node into `<details>` / `</details>` / `<summary>` /
 * `</summary>` tag tokens and verbatim `chunk` tokens, ignoring tags inside
 * fenced code blocks or inline backtick code spans.
 */
function tokenizeHtmlBlock(raw: string, sourceIndex: number): (TagToken | ChunkToken)[] | null {
  if (!DETAILS_OR_SUMMARY_RE.test(raw))
    return null

  const tokens: (TagToken | ChunkToken)[] = []
  let chunkStart = 0
  let fence: { char: string, length: number } | null = null
  let pos = 0
  const len = raw.length

  const pushChunk = (end: number) => {
    if (end > chunkStart) {
      tokens.push({
        kind: 'chunk',
        value: raw.slice(chunkStart, end),
        sourceIndex,
        start: chunkStart,
        end,
      })
    }
  }

  while (pos < len) {
    const lineStart = pos
    const nl = raw.indexOf('\n', pos)
    const lineEnd = nl === -1
      ? len
      : (nl > lineStart && raw.charCodeAt(nl - 1) === 0x0D
          ? nl - 1
          : nl)
    const nextLineStart = nl === -1
      ? len
      : nl + 1
    const line = raw.slice(lineStart, lineEnd)

    const atPhysicalLineStart = lineStart === 0 || raw.charCodeAt(lineStart - 1) === 0x0A
    if (fence !== null) {
      if (atPhysicalLineStart && isClosingFenceLine(line, fence.char, fence.length))
        fence = null
      pos = nextLineStart
      continue
    }

    const fenceMatch = atPhysicalLineStart
      ? matchFenceOpen(line)
      : null
    if (fenceMatch !== null) {
      fence = fenceMatch
      pos = nextLineStart
      continue
    }

    // Scan the line for inline code spans and `<details>` / `<summary>` tags.
    let cursor = lineStart
    while (cursor < lineEnd) {
      const ch = raw.charCodeAt(cursor)
      if (ch === 0x60) { // `
        let runEnd = cursor + 1
        while (runEnd < len && raw.charCodeAt(runEnd) === 0x60)
          runEnd++
        const closingEnd = findClosingCodeSpan(raw, runEnd, runEnd - cursor)
        if (closingEnd !== -1) {
          if (closingEnd <= lineEnd) {
            cursor = closingEnd
            continue
          }
          // Multi-line inline code span: advance outer line loop past the closing run.
          pos = closingEnd
          break
        }
        cursor = runEnd
        continue
      }

      if (ch === 0x3C) { // <
        const matched = tryMatchTag(raw, cursor)
        if (matched !== null) {
          pushChunk(cursor)
          tokens.push({
            kind: matched.kind,
            ...(matched.open !== undefined
              ? { open: matched.open }
              : {}),
            raw: raw.slice(cursor, matched.end),
            sourceIndex,
            start: cursor,
            end: matched.end,
          })
          cursor = matched.end
          chunkStart = matched.end
          if (cursor > lineEnd) {
            // Multi-line opening tag crossed `\n`; resume scanning from `cursor`.
            pos = cursor
            break
          }
          continue
        }
      }
      cursor++
    }

    if (pos === lineStart)
      pos = nextLineStart
  }

  pushChunk(len)

  const hasTag = tokens.some(token => token.kind !== 'chunk')
  return hasTag
    ? tokens
    : null
}

function buildLineStarts(text: string): number[] {
  const starts = [0]
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) === 0x0A)
      starts.push(i + 1)
  }
  return starts
}

function offsetToPoint(
  info: SourceInfo,
  localOffset: number,
): { line: number, column: number, offset: number } | undefined {
  const start = info.node.position?.start
  if (!info.exactSlice || !start || start.offset === undefined)
    return undefined

  // Binary search the line start containing `localOffset`.
  const starts = info.lineStarts
  let lo = 0
  let hi = starts.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (starts[mid]! <= localOffset)
      lo = mid
    else
      hi = mid - 1
  }
  const lineOffset = lo
  const column = lineOffset === 0
    ? start.column + localOffset
    : (localOffset - starts[lineOffset]!) + 1
  return {
    line: start.line + lineOffset,
    column,
    offset: start.offset + localOffset,
  }
}

function positionForSlice(
  info: SourceInfo | undefined,
  startOffset: number,
  endOffset: number,
): Position | undefined {
  if (!info)
    return undefined
  const start = offsetToPoint(info, startOffset)
  const end = offsetToPoint(info, endOffset)
  if (!start || !end)
    return undefined
  return { start, end }
}

function shiftNodePositions(node: RootContent | MdastRoot, base: SourceSlicePosition | undefined): void {
  if (node.position) {
    if (base === undefined) {
      delete node.position
    }
    else {
      const start = node.position.start
      const end = node.position.end
      node.position = {
        start: {
          line: base.baseLine + start.line - 1,
          column: start.line === 1
            ? base.baseColumn + start.column - 1
            : start.column,
          ...(start.offset !== undefined
            ? { offset: base.baseOffset + start.offset }
            : {}),
        },
        end: {
          line: base.baseLine + end.line - 1,
          column: end.line === 1
            ? base.baseColumn + end.column - 1
            : end.column,
          ...(end.offset !== undefined
            ? { offset: base.baseOffset + end.offset }
            : {}),
        },
      }
    }
  }
  if ('children' in node && Array.isArray(node.children)) {
    for (const child of node.children)
      shiftNodePositions(child as RootContent, base)
  }
}

function tokenRawText(token: TagToken | ChunkToken): string {
  return token.kind === 'chunk'
    ? token.value
    : token.raw
}

function computeBaseForRawRun(
  run: readonly (TagToken | ChunkToken)[],
  trimLeading: number,
  sources: ReadonlyMap<number, SourceInfo>,
): SourceSlicePosition | undefined {
  if (run.length === 0)
    return undefined
  const firstSource = run[0]!.sourceIndex
  for (let i = 1; i < run.length; i++) {
    if (run[i]!.sourceIndex !== firstSource)
      return undefined
  }
  const info = sources.get(firstSource)
  if (!info || !info.exactSlice)
    return undefined
  const startOffset = run[0]!.start + trimLeading
  const point = offsetToPoint(info, startOffset)
  if (!point)
    return undefined
  return {
    baseLine: point.line,
    baseColumn: point.column,
    baseOffset: point.offset,
  }
}

function parseBlockRun(
  run: readonly (TagToken | ChunkToken)[],
  sources: ReadonlyMap<number, SourceInfo>,
  depth: number,
): RootContent[] {
  const joined = run.map(tokenRawText).join('')
  if (joined.trim() === '')
    return []

  // Strip leading blank lines while tracking the exact character count so
  // source-line positions stay aligned with the original document.
  const leadingNewlines = /^[ \t]*\r?\n/.exec(joined)
  let trimLeading = 0
  let slice = joined
  if (leadingNewlines) {
    let cursor = 0
    while (cursor < joined.length) {
      const match = /^[ \t]*\r?\n/.exec(joined.slice(cursor))
      if (!match)
        break
      cursor += match[0].length
    }
    trimLeading = cursor
    slice = joined.slice(cursor)
  }

  const parsed = detailsMarkdownParser.parse(slice)
  const base = computeBaseForRawRun(run, trimLeading, sources)
  for (const child of parsed.children)
    shiftNodePositions(child, base)

  if (depth >= MAX_DETAILS_DEPTH)
    return parsed.children
  return transformChildren(parsed.children, depth + 1)
}

function extractInlinePhrasing(nodes: readonly RootContent[]): PhrasingContent[] {
  const out: PhrasingContent[] = []
  const appendInline = (items: readonly PhrasingContent[]) => {
    if (out.length > 0 && items.length > 0)
      out.push({ type: 'text', value: ' ' })
    out.push(...items)
  }

  for (const node of nodes) {
    if (node.type === 'paragraph' || node.type === 'heading') {
      appendInline(node.children)
    }
    else if (node.type === 'html') {
      appendInline([
        { type: 'html', value: node.value },
      ])
    }
    else if (node.type === 'code') {
      appendInline([
        { type: 'inlineCode', value: node.value },
      ])
    }
    else if ('children' in node && Array.isArray(node.children)) {
      appendInline(extractInlinePhrasing(node.children as RootContent[]))
    }
  }
  return out
}

function parseSummaryItems(
  items: readonly StreamToken[],
  sources: ReadonlyMap<number, SourceInfo>,
): PhrasingContent[] {
  const out: PhrasingContent[] = []
  let rawRun: (TagToken | ChunkToken)[] = []

  const flushRaw = () => {
    if (rawRun.length === 0)
      return
    const raw = rawRun.map(tokenRawText).join('')
    const trimmed = raw.trim()
    if (trimmed !== '') {
      const trimLeading = raw.length - raw.trimStart().length
      const parsed = detailsMarkdownParser.parse(trimmed)
      const base = computeBaseForRawRun(rawRun, trimLeading, sources)
      for (const child of parsed.children)
        shiftNodePositions(child, base)
      const phrasing = extractInlinePhrasing(parsed.children)
      if (out.length > 0 && phrasing.length > 0)
        out.push({ type: 'text', value: ' ' })
      out.push(...phrasing)
    }
    rawRun = []
  }

  for (const item of items) {
    if (item.kind === 'node') {
      flushRaw()
      const phrasing = extractInlinePhrasing([item.node])
      if (out.length > 0 && phrasing.length > 0)
        out.push({ type: 'text', value: ' ' })
      out.push(...phrasing)
    }
    else {
      rawRun.push(item)
    }
  }
  flushRaw()
  return out
}

function makeDetailsSummaryNode(children: PhrasingContent[], position?: Position): RootContent {
  return {
    type: 'detailsSummary',
    data: {
      hName: 'summary',
    },
    children,
    ...(position !== undefined
      ? { position }
      : {}),
  } as unknown as RootContent
}

function makeDetailsNode(open: boolean, children: RootContent[], position?: Position): RootContent {
  return {
    type: 'detailsContainer',
    data: {
      hName: 'details',
      hProperties: open
        ? { open: true }
        : {},
    },
    children,
    ...(position !== undefined
      ? { position }
      : {}),
  } as unknown as RootContent
}

function buildDetailsNode(
  frame: DetailsFrame,
  closeToken: TagToken,
  sources: ReadonlyMap<number, SourceInfo>,
  depth: number,
): RootContent {
  const items = frame.items
  let bodyStart = 0
  let summaryNode: RootContent | undefined

  // Skip leading whitespace-only chunks before checking for a leading `<summary>`.
  let firstNonWs = 0
  while (
    firstNonWs < items.length
    && items[firstNonWs]!.kind === 'chunk'
    && (items[firstNonWs] as ChunkToken).value.trim() === ''
  ) {
    firstNonWs++
  }

  if (firstNonWs < items.length && items[firstNonWs]!.kind === 'summary-open') {
    const summaryOpen = items[firstNonWs] as TagToken
    let closeIdx = -1
    for (let i = firstNonWs + 1; i < items.length; i++) {
      if (items[i]!.kind === 'summary-close') {
        closeIdx = i
        break
      }
    }
    if (closeIdx !== -1) {
      const summaryClose = items[closeIdx] as TagToken
      const summaryChildren = parseSummaryItems(items.slice(firstNonWs + 1, closeIdx), sources)
      const startPos = offsetToPoint(sources.get(summaryOpen.sourceIndex)!, summaryOpen.start)
      const endPos = offsetToPoint(sources.get(summaryClose.sourceIndex)!, summaryClose.end)
      const summaryPos = startPos && endPos
        ? { start: startPos, end: endPos }
        : undefined
      summaryNode = makeDetailsSummaryNode(summaryChildren, summaryPos)
      bodyStart = closeIdx + 1
    }
  }

  const bodyChildren: RootContent[] = []
  let rawRun: (TagToken | ChunkToken)[] = []
  const flushBodyRaw = () => {
    if (rawRun.length === 0)
      return
    bodyChildren.push(...parseBlockRun(rawRun, sources, depth + 1))
    rawRun = []
  }

  for (let i = bodyStart; i < items.length; i++) {
    const item = items[i]!
    if (item.kind === 'node') {
      flushBodyRaw()
      bodyChildren.push(item.node)
    }
    else {
      rawRun.push(item)
    }
  }
  flushBodyRaw()

  const openInfo = sources.get(frame.openToken.sourceIndex)
  const closeInfo = sources.get(closeToken.sourceIndex)
  const startPoint = openInfo
    ? offsetToPoint(openInfo, frame.openToken.start)
    : undefined
  const endPoint = closeInfo
    ? offsetToPoint(closeInfo, closeToken.end)
    : undefined
  const detailsPos = startPoint && endPoint
    ? { start: startPoint, end: endPoint }
    : undefined

  // Synthesize the HTML default "Details" summary when none was supplied so
  // every Markdown disclosure card renders with consistent styling instead of
  // an unstyleable UA shadow-DOM summary.
  const effectiveSummary = summaryNode ?? makeDetailsSummaryNode([
    { type: 'text', value: 'Details' },
  ])
  const children = [effectiveSummary, ...bodyChildren]
  return makeDetailsNode(frame.openToken.open === true, children, detailsPos)
}

function flushTopLevelTokens(
  items: readonly StreamToken[],
  sources: ReadonlyMap<number, SourceInfo>,
  matchedSourceIndices: ReadonlySet<number>,
  depth: number,
): RootContent[] {
  const out: RootContent[] = []
  let rawRun: (TagToken | ChunkToken)[] = []

  const flushRaw = () => {
    if (rawRun.length === 0)
      return

    // Group raw tokens by whether their originating `html` node participated in
    // a matched `<details>` pair. Unmatched `html` nodes stay untouched literal
    // `html` nodes; trailing/leading Markdown inside a split `html` node parses
    // as normal Markdown (which still keeps raw HTML tags as literal `html`).
    let i = 0
    while (i < rawRun.length) {
      const startSource = rawRun[i]!.sourceIndex
      const isMatchedSource = matchedSourceIndices.has(startSource)
      let j = i + 1
      while (j < rawRun.length && matchedSourceIndices.has(rawRun[j]!.sourceIndex) === isMatchedSource) {
        if (!isMatchedSource && rawRun[j]!.sourceIndex !== startSource)
          break
        j++
      }
      const slice = rawRun.slice(i, j)
      if (isMatchedSource) {
        out.push(...parseBlockRun(slice, sources, depth))
      }
      else {
        const value = slice.map(tokenRawText).join('')
        if (value !== '') {
          const info = sources.get(startSource)
          const pos = positionForSlice(info, slice[0]!.start, slice[slice.length - 1]!.end)
          const htmlNode: Html = {
            type: 'html',
            value,
            ...(pos !== undefined
              ? { position: pos }
              : {}),
          }
          out.push(htmlNode)
        }
      }
      i = j
    }

    rawRun = []
  }

  for (const item of items) {
    if (item.kind === 'node') {
      flushRaw()
      out.push(item.node)
    }
    else {
      rawRun.push(item)
    }
  }
  flushRaw()
  return out
}

function transformDescendantContainers(node: RootContent, depth: number): void {
  if (depth >= MAX_DETAILS_DEPTH)
    return
  if (
    node.type === 'blockquote'
    || node.type === 'listItem'
    || node.type === 'footnoteDefinition'
  ) {
    node.children = transformChildren(node.children as RootContent[], depth) as typeof node.children
    return
  }
  if (node.type === 'list') {
    for (const item of node.children)
      transformDescendantContainers(item, depth)
  }
}

function transformChildren(children: readonly RootContent[], depth: number): RootContent[] {
  const sources = new Map<number, SourceInfo>()
  const stream: StreamToken[] = []
  let hasDetailsOpen = false

  for (let i = 0; i < children.length; i++) {
    const child = children[i]!
    if (child.type === 'html') {
      const tokenized = tokenizeHtmlBlock(child.value, i)
      if (tokenized !== null) {
        const startOff = child.position?.start.offset
        const endOff = child.position?.end.offset
        const exactSlice = startOff !== undefined
          && endOff !== undefined
          && (endOff - startOff) === child.value.length
        sources.set(i, {
          node: child,
          exactSlice,
          lineStarts: exactSlice
            ? buildLineStarts(child.value)
            : [],
        })
        for (const token of tokenized) {
          if (token.kind === 'details-open')
            hasDetailsOpen = true
          stream.push(token)
        }
        continue
      }
    }
    transformDescendantContainers(child, depth)
    stream.push({ kind: 'node', node: child, sourceIndex: i })
  }

  if (!hasDetailsOpen)
    return children as RootContent[]

  const topLevel: StreamToken[] = []
  const stack: DetailsFrame[] = []
  const matchedSourceIndices = new Set<number>()

  const currentItems = (): StreamToken[] =>
    stack.length > 0
      ? stack[stack.length - 1]!.items
      : topLevel

  for (const token of stream) {
    if (token.kind === 'details-open' && depth + stack.length < MAX_DETAILS_DEPTH) {
      stack.push({ openToken: token, items: [] })
      continue
    }
    if (token.kind === 'details-close' && stack.length > 0) {
      const frame = stack.pop()!
      matchedSourceIndices.add(frame.openToken.sourceIndex)
      matchedSourceIndices.add(token.sourceIndex)
      for (const item of frame.items) {
        if (item.kind !== 'node')
          matchedSourceIndices.add(item.sourceIndex)
      }
      const detailsNode = buildDetailsNode(frame, token, sources, depth + stack.length)
      currentItems().push({ kind: 'node', node: detailsNode })
      continue
    }
    currentItems().push(token)
  }

  // Unwind any unclosed `<details>` frames back to literal tokens so streaming
  // or malformed input renders as literal text until a closing `</details>` arrives.
  while (stack.length > 0) {
    const unclosed = stack.pop()!
    const target = currentItems()
    target.push(unclosed.openToken, ...unclosed.items)
  }

  if (matchedSourceIndices.size === 0)
    return children as RootContent[]

  return flushTopLevelTokens(topLevel, sources, matchedSourceIndices, depth)
}

/**
 * Remark plugin: convert matched block-level `<details>` / `<summary>` tags into
 * safe MDAST container nodes (`hName: 'details'` / `'summary'`).
 *
 * Keeps `allowDangerousHtml` off and drops every attribute except the boolean
 * `open` attribute on `<details>`. Unclosed `<details>`, stray `</details>` or
 * `<summary>` tags, inline mentions inside paragraphs, and tags inside code
 * fences or backtick spans remain untouched so `remarkHtmlAsText` renders them
 * as escaped literal text.
 */
export function remarkDetails() {
  return (tree: MdastRoot) => {
    tree.children = transformChildren(tree.children, 0) as typeof tree.children
  }
}
