import { clamp } from '~/lib/clamp'

/** A rectangle in viewport coordinates, as `getBoundingClientRect` reports it. */
export interface ToolbarBox {
  top: number
  left: number
  bottom: number
  right: number
}

/** The point the toolbar belongs to: the end of a selection, or where a mouse drag ended. */
export type ToolbarAnchor = Pick<ToolbarBox, 'top' | 'bottom' | 'right'>

export interface ToolbarPlacementInput {
  anchor: ToolbarAnchor
  /**
   * Every rect of what the toolbar acts on. A touch toolbar must cover none of them: iOS WebKit
   * answers a tap on a selection rect with its own callout, so a button there never receives the tap.
   */
  targetRects: readonly ToolbarBox[]
  size: { width: number, height: number }
  viewport: ToolbarBox
  /** Whether the primary pointer is coarse, a finger. */
  coarse: boolean
  /**
   * Whether the toolbar acts on a text selection of the browser, for which a touch platform shows
   * its own selection menu (see `platformMenuBand`). A line range of a code view is not one.
   */
  nativeSelection: boolean
}

/** The gap between the toolbar and what it points at, in CSS pixels. */
const GAP_PX = 4

/**
 * The height of the band in which a touch platform shows its own selection menu, in CSS pixels:
 * the menu, its gap to the selection, and the grabber of the selection handle on that side.
 *
 * An estimate, and the toolbar cannot do better: the platform draws the menu outside the page, so the
 * page can neither measure it nor stack anything over it.
 */
export const PLATFORM_MENU_BAND_PX = 64

/**
 * Where a touch platform shows its own selection menu for `targetRects`. iOS and Android put it above
 * the first line when there is room, and below the last line when there is not. The band spans the
 * viewport's width, because the menu centers on the selection and its width varies.
 */
export function platformMenuBand(targetRects: readonly ToolbarBox[], viewport: ToolbarBox): ToolbarBox {
  const top = targetRects.reduce((edge, rect) => Math.min(edge, rect.top), Number.POSITIVE_INFINITY)
  const bottom = targetRects.reduce((edge, rect) => Math.max(edge, rect.bottom), Number.NEGATIVE_INFINITY)
  return top - PLATFORM_MENU_BAND_PX >= viewport.top
    ? {
        top: top - PLATFORM_MENU_BAND_PX,
        bottom: top,
        left: viewport.left,
        right: viewport.right,
      }
    : {
        top: bottom,
        bottom: bottom + PLATFORM_MENU_BAND_PX,
        left: viewport.left,
        right: viewport.right,
      }
}

export function boxesIntersect(a: ToolbarBox, b: ToolbarBox): boolean {
  return a.left < b.right && a.right > b.left && a.top < b.bottom && a.bottom > b.top
}

/**
 * Where the toolbar goes, as the top-left corner of its box.
 *
 * A mouse toolbar sits above the anchor, or below it when there is no room above. It may cover the
 * selection, because a click reaches it there.
 *
 * A touch toolbar must not cover the selection (see `targetRects`), nor the band of the platform's own
 * selection menu for a native selection (see `platformMenuBand`). It tries, in order:
 *
 * - Below the anchor, which is where a finger has just been
 * - Below all of those, when the platform's menu goes below the selection
 * - Above the first line of the selection
 * - Above all of those, when the platform's menu goes above the selection
 * - Beside the anchor, to its right
 *
 * The first one that fits in the viewport and covers none of them wins. A selection that fills the
 * viewport leaves none, and the toolbar then sits below the anchor, clamped into the viewport.
 */
export function placeSelectionToolbar(input: ToolbarPlacementInput): { top: number, left: number } {
  const { anchor, targetRects, size, viewport, coarse } = input
  const clampLeft = (left: number) => clamp(left, viewport.left, Math.max(viewport.left, viewport.right - size.width))
  const clampTop = (top: number) => clamp(top, viewport.top, Math.max(viewport.top, viewport.bottom - size.height))
  const below = {
    top: anchor.bottom + GAP_PX,
    left: clampLeft(anchor.right),
  }

  if (!coarse) {
    const above = anchor.top - size.height - GAP_PX
    return {
      top: clampTop(above < viewport.top
        ? below.top
        : above),
      left: below.left,
    }
  }

  const avoided = input.nativeSelection && targetRects.length > 0
    ? [
        ...targetRects,
        platformMenuBand(targetRects, viewport),
      ]
    : targetRects
  const firstTop = targetRects.reduce((top, rect) => Math.min(top, rect.top), anchor.top)
  const firstLeft = targetRects.find(rect => rect.top === firstTop)?.left ?? anchor.right
  const lowestBottom = avoided.reduce((bottom, rect) => Math.max(bottom, rect.bottom), anchor.bottom)
  const highestTop = avoided.reduce((top, rect) => Math.min(top, rect.top), firstTop)
  const candidates = [
    below,
    {
      top: lowestBottom + GAP_PX,
      left: below.left,
    },
    {
      top: firstTop - size.height - GAP_PX,
      left: clampLeft(firstLeft),
    },
    {
      top: highestTop - size.height - GAP_PX,
      left: clampLeft(firstLeft),
    },
    {
      top: (anchor.top + anchor.bottom - size.height) / 2,
      left: anchor.right + GAP_PX,
    },
  ]
  const fits = (candidate: { top: number, left: number }) => {
    const box = {
      top: candidate.top,
      left: candidate.left,
      bottom: candidate.top + size.height,
      right: candidate.left + size.width,
    }
    return box.top >= viewport.top && box.bottom <= viewport.bottom
      && box.left >= viewport.left && box.right <= viewport.right
      && !avoided.some(rect => boxesIntersect(box, rect))
  }
  return candidates.find(fits) ?? {
    top: clampTop(below.top),
    left: below.left,
  }
}

/** The values of `overflow` that clip the content of an element. */
const CLIPPING_OVERFLOW: ReadonlySet<string> = new Set([
  'hidden',
  'clip',
  'scroll',
  'auto',
  'overlay',
])

/** The parent of `el`, across the boundary of a shadow root. */
function composedParent(el: Element): Element | null {
  if (el.parentElement)
    return el.parentElement
  const parent = el.parentNode
  return parent instanceof ShadowRoot
    ? parent.host
    : null
}

/**
 * The part of the viewport where `el` can show: the viewport, cut by `el` and by every ancestor that
 * clips its overflow. The chat transcript scrolls inside such an ancestor, so a selection can leave
 * this band while its rects still lie inside the viewport, behind the header or the composer.
 */
export function visibleBand(el: Element, viewport: ToolbarBox): ToolbarBox {
  let band = { ...viewport }
  for (let node: Element | null = el; node; node = composedParent(node)) {
    const style = getComputedStyle(node)
    if (!CLIPPING_OVERFLOW.has(style.overflowX) && !CLIPPING_OVERFLOW.has(style.overflowY))
      continue
    const rect = node.getBoundingClientRect()
    band = {
      top: Math.max(band.top, rect.top),
      left: Math.max(band.left, rect.left),
      bottom: Math.min(band.bottom, rect.bottom),
      right: Math.min(band.right, rect.right),
    }
  }
  return band
}
