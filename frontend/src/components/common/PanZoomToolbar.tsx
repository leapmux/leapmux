import type { JSX } from 'solid-js'
import type { Size2D, ZoomMode, ZoomRange } from './panZoomMath'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import ZoomIn from 'lucide-solid/icons/zoom-in'
import ZoomOut from 'lucide-solid/icons/zoom-out'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { PANZOOM_EXCLUDE_CLASS } from './panZoomController'
import { readDevicePixelRatio, zoomIn, zoomLabel, zoomOut } from './panZoomMath'
import * as styles from './PanZoomViewport.css'

export interface PanZoomToolbarProps {
  zoom: ZoomMode
  fitScale?: number | null | undefined
  zoomRange?: ZoomRange | null | undefined
  contentSize?: Size2D | null | undefined
  layerCount?: number | undefined
  onZoomChange: (mode: ZoomMode) => void
  onZoomIn?: (() => void) | undefined
  onZoomOut?: (() => void) | undefined
  extraActions?: JSX.Element | undefined
}

/**
 * Floating Warm Precision toolbar for {@link PanZoomViewport}: zoom out,
 * percentage readout, zoom in, fit to view, actual size (100%), and optional
 * caller-supplied actions separated by a hairline divider.
 */
export function PanZoomToolbar(props: PanZoomToolbarProps): JSX.Element {
  return (
    <div class={`${styles.toolbar} ${PANZOOM_EXCLUDE_CLASS}`} role="toolbar" aria-label="Zoom controls">
      <Tooltip text="Zoom Out" ariaLabel>
        <button
          type="button"
          class={styles.toolbarButton}
          onClick={() => {
            if (props.onZoomOut)
              props.onZoomOut()
            else
              props.onZoomChange(zoomOut(props.zoom, props.fitScale, props.contentSize, readDevicePixelRatio(), props.layerCount))
          }}
        >
          <Icon icon={ZoomOut} size="sm" />
        </button>
      </Tooltip>
      <span class={styles.toolbarLabel} data-testid="panzoom-label">
        {zoomLabel(props.zoom, props.fitScale, props.zoomRange)}
      </span>
      <Tooltip text="Zoom In" ariaLabel>
        <button
          type="button"
          class={styles.toolbarButton}
          onClick={() => {
            if (props.onZoomIn)
              props.onZoomIn()
            else
              props.onZoomChange(zoomIn(props.zoom, props.fitScale, props.contentSize, readDevicePixelRatio(), props.layerCount))
          }}
        >
          <Icon icon={ZoomIn} size="sm" />
        </button>
      </Tooltip>
      <Tooltip text="Fit to View" ariaLabel>
        <button
          type="button"
          class={styles.toolbarButton}
          onClick={() => props.onZoomChange('fit')}
        >
          <Icon icon={Maximize2} size="sm" />
        </button>
      </Tooltip>
      <Tooltip text="Actual Size (100%)" ariaLabel>
        <button
          type="button"
          class={styles.toolbarTextButton}
          onClick={() => props.onZoomChange('actual')}
        >
          100%
        </button>
      </Tooltip>
      <Show when={props.extraActions !== undefined}>
        <span class={styles.toolbarDivider} aria-hidden="true" />
        <div class={styles.toolbarExtra}>{props.extraActions}</div>
      </Show>
    </div>
  )
}
