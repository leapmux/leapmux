// Worker-side carousel slide splitter and streaming code-fence closure helper.
//
// Kept strictly worker-only (`workerOnlyCode.test.ts`) because `splitCarouselSlides`
// parses slide Markdown via `createMarkdownParser` (`remark-parse` + `remark-gfm`)
// so `<!-- slide -->` lines inside nested fenced or indented code blocks never
// trigger false slide breaks.

import type { Code } from 'mdast'
import { visit } from 'unist-util-visit'
import { createMarkdownParser } from '~/lib/markdownParse'

/** Maximum carousel nesting depth; a carousel fence inside a slide stays a plain code block. */
export const CAROUSEL_MAX_DEPTH = 1

const SLIDE_DELIMITER_RE = /^<!--[ \t]*slide[ \t]*-->[ \t]*$/i
const OPENING_FENCE_RE = /^[ \t>]*(`{3,}|~{3,})/

/**
 * Split a `carousel` fenced block's raw body into non-empty Markdown slides.
 *
 * Parses `raw` with the shared Markdown parser first to collect every `code`
 * node's 1-based line range `[start.line, end.line]`, then splits ONLY on
 * column-zero `<!-- slide -->` lines outside those ranges. Empty or
 * whitespace-only slides are omitted.
 */
export function splitCarouselSlides(raw: string): string[] {
  if (raw.trim() === '')
    return []

  const tree = createMarkdownParser().parse(raw)
  const codeRanges: Array<[number, number]> = []
  visit(tree, 'code', (node) => {
    const startLine = node.position?.start?.line
    const endLine = node.position?.end?.line
    if (startLine !== undefined && endLine !== undefined)
      codeRanges.push([startLine, endLine])
  })

  const isInsideCode = (lineNumber: number): boolean =>
    codeRanges.some(([start, end]) => lineNumber >= start && lineNumber <= end)

  const lines = raw.split(/\r?\n/)
  const slides: string[] = []
  let current: string[] = []

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!
    const lineNumber = i + 1
    if (!isInsideCode(lineNumber) && SLIDE_DELIMITER_RE.test(line)) {
      const slide = current.join('\n')
      if (slide.trim() !== '')
        slides.push(slide)
      current = []
      continue
    }
    current.push(line)
  }

  const tail = current.join('\n')
  if (tail.trim() !== '')
    slides.push(tail)

  return slides
}

/**
 * Return `true` when `node` has a closing fence (or is an indented code block,
 * lacks position offsets, or is closed implicitly by trailing content after
 * its end offset), and `false` for an unclosed streaming fence at EOF.
 */
export function isCodeFenceClosed(source: string, node: Code): boolean {
  const startOffset = node.position?.start?.offset
  const endOffset = node.position?.end?.offset
  if (startOffset === undefined || endOffset === undefined)
    return true

  // Any trailing non-whitespace content past this node means the fence is already
  // closed (explicitly or implicitly by the end of a blockquote or list item).
  if (endOffset < source.trimEnd().length)
    return true

  const slice = source.slice(startOffset, endOffset)
  const lines = slice.split(/\r?\n/)
  const openingMatch = OPENING_FENCE_RE.exec(lines[0] ?? '')
  if (!openingMatch)
    return true

  if (lines.length < 2)
    return false

  const fence = openingMatch[1]!
  const fenceChar = fence[0]!
  const openingLen = fence.length

  // `remark-parse` excludes a true closing fence from `node.value`, whereas a
  // 4-space-indented literal fence marker at EOF stays inside `node.value`.
  const valueLineCount = node.value === ''
    ? 0
    : node.value.split(/\r?\n/).length
  if (lines.length < valueLineCount + 2)
    return false

  const closingRe = new RegExp(`^[ \\t>]*${fenceChar}{${openingLen},}[ \\t]*$`)
  return closingRe.test(lines[lines.length - 1]!)
}
