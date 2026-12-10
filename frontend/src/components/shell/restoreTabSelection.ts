import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { createSignal, getOwner, onCleanup } from 'solid-js'
import { localStorageGet, onStorageAccountChange } from '~/lib/browserStorage'
import { activeTabKey, focusedTileKey, tileActiveTabsKey } from './tabPersistenceKeys'
import { focusTile } from './tileLifecycle'

/**
 * Read back what {@link useTabPersistence} wrote to IndexedDB.
 *
 * `tabSelection` and `layoutStore.focusedTileId` are per-client and never enter
 * the CRDT — two devices viewing one workspace must not fight over which tab is
 * in front. Within a session they live in memory and survive a workspace switch
 * on their own. Across reloads, new browser tabs, and Desktop restarts,
 * IndexedDB is the carrier.
 *
 * Supports two-phase restoration when a warm-start CRDT checkpoint paints the
 * shell before `/ws/userevents` finishes bootstrapping:
 *   - Pass 1 (`!isBootstrapped()`): merges unset workspace/tile pointers and
 *     applies `focusedTile` only if that tile already exists in the projected
 *     tree or floating windows, keeping the workspace unsettled so sweeps and
 *     `useTabPersistence` stay paused while preserving user clicks made before
 *     bootstrap lands.
 *   - Pass 2 (`isBootstrapped()`): reconciles untouched dimensions against live
 *     tiles, applies any deferred `focusedTile`, and marks the workspace
 *     settled (`isSettled(wsId) === true`) so `useTabPersistence` may write.
 *
 * Never short-circuits the whole workspace just because `activeByWorkspace` is
 * already populated (e.g., cross-workspace sidebar tab click or `revealTab`):
 * each dimension (workspace active, each individual tile, focused tile) merges
 * independently so untouched sibling tiles still restore.
 */
export interface RestoreTabSelectionOpts {
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
  view: TabView
  /** Whether the CRDT projection contains `workspaceId`. */
  hasWorkspace: (workspaceId: string) => boolean
  /** Whether `workspaceId`'s real layout tree (not `FALLBACK_LEAF`) is projected. */
  hasProjectedTree: (workspaceId: string) => boolean
  /** Whether canonical CRDT bootstrap has landed for the current account. */
  isBootstrapped: () => boolean
}

export interface TabSelectionRestorer {
  restore: (workspaceId: string) => void
  isSettled: (workspaceId: string) => boolean
}

interface PendingRestore {
  activeKey: string | null
  appliedActiveKey: string | null
  tileActives: Record<string, string>
  appliedTiles: Map<string, string>
  focused: string | null
  appliedFocused: string | null
}

const FORBIDDEN_TILE_KEYS = new Set(['__proto__', 'constructor', 'prototype'])

function parseTileActives(rawTiles: string | undefined): Record<string, string> {
  const sanitized = Object.create(null) as Record<string, string>
  if (!rawTiles)
    return sanitized
  try {
    const parsed: unknown = JSON.parse(rawTiles)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed))
      return sanitized
    for (const [tileId, value] of Object.entries(parsed as Record<string, unknown>)) {
      if (FORBIDDEN_TILE_KEYS.has(tileId))
        continue
      if (typeof value === 'string' && value.length > 0)
        sanitized[tileId] = value
    }
  }
  catch {
    return Object.create(null) as Record<string, string>
  }
  return sanitized
}

export function createTabSelectionRestorer(opts: RestoreTabSelectionOpts): TabSelectionRestorer {
  const settled = new Set<string>()
  const [settledVersion, setSettledVersion] = createSignal(0)
  // Bumped ONLY on account change / newSession reset (never in `markSettled`)
  // so `AppShell`'s restore effect re-runs and re-settles the active workspace
  // without looping on normal settlements.
  const [resetGeneration, setResetGeneration] = createSignal(0)
  const pending = new Map<string, PendingRestore>()
  const pendingTileBackfill = new Map<string, string>()

  function markSettled(workspaceId: string): void {
    settled.add(workspaceId)
    setSettledVersion(v => v + 1)
  }

  const unsubscribe = onStorageAccountChange(() => {
    settled.clear()
    pending.clear()
    pendingTileBackfill.clear()
    setSettledVersion(v => v + 1)
    setResetGeneration(g => g + 1)
  })
  if (getOwner())
    onCleanup(unsubscribe)

  function backfillOwnTile(workspaceId: string): void {
    const activeKey = pendingTileBackfill.get(workspaceId)
    if (!activeKey)
      return
    if (opts.selection.state.activeByWorkspace[workspaceId] !== activeKey) {
      pendingTileBackfill.delete(workspaceId)
      return
    }
    if (!opts.hasWorkspace(workspaceId)) {
      pendingTileBackfill.delete(workspaceId)
      return
    }
    // Reactive read: the caller's effect re-runs as the projection fills.
    const tab = opts.view.get(activeKey)
    if (!tab)
      return
    pendingTileBackfill.delete(workspaceId)
    // Pass `null` for `activeKey` and guard `!activeByTile[tab.tileId]` so late
    // backfill never overwrites an explicit tile-only `setActiveInTile` choice.
    if (tab.workspaceId === workspaceId && tab.tileId && !opts.selection.state.activeByTile[tab.tileId])
      opts.selection.restore(workspaceId, null, { [tab.tileId]: activeKey })
  }

  function restore(workspaceId: string): void {
    // Subscribe to account resets before any early return so even a
    // same-account `newSession: true` transition re-triggers the caller's
    // restore effect and re-settles the active workspace.
    resetGeneration()
    if (!workspaceId)
      return
    if (settled.has(workspaceId)) {
      backfillOwnTile(workspaceId)
      return
    }

    const entry = pending.get(workspaceId)
    if (entry !== undefined) {
      const bootstrapped = opts.isBootstrapped()
      const hasWs = opts.hasWorkspace(workspaceId)
      const hasTree = opts.hasProjectedTree(workspaceId)
      if (!bootstrapped)
        return
      if (!hasWs || !hasTree) {
        pending.delete(workspaceId)
        return
      }
      const liveTiles = new Set([
        ...opts.layoutStore.tileOrderFor(workspaceId),
        ...opts.floatingWindowStore.getAllTileIdsFor(workspaceId),
      ])
      const survivingActiveKey = entry.activeKey !== null
        && opts.selection.state.activeByWorkspace[workspaceId] === entry.appliedActiveKey
        ? entry.activeKey
        : null
      const survivingTileActives = Object.create(null) as Record<string, string>
      for (const [tileId, key] of Object.entries(entry.tileActives)) {
        if (!liveTiles.has(tileId))
          continue
        const current = opts.selection.state.activeByTile[tileId]
        if (current === undefined || current === entry.appliedTiles.get(tileId))
          survivingTileActives[tileId] = key
      }
      if (survivingActiveKey) {
        const activeTab = opts.view.get(survivingActiveKey)
        if (
          activeTab?.workspaceId === workspaceId
          && activeTab.tileId
          && liveTiles.has(activeTab.tileId)
          && !(activeTab.tileId in survivingTileActives)
        ) {
          const current = opts.selection.state.activeByTile[activeTab.tileId]
          if (current === undefined || current === entry.appliedTiles.get(activeTab.tileId))
            survivingTileActives[activeTab.tileId] = survivingActiveKey
        }
      }
      if (Object.keys(survivingTileActives).length > 0)
        opts.selection.restore(workspaceId, null, survivingTileActives)
      if (survivingActiveKey && !opts.view.get(survivingActiveKey))
        pendingTileBackfill.set(workspaceId, survivingActiveKey)
      if (
        entry.focused !== null
        && entry.appliedFocused === null
        && opts.layoutStore.focusedTileIdFor(workspaceId) === null
      ) {
        focusTile(opts.layoutStore, opts.floatingWindowStore, entry.focused, workspaceId)
      }
      pending.delete(workspaceId)
      markSettled(workspaceId)
      return
    }

    const hasWs = opts.hasWorkspace(workspaceId)
    const hasTree = opts.hasProjectedTree(workspaceId)
    if (!hasWs || !hasTree)
      return

    const storedActiveKey = localStorageGet<string>(activeTabKey(workspaceId)) ?? null
    const storedTileActives = parseTileActives(localStorageGet<string>(tileActiveTabsKey(workspaceId)))
    const storedFocused = localStorageGet<string>(focusedTileKey(workspaceId)) ?? null

    const eligibleActiveKey = opts.selection.state.activeByWorkspace[workspaceId]
      ? null
      : storedActiveKey
    const eligibleTileActives = Object.create(null) as Record<string, string>
    for (const [tileId, key] of Object.entries(storedTileActives)) {
      if (!opts.selection.state.activeByTile[tileId])
        eligibleTileActives[tileId] = key
    }
    const eligibleFocused = opts.layoutStore.focusedTileIdFor(workspaceId)
      ? null
      : storedFocused

    const hasTileActives = Object.keys(eligibleTileActives).length > 0
    if (!eligibleActiveKey && !hasTileActives && !eligibleFocused) {
      markSettled(workspaceId)
      return
    }

    const liveTiles = new Set([
      ...opts.layoutStore.tileOrderFor(workspaceId),
      ...opts.floatingWindowStore.getAllTileIdsFor(workspaceId),
    ])

    if (!opts.isBootstrapped()) {
      if (eligibleActiveKey || hasTileActives)
        opts.selection.restore(workspaceId, eligibleActiveKey, eligibleTileActives)
      let appliedFocused: string | null = null
      if (eligibleFocused && liveTiles.has(eligibleFocused)) {
        focusTile(opts.layoutStore, opts.floatingWindowStore, eligibleFocused, workspaceId)
        appliedFocused = eligibleFocused
      }
      pending.set(workspaceId, {
        activeKey: eligibleActiveKey,
        appliedActiveKey: eligibleActiveKey,
        tileActives: eligibleTileActives,
        appliedTiles: new Map(Object.entries(eligibleTileActives)),
        focused: eligibleFocused,
        appliedFocused,
      })
      return
    }

    if (eligibleActiveKey || hasTileActives)
      opts.selection.restore(workspaceId, eligibleActiveKey, eligibleTileActives)
    if (eligibleActiveKey && !opts.view.get(eligibleActiveKey))
      pendingTileBackfill.set(workspaceId, eligibleActiveKey)
    if (eligibleFocused)
      focusTile(opts.layoutStore, opts.floatingWindowStore, eligibleFocused, workspaceId)
    markSettled(workspaceId)
  }

  function isSettled(workspaceId: string): boolean {
    settledVersion()
    return settled.has(workspaceId)
  }

  return { restore, isSettled }
}
