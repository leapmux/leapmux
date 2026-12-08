/**
 * Removes the escapes that the Markdown serializer adds to ordinary prose and that
 * protect nothing. The editor does this on the way out.
 *
 * The serializer (`mdast-util-to-markdown` and its GFM extensions) escapes a
 * character when some reader could take it for markup. A rule does not look at the
 * characters around it, or it looks too little. The AGENT is not a Markdown reader.
 * Each needless backslash reaches the agent as text, and the agent uses the text as
 * given. A live census asked ten providers for a file named `blank-new.txt`. The
 * message that they received said `blank-new\.txt`. Two of them created a file with
 * the backslash in its name. That is the right action for the name that they got.
 * See RL-021.
 *
 * Four escapes are needless. A measurement shows each one, not an assumption.
 *
 * ## The escapes of the autolink rule
 *
 * `mdast-util-gfm-autolink-literal` carries three rules:
 *
 * ```js
 * { character: '@', before: '[+\\-.\\w]', after: '[\\-.\\w]', inConstruct: 'phrasing' }
 * { character: '.', before: '[Ww]', after: '[\\-.\\w]', inConstruct: 'phrasing' }
 * { character: ':', before: '[ps]', after: '\\/', inConstruct: 'phrasing' }
 * ```
 *
 * Each rule escapes one character of ordinary text, so that the text cannot become
 * an autolink on a second read: the `@` of `ops@example.com`, the dot of
 * `www.example.com`, and the colon of `http://`. No rule looks further than one
 * character on each side:
 *
 * - The dot rule escapes EVERY dot that follows a `w` or a `W` and precedes a word
 *   character. It cannot tell `www.` from the end of an ordinary word, so `new.txt`,
 *   `raw.json`, `show.me` and `draw.io` all leave the editor with a backslash in
 *   them.
 * - The colon rule escapes the colon between a lower-case `p` or `s` and a slash, so
 *   a typed `http://localhost:5173` left the editor as `http\://localhost:5173`,
 *   which is not the URL.
 * - The `@` rule escapes an `@` that has a word character, a dot or a `-` on both
 *   sides, so a typed `ops@example.com` left the editor as `ops\@example.com`.
 *
 * The editor has no input rule that turns typed text into a link, so a typed URL or
 * address stays text, and these escapes land on it. The agent reads the text as it
 * is, so the escapes protect nothing for it. A Markdown reader, such as the
 * transcript, shows the unescaped URL as a link, which is what the reader typed.
 *
 * Text that the parser reads as Markdown, such as a restored draft, is different: a
 * URL or an address there becomes a LINK node. That node serializes as
 * `<http://example.com>` or `[www.example.com](http://www.example.com)`, and none of
 * these rules applies to it.
 *
 * ## An underscore inside a word
 *
 * `mdast-util-to-markdown` carries this rule:
 *
 * ```js
 * { character: '_', inConstruct: 'phrasing', notInConstruct: fullPhrasingSpans }
 * ```
 *
 * The rule escapes EVERY `_` of ordinary text, so a typed `COMMANDCODE_MODE_CONTEXT`
 * left the editor as `COMMANDCODE\_MODE\_CONTEXT`. A run of underscores that has a
 * letter or a digit on both sides can neither open nor close emphasis. The
 * CommonMark flanking rules say this: such a run is both left-flanking and
 * right-flanking, and it has no punctuation next to it. A `_` that has whitespace,
 * punctuation or a line edge on one side can delimit emphasis. Its escape stays.
 *
 * ## What stays
 *
 * A backslash of the reader survives as two characters. The document holds what the
 * reader typed, so a literal backslash before a dot serializes as `\\.`. A literal
 * backslash before an underscore leaves `\\\_`, and the escape of that underscore
 * has a backslash on its left, not a letter. A literal backslash before the colon of
 * `http://` or before an `@` leaves `\\:` or `\\@`: the rule sees the backslash
 * on the left and adds no escape. This module matches a SINGLE backslash that has
 * the right neighbors, so each of these cases stays.
 *
 * Code is the exception, and it is why this is not one regular expression. The
 * serializer writes a fenced block and an inline code span verbatim, so a backslash
 * inside them is the reader's own. The scan below skips both. A literal backtick of
 * ordinary text is not code. The serializer writes it as a backslash and a backtick,
 * and the scan does not take it for the start of a span.
 *
 * One case is outside what this scan can decide. The `text` handler of Milkdown
 * (`remarkHandlers` in `@milkdown/core`) writes a text with no escape when the text
 * ends in white space and holds no `*`, no `_` and no backslash. A literal backtick
 * in such a text stays bare. It pairs with the next backtick, as it does for every
 * Markdown reader, so the scan cannot tell it from the start of a span. The spans
 * that the scan sees then differ from the spans that the reader typed.
 */

/** A dot that the autolink rule escaped: one backslash, after `w`, before a word character (including an escaped `_`). */
const ESCAPED_DOT = /(W)\\\.(?=[\w.-]|\\_)/gi

/** A colon that the autolink rule escaped: one backslash, after a lower-case `p` or `s`, before a slash. */
const ESCAPED_URL_COLON = /(?<=[ps])\\:(?=\/)/g

/**
 * An `@` that the autolink rule escaped: one backslash, after a word character, a
 * `+`, a `-` or a dot, and before a word character, a `-` or a dot. `\w` is ASCII
 * here, as it is in the rule.
 */
const ESCAPED_AT = /(?<=[+\-.\w])\\@(?=[\-.\w]|\\_)/g

/**
 * A run of underscores that the serializer escaped one by one, with a letter or a
 * digit on both sides. The look-behind and the look-ahead leave the neighbors out of
 * the match.
 */
const ESCAPED_INTRAWORD_UNDERSCORES = /(?<=[\p{L}\p{N}])(?:\\_)+(?=[\p{L}\p{N}])/gu

/** The opening or closing line of a fenced code block, at the start of a line. */
const FENCE_LINE = /^[ \t]{0,3}(`{3,}|~{3,})/

/**
 * Reports whether an odd number of backslashes stands directly before the character
 * at `index`. Such a backslash escapes the character. The count never goes below
 * `floor`, the start of the text that the scan reads now.
 */
function isEscapedAt(line: string, index: number, floor: number): boolean {
  let backslashes = 0
  while (index - backslashes > floor && line[index - backslashes - 1] === '\\')
    backslashes += 1
  return backslashes % 2 === 1
}

/**
 * Returns the index of the first backtick at or after `from` that can start a code
 * span, or -1. A backtick that a backslash escapes is a literal character of the
 * text. It starts nothing. A backslash inside a code span is code and escapes
 * nothing, so this search applies to the text outside a span only.
 */
function indexOfCodeDelimiter(line: string, from: number): number {
  let tick = line.indexOf('`', from)
  while (tick !== -1 && isEscapedAt(line, tick, from))
    tick = line.indexOf('`', tick + 1)
  return tick
}

function stripSegment(text: string): string {
  return text
    .replace(ESCAPED_DOT, '$1.')
    .replace(ESCAPED_URL_COLON, ':')
    .replace(ESCAPED_AT, '@')
    .replace(ESCAPED_INTRAWORD_UNDERSCORES, run => run.replaceAll('\\', ''))
}

/**
 * Rewrites one line and leaves its inline code spans untouched.
 *
 * A backtick run opens a span that ends at the next run of the SAME length. This is
 * the CommonMark rule. From a run with no exact partner, the rest of the line is
 * copied as it is: the rewrite never touches text that may be code. A backtick that
 * a backslash escapes is a literal backtick and opens nothing.
 */
function stripLine(line: string): string {
  let out = ''
  let index = 0
  while (index < line.length) {
    const tick = indexOfCodeDelimiter(line, index)
    if (tick === -1) {
      out += stripSegment(line.slice(index))
      break
    }
    out += stripSegment(line.slice(index, tick))
    let runEnd = tick
    while (runEnd < line.length && line[runEnd] === '`')
      runEnd += 1
    const run = line.slice(tick, runEnd)
    const close = line.indexOf(run, runEnd)
    // CommonMark wants an EXACT match. A longer run at the closing position means
    // that the span stays open to the end of the line, so searching further for
    // another partner is wrong.
    const closesExactly = close !== -1 && line[close + run.length] !== '`'
    if (!closesExactly) {
      out += line.slice(tick)
      break
    }
    out += line.slice(tick, close + run.length)
    index = close + run.length
  }
  return out
}

/** Removes the needless escapes of the serializer outside code spans and fenced blocks. */
export function stripNeedlessEscapes(markdown: string): string {
  const lines = markdown.split('\n')
  let fence = ''
  const out = lines.map((line) => {
    const match = FENCE_LINE.exec(line)
    // The fence group is mandatory in FENCE_LINE, so a match always fills it;
    // `?? ''` is the type-level guard alone.
    const marker = match?.[1] ?? ''
    if (fence) {
      // Inside a fence: a line that opens with the same fence character and is at
      // least as long closes it. Everything here is verbatim either way.
      if (match && marker[0] === fence[0] && marker.length >= fence.length)
        fence = ''
      return line
    }
    if (match) {
      fence = marker
      return line
    }
    return stripLine(line)
  })
  return out.join('\n')
}
