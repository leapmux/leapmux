import type { LayoutState } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  AddFloatingWindowCommandSchema,
  GridCellSeedSchema,
  LayoutCommandSchema,
  MakeGridCommandSchema,
  NodeKind,
  SplitTileCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import {
  applyLayoutCommand,
  emptyLayoutState,
  equalRatios,
  planTabClose,
  projectLayout,
} from '~/lib/layout'
import {
  buildCloseFloatingWindowCommand,
  buildCloseTileCommand,
  buildReplaceGridWithLeafCommand,
  buildSwapTilesCommand,
  computeTileClosePromotions,
} from './tileOps'

function seedWorkspaceWithTab(userId: string, wsId: string, rootId: string, tabId?: string): LayoutState {
  const base = emptyLayoutState(userId)
  return {
    ...base,
    workspaces: {
      [wsId]: { workspaceId: wsId, rootNodeId: rootId, pins: [] },
    },
    nodes: {
      [rootId]: {
        nodeId: rootId,
        workspaceId: wsId,
        parentId: '',
        kind: NodeKind.LEAF,
        direction: SplitDirection.UNSPECIFIED,
        ratios: [],
        gridRows: 0,
        gridCols: 0,
        rowRatios: [],
        colRatios: [],
        position: '',
      },
    },
    ...(tabId
      ? {
          tabs: {
            [tabId]: {
              tabId,
              tabType: TabType.AGENT,
              workspaceId: wsId,
              tileId: rootId,
              position: 'a',
              workerId: 'w1',
              parentTabId: '',
              parentRev: 0n,
              nativeRootAgentId: '',
              displayMode: 0,
              fileViewMode: 0,
              fileDiffBase: '',
              artifactViewMode: 0,
            },
          },
        }
      : {}),
  }
}

function split(state: LayoutState, tileId: string, childAId: string, childBId: string, direction = SplitDirection.HORIZONTAL): LayoutState {
  return applyLayoutCommand(state, create(LayoutCommandSchema, {
    kind: {
      case: 'splitTile',
      value: create(SplitTileCommandSchema, {
        tileId,
        direction,
        childAId,
        childBId,
        ratios: [0.5, 0.5],
      }),
    },
  }))
}

function makeGrid(state: LayoutState, tileId: string, rows: number, cols: number, cellIds: string[]): LayoutState {
  const cells = []
  let idx = 0
  for (let r = 0; r < rows; r++) {
    for (let c = 0; c < cols; c++) {
      cells.push(create(GridCellSeedSchema, { nodeId: cellIds[idx++]!, position: `${r},${c}` }))
    }
  }
  return applyLayoutCommand(state, create(LayoutCommandSchema, {
    kind: {
      case: 'makeGrid',
      value: create(MakeGridCommandSchema, {
        tileId,
        rows,
        cols,
        cells,
        rowRatios: equalRatios(rows),
        colRatios: equalRatios(cols),
      }),
    },
  }))
}

function renderedLeaves(state: LayoutState, wsId: string): string[] {
  const tree = projectLayout(state).workspaces.get(wsId)!.mainTree
  const out: string[] = []
  const walk = (n: typeof tree) => {
    if (n.children.length === 0) {
      if (n.nodeId !== '')
        out.push(n.nodeId)
      return
    }
    n.children.forEach(walk)
  }
  walk(tree)
  return out
}

function renderedTileOf(state: LayoutState, tabId: string): string | undefined {
  return projectLayout(state).renderedTabs.find(t => t.tabId === tabId)?.tileId
}

describe('close-tile rendered outcome', () => {
  it('leaves the surviving tab on the merged leaf after closing the empty sibling', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'A', 'X')
    expect(renderedTileOf(state, 'X')).toBe('A')

    state = split(state, 'A', 'A_left', 'A_right')
    expect(renderedLeaves(state, 'w1').sort()).toEqual(['A_left', 'A_right'])
    expect(renderedTileOf(state, 'X')).toBe('A_left')

    const promoted = new Map<string, string>()
    const cmd = buildCloseTileCommand(state, 'A_right', { promoted })
    expect(promoted.get('A_left')).toBe('A')
    state = applyLayoutCommand(state, cmd)

    const leaves = renderedLeaves(state, 'w1')
    expect(leaves).toEqual(['A'])
    expect(renderedTileOf(state, 'X')).toBe('A')
  })

  it('leaves the surviving tab on screen when the closed half held the tab and migrates to sibling', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'A', 'X')
    state = split(state, 'A', 'A_left', 'A_right')
    const cmd = buildCloseTileCommand(state, 'A_left', { migrateTabsToTileId: 'A_right' })
    state = applyLayoutCommand(state, cmd)

    expect(renderedLeaves(state, 'w1')).toEqual(['A'])
    expect(renderedTileOf(state, 'X')).toBe('A')
  })
})

describe('buildCloseTileCommand & computeTileClosePromotions', () => {
  it('collapses deep single-child SPLIT chains and populates promoted map', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'root', 't1')
    state = split(state, 'root', 'L1', 'R1')
    state = split(state, 'L1', 'L2', 'R2')
    expect(renderedTileOf(state, 't1')).toBe('L2')

    const promoted1 = new Map<string, string>()
    state = applyLayoutCommand(state, buildCloseTileCommand(state, 'R2', { promoted: promoted1 }))
    expect(promoted1.get('L2')).toBe('L1')
    expect(renderedTileOf(state, 't1')).toBe('L1')

    const promoted2 = new Map<string, string>()
    state = applyLayoutCommand(state, buildCloseTileCommand(state, 'R1', { promoted: promoted2 }))
    expect(promoted2.get('L1')).toBe('root')
    expect(renderedTileOf(state, 't1')).toBe('root')
    expect(renderedLeaves(state, 'w1')).toEqual(['root'])
  })

  it('populates promoted for non-root recursive grid close inside a split', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'root', 't1')
    state = split(state, 'root', 'left', 'right')
    state = makeGrid(state, 'right', 2, 2, ['c0', 'c1', 'c2', 'c3'])

    const promoted = new Map<string, string>()
    const cmd = buildCloseTileCommand(state, 'right', { recursive: true, promoted })
    expect(promoted.get('left')).toBe('root')

    state = applyLayoutCommand(state, cmd)
    expect(renderedLeaves(state, 'w1')).toEqual(['root'])
    expect(renderedTileOf(state, 't1')).toBe('root')
  })

  it('does not collapse when the surviving sibling is a GRID or SPLIT', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'root')
    state = split(state, 'root', 'left', 'right')
    state = makeGrid(state, 'left', 2, 2, ['c0', 'c1', 'c2', 'c3'])

    const promoted = computeTileClosePromotions(state, 'right')
    expect(promoted.size).toBe(0)
  })

  it('attaches TabCloseGuard and additionalCloseTabs when closing with hierarchy payload', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'root', 'parent')
    state = split(state, 'root', 'left', 'right')
    state = {
      ...state,
      tabs: {
        ...state.tabs,
        child: {
          tabId: 'child',
          tabType: TabType.FILE,
          workspaceId: 'w1',
          tileId: 'right',
          position: 'a',
          workerId: 'w1',
          parentTabId: 'parent',
          parentRev: 2n,
          nativeRootAgentId: '',
          displayMode: 0,
          fileViewMode: 0,
          fileDiffBase: '',
          artifactViewMode: 0,
        },
      },
    }
    const topology = planTabClose(state, ['parent'], false)
    const cmd = buildCloseTileCommand(state, 'left', {
      close: {
        tabGuards: topology.guards,
        expectedPhysicalTabs: [
          { tabType: TabType.AGENT, tabId: 'parent' },
        ],
        enforceExpectedPhysicalTabs: true,
        additionalCloseTabs: [
          { tabType: TabType.FILE, tabId: 'child' },
        ],
      },
    })
    expect(cmd.kind.case).toBe('closeTile')
    if (cmd.kind.case === 'closeTile') {
      expect(cmd.kind.value.tabGuards).toHaveLength(2)
      expect(cmd.kind.value.enforceExpectedPhysicalTabs).toBe(true)
      expect(cmd.kind.value.additionalCloseTabs.map(t => t.tabId)).toEqual(['child'])
    }
    const next = applyLayoutCommand(state, cmd)
    expect(next.tabs.parent).toBeUndefined()
    expect(next.tabs.child).toBeUndefined()
  })
})

describe('buildReplaceGridWithLeafCommand', () => {
  it('keeps root grid node ID in place and migrates tabs when migrateTabs is true', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'root', 't1')
    state = makeGrid(state, 'root', 2, 2, ['c0', 'c1', 'c2', 'c3'])
    expect(renderedTileOf(state, 't1')).toBe('c0')

    const { command, survivingLeafId, removedNodeIds } = buildReplaceGridWithLeafCommand(state, 'root', {
      migrateTabs: true,
    })
    expect(survivingLeafId).toBe('root')
    expect(removedNodeIds.sort()).toEqual(['c0', 'c1', 'c2', 'c3'])

    state = applyLayoutCommand(state, command)
    expect(renderedLeaves(state, 'w1')).toEqual(['root'])
    expect(renderedTileOf(state, 't1')).toBe('root')
  })

  it('allocates a replacement leaf ID for a non-root grid', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'root', 't1')
    state = split(state, 'root', 'left', 'right')
    state = makeGrid(state, 'right', 1, 2, ['c0', 'c1'])

    const { command, survivingLeafId, removedNodeIds } = buildReplaceGridWithLeafCommand(state, 'right', {
      migrateTabs: true,
    })
    expect(survivingLeafId).not.toBe('right')
    expect(removedNodeIds).toContain('right')

    state = applyLayoutCommand(state, command)
    expect(renderedLeaves(state, 'w1')).toEqual(['left', survivingLeafId])
  })
})

describe('buildCloseFloatingWindowCommand & buildSwapTilesCommand', () => {
  it('closes a floating window and removes its nodes and tabs', () => {
    let state = seedWorkspaceWithTab('user-1', 'w1', 'root')
    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'addFloatingWindow',
        value: create(AddFloatingWindowCommandSchema, {
          windowId: 'fw1',
          workspaceId: 'w1',
          rootNodeId: 'fw-leaf',
          x: 0.1,
          y: 0.1,
          width: 0.4,
          height: 0.4,
          opacity: 1,
        }),
      },
    }))
    const cmd = buildCloseFloatingWindowCommand('fw1', { enforceExpectedPhysicalTabs: true })
    state = applyLayoutCommand(state, cmd)
    expect(state.floatingWindows.fw1).toBeUndefined()
    expect(state.nodes['fw-leaf']).toBeUndefined()
  })

  it('builds a SwapTilesCommand', () => {
    const cmd = buildSwapTilesCommand('a', 'b')
    expect(cmd.kind.case).toBe('swapTiles')
    if (cmd.kind.case === 'swapTiles') {
      expect(cmd.kind.value.tileAId).toBe('a')
      expect(cmd.kind.value.tileBId).toBe('b')
    }
  })
})
