import type { LayoutState } from './state'
import { describe, expect, it } from 'vitest'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import { makeLayoutTab } from '~/test-support/layoutState'
import { emptyLayoutState } from './state'
import {
  buildCloseTabsCommand,
  canNotifyOnTabCompletion,
  canSetTabParent,
  planTabClose,
} from './tabHierarchy'

/** The end of a turn of an agent that belongs to no quiet run. */
const TURN_ENDED = { cause: AgentSettleCause.TURN_ENDED, quietTurnEnd: false }

function hierarchyState(): LayoutState {
  return {
    ...emptyLayoutState('user-1'),
    workspaces: {
      'ws-1': { workspaceId: 'ws-1', rootNodeId: 'root-1', pins: [], locationsArranged: false, locationRanks: [] },
      'ws-2': { workspaceId: 'ws-2', rootNodeId: 'root-2', pins: [], locationsArranged: false, locationRanks: [] },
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
      'agent-root': makeLayoutTab({
        tabId: 'agent-root',
        position: 'a',
        parentRev: 3n,
      }),
      'child-file': makeLayoutTab({
        tabId: 'child-file',
        tabType: TabType.FILE,
        position: 'b',
        parentTabId: 'agent-root',
        parentRev: 7n,
      }),
      'native-sub': makeLayoutTab({
        tabId: 'native-sub',
        position: 'c',
        nativeRootAgentId: 'agent-root',
      }),
      'other-ws-agent': makeLayoutTab({
        tabId: 'other-ws-agent',
        workspaceId: 'ws-2',
        tileId: 'root-2',
        position: 'a',
      }),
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
    expect(canNotifyOnTabCompletion(state, 'agent-root', TURN_ENDED)).toBe(true)
    expect(canNotifyOnTabCompletion(state, 'child-file', TURN_ENDED)).toBe(true)
    expect(canNotifyOnTabCompletion(state, 'native-sub', TURN_ENDED)).toBe(false)
    expect(canNotifyOnTabCompletion(null, 'agent-root', TURN_ENDED)).toBe(false)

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
    expect(canNotifyOnTabCompletion(withModes, 'agent-root', TURN_ENDED)).toBe(false)
    expect(canNotifyOnTabCompletion(withModes, 'child-file', TURN_ENDED)).toBe(false)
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
    expect(canNotifyOnTabCompletion(speculativeSuppressed, 'agent-root', TURN_ENDED, confirmedNormal)).toBe(false)
    expect(canNotifyOnTabCompletion(speculativeSuppressed, 'child-file', TURN_ENDED, confirmedNormal)).toBe(false)

    // Unconfirmed MUTED|DELEGATED -> NORMAL stays silent until confirmedState reflects NORMAL.
    expect(canNotifyOnTabCompletion(confirmedNormal, 'agent-root', TURN_ENDED, speculativeSuppressed)).toBe(false)
    expect(canNotifyOnTabCompletion(confirmedNormal, 'child-file', TURN_ENDED, speculativeSuppressed)).toBe(false)

    // Once Hub confirms NORMAL, turn-end sound is allowed.
    expect(canNotifyOnTabCompletion(confirmedNormal, 'agent-root', TURN_ENDED, confirmedNormal)).toBe(true)
    expect(canNotifyOnTabCompletion(confirmedNormal, 'child-file', TURN_ENDED, confirmedNormal)).toBe(true)

    // A brand-new speculative NORMAL tab not yet in confirmedState is allowed.
    const confirmedWithoutRoot: LayoutState = {
      ...confirmedNormal,
      tabs: { 'child-file': confirmedNormal.tabs['child-file']! },
    }
    expect(canNotifyOnTabCompletion(confirmedNormal, 'agent-root', TURN_ENDED, confirmedWithoutRoot)).toBe(true)
  })

  it('silences the end of a quiet agent, and never its prompt, in each mode', () => {
    const { TURN_ENDED: turn, PROCESS_EXIT: exit, INPUT_REQUIRED: input, UNSPECIFIED: unknown } = AgentSettleCause
    const rings = (attentionMode: TabAttentionMode, cause: AgentSettleCause | undefined, quietTurnEnd: boolean | undefined) => {
      const state = hierarchyState()
      const tabs = { ...state.tabs, 'agent-root': { ...state.tabs['agent-root']!, attentionMode } }
      return canNotifyOnTabCompletion({ ...state, tabs }, 'agent-root', { cause, quietTurnEnd })
    }
    for (const cause of [turn, exit, input, unknown, undefined]) {
      expect(rings(TabAttentionMode.NORMAL, cause, false)).toBe(true)
      expect(rings(TabAttentionMode.NORMAL, cause, undefined)).toBe(true)
      expect(rings(TabAttentionMode.NORMAL, cause, true)).toBe(cause !== turn && cause !== exit)
      for (const mode of [TabAttentionMode.DELEGATED, TabAttentionMode.MUTED]) {
        expect(rings(mode, cause, false)).toBe(false)
        expect(rings(mode, cause, true)).toBe(false)
      }
    }
  })
})
