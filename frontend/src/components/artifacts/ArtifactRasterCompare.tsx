import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { Size2D } from '~/components/common/panZoomMath'
import type { ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createEffect, createMemo, createSignal, Match, Show, Switch } from 'solid-js'
import { useRenderReadiness } from '~/components/chat/renderReadiness'
import { PANZOOM_EXCLUDE_CLASS } from '~/components/common/panZoomController'
import { PanZoomViewport } from '~/components/common/PanZoomViewport'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectMenu } from '~/components/common/SelectMenu'
import { ArtifactKind, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { clamp } from '~/lib/clamp'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { artifactViewAddress } from './artifactData'
import { InvalidAnimation } from './ArtifactRaster'
import { inspectArtifactRaster } from './artifactRasterSource'
import { blobBytes, useManagedImageUrl } from './artifactRasterUrl'
import {
  artifactCompareBar,
  artifactCompareDelta,
  artifactCompareDivider,
  artifactCompareDividerKnob,
  artifactCompareDividerLine,
  artifactCompareFrame,
  artifactCompareGroup,
  artifactCompareLayer,
  artifactCompareOpacity,
  artifactCompareOverlayLayer,
  artifactCompareShell,
  artifactCompareSplit,
  artifactCompareSplitCaption,
  artifactCompareSplitPane,
  artifactCompareViewport,
} from './artifacts.css'
import { artifactFamilyViewState, artifactViewState } from './artifactViewState'
import { createRasterPlayback, RasterPlaybackButton } from './RasterPlayback'
import { useArtifactBody } from './useArtifactBody'

type CompareMode = 'swipe' | 'overlay' | 'split'

interface VisualAsset {
  url: string
  width: number
  height: number
}

function formatRevisionOption(view: ArtifactRevisionView | undefined): string {
  if (!view?.revision)
    return ''
  return `v${view.revision.ordinal}${view.revision.title
    ? ` · ${view.revision.title}`
    : ''}`
}

interface VisualAssetHandle {
  asset: () => VisualAsset | undefined
  loading: () => boolean
  awaitingDimensions: () => boolean
  failed: () => boolean
  invalidAnimation: () => boolean
  onSvgLoad: (el: HTMLImageElement) => void
  onError: (el: HTMLImageElement) => void
}

function prepareVisualAsset(body: ArtifactBody | undefined) {
  if (!body)
    return undefined
  const bytes = blobBytes(body.bytes)
  const isSvg = body.revision.kind === ArtifactKind.SVG
  const raster = isSvg
    ? undefined
    : inspectArtifactRaster(bytes, body.revision.mediaType || undefined)
  if (!isSvg && !raster)
    return undefined
  return {
    isSvg,
    raster,
    blob: new Blob([bytes], { type: raster?.mediaType ?? 'image/svg+xml' }),
  }
}

function useVisualAsset(
  prepared: () => ReturnType<typeof prepareVisualAsset>,
  playing: () => boolean,
): VisualAssetHandle {
  const [loadedSvg, setLoadedSvg] = createSignal<VisualAsset>()

  const { url, setUrl, loading, failed: mediaFailed, setFailed } = useManagedImageUrl(() => {
    const current = prepared()
    if (!current)
      return undefined
    const { raster, blob } = current
    return { blob, posterOnly: !!raster?.animated && (!raster.canPlay || !playing()) }
  })

  const failed = () => !prepared() || mediaFailed()
  const invalidAnimation = () => {
    const raster = prepared()?.raster
    return !!raster?.animated && !raster.canPlay
  }
  const isSvg = () => prepared()?.isSvg ?? false

  const imageUrl = (el: HTMLImageElement) => {
    const currentUrl = url()
    return currentUrl && (el.getAttribute('src') === currentUrl || el.src === currentUrl)
      ? currentUrl
      : undefined
  }

  const onError = (el: HTMLImageElement) => {
    if (!imageUrl(el))
      return
    setUrl(undefined)
    setFailed(true)
  }

  const onSvgLoad = (el: HTMLImageElement) => {
    const currentUrl = imageUrl(el)
    if (!isSvg() || !currentUrl)
      return
    if (el.naturalWidth <= 0 || el.naturalHeight <= 0) {
      onError(el)
      return
    }
    setLoadedSvg({ url: currentUrl, width: el.naturalWidth, height: el.naturalHeight })
  }

  const asset = createMemo<VisualAsset | undefined>(() => {
    const currentUrl = url()
    if (!currentUrl)
      return undefined
    const svg = loadedSvg()
    const currentDims = isSvg()
      ? (svg?.url === currentUrl
          ? svg
          : undefined)
      : prepared()?.raster?.dimensions
    return {
      url: currentUrl,
      width: currentDims?.width ?? 0,
      height: currentDims?.height ?? 0,
    }
  })

  return {
    asset,
    loading,
    awaitingDimensions: () => isSvg() && !asset()?.width,
    failed,
    invalidAnimation,
    onSvgLoad,
    onError,
  }
}

function CompareImage(props: {
  visual: VisualAssetHandle
  alt: string
  class: string
  style?: JSX.CSSProperties | undefined
}): JSX.Element {
  return (
    <img
      class={props.class}
      src={props.visual.asset()!.url}
      alt={props.alt}
      style={props.style}
      onLoad={e => props.visual.onSvgLoad(e.currentTarget)}
      onError={e => props.visual.onError(e.currentTarget)}
    />
  )
}

const COMPARE_MODE_OPTIONS = [
  { key: 'swipe', label: 'Swipe' },
  { key: 'overlay', label: 'Overlay' },
  { key: 'split', label: 'Split' },
] as const

export function artifactCompareCandidates(versions: readonly ArtifactRevisionView[], currentRevisionId: string | undefined) {
  return versions.filter((item) => {
    const id = item.revision?.ref?.revisionId
    return id && id !== currentRevisionId
  })
}

export function ArtifactRasterCompare(props: {
  workerId: string
  body: ArtifactBody
  versions: readonly ArtifactRevisionView[]
  visible: boolean
  readiness?: RenderReadiness | undefined
}): JSX.Element {
  const family = createMemo(() => artifactFamilyViewState(props.workerId, props.body.revision.ref?.artifactId ?? ''))
  const currentRefId = () => props.body.revision.ref?.revisionId ?? ''
  const currentOrdinal = () => props.body.revision.ordinal

  const candidateBases = createMemo(() => artifactCompareCandidates(props.versions, currentRefId()))

  const defaultBaseId = createMemo(() => {
    const candidates = candidateBases()
    const previous = candidates.find(item => (item.revision?.ordinal ?? 0n) < currentOrdinal())
    return (previous ?? candidates[0])?.revision?.ref?.revisionId ?? ''
  })

  const [selection, setSelection] = createSignal({
    family: family(),
    id: family().compareBaseId,
  })
  const setSelectedBaseId = (id: string) => {
    const owner = family()
    owner.compareBaseId = id
    setSelection({ family: owner, id })
  }
  const effectiveBaseId = createMemo(() => {
    const selected = selection()
    if (selected.family === family() && candidateBases().some(item => item.revision?.ref?.revisionId === selected.id))
      return selected.id
    return defaultBaseId()
  })
  createEffect(() => {
    const id = effectiveBaseId()
    if (id && (selection().id !== id || selection().family !== family()))
      setSelectedBaseId(id)
  })

  const baseView = createMemo(() =>
    candidateBases().find(item => item.revision?.ref?.revisionId === effectiveBaseId()),
  )
  const baseAddress = createMemo(() => artifactViewAddress(baseView()))

  const documentVisible = useDocumentVisibility()
  const visible = createMemo(() => props.visible && documentVisible())

  const { body: baseBody, error: baseError } = useArtifactBody(
    () => visible()
      ? baseAddress()
      : undefined,
    () => props.workerId,
    () => ArtifactRepresentation.PREVIEW,
    undefined,
    { cache: true },
  )

  const [mode, setMode] = createSignal<CompareMode>('swipe')
  const [splitPct, setSplitPct] = createSignal(50)
  const [overlayOpacity, setOverlayOpacity] = createSignal(50)

  const base = createMemo(() => visible()
    ? prepareVisualAsset(baseBody())
    : undefined)
  const current = createMemo(() => visible()
    ? prepareVisualAsset(props.body)
    : undefined)
  const animated = () => base()?.raster?.animated || current()?.raster?.animated
  const playback = createRasterPlayback(() => {
    if (!base() || !current())
      return []
    const targets = []
    if (base()?.raster?.canPlay)
      targets.push(artifactViewState(props.workerId, effectiveBaseId()).playback)
    if (current()?.raster?.canPlay)
      targets.push(artifactViewState(props.workerId, currentRefId()).playback)
    return targets
  })
  const baseVisual = useVisualAsset(base, playback.playing)
  const currentVisual = useVisualAsset(current, playback.playing)

  const awaitingDimensions = () => baseVisual.awaitingDimensions() || currentVisual.awaitingDimensions()
  useRenderReadiness(() => ({ readiness: props.readiness }), () => {
    if (!visible() || !baseAddress() || baseError() || currentVisual.failed())
      return false
    if (!baseBody())
      return true
    return !baseVisual.failed() && (baseVisual.loading() || currentVisual.loading()
      || awaitingDimensions())
  })

  const invalidAnimation = () => baseVisual.invalidAnimation() || currentVisual.invalidAnimation()
  const nonPlaybackFailure = () =>
    (baseVisual.failed() && !baseVisual.invalidAnimation())
    || (currentVisual.failed() && !currentVisual.invalidAnimation())

  const stageSize = createMemo<Size2D | null>(() => {
    const base = baseVisual.asset()
    const current = currentVisual.asset()
    if (!base || !current || awaitingDimensions())
      return null
    const w = Math.max(base.width, current.width)
    const h = Math.max(base.height, current.height)
    if (w <= 0 || h <= 0)
      return null
    if (mode() === 'split')
      return { w: w * 2 + 12, h: h + 24 }
    return { w, h }
  })

  const deltaLabel = createMemo(() => {
    const base = baseVisual.asset()
    const current = currentVisual.asset()
    if (!base || !current || base.width <= 0 || current.width <= 0)
      return ''
    if (base.width === current.width && base.height === current.height)
      return `${current.width}×${current.height}`
    return `${base.width}×${base.height} → ${current.width}×${current.height}`
  })

  let frameEl: HTMLDivElement | undefined
  let dragging = false
  let draggingPointerId: number | undefined
  let dragRect: DOMRect | undefined

  const updateSwipeFromPointer = (clientX: number, rect = frameEl?.getBoundingClientRect()) => {
    if (!rect || rect.width <= 0)
      return
    setSplitPct(clamp(Math.round(((clientX - rect.left) / rect.width) * 100), 0, 100))
  }

  const endSwipeDrag = (pointerId: number | undefined) => {
    if (dragging && draggingPointerId === pointerId) {
      dragging = false
      draggingPointerId = undefined
      dragRect = undefined
    }
  }

  const baseOptions = createMemo(() => candidateBases().map(item => ({
    value: item.revision?.ref?.revisionId ?? '',
    label: formatRevisionOption(item),
  })))

  const currentAlt = () => `v${currentOrdinal()} ${props.body.revision.title}`
  const baseAlt = () => `v${baseView()?.revision?.ordinal ?? 0n} ${baseView()?.revision?.title ?? ''}`

  return (
    <div class={artifactCompareShell} data-testid="artifact-raster-compare">
      <div class={artifactCompareBar}>
        <div class={artifactCompareGroup}>
          <span>Compare:</span>
          <SelectMenu
            variant="chip"
            ariaLabel="Base version"
            data-testid="artifact-compare-base-menu"
            triggerTestId="artifact-compare-base-select"
            value={effectiveBaseId()}
            options={baseOptions()}
            emptyLabel="No other versions"
            onChange={setSelectedBaseId}
          />
          <span>{`vs v${currentOrdinal()}`}</span>
          <Show when={deltaLabel()}>
            {label => <span class={artifactCompareDelta} data-testid="artifact-compare-delta">{`(${label()})`}</span>}
          </Show>
        </div>
        <div class={artifactCompareGroup}>
          <Show when={mode() === 'overlay'}>
            <label class={artifactCompareOpacity}>
              <span>Opacity</span>
              <input
                type="range"
                min={0}
                max={100}
                value={overlayOpacity()}
                aria-label="Overlay opacity"
                data-testid="artifact-compare-opacity"
                onInput={e => setOverlayOpacity(Number(e.currentTarget.value))}
              />
              <span>{`${overlayOpacity()}%`}</span>
            </label>
          </Show>
          <PillGroup
            label="Compare mode"
            options={COMPARE_MODE_OPTIONS}
            selectedKey={mode()}
            onSelect={setMode}
            small
          />
        </div>
      </div>

      <Switch fallback={<p role="status">This version cannot be displayed for comparison.</p>}>
        <Match when={baseError() !== undefined}>
          <p role="status">Could not load the base version for comparison.</p>
        </Match>
        <Match when={!baseBody()}>
          <p role="status">Loading base version…</p>
        </Match>
        <Match when={baseVisual.loading() || currentVisual.loading()}>
          <p role="status">Preparing comparison…</p>
        </Match>
        <Match when={baseVisual.asset() && currentVisual.asset()}>
          <>
            <PanZoomViewport
              contentSize={stageSize()}
              panState={family().comparePan}
              zoom={family().state.compareZoom}
              onZoomChange={zoom => family().setState('compareZoom', zoom)}
              layerCount={mode() === 'split'
                ? 1
                : 2}
              extraActions={<Show when={animated()}><RasterPlaybackButton playback={playback} /></Show>}
              class={artifactCompareViewport}
            >
              <Switch>
                <Match when={mode() === 'swipe'}>
                  <div
                    ref={frameEl}
                    class={artifactCompareFrame}
                    data-testid="artifact-compare-swipe"
                    style={stageSize()
                      ? { width: `${stageSize()!.w}px`, height: `${stageSize()!.h}px` }
                      : undefined}
                  >
                    <CompareImage
                      visual={currentVisual}
                      class={artifactCompareLayer}
                      alt={currentAlt()}
                    />
                    <CompareImage
                      visual={baseVisual}
                      class={artifactCompareOverlayLayer}
                      alt={baseAlt()}
                      style={{ 'clip-path': `inset(0 ${100 - splitPct()}% 0 0)` }}
                    />
                    <div
                      role="slider"
                      tabIndex={0}
                      aria-label="Comparison split"
                      aria-valuemin={0}
                      aria-valuemax={100}
                      aria-valuenow={splitPct()}
                      data-testid="artifact-compare-divider"
                      class={`${artifactCompareDivider} ${PANZOOM_EXCLUDE_CLASS}`}
                      style={{ left: `${splitPct()}%` }}
                      onPointerDown={(e) => {
                        e.stopPropagation()
                        dragging = true
                        draggingPointerId = e.pointerId
                        dragRect = frameEl?.getBoundingClientRect()
                        e.currentTarget.setPointerCapture?.(e.pointerId)
                        updateSwipeFromPointer(e.clientX, dragRect)
                      }}
                      onPointerMove={(e) => {
                        if (!dragging || draggingPointerId !== e.pointerId)
                          return
                        if (e.buttons === 0 && !e.currentTarget.hasPointerCapture?.(e.pointerId)) {
                          endSwipeDrag(e.pointerId)
                          return
                        }
                        e.stopPropagation()
                        updateSwipeFromPointer(e.clientX, dragRect)
                      }}
                      onPointerUp={e => endSwipeDrag(e.pointerId)}
                      onPointerCancel={e => endSwipeDrag(e.pointerId)}
                      onLostPointerCapture={e => endSwipeDrag(e.pointerId)}
                      onKeyDown={(e) => {
                        if (e.key === 'ArrowLeft') {
                          e.preventDefault()
                          setSplitPct(p => clamp(p - 5, 0, 100))
                        }
                        else if (e.key === 'ArrowRight') {
                          e.preventDefault()
                          setSplitPct(p => clamp(p + 5, 0, 100))
                        }
                      }}
                    >
                      <div class={artifactCompareDividerLine} />
                      <div class={artifactCompareDividerKnob} />
                    </div>
                  </div>
                </Match>
                <Match when={mode() === 'overlay'}>
                  <div
                    class={artifactCompareFrame}
                    data-testid="artifact-compare-overlay"
                    style={stageSize()
                      ? { width: `${stageSize()!.w}px`, height: `${stageSize()!.h}px` }
                      : undefined}
                  >
                    <CompareImage
                      visual={baseVisual}
                      class={artifactCompareLayer}
                      alt={baseAlt()}
                    />
                    <CompareImage
                      visual={currentVisual}
                      class={artifactCompareOverlayLayer}
                      alt={currentAlt()}
                      style={{ opacity: overlayOpacity() / 100 }}
                    />
                  </div>
                </Match>
                <Match when={mode() === 'split'}>
                  <div class={artifactCompareSplit} data-testid="artifact-compare-split">
                    <div class={artifactCompareSplitPane}>
                      <span class={artifactCompareSplitCaption}>{`v${baseView()?.revision?.ordinal ?? 0n}`}</span>
                      <CompareImage
                        visual={baseVisual}
                        class={artifactCompareLayer}
                        alt={baseAlt()}
                      />
                    </div>
                    <div class={artifactCompareSplitPane}>
                      <span class={artifactCompareSplitCaption}>{`v${currentOrdinal()}`}</span>
                      <CompareImage
                        visual={currentVisual}
                        class={artifactCompareLayer}
                        alt={currentAlt()}
                      />
                    </div>
                  </div>
                </Match>
              </Switch>
            </PanZoomViewport>
            <Show when={invalidAnimation()}>
              <InvalidAnimation />
            </Show>
          </>
        </Match>
        <Match when={invalidAnimation() && !nonPlaybackFailure()}>
          <InvalidAnimation />
        </Match>
      </Switch>
    </div>
  )
}
