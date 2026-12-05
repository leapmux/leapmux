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
import { getCRDTBridge } from '~/lib/crdt/bridge'
import { parseTabKey, resolveOptimisticGitInfo } from '~/stores/tab.helpers'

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

  // 1. Already open -> activate + focus.
  const existing = view.getAgentTab(childAgentId)
  if (existing) {
    selection.setActiveById(TabType.AGENT, childAgentId)
    if (existing.tileId)
      deps.focusTileId?.(existing.tileId)
    return 'activated'
  }

  const parent = item.parentAgentId
    ? view.getAgentTab(item.parentAgentId)
    : undefined
  const root = item.rootAgentId
    ? view.getAgentTab(item.rootAgentId)
    : undefined
  const anchor = [parent, root].find(tab => tab?.tileId && layoutStore.hasProjectedTile(tab.tileId))
  const tileId = anchor?.tileId ?? layoutStore.focusedTileId()
  if (!tileId || !layoutStore.hasProjectedTile(tileId))
    return 'no-tile'
  const active = parseTabKey(selection.activeKeyForTile(tileId) ?? '')
  const activeAgent = active?.type === TabType.AGENT
    ? view.getAgentTab(active.id)
    : undefined
  const owner = root ?? parent ?? activeAgent
  const workerId = owner?.workerId
  const workspaceId = owner?.workspaceId ?? getCRDTBridge()?.workspaceId()
  if (!workerId || !workspaceId)
    return 'no-tile'
  const relativeTab = anchor ?? activeAgent
  const parentId = relativeTab?.tileId === tileId
    ? relativeTab.id
    : undefined
  const label = deps.speculativeTabs()[childAgentId]?.tombstoneAt != null
    ? 'revived'
    : 'opened'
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
    metadata.patch(childAgentId, buildMetadata(item, parent?.workerId === workerId
      ? parent
      : owner))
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

function buildMetadata(item: NativeTabPlacementItem, parent: AgentTab | undefined): TabMetadata {
  // Seed the transcript’s parent before hydration so the composer and
  // sidebar already treat the new view as a provider-native child.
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
