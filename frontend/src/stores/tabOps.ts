import type { ArtifactViewMode, BaseTab, FileDiffBase, FileDisplayMode, FileViewMode, Tab } from './tab.types'
import type { AttentionTabKind, TabAttentionAckStore } from './tabAttentionAck.store'
import type { LayoutCommandCommitted } from '~/generated/proto/leapmux/v1/layout_pb'
import { create } from '@bufbuild/protobuf'
import { TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  CloseTabsCommandSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
  MoveTabCommandSchema,
  ReorderTabsCommandSchema,
  SetTabAttentionModeCommandSchema,
  SetTabParentCommandSchema,
  SetTabPresentationCommandSchema,
  TabPlacementTargetSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabAttentionMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { effectiveTabAttentionMode } from '~/lib/attentionPolicy'
import {
  canSetTabParent,
  getLayoutBridge,
  ordinaryTabRecord,
  tabWorkspaces,
} from '~/lib/layout'
import { isLayoutRejectedPayload, layoutRejectionLabel } from '~/lib/layout/rejectionLabel'
import { after, first, positionAtInsertIdx } from '~/lib/lexorank'
import { tabKey } from './tab.helpers'
import {
  encodeArtifactViewMode,
  encodeDisplayMode,
  encodeFileDiffBase,
  encodeFileViewMode,
} from './tabPresentation'

function makeMoveTabCommand(
  type: TabType,
  id: string,
  targetTileId: string,
  position?: string,
  clearSeparatedParents = false,
) {
  return create(LayoutCommandSchema, {
    kind: {
      case: 'moveTab',
      value: create(MoveTabCommandSchema, {
        tab: create(TabIdentSchema, { tabType: type, tabId: id }),
        targetTileId,
        ...(position !== undefined
          ? { position }
          : {}),
        ...(clearSeparatedParents
          ? { clearSeparatedParents: true }
          : {}),
      }),
    },
  })
}

export function emitRemoveTab(type: TabType, id: string): number {
  return emitRemoveTabs(type, [id])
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
    if (isLayoutRejectedPayload(outcome.reason) && outcome.reason.reason === LayoutCommandRejectionReason.NOT_FOUND)
      return undefined
    if (outcome.reason instanceof Error)
      throw outcome.reason
    throw new Error(layoutRejectionLabel(outcome.reason, 'The Hub rejected closing the artifact viewer.'))
  }
  if (outcome.reason instanceof Error)
    throw outcome.reason
  throw new Error(layoutRejectionLabel(outcome.reason, 'Failed to close the artifact viewer.'))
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
  fileDiffBase?: FileDiffBase | null | undefined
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
      ? TabFileDiffBase.UNSPECIFIED
      : encodeFileDiffBase(patch.fileDiffBase)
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

/**
 * Emits `SetTabAttentionModeCommand` to update a tab's notification policy
 * (`NORMAL`, `DELEGATED`, or `MUTED`) across devices.
 */
export function emitSetTabAttentionMode(
  type: TabType,
  id: string,
  mode: TabAttentionMode,
): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  return bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'setTabAttentionMode',
      value: create(SetTabAttentionModeCommandSchema, {
        tab: create(TabIdentSchema, { tabType: type, tabId: id }),
        attentionMode: mode,
      }),
    },
  }), { coalesceKey: `tab-attention:${id}` })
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
  return bridge.enqueue(makeMoveTabCommand(type, id, tileId, position))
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
    lastSeq = bridge.enqueue(makeMoveTabCommand(tab.type, tab.id, targetTileId, newPos))
  }
  return lastSeq
}

/** Minimal ack-store interface accepted by `ackTabPriorAttention` and `promoteTabToNormalWithAck`. */
export type AttentionAckLike = Pick<TabAttentionAckStore, 'ack' | 'pendingAckSeq'>

/**
 * Acknowledges a tab's unacked Worker `attentionSeq` (or a captured `priorSeq`)
 * before promoting or detaching a previously suppressed tab to `NORMAL` so old
 * suppressed events do not suddenly light up badges or Needs Attention.
 */
export function ackTabPriorAttention(
  tab: Pick<BaseTab, 'id' | 'workerId' | 'attentionSeq' | 'ackSeq'> & { type: TabType },
  attentionAck: AttentionAckLike | undefined,
  priorSeq?: bigint,
): void {
  if (!attentionAck || !tab.workerId)
    return
  const tabType: AttentionTabKind | null = tab.type === TabType.AGENT
    ? 'agent'
    : tab.type === TabType.TERMINAL
      ? 'terminal'
      : null
  if (!tabType)
    return
  const seq = priorSeq ?? tab.attentionSeq
  if (seq === undefined || seq <= 0n)
    return
  const ackSeq = tab.ackSeq ?? 0n
  const pending = attentionAck.pendingAckSeq(tab.workerId, tabType, tab.id)
  if (Number(seq) <= Math.max(Number(ackSeq), pending))
    return
  attentionAck.ack({ workerId: tab.workerId, tabType, tabId: tab.id }, Number(seq))
}

/**
 * Synchronously acks any unacked prior `attentionSeq` and switches the tab to
 * `TabAttentionMode.NORMAL`.
 */
export function promoteTabToNormalWithAck(
  tab: Pick<BaseTab, 'id' | 'workerId' | 'attentionSeq' | 'ackSeq'> & { type: TabType },
  attentionAck: AttentionAckLike | undefined,
): number {
  ackTabPriorAttention(tab, attentionAck)
  return emitSetTabAttentionMode(tab.type, tab.id, TabAttentionMode.NORMAL)
}

function separatedParentLinks(
  state: NonNullable<ReturnType<NonNullable<ReturnType<typeof getLayoutBridge>>['speculativeState']>>,
  tabId: string,
  targetWorkspaceId: string,
): { count: number, hasDelegated: boolean } {
  const workspaceOf = tabWorkspaces(state)
  const moved = state.tabs[tabId]
  if (!ordinaryTabRecord(moved))
    return { count: 0, hasDelegated: false }
  let count = 0
  let hasDelegated = false
  if (moved.parentTabId) {
    const parent = state.tabs[moved.parentTabId]
    if (ordinaryTabRecord(parent) && workspaceOf(parent.tileId) !== targetWorkspaceId) {
      count++
      if (moved.attentionMode === TabAttentionMode.DELEGATED)
        hasDelegated = true
    }
  }
  for (const child of Object.values(state.tabs)) {
    if (ordinaryTabRecord(child) && child.parentTabId === tabId && workspaceOf(child.tileId) !== targetWorkspaceId) {
      count++
      if (child.attentionMode === TabAttentionMode.DELEGATED)
        hasDelegated = true
    }
  }
  return { count, hasDelegated }
}

export function emitMoveTabToWorkspace(
  type: TabType,
  id: string,
  tileId: string,
  position: string,
  onDetachedLinks?: (count: number) => void,
  onCommitted?: () => void,
): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  const state = bridge.speculativeState()
  const targetWorkspace = state
    ? tabWorkspaces(state)(tileId)
    : undefined
  const { count: detachedCount, hasDelegated } = state && targetWorkspace
    ? separatedParentLinks(state, id, targetWorkspace)
    : { count: 0, hasDelegated: false }
  const cmd = makeMoveTabCommand(type, id, tileId, position, true)
  if (hasDelegated) {
    // Wait for Hub confirmation before exposing the atomic DELEGATED -> NORMAL
    // reset in speculative state so a rejected move never triggers premature
    // auto-ack, historical badge flicker, or destination focus/selection churn.
    void bridge.submitConfirmed(cmd, { reportRejection: true }).then((result) => {
      if (result.kind === 'committed' && getLayoutBridge() === bridge) {
        onCommitted?.()
        if (detachedCount > 0)
          onDetachedLinks?.(detachedCount)
      }
    })
    return 1
  }
  if (!onDetachedLinks || detachedCount === 0) {
    const seq = bridge.enqueue(cmd)
    if (seq > 0)
      onCommitted?.()
    return seq
  }
  void bridge.commit(cmd, { reportRejection: true }).then((result) => {
    if (result.kind === 'committed' && getLayoutBridge() === bridge)
      onDetachedLinks(detachedCount)
  })
  onCommitted?.()
  return 1
}

export async function setTabParent(tab: Tab, parentId: string): Promise<boolean> {
  const bridge = getLayoutBridge()
  const state = bridge?.speculativeState()
  if (!bridge || !state || !canSetTabParent(state, tab.id, parentId))
    return false
  const cmd = create(LayoutCommandSchema, {
    kind: {
      case: 'setTabParent',
      value: create(SetTabParentCommandSchema, {
        tab: create(TabIdentSchema, { tabType: tab.type, tabId: tab.id }),
        parentTabId: parentId,
      }),
    },
  })
  const detachingDelegated = parentId === '' && effectiveTabAttentionMode(tab) === TabAttentionMode.DELEGATED
  const result = detachingDelegated
    ? await bridge.submitConfirmed(cmd)
    : await bridge.commit(cmd)
  return result.kind === 'committed' && getLayoutBridge() === bridge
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
