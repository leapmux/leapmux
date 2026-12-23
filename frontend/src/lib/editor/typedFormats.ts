/**
 * The inline Markdown that the editor formats while the user types. The input rules match
 * it, and the export asks for it: a text of this form that is still plain is plain because
 * the user wanted it so.
 *
 * Nothing reads a single `*`, `_`, or `~`: `find . -name *name*` looks like an emphasis,
 * and only the user knows. Mod-i makes an emphasis.
 */

/**
 * What can stand before `**` or `~~` that starts a format: the start of the line, white
 * space, an opening bracket or quote, or a character outside ASCII, which includes a hard
 * break and the scripts that write no space between words. An ASCII letter or a sign such
 * as `/` means that the text is an expression or a path.
 */
const BEFORE_FORMAT = '^|[^\\x21-\\x7E]|[([{"\']'

/**
 * The text of a format: whole words, with their punctuation. Paths, globs, and operators
 * start or end in another way: the text between the stars of `a ** b ** c` starts with a
 * space, and that of `**\/foo/**` with a slash. No operator is outside ASCII.
 */
const FORMAT_TEXT = '([A-Za-z0-9"\'([<$#@&`\\u{80}-\\u{10FFFF}](?:[^*~\\n]*[A-Za-z0-9"\')\\]>.,:;!?%`\\u{80}-\\u{10FFFF}])?)'

/** The label of a link. It can hold one more level of brackets, as in `[a [b] c](d)`. */
const LINK_LABEL = '((?:[^[\\]\\\\]|\\[[^[\\]]*\\])+)'

/** The address of a link: no space, and one level of brackets, as in `wiki/A_(b)`. */
const LINK_ADDRESS = '((?:[^\\s()<>\\\\]|\\([^\\s()]*\\))+)'

/**
 * The patterns of one format. `escaped` also matches with a backslash before a delimiter,
 * and captures each place where a backslash can stand, so an empty capture is no escape.
 */
export interface TypedFormat {
  typed: RegExp
  escaped: RegExp
}

function wordFormat(delimiter: '*' | '~'): TypedFormat {
  // A tilde has no escape in a pattern with the `u` flag.
  const sign = `[${delimiter}]`
  // The other format can start right before this one, as in `~~**a**~~`.
  const other = delimiter === '*'
    ? '~~'
    : '[*][*]'
  const before = `(?<=${BEFORE_FORMAT}|(?:${BEFORE_FORMAT})${other})`
  return {
    typed: new RegExp(`${before}${sign}${sign}${FORMAT_TEXT}${sign}${sign}$`, 'u'),
    escaped: new RegExp(`${before}(\\\\?)${sign}(\\\\?)${sign}${FORMAT_TEXT.replace('(', '(?:')}(\\\\?)${sign}(\\\\?)${sign}$`, 'du'),
  }
}

export const STRONG = wordFormat('*')
export const STRIKETHROUGH = wordFormat('~')

/** `![…](…)` is an image, which the editor does not make. */
export const LINK: TypedFormat = {
  typed: new RegExp(`(?<![!\\\\])\\[${LINK_LABEL}\\]\\(${LINK_ADDRESS}\\)$`, 'u'),
  escaped: new RegExp(`(?<!!)(\\\\?)\\[${LINK_LABEL.replace('(', '(?:')}(\\\\?)\\](\\\\?)\\(${LINK_ADDRESS.replace('(', '(?:')}(\\\\?)\\)$`, 'du'),
}

/** A backslash before the closing backtick is a character of the code, as in Markdown. */
export const INLINE_CODE: TypedFormat = {
  typed: /(?<![\\`])`([^`]+)`$/u,
  // eslint-disable-next-line prefer-regex-literals -- TypeScript rejects the `d` flag in a literal for this target
  escaped: new RegExp('(\\\\)`[^`]+`$', 'du'),
}

/** Whether each closing bracket of the text has its opening one: `args)` of `f(**args)**2` does not. */
export function hasBalancedBrackets(text: string): boolean {
  const open: string[] = []
  for (const character of text) {
    if ('([{'.includes(character))
      open.push(character)
    else if (')]}'.includes(character) && open.pop() !== '([{'[')]}'.indexOf(character)])
      return false
  }
  return open.length === 0
}

/** Whether `line` ends in code whose closing backtick is still missing. One after a backslash starts none. */
export function hasOpenCode(line: string): boolean {
  let openRun = 0
  for (const [run] of line.matchAll(/(?<!\\)`+/g)) {
    if (openRun === 0)
      openRun = run.length
    else if (openRun === run.length)
      openRun = 0
  }
  return openRun > 0
}

/** Whether `line` ends in the address of a link whose closing bracket is still missing. */
export function hasOpenAddress(line: string): boolean {
  return /(?<!\\)\]\([^\s)]*$/.test(line)
}

/**
 * Whether typing `line`, which ends with a format, formats it. The export keeps the
 * escapes of such a text when it is plain, because the user wanted it so. Every other
 * text goes out as typed.
 */
export function formatsWhileTyping(line: string): boolean {
  return [STRONG, STRIKETHROUGH, LINK].some((format) => {
    const match = format.typed.exec(line)
    if (!match || !match[1]!.trim() || hasOpenCode(line.slice(0, -1)))
      return false
    return format === LINK
      ? !hasOpenAddress(line.slice(0, match.index))
      : !hasOpenAddress(line) && hasBalancedBrackets(match[1]!)
  })
}
