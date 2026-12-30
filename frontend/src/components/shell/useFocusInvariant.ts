import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import { createEffect, createMemo, on } from 'solid-js'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout'
import { containsTileId, firstLeafId } from '~/stores/layout.store'

/**
 * Wire the focus invariant for `layoutStore.focusedTileId`.
 *
 * `layoutStore` only sees the main tree; tiles owned by a floating
 * window aren't in its projected root. Enforcing the invariant inside
 * `layoutStore` therefore mis-classified every floating-window tile as
 * "gone" and snapped focus back to the main tree's first leaf the
 * moment a user clicked a tab or tile inside a floating window.
 *
 * This hook lives a layer up where both stores are visible. The
 * focused tile is considered valid if it appears in the main tree OR
 * in any live floating window; only if it's missing from both do we
 * fall back to the main tree's first leaf (matching the previous
 * "tile closed by a peer" recovery behaviour).
 *
 * Keep the focus during a pending removal. Track confirmed leaf membership
 * separately so confirmation can repair the pointer without reacting to every
 * unrelated layoutStore mutation (ratio updates during a drag, focus cycles
 * within the same root, etc.). Without this narrowing, every tile-resize tick
 * triggered a tree walk that almost always exited at the `containsTileId` check.
 */
export interface UseFocusInvariantArgs {
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
}

export function useFocusInvariant(args: UseFocusInvariantArgs): void {
  const { layoutStore, floatingWindowStore } = args
  const confirmedLeaf = createMemo(() => {
    const bridge = getLayoutBridge()
    const node = bridge?.confirmedState()?.nodes[layoutStore.state.focusedTileId ?? '']
    return node?.kind === NodeKind.LEAF && node.workspaceId === bridge?.workspaceId()
  })
  createEffect(
    on(
      [
        () => layoutStore.state.focusedTileId,
        () => layoutStore.state.root,
        () => layoutStore.hasProjectedTree(),
        confirmedLeaf,
        () => layoutStore.focusedTileId(),
        () => layoutStore.hasPendingFocusPlacement(),
      ],
      ([f, root, hasProjectedTree, stillOwned, , pendingPlacement], previous) => {
        if (!hasProjectedTree || stillOwned || pendingPlacement)
          return
        if (!f)
          return
        if (containsTileId(root, f))
          return
        if (floatingWindowStore.getWindowForTile(f) !== null)
          return
        const previousProjection = previous?.[0] === f && previous[5] ? previous[4] : undefined
        if (previousProjection && (containsTileId(root, previousProjection) || floatingWindowStore.getWindowForTile(previousProjection) !== null)) {
          layoutStore.setFocusedTile(previousProjection)
          return
        }
        layoutStore.setFocusedTile(firstLeafId(root) ?? null)
      },
    ),
  )
}
