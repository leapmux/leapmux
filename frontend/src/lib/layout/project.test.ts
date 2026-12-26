import type { LayoutState } from './state'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabAttentionMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { createLayoutProjectionMemo, ProjectionCache, projectLayout } from './project'
import { emptyLayoutState } from './state'

function twoWorkspaceState(): LayoutState {
  return {
    ...emptyLayoutState('user-1'),
    rev: 1n,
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
      'tab-b': {
        tabType: TabType.ARTIFACT,
        tabId: 'tab-b',
        workspaceId: 'ws-1',
        tileId: 'root-1',
        workerId: 'w-1',
        position: 'z',
        pinned: false,
        parentTabId: '',
        parentRev: 2n,
        nativeRootAgentId: '',
        attentionMode: TabAttentionMode.MUTED,
        artifactViewMode: TabArtifactViewMode.SOURCE,
      },
      'tab-A': {
        tabType: TabType.FILE,
        tabId: 'tab-A',
        workspaceId: 'ws-2',
        tileId: 'root-2',
        workerId: 'w-1',
        position: 'n',
        pinned: false,
        parentTabId: '',
        parentRev: 1n,
        nativeRootAgentId: '',
        attentionMode: TabAttentionMode.NORMAL,
        displayMode: TabDisplayMode.RENDER,
        fileViewMode: TabFileViewMode.WORKING,
        fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
      },
    },
  }
}

describe('projectLayout and createLayoutProjectionMemo', () => {
  it('sorts tabs bytewise and preserves presentation fields including artifactViewMode', () => {
    const proj = projectLayout(twoWorkspaceState())
    // Bytewise ASCII ordering places uppercase 'A' (65) before lowercase 'b' (98)
    expect(proj.renderedTabs.map(t => t.tabId)).toEqual(['tab-A', 'tab-b'])
    expect(proj.renderedTabs[0]?.fileDiffBase).toBe(TabFileDiffBase.HEAD_VS_STAGED)
    expect(proj.renderedTabs[0]?.attentionMode).toBe(TabAttentionMode.NORMAL)
    expect(proj.renderedTabs[1]?.artifactViewMode).toBe(TabArtifactViewMode.SOURCE)
    expect(proj.renderedTabs[1]?.attentionMode).toBe(TabAttentionMode.MUTED)
    expect(proj.placedTiles.has('root-1')).toBe(true)
    expect(proj.placedTiles.has('root-2')).toBe(true)
  })

  it('propagates pinned while keeping renderedTabs sorted by tabId', () => {
    const base = twoWorkspaceState()
    const state = {
      ...base,
      tabs: {
        ...base.tabs,
        'tab-b': { ...base.tabs['tab-b']!, pinned: true },
      },
    }
    const proj = projectLayout(state)
    expect(proj.renderedTabs.map(t => [t.tabId, t.pinned])).toEqual([
      ['tab-A', false],
      ['tab-b', true],
    ])
  })

  it('preserves object identity on untouched workspaces and identical confirmed echoes', () => {
    const cache = new ProjectionCache()
    const s1 = twoWorkspaceState()
    const p1 = projectLayout(s1, cache)

    // Identical echo with freshly allocated objects keeps exact Projection identity
    const pEcho = projectLayout(twoWorkspaceState(), cache)
    expect(pEcho).toBe(p1)

    // Mutate only ws-1; ws-2 projection and mainTree stay identical references
    const s2: LayoutState = {
      ...s1,
      nodes: {
        ...s1.nodes,
        'root-1': {
          ...s1.nodes['root-1']!,
          kind: NodeKind.SPLIT,
          direction: SplitDirection.VERTICAL,
          ratios: [0.5, 0.5],
        },
        'c-a': {
          nodeId: 'c-a',
          workspaceId: 'ws-1',
          kind: NodeKind.LEAF,
          parentId: 'root-1',
          position: 'a',
          direction: SplitDirection.UNSPECIFIED,
          ratios: [],
          gridRows: 0,
          gridCols: 0,
          rowRatios: [],
          colRatios: [],
        },
        'c-b': {
          nodeId: 'c-b',
          workspaceId: 'ws-1',
          kind: NodeKind.LEAF,
          parentId: 'root-1',
          position: 'b',
          direction: SplitDirection.UNSPECIFIED,
          ratios: [],
          gridRows: 0,
          gridCols: 0,
          rowRatios: [],
          colRatios: [],
        },
      },
    }
    const p2 = projectLayout(s2, cache)
    expect(p2).not.toBe(p1)
    expect(p2.workspaces.get('ws-2')).toBe(p1.workspaces.get('ws-2'))
    expect(p2.workspaces.get('ws-1')).not.toBe(p1.workspaces.get('ws-1'))
  })

  it('clears cache cleanly when createLayoutProjectionMemo state goes null', () => {
    createRoot((dispose) => {
      const [state, setState] = createSignal<LayoutState | null>(twoWorkspaceState())
      const proj = createLayoutProjectionMemo(state)
      expect(proj()?.userId).toBe('user-1')
      setState(null)
      expect(proj()).toBeNull()
      setState({
        ...emptyLayoutState('user-2'),
      })
      expect(proj()?.userId).toBe('user-2')
      dispose()
    })
  })
})
