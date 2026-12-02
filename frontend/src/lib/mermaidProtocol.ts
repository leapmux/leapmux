// Shared wire protocol and runtime constants for the Mermaid render pipeline.
//
// Kept as a zero-dependency leaf module so both the main thread
// (`mermaidWorkerClient.ts`, `renderMermaid.ts`, `MermaidBlock.tsx`) and the
// dedicated Pele worker (`mermaidWorker.ts`, `mermaidSanitize.ts`) can import
// these types, constants, and header scanners without pulling any worker-only
// code into the browser main bundle.

/** Data attribute stamped on sanitized `<g>` wrappers for verified external http(s) diagram links. */
export const DIAGRAM_LINK_ATTRIBUTE = 'data-diagram-link'

/** Data attribute stamped on sanitized `<g>` wrappers for verified local workspace diagram links. */
export const DIAGRAM_LOCAL_LINK_ATTRIBUTE = 'data-diagram-local-link'

/** Request posted from the main thread to `mermaidWorker.ts`. */
export interface MermaidRenderRequest {
  type: 'render-mermaid'
  id: number
  source: string
  fontFamily: string
  fontFamilyMono: string
  /** Epoch milliseconds for deterministic Gantt dates (omitted when the diagram is not Gantt). */
  nowMs?: number
}

/** Error codes produced by the Mermaid worker pipeline and its client bridge. */
export type MermaidRenderErrorCode
  = | 'unsupported-diagram'
    | 'syntax'
    | 'semantic'
    | 'limit'
    | 'sanitize'
    | 'timeout-or-crash'
    | 'unknown'

/** Completed Mermaid diagram render result shared by the worker client and cache. */
export type MermaidRenderResult
  = | { ok: true, svg: string, width: number, height: number, diagramType: string }
    | { ok: false, errorCode: MermaidRenderErrorCode, message: string, retryable: boolean, line?: number, column?: number }

/** Shared non-retryable failure returned when the Mermaid worker times out, crashes, or cannot spawn. */
export const MERMAID_TIMEOUT_OR_CRASH_FAILURE: MermaidRenderResult = {
  ok: false,
  errorCode: 'timeout-or-crash',
  message: 'Diagram render timed out or failed.',
  retryable: false,
}

/** Wire reply posted from `mermaidWorker.ts` back to the main thread. */
export type MermaidRenderResponse = MermaidRenderResult & {
  type: 'render-mermaid-result'
  id: number
}

/** Return a fresh RegExp matching Mermaid `%%{...}%%` directives (including unclosed EOF forms). */
export function createMermaidDirectiveRegex(): RegExp {
  return /%%\{([\s\S]*?)(?:\}%%|$)/g
}

function isUnicodeWs(ch: string): boolean {
  return /\s/.test(ch)
}

function isLineBreak(ch: string): boolean {
  return ch === '\n' || ch === '\r'
}

function lineBreakLength(source: string, index: number): number {
  if (source[index] === '\r' && source[index + 1] === '\n')
    return 2
  if (source[index] === '\n' || source[index] === '\r')
    return 1
  return 0
}

export interface MermaidFrontmatterRange {
  readonly indent: string
  readonly bodyStart: number
  readonly bodyEnd: number
  readonly afterEnd: number
}

/**
 * Find a leading YAML frontmatter block matching Pele's `fn()` rules verbatim:
 * uniformly whitespace-indented `---` markers (accepting any non-newline Unicode
 * whitespace like `\u00A0`), skipping empty `---\n---` prefixes (`f < c`), and
 * preserving exact raw byte offsets across `\r\n`, `\r`, and `\n` line endings.
 */
export function findMermaidFrontmatterRange(source: string): MermaidFrontmatterRange | null {
  let indentEnd = 0
  while (indentEnd < source.length && isUnicodeWs(source[indentEnd]!) && !isLineBreak(source[indentEnd]!))
    indentEnd++
  const indent = source.slice(0, indentEnd)
  if (!source.startsWith('---', indentEnd))
    return null

  // Collect every line-break position inside the whitespace run following the
  // opening `---` (matching Pele's `r[]`), where each entry stores the break
  // start offset and the offset immediately after the break.
  const openBreaks: Array<{ start: number, next: number }> = []
  let pos = indentEnd + 3
  while (pos < source.length && isUnicodeWs(source[pos]!)) {
    const brkLen = lineBreakLength(source, pos)
    if (brkLen > 0) {
      openBreaks.push({ start: pos, next: pos + brkLen })
      pos += brkLen
    }
    else {
      pos++
    }
  }
  if (openBreaks.length === 0)
    return null

  const closeMarker = `${indent}---`
  // Check whether a line break starting at `brkStart` is immediately followed
  // by `<indent>---` and trailing whitespace up to a line break (or EOF).
  // Returns the offset after the last trailing line break (or EOF), or -1.
  const matchClosingAt = (brkStart: number): number => {
    const brkLen = lineBreakLength(source, brkStart)
    if (brkLen === 0)
      return -1
    const markerStart = brkStart + brkLen
    if (!source.startsWith(closeMarker, markerStart))
      return -1
    let g = markerStart + closeMarker.length
    let afterLastBreak = -1
    while (g < source.length && isUnicodeWs(source[g]!)) {
      const nextBrk = lineBreakLength(source, g)
      if (nextBrk > 0) {
        g += nextBrk
        afterLastBreak = g
      }
      else {
        g++
      }
    }
    if (afterLastBreak !== -1)
      return afterLastBreak
    // Also accept a closing `---` right at EOF (zero trailing body lines).
    return g === source.length
      ? g
      : -1
  }

  // Locate every candidate closing line-break offset after `openBreaks[0].start`.
  const closings: Array<{ brkStart: number, afterEnd: number }> = []
  let scan = openBreaks[0]!.start
  while (scan < source.length) {
    const brkLen = lineBreakLength(source, scan)
    if (brkLen > 0) {
      const afterEnd = matchClosingAt(scan)
      if (afterEnd !== -1)
        closings.push({ brkStart: scan, afterEnd })
      scan += brkLen
    }
    else {
      scan++
    }
  }
  if (closings.length === 0)
    return null

  const lastCloseStart = closings[closings.length - 1]!.brkStart
  let bodyBreak = openBreaks[0]!
  for (const brk of openBreaks) {
    if (brk.start < lastCloseStart)
      bodyBreak = brk
  }
  const bodyStart = bodyBreak.next

  for (const candidate of closings) {
    // Pele skips `f < c` so an empty `---\n---` prefix does not close at line 2
    // when a real closing `---` follows later in the document.
    if (candidate.brkStart < bodyStart)
      continue
    return {
      indent,
      bodyStart,
      bodyEnd: candidate.brkStart,
      afterEnd: candidate.afterEnd,
    }
  }
  return null
}
