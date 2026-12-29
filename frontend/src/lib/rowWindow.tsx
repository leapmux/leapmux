import type { Accessor } from 'solid-js'
import { createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { createRafResizeObserver } from './resizeObserver'
import { shallowEqualArrays } from './shallowEqual'

// Small lists need neither scroll listeners nor spacers. In a long list keep
// extra rows on each side for touch scrolling and keyboard focus.
export const ROW_WINDOW_THRESHOLD = 48
const OVERSCAN = 6

interface RowWindowOptions {
  keys: Accessor<readonly string[]>
  list: Accessor<Element | undefined>
  scroller: Accessor<HTMLElement | undefined>
  rowHeight: number
  enabled?: Accessor<boolean>
  retain: Accessor<readonly (string | null | undefined)[]>
}

/**
 * Keep the original keys in document order, including isolated rows such as
 * a drag source or a rename input. Fill the gaps between runs in normal flow
 * so the browser owns scrolling and drag transforms stay on the rows.
 */
export function createRowWindow(options: RowWindowOptions) {
  const { keys, rowHeight } = options
  const large = createMemo(options.enabled ?? (() => keys().length > ROW_WINDOW_THRESHOLD))
  const indices = createMemo(() => large()
    ? new Map(keys().map((key, i) => [key, i]))
    : undefined)
  // Until layout runs, a spacer supplies the full scroll height. Mounting
  // even one screen per expanded workspace can create thousands of rows.
  const [range, setRange] = createSignal({ start: 0, end: 0 }, {
    equals: (a, b) => a.start === b.start && a.end === b.end,
  })

  createEffect(() => {
    if (!large())
      return
    const list = options.list()
    const scroller = options.scroller()
    if (!list || !scroller)
      return
    const measure = () => {
      const top = scroller.getBoundingClientRect().top - list.getBoundingClientRect().top
      const height = scroller.clientHeight
      if (height > 0) {
        setRange({
          start: Math.max(0, Math.floor(top / rowHeight) - OVERSCAN),
          end: Math.ceil((top + height) / rowHeight) + OVERSCAN,
        })
      }
    }
    measure()
    scroller.addEventListener('scroll', measure, { passive: true })
    const resize = createRafResizeObserver(measure)
    resize?.observe(scroller)
    resize?.observe(list)
    // A workspace above this tree can expand without resizing the scroller.
    if (scroller.firstElementChild)
      resize?.observe(scroller.firstElementChild)
    onCleanup(() => {
      scroller.removeEventListener('scroll', measure)
      resize?.disconnect()
    })
  })

  const layout = createMemo(() => {
    const index = indices()
    const all = keys()
    if (!index)
      return { visible: all, gaps: undefined, tail: 0 }

    const { start, end } = range()
    const positions = new Set<number>()
    for (let i = start; i < Math.min(end, all.length); i++)
      positions.add(i)
    for (const key of options.retain()) {
      const i = key && index.get(key)
      if (typeof i === 'number')
        positions.add(i)
    }

    const visible: string[] = []
    const gaps = new Map<string, number>()
    let next = 0
    for (const i of [...positions].sort((a, b) => a - b)) {
      const key = all[i]!
      visible.push(key)
      if (i > next)
        gaps.set(key, (i - next) * rowHeight)
      next = i + 1
    }
    return { visible, gaps, tail: (all.length - next) * rowHeight }
  })
  const visible = createMemo(() => layout().visible, [], { equals: shallowEqualArrays })
  return {
    keys: visible,
    size: () => indices()?.size,
    position: (key: string) => {
      const index = indices()?.get(key)
      return index === undefined ? undefined : index + 1
    },
    before: (key: string) => layout().gaps?.get(key) ?? 0,
    after: () => layout().tail,
  }
}

export function RowGap(props: { height: number }) {
  return (
    <Show when={props.height > 0}>
      <div aria-hidden="true" style={{ 'height': `${props.height}px`, 'flex-shrink': 0, 'overflow-anchor': 'none' }} />
    </Show>
  )
}
