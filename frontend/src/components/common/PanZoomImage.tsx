import type { JSX } from 'solid-js'
import type { Size2D, ZoomMode } from './panZoomMath'
import { createMemo, createRenderEffect, createSignal, onCleanup, Show } from 'solid-js'
import { PanZoomViewport } from './PanZoomViewport'
import * as panZoomStyles from './PanZoomViewport.css'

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
  inline?: boolean | undefined
  class?: string | undefined
  onError?: (() => void) | undefined
}

const CSS_LENGTH_TO_PX: Readonly<Record<string, number>> = {
  px: 1,
  in: 96,
  cm: 96 / 2.54,
  mm: 96 / 25.4,
  q: 96 / 101.6,
  pc: 16,
  pt: 96 / 72,
}

const CSS_ABS_LENGTH_RE = /^\s*(\+?(?:\d+(?:\.\d+)?|\.\d+)(?:e[+-]?\d+)?)(px|pt|pc|in|cm|mm|q)?\s*$/i

function parsePositiveCssPx(raw: string | null): number | null {
  if (!raw)
    return null
  const match = CSS_ABS_LENGTH_RE.exec(raw)
  if (!match)
    return null
  const value = Number(match[1])
  const factor = CSS_LENGTH_TO_PX[(match[2] ?? 'px').toLowerCase()]
  if (factor === undefined)
    return null
  const px = value * factor
  return Number.isFinite(px) && px > 0
    ? px
    : null
}

function parseSvgViewBox(raw: string | null): Size2D | null {
  if (!raw)
    return null
  const parts = raw.trim().split(/[\s,]+/).map(Number)
  const vbWidth = parts[2]
  const vbHeight = parts[3]
  if (parts.length !== 4 || !parts.every(Number.isFinite) || vbWidth === undefined || vbHeight === undefined || vbWidth <= 0 || vbHeight <= 0)
    return null
  return { w: vbWidth, h: vbHeight }
}

/**
 * Extracts fallback intrinsic dimensions from the root `<svg>` element when an
 * `<img>` reports zero natural dimensions. Uses an unattached XML `DOMParser`
 * document so untrusted SVG bytes never execute scripts or mount into the page.
 */
function parseSvgIntrinsicSize(content: Uint8Array): Size2D | null {
  const markup = new TextDecoder('utf-8', { fatal: false }).decode(content)
  const doc = new DOMParser().parseFromString(markup, 'image/svg+xml')
  const root = doc.documentElement
  if (
    !root
    || root.localName !== 'svg'
    || (root.namespaceURI !== null && root.namespaceURI !== 'http://www.w3.org/2000/svg')
    || doc.getElementsByTagNameNS('http://www.mozilla.org/newlayout/xml/parsererror.xml', 'parsererror').length > 0
  ) {
    return null
  }
  const widthPx = parsePositiveCssPx(root.getAttribute('width'))
  const heightPx = parsePositiveCssPx(root.getAttribute('height'))
  if (widthPx !== null && heightPx !== null)
    return { w: widthPx, h: heightPx }
  const viewBox = parseSvgViewBox(root.getAttribute('viewBox'))
  if (!viewBox)
    return null
  if (widthPx !== null)
    return { w: widthPx, h: widthPx * (viewBox.h / viewBox.w) }
  if (heightPx !== null)
    return { w: heightPx * (viewBox.w / viewBox.h), h: heightPx }
  return viewBox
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
        inline={props.inline}
        checkerboard
        class={props.class}
      >
        <img
          src={blobUrl()}
          alt={props.name || 'Image'}
          class={panZoomStyles.imageFrame}
          draggable={false}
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
