import type { JSX } from 'solid-js'
import { createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { MAX_ARTIFACT_RASTER_DIMENSION, MAX_ARTIFACT_RASTER_PIXELS, MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { sniffImageDimensionsFromBytes } from '~/lib/imageDimensions'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { artifactImage, artifactScroll, artifactToolbar } from './artifacts.css'

const rasterMediaTypes = new Set([
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
])

/** The PNG animation control chunk precedes the first image data chunk. */
function pngAnimation(bytes: Uint8Array): boolean | undefined {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  for (let offset = 8; offset + 12 <= view.byteLength;) {
    const size = view.getUint32(offset)
    const tag = view.getUint32(offset + 4)
    const next = offset + 12 + size
    if (next > view.byteLength)
      break
    if (tag === 0x6163_544C) { // acTL
      return size === 8 && view.getUint32(offset + 8) > 0
        ? true
        : undefined
    }
    if (tag === 0x4944_4154) // IDAT
      return false
    offset = next
  }
  return undefined
}

function withinRasterLimits(width: number, height: number): boolean {
  return width >= 1 && height >= 1 && width <= MAX_ARTIFACT_RASTER_DIMENSION
    && height <= MAX_ARTIFACT_RASTER_DIMENSION && width * height <= MAX_ARTIFACT_RASTER_PIXELS
}

function inspectRaster(bytes: Uint8Array<ArrayBuffer>, mediaType: string) {
  if (bytes.byteLength > MAX_ARTIFACT_SOURCE_BYTES || !rasterMediaTypes.has(mediaType))
    return undefined
  const dimensions = sniffImageDimensionsFromBytes(bytes)
  if (dimensions === null || !withinRasterLimits(dimensions.width, dimensions.height))
    return undefined
  const animated = mediaType === 'image/png'
    ? pngAnimation(bytes)
    : mediaType === 'image/gif' || mediaType === 'image/webp'
  return animated === undefined
    ? undefined
    : {
        bytes,
        mediaType,
        dimensions,
        animated,
      }
}

type RasterPreview = NonNullable<ReturnType<typeof inspectRaster>>

export function ArtifactRaster(props: {
  bytes: Uint8Array<ArrayBuffer>
  mediaType: string
  title: string
  visible: boolean
}): JSX.Element {
  const preview = createMemo(() => props.visible
    ? inspectRaster(props.bytes, props.mediaType)
    : undefined)
  const animated = () => preview()?.animated === true
  const [url, setUrl] = createSignal<string>()
  const [playingPreview, setPlayingPreview] = createSignal<RasterPreview>()
  const playing = () => preview() !== undefined && playingPreview() === preview()
  const [failed, setFailed] = createSignal(false)
  const [zoom, setZoom] = createSignal(1)

  createEffect(() => {
    const source = preview()
    setUrl(undefined)
    setFailed(false)
    if (source === undefined) {
      setPlayingPreview(undefined)
      setFailed(props.visible)
      return
    }
    const blob = new Blob([source.bytes], { type: source.mediaType })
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
    if (!source.animated || playing()) {
      paint(blob)
      return
    }
    if (typeof createImageBitmap !== 'function') {
      setFailed(true)
      return
    }
    void createImageBitmap(blob).then((image) => {
      try {
        if (!active)
          return
        if (!withinRasterLimits(image.width, image.height)) {
          setFailed(true)
          return
        }
        const canvas = document.createElement('canvas')
        canvas.width = image.width
        canvas.height = image.height
        const ctx = canvas.getContext('2d')
        if (ctx === null) {
          setFailed(true)
          return
        }
        ctx.drawImage(image, 0, 0)
        canvas.toBlob((poster) => {
          if (active && poster === null)
            setFailed(true)
          else if (poster !== null)
            paint(poster)
        })
      }
      finally {
        image.close()
      }
    }).catch(() => {
      if (active)
        setFailed(true)
    })
  })

  return (
    <>
      <Show when={failed()}><p role="status">Image preview is unavailable.</p></Show>
      <Show when={url()}>
        {imageUrl => (
          <div class={artifactScroll}>
            <img
              class={artifactImage}
              src={imageUrl()}
              alt={props.title}
              width={preview()?.dimensions.width}
              height={preview()?.dimensions.height}
              onError={() => setFailed(true)}
              style={zoom() === 1
                ? undefined
                : { 'width': `${zoom() * 100}%`, 'max-width': 'none', 'max-height': 'none' }}
            />
          </div>
        )}
      </Show>
      <div class={artifactToolbar}>
        <button type="button" disabled={zoom() <= 1} onClick={() => setZoom(value => Math.max(1, value - 0.5))}>Zoom out</button>
        <button type="button" disabled={zoom() >= 3} onClick={() => setZoom(value => Math.min(3, value + 0.5))}>Zoom in</button>
        <Show when={animated()}>
          <button
            type="button"
            disabled={!url() || failed() || prefersReducedMotion()}
            onClick={() => {
              setPlayingPreview(playing()
                ? undefined
                : preview())
            }}
          >
            {playing()
              ? 'Pause'
              : 'Play'}
          </button>
        </Show>
      </div>
    </>
  )
}
