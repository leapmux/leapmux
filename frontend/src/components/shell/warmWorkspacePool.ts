export const DEFAULT_WARM_WORKSPACE_CAPACITY = 3

export interface WarmWorkspacePoolOptions {
  /** Maximum number of workspaces kept mounted simultaneously (active + recent). Defaults to 3. */
  capacity?: number
}

export interface WarmWorkspacePool {
  /** Mark `workspaceId` as active/most-recently-used and return mounted IDs in stable mount order. */
  visit: (workspaceId: string | null | undefined) => readonly string[]
  /** Remove a specific workspace immediately (for example, on archive or deletion). */
  evict: (workspaceId: string) => readonly string[]
  /** Remove any mounted workspace not present in `allowedIds`. */
  prune: (allowedIds: ReadonlySet<string>) => readonly string[]
  /** Clear all mounted workspaces immediately (for example, on account switch or sign-out). */
  reset: () => readonly string[]
  /** Current mounted workspace IDs in stable mount order. */
  ids: () => readonly string[]
}

/**
 * Maintains a bounded LRU set of desktop workspaces while returning their IDs
 * in stable mount order so `<For>` never detaches or reorders surviving
 * `<TilingLayout>` subtrees when switching between warm workspaces.
 */
export function createWarmWorkspacePool(opts: WarmWorkspacePoolOptions = {}): WarmWorkspacePool {
  const capacity = Math.max(1, Math.floor(opts.capacity ?? DEFAULT_WARM_WORKSPACE_CAPACITY))
  const mountOrder: string[] = []
  const lruOrder: string[] = []
  let snapshot: readonly string[] = []

  const refreshSnapshot = (): readonly string[] => {
    snapshot = mountOrder.length === 0
      ? []
      : [...mountOrder]
    return snapshot
  }

  const removeId = (id: string): boolean => {
    const mountIdx = mountOrder.indexOf(id)
    const lruIdx = lruOrder.indexOf(id)
    if (lruIdx !== -1)
      lruOrder.splice(lruIdx, 1)
    if (mountIdx !== -1) {
      mountOrder.splice(mountIdx, 1)
      return true
    }
    return false
  }

  return {
    visit(workspaceId) {
      if (!workspaceId)
        return snapshot

      const existingLru = lruOrder.indexOf(workspaceId)
      if (existingLru !== -1)
        lruOrder.splice(existingLru, 1)
      lruOrder.push(workspaceId)

      let changed = false
      if (!mountOrder.includes(workspaceId)) {
        mountOrder.push(workspaceId)
        changed = true
      }

      while (mountOrder.length > capacity && lruOrder.length > 1) {
        const victimIdx = lruOrder.findIndex(id => id !== workspaceId)
        if (victimIdx === -1)
          break
        const [victim] = lruOrder.splice(victimIdx, 1)
        if (victim !== undefined) {
          const mountIdx = mountOrder.indexOf(victim)
          if (mountIdx !== -1) {
            mountOrder.splice(mountIdx, 1)
            changed = true
          }
        }
      }

      return changed
        ? refreshSnapshot()
        : snapshot
    },

    evict(workspaceId) {
      return removeId(workspaceId)
        ? refreshSnapshot()
        : snapshot
    },

    prune(allowedIds) {
      let changed = false
      for (let i = mountOrder.length - 1; i >= 0; i--) {
        const id = mountOrder[i]!
        if (!allowedIds.has(id)) {
          mountOrder.splice(i, 1)
          const lruIdx = lruOrder.indexOf(id)
          if (lruIdx !== -1)
            lruOrder.splice(lruIdx, 1)
          changed = true
        }
      }
      return changed
        ? refreshSnapshot()
        : snapshot
    },

    reset() {
      if (mountOrder.length === 0 && lruOrder.length === 0)
        return snapshot
      mountOrder.length = 0
      lruOrder.length = 0
      return refreshSnapshot()
    },

    ids() {
      return snapshot
    },
  }
}
