import type { JSX } from 'solid-js'
import type { MarkdownRenderContext } from '../renderContext'
import { createSignal } from 'solid-js'
import { MarkdownToc } from './MarkdownToc'
import * as styles from './MarkdownToc.css'

export interface MarkdownTocHostProps {
  children: JSX.Element
  context?: MarkdownRenderContext | undefined
  disabled?: boolean | undefined
  initialTopPx?: number | undefined
  stickyTopPx?: number | undefined
  bottomClearancePx?: number | undefined
  rightOffset?: string | undefined
  anchorScrollClearancePx?: number | undefined
  onAnchorJump?: ((anchor: string) => void) | undefined
}

/**
 * Natural-height `position: relative` wrapper for embedded Markdown surfaces
 * (chat rows, inline artifacts, plans, reports) that overlays a clamped
 * {@link MarkdownToc} without adding flow height to the host.
 */
export function MarkdownTocHost(props: MarkdownTocHostProps): JSX.Element {
  const [hostEl, setHostEl] = createSignal<HTMLDivElement | undefined>(undefined)

  return (
    <div ref={setHostEl} class={styles.tocHost}>
      {props.children}
      <MarkdownToc
        mode="embedded"
        contentEl={hostEl}
        disabled={props.disabled === true || props.context?.premeasureMode === true}
        initialTopPx={props.initialTopPx}
        stickyTopPx={props.stickyTopPx}
        bottomClearancePx={props.bottomClearancePx}
        rightOffset={props.rightOffset}
        anchorScrollClearancePx={props.anchorScrollClearancePx ?? props.context?.anchorScrollClearancePx}
        onAnchorJump={props.onAnchorJump ?? props.context?.onAnchorJump}
      />
    </div>
  )
}
