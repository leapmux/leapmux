// Worker-side carousel slide splitter and streaming code-fence closure helper.
//
// Kept strictly worker-only (`workerOnlyCode.test.ts`) because `splitCarouselSlides`
// parses slide Markdown via `createMarkdownParser` (`remark-parse` + `remark-gfm`)
// so `<!-- slide -->` lines inside fenced/indented code blocks, multi-line HTML
// comments, raw HTML blocks, or nested containers never trigger false slide breaks.

import type { Code } from 'mdast'
import { createMarkdownParser } from '~/lib/markdownParse'

const SLIDE_DELIMITER_RE = /^<!--[ \t]*slide[ \t]*-->[ \t]*$/i
const SLIDE_DELIMITER_SEARCH_RE = /^<!--[ \t]*slide[ \t]*-->[ \t]*\r?$/im
const OPENING_FENCE_RE = /^[ \t>]*(`{3,}|~{3,})/

/** Singleton parser reused across delimiter-bearing carousels. */
const carouselSlideParser = createMarkdownParser()

/**
 * Split a `carousel` fenced block's raw body into non-empty Markdown slides.
 *
 * Fast-paths delimiter-free bodies without invoking the Markdown parser. When a
 * slide delimiter candidate is present, parses `raw` with `remark-parse` +
 * `remark-gfm` and splits ONLY on top-level `html` nodes starting at column 1
 * whose entire value matches `<!-- slide -->`. Empty or whitespace-only slides
 * are omitted.
 */
export function splitCarouselSlides(raw: string): string[] {
  if (raw.trim() === '')
    return []
  if (!SLIDE_DELIMITER_SEARCH_RE.test(raw))
    return [raw]

  const tree = carouselSlideParser.parse(raw)
  const slides: string[] = []
  let cursor = 0

  for (const node of tree.children) {
    if (node.type !== 'html')
      continue
    const start = node.position?.start
    const end = node.position?.end
    if (
      start?.column !== 1
      || start.offset === undefined
      || end?.offset === undefined
      || !SLIDE_DELIMITER_RE.test(node.value)
    ) {
      continue
    }

    // Trim the single line break immediately preceding this delimiter line.
    let sliceEnd = start.offset
    if (sliceEnd > cursor && raw[sliceEnd - 1] === '\n') {
      sliceEnd -= 1
      if (sliceEnd > cursor && raw[sliceEnd - 1] === '\r')
        sliceEnd -= 1
    }
    const slide = raw.slice(cursor, sliceEnd)
    if (slide.trim() !== '')
      slides.push(slide)

    // Advance past the delimiter line and its trailing line break.
    cursor = end.offset
    if (raw[cursor] === '\r' && raw[cursor + 1] === '\n')
      cursor += 2
    else if (raw[cursor] === '\n')
      cursor += 1
  }

  const tail = raw.slice(cursor)
  if (tail.trim() !== '')
    slides.push(tail)

  return slides
}

/**
 * Return `true` when `node` has a closing fence (or is an indented code block,
 * lacks position offsets, or is closed implicitly by trailing content after
 * its end offset), and `false` for an unclosed streaming fence at EOF.
 */
export function isCodeFenceClosed(source: string, node: Code, requireExplicit = false): boolean {
  const startOffset = node.position?.start?.offset
  const endOffset = node.position?.end?.offset
  if (startOffset === undefined || endOffset === undefined)
    return !requireExplicit

  const slice = source.slice(startOffset, endOffset)
  const lines = slice.split(/\r\n?|\n/u)
  const openingMatch = OPENING_FENCE_RE.exec(lines[0] ?? '')
  if (!openingMatch)
    return !requireExplicit

  const fence = openingMatch[1]!
  const fenceChar = fence[0]!
  const openingLen = fence.length

  // `remark-parse` excludes a true closing fence from `node.value`, whereas a
  // 4-space-indented literal fence marker at EOF stays inside `node.value`.
  const valueLineCount = node.value === ''
    ? 0
    : node.value.split(/\r\n?|\n/u).length
  if (lines.length >= Math.max(2, valueLineCount + 2)) {
    const closingRe = new RegExp(`^[ \\t>]*${fenceChar}{${openingLen},}[ \\t]*$`)
    if (closingRe.test(lines[lines.length - 1]!))
      return true
  }

  if (requireExplicit)
    return false

  // Without an explicit closing fence, check whether trailing text past
  // `endOffset` implicitly closed the fence (such as exiting a blockquote or
  // list item) or only carries streaming container continuations (`>` / spaces).
  const tail = source.slice(endOffset)
  if (tail === '')
    return false

  const lineStart = startOffset === 0
    ? 0
    : Math.max(source.lastIndexOf('\n', startOffset - 1), source.lastIndexOf('\r', startOffset - 1)) + 1
  const inBlockquote = source.slice(lineStart, startOffset).includes('>')
  if (!inBlockquote)
    return !/^[ \t\r\n]*$/.test(tail)

  if (/[^ \t>\r\n]/.test(tail))
    return true

  const afterBreak = !slice.endsWith('\n') && /^\r?\n/.test(tail)
    ? tail.replace(/^\r?\n/, '')
    : tail
  const tailLines = afterBreak.split(/\r?\n/)
  const trailingContinuationOnly = tailLines.every((line, i) =>
    i === tailLines.length - 1
      ? /^[ \t>]*$/.test(line)
      : /^[ \t]*>[ \t>]*$/.test(line),
  )
  return !trailingContinuationOnly
}
