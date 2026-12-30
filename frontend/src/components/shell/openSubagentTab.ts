import type { LayoutTab } from '~/lib/layout'
import type { createLayoutStore } from '~/stores/layout.store'
import type { AgentTab } from '~/stores/tab.types'
import type { TabMetadata, TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { createEffect, createRoot } from 'solid-js'
import { workerTab } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabInsertion } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { getLayoutBridge } from '~/lib/layout'
import { parseTabKey, resolveOptimisticGitInfo } from '~/stores/tab.helpers'

/** Activates a live native transcript or asks its Worker to place it. */
export interface OpenSubagentTabDeps {
  view: Pick<TabView, 'getAgentTab'>
  layoutStore: Pick<ReturnType<typeof createLayoutStore>, 'focusedTileId' | 'hasProjectedTile'>
  /** Whether a tile belongs to a projected floating window (in addition to `layoutStore.hasProjectedTile`). */
  hasFloatingTile?: (tileId: string) => boolean
  selection: Pick<TabSelectionStore, 'activeKeyForTile'>
  metadata: Pick<TabMetadataStore, 'get' | 'patch'>
  /** Layout snapshot for consistency with shell callers. */
  speculativeTabs?: () => Readonly<Record<string, LayoutTab | undefined>>
  revealTab: (tab: AgentTab) => void
}

export type OpenSubagentTabResult = 'activated' | 'opened' | 'no-tile' | 'error'

interface NativeTabPlacementItem {
  childAgentId?: string
  parentAgentId?: string
  rootAgentId?: string
  title?: string
}

export async function openSubagentTab(
  deps: OpenSubagentTabDeps,
  item: NativeTabPlacementItem,
): Promise<OpenSubagentTabResult> {
  const childAgentId = item.childAgentId
  if (!childAgentId)
    return 'no-tile'

  const { view, layoutStore, selection, metadata } = deps

  const existing = view.getAgentTab(childAgentId)
  if (existing) {
    deps.revealTab(existing)
    return 'activated'
  }

  const parent = item.parentAgentId
    ? view.getAgentTab(item.parentAgentId)
    : undefined
  const root = item.rootAgentId
    ? view.getAgentTab(item.rootAgentId)
    : undefined
  const hasTile = (id: string) => layoutStore.hasProjectedTile(id) || (deps.hasFloatingTile?.(id) ?? false)
  const anchor = [parent, root].find(tab => tab?.tileId && hasTile(tab.tileId))
  const tileId = anchor?.tileId ?? layoutStore.focusedTileId()
  if (!tileId || !hasTile(tileId))
    return 'no-tile'
  const active = parseTabKey(selection.activeKeyForTile(tileId) ?? '')
  const activeAgent = active?.type === TabType.AGENT
    ? view.getAgentTab(active.id)
    : undefined
  const owner = root ?? parent ?? activeAgent
  const workerId = owner?.workerId
  const workspaceId = anchor?.workspaceId ?? getLayoutBridge()?.workspaceId()
  if (!workerId || !workspaceId)
    return 'no-tile'
  const parentId = item.parentAgentId || item.rootAgentId
  const sibling = activeAgent && parentId && activeAgent.parentAgentId === parentId && activeAgent.nativeRootAgentId
    && activeAgent.tileId === tileId && activeAgent.workspaceId === workspaceId && activeAgent.workerId === workerId
    && !activeAgent.pinned
    ? activeAgent.id
    : undefined
  try {
    const bridge = getLayoutBridge()
    const proof = bridge?.awaitPlacement(workspaceId, tileId)
    const expectedLeafRev = proof && await proof
    if (proof && (!hasTile(tileId) || getLayoutBridge() !== bridge))
      return 'no-tile'
    const published = await workerTab.openNativeAgentTab(workerId, {
      creation: {
        tabId: childAgentId,
        placement: {
          workspaceId,
          ...(expectedLeafRev !== undefined && { expectedLeafRev }),
          destination: { case: 'tileId', value: tileId },
          insertion: sibling ? TabInsertion.AFTER : TabInsertion.LAST,
          relativeTabId: sibling ?? '',
          preferRelativeTab: !!sibling,
        },
      },
    })
    if (published.tab?.tabId !== childAgentId || published.tab.tabType !== TabType.AGENT)
      throw new Error('The Worker did not confirm the tab of this subagent.')
    // The Worker's own state is authoritative. The title of `item` is the
    // description of the spawn, so it would undo a rename of the subagent.
    if (!metadata.get(childAgentId)?.hydrated) {
      metadata.patch(childAgentId, buildMetadata(item, parent?.workerId === workerId
        ? parent
        : owner))
    }
    createRoot((dispose) => {
      const deadline = setTimeout(dispose, 30_000)
      createEffect(() => {
        if (getLayoutBridge()?.workspaceId() !== workspaceId) {
          clearTimeout(deadline)
          dispose()
          return
        }
        const current = view.getAgentTab(childAgentId)
        if (!current)
          return
        if (current.workspaceId === workspaceId)
          deps.revealTab(current)
        clearTimeout(deadline)
        dispose()
      })
    })
    return 'opened'
  }
  catch (error) {
    showWarnToast('Could not open the subagent tab', error)
    return 'error'
  }
}

function buildMetadata(item: NativeTabPlacementItem, parent: AgentTab | undefined): TabMetadata {
  // Seed the immediate parent for the sidebar until the Worker hydrates it.
  const parentAgentId = item.parentAgentId || item.rootAgentId || parent?.id
  const git = parent?.workingDir !== undefined
    ? resolveOptimisticGitInfo(parent, { workingDir: parent.workingDir })
    : undefined
  return {
    ...(item.title
      ? { title: item.title }
      : {}),
    ...(parentAgentId
      ? { parentAgentId }
      : {}),
    ...(item.rootAgentId
      ? { rootAgentId: item.rootAgentId }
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
