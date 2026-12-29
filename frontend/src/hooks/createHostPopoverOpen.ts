import type { Accessor } from 'solid-js'
import { createSignal, onCleanup, onMount } from 'solid-js'

/**
 * Whether the popover that holds an element is open. A popover mounts its content once and only hides it, so a
 * component inside it cannot use its own mount as the time at which the user opens it. Outside of every popover, it
 * is always true.
 */
export function createHostPopoverOpen(element: () => HTMLElement | undefined): Accessor<boolean> {
  const [open, setOpen] = createSignal(false)
  onMount(() => {
    const popover = element()?.closest<HTMLElement>('[popover]')
    if (!popover) {
      setOpen(true)
      return
    }
    const read = () => setOpen(popover.matches(':popover-open'))
    read()
    popover.addEventListener('toggle', read)
    onCleanup(() => popover.removeEventListener('toggle', read))
  })
  return open
}
