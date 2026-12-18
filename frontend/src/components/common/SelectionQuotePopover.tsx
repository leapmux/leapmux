import type { JSX } from 'solid-js'
import type { SelectionAction } from './SelectionActions'
import type { SelectionDestination } from './selectionDestination'
import type { ArtifactQuoteContext } from '~/lib/quoteUtils'
import { createEffect, createSignal, onCleanup, onMount, Show, untrack } from 'solid-js'
import { clamp } from '~/lib/clamp'
import { copyTextToClipboard } from '~/lib/clipboard'
import {
  escapeMarkdownProse,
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
import { onElementSelection } from './selectionIntent'
import * as styles from './SelectionQuotePopover.css'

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
  startLine: number
  endLine: number
  /** Lazily produces the selected line text when Copy/Quote is invoked. */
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

export function SelectionQuotePopover(props: SelectionQuotePopoverProps): JSX.Element {
  let wrapperRef!: HTMLDivElement
  let popoverRef: HTMLDivElement | undefined
  const [elementSelection, setElementSelection] = createSignal<{
    source: HTMLElement
    trigger: HTMLElement
    excerpt: string
    quoteContext: QuoteContext
  }>()
  const [activeSource, setActiveSource] = createSignal<PopoverSource>(null)
  const [visible, setVisible] = createSignal(false)
  const [position, setPosition] = createSignal({ top: 0, left: 0 })
  let selectionActive = false
  let selectionFrame: number | undefined
  let clampFrame: number | undefined

  let selectionRevision = 0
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
    const resolved = resolveSelectionInContainer(selection, wrapperRef)
    if (!resolvedSelectionHasText(selection, resolved)) {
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
    lastRect: Pick<DOMRect, 'top' | 'bottom' | 'right'>,
    popover?: HTMLDivElement,
  ): { top: number, left: number } => {
    const viewport = readViewportRect()
    // Use the same placement before measurement. A touch can synthesize a
    // click on the toolbar between the selection and the next frame.
    const rect = popover?.getBoundingClientRect() ?? { width: 0, height: 30 }
    const left = clamp(lastRect.right, viewport.left, Math.max(viewport.left, viewport.right - rect.width))
    let top = lastRect.top - rect.height - 4
    if (window.matchMedia?.('(pointer: coarse)').matches || top < viewport.top)
      top = lastRect.bottom + 4
    top = clamp(top, viewport.top, Math.max(viewport.top, viewport.bottom - rect.height))
    return { top, left }
  }

  const showAt = (rect: DOMRect) => {
    selectionRevision++
    previousFocus = undefined
    toolbarSelection = null
    setPosition(computeClampedPosition(rect))
    setVisible(true)
    clampFrame = requestAnimationFrame(() => {
      clampFrame = undefined
      if (popoverRef)
        setPosition(computeClampedPosition(rect, popoverRef))
    })
  }

  /**
   * Wait for mouseup to finish a drag selection and for the browser to lay out
   * a touch selection before asking for its client rectangles.
   */
  const scheduleShowForSelection = () => {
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
      const rect = clientRectsFromRanges(active.resolved.ranges).at(-1)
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
      showAt(rect)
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
    showAt(rect)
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

  // Keep the toolbar anchored when the visual viewport scrolls or resizes.
  createEffect(() => {
    if (!visible())
      return
    const unsubscribe = subscribeVisualViewport(() => {
      if (activeSource() === 'lines') {
        const rect = props.selectedLineExcerpt?.anchorRect() ?? null
        if (!rect) {
          hidePopover()
          return
        }
        if (popoverRef)
          setPosition(computeClampedPosition(rect, popoverRef))
        return
      }
      const element = elementSelection()
      const active = element
        ? null
        : resolveActiveSelection()
      const rect = element?.quoteContext.isCurrent()
        ? element.source.getBoundingClientRect()
        : active && clientRectsFromRanges(active.resolved.ranges).at(-1)
      if (!rect) {
        hidePopover()
        return
      }
      if (popoverRef)
        setPosition(computeClampedPosition(rect, popoverRef))
    })
    onCleanup(unsubscribe)
  })

  const handleAction = (action: SelectionAction, event: MouseEvent) => {
    event.preventDefault()
    event.stopPropagation()
    if (activeSource() === 'lines') {
      const lineExcerpt = props.selectedLineExcerpt
      if (!lineExcerpt) {
        hidePopover()
        return
      }
      const excerpt = [
        {
          markdown: fenceCode(lineExcerpt.getText(), lineExcerpt.language),
          source: {
            filePath: props.sourceFilePath,
            lines: {
              startLine: lineExcerpt.startLine,
              endLine: lineExcerpt.endLine,
            },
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
    const destination = action === 'copy'
      ? undefined
      : props.destination
    const markdown = action === 'quote' && quoteContext !== undefined
      ? formatArtifactQuote(excerpt, quoteContext)
      : formatSelectionExcerpt(excerpt, action === 'quote', props.sourceFilePath, destination?.formatSourcePath)
    const finishAction = (active = currentTextSelection()) => {
      if (text !== null && sameTextSelection(text.identity, active))
        clearSelectionAndHide(text.selection)
      else
        hidePopover()
    }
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
      if (elementSelection() !== undefined)
        scheduleShowForSelection()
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
    if (event.defaultPrevented)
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
      if (event.target instanceof Node && !popoverRef?.contains(event.target))
        scheduleShowForSelection()
    }
    el.addEventListener('mousedown', handleMouseDown)
    el.addEventListener('mouseup', handleMouseUp)
    document.addEventListener('selectionchange', handleSelectionChange)
    document.addEventListener('keydown', handleKeyDown, true)
    // The gesture belongs here rather than at each prose surface, because this
    // wrapper IS the prose: the chat transcript and both file views mount it
    // around the text they let a reader select, and it already answers "is the
    // selection inside this subtree" for the rest of the component.
    const detachTapSelect = attachTapSelect(el, { onSelect: scheduleShowForSelection })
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
      showAt(source.getBoundingClientRect())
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
          class={styles.popover}
          style={{ top: `${position().top}px`, left: `${position().left}px` }}
          data-testid="quote-selection-popover"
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
          />
        </div>
      </Show>
    </div>
  )
}
