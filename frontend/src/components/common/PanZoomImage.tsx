import type { JSX } from 'solid-js'
import type { Size2D, ZoomMode } from './panZoomMath'
import { createMemo, createRenderEffect, createSignal, onCleanup } from 'solid-js'
import { PanZoomViewport } from './PanZoomViewport'
import * as styles from './PanZoomViewport.css'

export interface PanZoomImageProps {
  content: Uint8Array
  /**
   * MIME type of `content`, for the blob this pane renders.
   *
   * Always rendered inside an ordinary `<img>` (never inline `<svg>`), so
   * untrusted `.svg` files stay isolated from page scripts and styles.
   */
  mimeType: string
  /** Display name, used as the `alt` text. */
  name: string
  zoom?: ZoomMode | undefined
  onZoomChange?: ((mode: ZoomMode) => void) | undefined
}

/**
 * Shared zoomable image pane backed by {@link PanZoomViewport}. Owns object URL
 * creation/revocation, natural-dimension tracking, and checkerboard backdrop.
 */
export function PanZoomImage(props: PanZoomImageProps): JSX.Element {
  const [internalZoom, setInternalZoom] = createSignal<ZoomMode>('fit')
  const [naturalSize, setNaturalSize] = createSignal<Size2D | null>(null)

  const activeZoom = () => props.zoom ?? internalZoom()
  const handleZoomChange = (mode: ZoomMode) => {
    if (props.onZoomChange)
      props.onZoomChange(mode)
    else
      setInternalZoom(mode)
  }

  const blobUrl = createMemo<string>((prev) => {
    if (prev !== undefined)
      URL.revokeObjectURL(prev)
    const blob = new Blob([props.content as BlobPart], { type: props.mimeType })
    return URL.createObjectURL(blob)
  })

  createRenderEffect(() => {
    blobUrl()
    setNaturalSize(null)
  })

  onCleanup(() => {
    URL.revokeObjectURL(blobUrl())
  })

  const handleLoad: JSX.EventHandler<HTMLImageElement, Event> = (e) => {
    const img = e.currentTarget
    if (img.naturalWidth > 0 && img.naturalHeight > 0)
      setNaturalSize({ w: img.naturalWidth, h: img.naturalHeight })
    else
      setNaturalSize(null)
  }

  return (
    <PanZoomViewport
      contentSize={naturalSize()}
      zoom={activeZoom()}
      onZoomChange={handleZoomChange}
    >
      <img
        src={blobUrl()}
        alt={props.name || 'Image'}
        draggable={false}
        class={styles.imageCheckerboard}
        style={naturalSize()
          ? {
              width: `${naturalSize()!.w}px`,
              height: `${naturalSize()!.h}px`,
            }
          : {
              'max-width': '100%',
              'max-height': '100%',
              'object-fit': 'contain',
            }}
        onLoad={handleLoad}
      />
    </PanZoomViewport>
  )
}
