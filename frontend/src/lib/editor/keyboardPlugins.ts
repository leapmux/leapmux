import type { Ctx } from '@milkdown/ctx'
import { inlineCodeSchema } from '@milkdown/preset-commonmark'
import { lift, wrapIn } from '@milkdown/prose/commands'
import { liftListItem, sinkListItem } from '@milkdown/prose/schema-list'
import { Plugin, PluginKey, Selection, TextSelection } from '@milkdown/prose/state'
import { Decoration, DecorationSet } from '@milkdown/prose/view'
import { $prose } from '@milkdown/utils'
import { lastGrapheme } from '~/lib/graphemes'

const CODE_FENCE_RE = /^```\w*$/
const HR_DASHES_RE = /^---$/

/**
 * Which of the two send chords the user pressed. The primary chord is Enter, or
 * Cmd/Ctrl+Enter in the alt mode; the alternate chord adds Alt (Option) to it.
 * The host decides what each one does: the chat composer gives one of them a
 * steer (see `steerOnSend`), and every other editor sends on both.
 */
export type SendChord = 'primary' | 'alternate'

/** Shared refs accessed by plugins via getter functions (closures over mutable refs). */
export interface PluginRefs {
  getDisabled: () => boolean
  getEnterMode: () => 'enter-sends' | 'cmd-enter-sends'
  getPlaceholder: () => string
  /**
   * Placeholder shown while the editor is disabled. The reason a composer is
   * disabled is the caller's to state -- a lost connection, a subagent that
   * takes no input -- so the text comes from the caller. This module applies no
   * default of its own: the composer resolves one reason for every surface that
   * states it, and hands the resolved string down.
   */
  getDisabledPlaceholder: () => string
  /**
   * Commit the composer's content, for the chord that the user pressed. The
   * handler awaits an RPC, so it answers a promise. A key handler must answer
   * ProseMirror synchronously, so each call site discards that promise on
   * purpose with `void`.
   */
  onSend: (chord: SendChord) => void | Promise<void>
}

/** Shows placeholder text when the editor is empty. */
export function createPlaceholderPlugin(refs: Pick<PluginRefs, 'getDisabled' | 'getPlaceholder' | 'getDisabledPlaceholder'>) {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('placeholder'),
      props: {
        decorations(state) {
          const doc = state.doc
          if (doc.childCount === 1 && doc.firstChild?.isTextblock && doc.firstChild.content.size === 0) {
            return DecorationSet.create(doc, [
              Decoration.node(0, doc.content.size, {
                'class': 'is-editor-empty',
                'data-placeholder': refs.getDisabled()
                  ? refs.getDisabledPlaceholder()
                  : refs.getPlaceholder(),
              }),
            ])
          }
          return DecorationSet.empty
        },
      },
    })
  })
}

/**
 * Sends message on Enter (default mode) or Cmd/Ctrl+Enter (alt mode), and
 * reports Alt (Option) on either chord as the alternate chord.
 */
export function createSendOnEnterPlugin(refs: Pick<PluginRefs, 'getDisabled' | 'getEnterMode' | 'onSend'>) {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('send-on-enter'),
      props: {
        handleKeyDown: (view, event) => {
          if (refs.getDisabled() || view.composing || event.isComposing || event.keyCode === 229)
            return false

          if (refs.getEnterMode() === 'enter-sends') {
            if (event.key === 'Enter' && !event.shiftKey && !event.metaKey && !event.ctrlKey) {
              // Don't intercept Enter if the current line looks like a code fence
              // or horizontal rule so that input rules can fire
              const { state } = view
              const { $from } = state.selection
              const textBefore = $from.parent.textContent.slice(0, $from.parentOffset)
              if (CODE_FENCE_RE.test(textBefore) || HR_DASHES_RE.test(textBefore)) {
                return false
              }
              event.preventDefault()
              void refs.onSend(chordOf(event))
              return true
            }
          }
          else {
            if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
              event.preventDefault()
              void refs.onSend(chordOf(event))
              return true
            }
          }
          return false
        },
      },
    })
  })
}

/** The chord of a send key press: Alt (Option) makes it the alternate one. */
function chordOf(event: KeyboardEvent): SendChord {
  return event.altKey
    ? 'alternate'
    : 'primary'
}

/** Handles Backspace at the start of a blockquote to lift content out, or converts empty code_block to paragraph. */
export function createBlockquoteBackspacePlugin() {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('blockquote-backspace'),
      props: {
        handleKeyDown: (view, event) => {
          if (event.key !== 'Backspace')
            return false
          const { state } = view
          const { $from, empty } = state.selection
          if (!empty || $from.parentOffset !== 0)
            return false
          // Empty code_block: convert to paragraph on Backspace
          if ($from.parent.type.name === 'code_block' && $from.parent.content.size === 0) {
            const pos = $from.before($from.depth)
            const tr = state.tr.setNodeMarkup(pos, state.schema.nodes.paragraph)
            view.dispatch(tr)
            return true
          }
          // Empty paragraph right after an HR: revert to "---" text
          if ($from.parent.type.name === 'paragraph' && $from.parent.content.size === 0) {
            const parentIndex = $from.index($from.depth - 1)
            if (parentIndex > 0) {
              const grandParent = $from.node($from.depth - 1)
              const prevNode = grandParent.child(parentIndex - 1)
              if (prevNode.type.name === 'hr') {
                // Delete both the HR and the empty paragraph, replace with a paragraph containing "---"
                const hrPos = $from.before($from.depth) - 1 // HR is 1 node size, positioned right before the paragraph
                const paraEnd = $from.after($from.depth)
                const dashText = state.schema.text('---')
                const paragraphType = state.schema.nodes.paragraph
                if (!paragraphType)
                  return false
                const dashPara = paragraphType.create(null, dashText)
                const tr = state.tr.replaceWith(hrPos, paraEnd, dashPara)
                // Place cursor at the end of "---" inside the new paragraph.
                // The new paragraph starts at hrPos, so content starts at hrPos+1,
                // and the end of "---" (3 chars) is at hrPos+1+3 = hrPos+4.
                // Use tr.mapping to map the original hrPos through the replace step
                const mappedHrPos = tr.mapping.map(hrPos)
                const endPos = mappedHrPos + 1 + dashPara.content.size
                tr.setSelection(TextSelection.create(tr.doc, endPos)).scrollIntoView()
                view.dispatch(tr)
                return true
              }
            }
          }
          // Walk up to find a blockquote ancestor
          for (let d = $from.depth; d >= 1; d--) {
            if ($from.node(d).type.name === 'blockquote') {
              return lift(state, view.dispatch)
            }
          }
          return false
        },
      },
    })
  })
}

/**
 * Unified Tab / Shift+Tab handler.
 * Context priority: code_block > list_item > blockquote > heading > paragraph
 */
export function createTabKeyPlugin(refs: { onShiftTabInParagraph: () => void }) {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('tab-key'),
      props: {
        handleKeyDown: (view, event) => {
          if (event.key !== 'Tab' || event.metaKey || event.ctrlKey || event.altKey)
            return false

          const { state } = view
          const { $from } = state.selection
          const isShift = event.shiftKey
          const tabWidth = 2

          // 1. Code block (immediate parent)
          if ($from.parent.type.name === 'code_block') {
            event.preventDefault()
            const offset = $from.parentOffset
            const text = $from.parent.textContent
            const lineStart = text.lastIndexOf('\n', offset - 1) + 1
            const cursorColumn = offset - lineStart
            const blockStart = $from.start($from.depth)

            if (!isShift) {
              // Insert spaces to reach next tab stop
              const spacesToInsert = tabWidth - (cursorColumn % tabWidth)
              const tr = state.tr.insertText(' '.repeat(spacesToInsert), state.selection.from)
              view.dispatch(tr)
            }
            else {
              // Remove leading spaces to snap to previous tab stop
              let leadingSpaces = 0
              for (let i = lineStart; i < text.length && text[i] === ' '; i++) {
                leadingSpaces++
              }
              if (leadingSpaces > 0) {
                const prevStop = leadingSpaces - (leadingSpaces % tabWidth || tabWidth)
                const spacesToRemove = leadingSpaces - prevStop
                if (spacesToRemove > 0) {
                  const deleteFrom = blockStart + lineStart
                  const deleteTo = deleteFrom + spacesToRemove
                  const tr = state.tr.delete(deleteFrom, deleteTo)
                  view.dispatch(tr)
                }
              }
            }
            return true
          }

          // 2. List item (nearest ancestor)
          let listItemDepth = -1
          for (let d = $from.depth; d >= 1; d--) {
            if ($from.node(d).type.name === 'list_item') {
              listItemDepth = d
              break
            }
          }
          if (listItemDepth >= 0) {
            event.preventDefault()
            const listItemType = state.schema.nodes.list_item
            if (!listItemType)
              return true
            if (!isShift) {
              sinkListItem(listItemType)(state, view.dispatch)
            }
            else {
              liftListItem(listItemType)(state, view.dispatch)
            }
            return true
          }

          // 3. Blockquote (nearest ancestor)
          for (let d = $from.depth; d >= 1; d--) {
            if ($from.node(d).type.name === 'blockquote') {
              event.preventDefault()
              if (!isShift) {
                const blockquoteType = state.schema.nodes.blockquote
                if (!blockquoteType)
                  return true
                wrapIn(blockquoteType)(state, view.dispatch)
              }
              else {
                lift(state, view.dispatch)
              }
              return true
            }
          }

          // 4. Heading (immediate parent)
          if ($from.parent.type.name === 'heading') {
            event.preventDefault()
            const level = $from.parent.attrs.level as number
            const pos = $from.before($from.depth)
            if (!isShift) {
              if (level < 6) {
                const tr = state.tr.setNodeMarkup(pos, undefined, { ...$from.parent.attrs, level: level + 1 })
                view.dispatch(tr)
              }
            }
            else {
              if (level > 1) {
                const tr = state.tr.setNodeMarkup(pos, undefined, { ...$from.parent.attrs, level: level - 1 })
                view.dispatch(tr)
              }
              else {
                const tr = state.tr.setNodeMarkup(pos, state.schema.nodes.paragraph)
                view.dispatch(tr)
              }
            }
            return true
          }

          // 5. Plain paragraph — Tab converts to H1, Shift+Tab toggles plan mode
          if ($from.parent.type.name === 'paragraph') {
            event.preventDefault()
            if (!isShift) {
              const pos = $from.before($from.depth)
              const tr = state.tr.setNodeMarkup(pos, state.schema.nodes.heading, { level: 1 })
              view.dispatch(tr)
            }
            else {
              refs.onShiftTabInParagraph()
            }
            return true
          }

          return false
        },
      },
    })
  })
}

/** In a code block, Backspace deletes back to the previous tab stop when the characters are all spaces. */
export function createCodeBlockBackspacePlugin() {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('code-block-backspace'),
      props: {
        handleKeyDown: (view, event) => {
          if (event.key !== 'Backspace' || event.shiftKey || event.metaKey || event.ctrlKey || event.altKey)
            return false
          const { state } = view
          const { $from, empty } = state.selection
          if (!empty || $from.parent.type.name !== 'code_block')
            return false

          const tabWidth = 2
          const offset = $from.parentOffset
          if (offset === 0)
            return false

          const text = $from.parent.textContent
          const lineStart = text.lastIndexOf('\n', offset - 1) + 1
          const cursorColumn = offset - lineStart

          if (cursorColumn === 0)
            return false

          // How many chars back to previous tab stop?
          const charsToStop = cursorColumn % tabWidth || tabWidth
          // All characters from previous tab stop to cursor must be spaces
          for (let i = 0; i < charsToStop; i++) {
            if (text[offset - 1 - i] !== ' ')
              return false
          }

          event.preventDefault()
          const from = state.selection.from - charsToStop
          const tr = state.tr.delete(from, state.selection.from)
          view.dispatch(tr)
          return true
        },
      },
    })
  })
}

/** The blocks above which no key can start a line of text. */
const BLOCKS_WITHOUT_LINE_ABOVE = new Set(['code_block', 'hr', 'table'])

/**
 * When the cursor is on the last line of a code_block and no text can go below it,
 * Down-arrow inserts an empty paragraph there so the user can escape the code block.
 * That is so at the end of the parent, and before a block of BLOCKS_WITHOUT_LINE_ABOVE.
 *
 * The state holds the position of that paragraph. The paragraph goes away again when the
 * cursor leaves it empty, because the agent would receive it as a `<br />`, and a user
 * who only moves through the blocks did not ask for a line. Enter in it makes a second
 * paragraph, which stays.
 */
export function createCodeBlockEscapePlugin() {
  const pluginKey = new PluginKey<number | null>('code-block-escape')

  return $prose(() => {
    return new Plugin<number | null>({
      key: pluginKey,
      state: {
        init: () => null,
        apply: (tr, insertedPos) => {
          const meta = tr.getMeta(pluginKey) as number | null | undefined
          if (meta !== undefined || insertedPos === null)
            return meta ?? null
          const { pos, deleted } = tr.mapping.mapResult(insertedPos)
          return deleted
            ? null
            : pos
        },
      },
      appendTransaction: (_transactions, _oldState, state) => {
        const insertedPos = pluginKey.getState(state) ?? null
        if (insertedPos === null)
          return null
        const paragraph = state.doc.nodeAt(insertedPos)
        const end = insertedPos + (paragraph?.nodeSize ?? 0)
        if (state.selection.from > insertedPos && state.selection.to < end)
          return null
        const tr = state.tr.setMeta(pluginKey, null)
        // The insertion is not in the history either, so there is nothing to undo.
        return paragraph?.type === state.schema.nodes.paragraph && paragraph?.content.size === 0
          ? tr.delete(insertedPos, end).setMeta('addToHistory', false)
          : tr
      },
      props: {
        handleKeyDown: (view, event) => {
          if (event.key !== 'ArrowDown')
            return false
          if (event.shiftKey || event.metaKey || event.ctrlKey || event.altKey)
            return false

          const { state } = view
          const { $from, empty } = state.selection
          if (!empty || $from.parent.type.name !== 'code_block')
            return false

          // Cursor must be on the last line (no newline after cursor)
          const textAfter = $from.parent.textContent.slice($from.parentOffset)
          if (textAfter.includes('\n'))
            return false

          const nextBlock = $from.node(-1).maybeChild($from.indexAfter(-1))
          if (nextBlock && !BLOCKS_WITHOUT_LINE_ABOVE.has(nextBlock.type.name))
            return false

          event.preventDefault()
          const afterCodeBlock = $from.after($from.depth)
          const paragraphType = state.schema.nodes.paragraph
          if (!paragraphType)
            return true
          const para = paragraphType.create()
          const tr = state.tr.insert(afterCodeBlock, para)
          tr.setSelection(TextSelection.create(tr.doc, afterCodeBlock + 1)).scrollIntoView()
          tr.setMeta(pluginKey, afterCodeBlock).setMeta('addToHistory', false)
          view.dispatch(tr)
          return true
        },
      },
    })
  })
}

/**
 * Suppress macOS double-space-to-period text substitution.
 * macOS bypasses keydown entirely and sends a beforeinput with
 * inputType "insertText" and data ". " — we intercept this and
 * insert a space instead of the period+space.
 */
export function createSuppressTextSubstitutionPlugin() {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('suppress-text-substitution'),
      props: {
        handleDOMEvents: {
          beforeinput(view, event) {
            if (event.inputType === 'insertText' && event.data === '. ') {
              event.preventDefault()
              view.dispatch(view.state.tr.insertText(' '))
              return true
            }
            return false
          },
        },
      },
    })
  })
}

/**
 * Fix Delete key at the start of a list item's text — delete the next
 * character instead of unwrapping the list item into a paragraph.
 */
export function createListDeleteFixPlugin() {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('list-delete-fix'),
      props: {
        handleKeyDown: (view, event) => {
          if (event.key !== 'Delete' || event.shiftKey || event.metaKey || event.ctrlKey || event.altKey)
            return false

          const { state } = view
          const { $from, empty } = state.selection
          if (!empty || $from.parentOffset !== 0)
            return false

          // Check if we're inside a list_item
          let inListItem = false
          for (let d = $from.depth; d >= 1; d--) {
            if ($from.node(d).type.name === 'list_item') {
              inListItem = true
              break
            }
          }
          if (!inListItem)
            return false

          // If there's text content ahead, perform a normal forward delete
          if ($from.parent.content.size > 0) {
            event.preventDefault()
            const tr = state.tr.delete($from.pos, $from.pos + 1)
            view.dispatch(tr)
            return true
          }

          return false
        },
      },
    })
  })
}

/**
 * Find the contiguous range of `inlineCode`-marked text containing `pos`
 * within the same parent text block. Returns `null` if the position is not
 * inside a code span.
 */
function findCodeMarkRange(
  state: import('@milkdown/prose/state').EditorState,
  pos: number,
  codeMarkType: import('@milkdown/prose/model').MarkType,
): { from: number, to: number } | null {
  const $pos = state.doc.resolve(pos)
  const parent = $pos.parent
  const parentStart = $pos.start($pos.depth)

  let rangeFrom = -1
  let rangeTo = -1
  let found = false

  parent.forEach((child, offset) => {
    if (found) {
      return
    }
    const childStart = parentStart + offset
    const childEnd = childStart + child.nodeSize
    if (child.isText && codeMarkType.isInSet(child.marks)) {
      // Start or extend a range
      if (rangeFrom < 0) {
        rangeFrom = childStart
      }
      rangeTo = childEnd
      // Check if pos falls inside this range
      if (pos >= rangeFrom && pos <= rangeTo) {
        // Continue to extend
      }
    }
    else {
      // Non-code node: if we had a range that contains pos, we found it
      if (rangeFrom >= 0 && pos >= rangeFrom && pos <= rangeTo) {
        found = true
        return
      }
      // Reset for next potential code span
      rangeFrom = -1
      rangeTo = -1
    }
  })

  if (!found && rangeFrom >= 0 && pos >= rangeFrom && pos <= rangeTo) {
    found = true
  }

  return found
    ? { from: rangeFrom, to: rangeTo }
    : null
}

/**
 * Make the `inlineCode` mark of Milkdown inclusive: text that the user types at the
 * end of a code span stays in the span. Call this in the configuration of each editor
 * that uses `createCodeSpanEscapePlugin`.
 *
 * Milkdown declares the mark with `inclusive: false`. The caret then cannot stay inside
 * a span at its end. The plugin can only store the mark, and ProseMirror drops a stored
 * mark after one typed character, so the second character lands outside the span.
 */
export function makeInlineCodeInclusive(ctx: Ctx): void {
  ctx.update(inlineCodeSchema.key, schema => ctx => ({
    ...schema(ctx),
    inclusive: true,
  }))
}

/**
 * Handle ArrowRight/ArrowLeft at inlineCode mark boundaries so the user
 * can move in and out of code spans predictably.
 *
 * The inlineCode mark is inclusive (see `makeInlineCodeInclusive`), meaning at
 * the right boundary of a code span, `$from.marks()` includes the code mark.
 * This makes it impossible for the user to type plain text right after a
 * code span without explicitly exiting it.
 *
 * This plugin intercepts arrow keys at code/plain boundaries:
 *
 * - ArrowRight at the right edge of code span: exit code (remove stored mark)
 *   so subsequent typing is plain text.
 *
 * - ArrowLeft arriving at the right boundary from plain text: stay outside code
 *   (remove stored mark) so typing inserts plain text.
 *
 * - ArrowLeft when already at the right boundary with stored marks cleared
 *   (outside code): toggle back to inside code at the same position (add
 *   stored code mark), so the next ArrowLeft moves normally within the code span.
 *
 * - ArrowLeft at the left boundary of a code span (inside code): toggle to
 *   outside code at the same position, so the next ArrowLeft moves into
 *   plain text.
 *
 * Also handles:
 * - A deletion that leaves no code beside the cursor: clear the inlineCode stored
 *   mark, so the cursor exits code mode together with the last code character.
 * - Mod-e: Toggle inlineCode mark with empty selection (add/remove stored mark).
 *
 * State tracking:
 * - 'outside': cursor is at a boundary but explicitly outside code
 * - null: default behavior
 */
export function createCodeSpanEscapePlugin() {
  const pluginKey = new PluginKey('code-span-escape')

  return $prose(() => {
    return new Plugin({
      key: pluginKey,
      state: {
        init: () => null as string | null,
        apply: (tr, value) => {
          const meta = tr.getMeta(pluginKey)
          if (meta !== undefined)
            return meta
          // Any doc change or selection change resets the state
          if (tr.docChanged || tr.selectionSet)
            return null
          return value
        },
      },
      // ProseMirror stores the marks of the text that a deletion removes, so the next
      // text would be code although no code is left to show it. A composition can
      // delete its text and insert it again, so it keeps the mark.
      appendTransaction: (transactions, _oldState, newState) => {
        const codeMarkType = newState.schema.marks.inlineCode
        if (!codeMarkType || !newState.storedMarks || !codeMarkType.isInSet(newState.storedMarks))
          return null
        if (!transactions.some(tr => tr.docChanged) || transactions.some(tr => tr.getMeta('composition') !== undefined))
          return null
        const { nodeBefore, nodeAfter } = newState.selection.$from
        if ([nodeBefore, nodeAfter].some(node => node && codeMarkType.isInSet(node.marks)))
          return null
        return newState.tr.removeStoredMark(codeMarkType)
      },
      props: {
        handleKeyDown: (view, event) => {
          const { state } = view
          const { $from, empty } = state.selection

          // --- Mod-e: toggle inlineCode with empty selection ---
          const isModE = event.key === 'e'
            && (event.metaKey || event.ctrlKey)
            && !event.shiftKey && !event.altKey
          if (isModE) {
            if (!empty)
              return false

            const codeMarkType = state.schema.marks.inlineCode
            if (!codeMarkType)
              return false

            const marks = state.storedMarks ?? $from.marks()
            const hasCode = marks.some(m => m.type === codeMarkType)

            if (hasCode) {
              // Inside code: remove the code mark
              const range = findCodeMarkRange(state, $from.pos, codeMarkType)
              const tr = state.tr
              if (range && range.to - range.from > 0) {
                tr.removeMark(range.from, range.to, codeMarkType)
              }
              tr.removeStoredMark(codeMarkType)
              tr.setMeta(pluginKey, null)
              view.dispatch(tr)
            }
            else {
              // Outside code: add code mark
              const tr = state.tr.addStoredMark(codeMarkType.create())
              tr.setMeta(pluginKey, null)
              view.dispatch(tr)
            }

            event.preventDefault()
            return true
          }

          // --- Arrow key handling ---
          const isArrowKey = event.key === 'ArrowRight' || event.key === 'ArrowLeft'
          if (!isArrowKey || event.shiftKey || event.metaKey || event.ctrlKey || event.altKey)
            return false

          if (!empty)
            return false

          const codeMarkType = state.schema.marks.inlineCode
          if (!codeMarkType)
            return false

          const pos = $from.pos
          const $pos = state.doc.resolve(pos)

          const pluginState = pluginKey.getState(state)

          // Helper: put the caret at a stop of a boundary. This sets the selection also
          // when the position stays the same, as each caret movement does. Otherwise
          // Backspace still undoes the input rule that created the code span.
          const stopAt = (stopPos: number, side: 'inside' | 'outside') => {
            event.preventDefault()
            const tr = state.tr.setSelection(TextSelection.create(state.doc, stopPos))
            if (side === 'inside')
              tr.addStoredMark(codeMarkType.create())
            else
              tr.removeStoredMark(codeMarkType)
            tr.setMeta(pluginKey, side === 'outside'
              ? side
              : null)
            view.dispatch(tr)
            return true
          }

          // Helper: check if a position is a code/plain right boundary
          // (nodeBefore has inlineCode, nodeAfter doesn't)
          const isCodeRightBoundary = (checkPos: number) => {
            if (checkPos < 1)
              return false
            const $check = state.doc.resolve(checkPos)
            const nb = $check.nodeBefore
            if (!nb || !nb.marks.some(m => m.type === codeMarkType))
              return false
            const na = $check.nodeAfter
            if (na && na.marks.some(m => m.type === codeMarkType))
              return false
            return true
          }

          // Helper: check if a position is a code/plain left boundary
          // (nodeAfter has inlineCode, nodeBefore exists but doesn't have it).
          // Returns false if nodeBefore is null (start of block) since there's
          // no plain text to transition into.
          const isCodeLeftBoundary = (checkPos: number) => {
            const $check = state.doc.resolve(checkPos)
            const na = $check.nodeAfter
            if (!na || !na.marks.some(m => m.type === codeMarkType))
              return false
            const nb = $check.nodeBefore
            if (!nb)
              return false
            if (nb.marks.some(m => m.type === codeMarkType))
              return false
            return true
          }

          // At a right boundary, check if we're effectively "outside" code:
          // either the plugin state is 'outside', or storedMarks explicitly
          // excludes inlineCode while $from.marks() includes it (e.g., after
          // the backtick input rule which sets storedMarks to []).
          const effectivelyOutside = pluginState === 'outside'
            || (state.storedMarks !== null
              && !state.storedMarks.some(m => m.type === codeMarkType)
              && $from.marks().some(m => m.type === codeMarkType))

          // === ArrowRight ===
          if (event.key === 'ArrowRight') {
            if (pluginState === 'outside') {
              // At the left boundary "outside": toggle back to inside code
              const na = $pos.nodeAfter
              if (na && na.marks.some(m => m.type === codeMarkType))
                return stopAt(pos, 'inside')
              // At the right boundary "outside": clear state, let default proceed
              const tr = state.tr.setMeta(pluginKey, null)
              view.dispatch(tr)
              return false
            }

            // At the left boundary from plain text (no code marks):
            // create a virtual stop and toggle to inside code.
            const isAtLeftBoundaryFromPlain = isCodeLeftBoundary(pos)
              && !$from.marks().some(m => m.type === codeMarkType)
              && !state.storedMarks?.some(m => m.type === codeMarkType)
            if (isAtLeftBoundaryFromPlain)
              return stopAt(pos, 'inside')

            // Check if cursor currently has the inlineCode mark
            const codeMark = $from.marks().find(m => m.type === codeMarkType)
            if (!codeMark)
              return false

            // Check if we're at the right boundary: node after cursor
            // does NOT have the code mark (or nothing after)
            const nodeAfter = $pos.nodeAfter
            if (nodeAfter && codeMark.isInSet(nodeAfter.marks))
              return false

            // Exit the code mark — stay at the same position, remove stored mark
            return stopAt(pos, 'outside')
          }

          // === ArrowLeft ===

          // If effectively "outside" at the right boundary, toggle to
          // inside code at the same position (no cursor movement).
          if (effectivelyOutside && isCodeRightBoundary(pos))
            return stopAt(pos, 'inside')

          // If at the left boundary of a code span and explicitly inside
          // code (storedMarks includes inlineCode), toggle to outside code
          // so the next ArrowLeft moves into plain text.
          // Only fires when storedMarks was explicitly set (e.g., by the
          // left boundary handler below or ArrowRight inside toggle),
          // preventing false triggers after typing at the boundary.
          const isInsideAtLeftBoundary = pluginState !== 'outside'
            && isCodeLeftBoundary(pos)
            && state.storedMarks !== null
            && state.storedMarks.some(m => m.type === codeMarkType)
          if (isInsideAtLeftBoundary)
            return stopAt(pos, 'outside')

          // Where the browser moves the caret: over one grapheme, which can take
          // several positions, as an emoji does. A node that is not text takes one.
          const leftPos = pos - (lastGrapheme($pos.nodeBefore?.text ?? '').length || 1)

          // Moving left from inside code toward the left boundary:
          // if leftPos is a left boundary and cursor currently has inlineCode,
          // move there and explicitly set stored marks to stay in code.
          const isMovingToLeftBoundary = isCodeLeftBoundary(leftPos)
            && $from.marks().some(m => m.type === codeMarkType)
          if (isMovingToLeftBoundary)
            return stopAt(leftPos, 'inside')

          // If leftPos is a right boundary (ArrowLeft would land there from
          // plain text), move there and set "outside" mode in one step.
          if (isCodeRightBoundary(leftPos))
            return stopAt(leftPos, 'outside')

          return false
        },
      },
    })
  })
}

/**
 * Intercept Enter in code_block nodes and insert '\n'.
 * Prevents Milkdown's listItemKeymap (splitListItem) from
 * exiting the code block when it's inside a list item.
 */
export function createCodeBlockEnterPlugin() {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('code-block-enter'),
      props: {
        handleKeyDown: (view, event) => {
          if (event.key !== 'Enter')
            return false
          if (event.shiftKey || event.metaKey || event.ctrlKey || event.altKey)
            return false
          const { state } = view
          const { $from, empty } = state.selection
          if (!empty || $from.parent.type.name !== 'code_block')
            return false
          view.dispatch(state.tr.insertText('\n').scrollIntoView())
          return true
        },
      },
    })
  })
}

/**
 * Override Cmd/Ctrl+A so the resulting selection is a TextSelection spanning
 * the entire document, instead of ProseMirror's default AllSelection.
 *
 * AllSelection sets the DOM Selection range at the editor div level
 * (anchor = (editorDiv, 0), focus = (editorDiv, childCount)), which
 * Tauri/macOS WKWebView fails to paint when the document contains a code
 * block — because <code> has overflow-x: auto and the element-level
 * selection paint path bails on scroll-container descendants. A
 * TextSelection between the first and last textblock positions covers the
 * same content but renders through the text-level paint path, which works.
 */
export function createSelectAllPlugin() {
  return $prose(() => {
    return new Plugin({
      key: new PluginKey('select-all'),
      props: {
        handleKeyDown: (view, event) => {
          const isSelectAll = (event.metaKey || event.ctrlKey)
            && !event.shiftKey && !event.altKey
            && (event.key === 'a' || event.key === 'A')
          if (!isSelectAll)
            return false
          const { state } = view
          const fromPos = Selection.atStart(state.doc).from
          const toPos = Selection.atEnd(state.doc).to
          if (fromPos === toPos)
            return false
          event.preventDefault()
          view.dispatch(
            state.tr.setSelection(TextSelection.create(state.doc, fromPos, toPos)),
          )
          return true
        },
      },
    })
  })
}
