import type { Content, Nodes } from 'mdast'
import { createMarkdownParser } from './markdownParse'

/**
 * The markdown node types whose own `value` IS the text a reader sees.
 *
 * `html` is here on purpose, and it matches what the renderer does: the
 * pipeline shows a raw-HTML run as literal text rather than dropping it (see
 * `remarkHtmlAsText` in `./markdownProcessor.ts`), so a goal that says
 * `Replace <old-token>` must announce those characters too. Matched
 * `<details>` / `<summary>` block wrappers are stripped so screen readers
 * speak their title and body without announcing raw wrapper tags.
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

const DETAILS_TAG_RE = /<(?:(\/)(details|summary)[ \t]*|(details|summary)(?:\s[^>]*)?)>/gi
const MAX_PLAIN_TEXT_REPARSE_DEPTH = 16
const plainTextParser = createMarkdownParser()

function stripMatchedDetailsHtml(children: readonly Content[]): Map<number, string> | undefined {
  // Find matched block-level `<details>...</details>` spans across `html`
  // siblings so only matched wrappers are stripped (unclosed `<details>` and
  // stray tags stay literal text, matching `remarkDetails`).
  interface TagHit {
    nodeIdx: number
    start: number
    end: number
    closing: boolean
    tag: 'details' | 'summary'
  }
  const hits: TagHit[] = []
  for (let i = 0; i < children.length; i++) {
    const child = children[i]!
    if (child.type !== 'html')
      continue
    DETAILS_TAG_RE.lastIndex = 0
    for (let m = DETAILS_TAG_RE.exec(child.value); m !== null; m = DETAILS_TAG_RE.exec(child.value)) {
      if (m[0].endsWith('/>'))
        continue
      const closing = m[1] === '/'
      const tag = (m[2] ?? m[3])!.toLowerCase() as 'details' | 'summary'
      hits.push({
        nodeIdx: i,
        start: m.index,
        end: m.index + m[0].length,
        closing,
        tag,
      })
    }
  }
  if (hits.length < 2)
    return undefined

  const rangesByNode = new Map<number, { start: number, end: number }[]>()
  const addRange = (hit: TagHit) => {
    let list = rangesByNode.get(hit.nodeIdx)
    if (!list) {
      list = []
      rangesByNode.set(hit.nodeIdx, list)
    }
    list.push({ start: hit.start, end: hit.end })
  }

  const stack: { open: TagHit, inner: TagHit[] }[] = []
  for (const hit of hits) {
    if (hit.tag === 'details' && !hit.closing) {
      stack.push({ open: hit, inner: [] })
    }
    else if (hit.tag === 'details' && hit.closing && stack.length > 0) {
      const frame = stack.pop()!
      addRange(frame.open)
      addRange(hit)
      // Strip the first matched `<summary>...</summary>` inside this `<details>`.
      const sumOpenIdx = frame.inner.findIndex(item => item.tag === 'summary' && !item.closing)
      if (sumOpenIdx !== -1) {
        const sumClose = frame.inner.slice(sumOpenIdx + 1).find(item => item.tag === 'summary' && item.closing)
        if (sumClose) {
          addRange(frame.inner[sumOpenIdx]!)
          addRange(sumClose)
        }
      }
    }
    else if (stack.length > 0) {
      stack[stack.length - 1]!.inner.push(hit)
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
      text += '\n'
      cursor = Math.max(cursor, r.end)
    }
    if (cursor < raw.length)
      text += raw.slice(cursor)
    stripped.set(nodeIdx, text)
  }
  return stripped
}

function collect(node: Nodes, out: string[], depth = 0): void {
  if (LITERAL_TYPES.has(node.type)) {
    out.push((node as { value: string }).value)
  }
  else if (node.type === 'image' || node.type === 'imageReference') {
    // The alt text is what the image contributes to a spoken reading.
    out.push(node.alt ?? '')
  }
  else if ('children' in node) {
    const isBlockContainer = BLOCK_CONTAINERS.has(node.type)
    const stripped = depth < MAX_PLAIN_TEXT_REPARSE_DEPTH && isBlockContainer
      ? stripMatchedDetailsHtml(node.children as Content[])
      : undefined
    for (let i = 0; i < node.children.length; i++) {
      const child = node.children[i] as Nodes
      const replacement = stripped?.get(i)
      if (replacement !== undefined) {
        if (replacement.trim() !== '') {
          // Re-parse inner body markdown so `**bold**` inside compact `<details>`
          // strips its syntax markers just like a regular paragraph.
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
