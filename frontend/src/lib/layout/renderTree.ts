import type { RenderTree } from './project'
import type { LayoutNodeLocal } from '~/stores/layout.store'
import { SplitDirection } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'

/**
 * Shared read-only conversion cache keyed by immutable `RenderTree`.
 *
 * Consumers that mutate returned `LayoutNodeLocal` objects (for example
 * Solid's `reconcile({ key: 'id' })` in `floatingWindow.store.ts`) must pass
 * their own private `LocalTreeCache` instead of `sharedTrees`.
 */
export const sharedTrees: LocalTreeCache = new WeakMap()

export type LocalTreeCache = WeakMap<RenderTree, LayoutNodeLocal>

export function renderTreeToLocal(rt: RenderTree | undefined, cache: LocalTreeCache): LayoutNodeLocal | null {
  if (!rt || rt.nodeId === '')
    return null
  const cached = cache.get(rt)
  if (cached)
    return cached
  const local = convert(rt, cache)
  cache.set(rt, local)
  return local
}

function convert(rt: RenderTree, cache: LocalTreeCache): LayoutNodeLocal {
  switch (rt.kind) {
    case NodeKind.SPLIT: {
      const direction = rt.direction === SplitDirection.VERTICAL
        ? 'vertical'
        : 'horizontal'
      const children = rt.children
        .map(c => renderTreeToLocal(c, cache))
        .filter((c): c is LayoutNodeLocal => c !== null)
      return {
        type: 'split',
        id: rt.nodeId,
        direction,
        ratios: [...rt.ratios],
        children,
      }
    }
    case NodeKind.GRID: {
      const cells = rt.children
        .map(c => renderTreeToLocal(c, cache))
        .map((c, i) => c ?? { type: 'leaf' as const, id: `__empty_${rt.nodeId}_${i}` })
      return {
        type: 'grid',
        id: rt.nodeId,
        rows: rt.rows,
        cols: rt.cols,
        rowRatios: [...rt.rowRatios],
        colRatios: [...rt.colRatios],
        cells,
      }
    }
    case NodeKind.LEAF:
    default:
      return { type: 'leaf', id: rt.nodeId }
  }
}
