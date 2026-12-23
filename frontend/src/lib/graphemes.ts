import { snapUtf16CutBackward } from './utf16Cut'

interface GraphemeSegment {
  segment: string
}

interface GraphemeSegments extends Iterable<GraphemeSegment> {
  /** The grapheme that holds the code unit at `index`. */
  containing: (index: number) => GraphemeSegment | undefined
}

interface GraphemeSegmenter {
  segment: (input: string) => GraphemeSegments
}

interface GraphemeSegmenterConstructor {
  new (
    locales?: string | string[],
    options?: { granularity: 'grapheme' },
  ): GraphemeSegmenter
}

// A single grapheme segmenter reused across calls: constructing an Intl.Segmenter is not
// free, and `segment()` is stateless per call, so one instance serves every caller.
// `undefined` = not yet resolved; `null` = the runtime has no Intl.Segmenter (SSR / older
// engines), where we fall back to code points.
let graphemeSegmenter: GraphemeSegmenter | null | undefined

function resolveGraphemeSegmenter(): GraphemeSegmenter | null {
  if (graphemeSegmenter !== undefined)
    return graphemeSegmenter
  const Segmenter = (Intl as typeof Intl & { Segmenter?: GraphemeSegmenterConstructor }).Segmenter
  graphemeSegmenter = Segmenter
    ? new Segmenter(undefined, { granularity: 'grapheme' })
    : null
  return graphemeSegmenter
}

/**
 * Test-only: override the memoized grapheme segmenter. Pass `null` to exercise the
 * code-point fallback path (the runtime has no Intl.Segmenter), or `undefined` to clear the
 * override so the next call re-resolves the real one.
 */
export function __setGraphemeSegmenterForTest(value: GraphemeSegmenter | null | undefined): void {
  graphemeSegmenter = value
}

/** The graphemes of `text`, in order. Lazy, so a caller that stops early bounds the work. */
export function* graphemes(text: string): Iterable<string> {
  const segmenter = resolveGraphemeSegmenter()
  if (segmenter) {
    for (const part of segmenter.segment(text))
      yield part.segment
    return
  }
  // Fallback (no Intl.Segmenter -- SSR / older engines): iterate code points, but emit a
  // '\r\n' pair as ONE segment so a CRLF line ending matches the Segmenter's single grapheme.
  // Without this, a caller that counts line breaks counts one CRLF twice, unlike on the
  // Segmenter path. Kept lazy (a one-code-point lookahead), as the Segmenter path is.
  const it = text[Symbol.iterator]()
  let cur = it.next()
  while (!cur.done) {
    const ch = cur.value
    cur = it.next()
    if (ch === '\r' && !cur.done && cur.value === '\n') {
      yield '\r\n'
      cur = it.next()
    }
    else {
      yield ch
    }
  }
}

/**
 * The last grapheme of `text`, or an empty string when `text` is empty. This is what one
 * ArrowLeft passes over from the end of the text. It does not read the whole text.
 */
export function lastGrapheme(text: string): string {
  const segmenter = resolveGraphemeSegmenter()
  if (segmenter)
    return segmenter.segment(text).containing(text.length - 1)?.segment ?? ''
  if (text.endsWith('\r\n'))
    return '\r\n'
  return text.slice(snapUtf16CutBackward(text, text.length - 1))
}

/** The first grapheme of `text`, or an empty string when `text` is empty. */
export function firstGrapheme(text: string): string {
  const { value } = graphemes(text)[Symbol.iterator]().next()
  return value ?? ''
}
