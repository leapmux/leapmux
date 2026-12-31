import type { Node } from '@milkdown/prose/model'
import type { EditorState } from '@milkdown/prose/state'
import type { PluginRefs } from './keyboardPlugins'

import { parserCtx, schemaCtx, serializerCtx } from '@milkdown/core'
import { isTextOnlySlice } from '@milkdown/prose'
import { DOMParser, DOMSerializer, Fragment, Slice } from '@milkdown/prose/model'
import { Plugin, PluginKey, Selection, TextSelection } from '@milkdown/prose/state'
import { $prose } from '@milkdown/utils'
import { afterLineIndent } from '~/lib/regexp'
import { exportEditorDocument } from './documentMarkdown'
import { liftListItemAtCaret } from './listCommands'

/** The bracket pairs that wrap a selection. Either bracket of a pair wraps it. */
const BRACKET_PAIRS = [
  ['(', ')'],
  ['[', ']'],
  ['{', '}'],
] as const

/** Characters that toggle marks when typed with a selection (outside code_block). */
const MARK_TOGGLE_CHARS = new Map([
  ['`', 'inlineCode'],
  ['*', 'strong'],
  ['_', 'emphasis'],
  ['~', 'strike_through'],
])

/** Holds true while the selection is one that an input method made. */
const selectionWrapKey = new PluginKey<boolean>('selection-wrap')

/**
 * When text is selected and the user types a bracket or mark-toggle character,
 * wrap the selection with brackets or toggle the corresponding mark.
 *
 * The plugin leaves a selection of an input method (IME) alone. An input method
 * can select the text that it composes, as the Korean one of macOS does. The user
 * did not select that text, and the next character belongs after it.
 */
export function createSelectionWrapPlugin() {
  return $prose(() => {
    return new Plugin<boolean>({
      key: selectionWrapKey,
      // Neither `view.composing` nor the range that `handleTextInput` receives can
      // replace this state:
      //   - The composition is over when the character that ends it arrives, but
      //     the editor state still selects the composed text.
      //   - The range equals the selection when the input method offers the
      //     character as a candidate for the text that it composes.
      state: {
        init: () => false,
        // ProseMirror sets `composition` on each transaction of a composition. A
        // transaction that sets no selection does not change who made it.
        apply: (tr, composed) => tr.getMeta('composition') !== undefined || (composed && !tr.selectionSet),
      },
      props: {
        handleTextInput(view, _from, _to, text) {
          const { state } = view
          const { from, to, empty } = state.selection
          if (empty || selectionWrapKey.getState(state))
            return false

          const inCodeBlock = state.selection.$from.parent.type.name === 'code_block'

          // Bracket wrapping — works everywhere including code blocks
          const bracketPair = BRACKET_PAIRS.find(([open, close]) => text === open || text === close)
          if (bracketPair) {
            const [open, close] = bracketPair
            // Insert close bracket first (higher pos) to avoid mapping issues
            const tr = state.tr
            tr.insertText(close, to)
            tr.insertText(open, from)
            // Select the original text between the brackets
            tr.setSelection(TextSelection.create(tr.doc, from + 1, to + 1))
            view.dispatch(tr)
            return true
          }

          // Mark toggles — do NOT work inside code blocks
          const markName = MARK_TOGGLE_CHARS.get(text)
          if (markName && !inCodeBlock) {
            const markType = state.schema.marks[markName]
            if (!markType)
              return false

            const hasMark = state.doc.rangeHasMark(from, to, markType)
            const tr = state.tr
            if (hasMark) {
              tr.removeMark(from, to, markType)
            }
            else {
              // For inline code, remove other marks first (matches toggleInlineCodeCommand)
              if (markName === 'inlineCode') {
                for (const name of Object.keys(state.schema.marks)) {
                  if (name !== 'inlineCode') {
                    tr.removeMark(from, to, state.schema.marks[name])
                  }
                }
              }
              tr.addMark(from, to, markType.create())
            }
            // Keep selection on the text
            tr.setSelection(TextSelection.create(tr.doc, from, to))
            view.dispatch(tr)
            return true
          }

          return false
        },
      },
    })
  })
}

// A bullet may follow indentation; the other block syntax starts its line.
// afterLineIndent keeps the scan for a bullet linear in a run of blank lines.
const MARKDOWN_BULLET_RE = afterLineIndent(/[-+*]\s/)
const MARKDOWN_BLOCK_SYNTAX_RE = /^(?:#{1,6}\s|\d+\.\s|```|>\s)/m
const MARKDOWN_INLINE_SYNTAX_RE = /\*\*\S[^*]*\*\*|__\S[^_]*__|~~\S[^~]*~~|`[^`\n]+`|\[[^\]]+\]\(leapmux:[^\s)]+\)/

/**
 * True when pasted plain text holds Markdown syntax that an HTML paste would lose.
 *
 * This covers block syntax (lists, headings, code fences, blockquotes) and inline
 * formatting (bold, strikethrough, inline code). The clipboard can lose `text/html`
 * and keep only this syntax, as in a headless browser or a paste across apps.
 */
export function hasMarkdownSyntax(text: string): boolean {
  return MARKDOWN_BULLET_RE.test(text)
    || MARKDOWN_BLOCK_SYNTAX_RE.test(text)
    || MARKDOWN_INLINE_SYNTAX_RE.test(text)
}

const LEADING_BR_RE = /^<br \/>\n/
const TRAILING_BR_RE = /\n<br \/>$/
const FENCED_CODE_BLOCK_RE = /^```[^\n]*\n([\s\S]*?)```$/gm
const TRAILING_NEWLINE_RE = /\n$/
/** A text that is one code span. Code can hold backticks of its own, so a part of the text never counts. */
const WHOLE_CODE_SPAN_RE = /^(?:``([^`].*?)``|`([^`\n]+)`)$/

/**
 * Strip the code delimiters from pasted text so that raw content can be inserted into code
 * contexts: the fences of code blocks, the backticks of one code span that is the whole
 * text, and surrounding `<br />` tags.
 */
function stripCodeDelimiters(text: string): string {
  const inner = text.replace(LEADING_BR_RE, '').replace(TRAILING_BR_RE, '')
  const unfenced = inner.replace(FENCED_CODE_BLOCK_RE, '$1')
  return unfenced === inner
    ? inner.replace(WHOLE_CODE_SPAN_RE, (_m, double, single) => double ?? single)
    // The newline before the closing fence belongs to the fence.
    : unfenced.replace(TRAILING_NEWLINE_RE, '')
}

/**
 * The text that a copy of the selection puts on the clipboard, as Markdown.
 *
 * A part of one block goes without the markup of the block: a word of a heading has no
 * `#`, and a line of a code block has no fence. A part of one code span is the code.
 */
function copiedText(slice: Slice, state: EditorState, serialize: (document: Node) => string): string {
  const { selection, schema } = state
  const { $from, $to } = selection
  const isWholeDocument = selection.from <= Selection.atStart(state.doc).from && selection.to >= Selection.atEnd(state.doc).to
  if (selection instanceof TextSelection && $from.sameParent($to) && !isWholeDocument) {
    const text = state.doc.textBetween(selection.from, selection.to, '\n', '\n')
    const content = $from.parent.slice($from.parentOffset, $to.parentOffset).content
    const isCode = $from.parent.type.spec.code
      || (content.childCount === 1 && content.firstChild?.marks.some(mark => mark.type.spec.code))
    return isCode
      ? text
      : exportEditorDocument(schema.topNodeType.create(null, schema.nodes.paragraph!.create(null, content)), serialize).trimEnd()
  }
  let document = schema.topNodeType.createAndFill(undefined, slice.content)
  if (!document && schema.nodes.paragraph) {
    const paragraph = schema.nodes.paragraph.createAndFill(undefined, slice.content)
    if (paragraph)
      document = schema.topNodeType.createAndFill(undefined, paragraph)
  }
  return document
    ? exportEditorDocument(document, serialize).trimEnd()
    : ''
}

const DATA_URL_RE = /^\s*data:/i

/** An `<img>` tag in the raw HTML of a Markdown text, and the start of a `data:` address in such a tag. */
const IMAGE_TAG_RE = /<img\s(?:[^<>"']|"[^"]*"|'[^']*')*>/gi
const DATA_IMAGE_ADDRESS_RE = /\ssrc\s*=["'\s]*data:/i

/** The node without its `data:` images, or null when nothing of the node remains. */
function withoutDataImages(node: Node): Node | null {
  if (node.type.name === 'image' && DATA_URL_RE.test(node.attrs.src as string))
    return null
  if (node.type.name === 'html') {
    const source = node.attrs.value as string
    const value = source.replace(IMAGE_TAG_RE, tag => DATA_IMAGE_ADDRESS_RE.test(tag)
      ? ''
      : tag)
    if (value === source)
      return node
    return value.trim() === ''
      ? null
      : node.type.create({ value }, null, node.marks)
  }
  const content = contentWithoutDataImages(node.content)
  return content === node.content
    ? node
    : node.copy(content)
}

function contentWithoutDataImages(content: Fragment): Fragment {
  const kept: Node[] = []
  let changed = false
  content.forEach((child) => {
    const next = withoutDataImages(child)
    changed ||= next !== child
    if (next)
      kept.push(next)
  })
  return changed
    ? Fragment.fromArray(kept)
    : content
}

/** Whether the content holds more than empty blocks. */
function showsContent(content: Fragment): boolean {
  let shows = false
  content.descendants((node) => {
    shows ||= node.isLeaf
    return !shows
  })
  return shows
}

/** The language of a text that VS Code copied. Another application states none. */
function vscodeLanguage(clipboardData: DataTransfer): string | undefined {
  try {
    const { mode } = JSON.parse(clipboardData.getData('vscode-editor-data')) as { mode?: unknown }
    return typeof mode === 'string'
      ? mode
      : undefined
  }
  catch {
    return undefined
  }
}

/**
 * Paste plain text as Markdown, and leave the `data:` images out of each paste and drop.
 *
 * Milkdown's clipboard plugin reads the plain text only when `text/html` is empty, but
 * many apps put HTML in the clipboard even for a plain text. This plugin reads the plain
 * text also when it holds Markdown syntax. It leaves HTML without such a text, and code
 * from VS Code, to the clipboard plugin.
 *
 * The agent would receive a `data:` image as Base64 text. Code keeps such a text, and so
 * does a document that the application loads, such as a draft or a queued message, because
 * an edit must not remove what somebody else wrote.
 *
 * `onImagesLeftOut` runs once for each paste or drop that had such an image.
 */
export function createMarkdownPastePlugin(onImagesLeftOut?: () => void) {
  return $prose((ctx) => {
    const schema = ctx.get(schemaCtx)

    // One paste can pass here twice, first with its HTML and then with its plain text.
    let noticeQueued = false
    const leaveOutDataImages = (content: Fragment): Fragment => {
      const kept = contentWithoutDataImages(content)
      if (kept === content)
        return content
      if (!noticeQueued) {
        noticeQueued = true
        queueMicrotask(() => {
          noticeQueued = false
          onImagesLeftOut?.()
        })
      }
      return showsContent(kept)
        ? kept
        : Fragment.empty
    }

    return new Plugin({
      key: new PluginKey('markdown-paste'),
      props: {
        // Override milkdown's clipboardTextSerializer so that inline marks
        // (bold, italic, etc.) are preserved as markdown in text/plain.
        // Milkdown's built-in serializer treats single text nodes as "pure
        // text" even when they have marks, stripping formatting.
        clipboardTextSerializer: (slice, view) =>
          copiedText(slice, view.state, ctx.get(serializerCtx)),
        transformPasted: (slice, view) => {
          // A drag inside the editor moves the content of the document, also a loaded image.
          if (view.dragging)
            return slice
          const content = leaveOutDataImages(slice.content)
          if (content === slice.content)
            return slice
          return content.size === 0
            ? Slice.empty
            : new Slice(content, slice.openStart, slice.openEnd)
        },
        handlePaste: (view, event, slice) => {
          const { clipboardData } = event
          if (!clipboardData)
            return false

          const editable = view.props.editable?.(view.state)
          if (!editable)
            return false

          // Inside code blocks or inline code: strip code delimiters from pasted text
          const { $from } = view.state.selection
          const inCodeBlock = $from.parent.type.spec.code
          const codeMarkType = schema.marks.inlineCode
          const inInlineCode = codeMarkType
            && ((view.state.storedMarks ?? $from.marks()).some(m => m.type === codeMarkType))
          const text = clipboardData.getData('text/plain')
          if (text && (inCodeBlock || inInlineCode)) {
            const stripped = stripCodeDelimiters(text)
            if (stripped !== text) {
              event.preventDefault()
              view.dispatch(view.state.tr.insertText(stripped))
              return true
            }
          }
          // The content of a code block is text, so nothing below applies to it.
          if (inCodeBlock)
            return false

          const html = clipboardData.getData('text/html')
          const language = vscodeLanguage(clipboardData)
          const isProse = language === 'markdown' || language === 'plaintext'
          // The clipboard plugin makes a code block of it.
          if (text && language && !isProse)
            return false

          if (text && (!html || isProse || hasMarkdownSyntax(text))) {
            try {
              const document = ctx.get(parserCtx)(text)
              if (!document || typeof document === 'string')
                return false
              const content = leaveOutDataImages(document.content)
              if (content.size === 0)
                return true

              const dom = DOMSerializer.fromSchema(schema).serializeFragment(content)
              const parsedSlice = DOMParser.fromSchema(schema).parseSlice(dom)
              const plainNode = isTextOnlySlice(parsedSlice)
              view.dispatch(plainNode
                ? view.state.tr.replaceSelectionWith(plainNode, true)
                : view.state.tr.replaceSelection(parsedSlice))
              return true
            }
            catch {
              return false
            }
          }

          // The clipboard plugin would insert nothing, and still delete the selected text.
          return html !== '' && slice.size === 0
        },
      },
    })
  })
}

/**
 * Handle Enter in the empty paragraphs of a list item, unless Enter sends the message.
 *
 * - The item is empty at the caret: take it out of the list by one level. ProseMirror
 *   does this only for some places in the list. In the middle of a nested list, it makes
 *   a paragraph in the outer item, and above a nested list, it adds an empty item.
 * - The last paragraph of an item is empty: start a new item. ProseMirror would leave
 *   the list instead (`liftEmptyBlock`).
 */
export function createListItemEnterPlugin(refs: Pick<PluginRefs, 'getEnterMode'>) {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('list-item-enter'),
      props: {
        handleKeyDown: (view, event) => {
          if (event.key !== 'Enter' || event.shiftKey || event.metaKey || event.ctrlKey)
            return false

          // In enter-sends mode, Enter sends the message — let sendPlugin handle it
          if (refs.getEnterMode() === 'enter-sends')
            return false

          const { state } = view
          const { $from, empty } = state.selection
          if (!empty || $from.parent.content.size !== 0)
            return false

          // Find enclosing list_item
          let listItemDepth = -1
          for (let d = $from.depth; d >= 1; d--) {
            if ($from.node(d).type.name === 'list_item') {
              listItemDepth = d
              break
            }
          }
          if (listItemDepth < 0)
            return false

          const listItem = $from.node(listItemDepth)
          const childIndex = $from.index(listItemDepth)

          if (childIndex === 0 && listItemDepth === $from.depth - 1)
            return liftListItemAtCaret(state, view.dispatch)

          // Only act on the last child paragraph that isn't the first child
          if (childIndex === 0 || childIndex !== listItem.childCount - 1)
            return false

          // Delete the empty trailing paragraph and insert a new list_item after
          const paragraphStart = $from.before($from.depth)
          const paragraphEnd = $from.after($from.depth)
          const tr = state.tr.delete(paragraphStart, paragraphEnd)

          const afterListItem = tr.mapping.map($from.after(listItemDepth))
          const listItemType = state.schema.nodes.list_item
          const paragraphType = state.schema.nodes.paragraph
          if (!listItemType || !paragraphType)
            return false
          const newItem = listItemType.create(
            null,
            paragraphType.create(),
          )
          tr.insert(afterListItem, newItem)
          // Position cursor inside the new list_item's paragraph: afterListItem + 1 (list_item open) + 1 (paragraph open)
          tr.setSelection(TextSelection.create(tr.doc, afterListItem + 2))
          view.dispatch(tr)
          return true
        },
      },
    })
  })
}

/**
 * Prevent typing at the end of a link from extending the link mark.
 *
 * Milkdown's link mark is not inclusive, so text typed at the trailing edge
 * of a link is plain unless the link is in the stored marks. This plugin uses
 * appendTransaction to detect when the cursor is at the right boundary of a
 * link and removes the link from the stored marks, so subsequent typing is
 * not linked.
 */
export function createLinkBoundaryPlugin() {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('link-boundary'),
      appendTransaction(_transactions, _oldState, newState) {
        const { selection } = newState
        if (!selection.empty)
          return null

        const linkMarkType = newState.schema.marks.link
        if (!linkMarkType)
          return null

        // Check if cursor has the link mark via stored marks or position marks
        const marks = newState.storedMarks ?? selection.$from.marks()
        if (!marks.some(m => m.type === linkMarkType))
          return null

        // Check if we're at the right boundary of a link:
        // nodeBefore has link mark, but nodeAfter does not
        const { $from } = selection
        const nodeBefore = $from.nodeBefore
        const nodeAfter = $from.nodeAfter
        if (!nodeBefore || !nodeBefore.marks.some(m => m.type === linkMarkType))
          return null
        if (nodeAfter && nodeAfter.marks.some(m => m.type === linkMarkType))
          return null

        // At the trailing edge of a link — remove stored link mark
        return newState.tr.removeStoredMark(linkMarkType)
      },
    })
  })
}
