import type { ManagedBlobRequest } from './artifactRasterUrl'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { blobBytes, renderRasterPosterBlob, useManagedImageUrl } from './artifactRasterUrl'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('blobBytes', () => {
  it('returns a subarray view without copying when backed by an ArrayBuffer', () => {
    const buffer = new ArrayBuffer(8)
    const slice = new Uint8Array(buffer, 2, 4)
    slice.set([10, 20, 30, 40])

    const view = blobBytes(slice)
    expect(view.buffer).toBe(buffer)
    expect(view.byteOffset).toBe(2)
    expect(Array.from(view)).toEqual([10, 20, 30, 40])
  })
})

describe('renderRasterPosterBlob', () => {
  it('returns null when createImageBitmap is unavailable', async () => {
    vi.stubGlobal('createImageBitmap', undefined)
    expect(await renderRasterPosterBlob(new Blob([
      new Uint8Array([1, 2]),
    ]))).toBeNull()
  })

  it('returns null when decoding fails', async () => {
    vi.stubGlobal('createImageBitmap', vi.fn().mockRejectedValue(new Error('corrupt image')))
    expect(await renderRasterPosterBlob(new Blob([
      new Uint8Array([1, 2]),
    ]))).toBeNull()
  })

  it('closes the bitmap and returns null when dimensions exceed raster limits', async () => {
    const close = vi.fn()
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue({ width: 100_000, height: 100_000, close }))

    expect(await renderRasterPosterBlob(new Blob([
      new Uint8Array([1, 2]),
    ]))).toBeNull()
    expect(close).toHaveBeenCalledOnce()
  })

  it('draws the frame, releases the canvas backing store, closes the bitmap, and returns the poster blob', async () => {
    const close = vi.fn()
    const bitmap = { width: 32, height: 24, close } as unknown as ImageBitmap
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue(bitmap))

    const drawImage = vi.fn()
    const poster = new Blob([
      new Uint8Array([9, 8, 7]),
    ], { type: 'image/png' })
    const origCreateElement = document.createElement.bind(document)
    let createdCanvas: HTMLCanvasElement | undefined
    vi.spyOn(document, 'createElement').mockImplementation((tagName: string) => {
      const el = origCreateElement(tagName)
      if (tagName === 'canvas') {
        createdCanvas = el as HTMLCanvasElement
        vi.spyOn(createdCanvas, 'getContext').mockReturnValue({ drawImage } as unknown as CanvasRenderingContext2D)
        vi.spyOn(createdCanvas, 'toBlob').mockImplementation((cb) => {
          cb(poster)
        })
      }
      return el
    })

    const result = await renderRasterPosterBlob(new Blob([
      new Uint8Array([1, 2, 3]),
    ]))
    expect(result).toBe(poster)
    expect(drawImage).toHaveBeenCalledWith(bitmap, 0, 0)
    expect(createdCanvas?.width).toBe(0)
    expect(createdCanvas?.height).toBe(0)
    expect(close).toHaveBeenCalledOnce()
  })

  it('resets the canvas and closes the bitmap when 2D context is unavailable', async () => {
    const close = vi.fn()
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue({ width: 32, height: 24, close }))

    const origCreateElement = document.createElement.bind(document)
    let createdCanvas: HTMLCanvasElement | undefined
    vi.spyOn(document, 'createElement').mockImplementation((tagName: string) => {
      const el = origCreateElement(tagName)
      if (tagName === 'canvas') {
        createdCanvas = el as HTMLCanvasElement
        vi.spyOn(createdCanvas, 'getContext').mockReturnValue(null)
      }
      return el
    })

    expect(await renderRasterPosterBlob(new Blob([
      new Uint8Array([1]),
    ]))).toBeNull()
    expect(createdCanvas?.width).toBe(0)
    expect(createdCanvas?.height).toBe(0)
    expect(close).toHaveBeenCalledOnce()
  })
})

describe('useManagedImageUrl', () => {
  it('creates an object URL for direct blobs and revokes it on cleanup', () => {
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:direct-1')
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})

    let dispose!: () => void
    let readUrl!: () => string | undefined
    let readFailed!: () => boolean
    createRoot((d) => {
      dispose = d
      const [req] = createSignal<ManagedBlobRequest | undefined>({
        blob: new Blob([
          new Uint8Array([1, 2, 3]),
        ], { type: 'image/png' }),
        posterOnly: false,
      })
      const state = useManagedImageUrl(req)
      readUrl = state.url
      readFailed = state.failed
    })

    expect(readUrl()).toBe('blob:direct-1')
    expect(readFailed()).toBe(false)
    expect(createObjectURL).toHaveBeenCalledOnce()

    dispose()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:direct-1')
  })

  it('marks failed when request is empty and emptyFailed is true', () => {
    let dispose!: () => void
    let readFailed!: () => boolean
    createRoot((d) => {
      dispose = d
      const state = useManagedImageUrl(() => undefined, {
        emptyFailed: () => true,
      })
      readFailed = state.failed
    })

    expect(readFailed()).toBe(true)
    dispose()
  })

  it('discards stale poster results after disposal without leaking an object URL', async () => {
    let resolveBitmap!: (value: ImageBitmap) => void
    const close = vi.fn()
    vi.stubGlobal('createImageBitmap', vi.fn(() => new Promise<ImageBitmap>((resolve) => {
      resolveBitmap = resolve
    })))
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:stale-poster')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})

    const origCreateElement = document.createElement.bind(document)
    vi.spyOn(document, 'createElement').mockImplementation((tagName: string) => {
      const el = origCreateElement(tagName)
      if (tagName === 'canvas') {
        const canvas = el as HTMLCanvasElement
        vi.spyOn(canvas, 'getContext').mockReturnValue({
          drawImage: vi.fn(),
        } as unknown as CanvasRenderingContext2D)
        vi.spyOn(canvas, 'toBlob').mockImplementation(cb => cb(new Blob([
          new Uint8Array([1]),
        ])))
      }
      return el
    })

    let dispose!: () => void
    let readLoading!: () => boolean
    createRoot((d) => {
      dispose = d
      const state = useManagedImageUrl(() => ({
        blob: new Blob([
          new Uint8Array([1, 2]),
        ], { type: 'image/gif' }),
        posterOnly: true,
      }))
      readLoading = state.loading
    })

    expect(readLoading()).toBe(true)
    dispose()

    resolveBitmap({ width: 16, height: 16, close } as unknown as ImageBitmap)
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()

    expect(createObjectURL).not.toHaveBeenCalled()
    expect(close).toHaveBeenCalledOnce()
  })

  it('keeps the previous poster URL visible while decoding the next revision poster and swaps cleanly', async () => {
    const resolvers: Array<(value: ImageBitmap) => void> = []
    vi.stubGlobal('createImageBitmap', vi.fn(() => new Promise<ImageBitmap>((resolve) => {
      resolvers.push(resolve)
    })))
    const createObjectURL = vi.spyOn(URL, 'createObjectURL')
      .mockReturnValueOnce('blob:poster-1')
      .mockReturnValueOnce('blob:poster-2')
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})

    const origCreateElement = document.createElement.bind(document)
    vi.spyOn(document, 'createElement').mockImplementation((tagName: string) => {
      const el = origCreateElement(tagName)
      if (tagName === 'canvas') {
        const canvas = el as HTMLCanvasElement
        vi.spyOn(canvas, 'getContext').mockReturnValue({
          drawImage: vi.fn(),
        } as unknown as CanvasRenderingContext2D)
        vi.spyOn(canvas, 'toBlob').mockImplementation(cb => cb(new Blob([
          new Uint8Array([1]),
        ])))
      }
      return el
    })

    const [req, setReq] = createSignal<ManagedBlobRequest | undefined>({
      blob: new Blob([
        new Uint8Array([1]),
      ], { type: 'image/gif' }),
      posterOnly: true,
    })
    let dispose!: () => void
    let readUrl!: () => string | undefined
    let readLoading!: () => boolean
    createRoot((d) => {
      dispose = d
      const state = useManagedImageUrl(req)
      readUrl = state.url
      readLoading = state.loading
    })

    resolvers[0]!({
      width: 16,
      height: 16,
      close: vi.fn(),
    } as unknown as ImageBitmap)
    await vi.waitFor(() => expect(readUrl()).toBe('blob:poster-1'))

    // Switching to another poster keeps blob:poster-1 mounted until blob:poster-2 is decoded.
    setReq({
      blob: new Blob([
        new Uint8Array([2]),
      ], { type: 'image/gif' }),
      posterOnly: true,
    })
    expect(readLoading()).toBe(true)
    expect(readUrl()).toBe('blob:poster-1')
    expect(revokeObjectURL).not.toHaveBeenCalled()

    resolvers[1]!({
      width: 16,
      height: 16,
      close: vi.fn(),
    } as unknown as ImageBitmap)
    await vi.waitFor(() => expect(readUrl()).toBe('blob:poster-2'))
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith('blob:poster-1')
    expect(createObjectURL).toHaveBeenCalledTimes(2)

    dispose()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:poster-2')
  })

  it('swaps static blob URLs without an undefined gap, immediately revokes playing animations when pausing, and clears stale URLs on poster decode failure', async () => {
    const resolvers: Array<{ resolve: (value: ImageBitmap) => void, reject: (err: unknown) => void }> = []
    vi.stubGlobal('createImageBitmap', vi.fn(() => new Promise<ImageBitmap>((resolve, reject) => {
      resolvers.push({ resolve, reject })
    })))
    vi.spyOn(URL, 'createObjectURL')
      .mockReturnValueOnce('blob:static-1')
      .mockReturnValueOnce('blob:static-2')
      .mockReturnValueOnce('blob:poster-after-pause')
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})

    const origCreateElement = document.createElement.bind(document)
    vi.spyOn(document, 'createElement').mockImplementation((tagName: string) => {
      const el = origCreateElement(tagName)
      if (tagName === 'canvas') {
        const canvas = el as HTMLCanvasElement
        vi.spyOn(canvas, 'getContext').mockReturnValue({
          drawImage: vi.fn(),
        } as unknown as CanvasRenderingContext2D)
        vi.spyOn(canvas, 'toBlob').mockImplementation(cb => cb(new Blob([
          new Uint8Array([1]),
        ])))
      }
      return el
    })

    const [req, setReq] = createSignal<ManagedBlobRequest | undefined>({
      blob: new Blob([
        new Uint8Array([1]),
      ], { type: 'image/png' }),
      posterOnly: false,
    })
    const observedUrls: Array<string | undefined> = []
    let dispose!: () => void
    let readUrl!: () => string | undefined
    let readFailed!: () => boolean
    createRoot((d) => {
      dispose = d
      const state = useManagedImageUrl(req)
      readUrl = state.url
      readFailed = state.failed
      // Record every URL emission to prove static->static never emits undefined in between.
      createEffect(() => {
        observedUrls.push(state.url())
      })
    })

    expect(readUrl()).toBe('blob:static-1')

    // Static -> static swaps directly without emitting undefined.
    setReq({
      blob: new Blob([
        new Uint8Array([2]),
      ], { type: 'image/png' }),
      posterOnly: false,
    })
    expect(readUrl()).toBe('blob:static-2')
    expect(observedUrls).toEqual(['blob:static-1', 'blob:static-2'])
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith('blob:static-1')

    // Playing (posterOnly: false) -> paused (posterOnly: true) revokes the playing URL immediately.
    setReq({
      blob: new Blob([
        new Uint8Array([3]),
      ], { type: 'image/gif' }),
      posterOnly: true,
    })
    expect(readUrl()).toBeUndefined()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:static-2')

    resolvers[0]!.resolve({
      width: 16,
      height: 16,
      close: vi.fn(),
    } as unknown as ImageBitmap)
    await vi.waitFor(() => expect(readUrl()).toBe('blob:poster-after-pause'))

    // Poster -> poster where decoding fails clears and revokes the stale previous poster.
    setReq({
      blob: new Blob([
        new Uint8Array([4]),
      ], { type: 'image/gif' }),
      posterOnly: true,
    })
    expect(readUrl()).toBe('blob:poster-after-pause')
    resolvers[1]!.reject(new Error('corrupt frame'))
    await vi.waitFor(() => expect(readFailed()).toBe(true))
    expect(readUrl()).toBeUndefined()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:poster-after-pause')

    dispose()
  })
})
