import { onCleanup } from 'solid-js'

/** The input that shows that the user now decides the position of the list. */
export const sidebarTakeoverEvents = [
  'wheel',
  'touchstart',
  'pointerdown',
  'keydown',
  'focusin',
] as const

/**
 * Change only the position of `scroller`. `scrollIntoView` also scrolls the
 * boxes around it, and on a phone those hold the closed drawer.
 */
export function centerUnlessVisible(scroller: HTMLElement, row: HTMLElement): void {
  const view = scroller.getBoundingClientRect()
  const rect = row.getBoundingClientRect()
  if (rect.top < view.top || rect.bottom > view.bottom)
    scroller.scrollTop += rect.top - view.top - Math.max(0, (view.height - rect.height) / 2)
}

// Older DOM typings omit container. Browsers that support it keep the
// surrounding drawer and document still when revealing a sidebar row.
const scrollOptions = { block: 'nearest', inline: 'nearest', container: 'nearest' } as const

/** The expansions that still run above `row`, in its tree or in its section, and still move it. */
export function expansionsAbove(row: HTMLElement): Promise<Animation>[] {
  const transitions: Promise<Animation>[] = []
  for (let el = row.parentElement; el; el = el.parentElement) {
    for (const animation of el.getAnimations?.() ?? []) {
      if ('transitionProperty' in animation && (animation.transitionProperty === 'grid-template-rows' || animation.transitionProperty === 'flex-basis'))
        transitions.push(animation.finished)
    }
  }
  return transitions
}

/**
 * Run inside a Solid effect. A new request cancels the previous one, even
 * when both point at the same row. Wait for expanding ancestors, since a
 * collapsed grid still gives its children nonzero rectangles.
 */
export function revealWorkspaceRow(
  resolve: () => HTMLElement | null | undefined,
  focus: boolean,
  handled?: () => void,
) {
  let cancelled = false
  const frame = requestAnimationFrame(async () => {
    let row = resolve()
    if (!row) {
      handled?.()
      return
    }
    const transitions = expansionsAbove(row)
    if (transitions.length)
      await Promise.allSettled(transitions)
    if (cancelled)
      return
    row = resolve()
    if (row?.isConnected && row.getClientRects().length) {
      cueRow(row)
      row.scrollIntoView(scrollOptions)
      if (focus)
        (row.querySelector<HTMLElement>('[data-drag-row-body]') ?? row).focus({ preventScroll: true })
    }
    handled?.()
  })
  onCleanup(() => {
    cancelled = true
    cancelAnimationFrame(frame)
  })
}

const cues = new WeakMap<HTMLElement, number>()

function cueRow(row: HTMLElement) {
  window.clearTimeout(cues.get(row))
  row.dataset.located = 'true'
  cues.set(row, window.setTimeout(() => {
    delete row.dataset.located
    cues.delete(row)
  }, 1400))
}
