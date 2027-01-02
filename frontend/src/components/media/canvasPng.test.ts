import { afterEach, describe, expect, it, vi } from 'vitest'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'
import { canvasSourceToPng } from './canvasPng'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const CROP = { x: 10, y: 20, width: 30, height: 40 }

/** The canvas that the helper makes, with the size that it had for the encoder. */
function stubEncoder(blob: Blob | null) {
  const { context } = installBrowserCanvasStubs()
  const encoded: Array<{ canvas: HTMLCanvasElement, width: number, height: number }> = []
  vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(function (this: HTMLCanvasElement, callback) {
    encoded.push({ canvas: this, width: this.width, height: this.height })
    callback(blob)
  })
  return { context, encoded }
}

describe('canvasSourceToPng', () => {
  it('encodes the crop at the size of the crop, and releases its canvas', async () => {
    const source = document.createElement('canvas')
    const { context, encoded } = stubEncoder(new Blob([Uint8Array.of(1, 2)]))
    expect(await canvasSourceToPng(source, CROP)).toEqual(Uint8Array.of(1, 2))
    expect(context.drawImage).toHaveBeenCalledExactlyOnceWith(source, 10, 20, 30, 40, 0, 0, 30, 40)
    expect(encoded).toEqual([{ canvas: expect.any(HTMLCanvasElement), width: 30, height: 40 }])
    expect([encoded[0]!.canvas.width, encoded[0]!.canvas.height]).toEqual([0, 0])
  })

  it('gives nothing, and releases its canvas, when the browser cannot encode the image', async () => {
    const { encoded } = stubEncoder(null)
    expect(await canvasSourceToPng(document.createElement('canvas'), CROP)).toBeUndefined()
    expect([encoded[0]!.canvas.width, encoded[0]!.canvas.height]).toEqual([0, 0])
  })

  it('gives nothing without a 2D context', async () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
    expect(await canvasSourceToPng(document.createElement('canvas'), CROP)).toBeUndefined()
  })
})
