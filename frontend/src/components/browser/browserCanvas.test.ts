import { afterEach, describe, expect, it, vi } from 'vitest'
import { blitCanvasBitmap, clearCanvas, currentDevicePixelRatio, withDecodedJpeg } from './browserCanvas'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('currentDevicePixelRatio', () => {
  it('returns positive finite device pixel ratios', () => {
    vi.spyOn(window, 'devicePixelRatio', 'get').mockReturnValue(2.5)
    expect(currentDevicePixelRatio()).toBe(2.5)
  })

  it('falls back to 1 for zero, negative, or non-finite values', () => {
    for (const invalid of [
      0,
      -1,
      Number.NaN,
      Number.POSITIVE_INFINITY,
    ]) {
      vi.spyOn(window, 'devicePixelRatio', 'get').mockReturnValue(invalid)
      expect(currentDevicePixelRatio()).toBe(1)
    }
  })
})

describe('clearCanvas', () => {
  it('resets width and height to zero', () => {
    const canvas = document.createElement('canvas')
    canvas.width = 640
    canvas.height = 480
    clearCanvas(canvas)
    expect(canvas.width).toBe(0)
    expect(canvas.height).toBe(0)
  })
})

describe('withDecodedJpeg', () => {
  it('passes the decoded bitmap to the callback and closes it afterward', async () => {
    const close = vi.fn()
    const bitmap = { width: 100, height: 80, close } as unknown as ImageBitmap
    const createImageBitmapMock = vi.fn().mockResolvedValue(bitmap)
    vi.stubGlobal('createImageBitmap', createImageBitmapMock)

    const result = await withDecodedJpeg(new Uint8Array([0xFF, 0xD8, 0xFF]), (decoded) => {
      expect(decoded).toBe(bitmap)
      expect(close).not.toHaveBeenCalled()
      return 'painted'
    })

    expect(result).toBe('painted')
    expect(createImageBitmapMock).toHaveBeenCalledOnce()
    const blob = createImageBitmapMock.mock.calls[0]?.[0] as Blob
    expect(blob.type).toBe('image/jpeg')
    expect(close).toHaveBeenCalledOnce()
  })

  it('closes the decoded bitmap even when the callback throws', async () => {
    const close = vi.fn()
    const bitmap = { width: 100, height: 80, close } as unknown as ImageBitmap
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue(bitmap))

    await expect(withDecodedJpeg(new Uint8Array([1, 2, 3]), () => {
      throw new Error('draw failed')
    })).rejects.toThrow('draw failed')
    expect(close).toHaveBeenCalledOnce()
  })
})

describe('blitCanvasBitmap', () => {
  it('resizes to device pixels, clears, sets high smoothing, and draws the scaled rect', () => {
    const clearRect = vi.fn()
    const drawImage = vi.fn()
    const ctx = { clearRect, drawImage, imageSmoothingQuality: 'low' } as unknown as CanvasRenderingContext2D
    const canvas = document.createElement('canvas')
    vi.spyOn(canvas, 'getContext').mockReturnValue(ctx)
    const bitmap = { width: 800, height: 600 } as unknown as ImageBitmap

    const painted = blitCanvasBitmap(
      canvas,
      bitmap,
      { width: 400, height: 300 },
      {
        x: 10,
        y: 20,
        width: 380,
        height: 260,
      },
      2,
    )

    expect(painted).toBe(true)
    expect(canvas.width).toBe(800)
    expect(canvas.height).toBe(600)
    expect(ctx.imageSmoothingQuality).toBe('high')
    expect(clearRect).toHaveBeenCalledWith(0, 0, 800, 600)
    expect(drawImage).toHaveBeenCalledWith(bitmap, 20, 40, 760, 520)
  })

  it('returns false when context is missing, drawn rect is null, or surface dimensions are empty', () => {
    const canvas = document.createElement('canvas')
    const bitmap = { width: 100, height: 100 } as unknown as ImageBitmap

    vi.spyOn(canvas, 'getContext').mockReturnValue(null)
    expect(blitCanvasBitmap(canvas, bitmap, { width: 100, height: 100 }, { x: 0, y: 0, width: 100, height: 100 }, 1)).toBe(false)

    const ctx = {
      clearRect: vi.fn(),
      drawImage: vi.fn(),
      imageSmoothingQuality: 'low',
    } as unknown as CanvasRenderingContext2D
    vi.spyOn(canvas, 'getContext').mockReturnValue(ctx)
    expect(blitCanvasBitmap(canvas, bitmap, { width: 100, height: 100 }, null, 1)).toBe(false)
    expect(blitCanvasBitmap(canvas, bitmap, { width: 0, height: 100 }, { x: 0, y: 0, width: 100, height: 100 }, 1)).toBe(false)
    expect(blitCanvasBitmap(canvas, bitmap, { width: 100, height: -5 }, { x: 0, y: 0, width: 100, height: 100 }, 1)).toBe(false)
  })
})
