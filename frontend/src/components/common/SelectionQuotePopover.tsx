import type { JSX } from 'solid-js'
import type { SelectionAction } from './SelectionActions'
import type { SelectionDestination } from './selectionDestination'
import type { ArtifactQuoteContext } from '~/lib/quoteUtils'
import { createEffect, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { clamp } from '~/lib/clamp'
import { copyTextToClipboard } from '~/lib/clipboard'
import { extractSelectionExcerpt, formatArtifactQuote, formatSelectionExcerpt } from '~/lib/quoteUtils'
import {
  clientRectsFromRanges,
  composedContains,
  resolvedSelectionHasText,
  resolveSelectionInContainer,
} from '~/lib/shadowDomSelection'
import { attachTapSelect } from '~/lib/tapSelect'
import { readViewportRect, subscribeVisualViewport } from '~/lib/visualViewport'
import { SelectionActions } from './SelectionActions'
import * as styles from './SelectionQuotePopover.css'

interface SelectionQuotePopoverProps {
  class?: string
  destination?: SelectionDestination | undefined
  sourceFilePath?: string | undefined
  resolveQuoteContext?: (ranges: readonly Range[]) => (ArtifactQuoteContext & { isCurrent: () => boolean }) | undefined
  /**
   * Reports whether the document selection is currently inside this wrapper.
   * Chat uses this to freeze syntax-highlight DOM swaps while the browser owns
   * a live text selection; replacing selected text nodes clears the selection.
   */
  onSelectionActiveChange?: (active: boolean) => void
  children: JSX.Element
}

export function SelectionQuotePopover(props: SelectionQuotePopoverProps): JSX.Element {
  let wrapperRef!: HTMLDivElement
  let popoverRef: HTMLDivElement | undefined
  const [visible, setVisible] = createSignal(false)
  const [position, setPosition] = createSignal({ top: 0, left: 0 })
  let selectionActive = false
  let selectionFrame: number | undefined
  let clampFrame: number | undefined

  let selectionRevision = 0
  let toolbarSelection: ReturnType<typeof readSelectionPayload> = null
  let previousFocus: HTMLElement | undefined
  const hidePopover = () => {
    selectionRevision++
    toolbarSelection = null
    previousFocus = undefined
    setVisible(false)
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

  // The wrapper is the selection boundary, including its open Shadow DOM.
  const resolveActiveSelection = () => {
    const selection = window.getSelection()
    if (!selection || !wrapperRef) {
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
    const selection = window.getSelection()
    if (!selection || !wrapperRef)
      return null
    const resolved = resolveSelectionInContainer(selection, wrapperRef)
    if (!resolvedSelectionHasText(selection, resolved))
      return null
    const excerpt = extractSelectionExcerpt(selection, wrapperRef, resolved.ranges)
    if (excerpt.length === 0)
      return null
    return {
      selection,
      excerpt,
      quoteContext: props.resolveQuoteContext?.(resolved.ranges),
    }
  }

  const clearSelectionAndHide = (selection: Selection) => {
    selection.removeAllRanges()
    setSelectionActive(false)
    hidePopover()
  }

  const handleMouseDown = (e: MouseEvent) => {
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
    popover: HTMLDivElement,
  ): { top: number, left: number } => {
    const viewport = readViewportRect()
    const rect = popover.getBoundingClientRect()
    const left = clamp(lastRect.right, viewport.left, Math.max(viewport.left, viewport.right - rect.width))
    let top = lastRect.top - rect.height - 4
    if (window.matchMedia?.('(pointer: coarse)').matches || top < viewport.top)
      top = lastRect.bottom + 4
    top = clamp(top, viewport.top, Math.max(viewport.top, viewport.bottom - rect.height))
    return { top, left }
  }

  /**
   * Show the selection actions at the end of whatever is selected now.
   *
   * A mouse arrives through `mouseup`, where the frame's
   * delay is what lets the browser finalize a drag-selection first. A finger
   * arrives through {@link attachTapSelect}, where the selection is already
   * final — it keeps the frame anyway, because the selection was set in the same
   * task and the rects this reads come from a layout that has not run yet.
   */
  const scheduleShowForSelection = () => {
    cancelScheduledFrames()
    selectionFrame = requestAnimationFrame(() => {
      selectionFrame = undefined
      const active = resolveActiveSelection()
      if (!active)
        return

      // Position the popover above the end of the selection
      const rects = clientRectsFromRanges(active.resolved.ranges)
      if (rects.length === 0) {
        setSelectionActive(false)
        return
      }

      const lastRect = rects.at(-1)!

      previousFocus = undefined
      toolbarSelection = null
      // Place at the end of the selection, then clamp so it stays on-screen.
      const left = lastRect.right
      const top = lastRect.top - 34
      setPosition({ top, left })
      setVisible(true)

      // After the popover renders, clamp to the visible viewport rectangle.
      clampFrame = requestAnimationFrame(() => {
        clampFrame = undefined
        if (!popoverRef)
          return
        setPosition(computeClampedPosition(lastRect, popoverRef))
      })
    })
  }

  // Reposition the counter-translated fixed popover whenever the visual
  // viewport resizes, scrolls, or updates `--vvh`/`--vv-shift` while visible.
  createEffect(() => {
    if (!visible())
      return
    const unsubscribe = subscribeVisualViewport(() => {
      const active = resolveActiveSelection()
      if (!active) {
        hidePopover()
        return
      }
      const rects = clientRectsFromRanges(active.resolved.ranges)
      if (rects.length === 0) {
        setSelectionActive(false)
        hidePopover()
        return
      }
      const lastRect = rects.at(-1)!
      if (popoverRef)
        setPosition(computeClampedPosition(lastRect, popoverRef))
      else
        setPosition({ top: lastRect.top - 34, left: lastRect.right })
    })
    onCleanup(unsubscribe)
  })

  const handleAction = (action: SelectionAction, event: MouseEvent) => {
    event.preventDefault()
    event.stopPropagation()
    const payload = readSelectionPayload() ?? toolbarSelection
    if (!payload)
      return
    if (payload.quoteContext !== undefined && !payload.quoteContext.isCurrent()) {
      hidePopover()
      return
    }

    const destination = action === 'copy'
      ? undefined
      : props.destination
    const markdown = action === 'quote' && payload.quoteContext !== undefined
      ? formatArtifactQuote(payload.excerpt, payload.quoteContext)
      : formatSelectionExcerpt(payload.excerpt, action === 'quote', props.sourceFilePath, destination?.formatSourcePath)
    if (action === 'copy') {
      const revision = selectionRevision
      void copyTextToClipboard(markdown).then((copied) => {
        // A pending clipboard write must leave a newer selection alone.
        if (!copied || revision !== selectionRevision || !visible())
          return
        const restoreFocus = popoverRef?.contains(document.activeElement)
          ? previousFocus
          : undefined
        if (resolveActiveSelection())
          clearSelectionAndHide(payload.selection)
        else
          hidePopover()
        restoreFocus?.focus()
      })
      return
    }
    if (!destination?.insert(markdown))
      return
    // Clear only a selection still in the source. A focused composer can
    // already hold the caret in the same browser Selection object.
    if (resolveActiveSelection())
      clearSelectionAndHide(payload.selection)
    else
      hidePopover()
  }

  const handleSelectionChange = () => {
    const active = resolveActiveSelection()
    if (!visible() || popoverRef?.contains(document.activeElement))
      return
    if (!active)
      hidePopover()
    else
      selectionRevision++
  }

  const handleKeyDown = (event: KeyboardEvent) => {
    if (event.defaultPrevented)
      return
    const target = event.target
    if (event.shiftKey && (event.key.startsWith('Arrow') || event.key === 'Home' || event.key === 'End')) {
      const anchor = target === document.body || target === document
        ? window.getSelection()?.anchorNode
        : target
      if (anchor instanceof Node && composedContains(wrapperRef, anchor) && !popoverRef?.contains(anchor))
        scheduleShowForSelection()
      return
    }
    if (!visible() || !popoverRef)
      return
    if (event.key === 'Escape') {
      const restoreFocus = popoverRef.contains(document.activeElement)
        ? previousFocus
        : undefined
      if (popoverRef.contains(document.activeElement)) {
        event.preventDefault()
        event.stopPropagation()
      }
      hidePopover()
      restoreFocus?.focus()
      return
    }
    const focused = document.activeElement
    const fromSource = focused === document.body || (focused !== null && wrapperRef.contains(focused))
    if (event.key === 'Tab' && !event.shiftKey && previousFocus === undefined && fromSource && !popoverRef.contains(focused) && resolveActiveSelection()) {
      const button = popoverRef.querySelector<HTMLButtonElement>('button:not(:disabled)')
      if (!button)
        return
      toolbarSelection = readSelectionPayload()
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
    onCleanup(() => {
      el.removeEventListener('mousedown', handleMouseDown)
      el.removeEventListener('mouseup', handleMouseUp)
      document.removeEventListener('selectionchange', handleSelectionChange)
      document.removeEventListener('keydown', handleKeyDown, true)
      detachTapSelect()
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
            subject="Selected text"
            destinationTitle={props.destination?.title}
            testId={action => `${action}-selection-button`}
            onAction={handleAction}
          />
        </div>
      </Show>
    </div>
  )
}
