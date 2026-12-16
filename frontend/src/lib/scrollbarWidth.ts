import { createEffect, onCleanup } from 'solid-js'
import { SIDEBAR_SCROLLBAR_WIDTH_VAR } from '~/styles/tokens'
import { createRafResizeObserver } from './resizeObserver'

/**
 * Measure the layout-consuming vertical scrollbar width of a scroll container.
 *
 * Returns 0 when the container has no vertical scrollbar or when the browser
 * uses overlay scrollbars. Horizontal borders are excluded so a bordered
 * container never misreports its border thickness as a scrollbar.
 */
export function measureVerticalScrollbarWidth(el: HTMLElement): number {
  const style = getComputedStyle(el)
  const borderX = (Number.parseFloat(style.borderLeftWidth) || 0)
    + (Number.parseFloat(style.borderRightWidth) || 0)
  return Math.max(0, Math.round(el.offsetWidth - el.clientWidth - borderX))
}

/**
 * Publish a scroll container's vertical scrollbar width into
 * `--sidebar-scrollbar-width` so rows inside it can align their trailing action
 * buttons with the non-scrolling section header above.
 *
 * Uses `createRafResizeObserver` because classic scrollbar appearance or
 * disappearance changes the element's `contentBoxSize` (`clientWidth`) and
 * triggers `ResizeObserver` immediately while deferring DOM style writes to the
 * next animation frame to prevent ResizeObserver feedback loops.
 */
export function observeScrollbarWidth(el: HTMLElement): () => void {
  let lastWidth = -1

  const sync = () => {
    const width = measureVerticalScrollbarWidth(el)
    if (width === lastWidth)
      return
    lastWidth = width
    el.style.setProperty(SIDEBAR_SCROLLBAR_WIDTH_VAR, `${width}px`)
  }

  sync()

  const observer = createRafResizeObserver(sync)
  observer?.observe(el)

  return () => {
    observer?.disconnect()
    el.style.removeProperty(SIDEBAR_SCROLLBAR_WIDTH_VAR)
  }
}

/**
 * Solid reactive helper that attaches {@link observeScrollbarWidth} to an
 * element signal and cleans up whenever the element changes or unmounts.
 */
export function attachScrollbarWidthObserver(
  getEl: () => HTMLElement | undefined,
): void {
  createEffect(() => {
    const el = getEl()
    if (!el)
      return
    onCleanup(observeScrollbarWidth(el))
  })
}
