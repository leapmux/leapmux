import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import type { Size2D } from '~/components/common/panZoomMath'
import type { ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createEffect, createMemo, createSignal, For, Match, Show, Switch } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { PANZOOM_EXCLUDE_CLASS } from '~/components/common/panZoomController'
import { PanZoomViewport } from '~/components/common/PanZoomViewport'
import { PillGroup } from '~/components/common/PillGroup'
import { ArtifactKind, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { clamp } from '~/lib/clamp'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { usePrefersReducedMotion } from '~/lib/prefersReducedMotion'
import { clippedText, fieldTriggerChevron } from '~/styles/shared.css'
import { artifactViewAddress } from './artifactData'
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
  artifactCompareSelect,
  artifactCompareShell,
  artifactCompareSplit,
  artifactCompareSplitCaption,
  artifactCompareSplitPane,
  artifactPanZoomTab,
} from './artifacts.css'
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
  isSvg: () => boolean
  loading: () => boolean
  failed: () => boolean
  playbackLimited: () => boolean
  onSvgLoad: (el: HTMLImageElement) => void
  onError: () => void
}

function useVisualAsset(
  body: () => ArtifactBody | undefined,
  reducedMotion: () => boolean,
): VisualAssetHandle {
  const prepared = createMemo(() => {
    const loaded = body()
    if (!loaded)
      return undefined
    const bytes = blobBytes(loaded.bytes)
    if (loaded.revision.kind === ArtifactKind.SVG) {
      return {
        isSvg: true as const,
        dims: undefined,
        playbackLimited: false,
        invalid: false,
        request: {
          blob: new Blob([bytes], { type: 'image/svg+xml' }),
          posterOnly: false,
        },
      }
    }
    const inspected = inspectArtifactRaster(bytes, loaded.revision.mediaType || undefined)
    if (!inspected) {
      return {
        isSvg: false as const,
        dims: undefined,
        playbackLimited: false,
        invalid: true,
        request: undefined,
      }
    }
    const playbackLimited = inspected.animated && !inspected.canPlay
    const posterOnly = inspected.animated && (!inspected.canPlay || reducedMotion())
    return {
      isSvg: false as const,
      dims: inspected.dimensions,
      playbackLimited,
      invalid: false,
      request: {
        blob: new Blob([bytes], { type: inspected.mediaType }),
        posterOnly,
      },
    }
  })

  const [svgDims, setSvgDims] = createSignal<{ width: number, height: number }>()
  createEffect(() => {
    prepared()
    setSvgDims(undefined)
  })

  const { url, setUrl, loading, failed: mediaFailed, setFailed } = useManagedImageUrl(
    () => prepared()?.request,
  )

  const failed = () => (prepared()?.invalid ?? false) || mediaFailed()
  const playbackLimited = () => prepared()?.playbackLimited ?? false
  const isSvg = () => prepared()?.isSvg ?? false

  const onSvgLoad = (el: HTMLImageElement) => {
    if (!isSvg())
      return
    const currentUrl = url()
    if (!currentUrl || (el.getAttribute('src') !== currentUrl && el.src !== currentUrl))
      return
    if (el.naturalWidth > 0 && el.naturalHeight > 0)
      setSvgDims({ width: el.naturalWidth, height: el.naturalHeight })
  }

  const onError = () => {
    setUrl(undefined)
    setFailed(true)
  }

  const asset = createMemo<VisualAsset | undefined>(() => {
    const currentUrl = url()
    if (!currentUrl)
      return undefined
    const currentDims = isSvg()
      ? svgDims()
      : prepared()?.dims
    return {
      url: currentUrl,
      width: currentDims?.width ?? 0,
      height: currentDims?.height ?? 0,
    }
  })

  return {
    asset,
    isSvg,
    loading,
    failed,
    playbackLimited,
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
      onLoad={(e) => {
        if (props.visual.isSvg())
          props.visual.onSvgLoad(e.currentTarget)
      }}
      onError={() => props.visual.onError()}
    />
  )
}

const COMPARE_MODE_OPTIONS = [
  { key: 'swipe', label: 'Swipe' },
  { key: 'overlay', label: 'Overlay' },
  { key: 'split', label: 'Split' },
] as const

export function ArtifactRasterCompare(props: {
  workerId: string
  body: ArtifactBody
  versions: readonly ArtifactRevisionView[]
  visible: boolean
}): JSX.Element {
  const currentRefId = () => props.body.revision.ref?.revisionId ?? ''
  const currentOrdinal = () => props.body.revision.ordinal

  const candidateBases = createMemo(() =>
    props.versions.filter(item => item.revision?.ref?.revisionId && item.revision.ref.revisionId !== currentRefId()),
  )

  const defaultBaseId = createMemo(() => {
    const candidates = candidateBases()
    const previous = candidates.find(item => (item.revision?.ordinal ?? 0n) < currentOrdinal())
    return (previous ?? candidates[0])?.revision?.ref?.revisionId ?? ''
  })

  const [selectedBaseId, setSelectedBaseId] = createSignal<string>()
  const effectiveBaseId = createMemo(() => {
    const chosen = selectedBaseId()
    if (chosen && candidateBases().some(item => item.revision?.ref?.revisionId === chosen))
      return chosen
    return defaultBaseId()
  })

  const baseView = createMemo(() =>
    candidateBases().find(item => item.revision?.ref?.revisionId === effectiveBaseId()),
  )
  const baseAddress = createMemo(() => artifactViewAddress(baseView()))

  const documentVisible = useDocumentVisibility()
  const reducedMotion = usePrefersReducedMotion()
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

  const baseVisual = useVisualAsset(
    () => visible()
      ? baseBody()
      : undefined,
    reducedMotion,
  )
  const currentVisual = useVisualAsset(
    () => visible()
      ? props.body
      : undefined,
    reducedMotion,
  )

  const playbackLimited = () => baseVisual.playbackLimited() || currentVisual.playbackLimited()
  const nonPlaybackFailure = () =>
    (baseVisual.failed() && !baseVisual.playbackLimited())
    || (currentVisual.failed() && !currentVisual.playbackLimited())

  const stageSize = createMemo<Size2D | null>(() => {
    const base = baseVisual.asset()
    const current = currentVisual.asset()
    const w = Math.max(base?.width ?? 0, current?.width ?? 0)
    const h = Math.max(base?.height ?? 0, current?.height ?? 0)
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

  const currentAlt = () => `v${currentOrdinal()} ${props.body.revision.title}`
  const baseAlt = () => `v${baseView()?.revision?.ordinal ?? 0n} ${baseView()?.revision?.title ?? ''}`

  return (
    <div class={artifactCompareShell} data-testid="artifact-raster-compare">
      <div class={artifactCompareBar}>
        <div class={artifactCompareGroup}>
          <span>Compare:</span>
          <DropdownMenu
            aria-label="Base revision"
            trigger={triggerProps => (
              <button
                type="button"
                class={artifactCompareSelect}
                aria-label="Base revision"
                data-testid="artifact-compare-base-select"
                {...triggerProps}
              >
                <span class={clippedText}>{formatRevisionOption(baseView())}</span>
                <Icon icon={ChevronDown} size="xs" class={fieldTriggerChevron} aria-hidden="true" />
              </button>
            )}
          >
            <For each={candidateBases()}>
              {(item) => {
                const revId = item.revision?.ref?.revisionId ?? ''
                return (
                  <DropdownMenuCheckableItem
                    kind="radio"
                    label={formatRevisionOption(item)}
                    checked={effectiveBaseId() === revId}
                    revealClippedLabel
                    onSelect={() => setSelectedBaseId(revId)}
                  />
                )
              }}
            </For>
          </DropdownMenu>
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

      <Switch fallback={<p role="status">This revision cannot be displayed for comparison.</p>}>
        <Match when={baseError() !== undefined}>
          <p role="status">Could not load the base revision for comparison.</p>
        </Match>
        <Match when={!baseBody()}>
          <p role="status">Loading base revision…</p>
        </Match>
        <Match when={baseVisual.loading() || currentVisual.loading()}>
          <p role="status">Preparing comparison…</p>
        </Match>
        <Match when={baseVisual.asset() && currentVisual.asset()}>
          <>
            <PanZoomViewport
              contentSize={stageSize()}
              layerCount={mode() === 'split'
                ? 1
                : 2}
              class={artifactPanZoomTab}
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
            <Show when={playbackLimited()}>
              <p role="status">Animation exceeds the playback limit.</p>
            </Show>
          </>
        </Match>
        <Match when={playbackLimited() && !nonPlaybackFailure()}>
          <p role="status">Animation exceeds the playback limit.</p>
        </Match>
      </Switch>
    </div>
  )
}
