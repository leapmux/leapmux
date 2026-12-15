import type { LayoutState } from './state'
import type { LayoutCommand, LayoutCommandCommitted } from '~/generated/proto/leapmux/v1/layout_pb'
import type { CommitOutcome, EnqueueOptions, FlushNowOptions } from '~/lib/sync/syncEngine'
import { createSignal } from 'solid-js'

export type LayoutCommandOutcome = CommitOutcome<LayoutCommandCommitted>

export interface LayoutCommitOptions {
  idempotencyKey?: string
  reportRejection?: boolean
}

export interface LayoutBridge {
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
  /**
   * Resolves once `ackedClientSeq >= clientSeq`, or rejects with
   * `SyncFlushRejectedError` if any command at or before `clientSeq` fails.
   */
  flushThrough: (clientSeq: number) => Promise<void>
  /** Flushes queued commands immediately (e.g., `pagehide` keepalive). */
  flushNow: (opts?: FlushNowOptions) => void
  /**
   * Returns the latest unacknowledged `clientSeq` that created `tileId`, or
   * `0` if `tileId` is already confirmed on Hub. Used by the Worker `Open*`
   * barrier before `OpenAgent` / `OpenTerminal` / `RegisterTabPayload`.
   */
  latestSeqForTile: (tileId: string) => number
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
 * track `latestSeqForTile(tileId)` for the Worker `Open*` flush barrier.
 */
export function extractCreatedTileIds(cmd: LayoutCommand): string[] {
  switch (cmd.kind.case) {
    case 'splitTile':
      return [cmd.kind.value.childAId, cmd.kind.value.childBId].filter(Boolean)
    case 'makeGrid':
      return cmd.kind.value.cells.map(c => c.nodeId).filter(Boolean)
    case 'replaceGridWithLeaf':
      return cmd.kind.value.replacementLeafId
        ? [cmd.kind.value.replacementLeafId]
        : []
    case 'rewriteWorkspaceLayout':
      return cmd.kind.value.nodes.map(n => n.nodeId).filter(Boolean)
    case 'addFloatingWindow':
      return cmd.kind.value.rootNodeId
        ? [cmd.kind.value.rootNodeId]
        : []
    default:
      return []
  }
}
