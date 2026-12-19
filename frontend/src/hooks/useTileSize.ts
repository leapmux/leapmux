import type { RafResizeObserver } from '~/lib/resizeObserver'
import { createSignal, onCleanup, onMount } from 'solid-js'
import { createRafResizeObserver } from '~/lib/resizeObserver'

export type TileSizeClass = 'full' | 'narrow' | 'compact' | 'minimal' | 'micro'
export type TileHeightClass = 'tall' | 'short' | 'tiny'

export function widthToSizeClass(width: number): TileSizeClass {
  if (width >= 480)
    return 'full'
  if (width >= 360)
    return 'narrow'
  if (width >= 240)
    return 'compact'
  if (width >= 172)
    return 'minimal'
  return 'micro'
}

export function heightToHeightClass(height: number): TileHeightClass {
  if (height >= 120)
    return 'tall'
  if (height >= 72)
    return 'short'
  return 'tiny'
}

// Single ResizeObserver shared across every `useTileSize` consumer. With a
// 5×5 grid that's one browser observer instead of 25 — the per-instance
// allocation, JS↔native callback hop, and observer-loop bookkeeping all
// scale with the count, while a singleton with a Map dispatch costs the
// same as a single observer regardless of how many tiles subscribe.

type Subscriber = (width: number, height: number) => void

const subscribers = new Map<Element, Subscriber>()
let sharedObserver: RafResizeObserver | null = null

function getSharedObserver(): RafResizeObserver | null {
  if (typeof ResizeObserver === 'undefined')
    return null
  if (sharedObserver === null) {
    sharedObserver = createRafResizeObserver((entries) => {
      for (const entry of entries) {
        const cb = subscribers.get(entry.target)
        if (cb)
          cb(entry.contentRect.width, entry.contentRect.height)
      }
    }) ?? null
  }
  return sharedObserver
}

function subscribeResize(el: Element, cb: Subscriber): () => void {
  const observer = getSharedObserver()
  // Multiple useTileSize hooks on the same element would overwrite — the
  // singleton dispatches to one subscriber per element. Tile is the only
  // consumer today and uses one hook per element, so this is fine.
  subscribers.set(el, cb)
  observer?.observe(el)
  return () => {
    subscribers.delete(el)
    observer?.unobserve(el)
  }
}

export function useTileSize(ref: () => HTMLElement | undefined) {
  // Store size classes so single-pixel resizes within a class stay local.
  const [sizeClass, setSizeClass] = createSignal<TileSizeClass>('full')
  const [heightClass, setHeightClass] = createSignal<TileHeightClass>('tall')

  onMount(() => {
    const el = ref()
    if (!el)
      return
    const measure = (width: number, height: number) => {
      setSizeClass(widthToSizeClass(width))
      setHeightClass(heightToHeightClass(height))
    }
    // A newly mounted strip can reveal a tab before the first observer
    // callback. Use its compact geometry for that first scroll.
    if (el.clientWidth > 0)
      measure(el.clientWidth, el.clientHeight)
    onCleanup(subscribeResize(el, measure))
  })

  return { sizeClass, heightClass }
}
