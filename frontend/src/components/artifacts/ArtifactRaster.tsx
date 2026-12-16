import type { JSX } from 'solid-js'
import type { InspectedArtifactRaster } from './artifactRasterSource'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { Size2D, ZoomMode } from '~/components/common/panZoomMath'
import ExternalLink from 'lucide-solid/icons/external-link'
import Pause from 'lucide-solid/icons/pause'
import Play from 'lucide-solid/icons/play'
import { createEffect, createMemo, createUniqueId, onCleanup, Show } from 'solid-js'
import { useRenderReadiness, useReplacingReadiness } from '~/components/chat/renderReadiness'
import { Icon } from '~/components/common/Icon'
import { PanZoomViewport } from '~/components/common/PanZoomViewport'
import * as panZoomStyles from '~/components/common/PanZoomViewport.css'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { usePrefersReducedMotion } from '~/lib/prefersReducedMotion'
import { blobBytes, useManagedImageUrl } from './artifactRasterUrl'
import { artifactPanZoomInline, artifactPanZoomTab } from './artifacts.css'
import { createArtifactViewState } from './artifactViewState'

export function AnimationPlaybackLimit() {
  return <p role="status">Animation exceeds the playback limit.</p>
}

export interface ArtifactRasterView {
  state: { rasterZoom: ZoomMode }
  setState: (key: 'rasterZoom', value: ZoomMode) => void
  playback: ReturnType<typeof createArtifactViewState>['playback']
}

export function ArtifactRaster(props: {
  source: InspectedArtifactRaster | undefined
  title: string
  visible: boolean
  inline?: boolean | undefined
  view?: ArtifactRasterView | undefined
  openImage?: (() => void) | undefined
  readiness?: RenderReadiness | undefined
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
  const playing = createMemo(() => preview()?.canPlay === true && !reducedMotion() && view().playback.owns(owner))
  createEffect(() => {
    const current = view().playback
    const source = preview()
    if (!source?.canPlay || reducedMotion())
      current.release(owner)
    onCleanup(() => current.release(owner))
  })
  const imageRequest = createMemo(() => {
    const source = preview()
    if (!source)
      return undefined
    return {
      blob: new Blob([
        blobBytes(source.bytes),
      ], { type: source.mediaType }),
      posterOnly: source.animated && !playing(),
    }
  })
  const { url, loading, failed, setFailed } = useManagedImageUrl(imageRequest, { emptyFailed: visible })
  useRenderReadiness(() => ({ readiness: props.readiness }), () => visible() && !failed() && url() === undefined)
  useReplacingReadiness(() => ({ readiness: props.readiness }), () => visible() && !failed() && url() !== undefined && loading())
  const zoom = () => view().state.rasterZoom
  const setZoom = (value: ZoomMode) => view().setState('rasterZoom', value)

  const contentSize = createMemo<Size2D | null>(() => {
    const dims = preview()?.dimensions
    if (!dims || dims.width <= 0 || dims.height <= 0)
      return null
    return { w: dims.width, h: dims.height }
  })

  const hasExtraActions = () => Boolean(props.openImage) || animated()

  const extraActions = () => hasExtraActions()
    ? (
        <>
          <Show when={props.openImage}>
            <button type="button" class={panZoomStyles.toolbarTextButton} onClick={() => props.openImage?.()}>
              <Icon icon={ExternalLink} size="xs" aria-hidden="true" />
              <span>Open image</span>
            </button>
          </Show>
          <Show when={animated()}>
            <button
              type="button"
              class={panZoomStyles.toolbarTextButton}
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
        </>
      )
    : undefined

  return (
    <>
      <Show when={failed()}><p role="status">Image preview is unavailable.</p></Show>
      <Show
        when={failed()
          ? undefined
          : url()}
        fallback={(
          <Show when={props.inline && !failed()}>
            <div class={artifactPanZoomInline} aria-hidden="true" />
          </Show>
        )}
      >
        {imageUrl => (
          <PanZoomViewport
            contentSize={contentSize()}
            zoom={zoom()}
            onZoomChange={setZoom}
            inline={props.inline}
            checkerboard
            extraActions={extraActions()}
            class={props.inline
              ? artifactPanZoomInline
              : artifactPanZoomTab}
          >
            <img
              src={imageUrl()}
              alt={props.title}
              class={panZoomStyles.imageFrame}
              draggable={false}
              style={contentSize()
                ? {
                    width: `${contentSize()!.w}px`,
                    height: `${contentSize()!.h}px`,
                  }
                : {
                    'max-width': '100%',
                    'max-height': '100%',
                    'object-fit': 'contain',
                  }}
              onError={() => setFailed(true)}
            />
          </PanZoomViewport>
        )}
      </Show>
      <Show when={animated() && !preview()?.canPlay}>
        <AnimationPlaybackLimit />
      </Show>
    </>
  )
}
