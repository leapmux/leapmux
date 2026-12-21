// Worker-side remark plugin that turns allowlisted HTML tags into safe MDAST
// nodes while keeping `allowDangerousHtml` disabled.
//
// Supported tags span three tiers:
//   1. Void breaks and inline typographic tags (`<br>`, `<wbr>`, block `<hr>`,
//      `<b>`, `<strong>`, `<i>`, `<em>`, `<u>`, `<s>`, `<del>`, `<ins>`,
//      `<mark>`, `<sub>`, `<sup>`, `<small>`, `<kbd>`, `<code>`, `<samp>`,
//      `<var>`, `<q>`, `<cite>`, `<dfn>`, `<span>`, `<bdi>`, `<bdo>`,
//      `<ruby>`, `<rt>`, `<rp>`).
//   2. Safe structural and table blocks (`<div>`, `<center>`, `<p>`,
//      `<h1>`–`<h6>`, `<blockquote>`, `<ul>`, `<ol>`, `<li>`, `<dl>`, `<dt>`,
//      `<dd>`, `<figure>`, `<figcaption>`, `<pre>`, `<table>`, `<caption>`,
//      `<thead>`, `<tbody>`, `<tfoot>`, `<tr>`, `<th>`, `<td>`) with strictly
//      validated attributes (`align`, `dir`, capped `colspan`/`rowspan`,
//      `scope`, `start`, `reversed`, `type`, `value`).
//   3. Hardened raw `<a href="...">` and `<img src="..." alt width height>`
//      routed through the shared `rehypeBlockRemoteImages` and
//      `rehypeMarkdownLinks` tail so remote images stay blocked, local images
//      hydrate, external links remain untrusted-prompted, and unsafe schemes
//      unwrap.
//
// Every disallowed tag, malformed tag, unclosed paired tag, HTML comment
// (`<!-- ... -->`), and tag inside code fences or backtick spans stays an
// MDAST `html` node so `remarkHtmlAsText` renders it as literal escaped text.
//
// Kept strictly worker-only (`workerOnlyCode.test.ts`) because compact block
// HTML re-parses inner Markdown via `createMarkdownParser`.

import type { Content, Html, Root as MdastRoot, PhrasingContent, ThematicBreak } from 'mdast'
import type { Position } from 'unist'
import { createMarkdownParser } from './markdownParse'

const MAX_SAFE_HTML_DEPTH = 16
const MAX_TABLE_SPAN = 100
const MAX_IMAGE_DIM = 4096
const MAX_LIST_NUMBER = 1_000_000

const HAS_LT_RE = /</

/** Singleton parser reused for inner Markdown inside matched HTML blocks. */
const safeHtmlMarkdownParser = createMarkdownParser()

const INLINE_VOID_TAGS = new Set(['br', 'wbr', 'img'])

const INLINE_PAIRED_TAGS = new Set([
  'b',
  'strong',
  'i',
  'em',
  'u',
  's',
  'del',
  'ins',
  'mark',
  'sub',
  'sup',
  'small',
  'kbd',
  'code',
  'samp',
  'var',
  'q',
  'cite',
  'dfn',
  'span',
  'bdi',
  'bdo',
  'ruby',
  'rt',
  'rp',
  'a',
])

const RUBY_CHILD_TAGS = new Set(['rt', 'rp'])

const BLOCK_PAIRED_TAGS = new Set([
  'div',
  'center',
  'p',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'blockquote',
  'ul',
  'ol',
  'li',
  'dl',
  'dt',
  'dd',
  'figure',
  'figcaption',
  'pre',
  'table',
  'caption',
  'thead',
  'tbody',
  'tfoot',
  'tr',
  'th',
  'td',
])

/** Block tags that flatten parsed children directly into phrasing (never nested `<p>`). */
const PHRASING_ONLY_BLOCKS = new Set([
  'p',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'dt',
  'caption',
])

/** Block tags that unwrap a single `<p>` child into phrasing (matching GFM cells). */
const SINGLE_PARAGRAPH_UNWRAP_BLOCKS = new Set(['th', 'td'])

/** Structural container tags that should only hold structured child elements (ignore whitespace chunks). */
const STRUCTURAL_CONTAINER_BLOCKS = new Set([
  'ul',
  'ol',
  'dl',
  'table',
  'thead',
  'tbody',
  'tfoot',
  'tr',
])

const ALIGNABLE_TAGS = new Set([
  'div',
  'p',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'figure',
  'figcaption',
  'caption',
  'thead',
  'tbody',
  'tfoot',
  'tr',
  'th',
  'td',
])

const DIR_ALLOWED_TAGS = new Set([
  'div',
  'p',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'blockquote',
  'ul',
  'ol',
  'li',
  'dl',
  'dt',
  'dd',
  'figure',
  'figcaption',
  'table',
  'span',
  'bdi',
  'bdo',
])

const VALID_ALIGN_VALUES = new Set(['left', 'center', 'right'])
const VALID_DIR_VALUES = new Set(['ltr', 'rtl', 'auto'])
const VALID_SCOPE_VALUES = new Set(['row', 'col', 'rowgroup', 'colgroup'])
const VALID_OL_TYPE_VALUES = new Set(['1', 'a', 'A', 'i', 'I'])

const NAMED_HTML_ENTITIES: Readonly<Record<string, string>> = {
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: '\'',
  nbsp: '\u00A0',
  ndash: '\u2013',
  mdash: '\u2014',
  hellip: '\u2026',
  copy: '\u00A9',
  reg: '\u00AE',
  trade: '\u2122',
  times: '\u00D7',
  divide: '\u00F7',
  plusmn: '\u00B1',
  laquo: '\u00AB',
  raquo: '\u00BB',
  lsquo: '\u2018',
  rsquo: '\u2019',
  ldquo: '\u201C',
  rdquo: '\u201D',
}

const HTML_ENTITY_RE = /&(?:#x([0-9a-f]{1,6})|#(\d{1,7})|([a-z]{2,10}));/gi

function decodeHtmlEntities(input: string): string {
  if (!input.includes('&'))
    return input
  return input.replace(HTML_ENTITY_RE, (full, hex?: string, dec?: string, named?: string) => {
    if (hex !== undefined) {
      const code = Number.parseInt(hex, 16)
      if (!Number.isFinite(code) || code <= 0 || code > 0x10FFFF || (code >= 0xD800 && code <= 0xDFFF))
        return '\uFFFD'
      return String.fromCodePoint(code)
    }
    if (dec !== undefined) {
      const code = Number.parseInt(dec, 10)
      if (!Number.isFinite(code) || code <= 0 || code > 0x10FFFF || (code >= 0xD800 && code <= 0xDFFF))
        return '\uFFFD'
      return String.fromCodePoint(code)
    }
    if (named !== undefined) {
      const replacement = NAMED_HTML_ENTITIES[named.toLowerCase()]
      if (replacement !== undefined)
        return replacement
    }
    return full
  })
}

function isAsciiWhitespace(code: number): boolean {
  return code === 0x20 || code === 0x09 || code === 0x0A || code === 0x0D || code === 0x0C
}

function isAsciiLetter(code: number): boolean {
  return (code >= 0x41 && code <= 0x5A) || (code >= 0x61 && code <= 0x7A)
}

function isTagNameChar(code: number): boolean {
  return isAsciiLetter(code) || (code >= 0x30 && code <= 0x39)
}

function isAttrNameStart(code: number): boolean {
  return isAsciiLetter(code) || code === 0x5F || code === 0x3A
}

function isAttrNameChar(code: number): boolean {
  return isAttrNameStart(code)
    || (code >= 0x30 && code <= 0x39)
    || code === 0x2E
    || code === 0x2D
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

interface ParsedHtmlTag {
  kind: 'open' | 'close' | 'void'
  tagName: string
  attrs: ReadonlyMap<string, string>
  end: number
}

const EMPTY_ATTRS: ReadonlyMap<string, string> = new Map()

/**
 * Scan one HTML tag starting at `input[index]`.
 *
 * Returns `null` for comments, declarations, malformed tags, or unsupported
 * self-closing syntax on non-void tags. Preserves HTML5 first-wins attribute
 * semantics in `attrs`.
 */
function scanHtmlTag(
  input: string,
  index: number,
  isVoidTag: (tagName: string) => boolean,
  isAllowedTag: (tagName: string) => boolean,
): ParsedHtmlTag | null {
  const len = input.length
  if (index >= len || input.charCodeAt(index) !== 0x3C) // <
    return null
  let pos = index + 1
  if (pos >= len)
    return null

  const isClose = input.charCodeAt(pos) === 0x2F // /
  if (isClose)
    pos++

  if (pos >= len || !isAsciiLetter(input.charCodeAt(pos)))
    return null
  const nameStart = pos
  pos++
  while (pos < len && isTagNameChar(input.charCodeAt(pos)))
    pos++
  const tagName = input.slice(nameStart, pos).toLowerCase()
  if (!isAllowedTag(tagName))
    return null

  if (isClose) {
    if (isVoidTag(tagName))
      return null
    while (pos < len && isAsciiWhitespace(input.charCodeAt(pos)))
      pos++
    if (pos < len && input.charCodeAt(pos) === 0x3E) { // >
      return {
        kind: 'close',
        tagName,
        attrs: EMPTY_ATTRS,
        end: pos + 1,
      }
    }
    return null
  }

  // Opening or void tag: name must be followed by `>`, `/`, or whitespace.
  if (pos < len) {
    const afterName = input.charCodeAt(pos)
    if (afterName !== 0x3E && afterName !== 0x2F && !isAsciiWhitespace(afterName))
      return null
  }

  const voidTag = isVoidTag(tagName)
  let attrs: Map<string, string> | undefined

  while (pos < len) {
    const wsStart = pos
    while (pos < len && isAsciiWhitespace(input.charCodeAt(pos)))
      pos++
    if (pos >= len)
      return null

    const ch = input.charCodeAt(pos)
    if (ch === 0x3E) { // >
      return {
        kind: voidTag
          ? 'void'
          : 'open',
        tagName,
        attrs: attrs ?? EMPTY_ATTRS,
        end: pos + 1,
      }
    }
    if (ch === 0x2F) { // /
      if (!voidTag)
        return null
      if (pos + 1 < len && input.charCodeAt(pos + 1) === 0x3E) {
        return {
          kind: 'void',
          tagName,
          attrs: attrs ?? EMPTY_ATTRS,
          end: pos + 2,
        }
      }
      return null
    }
    if (pos === wsStart)
      return null
    if (!isAttrNameStart(ch))
      return null

    const attrStart = pos
    pos++
    while (pos < len && isAttrNameChar(input.charCodeAt(pos)))
      pos++
    const attrName = input.slice(attrStart, pos).toLowerCase()

    let attrValue = ''
    const beforeEq = pos
    while (pos < len && isAsciiWhitespace(input.charCodeAt(pos)))
      pos++
    if (pos < len && input.charCodeAt(pos) === 0x3D) { // =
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
        attrValue = input.slice(pos, closeQuote)
        pos = closeQuote + 1
      }
      else {
        const valStart = pos
        while (pos < len && isUnquotedAttrChar(input.charCodeAt(pos))) {
          // Stop before `/>` on void tags so `<img src=a.png/>` parses `a.png` cleanly.
          if (voidTag && input.charCodeAt(pos) === 0x2F && pos + 1 < len && input.charCodeAt(pos + 1) === 0x3E)
            break
          pos++
        }
        if (pos === valStart)
          return null
        attrValue = input.slice(valStart, pos)
      }
    }
    else {
      pos = beforeEq
    }

    attrs ??= new Map()
    if (!attrs.has(attrName))
      attrs.set(attrName, attrValue)
  }

  return null
}

function parseBoundedInt(raw: string, min: number, max: number): number | undefined {
  const trimmed = raw.trim()
  if (!/^-?\d+$/.test(trimmed))
    return undefined
  const num = Number.parseInt(trimmed, 10)
  if (!Number.isSafeInteger(num) || num < min || num > max)
    return undefined
  return num
}

function parseImageDimension(raw: string): number | undefined {
  const match = /^\s*(\d+)(?:px)?\s*$/i.exec(raw)
  if (!match)
    return undefined
  const num = Number.parseInt(match[1]!, 10)
  if (!Number.isSafeInteger(num) || num < 1 || num > MAX_IMAGE_DIM)
    return undefined
  return num
}

/**
 * Validate and extract allowlisted HAST properties for `tagName`.
 * Returns `null` when a required attribute (`src` on `<img>`, `href` on `<a>`)
 * is absent or empty, leaving the raw tag as literal escaped text.
 */
function buildSafeProperties(
  tagName: string,
  attrs: ReadonlyMap<string, string>,
): Record<string, string | number | boolean> | null {
  if (tagName === 'img') {
    const rawSrc = attrs.get('src')
    if (rawSrc === undefined)
      return null
    const src = decodeHtmlEntities(rawSrc).trim()
    if (src === '')
      return null
    const props: Record<string, string | number | boolean> = {
      src,
      alt: attrs.has('alt')
        ? decodeHtmlEntities(attrs.get('alt')!)
        : '',
    }
    const widthRaw = attrs.get('width')
    if (widthRaw !== undefined) {
      const width = parseImageDimension(widthRaw)
      if (width !== undefined)
        props.width = width
    }
    const heightRaw = attrs.get('height')
    if (heightRaw !== undefined) {
      const height = parseImageDimension(heightRaw)
      if (height !== undefined)
        props.height = height
    }
    return props
  }

  if (tagName === 'a') {
    const rawHref = attrs.get('href')
    if (rawHref === undefined)
      return null
    const href = decodeHtmlEntities(rawHref).trim()
    if (href === '')
      return null
    return { href }
  }

  if (tagName === 'center')
    return { align: 'center' }

  const props: Record<string, string | number | boolean> = {}

  if (ALIGNABLE_TAGS.has(tagName)) {
    const rawAlign = attrs.get('align')
    if (rawAlign !== undefined) {
      const align = rawAlign.trim().toLowerCase()
      if (VALID_ALIGN_VALUES.has(align))
        props.align = align
    }
  }

  if (DIR_ALLOWED_TAGS.has(tagName)) {
    const rawDir = attrs.get('dir')
    if (rawDir !== undefined) {
      const dir = rawDir.trim().toLowerCase()
      if (VALID_DIR_VALUES.has(dir))
        props.dir = dir
    }
  }

  if (tagName === 'th' || tagName === 'td') {
    const rawColSpan = attrs.get('colspan')
    if (rawColSpan !== undefined) {
      const colSpan = parseBoundedInt(rawColSpan, 1, MAX_TABLE_SPAN)
      if (colSpan !== undefined)
        props.colSpan = colSpan
    }
    const rawRowSpan = attrs.get('rowspan')
    if (rawRowSpan !== undefined) {
      const rowSpan = parseBoundedInt(rawRowSpan, 1, MAX_TABLE_SPAN)
      if (rowSpan !== undefined)
        props.rowSpan = rowSpan
    }
    if (tagName === 'th') {
      const rawScope = attrs.get('scope')
      if (rawScope !== undefined) {
        const scope = rawScope.trim().toLowerCase()
        if (VALID_SCOPE_VALUES.has(scope))
          props.scope = scope
      }
    }
  }

  if (tagName === 'ol') {
    const rawStart = attrs.get('start')
    if (rawStart !== undefined) {
      const start = parseBoundedInt(rawStart, -MAX_LIST_NUMBER, MAX_LIST_NUMBER)
      if (start !== undefined)
        props.start = start
    }
    if (attrs.has('reversed'))
      props.reversed = true
    const rawType = attrs.get('type')
    if (rawType !== undefined) {
      const type = rawType.trim()
      if (VALID_OL_TYPE_VALUES.has(type))
        props.type = type
    }
  }

  if (tagName === 'li') {
    const rawValue = attrs.get('value')
    if (rawValue !== undefined) {
      const value = parseBoundedInt(rawValue, -MAX_LIST_NUMBER, MAX_LIST_NUMBER)
      if (value !== undefined)
        props.value = value
    }
  }

  return props
}

function isAllowedInParentBlock(tagName: string, parentTag: string | undefined): boolean {
  switch (tagName) {
    case 'li':
      return parentTag === 'ul' || parentTag === 'ol'
    case 'dt':
    case 'dd':
      return parentTag === 'dl'
    case 'figcaption':
      return parentTag === 'figure'
    case 'caption':
    case 'thead':
    case 'tbody':
    case 'tfoot':
      return parentTag === 'table'
    case 'tr':
      return parentTag === 'table'
        || parentTag === 'thead'
        || parentTag === 'tbody'
        || parentTag === 'tfoot'
    case 'th':
    case 'td':
      return parentTag === 'tr'
    default:
      return true
  }
}

function makeVoidElementNode(
  tagName: string,
  properties: Record<string, string | number | boolean>,
  position?: Position,
): PhrasingContent {
  return {
    type: 'safeHtmlVoid',
    data: {
      hName: tagName,
      hProperties: properties,
    },
    ...(position !== undefined
      ? { position }
      : {}),
  } as unknown as PhrasingContent
}

function makeInlineElementNode(
  tagName: string,
  properties: Record<string, string | number | boolean>,
  children: PhrasingContent[],
  position?: Position,
): PhrasingContent {
  return {
    type: 'safeHtmlInline',
    data: {
      hName: tagName,
      hProperties: properties,
    },
    children,
    ...(position !== undefined
      ? { position }
      : {}),
  } as unknown as PhrasingContent
}

function makeBlockElementNode(
  tagName: string,
  properties: Record<string, string | number | boolean>,
  children: Content[],
  position?: Position,
): Content {
  const hName = tagName === 'center'
    ? 'div'
    : tagName
  return {
    type: 'safeHtmlBlock',
    data: {
      hName,
      hProperties: properties,
    },
    children,
    ...(position !== undefined
      ? { position }
      : {}),
  } as unknown as Content
}

function makeThematicBreakNode(position?: Position): ThematicBreak {
  return {
    type: 'thematicBreak',
    ...(position !== undefined
      ? { position }
      : {}),
  }
}

// ---------------------------------------------------------------------------
// Stage 2: Inline HTML transformation inside phrasing containers
// ---------------------------------------------------------------------------

interface InlineFrame {
  tagName: string
  properties: Record<string, string | number | boolean>
  openNode: Html
  children: PhrasingContent[]
}

function scanSingleInlineTag(raw: string): ParsedHtmlTag | null {
  const parsed = scanHtmlTag(
    raw,
    0,
    tag => INLINE_VOID_TAGS.has(tag),
    tag => INLINE_VOID_TAGS.has(tag) || INLINE_PAIRED_TAGS.has(tag),
  )
  if (!parsed || parsed.end !== raw.length)
    return null
  return parsed
}

function transformPhrasingChildren(
  children: readonly PhrasingContent[],
  depth: number,
  insideLink: boolean,
  rubyDepth: number,
): PhrasingContent[] {
  if (depth >= MAX_SAFE_HTML_DEPTH)
    return children as PhrasingContent[]

  const out: PhrasingContent[] = []
  const stack: InlineFrame[] = []

  const target = (): PhrasingContent[] =>
    stack.length > 0
      ? stack[stack.length - 1]!.children
      : out

  const isInsideLinkNow = (): boolean =>
    insideLink || stack.some(frame => frame.tagName === 'a')

  const isInsideRubyNow = (): boolean =>
    rubyDepth > 0 || stack.some(frame => frame.tagName === 'ruby')

  for (const child of children) {
    if (child.type === 'html') {
      const parsed = scanSingleInlineTag(child.value)
      if (!parsed) {
        target().push(child)
        continue
      }

      if (parsed.kind === 'void') {
        const props = buildSafeProperties(parsed.tagName, parsed.attrs)
        if (props === null) {
          target().push(child)
          continue
        }
        target().push(makeVoidElementNode(parsed.tagName, props, child.position))
        continue
      }

      if (parsed.kind === 'open') {
        if (depth + stack.length >= MAX_SAFE_HTML_DEPTH) {
          target().push(child)
          continue
        }
        if (parsed.tagName === 'a' && isInsideLinkNow()) {
          target().push(child)
          continue
        }
        if (RUBY_CHILD_TAGS.has(parsed.tagName) && !isInsideRubyNow()) {
          target().push(child)
          continue
        }
        const props = buildSafeProperties(parsed.tagName, parsed.attrs)
        if (props === null) {
          target().push(child)
          continue
        }
        stack.push({
          tagName: parsed.tagName,
          properties: props,
          openNode: child,
          children: [],
        })
        continue
      }

      // Closing tag: find the nearest matching open frame on the stack.
      let matchIdx = -1
      for (let s = stack.length - 1; s >= 0; s--) {
        if (stack[s]!.tagName === parsed.tagName) {
          matchIdx = s
          break
        }
      }
      if (matchIdx === -1) {
        target().push(child)
        continue
      }

      // Unwind any unclosed inner frames as literal nodes so nothing disappears.
      while (stack.length - 1 > matchIdx) {
        const unclosed = stack.pop()!
        target().push(unclosed.openNode, ...unclosed.children)
      }

      const matched = stack.pop()!
      const pos = matched.openNode.position && child.position
        ? { start: matched.openNode.position.start, end: child.position.end }
        : undefined
      target().push(makeInlineElementNode(matched.tagName, matched.properties, matched.children, pos))
      continue
    }

    if (
      child.type === 'strong'
      || child.type === 'emphasis'
      || child.type === 'delete'
      || child.type === 'link'
      || child.type === 'linkReference'
    ) {
      const childInsideLink = isInsideLinkNow() || child.type === 'link' || child.type === 'linkReference'
      child.children = transformPhrasingChildren(
        child.children,
        depth + stack.length + 1,
        childInsideLink,
        rubyDepth + (stack.some(frame => frame.tagName === 'ruby')
          ? 1
          : 0),
      ) as typeof child.children
    }
    target().push(child)
  }

  // Unwind any unclosed open tags back to literal `html` nodes.
  while (stack.length > 0) {
    const unclosed = stack.pop()!
    target().push(unclosed.openNode, ...unclosed.children)
  }

  return out
}

// ---------------------------------------------------------------------------
// Stage 1: Block HTML tokenization & transformation (plus Type-7 inline rescue)
// ---------------------------------------------------------------------------

interface SourceSlicePosition {
  baseLine: number
  baseColumn: number
  baseOffset?: number
}

interface SourceInfo {
  node: Html
  exactSlice: boolean
  lineStarts: number[]
}

interface BlockTagToken {
  kind: 'open' | 'close' | 'void'
  tagName: string
  properties: Record<string, string | number | boolean> | null
  raw: string
  sourceIndex: number
  start: number
  end: number
}

interface BlockChunkToken {
  kind: 'chunk'
  value: string
  sourceIndex: number
  start: number
  end: number
}

interface BlockNodeToken {
  kind: 'node'
  node: Content
  sourceIndex?: number
}

type BlockStreamToken = BlockTagToken | BlockChunkToken | BlockNodeToken

interface BlockFrame {
  openToken: BlockTagToken
  items: BlockStreamToken[]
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

function skipHtmlComment(input: string, index: number): number {
  if (!input.startsWith('<!--', index))
    return -1
  const closeIdx = input.indexOf('-->', index + 4)
  return closeIdx === -1
    ? input.length
    : closeIdx + 3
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

function shiftNodePositions(node: Content | MdastRoot, base: SourceSlicePosition | undefined): void {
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
          ...(base.baseOffset !== undefined && start.offset !== undefined
            ? { offset: base.baseOffset + start.offset }
            : {}),
        },
        end: {
          line: base.baseLine + end.line - 1,
          column: end.line === 1
            ? base.baseColumn + end.column - 1
            : end.column,
          ...(base.baseOffset !== undefined && end.offset !== undefined
            ? { offset: base.baseOffset + end.offset }
            : {}),
        },
      }
    }
  }
  if ('children' in node && Array.isArray(node.children)) {
    for (const child of node.children)
      shiftNodePositions(child as Content, base)
  }
}

function tokenRawText(token: BlockTagToken | BlockChunkToken): string {
  return token.kind === 'chunk'
    ? token.value
    : token.raw
}

/**
 * Tokenize an `html` block node into block-level safe HTML tag tokens (`div`,
 * `p`, `table`, `hr`, etc.) and verbatim `chunk` tokens, ignoring tags inside
 * HTML comments, fenced code blocks, and inline backtick code spans.
 */
function tokenizeBlockHtml(raw: string, sourceIndex: number): (BlockTagToken | BlockChunkToken)[] | null {
  if (!HAS_LT_RE.test(raw))
    return null

  const tokens: (BlockTagToken | BlockChunkToken)[] = []
  let chunkStart = 0
  let fence: { char: string, length: number } | null = null
  let preDepth = 0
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
    if (preDepth === 0) {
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
    }

    let cursor = lineStart
    while (cursor < lineEnd) {
      const ch = raw.charCodeAt(cursor)
      if (preDepth === 0 && ch === 0x60) { // `
        let runEnd = cursor + 1
        while (runEnd < len && raw.charCodeAt(runEnd) === 0x60)
          runEnd++
        const closingEnd = findClosingCodeSpan(raw, runEnd, runEnd - cursor)
        if (closingEnd !== -1) {
          if (closingEnd <= lineEnd) {
            cursor = closingEnd
            continue
          }
          pos = closingEnd
          break
        }
        cursor = runEnd
        continue
      }

      if (ch === 0x3C) { // <
        const commentEnd = skipHtmlComment(raw, cursor)
        if (commentEnd !== -1) {
          if (commentEnd <= lineEnd) {
            cursor = commentEnd
            continue
          }
          pos = commentEnd
          break
        }

        // Inside `<pre>`, only recognize `</pre>` (and nested `<pre>`) as block tags
        // so other tags inside `<pre>` stay raw for `<pre>`'s literal inline pass.
        const matched = scanHtmlTag(
          raw,
          cursor,
          tag => preDepth === 0 && tag === 'hr',
          tag => preDepth > 0
            ? tag === 'pre'
            : (tag === 'hr' || BLOCK_PAIRED_TAGS.has(tag)),
        )
        if (matched !== null) {
          const props = matched.kind === 'close'
            ? null
            : buildSafeProperties(matched.tagName, matched.attrs)
          if (matched.kind === 'close' || props !== null) {
            if (matched.tagName === 'pre') {
              if (matched.kind === 'open')
                preDepth++
              else if (matched.kind === 'close' && preDepth > 0)
                preDepth--
            }
            pushChunk(cursor)
            tokens.push({
              kind: matched.kind,
              tagName: matched.tagName,
              properties: props,
              raw: raw.slice(cursor, matched.end),
              sourceIndex,
              start: cursor,
              end: matched.end,
            })
            cursor = matched.end
            chunkStart = matched.end
            if (cursor > lineEnd) {
              pos = cursor
              break
            }
            continue
          }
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

/**
 * Strip common leading ASCII spaces from every non-empty line in `text` when
 * `dedent` is enabled (used inside matched HTML blocks where 4-space HTML
 * indentation would otherwise turn nested prose into indented code blocks).
 */
function dedentLines(text: string): { value: string, removedSpaces: number } {
  const lines = text.split('\n')
  let minIndent = Number.POSITIVE_INFINITY
  for (const line of lines) {
    if (line.trim() === '')
      continue
    let spaces = 0
    while (spaces < line.length && line.charCodeAt(spaces) === 0x20)
      spaces++
    if (spaces < minIndent)
      minIndent = spaces
    if (minIndent === 0)
      break
  }
  if (!Number.isFinite(minIndent) || minIndent === 0)
    return { value: text, removedSpaces: 0 }
  const dedented = lines
    .map(line => (line.trim() === ''
      ? line
      : line.slice(minIndent)))
    .join('\n')
  return { value: dedented, removedSpaces: minIndent }
}

function computeBaseForRawRun(
  run: readonly (BlockTagToken | BlockChunkToken)[],
  trimLeading: number,
  removedSpaces: number,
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
    baseColumn: point.column + removedSpaces,
    // Omit byte offsets when lines were dedented so artifact slicing cannot use
    // shifted offsets while line numbers remain exact for `rehypeSourceLines`.
    ...(removedSpaces === 0
      ? { baseOffset: point.offset }
      : {}),
  }
}

/**
 * Rescue a CommonMark Type-7 HTML block node (for example a standalone
 * `<img src="...">`, `<br>`, `<a href="..."><img ...></a>`, or `<b>text</b>`
 * on its own line) by converting allowlisted inline tags into phrasing nodes.
 * Returns `null` when the block contains no allowlisted inline HTML.
 */
function transformInlineHtmlBlock(
  raw: string,
  position: Position | undefined,
  depth: number,
  insideLink: boolean,
  forPhrasingParent: boolean,
): Content[] | null {
  if (!HAS_LT_RE.test(raw) || depth >= MAX_SAFE_HTML_DEPTH)
    return null

  const rawTokens: PhrasingContent[] = []
  let chunkStart = 0
  let pos = 0
  const len = raw.length
  let sawCandidate = false

  const pushTextChunk = (end: number) => {
    if (end <= chunkStart)
      return
    const segment = raw.slice(chunkStart, end)
    // Preserve literal whitespace-only gaps between tags as plain text so
    // adjacent inline elements keep natural word spacing without extra `<p>`.
    if (segment.trim() === '') {
      rawTokens.push({ type: 'text', value: segment })
      return
    }
    const hasLeadingInlineSpace = rawTokens.length > 0 && /^[ \t]/.test(segment)
    const hasTrailingInlineSpace = /[ \t]$/.test(segment)
    const { value: dedented } = dedentLines(segment.replace(/^[ \t]*\r?\n/, ''))
    const parsed = safeHtmlMarkdownParser.parse(dedented)
    const phrasing = extractInlinePhrasing(parsed.children, depth + 1, insideLink)
    if (hasLeadingInlineSpace && phrasing.length > 0)
      rawTokens.push({ type: 'text', value: ' ' })
    rawTokens.push(...phrasing)
    if (hasTrailingInlineSpace && phrasing.length > 0)
      rawTokens.push({ type: 'text', value: ' ' })
  }

  while (pos < len) {
    const ch = raw.charCodeAt(pos)
    if (ch === 0x60) { // `
      let runEnd = pos + 1
      while (runEnd < len && raw.charCodeAt(runEnd) === 0x60)
        runEnd++
      const closingEnd = findClosingCodeSpan(raw, runEnd, runEnd - pos)
      if (closingEnd !== -1) {
        pos = closingEnd
        continue
      }
      pos = runEnd
      continue
    }

    if (ch === 0x3C) { // <
      const commentEnd = skipHtmlComment(raw, pos)
      if (commentEnd !== -1) {
        pos = commentEnd
        continue
      }
      const matched = scanHtmlTag(
        raw,
        pos,
        tag => INLINE_VOID_TAGS.has(tag),
        tag => INLINE_VOID_TAGS.has(tag) || INLINE_PAIRED_TAGS.has(tag),
      )
      if (matched !== null) {
        sawCandidate = true
        pushTextChunk(pos)
        rawTokens.push({
          type: 'html',
          value: raw.slice(pos, matched.end),
        })
        pos = matched.end
        chunkStart = matched.end
        continue
      }
    }
    pos++
  }

  if (!sawCandidate)
    return null
  pushTextChunk(len)

  const transformed = transformPhrasingChildren(rawTokens, depth, insideLink, 0)
  const didConvert = transformed.some(node =>
    node.type === 'break' || (node as { type: string }).type === 'safeHtmlVoid' || (node as { type: string }).type === 'safeHtmlInline',
  )
  if (!didConvert)
    return null

  // Trim leading/trailing whitespace-only text nodes around standalone block HTML.
  while (transformed.length > 0) {
    const first = transformed[0]!
    if (first.type === 'text' && first.value.trim() === '')
      transformed.shift()
    else
      break
  }
  while (transformed.length > 0) {
    const last = transformed[transformed.length - 1]!
    if (last.type === 'text' && last.value.trim() === '')
      transformed.pop()
    else
      break
  }

  if (transformed.length === 0)
    return []

  if (forPhrasingParent) {
    return [
      {
        type: 'paragraph',
        children: transformed,
        ...(position !== undefined
          ? { position }
          : {}),
      },
    ]
  }

  // Standalone `<br>` / `<wbr>` lines at block level render directly without
  // extra `<p>` vertical margins around the break.
  const onlyBreaks = transformed.every((node) => {
    if ((node as { type: string }).type !== 'safeHtmlVoid')
      return false
    const hName = (node.data as { hName?: string } | undefined)?.hName
    return hName === 'br' || hName === 'wbr'
  })
  if (onlyBreaks)
    return transformed as unknown as Content[]

  return [
    {
      type: 'paragraph',
      children: transformed,
      ...(position !== undefined
        ? { position }
        : {}),
    },
  ]
}

/**
 * Transform raw text inside `<pre>...</pre>` without running Markdown block
 * parsing: whitespace and Markdown markers (`*`, `#`, `_`) stay verbatim, HTML
 * entities decode cleanly, and nested safe inline tags (`<code>`, `<b>`,
 * `<mark>`, `<span>`, `<a>`, `<br>`, etc.) still render safely.
 */
function transformPreRaw(raw: string, depth: number, insideLink: boolean): PhrasingContent[] {
  if (raw === '')
    return []
  // Match HTML5 `<pre>` behavior: a single leading newline immediately after `<pre>` is ignored.
  const body = raw.startsWith('\r\n')
    ? raw.slice(2)
    : (raw.startsWith('\n')
        ? raw.slice(1)
        : raw)
  if (body === '')
    return []

  const tokens: PhrasingContent[] = []
  let chunkStart = 0
  let pos = 0
  const len = body.length

  const pushLiteral = (end: number) => {
    if (end > chunkStart) {
      tokens.push({
        type: 'text',
        value: decodeHtmlEntities(body.slice(chunkStart, end)),
      })
    }
  }

  while (pos < len) {
    if (body.charCodeAt(pos) === 0x3C) { // <
      const commentEnd = skipHtmlComment(body, pos)
      if (commentEnd !== -1) {
        pos = commentEnd
        continue
      }
      const matched = scanHtmlTag(
        body,
        pos,
        tag => tag === 'br' || tag === 'wbr',
        tag => tag === 'br' || tag === 'wbr' || INLINE_PAIRED_TAGS.has(tag),
      )
      if (matched !== null) {
        pushLiteral(pos)
        tokens.push({
          type: 'html',
          value: body.slice(pos, matched.end),
        })
        pos = matched.end
        chunkStart = matched.end
        continue
      }
    }
    pos++
  }
  pushLiteral(len)

  return transformPhrasingChildren(tokens, depth + 1, insideLink, 0)
}

function extractInlinePhrasing(
  nodes: readonly Content[],
  depth: number,
  insideLink: boolean,
): PhrasingContent[] {
  const out: PhrasingContent[] = []
  const appendInline = (items: readonly PhrasingContent[]) => {
    if (out.length > 0 && items.length > 0)
      out.push({ type: 'text', value: ' ' })
    out.push(...items)
  }

  for (const node of nodes) {
    if (node.type === 'paragraph' || node.type === 'heading') {
      appendInline(transformPhrasingChildren(node.children, depth, insideLink, 0))
    }
    else if (node.type === 'html') {
      const rescued = transformInlineHtmlBlock(node.value, node.position, depth, insideLink, true)
      if (rescued !== null) {
        appendInline(extractInlinePhrasing(rescued, depth + 1, insideLink))
      }
      else {
        appendInline([
          { type: 'html', value: node.value },
        ])
      }
    }
    else if (node.type === 'code') {
      appendInline([
        { type: 'inlineCode', value: node.value },
      ])
    }
    else if ('children' in node && Array.isArray(node.children)) {
      appendInline(extractInlinePhrasing(node.children as Content[], depth, insideLink))
    }
  }
  return out
}

function parseBlockRun(
  run: readonly (BlockTagToken | BlockChunkToken)[],
  sources: ReadonlyMap<number, SourceInfo>,
  depth: number,
  parentTag: string | undefined,
  insideLink: boolean,
  dedent: boolean,
): Content[] {
  const joined = run.map(tokenRawText).join('')
  if (joined.trim() === '')
    return []

  let trimLeading = 0
  let slice = joined
  let cursor = 0
  while (cursor < joined.length) {
    const match = /^[ \t]*\r?\n/.exec(joined.slice(cursor))
    if (!match)
      break
    cursor += match[0].length
  }
  if (cursor > 0) {
    trimLeading = cursor
    slice = joined.slice(cursor)
  }

  const { value: prepared, removedSpaces } = dedent
    ? dedentLines(slice)
    : { value: slice, removedSpaces: 0 }

  const parsed = safeHtmlMarkdownParser.parse(prepared)
  const base = computeBaseForRawRun(run, trimLeading, removedSpaces, sources)
  for (const child of parsed.children)
    shiftNodePositions(child, base)

  if (depth >= MAX_SAFE_HTML_DEPTH)
    return parsed.children
  return transformBlockChildren(parsed.children, depth + 1, parentTag, insideLink)
}

function buildBlockNode(
  frame: BlockFrame,
  closeToken: BlockTagToken,
  sources: ReadonlyMap<number, SourceInfo>,
  depth: number,
  insideLink: boolean,
): Content {
  const tagName = frame.openToken.tagName
  const openInfo = sources.get(frame.openToken.sourceIndex)
  const closeInfo = sources.get(closeToken.sourceIndex)
  const startPoint = openInfo
    ? offsetToPoint(openInfo, frame.openToken.start)
    : undefined
  const endPoint = closeInfo
    ? offsetToPoint(closeInfo, closeToken.end)
    : undefined
  const pos = startPoint && endPoint
    ? { start: startPoint, end: endPoint }
    : undefined

  if (tagName === 'pre') {
    const preChildren: PhrasingContent[] = []
    let rawRun = ''
    const flushPreRaw = () => {
      if (rawRun !== '') {
        preChildren.push(...transformPreRaw(rawRun, depth, insideLink))
        rawRun = ''
      }
    }
    for (const item of frame.items) {
      if (item.kind === 'node') {
        flushPreRaw()
        preChildren.push(...extractInlinePhrasing([item.node], depth + 1, insideLink))
      }
      else {
        rawRun += tokenRawText(item)
      }
    }
    flushPreRaw()
    return makeBlockElementNode('pre', frame.openToken.properties ?? {}, preChildren as unknown as Content[], pos)
  }

  const children: Content[] = []
  let rawRun: (BlockTagToken | BlockChunkToken)[] = []

  const flushRaw = () => {
    if (rawRun.length === 0)
      return
    if (STRUCTURAL_CONTAINER_BLOCKS.has(tagName)) {
      // Structural wrappers (`<table>`, `<thead>`, `<tr>`, `<ul>`, `<ol>`, `<dl>`)
      // drop inter-tag indentation/newlines and keep any unexpected non-whitespace
      // text safely escaped rather than producing stray `<p>` inside `<table>`.
      const raw = rawRun.map(tokenRawText).join('')
      if (raw.trim() !== '') {
        children.push({
          type: 'html',
          value: raw,
        })
      }
      rawRun = []
      return
    }
    children.push(...parseBlockRun(rawRun, sources, depth + 1, tagName, insideLink, true))
    rawRun = []
  }

  for (const item of frame.items) {
    if (item.kind === 'node') {
      flushRaw()
      children.push(item.node)
    }
    else {
      rawRun.push(item)
    }
  }
  flushRaw()

  if (PHRASING_ONLY_BLOCKS.has(tagName)) {
    const phrasing = extractInlinePhrasing(children, depth + 1, insideLink)
    return makeBlockElementNode(tagName, frame.openToken.properties ?? {}, phrasing as unknown as Content[], pos)
  }

  if (
    SINGLE_PARAGRAPH_UNWRAP_BLOCKS.has(tagName)
    && children.length === 1
    && children[0]!.type === 'paragraph'
  ) {
    const onlyParagraph = children[0]!
    return makeBlockElementNode(tagName, frame.openToken.properties ?? {}, onlyParagraph.children as unknown as Content[], pos)
  }

  return makeBlockElementNode(tagName, frame.openToken.properties ?? {}, children, pos)
}

function flushTopLevelTokens(
  items: readonly BlockStreamToken[],
  sources: ReadonlyMap<number, SourceInfo>,
  matchedSourceIndices: ReadonlySet<number>,
  depth: number,
  parentTag: string | undefined,
  insideLink: boolean,
): Content[] {
  const out: Content[] = []
  let rawRun: (BlockTagToken | BlockChunkToken)[] = []

  const flushRaw = () => {
    if (rawRun.length === 0)
      return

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
        out.push(...parseBlockRun(slice, sources, depth, parentTag, insideLink, false))
      }
      else {
        const value = slice.map(tokenRawText).join('')
        if (value !== '') {
          const info = sources.get(startSource)
          const pos = positionForSlice(info, slice[0]!.start, slice[slice.length - 1]!.end)
          const rescued = transformInlineHtmlBlock(value, pos, depth, insideLink, false)
          if (rescued !== null) {
            out.push(...rescued)
          }
          else {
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

function transformDescendantNode(node: Content, depth: number, insideLink: boolean): void {
  if (depth >= MAX_SAFE_HTML_DEPTH)
    return

  if (node.type === 'paragraph' || node.type === 'heading') {
    node.children = transformPhrasingChildren(node.children, depth, insideLink, 0)
    return
  }

  if (node.type === 'blockquote' || node.type === 'listItem' || node.type === 'footnoteDefinition') {
    node.children = transformBlockChildren(node.children as Content[], depth, undefined, insideLink) as typeof node.children
    return
  }

  if (node.type === 'list') {
    for (const item of node.children)
      transformDescendantNode(item, depth, insideLink)
    return
  }

  if (node.type === 'table') {
    for (const row of node.children) {
      for (const cell of row.children)
        cell.children = transformPhrasingChildren(cell.children, depth, insideLink, 0)
    }
    return
  }

  // Handle custom MDAST containers from `remarkDetails` (`detailsContainer` and `detailsSummary`).
  const customType = (node as { type: string }).type
  if (customType === 'detailsContainer' && 'children' in node && Array.isArray(node.children)) {
    ;(node as { children: Content[] }).children = transformBlockChildren(node.children as Content[], depth, 'details', insideLink)
    return
  }
  if (customType === 'detailsSummary' && 'children' in node && Array.isArray(node.children)) {
    ;(node as { children: PhrasingContent[] }).children = transformPhrasingChildren(
      node.children as PhrasingContent[],
      depth,
      insideLink,
      0,
    )
  }
}

function transformBlockChildren(
  children: readonly Content[],
  depth: number,
  parentTag: string | undefined,
  insideLink: boolean,
): Content[] {
  if (depth >= MAX_SAFE_HTML_DEPTH)
    return children as Content[]

  const sources = new Map<number, SourceInfo>()
  const stream: BlockStreamToken[] = []
  let hasBlockTag = false

  for (let i = 0; i < children.length; i++) {
    const child = children[i]!
    if (child.type === 'html') {
      const tokenized = tokenizeBlockHtml(child.value, i)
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
          if (token.kind !== 'chunk')
            hasBlockTag = true
          stream.push(token)
        }
        continue
      }

      // No block tags in this `html` node: attempt Type-7 inline HTML rescue.
      const rescued = transformInlineHtmlBlock(child.value, child.position, depth, insideLink, false)
      if (rescued !== null) {
        for (const rescuedNode of rescued)
          stream.push({ kind: 'node', node: rescuedNode, sourceIndex: i })
        continue
      }
    }

    transformDescendantNode(child, depth, insideLink)
    stream.push({ kind: 'node', node: child, sourceIndex: i })
  }

  if (!hasBlockTag) {
    return stream.map(item => (item as BlockNodeToken).node)
  }

  const topLevel: BlockStreamToken[] = []
  const stack: BlockFrame[] = []
  const matchedSourceIndices = new Set<number>()

  const currentItems = (): BlockStreamToken[] =>
    stack.length > 0
      ? stack[stack.length - 1]!.items
      : topLevel

  const currentParentTag = (): string | undefined =>
    stack.length > 0
      ? stack[stack.length - 1]!.openToken.tagName
      : parentTag

  for (const token of stream) {
    if (token.kind === 'void' && token.tagName === 'hr') {
      matchedSourceIndices.add(token.sourceIndex)
      const info = sources.get(token.sourceIndex)
      const pos = positionForSlice(info, token.start, token.end)
      currentItems().push({
        kind: 'node',
        node: makeThematicBreakNode(pos),
      })
      continue
    }

    if (token.kind === 'open' && depth + stack.length < MAX_SAFE_HTML_DEPTH) {
      if (isAllowedInParentBlock(token.tagName, currentParentTag())) {
        stack.push({ openToken: token, items: [] })
        continue
      }
    }

    if (token.kind === 'close' && stack.length > 0) {
      let matchIdx = -1
      for (let s = stack.length - 1; s >= 0; s--) {
        if (stack[s]!.openToken.tagName === token.tagName) {
          matchIdx = s
          break
        }
      }
      if (matchIdx !== -1) {
        while (stack.length - 1 > matchIdx) {
          const unclosed = stack.pop()!
          currentItems().push(unclosed.openToken, ...unclosed.items)
        }
        const frame = stack.pop()!
        matchedSourceIndices.add(frame.openToken.sourceIndex)
        matchedSourceIndices.add(token.sourceIndex)
        for (const item of frame.items) {
          if (item.kind !== 'node')
            matchedSourceIndices.add(item.sourceIndex)
        }
        const blockNode = buildBlockNode(frame, token, sources, depth + stack.length, insideLink)
        currentItems().push({ kind: 'node', node: blockNode })
        continue
      }
    }

    currentItems().push(token)
  }

  while (stack.length > 0) {
    const unclosed = stack.pop()!
    currentItems().push(unclosed.openToken, ...unclosed.items)
  }

  return flushTopLevelTokens(topLevel, sources, matchedSourceIndices, depth, parentTag, insideLink)
}

/**
 * Remark plugin: convert allowlisted inline and block HTML tags (Tiers 1–3)
 * into safe MDAST nodes while keeping `allowDangerousHtml` off and leaving
 * disallowed, unclosed, malformed, or commented HTML untouched for
 * `remarkHtmlAsText` to escape.
 */
export function remarkSafeHtml() {
  return (tree: MdastRoot) => {
    tree.children = transformBlockChildren(tree.children, 0, undefined, false) as typeof tree.children
  }
}
