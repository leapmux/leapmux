import type { LayoutState } from './state'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { SplitDirection, TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  AddCheckoutPinCommandSchema,
  AddFloatingWindowCommandSchema,
  CloseFloatingWindowCommandSchema,
  CloseTabsCommandSchema,
  CloseTileCommandSchema,
  GridCellSeedSchema,
  LayoutCommandSchema,
  LayoutFloatingWindowRecordSchema,
  LayoutNodeRecordSchema,
  MakeGridCommandSchema,
  MoveLocationCommandSchema,
  MoveTabCommandSchema,
  NodeKind,
  RemoveCheckoutPinCommandSchema,
  ReorderTabsCommandSchema,
  ReplaceGridWithLeafCommandSchema,
  RewriteWorkspaceLayoutCommandSchema,
  SetTabAttentionModeCommandSchema,
  SetTabParentCommandSchema,
  SetTabPinnedCommandSchema,
  SetTabPresentationCommandSchema,
  SplitTileCommandSchema,
  SwapTilesCommandSchema,
  TabPlacementTargetSchema,
  UpdateFloatingWindowCommandSchema,
  UpdateGridRatiosCommandSchema,
  UpdateSplitRatiosCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import {
  TabArtifactViewMode,
  TabAttentionMode,
  TabDisplayMode,
  TabFileDiffBase,
  TabFileViewMode,
} from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { makeLayoutTab } from '~/test-support/layoutState'
import { applyLayoutCommand, projectLayoutCommand } from './reducer'
import { emptyLayoutState } from './state'

function baseState(): LayoutState {
  return {
    ...emptyLayoutState('user-1'),
    rev: 1n,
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
      't-1': makeLayoutTab({
        tabId: 't-1',
        position: 'n',
      }),
    },
  }
}

describe('applyLayoutCommand', () => {
  it.each(['tile', 'grid', 'window', 'split window'])('preserves a changed %s after an empty review', (source) => {
    const split = (tileId: string) => create(LayoutCommandSchema, { kind: {
      case: 'splitTile',
      value: { tileId, direction: SplitDirection.HORIZONTAL, childAId: 'left', childBId: 'right', ratios: [0.5, 0.5] },
    } })
    let state = { ...baseState(), tabs: {} } as LayoutState
    let command
    let tileId = 'left'
    if (source === 'tile') {
      state = applyLayoutCommand(state, split('root-1'))!
      command = create(LayoutCommandSchema, { kind: { case: 'closeTile', value: { tileId, enforceExpectedPhysicalTabs: true } } })
    }
    else if (source === 'grid') {
      state = applyLayoutCommand(state, create(LayoutCommandSchema, { kind: {
        case: 'makeGrid',
        value: { tileId: 'root-1', rows: 1, cols: 2, cells: [{ nodeId: 'left', position: '0,0' }, { nodeId: 'right', position: '0,1' }] },
      } }))!
      command = create(LayoutCommandSchema, { kind: { case: 'replaceGridWithLeaf', value: { gridNodeId: 'root-1', enforceExpectedPhysicalTabs: true } } })
    }
    else {
      tileId = 'floating'
      state = applyLayoutCommand(state, create(LayoutCommandSchema, { kind: {
        case: 'addFloatingWindow',
        value: { windowId: 'window', workspaceId: 'ws-1', rootNodeId: tileId, width: 400, height: 300, opacity: 1 },
      } }))!
      command = create(LayoutCommandSchema, { kind: { case: 'closeFloatingWindow', value: { windowId: 'window', mode: { case: 'emptySweep', value: { expectedWorkspaceId: 'ws-1', expectedRootTileId: tileId } } } } })
    }
    expect(state.nodes[tileId]?.kind).toBe(NodeKind.LEAF)
    if (source === 'split window') {
      state = applyLayoutCommand(state, split(tileId))!
      expect(state.nodes[tileId]?.kind).toBe(NodeKind.SPLIT)
    }
    else {
      state = { ...state, tabs: { arrival: makeLayoutTab({ tabId: 'arrival', tileId, workspaceId: 'ws-1' }) } }
    }
    expect(applyLayoutCommand(state, command)).toBe(state)
  })

  it('checks the exact ordinary hierarchy and excludes native views from the reviewed children', () => {
    const state: LayoutState = {
      ...baseState(),
      tabs: {
        parent: makeLayoutTab({ tabId: 'parent', position: 'b' }),
        first: makeLayoutTab({ tabId: 'first', parentTabId: 'parent', parentRev: 4n, position: 'd' }),
        second: makeLayoutTab({ tabId: 'second', parentTabId: 'parent', parentRev: 5n, position: 'f' }),
        native: makeLayoutTab({ tabId: 'native', nativeRootAgentId: 'parent', position: 'h' }),
      },
    }
    const ident = (tabId: string) => create(TabIdentSchema, { tabId, tabType: TabType.AGENT })
    const first = { tab: ident('first'), parentTabId: 'parent', parentRev: 4n }
    const second = { tab: ident('second'), parentTabId: 'parent', parentRev: 5n }
    const move = (children: Array<typeof first>) => create(LayoutCommandSchema, { kind: {
      case: 'moveTab',
      value: {
        tab: ident('parent'),
        sourceWorkspaceId: 'ws-1',
        sourceTileId: 'root-1',
        targetWorkspaceId: 'ws-2',
        targetTileId: 'root-2',
        clearSeparatedParents: true,
        expectedHierarchy: { parentRev: 1n, children },
      },
    } })
    const reviewed = move([first, second])
    for (const children of [
      [],
      [first],
      [first, first],
      [{ ...first, parentRev: 3n }, second],
      [{ ...first, parentTabId: 'wrong' }, second],
      [{ ...first, tab: create(TabIdentSchema, { tabId: 'first', tabType: TabType.TERMINAL }) }, second],
      [first, second, { tab: ident('native'), parentTabId: '', parentRev: 1n }],
    ]) {
      const rejected = projectLayoutCommand(state, move(children))
      expect(rejected.accepted).toBe(false)
      expect(rejected.state).toBe(state)
    }
    const valid = projectLayoutCommand(state, reviewed)
    expect(valid.accepted).toBe(true)
    expect(valid.state.tabs.parent?.workspaceId).toBe('ws-2')
    expect(valid.state.tabs.first?.parentTabId).toBe('')
    expect(valid.state.tabs.second?.parentTabId).toBe('')
    expect(valid.state.tabs.native).toEqual(state.tabs.native)

    const detached = applyLayoutCommand(state, create(LayoutCommandSchema, { kind: {
      case: 'setTabParent',
      value: { tab: ident('first'), expectedParent: { workspaceId: 'ws-1', parentTabId: 'parent', parentRev: 4n } },
    } }))!
    const stale = projectLayoutCommand(detached, reviewed)
    expect(stale.accepted).toBe(false)
    expect(stale.state).toBe(detached)
    expect(projectLayoutCommand(detached, move([second])).accepted).toBe(true)

    const empty = { ...state, tabs: { parent: state.tabs.parent!, native: state.tabs.native! } }
    const moved = projectLayoutCommand(empty, move([]))
    expect(moved.accepted).toBe(true)
    expect(moved.state.tabs.native).toEqual(empty.tabs.native)
  })

  it('requires a matching nonempty window root for a sweep and permits a deliberate multi-leaf close', () => {
    const added = applyLayoutCommand(baseState(), create(LayoutCommandSchema, { kind: {
      case: 'addFloatingWindow',
      value: { workspaceId: 'ws-1', windowId: 'floating', rootNodeId: 'float-root', width: 300, height: 200, opacity: 1 },
    } }))!
    const sweep = (expectedRootTileId = '', expectedWorkspaceId = '') =>
      create(LayoutCommandSchema, { kind: {
        case: 'closeFloatingWindow',
        value: { windowId: 'floating', mode: { case: 'emptySweep', value: { expectedRootTileId, expectedWorkspaceId } } },
      } })
    for (const command of [
      sweep('other', 'ws-1'),
      sweep('', 'ws-1'),
      sweep('float-root', ''),
      sweep('float-root', 'ws-other'),
    ]) {
      const rejected = projectLayoutCommand(added, command)
      expect(rejected.accepted).toBe(false)
      expect(rejected.state).toBe(added)
    }
    const swept = projectLayoutCommand(added, sweep('float-root', 'ws-1'))
    expect(swept.accepted).toBe(true)
    expect(swept.state.floatingWindows.floating).toBeUndefined()
    expect(swept.state.nodes['float-root']).toBeUndefined()
    const divided = applyLayoutCommand(added, create(LayoutCommandSchema, { kind: {
      case: 'splitTile',
      value: { tileId: 'float-root', direction: SplitDirection.HORIZONTAL, childAId: 'left', childBId: 'right' },
    } }))!
    expect(projectLayoutCommand(divided, sweep('float-root', 'ws-1')).state).toBe(divided)
    const closed = projectLayoutCommand(divided, create(LayoutCommandSchema, { kind: {
      case: 'closeFloatingWindow',
      value: { windowId: 'floating', mode: { case: 'closeTabs', value: { enforceExpectedPhysicalTabs: true } } },
    } }))
    expect(closed.accepted).toBe(true)
    expect(closed.state.floatingWindows.floating).toBeUndefined()
    expect(closed.state.nodes.left).toBeUndefined()
    expect(closed.state.nodes.right).toBeUndefined()
  })

  it('requires a standalone parent expectation only on a standalone reparent', () => {
    const state: LayoutState = {
      ...baseState(),
      tabs: {
        parent: makeLayoutTab({ tabId: 'parent', position: 'b' }),
        child: makeLayoutTab({ tabId: 'child', position: 'f', parentRev: 0n, parentTabId: 'parent' }),
        peer: makeLayoutTab({ tabId: 'peer', position: 'h' }),
      },
    }
    const ident = (tabId: string) => create(TabIdentSchema, { tabId, tabType: TabType.AGENT })
    const original = { workspaceId: 'ws-1', parentRev: 0n, parentTabId: 'parent' }
    const reparent = (parentTabId: string, expectedParent?: typeof original) => create(LayoutCommandSchema, { kind: {
      case: 'setTabParent',
      value: { tab: ident('child'), parentTabId, expectedParent },
    } })
    const rejected = projectLayoutCommand(state, reparent(''))
    expect(rejected.accepted).toBe(false)
    expect(rejected.state).toBe(state)
    const noChange = projectLayoutCommand(state, reparent('parent', original))
    expect(noChange.accepted).toBe(true)
    expect(noChange.state).toEqual(state)
    const reassigned = projectLayoutCommand(state, reparent('peer', original))
    const restored = projectLayoutCommand(reassigned.state, reparent('parent', { ...original, parentTabId: 'peer', parentRev: reassigned.state.tabs.child!.parentRev }))
    expect(restored.state.tabs.child?.parentTabId).toBe('parent')
    expect(projectLayoutCommand(restored.state, reparent('', original)).accepted).toBe(false)

    const close = (expectedParent?: typeof original) => create(LayoutCommandSchema, { kind: {
      case: 'closeTabs',
      value: { tabs: [ident('parent')], reparents: [{ tab: ident('child'), expectedParent }] },
    } })
    expect(projectLayoutCommand(state, close(original)).state).toBe(state)
    const accepted = projectLayoutCommand(state, close())
    expect(accepted.accepted).toBe(true)
    expect(accepted.state.tabs.parent).toBeUndefined()
    expect(accepted.state.tabs.child?.parentTabId).toBe('')
  })

  it('returns null when state is null', () => {
    const cmd = create(LayoutCommandSchema, {
      kind: {
        case: 'updateSplitRatios',
        value: create(UpdateSplitRatiosCommandSchema, {
          nodeId: 'missing',
          ratios: [0.5, 0.5],
        }),
      },
    })
    expect(applyLayoutCommand(null, cmd)).toBeNull()
  })

  it('splits a leaf tile and migrates existing tabs to childA', () => {
    const next = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.VERTICAL,
          childAId: 'left',
          childBId: 'right',
        }),
      },
    }))!
    expect(next.nodes['root-1']?.kind).toBe(NodeKind.SPLIT)
    expect(next.nodes['root-1']?.ratios).toEqual([0.5, 0.5])
    expect(next.nodes.left?.kind).toBe(NodeKind.LEAF)
    expect(next.nodes.right?.kind).toBe(NodeKind.LEAF)
    expect(next.tabs['t-1']?.tileId).toBe('left')
  })

  it('creates a grid from a leaf and moves existing tabs to cell 0,0', () => {
    const next = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: 'root-1',
          rows: 1,
          cols: 2,
          cells: [
            create(GridCellSeedSchema, { nodeId: 'c00', position: '0,0' }),
            create(GridCellSeedSchema, { nodeId: 'c01', position: '0,1' }),
          ],
        }),
      },
    }))!
    expect(next.nodes['root-1']?.kind).toBe(NodeKind.GRID)
    expect(next.nodes['root-1']?.rowRatios).toEqual([1])
    expect(next.nodes['root-1']?.colRatios).toEqual([0.5, 0.5])
    expect(next.tabs['t-1']?.tileId).toBe('c00')
  })

  it('updates split and grid ratios and ignores missing targets without resurrection', () => {
    const split = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.VERTICAL,
          childAId: 'a',
          childBId: 'b',
        }),
      },
    }))!
    const resized = applyLayoutCommand(split, create(LayoutCommandSchema, {
      kind: {
        case: 'updateSplitRatios',
        value: create(UpdateSplitRatiosCommandSchema, {
          nodeId: 'root-1',
          ratios: [0.3, 0.7],
        }),
      },
    }))!
    expect(resized.nodes['root-1']?.ratios).toEqual([0.3, 0.7])

    const noop = applyLayoutCommand(resized, create(LayoutCommandSchema, {
      kind: {
        case: 'updateSplitRatios',
        value: create(UpdateSplitRatiosCommandSchema, {
          nodeId: 'deleted-node',
          ratios: [0.4, 0.6],
        }),
      },
    }))!
    expect(noop).toBe(resized)
    expect(noop.nodes['deleted-node']).toBeUndefined()

    const gridded = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: 'root-1',
          rows: 1,
          cols: 2,
          cells: [
            create(GridCellSeedSchema, { nodeId: 'c00', position: '0,0' }),
            create(GridCellSeedSchema, { nodeId: 'c01', position: '0,1' }),
          ],
        }),
      },
    }))!
    const gridResized = applyLayoutCommand(gridded, create(LayoutCommandSchema, {
      kind: {
        case: 'updateGridRatios',
        value: create(UpdateGridRatiosCommandSchema, {
          nodeId: 'root-1',
          colRatios: [0.25, 0.75],
        }),
      },
    }))!
    expect(gridResized.nodes['root-1']?.colRatios).toEqual([0.25, 0.75])
  })

  it('collapses a 2-leaf split on closeTile and redirects subtree tabs migrated to the leaf sibling onto destId', () => {
    let state = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.VERTICAL,
          childAId: 'left',
          childBId: 'right',
        }),
      },
    }))!
    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'left',
          direction: SplitDirection.HORIZONTAL,
          childAId: 'left-top',
          childBId: 'left-bottom',
        }),
      },
    }))!
    state = {
      ...state,
      tabs: {
        ...state.tabs,
        't-2': makeLayoutTab({
          tabId: 't-2',
          tabType: TabType.TERMINAL,
          tileId: 'right',
          position: 'n',
        }),
        't-3': makeLayoutTab({
          tabId: 't-3',
          tabType: TabType.FILE,
          tileId: 'left-bottom',
          position: 'n',
        }),
      },
    }

    const collapsed = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'closeTile',
        value: create(CloseTileCommandSchema, {
          tileId: 'left',
          recursive: true,
          migrateTabsToTileId: 'right',
        }),
      },
    }))!
    expect(collapsed.nodes['root-1']?.kind).toBe(NodeKind.LEAF)
    expect(collapsed.nodes.left).toBeUndefined()
    expect(collapsed.nodes['left-top']).toBeUndefined()
    expect(collapsed.nodes['left-bottom']).toBeUndefined()
    expect(collapsed.nodes.right).toBeUndefined()
    expect(collapsed.tabs['t-2']?.tileId).toBe('root-1')
    expect(collapsed.tabs['t-1']?.tileId).toBe('root-1')
    expect(collapsed.tabs['t-3']?.tileId).toBe('root-1')
    for (const tab of Object.values(state.tabs))
      expect(collapsed.tabs[tab.tabId]?.position).toBe(tab.position)
  })

  it('supports enclosing-root recursive closeTile with migrateTabsToTileId equal to tileId', () => {
    const split = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.VERTICAL,
          childAId: 'a',
          childBId: 'b',
        }),
      },
    }))!
    const collapsed = applyLayoutCommand(split, create(LayoutCommandSchema, {
      kind: {
        case: 'closeTile',
        value: create(CloseTileCommandSchema, {
          tileId: 'root-1',
          recursive: true,
          migrateTabsToTileId: 'root-1',
        }),
      },
    }))!
    expect(collapsed.nodes['root-1']?.kind).toBe(NodeKind.LEAF)
    expect(collapsed.nodes.a).toBeUndefined()
    expect(collapsed.nodes.b).toBeUndefined()
    expect(collapsed.tabs['t-1']?.tileId).toBe('root-1')
  })

  it('replaces root and non-root grids with a leaf', () => {
    const rootGrid = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: 'root-1',
          rows: 1,
          cols: 2,
          cells: [
            create(GridCellSeedSchema, { nodeId: 'c00', position: '0,0' }),
            create(GridCellSeedSchema, { nodeId: 'c01', position: '0,1' }),
          ],
        }),
      },
    }))!
    const replacedRoot = applyLayoutCommand(rootGrid, create(LayoutCommandSchema, {
      kind: {
        case: 'replaceGridWithLeaf',
        value: create(ReplaceGridWithLeafCommandSchema, {
          gridNodeId: 'root-1',
          migrateTabsToLeafId: 'root-1',
        }),
      },
    }))!
    expect(replacedRoot.nodes['root-1']?.kind).toBe(NodeKind.LEAF)
    expect(replacedRoot.nodes.c00).toBeUndefined()
    expect(replacedRoot.tabs['t-1']?.tileId).toBe('root-1')

    let nested = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.VERTICAL,
          childAId: 'left',
          childBId: 'right',
        }),
      },
    }))!
    nested = applyLayoutCommand(nested, create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: 'left',
          rows: 1,
          cols: 2,
          cells: [
            create(GridCellSeedSchema, { nodeId: 'g00', position: '0,0' }),
            create(GridCellSeedSchema, { nodeId: 'g01', position: '0,1' }),
          ],
        }),
      },
    }))!
    const replacedNested = applyLayoutCommand(nested, create(LayoutCommandSchema, {
      kind: {
        case: 'replaceGridWithLeaf',
        value: create(ReplaceGridWithLeafCommandSchema, {
          gridNodeId: 'left',
          replacementLeafId: 'fresh-leaf',
          migrateTabsToLeafId: 'fresh-leaf',
        }),
      },
    }))!
    expect(replacedNested.nodes.left).toBeUndefined()
    expect(replacedNested.nodes.g00).toBeUndefined()
    expect(replacedNested.nodes['fresh-leaf']?.parentId).toBe('root-1')
    expect(replacedNested.nodes['fresh-leaf']?.position).toBe('a')
    expect(replacedNested.tabs['t-1']?.tileId).toBe('fresh-leaf')
  })

  it('swaps non-root non-ancestor tiles and rejects root or ancestor swaps', () => {
    const split = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.VERTICAL,
          childAId: 'a',
          childBId: 'b',
        }),
      },
    }))!
    const swapped = applyLayoutCommand(split, create(LayoutCommandSchema, {
      kind: {
        case: 'swapTiles',
        value: create(SwapTilesCommandSchema, { tileAId: 'a', tileBId: 'b' }),
      },
    }))!
    expect(swapped.nodes.a?.position).toBe('b')
    expect(swapped.nodes.b?.position).toBe('a')

    const rejectedRoot = applyLayoutCommand(split, create(LayoutCommandSchema, {
      kind: {
        case: 'swapTiles',
        value: create(SwapTilesCommandSchema, { tileAId: 'root-1', tileBId: 'a' }),
      },
    }))!
    expect(rejectedRoot).toBe(split)

    // Non-root ancestor / descendant swaps are rejected in both directions.
    const nested = applyLayoutCommand(split, create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'a',
          direction: SplitDirection.HORIZONTAL,
          childAId: 'a1',
          childBId: 'a2',
        }),
      },
    }))!
    const rejectedAncestorFirst = applyLayoutCommand(nested, create(LayoutCommandSchema, {
      kind: {
        case: 'swapTiles',
        value: create(SwapTilesCommandSchema, { tileAId: 'a', tileBId: 'a1' }),
      },
    }))!
    expect(rejectedAncestorFirst).toBe(nested)

    const rejectedDescendantFirst = applyLayoutCommand(nested, create(LayoutCommandSchema, {
      kind: {
        case: 'swapTiles',
        value: create(SwapTilesCommandSchema, { tileAId: 'a1', tileBId: 'a' }),
      },
    }))!
    expect(rejectedDescendantFirst).toBe(nested)
  })

  it('closes additionalCloseTabs and applies reparents in closeTile and replaceGridWithLeaf', () => {
    let split = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.VERTICAL,
          childAId: 'left',
          childBId: 'right',
        }),
      },
    }))!
    split = {
      ...split,
      tabs: {
        ...split.tabs,
        't-parent': makeLayoutTab({
          tabId: 't-parent',
          tileId: 'right',
          position: 'a',
        }),
        't-extra': makeLayoutTab({
          tabId: 't-extra',
          tabType: TabType.FILE,
          tileId: 'right',
          position: 'b',
          parentTabId: 't-1',
        }),
        't-child': makeLayoutTab({
          tabId: 't-child',
          tabType: TabType.FILE,
          tileId: 'right',
          position: 'c',
          parentTabId: 't-1',
        }),
      },
    }

    // Invalid reparent targeting a closed tab is a no-op.
    const invalidClose = applyLayoutCommand(split, create(LayoutCommandSchema, {
      kind: {
        case: 'closeTile',
        value: create(CloseTileCommandSchema, {
          tileId: 'left',
          additionalCloseTabs: [
            create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-extra' }),
          ],
          reparents: [
            create(SetTabParentCommandSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-child' }),
              parentTabId: 't-extra',
            }),
          ],
        }),
      },
    }))!
    expect(invalidClose).toBe(split)

    const closedTile = applyLayoutCommand(split, create(LayoutCommandSchema, {
      kind: {
        case: 'closeTile',
        value: create(CloseTileCommandSchema, {
          tileId: 'left',
          additionalCloseTabs: [
            create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-extra' }),
          ],
          reparents: [
            create(SetTabParentCommandSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-child' }),
              parentTabId: 't-parent',
            }),
          ],
        }),
      },
    }))!
    expect(closedTile.nodes['root-1']?.kind).toBe(NodeKind.LEAF)
    expect(closedTile.tabs['t-1']).toBeUndefined()
    expect(closedTile.tabs['t-extra']).toBeUndefined()
    expect(closedTile.tabs['t-parent']?.tileId).toBe('root-1')
    expect(closedTile.tabs['t-child']?.tileId).toBe('root-1')
    expect(closedTile.tabs['t-child']?.parentTabId).toBe('t-parent')
    expect(closedTile.tabs['t-child']?.parentRev).toBe(2n)

    // Non-root replaceGridWithLeaf with additionalCloseTabs and reparents.
    let gridState = applyLayoutCommand(split, create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: 'left',
          rows: 1,
          cols: 2,
          cells: [
            create(GridCellSeedSchema, { nodeId: 'g00', position: '0,0' }),
            create(GridCellSeedSchema, { nodeId: 'g01', position: '0,1' }),
          ],
        }),
      },
    }))!
    gridState = applyLayoutCommand(gridState, create(LayoutCommandSchema, {
      kind: {
        case: 'replaceGridWithLeaf',
        value: create(ReplaceGridWithLeafCommandSchema, {
          gridNodeId: 'left',
          replacementLeafId: 'leaf-replacement',
          additionalCloseTabs: [
            create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-extra' }),
          ],
          reparents: [
            create(SetTabParentCommandSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-child' }),
              parentTabId: 't-parent',
            }),
          ],
        }),
      },
    }))!
    expect(gridState.nodes.left).toBeUndefined()
    expect(gridState.nodes.g00).toBeUndefined()
    expect(gridState.nodes['leaf-replacement']?.kind).toBe(NodeKind.LEAF)
    expect(gridState.tabs['t-1']).toBeUndefined()
    expect(gridState.tabs['t-extra']).toBeUndefined()
    expect(gridState.tabs['t-child']?.parentTabId).toBe('t-parent')
    expect(gridState.tabs['t-child']?.parentRev).toBe(2n)
  })

  it('preserves floating windows and floating tabs during rewriteWorkspaceLayout when replaceFloatingWindows is false', () => {
    let state = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'addFloatingWindow',
        value: create(AddFloatingWindowCommandSchema, {
          windowId: 'fw-1',
          workspaceId: 'ws-1',
          rootNodeId: 'fw-root',
          x: 10,
          y: 20,
          width: 400,
          height: 300,
          opacity: 1,
        }),
      },
    }))!
    state = {
      ...state,
      tabs: {
        ...state.tabs,
        'fw-tab': makeLayoutTab({
          tabId: 'fw-tab',
          tabType: TabType.TERMINAL,
          tileId: 'fw-root',
          position: 'n',
        }),
      },
    }

    const rewritten = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'rewriteWorkspaceLayout',
        value: create(RewriteWorkspaceLayoutCommandSchema, {
          workspaceId: 'ws-1',
          replaceFloatingWindows: false,
          nodes: [
            create(LayoutNodeRecordSchema, {
              nodeId: 'root-1',
              workspaceId: 'ws-1',
              kind: NodeKind.SPLIT,
              direction: SplitDirection.VERTICAL,
              ratios: [0.5, 0.5],
            }),
            create(LayoutNodeRecordSchema, {
              nodeId: 'new-a',
              workspaceId: 'ws-1',
              kind: NodeKind.LEAF,
              parentId: 'root-1',
              position: 'a',
            }),
            create(LayoutNodeRecordSchema, {
              nodeId: 'new-b',
              workspaceId: 'ws-1',
              kind: NodeKind.LEAF,
              parentId: 'root-1',
              position: 'b',
            }),
          ],
          tabPlacements: [
            create(TabPlacementTargetSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 't-1' }),
              tileId: 'new-b',
            }),
          ],
        }),
      },
    }))!
    expect(rewritten.floatingWindows['fw-1']?.rootNodeId).toBe('fw-root')
    expect(rewritten.nodes['fw-root']?.kind).toBe(NodeKind.LEAF)
    expect(rewritten.tabs['fw-tab']?.tileId).toBe('fw-root')
    expect(rewritten.tabs['t-1']?.tileId).toBe('new-b')

    const replacedAll = applyLayoutCommand(rewritten, create(LayoutCommandSchema, {
      kind: {
        case: 'rewriteWorkspaceLayout',
        value: create(RewriteWorkspaceLayoutCommandSchema, {
          workspaceId: 'ws-1',
          replaceFloatingWindows: true,
          nodes: [
            create(LayoutNodeRecordSchema, { nodeId: 'root-1', workspaceId: 'ws-1', kind: NodeKind.LEAF }),
            create(LayoutNodeRecordSchema, { nodeId: 'fw2-root', workspaceId: 'ws-1', kind: NodeKind.LEAF }),
          ],
          floatingWindows: [
            create(LayoutFloatingWindowRecordSchema, {
              windowId: 'fw-2',
              workspaceId: 'ws-1',
              rootNodeId: 'fw2-root',
              x: 0,
              y: 0,
              width: 300,
              height: 200,
              opacity: 0.9,
            }),
          ],
          tabPlacements: [
            create(TabPlacementTargetSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 't-1' }),
              tileId: 'root-1',
            }),
            create(TabPlacementTargetSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.TERMINAL, tabId: 'fw-tab' }),
              tileId: 'fw2-root',
            }),
          ],
        }),
      },
    }))!
    expect(replacedAll.floatingWindows['fw-1']).toBeUndefined()
    expect(replacedAll.floatingWindows['fw-2']?.rootNodeId).toBe('fw2-root')
    expect(replacedAll.tabs['fw-tab']?.tileId).toBe('fw2-root')
  })

  it('allows empty cross-workspace floating window moves and rejects non-empty ones', () => {
    const withWindow = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'addFloatingWindow',
        value: create(AddFloatingWindowCommandSchema, {
          windowId: 'fw-1',
          workspaceId: 'ws-1',
          rootNodeId: 'fw-root',
          x: 10,
          y: 20,
          width: 400,
          height: 300,
          opacity: 1,
        }),
      },
    }))!
    const moved = applyLayoutCommand(withWindow, create(LayoutCommandSchema, {
      kind: {
        case: 'updateFloatingWindow',
        value: create(UpdateFloatingWindowCommandSchema, {
          windowId: 'fw-1',
          workspaceId: 'ws-2',
          opacity: 0.8,
        }),
      },
    }))!
    expect(moved.floatingWindows['fw-1']?.workspaceId).toBe('ws-2')
    expect(moved.nodes['fw-root']?.workspaceId).toBe('ws-2')

    const nonEmpty: LayoutState = {
      ...moved,
      tabs: {
        ...moved.tabs,
        'fw-tab': makeLayoutTab({
          tabId: 'fw-tab',
          tabType: TabType.TERMINAL,
          workspaceId: 'ws-2',
          tileId: 'fw-root',
          position: 'n',
        }),
      },
    }
    const blocked = applyLayoutCommand(nonEmpty, create(LayoutCommandSchema, {
      kind: {
        case: 'updateFloatingWindow',
        value: create(UpdateFloatingWindowCommandSchema, {
          windowId: 'fw-1',
          workspaceId: 'ws-1',
        }),
      },
    }))!
    expect(blocked).toBe(nonEmpty)

    const closed = applyLayoutCommand(nonEmpty, create(LayoutCommandSchema, {
      kind: {
        case: 'closeFloatingWindow',
        value: create(CloseFloatingWindowCommandSchema, { windowId: 'fw-1' }),
      },
    }))!
    expect(closed.floatingWindows['fw-1']).toBeUndefined()
    expect(closed.nodes['fw-root']).toBeUndefined()
    expect(closed.tabs['fw-tab']).toBeUndefined()

    // Replaying updateFloatingWindow against a deleted window is a no-op without resurrection.
    const replayedUpdate = applyLayoutCommand(closed, create(LayoutCommandSchema, {
      kind: {
        case: 'updateFloatingWindow',
        value: create(UpdateFloatingWindowCommandSchema, {
          windowId: 'fw-1',
          x: 50,
          y: 60,
          opacity: 0.5,
        }),
      },
    }))!
    expect(replayedUpdate).toBe(closed)
    expect(replayedUpdate.floatingWindows['fw-1']).toBeUndefined()
  })

  it('handles moveTab, reorderTabs, setTabParent, setTabPresentation, closeTabs, and checkout pins', () => {
    let state: LayoutState = {
      ...baseState(),
      tabs: {
        ...baseState().tabs,
        'peer': makeLayoutTab({ tabId: 'peer', parentTabId: 't-1', position: 'n' }),
        't-2': makeLayoutTab({
          tabId: 't-2',
          tabType: TabType.FILE,
          position: 'z',
        }),
      },
    }

    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabParent',
        value: create(SetTabParentCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-2' }),
          expectedParent: { workspaceId: 'ws-1', parentRev: 1n, parentTabId: '' },
          parentTabId: 't-1',
        }),
      },
    }))!
    expect(state.tabs['t-2']?.parentTabId).toBe('t-1')
    expect(state.tabs['t-2']?.parentRev).toBe(2n)

    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabPresentation',
        value: create(SetTabPresentationCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-2' }),
          displayMode: TabDisplayMode.SOURCE,
          fileViewMode: TabFileViewMode.UNIFIED_DIFF,
          fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
          artifactViewMode: TabArtifactViewMode.COMPARE,
        }),
      },
    }))!
    expect(state.tabs['t-2']?.displayMode).toBe(TabDisplayMode.SOURCE)
    expect(state.tabs['t-2']?.fileViewMode).toBe(TabFileViewMode.UNIFIED_DIFF)
    expect(state.tabs['t-2']?.fileDiffBase).toBe(TabFileDiffBase.HEAD_VS_STAGED)
    expect(state.tabs['t-2']?.artifactViewMode).toBe(TabArtifactViewMode.COMPARE)

    const setDiffBase = (fileDiffBase: number) => applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabPresentation',
        value: create(SetTabPresentationCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-2' }),
          fileDiffBase,
        }),
      },
    }))!
    // The Hub rejects an unknown diff base, so the speculative state keeps its value.
    expect(setDiffBase(-1)).toBe(state)
    expect(setDiffBase(5)).toBe(state)
    expect(setDiffBase(TabFileDiffBase.MERGE_BASE_VS_HEAD).tabs['t-2']?.fileDiffBase).toBe(TabFileDiffBase.MERGE_BASE_VS_HEAD)
    const setViewMode = (fileViewMode: number) => applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabPresentation',
        value: create(SetTabPresentationCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-2' }),
          fileViewMode,
        }),
      },
    }))!
    expect(setViewMode(7)).toBe(state)
    expect(setViewMode(TabFileViewMode.MERGE_BASE).tabs['t-2']?.fileViewMode).toBe(TabFileViewMode.MERGE_BASE)
    const cleared = setDiffBase(TabFileDiffBase.UNSPECIFIED)
    expect(cleared.tabs['t-2']?.fileDiffBase).toBeUndefined()
    expect(cleared.tabs['t-2']?.fileViewMode).toBe(TabFileViewMode.UNIFIED_DIFF)

    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'reorderTabs',
        value: create(ReorderTabsCommandSchema, {
          workspaceId: 'ws-1',
          source: { tab: { tabType: TabType.FILE, tabId: 't-2' }, parentTabId: 't-1', parentRev: 2n },
          anchor: { tab: { tabType: TabType.AGENT, tabId: 'peer' }, parentTabId: 't-1', parentRev: 1n },
        }),
      },
    }))!
    expect(state.tabs['t-2']?.position).toBe('g')

    // Cross-workspace move without clearSeparatedParents is a no-op
    const blockedMove = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'moveTab',
        value: create(MoveTabCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-2' }),
          sourceWorkspaceId: 'ws-1',
          sourceTileId: 'root-1',
          targetWorkspaceId: 'ws-2',
          targetTileId: 'root-2',
          clearSeparatedParents: false,
        }),
      },
    }))!
    expect(blockedMove).toBe(state)

    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'moveTab',
        value: create(MoveTabCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-2' }),
          sourceWorkspaceId: 'ws-1',
          sourceTileId: 'root-1',
          targetWorkspaceId: 'ws-2',
          targetTileId: 'root-2',
          clearSeparatedParents: true,
        }),
      },
    }))!
    expect(state.tabs['t-2']?.workspaceId).toBe('ws-2')
    expect(state.tabs['t-2']?.tileId).toBe('root-2')
    expect(state.tabs['t-2']?.parentTabId).toBe('')

    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'closeTabs',
        value: create(CloseTabsCommandSchema, {
          tabs: [
            create(TabIdentSchema, { tabType: TabType.FILE, tabId: 't-2' }),
          ],
        }),
      },
    }))!
    expect(state.tabs['t-2']).toBeUndefined()

    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'addCheckoutPin',
        value: create(AddCheckoutPinCommandSchema, { workspaceId: 'ws-1', workerId: 'w-1', pinId: 'p-1' }),
      },
    }))!
    expect(state.workspaces['ws-1']?.pins).toEqual([
      { pinId: 'p-1', workerId: 'w-1' },
    ])

    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'removeCheckoutPin',
        value: create(RemoveCheckoutPinCommandSchema, { workspaceId: 'ws-1', pinId: 'p-1' }),
      },
    }))!
    expect(state.workspaces['ws-1']?.pins).toEqual([])
  })

  it('rejects mismatched split ratios, duplicate grid cells in rewrite, and closing a direct grid child', () => {
    const splitState = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.HORIZONTAL,
          childAId: 'a',
          childBId: 'b',
        }),
      },
    }))!

    // 3 ratios on a 2-child split must be rejected (no-op).
    const badRatios = applyLayoutCommand(splitState, create(LayoutCommandSchema, {
      kind: {
        case: 'updateSplitRatios',
        value: create(UpdateSplitRatiosCommandSchema, {
          nodeId: 'root-1',
          ratios: [0.2, 0.3, 0.5],
        }),
      },
    }))!
    expect(badRatios).toBe(splitState)

    // Rewrite with mismatched split ratio count must be rejected.
    const initial = baseState()
    const badRewriteSplit = applyLayoutCommand(initial, create(LayoutCommandSchema, {
      kind: {
        case: 'rewriteWorkspaceLayout',
        value: create(RewriteWorkspaceLayoutCommandSchema, {
          workspaceId: 'ws-1',
          nodes: [
            create(LayoutNodeRecordSchema, {
              nodeId: 'root-1',
              workspaceId: 'ws-1',
              kind: NodeKind.SPLIT,
              direction: SplitDirection.HORIZONTAL,
              ratios: [0.2, 0.3, 0.5],
            }),
            create(LayoutNodeRecordSchema, {
              nodeId: 'a',
              workspaceId: 'ws-1',
              kind: NodeKind.LEAF,
              parentId: 'root-1',
              position: 'a',
            }),
            create(LayoutNodeRecordSchema, {
              nodeId: 'b',
              workspaceId: 'ws-1',
              kind: NodeKind.LEAF,
              parentId: 'root-1',
              position: 'b',
            }),
          ],
          tabPlacements: [
            create(TabPlacementTargetSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 't-1' }),
              tileId: 'a',
            }),
          ],
        }),
      },
    }))!
    expect(badRewriteSplit).toBe(initial)

    // Rewrite with duplicate grid cell position "0,0" must be rejected.
    const badRewriteGrid = applyLayoutCommand(initial, create(LayoutCommandSchema, {
      kind: {
        case: 'rewriteWorkspaceLayout',
        value: create(RewriteWorkspaceLayoutCommandSchema, {
          workspaceId: 'ws-1',
          nodes: [
            create(LayoutNodeRecordSchema, {
              nodeId: 'root-1',
              workspaceId: 'ws-1',
              kind: NodeKind.GRID,
              gridRows: 1,
              gridCols: 2,
              rowRatios: [1],
              colRatios: [0.5, 0.5],
            }),
            create(LayoutNodeRecordSchema, {
              nodeId: 'g-a',
              workspaceId: 'ws-1',
              kind: NodeKind.LEAF,
              parentId: 'root-1',
              position: '0,0',
            }),
            create(LayoutNodeRecordSchema, {
              nodeId: 'g-b',
              workspaceId: 'ws-1',
              kind: NodeKind.LEAF,
              parentId: 'root-1',
              position: '0,0',
            }),
          ],
          tabPlacements: [
            create(TabPlacementTargetSchema, {
              tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 't-1' }),
              tileId: 'g-a',
            }),
          ],
        }),
      },
    }))!
    expect(badRewriteGrid).toBe(initial)

    // Closing a direct child of NODE_KIND_GRID must be rejected.
    const gridState = applyLayoutCommand(baseState(), create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: 'root-1',
          rows: 1,
          cols: 2,
          cells: [
            create(GridCellSeedSchema, { nodeId: 'c-0', position: '0,0' }),
            create(GridCellSeedSchema, { nodeId: 'c-1', position: '0,1' }),
          ],
        }),
      },
    }))!
    const badGridClose = applyLayoutCommand(gridState, create(LayoutCommandSchema, {
      kind: {
        case: 'closeTile',
        value: create(CloseTileCommandSchema, { tileId: 'c-0' }),
      },
    }))!
    expect(badGridClose).toBe(gridState)
  })

  it('handles setTabAttentionMode and resets delegated to normal on detach while keeping muted', () => {
    const base = baseState()
    let state: LayoutState = {
      ...base,
      tabs: {
        ...base.tabs,
        'c-del': {
          tabType: TabType.AGENT,
          tabId: 'c-del',
          workspaceId: 'ws-1',
          tileId: 'root-1',
          workerId: 'w-1',
          position: 'p',
          pinned: false,
          parentTabId: 't-1',
          createdRev: 0n,
          parentRev: 1n,
          nativeRootAgentId: '',
          attentionMode: TabAttentionMode.NORMAL,
        },
        'c-mut': {
          tabType: TabType.TERMINAL,
          tabId: 'c-mut',
          workspaceId: 'ws-1',
          tileId: 'root-1',
          workerId: 'w-1',
          position: 'q',
          pinned: false,
          parentTabId: 't-1',
          createdRev: 0n,
          parentRev: 1n,
          nativeRootAgentId: '',
          attentionMode: TabAttentionMode.MUTED,
        },
        'n-1': {
          tabType: TabType.AGENT,
          tabId: 'n-1',
          workspaceId: 'ws-1',
          tileId: 'root-1',
          workerId: 'w-1',
          position: 'r',
          pinned: false,
          parentTabId: '',
          createdRev: 0n,
          parentRev: 0n,
          nativeRootAgentId: 't-1',
          attentionMode: TabAttentionMode.NORMAL,
        },
      },
    }

    // Top-level and native subagent reject DELEGATED.
    expect(applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabAttentionMode',
        value: create(SetTabAttentionModeCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 't-1' }),
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      },
    }))).toBe(state)
    expect(applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabAttentionMode',
        value: create(SetTabAttentionModeCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'n-1' }),
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      },
    }))).toBe(state)

    // Ordinary child accepts DELEGATED.
    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabAttentionMode',
        value: create(SetTabAttentionModeCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'c-del' }),
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      },
    }))!
    expect(state.tabs['c-del']?.attentionMode).toBe(TabAttentionMode.DELEGATED)

    // Detaching via setTabParent resets DELEGATED -> NORMAL and preserves MUTED.
    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabParent',
        value: create(SetTabParentCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'c-del' }),
          expectedParent: { workspaceId: 'ws-1', parentRev: 1n, parentTabId: 't-1' },
          parentTabId: '',
        }),
      },
    }))!
    expect(state.tabs['c-del']?.attentionMode).toBe(TabAttentionMode.NORMAL)

    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'setTabParent',
        value: create(SetTabParentCommandSchema, {
          tab: create(TabIdentSchema, { tabType: TabType.TERMINAL, tabId: 'c-mut' }),
          expectedParent: { workspaceId: 'ws-1', parentRev: 1n, parentTabId: 't-1' },
          parentTabId: '',
        }),
      },
    }))!
    expect(state.tabs['c-mut']?.attentionMode).toBe(TabAttentionMode.MUTED)
  })
})

describe('setTabPinned', () => {
  it('pins, stays idempotent with a fresh state ref, and unpins with boundary positions', () => {
    const base = baseState()
    let state: LayoutState = {
      ...base,
      tabs: {
        't-1': { ...base.tabs['t-1']!, position: 'a', pinned: false },
        't-2': { ...base.tabs['t-1']!, tabId: 't-2', position: 'b', pinned: false },
        't-3': { ...base.tabs['t-1']!, tabId: 't-3', position: 'c', pinned: false },
        't-4': { ...base.tabs['t-1']!, tabId: 't-4', position: 'd', pinned: false },
      },
    }

    const setPin = (s: LayoutState, tabId: string, pinned: boolean, tabType = TabType.AGENT) =>
      applyLayoutCommand(s, create(LayoutCommandSchema, {
        kind: {
          case: 'setTabPinned',
          value: create(SetTabPinnedCommandSchema, {
            tab: create(TabIdentSchema, { tabType, tabId }),
            pinned,
          }),
        },
      }))!

    // Pin t-3 then t-1: pinned tail appends at first(), then after(first()).
    state = setPin(state, 't-3', true)
    expect(state.tabs['t-3']?.pinned).toBe(true)
    expect(state.tabs['t-3']?.position).toBe('n')

    state = setPin(state, 't-1', true)
    expect(state.tabs['t-1']?.pinned).toBe(true)
    expect(state.tabs['t-1']?.position).toBe('o')

    // Idempotent re-pin returns a fresh state object and keeps position unchanged.
    const repinned = setPin(state, 't-1', true)
    expect(repinned).not.toBe(state)
    expect(repinned.tabs['t-1']?.pinned).toBe(true)
    expect(repinned.tabs['t-1']?.position).toBe('o')
    // t-3 is not the last pinned tab, and t-4 is not the first unpinned one, so a
    // new calculation would move them.
    expect(setPin(state, 't-3', true).tabs['t-3']?.position).toBe('n')
    expect(setPin(state, 't-4', false).tabs['t-4']?.position).toBe(state.tabs['t-4']?.position)
    state = repinned

    // Unpin t-3. The lowest unpinned position is 'b', so t-3 lands before it, at mid('', 'b') === 'an'.
    state = setPin(state, 't-3', false)
    expect(state.tabs['t-3']?.pinned).toBe(false)
    expect(state.tabs['t-3']?.position).toBe('an')

    // Sole tab unpin lands at lexoFirst() ('n').
    const solePinned: LayoutState = {
      ...base,
      tabs: {
        'p-1': { ...base.tabs['t-1']!, tabId: 'p-1', position: 'zz', pinned: true },
      },
    }
    const unpinnedSole = setPin(solePinned, 'p-1', false)
    expect(unpinnedSole.tabs['p-1']?.pinned).toBe(false)
    expect(unpinnedSole.tabs['p-1']?.position).toBe('n')

    // A command that states no tab type identifies the tab by its ID alone.
    expect(setPin(state, 't-1', false, TabType.UNSPECIFIED).tabs['t-1']?.pinned).toBe(false)

    // Invalid tab type or missing tab is rejected (no-op).
    expect(setPin(state, 'missing', true)).toBe(state)
    expect(setPin(state, 't-1', false, TabType.TERMINAL)).toBe(state)
  })

  it('rejects closing pinned tabs and off-tile pinned native views across all closing commands', () => {
    const base = baseState()
    let state = applyLayoutCommand(base, create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root-1',
          direction: SplitDirection.HORIZONTAL,
          childAId: 'tile-a',
          childBId: 'tile-b',
        }),
      },
    }))!
    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: 'tile-b',
          rows: 1,
          cols: 2,
          cells: [
            create(GridCellSeedSchema, { nodeId: 'cell-0', position: '0,0' }),
            create(GridCellSeedSchema, { nodeId: 'cell-1', position: '0,1' }),
          ],
        }),
      },
    }))!
    state = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'addFloatingWindow',
        value: create(AddFloatingWindowCommandSchema, {
          windowId: 'fw-1',
          workspaceId: 'ws-1',
          rootNodeId: 'fw-root',
          x: 10,
          y: 10,
          width: 400,
          height: 300,
          opacity: 1,
        }),
      },
    }))!
    state = {
      ...state,
      tabs: {
        'root-agent': makeLayoutTab({
          tabId: 'root-agent',
          tileId: 'tile-a',
          position: 'a',
        }),
        'off-tile-native': makeLayoutTab({
          tabId: 'off-tile-native',
          tileId: 'cell-0',
          position: 'a',
          pinned: true,
          nativeRootAgentId: 'root-agent',
        }),
        'fw-pinned': makeLayoutTab({
          tabId: 'fw-pinned',
          tabType: TabType.TERMINAL,
          tileId: 'fw-root',
          position: 'a',
          pinned: true,
        }),
      },
    }

    // CloseTabs on unpinned root-agent rejected because off-tile-native is pinned.
    expect(applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'closeTabs',
        value: create(CloseTabsCommandSchema, {
          tabs: [create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'root-agent' })],
        }),
      },
    }))).toBe(state)

    // Non-migrating CloseTile on tile-a rejected because root-agent owns pinned off-tile-native.
    expect(applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'closeTile',
        value: create(CloseTileCommandSchema, { tileId: 'tile-a' }),
      },
    }))).toBe(state)

    // Non-migrating ReplaceGridWithLeaf on tile-b rejected because cell-0 holds pinned off-tile-native.
    expect(applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'replaceGridWithLeaf',
        value: create(ReplaceGridWithLeafCommandSchema, {
          gridNodeId: 'tile-b',
          replacementLeafId: 'rep-b',
        }),
      },
    }))).toBe(state)

    // CloseFloatingWindow rejected because fw-root holds fw-pinned.
    expect(applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'closeFloatingWindow',
        value: create(CloseFloatingWindowCommandSchema, { windowId: 'fw-1' }),
      },
    }))).toBe(state)

    // Migrating ReplaceGridWithLeaf succeeds and preserves pinned state.
    const migrated = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'replaceGridWithLeaf',
        value: create(ReplaceGridWithLeafCommandSchema, {
          gridNodeId: 'tile-b',
          replacementLeafId: 'rep-b',
          migrateTabsToLeafId: 'rep-b',
        }),
      },
    }))!
    expect(migrated).not.toBe(state)
    expect(migrated.tabs['off-tile-native']?.tileId).toBe('rep-b')
    expect(migrated.tabs['off-tile-native']?.pinned).toBe(true)
  })

  it('rejects moveLocation without inventory when a saved rank worker has no root tabs or pins', () => {
    const locA = new Uint8Array(32).fill(1)
    const locB = new Uint8Array(32).fill(2)
    const state: LayoutState = {
      ...baseState(),
      workspaces: {
        ...baseState().workspaces,
        'ws-1': {
          workspaceId: 'ws-1',
          rootNodeId: 'root-1',
          pins: [],
          locationsArranged: true,
          locationRanks: [
            { workerId: 'w-present', locationId: locA },
            { workerId: 'w-absent', locationId: locB },
          ],
        },
      },
      tabs: {
        't-1': makeLayoutTab({ tabId: 't-1', tileId: 'root-1', workerId: 'w-present', position: 'n' }),
      },
    }
    const next = applyLayoutCommand(state, create(LayoutCommandSchema, {
      kind: {
        case: 'moveLocation',
        value: create(MoveLocationCommandSchema, {
          workspaceId: 'ws-1',
          locationId: locB,
          anchorLocationId: locA,
          after: false,
          movableLocationIds: [locA, locB],
        }),
      },
    }))
    expect(next).toBe(state)
  })
})
