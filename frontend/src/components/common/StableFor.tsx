import type { JSX } from 'solid-js'
import { createRenderEffect, mapArray } from 'solid-js'

/**
 * Put `next` into `parent` in order, and never move a node of `previous` that stays.
 *
 * The nodes that leave are removed, and each new node goes in before the next node that stays.
 * When the nodes that stay keep their relative order, no node moves. A node that changes its place
 * among the others is moved, which keeps the order correct and is the one case that moves a node.
 */
export function placeKeepingNodes(parent: Node, previous: readonly Node[], next: readonly Node[]): void {
  const staying = new Set(next)
  for (const node of previous) {
    if (!staying.has(node))
      node.parentNode?.removeChild(node)
  }
  let cursor: Node | null = parent.firstChild
  for (const node of next) {
    if (node === cursor) {
      cursor = cursor.nextSibling
      continue
    }
    parent.insertBefore(node, cursor)
  }
}

export interface StableForProps<T> {
  each: readonly T[]
  /** Renders one item. It must render one element. */
  children: (item: T) => JSX.Element
}

/**
 * A keyed list like `<For>` that never moves a node it keeps (see `placeKeepingNodes`).
 *
 * `<For>` can take a kept node out and put it back: its reconcile replaces a kept node when the new
 * items in front of it outnumber the run of kept items that starts at it, and inserts the node again
 * later. A move collapses a text selection inside the node and drops the focus inside it. The chat
 * list keeps the rows that hold the selection mounted while the reader scrolls far away, and that
 * jump puts the new rows in front of them (see ChatView).
 *
 * The list renders inside an element with `display: contents`, which takes no box, so its children
 * lay out as children of the list's parent.
 */
export function StableFor<T>(props: StableForProps<T>): JSX.Element {
  // Created before the effect, because the effect's first run places the first items into it.
  const container = (<div style={{ display: 'contents' }} />) as HTMLDivElement
  const nodes = mapArray(() => props.each, (item) => {
    // oxlint-disable-next-line solid/reactivity -- a render function, read once for each item, as <For> reads its children
    const node = props.children(item)
    if (!(node instanceof Element))
      throw new TypeError('StableFor renders one element for each item.')
    return node
  })
  let placed: readonly Element[] = []
  createRenderEffect(() => {
    const next = nodes()
    placeKeepingNodes(container, placed, next)
    // A copy: `mapArray` updates the array it returned in place on its next run.
    placed = [...next]
  })
  return container
}
