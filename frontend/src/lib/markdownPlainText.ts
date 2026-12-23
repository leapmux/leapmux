import type { Nodes, PhrasingContent, RootContent } from 'mdast'
import { createMarkdownParser } from './markdownParse'

/**
 * The markdown node types whose own `value` IS the text a reader sees.
 *
 * `html` is here on purpose, and it matches what the renderer does: the
 * pipeline shows disallowed or unmatched raw-HTML runs as literal text rather
 * than dropping them (see `remarkHtmlAsText` in `./markdownProcessor.ts`), so
 * a goal that says `Replace <old-token>` must announce those characters too.
 * Matched safe HTML wrapper tags (`<details>`, `<kbd>`, `<div>`, `<table>`,
 * `<a href>`, `<img src>`, `<br>`, `<hr>`, etc.) are stripped so screen readers
 * speak their text and alt descriptions without announcing wrapper markup.
 */
const LITERAL_TYPES = new Set(['text', 'inlineCode', 'code', 'html'])

/**
 * A block whose end is a pause. Joining its siblings with a space would run two
 * sentences together, and a list would read as one long line.
 */
const BLOCK_TYPES = new Set([
  'paragraph',
  'heading',
  'listItem',
  'blockquote',
  'code',
  'tableRow',
  // Each cell too, or two adjacent cells read as one word ("a" + "b" = "ab").
  'tableCell',
  'thematicBreak',
])

const BLOCK_CONTAINERS = new Set([
  'root',
  'blockquote',
  'listItem',
  'footnoteDefinition',
])

const PHRASING_CONTAINERS = new Set([
  'paragraph',
  'heading',
  'tableCell',
  'strong',
  'emphasis',
  'delete',
  'link',
  'linkReference',
])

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

const BLOCK_PAIRED_TAGS = new Set([
  'details',
  'summary',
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

const MAX_PLAIN_TEXT_REPARSE_DEPTH = 16
const plainTextParser = createMarkdownParser()

const TAG_RE = /<!--[\s\S]*?(?:-->|$)|<(\/?)([a-z][a-z0-9]*)(?:\s[^>]*)?(\/?)>/gi
const ATTR_RE = /([a-z_:][\w:.-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`/]+)))?/gi

interface ParsedSimpleTag {
  tag: string
  closing: boolean
  selfClosing: boolean
  raw: string
  src?: string
  alt?: string
  href?: string
}

function extractSimpleAttrs(rawTag: string, tagLen: number): { src?: string, alt?: string, href?: string } {
  const inner = rawTag.slice(1 + tagLen, rawTag.endsWith('/>')
    ? -2
    : -1)
  if (inner.trim() === '')
    return {}
  const result: { src?: string, alt?: string, href?: string } = {}
  ATTR_RE.lastIndex = 0
  for (let m = ATTR_RE.exec(inner); m !== null; m = ATTR_RE.exec(inner)) {
    const name = m[1]!.toLowerCase()
    const val = m[2] ?? m[3] ?? m[4] ?? ''
    if (name === 'src' && result.src === undefined)
      result.src = val
    else if (name === 'alt' && result.alt === undefined)
      result.alt = val
    else if (name === 'href' && result.href === undefined)
      result.href = val
  }
  return result
}

function parseExactInlineTag(raw: string): ParsedSimpleTag | null {
  if (!raw.startsWith('<') || !raw.endsWith('>') || raw.startsWith('<!--'))
    return null
  TAG_RE.lastIndex = 0
  const m = TAG_RE.exec(raw)
  if (!m || m.index !== 0 || m[0].length !== raw.length || m[2] === undefined)
    return null
  const tag = m[2].toLowerCase()
  const closing = m[1] === '/'
  const selfClosing = m[3] === '/'
  if (INLINE_VOID_TAGS.has(tag)) {
    if (closing)
      return null
    if (tag === 'img') {
      const { src, alt } = extractSimpleAttrs(raw, tag.length)
      if (!src || src.trim() === '')
        return null
      return {
        tag,
        closing: false,
        selfClosing,
        raw,
        src,
        alt: alt ?? '',
      }
    }
    return {
      tag,
      closing: false,
      selfClosing,
      raw,
    }
  }
  if (!INLINE_PAIRED_TAGS.has(tag) || selfClosing)
    return null
  if (!closing && tag === 'a') {
    const { href } = extractSimpleAttrs(raw, tag.length)
    if (!href || href.trim() === '')
      return null
    return {
      tag,
      closing: false,
      selfClosing: false,
      raw,
      href,
    }
  }
  return {
    tag,
    closing,
    selfClosing: false,
    raw,
  }
}

function isAllowedInParent(tag: string, parentTag: string | undefined): boolean {
  switch (tag) {
    case 'summary':
      return parentTag === 'details'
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

interface BlockTagHit {
  nodeIdx: number
  start: number
  end: number
  closing: boolean
  tag: string
  replacement: string
  isVoid: boolean
  isInline: boolean
}

function stripMatchedBlockHtml(children: readonly RootContent[]): Map<number, string> | undefined {
  const hits: BlockTagHit[] = []
  for (let i = 0; i < children.length; i++) {
    const child = children[i]!
    if (child.type !== 'html')
      continue
    TAG_RE.lastIndex = 0
    for (let m = TAG_RE.exec(child.value); m !== null; m = TAG_RE.exec(child.value)) {
      if (m[2] === undefined)
        continue // HTML comment
      const raw = m[0]
      const closing = m[1] === '/'
      const tag = m[2].toLowerCase()
      const selfClosing = m[3] === '/'

      if (tag === 'hr') {
        if (!closing) {
          hits.push({
            nodeIdx: i,
            start: m.index,
            end: m.index + raw.length,
            closing: false,
            tag,
            replacement: '\n',
            isVoid: true,
            isInline: false,
          })
        }
        continue
      }
      if (INLINE_VOID_TAGS.has(tag)) {
        if (closing)
          continue
        if (tag === 'img') {
          const { src, alt } = extractSimpleAttrs(raw, tag.length)
          if (!src || src.trim() === '')
            continue
          hits.push({
            nodeIdx: i,
            start: m.index,
            end: m.index + raw.length,
            closing: false,
            tag,
            replacement: alt
              ? ` ${alt} `
              : ' ',
            isVoid: true,
            isInline: true,
          })
        }
        else {
          hits.push({
            nodeIdx: i,
            start: m.index,
            end: m.index + raw.length,
            closing: false,
            tag,
            replacement: tag === 'br'
              ? ' '
              : '',
            isVoid: true,
            isInline: true,
          })
        }
        continue
      }
      if (selfClosing)
        continue
      if (BLOCK_PAIRED_TAGS.has(tag)) {
        hits.push({
          nodeIdx: i,
          start: m.index,
          end: m.index + raw.length,
          closing,
          tag,
          replacement: '\n',
          isVoid: false,
          isInline: false,
        })
        continue
      }
      if (INLINE_PAIRED_TAGS.has(tag)) {
        if (!closing && tag === 'a') {
          const { href } = extractSimpleAttrs(raw, tag.length)
          if (!href || href.trim() === '')
            continue
        }
        hits.push({
          nodeIdx: i,
          start: m.index,
          end: m.index + raw.length,
          closing,
          tag,
          replacement: '',
          isVoid: false,
          isInline: true,
        })
      }
    }
  }
  if (hits.length === 0)
    return undefined

  const rangesByNode = new Map<number, { start: number, end: number, replacement: string }[]>()
  const addRange = (hit: BlockTagHit) => {
    let list = rangesByNode.get(hit.nodeIdx)
    if (!list) {
      list = []
      rangesByNode.set(hit.nodeIdx, list)
    }
    list.push({ start: hit.start, end: hit.end, replacement: hit.replacement })
  }

  const stack: { hit: BlockTagHit, deferred: BlockTagHit[] }[] = []
  const flushDeferred = (items: readonly BlockTagHit[]) => {
    for (const item of items)
      addRange(item)
  }

  for (const hit of hits) {
    if (hit.isVoid) {
      addRange(hit)
      continue
    }
    if (!hit.closing) {
      const parentTag = stack.length > 0
        ? stack[stack.length - 1]!.hit.tag
        : undefined
      if (!hit.isInline && !isAllowedInParent(hit.tag, parentTag))
        continue
      if ((hit.tag === 'rt' || hit.tag === 'rp') && !stack.some(item => item.hit.tag === 'ruby'))
        continue
      stack.push({ hit, deferred: [] })
    }
    else {
      let matchIdx = -1
      for (let s = stack.length - 1; s >= 0; s--) {
        if (stack[s]!.hit.tag === hit.tag) {
          matchIdx = s
          break
        }
      }
      if (matchIdx === -1)
        continue
      const matched = stack[matchIdx]!
      // Preserve any already-closed inner matches that sit inside unclosed frames above `matchIdx`.
      const nestedDeferred: BlockTagHit[] = [...matched.deferred]
      for (let s = matchIdx + 1; s < stack.length; s++)
        nestedDeferred.push(...stack[s]!.deferred)
      stack.length = matchIdx

      // Parent-restricted tags (`<summary>`, `<li>`, `<td>`, etc.) only strip when
      // their enclosing container also closes; standalone tags flush immediately.
      const parentRestricted = !hit.isInline && !isAllowedInParent(hit.tag, undefined)
      if (parentRestricted && stack.length > 0) {
        stack[stack.length - 1]!.deferred.push(matched.hit, hit, ...nestedDeferred)
      }
      else {
        addRange(matched.hit)
        addRange(hit)
        flushDeferred(nestedDeferred)
      }
    }
  }

  if (rangesByNode.size === 0)
    return undefined

  const stripped = new Map<number, string>()
  for (const [nodeIdx, ranges] of rangesByNode) {
    const raw = (children[nodeIdx] as { value: string }).value
    ranges.sort((a, b) => a.start - b.start)
    let cursor = 0
    let text = ''
    for (const r of ranges) {
      if (r.start > cursor)
        text += raw.slice(cursor, r.start)
      text += r.replacement
      cursor = Math.max(cursor, r.end)
    }
    if (cursor < raw.length)
      text += raw.slice(cursor)
    stripped.set(nodeIdx, text)
  }
  return stripped
}

function collectPhrasing(children: readonly PhrasingContent[], out: string[], depth: number): void {
  // Pre-match inline open/close HTML sibling pairs so only matched wrapper tags
  // are stripped while unclosed or stray tags remain literal text.
  const matchedIndices = new Set<number>()
  const parsedByIdx = new Map<number, ParsedSimpleTag>()
  const stack: { idx: number, tag: string }[] = []

  for (let i = 0; i < children.length; i++) {
    const child = children[i]!
    if (child.type !== 'html')
      continue
    const parsed = parseExactInlineTag(child.value)
    if (!parsed)
      continue
    parsedByIdx.set(i, parsed)
    if (INLINE_VOID_TAGS.has(parsed.tag)) {
      matchedIndices.add(i)
      continue
    }
    if (!parsed.closing) {
      if ((parsed.tag === 'rt' || parsed.tag === 'rp') && !stack.some(item => item.tag === 'ruby'))
        continue
      stack.push({ idx: i, tag: parsed.tag })
    }
    else {
      let matchIdx = -1
      for (let s = stack.length - 1; s >= 0; s--) {
        if (stack[s]!.tag === parsed.tag) {
          matchIdx = s
          break
        }
      }
      if (matchIdx === -1)
        continue
      matchedIndices.add(stack[matchIdx]!.idx)
      matchedIndices.add(i)
      stack.length = matchIdx
    }
  }

  for (let i = 0; i < children.length; i++) {
    const child = children[i]!
    if (child.type === 'html' && matchedIndices.has(i)) {
      const parsed = parsedByIdx.get(i)!
      if (parsed.tag === 'br')
        out.push(' ')
      else if (parsed.tag === 'img' && parsed.alt)
        out.push(` ${parsed.alt} `)
      continue
    }
    collect(child as Nodes, out, depth)
  }
}

function collect(node: Nodes, out: string[], depth = 0): void {
  if (node.type === 'break') {
    out.push(' ')
  }
  else if (LITERAL_TYPES.has(node.type)) {
    out.push((node as { value: string }).value)
  }
  else if (node.type === 'image' || node.type === 'imageReference') {
    // The alt text is what the image contributes to a spoken reading.
    out.push(node.alt ?? '')
  }
  else if ('children' in node) {
    if (PHRASING_CONTAINERS.has(node.type)) {
      collectPhrasing(node.children as PhrasingContent[], out, depth)
    }
    else {
      const isBlockContainer = BLOCK_CONTAINERS.has(node.type)
      const stripped = depth < MAX_PLAIN_TEXT_REPARSE_DEPTH && isBlockContainer
        ? stripMatchedBlockHtml(node.children as RootContent[])
        : undefined
      for (let i = 0; i < node.children.length; i++) {
        const child = node.children[i] as Nodes
        const replacement = stripped?.get(i)
        if (replacement !== undefined) {
          if (replacement.trim() !== '') {
            // Re-parse inner body markdown so `**bold**` inside compact HTML
            // blocks strips its syntax markers just like a regular paragraph.
            collect(plainTextParser.parse(replacement) as Nodes, out, depth + 1)
          }
        }
        else {
          collect(child, out, depth)
          if (isBlockContainer && child.type === 'html')
            out.push('\n')
        }
      }
    }
  }
  if (BLOCK_TYPES.has(node.type))
    out.push('\n')
}

/**
 * Reduce markdown SOURCE to the words a person reads.
 *
 * A screen reader given markdown source reads the syntax: "ship the asterisk
 * asterisk auth refactor asterisk asterisk". Anything that announces
 * model-written or user-written prose through `aria-live` has to strip the
 * marks first, because the visible surface renders them and the spoken one
 * cannot.
 *
 * It reuses `createMarkdownParser`, so what counts as a mark here is exactly
 * what the renderer treats as one -- the two cannot drift on, say, whether a
 * `~~strikethrough~~` is syntax.
 *
 * The result is a single line: every block boundary collapses to one space, so
 * the caller can put it inside a sentence.
 */
export function markdownToPlainText(markdown: string): string {
  if (markdown.trim() === '')
    return ''
  const out: string[] = []
  collect(plainTextParser.parse(markdown) as Nodes, out)
  return out.join('').replace(/\s+/g, ' ').trim()
}
