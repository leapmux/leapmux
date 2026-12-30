/**
 * Drop insertion-order-oldest entries until `map` is within the effective cap (a Map
 * preserves insertion order, so the first key is the oldest / least-recently-set). A
 * caller that re-sets a touched key (delete + set) turns this into an LRU drop.
 * Mutates and returns the same `map`, so it can be used inline in a reactive updater.
 *
 * `opts.protect` keys are never evicted even when oldest -- e.g. the currently-
 * rendered rows, which would otherwise age toward the eviction front and be dropped
 * while still on screen. Because a protected key can never be dropped, the protect set
 * is the floor of what the map can hold, so the EFFECTIVE cap is `max(max,
 * protect.size)`: when more rows are rendered than the configured `max`, the cap rises
 * to fit them rather than leaving the map silently above `max` (a row on screen can't
 * be evicted from the cache that sizes it). Every real caller's `protect` is far below
 * `max`, so the effective cap is normally just `max`; the floor only engages in the
 * pathological large-window case, and even then the map lands at exactly the effective
 * cap -- it is never returned above its own bound.
 */
export function capMapInsertionOrder<K, V>(
  map: Map<K, V>,
  max: number,
  opts?: { protect?: ReadonlySet<K> },
): Map<K, V> {
  const protect = opts?.protect
  // Raise the cap to fit the un-evictable protected keys (see the doc above), so a
  // window rendering more rows than `max` doesn't leave the map stuck above its bound.
  const effectiveMax = protect
    ? Math.max(max, protect.size)
    : max
  if (map.size <= effectiveMax)
    return map
  // The loop deletes keys while it iterates them, which is well-defined for a Map.
  for (const key of map.keys()) {
    if (map.size <= effectiveMax)
      break
    if (protect?.has(key))
      continue
    map.delete(key)
  }
  return map
}

/**
 * LRU read: on a hit, move `key` to the most-recently-used (insertion-order) end so a
 * later `lruSet` / `capMapInsertionOrder` sheds genuinely-idle keys first. Returns the
 * stored value, or undefined on a miss (which leaves the map untouched). `map.has` is
 * consulted so a legitimately-stored `undefined` value is still treated as a hit.
 *
 * The single home for the "on hit, delete + re-set to re-front the entry" idiom the
 * render/token/diff caches all share, so the touch-on-read contract can't drift.
 */
export function lruGet<K, V>(map: Map<K, V>, key: K): V | undefined {
  if (!map.has(key))
    return undefined
  const value = map.get(key) as V
  map.delete(key)
  map.set(key, value)
  return value
}

/**
 * LRU write: (re-)insert `key` at the most-recently-used end -- delete + set moves an
 * existing key there, so overwriting at capacity never drops an unrelated live entry --
 * then shed insertion-order-oldest entries past `max`. `opts.protect` is
 * forwarded to `capMapInsertionOrder`. Mutates `map`.
 *
 * The single home for the "delete + set + cap" idiom the render/token/fragment/diff
 * caches all share, so their bound + eviction can't drift apart.
 */
export function lruSet<K, V>(
  map: Map<K, V>,
  key: K,
  value: V,
  max: number,
  opts?: { protect?: ReadonlySet<K> },
): void {
  map.delete(key)
  map.set(key, value)
  capMapInsertionOrder(map, max, opts)
}

export interface BudgetedLruOptions<K, V> {
  /** Maximum number of retained entries. */
  maxEntries: number
  /** Maximum combined cost of all retained entries. */
  maxCost: number
  /** Non-negative cost of one entry, computed once per write and tracked in O(1). */
  cost: (key: K, value: V) => number
}

export interface BudgetedLru<K, V> {
  /** Read and re-front `key` to the MRU end, or return `undefined` on a miss. */
  get: (key: K) => V | undefined
  /** Report whether `key` is cached without changing LRU order. */
  has: (key: K) => boolean
  /**
   * Insert or update `key` at the MRU end and evict oldest entries until both
   * `maxEntries` and `maxCost` hold. Never evicts `key` itself, even when its
   * own cost exceeds `maxCost`, so a caller waiting on a freshly written entry
   * never misses immediately after completion.
   */
  set: (key: K, value: V) => void
  /** Remove `key` and subtract its cost from `totalCost`. Returns whether `key` existed. */
  delete: (key: K) => boolean
  /** Remove every entry matching `predicate` and subtract its cost from `totalCost`. */
  deleteWhere: (predicate: (key: K, value: V) => boolean) => void
  /** Drop every entry and reset `totalCost` to zero. */
  clear: () => void
  /** Current number of retained entries. */
  readonly size: number
  /** Current combined cost of all retained entries. */
  readonly totalCost: number
}

/**
 * Create an LRU cache capped by both entry count and an O(1) running cost
 * budget (such as UTF-16 character length). Shared by the Markdown and Mermaid
 * render caches so dual-limit eviction and self-protection stay in one place.
 */
export function createBudgetedLru<K, V>(opts: BudgetedLruOptions<K, V>): BudgetedLru<K, V> {
  const entries = new Map<K, { value: V, cost: number }>()
  let totalCost = 0

  const safeCost = (key: K, value: V): number => {
    const raw = opts.cost(key, value)
    return Number.isFinite(raw) && raw > 0
      ? raw
      : 0
  }

  return {
    get(key: K): V | undefined {
      const entry = lruGet(entries, key)
      return entry === undefined
        ? undefined
        : entry.value
    },
    has(key: K): boolean {
      return entries.has(key)
    },
    set(key: K, value: V): void {
      const existing = entries.get(key)
      if (existing !== undefined) {
        totalCost -= existing.cost
        entries.delete(key)
      }
      const entryCost = safeCost(key, value)
      entries.set(key, { value, cost: entryCost })
      totalCost += entryCost

      for (const [cachedKey, cachedEntry] of entries) {
        if ((entries.size <= opts.maxEntries && totalCost <= opts.maxCost) || cachedKey === key)
          break
        entries.delete(cachedKey)
        totalCost -= cachedEntry.cost
      }
    },
    delete(key: K): boolean {
      const existing = entries.get(key)
      if (existing === undefined)
        return false
      entries.delete(key)
      totalCost -= existing.cost
      return true
    },
    deleteWhere(predicate: (key: K, value: V) => boolean): void {
      for (const [key, entry] of entries) {
        if (predicate(key, entry.value)) {
          entries.delete(key)
          totalCost -= entry.cost
        }
      }
    },
    clear(): void {
      entries.clear()
      totalCost = 0
    },
    get size(): number {
      return entries.size
    },
    get totalCost(): number {
      return totalCost
    },
  }
}
