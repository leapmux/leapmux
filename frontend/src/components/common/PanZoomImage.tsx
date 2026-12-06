import type { JSX } from 'solid-js'
import type { Size2D, ZoomMode } from './panZoomMath'
import { createMemo, createRenderEffect, createSignal, onCleanup, Show } from 'solid-js'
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
  class?: string | undefined
  onError?: (() => void) | undefined
}

const SVG_OPEN_TAG_RE = /<svg\b([^>]*)>/i
const VIEWBOX_ATTR_RE = /\bviewBox\s*=\s*(?:"([^"]+)"|'([^']+)')/i
const WIDTH_ATTR_RE = /\bwidth\s*=\s*(?:"([^"]+)"|'([^']+)')/i
const HEIGHT_ATTR_RE = /\bheight\s*=\s*(?:"([^"]+)"|'([^']+)')/i

function parsePositivePx(raw: string | undefined): number | null {
  if (!raw)
    return null
  const match = /^\s*(\d+(?:\.\d+)?)(?:px)?\s*$/i.exec(raw)
  if (!match)
    return null
  const value = Number(match[1])
  return Number.isFinite(value) && value > 0
    ? value
    : null
}

/**
 * Extracts fallback intrinsic dimensions from an SVG root tag's `viewBox` (or
 * unitless/px `width`/`height`) when an `<img>` reports zero natural dimensions.
 * Operates strictly on decoded UTF-8 text without touching the DOM.
 */
function parseSvgIntrinsicSize(content: Uint8Array): Size2D | null {
  const head = new TextDecoder('utf-8', { fatal: false }).decode(content.subarray(0, 8192))
  const tagMatch = SVG_OPEN_TAG_RE.exec(head)
  if (!tagMatch)
    return null
  const attrs = tagMatch[1] ?? ''
  const viewBoxMatch = VIEWBOX_ATTR_RE.exec(attrs)
  const viewBoxRaw = viewBoxMatch?.[1] ?? viewBoxMatch?.[2]
  if (viewBoxRaw) {
    const parts = viewBoxRaw.trim().split(/[\s,]+/).map(Number)
    if (parts.length === 4 && parts.every(Number.isFinite) && parts[2]! > 0 && parts[3]! > 0)
      return { w: parts[2]!, h: parts[3]! }
  }
  const widthMatch = WIDTH_ATTR_RE.exec(attrs)
  const heightMatch = HEIGHT_ATTR_RE.exec(attrs)
  const w = parsePositivePx(widthMatch?.[1] ?? widthMatch?.[2])
  const h = parsePositivePx(heightMatch?.[1] ?? heightMatch?.[2])
  if (w !== null && h !== null)
    return { w, h }
  return null
}

/**
 * Shared zoomable image pane backed by {@link PanZoomViewport}. Owns object URL
 * creation/revocation, natural-dimension tracking, and checkerboard backdrop.
 */
export function PanZoomImage(props: PanZoomImageProps): JSX.Element {
  const [naturalSize, setNaturalSize] = createSignal<Size2D | null>(null)
  const [failed, setFailed] = createSignal(false)

  const blobUrl = createMemo<string>((prev) => {
    if (prev !== undefined)
      URL.revokeObjectURL(prev)
    const blob = new Blob([props.content as BlobPart], { type: props.mimeType })
    return URL.createObjectURL(blob)
  })

  createRenderEffect(() => {
    blobUrl()
    setNaturalSize(null)
    setFailed(false)
  })

  onCleanup(() => {
    URL.revokeObjectURL(blobUrl())
  })

  const handleLoad: JSX.EventHandler<HTMLImageElement, Event> = (e) => {
    const img = e.currentTarget
    if (img.naturalWidth > 0 && img.naturalHeight > 0)
      setNaturalSize({ w: img.naturalWidth, h: img.naturalHeight })
    else if (props.mimeType === 'image/svg+xml')
      setNaturalSize(parseSvgIntrinsicSize(props.content))
    else
      setNaturalSize(null)
  }

  const handleError = () => {
    setFailed(true)
    props.onError?.()
  }

  return (
    <Show
      when={!failed()}
      fallback={<p role="status">Image preview is unavailable.</p>}
    >
      <PanZoomViewport
        contentSize={naturalSize()}
        zoom={props.zoom}
        onZoomChange={props.onZoomChange}
        class={props.class}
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
          onError={handleError}
        />
      </PanZoomViewport>
    </Show>
  )
}
