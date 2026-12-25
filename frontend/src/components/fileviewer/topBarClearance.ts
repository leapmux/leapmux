import type { Accessor } from 'solid-js'
import { createSignal, onCleanup } from 'solid-js'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { createStableContext } from '~/lib/createStableContext'
import { floatingToolbarClearancePx } from '~/styles/tokens'

const ONE_ROW_PX = DESIGN_TOKENS.richCard.floatingToolbarButtonPx
/** The gap above the bar and the same gap below it. */
const GAPS_PX = floatingToolbarClearancePx - ONE_ROW_PX

/**
 * How much of the top of a file the floating bar of its viewer covers, in pixels. A jump to a line
 * needs it, so that the line does not stop below the bar. Outside a viewer, the bar has one row.
 */
export const TopBarClearanceContext = createStableContext<Accessor<number>>('fileviewer/topBarClearance', () => floatingToolbarClearancePx)

/** Measure the floating bar, which wraps in a narrow tile. */
export function createTopBarHeight() {
  const [height, setHeight] = createSignal<number>(ONE_ROW_PX)
  function observe(bar: HTMLElement) {
    if (typeof ResizeObserver === 'undefined')
      return
    // Before the next paint, so the first line of the file never shows below the bar. The bar does not
    // depend on the room that the file reserves, so this cannot loop.
    const observer = new ResizeObserver(() => {
      // A hidden tab has no layout. Its last height stays right for the moment it returns.
      if (bar.offsetHeight > 0)
        setHeight(bar.offsetHeight)
    })
    observer.observe(bar)
    onCleanup(() => observer.disconnect())
  }
  return { height, clearance: () => height() + GAPS_PX, observe }
}
