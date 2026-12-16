import type { DraftTabStore } from './draftTabs.store'
import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutBridge } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { batch } from 'solid-js'
import { SplitDirection } from '~/generated/proto/leapmux/v1/common_pb'
import {
  GridCellSeedSchema,
  LayoutCommandSchema,
  MakeGridCommandSchema,
  SplitTileCommandSchema,
  UpdateGridRatiosCommandSchema,
  UpdateSplitRatiosCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { equalRatios, withLayoutBridgeAndState } from '~/lib/layout'
import { generateId } from '~/lib/sync/id'
import { buildCloseTileCommand, buildReplaceGridWithLeafCommand } from './tileOps'

/**
 * Move local draft tabs in the same reactive update as the speculative layout.
 * Restores previous draft tile bindings if the command does not commit
 * (`rejected`, `unknown`, or thrown error).
 */
export function submitLayout(
  bridge: LayoutBridge,
  cmd: LayoutCommand,
  drafts: DraftTabStore | undefined,
  moves: ReadonlyMap<string, string>,
): void {
  if (!drafts?.all().some(d => moves.has(d.tileId))) {
    bridge.enqueue(cmd)
    return
  }
  batch(() => {
    const undo = Array.from(moves, ([from, to]) => drafts.remap(from, to))
    const restore = () => batch(() => undo.toReversed().forEach(revert => revert()))
    try {
      void bridge.commit(cmd, { reportRejection: true }).then((outcome) => {
        if (outcome.kind !== 'committed')
          restore()
      }, restore)
    }
    catch (error) {
      restore()
      throw error
    }
  })
}

export function remapRemovedNodes(removedNodeIds: readonly string[], destination: string): Map<string, string> {
  const moves = new Map<string, string>()
  for (const nodeId of removedNodeIds)
    moves.set(nodeId, destination)
  return moves
}

export function emitSplitTile(
  bridge: LayoutBridge,
  parentTileId: string,
  direction: 'horizontal' | 'vertical',
  drafts?: DraftTabStore,
): { childA: string, childB: string } | null {
  return withLayoutBridgeAndState(bridge, () => {
    const childA = generateId()
    const childB = generateId()
    const dir = direction === 'horizontal'
      ? SplitDirection.HORIZONTAL
      : SplitDirection.VERTICAL
    const cmd = create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: parentTileId,
          direction: dir,
          childAId: childA,
          childBId: childB,
          ratios: [0.5, 0.5],
        }),
      },
    })
    submitLayout(bridge, cmd, drafts, new Map([
      [parentTileId, childA],
    ]))
    return { childA, childB }
  }, null)
}

export function emitMakeGrid(
  bridge: LayoutBridge,
  parentTileId: string,
  rows: number,
  cols: number,
  drafts?: DraftTabStore,
): { gridId: string, cellTileIds: string[] } | null {
  return withLayoutBridgeAndState(bridge, () => {
    const cellIds: string[] = []
    const cells = []
    for (let r = 0; r < rows; r++) {
      for (let c = 0; c < cols; c++) {
        const cellId = generateId()
        cellIds.push(cellId)
        cells.push(create(GridCellSeedSchema, { nodeId: cellId, position: `${r},${c}` }))
      }
    }
    const cmd = create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: parentTileId,
          rows,
          cols,
          cells,
          rowRatios: equalRatios(rows),
          colRatios: equalRatios(cols),
        }),
      },
    })
    const dest = cellIds[0]
    submitLayout(bridge, cmd, drafts, dest
      ? new Map([
          [parentTileId, dest],
        ])
      : new Map())
    return { gridId: parentTileId, cellTileIds: cellIds }
  }, null)
}

export function emitCloseTile(bridge: LayoutBridge, tileId: string, drafts?: DraftTabStore): void {
  withLayoutBridgeAndState(bridge, (state) => {
    const moves = new Map<string, string>()
    const cmd = buildCloseTileCommand(state, tileId, { promoted: moves })
    submitLayout(bridge, cmd, drafts, moves)
  }, undefined as void)
}

export function emitUpdateRatios(bridge: LayoutBridge, splitId: string, ratios: number[]): boolean {
  bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'updateSplitRatios',
      value: create(UpdateSplitRatiosCommandSchema, {
        nodeId: splitId,
        ratios,
      }),
    },
  }), { coalesceKey: `split-ratios:${splitId}` })
  return true
}

export function emitUpdateGridRatios(
  bridge: LayoutBridge,
  gridId: string,
  axis: 'row' | 'col',
  ratios: number[],
): boolean {
  bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'updateGridRatios',
      value: create(UpdateGridRatiosCommandSchema, {
        nodeId: gridId,
        ...(axis === 'row'
          ? { rowRatios: ratios }
          : { colRatios: ratios }),
      }),
    },
  }), { coalesceKey: `grid-ratios:${gridId}:${axis}` })
  return true
}

export function emitReplaceGridWithLeaf(bridge: LayoutBridge, gridId: string, drafts?: DraftTabStore): string | null {
  return withLayoutBridgeAndState(bridge, (state) => {
    const { command, survivingLeafId, removedNodeIds } = buildReplaceGridWithLeafCommand(state, gridId, {
      migrateTabs: true,
    })
    submitLayout(bridge, command, drafts, remapRemovedNodes(removedNodeIds, survivingLeafId))
    return survivingLeafId
  }, null)
}
