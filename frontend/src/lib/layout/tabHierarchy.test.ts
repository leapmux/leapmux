import type { LayoutState } from './state'
import { describe, expect, it } from 'vitest'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { emptyLayoutState } from './state'
import {
  buildCloseTabsCommand,
  canNotifyOnTabCompletion,
  canSetTabParent,
  planTabClose,
} from './tabHierarchy'

function hierarchyState(): LayoutState {
  return {
    ...emptyLayoutState('user-1'),
    workspaces: {
      'ws-1': { workspaceId: 'ws-1', rootNodeId: 'root-1', pins: [] },
      'ws-2': { workspaceId: 'ws-2', rootNodeId: 'root-2', pins: [] },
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
      'root-2': {
        nodeId: 'root-2',
        workspaceId: 'ws-2',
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
      'agent-root': {
        tabType: TabType.AGENT,
        tabId: 'agent-root',
        workspaceId: 'ws-1',
        tileId: 'root-1',
        workerId: 'w-1',
        position: 'a',
        parentTabId: '',
        parentRev: 3n,
        pinned: false,
        nativeRootAgentId: '',
        attentionMode: TabAttentionMode.NORMAL,
      },
      'child-file': {
        tabType: TabType.FILE,
        tabId: 'child-file',
        workspaceId: 'ws-1',
        tileId: 'root-1',
        workerId: 'w-1',
        position: 'b',
        parentTabId: 'agent-root',
        parentRev: 7n,
        pinned: false,
        nativeRootAgentId: '',
        attentionMode: TabAttentionMode.NORMAL,
      },
      'native-sub': {
        tabType: TabType.AGENT,
        tabId: 'native-sub',
        workspaceId: 'ws-1',
        tileId: 'root-1',
        workerId: 'w-1',
        position: 'c',
        parentTabId: '',
        parentRev: 1n,
        pinned: false,
        nativeRootAgentId: 'agent-root',
        attentionMode: TabAttentionMode.NORMAL,
      },
      'other-ws-agent': {
        tabType: TabType.AGENT,
        tabId: 'other-ws-agent',
        workspaceId: 'ws-2',
        tileId: 'root-2',
        workerId: 'w-1',
        position: 'a',
        parentTabId: '',
        parentRev: 1n,
        pinned: false,
        nativeRootAgentId: '',
        attentionMode: TabAttentionMode.NORMAL,
      },
    },
  }
}

describe('tabHierarchy', () => {
  it('plans ordinary subtree closes with expectedParentRev guards and optional native companions', () => {
    const state = hierarchyState()
    const topo = planTabClose(state, ['agent-root'], true)
    expect(topo.ordinary.map(t => t.tabId)).toEqual(['agent-root', 'child-file'])
    expect(topo.native.map(t => t.tabId)).toEqual(['native-sub'])
    expect(topo.guards.map(g => ({
      id: g.tab?.tabId,
      parent: g.expectedParentTabId,
      rev: g.expectedParentRev,
    }))).toEqual([
      { id: 'agent-root', parent: '', rev: 3n },
      { id: 'child-file', parent: 'agent-root', rev: 7n },
    ])

    const cmd = buildCloseTabsCommand(topo)
    expect(cmd.kind.case).toBe('closeTabs')
    if (cmd.kind.case === 'closeTabs') {
      expect(cmd.kind.value.tabs.map(t => t.tabId)).toEqual(['agent-root', 'child-file', 'native-sub'])
      expect(cmd.kind.value.guards).toHaveLength(2)
    }
  })

  it('enforces parent eligibility rules (same workspace, parentable type, cycle-free, non-native)', () => {
    const state = hierarchyState()
    expect(canSetTabParent(state, 'child-file', '')).toBe(true)
    expect(canSetTabParent(state, 'child-file', 'agent-root')).toBe(true)
    expect(canSetTabParent(state, 'agent-root', 'child-file')).toBe(false)
    expect(canSetTabParent(state, 'child-file', 'other-ws-agent')).toBe(false)
    expect(canSetTabParent(state, 'native-sub', 'agent-root')).toBe(false)
  })

  it('controls completion sound by unified attentionMode policy (NORMAL children notify, DELEGATED/MUTED/native stay silent)', () => {
    const state = hierarchyState()
    expect(canNotifyOnTabCompletion(state, 'agent-root')).toBe(true)
    expect(canNotifyOnTabCompletion(state, 'child-file')).toBe(true)
    expect(canNotifyOnTabCompletion(state, 'native-sub')).toBe(false)
    expect(canNotifyOnTabCompletion(null, 'agent-root')).toBe(false)

    const withModes: LayoutState = {
      ...state,
      tabs: {
        ...state.tabs,
        'agent-root': {
          ...state.tabs['agent-root']!,
          attentionMode: TabAttentionMode.MUTED,
        },
        'child-file': {
          ...state.tabs['child-file']!,
          attentionMode: TabAttentionMode.DELEGATED,
        },
      },
    }
    expect(canNotifyOnTabCompletion(withModes, 'agent-root')).toBe(false)
    expect(canNotifyOnTabCompletion(withModes, 'child-file')).toBe(false)
  })

  it('silences optimistic mutes immediately while holding unconfirmed promotions until Hub confirms', () => {
    const confirmedNormal = hierarchyState()
    const speculativeSuppressed: LayoutState = {
      ...confirmedNormal,
      tabs: {
        ...confirmedNormal.tabs,
        'agent-root': {
          ...confirmedNormal.tabs['agent-root']!,
          attentionMode: TabAttentionMode.MUTED,
        },
        'child-file': {
          ...confirmedNormal.tabs['child-file']!,
          attentionMode: TabAttentionMode.DELEGATED,
        },
      },
    }

    // Speculative NORMAL -> MUTED|DELEGATED takes effect at 0ms.
    expect(canNotifyOnTabCompletion(speculativeSuppressed, 'agent-root', confirmedNormal)).toBe(false)
    expect(canNotifyOnTabCompletion(speculativeSuppressed, 'child-file', confirmedNormal)).toBe(false)

    // Unconfirmed MUTED|DELEGATED -> NORMAL stays silent until confirmedState reflects NORMAL.
    expect(canNotifyOnTabCompletion(confirmedNormal, 'agent-root', speculativeSuppressed)).toBe(false)
    expect(canNotifyOnTabCompletion(confirmedNormal, 'child-file', speculativeSuppressed)).toBe(false)

    // Once Hub confirms NORMAL, turn-end sound is allowed.
    expect(canNotifyOnTabCompletion(confirmedNormal, 'agent-root', confirmedNormal)).toBe(true)
    expect(canNotifyOnTabCompletion(confirmedNormal, 'child-file', confirmedNormal)).toBe(true)

    // A brand-new speculative NORMAL tab not yet in confirmedState is allowed.
    const confirmedWithoutRoot: LayoutState = {
      ...confirmedNormal,
      tabs: { 'child-file': confirmedNormal.tabs['child-file']! },
    }
    expect(canNotifyOnTabCompletion(confirmedNormal, 'agent-root', confirmedWithoutRoot)).toBe(true)
  })
})
