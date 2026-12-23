// ---------------------------------------------------------------------------
// General grapheme-aware snippet truncator
//
// Tidies an arbitrary text body into a short, single-snippet preview: collapse
// horizontal whitespace, cap blank-line runs, and truncate at a grapheme boundary
// with a trailing ellipsis. When truncated, the cut is markdown-aware via
// `markdownSafeCut` so a markdown consumer can re-parse it cleanly. Provider- and
// feature-neutral (no landmark / message concerns), so any surface that needs a
// short snippet of a longer body can reuse it.
//
// Originally extracted for timeline landmark previews, which is why the exported
// names keep the `preview` prefix.
// ---------------------------------------------------------------------------

import { graphemes } from './graphemes'
import { markdownSafeCut } from './markdownSafeCut'

/** Longest preview kept; longer content is truncated with an ellipsis. */
const MAX_PREVIEW_LEN = 200
// Hard cap on graphemes SCANNED (not just appended). This is now the ONLY loop
// bound -- deliberate, so the markdown parser sees construct closers past the
// 200-grapheme preview limit (needed to recognize e.g. `**bold**` closing at
// 210). Whitespace / post-cap blank-line graphemes append nothing while the loop
// keeps segmenting, so a whitespace-dominated input (a huge leading/embedded run
// in a pasted body or a large tool_result) would otherwise segment its whole
// prefix on the main thread. 20x the output cap -- far more than any
// content-dense input needs to fill a tidy preview -- so it never truncates
// normal content short of a closer the parser needs; it only bounds the
// pathological run.
const MAX_PREVIEW_SCAN = MAX_PREVIEW_LEN * 20

/**
 * Tidy a message body into a bounded snippet for the tooltip. Mid-line horizontal
 * whitespace runs collapse to a single space, LINE-LEADING runs are dropped
 * entirely (indented code / nested-list indentation deliberately flattens to a
 * compact snippet), and blank-line runs cap at one -- but NEWLINES ARE PRESERVED
 * so the tooltip's markdown renderer keeps paragraph / blockquote / list
 * structure. Overlong content is truncated with a trailing ellipsis at a
 * markdown-safe boundary (see `markdownSafeCut`). Returns null for empty input so
 * callers fall back to a mark-type label.
 */
export function truncatePreview(text: string | null | undefined): string | null {
  if (!text)
    return null
  const out: string[] = []
  let seenContent = false
  let pendingSpace = false
  let newlineRun = 0
  let scanCapHit = false
  let scanned = 0

  for (const ch of graphemes(text)) {
    // Stop after MAX_PREVIEW_SCAN graphemes: the sole loop bound (see constant
    // comment). Both segmenter paths are generators, so breaking stops pulling,
    // structurally bounding the work.
    if (++scanned > MAX_PREVIEW_SCAN) {
      // Stopped scanning before consuming all input, so any content past this
      // whitespace-dominated run is dropped -- mark so the trailing ellipsis
      // signals it.
      scanCapHit = true
      break
    }
    // A bare '\r' (classic-Mac line ending) is its own grapheme, distinct from the '\r\n'
    // cluster; treat it as a newline too rather than letting it fall through to the
    // horizontal-whitespace branch below (which would collapse the line break to a space).
    if (ch === '\n' || ch === '\r\n' || ch === '\r') {
      pendingSpace = false
      if (!seenContent)
        continue
      if (newlineRun < 2)
        out.push('\n')
      newlineRun = Math.min(newlineRun + 1, 2)
      continue
    }

    if (/\s/u.test(ch)) {
      if (seenContent)
        pendingSpace = true
      continue
    }

    if (pendingSpace && newlineRun === 0)
      out.push(' ')
    pendingSpace = false
    out.push(ch)
    seenContent = true
    newlineRun = 0
  }

  while (out.length > 0 && /\s/u.test(out[out.length - 1] ?? ''))
    out.pop()
  if (out.length === 0)
    return null
  // Recompute after the trailing-whitespace pop: exactly-MAX_PREVIEW_LEN content
  // plus a trailing newline must NOT get a spurious ellipsis.
  const truncated = scanCapHit || out.length > MAX_PREVIEW_LEN
  if (!truncated)
    return out.join('')
  // limitOffset is a code-unit offset at a grapheme boundary. One formula covers
  // both the >200 case and the scan-cap case (out.length ≤ 200 → limitOffset ===
  // text.length → text-end candidate → content unchanged + `…`).
  return markdownSafeCut(out.join(''), out.slice(0, MAX_PREVIEW_LEN).join('').length)
}
