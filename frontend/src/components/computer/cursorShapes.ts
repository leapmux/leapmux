import type { MediaCursorUpdate } from '~/generated/proto/leapmux/v1/media_pb'

/** An application can animate its pointer and so define new shapes without end. */
const MAX_CURSOR_SHAPES = 64

/** The image of a pointer. Its lengths are pixels of `rgba`. */
export interface CursorShape {
  rgba: Uint8Array
  width: number
  height: number
  hotspotX: number
  hotspotY: number
  /** Pixels of `rgba` for one unit of the desktop. */
  scale: number
}

function shapeOf(update: MediaCursorUpdate): CursorShape | undefined {
  const { rgba, width, height, hotspotX, hotspotY, imageScale } = update
  if (!(width > 0 && height > 0) || rgba.byteLength !== width * height * 4)
    return undefined
  return { rgba, width, height, hotspotX, hotspotY, scale: imageScale > 0 ? imageScale : 1 }
}

/**
 * Remembers the image of each pointer shape. A stream sends the image only with the
 * first update of a shape, and later updates give its ID alone.
 *
 * The returned function gives the shape of an update, or undefined when no image of
 * it arrived.
 */
export function createCursorShapes(): (update: MediaCursorUpdate) => CursorShape | undefined {
  const shapes = new Map<string, CursorShape>()
  return (update) => {
    const shape = shapeOf(update) ?? shapes.get(update.cursorId)
    if (!shape || !update.cursorId)
      return shape
    // The map keeps the order of insertion, so the first entry is the one that the
    // desktop used least recently.
    shapes.delete(update.cursorId)
    shapes.set(update.cursorId, shape)
    for (const oldest of shapes.keys()) {
      if (shapes.size <= MAX_CURSOR_SHAPES)
        break
      shapes.delete(oldest)
    }
    return shape
  }
}

/** Give the canvas the size of the image, and draw the image on it. */
export function paintCursorShape(canvas: HTMLCanvasElement, shape: CursorShape): void {
  // Here and not in the markup, because a change of the size empties a canvas.
  canvas.width = shape.width
  canvas.height = shape.height
  canvas.getContext('2d')?.putImageData(new ImageData(new Uint8ClampedArray(shape.rgba), shape.width, shape.height), 0, 0)
}
