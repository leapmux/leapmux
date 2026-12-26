import type { ArtifactViewMode, BaseTab, FileDiffBase, FileDisplayMode, FileViewMode, Tab } from './tab.types'
import type { AttentionTabKind, TabAttentionAckStore } from './tabAttentionAck.store'
import type { TabMetadataStore } from './tabMetadata.store'
import type { LayoutCommandCommitted } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutState } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { batch, createComputed, untrack } from 'solid-js'
import { TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  CloseTabsCommandSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
  MoveTabCommandSchema,
  ReorderTabsCommandSchema,
  SetTabAttentionModeCommandSchema,
  SetTabParentCommandSchema,
  SetTabPinnedCommandSchema,
  SetTabPresentationCommandSchema,
  TabPlacementTargetSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabAttentionMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { effectiveTabAttentionMode } from '~/lib/attentionPolicy'
import {
  canSetTabParent,
  cmpStr,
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

export function emitSetTabPinned(type: TabType, id: string, pinned: boolean): number {
  const bridge = getLayoutBridge()
  if (!bridge)
    return 0
  return bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'setTabPinned',
      value: create(SetTabPinnedCommandSchema, {
        tab: create(TabIdentSchema, { tabType: type, tabId: id }),
        pinned,
      }),
    },
  }), { coalesceKey: `tab-pin:${id}` })
}
function tabPositionView(tab: Tab): { position?: string } {
  return tab.position === undefined
    ? {}
    : { position: tab.position }
}

/**
 * Computes the LexoRank position for placing `draggedTab` on a tile holding
 * `targetTabs` (which includes `draggedTab` for intra-tile reorders and
 * excludes it for cross-tile drops), clamped to `draggedTab`'s pinned/unpinned
 * partition.
 */
export function partitionedInsertPosition(
  targetTabs: readonly Tab[],
  draggedTab: Tab,
  nearTabKey?: string,
): string {
  const draggedPinned = Boolean(draggedTab.pinned)
  const draggedKey = tabKey(draggedTab)
  const samePartition = targetTabs.filter(t => Boolean(t.pinned) === draggedPinned)
  const fromIdx = samePartition.findIndex(t => tabKey(t) === draggedKey)
  const peers = fromIdx === -1
    ? samePartition
    : samePartition.filter((_, i) => i !== fromIdx)

  let insertIdx = peers.length
  if (nearTabKey) {
    const nearTab = targetTabs.find(t => tabKey(t) === nearTabKey)
    if (nearTab) {
      if (Boolean(nearTab.pinned) !== draggedPinned) {
        insertIdx = draggedPinned ? peers.length : 0
      }
      else {
        const samePartitionNearIdx = samePartition.findIndex(t => tabKey(t) === nearTabKey)
        if (samePartitionNearIdx === fromIdx) {
          insertIdx = fromIdx
        }
        else {
          const peerIdx = peers.findIndex(t => tabKey(t) === nearTabKey)
          if (peerIdx !== -1)
            insertIdx = peerIdx + (fromIdx !== -1 && fromIdx < samePartitionNearIdx ? 1 : 0)
        }
      }
    }
  }

  return positionAtInsertIdx(peers.map(tabPositionView), insertIdx)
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
  const moved = tabsInTile[fromIdx]
  if (moved === undefined)
    return 0
  const newPosition = partitionedInsertPosition(tabsInTile, moved, toKey)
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
  let lastPinnedPos = ''
  let lastUnpinnedPos = ''
  for (const t of targetTabs) {
    const pos = t.position ?? ''
    if (t.pinned) {
      if (cmpStr(pos, lastPinnedPos) > 0)
        lastPinnedPos = pos
    }
    else if (cmpStr(pos, lastUnpinnedPos) > 0) {
      lastUnpinnedPos = pos
    }
  }
  let lastSeq = 0
  for (const tab of sourceTabs) {
    let newPos: string
    if (tab.pinned) {
      newPos = lastPinnedPos ? after(lastPinnedPos) : first()
      lastPinnedPos = newPos
    }
    else {
      newPos = lastUnpinnedPos ? after(lastUnpinnedPos) : first()
      lastUnpinnedPos = newPos
    }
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
 * Synchronously acks any unacked prior `attentionSeq`, clears any stale local
 * `attentionEvent`, and switches the tab to `TabAttentionMode.NORMAL`.
 */
export function promoteTabToNormalWithAck(
  tab: Pick<BaseTab, 'id' | 'workerId' | 'attentionSeq' | 'ackSeq'> & { type: TabType },
  attentionAck: AttentionAckLike | undefined,
  metadata?: Pick<TabMetadataStore, 'get' | 'patch'>,
): number {
  if (metadata && untrack(() => metadata.get(tab.id)?.attentionEvent))
    metadata.patch(tab.id, { attentionEvent: null })
  ackTabPriorAttention(tab, attentionAck)
  return emitSetTabAttentionMode(tab.type, tab.id, TabAttentionMode.NORMAL)
}

export interface ConfirmedAttentionPromotionAckOpts {
  confirmedState: () => LayoutState | null
  metadata: Pick<TabMetadataStore, 'get' | 'patch'>
  attentionAck: AttentionAckLike
}

/**
 * Synchronously acknowledges live prior Worker `attentionSeq` and clears stale
 * local `attentionEvent` whenever `confirmedState` transitions an existing tab
 * from `DELEGATED` or `MUTED` to `NORMAL` (local commit, `unknown` recovery,
 * or CLI / cross-device `UserSyncDelta`).
 */
export function useConfirmedAttentionPromotionAck(opts: ConfirmedAttentionPromotionAckOpts): void {
  let prev: LayoutState | null = null
  createComputed(() => {
    const next = opts.confirmedState()
    const previous = prev
    prev = next
    if (!previous || !next || previous.userId !== next.userId || previous.tabs === next.tabs)
      return
    untrack(() => {
      const toAck: Array<{
        id: string
        type: TabType
        workerId: string | undefined
        attentionSeq: bigint | undefined
        ackSeq: bigint | undefined
      }> = []
      const toClearLocal: string[] = []
      for (const [tabId, nextTab] of Object.entries(next.tabs)) {
        const prevTab = previous.tabs[tabId]
        if (!prevTab)
          continue
        const prevMode = effectiveTabAttentionMode(prevTab)
        if (prevMode !== TabAttentionMode.DELEGATED && prevMode !== TabAttentionMode.MUTED)
          continue
        if (effectiveTabAttentionMode(nextTab) !== TabAttentionMode.NORMAL)
          continue
        const meta = opts.metadata.get(tabId)
        if (meta?.attentionEvent)
          toClearLocal.push(tabId)
        if (meta?.attentionSeq !== undefined && meta.attentionSeq > 0n) {
          toAck.push({
            id: tabId,
            type: nextTab.tabType,
            workerId: nextTab.workerId || undefined,
            attentionSeq: meta.attentionSeq,
            ackSeq: meta.ackSeq,
          })
        }
      }
      if (toClearLocal.length === 0 && toAck.length === 0)
        return
      batch(() => {
        for (const tabId of toClearLocal)
          opts.metadata.patch(tabId, { attentionEvent: null })
        for (const entry of toAck)
          ackTabPriorAttention(entry, opts.attentionAck)
      })
    })
  })
}

function separatedParentLinkCount(
  state: NonNullable<ReturnType<NonNullable<ReturnType<typeof getLayoutBridge>>['speculativeState']>>,
  tabId: string,
  targetWorkspaceId: string,
): number {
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
    ? separatedParentLinkCount(state, id, targetWorkspace)
    : 0
  const cmd = makeMoveTabCommand(type, id, tileId, position, true)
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
  const cmd = create(LayoutCommandSchema, {
    kind: {
      case: 'setTabParent',
      value: create(SetTabParentCommandSchema, {
        tab: create(TabIdentSchema, { tabType: tab.type, tabId: tab.id }),
        parentTabId: parentId,
      }),
    },
  })
  const result = await bridge.commit(cmd)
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
