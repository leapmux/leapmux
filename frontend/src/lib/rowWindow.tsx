import type { Accessor } from 'solid-js'
import { batch, createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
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
  focusKey?: Accessor<string | undefined>
  retain: Accessor<readonly (string | null | undefined)[]>
}

// Measure each list relative to the scroll origin when layout changes.
// During scrolling only the shared offset and viewport height change.
const viewports = new WeakMap<HTMLElement, ReturnType<typeof observeViewport>>()

function observeViewport(scroller: HTMLElement) {
  const lists = new Map<Element, { offset: number, update: (top: number, height: number) => void }>()
  const scroll = () => {
    const top = scroller.scrollTop
    const height = scroller.clientHeight
    const focused = document.activeElement
    batch(() => {
      for (const item of lists.values())
        item.update(top - item.offset, height)
    })
    // Solid can detach a retained row with replaceChild while filling a gap
    // around it. Restore only that same control if the browser lost focus.
    if (focused instanceof HTMLElement && focused !== document.body
      && document.activeElement === document.body && scroller.contains(focused)) {
      focused.focus({ preventScroll: true })
    }
  }
  const measure = () => {
    const origin = scroller.getBoundingClientRect().top - scroller.scrollTop
    for (const [list, item] of lists)
      item.offset = list.getBoundingClientRect().top - origin
    scroll()
  }
  const resize = createRafResizeObserver(measure)
  resize?.observe(scroller)
  if (scroller.firstElementChild)
    resize?.observe(scroller.firstElementChild)
  scroller.addEventListener('scroll', scroll, { passive: true })
  const subscribe = (list: Element, update: (top: number, height: number) => void) => {
    const top = scroller.getBoundingClientRect().top - list.getBoundingClientRect().top
    lists.set(list, { offset: scroller.scrollTop - top, update })
    resize?.observe(list)
    update(top, scroller.clientHeight)
    onCleanup(() => {
      lists.delete(list)
      resize?.unobserve(list)
      if (!lists.size) {
        resize?.disconnect()
        scroller.removeEventListener('scroll', scroll)
        viewports.delete(scroller)
      }
    })
  }
  return { subscribe, measure, scroll }
}

export function syncRowWindowScroll(scroller: HTMLElement): void {
  viewports.get(scroller)?.scroll()
}

/** A keyed move can change a list's position without changing any size. */
export function measureRowWindows(scroller: HTMLElement) {
  viewports.get(scroller)?.measure()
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
    let viewport = viewports.get(scroller)
    if (!viewport) {
      viewport = observeViewport(scroller)
      viewports.set(scroller, viewport)
    }
    viewport.subscribe(list, (top, height) => {
      if (height > 0) {
        setRange({
          start: Math.max(0, Math.floor(top / rowHeight) - OVERSCAN),
          end: Math.ceil((top + height) / rowHeight) + OVERSCAN,
        })
      }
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

    // Keep native Tab order through an off-screen focus or a boundary
    // between trees. Each focus change mounts the next pair of neighbors.
    if (options.focusKey && all.length) {
      const key = options.focusKey()
      const focused = key === undefined ? undefined : index.get(key)
      if (focused !== undefined) {
        for (let i = Math.max(0, focused - 1); i <= Math.min(all.length - 1, focused + 1); i++)
          positions.add(i)
      }
      if (positions.size) {
        positions.add(0)
        positions.add(all.length - 1)
      }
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
