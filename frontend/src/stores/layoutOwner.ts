import type { SplitOrientation } from './layout.store'

/**
 * Common interface for "the layout container that owns a tile" — either the
 * main layout or a single floating window. Both `layoutStore.owner()` and
 * `floatingWindowStore.owner(windowId)` return a `LayoutOwner`, so callers
 * can dispatch on tile-id once and then act on the owner without repeating
 * `windowId ? floating.X(windowId, ...) : main.X(...)` branches.
 *
 * Per-tile predicates (closeMode, canSplit, canMakeGrid, gridIdForClose) are
 * not owner methods — callers read them from `buildTilePredicateMap`'s
 * memoized map so a single tree walk serves every tile in a render.
 */
export interface LayoutOwner {
  // Queries
  collectTileIdsInGrid: (gridId: string) => string[]
  /**
   * Tile that should inherit `tileId`'s tabs when it closes — sibling first,
   * walking up the tree as needed. Returns null when no in-owner heir exists
   * (single-leaf root, or `tileId` not in this owner's tree).
   */
  findHeirTile: (tileId: string) => string | null
  /** First leaf id in this owner's tree, or null if the tree is empty. */
  firstLeafId: () => string | null

  // Mutations. Only `replaceGridWithLeaf` returns a value: the caller needs
  // the new leaf's id to move the grid's tabs onto it.
  splitTile: (tileId: string, direction: SplitOrientation) => void
  makeGrid: (tileId: string, rows: number, cols: number) => void
  replaceGridWithLeaf: (gridId: string) => string | null
}
