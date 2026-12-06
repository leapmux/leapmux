import type { JSX } from 'solid-js'
import type { InspectedArtifactRaster } from './artifactRasterSource'
import ExternalLink from 'lucide-solid/icons/external-link'
import Pause from 'lucide-solid/icons/pause'
import Play from 'lucide-solid/icons/play'
import ZoomIn from 'lucide-solid/icons/zoom-in'
import ZoomOut from 'lucide-solid/icons/zoom-out'
import { createEffect, createMemo, createSignal, createUniqueId, onCleanup, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { usePrefersReducedMotion } from '~/lib/prefersReducedMotion'
import { withinRasterLimits } from './artifactRasterSource'
import { artifactActionOutline, artifactImage, artifactImageSurface, artifactScroll, artifactToolbar, artifactToolbarMeta } from './artifacts.css'
import { createArtifactViewState } from './artifactViewState'

export function ArtifactRaster(props: {
  source: InspectedArtifactRaster | undefined
  title: string
  visible: boolean
  view?: ReturnType<typeof createArtifactViewState> | undefined
  openImage?: (() => void) | undefined
}): JSX.Element {
  const localView = createArtifactViewState()
  const view = () => props.view ?? localView
  const owner = createUniqueId()
  const documentVisible = useDocumentVisibility()
  const reducedMotion = usePrefersReducedMotion()
  const visible = createMemo(() => props.visible && documentVisible())
  const preview = createMemo(() => visible()
    ? props.source
    : undefined)
  const animated = () => preview()?.animated === true
  const [url, setUrl] = createSignal<string>()
  const playing = createMemo(() => preview()?.canPlay === true && !reducedMotion() && view().playback.owns(owner))
  createEffect(() => {
    const current = view().playback
    const source = preview()
    if (!source?.canPlay || reducedMotion())
      current.release(owner)
    onCleanup(() => current.release(owner))
  })
  const [failed, setFailed] = createSignal(false)
  const zoom = () => view().state.rasterZoom
  const setZoom = (value: number) => view().setState('rasterZoom', value)

  createEffect(() => {
    const source = preview()
    setUrl(undefined)
    setFailed(false)
    if (source === undefined) {
      setFailed(visible())
      return
    }
    const bytes = source.bytes.buffer instanceof ArrayBuffer
      ? new Uint8Array(source.bytes.buffer, source.bytes.byteOffset, source.bytes.byteLength)
      : source.bytes.slice()
    const blob = new Blob([bytes], { type: source.mediaType })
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
          <div class={`${artifactScroll} ${artifactImageSurface}`}>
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
        <button type="button" class={artifactActionOutline} disabled={zoom() <= 1} onClick={() => setZoom(Math.max(1, zoom() - 0.5))}>
          <Icon icon={ZoomOut} size="xs" aria-hidden="true" />
          <span>Zoom out</span>
        </button>
        <button type="button" class={artifactActionOutline} disabled={zoom() >= 3} onClick={() => setZoom(Math.min(3, zoom() + 0.5))}>
          <Icon icon={ZoomIn} size="xs" aria-hidden="true" />
          <span>Zoom in</span>
        </button>
        <Show when={url()}>
          <span class={artifactToolbarMeta}>{`${Math.round(zoom() * 100)}%`}</span>
        </Show>
        <Show when={props.openImage}>
          <button type="button" class={artifactActionOutline} onClick={() => props.openImage?.()}>
            <Icon icon={ExternalLink} size="xs" aria-hidden="true" />
            <span>Open image</span>
          </button>
        </Show>
        <Show when={animated() && !preview()?.canPlay}>
          <p role="status">Animation exceeds the playback limit.</p>
        </Show>
        <Show when={animated()}>
          <button
            type="button"
            class={artifactActionOutline}
            disabled={!url() || failed() || !preview()?.canPlay || reducedMotion()}
            onClick={() => {
              if (playing())
                view().playback.release(owner)
              else
                view().playback.claim(owner)
            }}
          >
            <Icon
              icon={playing()
                ? Pause
                : Play}
              size="xs"
              aria-hidden="true"
            />
            <span>
              {playing()
                ? 'Pause'
                : 'Play'}
            </span>
          </button>
        </Show>
      </div>
    </>
  )
}
