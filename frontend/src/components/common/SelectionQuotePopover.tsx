import type { JSX } from 'solid-js'
import type { SelectionAction } from './SelectionActions'
import type { SelectionCommentTarget } from './selectionComment'
import type { SelectionDestination } from './selectionDestination'
import type { ToolbarAnchor, ToolbarBox } from './selectionToolbarPlacement'
import type { LineRange } from '~/lib/linkFragments'
import type { ArtifactQuoteContext } from '~/lib/quoteUtils'
import { createEffect, createSignal, onCleanup, onMount, Show, untrack, useContext } from 'solid-js'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { copyTextToClipboard } from '~/lib/clipboard'
import {
  escapeMarkdownProse,
  extractMarkdownSourceLines,
  extractQuoteContextFromRanges,
  extractSelectionExcerpt,
  fenceCode,
  formatArtifactQuote,
  formatSelectionExcerpt,
} from '~/lib/quoteUtils'
import {
  clientRectsFromRanges,
  composedContains,
  resolvedSelectionHasText,
  resolveSelectionInContainer,
} from '~/lib/shadowDomSelection'
import { attachTapSelect } from '~/lib/tapSelect'
import { isEscapeBlockedByFocus } from '~/lib/textInputBehavior'
import { readViewportRect, subscribeVisualViewport } from '~/lib/visualViewport'
import { SelectionActions } from './SelectionActions'
import { SelectionCommentContext } from './selectionComment'
import { onElementSelection } from './selectionIntent'
import * as styles from './SelectionQuotePopover.css'
import { boxesIntersect, placeSelectionToolbar, visibleBand } from './selectionToolbarPlacement'
import { showWarnToast } from './Toast'

type QuoteContext = ArtifactQuoteContext & { isCurrent: () => boolean }

function textSelectionIdentity(selection: Selection, ranges: readonly Range[]) {
  // Selection and Range are live objects. Store their endpoints by value.
  return [
    selection,
    selection.anchorNode,
    selection.anchorOffset,
    selection.focusNode,
    selection.focusOffset,
    ...ranges.flatMap(range => [
      range.startContainer,
      range.startOffset,
      range.endContainer,
      range.endOffset,
    ]),
  ]
}

function sameTextSelection(a: ReturnType<typeof textSelectionIdentity> | undefined, b: ReturnType<typeof textSelectionIdentity> | undefined): boolean {
  return a === b || (a !== undefined && b !== undefined && a.length === b.length && a.every((value, index) => value === b[index]))
}

export interface SelectedLineExcerpt {
  /**
   * The lines that the quote names, or undefined when it names none, as for a diff block that spans
   * both versions of a file.
   */
  lines: LineRange | undefined
  /** Whether `lines` count the lines of the old version of a diff. */
  beforeChange?: boolean | undefined
  /** True when originating from a diff view (including mixed OLD+NEW hunks). */
  isDiff?: boolean | undefined
  /** True when a diff selection spans both deletions and additions. */
  patch?: boolean | undefined
  oldLines?: LineRange | undefined
  newLines?: LineRange | undefined
  /** Lazily produces the selected line text when Copy/Quote/Comment is invoked. */
  getText: () => string
  language: string
  anchorRect: () => DOMRect | null
  /** True when a capture-phase `mousedown` path inside the wrapper should keep the line selection alive (e.g. gutter Shift+clicks). */
  preserveOnMouseDown?: ((path: readonly EventTarget[]) => boolean) | undefined
  onClear?: (() => void) | undefined
}

interface SelectionQuotePopoverProps {
  class?: string
  active?: boolean | undefined
  destination?: SelectionDestination | undefined
  sourceFilePath?: string | undefined
  resolveQuoteContext?: (ranges: readonly Range[]) => QuoteContext | undefined
  /** Manual gutter line-range excerpt; keeps `textSelectionActive` false so Pierre never freezes. */
  selectedLineExcerpt?: SelectedLineExcerpt | undefined
  /**
   * Reports whether the document selection is currently inside this wrapper.
   * Chat uses this to freeze syntax-highlight DOM swaps while the browser owns
   * a live text selection; replacing selected text nodes clears the selection.
   */
  onSelectionActiveChange?: (active: boolean) => void
  children: JSX.Element
}

type PopoverSource = 'text' | 'element' | 'lines' | null

/**
 * What the visible toolbar acts on, read again at each placement.
 *
 * - `anchor`: the point the toolbar belongs to.
 * - `rects`: what the toolbar must not cover on a touch screen, and what must be in view for it to show.
 * - `clipFrom`: the element whose clipping ancestors decide what is in view.
 */
interface ToolbarTarget {
  anchor: ToolbarAnchor
  rects: readonly ToolbarBox[]
  clipFrom: Element
  /** Whether `rects` are a text selection of the browser, which gets the platform's own menu on touch. */
  nativeSelection: boolean
}

/** What a placement of the toolbar reads from its target. */
type ToolbarPlacementTarget = Pick<ToolbarTarget, 'anchor' | 'rects' | 'nativeSelection'>

const INLINE_COMMENT_OVERLAY_ATTR = 'data-inline-comment-overlay'

function nodeInInlineOverlay(node: Node | null | undefined): boolean {
  for (let current: Node | null | undefined = node; current;) {
    if (current instanceof Element && current.hasAttribute(INLINE_COMMENT_OVERLAY_ATTR))
      return true
    const parent: Node | null = current.parentNode
    if (parent) {
      current = parent
    }
    else if (current instanceof ShadowRoot) {
      current = current.host
    }
    else {
      break
    }
  }
  return false
}

function eventInInlineOverlay(event: Event): boolean {
  if (typeof event.composedPath === 'function') {
    for (const item of event.composedPath()) {
      if (item instanceof Element && item.hasAttribute(INLINE_COMMENT_OVERLAY_ATTR))
        return true
    }
    return false
  }
  return event.target instanceof Node && nodeInInlineOverlay(event.target)
}

function findChatRowContext(ranges: readonly Range[], boundary: Element): { messageSeq: number, messageId: string, rowEl: Element } | { pending: true } | undefined {
  const first = ranges[0]
  if (!first)
    return undefined
  let current: Element | null = elementOf(first.startContainer)
  while (current && current !== boundary) {
    if (current.hasAttribute('data-seq')) {
      const seq = Number.parseInt(current.getAttribute('data-seq') ?? '', 10)
      if (Number.isSafeInteger(seq) && seq >= 1) {
        return {
          messageSeq: seq,
          messageId: current.getAttribute('data-message-id') ?? '',
          rowEl: current,
        }
      }
      if (current.hasAttribute('data-chat-row-id'))
        return { pending: true }
    }
    else if (current.hasAttribute('data-chat-row-id')) {
      return { pending: true }
    }
    if (current.parentElement) {
      current = current.parentElement
    }
    else {
      const root = current.getRootNode()
      current = root instanceof ShadowRoot ? root.host : null
    }
  }
  return undefined
}

/** The element that holds `node`, or `node` itself when it is an element. */
function elementOf(node: Node): Element | null {
  return node instanceof Element
    ? node
    : node.parentElement
}

/** Half the height of the band around the pointer that anchors the toolbar after a mouse drag. */
const POINTER_ANCHOR_HALF_HEIGHT = 10

/**
 * The distance, in CSS pixels, that the pointer must move between mousedown and mouseup for the
 * selection to count as a drag. A click, a double click, or a tap moves less.
 */
const DRAG_DISTANCE_PX = 4

/**
 * Where the toolbar of a text selection points: the end of the selection's last rectangle, or the
 * point where a mouse drag ended. The last rectangle of a drag over whole lines is the full-width box
 * of the last line, whose right end can be far from the pointer, so a drag anchors at the pointer.
 * `lastRect` is the last rectangle when the toolbar opened, so the pointer can follow the selection.
 */
interface TextAnchor {
  lastRect: Pick<DOMRect, 'left' | 'top'>
  pointer: { x: number, y: number } | undefined
}

function textToolbarAnchor(anchor: TextAnchor, lastRect: DOMRect): ToolbarAnchor {
  if (!anchor.pointer)
    return lastRect
  const x = anchor.pointer.x + lastRect.left - anchor.lastRect.left
  const y = anchor.pointer.y + lastRect.top - anchor.lastRect.top
  return { top: y - POINTER_ANCHOR_HALF_HEIGHT, bottom: y + POINTER_ANCHOR_HALF_HEIGHT, right: x }
}

export function SelectionQuotePopover(props: SelectionQuotePopoverProps): JSX.Element {
  let wrapperRef!: HTMLDivElement
  let popoverRef: HTMLDivElement | undefined
  const commentContext = useContext(SelectionCommentContext)
  const [elementSelection, setElementSelection] = createSignal<{
    source: HTMLElement
    trigger: HTMLElement
    excerpt: string
    quoteContext: QuoteContext
  }>()
  const [activeSource, setActiveSource] = createSignal<PopoverSource>(null)
  const [visible, setVisible] = createSignal(false)
  /**
   * Whether what the toolbar acts on is in view. The toolbar hides while it is not, and keeps the
   * selection, so it shows again when a scroll brings the selection back.
   */
  const [inView, setInView] = createSignal(true)
  const [position, setPosition] = createSignal({ top: 0, left: 0 })
  let selectionActive = false
  let selectionFrame: number | undefined
  let clampFrame: number | undefined
  let repositionFrame: number | undefined

  let selectionRevision = 0
  let textAnchor: TextAnchor | undefined
  let mouseDownPoint: { x: number, y: number } | undefined
  let observedTextSelection: ReturnType<typeof textSelectionIdentity> | undefined
  let toolbarSelection: ReturnType<typeof readSelectionPayload> = null
  let previousFocus: HTMLElement | undefined
  const hidePopover = () => {
    selectionRevision++
    toolbarSelection = null
    observedTextSelection = undefined
    previousFocus = undefined
    setElementSelection(undefined)
    setActiveSource(null)
    setVisible(false)
  }

  const dismissLineSelection = () => {
    const onClear = props.selectedLineExcerpt?.onClear
    hidePopover()
    onClear?.()
  }

  const cancelScheduledFrames = () => {
    if (selectionFrame !== undefined) {
      cancelAnimationFrame(selectionFrame)
      selectionFrame = undefined
    }
    if (clampFrame !== undefined) {
      cancelAnimationFrame(clampFrame)
      clampFrame = undefined
    }
    if (repositionFrame !== undefined) {
      cancelAnimationFrame(repositionFrame)
      repositionFrame = undefined
    }
  }

  const setSelectionActive = (active: boolean) => {
    if (selectionActive === active)
      return
    selectionActive = active
    props.onSelectionActiveChange?.(active)
  }

  createEffect(() => {
    if (props.active === false) {
      cancelScheduledFrames()
      hidePopover()
      setSelectionActive(false)
    }
  })

  // The wrapper is the selection boundary, including its open Shadow DOM.
  const resolveActiveSelection = () => {
    const selection = window.getSelection()
    if (props.active === false || !selection || !wrapperRef) {
      setSelectionActive(false)
      return null
    }
    if (nodeInInlineOverlay(selection.anchorNode) || nodeInInlineOverlay(selection.focusNode)) {
      setSelectionActive(false)
      return null
    }
    const resolved = resolveSelectionInContainer(selection, wrapperRef)
    if (!resolvedSelectionHasText(selection, resolved) || resolved.ranges.some(r => nodeInInlineOverlay(r.startContainer) || nodeInInlineOverlay(r.endContainer))) {
      setSelectionActive(false)
      return null
    }
    setSelectionActive(true)
    return { selection, resolved }
  }

  const readSelectionPayload = () => {
    const active = resolveActiveSelection()
    if (active === null)
      return null
    const { selection, resolved } = active
    const excerpt = extractSelectionExcerpt(selection, wrapperRef, resolved.ranges)
    if (excerpt.length === 0)
      return null
    return {
      selection,
      ranges: resolved.ranges,
      identity: textSelectionIdentity(selection, resolved.ranges),
      excerpt,
      quoteContext: props.resolveQuoteContext?.(resolved.ranges),
    }
  }

  const currentTextSelection = () => {
    const active = resolveActiveSelection()
    return active === null
      ? undefined
      : textSelectionIdentity(active.selection, active.resolved.ranges)
  }

  const clearSelectionAndHide = (selection: Selection) => {
    selection.removeAllRanges()
    setSelectionActive(false)
    hidePopover()
  }

  const handleMouseDown = (e: MouseEvent) => {
    if (eventInInlineOverlay(e)) {
      mouseDownPoint = undefined
      if (untrack(activeSource) !== 'lines')
        hidePopover()
      return
    }
    mouseDownPoint = { x: e.clientX, y: e.clientY }
    // Capture-phase document listener owns dismissal in `'lines'` mode so
    // Shadow DOM gutter Shift+clicks survive between pointerdown and pointerup.
    if (untrack(activeSource) === 'lines')
      return
    // Keep the popover open while pressing one of its buttons,
    // and prevent the browser from clearing the text selection before click fires.
    if (popoverRef?.contains(e.target as Node)) {
      e.preventDefault()
      return
    }
    hidePopover()
  }

  const computeClampedPosition = (
    target: ToolbarPlacementTarget,
    popover?: HTMLDivElement,
  ): { top: number, left: number } => {
    // Use the same placement before measurement. A touch can synthesize a
    // click on the toolbar between the selection and the next frame.
    const size = popover?.getBoundingClientRect() ?? { width: 0, height: 30 }
    return placeSelectionToolbar({
      anchor: target.anchor,
      targetRects: target.rects,
      nativeSelection: target.nativeSelection,
      size: { width: size.width, height: size.height },
      viewport: readViewportRect(),
      coarse: window.matchMedia?.('(pointer: coarse)').matches ?? false,
    })
  }

  const showAt = (target: ToolbarPlacementTarget) => {
    selectionRevision++
    previousFocus = undefined
    toolbarSelection = null
    setInView(true)
    setPosition(computeClampedPosition(target))
    setVisible(true)
    clampFrame = requestAnimationFrame(() => {
      clampFrame = undefined
      if (popoverRef)
        setPosition(computeClampedPosition(target, popoverRef))
    })
  }

  /** What the toolbar acts on now. Null when it is gone, which dismisses the toolbar. */
  const toolbarTarget = (): ToolbarTarget | null => {
    if (activeSource() === 'lines') {
      const rect = props.selectedLineExcerpt?.anchorRect() ?? null
      return rect && {
        anchor: rect,
        rects: [rect],
        clipFrom: wrapperRef,
        nativeSelection: false,
      }
    }
    const element = elementSelection()
    if (element) {
      if (!element.quoteContext.isCurrent())
        return null
      const rect = element.source.getBoundingClientRect()
      return {
        anchor: rect,
        rects: [rect],
        clipFrom: element.source,
        nativeSelection: false,
      }
    }
    const active = resolveActiveSelection()
    if (!active)
      return null
    const rects = clientRectsFromRanges(active.resolved.ranges)
    const lastRect = rects.at(-1)
    const firstRange = active.resolved.ranges[0]
    if (!lastRect || !firstRange)
      return null
    return {
      anchor: textAnchor
        ? textToolbarAnchor(textAnchor, lastRect)
        : lastRect,
      rects,
      clipFrom: elementOf(firstRange.commonAncestorContainer) ?? wrapperRef,
      nativeSelection: true,
    }
  }

  /**
   * Place the visible toolbar again: after a scroll, a viewport change, or a change of the selection.
   * The toolbar hides while what it acts on is out of view (see `inView`).
   */
  const repositionToolbar = () => {
    const target = toolbarTarget()
    if (!target) {
      hidePopover()
      return
    }
    const band = visibleBand(target.clipFrom, readViewportRect())
    const shown = target.rects.some(rect => boxesIntersect(rect, band))
    setInView(shown)
    if (shown && popoverRef)
      setPosition(computeClampedPosition(target, popoverRef))
  }

  /** Place the toolbar again in the next frame, once for any number of calls before it. */
  const scheduleReposition = () => {
    if (repositionFrame !== undefined)
      cancelAnimationFrame(repositionFrame)
    repositionFrame = requestAnimationFrame(() => {
      repositionFrame = undefined
      if (untrack(visible))
        repositionToolbar()
    })
  }

  /**
   * Wait for mouseup to finish a drag selection and for the browser to lay out
   * a touch selection before asking for its client rectangles. A mouse drag
   * gives the point where it ended (see TextAnchor).
   */
  const scheduleShowForSelection = (pointer?: { x: number, y: number }) => {
    if (selectionFrame !== undefined) {
      cancelAnimationFrame(selectionFrame)
      selectionFrame = undefined
    }
    // Preserve `showAt`'s `clampFrame` while `'lines'` owns the popover so a
    // trailing `mouseup` after Pierre's `pointerup` cannot leave it unclamped.
    if (untrack(activeSource) !== 'lines' && clampFrame !== undefined) {
      cancelAnimationFrame(clampFrame)
      clampFrame = undefined
    }
    selectionFrame = requestAnimationFrame(() => {
      selectionFrame = undefined
      const active = resolveActiveSelection()
      if (!active)
        return
      const rects = clientRectsFromRanges(active.resolved.ranges)
      const rect = rects.at(-1)
      if (!rect) {
        setSelectionActive(false)
        return
      }
      if (clampFrame !== undefined) {
        cancelAnimationFrame(clampFrame)
        clampFrame = undefined
      }
      if (untrack(activeSource) === 'lines')
        props.selectedLineExcerpt?.onClear?.()
      setElementSelection(undefined)
      setActiveSource('text')
      observedTextSelection = textSelectionIdentity(active.selection, active.resolved.ranges)
      textAnchor = { lastRect: rect, pointer }
      showAt({
        anchor: textToolbarAnchor(textAnchor, rect),
        rects,
        nativeSelection: true,
      })
    })
  }

  // Show/hide popover for manual gutter line selection without touching `textSelectionActive`.
  createEffect(() => {
    const excerpt = props.selectedLineExcerpt
    if (props.active === false)
      return
    if (excerpt === undefined) {
      if (untrack(activeSource) === 'lines')
        hidePopover()
      return
    }
    const sel = window.getSelection()
    if (sel && sel.rangeCount > 0 && wrapperRef) {
      const resolved = resolveSelectionInContainer(sel, wrapperRef)
      if (resolved.ranges.length > 0 || (sel.anchorNode !== null && composedContains(wrapperRef, sel.anchorNode)))
        sel.removeAllRanges()
    }
    setSelectionActive(false)
    const rect = excerpt.anchorRect()
    if (!rect) {
      hidePopover()
      return
    }
    cancelScheduledFrames()
    setElementSelection(undefined)
    setActiveSource('lines')
    showAt({
      anchor: rect,
      rects: [rect],
      nativeSelection: false,
    })
  })

  // Single capture-phase dismissal listener while `'lines'` owns the popover.
  // Inspects `composedPath()` so Shift+clicks on Shadow DOM `[data-column-number]`
  // inside this `wrapperRef` survive, while clicks outside or on other tiles dismiss.
  createEffect(() => {
    if (!visible() || activeSource() !== 'lines')
      return
    const handleDocumentMouseDown = (event: MouseEvent) => {
      let path: EventTarget[]
      if (typeof event.composedPath === 'function')
        path = event.composedPath()
      else if (event.target)
        path = [event.target]
      else
        path = []
      if (popoverRef && path.includes(popoverRef))
        return
      if (wrapperRef && path.includes(wrapperRef) && props.selectedLineExcerpt?.preserveOnMouseDown?.(path))
        return
      dismissLineSelection()
    }
    document.addEventListener('mousedown', handleDocumentMouseDown, true)
    onCleanup(() => document.removeEventListener('mousedown', handleDocumentMouseDown, true))
  })

  // Show the new toolbar in the top layer. It has no box before that, so the frame of `showAt`
  // measures it afterwards. The popover is `manual`, because this component decides when the toolbar
  // goes away: an `auto` popover closes on each press outside it, also on the press that extends the
  // selection, and it closes an open menu.
  createEffect(() => {
    if (visible() && popoverRef?.isConnected)
      popoverRef.showPopover()
  })

  // Keep the toolbar with what it acts on when the visual viewport changes, or when the page or any
  // element scrolls: the transcript scrolls inside an element, and the toolbar is fixed.
  createEffect(() => {
    if (!visible())
      return
    const unsubscribe = subscribeVisualViewport(repositionToolbar)
    document.addEventListener('scroll', scheduleReposition, { capture: true, passive: true })
    onCleanup(() => {
      unsubscribe()
      document.removeEventListener('scroll', scheduleReposition, true)
    })
  })

  const handleAction = (action: SelectionAction | 'comment', event: MouseEvent) => {
    event.preventDefault()
    event.stopPropagation()
    if (activeSource() === 'lines') {
      const lineExcerpt = props.selectedLineExcerpt
      if (!lineExcerpt) {
        hidePopover()
        return
      }
      if (action === 'comment') {
        const quotedHunk = lineExcerpt.getText()
        let commentTarget: SelectionCommentTarget | undefined
        if (lineExcerpt.isDiff || lineExcerpt.patch || lineExcerpt.beforeChange || lineExcerpt.oldLines) {
          const side = lineExcerpt.patch
            ? ReviewCommentSide.BOTH
            : lineExcerpt.beforeChange
              ? ReviewCommentSide.OLD
              : ReviewCommentSide.NEW
          commentTarget = {
            kind: 'file_diff',
            side,
            oldLines: lineExcerpt.oldLines ?? (side === ReviewCommentSide.OLD ? lineExcerpt.lines : undefined),
            newLines: lineExcerpt.newLines ?? (side === ReviewCommentSide.NEW ? lineExcerpt.lines : undefined),
            quotedHunk,
          }
        }
        else if (lineExcerpt.lines) {
          commentTarget = {
            kind: 'file_lines',
            lines: lineExcerpt.lines,
            quotedHunk,
          }
        }
        if (!commentTarget) {
          showWarnToast('Select lines to comment on them.')
          return
        }
        if (commentContext?.()?.start(commentTarget))
          dismissLineSelection()
        return
      }
      const excerpt = [
        {
          markdown: fenceCode(lineExcerpt.getText(), lineExcerpt.language),
          source: {
            filePath: props.sourceFilePath,
            lines: lineExcerpt.lines,
            beforeChange: lineExcerpt.beforeChange,
          },
        },
      ]
      const destination = action === 'copy'
        ? undefined
        : props.destination
      const markdown = formatSelectionExcerpt(
        excerpt,
        action === 'quote',
        props.sourceFilePath,
        destination?.formatSourcePath,
      )
      if (action === 'copy') {
        const revision = selectionRevision
        const restoreFocus = popoverRef?.contains(document.activeElement)
          ? previousFocus
          : undefined
        void copyTextToClipboard(markdown).then((copied) => {
          if (!copied || revision !== selectionRevision || !visible())
            return
          dismissLineSelection()
          restoreFocus?.focus()
        })
        return
      }
      if (destination?.insert(markdown))
        dismissLineSelection()
      return
    }
    const element = elementSelection()
    // Keyboard focus can collapse the source range. Use the captured range
    // only while the toolbar owns focus and there is no new text selection.
    const browserSelection = window.getSelection()
    const cached = toolbarSelection
    const canUseCached = cached !== null && cached.identity.every(value => !(value instanceof Node) || (value.isConnected && composedContains(wrapperRef, value)))
    const text = element
      ? null
      : readSelectionPayload() ?? (popoverRef?.contains(document.activeElement) && browserSelection?.isCollapsed && canUseCached
        ? cached
        : null)
    const quoteContext = element?.quoteContext ?? text?.quoteContext
    const excerpt = element
      ? [
          {
            markdown: escapeMarkdownProse(element.excerpt),
          },
        ]
      : text?.excerpt
    if (excerpt === undefined || (quoteContext !== undefined && !quoteContext.isCurrent())) {
      hidePopover()
      return
    }
    const finishAction = (active = currentTextSelection()) => {
      if (text !== null && sameTextSelection(text.identity, active))
        clearSelectionAndHide(text.selection)
      else
        hidePopover()
    }
    if (action === 'comment') {
      const commentHandler = commentContext?.()
      if (!commentHandler)
        return
      let commentTarget: SelectionCommentTarget | undefined
      if (element && quoteContext?.artifactId && quoteContext?.revisionId) {
        commentTarget = {
          kind: 'artifact',
          artifactId: quoteContext.artifactId,
          artifactRevisionId: quoteContext.revisionId,
          artifactOrdinal: Number.parseInt(quoteContext.revision, 10) || 1,
          artifactTitle: quoteContext.title,
          elementId: quoteContext.elementId,
          elementLabel: quoteContext.element,
          quoteExact: element.excerpt,
          quotePrefix: '',
          quoteSuffix: '',
          quotedHunk: element.excerpt,
        }
      }
      else if (text !== null) {
        const ranges = text.ranges
        if (quoteContext?.artifactId && quoteContext?.revisionId) {
          const startNode = ranges[0]?.startContainer
          const startEl = startNode instanceof Element ? startNode : startNode?.parentElement
          const artifactContainer = startEl?.closest('[data-artifact-revision]') ?? wrapperRef
          const snippet = extractQuoteContextFromRanges(ranges, artifactContainer)
          const quotedHunk = snippet.exact || text.excerpt.map(p => p.markdown).join('\n\n')
          commentTarget = {
            kind: 'artifact',
            artifactId: quoteContext.artifactId,
            artifactRevisionId: quoteContext.revisionId,
            artifactOrdinal: Number.parseInt(quoteContext.revision, 10) || 1,
            artifactTitle: quoteContext.title,
            elementId: quoteContext.elementId,
            elementLabel: quoteContext.element,
            quoteExact: snippet.exact || quotedHunk,
            quotePrefix: snippet.prefix,
            quoteSuffix: snippet.suffix,
            quotedHunk,
          }
        }
        else {
          const chatCtx = findChatRowContext(ranges, wrapperRef)
          if (chatCtx && 'messageSeq' in chatCtx) {
            const snippet = extractQuoteContextFromRanges(ranges, chatCtx.rowEl)
            const quotedHunk = snippet.exact || text.excerpt.map(p => p.markdown).join('\n\n')
            commentTarget = {
              kind: 'chat_message',
              messageSeq: chatCtx.messageSeq,
              messageId: chatCtx.messageId,
              quoteExact: snippet.exact || quotedHunk,
              quotePrefix: snippet.prefix,
              quoteSuffix: snippet.suffix,
              quotedHunk,
            }
          }
          else if (chatCtx) {
            showWarnToast('Wait for this message to finish before commenting on it.')
            return
          }
          else if (text.excerpt.some(part => part.source?.isDiff) && text.excerpt.length > 1) {
            showWarnToast('Select lines within a single diff hunk to comment.')
            return
          }
          else if (text.excerpt.length === 1 && text.excerpt[0]?.source && (text.excerpt[0].source.isDiff || text.excerpt[0].source.lines)) {
            const src = text.excerpt[0].source
            const quotedHunk = src.rawText ?? text.excerpt[0].markdown
            if (src.isDiff || src.patch || src.oldLines || src.beforeChange) {
              const side = src.patch
                ? ReviewCommentSide.BOTH
                : src.beforeChange
                  ? ReviewCommentSide.OLD
                  : ReviewCommentSide.NEW
              commentTarget = {
                kind: 'file_diff',
                side,
                oldLines: src.oldLines ?? (side === ReviewCommentSide.OLD ? src.lines : undefined),
                newLines: src.newLines ?? (side === ReviewCommentSide.NEW ? src.lines : undefined),
                quotedHunk,
              }
            }
            else if (src.lines) {
              commentTarget = {
                kind: 'file_lines',
                lines: src.lines,
                quotedHunk,
              }
            }
            else {
              showWarnToast('Select lines to comment on them.')
              return
            }
          }
          else {
            const snippet = extractQuoteContextFromRanges(ranges, wrapperRef)
            const mdLines = extractMarkdownSourceLines(ranges)
            const quotedHunk = snippet.exact || text.excerpt.map(p => p.markdown).join('\n\n')
            if (quotedHunk) {
              commentTarget = {
                kind: 'file_quote',
                quoteExact: snippet.exact || quotedHunk,
                quotePrefix: snippet.prefix,
                quoteSuffix: snippet.suffix,
                lines: mdLines,
                quotedHunk,
              }
            }
          }
        }
      }
      if (commentTarget && commentHandler.start(commentTarget))
        finishAction()
      return
    }
    const destination = action === 'copy'
      ? undefined
      : props.destination
    const markdown = action === 'quote' && quoteContext !== undefined
      ? formatArtifactQuote(excerpt, quoteContext)
      : formatSelectionExcerpt(excerpt, action === 'quote', props.sourceFilePath, destination?.formatSourcePath)
    if (action === 'copy') {
      const revision = selectionRevision
      void copyTextToClipboard(markdown).then((copied) => {
        if (!copied || revision !== selectionRevision || !visible() || (quoteContext !== undefined && !quoteContext.isCurrent()))
          return
        const active = currentTextSelection()
        if (window.getSelection()?.isCollapsed === false && (active === undefined || !sameTextSelection(text?.identity, active)))
          return
        const restoreFocus = popoverRef?.contains(document.activeElement)
          ? previousFocus
          : undefined
        finishAction(active)
        restoreFocus?.focus()
      })
      return
    }
    if (destination?.insert(markdown))
      finishAction()
  }

  const handleSelectionChange = () => {
    const current = currentTextSelection()
    if (!visible())
      return
    if (current !== undefined && !sameTextSelection(observedTextSelection, current)) {
      selectionRevision++
      observedTextSelection = current
      toolbarSelection = null
      if (elementSelection() !== undefined) {
        scheduleShowForSelection()
      }
      else if (activeSource() === 'text') {
        // An end of the selection moved, by a handle or by Shift, so the point where a mouse drag
        // ended no longer marks it. The toolbar follows the end of the selection from here.
        textAnchor = undefined
        scheduleReposition()
      }
    }
    if (current === undefined && window.getSelection()?.isCollapsed === false) {
      selectionRevision++
      toolbarSelection = null
    }
    if (current === undefined && activeSource() === 'lines' && props.selectedLineExcerpt !== undefined)
      return
    if (current === undefined && elementSelection() === undefined && !popoverRef?.contains(document.activeElement))
      hidePopover()
  }

  const handleKeyDown = (event: KeyboardEvent) => {
    if (event.defaultPrevented || eventInInlineOverlay(event))
      return
    const target = event.target
    if (event.shiftKey && (event.key.startsWith('Arrow') || event.key === 'Home' || event.key === 'End')) {
      if (target instanceof Node && !popoverRef?.contains(target)) {
        // The scroll container can retain focus while the caret is inside this wrapper.
        const anchor = window.getSelection()?.anchorNode ?? null
        if (composedContains(wrapperRef, target)
          || (composedContains(target, wrapperRef) && composedContains(wrapperRef, anchor))) {
          scheduleShowForSelection()
        }
      }
      return
    }
    if (!visible() || !popoverRef)
      return
    if (event.key === 'Escape') {
      const popoverHasFocus = popoverRef.contains(document.activeElement)
      if (activeSource() === 'lines' && !popoverHasFocus && isEscapeBlockedByFocus(event))
        return
      const restoreFocus = popoverHasFocus
        ? previousFocus
        : undefined
      if (popoverHasFocus) {
        event.preventDefault()
        event.stopPropagation()
      }
      if (activeSource() === 'lines')
        dismissLineSelection()
      else
        hidePopover()
      restoreFocus?.focus()
      return
    }
    const focused = document.activeElement
    const element = elementSelection()
    const isLinesMode = activeSource() === 'lines'
    const fromSource = element === undefined
      ? focused !== null && (composedContains(wrapperRef, focused) || composedContains(focused, wrapperRef))
      : focused === element.trigger
    if (event.key === 'Tab' && !event.shiftKey && previousFocus === undefined && fromSource && !popoverRef.contains(focused)
      && (isLinesMode || (element?.quoteContext.isCurrent() ?? Boolean(resolveActiveSelection())))) {
      const button = popoverRef.querySelector<HTMLButtonElement>('button:not(:disabled)')
      if (!button)
        return
      toolbarSelection = !isLinesMode && element === undefined
        ? readSelectionPayload()
        : null
      event.preventDefault()
      previousFocus = focused instanceof HTMLElement
        ? focused
        : undefined
      button.focus()
    }
  }

  onMount(() => {
    const el = wrapperRef
    const handleMouseUp = (event: MouseEvent) => {
      const down = mouseDownPoint
      mouseDownPoint = undefined
      if (!(event.target instanceof Node) || popoverRef?.contains(event.target) || eventInInlineOverlay(event))
        return
      const dragged = down !== undefined && Math.hypot(event.clientX - down.x, event.clientY - down.y) > DRAG_DISTANCE_PX
      scheduleShowForSelection(dragged
        ? { x: event.clientX, y: event.clientY }
        : undefined)
    }
    el.addEventListener('mousedown', handleMouseDown)
    el.addEventListener('mouseup', handleMouseUp)
    document.addEventListener('selectionchange', handleSelectionChange)
    document.addEventListener('keydown', handleKeyDown, true)
    // The gesture belongs here rather than at each prose surface, because this
    // wrapper IS the prose: the chat transcript and both file views mount it
    // around the text they let a reader select, and it already answers "is the
    // selection inside this subtree" for the rest of the component.
    // A tap selects a word or a block, so its toolbar stays at the end of the selection.
    const detachTapSelect = attachTapSelect(el, {
      onSelect: () => scheduleShowForSelection(),
    })
    const detachElementSelection = onElementSelection(el, ({ source, trigger, excerpt }) => {
      if (props.active === false)
        return
      const range = document.createRange()
      range.selectNodeContents(source)
      const quoteContext = props.resolveQuoteContext?.([range])
      if (quoteContext === undefined)
        return
      cancelScheduledFrames()
      observedTextSelection = currentTextSelection()
      setElementSelection({
        source,
        trigger,
        excerpt,
        quoteContext,
      })
      setActiveSource('element')
      const rect = source.getBoundingClientRect()
      showAt({
        anchor: rect,
        rects: [rect],
        nativeSelection: false,
      })
    })
    onCleanup(() => {
      el.removeEventListener('mousedown', handleMouseDown)
      el.removeEventListener('mouseup', handleMouseUp)
      document.removeEventListener('selectionchange', handleSelectionChange)
      document.removeEventListener('keydown', handleKeyDown, true)
      detachTapSelect()
      detachElementSelection()
      selectionRevision++
      cancelScheduledFrames()
      setSelectionActive(false)
    })
  })

  return (
    <div ref={wrapperRef} class={props.class}>
      {props.children}
      <Show when={visible()}>
        <div
          ref={popoverRef}
          popover="manual"
          class={styles.popover}
          style={{
            top: `${position().top}px`,
            left: `${position().left}px`,
            visibility: inView()
              ? undefined
              : 'hidden',
          }}
          data-testid="quote-selection-popover"
          data-selection-toolbar=""
          // A touch on the toolbar must leave the source text selected.
          data-no-tap-select
          data-selection-skip
        >
          <SelectionActions
            subject={activeSource() === 'lines'
              ? 'Selected lines'
              : elementSelection() === undefined
                ? 'Selected text'
                : 'Selected artifact element'}
            destinationTitle={props.destination?.title}
            testId={action => `${action}-selection-button`}
            onAction={handleAction}
            comment={commentContext?.() && {
              disabledReason: commentContext()?.disabledReason(),
              onStart: event => handleAction('comment', event),
            }}
          />
        </div>
      </Show>
    </div>
  )
}
