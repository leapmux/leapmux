import type { PaneRect, Point, Size } from '~/components/browser/browserGeometry'
import type { ComputerDisplay, ComputerRect } from '~/generated/proto/leapmux/v1/computer_pb'
import { clamp } from '~/lib/clamp'

/**
 * Where the picture of a display sits in its pane, and how a point maps between
 * the pane and the desktop.
 *
 * The desktop space holds every display of the session; `ComputerRect` in
 * computer.proto defines it. Every point and every box on the wire uses it, so a
 * position in a picture gains the origin of the display that the picture shows.
 * That display can differ from the one that the session shows now: after a switch,
 * the old picture stays until the first picture of the next display is drawn.
 */

/** A box in the desktop space. */
export type DesktopRect = Pick<ComputerRect, 'x' | 'y' | 'width' | 'height'>

/** A picture of a display, and the rectangle of the pane that it fills. */
export interface PictureMapping {
  display: ComputerDisplay
  drawn: PaneRect
}

/**
 * Where a picture is drawn in its real size: one unit of the desktop for one pane
 * pixel. It is centered along an axis that has room for it, and follows `scroll` along
 * the other one. Null when either size is empty, as in `fitFrame`.
 */
export function placeAtRealSize(pane: Size, picture: Size, scroll: Point): PaneRect | null {
  if (!(pane.width > 0 && pane.height > 0 && picture.width > 0 && picture.height > 0))
    return null
  // A whole pixel, because a picture between two pixels is blurred.
  const place = (room: number, length: number, scrolled: number) => length <= room
    ? Math.floor((room - length) / 2)
    : -scrolled
  return {
    x: place(pane.width, picture.width, scroll.x),
    y: place(pane.height, picture.height, scroll.y),
    width: picture.width,
    height: picture.height,
  }
}

/**
 * The mapping of the drawn picture. Undefined while nothing is drawn, and for a
 * picture whose display the session does not list, because no point of such a
 * picture has a position in the desktop.
 */
export function pictureMapping(
  displayId: string | undefined,
  displays: readonly ComputerDisplay[],
  drawn: PaneRect | null,
): PictureMapping | undefined {
  if (!displayId || !drawn)
    return undefined
  const display = displays.find(candidate => candidate.displayId === displayId)
  return display && display.logicalWidth > 0 && display.logicalHeight > 0
    ? { display, drawn }
    : undefined
}

/**
 * Map a pane point to the desktop. A point outside of the picture gives null with
 * `reject`, and the nearest point of the display with `clamp`, so that a drag that
 * leaves the picture still ends on its display.
 */
export function paneToDesktop(point: Point, { display, drawn }: PictureMapping, edge: 'reject' | 'clamp' = 'reject'): Point | null {
  const x = (point.x - drawn.x) / drawn.width * display.logicalWidth
  const y = (point.y - drawn.y) / drawn.height * display.logicalHeight
  if (edge === 'reject' && (x < 0 || x >= display.logicalWidth || y < 0 || y >= display.logicalHeight))
    return null
  // The right and bottom edges belong to the neighbor. A host that rounds a point
  // must not reach it, so the last point is one whole unit before the edge.
  return {
    x: display.originX + clamp(x, 0, Math.max(0, display.logicalWidth - 1)),
    y: display.originY + clamp(y, 0, Math.max(0, display.logicalHeight - 1)),
  }
}

/** Map a point of the desktop to the pane. The result can be outside of the picture. */
export function desktopToPane(point: Point, { display, drawn }: PictureMapping): Point {
  return {
    x: drawn.x + (point.x - display.originX) / display.logicalWidth * drawn.width,
    y: drawn.y + (point.y - display.originY) / display.logicalHeight * drawn.height,
  }
}

/** Map a box of the desktop to the pane. */
export function desktopRectToPane(rect: DesktopRect, mapping: PictureMapping): PaneRect {
  const corner = desktopToPane(rect, mapping)
  return {
    ...corner,
    width: rect.width / mapping.display.logicalWidth * mapping.drawn.width,
    height: rect.height / mapping.display.logicalHeight * mapping.drawn.height,
  }
}

/** The part of a pane rectangle that lies on the picture; null when they do not overlap. */
export function clipToPicture(rect: PaneRect, drawn: PaneRect): PaneRect | null {
  const left = Math.max(rect.x, drawn.x)
  const top = Math.max(rect.y, drawn.y)
  const width = Math.min(rect.x + rect.width, drawn.x + drawn.width) - left
  const height = Math.min(rect.y + rect.height, drawn.y + drawn.height) - top
  return width > 0 && height > 0
    ? { x: left, y: top, width, height }
    : null
}

/** Map a pane rectangle to the desktop. */
export function paneRectToDesktop(rect: PaneRect, { display, drawn }: PictureMapping): DesktopRect {
  const unitsX = display.logicalWidth / drawn.width
  const unitsY = display.logicalHeight / drawn.height
  return {
    x: display.originX + (rect.x - drawn.x) * unitsX,
    y: display.originY + (rect.y - drawn.y) * unitsY,
    width: rect.width * unitsX,
    height: rect.height * unitsY,
  }
}

/** Units of the desktop for one pane pixel, for a distance such as a wheel step. */
export function desktopUnitsPerPanePx({ display, drawn }: PictureMapping): number {
  return display.logicalWidth / drawn.width
}

/** Whether a pane point lies on the picture. */
export function isOnPicture(point: Point, drawn: PaneRect): boolean {
  return point.x >= drawn.x && point.x < drawn.x + drawn.width
    && point.y >= drawn.y && point.y < drawn.y + drawn.height
}
