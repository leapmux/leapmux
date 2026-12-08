import type { BrowserFrameInfo } from '~/stores/browser.store'
import { clamp } from '~/lib/clamp'

/**
 * Where a Browser tab's page sits in its pane, and how a point maps between
 * the two.
 *
 * Three coordinate spaces meet here:
 *
 * - The PANE: CSS px of the viewport element, from its top-left corner.
 * - The FRAME: the screencast image of the page's visual viewport, which the
 *   Worker describes in device-independent pixels (DIP): `device_width` by
 *   `device_height`, with the page's content starting `offset_top` DIP below
 *   the image's top edge.
 * - The PAGE: CSS px of the page viewport, which every input event and every
 *   box that the Worker reports use. A page zoomed by `page_scale_factor`
 *   shows `page_scale_factor` DIP per page CSS px.
 */

export interface Size {
  width: number
  height: number
}

export interface Point {
  x: number
  y: number
}

/** A rectangle in pane CSS px. */
export interface PaneRect {
  x: number
  y: number
  width: number
  height: number
}

/** The frame metadata that maps a point; see the module note. */
export type FrameMetrics = Pick<BrowserFrameInfo, 'deviceWidth' | 'deviceHeight' | 'pageScaleFactor' | 'offsetTop'>

/**
 * Where a frame of `frame` DIP is drawn in a pane of `pane` CSS px: scaled to
 * fit, keeping its aspect, and centered, so the rest of the pane is a
 * letterbox.
 *
 * The frame keeps its native size or shrinks unless the caller allows
 * enlargement to fill the pane.
 *
 * Null when either size is empty -- a pane in mid-layout reports 0x0 -- so
 * every caller treats "nothing is drawn" in one place.
 */
export function fitFrame(pane: Size, frame: Size, allowEnlargement = false): PaneRect | null {
  if (!(pane.width > 0 && pane.height > 0 && frame.width > 0 && frame.height > 0))
    return null
  const fitScale = Math.min(pane.width / frame.width, pane.height / frame.height)
  const scale = allowEnlargement
    ? fitScale
    : Math.min(fitScale, 1)
  const width = frame.width * scale
  const height = frame.height * scale
  return {
    x: (pane.width - width) / 2,
    y: (pane.height - height) / 2,
    width,
    height,
  }
}

/** The page's own zoom, with an unset (zero) value read as none. */
function pageScale(metrics: FrameMetrics): number {
  return metrics.pageScaleFactor > 0
    ? metrics.pageScaleFactor
    : 1
}

/**
 * Map a pane point to page CSS px.
 *
 * Null when nothing is drawn, when the point is in the letterbox, and when it
 * is above the content's top edge (`offset_top`). A drag can clamp input to
 * the content so that its release still reaches the page.
 */
export function paneToPage(point: Point, drawn: PaneRect | null, metrics: FrameMetrics, edge: 'reject' | 'clamp' = 'reject'): Point | null {
  if (!drawn || !(drawn.width > 0 && drawn.height > 0 && metrics.deviceWidth > 0 && metrics.deviceHeight > 0))
    return null
  const dipX = (point.x - drawn.x) * metrics.deviceWidth / drawn.width
  const dipY = (point.y - drawn.y) * metrics.deviceHeight / drawn.height - metrics.offsetTop
  const contentHeight = metrics.deviceHeight - metrics.offsetTop
  const scale = pageScale(metrics)
  if (edge === 'clamp' && contentHeight > 0) {
    // The right and bottom edges are exclusive. Keep the point inside them.
    return {
      x: clamp(dipX, 0, metrics.deviceWidth - 0.001) / scale,
      y: clamp(dipY, Math.max(0, -metrics.offsetTop), contentHeight - 0.001) / scale,
    }
  }
  if (dipX < 0 || dipX >= metrics.deviceWidth || point.y < drawn.y || dipY < 0 || dipY >= contentHeight)
    return null
  return { x: dipX / scale, y: dipY / scale }
}

/**
 * Map a box in page CSS px to pane CSS px: the inverse of `paneToPage`, for
 * the `<select>` popup and the pick popover that the pane draws at an element.
 *
 * Not clipped to the drawn frame: a box that the page scrolled partly out of
 * view maps partly outside it, which is where the element is.
 */
export function pageToPane(rect: PaneRect, drawn: PaneRect | null, metrics: FrameMetrics): PaneRect | null {
  if (!drawn || !(metrics.deviceWidth > 0 && metrics.deviceHeight > 0))
    return null
  const scale = pageScale(metrics)
  const zoomX = drawn.width / metrics.deviceWidth
  const zoomY = drawn.height / metrics.deviceHeight
  return {
    x: drawn.x + rect.x * scale * zoomX,
    y: drawn.y + (rect.y * scale + metrics.offsetTop) * zoomY,
    width: rect.width * scale * zoomX,
    height: rect.height * scale * zoomY,
  }
}

/**
 * How many page CSS px one pane CSS px spans in the drawn frame, for a
 * distance rather than a point: a wheel delta, or a finger's swipe.
 */
export function pagePxPerPanePx(drawn: PaneRect | null, metrics: FrameMetrics): number {
  if (!drawn || !(drawn.width > 0 && metrics.deviceWidth > 0))
    return 1
  return metrics.deviceWidth / drawn.width / pageScale(metrics)
}

/** The visible page content height in page CSS px, accounting for zoom and `offsetTop`. */
export function pageViewportHeight(metrics: FrameMetrics): number {
  const contentHeight = metrics.deviceHeight - metrics.offsetTop
  if (!(contentHeight > 0))
    return 0
  return contentHeight / pageScale(metrics)
}
