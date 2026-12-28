/**
 * Attributes whose changes can alter the composer panel's height without
 * adding or removing child nodes.
 */
const LAYOUT_ATTRIBUTE_FILTER = [
  'data-expanded',
  'data-input-hidden',
  'data-footer',
  'style',
  'class',
]

/**
 * Observe layout-affecting DOM mutations inside a composer panel and notify
 * `onLayoutChange` whenever the panel's border-box height changes.
 *
 * A `MutationObserver` runs in the microtask immediately after DOM commits,
 * before the next animation frame's CSS transitions, rAF callbacks, or
 * `ResizeObserver` deliveries. Recording the chat scroll range at that point
 * captures peak viewport-height clamps before a subsequent rebound (draft swap,
 * padding transition, or follow-up banner) masks the clamp as an upward reader
 * scroll.
 *
 * A companion `ResizeObserver` keeps the baseline height current across CSS
 * transitions that change height without DOM mutations, so a later DOM collapse
 * back to the pre-transition height still registers as a height change.
 *
 * On disposal, if the panel had a non-zero height, notify once in a microtask
 * after teardown so sibling chat panes record the taller viewport when the
 * composer unmounts.
 */
function isLayoutProbeMutation(record: MutationRecord): boolean {
  return record.target instanceof Element && Boolean(record.target.closest('[data-layout-probe]'))
}

export function observeComposerLayout(
  el: HTMLElement,
  onLayoutChange: () => void,
): () => void {
  let lastHeight = el.getBoundingClientRect().height
  let disposed = false

  const checkHeight = (records: MutationRecord[]) => {
    if (disposed || !el.isConnected || records.every(isLayoutProbeMutation))
      return
    const nextHeight = el.getBoundingClientRect().height
    if (nextHeight !== lastHeight) {
      lastHeight = nextHeight
      onLayoutChange()
    }
  }

  let mutationObserver: MutationObserver | undefined
  if (typeof MutationObserver !== 'undefined') {
    mutationObserver = new MutationObserver(checkHeight)
    mutationObserver.observe(el, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: LAYOUT_ATTRIBUTE_FILTER,
    })
  }

  let resizeObserver: ResizeObserver | undefined
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(() => {
      if (disposed || !el.isConnected)
        return
      lastHeight = el.getBoundingClientRect().height
    })
    resizeObserver.observe(el)
  }

  return () => {
    disposed = true
    mutationObserver?.disconnect()
    resizeObserver?.disconnect()
    if (lastHeight > 0)
      queueMicrotask(onLayoutChange)
  }
}
