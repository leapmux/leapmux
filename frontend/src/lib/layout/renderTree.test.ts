import type { RenderTree } from './project'
import { describe, expect, it } from 'vitest'
import { SplitDirection } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { renderTreeToLocal, sharedTrees } from './renderTree'

describe('renderTreeToLocal', () => {
  it('returns null for undefined or empty nodeId', () => {
    expect(renderTreeToLocal(undefined, sharedTrees)).toBeNull()
    expect(renderTreeToLocal({
      nodeId: '',
      kind: NodeKind.LEAF,
      direction: 0,
      ratios: [],
      rows: 0,
      cols: 0,
      rowRatios: [],
      colRatios: [],
      children: [],
    }, sharedTrees)).toBeNull()
  })

  it('converts split and grid trees and caches identity per WeakMap cache', () => {
    const rt: RenderTree = {
      nodeId: 'root',
      kind: NodeKind.SPLIT,
      direction: SplitDirection.VERTICAL,
      ratios: [0.4, 0.6],
      rows: 0,
      cols: 0,
      rowRatios: [],
      colRatios: [],
      children: [
        {
          nodeId: 'leaf-a',
          kind: NodeKind.LEAF,
          direction: 0,
          ratios: [],
          rows: 0,
          cols: 0,
          rowRatios: [],
          colRatios: [],
          children: [],
        },
        {
          nodeId: 'grid-b',
          kind: NodeKind.GRID,
          direction: 0,
          ratios: [],
          rows: 1,
          cols: 2,
          rowRatios: [1],
          colRatios: [0.5, 0.5],
          children: [
            {
              nodeId: 'cell-0',
              kind: NodeKind.LEAF,
              direction: 0,
              ratios: [],
              rows: 0,
              cols: 0,
              rowRatios: [],
              colRatios: [],
              children: [],
            },
            {
              nodeId: '',
              kind: NodeKind.LEAF,
              direction: 0,
              ratios: [],
              rows: 0,
              cols: 0,
              rowRatios: [],
              colRatios: [],
              children: [],
            },
          ],
        },
      ],
    }

    const first = renderTreeToLocal(rt, sharedTrees)
    const second = renderTreeToLocal(rt, sharedTrees)
    const privateCache = new WeakMap<RenderTree, ReturnType<typeof renderTreeToLocal> & object>()
    const isolated = renderTreeToLocal(rt, privateCache)

    expect(first).toBe(second)
    expect(isolated).not.toBe(first)
    expect(first).toEqual({
      type: 'split',
      id: 'root',
      direction: 'vertical',
      ratios: [0.4, 0.6],
      children: [
        { type: 'leaf', id: 'leaf-a' },
        {
          type: 'grid',
          id: 'grid-b',
          rows: 1,
          cols: 2,
          rowRatios: [1],
          colRatios: [0.5, 0.5],
          cells: [
            { type: 'leaf', id: 'cell-0' },
            { type: 'leaf', id: '__empty_grid-b_1' },
          ],
        },
      ],
    })
  })
})
