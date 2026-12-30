import type { LayoutState } from './state'
import type { LayoutCommand, LayoutCommandCommitted, LayoutEffects } from '~/generated/proto/leapmux/v1/layout_pb'
import type { CommitOptions, CommitOutcome, EnqueueOptions, FlushNowOptions, PendingStep } from '~/lib/sync/syncEngine'
import { createSignal } from 'solid-js'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { descendantsLeavesFirst } from './project'

export type LayoutCommandOutcome = CommitOutcome<LayoutCommandCommitted>

export type LayoutStep = PendingStep<LayoutCommand, LayoutEffects | undefined>

export interface LayoutCommitOptions extends CommitOptions {
  onSettled?: (outcome: LayoutCommandOutcome) => void
  idempotencyKey?: string
  reportRejection?: boolean
}

export interface LayoutBridge {
  readonly steps: () => readonly LayoutStep[]
  /** No wait for a confirmed leaf. A dependent caller must keep the returned revision. */
  awaitPlacement: (workspaceId: string, tileId: string) => Promise<bigint> | undefined
  readonly workspaceId: () => string | null
  readonly confirmedState: () => LayoutState | null
  readonly speculativeState: () => LayoutState | null
  /**
   * Optimistically applies `cmd` at 0 ms, coalesces within 16 ms, and ships on
   * the single-flight FIFO layout lane. Returns the assigned `clientSeq`.
   */
  enqueue: (cmd: LayoutCommand, opts?: EnqueueOptions) => number
  /**
   * Optimistically applies `cmd` at 0 ms and awaits the authoritative outcome
   * (`committed`, `rejected`, or `unknown` with preserved `idempotencyKey`).
   */
  commit: (cmd: LayoutCommand, opts?: LayoutCommitOptions) => Promise<LayoutCommandOutcome>
  /**
   * Submits `cmd` without a speculative optimistic overlay and awaits its
   * authoritative outcome.
   */
  submitConfirmed: (cmd: LayoutCommand, opts?: LayoutCommitOptions) => Promise<LayoutCommandOutcome>
  /** Flushes queued commands immediately (e.g., `pagehide` keepalive). */
  flushNow: (opts?: FlushNowOptions) => void
}

const [bridgeSignal, setBridgeSignal] = createSignal<LayoutBridge | null>(null)

export function setLayoutBridge(bridge: LayoutBridge | null): void {
  setBridgeSignal(bridge)
}

export function getLayoutBridge(): LayoutBridge | null {
  return bridgeSignal()
}

export function withLayoutBridge<T>(fn: (bridge: LayoutBridge) => T, fallback: T): T {
  const bridge = getLayoutBridge()
  return bridge
    ? fn(bridge)
    : fallback
}

export function withLayoutBridgeAndState<T>(
  bridge: LayoutBridge,
  fn: (state: LayoutState) => T,
  fallback: T,
): T {
  const state = bridge.speculativeState()
  if (!state)
    return fallback
  return fn(state)
}

/**
 * Returns every new tile/node ID created by `cmd` so `useLayoutRuntime` can
 * track pending tile placement proofs for dependent commands and launches.
 */
export function extractCreatedTileIds(cmd: LayoutCommand): string[] {
  switch (cmd.kind.case) {
    case 'splitTile':
      return [cmd.kind.value.childAId, cmd.kind.value.childBId].filter(Boolean)
    case 'makeGrid':
      return cmd.kind.value.cells.map(c => c.nodeId).filter(Boolean)
    case 'replaceGridWithLeaf':
      return [cmd.kind.value.replacementLeafId || cmd.kind.value.gridNodeId].filter(Boolean)
    case 'rewriteWorkspaceLayout':
      return cmd.kind.value.nodes.map(n => n.nodeId).filter(Boolean)
    case 'moveTabsAndClose':
      return cmd.kind.value.source.case === 'gridNodeId' ? [cmd.kind.value.targetTileId] : []
    case 'addFloatingWindow':
      return cmd.kind.value.rootNodeId
        ? [cmd.kind.value.rootNodeId]
        : []
    default:
      return []
  }
}

function subtreeLeaves(state: LayoutState, root: string): string[] {
  if (state.nodes[root]?.kind === NodeKind.LEAF)
    return [root]
  return descendantsLeavesFirst(state, root).filter(id => state.nodes[id]?.kind === NodeKind.LEAF)
}

export function placementInputs(cmd: LayoutCommand, state: LayoutState): string[] {
  const { kind } = cmd
  switch (kind.case) {
    case 'moveTab':
      return [kind.value.sourceTileId, kind.value.targetTileId]
    case 'addFloatingWindow':
      return kind.value.popOut?.sourceTileId ? [kind.value.popOut.sourceTileId] : []
    case 'moveTabsAndClose':
      return [...kind.value.leaves.map(l => l.tileId), kind.value.targetTileId]
    case 'closeTile': {
      const { tileId, recursive, migrateTabsToTileId } = kind.value
      return [...(recursive ? subtreeLeaves(state, tileId) : [tileId]), migrateTabsToTileId ?? '']
    }
    case 'closeFloatingWindow': {
      const root = state.floatingWindows[kind.value.windowId]?.rootNodeId
      return root ? subtreeLeaves(state, root) : []
    }
    case 'replaceGridWithLeaf':
      return [...subtreeLeaves(state, kind.value.gridNodeId), kind.value.migrateTabsToLeafId]
    case 'splitTile':
    case 'makeGrid':
      return [kind.value.tileId]
    case 'swapTiles':
      return [kind.value.tileAId, kind.value.tileBId]
    default:
      return []
  }
}

/**
 * Reports whether `cmd` changes tile or tab placement in `workspaceId` so
 * selection persistence can wait for confirmed ownership before writing.
 */
export function commandTouchesWorkspacePlacement(
  cmd: LayoutCommand,
  workspaceId: string,
  confirmed: LayoutState | null,
): boolean {
  const { kind } = cmd
  switch (kind.case) {
    case 'moveTab':
      return kind.value.sourceWorkspaceId === workspaceId || kind.value.targetWorkspaceId === workspaceId
    case 'moveTabsAndClose':
    case 'addFloatingWindow':
    case 'rewriteWorkspaceLayout':
      return kind.value.workspaceId === workspaceId
    case 'closeFloatingWindow':
      return confirmed?.floatingWindows[kind.value.windowId]?.workspaceId === workspaceId
    case 'replaceGridWithLeaf':
      return confirmed?.nodes[kind.value.gridNodeId]?.workspaceId === workspaceId
    case 'splitTile':
    case 'makeGrid':
    case 'closeTile':
      return confirmed?.nodes[kind.value.tileId]?.workspaceId === workspaceId
    case 'updateSplitRatios':
    case 'updateGridRatios':
    case 'updateFloatingWindow':
    case 'reorderTabs':
    case 'setTabParent':
    case 'setTabPresentation':
    case 'closeTabs':
    case 'addCheckoutPin':
    case 'removeCheckoutPin':
    case 'swapTiles':
    case 'setTabAttentionMode':
    case 'setTabPinned':
    case 'setLocationOrder':
    case 'moveLocation':
    case undefined:
      return false
    default: {
      const exhaustive: never = kind
      return exhaustive
    }
  }
}
