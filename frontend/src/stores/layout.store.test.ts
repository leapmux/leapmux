import type { GridNode, LayoutNodeLocal, LeafNode, SplitNode, SplitOrientation, TilePredicates } from '~/stores/layout.store'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { LayoutCommandRejectedSchema, LayoutCommandRejectionReason } from '~/generated/proto/leapmux/v1/layout_pb'
import {
  buildTilePredicateMap,
  createLayoutStore,
  findGridById,
  findHeirTileId,
  getAllTileIds,
  MAX_DEPTH,
  sameLayoutNode,
} from '~/stores/layout.store'
import { seedWorkspace, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { projectionMemo } from '~/test-support/tabStores'
import { createDraftTabStore } from './draftTabs.store'
import { createTilePlacement } from './tilePlacement'

// Pure-utility tests for the surviving exports of `~/stores/layout.store`.
// The legacy local-tree mutators (`splitTileInTree`, `makeGridInTree`,
// `optimize`, `replaceNode`, `removeNode`, `replaceGridById`,
// `addSiblingInSameDirectionSplit`, `applyGridRatios`, `applySplitRatios`,
// `planCloseTile`, etc.) were deleted as part of the projection-driven
// CRDT migration; their tests went with them. Behavioural coverage of the
// new store lives in `src/stores/layout.store.layout.test.ts`.

// --- Helpers ---

function leaf(id: string): LeafNode {
  return { type: 'leaf', id }
}

function split(
  id: string,
  direction: SplitOrientation,
  ratios: number[],
  ...children: LayoutNodeLocal[]
): SplitNode {
  return {
    type: 'split',
    id,
    direction,
    ratios,
    children,
  }
}

function grid(
  id: string,
  rows: number,
  cols: number,
  rowRatios: number[],
  colRatios: number[],
  ...cells: LayoutNodeLocal[]
): GridNode {
  return {
    type: 'grid',
    id,
    rows,
    cols,
    rowRatios,
    colRatios,
    cells,
  }
}

function equalRatios(n: number): number[] {
  return (Array.from({ length: n }) as number[]).fill(1 / n)
}

// --- getAllTileIds ---

describe('getAllTileIds', () => {
  it('returns single id for leaf', () => {
    expect(getAllTileIds(leaf('A'))).toEqual(['A'])
  })

  it('returns all leaf ids from a split', () => {
    const node = split('s1', 'horizontal', [0.33, 0.34, 0.33], leaf('A'), leaf('B'), leaf('C'))
    expect(getAllTileIds(node)).toEqual(['A', 'B', 'C'])
  })

  it('returns all leaf ids from nested splits', () => {
    const inner = split('s2', 'vertical', [0.5, 0.5], leaf('B'), leaf('C'))
    const node = split('s1', 'horizontal', [0.5, 0.5], leaf('A'), inner)
    expect(getAllTileIds(node)).toEqual(['A', 'B', 'C'])
  })

  it('walks into grid cells', () => {
    const g = grid('g1', 2, 2, equalRatios(2), equalRatios(2), leaf('A'), leaf('B'), leaf('C'), leaf('D'))
    expect(getAllTileIds(g).sort()).toEqual(['A', 'B', 'C', 'D'])
  })

  it('walks into grids nested in splits and grids', () => {
    const innerGrid = grid('g2', 1, 2, [1.0], equalRatios(2), leaf('X'), leaf('Y'))
    const outer = split('s1', 'horizontal', [0.5, 0.5], leaf('A'), grid('g1', 1, 2, [1.0], equalRatios(2), innerGrid, leaf('Z')))
    expect(getAllTileIds(outer).sort()).toEqual(['A', 'X', 'Y', 'Z'])
  })
})

// --- findHeirTileId ---

describe('findHeirTileId', () => {
  it('returns null for a single-leaf root', () => {
    expect(findHeirTileId(leaf('A'), 'A')).toBeNull()
  })

  it('returns null when the closing tile is not in the tree', () => {
    expect(findHeirTileId(leaf('A'), 'missing')).toBeNull()
  })

  it('returns the surviving sibling in a 2-tile split (close right)', () => {
    const root = split('s1', 'horizontal', [0.5, 0.5], leaf('A'), leaf('B'))
    expect(findHeirTileId(root, 'B')).toBe('A')
  })

  it('returns the surviving sibling in a 2-tile split (close left)', () => {
    const root = split('s1', 'horizontal', [0.5, 0.5], leaf('A'), leaf('B'))
    expect(findHeirTileId(root, 'A')).toBe('B')
  })

  it('prefers the left/upper sibling when there are neighbors on both sides', () => {
    const root = split('s1', 'horizontal', equalRatios(3), leaf('A'), leaf('B'), leaf('C'))
    expect(findHeirTileId(root, 'B')).toBe('A')
  })

  it('falls back to the right neighbor when the closing tile is the leftmost', () => {
    const root = split('s1', 'horizontal', equalRatios(3), leaf('A'), leaf('B'), leaf('C'))
    expect(findHeirTileId(root, 'A')).toBe('B')
  })

  it('descends into adjacent subtree to pick the first leaf', () => {
    const inner = split('s2', 'vertical', [0.5, 0.5], leaf('B1'), leaf('B2'))
    const root = split('s1', 'horizontal', [0.5, 0.5], inner, leaf('C'))
    expect(findHeirTileId(root, 'C')).toBe('B1')
  })

  it('walks up past a single-child ancestor to find a sibling', () => {
    const innerSplit = split('s2', 'horizontal', [1], leaf('A'))
    const root = split('s1', 'horizontal', [0.5, 0.5], innerSplit, leaf('B'))
    expect(findHeirTileId(root, 'A')).toBe('B')
  })

  it('finds a sibling cell within a grid', () => {
    const root = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), leaf('B'))
    expect(findHeirTileId(root, 'A')).toBe('B')
    expect(findHeirTileId(root, 'B')).toBe('A')
  })

  it('walks out of a grid cell to a split sibling when the cell has no internal neighbor', () => {
    const innerGrid = grid('g1', 1, 1, [1], [1], leaf('A'))
    const root = split('s1', 'horizontal', [0.5, 0.5], innerGrid, leaf('B'))
    expect(findHeirTileId(root, 'A')).toBe('B')
  })
})

// --- findGridById ---

describe('findGridById', () => {
  it('returns null when no grid matches', () => {
    expect(findGridById(leaf('A'), 'g1')).toBeNull()
  })

  it('returns the matching grid', () => {
    const g = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), leaf('B'))
    expect(findGridById(g, 'g1')).toBe(g)
  })

  it('descends into splits to find a grid', () => {
    const g = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), leaf('B'))
    const root = split('s1', 'horizontal', [0.5, 0.5], leaf('X'), g)
    expect(findGridById(root, 'g1')).toBe(g)
  })

  it('descends into grids to find a nested grid', () => {
    const inner = grid('g2', 1, 1, [1], [1], leaf('A'))
    const outer = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('B'), inner)
    expect(findGridById(outer, 'g2')).toBe(inner)
  })
})

// --- buildTilePredicateMap ---

describe('buildTilePredicateMap', () => {
  it('single leaf: closeMode=none for kind=\'main\'', () => {
    const root = leaf('A')
    const map = buildTilePredicateMap(root, 'main')
    expect(map.get('A')).toEqual({
      closeMode: { kind: 'none' },
      canSplit: true,
      canMakeGrid: true,
    })
  })

  it('single leaf: closeMode=none for kind=\'floating\' too — the window chrome owns close', () => {
    const root = leaf('A')
    const map = buildTilePredicateMap(root, 'floating')
    expect(map.get('A')).toEqual({
      closeMode: { kind: 'none' },
      canSplit: true,
      canMakeGrid: true,
    })
  })

  it('grid anchor leaf carries the grid id in closeMode', () => {
    const root = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), leaf('ANCHOR'))
    const map = buildTilePredicateMap(root, 'main')
    expect(map.get('ANCHOR')!.closeMode).toEqual({ kind: 'grid', gridId: 'g1' })
    expect(map.get('A')!.closeMode.kind).not.toBe('grid')
  })

  it('nested grids: anchor leaf carries the innermost grid id', () => {
    const innerGrid = grid('g2', 1, 2, [1], [0.5, 0.5], leaf('IL'), leaf('IR'))
    const outerGrid = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), innerGrid)
    const map = buildTilePredicateMap(outerGrid, 'main')
    expect(map.get('IR')!.closeMode).toEqual({ kind: 'grid', gridId: 'g2' })
  })

  it('grid id threads through a split inside the anchor cell', () => {
    const root = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), split('s1', 'vertical', [0.5, 0.5], leaf('L'), leaf('R')))
    const map = buildTilePredicateMap(root, 'main')
    expect(map.get('R')!.closeMode).toEqual({ kind: 'grid', gridId: 'g1' })
    expect(map.get('L')!.closeMode.kind).not.toBe('grid')
  })

  it('flips canSplit/canMakeGrid at MAX_DEPTH for kind=\'main\'', () => {
    let node: LayoutNodeLocal = leaf('deep')
    for (let i = 0; i < MAX_DEPTH; i++)
      node = split(`s${i}`, 'horizontal', [0.5, 0.5], leaf(`sib${i}`), node)
    const map = buildTilePredicateMap(node, 'main')
    expect(map.get('deep')).toMatchObject({ canSplit: false, canMakeGrid: false })
    expect(map.get('sib0')).toMatchObject({ canSplit: false, canMakeGrid: false })
    expect(map.get(`sib${MAX_DEPTH - 1}`)).toMatchObject({ canSplit: true, canMakeGrid: true })
  })

  it('kind=\'floating\': every leaf is splittable regardless of depth', () => {
    let node: LayoutNodeLocal = leaf('deep')
    for (let i = 0; i < MAX_DEPTH + 2; i++)
      node = split(`s${i}`, 'horizontal', [0.5, 0.5], leaf(`sib${i}`), node)
    const map = buildTilePredicateMap(node, 'floating')
    expect(map.get('deep')).toMatchObject({ canSplit: true, canMakeGrid: true })
  })

  it('grid cells: only the (0, lastCol) anchor cell gets closeMode=grid; others get none', () => {
    const root = grid('g1', 2, 3, [0.5, 0.5], [1 / 3, 1 / 3, 1 / 3], leaf('A'), leaf('B'), leaf('ANCHOR'), leaf('D'), leaf('E'), leaf('F'))
    const map = buildTilePredicateMap(root, 'main')
    expect(map.get('ANCHOR')!.closeMode.kind).toBe('grid')
    for (const id of ['A', 'B', 'D', 'E', 'F'])
      expect(map.get(id)!.closeMode.kind).toBe('none')
  })

  it('vertical-divider split inside the top-right cell: only the rightmost descendant is the anchor', () => {
    const root = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), split('s1', 'vertical', [0.5, 0.5], leaf('L'), leaf('R')))
    const map = buildTilePredicateMap(root, 'main')
    expect(map.get('R')!.closeMode.kind).toBe('grid')
    expect(map.get('L')!.closeMode.kind).toBe('tile')
    expect(map.get('A')!.closeMode.kind).toBe('none')
  })

  it('horizontal-divider split inside the top-right cell: only the topmost descendant is the anchor', () => {
    const root = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), split('s1', 'horizontal', [0.5, 0.5], leaf('TOP'), leaf('BOT')))
    const map = buildTilePredicateMap(root, 'main')
    expect(map.get('TOP')!.closeMode.kind).toBe('grid')
    expect(map.get('BOT')!.closeMode.kind).toBe('tile')
  })

  it('split inside a NON-anchor cell does not make any descendant an anchor of the outer grid', () => {
    const root = grid('g1', 1, 2, [1], [0.5, 0.5], split('s1', 'horizontal', [0.5, 0.5], leaf('L'), leaf('R')), leaf('ANCHOR'))
    const map = buildTilePredicateMap(root, 'main')
    expect(map.get('ANCHOR')!.closeMode.kind).toBe('grid')
    expect(map.get('L')!.closeMode.kind).toBe('tile')
    expect(map.get('R')!.closeMode.kind).toBe('tile')
  })

  it('nested grids: inner grid\'s top-right leaf is a close anchor', () => {
    const innerGrid = grid('g2', 1, 2, [1], [0.5, 0.5], leaf('IL'), leaf('IR'))
    const outerGrid = grid('g1', 1, 2, [1], [0.5, 0.5], leaf('A'), innerGrid)
    const map = buildTilePredicateMap(outerGrid, 'main')
    expect(map.get('IR')!.closeMode.kind).toBe('grid')
    expect(map.get('IL')!.closeMode.kind).toBe('none')
    expect(map.get('A')!.closeMode.kind).toBe('none')
  })

  it('classifies every leaf in a complex fixture (split-of-grid-of-split + nested grid)', () => {
    const root = split('root', 'vertical', [0.4, 0.6], grid('g1', 2, 2, [0.5, 0.5], [0.5, 0.5], leaf('A1'), split('sNa', 'vertical', [0.5, 0.5], leaf('NaL'), leaf('NaR')), leaf('A3'), leaf('A4')), split('s2', 'horizontal', [0.5, 0.5], leaf('B1'), grid('g2', 1, 2, [1], [0.5, 0.5], leaf('C1'), leaf('C2'))))
    const map = buildTilePredicateMap(root, 'main')
    const expected: Record<string, TilePredicates> = {
      A1: {
        closeMode: { kind: 'none' },
        canSplit: true,
        canMakeGrid: true,
      },
      NaL: {
        closeMode: { kind: 'tile' },
        canSplit: false,
        canMakeGrid: false,
      },
      NaR: {
        closeMode: { kind: 'grid', gridId: 'g1' },
        canSplit: false,
        canMakeGrid: false,
      },
      A3: {
        closeMode: { kind: 'none' },
        canSplit: true,
        canMakeGrid: true,
      },
      A4: {
        closeMode: { kind: 'none' },
        canSplit: true,
        canMakeGrid: true,
      },
      B1: {
        closeMode: { kind: 'tile' },
        canSplit: true,
        canMakeGrid: true,
      },
      C1: {
        closeMode: { kind: 'none' },
        canSplit: false,
        canMakeGrid: false,
      },
      C2: {
        closeMode: { kind: 'grid', gridId: 'g2' },
        canSplit: false,
        canMakeGrid: false,
      },
    }
    expect([
      ...map.keys(),
    ].sort()).toEqual(Object.keys(expected).sort())
    for (const [id, want] of Object.entries(expected))
      expect(map.get(id), id).toEqual(want)
  })

  it('produces an entry for every leaf in the tree', () => {
    const root = split('s', 'horizontal', [0.5, 0.5], leaf('A'), grid('g', 2, 2, [0.5, 0.5], [0.5, 0.5], leaf('B'), leaf('C'), leaf('D'), leaf('E')))
    const map = buildTilePredicateMap(root, 'main')
    expect([
      ...map.keys(),
    ].sort()).toEqual(['A', 'B', 'C', 'D', 'E'])
  })
})

/**
 * Structural equality for the projected tree -- the BACKSTOP behind identity.
 *
 * `project()`'s `ProjectionCache` and `renderTreeToLocal`'s memo normally keep
 * an untouched workspace's node identical across a tick, so this returns on its
 * first line. It exists for the case they cannot cover: the uncached
 * `project(state)` these unit tests call.
 *
 * Without either layer a memo over the projection re-propagates on EVERY CRDT
 * tick -- including the ~60/s stream a floating-window drag emits and every
 * remote op in a workspace the user is not looking at. That churn silently
 * defeated `useFocusInvariant`'s `on([focusedTileId, root])` and
 * `TileRenderer`'s per-root predicate memos, both of which document themselves
 * as bounded.
 */
describe('sameLayoutNode', () => {
  it('treats a structurally identical rebuild as equal', () => {
    const a = split('s', 'horizontal', equalRatios(2), leaf('A'), leaf('B'))
    const b = split('s', 'horizontal', equalRatios(2), leaf('A'), leaf('B'))
    expect(a).not.toBe(b)
    expect(sameLayoutNode(a, b)).toBe(true)
  })

  it('is not fooled by a changed ratio', () => {
    const a = split('s', 'horizontal', [0.5, 0.5], leaf('A'), leaf('B'))
    const b = split('s', 'horizontal', [0.7, 0.3], leaf('A'), leaf('B'))
    expect(sameLayoutNode(a, b), 'a real drag must still invalidate').toBe(false)
  })

  it('is not fooled by a renamed, reordered, or added leaf', () => {
    const base = split('s', 'horizontal', equalRatios(2), leaf('A'), leaf('B'))
    expect(sameLayoutNode(base, split('s', 'horizontal', equalRatios(2), leaf('A'), leaf('C')))).toBe(false)
    expect(sameLayoutNode(base, split('s', 'horizontal', equalRatios(2), leaf('B'), leaf('A')))).toBe(false)
    expect(sameLayoutNode(base, split('s', 'horizontal', equalRatios(3), leaf('A'), leaf('B'), leaf('C')))).toBe(false)
  })

  it('distinguishes a changed direction and a changed kind', () => {
    const h = split('s', 'horizontal', equalRatios(2), leaf('A'), leaf('B'))
    const v = split('s', 'vertical', equalRatios(2), leaf('A'), leaf('B'))
    expect(sameLayoutNode(h, v)).toBe(false)
    expect(sameLayoutNode(leaf('A'), split('A', 'horizontal', [], leaf('X')))).toBe(false)
  })

  it('compares grid geometry, not just cells', () => {
    const g = (rows: number, cols: number, rowRatios: number[]) =>
      grid('g', rows, cols, rowRatios, equalRatios(2), leaf('A'), leaf('B'))
    expect(sameLayoutNode(g(1, 2, equalRatios(1)), g(1, 2, equalRatios(1)))).toBe(true)
    expect(sameLayoutNode(g(1, 2, equalRatios(1)), g(2, 1, equalRatios(1)))).toBe(false)
    expect(sameLayoutNode(g(1, 2, [1]), g(1, 2, [0.4]))).toBe(false)
  })

  it('detects a change nested deep in the tree', () => {
    const nest = (inner: string) =>
      split('root', 'horizontal', equalRatios(2), leaf('A'), split('s2', 'vertical', equalRatios(2), leaf('B'), leaf(inner)))
    expect(sameLayoutNode(nest('C'), nest('C'))).toBe(true)
    expect(sameLayoutNode(nest('C'), nest('D'))).toBe(false)
  })
})

describe('local draft layout', () => {
  it('restores a draft on its original leaf when the Hub rejects a split', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const placement = createTilePlacement()
    const drafts = createDraftTabStore({ placement })
    const layout = createLayoutStore({
      getWorkspaceId: () => workspaceId,
      projection: projectionMemo().projection,
      placement,
      drafts,
    })
    layout.setFocusedTile(rootTileId)
    const draft = drafts.openDraft({ workspaceId, tileId: rootTileId })
    harness.onCommit = async () => ({
      kind: 'rejected',
      reason: create(LayoutCommandRejectedSchema, {
        reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
      }),
    })
    layout.splitTile(rootTileId, 'vertical')
    const split = harness.pendingCommands[0]!.kind
    if (split.case !== 'splitTile')
      throw new Error('Expected a pending split.')
    expect(draft.tileId).toBe(rootTileId)
    expect(drafts.effectiveTileId(draft)).toBe(split.value.childAId)
    expect(drafts.selected(split.value.childAId)?.id).toBe(draft.id)
    expect(layout.focusedTileId()).toBe(split.value.childAId)
    expect(layout.hasPendingFocusPlacement()).toBe(true)
    await Promise.resolve()
    expect(harness.pendingCommands).toEqual([])
    expect(draft.tileId).toBe(rootTileId)
    expect(drafts.effectiveTileId(draft)).toBe(rootTileId)
    expect(drafts.selected(rootTileId)?.id).toBe(draft.id)
    expect(layout.focusedTileId()).toBe(rootTileId)
    expect(layout.hasPendingFocusPlacement()).toBe(false)
  }))

  it('projects pending focus independently without a draft store and clears on reset', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const layout = createLayoutStore({
      getWorkspaceId: () => workspaceId,
      projection: projectionMemo().projection,
    })
    layout.setFocusedTile(rootTileId)
    harness.onCommit = async () => ({
      kind: 'rejected',
      reason: create(LayoutCommandRejectedSchema, {
        reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
      }),
    })
    layout.splitTile(rootTileId, 'vertical')
    const split = harness.pendingCommands[0]!.kind
    if (split.case !== 'splitTile')
      throw new Error('Expected a pending split.')
    expect(layout.focusedTileId()).toBe(split.value.childAId)
    expect(layout.hasPendingFocusPlacement()).toBe(true)
    layout.placement.clear()
    expect(layout.focusedTileId()).toBe(rootTileId)
    expect(layout.hasPendingFocusPlacement()).toBe(false)
    await Promise.resolve()
    expect(harness.pendingCommands).toEqual([])
    expect(layout.focusedTileId()).toBe(rootTileId)
  }))

  it('clears shared placement projection for both focus and drafts on account reset', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const placement = createTilePlacement()
    const drafts = createDraftTabStore({ placement })
    const layout = createLayoutStore({
      getWorkspaceId: () => workspaceId,
      projection: projectionMemo().projection,
      placement,
      drafts,
    })
    layout.setFocusedTile(rootTileId)
    const draft = drafts.openDraft({ workspaceId, tileId: rootTileId })
    harness.onCommit = async () => ({
      kind: 'rejected',
      reason: create(LayoutCommandRejectedSchema, {
        reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
      }),
    })
    layout.splitTile(rootTileId, 'horizontal')
    const split = harness.pendingCommands[0]!.kind
    if (split.case !== 'splitTile')
      throw new Error('Expected a pending split.')
    expect(drafts.effectiveTileId(draft)).toBe(split.value.childAId)
    expect(layout.focusedTileId()).toBe(split.value.childAId)
    placement.clear()
    expect(drafts.effectiveTileId(draft)).toBe(rootTileId)
    expect(layout.focusedTileId()).toBe(rootTileId)
    expect(layout.hasPendingFocusPlacement()).toBe(false)
    await Promise.resolve()
  }))

  it('maps to child A and cell zero without emitting a draft operation', () => withTestLayoutBridge(({ workspaceId, rootTileId, submittedCommands }) => {
    const placement = createTilePlacement()
    const drafts = createDraftTabStore({ placement })
    const layout = createLayoutStore({
      getWorkspaceId: () => workspaceId,
      projection: projectionMemo().projection,
      placement,
      drafts,
    })
    const draft = drafts.openDraft({ workspaceId, tileId: rootTileId })
    drafts.edit(draft.id, { prompt: 'private prompt' })
    const second = layout.splitTile(rootTileId, 'horizontal')
    expect(draft.tileId).not.toBe(rootTileId)
    expect(draft.tileId).not.toBe(second)
    const grid = layout.makeGrid(draft.tileId, 2, 2)
    expect(draft.tileId).toBe(grid.cellTileIds[0])
    expect(submittedCommands).toHaveLength(2)
    expect(submittedCommands.map(c => c.kind.case)).toEqual(['splitTile', 'makeGrid'])
  }))

  it('returns each workspace projected root and undefined for unknown or empty ids', () => withTestLayoutBridge((harness) => {
    const { workspaceId, rootTileId } = harness
    const secondWs = 'ws-second'
    const secondRoot = 'tile-second-root'
    seedWorkspace(harness, secondWs, secondRoot)

    const layout = createLayoutStore({
      getWorkspaceId: () => workspaceId,
      projection: projectionMemo().projection,
    })

    expect(layout.rootForWorkspace(workspaceId)).toEqual({ type: 'leaf', id: rootTileId })
    expect(layout.rootForWorkspace(secondWs)).toEqual({ type: 'leaf', id: secondRoot })
    expect(layout.rootForWorkspace('ws-missing')).toBeUndefined()
    expect(layout.rootForWorkspace('')).toBeUndefined()
  }))
})
