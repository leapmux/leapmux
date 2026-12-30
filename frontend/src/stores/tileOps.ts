import type { LayoutCommand, SetTabParentCommand, TabCloseGuard } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutState } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { TabIdentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import {
  CloseFloatingWindowCommandSchema,
  CloseFloatingWindowTabsSchema,
  CloseTileCommandSchema,
  EmptyFloatingWindowSweepSchema,
  LayoutCommandSchema,
  MoveTabsAndCloseCommandSchema,
  NodeKind,
  ReplaceGridWithLeafCommandSchema,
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
function structuralCloseFields(close?: StructuralTabClosePayload) {
  return {
    tabGuards: close?.tabGuards
      ? [...close.tabGuards]
      : [],
    expectedPhysicalTabs: (close?.expectedPhysicalTabs ?? []).map(t => create(TabIdentSchema, t)),
    enforceExpectedPhysicalTabs: close?.enforceExpectedPhysicalTabs ?? false,
    additionalCloseTabs: (close?.additionalCloseTabs ?? []).map(t => create(TabIdentSchema, t)),
    reparents: close?.reparents
      ? [...close.reparents]
      : [],
  }
}

export function buildCloseTileCommand(
  state: LayoutState,
  tileId: string,
  opts?: {
    expectedWorkspaceId?: string
    recursive?: boolean
    migrateTabsToTileId?: string
    close?: StructuralTabClosePayload
    promoted?: Map<string, string>
  },
): LayoutCommand {
  computeTileClosePromotions(state, tileId, opts?.promoted)
  return create(LayoutCommandSchema, {
    kind: {
      case: 'closeTile',
      value: create(CloseTileCommandSchema, {
        tileId,
        ...(opts?.expectedWorkspaceId !== undefined && { expectedWorkspaceId: opts.expectedWorkspaceId }),
        recursive: opts?.recursive ?? false,
        ...(opts?.migrateTabsToTileId
          ? { migrateTabsToTileId: opts.migrateTabsToTileId }
          : {}),
        ...structuralCloseFields(opts?.close),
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

  const command = create(LayoutCommandSchema, {
    kind: {
      case: 'replaceGridWithLeaf',
      value: create(ReplaceGridWithLeafCommandSchema, {
        gridNodeId,
        replacementLeafId,
        migrateTabsToLeafId: migrateTo,
        ...structuralCloseFields(opts?.close),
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
        ...(close && {
          mode: {
            case: 'closeTabs',
            value: create(CloseFloatingWindowTabsSchema, structuralCloseFields(close)),
          },
        }),
      }),
    },
  })
}

export function buildEmptyFloatingWindowSweepCommand(
  windowId: string,
  expectedWorkspaceId: string,
  expectedRootTileId: string,
): LayoutCommand {
  return create(LayoutCommandSchema, {
    kind: {
      case: 'closeFloatingWindow',
      value: create(CloseFloatingWindowCommandSchema, {
        windowId,
        mode: {
          case: 'emptySweep',
          value: create(EmptyFloatingWindowSweepSchema, { expectedWorkspaceId, expectedRootTileId }),
        },
      }),
    },
  })
}

function singleTabLeaf(state: LayoutState, tileId: string, hasDraft: boolean) {
  const node = state.nodes[tileId]
  if (hasDraft || !node || node.kind !== NodeKind.LEAF || Object.values(state.tabs).filter(t => t.tileId === tileId).length !== 1)
    return undefined
  return node
}

export function floatingWindowCleanupId(state: LayoutState, tileId: string, hasDraft: boolean): string | undefined {
  const node = singleTabLeaf(state, tileId, hasDraft)
  if (!node)
    return undefined
  return Object.values(state.floatingWindows).find(w => w.rootNodeId === tileId && w.workspaceId === node.workspaceId)?.windowId
}

export function mainSplitCleanupId(state: LayoutState, tileId: string, hasDraft: boolean): string | undefined {
  const node = singleTabLeaf(state, tileId, hasDraft)
  if (!node || state.nodes[node.parentId]?.kind !== NodeKind.SPLIT)
    return undefined
  return node.parentId
}

/** Capture the physical membership of every reviewed leaf, including empty ones. */
export function buildMoveTabsAndCloseCommand(
  state: LayoutState,
  workspaceId: string,
  kind: 'tile' | 'window' | 'grid',
  id: string,
  destination?: string | null,
): LayoutCommand | undefined {
  const root = kind === 'window' ? state.floatingWindows[id]?.rootNodeId : id
  if (!root || state.nodes[root]?.workspaceId !== workspaceId)
    return
  const leaves = new Map<string, { tabId: string, tabType: number }[]>()
  for (const tileId of descendantsLeavesFirst(state, root)) {
    if (state.nodes[tileId]?.kind === NodeKind.LEAF)
      leaves.set(tileId, [])
  }
  for (const row of Object.values(state.tabs))
    leaves.get(row.tileId)?.push({ tabId: row.tabId, tabType: row.tabType })
  const targetTileId = kind === 'grid'
    ? buildReplaceGridWithLeafCommand(state, root).survivingLeafId
    : destination
  if (!targetTileId || !leaves.size)
    return
  return create(LayoutCommandSchema, { kind: {
    case: 'moveTabsAndClose',
    value: create(MoveTabsAndCloseCommandSchema, {
      workspaceId,
      source: kind === 'grid'
        ? { case: 'gridNodeId', value: id }
        : kind === 'window' ? { case: 'floatingWindowId', value: id } : { case: 'tileId', value: id },
      leaves: Array.from(leaves, ([tileId, tabs]) => ({ tileId, tabs })),
      targetTileId,
    }),
  } })
}
