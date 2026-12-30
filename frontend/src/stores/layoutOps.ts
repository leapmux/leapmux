import type { DraftTabStore } from './draftTabs.store'
import type { TilePlacement } from './tilePlacement'
import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutBridge, LayoutCommandOutcome } from '~/lib/layout'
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

export interface SubmitLayoutOpts {
  drafts?: DraftTabStore | undefined
  onSettled?: ((outcome: LayoutCommandOutcome) => void) | undefined
}

/** Keep layout focus and draft content on the original tile until the Hub confirms the structural change. */
export function submitLayout(
  bridge: LayoutBridge,
  cmd: LayoutCommand,
  placement: TilePlacement | undefined,
  moves: ReadonlyMap<string, string>,
  opts?: SubmitLayoutOpts,
): void {
  const drafts = opts?.drafts
  const onSettled = opts?.onSettled
  if (!placement || !moves.size) {
    if (onSettled || cmd.kind.case === 'addFloatingWindow') {
      void bridge.commit(cmd, {
        reportRejection: true,
        retryOnceOnUnknown: true,
        requeueOnBootChange: false,
        ...(onSettled && { onSettled }),
      })
    }
    else {
      bridge.enqueue(cmd)
    }
    return
  }
  const generation = drafts?.generation()
  const options = placement.bind(moves, (outcome, effects) => {
    if (drafts && drafts.generation() === generation && outcome.kind === 'committed') {
      const actual = (cmd.kind.case === 'closeTile' || cmd.kind.case === 'addFloatingWindow' || cmd.kind.case === 'moveTabsAndClose') && effects
        ? effects.promotions.map(p => [p.fromTileId, p.toTileId] as const)
        : moves
      for (const [from, to] of actual)
        drafts.remapConfirmed(from, to)
    }
    onSettled?.(outcome)
  })
  batch(() => void bridge.commit(cmd, options))
}

export function emitSplitTile(
  bridge: LayoutBridge,
  parentTileId: string,
  direction: 'horizontal' | 'vertical',
  placement?: TilePlacement,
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
    submitLayout(bridge, cmd, placement, new Map([
      [parentTileId, childA],
    ]), { drafts })
    return { childA, childB }
  }, null)
}

export function emitMakeGrid(
  bridge: LayoutBridge,
  parentTileId: string,
  rows: number,
  cols: number,
  placement?: TilePlacement,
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
    submitLayout(bridge, cmd, placement, dest
      ? new Map([
          [parentTileId, dest],
        ])
      : new Map(), { drafts })
    return { gridId: parentTileId, cellTileIds: cellIds }
  }, null)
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
