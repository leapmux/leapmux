import type { PaneRect, Size } from './browserGeometry'

/**
 * The display's current device pixel ratio, falling back to 1 when unavailable
 * or not a finite positive number.
 */
export function currentDevicePixelRatio(): number {
  const ratio = typeof window === 'undefined'
    ? 1
    : window.devicePixelRatio
  return Number.isFinite(ratio) && ratio > 0
    ? ratio
    : 1
}

/** Reset the canvas to zero pixels, releasing its backing store. */
export function clearCanvas(canvas: HTMLCanvasElement): void {
  canvas.width = 0
  canvas.height = 0
}

/**
 * Decode an encoded image into an `ImageBitmap`, pass it to `use`, and close
 * the bitmap immediately afterward so decoded pixels do not wait for garbage
 * collection.
 */
export function withDecodedImage<T>(
  bytes: Uint8Array,
  mimeType: string,
  use: (bitmap: ImageBitmap) => T,
): Promise<T> {
  return createImageBitmap(new Blob([bytes as BlobPart], { type: mimeType })).then((bitmap) => {
    try {
      return use(bitmap)
    }
    finally {
      bitmap.close()
    }
  })
}

/**
 * Resize `canvas` to `surface` in device pixels, clear it, and draw `bitmap`
 * into `drawn` (given in CSS pixels) with high-quality smoothing.
 *
 * Returns false when the canvas has no 2D context, the surface is empty, or
 * `drawn` is null.
 */
export function blitCanvasBitmap(
  canvas: HTMLCanvasElement,
  bitmap: ImageBitmap,
  surface: Size,
  drawn: PaneRect | null,
  dpr: number,
): boolean {
  const width = Math.round(surface.width * dpr)
  const height = Math.round(surface.height * dpr)
  const context = canvas.getContext('2d')
  if (!context || !drawn || !(width > 0 && height > 0))
    return false
  if (canvas.width !== width)
    canvas.width = width
  if (canvas.height !== height)
    canvas.height = height
  context.clearRect(0, 0, width, height)
  context.imageSmoothingQuality = 'high'
  context.drawImage(bitmap, drawn.x * dpr, drawn.y * dpr, drawn.width * dpr, drawn.height * dpr)
  return true
}
