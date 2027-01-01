import type { Accessor } from 'solid-js'
import { createEffect, onCleanup } from 'solid-js'

/** Whether an element with a `popover` attribute can enter the top layer, where no ancestor clips it. */
export function supportsTopLayerPopover(): boolean {
  return typeof HTMLElement !== 'undefined'
    && typeof HTMLElement.prototype.showPopover === 'function'
}

/** Shows or hides a popover in the top layer. Without support, the caller positions it as a fixed element. */
export function setTopLayerPopover(el: HTMLElement, visible: boolean): void {
  if (!supportsTopLayerPopover())
    return
  try {
    if (el.matches(':popover-open') === visible)
      return
    if (visible)
      el.showPopover()
    else
      el.hidePopover()
  }
  catch {
    // The element is not connected, or the environment does not know `:popover-open`.
  }
}

/** The size that the popover has on the screen, or `fallback` before its first layout. */
export function measurePopoverSize(
  el: HTMLElement | undefined,
  fallback: { width: number, height: number } = { width: 420, height: 140 },
): { width: number, height: number } {
  if (el) {
    const rect = el.getBoundingClientRect()
    const width = rect.width > 0 ? rect.width : el.offsetWidth
    const height = rect.height > 0 ? rect.height : el.offsetHeight
    if (width > 0 && height > 0)
      return { width, height }
  }
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
  return { width: Math.min(fallback.width, Math.max(240, vw - 24)), height: fallback.height }
}

/**
 * Shows a popover in the top layer while `visible` is true. `place` runs at once, after the first layout, and
 * again whenever the popover changes its size.
 */
export function createTopLayerPopover(opts: {
  element: Accessor<HTMLElement | undefined>
  visible: Accessor<boolean>
  place: () => void
}): void {
  createEffect(() => {
    const visible = opts.visible()
    const el = opts.element()
    if (!el)
      return
    setTopLayerPopover(el, visible)
    if (!visible)
      return
    opts.place()
    let rafId: number | undefined
    if (typeof requestAnimationFrame === 'function')
      rafId = requestAnimationFrame(() => opts.place())
    let ro: ResizeObserver | undefined
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(() => opts.place())
      ro.observe(el)
    }
    onCleanup(() => {
      if (rafId !== undefined)
        cancelAnimationFrame(rafId)
      ro?.disconnect()
    })
  })
}
