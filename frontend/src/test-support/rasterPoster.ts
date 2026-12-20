import { vi } from 'vitest'
import { installBrowserCanvasStubs } from './browserCanvas'

/** Supply the browser's still preview while keeping animated image URLs observable. */
export function stubRasterPoster() {
  const { bitmaps } = installBrowserCanvasStubs({ width: 2, height: 1 })
  const poster = new Blob([
    Uint8Array.of(9),
  ], { type: 'image/png' })
  vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(poster))
  return { bitmaps, poster }
}
