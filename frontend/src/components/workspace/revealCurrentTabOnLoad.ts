import type { Accessor } from 'solid-js'
import { createEffect, createSignal, onCleanup } from 'solid-js'
import { createSidebarScrollReveal } from './revealWorkspaceRow'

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

    // An observer reports each element once at the start, so the first reveal
    // needs no other trigger.
    const reveal = createSidebarScrollReveal({
      scroller,
      list,
      currentRow: options.currentRow,
      isSettled: () => loaded,
      waitWhenCollapsed: true,
      onFinish: () => setFinished(true),
    })
    onCleanup(reveal.teardown)
  })
}
