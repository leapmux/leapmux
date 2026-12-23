import type { EditorState } from '@milkdown/prose/state'
import type { EditorView } from '@milkdown/prose/view'
import { Plugin, PluginKey, TextSelection } from '@milkdown/prose/state'
import { $prose } from '@milkdown/utils'

/** The character beside the caret that the caret touches. */
type TouchedCharacter = 'before' | 'after'

/**
 * The character that the caret must touch at the boundary of a code span, so that it
 * shows on which side it is. Null where no boundary is, and at the start of a line
 * that starts with a span, because the caret has only one stop there.
 *
 * The caret stops twice at a boundary, once inside the span and once outside, at one
 * document position. See `createCodeSpanEscapePlugin`.
 */
export function touchedCharacterAtCodeSpan(state: EditorState): TouchedCharacter | null {
  const { schema, selection, storedMarks } = state
  const codeMarkType = schema.marks.inlineCode
  if (!codeMarkType || !(selection instanceof TextSelection) || !selection.empty)
    return null
  const { $from } = selection
  const { nodeBefore, nodeAfter } = $from
  const isCodeBefore = !!nodeBefore && !!codeMarkType.isInSet(nodeBefore.marks)
  const isCodeAfter = !!nodeAfter && !!codeMarkType.isInSet(nodeAfter.marks)
  if (!nodeBefore || isCodeBefore === isCodeAfter)
    return null
  const isInside = !!codeMarkType.isInSet(storedMarks ?? $from.marks())
  return isInside === isCodeBefore
    ? 'before'
    : 'after'
}

interface CaretBox {
  x: number
  top: number
  bottom: number
}

/** Where the caret touches the character, in viewport coordinates. */
function measureCaret(view: EditorView, touched: TouchedCharacter): CaretBox {
  const { from, $from } = view.state.selection
  if (touched === 'before' || $from.nodeAfter) {
    const { left, top, bottom } = view.coordsAtPos(from, touched === 'before'
      ? -1
      : 1)
    return { x: left, top, bottom }
  }
  // The span ends the line, so no character follows it. Touch its background instead.
  const { left, top, bottom } = view.coordsAtPos(from, -1)
  const { node } = view.domAtPos(from, -1)
  const code = (node instanceof Element
    ? node
    : node.parentElement)?.closest('code')
  const lastLine = code && Array.from(code.getClientRects()).at(-1)
  return { x: lastLine?.right ?? left, top, bottom }
}

/**
 * Draws the caret at the boundary of a code span.
 *
 * The native caret cannot show the side. An engine draws it at one place for both
 * stops of a boundary, wherever the DOM selection is, and the engines differ:
 *
 * - Chromium: on the left boundary outside the background, on the right one inside
 * - WebKit: on the left boundary inside the background, on the right one outside
 *
 * No API reports that place, so this draws the caret at both stops and hides the
 * native one there (see `~/components/chat/markdownEditor/MarkdownEditor.css.ts`).
 *
 * The caret is a sibling of the editable element, not a decoration in it. A decoration
 * changes the DOM beside the native caret, and that can break an IME composition.
 */
class CodeSpanCaretView {
  private readonly container: HTMLElement
  private readonly caret = document.createElement('div')
  private readonly resizeObserver = new ResizeObserver(() => this.draw())
  private isComposing = false

  constructor(private readonly view: EditorView) {
    // Milkdown mounts the view in a container of its own.
    this.container = view.dom.parentElement!
    this.caret.className = 'code-span-caret'
    this.caret.setAttribute('aria-hidden', 'true')
    this.container.append(this.caret)
    // The text also moves without a transaction, as when the composer changes its
    // padding or its width.
    this.resizeObserver.observe(view.dom)
    view.dom.addEventListener('compositionstart', this.onCompositionStart)
    view.dom.addEventListener('compositionend', this.onCompositionEnd)
    this.draw()
  }

  update(): void {
    this.draw()
    // A native caret stays on after each movement, so start the blink again.
    for (const animation of this.caret.getAnimations?.() ?? [])
      animation.currentTime = 0
  }

  destroy(): void {
    this.resizeObserver.disconnect()
    this.view.dom.removeEventListener('compositionstart', this.onCompositionStart)
    this.view.dom.removeEventListener('compositionend', this.onCompositionEnd)
    this.container.removeAttribute('data-code-span-caret')
    this.caret.remove()
  }

  // An input method draws in the text that it composes, so it gets the native caret.
  private readonly onCompositionStart = (): void => {
    this.isComposing = true
    this.draw()
  }

  private readonly onCompositionEnd = (): void => {
    this.isComposing = false
    this.draw()
  }

  private draw(): void {
    const touched = this.view.editable && !this.isComposing
      ? touchedCharacterAtCodeSpan(this.view.state)
      : null
    this.container.toggleAttribute('data-code-span-caret', touched !== null)
    if (!touched)
      return
    const { x, top, bottom } = measureCaret(this.view, touched)
    const origin = this.container.getBoundingClientRect()
    Object.assign(this.caret.style, {
      left: `${x - origin.left}px`,
      top: `${top - origin.top}px`,
      height: `${bottom - top}px`,
    })
  }
}

/** Show on which side of the boundary of a code span the caret is. */
export function createCodeSpanCaretPlugin() {
  return $prose(() => new Plugin({
    key: new PluginKey('code-span-caret'),
    view: view => new CodeSpanCaretView(view),
  }))
}
