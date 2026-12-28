import type { JSX } from 'solid-js'
import type { InspectedArtifactRaster } from './artifactRasterSource'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { PanState } from '~/components/common/panZoomController'
import type { Size2D, ZoomMode } from '~/components/common/panZoomMath'
import { createMemo, Show } from 'solid-js'
import { useRenderReadiness, useReplacingReadiness } from '~/components/chat/renderReadiness'
import { ImageViewerActions } from '~/components/common/ImageViewerActions'
import { PanZoomViewport } from '~/components/common/PanZoomViewport'
import * as panZoomStyles from '~/components/common/PanZoomViewport.css'
import { ViewerActions } from '~/components/common/viewerActions'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { blobBytes, useManagedImageUrl } from './artifactRasterUrl'
import { artifactPanZoomInline, artifactPanZoomTab } from './artifacts.css'
import { createArtifactViewState } from './artifactViewState'
import { createRasterPlayback, RasterPlaybackButton } from './RasterPlayback'

export function InvalidAnimation() {
  return <p role="status">Animation data is invalid or incomplete.</p>
}

export interface ArtifactRasterView {
  previewPan?: PanState | undefined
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
  extraActions?: JSX.Element
  fileName?: string | undefined
  downloadInHeader?: boolean | undefined
  readiness?: RenderReadiness | undefined
}): JSX.Element {
  const localView = createArtifactViewState()
  const view = () => props.view ?? localView
  const documentVisible = useDocumentVisibility()
  const visible = createMemo(() => props.visible && documentVisible())
  const preview = createMemo(() => visible()
    ? props.source
    : undefined)
  const animated = () => preview()?.animated === true
  const playback = createRasterPlayback(() => preview()?.canPlay
    ? [view().playback]
    : [])
  const imageRequest = createMemo(() => {
    const source = preview()
    if (!source)
      return undefined
    return {
      blob: new Blob([
        blobBytes(source.bytes),
      ], { type: source.mediaType }),
      posterOnly: source.animated && !playback.playing(),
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

  let imageElement: HTMLImageElement | undefined
  const playbackActions = () => animated()
    ? (
        <>
          {props.inline && props.extraActions}
          <RasterPlaybackButton playback={playback} disabled={!url() || failed()} />
        </>
      )
    : props.inline && props.extraActions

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
          <>
            <Show when={!props.inline}>
              <ViewerActions>
                <ImageViewerActions
                  image={() => imageElement}
                  original={imageRequest()?.blob}
                  fileName={props.fileName}
                  downloadInHeader={props.downloadInHeader}
                />
                {props.extraActions}
              </ViewerActions>
            </Show>
            <PanZoomViewport
              contentSize={contentSize()}
              panState={view().previewPan}
              zoom={zoom()}
              onZoomChange={setZoom}
              inline={props.inline}
              checkerboard
              extraActions={playbackActions()}
              class={props.inline
                ? artifactPanZoomInline
                : artifactPanZoomTab}
            >
              <img
                ref={imageElement}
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
          </>
        )}
      </Show>
      <Show when={animated() && !preview()?.canPlay}>
        <InvalidAnimation />
      </Show>
    </>
  )
}
