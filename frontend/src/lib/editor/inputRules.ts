import type { Attrs, Fragment, Mark, Node } from '@milkdown/prose/model'
import type { EditorState, Transaction } from '@milkdown/prose/state'
import type { Nodes } from 'mdast'
import type { TypedFormat } from './typedFormats'

import { schemaCtx } from '@milkdown/core'
import { InputRule, wrappingInputRule } from '@milkdown/prose/inputrules'
import { PluginKey, Selection, TextSelection } from '@milkdown/prose/state'
import { $inputRule } from '@milkdown/utils'
import { createMarkdownParser } from '~/lib/markdownParse'
import { hasBalancedBrackets, hasOpenAddress, hasOpenCode, INLINE_CODE, LINK, STRIKETHROUGH, STRONG } from './typedFormats'

const BULLET_AFTER_HARD_BREAK_RE = /\uFFFC([-+*])\s$/
const ORDERED_AFTER_HARD_BREAK_RE = /\uFFFC(\d+)([.)])\s$/
const ORDERED_WITH_PARENTHESIS_RE = /^\s*(\d+)\)\s$/
const HEADING_AFTER_HARD_BREAK_RE = /\uFFFC(#{1,6})\s$/
const QUOTE_AFTER_HARD_BREAK_RE = /\uFFFC>\s$/
const HR_INPUT_RE = /(?:^|\uFFFC)---$/
const CODE_BLOCK_INPUT_RE = /\uFFFC?```$/

/** Set on the transaction that creates a code block from typed backticks, with its position. */
export const typedCodeBlockKey = new PluginKey<number | null>('typed-code-block')

/**
 * The text of the line before `pos`, as far as it can still open something. Closed inline
 * code cannot, so it stands as one space for each of its texts.
 */
function openLineBefore(state: EditorState, pos: number): string {
  const { inlineCode } = state.schema.marks
  const $pos = state.doc.resolve(pos)
  let line = ''
  $pos.parent.nodesBetween(0, $pos.parentOffset, (node, nodePos) => {
    if (node.type.name === 'hardbreak') {
      line = ''
    }
    else if (node.isText) {
      line += inlineCode?.isInSet(node.marks)
        ? ' '
        : node.text!.slice(0, $pos.parentOffset - nodePos)
    }
  })
  return line
}

/** Whether the user types in inline code, or after a backtick that starts code which is not closed yet. */
function isTypingCode(state: EditorState, pos: number): boolean {
  const { inlineCode } = state.schema.marks
  return !!(inlineCode && state.storedMarks?.some(mark => mark.type === inlineCode)) || hasOpenCode(openLineBefore(state, pos))
}

/** The line from its start to `pos`, as the user could type it: each mark as its delimiters. */
function lineAsTyped(state: EditorState, pos: number): string {
  const $pos = state.doc.resolve(pos)
  const { strong, emphasis, strike_through: strike, inlineCode, link } = state.schema.marks
  const delimitersOf = (mark: Mark): [open: string, close: string] | undefined => {
    switch (mark.type) {
      case strong: return ['**', '**']
      case emphasis: return ['*', '*']
      case strike: return ['~~', '~~']
      case link: return ['[', `](${mark.attrs.href})`]
      default: return undefined
    }
  }
  let line = ''
  let open: Mark[] = []
  const closeFrom = (index: number) => {
    for (const mark of open.splice(index).reverse())
      line += delimitersOf(mark)![1]
  }
  $pos.parent.content.cut(0, $pos.parentOffset).forEach((node) => {
    if (node.type.name === 'hardbreak') {
      open = []
      line = ''
      return
    }
    const marks = node.marks.filter(delimitersOf)
    const firstEnded = open.findIndex(mark => !mark.isInSet(marks))
    if (firstEnded >= 0)
      closeFrom(firstEnded)
    for (const mark of marks.filter(mark => !mark.isInSet(open))) {
      line += delimitersOf(mark)![0]
      open.push(mark)
    }
    const text = node.text ?? ''
    line += inlineCode?.isInSet(node.marks)
      ? `\`${text}\``
      : text
  })
  closeFrom(0)
  return line
}

const markdownParser = createMarkdownParser()

/** Whether `line` ends with a format of the Markdown type `type` around `text`. */
function endsWithFormat(line: string, type: Nodes['type'], text: string): boolean {
  // The first line makes a paragraph of a line that would start another block.
  const source = `x\n${line}`
  const textOf = (node: Nodes): string => 'children' in node
    ? node.children.map(textOf).join('')
    : 'value' in node
      ? node.value
      : ''
  const plain = (value: string) => value.replace(/[\\\s]/g, '')
  const search = (node: Nodes): boolean =>
    (node.type === type && node.position?.end.offset === source.length && plain(textOf(node)) === plain(text))
    || ('children' in node && node.children.some(search))
  return search(markdownParser.parse(source))
}

/**
 * Replace the text of `[start, end)` with a block, and split its paragraph there. The text
 * before stays above the block. `makeBlocks` gets the text after and returns the blocks
 * from there on. The caret goes to the start of the text in the block at `caretBlock`.
 */
function splitIntoBlocks(
  state: EditorState,
  start: number,
  end: number,
  makeBlocks: (rest: Fragment) => Node[],
  caretBlock = 0,
): Transaction {
  const $start = state.doc.resolve(start)
  const { parent } = $start
  const before = parent.copy(parent.content.cut(0, $start.parentOffset))
  const blocks = makeBlocks(parent.content.cut(end - $start.start()))
  // An empty paragraph above has no use, unless the parent must start with one, as a
  // list item must.
  const container = $start.node(-1)
  const canDropBefore = before.content.size === 0
    && container.canReplaceWith($start.index(-1), $start.indexAfter(-1), blocks[0]!.type)
  const nodes = canDropBefore
    ? blocks
    : [before, ...blocks]
  const from = $start.before()
  const tr = state.tr.replaceWith(from, $start.after(), nodes)
  const caretNodeIndex = nodes.length - blocks.length + caretBlock
  const caretPos = nodes.slice(0, caretNodeIndex).reduce((pos, node) => pos + node.nodeSize, from)
  return tr.setSelection(Selection.near(tr.doc.resolve(caretPos + 1)))
}

/**
 * Input rule for "- ", "+ ", "* ", "1. ", or "1) " typed after a hard break (Shift+Enter).
 *
 * In an item of a list of the same kind, the line becomes the next item, because
 * Shift+Enter is the only way to a new line while Enter sends the message. Elsewhere, it
 * starts a list below the paragraph. The list keeps the marker that the user typed.
 */
export function createListAfterHardBreakInputRules() {
  const listRule = (regexp: RegExp, listName: 'bullet_list' | 'ordered_list', attrsOf: (match: RegExpMatchArray) => Attrs) =>
    $inputRule(() => new InputRule(regexp, (state, match, start, end) => {
      const listType = state.schema.nodes[listName]
      const itemType = state.schema.nodes.list_item
      const paragraphType = state.schema.nodes.paragraph
      if (!listType || !itemType || !paragraphType || isTypingCode(state, start))
        return null
      const $start = state.doc.resolve(start)
      const item = $start.depth >= 2
        ? $start.node(-1)
        : undefined
      if (item?.type === itemType && $start.node(-2).type === listType)
        return splitListItemAt(state, start, end, item)
      return splitIntoBlocks(state, start, end, rest =>
        [
          listType.create(attrsOf(match), itemType.create(null, paragraphType.create(null, rest))),
        ])
    }))
  return [
    listRule(BULLET_AFTER_HARD_BREAK_RE, 'bullet_list', match => ({ marker: match[1] })),
    listRule(ORDERED_AFTER_HARD_BREAK_RE, 'ordered_list', match => ({
      order: Number(match[1]),
      delimiter: match[2],
    })),
  ]
}

/** Move what follows `end` in the list item to a new item below it, and drop `[start, end)`. */
function splitListItemAt(state: EditorState, start: number, end: number, item: Node): Transaction {
  const $start = state.doc.resolve(start)
  const { parent } = $start
  const index = $start.index(-1)
  const first = item.copy(item.content
    .cut(0, $start.posAtIndex(index, -1) - $start.start(-1))
    .addToEnd(parent.copy(parent.content.cut(0, $start.parentOffset))))
  const second = item.type.create(
    // A new task is open, whatever the item above is.
    item.attrs.checked == null
      ? item.attrs
      : { ...item.attrs, checked: false },
    item.content
      .cut($start.posAtIndex(index + 1, -1) - $start.start(-1))
      .addToStart(parent.copy(parent.content.cut(end - $start.start()))),
  )
  const from = $start.before(-1)
  const tr = state.tr.replaceWith(from, $start.after(-1), [first, second])
  return tr.setSelection(TextSelection.create(tr.doc, from + first.nodeSize + 2))
}

/** Input rule for "# " to "###### " typed after a hard break (Shift+Enter). */
export function createHeadingAfterHardBreakInputRule() {
  return $inputRule(() => new InputRule(HEADING_AFTER_HARD_BREAK_RE, (state, match, start, end) => {
    const headingType = state.schema.nodes.heading
    return headingType && !isTypingCode(state, start)
      ? splitIntoBlocks(state, start, end, rest => [
          headingType.create({ level: match[1]!.length }, rest),
        ])
      : null
  }))
}

/** Input rule for "> " typed after a hard break (Shift+Enter). */
export function createQuoteAfterHardBreakInputRule() {
  return $inputRule(() => new InputRule(QUOTE_AFTER_HARD_BREAK_RE, (state, _match, start, end) => {
    const { blockquote, paragraph } = state.schema.nodes
    return blockquote && paragraph && !isTypingCode(state, start)
      ? splitIntoBlocks(state, start, end, rest => [
          blockquote.create(null, paragraph.create(null, rest)),
        ])
      : null
  }))
}

/** Input rule for "1) " at the start of a paragraph, which Markdown reads as a list too. */
export function createOrderedListWithParenthesisInputRule() {
  return $inputRule((ctx) => {
    const listType = ctx.get(schemaCtx).nodes.ordered_list!
    return wrappingInputRule(
      ORDERED_WITH_PARENTHESIS_RE,
      listType,
      match => ({
        order: Number(match[1]),
        delimiter: ')',
      }),
      (match, node) => node.attrs.delimiter === ')' && node.childCount + node.attrs.order === Number(match[1]),
    )
  })
}

/**
 * Input rule for --- at the start of a line, which becomes a divider. The line starts the
 * paragraph or follows a hard break (Shift+Enter). Dashes inside a line stay text.
 */
export function createHrInputRule() {
  return $inputRule(() => {
    return new InputRule(
      HR_INPUT_RE,
      (state, _match, start, end) => {
        const { hr, paragraph } = state.schema.nodes
        return hr && paragraph && !isTypingCode(state, start)
          ? splitIntoBlocks(state, start, end, rest => [
              hr.create(),
              paragraph.create(null, rest),
            ], 1)
          : null
      },
    )
  })
}

/**
 * Input rule for ``` that triggers immediately on the third backtick, also after other
 * text of the line and after a hard break (Shift+Enter). The code block opens at the
 * caret: the text before stays above it, and the text after goes below it.
 */
export function createCodeBlockInputRule() {
  return $inputRule(() => {
    return new InputRule(
      CODE_BLOCK_INPUT_RE,
      (state, _match, start, end) => {
        const { code_block: codeBlock, paragraph } = state.schema.nodes
        if (!codeBlock || !paragraph || isTypingCode(state, start))
          return null
        const tr = splitIntoBlocks(state, start, end, rest => rest.size > 0
          ? [
              codeBlock.create(),
              paragraph.create(null, rest),
            ]
          : [
              codeBlock.create(),
            ])
        return tr.setMeta(typedCodeBlockKey, tr.selection.$from.before())
      },
    )
  })
}

// ---------------------------------------------------------------------------
// Inline formats
//
// These replace Milkdown's rules for inline code, strong, strikethrough, and links. The
// text of a command or an expression stays as the user typed it (see `TypedFormat`), and a
// pair that Markdown would not read as one never formats.
// ---------------------------------------------------------------------------

/** One inline format. */
interface FormatRule {
  format: TypedFormat
  /** The Markdown node of the format. */
  type: Nodes['type']
  mark: (state: EditorState, match: RegExpMatchArray) => Mark | undefined
  /** The lengths of the opening and of the closing delimiter. The mark goes on the text between them. */
  delimiters: (match: RegExpMatchArray) => [opening: number, closing: number]
  accepts?: (match: RegExpMatchArray) => boolean
}

/**
 * The rule that formats, and the rule that takes the backslash of an escaped delimiter away.
 *
 * The Markdown parser decides whether the text is a format, because it also knows the pairs
 * that overlap: a delimiter in code, a link in the label of a link, or a `**` that closes an
 * earlier one. The editor never shows a format that the chat would not show.
 */
function formatRules({ format, type, mark, delimiters, accepts }: FormatRule) {
  const canFormat = (state: EditorState, match: RegExpMatchArray, start: number) => {
    const caret = state.selection.from
    // The user still types code or an address here. The parser cannot know that it goes on.
    const isOpen = format === INLINE_CODE
      ? hasOpenAddress(openLineBefore(state, start))
      : isTypingCode(state, caret) || hasOpenAddress(openLineBefore(state, format === LINK
        ? start
        : caret))
    return !isOpen
      && accepts?.(match) !== false
      && endsWithFormat(lineAsTyped(state, caret) + match[0].at(-1)!, type, match[1]!)
  }

  const formatRule = new InputRule(format.typed, (state, match, start) => {
    const newMark = mark(state, match)
    if (!newMark || !match[1]!.trim() || !canFormat(state, match, start))
      return null
    const [opening, closing] = delimiters(match)
    const textEnd = start + match[0].length - closing
    // The text after the format is plain, unless the user turned a mark on.
    const storedMarks = state.storedMarks ?? []
    return state.tr
      .delete(textEnd, state.selection.to)
      .delete(start, start + opening)
      .addMark(start, textEnd - opening, newMark)
      .setStoredMarks(storedMarks)
  })

  const escapeRule = new InputRule(format.escaped, (state, match, start) => {
    const backslashes = match.indices!.slice(1).flatMap((range, group) => range && match[group + 1] === '\\'
      ? [start + range[0] - match.index!]
      : [])
    if (backslashes.length === 0)
      return null
    // Without its backslashes, the text must be a format, or they are characters of the user.
    const text = match[0].replace(/\\(?=[*~[\]()`])/g, '')
    const before = match.input!.slice(0, match.index)
    if (!format.typed.test(before + text) || isTypingCode(state, start))
      return null
    const tr = state.tr.insertText(match[0].at(-1)!, state.selection.to)
    for (const backslash of backslashes.reverse())
      tr.delete(backslash, backslash + 1)
    return tr
  })

  return [
    $inputRule(() => escapeRule),
    $inputRule(() => formatRule),
  ]
}

/** Input rules for `**words**`. */
export function createStrongInputRules() {
  return formatRules({
    format: STRONG,
    type: 'strong',
    mark: state => state.schema.marks.strong?.create({ marker: '*' }),
    delimiters: () => [2, 2],
    accepts: match => hasBalancedBrackets(match[1]!),
  })
}

/** Input rules for `~~words~~`. */
export function createStrikethroughInputRules() {
  return formatRules({
    format: STRIKETHROUGH,
    type: 'delete',
    mark: state => state.schema.marks.strike_through?.create(),
    delimiters: () => [2, 2],
    accepts: match => hasBalancedBrackets(match[1]!),
  })
}

/** Input rules for `` `code` ``. */
export function createInlineCodeInputRules() {
  return formatRules({
    format: INLINE_CODE,
    type: 'inlineCode',
    mark: state => state.schema.marks.inlineCode?.create(),
    delimiters: () => [1, 1],
  })
}

/** Input rules for `[label](address)`. */
export function createLinkInputRules() {
  return formatRules({
    format: LINK,
    type: 'link',
    mark: (state, match) => state.schema.marks.link?.create({ href: match[2] }),
    delimiters: match => [1, match[0].length - 1 - match[1]!.length],
  })
}
