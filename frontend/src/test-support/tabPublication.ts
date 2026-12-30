import type { TestLayoutBridgeHandle } from './layoutBridge'
import type { TestTabStores } from './tabStores'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { TabCreation, TabPresentation } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { LayoutTab } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { useTabCreation } from '~/components/shell/useTabCreation'
import {
  PublishedTabSchema,
  TabArtifactViewMode,
  TabAttentionMode,
  TabDisplayMode,
  TabFileDiffBase,
  TabFileViewMode,
} from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { effectiveTabAttentionMode } from '~/lib/attentionPolicy'
import { getLayoutBridge } from '~/lib/layout'
import { createRepoGitStore } from '~/stores/repoGit.store'

export interface TabPresentationUpdate {
  displayMode?: TabDisplayMode
  fileViewMode?: TabFileViewMode
  fileDiffBase?: TabFileDiffBase
  artifactViewMode?: TabArtifactViewMode
  parentTabId?: string
  nativeRootAgentId?: string
  attentionMode?: TabAttentionMode
}

/** Deliver committed Hub layout tab publications through the test layout harness. */
export function createCanonicalTabPublisher(harness: TestLayoutBridgeHandle) {
  function receipt(
    type: TabType,
    id: string,
    at: { workspaceId?: string, tileId?: string, position?: string, parentTabId?: string, attentionMode?: TabAttentionMode } = {},
  ) {
    return create(PublishedTabSchema, {
      tab: { tabType: type, tabId: id },
      workspaceId: at.workspaceId ?? harness.workspaceId,
      tileId: at.tileId ?? harness.rootTileId,
      position: at.position ?? 'n',
      parentTabId: at.parentTabId ?? '',
      attentionMode: effectiveTabAttentionMode({ attentionMode: at.attentionMode }),
    })
  }

  function publish(
    type: TabType,
    id: string,
    at: {
      workspaceId?: string
      tileId?: string
      workerId?: string
      position?: string
      pinned?: boolean
      createdRev?: bigint
      parentTabId?: string
      nativeRootAgentId?: string
      attentionMode?: TabAttentionMode
      presentation?: TabPresentation | undefined
    } = {},
  ) {
    const result = receipt(type, id, at)
    if (!harness.confirmedState.nodes[result.tileId] && harness.speculativeState.nodes[result.tileId])
      harness.ackPending()
    const preferences = at.presentation
    const record: LayoutTab = {
      tabId: id,
      tabType: type,
      workspaceId: result.workspaceId,
      tileId: result.tileId,
      position: result.position,
      pinned: at.pinned ?? false,
      workerId: at.workerId ?? 'w1',
      parentTabId: at.nativeRootAgentId ? '' : result.parentTabId,
      createdRev: at.createdRev ?? 0n,
      parentRev: 0n,
      nativeRootAgentId: at.nativeRootAgentId ?? '',
      attentionMode: result.attentionMode,
      displayMode: preferences?.displayMode ?? TabDisplayMode.UNSPECIFIED,
      fileViewMode: preferences?.fileViewMode ?? TabFileViewMode.UNSPECIFIED,
      fileDiffBase: preferences?.fileDiffBase ?? TabFileDiffBase.UNSPECIFIED,
      artifactViewMode: preferences?.artifactViewMode ?? TabArtifactViewMode.UNSPECIFIED,
    }
    harness.mutateConfirmed(state => ({
      ...state,
      tabs: {
        ...state.tabs,
        [id]: record,
      },
    }))
    return result
  }

  function presentation(_type: TabType, id: string, patch: TabPresentationUpdate) {
    harness.mutateConfirmed((state) => {
      const existing = state.tabs[id]
      if (!existing)
        return state
      const parentChanged = patch.parentTabId !== undefined && patch.parentTabId !== existing.parentTabId
      const nextParentTabId = patch.parentTabId ?? existing.parentTabId
      const detached = patch.parentTabId === '' && existing.parentTabId !== ''
      const nextAttentionMode = patch.attentionMode !== undefined
        ? effectiveTabAttentionMode({ attentionMode: patch.attentionMode })
        : detached && existing.attentionMode === TabAttentionMode.DELEGATED
          ? TabAttentionMode.NORMAL
          : existing.attentionMode
      return {
        ...state,
        tabs: {
          ...state.tabs,
          [id]: {
            ...existing,
            ...(patch.displayMode !== undefined
              ? { displayMode: patch.displayMode }
              : {}),
            ...(patch.fileViewMode !== undefined
              ? { fileViewMode: patch.fileViewMode }
              : {}),
            ...(patch.fileDiffBase !== undefined
              ? { fileDiffBase: patch.fileDiffBase }
              : {}),
            ...(patch.artifactViewMode !== undefined
              ? { artifactViewMode: patch.artifactViewMode }
              : {}),
            ...(patch.parentTabId !== undefined
              ? { parentTabId: nextParentTabId }
              : {}),
            ...(patch.nativeRootAgentId !== undefined
              ? { nativeRootAgentId: patch.nativeRootAgentId }
              : {}),
            attentionMode: nextAttentionMode,
            ...(parentChanged
              ? { parentRev: existing.parentRev + 1n }
              : {}),
          },
        },
      }
    })
  }

  function remove(id: string) {
    harness.mutateConfirmed((state) => {
      if (!(id in state.tabs))
        return state
      const nextTabs = { ...state.tabs }
      delete nextTabs[id]
      return {
        ...state,
        tabs: nextTabs,
      }
    })
  }

  function publishCreation(type: TabType, workerId: string, creation: TabCreation | undefined) {
    if (!creation?.placement)
      throw new Error('The test Worker requires a creation intent.')
    const placement = creation.placement
    const tileId = placement.destination.case === 'tileId'
      ? placement.destination.value
      : harness.speculativeState.workspaces[placement.workspaceId]?.rootNodeId
    if (!tileId)
      throw new Error('The test Worker requires a canonical workspace root.')
    return publish(type, creation.tabId, {
      workerId,
      tileId,
      workspaceId: placement.workspaceId,
      parentTabId: placement.parentTabId,
      attentionMode: creation.attentionMode || TabAttentionMode.NORMAL,
      presentation: creation.presentation,
    })
  }

  return {
    publishCreation,
    receipt,
    publish,
    presentation,
    remove,
  }
}

/** Wire the production creation coordinator to an installed reactive test bridge. */
export function createTestTabCreation(
  stores: Pick<TestTabStores, 'view' | 'metadata' | 'selection' | 'layoutStore'>,
  repoGitStore: ReturnType<typeof createRepoGitStore> = createRepoGitStore(),
) {
  const bridge = getLayoutBridge()
  if (!bridge)
    throw new Error('Install the test layout bridge before creating the coordinator.')
  return useTabCreation({
    ...stores,
    repoGitStore,
    userId: () => bridge.speculativeState()?.userId,
    state: bridge.speculativeState,
    activeWorkspaceId: bridge.workspaceId,
    settingsPendingAxes: () => new Set(),
    selectWorkspace: () => {},
    focusEditor: () => {},
  })
}
