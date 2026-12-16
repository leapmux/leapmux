import { batch, createEffect, createSignal, onCleanup } from 'solid-js'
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
  let currentOwnedURL: string | undefined
  let currentOwnedPosterOnly = false

  const replaceOwnedURL = (nextURL: string | undefined, posterOnly = false) => {
    const previousURL = currentOwnedURL
    currentOwnedURL = nextURL
    currentOwnedPosterOnly = posterOnly
    setUrl(nextURL)
    if (previousURL !== undefined && previousURL !== nextURL)
      URL.revokeObjectURL(previousURL)
  }

  onCleanup(() => {
    if (currentOwnedURL !== undefined) {
      URL.revokeObjectURL(currentOwnedURL)
      currentOwnedURL = undefined
    }
  })

  createEffect(() => {
    const next = request()
    if (!next) {
      batch(() => {
        replaceOwnedURL(undefined)
        setLoading(false)
        setFailed(Boolean(opts?.emptyFailed?.()))
      })
      return
    }

    if (!next.posterOnly) {
      const nextURL = URL.createObjectURL(next.blob)
      batch(() => {
        replaceOwnedURL(nextURL, false)
        setLoading(false)
        setFailed(false)
      })
      return
    }

    if (typeof createImageBitmap !== 'function') {
      batch(() => {
        replaceOwnedURL(undefined)
        setLoading(false)
        setFailed(true)
      })
      return
    }
    let active = true
    onCleanup(() => {
      active = false
    })
    batch(() => {
      // Stop an active animation immediately when pausing or honoring reduced motion,
      // while keeping an existing static/poster frame visible across revision switches.
      if (currentOwnedURL !== undefined && !currentOwnedPosterOnly)
        replaceOwnedURL(undefined)
      setLoading(true)
      setFailed(false)
    })
    void renderRasterPosterBlob(next.blob).then((poster) => {
      if (!active)
        return
      if (poster === null) {
        batch(() => {
          replaceOwnedURL(undefined)
          setLoading(false)
          setFailed(true)
        })
        return
      }
      const nextURL = URL.createObjectURL(poster)
      batch(() => {
        replaceOwnedURL(nextURL, true)
        setLoading(false)
        setFailed(false)
      })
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
