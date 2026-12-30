import type { RenderTree } from '~/lib/layout'
import { expect, it } from 'vitest'
import { SplitDirection } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { tabDestinations } from './tabDestinations'

function node(nodeId: string, kind = NodeKind.LEAF, ...children: RenderTree[]): RenderTree {
  return { nodeId, kind, direction: SplitDirection.VERTICAL, rows: 1, cols: 2, rowRatios: [], colRatios: [], ratios: [], children }
}

it('distinguishes nested destinations with the same title when docking from a floating window', () => {
  const nested = node('split', NodeKind.SPLIT, node('first'), node('second'), node('third'))
  const grid = node('grid', NodeKind.GRID, node('a'), node('b'), nested, node('d'))
  const workspace = {
    workspaceId: 'ws',
    mainTree: node('main'),
    floatingWindows: [{ windowId: 'window', innerTree: { ...grid, rows: 2 }, x: 0, y: 0, width: 1, height: 1, opacity: 1 }],
  }
  const choices = tabDestinations(workspace, 'second', () => 'Shell')
  expect(choices.map(({ tileId, label }) => [tileId, label])).toEqual([
    ['main', 'Main tile'],
    ['a', 'Floating window 1 · Row 1, column 1'],
    ['b', 'Floating window 1 · Row 1, column 2'],
    ['first', 'Floating window 1 · Row 2, column 1 · Tile 1'],
    ['third', 'Floating window 1 · Row 2, column 1 · Tile 3'],
    ['d', 'Floating window 1 · Row 2, column 2'],
  ])
})

it('excludes the source and distinguishes empty cells, split tiles and floating windows', () => {
  const mainTree = node('root', NodeKind.SPLIT, node('left'), node('right'))
  const innerTree = node('grid', NodeKind.GRID, node('a'), node('b'))
  const workspace = { workspaceId: 'ws', mainTree, floatingWindows: [{ windowId: 'window', innerTree, x: 0, y: 0, width: 1, height: 1, opacity: 1 }] }
  expect(tabDestinations(workspace, 'left', id => id === 'right' ? 'Tests' : undefined)).toEqual([
    { tileId: 'right', label: 'Right tile', detail: 'Tests' },
    { tileId: 'a', label: 'Floating window 1 · Row 1, column 1', detail: 'Empty' },
    { tileId: 'b', label: 'Floating window 1 · Row 1, column 2', detail: 'Empty' },
  ])
  const stacked = { ...mainTree, direction: SplitDirection.HORIZONTAL }
  expect(tabDestinations({ ...workspace, mainTree: stacked, floatingWindows: [] }, 'left', () => undefined)).toEqual([
    { tileId: 'right', label: 'Bottom tile', detail: 'Empty' },
  ])
  expect(tabDestinations({ ...workspace, mainTree: node('only'), floatingWindows: [] }, 'only', () => undefined)).toEqual([])
})
