import type { JSX } from 'solid-js'
import type { ToolbarAnchor, ToolbarBox } from './selectionToolbarPlacement'
import { createEffect, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { readViewportRect, subscribeVisualViewport } from '~/lib/visualViewport'
import * as styles from './SelectionQuotePopover.css'
import { boxesIntersect, placeSelectionToolbar, visibleBand } from './selectionToolbarPlacement'

/**
 * What the visible toolbar acts on, read again at each placement.
 *
 * - `anchor`: the point the toolbar belongs to.
 * - `rects`: what the toolbar must not cover on a touch screen, and what must be in view for it to show.
 * - `clipFrom`: the element whose clipping ancestors decide what is in view.
 */
export interface ToolbarTarget {
  anchor: ToolbarAnchor
  rects: readonly ToolbarBox[]
  clipFrom: Element
  /** Whether `rects` are a text selection of the browser, which gets the platform's own menu on touch. */
  nativeSelection: boolean
}

/** What a placement of the toolbar reads from its target. */
export type ToolbarPlacementTarget = Pick<ToolbarTarget, 'anchor' | 'rects' | 'nativeSelection'>

/** Where the toolbar goes, and whether it shows. The surface decides what is selected and what the actions do. */
export function createSelectionToolbar(opts: {
  /** What the toolbar acts on now. Null when it is gone, which dismisses the toolbar. */
  target: () => ToolbarTarget | null
  /** The target is gone. The surface clears its own state, and calls `hide`. */
  onTargetGone: () => void
}) {
  let element: HTMLDivElement | undefined
  let clampFrame: number | undefined
  let repositionFrame: number | undefined
  const [visible, setVisible] = createSignal(false)
  /**
   * Whether what the toolbar acts on is in view. The toolbar hides while it is not, and keeps the
   * selection, so it shows again when a scroll brings the selection back.
   */
  const [inView, setInView] = createSignal(true)
  const [position, setPosition] = createSignal({ top: 0, left: 0 })

  const computeClampedPosition = (target: ToolbarPlacementTarget, popover?: HTMLDivElement): { top: number, left: number } => {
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

  const cancelClampFrame = () => {
    if (clampFrame !== undefined) {
      cancelAnimationFrame(clampFrame)
      clampFrame = undefined
    }
  }

  const cancelFrames = () => {
    cancelClampFrame()
    if (repositionFrame !== undefined) {
      cancelAnimationFrame(repositionFrame)
      repositionFrame = undefined
    }
  }

  const showAt = (target: ToolbarPlacementTarget) => {
    cancelClampFrame()
    setInView(true)
    setPosition(computeClampedPosition(target))
    setVisible(true)
    clampFrame = requestAnimationFrame(() => {
      clampFrame = undefined
      if (element)
        setPosition(computeClampedPosition(target, element))
    })
  }

  /**
   * Place the visible toolbar again: after a scroll, a viewport change, or a change of the selection.
   * The toolbar hides while what it acts on is out of view (see `inView`).
   */
  const reposition = () => {
    const target = opts.target()
    if (!target) {
      opts.onTargetGone()
      return
    }
    const band = visibleBand(target.clipFrom, readViewportRect())
    const shown = target.rects.some(rect => boxesIntersect(rect, band))
    setInView(shown)
    if (shown && element)
      setPosition(computeClampedPosition(target, element))
  }

  const hide = () => {
    cancelFrames()
    setVisible(false)
  }

  /** Place the visible toolbar again in the next frame, once for any number of calls before it. */
  const scheduleReposition = () => {
    if (!untrack(visible))
      return
    if (repositionFrame !== undefined)
      cancelAnimationFrame(repositionFrame)
    repositionFrame = requestAnimationFrame(() => {
      repositionFrame = undefined
      reposition()
    })
  }

  // Show the new toolbar in the top layer. It has no box before that, so the frame of `showAt`
  // measures it afterwards. The popover is `manual`, because its surface decides when the toolbar
  // goes away: an `auto` popover closes on each press outside it, also on the press that extends the
  // selection, and it closes an open menu.
  createEffect(() => {
    if (visible() && element?.isConnected)
      element.showPopover()
  })

  // Keep the toolbar with what it acts on when the visual viewport changes, or when the page or any
  // element scrolls: the transcript scrolls inside an element, and the toolbar is fixed.
  createEffect(() => {
    if (!visible())
      return
    const unsubscribe = subscribeVisualViewport(reposition)
    document.addEventListener('scroll', scheduleReposition, { capture: true, passive: true })
    onCleanup(() => {
      unsubscribe()
      document.removeEventListener('scroll', scheduleReposition, true)
    })
  })
  onCleanup(cancelFrames)

  return {
    visible,
    inView,
    position,
    showAt,
    hide,
    scheduleReposition,
    element: () => element,
    setElement: (next: HTMLDivElement) => { element = next },
    contains: (node: Node | null) => element?.contains(node) === true,
  }
}

export type SelectionToolbarController = ReturnType<typeof createSelectionToolbar>

/** The toolbar of a selection in the top layer of the browser. */
export function SelectionToolbar(props: { controller: SelectionToolbarController, children: JSX.Element }): JSX.Element {
  return (
    <Show when={props.controller.visible()}>
      <div
        ref={element => props.controller.setElement(element)}
        popover="manual"
        class={styles.popover}
        style={{
          top: `${props.controller.position().top}px`,
          left: `${props.controller.position().left}px`,
          visibility: props.controller.inView()
            ? undefined
            : 'hidden',
        }}
        data-testid="quote-selection-popover"
        data-selection-toolbar=""
        // A press on the toolbar must leave the source selected. The browser would clear the selection
        // before the click fires.
        onMouseDown={event => event.preventDefault()}
        data-no-tap-select
        data-selection-skip
      >
        {props.children}
      </div>
    </Show>
  )
}
