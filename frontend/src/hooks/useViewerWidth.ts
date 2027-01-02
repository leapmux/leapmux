import { createSignal, onCleanup, onMount } from 'solid-js'
import { createRafResizeObserver } from '~/lib/resizeObserver'

/** Keep the last visible layout while another tab hides the viewer. */
export function useViewerWidth(element: () => HTMLElement) {
  const [width, setWidth] = createSignal(Infinity)
  onMount(() => {
    const target = element()
    const measure = () => {
      const next = target.clientWidth
      if (next > 0)
        setWidth(next)
    }
    measure()
    const observer = createRafResizeObserver(measure)
    observer?.observe(target)
    onCleanup(() => observer?.disconnect())
  })
  return width
}
