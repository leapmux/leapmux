import type { ArtifactViewMode, FileDisplayMode, FileViewMode, Tab } from './tab.types'
import type { LayoutCommandCommitted } from '~/generated/proto/leapmux/v1/layout_pb'
import { create } from '@bufbuild/protobuf'
import { TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  CloseTabsCommandSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
  MoveTabCommandSchema,
  ReorderTabsCommandSchema,
  SetTabParentCommandSchema,
  SetTabPresentationCommandSchema,
  TabPlacementTargetSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabDisplayMode, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import {
  canSetTabParent,
  getLayoutBridge,
  ordinaryTabRecord,
  tabWorkspaces,
} from '~/lib/layout'
import { after, first, positionAtInsertIdx } from '~/lib/lexorank'
import { tabKey } from './tab.helpers'
import {
  encodeArtifactViewMode,
  encodeDisplayMode,
  encodeFileViewMode,
} from './tabPresentation'

export function emitRemoveTab(type: TabType, id: string): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  return bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'closeTabs',
      value: create(CloseTabsCommandSchema, {
        tabs: [
          create(TabIdentSchema, { tabType: type, tabId: id }),
        ],
      }),
    },
  }))
}

export async function removeArtifactTabConfirmed(id: string): Promise<LayoutCommandCommitted | undefined> {
  const bridge = getLayoutBridge()
  if (!bridge)
    return undefined
  const outcome = await bridge.submitConfirmed(create(LayoutCommandSchema, {
    kind: {
      case: 'closeTabs',
      value: create(CloseTabsCommandSchema, {
        tabs: [
          create(TabIdentSchema, { tabType: TabType.ARTIFACT, tabId: id }),
        ],
      }),
    },
  }))
  if (outcome.kind === 'committed')
    return outcome.value
  if (outcome.kind === 'rejected') {
    const reason = outcome.reason
    if (typeof reason === 'object' && reason !== null && 'reason' in reason) {
      const code = (reason as { reason: LayoutCommandRejectionReason }).reason
      if (code === LayoutCommandRejectionReason.NOT_FOUND)
        return undefined
      const message = 'message' in reason && typeof (reason as { message?: unknown }).message === 'string'
        ? (reason as { message: string }).message
        : ''
      throw new Error(message || 'The Hub rejected closing the artifact viewer.')
    }
    throw reason instanceof Error
      ? reason
      : new Error('The Hub rejected closing the artifact viewer.')
  }
  return undefined
}

export function hasLiveTabRecord(id: string): boolean {
  return getLayoutBridge()?.speculativeState()?.tabs[id] !== undefined
}

export function emitRemoveTabs(type: TabType, ids: readonly string[]): number {
  const bridge = getLayoutBridge()
  if (!bridge || ids.length === 0)
    return 0
  return bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'closeTabs',
      value: create(CloseTabsCommandSchema, {
        tabs: ids.map(id => create(TabIdentSchema, { tabType: type, tabId: id })),
      }),
    },
  }))
}

export function emitSetTabPosition(type: TabType, id: string, position: string): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  const tileId = bridge.speculativeState()?.tabs[id]?.tileId
  if (!tileId)
    return 0
  return bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'reorderTabs',
      value: create(ReorderTabsCommandSchema, {
        tileId,
        placements: [
          create(TabPlacementTargetSchema, {
            tab: create(TabIdentSchema, { tabType: type, tabId: id }),
            tileId,
            position,
          }),
        ],
      }),
    },
  }), { coalesceKey: `reorder:${tileId}:${id}` })
}

export interface TabPresentationPatch {
  displayMode?: FileDisplayMode | null | undefined
  fileViewMode?: FileViewMode | null | undefined
  fileDiffBase?: string | null | undefined
  artifactViewMode?: ArtifactViewMode | null | undefined
}

/**
 * Emits `SetTabPresentationCommand` to synchronize File or Artifact viewer
 * modes across devices. Pass `null` to clear a field on Hub; omit or pass
 * `undefined` to leave it untouched.
 */
export function emitSetTabPresentation(
  type: TabType,
  id: string,
  patch: TabPresentationPatch,
): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  const displayMode = patch.displayMode === undefined
    ? undefined
    : patch.displayMode === null
      ? TabDisplayMode.UNSPECIFIED
      : encodeDisplayMode(patch.displayMode)
  const fileViewMode = patch.fileViewMode === undefined
    ? undefined
    : patch.fileViewMode === null
      ? TabFileViewMode.UNSPECIFIED
      : encodeFileViewMode(patch.fileViewMode)
  const fileDiffBase = patch.fileDiffBase === undefined
    ? undefined
    : patch.fileDiffBase === null
      ? ''
      : patch.fileDiffBase
  const artifactViewMode = patch.artifactViewMode === undefined
    ? undefined
    : patch.artifactViewMode === null
      ? TabArtifactViewMode.UNSPECIFIED
      : encodeArtifactViewMode(patch.artifactViewMode)

  const fields = [
    displayMode !== undefined
      ? 'd'
      : '',
    fileViewMode !== undefined
      ? 'v'
      : '',
    fileDiffBase !== undefined
      ? 'b'
      : '',
    artifactViewMode !== undefined
      ? 'a'
      : '',
  ].join('')
  if (!fields)
    return 0

  return bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'setTabPresentation',
      value: create(SetTabPresentationCommandSchema, {
        tab: create(TabIdentSchema, { tabType: type, tabId: id }),
        ...(displayMode !== undefined
          ? { displayMode }
          : {}),
        ...(fileViewMode !== undefined
          ? { fileViewMode }
          : {}),
        ...(fileDiffBase !== undefined
          ? { fileDiffBase }
          : {}),
        ...(artifactViewMode !== undefined
          ? { artifactViewMode }
          : {}),
      }),
    },
  }), { coalesceKey: `tab-pres:${id}:${fields}` })
}

function tabPositionView(tab: Tab): { position?: string } {
  return tab.position === undefined
    ? {}
    : { position: tab.position }
}

export function emitMoveTabToTile(type: TabType, id: string, tileId: string, position = ''): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  const current = bridge.speculativeState()?.tabs[id]?.tileId
  if (current === tileId && !position)
    return 0
  return bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'moveTab',
      value: create(MoveTabCommandSchema, {
        tab: create(TabIdentSchema, { tabType: type, tabId: id }),
        targetTileId: tileId,
        position,
      }),
    },
  }))
}

export function emitReorderTabs(tabsInTile: Tab[], fromKey: string, toKey: string): number {
  const fromIdx = tabsInTile.findIndex(t => tabKey(t) === fromKey)
  const toIdx = tabsInTile.findIndex(t => tabKey(t) === toKey)
  if (fromIdx === -1 || toIdx === -1 || fromIdx === toIdx)
    return 0
  const reordered = tabsInTile.map(t => ({ ...t }))
  const [moved] = reordered.splice(fromIdx, 1)
  if (moved === undefined)
    return 0
  const newPosition = positionAtInsertIdx(reordered.map(tabPositionView), toIdx)
  return emitSetTabPosition(moved.type, moved.id, newPosition)
}

export function emitReassignTabsToTile(tabs: Tab[], oldTileIds: string[], newTileId: string): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  const oldSet = new Set(oldTileIds)
  const reassigned = tabs.filter(t => t.tileId !== undefined && oldSet.has(t.tileId) && t.tileId !== newTileId)
  if (reassigned.length === 0)
    return 0
  let lastSeq = 0
  for (const t of reassigned) {
    lastSeq = bridge.enqueue(create(LayoutCommandSchema, {
      kind: {
        case: 'moveTab',
        value: create(MoveTabCommandSchema, {
          tab: create(TabIdentSchema, { tabType: t.type, tabId: t.id }),
          targetTileId: newTileId,
        }),
      },
    }))
  }
  return lastSeq
}

export function emitMergeTabsIntoTile(
  sourceTabs: Tab[],
  targetTabs: Tab[],
  targetTileId: string,
): number {
  const bridge = getLayoutBridge()
  if (!bridge || sourceTabs.length === 0)
    return 0
  let lastPos = targetTabs.at(-1)?.position ?? ''
  let lastSeq = 0
  for (const tab of sourceTabs) {
    const newPos = lastPos
      ? after(lastPos)
      : first()
    lastPos = newPos
    lastSeq = bridge.enqueue(create(LayoutCommandSchema, {
      kind: {
        case: 'moveTab',
        value: create(MoveTabCommandSchema, {
          tab: create(TabIdentSchema, { tabType: tab.type, tabId: tab.id }),
          targetTileId,
          position: newPos,
        }),
      },
    }))
  }
  return lastSeq
}

function countSeparatedParentLinks(state: NonNullable<ReturnType<NonNullable<ReturnType<typeof getLayoutBridge>>['speculativeState']>>, tabId: string, targetWorkspaceId: string): number {
  const workspaceOf = tabWorkspaces(state)
  const moved = state.tabs[tabId]
  if (!ordinaryTabRecord(moved))
    return 0
  let count = 0
  if (moved.parentTabId) {
    const parent = state.tabs[moved.parentTabId]
    if (ordinaryTabRecord(parent) && workspaceOf(parent.tileId) !== targetWorkspaceId)
      count++
  }
  for (const child of Object.values(state.tabs)) {
    if (ordinaryTabRecord(child) && child.parentTabId === tabId && workspaceOf(child.tileId) !== targetWorkspaceId)
      count++
  }
  return count
}

export function emitMoveTabToWorkspace(
  type: TabType,
  id: string,
  tileId: string,
  position: string,
  onDetachedLinks?: (count: number) => void,
): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  const state = bridge.speculativeState()
  const targetWorkspace = state
    ? tabWorkspaces(state)(tileId)
    : undefined
  const detachedCount = state && targetWorkspace
    ? countSeparatedParentLinks(state, id, targetWorkspace)
    : 0
  const cmd = create(LayoutCommandSchema, {
    kind: {
      case: 'moveTab',
      value: create(MoveTabCommandSchema, {
        tab: create(TabIdentSchema, { tabType: type, tabId: id }),
        targetTileId: tileId,
        position,
        clearSeparatedParents: true,
      }),
    },
  })
  if (!onDetachedLinks || detachedCount === 0)
    return bridge.enqueue(cmd)
  void bridge.commit(cmd, { reportRejection: true }).then((result) => {
    if (result.kind === 'committed' && getLayoutBridge() === bridge)
      onDetachedLinks(detachedCount)
  })
  return 1
}

export async function setTabParent(tab: Tab, parentId: string): Promise<boolean> {
  const bridge = getLayoutBridge()
  const state = bridge?.speculativeState()
  if (!bridge || !state || !canSetTabParent(state, tab.id, parentId))
    return false
  const result = await bridge.commit(create(LayoutCommandSchema, {
    kind: {
      case: 'setTabParent',
      value: create(SetTabParentCommandSchema, {
        tab: create(TabIdentSchema, { tabType: tab.type, tabId: tab.id }),
        parentTabId: parentId,
      }),
    },
  }))
  return result.kind === 'committed'
}

export function positionAtEnd(tabsInTile: Tab[]): string {
  return positionAtInsertIdx(tabsInTile.map(tabPositionView), tabsInTile.length)
}

export function positionAfterKey(tabsInTile: Tab[], afterKey: string | undefined): string {
  if (!afterKey)
    return positionAtEnd(tabsInTile)
  const idx = tabsInTile.findIndex(t => tabKey(t) === afterKey)
  return positionAtInsertIdx(tabsInTile.map(tabPositionView), idx >= 0
    ? idx + 1
    : tabsInTile.length)
}
