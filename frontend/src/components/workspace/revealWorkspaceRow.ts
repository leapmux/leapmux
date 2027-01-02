import { onCleanup, untrack } from 'solid-js'
import { scrollExpandedRows } from '~/components/tree/scrollExpandedRows'
import { createRafResizeObserver } from '~/lib/resizeObserver'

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
  // The header of a group covers this much of the top.
  const covered = Number.parseFloat(getComputedStyle(scroller).scrollPaddingTop) || 0
  const top = view.top + covered
  if (rect.top < top || rect.bottom > view.bottom)
    scroller.scrollTop += rect.top - top - Math.max(0, (view.height - covered - rect.height) / 2)
}

// Older DOM typings omit container. Browsers that support it keep the
// surrounding drawer and document still when revealing a sidebar row.
const scrollOptions = { block: 'nearest', inline: 'nearest', container: 'nearest' } as const

/** The expansions that still run above `row`, in its tree or in its section, and still move it. */
export function expansionsAbove(row: Element): Promise<Animation>[] {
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
 * A user opened a row. Wait for the grid to finish expanding before measuring
 * its last child. A new gesture takes priority over this scroll.
 */
export function revealExpandedRows(
  scroller: HTMLElement | undefined,
  row: HTMLElement | undefined,
  last: () => Element | null | undefined,
): void {
  if (!scroller || !row)
    return
  const controller = new AbortController()
  for (const event of sidebarTakeoverEvents)
    scroller.addEventListener(event, () => controller.abort(), { capture: true, passive: true, signal: controller.signal })
  requestAnimationFrame(async () => {
    const end = last()
    if (end && !controller.signal.aborted) {
      const transitions = expansionsAbove(end)
      if (transitions.length)
        await Promise.allSettled(transitions)
      if (!controller.signal.aborted && row.isConnected && end.isConnected && last() === end)
        scrollExpandedRows(scroller, row, end)
    }
    controller.abort()
  })
}

export interface SidebarScrollRevealOptions {
  scroller: HTMLElement
  list: HTMLElement
  currentRow: () => HTMLElement | undefined
  /** Optional check before each attempt; returning false finishes immediately. */
  shouldContinue?: () => boolean
  /** Return true when the reveal has settled and may finish after centering. */
  isSettled: () => boolean
  /** Return true if a missing/collapsed scroller should wait rather than finish. */
  waitWhenCollapsed?: boolean
  /** Attach takeover listeners on the first reveal run instead of synchronously. */
  deferTakeoverListeners?: boolean
  /** Called once when the reveal completes or the user takes over scrolling. */
  onFinish: () => void
}

export interface SidebarScrollRevealHandle {
  runReveal: () => void
  finish: () => void
  teardown: () => void
  isDisposed: () => boolean
}

/**
 * Shared ResizeObserver + ancestor-expansion + user-takeover reveal controller
 * used by both `revealCurrentTabOnLoad` and `revealSidebarTab`.
 */
export function createSidebarScrollReveal(options: SidebarScrollRevealOptions): SidebarScrollRevealHandle {
  let disposed = false
  let takeoverAttached = false
  let observer: ReturnType<typeof createRafResizeObserver>

  const attachTakeover = () => {
    if (takeoverAttached || disposed)
      return
    takeoverAttached = true
    for (const event of sidebarTakeoverEvents)
      options.scroller.addEventListener(event, finish, { capture: true, passive: true })
  }

  const teardown = () => {
    disposed = true
    observer?.disconnect()
    if (takeoverAttached) {
      takeoverAttached = false
      for (const event of sidebarTakeoverEvents)
        options.scroller.removeEventListener(event, finish, { capture: true })
    }
  }

  function finish(): void {
    if (disposed)
      return
    teardown()
    options.onFinish()
  }

  const runReveal = () => {
    if (disposed)
      return
    if (options.shouldContinue && !untrack(options.shouldContinue)) {
      finish()
      return
    }
    if (options.deferTakeoverListeners)
      attachTakeover()
    const row = untrack(options.currentRow)
    if (row) {
      if (options.scroller.clientHeight <= 0) {
        if (options.waitWhenCollapsed)
          return
      }
      else {
        centerUnlessVisible(options.scroller, row)
        const expansions = expansionsAbove(row)
        if (expansions.length) {
          void Promise.allSettled(expansions).then(runReveal)
          return
        }
      }
    }
    if (options.isSettled())
      finish()
  }

  observer = createRafResizeObserver(runReveal)
  observer?.observe(options.scroller)
  observer?.observe(options.list)
  if (!options.deferTakeoverListeners)
    attachTakeover()

  return {
    runReveal,
    finish,
    teardown,
    isDisposed: () => disposed,
  }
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
