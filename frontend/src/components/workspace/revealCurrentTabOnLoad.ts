import type { Accessor } from 'solid-js'
import { createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { expansionsAbove } from './revealWorkspaceRow'

/** The input that shows that the user now decides the position of the list. */
const takeoverEvents = [
  'wheel',
  'touchstart',
  'pointerdown',
  'keydown',
  'focusin',
] as const

export interface CurrentTabRevealOptions {
  /** The box that scrolls the list. */
  scroller: Accessor<HTMLElement | undefined>
  list: Accessor<HTMLElement | undefined>
  /** The row that shows the current tab, or undefined when another section holds it. */
  currentRow: () => HTMLElement | undefined
  /** The key of the current tab. A change moves the reveal to another row. */
  currentTabKey: () => string | null
  /** Whether the rows are complete, so that no later one can move the current row. */
  loaded: () => boolean
}

/**
 * Scroll the list once after it mounts, so that the user sees the current tab.
 *
 * One scroll at the mount is not enough. The rows arrive in several steps, as
 * each Worker reports its tabs, and a later row can push the current one out of
 * view again. So this function repeats the scroll after each change of the
 * layout, until the rows are complete or the user moves the list.
 *
 * A list that nobody sees, in a closed section or a collapsed sidebar, has no
 * height to scroll in. It waits, and scrolls when it first opens.
 *
 * Unlike `revealWorkspaceRow`, which answers a command of the user, this opens
 * no row, takes no focus, and highlights nothing.
 */
export function revealCurrentTabOnLoad(options: CurrentTabRevealOptions): void {
  const [finished, setFinished] = createSignal(false)

  createEffect(() => {
    if (finished())
      return
    const scroller = options.scroller()
    const list = options.list()
    if (!scroller || !list)
      return
    const loaded = options.loaded()
    options.currentTabKey()

    let disposed = false
    const finish = () => setFinished(true)
    const reveal = () => {
      if (disposed)
        return
      const row = untrack(options.currentRow)
      if (row) {
        if (!scroller.clientHeight)
          return
        centerUnlessVisible(scroller, row)
        const expansions = expansionsAbove(row)
        if (expansions.length) {
          void Promise.allSettled(expansions).then(reveal)
          return
        }
      }
      if (loaded)
        finish()
    }

    // An observer reports each element once at the start, so the first reveal
    // needs no other trigger.
    const observer = createRafResizeObserver(reveal)
    observer?.observe(scroller)
    observer?.observe(list)
    for (const event of takeoverEvents)
      scroller.addEventListener(event, finish, { capture: true, passive: true })
    onCleanup(() => {
      disposed = true
      observer?.disconnect()
      for (const event of takeoverEvents)
        scroller.removeEventListener(event, finish, { capture: true })
    })
  })
}

/**
 * Change only the position of `scroller`. `scrollIntoView` also scrolls the
 * boxes around it, and on a phone those hold the closed drawer.
 */
function centerUnlessVisible(scroller: HTMLElement, row: HTMLElement): void {
  const view = scroller.getBoundingClientRect()
  const rect = row.getBoundingClientRect()
  // The header of a group covers this much of the top.
  const covered = Number.parseFloat(getComputedStyle(scroller).scrollPaddingTop) || 0
  const top = view.top + covered
  if (rect.top < top || rect.bottom > view.bottom)
    scroller.scrollTop += rect.top - top - (view.height - covered - rect.height) / 2
}
