import type { LayoutEffects, SourceCleanup } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutState } from '~/lib/layout'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { TabView } from '~/stores/tabView'
import { firstLeafId } from '~/stores/layout.store'

type LayoutStore = ReturnType<typeof createLayoutStore>
type FloatingWindowStore = ReturnType<typeof createFloatingWindowStore>

/**
 * Focus `tileId` on the correct owner. When the tile lives in a floating
 * window, mark it as that window's focused tile too — main-store focus alone
 * doesn't tell the window which inner tile holds the cursor.
 *
 * `workspaceId` names which workspace's focus slot the tile belongs to and
 * defaults to the active one. A cross-workspace move must pass it: the tile is
 * in the DESTINATION workspace, and recording it under the workspace still on
 * screen leaves that workspace focused on a tile outside its own tree.
 */
export function focusTile(
  layoutStore: LayoutStore,
  floatingWindowStore: FloatingWindowStore | undefined,
  tileId: string,
  workspaceId?: string,
): void {
  const windowId = floatingWindowStore?.getWindowForTile(tileId) ?? null
  if (windowId)
    floatingWindowStore!.setFocusedTile(windowId, tileId)
  layoutStore.setFocusedTile(tileId, workspaceId)
}

/**
 * Move main-layout focus onto the first leaf of `workspaceId`'s main layout.
 * Used after a floating-window tile or its containing window is removed so
 * focus doesn't linger on a now-gone tile id. No-op if the layout is somehow
 * empty.
 *
 * `workspaceId` defaults to the active one, and a caller that can be reached
 * for a background workspace MUST pass it — for the same reason `focusTile`
 * takes it. Repairing the active workspace's pointer when the tile that
 * vanished belonged to another one leaves the real dangling pointer in place
 * and moves a pointer that was fine.
 */
export function refocusToFirstMainTile(layoutStore: LayoutStore, workspaceId?: string): void {
  const id = workspaceId === undefined
    ? firstLeafId(layoutStore.state.root)
    : layoutStore.firstLeafIdFor(workspaceId)
  if (id)
    layoutStore.setFocusedTile(id, workspaceId)
}

/**
 * Post-drop cleanup after a floating window is disposed: migrate main-layout
 * focus back to the main tree if it was pointing at one of the disposed tiles.
 * Shared by the per-tile dispose-empties-window path (`closeTile` returning
 * `{ kind: 'disposed' }`) and the user-driven close-window path
 * (`removeWindow`) so the focus invariant is encoded once.
 *
 * Per-tile SELECTION entries are not scrubbed here — `useSelectionSweep` owns
 * that, gated on the projection, and reclaims them when the window leaves it.
 */
export function cleanupAfterWindowDisposal(
  layoutStore: LayoutStore,
  disposedTileIds: ReadonlySet<string> | string[],
  workspaceId: string,
): void {
  const idSet: ReadonlySet<string> = disposedTileIds instanceof Set
    ? disposedTileIds
    : new Set(disposedTileIds)
  const focusedId = layoutStore.focusedTileIdFor(workspaceId)
  if (focusedId !== null && idSet.has(focusedId))
    refocusToFirstMainTile(layoutStore, workspaceId)
}

/**
 * Repair source-workspace focus after a committed move whose `SourceCleanup`
 * closed an empty floating window.
 */
export function cleanupDisposedSourceWindow(
  layoutStore: LayoutStore,
  cleanup: SourceCleanup | undefined,
  sourceTileId: string,
  sourceWorkspaceId: string,
  effects: LayoutEffects | undefined,
  confirmed: LayoutState | null | undefined,
): void {
  if (cleanup?.source.case !== 'floatingWindowId')
    return
  const windowId = cleanup.source.value
  if (effects?.removedWindowIds.includes(windowId) || !confirmed?.floatingWindows[windowId])
    cleanupAfterWindowDisposal(layoutStore, [sourceTileId], sourceWorkspaceId)
}

// Only a confirmed empty sweep may repair the focus of its source workspace.
export async function removeEmptyFloatingWindow(
  layoutStore: LayoutStore,
  floatingWindowStore: FloatingWindowStore | undefined,
  view: TabView,
  tileId: string | undefined,
  workspaceId: string,
): Promise<boolean> {
  if (!tileId || !floatingWindowStore)
    return false
  const windowId = floatingWindowStore.getWindowForTile(tileId)
  if (!windowId)
    return false
  return floatingWindowStore.removeIfEmpty(windowId, workspaceId, tileId, id => view.forTile(id), (removedTileId) => {
    if (layoutStore.focusedTileIdFor(workspaceId) === removedTileId)
      refocusToFirstMainTile(layoutStore, workspaceId)
  })
}

/** Restore keyboard focus to a surviving tab or tab-bar control after close. */
export function focusTabBarAfterClose(focusedTileId: string | null | undefined, sourceBar?: HTMLElement | null): void {
  const active = document.activeElement
  if (active instanceof HTMLElement && active !== document.body && active.isConnected && !sourceBar?.contains(active))
    return
  const focusedBar = focusedTileId
    ? document.querySelector<HTMLElement>(`[data-testid="tab-bar"][data-tab-bar-tile-id="${CSS.escape(focusedTileId)}"]`)
    : undefined
  for (const bar of [focusedBar, sourceBar]) {
    if (!bar?.isConnected)
      continue
    const selected = bar.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')
    const candidates = bar.querySelectorAll<HTMLElement>([
      '[data-testid="tab-chip"]',
      '[role="tab"][data-testid="tab"]',
      'button:not([disabled])',
    ].join(','))
    const launch = bar.querySelectorAll<HTMLElement>('[data-testid="new-tab-button"]')
    const successors = bar.querySelectorAll<HTMLElement>('[role="tab"],[data-testid="tab-chip"]')
    for (const element of [
      selected,
      ...successors,
      ...launch,
      ...candidates,
      bar,
    ]) {
      element?.focus()
      if (document.activeElement === element)
        return
    }
  }
}
