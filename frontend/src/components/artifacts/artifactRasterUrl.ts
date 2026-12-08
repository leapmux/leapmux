import { createEffect, createSignal, onCleanup } from 'solid-js'
import { withinRasterLimits } from './artifactRasterSource'

/**
 * Return a `Uint8Array<ArrayBuffer>` view over `bytes` suitable for `Blob`
 * construction without copying an already-`ArrayBuffer`-backed subarray.
 */
export function blobBytes(bytes: Uint8Array): Uint8Array<ArrayBuffer> {
  return bytes.buffer instanceof ArrayBuffer
    ? new Uint8Array(bytes.buffer, bytes.byteOffset, bytes.byteLength)
    : bytes.slice()
}

/**
 * Decode a single static poster frame from `blob` onto an off-screen canvas
 * and release the canvas backing store immediately once `toBlob` finishes.
 * Returns `null` when decoding is unavailable, exceeds raster limits, or fails.
 */
export async function renderRasterPosterBlob(blob: Blob): Promise<Blob | null> {
  if (typeof createImageBitmap !== 'function')
    return null
  let image: ImageBitmap
  try {
    image = await createImageBitmap(blob)
  }
  catch {
    return null
  }
  try {
    if (!withinRasterLimits(image.width, image.height))
      return null
    const canvas = document.createElement('canvas')
    canvas.width = image.width
    canvas.height = image.height
    const ctx = canvas.getContext('2d')
    if (ctx === null) {
      canvas.width = 0
      canvas.height = 0
      return null
    }
    ctx.drawImage(image, 0, 0)
    return await new Promise<Blob | null>((resolve) => {
      canvas.toBlob((poster) => {
        canvas.width = 0
        canvas.height = 0
        resolve(poster)
      })
    })
  }
  catch {
    return null
  }
  finally {
    image.close()
  }
}

export interface ManagedBlobRequest {
  blob: Blob
  posterOnly: boolean
}

/**
 * Manage a reactive object URL for an image `Blob`, extracting a static poster
 * frame when `posterOnly` is true and revoking every created URL on cleanup.
 */
export function useManagedImageUrl(
  request: () => ManagedBlobRequest | undefined,
  opts?: {
    emptyFailed?: () => boolean
  },
) {
  const [url, setUrl] = createSignal<string>()
  const [loading, setLoading] = createSignal(false)
  const [failed, setFailed] = createSignal(false)

  createEffect(() => {
    const next = request()
    setUrl(undefined)
    setLoading(false)
    setFailed(false)
    if (!next) {
      if (opts?.emptyFailed?.())
        setFailed(true)
      return
    }
    let ownedURL: string | undefined
    let active = true
    const paint = (result: Blob) => {
      if (active) {
        ownedURL = URL.createObjectURL(result)
        setUrl(ownedURL)
      }
    }
    onCleanup(() => {
      active = false
      if (ownedURL !== undefined)
        URL.revokeObjectURL(ownedURL)
    })

    if (!next.posterOnly) {
      paint(next.blob)
      return
    }

    if (typeof createImageBitmap !== 'function') {
      setFailed(true)
      return
    }
    setLoading(true)
    void renderRasterPosterBlob(next.blob).then((poster) => {
      if (!active)
        return
      setLoading(false)
      if (poster === null)
        setFailed(true)
      else
        paint(poster)
    })
  })

  return {
    url,
    setUrl,
    loading,
    failed,
    setFailed,
  }
}
