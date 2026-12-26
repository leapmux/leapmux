import type { Accessor } from 'solid-js'
import { createEffect, createSignal, onCleanup } from 'solid-js'

/**
 * Whether the user works in a list: the pointer is over it, one of its menus is open, or `busy` says so. A row must
 * not move away then.
 */
export function createListInUse(list: Accessor<HTMLElement | undefined>, busy: Accessor<boolean>): Accessor<boolean> {
  const [hovered, setHovered] = createSignal(false)
  const [menuOpen, setMenuOpen] = createSignal(false)
  createEffect(() => {
    const el = list()
    if (!el)
      return
    // A menu can go away with its row, and it then reports nothing. So each event reads the list again.
    const readMenus = () => setMenuOpen([...el.querySelectorAll('[popover]')].some(popover => popover.matches(':popover-open')))
    const over = (on: boolean) => () => {
      setHovered(on)
      readMenus()
    }
    const enter = over(true)
    const leave = over(false)
    el.addEventListener('pointerenter', enter)
    el.addEventListener('pointerleave', leave)
    // `toggle` does not bubble, but the list sees it on its way down.
    el.addEventListener('toggle', readMenus, { capture: true })
    onCleanup(() => {
      el.removeEventListener('pointerenter', enter)
      el.removeEventListener('pointerleave', leave)
      el.removeEventListener('toggle', readMenus, { capture: true })
    })
  })
  return () => hovered() || menuOpen() || busy()
}
