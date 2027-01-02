import type { PaneRect } from '~/components/browser/browserGeometry'
import { clearCanvas } from '~/components/browser/browserCanvas'

/**
 * The part `crop` of `source` as a PNG, in the pixels of the source. Undefined when
 * the browser has no 2D context or cannot encode the image.
 */
export async function canvasSourceToPng(source: HTMLCanvasElement | HTMLVideoElement, crop: PaneRect): Promise<Uint8Array | undefined> {
  const { x, y, width, height } = crop
  const canvas = document.createElement('canvas')
  try {
    canvas.width = width
    canvas.height = height
    const context = canvas.getContext('2d')
    if (!context)
      return undefined
    context.drawImage(source, x, y, width, height, 0, 0, width, height)
    const blob = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, 'image/png'))
    return blob
      ? new Uint8Array(await blob.arrayBuffer())
      : undefined
  }
  finally {
    clearCanvas(canvas)
  }
}
