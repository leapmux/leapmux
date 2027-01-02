import type { JSX } from 'solid-js'
import type { OpeningPinch, PanState, PanZoomController } from './panZoomController'
import type { Size2D, ViewportPadding, ZoomMode, ZoomRange } from './panZoomMath'
import { createEffect, createMemo, createSignal, onCleanup, onMount, untrack } from 'solid-js'
import { joinClassNames } from '~/lib/classNames'
import { floatingToolbarClearancePx } from '~/styles/tokens'
import { createPanZoomController, PANZOOM_EXCLUDE_CLASS } from './panZoomController'
import { PanZoomToolbar } from './PanZoomToolbar'
import * as styles from './PanZoomViewport.css'
import { dismissActiveTooltip } from './Tooltip'

// Fallback matching `.stage` padding (`${floatingToolbarClearance} var(--space-4) var(--space-4)`)
// at the default 16px root font-size when stylesheets are not computed (e.g. jsdom).
const DEFAULT_VIEWPORT_PADDING: ViewportPadding = {
  top: floatingToolbarClearancePx,
  right: 16,
  bottom: 16,
  left: 16,
}

export interface PanZoomViewportProps {
  panState?: PanState | undefined
  openingPinch?: OpeningPinch | undefined
  contentSize: Size2D | null
  /** Number of full-stage stacked composited layers scaled together (e.g. 2 for swipe/overlay comparison). */
  layerCount?: number | undefined
  zoom?: ZoomMode | undefined
  onZoomChange?: ((mode: ZoomMode) => void) | undefined
  allowTextSelection?: boolean | undefined
  /** Embedded inside a scrollable container (e.g. chat transcript): lets plain wheel and unzoomed vertical touch scroll pass through. */
  inline?: boolean | undefined
  /** Paint a transparency checkerboard on the unscaled stage behind raster/SVG images. */
  checkerboard?: boolean | undefined
  extraActions?: JSX.Element | undefined
  class?: string | undefined
  children: JSX.Element
}

/**
 * Shared `@panzoom/panzoom`-powered pan/zoom stage with floating toolbar,
 * wheel zoom-to-cursor, plain-wheel pan, touch pinch-to-zoom, optional SVG text
 * selection, drag-threshold click suppression, and keyboard shortcuts.
 */
export function PanZoomViewport(props: PanZoomViewportProps): JSX.Element {
  let viewportEl!: HTMLDivElement
  let stageEl!: HTMLDivElement
  let surfaceEl!: HTMLDivElement
  let controller: PanZoomController | undefined

  const [internalZoom, setInternalZoom] = createSignal<ZoomMode>('fit')
  const [fitScale, setFitScale] = createSignal<number | null>(null)
  const [zoomRange, setZoomRange] = createSignal<ZoomRange | null>(null)

  const activeZoom = () => props.zoom ?? internalZoom()

  const handleControllerZoomChange = (mode: ZoomMode) => {
    if (props.zoom === undefined)
      setInternalZoom(mode)
    props.onZoomChange?.(mode)
  }

  const handleToolbarZoomChange = (mode: ZoomMode) => {
    dismissActiveTooltip()
    if (mode === activeZoom())
      controller?.setZoom(mode, { forceRefit: mode === 'fit' })
    handleControllerZoomChange(mode)
  }

  onMount(() => {
    if (!viewportEl || !stageEl || !surfaceEl)
      return
    controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_VIEWPORT_PADDING,
      allowTextSelection: props.allowTextSelection,
      inline: props.inline,
      initialZoom: activeZoom(),
      panState: props.panState,
      getControlledZoom: () => untrack(activeZoom),
      contentSize: props.contentSize,
      layerCount: props.layerCount,
      onZoomChange: handleControllerZoomChange,
      onFitScaleChange: setFitScale,
      onZoomRangeChange: setZoomRange,
      onInteract: dismissActiveTooltip,
    })
    onCleanup(() => {
      controller?.destroy()
      controller = undefined
    })
  })

  createEffect(() => {
    controller?.setZoom(activeZoom())
  })

  createEffect(() => {
    controller?.setContentSize(props.contentSize)
  })

  // A fast pinch can finish before the image decodes. Apply the latest
  // position once the stage has a fit scale. Resizing must never replay it.
  const openingPinch = createMemo(() => props.openingPinch)
  let appliedPinch: OpeningPinch | undefined
  createEffect(() => {
    const pinch = openingPinch()
    if (pinch && pinch !== appliedPinch && fitScale() !== null) {
      controller?.applyOpeningPinch(pinch)
      appliedPinch = pinch
    }
  })

  createEffect(() => {
    controller?.setLayerCount(props.layerCount ?? 1)
  })

  createEffect(() => {
    controller?.setAllowTextSelection(Boolean(props.allowTextSelection))
  })

  createEffect(() => {
    controller?.setInline(Boolean(props.inline))
  })

  return (
    <div
      ref={viewportEl}
      class={joinClassNames(styles.viewport, props.class)}
      tabIndex={0}
    >
      <PanZoomToolbar
        zoom={activeZoom()}
        fitScale={fitScale()}
        zoomRange={zoomRange()}
        contentSize={props.contentSize}
        layerCount={props.layerCount}
        onZoomChange={handleToolbarZoomChange}
        onZoomIn={() => {
          dismissActiveTooltip()
          controller?.zoomIn()
        }}
        onZoomOut={() => {
          dismissActiveTooltip()
          controller?.zoomOut()
        }}
        extraActions={props.extraActions}
      />
      <div
        ref={stageEl}
        class={joinClassNames(styles.stage, props.checkerboard && styles.stageCheckerboard)}
        data-panzoom-stage=""
      >
        <div
          ref={surfaceEl}
          class={joinClassNames(
            styles.surface,
            props.contentSize !== null && styles.surfaceSized,
            props.allowTextSelection && styles.surfaceSelectable,
          )}
          data-panzoom-surface=""
        >
          {props.children}
        </div>
      </div>
    </div>
  )
}
