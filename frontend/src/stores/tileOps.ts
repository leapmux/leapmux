import type { LayoutCommand, SetTabParentCommand, TabCloseGuard } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutState } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { TabIdentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import {
  CloseFloatingWindowCommandSchema,
  CloseTileCommandSchema,
  LayoutCommandSchema,
  ReplaceGridWithLeafCommandSchema,
  SwapTilesCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import {
  buildChildrenIndex,
  descendantsLeavesFirst,
  findInverseSplitCollapse,
  parentOf,
} from '~/lib/layout'
import { generateId } from '~/lib/sync/id'

export interface StructuralTabClosePayload {
  readonly tabGuards?: readonly TabCloseGuard[]
  readonly expectedPhysicalTabs?: ReadonlyArray<{ tabType: number, tabId: string }>
  readonly enforceExpectedPhysicalTabs?: boolean
  readonly additionalCloseTabs?: ReadonlyArray<{ tabType: number, tabId: string }>
  readonly reparents?: readonly SetTabParentCommand[]
}

/**
 * Computes any sibling -> collapsed-ancestor leaf promotion that Hub's
 * `CloseTileCommand` will perform when closing `tileId`. Used to remap local
 * draft tabs and focus off the collapsed sibling in the same reactive batch.
 */
export function computeTileClosePromotions(
  state: LayoutState,
  tileId: string,
  promoted?: Map<string, string>,
): Map<string, string> {
  const moves = promoted ?? new Map<string, string>()
  const children = buildChildrenIndex(state.nodes)
  const collapse = findInverseSplitCollapse(state.nodes, children, tileId)
  if (collapse)
    moves.set(collapse.siblingId, collapse.destId)
  return moves
}

/**
 * Builds a `CloseTileCommand` for closing `tileId` (either a single leaf or
 * recursively closing a subtree such as a non-root grid). Populates `promoted`
 * with any inverse-split sibling -> destId remap.
 */
export function buildCloseTileCommand(
  state: LayoutState,
  tileId: string,
  opts?: {
    recursive?: boolean
    migrateTabsToTileId?: string
    close?: StructuralTabClosePayload
    promoted?: Map<string, string>
  },
): LayoutCommand {
  computeTileClosePromotions(state, tileId, opts?.promoted)
  const close = opts?.close
  return create(LayoutCommandSchema, {
    kind: {
      case: 'closeTile',
      value: create(CloseTileCommandSchema, {
        tileId,
        recursive: opts?.recursive ?? false,
        ...(opts?.migrateTabsToTileId
          ? { migrateTabsToTileId: opts.migrateTabsToTileId }
          : {}),
        tabGuards: close?.tabGuards
          ? [...close.tabGuards]
          : [],
        expectedPhysicalTabs: (close?.expectedPhysicalTabs ?? []).map(t => create(TabIdentSchema, t)),
        enforceExpectedPhysicalTabs: close?.enforceExpectedPhysicalTabs ?? false,
        additionalCloseTabs: (close?.additionalCloseTabs ?? []).map(t => create(TabIdentSchema, t)),
        reparents: close?.reparents
          ? [...close.reparents]
          : [],
      }),
    },
  })
}

/**
 * Builds a `ReplaceGridWithLeafCommand` for converting a root or non-root grid
 * into a single leaf tile, returning both the command and the surviving leaf ID
 * (and removed descendant IDs for draft remapping).
 */
export function buildReplaceGridWithLeafCommand(
  state: LayoutState,
  gridNodeId: string,
  opts?: {
    migrateTabs?: boolean
    migrateTabsToLeafId?: string
    close?: StructuralTabClosePayload
  },
): { command: LayoutCommand, survivingLeafId: string, removedNodeIds: string[] } {
  const isRoot = parentOf(state, gridNodeId) === ''
  const replacementLeafId = isRoot
    ? ''
    : generateId()
  const survivingLeafId = isRoot ? gridNodeId : replacementLeafId
  const migrateTo = opts?.migrateTabsToLeafId ?? (opts?.migrateTabs ? survivingLeafId : '')
  const removedNodeIds = descendantsLeavesFirst(state, gridNodeId)
    .filter(id => !(isRoot && id === gridNodeId))
  const close = opts?.close

  const command = create(LayoutCommandSchema, {
    kind: {
      case: 'replaceGridWithLeaf',
      value: create(ReplaceGridWithLeafCommandSchema, {
        gridNodeId,
        replacementLeafId,
        migrateTabsToLeafId: migrateTo,
        tabGuards: close?.tabGuards
          ? [...close.tabGuards]
          : [],
        expectedPhysicalTabs: (close?.expectedPhysicalTabs ?? []).map(t => create(TabIdentSchema, t)),
        enforceExpectedPhysicalTabs: close?.enforceExpectedPhysicalTabs ?? false,
        additionalCloseTabs: (close?.additionalCloseTabs ?? []).map(t => create(TabIdentSchema, t)),
        reparents: close?.reparents
          ? [...close.reparents]
          : [],
      }),
    },
  })

  return { command, survivingLeafId, removedNodeIds }
}

export function buildCloseFloatingWindowCommand(
  windowId: string,
  close?: StructuralTabClosePayload,
): LayoutCommand {
  return create(LayoutCommandSchema, {
    kind: {
      case: 'closeFloatingWindow',
      value: create(CloseFloatingWindowCommandSchema, {
        windowId,
        tabGuards: close?.tabGuards
          ? [...close.tabGuards]
          : [],
        expectedPhysicalTabs: (close?.expectedPhysicalTabs ?? []).map(t => create(TabIdentSchema, t)),
        enforceExpectedPhysicalTabs: close?.enforceExpectedPhysicalTabs ?? false,
        additionalCloseTabs: (close?.additionalCloseTabs ?? []).map(t => create(TabIdentSchema, t)),
        reparents: close?.reparents
          ? [...close.reparents]
          : [],
      }),
    },
  })
}

export function buildSwapTilesCommand(tileAId: string, tileBId: string): LayoutCommand {
  return create(LayoutCommandSchema, {
    kind: {
      case: 'swapTiles',
      value: create(SwapTilesCommandSchema, { tileAId, tileBId }),
    },
  })
}
