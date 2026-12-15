/// <reference types="vitest/globals" />
import type { Tab } from './tab.types'
import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutBridge, LayoutCommandOutcome, LayoutState } from '~/lib/layout'
import type { SyncCommandEnvelope } from '~/lib/sync/syncEngine'
import type { TestLayoutBridgeHandle } from '~/test-support/layoutBridge'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { describe, expect, it, vi } from 'vitest'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  LayoutCommandCommittedSchema,
  LayoutCommandRejectedSchema,
  LayoutCommandRejectionReason,
  NodeKind,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabDisplayMode, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { LayoutTabPlacementSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { applyLayoutCommand, emptyLayoutState, setLayoutBridge } from '~/lib/layout'
import { createSyncEngine } from '~/lib/sync/syncEngine'
import { deferred } from '~/test-support/async'
import { addTestTab, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { tabKey } from './tab.helpers'
import {
  emitMergeTabsIntoTile,
  emitMoveTabToTile,
  emitMoveTabToWorkspace,
  emitReassignTabsToTile,
  emitRemoveTab,
  emitRemoveTabs,
  emitReorderTabs,
  emitSetTabPosition,
  emitSetTabPresentation,
  hasLiveTabRecord,
  positionAfterKey,
  positionAtEnd,
  removeArtifactTabConfirmed,
  setTabParent,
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
        expect(harness.submittedCommands.length).toBe(before + 1)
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
        expect(harness.submittedCommands.length).toBe(before + 1)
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
        expect(harness.submittedCommands.length).toBe(before)
      })
    })
  })

  describe('removeArtifactTabConfirmed', () => {
    it('returns committed placements on success, undefined on NOT_FOUND or unknown, and throws on refusals', async () => {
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
        const committed = await removeArtifactTabConfirmed('art-1')
        expect(committed?.closedArtifactPlacements['art-1']?.tileId).toBe(harness.rootTileId)

        harness.onCommit = () => ({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.NOT_FOUND,
            message: 'already closed',
          }),
        })
        await expect(removeArtifactTabConfirmed('art-1')).resolves.toBeUndefined()

        harness.onCommit = () => ({ kind: 'unknown', idempotencyKey: 'k-1' })
        await expect(removeArtifactTabConfirmed('art-1')).resolves.toBeUndefined()

        const refusal = new ConnectError('The test refused this viewer close.', Code.PermissionDenied)
        harness.onCommit = () => ({ kind: 'rejected', reason: refusal })
        await expect(removeArtifactTabConfirmed('art-1')).rejects.toBe(refusal)

        harness.onCommit = () => ({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
            message: 'forbidden workspace',
          }),
        })
        await expect(removeArtifactTabConfirmed('art-1')).rejects.toThrow('forbidden workspace')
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

        expect(harness.submittedCommands.length).toBe(before + 1)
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
          fileDiffBase: 'head-vs-staged',
        })

        expect(emitSetTabPresentation(TabType.ARTIFACT, 'art1', {
          artifactViewMode: 'source',
        })).toBeGreaterThan(0)
        expect(harness.speculativeState.tabs.art1?.artifactViewMode).toBe(TabArtifactViewMode.SOURCE)
      })
    })

    it('preserves disjoint presentation field updates and coalesces same-field updates within the 16 ms SyncEngine window', async () => {
      vi.useFakeTimers()
      const initial: LayoutState = {
        ...emptyLayoutState('u-pres'),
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
          f1: {
            tabType: TabType.FILE,
            tabId: 'f1',
            workspaceId: 'ws-test',
            tileId: 'main-tile',
            workerId: 'w-1',
            position: 'n',
            parentTabId: '',
            parentRev: 0n,
            nativeRootAgentId: '',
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
        emitSetTabPresentation(TabType.FILE, 'f1', { fileViewMode: 'unified-diff' })
        emitSetTabPresentation(TabType.FILE, 'f1', { fileDiffBase: 'head-vs-staged' })
        emitSetTabPresentation(TabType.FILE, 'f1', { displayMode: 'split' })
        emitSetTabPresentation(TabType.FILE, 'f1', { fileViewMode: 'split-diff' })

        expect(engine.speculative()?.tabs.f1).toMatchObject({
          fileViewMode: TabFileViewMode.SPLIT_DIFF,
          fileDiffBase: 'head-vs-staged',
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
        expect(sentModes.some(v => v?.fileDiffBase === 'head-vs-staged')).toBe(true)
        expect(sentModes.some(v => v?.displayMode === TabDisplayMode.SPLIT)).toBe(true)
      }
      finally {
        setLayoutBridge(null)
        engine.dispose()
        vi.useRealTimers()
      }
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

        expect(harness.submittedCommands.length).toBe(before + 1)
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
        expect(harness.submittedCommands.length).toBe(before)
      })
    })
  })

  describe('emitReassignTabsToTile', () => {
    it('emits MoveTabCommand for each moved tab', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-x')
        seedLeafChild(harness, 'leaf-y')
        seedLeafChild(harness, 'leaf-z')
        const tabs = [
          tab('a1', 'leaf-x', 'M'),
          tab('a2', 'leaf-y', 'M'),
          tab('t1', 'leaf-x', 'V', TabType.TERMINAL),
        ]
        const before = harness.submittedCommands.length

        emitReassignTabsToTile(tabs, ['leaf-x', 'leaf-y'], 'leaf-z')

        expect(harness.submittedCommands.length - before).toBe(3)
        expect(harness.submittedCommands.slice(before).map(c => c.kind.case)).toEqual([
          'moveTab',
          'moveTab',
          'moveTab',
        ])
      })
    })

    it('skips tabs that are not on one of the old tiles', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-x')
        seedLeafChild(harness, 'leaf-z')
        const tabs = [
          tab('a1', 'leaf-x', 'M'),
          tab('elsewhere', 'other-tile', 'M'),
        ]
        const before = harness.submittedCommands.length
        emitReassignTabsToTile(tabs, ['leaf-x'], 'leaf-z')
        expect(harness.submittedCommands.length - before).toBe(1)
      })
    })

    it('emits nothing when no tab matches', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-z')
        const before = harness.submittedCommands.length
        expect(emitReassignTabsToTile([
          tab('a1', 'other', 'M'),
        ], ['leaf-x'], 'leaf-z')).toBe(0)
        expect(harness.submittedCommands.length).toBe(before)
      })
    })
  })

  describe('emitMergeTabsIntoTile', () => {
    it('emits MoveTabCommand with monotonically ordered positions for each moved tab', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-src')
        seedLeafChild(harness, 'leaf-dst')
        const sourceTabs = [
          tab('a1', 'leaf-src', 'M'),
          tab('t1', 'leaf-src', 'V', TabType.TERMINAL),
        ]
        const before = harness.submittedCommands.length

        emitMergeTabsIntoTile(sourceTabs, [], 'leaf-dst')

        const emitted = harness.submittedCommands.slice(before)
        expect(emitted).toHaveLength(2)
        expect(emitted.every(c => c.kind.case === 'moveTab')).toBe(true)
        const positions = emitted.map(c => c.kind.case === 'moveTab'
          ? c.kind.value.position
          : '')
        expect(positions[0]! < positions[1]!).toBe(true)
      })
    })

    it('emits nothing for an empty source', () => {
      withTestLayoutBridge((harness) => {
        seedLeafChild(harness, 'leaf-dst')
        const before = harness.submittedCommands.length
        expect(emitMergeTabsIntoTile([], [], 'leaf-dst')).toBe(0)
        expect(harness.submittedCommands.length).toBe(before)
      })
    })
  })

  describe('emitMoveTabToWorkspace', () => {
    it('emits MoveTabCommand with clearSeparatedParents=true', () => {
      withTestLayoutBridge((harness) => {
        const before = harness.submittedCommands.length

        emitMoveTabToWorkspace(TabType.AGENT, 'a1', 'tile-W2', 'M')

        expect(harness.submittedCommands.length).toBe(before + 1)
        const cmd = lastCommand(harness)
        expect(cmd?.kind.case).toBe('moveTab')
        if (cmd?.kind.case === 'moveTab') {
          expect(cmd.kind.value.targetTileId).toBe('tile-W2')
          expect(cmd.kind.value.position).toBe('M')
          expect(cmd.kind.value.clearSeparatedParents).toBe(true)
        }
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
        expect(harness.submittedCommands.length).toBe(before + 1)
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
        expect(harness.submittedCommands.length).toBe(before)
      })
    })

    it('is a no-op when either key names no tab in the tile', () => {
      withTestLayoutBridge((harness) => {
        const tabs = [
          tab('a1', harness.rootTileId, 'A'),
        ]
        const before = harness.submittedCommands.length
        expect(emitReorderTabs(tabs, tabKey({ type: TabType.AGENT, id: 'a1' }), 'ghost')).toBe(0)
        expect(harness.submittedCommands.length).toBe(before)
      })
    })
  })

  describe('position helpers', () => {
    it('returns a position that sorts after every existing tab from positionAtEnd', () => {
      const tabs = [
        tab('a1', 't', 'A'),
        tab('a2', 't', 'B'),
      ]
      const pos = positionAtEnd(tabs)
      expect(pos > 'B').toBe(true)
    })

    it('handles an empty tile in positionAtEnd', () => {
      expect(positionAtEnd([])).toBeTruthy()
    })

    it('slots between the tab that the key identifies and its successor in positionAfterKey', () => {
      const tabs = [
        tab('a1', 't', 'A'),
        tab('a2', 't', 'B'),
        tab('a3', 't', 'C'),
      ]
      const pos = positionAfterKey(tabs, tabKey({ type: TabType.AGENT, id: 'a1' }))
      expect(pos > 'A').toBe(true)
      expect(pos < 'B').toBe(true)
    })

    it('appends when positionAfterKey receives no key', () => {
      const tabs = [
        tab('a1', 't', 'B'),
        tab('a2', 't', 'C'),
      ]
      expect(positionAfterKey(tabs, undefined) > 'C').toBe(true)
    })

    it('falls back to the end when positionAfterKey receives an unknown key', () => {
      const tabs = [
        tab('a1', 't', 'A'),
        tab('a2', 't', 'B'),
      ]
      const pos = positionAfterKey(tabs, 'ghost')
      expect(pos > 'B').toBe(true)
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
})
