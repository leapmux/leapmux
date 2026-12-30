import type { DraftTabStore } from './draftTabs.store'
import type { ArtifactViewerTabType, ArtifactViewMode, BaseTab, FileDiffBase, FileDisplayMode, FileViewMode, Tab } from './tab.types'
import type { AttentionTabKind, TabAttentionAckStore } from './tabAttentionAck.store'
import type { TabMetadataStore } from './tabMetadata.store'
import type { ExpectedTabHierarchy, ExpectedTabParent, LayoutCommand, LayoutCommandCommitted, MoveLocationCommand, SourceCleanup } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutCommandOutcome, LayoutState, LayoutTab } from '~/lib/layout'
import type { LayoutCommitOptions } from '~/lib/layout/bridge'
import { create } from '@bufbuild/protobuf'
import { batch, createComputed, untrack } from 'solid-js'
import { TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  CloseTabsCommandSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
  MoveTabCommandSchema,
  NodeKind,
  ReorderTabsCommandSchema,
  SetTabAttentionModeCommandSchema,
  SetTabParentCommandSchema,
  SetTabPinnedCommandSchema,
  SetTabPresentationCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabAttentionMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { effectiveTabAttentionMode } from '~/lib/attentionPolicy'
import {
  canSetTabParent,
  getLayoutBridge,
  projectLayoutCommand,
} from '~/lib/layout'
import { isLayoutRejectedPayload, layoutRejectionLabel } from '~/lib/layout/rejectionLabel'

import {
  encodeArtifactViewMode,
  encodeDisplayMode,
  encodeFileDiffBase,
  encodeFileViewMode,
} from './tabPresentation'

export interface MoveOptions {
  sourceWorkspaceId?: string
  sourceTileId?: string
  targetWorkspaceId?: string
  cleanup?: SourceCleanup | undefined
  expectedHierarchy?: ExpectedTabHierarchy | undefined
}

function makeMoveTabCommand(state: LayoutState | null | undefined, tabType: TabType, tabId: string, targetTileId: string, opts: MoveOptions = {}) {
  const source = state?.tabs[tabId]
  const target = state?.nodes[targetTileId]
  if (!source || source.tabType !== tabType || !target || target.kind !== NodeKind.LEAF || source.tileId === targetTileId
    || (opts.sourceTileId !== undefined && source.tileId !== opts.sourceTileId)
    || (opts.sourceWorkspaceId !== undefined && source.workspaceId !== opts.sourceWorkspaceId)
    || (opts.targetWorkspaceId !== undefined && target.workspaceId !== opts.targetWorkspaceId)) {
    return undefined
  }
  return create(LayoutCommandSchema, {
    kind: {
      case: 'moveTab',
      value: create(MoveTabCommandSchema, {
        tab: { tabType, tabId },
        sourceTileId: source.tileId,
        sourceWorkspaceId: source.workspaceId,
        targetTileId,
        targetWorkspaceId: target.workspaceId,
        clearSeparatedParents: source.workspaceId !== target.workspaceId,
        ...(opts.cleanup && { cleanup: opts.cleanup }),
        ...(opts.expectedHierarchy && { expectedHierarchy: opts.expectedHierarchy }),
      }),
    },
  })
}

const arrangementOptions = { reportRejection: true, requeueOnBootChange: false, retryOnceOnUnknown: true }
const relativeOptions = { ...arrangementOptions, batchRelativeMoves: true }

function unavailable(): LayoutCommandOutcome {
  return { kind: 'rejected', reason: new Error('The layout changed. Try moving the row again.') }
}

export function emitRemoveTab(type: TabType, id: string): number {
  return emitRemoveTabs(type, [id])
}

export async function removeArtifactTabConfirmed(tabType: ArtifactViewerTabType, id: string): Promise<LayoutCommandCommitted | undefined> {
  const bridge = getLayoutBridge()
  if (!bridge)
    return undefined
  const outcome = await bridge.submitConfirmed(create(LayoutCommandSchema, {
    kind: {
      case: 'closeTabs',
      value: create(CloseTabsCommandSchema, {
        tabs: [
          create(TabIdentSchema, { tabType, tabId: id }),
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

export function sidebarTabRef(row: LayoutTab) {
  const { tabType, tabId, parentRev, parentTabId, nativeRootAgentId } = row
  return { tab: { tabType, tabId }, parentRev, parentTabId, nativeRootAgentId }
}

export async function submitTabOrder(workspaceId: string, sourceId: string, anchorId: string, after: boolean): Promise<LayoutCommandOutcome> {
  const bridge = getLayoutBridge()
  const state = bridge?.speculativeState()
  const source = state?.tabs[sourceId]
  const anchor = state?.tabs[anchorId]
  if (!bridge || !state || !source || !anchor)
    return unavailable()
  const cmd = create(LayoutCommandSchema, { kind: {
    case: 'reorderTabs',
    value: create(ReorderTabsCommandSchema, {
      workspaceId,
      source: sidebarTabRef(source),
      anchor: sidebarTabRef(anchor),
      after,
      pinned: source.pinned,
    }),
  } })
  if (!projectLayoutCommand(state, cmd).accepted)
    return unavailable()
  return bridge.commit(cmd, relativeOptions)
}

export async function submitLocationOrder(move: MoveLocationCommand): Promise<LayoutCommandOutcome> {
  const bridge = getLayoutBridge()
  const state = bridge?.speculativeState()
  const cmd = create(LayoutCommandSchema, { kind: { case: 'moveLocation', value: move } })
  if (!state || !bridge || !projectLayoutCommand(state, cmd).accepted)
    return unavailable()
  return bridge.commit(cmd, relativeOptions)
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
  }))
}

export function emitMoveTabToTile(type: TabType, id: string, tileId: string): number {
  const bridge = getLayoutBridge()
  const state = bridge?.speculativeState()
  const cmd = makeMoveTabCommand(state, type, id, tileId)
  if (!bridge || !cmd || state?.tabs[id]?.workspaceId !== state?.nodes[tileId]?.workspaceId)
    return 0
  return bridge.enqueue(cmd)
}

export function submitMoveTabsAndClose(
  cmd: LayoutCommand,
  drafts?: DraftTabStore,
  committed?: (destination: string) => void,
) {
  const bridge = getLayoutBridge()
  const state = bridge?.speculativeState()
  const { kind } = cmd
  if (!bridge || !state || kind.case !== 'moveTabsAndClose' || kind.value.workspaceId !== bridge.workspaceId())
    return
  const { effects, accepted } = projectLayoutCommand(state, cmd)
  if (!accepted || !effects?.destinationTileId)
    return
  const destination = effects.destinationTileId
  const moves = new Map(effects.promotions.map(p => [p.fromTileId, p.toTileId]))
  for (const { tileId } of kind.value.leaves)
    moves.set(tileId, destination)
  const settle = (outcome: LayoutCommandOutcome) => {
    if (outcome.kind !== 'committed' || getLayoutBridge() !== bridge)
      return
    const actual = outcome.value.effects
    if (!actual?.destinationTileId)
      return
    for (const p of actual.promotions)
      drafts?.remapConfirmed(p.fromTileId, p.toTileId)
    committed?.(actual.destinationTileId)
  }
  const options = drafts?.bindPlacement(moves, settle) ?? { ...arrangementOptions, onSettled: settle }
  batch(() => void bridge.commit(cmd, options))
  return destination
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

export function emitMoveTabToWorkspace(
  type: TabType,
  id: string,
  tileId: string,
  onDetachedLinks?: (count: number) => void,
  opts: MoveOptions = {},
): number {
  const bridge = getLayoutBridge()
  const cmd = makeMoveTabCommand(bridge?.speculativeState(), type, id, tileId, opts)
  if (!bridge || !cmd)
    return 0
  if (!onDetachedLinks && !opts.cleanup)
    return bridge.enqueue(cmd)
  let sequence = 0
  void bridge.commit(cmd, { ...arrangementOptions, onAllocated: (seq) => {
    sequence = seq
  } }).then((result) => {
    if (result.kind === 'committed' && getLayoutBridge() === bridge)
      onDetachedLinks?.(result.value.detachedLinkCount)
  })
  return sequence
}

export async function commitMoveTab(tab: Pick<Tab, 'type' | 'id'>, tileId: string, opts: MoveOptions & Pick<LayoutCommitOptions, 'onAllocated' | 'onSettled' | 'reportRejection'> = {}): Promise<LayoutCommandOutcome> {
  const bridge = getLayoutBridge()
  const cmd = makeMoveTabCommand(bridge?.speculativeState(), tab.type, tab.id, tileId, opts)
  if (!bridge || !cmd)
    return unavailable()
  return bridge.commit(cmd, {
    ...arrangementOptions,
    reportRejection: opts.reportRejection ?? (opts.sourceWorkspaceId === opts.targetWorkspaceId),
    ...(opts.onAllocated && { onAllocated: opts.onAllocated }),
    ...(opts.onSettled && { onSettled: opts.onSettled }),
  })
}

export async function commitTabParent(tab: Tab, parentId: string, expected?: ExpectedTabParent): Promise<LayoutCommandOutcome> {
  const bridge = getLayoutBridge()
  const state = bridge?.speculativeState()
  const row = state?.tabs[tab.id]
  if (!bridge || !state || !row || row.tabType !== tab.type || row.workspaceId !== tab.workspaceId
    || !canSetTabParent(state, tab.id, parentId)) {
    return unavailable()
  }
  const expectedParent = expected ?? { workspaceId: row.workspaceId, parentTabId: tab.parentTabId ?? '', parentRev: row.parentRev }
  if (expectedParent.workspaceId !== row.workspaceId || expectedParent.parentRev !== row.parentRev || expectedParent.parentTabId !== row.parentTabId)
    return unavailable()
  const command = create(LayoutCommandSchema, { kind: {
    case: 'setTabParent',
    value: create(SetTabParentCommandSchema, {
      tab: { tabType: tab.type, tabId: tab.id },
      parentTabId: parentId,
      expectedParent,
    }),
  } })
  const result = await bridge.commit(command, { ...arrangementOptions, reportRejection: !expected })
  return getLayoutBridge() === bridge ? result : unavailable()
}

export async function setTabParent(tab: Tab, parentId: string): Promise<boolean> {
  return (await commitTabParent(tab, parentId)).kind === 'committed'
}
