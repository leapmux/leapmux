export const DEFAULT_MAX_WARM_PANES_PER_TILE = 6

export interface TilePanePoolOptions {
  /** Maximum number of active and warm panes per tile. */
  maxWarmPerTile?: number | undefined
}

export interface TilePanePool {
  /**
   * Compute the ordered list of tab keys that should remain mounted in `tileId`.
   *
   * - Unvisited tabs stay unmounted until first selected (or pinned visible).
   * - Surviving mounted tabs keep their original mount order so `<For>` never
   *   reorders DOM nodes (preserving scroll position and focus).
   * - When the pool exceeds `maxWarmPerTile`, the least-recently-used unpinned
   *   inactive tab is evicted.
   * - Tabs absent from `liveKeys` (closed or moved to another tile) are
   *   removed immediately.
   */
  mountedIdsForTile: (
    tileId: string,
    liveKeys: ReadonlySet<string>,
    activeTabKey: string | null,
    pinnedKeys?: readonly string[],
  ) => string[]
  /** Remove a tile's entries immediately (e.g. when a tile or warm workspace unmounts). */
  deleteTile: (tileId: string) => void
  /** Clear all per-tile pools (for account switch / teardown). */
  reset: () => void
}

/**
 * Per-tile warm LRU pane pool for lazy-mounting inactive tile panes.
 *
 * Pure data structure with no DOM or reactive dependencies so unit tests can
 * exercise eviction, pinning, and account resets directly.
 */
export function createTilePanePool(options: TilePanePoolOptions = {}): TilePanePool {
  const maxWarmPerTile = Math.max(1, options.maxWarmPerTile ?? DEFAULT_MAX_WARM_PANES_PER_TILE)
  // Per tile: Map<tabKey, lastUsedTick> where Map iteration order preserves
  // stable mount order and values track recency for LRU eviction.
  const tiles = new Map<string, Map<string, number>>()
  let tick = 0

  return {
    mountedIdsForTile(
      tileId: string,
      liveKeys: ReadonlySet<string>,
      activeTabKey: string | null,
      pinnedKeys: readonly string[] = [],
    ): string[] {
      let entries = tiles.get(tileId)
      if (!entries) {
        entries = new Map()
        tiles.set(tileId, entries)
      }

      // Remove closed or moved-away tabs immediately.
      for (const key of entries.keys()) {
        if (!liveKeys.has(key))
          entries.delete(key)
      }

      // Mount or refresh the active tab in place (preserving mount order).
      if (activeTabKey !== null && liveKeys.has(activeTabKey)) {
        tick += 1
        entries.set(activeTabKey, tick)
      }

      for (const key of pinnedKeys) {
        if (key !== activeTabKey && liveKeys.has(key)) {
          tick += 1
          entries.set(key, tick)
        }
      }

      // Evict coldest unpinned inactive tabs past the per-tile cap.
      while (entries.size > maxWarmPerTile) {
        let victimKey: string | undefined
        let victimTick = Number.POSITIVE_INFINITY
        for (const [key, usedAt] of entries) {
          if (key === activeTabKey || pinnedKeys.includes(key))
            continue
          if (usedAt < victimTick) {
            victimTick = usedAt
            victimKey = key
          }
        }
        if (victimKey === undefined)
          break
        entries.delete(victimKey)
      }

      if (entries.size === 0) {
        tiles.delete(tileId)
        return []
      }
      return [...entries.keys()]
    },

    deleteTile(tileId: string): void {
      tiles.delete(tileId)
    },

    reset(): void {
      tiles.clear()
      tick = 0
    },
  }
}
