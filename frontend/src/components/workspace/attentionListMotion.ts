import type { Accessor } from 'solid-js'
import type { AttentionItem } from './attentionQueue'
import { createMemo, createRenderEffect, createSignal, on, onCleanup } from 'solid-js'
import { usePrefersReducedMotion } from '~/lib/prefersReducedMotion'
import { SLIDE_PANEL_DURATION_MS, SLIDE_PANEL_EASING, SLIDE_PANEL_EXIT_BUFFER_MS } from '~/styles/slidePanel'

interface AttentionLayout {
  items: readonly AttentionItem[]
  visible: readonly AttentionItem[]
  footer: { label: string, expanded: boolean, clearDone: boolean } | undefined
}

function sameLayout(before: AttentionLayout, after: AttentionLayout) {
  return !!before.footer === !!after.footer
    && before.visible.length === after.visible.length
    && before.visible.every((item, i) => item.key === after.visible[i]?.key)
}

// Read the painted positions before Solid reconciles the keys. A second
// change during a slide should start where the previous frame left each row.
function positions(list: HTMLElement) {
  const top = list.getBoundingClientRect().top
  const previous = new Map<Element, { y: number, opacity: number, clip: string }>()
  for (const el of list.children) {
    const style = getComputedStyle(el)
    previous.set(el, {
      y: el.getBoundingClientRect().top - top,
      opacity: Number(style.opacity),
      clip: style.clipPath,
    })
  }
  return previous
}

function animateList(list: HTMLElement, previous: ReturnType<typeof positions>, before: AttentionLayout, after: AttentionLayout) {
  const newKeys = new Set(after.items.map(item => item.key))
  const firstRemoval = before.visible.findIndex(item => !newKeys.has(item.key))
  const gap = Number.parseFloat(getComputedStyle(list).rowGap)
  const animations: Animation[] = []
  // Read the new layout in one pass before starting any animations.
  const top = list.getBoundingClientRect().top
  const targets = Array.from(list.children, (el) => {
    const rect = el.getBoundingClientRect()
    return { el, y: rect.top - top, height: rect.height }
  })
  for (const [index, { el, y, height }] of targets.entries()) {
    const old = previous.get(el)
    const exiting = el.hasAttribute('inert')
    const key = el.getAttribute('data-attention-key')
    const from: Keyframe = { opacity: old?.opacity ?? 0 }
    const to: Keyframe = {
      opacity: exiting ? 0 : 1,
    }
    let start = old
      ? old.y - y
      : 0
    let end = 0
    if (key && (!old || exiting)) {
      // A dismissal pulls rows up from below. A new or reprioritized
      // update pushes rows down, even when the count stays the same.
      // Clip at the slot edge to keep the adjacent text readable.
      const below = exiting
        ? newKeys.has(key)
        : firstRemoval >= 0 && index >= firstRemoval
      const step = height + gap
      const distance = below
        ? step
        : -step
      if (exiting)
        end = start + distance
      else
        start = distance
      const hidden = below ? 'inset(0 0 100% 0)' : 'inset(100% 0 0 0)'
      from.clipPath = exiting ? 'inset(0)' : hidden
      to.clipPath = exiting ? hidden : 'inset(0)'
    }
    if (old && old.clip !== 'none') {
      from.clipPath = old.clip
      to.clipPath ??= 'inset(0)'
    }
    if (start === end && from.opacity === to.opacity && !from.clipPath)
      continue
    // Draw an update rising in priority above the rows it passes.
    if (key && old && !exiting && start > 0) {
      from.zIndex = 1
      to.zIndex = 1
    }
    from.transform = `translateY(${start}px)`
    to.transform = `translateY(${end}px)`
    animations.push(el.animate([from, to], {
      duration: SLIDE_PANEL_DURATION_MS,
      easing: SLIDE_PANEL_EASING,
      fill: 'both',
    }))
  }
  return animations
}

export function createAttentionListMotion(layout: Accessor<AttentionLayout>, list: Accessor<HTMLElement | undefined>) {
  const reduced = usePrefersReducedMotion()
  const [current, setCurrent] = createSignal(layout())
  const [outgoing, setOutgoing] = createSignal<AttentionLayout>()
  let cancel: (() => void) | undefined
  onCleanup(() => cancel?.())

  createRenderEffect(on([layout, reduced], ([next, reduce], previous) => {
    const before = previous?.[0]
    setCurrent(next)
    if (before && !reduce && sameLayout(before, next))
      return
    const container = list()
    // Explicit expansion and collapse already slide the whole viewport.
    if (!container || !before || reduce || !before.visible.length || !next.visible.length
      || (before.footer && next.footer && before.footer.expanded !== next.footer.expanded)) {
      cancel?.()
      setOutgoing(undefined)
      return
    }

    const old = positions(container)
    cancel?.()
    setOutgoing(before)
    let animations: Animation[] = []
    const finish = () => {
      if (cancel !== stop)
        return
      stop()
      setOutgoing(undefined)
    }
    // A hidden sidebar can suspend the animation timeline.
    const timer = setTimeout(finish, SLIDE_PANEL_DURATION_MS + SLIDE_PANEL_EXIT_BUFFER_MS)
    function stop() {
      cancel = undefined
      clearTimeout(timer)
      for (const animation of animations)
        animation.cancel()
    }
    cancel = stop
    queueMicrotask(() => {
      if (cancel !== stop || !container.animate)
        return
      animations = animateList(container, old, before, next)
      void Promise.allSettled(animations.map(animation => animation.finished)).then(finish)
    })
  }))

  const liveKeys = createMemo(() => new Set(current().visible.map(item => item.key)))
  const rows = createMemo(() => {
    const live = current().visible
    const previous = outgoing()
    if (!previous)
      return live
    return [
      ...live,
      ...previous.visible.filter(item => !liveKeys().has(item.key)),
    ]
  })
  return {
    rows,
    exiting: (key: string) => !liveKeys().has(key),
    footer: () => current().footer ?? outgoing()?.footer,
    footerExiting: () => !current().footer,
  }
}
