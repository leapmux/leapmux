import type { Locator, Page } from '@playwright/test'

export interface PageAlpha {
  /** The share of the pixels inside the element that are not opaque, from 0 to 1. */
  inside: number
  /** The alpha that most pixels inside the element have, from 0 to 1. */
  typicalInside: number
  /** The number of pixels outside the element that are not opaque. */
  outside: number
}

/**
 * Measure where the page leaves its surface see-through. A window of the desktop app shows what is behind it at each
 * pixel that is not opaque.
 *
 * The screenshot leaves out the white surface that a browser paints behind a page. Pixels at the edge of the element
 * count for neither side, because the element can start between two pixels.
 */
export async function measurePageAlpha(page: Page, element: Locator): Promise<PageAlpha> {
  const box = await element.boundingBox()
  if (!box)
    throw new Error('The element has no box, so no pixel is inside it.')
  const png = await page.screenshot({ omitBackground: true })
  return page.evaluate(async ({ png, box }) => {
    const bytes = Uint8Array.from(atob(png), character => character.charCodeAt(0))
    const bitmap = await createImageBitmap(new Blob([bytes], { type: 'image/png' }))
    const context = new OffscreenCanvas(bitmap.width, bitmap.height).getContext('2d')!
    context.drawImage(bitmap, 0, 0)
    const { data } = context.getImageData(0, 0, bitmap.width, bitmap.height)
    const scale = bitmap.width / innerWidth
    const inside = new Map<number, number>()
    let insideCount = 0
    let outside = 0
    for (let row = 0; row < bitmap.height; row++) {
      for (let column = 0; column < bitmap.width; column++) {
        const alpha = data[(row * bitmap.width + column) * 4 + 3]!
        // The distance from the pixel to the nearest edge, positive inside.
        const x = (column + 0.5) / scale - box.x
        const y = (row + 0.5) / scale - box.y
        const depth = Math.min(x, y, box.width - x, box.height - y)
        if (depth > 1) {
          insideCount++
          inside.set(alpha, (inside.get(alpha) ?? 0) + 1)
        }
        else if (depth < -1 && alpha < 255) {
          outside++
        }
      }
    }
    const [typical] = [...inside].reduce((most, entry) => entry[1] > most[1]
      ? entry
      : most)
    return {
      inside: 1 - (inside.get(255) ?? 0) / insideCount,
      typicalInside: typical / 255,
      outside,
    }
  }, {
    png: png.toString('base64'),
    box,
  })
}
