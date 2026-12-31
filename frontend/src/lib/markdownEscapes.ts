import type { Nodes, Parents } from 'mdast'
import { MENTION_SCHEME } from '~/generated/contracts/mentions'
import { formatsWhileTyping } from './editor/typedFormats'
import { createMarkdownParser } from './markdownParse'
import { BLOCK_PAIRED_TAGS, INLINE_PAIRED_TAGS, INLINE_VOID_TAGS } from './safeHtmlTags'

/**
 * Removes the needless escapes from Markdown that a serializer wrote, for a reader who
 * takes the text as it is: an agent, or an application that gets a paste.
 *
 * A serializer escapes each character that some context could take for markup, so
 * `arr[0]` becomes `arr\[0]` and `src/**` becomes `src/\*\*`. A Markdown reader removes
 * the backslash again, but an agent does not. A live census asked ten providers for a
 * file named `blank-new.txt`. The message that they received said `blank-new\.txt`, and
 * two of them created a file with the backslash in its name. That is the right action
 * for the name that they got. See RL-021.
 *
 * An escape is needless when the rendered result is the same without it. This module
 * takes that literally: it removes the escape, parses the text again, and compares. So
 * the backslash of a literal `# ` at the start of a line stays, because the line is a
 * heading without it.
 *
 * `writeAsTyped` goes further, for a text that a user typed into the editor. What the
 * editor did not format goes out as it is: a single `*`, `_`, or `~`, a `**` that is an
 * operator, an image, and a backslash. The chat then shows `*name*` in italics, but a
 * command such as `find . -name *name*` reaches the agent unchanged. It keeps an escape
 * where it would change the structure, such as `* ` at the start of a line. A `**name**`
 * that is still plain is plain on purpose, so it keeps its escape.
 */

const parser = createMarkdownParser()

/** A part of the text that has a shorter form. */
interface Choice {
  start: number
  end: number
  short: string
}

/** Matches when the text can hold a choice at all, so that most texts need no parser. */
const MAYBE_CHOICE = /\\|&#x|<\w/

/** A character escape, or a numeric character reference as the serializer writes it. */
const ESCAPE = /\\([!"#$%&'()*+,\-./:;<=>?@[\\\]^_`{|}~])|&#x([0-9A-F]+);/g

/**
 * How many characters the search parses for one block at most. A long block with many
 * necessary escapes keeps the rest of its escapes, which reads the same and is only longer.
 */
const MAX_PARSED_CHARACTERS = 100_000

/** The blocks that hold text. */
const TEXT_BLOCKS = new Set<Nodes['type']>(['paragraph', 'heading', 'tableCell'])

function isParent(node: Nodes): node is Parents {
  return 'children' in node
}

/** The range of `node` in the source. A node that a GFM transform made has none. */
function rangeOf(node: Nodes): [start: number, end: number] | undefined {
  const start = node.position?.start.offset
  const end = node.position?.end.offset
  return start === undefined || end === undefined
    ? undefined
    : [start, end]
}

/** The ranges of the inline code in `node`, where a backslash is a character of the code. */
function codeRanges(node: Nodes, ranges: [number, number][] = []): [number, number][] {
  if (node.type === 'inlineCode') {
    const range = rangeOf(node)
    if (range)
      ranges.push(range)
  }
  else if (isParent(node)) {
    for (const child of node.children)
      codeRanges(child, ranges)
  }
  return ranges
}

/** The ranges of `leapmux:` mention links in `node`, whose label escapes must stay intact. */
function mentionLinkRanges(node: Nodes, ranges: [number, number][] = []): [number, number][] {
  if (node.type === 'link' && node.url.startsWith(MENTION_SCHEME)) {
    const range = rangeOf(node)
    if (range)
      ranges.push(range)
    return ranges
  }
  if (isParent(node)) {
    for (const child of node.children)
      mentionLinkRanges(child, ranges)
  }
  return ranges
}

/** The links of `node` that the source writes as `<https://example.com>`. */
function autolinkChoices(node: Nodes, source: string, choices: Choice[] = []): Choice[] {
  const range = node.type === 'link'
    ? rangeOf(node)
    : undefined
  if (range && source[range[0]] === '<') {
    choices.push({
      start: range[0],
      end: range[1],
      short: source.slice(range[0] + 1, range[1] - 1),
    })
  }
  else if (isParent(node)) {
    node.children.forEach(child => autolinkChoices(child, source, choices))
  }
  return choices
}

/** Every escape and every autolink in the text blocks below `node`, in order. */
function collectChoices(node: Nodes, source: string): Choice[] {
  if (!TEXT_BLOCKS.has(node.type)) {
    return isParent(node)
      ? node.children.flatMap(child => collectChoices(child, source))
      : []
  }
  const range = rangeOf(node)
  if (!range)
    return []
  const code = codeRanges(node)
  const mentions = mentionLinkRanges(node)
  const choices = autolinkChoices(node, source)
  const taken = [
    ...code,
    ...mentions,
    ...choices.map(({ start, end }) => [start, end] as const),
  ]
  for (const match of source.slice(...range).matchAll(ESCAPE)) {
    const start = range[0] + match.index
    if (taken.some(([from, to]) => start >= from && start < to))
      continue
    choices.push({
      start,
      end: start + match[0].length,
      short: match[1] ?? String.fromCodePoint(Number.parseInt(match[2]!, 16)),
    })
  }
  return choices.sort((a, b) => a.start - b.start)
}

const TAG_NAME = /^<\/?([a-z][a-z0-9-]*)/i

/** Whether the chat renders the tag `html` of the Markdown `source`, so that it does not show as text. */
export function isRenderedTag(html: string, source: string): boolean {
  const name = TAG_NAME.exec(html)?.[1]?.toLowerCase()
  if (!name)
    return false
  if (INLINE_VOID_TAGS.has(name) || name === 'hr')
    return true
  // A tag without its partner shows as text.
  return (INLINE_PAIRED_TAGS.has(name) || BLOCK_PAIRED_TAGS.has(name) || name === 'details' || name === 'summary')
    && new RegExp(`<${name}[\\s>][\\s\\S]*</${name}\\s*>`, 'i').test(source)
}

/**
 * Whether Markdown makes this link of `text` alone, as it does for `https://…`, `www.…`, and an email address. The chat
 * shows it as a link, and it is the text that the user typed. The link `[a.md](a.md)` is none, although its text and its
 * target are equal: the text `a.md` alone has no target.
 */
export function isBareUrl(url: string, text: string): boolean {
  if (url !== text && url !== `http://${text}` && url !== `mailto:${text}`)
    return false
  const [block] = parser.parse(text).children
  const [link, ...others] = block?.type === 'paragraph'
    ? block.children
    : []
  return link?.type === 'link' && link.url === url && others.length === 0
}

function trimLines(text: string): string {
  return text.split('\n').map(line => line.trim()).join('\n').trim()
}

const FORMATS = new Set<Nodes['type']>([
  'emphasis',
  'strong',
  'delete',
  'link',
  'image',
])

/** What a reader sees of a Markdown text, in a form that two texts can be compared in. */
interface Reading {
  /** The blocks and their text. */
  text: string
  /** The formats in the text, in order. */
  formats: string[]
}

/** The formats of a reading to compare with, and whether a new one can count as typed text. */
interface Comparison {
  known: readonly string[]
  asTyped: boolean
}

/**
 * Read `source`. Without `comparison`, each format in it is one that the user made, because the
 * serializer escaped every text that only looks like one. With it, any format that is
 * not known is new: the short form of `source` created it. Then the reading differs, unless
 * it counts as the text that the user typed.
 */
function read(source: string, comparison?: Comparison): Reading {
  const OPEN = '\u0001'
  const CLOSE = '\u0002'
  const formats: string[] = []
  const unseen = comparison && [...comparison.known]

  const lineUntil = (end: number): string => source.slice(source.lastIndexOf('\n', end - 1) + 1, end)

  function readFormat(node: Nodes): string {
    const children = isParent(node)
      ? readChildren(node)
      : ''
    // The chat shows a bare URL as a link, and it still is the text that the user typed.
    if (node.type === 'link' && isBareUrl(node.url, children))
      return children
    const format = JSON.stringify([
      node.type,
      node.type === 'link' || node.type === 'image'
        ? node.url
        : '',
      children,
    ])
    const range = rangeOf(node)
    const index = unseen?.indexOf(format) ?? 0
    if (!range || index >= 0) {
      unseen?.splice(index, 1)
      formats.push(format)
      return `${OPEN}${format}${CLOSE}`
    }
    const [start, end] = range
    // An emphasis between more of its signs belongs to a text such as `**a**`.
    const isPartOfRun = node.type === 'emphasis' && [source[start - 1], source[end]].includes(source[start])
    if (!comparison?.asTyped || isPartOfRun || formatsWhileTyping(lineUntil(end)))
      return `${OPEN}new${format}${CLOSE}`
    const first = isParent(node)
      ? node.children[0]
      : undefined
    const last = isParent(node)
      ? node.children.at(-1)
      : undefined
    const textStart = first && rangeOf(first)?.[0]
    const textEnd = last && rangeOf(last)?.[1]
    return textStart === undefined || textEnd === undefined
      ? source.slice(start, end)
      : source.slice(start, textStart) + children + source.slice(textEnd, end)
  }

  function readChildren(node: Parents): string {
    return node.children.map(child => readNode(child, node)).join('')
  }

  function readNode(node: Nodes, parent?: Nodes): string {
    if (FORMATS.has(node.type))
      return readFormat(node)
    switch (node.type) {
      case 'text':
        return node.value
      case 'html': {
        const text = isRenderedTag(node.value, source)
          ? `${OPEN}html ${node.value}${CLOSE}`
          : node.value
        // A tag that starts a line is a block. As text, it is a paragraph.
        return parent && TEXT_BLOCKS.has(parent.type)
          ? text
          : `${OPEN}paragraph{}${trimLines(text)}${CLOSE}`
      }
      case 'break':
        return `${OPEN}break${CLOSE}\n`
      default: {
        // The blank lines between list items decide `spread`, and no escape changes them.
        const { type, position: _position, children: _children, data: _data, spread: _spread, ...attributes } = node as Nodes & { children?: unknown, data?: unknown, spread?: unknown }
        const children = isParent(node)
          ? readChildren(node)
          : ''
        return `${OPEN}${type}${JSON.stringify(attributes)}${TEXT_BLOCKS.has(type)
          ? trimLines(children)
          : children}${CLOSE}`
      }
    }
  }

  return {
    text: readNode(parser.parse(source)),
    formats,
  }
}

/** Whether a reader of `short` sees what a reader of the text of `expected` sees. */
function readsAs(short: string, expected: Reading, asTyped: boolean): boolean {
  return read(short, { known: expected.formats, asTyped }).text === expected.text
}

/** `source` with the short form of each choice. */
function applyChoices(source: string, choices: readonly Choice[]): string {
  let out = ''
  let from = 0
  for (const { start, end, short } of [...choices].sort((a, b) => a.start - b.start)) {
    out += source.slice(from, start) + short
    from = end
  }
  return out + source.slice(from)
}

/** The choices whose short form does not change what a reader of `source` sees. */
function needlessChoices(source: string, choices: readonly Choice[], asTyped: boolean): Choice[] {
  const expected = read(source)
  const needless: Choice[] = []
  let parsed = 0
  // Most blocks need no escape at all, so try all choices at once and split on failure.
  const tryShort = (group: readonly Choice[]): void => {
    if (group.length === 0 || parsed >= MAX_PARSED_CHARACTERS)
      return
    parsed += source.length
    if (readsAs(applyChoices(source, [
      ...needless,
      ...group,
    ]), expected, asTyped)) {
      needless.push(...group)
      return
    }
    if (group.length === 1)
      return
    // The later half first, so that a pair keeps the escape of its opening delimiter.
    const middle = group.length >> 1
    tryShort(group.slice(middle))
    tryShort(group.slice(0, middle))
  }
  // Character references first. An escape after a leading `&#x20;` can only look needless
  // because of it.
  tryShort(choices.filter(({ start }) => source[start] === '&'))
  tryShort(choices.filter(({ start }) => source[start] !== '&'))
  return needless
}

/**
 * Write what the user typed in each place where the serializer wrote something else for a
 * reason that only a Markdown parser has, and return the other choices of the new text:
 *
 * - A backslash. It also does the work of an escape that follows it.
 * - The `!` of an image.
 * - A Latin letter after a format, as in `**a(b)**c`. Markdown closes no format between a
 *   sign and such a letter, so the serializer writes the letter as `&#x63;`.
 */
function writeTypedCharacters(source: string, choices: readonly Choice[]): { text: string, others: Choice[] } {
  const others: Choice[] = []
  let text = ''
  let from = 0
  let typedEnd = -1
  for (const choice of choices) {
    const isTyped = choice.short === '\\'
    text += source.slice(from, choice.start)
    // A letter touching `_` cannot be decoded eagerly because CommonMark forbids intraword
    // `_` emphasis (`X_em_` and `X__b__` lose formatting); leave it for `needlessChoices`.
    const touchesUnderscore = source[choice.start - 1] === '_' || source[choice.end] === '_'
    const isLetter = source[choice.start] === '&' && choice.short.trim() !== '' && !touchesUnderscore
    if (isTyped || isLetter || choice.short === '!' || choice.start === typedEnd) {
      text += choice.short
      typedEnd = isTyped
        ? choice.end
        : -1
    }
    else {
      others.push({ ...choice, start: text.length, end: text.length + choice.end - choice.start })
      text += source.slice(choice.start, choice.end)
    }
    from = choice.end
  }
  return { text: text + source.slice(from), others }
}

/** Remove each escape of `markdown` that does not change the rendered result. */
export function dropNeedlessEscapes(markdown: string): string {
  return shorten(markdown, false)
}

/** Remove each escape of `markdown` that the user who typed the text did not mean. */
export function writeAsTyped(markdown: string): string {
  return shorten(markdown, true)
}

function shorten(markdown: string, asTyped: boolean): string {
  if (!MAYBE_CHOICE.test(markdown))
    return markdown
  const choices = collectChoices(parser.parse(markdown), markdown)
  const { text, others } = asTyped
    ? writeTypedCharacters(markdown, choices)
    : { text: markdown, others: choices }
  if (others.length === 0)
    return text
  const needless = parser.parse(text).children.flatMap((block) => {
    const range = rangeOf(block)
    const choices = range
      ? others.filter(({ start }) => start >= range[0] && start < range[1])
      : []
    if (!range || choices.length === 0)
      return []
    // An escape works inside its own block, so parse only that block.
    const [offset] = range
    const shift = (choice: Choice, by: number): Choice => ({ ...choice, start: choice.start + by, end: choice.end + by })
    return needlessChoices(text.slice(...range), choices.map(choice => shift(choice, -offset)), asTyped)
      .map(choice => shift(choice, offset))
  })
  const short = applyChoices(text, needless)
  // Two blocks can still act on each other, such as a definition and a `[name]` that
  // refers to it. Keep the long form then, because it is always correct.
  return needless.length === 0 || readsAs(short, read(text), asTyped)
    ? short
    : text
}
