import { vi } from 'vitest'

export interface StubImageBitmap {
  width: number
  height: number
  close: ReturnType<typeof vi.fn>
}

export interface StubCanvasContext {
  clearRect: ReturnType<typeof vi.fn>
  drawImage: ReturnType<typeof vi.fn>
  imageSmoothingQuality: string
}

export interface BrowserCanvasStubs {
  /** Every bitmap returned by `createImageBitmap`, so tests can assert each one is closed. */
  bitmaps: StubImageBitmap[]
  /** The mocked 2D rendering context returned by `HTMLCanvasElement.prototype.getContext`. */
  context: StubCanvasContext
}

/**
 * Stubs `createImageBitmap` and `HTMLCanvasElement.prototype.getContext` for
 * headless browser canvas tests, returning handles to the recorded bitmaps and
 * 2D rendering context.
 */
export function installBrowserCanvasStubs(size: { width?: number, height?: number } = {}): BrowserCanvasStubs {
  const width = size.width ?? 1280
  const height = size.height ?? 800
  const bitmaps: StubImageBitmap[] = []
  vi.stubGlobal('createImageBitmap', vi.fn(async () => {
    const bitmap: StubImageBitmap = {
      width,
      height,
      close: vi.fn(),
    }
    bitmaps.push(bitmap)
    return bitmap
  }))
  const context: StubCanvasContext = {
    clearRect: vi.fn(),
    drawImage: vi.fn(),
    imageSmoothingQuality: 'low',
  }
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(context as unknown as CanvasRenderingContext2D)
  return { bitmaps, context }
}
