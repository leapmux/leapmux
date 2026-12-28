export const DEFAULT_WARM_WORKSPACE_CAPACITY = 3

export interface WarmWorkspacePoolOptions {
  /** Maximum number of workspaces kept mounted simultaneously (active + recent). Defaults to 3. */
  capacity?: number
}

export interface WarmWorkspacePool {
  /** Mark `workspaceId` as active/most-recently-used and return mounted IDs in stable mount order. */
  visit: (workspaceId: string | null | undefined) => readonly string[]
  /** Remove any mounted workspace not present in `allowedIds`. */
  prune: (allowedIds: ReadonlySet<string>) => readonly string[]
  /** Clear all mounted workspaces immediately (for example, on account switch or sign-out). */
  reset: () => readonly string[]
  /** Current mounted workspace IDs in stable mount order. */
  ids: () => readonly string[]
}

/**
 * Maintains a capped LRU set of desktop workspaces while returning their IDs
 * in stable mount order so `<For>` never detaches or reorders surviving
 * `<TilingLayout>` subtrees when switching between warm workspaces.
 */
export function createWarmWorkspacePool(opts: WarmWorkspacePoolOptions = {}): WarmWorkspacePool {
  const capacity = Math.max(1, Math.floor(opts.capacity ?? DEFAULT_WARM_WORKSPACE_CAPACITY))
  // Insertion order equals stable mount order; values hold monotonic recency ticks.
  const entries = new Map<string, number>()
  let recencyTick = 0
  let snapshot: readonly string[] = []

  const refreshSnapshot = (): readonly string[] => {
    snapshot = entries.size === 0
      ? []
      : [...entries.keys()]
    return snapshot
  }

  return {
    visit(workspaceId) {
      if (!workspaceId)
        return snapshot

      const existed = entries.has(workspaceId)
      entries.set(workspaceId, ++recencyTick)
      let changed = !existed

      while (entries.size > capacity) {
        let victimId: string | undefined
        let victimTick = Infinity
        for (const [id, tick] of entries) {
          if (id === workspaceId)
            continue
          if (tick < victimTick) {
            victimTick = tick
            victimId = id
          }
        }
        if (victimId === undefined)
          break
        entries.delete(victimId)
        changed = true
      }

      return changed
        ? refreshSnapshot()
        : snapshot
    },

    prune(allowedIds) {
      let changed = false
      for (const id of [...entries.keys()]) {
        if (!allowedIds.has(id)) {
          entries.delete(id)
          changed = true
        }
      }
      return changed
        ? refreshSnapshot()
        : snapshot
    },

    reset() {
      if (entries.size === 0)
        return snapshot
      entries.clear()
      return refreshSnapshot()
    },

    ids() {
      return snapshot
    },
  }
}
