import type { createLayoutStore } from '~/stores/layout.store'
import type { TabMetadata, TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { createEffect, createRoot } from 'solid-js'
import { workerTab } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabInsertion } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { getCRDTBridge } from '~/lib/crdt/bridge'
import { parseTabKey, resolveOptimisticGitInfo, tabKey } from '~/stores/tab.helpers'

/** Activates a live native transcript or asks its Worker to place it. */
export interface OpenSubagentTabDeps {
  view: Pick<TabView, 'getAgentTab'>
  layoutStore: Pick<ReturnType<typeof createLayoutStore>, 'focusedTileId' | 'hasProjectedTile'>
  selection: Pick<TabSelectionStore, 'setActiveById' | 'activeKeyForTile'>
  metadata: Pick<TabMetadataStore, 'patch'>
  /** Revive-capable CRDT bridge accessor; null when unwired (tests). */
  speculativeTabs: () => Record<string, { tombstoneAt?: unknown } | undefined>
  focusTileId?: (tileId: string) => void
}

export type OpenSubagentTabResult = 'activated' | 'opened' | 'revived' | 'no-tile'

export async function openSubagentTab(
  deps: OpenSubagentTabDeps,
  item: { childAgentId?: string, parentAgentId?: string, title?: string },
): Promise<OpenSubagentTabResult> {
  const childAgentId = item.childAgentId
  if (!childAgentId)
    return 'no-tile'

  const { view, layoutStore, selection } = deps

  // 1. Already open -> activate + focus.
  const existing = view.getAgentTab(childAgentId)
  if (existing) {
    selection.setActiveById(TabType.AGENT, childAgentId)
    if (existing.tileId)
      deps.focusTileId?.(existing.tileId)
    return 'activated'
  }

  // 2. Tombstoned -> revive + re-placement batch.
  const spec = deps.speculativeTabs()[childAgentId]
  if (spec && spec.tombstoneAt != null) {
    const tileId = parentTileId(deps, item) ?? focusedTile(layoutStore)
    if (!tileId || !layoutStore.hasProjectedTile(tileId))
      return 'no-tile'
    // Same worker resolution as the open branch: a registry row that carries no
    // parentAgentId (Claude/ACP never set it -- the owner IS the parent) or
    // whose parent tab is unplaced falls back to the active tab in the target
    // tile. Without this fallback a closed-then-reopened child tab is unopenable
    // for the providers that never set parentAgentId, while the same row opens
    // fine the first time.
    const workerId = parentWorkerId(deps, item) ?? activeWorkerIdForTile(deps, tileId)
    if (!workerId)
      return 'no-tile'
    return placeChildTab(deps, item, childAgentId, tileId, workerId, 'revived')
  }

  // 3. New -> place next to the parent (or focused tile fallback).
  const parentTile = parentTileId(deps, item)
  const tileId = parentTile && layoutStore.hasProjectedTile(parentTile)
    ? parentTile
    : focusedTile(layoutStore)
  if (!tileId || !layoutStore.hasProjectedTile(tileId))
    return 'no-tile'
  // parentAgentId is empty for a root-level subagent (Claude/ACP never set it;
  // it means "the owner is the parent"). Fall back to the active tab in the
  // target tile, which is the root owner that spawned the child.
  const workerId = parentWorkerId(deps, item) ?? activeWorkerIdForTile(deps, tileId)
  if (!workerId)
    return 'no-tile'

  return placeChildTab(deps, item, childAgentId, tileId, workerId, 'opened')
}

async function placeChildTab(
  deps: OpenSubagentTabDeps,
  item: { parentAgentId?: string, title?: string },
  childAgentId: string,
  tileId: string,
  workerId: string,
  label: 'opened' | 'revived',
): Promise<OpenSubagentTabResult> {
  const { view, selection, metadata } = deps
  const parent = item.parentAgentId
    ? view.getAgentTab(item.parentAgentId)
    : undefined
  const workspaceId = parent?.tileId === tileId
    ? parent.workspaceId
    : getCRDTBridge()?.workspaceId()
  if (!workspaceId)
    return 'no-tile'
  const anchor = parentKey(deps, item, tileId)
  const parentId = anchor
    ? parseTabKey(anchor)?.id
    : undefined
  try {
    const published = await workerTab.openNativeAgentTab(workerId, {
      creation: {
        tabId: childAgentId,
        placement: {
          workspaceId,
          destination: { case: 'tileId', value: tileId },
          insertion: parentId ? TabInsertion.AFTER : TabInsertion.LAST,
          relativeTabId: parentId ?? '',
        },
      },
    })
    if (published.tab?.tabId !== childAgentId || published.tab.tabType !== TabType.AGENT)
      throw new Error('The Worker did not confirm placement of this transcript.')
    metadata.patch(childAgentId, buildMetadata(deps, item, workerId))
    createRoot((dispose) => {
      const deadline = setTimeout(dispose, 30_000)
      createEffect(() => {
        if (getCRDTBridge()?.workspaceId() !== workspaceId) {
          clearTimeout(deadline)
          dispose()
          return
        }
        const current = view.getAgentTab(childAgentId)
        if (!current)
          return
        selection.setActiveById(TabType.AGENT, childAgentId)
        if (current.tileId)
          deps.focusTileId?.(current.tileId)
        clearTimeout(deadline)
        dispose()
      })
    })
    return label
  }
  catch (error) {
    showWarnToast('Could not open the subagent tab', error)
    return 'no-tile'
  }
}

function focusedTile(layoutStore: OpenSubagentTabDeps['layoutStore']): string {
  return layoutStore.focusedTileId()
}

function parentTileId(deps: OpenSubagentTabDeps, item: { parentAgentId?: string }): string | undefined {
  if (!item.parentAgentId)
    return undefined
  const parent = deps.view.getAgentTab(item.parentAgentId)
  return parent?.tileId
}

function parentWorkerId(deps: OpenSubagentTabDeps, item: { parentAgentId?: string }): string | undefined {
  if (item.parentAgentId) {
    const parent = deps.view.getAgentTab(item.parentAgentId)
    if (parent?.workerId)
      return parent.workerId
  }
  return undefined
}

// activeWorkerIdForTile resolves the workerId of the currently-active AGENT tab
// in tileId. Used as the fallback when a registry row carries no parentAgentId
// (Claude/ACP never set it -- the owner IS the parent), so the child tab still
// lands on the owner's worker.
function activeWorkerIdForTile(deps: OpenSubagentTabDeps, tileId: string): string | undefined {
  const key = deps.selection.activeKeyForTile(tileId)
  if (!key)
    return undefined
  const parsed = parseTabKey(key)
  if (!parsed || parsed.type !== TabType.AGENT)
    return undefined
  return deps.view.getAgentTab(parsed.id)?.workerId
}

function parentKey(deps: OpenSubagentTabDeps, item: { parentAgentId?: string }, tileId: string): string | undefined {
  if (!item.parentAgentId)
    return deps.selection.activeKeyForTile(tileId) ?? undefined
  return tabKey({ type: TabType.AGENT, id: item.parentAgentId })
}

function buildMetadata(
  deps: OpenSubagentTabDeps,
  item: { parentAgentId?: string, title?: string },
  workerId: string,
): TabMetadata {
  const parent = item.parentAgentId
    ? deps.view.getAgentTab(item.parentAgentId)
    : undefined
  // workerId is NOT a metadata field: it lives on the projection, and the
  // emit*Tab op carries it.
  //
  // `parentAgentId` IS one (see AgentMeta in tabMetadata.store), and the client
  // seeds it from the registry row here rather than waiting for hydration. Five
  // consumers read that link -- isSubagentTab (the turn-end sound),
  // isSteerableAgentTab (the composer), TileRenderer's isChildTranscript,
  // tabBusyProbe's close warning, and createTabTaskScope's child scoping -- and
  // each of them treats a tab with no link as a ROOT. Between the placement and
  // the listAgents reply that is the wrong answer for all five at once, so the
  // seed closes one window instead of five separate fail-open paths.
  //
  // listAgents still confirms it and adds `acceptsMessages`. That write costs
  // nothing: mergeDefined drops a value equal to the stored one, so the
  // confirmation does not re-key the tab or rebuild the tree.
  //
  // Seed title/workingDir/agentProvider + the optimistic git fields the sidebar
  // groups by until hydration lands.
  //
  // Copy the git fields only from a parent on the SAME worker. `gitToplevel` is
  // half of the repo key, and `workerId` is the other half; this child takes
  // the caller's `workerId`, which falls back to the tile's active agent when
  // the row carries no `parentAgentId`. A parent on a different worker would
  // put its own toplevel under this worker's id, where no probe ever wrote an
  // entry -- the tab would then sit under a repo with no branch name.
  const sameWorker = parent?.workerId === workerId
  const git = parent && sameWorker
    ? resolveOptimisticGitInfo(parent, parent.workingDir !== undefined
        ? { workingDir: parent.workingDir }
        : {})
    : undefined
  return {
    ...(item.title
      ? { title: item.title }
      : {}),
    ...(item.parentAgentId
      ? { parentAgentId: item.parentAgentId }
      : {}),
    ...(parent?.workingDir !== undefined
      ? { workingDir: parent.workingDir }
      : {}),
    ...(parent?.agentProvider !== undefined
      ? { agentProvider: parent.agentProvider }
      : {}),
    ...git,
  }
}
