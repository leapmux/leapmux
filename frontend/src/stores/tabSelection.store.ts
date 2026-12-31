import type { Tab } from './tab.types'
import type { TabMetadataStore } from './tabMetadata.store'
import type { TabView } from './tabView'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { LayoutTab, Projection } from '~/lib/layout'
import { batch, createEffect, createMemo, createSignal, untrack } from 'solid-js'
import { createStore, produce } from 'solid-js/store'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout'
import { sameKeys } from '~/lib/sameKeys'
import { tabKey } from './tab.helpers'

/**
 * Which tab is selected, where.
 *
 * Deliberately not in the CRDT: `layout.store.ts` states the rule for its
 * sibling — "focus is per-client, not synced" — and the same holds here. Two
 * devices viewing one workspace should not fight over which tab is in front.
 *
 * Two maps, keyed differently on purpose:
 *
 *   - `activeByWorkspace` — per workspace, because "the active tab" is only
 *     meaningful within one.
 *   - `activeByTile` — keyed by tile id, which is a globally-unique CRDT node
 *     id. It therefore holds every workspace's tiles at once with no workspace
 *     dimension at all, the same way `zOrder` and `focusByWindow` do in
 *     `floatingWindow.store.ts`.
 *
 * Both survive a workspace switch in memory, which is new — they used to ride
 * along in the registry snapshot. Across a page RELOAD or restart they are
 * persisted to IndexedDB by `useTabPersistence` and restored by
 * `restoreTabSelection`, which remain the only carrier for state the CRDT will
 * never hold.
 *
 * Both maps store a tab KEY, and the tab it names can disappear underneath
 * them at any moment: closed here, closed on another device, or tombstoned by a
 * peer's op. None of those paths write to this store — a tombstone is a CRDT
 * op, not a store call — so the pointers are healed at READ time against the
 * projection instead. See {@link resolve}.
 */
export interface TabSelectionState {
  activeByWorkspace: Record<string, string | null>
  activeByTile: Record<string, string | null>
}

export function createTabSelectionStore(
  view: TabView,
  metadata: TabMetadataStore,
  onSelect?: (tileId: string, key: string) => void,
  onBeforeSelect?: () => void,
) {
  const [state, setState] = createStore<TabSelectionState>({
    activeByWorkspace: {},
    activeByTile: {},
  })
  interface ProjectedSelection {
    workspaceId: string
    tileId: string
    key: string
    version: number
  }
  let selectionVersion = 0
  const [workspaceSelections, markWorkspaceSelection] = createStore<Record<string, number | undefined>>({})
  const [tileSelections, markTileSelection] = createStore<Record<string, number | undefined>>({})
  const [projected, setProjected] = createSignal<readonly ProjectedSelection[]>([])

  function workspaceProjection(workspaceId: string) {
    return projected().findLast(entry => entry.workspaceId === workspaceId
      && entry.version > (workspaceSelections[workspaceId] ?? 0)
      && view.get(entry.key)?.workspaceId === workspaceId)
  }

  function tileProjection(tileId: string) {
    return projected().findLast(entry => entry.tileId === tileId
      && entry.version > (tileSelections[tileId] ?? 0)
      && view.get(entry.key)?.tileId === tileId)
  }

  // Watch planning and hydration check visibility for each candidate. During
  // restore they all need the same fallback. TabView replaces a list when
  // its members or order change. Only a new MRU version can change the winner
  // within that list. A weak key releases the result with the projection.
  const heads = new WeakMap<readonly Tab[], { version: number, key: string }>()
  function mruHead(tabs: readonly Tab[]): string | null {
    let best = tabs[0]
    if (!best)
      return null
    if (tabs.length === 1)
      return tabKey(best)
    const version = metadata.mruVersion()
    const cached = heads.get(tabs)
    if (cached?.version === version)
      return cached.key

    let highest = metadata.getMru(best.id) ?? 0
    for (let i = 1; i < tabs.length; i++) {
      const tab = tabs[i]!
      const stamp = metadata.getMru(tab.id) ?? 0
      if (stamp > highest) {
        highest = stamp
        best = tab
      }
    }
    const key = tabKey(best)
    heads.set(tabs, { version, key })
    return key
  }

  /**
   * A stored pointer, healed.
   *
   * Returns `storedKey` when it still names a live tab that STILL BELONGS to
   * the scope the pointer is filed under; otherwise the highest-MRU tab from
   * `survivors` — the same promotion the old tab store did imperatively inside
   * `removeTab`.
   *
   * `belongs` is what makes this a real heal rather than a liveness check.
   * `view.get` is a global lookup across every workspace, so a tab that merely
   * MOVED — drag to another tile, pop out to a floating window, cross-workspace
   * drag — is still "live" and would keep satisfying the pointer of the tile or
   * workspace it left. The old store checked exactly this (`tab.tileId !==
   * tileId` in `getActiveTabKeyForTile`) and dropping it left the source tile
   * rendering a tab that is no longer on it: no pane matches, so the tile goes
   * blank with its tab bar still populated and nothing highlighted.
   *
   * Healing on read rather than on write is deliberate. The alternative is a
   * `releaseFromTile`-style call that every close, move, tombstone and remote-op
   * path has to remember, and the one that forgets leaves the shell rendering
   * an empty pane with tabs still in the bar. Reading through the projection
   * makes the stale state unrepresentable instead of merely unlikely.
   *
   * Deliberately pure: repairing `state` here would be a write hidden inside a
   * getter, firing during render. The stored value is corrected the next time
   * something calls `setActive`.
   */
  function resolve(
    storedKey: string | null | undefined,
    belongs: (tab: Tab) => boolean,
    survivors: () => readonly Tab[],
  ): string | null {
    if (storedKey) {
      const tab = view.get(storedKey)
      if (tab && belongs(tab))
        return storedKey
    }
    return mruHead(survivors())
  }

  /**
   * Stamp MRU on every activation so the tab wins the next promotion.
   * Needs Attention clearing is handled separately when a tab is visible in a
   * focused window (`useVisibleFocusedAttentionAutoAck`), so selecting a tab
   * in an unfocused window does not silently eat another device's badge.
   */
  function markTouched(tab: Tab) {
    metadata.touchMru(tab.id)
  }

  return {
    state,

    activeKeyForWorkspace(workspaceId: string): string | null {
      return resolve(
        workspaceProjection(workspaceId)?.key ?? state.activeByWorkspace[workspaceId],
        tab => tab.workspaceId === workspaceId,
        () => view.forWorkspace(workspaceId),
      )
    },

    activeTabForWorkspace(workspaceId: string): Tab | undefined {
      const key = this.activeKeyForWorkspace(workspaceId)
      return key
        ? view.get(key)
        : undefined
    },

    activeKeyForTile(tileId: string): string | null {
      return resolve(
        tileProjection(tileId)?.key ?? state.activeByTile[tileId],
        tab => tab.tileId === tileId,
        () => view.forTile(tileId),
      )
    },

    activeTabForTile(tileId: string): Tab | undefined {
      const key = this.activeKeyForTile(tileId)
      return key
        ? view.get(key)
        : undefined
    },

    /**
     * Select a tab. The workspace and tile are read off the tab itself — it
     * carries both, resolved by the projection — so callers never have to say
     * which workspace they mean.
     *
     * Activating updates the two selection pointers and stamps MRU so every
     * MRU consumer stays ordered without degrading to position order.
     */
    setActive(tab: Tab) {
      const key = tabKey(tab)
      const tileId = tab.tileId
      if (onBeforeSelect) {
        const changed = untrack(() =>
          this.activeKeyForWorkspace(tab.workspaceId) !== key
          || (tileId ? this.activeKeyForTile(tileId) !== key : false),
        )
        if (changed)
          onBeforeSelect()
      }
      const version = ++selectionVersion
      batch(() => {
        markWorkspaceSelection(tab.workspaceId, version)
        setState('activeByWorkspace', tab.workspaceId, key)
        if (tileId) {
          markTileSelection(tileId, version)
          setState('activeByTile', tileId, key)
          onSelect?.(tileId, key)
        }
        markTouched(tab)
      })
    },

    /**
     * Make `tab` the active tab OF ONE TILE, without claiming the workspace.
     *
     * The distinction is not cosmetic, which is why it needs its own entry
     * point rather than being folded into {@link setActive}. Placing a tab on a
     * tile the user is not looking at — dragging a background tab from one
     * background tile to another — must show it on the destination tile without
     * reassigning which tab the WORKSPACE considers active. The workspace
     * pointer feeds the notification-badge suppression check, `activeFilePath`,
     * and the provider seed for a newly-opened agent, so stealing it silently
     * badges the tab the user IS reading and seeds new agents from the wrong
     * one. The store this replaced drew the same line: `setActiveTabForTile`
     * wrote only the tile pointer, and `setActiveTab` wrote both.
     *
     * `tileId` is passed explicitly rather than read off `tab.tileId` so the
     * caller can name the DESTINATION of a move it has just emitted.
     */
    setActiveInTile(tab: Tab, tileId: string) {
      const key = tabKey(tab)
      if (onBeforeSelect && untrack(() => this.activeKeyForTile(tileId) !== key))
        onBeforeSelect()
      batch(() => {
        markTileSelection(tileId, ++selectionVersion)
        setState('activeByTile', tileId, key)
        markTouched(tab)
        onSelect?.(tileId, key)
      })
    },

    /** Select an arriving tab while its transfer is in flight. Keep local draft choices intact. */
    projectActive(tab: Tab, workspaceId: string, tileId: string) {
      const entry = { key: tabKey(tab), workspaceId, tileId, version: ++selectionVersion }
      setProjected(entries => [...entries, entry])
      return (confirmed: LayoutTab | undefined) => batch(() => {
        if (!projected().includes(entry))
          return
        const inWorkspace = confirmed?.workspaceId === workspaceId
        const adoptWorkspace = inWorkspace && entry.version > (workspaceSelections[workspaceId] ?? 0)
        const adoptTile = inWorkspace && confirmed.tileId === tileId && entry.version > (tileSelections[tileId] ?? 0)
        setProjected(entries => entries.filter(item => item !== entry))
        if (adoptWorkspace) {
          markWorkspaceSelection(workspaceId, entry.version)
          setState('activeByWorkspace', workspaceId, entry.key)
        }
        if (adoptTile) {
          markTileSelection(tileId, entry.version)
          setState('activeByTile', tileId, entry.key)
        }
        if (adoptWorkspace || adoptTile)
          markTouched(tab)
      })
    },

    hasPendingSelection(workspaceId: string) {
      return projected().some(entry => entry.workspaceId === workspaceId)
    },

    /**
     * Claim `tileId`'s pointer for `tab`, but only if the tile has none.
     *
     * The close flows all end the same way: a tile inherits tabs from one being
     * destroyed, and the source's active tab should surface on the heir — unless
     * the heir already has a selection of its own, which is a choice the user
     * made and a merge must not overwrite. That "only if unclaimed" rule was
     * copied into three callbacks in `TileRenderer`, each reaching into
     * `state.activeByTile` directly to check it. It belongs with the pointers.
     *
     * Tile pointer only, deliberately — see {@link setActiveInTile}. A close
     * path that should ALSO claim the workspace has to say so explicitly rather
     * than pass a flag, because whether focus follows the merge target is
     * different per flow and the reasoning is worth reading at the call site.
     */
    claimTileIfUnclaimed(tab: Tab | undefined, tileId: string): boolean {
      if (!tab || state.activeByTile[tileId])
        return false
      batch(() => {
        markTileSelection(tileId, ++selectionVersion)
        setState('activeByTile', tileId, tabKey(tab))
        markTouched(tab)
      })
      return true
    },

    setActiveById(type: TabType, id: string) {
      const tab = view.getById(type, id)
      if (tab)
        this.setActive(tab)
    },

    /**
     * Drop every pointer whose workspace or tile the projection no longer has.
     *
     * Reclamation is a SWEEP, not a per-caller duty, for the same reason
     * `resolve` heals on read: a rule enforced at seven call sites is a rule
     * with seven chances to be forgotten, and one of them always is. The
     * caller-driven version ran from exactly one site (the local delete), so a
     * workspace or tile closed on ANOTHER device -- a pure CRDT tombstone with
     * no local handler -- leaked its entries for the life of the page. It was
     * also a no-op in its own best case: it read the tile ids AFTER awaiting
     * the delete RPC and two list refreshes, by which point the hub's tombstone
     * had usually already removed the workspace from the projection, so the
     * lookup returned nothing to clean.
     *
     * `liveWorkspaces`/`liveTiles` must be the FULL live sets, and the caller
     * must not invoke this before the CRDT bootstrap lands -- see
     * `useSelectionSweep`, which owns that gate. Sweeping against an empty
     * projection would wipe a pointer `restoreTabSelection` had just restored,
     * which it cannot restore twice.
     */
    retainOnly(liveWorkspaces: ReadonlySet<string>, liveTiles: ReadonlySet<string>) {
      const wsIds = Object.keys(state.activeByWorkspace).filter(id => !liveWorkspaces.has(id))
      const tIds = Object.keys(state.activeByTile).filter(id => !liveTiles.has(id))
      const hasStaleProjected = projected().some(entry => !liveWorkspaces.has(entry.workspaceId) || !liveTiles.has(entry.tileId))
      if (wsIds.length === 0 && tIds.length === 0 && !hasStaleProjected)
        return
      batch(() => {
        if (wsIds.length > 0 || tIds.length > 0) {
          setState(produce((s) => {
            for (const id of wsIds)
              delete s.activeByWorkspace[id]
            for (const id of tIds)
              delete s.activeByTile[id]
          }))
          for (const id of wsIds)
            markWorkspaceSelection(id, undefined)
          for (const id of tIds)
            markTileSelection(id, undefined)
        }
        if (hasStaleProjected)
          setProjected(list => list.filter(entry => liveWorkspaces.has(entry.workspaceId) && liveTiles.has(entry.tileId)))
      })
    },

    /**
     * Restore pointers read back from IndexedDB on a page reload or restart.
     *
     * A workspace-level key also points its tab's OWN TILE at it, when the tab
     * still resolves. The two maps answer different questions -- the tab bar
     * reads per-tile, the shell reads per-workspace -- and a caller that knows
     * only "this tab was active" (the sidebar's click-into-another-workspace
     * path writes exactly that) would otherwise restore a workspace pointer
     * while every tile still fell through to its MRU head, landing the user on
     * a different tab than the one they clicked.
     *
     * Explicit `tileActives` entries are applied on top, so a caller that knows
     * both still wins.
     */
    restore(workspaceId: string, activeKey: string | null, tileActives: Record<string, string | null>) {
      const stored = activeKey
        ? view.get(activeKey)
        : undefined
      // `view.get` is a GLOBAL lookup, so a stored key can identify a tab that has
      // since moved to another workspace (a cross-workspace move here, or one
      // from another device, outliving the reload in IndexedDB). Writing
      // its tile pointer would make THAT workspace's tile jump to this tab. The
      // same `belongs` discipline `resolve` applies on read.
      const activeTab = stored?.workspaceId === workspaceId
        ? stored
        : undefined
      setState(produce((s) => {
        if (activeKey)
          s.activeByWorkspace[workspaceId] = activeKey
        // Only backfill the tab's own tile when it has no live selection yet,
        // so restoring a workspace pointer never clobbers an explicit tile-only
        // choice (`setActiveInTile` / `claimTileIfUnclaimed`). Explicit
        // `tileActives` entries below still apply on top.
        if (activeTab?.tileId && !s.activeByTile[activeTab.tileId])
          s.activeByTile[activeTab.tileId] = activeKey
        for (const [tileId, key] of Object.entries(tileActives))
          s.activeByTile[tileId] = key
      }))
    },
  }
}

export type TabSelectionStore = ReturnType<typeof createTabSelectionStore>

/**
 * Keep `tabSelection` free of pointers to workspaces and tiles the projection
 * no longer has.
 *
 * The counterpart to `resolve`'s heal-on-read. Reading is already safe — a
 * dangling pointer resolves to a live tab or to null — so this is purely
 * reclamation, and it is a sweep for the same reason the read is healed rather
 * than the writes policed: a per-caller duty is one a caller eventually
 * forgets. The version this replaced was called from exactly one site, so a
 * workspace or tile closed on ANOTHER device leaked its entries permanently.
 *
 * Requires `isBootstrapped()` and a non-null projection, which is what makes it
 * safe to run against `activeByWorkspace` and `activeByTile`: before the
 * canonical bootstrap lands, a cold-start empty manager or a stale warm
 * checkpoint lacks unseen workspaces/tiles and sweeping then would wipe
 * restored pointers. `retainOnly`'s own doc states the same precondition; this
 * hook is where it is enforced.
 *
 * Must be called inside a SolidJS reactive root.
 */
export function useSelectionSweep(
  projection: () => Projection | null,
  selection: TabSelectionStore,
  tileOwners: {
    /** Main-tree tiles of `workspaceId`, memoized by `layout.store`. */
    tileOrderFor: (workspaceId: string) => readonly string[]
    /** Floating tiles of `workspaceId`, memoized by `floatingWindow.store`. */
    getAllTileIdsFor: (workspaceId: string) => string[]
  },
  isBootstrapped: () => boolean,
): void {
  const live = createMemo<{ workspaces: Set<string>, tiles: Set<string> } | null>(() => {
    if (!isBootstrapped())
      return null
    const proj = projection()
    if (!proj)
      return null
    const workspaces = new Set<string>()
    const tiles = new Set<string>()
    // Composed from the two stores that already answer this, rather than a
    // third walk of the same trees. Both memoize per tick; re-deriving here
    // meant converting every workspace's main tree and every floating window's
    // inner tree a second time on every CRDT op -- ~60/s during a drag -- and
    // left "which tiles does this workspace own" answered two different ways in
    // two files. `useTabPersistence` already composes exactly this pair.
    //
    // Floating tiles are included for the same reason they always were: they
    // are real `activeByTile` keys, and they belong to the workspace that owns
    // the window whether or not it is on screen.
    for (const wsId of proj.workspaces.keys()) {
      workspaces.add(wsId)
      for (const id of tileOwners.tileOrderFor(wsId))
        tiles.add(id)
      for (const id of tileOwners.getAllTileIdsFor(wsId))
        tiles.add(id)
    }
    const bridge = getLayoutBridge()
    const confirmed = bridge?.confirmedState()
    if (confirmed && confirmed.nodes !== bridge?.speculativeState()?.nodes) {
      for (const node of Object.values(confirmed.nodes)) {
        if (node.kind === NodeKind.LEAF) {
          workspaces.add(node.workspaceId)
          tiles.add(node.nodeId)
        }
      }
    }
    return { workspaces, tiles }
  }, null, {
    // Membership only: a ratio drag rewrites the trees every frame without
    // changing which workspaces or tiles exist.
    equals: (a, b) => a === b
      || (!!a && !!b && sameKeys(a.workspaces, b.workspaces) && sameKeys(a.tiles, b.tiles)),
  })

  createEffect(() => {
    const sets = live()
    if (sets)
      selection.retainOnly(sets.workspaces, sets.tiles)
  })
}
