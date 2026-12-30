import { extname } from './paths'

/** The scripts in which a joiner changes how the letters beside it look. In every other script, nobody sees it. */
const JOINING_SCRIPTS = ['Arabic', 'Syriac', 'Nko', 'Mongolian', 'Adlam', 'Devanagari', 'Bengali', 'Gurmukhi', 'Gujarati', 'Oriya', 'Tamil', 'Telugu', 'Kannada', 'Malayalam', 'Sinhala', 'Khmer', 'Myanmar']

/** A letter or a mark of these scripts, and not a digit, a punctuation mark, or a mark without a picture. */
const JOINING_LETTER = String.raw`(?=[\p{L}\p{M}])(?!\p{Default_Ignorable_Code_Point})[${JOINING_SCRIPTS.map(script => String.raw`\p{Script=${script}}`).join('')}]`

const EMOJI = String.raw`\p{Extended_Pictographic}\p{Emoji_Modifier}?[\uFE0E\uFE0F]?`

/**
 * Invisible characters that belong to what the reader sees: a line, an emoji, a keycap, a variant of a Han character, or
 * a joiner inside a word. The joiner stands first in its pattern, so that a long text costs no search at each character.
 */
const VISIBLE_PART = String.raw`[\n\t]`
  + String.raw`|${EMOJI}(?:\u200D${EMOJI})*`
  + String.raw`|[#*0-9]\uFE0F\u20E3`
  + String.raw`|\p{Script=Han}[\uFE00-\uFE0F\u{E0100}-\u{E01EF}]`
  + String.raw`|[\u200C\u200D](?<=${JOINING_LETTER}\p{M}*[\u200C\u200D])(?=${JOINING_LETTER})`

/** A character without a picture of its own. The ones that change the order of the text around them belong here also. */
const HIDDEN = String.raw`[\p{Cc}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\uFFF9-\uFFFB]`

const PARTS = new RegExp(`(${VISIBLE_PART})|${HIDDEN}`, 'gu')

function signOf(character: string): string {
  return `\\u{${character.codePointAt(0)!.toString(16)}}`
}

/**
 * Give each hidden character a visible form, such as `\u{202e}`. A command that somebody approves must not hold
 * anything that the screen does not show, or shows in another order. A line end of Windows shows as `\r` before the new
 * line, because a shell takes the return as a part of the last word. `visibleText` in Go follows the same rule, and
 * testdata/hidden_characters_conformance.json holds the cases of both.
 */
export function showHiddenCharacters(text: string): string {
  return text.replaceAll('\r\n', '\\r\n').replace(PARTS, (part: string, visible: string | undefined) => visible ?? signOf(part))
}

/** A space that no shell takes for one, and the letter of Braille that looks like one. */
const WORD_SPACE = /(?! )[\p{Zs}\u2800]/gu

/**
 * The same for a command, a path, an argument, and the text of a file with code. There, a space of another kind, such as
 * a no-break space, is a part of a word, and nobody sees the difference. In prose, it is an ordinary part of the text.
 */
export function showHiddenInCode(text: string): string {
  return showHiddenCharacters(text).replace(WORD_SPACE, signOf)
}

/** The formats of a file with prose. No program runs such a file, and its text has other spaces for a reason. */
const PROSE_EXTENSIONS = new Set(['md', 'markdown', 'rst', 'adoc', 'asciidoc'])

/** Whether a file holds prose. Any other file counts as code, because a sign too much does less harm than a missing one. */
export function isProseFile(path: string): boolean {
  return PROSE_EXTENSIONS.has(extname(path))
}

const BLANKS = ' \t\n'

/**
 * A text without the spaces, the tabs, and the line feeds at its two ends. `String.trim` also removes characters that
 * need a sign, such as U+FEFF, so nobody would see them.
 */
export function trimBlanks(text: string): string {
  let [start, end] = [0, text.length]
  while (start < end && BLANKS.includes(text[start]!))
    start++
  while (end > start && BLANKS.includes(text[end - 1]!))
    end--
  return text.slice(start, end)
}
