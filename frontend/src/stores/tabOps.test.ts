/// <reference types="vitest/globals" />
import type { Tab } from './tab.types'
import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutBridge, LayoutCommandOutcome, LayoutState, LayoutTab } from '~/lib/layout'
import type { SyncCommandEnvelope } from '~/lib/sync/syncEngine'
import type { TestLayoutBridgeHandle } from '~/test-support/layoutBridge'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { SplitDirection, TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  LayoutCommandCommittedSchema,
  LayoutCommandRejectedSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
  MoveTabCommandSchema,
  NodeKind,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabAttentionMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { LayoutTabPlacementSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { applyLayoutCommand, cmpStr, emptyLayoutState, setLayoutBridge } from '~/lib/layout'
import { createSyncEngine } from '~/lib/sync/syncEngine'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, seedWorkspace, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { makeLayoutTab } from '~/test-support/layoutState'
import { tabKey } from './tab.helpers'
import { createTabMetadataStore } from './tabMetadata.store'
import {
  ackTabPriorAttention,
  emitMergeTabsIntoTile,
  emitMoveTabToTile,
  emitMoveTabToWorkspace,
  emitRemoveTab,
  emitRemoveTabs,
  emitReorderTabs,
  emitSetTabAttentionMode,
  emitSetTabPinned,
  emitSetTabPosition,
  emitSetTabPresentation,
  hasLiveTabRecord,
  partitionedInsertPosition,
  promoteTabToNormalWithAck,
  removeArtifactTabConfirmed,
  setTabParent,
  useConfirmedAttentionPromotionAck,
} from './tabOps'

function seedLeafChild(harness: TestLayoutBridgeHandle, leafId: string) {
  harness.mutateConfirmed(state => ({
    ...state,
    nodes: {
      ...state.nodes,
      [leafId]: {
        nodeId: leafId,
        workspaceId: harness.workspaceId,
        parentId: harness.rootTileId,
        kind: NodeKind.LEAF,
        direction: 0,
        ratios: [],
        gridRows: 0,
        gridCols: 0,
        rowRatios: [],
        colRatios: [],
        position: 'N',
      },
    },
  }))
}

/**
 * Installs a bridge that runs the real sync engine on one tile, with fake timers,
 * so that a test can queue several commands inside the 16 ms batch window.
 */
function installEngineBridge(tabs: readonly LayoutTab[]) {
  vi.useFakeTimers()
  const initial: LayoutState = {
    ...emptyLayoutState('u-engine'),
    workspaces: {
      'ws-1': { workspaceId: 'ws-1', rootNodeId: 'root-1', pins: [] },
    },
    nodes: {
      'root-1': {
        nodeId: 'root-1',
        workspaceId: 'ws-1',
        kind: NodeKind.LEAF,
        parentId: '',
        position: '',
        direction: SplitDirection.UNSPECIFIED,
        ratios: [],
        gridRows: 0,
        gridCols: 0,
        rowRatios: [],
        colRatios: [],
      },
    },
    tabs: Object.fromEntries(tabs.map(record => [record.tabId, record])),
  }
  const dispatched: SyncCommandEnvelope<LayoutCommand>[][] = []
  const engine = createSyncEngine<LayoutState | null, LayoutCommand>({
    lane: 'layout',
    initialState: initial,
    reducer: applyLayoutCommand,
    send: async (entries) => {
      dispatched.push([...entries])
      return entries.map(() => ({ kind: 'committed' as const, value: undefined }))
    },
  })
  const bridge: LayoutBridge = {
    workspaceId: () => 'ws-1',
    confirmedState: engine.confirmed,
    speculativeState: engine.speculative,
    enqueue: (cmd, opts) => engine.enqueue(cmd, opts),
    commit: async () => ({ kind: 'unknown', idempotencyKey: '' }),
    submitConfirmed: async () => ({ kind: 'unknown', idempotencyKey: '' }),
    flushThrough: seq => engine.flushThrough(seq),
    flushNow: opts => engine.flushNow(opts),
    latestSeqForTile: () => 0,
  }
  setLayoutBridge(bridge)
  const dispose = () => {
    setLayoutBridge(null)
    engine.dispose()
    vi.useRealTimers()
  }
  return { engine, dispatched, dispose }
}

function lastCommand(harness: TestLayoutBridgeHandle) {
  return harness.submittedCommands.at(-1)
}

function lastReorderPosition(harness: TestLayoutBridgeHandle): string {
  const cmd = lastCommand(harness)
  if (cmd?.kind.case === 'reorderTabs')
    return cmd.kind.value.placements[0]?.position ?? ''
  return ''
}

function tab(id: string, tileId: string, position: string, type = TabType.AGENT): Tab {
  return {
    type,
    id,
    workspaceId: 'ws-test',
    tileId,
    position,
  } as Tab
}

describe('tabOps', () => {
  describe('emitRemoveTab', () => {
    it('enqueues a CloseTabsCommand for a single tab and removes it speculatively', () => {
      withTestLayoutBridge((harness) => {
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'N',
        })
        const before = harness.submittedCommands.length

        const seq = emitRemoveTab(TabType.AGENT, 'a1')

        expect(seq).toBeGreaterThan(0)
        expect(harness.submittedCommands).toHaveLength(before + 1)
        const cmd = lastCommand(harness)
        expect(cmd?.kind.case).toBe('closeTabs')
        if (cmd?.kind.case === 'closeTabs')
          expect(cmd.kind.value.tabs.map(t => t.tabId)).toEqual(['a1'])
        expect(harness.speculativeState.tabs.a1).toBeUndefined()
      })
    })
  })

  describe('emitRemoveTabs', () => {
    it('closes every id in one CloseTabsCommand', () => {
      withTestLayoutBridge((harness) => {
        for (const id of ['a1', 'a2', 'a3']) {
          addTestTab({
            type: TabType.AGENT,
            id,
            tileId: harness.rootTileId,
            position: id,
          })
        }
        const before = harness.submittedCommands.length

        const seq = emitRemoveTabs(TabType.AGENT, ['a1', 'a2', 'a3'])

        expect(seq).toBeGreaterThan(0)
        expect(harness.submittedCommands).toHaveLength(before + 1)
        const cmd = lastCommand(harness)
        expect(cmd?.kind.case).toBe('closeTabs')
        if (cmd?.kind.case === 'closeTabs')
          expect(cmd.kind.value.tabs.map(t => t.tabId)).toEqual(['a1', 'a2', 'a3'])
        for (const id of ['a1', 'a2', 'a3'])
          expect(harness.speculativeState.tabs[id]).toBeUndefined()
      })
    })

    it('emits nothing for an empty list', () => {
      withTestLayoutBridge((harness) => {
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'N',
        })
        const before = harness.submittedCommands.length

        expect(emitRemoveTabs(TabType.AGENT, [])).toBe(0)
        expect(harness.submittedCommands).toHaveLength(before)
      })
    })
  })

  describe('removeArtifactTabConfirmed', () => {
    it('returns committed placements on success, undefined on NOT_FOUND, and throws on unknown or refusals', async () => {
      await withTestLayoutBridge(async (harness) => {
        const placement = create(LayoutTabPlacementSchema, {
          workspaceId: harness.workspaceId,
          workerId: 'w-1',
          tileId: harness.rootTileId,
        })
        harness.onCommit = () => ({
          kind: 'committed',
          value: create(LayoutCommandCommittedSchema, {
            rev: 7n,
            closedArtifactPlacements: { 'art-1': placement },
          }),
        })
        const committed = await removeArtifactTabConfirmed(TabType.ARTIFACT, 'art-1')
        expect(committed?.closedArtifactPlacements['art-1']?.tileId).toBe(harness.rootTileId)

        harness.onCommit = () => ({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.NOT_FOUND,
            message: 'already closed',
          }),
        })
        await expect(removeArtifactTabConfirmed(TabType.ARTIFACT, 'art-1')).resolves.toBeUndefined()

        harness.onCommit = () => ({ kind: 'unknown', idempotencyKey: 'k-1' })
        await expect(removeArtifactTabConfirmed(TabType.ARTIFACT, 'art-1')).rejects.toThrow('Failed to close the artifact viewer.')

        const refusal = new ConnectError('The test refused this viewer close.', Code.PermissionDenied)
        harness.onCommit = () => ({ kind: 'rejected', reason: refusal })
        await expect(removeArtifactTabConfirmed(TabType.ARTIFACT, 'art-1')).rejects.toBe(refusal)

        harness.onCommit = () => ({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
            message: 'forbidden workspace',
          }),
        })
        await expect(removeArtifactTabConfirmed(TabType.ARTIFACT, 'art-1')).rejects.toThrow('You do not have permission to edit this workspace.')
      })
    })
  })

  it('closes a group tab with its own type in removeArtifactTabConfirmed', async () => {
    await withTestLayoutBridge(async (harness) => {
      const placement = create(LayoutTabPlacementSchema, { workspaceId: harness.workspaceId, workerId: 'w-1', tileId: harness.rootTileId })
      harness.onCommit = () => ({
        kind: 'committed',
        value: create(LayoutCommandCommittedSchema, { rev: 7n, closedArtifactPlacements: { 'group-1': placement } }),
      })
      const committed = await removeArtifactTabConfirmed(TabType.ARTIFACT_GROUP, 'group-1')
      expect(committed?.closedArtifactPlacements['group-1']?.workerId).toBe('w-1')
      expect(harness.submittedCommands.at(-1)?.kind).toMatchObject({
        case: 'closeTabs',
        value: { tabs: [{ tabType: TabType.ARTIFACT_GROUP, tabId: 'group-1' }] },
      })
    })
  })

  describe('hasLiveTabRecord', () => {
    it('answers for a live tab, an unknown id, and a closed one', () => {
      withTestLayoutBridge((harness) => {
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'N',
        })

        expect(hasLiveTabRecord('a1')).toBe(true)
        expect(hasLiveTabRecord('never-opened')).toBe(false)

        emitRemoveTab(TabType.AGENT, 'a1')
        expect(hasLiveTabRecord('a1')).toBe(false)
      })
    })
  })

  describe('emitSetTabPosition', () => {
    it('emits a ReorderTabsCommand for the tab', () => {
      withTestLayoutBridge((harness) => {
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'M',
        })
        const before = harness.submittedCommands.length

        emitSetTabPosition(TabType.AGENT, 'a1', 'V')

        expect(harness.submittedCommands).toHaveLength(before + 1)
        expect(lastCommand(harness)?.kind.case).toBe('reorderTabs')
        expect(lastReorderPosition(harness)).toBe('V')
      })
    })
  })

  describe('emitSetTabPresentation', () => {
    it('emits SetTabPresentationCommand and updates speculative presentation synchronously', () => {
      withTestLayoutBridge((harness) => {
        addTestTab({
          type: TabType.FILE,
          id: 'f1',
          tileId: harness.rootTileId,
          position: 'M',
        })
        addTestTab({
          type: TabType.ARTIFACT,
          id: 'art1',
          tileId: harness.rootTileId,
          position: 'N',
        })

        expect(emitSetTabPresentation(TabType.FILE, 'f1', {})).toBe(0)
        expect(emitSetTabPresentation(TabType.FILE, 'f1', {
          displayMode: 'source',
          fileViewMode: 'unified-diff',
          fileDiffBase: 'head-vs-staged',
        })).toBeGreaterThan(0)
        expect(harness.speculativeState.tabs.f1).toMatchObject({
          displayMode: TabDisplayMode.SOURCE,
          fileViewMode: TabFileViewMode.UNIFIED_DIFF,
          fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
        })

        expect(emitSetTabPresentation(TabType.FILE, 'f1', { fileDiffBase: null })).toBeGreaterThan(0)
        expect(harness.submittedCommands.at(-1)?.kind.value).toMatchObject({ fileDiffBase: TabFileDiffBase.UNSPECIFIED })
        expect(harness.speculativeState.tabs.f1?.fileDiffBase).toBeUndefined()
        expect(harness.speculativeState.tabs.f1?.fileViewMode).toBe(TabFileViewMode.UNIFIED_DIFF)

        expect(emitSetTabPresentation(TabType.ARTIFACT, 'art1', {
          artifactViewMode: 'source',
        })).toBeGreaterThan(0)
        expect(harness.speculativeState.tabs.art1?.artifactViewMode).toBe(TabArtifactViewMode.SOURCE)
      })
    })

    it('preserves disjoint presentation field updates and coalesces same-field updates within the 16 ms SyncEngine window', async () => {
      const { engine, dispatched, dispose } = installEngineBridge([makeLayoutTab({ tabType: TabType.FILE, tabId: 'f1' })])
      try {
        emitSetTabPresentation(TabType.FILE, 'f1', { fileViewMode: 'unified-diff' })
        emitSetTabPresentation(TabType.FILE, 'f1', { fileDiffBase: 'head-vs-staged' })
        emitSetTabPresentation(TabType.FILE, 'f1', { displayMode: 'split' })
        emitSetTabPresentation(TabType.FILE, 'f1', { fileViewMode: 'split-diff' })

        expect(engine.speculative()?.tabs.f1).toMatchObject({
          fileViewMode: TabFileViewMode.SPLIT_DIFF,
          fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
          displayMode: TabDisplayMode.SPLIT,
        })
        expect(engine.pendingCount()).toBe(3)

        await vi.advanceTimersByTimeAsync(16)
        expect(dispatched).toHaveLength(1)
        expect(dispatched[0]).toHaveLength(3)
        const sentModes = dispatched[0]!.map(e => (e.cmd.kind.case === 'setTabPresentation'
          ? e.cmd.kind.value
          : null))
        expect(sentModes.some(v => v?.fileViewMode === TabFileViewMode.SPLIT_DIFF)).toBe(true)
        expect(sentModes.some(v => v?.fileDiffBase === TabFileDiffBase.HEAD_VS_STAGED)).toBe(true)
        expect(sentModes.some(v => v?.displayMode === TabDisplayMode.SPLIT)).toBe(true)
      }
      finally {
        dispose()
      }
    })
  })

  describe('emitSetTabAttentionMode', () => {
    it('emits SetTabAttentionModeCommand and updates speculative attentionMode synchronously', () => {
      withTestLayoutBridge((harness) => {
        addTestTab({
          type: TabType.AGENT,
          id: 'p1',
          tileId: harness.rootTileId,
          position: 'a',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'c1',
          tileId: harness.rootTileId,
          position: 'b',
          parentTabId: 'p1',
        })

        expect(emitSetTabAttentionMode(TabType.AGENT, 'p1', TabAttentionMode.MUTED)).toBeGreaterThan(0)
        expect(harness.speculativeState.tabs.p1?.attentionMode).toBe(TabAttentionMode.MUTED)
        expect(lastCommand(harness)?.kind.case).toBe('setTabAttentionMode')

        expect(emitSetTabAttentionMode(TabType.AGENT, 'c1', TabAttentionMode.DELEGATED)).toBeGreaterThan(0)
        expect(harness.speculativeState.tabs.c1?.attentionMode).toBe(TabAttentionMode.DELEGATED)
      })
    })

    it('coalesces rapid updates for the same tab under the tab-attention coalesce key while keeping distinct tabs separate', async () => {
      vi.useFakeTimers()
      const initial: LayoutState = {
        ...emptyLayoutState('u-attn'),
        workspaces: {
          'ws-test': { workspaceId: 'ws-test', rootNodeId: 'main-tile', pins: [] },
        },
        nodes: {
          'main-tile': {
            nodeId: 'main-tile',
            workspaceId: 'ws-test',
            kind: NodeKind.LEAF,
            parentId: '',
            position: '',
            direction: SplitDirection.UNSPECIFIED,
            ratios: [],
            gridRows: 0,
            gridCols: 0,
            rowRatios: [],
            colRatios: [],
          },
        },
        tabs: {
          p1: {
            tabType: TabType.AGENT,
            tabId: 'p1',
            workspaceId: 'ws-test',
            tileId: 'main-tile',
            workerId: 'w-1',
            position: 'a',
            pinned: false,
            parentTabId: '',
            parentRev: 0n,
            nativeRootAgentId: '',
            attentionMode: TabAttentionMode.NORMAL,
          },
          c1: {
            tabType: TabType.AGENT,
            tabId: 'c1',
            workspaceId: 'ws-test',
            tileId: 'main-tile',
            workerId: 'w-1',
            position: 'b',
            pinned: false,
            parentTabId: 'p1',
            parentRev: 0n,
            nativeRootAgentId: '',
            attentionMode: TabAttentionMode.NORMAL,
          },
        },
      }
      const dispatched: SyncCommandEnvelope<LayoutCommand>[][] = []
      const engine = createSyncEngine<LayoutState | null, LayoutCommand>({
        lane: 'layout',
        initialState: initial,
        reducer: applyLayoutCommand,
        send: async (entries) => {
          dispatched.push([...entries])
          return entries.map(() => ({ kind: 'committed' as const, value: undefined }))
        },
      })
      const bridge: LayoutBridge = {
        workspaceId: () => 'ws-test',
        confirmedState: engine.confirmed,
        speculativeState: engine.speculative,
        enqueue: (cmd, opts) => engine.enqueue(cmd, opts),
        commit: async () => ({ kind: 'unknown', idempotencyKey: '' }),
        submitConfirmed: async () => ({ kind: 'unknown', idempotencyKey: '' }),
        flushThrough: seq => engine.flushThrough(seq),
        flushNow: opts => engine.flushNow(opts),
        latestSeqForTile: () => 0,
      }
      setLayoutBridge(bridge)
      try {
        emitSetTabAttentionMode(TabType.AGENT, 'c1', TabAttentionMode.MUTED)
        emitSetTabAttentionMode(TabType.AGENT, 'p1', TabAttentionMode.MUTED)
        emitSetTabAttentionMode(TabType.AGENT, 'c1', TabAttentionMode.DELEGATED)

        expect(engine.speculative()?.tabs.p1?.attentionMode).toBe(TabAttentionMode.MUTED)
        expect(engine.speculative()?.tabs.c1?.attentionMode).toBe(TabAttentionMode.DELEGATED)
        expect(engine.pendingCount()).toBe(2)

        await vi.advanceTimersByTimeAsync(16)
        expect(dispatched).toHaveLength(1)
        expect(dispatched[0]).toHaveLength(2)
        const sent = dispatched[0]!.map(e => (e.cmd.kind.case === 'setTabAttentionMode'
          ? { tabId: e.cmd.kind.value.tab?.tabId, mode: e.cmd.kind.value.attentionMode }
          : null))
        expect(sent).toEqual([
          { tabId: 'p1', mode: TabAttentionMode.MUTED },
          { tabId: 'c1', mode: TabAttentionMode.DELEGATED },
        ])
      }
      finally {
        setLayoutBridge(null)
        engine.dispose()
        vi.useRealTimers()
      }
    })
  })

  describe('ackTabPriorAttention and promoteTabToNormalWithAck', () => {
    it('acks unacked AGENT and TERMINAL tabs, skips already-acked or FILE tabs, and always emits NORMAL on promote', () => {
      withTestLayoutBridge((harness) => {
        addTestTab({ type: TabType.AGENT, id: 'p1', tileId: harness.rootTileId, position: 'a', workerId: 'w1' })
        addTestTab({ type: TabType.AGENT, id: 'c1', tileId: harness.rootTileId, position: 'b', workerId: 'w1', parentTabId: 'p1', attentionMode: TabAttentionMode.DELEGATED })
        addTestTab({ type: TabType.TERMINAL, id: 't1', tileId: harness.rootTileId, position: 'c', workerId: 'w1', parentTabId: 'p1', attentionMode: TabAttentionMode.DELEGATED })

        const ack = vi.fn()
        const attentionAck = { ack, pendingAckSeq: () => 0 }

        // Already acked -> skips ack.
        ackTabPriorAttention({ type: TabType.AGENT, id: 'c1', workerId: 'w1', attentionSeq: 3n, ackSeq: 3n }, attentionAck)
        expect(ack).not.toHaveBeenCalled()

        // File tab -> skips ack.
        ackTabPriorAttention({ type: TabType.FILE, id: 'f1', workerId: 'w1', attentionSeq: 3n, ackSeq: 0n }, attentionAck)
        expect(ack).not.toHaveBeenCalled()

        // Unacked terminal tab -> acks with tabType 'terminal'.
        ackTabPriorAttention({ type: TabType.TERMINAL, id: 't1', workerId: 'w1', attentionSeq: 4n, ackSeq: 1n }, attentionAck)
        expect(ack).toHaveBeenCalledExactlyOnceWith({ workerId: 'w1', tabType: 'terminal', tabId: 't1' }, 4)
        ack.mockClear()

        // Unacked delegated agent with stale local attentionEvent -> acks prior seq, clears local event, and promotes to NORMAL.
        const metadata = createTabMetadataStore()
        metadata.patch('c1', { attentionEvent: { kind: 'activity', at: 100 } })
        promoteTabToNormalWithAck({ type: TabType.AGENT, id: 'c1', workerId: 'w1', attentionSeq: 5n, ackSeq: 2n }, attentionAck, metadata)
        expect(ack).toHaveBeenCalledExactlyOnceWith({ workerId: 'w1', tabType: 'agent', tabId: 'c1' }, 5)
        expect(metadata.get('c1')?.attentionEvent).toBeNull()
        expect(harness.speculativeState.tabs.c1?.attentionMode).toBe(TabAttentionMode.NORMAL)
        ack.mockClear()

        // Already-acked delegated terminal -> skips ack, but still emits SetTabAttentionModeCommand(NORMAL).
        promoteTabToNormalWithAck({ type: TabType.TERMINAL, id: 't1', workerId: 'w1', attentionSeq: 4n, ackSeq: 4n }, attentionAck)
        expect(ack).not.toHaveBeenCalled()
        expect(harness.speculativeState.tabs.t1?.attentionMode).toBe(TabAttentionMode.NORMAL)
        const cmd = lastCommand(harness)
        expect(cmd?.kind.case).toBe('setTabAttentionMode')
        if (cmd?.kind.case === 'setTabAttentionMode') {
          expect(cmd.kind.value.tab?.tabId).toBe('t1')
          expect(cmd.kind.value.attentionMode).toBe(TabAttentionMode.NORMAL)
        }
      })
    })

    it('acks live attentionSeq and clears local attentionEvent on confirmed DELEGATED/MUTED -> NORMAL transitions including remote sync', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          addTestTab({ type: TabType.AGENT, id: 'p1', tileId: harness.rootTileId, position: 'a', workerId: 'w1' })
          addTestTab({ type: TabType.AGENT, id: 'c-del', tileId: harness.rootTileId, position: 'b', workerId: 'w1', parentTabId: 'p1', attentionMode: TabAttentionMode.DELEGATED })
          addTestTab({ type: TabType.TERMINAL, id: 't-mut', tileId: harness.rootTileId, position: 'c', workerId: 'w1', attentionMode: TabAttentionMode.MUTED })

          const metadata = createTabMetadataStore()
          metadata.patch('c-del', { attentionSeq: 4n, ackSeq: 1n, attentionEvent: { kind: 'completed', at: 50 } })
          metadata.patch('t-mut', { attentionSeq: 6n, ackSeq: 0n, attentionEvent: { kind: 'activity', at: 60 } })
          const ack = vi.fn()

          useConfirmedAttentionPromotionAck({
            confirmedState: harness.bridge.confirmedState,
            metadata,
            attentionAck: { ack, pendingAckSeq: () => 0 },
          })

          // Initial bootstrap observation does not ack.
          expect(ack).not.toHaveBeenCalled()

          // Advance attentionSeq before remote confirmation lands -> live seq 9 is acked.
          metadata.patch('c-del', { attentionSeq: 9n })
          harness.mutateConfirmed(state => ({
            ...state,
            tabs: {
              ...state.tabs,
              'c-del': { ...state.tabs['c-del']!, parentTabId: '', attentionMode: TabAttentionMode.NORMAL },
              't-mut': { ...state.tabs['t-mut']!, attentionMode: TabAttentionMode.NORMAL },
            },
          }))

          expect(ack).toHaveBeenCalledTimes(2)
          expect(ack).toHaveBeenCalledWith({ workerId: 'w1', tabType: 'agent', tabId: 'c-del' }, 9)
          expect(ack).toHaveBeenCalledWith({ workerId: 'w1', tabType: 'terminal', tabId: 't-mut' }, 6)
          expect(metadata.get('c-del')?.attentionEvent).toBeNull()
          expect(metadata.get('t-mut')?.attentionEvent).toBeNull()

          // Non-promoting transitions, already-acked tabs, and account switches do not ack; FILE clears local event only.
          ack.mockClear()
          addTestTab({ type: TabType.FILE, id: 'f-mut', tileId: harness.rootTileId, position: 'd', workerId: 'w1', attentionMode: TabAttentionMode.MUTED })
          metadata.patch('f-mut', { attentionSeq: 3n, ackSeq: 0n, attentionEvent: { kind: 'activity', at: 70 } })
          harness.mutateConfirmed(state => ({
            ...state,
            tabs: {
              ...state.tabs,
              'c-del': { ...state.tabs['c-del']!, attentionMode: TabAttentionMode.MUTED },
              'f-mut': { ...state.tabs['f-mut']!, attentionMode: TabAttentionMode.NORMAL },
            },
          }))
          expect(ack).not.toHaveBeenCalled()
          expect(metadata.get('f-mut')?.attentionEvent).toBeNull()

          // Switching accounts (different userId) never triggers acks even if modes differ.
          harness.setConfirmedState({
            ...harness.confirmedState,
            userId: 'other-user' as typeof harness.confirmedState.userId,
            tabs: {
              ...harness.confirmedState.tabs,
              'c-del': { ...harness.confirmedState.tabs['c-del']!, attentionMode: TabAttentionMode.NORMAL },
            },
          })
          expect(ack).not.toHaveBeenCalled()
          dispose()
        })
      })
    })
  })

  describe('emitMoveTabToTile', () => {
    it('emits MoveTabCommand when the tile changes', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-2')
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'N',
        })
        const before = harness.submittedCommands.length

        emitMoveTabToTile(TabType.AGENT, 'a1', 'leaf-2')

        expect(harness.submittedCommands).toHaveLength(before + 1)
        const cmd = lastCommand(harness)
        expect(cmd?.kind.case).toBe('moveTab')
        if (cmd?.kind.case === 'moveTab') {
          expect(cmd.kind.value.tab?.tabId).toBe('a1')
          expect(cmd.kind.value.targetTileId).toBe('leaf-2')
        }
      })
    })

    it('is a no-op when the target tile is the current one', () => {
      withTestLayoutBridge((harness) => {
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'N',
        })
        const before = harness.submittedCommands.length

        expect(emitMoveTabToTile(TabType.AGENT, 'a1', harness.rootTileId)).toBe(0)
        expect(harness.submittedCommands).toHaveLength(before)
      })
    })
  })

  describe('emitMergeTabsIntoTile', () => {
    it('appends the tabs in order and leaves each rank to the Hub', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-src')
        seedLeafChild(harness, 'leaf-dst')
        addTestTab({ type: TabType.AGENT, id: 'a1', tileId: 'leaf-src', position: 'M' })
        addTestTab({ type: TabType.TERMINAL, id: 't1', tileId: 'leaf-src', position: 'V' })
        const before = harness.submittedCommands.length

        emitMergeTabsIntoTile([
          tab('a1', 'leaf-src', 'M'),
          tab('t1', 'leaf-src', 'V', TabType.TERMINAL),
        ], 'leaf-dst')

        expect(harness.submittedCommands.slice(before).map(cmd => cmd.kind.value)).toMatchObject([
          { tab: { tabId: 'a1' }, targetTileId: 'leaf-dst', position: '' },
          { tab: { tabId: 't1' }, targetTileId: 'leaf-dst', position: '' },
        ])
        const { a1, t1 } = harness.speculativeState.tabs
        expect([a1?.position, t1?.position]).toEqual(['n', 'o'])
      })
    })

    it('gives a merged tab its own rank when another client appends to the tile first', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-src')
        seedLeafChild(harness, 'leaf-dst')
        addTestTab({ type: TabType.AGENT, id: 'resident', tileId: 'leaf-dst', position: 'n' })
        addTestTab({ type: TabType.AGENT, id: 'merged', tileId: 'leaf-src', position: 'n' })
        addTestTab({ type: TabType.AGENT, id: 'remote', tileId: harness.rootTileId, position: 'n' })

        emitMergeTabsIntoTile([tab('merged', 'leaf-src', 'n')], 'leaf-dst')
        // The Hub commits the move of the other client before this merge.
        harness.applyRemoteCommand(create(LayoutCommandSchema, {
          kind: {
            case: 'moveTab',
            value: create(MoveTabCommandSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'remote' }),
              targetTileId: 'leaf-dst',
            }),
          },
        }))
        harness.ackPending()

        const { remote, merged } = harness.confirmedState.tabs
        expect([remote?.position, merged?.position]).toEqual(['o', 'p'])
      })
    })

    it('emits nothing for an empty source', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-dst')
        const before = harness.submittedCommands.length
        expect(emitMergeTabsIntoTile([], 'leaf-dst')).toBe(0)
        expect(harness.submittedCommands).toHaveLength(before)
      })
    })
  })

  describe('emitMoveTabToWorkspace', () => {
    it('emits MoveTabCommand with clearSeparatedParents=true', () => {
      withTestLayoutBridge((harness) => {
        const before = harness.submittedCommands.length

        emitMoveTabToWorkspace(TabType.AGENT, 'a1', 'tile-W2')

        expect(harness.submittedCommands).toHaveLength(before + 1)
        const cmd = lastCommand(harness)
        expect(cmd?.kind.case).toBe('moveTab')
        if (cmd?.kind.case === 'moveTab') {
          expect(cmd.kind.value.targetTileId).toBe('tile-W2')
          expect(cmd.kind.value.position).toBe('')
          expect(cmd.kind.value.clearSeparatedParents).toBe(true)
        }
      })
    })

    it('enqueues optimistically when onDetachedLinks is omitted, even for a DELEGATED child', () => {
      withTestLayoutBridge((harness) => {
        seedWorkspace(harness, 'ws-2', 'tile-W2')
        addTestTab({ type: TabType.AGENT, id: 'parent', tileId: harness.rootTileId, position: 'a' })
        addTestTab({
          type: TabType.AGENT,
          id: 'child',
          tileId: harness.rootTileId,
          position: 'b',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        })

        const seq = emitMoveTabToWorkspace(TabType.AGENT, 'child', 'tile-W2')

        expect(seq).toBeGreaterThan(0)
        expect(harness.speculativeState.tabs.child?.tileId).toBe('tile-W2')
        expect(harness.speculativeState.tabs.child?.parentTabId).toBe('')
        expect(harness.speculativeState.tabs.child?.attentionMode).toBe(TabAttentionMode.NORMAL)
        expect(harness.confirmedState.tabs.child?.attentionMode).toBe(TabAttentionMode.DELEGATED)
      })
    })

    it('announces detached links on commit and rolls back without announcing on rejection', async () => {
      await withTestLayoutBridge(async (harness) => {
        seedWorkspace(harness, 'ws-2', 'tile-W2')
        addTestTab({ type: TabType.AGENT, id: 'parent', tileId: harness.rootTileId, position: 'a' })
        addTestTab({
          type: TabType.AGENT,
          id: 'child',
          tileId: harness.rootTileId,
          position: 'b',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        })
        const reply = deferred<LayoutCommandOutcome>()
        harness.onCommit = vi.fn(async () => reply.promise)
        const onDetachedLinks = vi.fn()

        emitMoveTabToWorkspace(TabType.AGENT, 'child', 'tile-W2', onDetachedLinks)
        expect(harness.speculativeState.tabs.child?.tileId).toBe('tile-W2')

        reply.resolve({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
          }),
        })
        await settle()

        expect(onDetachedLinks).not.toHaveBeenCalled()
        expect(harness.speculativeState.tabs.child?.tileId).toBe(harness.rootTileId)
        expect(harness.speculativeState.tabs.child?.parentTabId).toBe('parent')
        expect(harness.speculativeState.tabs.child?.attentionMode).toBe(TabAttentionMode.DELEGATED)
      })
    })

    it('skips onDetachedLinks when the layout bridge swaps before a move commits', async () => {
      await withTestLayoutBridge(async (harness) => {
        seedWorkspace(harness, 'ws-2', 'tile-W2')
        addTestTab({ type: TabType.AGENT, id: 'parent', tileId: harness.rootTileId, position: 'a' })
        addTestTab({
          type: TabType.AGENT,
          id: 'child',
          tileId: harness.rootTileId,
          position: 'b',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        })
        const reply = deferred<LayoutCommandOutcome>()
        harness.onCommit = vi.fn(async () => reply.promise)
        const onDetachedLinks = vi.fn()

        emitMoveTabToWorkspace(TabType.AGENT, 'child', 'tile-W2', onDetachedLinks)

        setLayoutBridge({ ...harness.bridge })
        try {
          reply.resolve({
            kind: 'committed',
            value: create(LayoutCommandCommittedSchema, { rev: 1n }),
          })
          await settle()
        }
        finally {
          setLayoutBridge(harness.bridge)
        }

        expect(onDetachedLinks).not.toHaveBeenCalled()
      })
    })
  })

  describe('emitReorderTabs', () => {
    it('emits ReorderTabsCommand for the moved tab only', () => {
      withTestLayoutBridge((harness) => {
        for (const [id, pos] of [
          ['a1', 'b'],
          ['a2', 'd'],
          ['a3', 'f'],
        ] as const) {
          addTestTab({
            type: TabType.AGENT,
            id,
            tileId: harness.rootTileId,
            position: pos,
          })
        }
        const tabs = [
          tab('a1', harness.rootTileId, 'b'),
          tab('a2', harness.rootTileId, 'd'),
          tab('a3', harness.rootTileId, 'f'),
        ]
        const before = harness.submittedCommands.length

        const seq = emitReorderTabs(
          tabs,
          tabKey({ type: TabType.AGENT, id: 'a1' }),
          tabKey({ type: TabType.AGENT, id: 'a3' }),
        )

        expect(seq).toBeGreaterThan(0)
        expect(harness.submittedCommands).toHaveLength(before + 1)
        expect(lastCommand(harness)?.kind.case).toBe('reorderTabs')
        const moved = lastReorderPosition(harness)
        expect(moved > 'f', `expected a position after 'f', got ${moved}`).toBe(true)
      })
    })

    it('lands a backward drag BEFORE the target', () => {
      withTestLayoutBridge((harness) => {
        for (const [id, pos] of [
          ['a1', 'b'],
          ['a2', 'd'],
          ['a3', 'f'],
        ] as const) {
          addTestTab({
            type: TabType.AGENT,
            id,
            tileId: harness.rootTileId,
            position: pos,
          })
        }
        const tabs = [
          tab('a1', harness.rootTileId, 'b'),
          tab('a2', harness.rootTileId, 'd'),
          tab('a3', harness.rootTileId, 'f'),
        ]

        const seq = emitReorderTabs(
          tabs,
          tabKey({ type: TabType.AGENT, id: 'a3' }),
          tabKey({ type: TabType.AGENT, id: 'a1' }),
        )

        expect(seq).toBeGreaterThan(0)
        const moved = lastReorderPosition(harness)
        expect(moved < 'b', `expected a position before 'b', got ${moved}`).toBe(true)
      })
    })

    it('still moves when dropped on the immediate right neighbour', () => {
      withTestLayoutBridge((harness) => {
        for (const [id, pos] of [
          ['a1', 'b'],
          ['a2', 'd'],
        ] as const) {
          addTestTab({
            type: TabType.AGENT,
            id,
            tileId: harness.rootTileId,
            position: pos,
          })
        }
        const tabs = [
          tab('a1', harness.rootTileId, 'b'),
          tab('a2', harness.rootTileId, 'd'),
        ]
        const seq = emitReorderTabs(
          tabs,
          tabKey({ type: TabType.AGENT, id: 'a1' }),
          tabKey({ type: TabType.AGENT, id: 'a2' }),
        )
        expect(seq).toBeGreaterThan(0)
        const moved = lastReorderPosition(harness)
        expect(moved > 'd', `expected a position after 'd', got ${moved}`).toBe(true)
      })
    })

    it('is a no-op when the tab is dropped on itself', () => {
      withTestLayoutBridge((harness) => {
        const tabs = [
          tab('a1', harness.rootTileId, 'A'),
          tab('a2', harness.rootTileId, 'B'),
        ]
        const before = harness.submittedCommands.length
        const key = tabKey({ type: TabType.AGENT, id: 'a1' })
        expect(emitReorderTabs(tabs, key, key)).toBe(0)
        expect(harness.submittedCommands).toHaveLength(before)
      })
    })

    it('is a no-op when either key names no tab in the tile', () => {
      withTestLayoutBridge((harness) => {
        const tabs = [
          tab('a1', harness.rootTileId, 'A'),
        ]
        const before = harness.submittedCommands.length
        expect(emitReorderTabs(tabs, tabKey({ type: TabType.AGENT, id: 'a1' }), 'ghost')).toBe(0)
        expect(harness.submittedCommands).toHaveLength(before)
      })
    })
  })
})

describe('setTabParent', () => {
  it('waits for acknowledgment and rolls back speculative parent on rejection', async () => {
    await withTestLayoutBridge(async (harness) => {
      for (const tabId of ['child', 'parent']) {
        addTestTab({
          type: TabType.AGENT,
          id: tabId,
          tileId: harness.rootTileId,
          position: tabId,
        })
      }
      const reply = deferred<LayoutCommandOutcome>()
      harness.onCommit = vi.fn(async () => reply.promise)

      const tabRef = { type: TabType.AGENT, id: 'child' } as Tab
      const attempted = setTabParent(tabRef, 'parent')
      expect(harness.speculativeState.tabs.child?.parentTabId).toBe('parent')
      const reported = vi.fn()
      const repeated = setTabParent(tabRef, 'parent').then(reported)
      await Promise.resolve()
      expect(reported).not.toHaveBeenCalled()

      reply.resolve({
        kind: 'rejected',
        reason: create(LayoutCommandRejectedSchema, {
          reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
        }),
      })
      await expect(attempted).resolves.toBe(false)
      await repeated
      expect(reported).toHaveBeenCalledExactlyOnceWith(false)
      expect(harness.speculativeState.tabs.child?.parentTabId).toBe('')
    })
  })

  it('commits a DELEGATED detach optimistically, keeping confirmedState DELEGATED until Hub confirms and rolling back on rejection', async () => {
    await withTestLayoutBridge(async (harness) => {
      addTestTab({ type: TabType.AGENT, id: 'parent', tileId: harness.rootTileId, position: 'a' })
      addTestTab({
        type: TabType.AGENT,
        id: 'child',
        tileId: harness.rootTileId,
        position: 'b',
        parentTabId: 'parent',
        attentionMode: TabAttentionMode.DELEGATED,
      })
      const reply = deferred<LayoutCommandOutcome>()
      harness.onCommit = vi.fn(async () => reply.promise)

      const tabRef = {
        type: TabType.AGENT,
        id: 'child',
        parentTabId: 'parent',
        attentionMode: TabAttentionMode.DELEGATED,
      } as Tab
      const detaching = setTabParent(tabRef, '')

      // Speculative state reflects the detach optimistically while confirmedState stays DELEGATED.
      expect(harness.speculativeState.tabs.child?.parentTabId).toBe('')
      expect(harness.speculativeState.tabs.child?.attentionMode).toBe(TabAttentionMode.NORMAL)
      expect(harness.confirmedState.tabs.child?.attentionMode).toBe(TabAttentionMode.DELEGATED)

      reply.resolve({
        kind: 'rejected',
        reason: create(LayoutCommandRejectedSchema, {
          reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
        }),
      })
      await expect(detaching).resolves.toBe(false)
      expect(harness.speculativeState.tabs.child?.attentionMode).toBe(TabAttentionMode.DELEGATED)
      expect(harness.confirmedState.tabs.child?.attentionMode).toBe(TabAttentionMode.DELEGATED)
    })
  })

  it('commits a DELEGATED detach and resolves true once Hub confirms', async () => {
    await withTestLayoutBridge(async (harness) => {
      addTestTab({ type: TabType.AGENT, id: 'parent', tileId: harness.rootTileId, position: 'a' })
      addTestTab({
        type: TabType.AGENT,
        id: 'child',
        tileId: harness.rootTileId,
        position: 'b',
        parentTabId: 'parent',
        attentionMode: TabAttentionMode.DELEGATED,
      })
      const reply = deferred<LayoutCommandOutcome>()
      harness.onCommit = vi.fn(async () => reply.promise)

      const tabRef = {
        type: TabType.AGENT,
        id: 'child',
        parentTabId: 'parent',
        attentionMode: TabAttentionMode.DELEGATED,
      } as Tab
      const detaching = setTabParent(tabRef, '')

      expect(harness.confirmedState.tabs.child?.attentionMode).toBe(TabAttentionMode.DELEGATED)

      reply.resolve({
        kind: 'committed',
        value: create(LayoutCommandCommittedSchema, { rev: 1n }),
      })
      await expect(detaching).resolves.toBe(true)
      expect(harness.confirmedState.tabs.child?.parentTabId).toBe('')
      expect(harness.confirmedState.tabs.child?.attentionMode).toBe(TabAttentionMode.NORMAL)
    })
  })

  it('resolves false when the layout bridge is replaced before a DELEGATED detach commits', async () => {
    await withTestLayoutBridge(async (harness) => {
      addTestTab({ type: TabType.AGENT, id: 'parent', tileId: harness.rootTileId, position: 'a' })
      addTestTab({
        type: TabType.AGENT,
        id: 'child',
        tileId: harness.rootTileId,
        position: 'b',
        parentTabId: 'parent',
        attentionMode: TabAttentionMode.DELEGATED,
      })
      const reply = deferred<LayoutCommandOutcome>()
      harness.onCommit = vi.fn(async () => reply.promise)

      const tabRef = {
        type: TabType.AGENT,
        id: 'child',
        parentTabId: 'parent',
        attentionMode: TabAttentionMode.DELEGATED,
      } as Tab
      const detaching = setTabParent(tabRef, '')

      setLayoutBridge({ ...harness.bridge })
      try {
        reply.resolve({
          kind: 'committed',
          value: create(LayoutCommandCommittedSchema, { rev: 1n }),
        })
        await expect(detaching).resolves.toBe(false)
      }
      finally {
        setLayoutBridge(harness.bridge)
      }
    })
  })
})

describe('removeArtifactTabConfirmed', () => {
  it('throws on unknown transport failures instead of silently returning undefined', async () => {
    await withTestLayoutBridge(async (harness) => {
      addTestTab({
        type: TabType.ARTIFACT,
        id: 'art-1',
        tileId: harness.rootTileId,
        position: 'a',
      })
      harness.onCommit = vi.fn(async () => ({
        kind: 'unknown' as const,
        idempotencyKey: 'k1',
        reason: new ConnectError('hub unreachable', Code.Unavailable),
      }))

      await expect(removeArtifactTabConfirmed(TabType.ARTIFACT, 'art-1')).rejects.toThrow('hub unreachable')
    })
  })
})

describe('tab pinning operations', () => {
  const makeTab = (id: string, position: string, pinned: boolean, tileId = 'main-tile'): Tab => ({
    type: TabType.AGENT,
    id,
    workspaceId: 'ws-test',
    tileId,
    position,
    pinned,
  })

  it('enqueues a SetTabPinnedCommand', () => {
    withTestLayoutBridge((harness) => {
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: 'a',
      })
      const seq = emitSetTabPinned(TabType.AGENT, 'a1', true)
      expect(seq).toBeGreaterThan(0)
      expect(harness.speculativeState.tabs.a1?.pinned).toBe(true)
      const cmd = harness.submittedCommands.at(-1)
      expect(cmd?.kind.case).toBe('setTabPinned')
      if (cmd?.kind.case === 'setTabPinned') {
        expect(cmd.kind.value.tab?.tabId).toBe('a1')
        expect(cmd.kind.value.pinned).toBe(true)
      }
    })
  })

  // A pin and an unpin each move the tab, from the state before them. So the engine
  // must send every queued gesture, in order, also on a slow Hub.
  describe('gestures that queue before the Hub answers', () => {
    const pinnedTab = makeLayoutTab({ tabId: 'p', position: 'n', pinned: true })
    const strip = (engine: ReturnType<typeof installEngineBridge>['engine']): Tab[] =>
      Object.values(engine.speculative()!.tabs)
        .toSorted((a, b) => Number(b.pinned) - Number(a.pinned) || cmpStr(a.position, b.position))
        .map(record => makeTab(record.tabId, record.position, record.pinned, record.tileId))
    const drag = (engine: ReturnType<typeof installEngineBridge>['engine'], from: string, to: string) =>
      emitReorderTabs(strip(engine), tabKey({ type: TabType.AGENT, id: from }), tabKey({ type: TabType.AGENT, id: to }))
    const sentKinds = (dispatched: SyncCommandEnvelope<LayoutCommand>[][]) => dispatched.flat().map(entry => entry.cmd.kind.case)

    it('puts a tab first among the unpinned tabs after pin, drag, and unpin', async () => {
      const { engine, dispatched, dispose } = installEngineBridge([
        pinnedTab,
        makeLayoutTab({ tabId: 'a', position: 'c' }),
        makeLayoutTab({ tabId: 't', position: 'g' }),
      ])
      try {
        emitSetTabPinned(TabType.AGENT, 't', true)
        drag(engine, 't', 'p')
        expect(strip(engine).map(tab => tab.id)).toEqual(['t', 'p', 'a'])
        emitSetTabPinned(TabType.AGENT, 't', false)

        expect(strip(engine).map(tab => tab.id)).toEqual(['p', 't', 'a'])
        await vi.advanceTimersByTimeAsync(16)
        expect(sentKinds(dispatched)).toEqual(['setTabPinned', 'reorderTabs', 'setTabPinned'])
      }
      finally {
        dispose()
      }
    })

    it('keeps the order of two drags of one tab around a pin', async () => {
      const { engine, dispatched, dispose } = installEngineBridge([
        pinnedTab,
        makeLayoutTab({ tabId: 'q', position: 'nn', pinned: true }),
        makeLayoutTab({ tabId: 't', position: 'g' }),
      ])
      try {
        drag(engine, 'p', 'q')
        emitSetTabPinned(TabType.AGENT, 't', true)
        drag(engine, 'p', 't')
        const shown = strip(engine).map(tab => tab.id)
        expect(shown).toEqual(['q', 't', 'p'])
        await vi.advanceTimersByTimeAsync(16)
        expect(sentKinds(dispatched)).toEqual(['reorderTabs', 'setTabPinned', 'reorderTabs'])
        expect(strip(engine).map(tab => tab.id)).toEqual(shown)
      }
      finally {
        dispose()
      }
    })
  })

  it('partitions intra-tile drags (leftward and rightward) and clamps cross-partition drops', () => {
    // Use inverted cross-partition positions (pinned 'm','p','z' > unpinned 'b','d')
    // so unpartitioned positionAtInsertIdx produces ranks outside the target partition.
    const p1 = makeTab('p1', 'm', true)
    const p2 = makeTab('p2', 'p', true)
    const p3 = makeTab('p3', 'z', true)
    const u1 = makeTab('u1', 'b', false)
    const u2 = makeTab('u2', 'd', false)
    const tileTabs = [p1, p2, p3, u1, u2]

    // Rightward intra-tile drag inside pinned partition: p1 -> p2 lands between p2 ('p') and p3 ('z').
    const p1ToP2 = partitionedInsertPosition(tileTabs, p1, tabKey(p2))
    expect(p1ToP2 > 'p' && p1ToP2 < 'z').toBe(true)

    // Rightward intra-tile drag to end of pinned partition: p1 -> p3 lands after p3 ('z').
    const p1ToP3 = partitionedInsertPosition(tileTabs, p1, tabKey(p3))
    expect(p1ToP3 > 'z').toBe(true)

    // Leftward intra-tile drag inside pinned partition: p3 -> p1 lands before p1 ('m') and ignores unpinned 'b'/'d'.
    const p3ToP1 = partitionedInsertPosition(tileTabs, p3, tabKey(p1))
    expect(p3ToP1 > 'd' && p3ToP1 < 'm').toBe(true)

    // Cross-partition drag: pinned p1 dragged onto unpinned u2 clamps to end of pinned partition (after p3 'z').
    const p1ToU2 = partitionedInsertPosition(tileTabs, p1, tabKey(u2))
    expect(p1ToU2 > 'z').toBe(true)

    // Cross-partition drag: unpinned u2 dragged onto pinned p1 or p2 clamps to start of unpinned partition (before u1 'b').
    const u2ToP1 = partitionedInsertPosition(tileTabs, u2, tabKey(p1))
    expect(u2ToP1 < 'b').toBe(true)
    const u2ToP2 = partitionedInsertPosition(tileTabs, u2, tabKey(p2))
    expect(u2ToP2 < 'b').toBe(true)

    // Cross-tile drop of external unpinned tab onto u2 inserts before u2 (between u1 'b' and u2 'd').
    const extUnpinned = makeTab('ext', 'z', false, 'other-tile')
    const extToU2 = partitionedInsertPosition(tileTabs, extUnpinned, tabKey(u2))
    expect(extToU2 > 'b' && extToU2 < 'd').toBe(true)

    // Omitted or unknown nearTabKey appends at the dragged tab's partition tail; empty targetTabs starts at lexoFirst.
    const extPinned = makeTab('ext-p', 'a', true, 'other-tile')
    expect(partitionedInsertPosition(tileTabs, extPinned) > 'z').toBe(true)
    expect(partitionedInsertPosition(tileTabs, extUnpinned, 'missing:key') > 'd').toBe(true)
    expect(partitionedInsertPosition([], extPinned)).toBe('n')

    // emitReorderTabs applies partitionedInsertPosition to speculative state for
    // both cross-partition directions and both intra-tile drag directions.
    const runReorder = (from: Tab, to: Tab): string => {
      let result = ''
      withTestLayoutBridge((harness) => {
        for (const t of tileTabs) {
          addTestTab({
            type: t.type,
            id: t.id,
            tileId: harness.rootTileId,
            position: t.position ?? '',
            pinned: Boolean(t.pinned),
          })
        }
        emitReorderTabs(tileTabs, tabKey(from), tabKey(to))
        result = harness.speculativeState.tabs[from.id]?.position ?? ''
      })
      return result
    }

    expect(runReorder(u2, p1) < 'b').toBe(true)
    expect(runReorder(u2, p2) < 'b').toBe(true)
    expect(runReorder(p1, u2) > 'z').toBe(true)
    const reorderRight = runReorder(p1, p2)
    expect(reorderRight > 'p' && reorderRight < 'z').toBe(true)
    const reorderLeft = runReorder(p3, p1)
    expect(reorderLeft > 'd' && reorderLeft < 'm').toBe(true)
  })

  it('merges pinned and unpinned tabs onto separate tails in emitMergeTabsIntoTile', () => {
    withTestLayoutBridge((harness) => {
      seedLeafChild(harness, 'dest')
      addTestTab({ type: TabType.AGENT, id: 'src-p', tileId: harness.rootTileId, position: 'a', pinned: true })
      addTestTab({ type: TabType.AGENT, id: 'src-u', tileId: harness.rootTileId, position: 'b', pinned: false })
      addTestTab({ type: TabType.AGENT, id: 'dst-p', tileId: 'dest', position: 'd', pinned: true })
      addTestTab({ type: TabType.AGENT, id: 'dst-u', tileId: 'dest', position: 'b', pinned: false })

      const sourceTabs = [
        makeTab('src-p', 'a', true, harness.rootTileId),
        makeTab('src-u', 'b', false, harness.rootTileId),
      ]

      emitMergeTabsIntoTile(sourceTabs, 'dest')
      expect(harness.speculativeState.tabs['src-p']?.position).toBe('e')
      expect(harness.speculativeState.tabs['src-u']?.position).toBe('c')
    })
  })
})
