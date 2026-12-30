import { clamp } from '~/lib/clamp'
import { readViewportRect } from '~/lib/visualViewport'

export { readViewportRect, type ViewportRect } from '~/lib/visualViewport'

export interface PopoverPositionOptions {
  /** Prefer below, force above, or use a free side for a submenu. */
  placement?: 'auto' | 'above' | 'beside'
  /** The edge of the anchor that the same edge of the popover lines up with: its left ('start', the default) or its right ('end'). */
  align?: 'start' | 'end'
  /** Pixel gap between trigger and popover (default: 0) */
  offset?: number
  /** Additional horizontal shift in pixels after base positioning. */
  xOffset?: number
  /** Additional vertical shift in pixels after base positioning. */
  yOffset?: number
}

/**
 * A viewport rect that a popover points at, for an anchor that is not an
 * element -- a right-click or a touch long press, which anchors to the pressed
 * row's vertical band at the pointer's x.
 *
 * `DOMRect` satisfies this shape structurally, so an element anchor and a
 * pointer anchor run the same flip and clamp arithmetic below. The popover goes
 * below `bottom` (flipping above `top` when clipped), and it is aligned with
 * `left`, or with `right` for `align: 'end'`.
 */
export interface PopoverAnchorRect {
  top: number
  bottom: number
  left: number
  right: number
}

export type PopoverAnchor = Element | PopoverAnchorRect

/**
 * Clamp a popover's start edge within `[start, end]` so a popover of `size`
 * stays inside the span, pinning to `start` when `size > end - start`.
 */
function clampToSpan(position: number, size: number, start: number, end: number): number {
  return clamp(position, start, Math.max(start, end - size))
}

/**
 * Calculate the top/left for a fixed-position popover so it stays inside the
 * visible viewport.
 */
export function calcPopoverPosition(
  anchor: PopoverAnchor,
  popover: HTMLElement,
  options: PopoverPositionOptions = {},
): { top: number, left: number, flipped: boolean } {
  const { placement = 'auto', align = 'start', offset = 0, xOffset = 0, yOffset = 0 } = options
  const triggerRect = 'getBoundingClientRect' in anchor
    ? anchor.getBoundingClientRect()
    : anchor
  // Oat scales an opening dropdown from 97%. Its visual rectangle can
  // still be smaller than its layout when the last resize callback runs.
  // Use the layout size so the menu clears its anchor after the animation.
  // Keep fractional pixels when the layout dimensions round down.
  const rect = popover.getBoundingClientRect()
  const width = Math.max(rect.width, popover.offsetWidth)
  const height = Math.max(rect.height, popover.offsetHeight)
  const viewport = readViewportRect()

  if (placement === 'beside') {
    const right = triggerRect.right + offset
    const left = triggerRect.left - width - offset
    if (right + width <= viewport.right || left >= viewport.left) {
      const side = right + width <= viewport.right ? right : left
      return {
        left: clampToSpan(side + xOffset, width, viewport.left, viewport.right),
        top: clampToSpan(triggerRect.top + yOffset, height, viewport.top, viewport.bottom),
        flipped: false,
      }
    }
  }

  let top: number
  let flipped = false

  if (placement === 'above') {
    top = triggerRect.top - height - offset
    flipped = true
  }
  else {
    const belowTop = triggerRect.bottom + offset
    const belowBottom = belowTop + height

    if (belowBottom > viewport.bottom) {
      const aboveTop = triggerRect.top - height - offset
      if (aboveTop >= viewport.top) {
        top = aboveTop
        flipped = true
      }
      else {
        // Not enough space either way -- pick the side with more room
        const spaceBelow = viewport.bottom - triggerRect.bottom
        const spaceAbove = triggerRect.top - viewport.top
        if (spaceAbove > spaceBelow) {
          top = triggerRect.top - height - offset
          flipped = true
        }
        else {
          top = belowTop
        }
      }
    }
    else {
      top = belowTop
    }
  }

  // --- Horizontal positioning ---
  // Start aligned with an edge of the trigger, then clamp to the visible viewport.
  const alignedLeft = align === 'end'
    ? triggerRect.right - width
    : triggerRect.left
  let left = clampToSpan(alignedLeft, width, viewport.left, viewport.right)

  top = clampToSpan(top + yOffset, height, viewport.top, viewport.bottom)
  left = clampToSpan(left + xOffset, width, viewport.left, viewport.right)

  return { top, left, flipped }
}
