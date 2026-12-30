import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutTabPlacement } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { HubUserId } from '~/lib/browserStorage'
import type { LayoutBridge, LayoutCommandOutcome, LayoutCommitOptions, LayoutState } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { batch, createRoot, createSignal } from 'solid-js'
import { SplitDirection } from '~/generated/proto/leapmux/v1/common_pb'
import {
  LayoutCommandCommittedSchema,
  NodeKind,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { LayoutTabPlacementSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { effectiveTabAttentionMode } from '~/lib/attentionPolicy'
import {
  applyLayoutCommand,
  emptyLayoutState,
  extractCreatedTileIds,
  projectLayoutCommand,
  setLayoutBridge,
  tabWorkspaces,
} from '~/lib/layout'
import { isArtifactViewerTabType } from '~/stores/tab.types'
import { TEST_ACCOUNT, TEST_HUB, TEST_USER_ID } from './testAccount'

export { TEST_ACCOUNT, TEST_HUB, TEST_USER_ID }

interface PendingEntry {
  readonly seq: number
  readonly cmd: LayoutCommand
}

/**
 * In-memory test harness for `~/lib/layout`'s global bridge singleton.
 *
 * Mirrors `useLayoutRuntime`: maintains a confirmed `LayoutState` and replays
 * unacknowledged `pendingCommands` through `applyLayoutCommand` to derive
 * `speculativeState` synchronously inside a reactive Solid signal.
 */
export interface TestLayoutBridgeHandle {
  readonly confirmedState: LayoutState
  readonly speculativeState: LayoutState
  /** Unacknowledged commands currently queued via `enqueue`. */
  readonly pendingCommands: readonly LayoutCommand[]
  /** Every command submitted through `enqueue`, `commit`, or `submitConfirmed`. */
  readonly submittedCommands: LayoutCommand[]
  /** One entry per `bridge.flushNow()`, holding `pendingCommands.length` at call time. */
  readonly flushNowCalls: number[]
  /** Optional override for `commit` and `submitConfirmed` outcomes. */
  onCommit?: ((cmd: LayoutCommand, opts?: LayoutCommitOptions) => LayoutCommandOutcome | Promise<LayoutCommandOutcome>) | undefined
  /** Optional override for `flushThrough(seq)` (e.g. to test Worker `Open*` barrier). */
  onFlushThrough?: ((clientSeq: number) => Promise<void>) | undefined
  /** Mutates `confirmedState` (e.g. Hub publication or peer delta) and recomputes `speculativeState`. */
  mutateConfirmed: (mutator: (state: LayoutState) => LayoutState) => void
  /** Applies an authoritative `LayoutCommand` directly to `confirmedState`. */
  applyRemoteCommand: (cmd: LayoutCommand) => void
  /** Commits pending enqueued commands up to `throughSeq` (default: all) into `confirmedState`. */
  ackPending: (throughSeq?: number) => void
  /** Replaces `confirmedState` wholesale and clears matching pending commands. */
  setConfirmedState: (next: LayoutState) => void
  /** Changes the current workspace ID returned by `bridge.workspaceId()`. */
  setWorkspaceId: (workspaceId: string | null) => void
  rootTileId: string
  userId: HubUserId
  workspaceId: string
  readonly bridge: LayoutBridge
  dispose: () => void
}

/**
 * Seeds an additional workspace with a single LEAF root tile into an installed
 * test layout harness.
 */
export function seedWorkspace(
  harness: Pick<TestLayoutBridgeHandle, 'mutateConfirmed'>,
  workspaceId: string,
  rootTileId: string,
): string {
  harness.mutateConfirmed(state => ({
    ...state,
    workspaces: {
      ...state.workspaces,
      [workspaceId]: {
        workspaceId,
        rootNodeId: rootTileId,
        pins: [],
        locationsArranged: false,
        locationRanks: [],
      },
    },
    nodes: {
      ...state.nodes,
      [rootTileId]: {
        nodeId: rootTileId,
        workspaceId,
        parentId: '',
        kind: NodeKind.LEAF,
        direction: SplitDirection.UNSPECIFIED,
        ratios: [],
        gridRows: 0,
        gridCols: 0,
        rowRatios: [],
        colRatios: [],
        position: '',
      },
    },
  }))
  return rootTileId
}

function collectClosedArtifactPlacements(
  before: LayoutState,
  cmd: LayoutCommand,
): Record<string, LayoutTabPlacement> {
  const placements: Record<string, LayoutTabPlacement> = {}
  const recordIfArtifact = (tabId: string) => {
    const tab = before.tabs[tabId]
    if (tab && isArtifactViewerTabType(tab.tabType)) {
      placements[tabId] = create(LayoutTabPlacementSchema, {
        workspaceId: tab.workspaceId,
        workerId: tab.workerId,
        tileId: tab.tileId,
      })
    }
  }
  switch (cmd.kind.case) {
    case 'closeTabs':
      for (const ident of cmd.kind.value.tabs)
        recordIfArtifact(ident.tabId)
      break
    case 'closeTile':
    case 'replaceGridWithLeaf':
    case 'closeFloatingWindow':
      for (const ident of cmd.kind.value.additionalCloseTabs)
        recordIfArtifact(ident.tabId)
      for (const ident of cmd.kind.value.expectedPhysicalTabs)
        recordIfArtifact(ident.tabId)
      break
    default:
      break
  }
  return placements
}

let activeTestHandle: TestLayoutBridgeHandle | null = null

/**
 * Test-only helper that places a committed tab directly into the currently
 * installed `TestLayoutBridgeHandle` (replaces the removed CRDT `emitAddTab`
 * in unit tests without leaking a client-side tab-creation path into production
 * `tabOps.ts`).
 */
export function addTestTab(params: {
  type: TabType
  id: string
  tileId: string
  position?: string
  pinned?: boolean
  createdRev?: bigint
  workerId?: string
  workspaceId?: string
  parentTabId?: string
  nativeRootAgentId?: string
  attentionMode?: import('~/generated/proto/leapmux/v1/tab_creation_pb').TabAttentionMode
}): void {
  const handle = activeTestHandle
  if (!handle)
    return
  handle.mutateConfirmed((state) => {
    const workspaceId = params.workspaceId
      ?? tabWorkspaces(state)(params.tileId)
      ?? state.nodes[params.tileId]?.workspaceId
      ?? handle.workspaceId
    return {
      ...state,
      tabs: {
        ...state.tabs,
        [params.id]: {
          tabId: params.id,
          tabType: params.type,
          workspaceId,
          tileId: params.tileId,
          position: params.position ?? 'n',
          pinned: params.pinned ?? false,
          workerId: params.workerId ?? '',
          parentTabId: params.nativeRootAgentId
            ? ''
            : (params.parentTabId ?? ''),
          createdRev: params.createdRev ?? 0n,
          parentRev: 0n,
          nativeRootAgentId: params.nativeRootAgentId ?? '',
          attentionMode: effectiveTabAttentionMode({ attentionMode: params.attentionMode }),
          displayMode: 0,
          fileViewMode: 0,
          fileDiffBase: 0,
          artifactViewMode: 0,
        },
      },
    }
  })
}

export function installTestLayoutBridge(opts?: {
  userId?: string
  workspaceId?: string
  rootTileId?: string
}): TestLayoutBridgeHandle {
  const userId = (opts?.userId ?? TEST_USER_ID) as HubUserId
  const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | null>(opts?.workspaceId ?? 'ws-test')
  const workspaceId = opts?.workspaceId ?? 'ws-test'
  const rootTileId = opts?.rootTileId ?? 'main-tile'

  const [version, setVersion] = createSignal(0)
  const bumpVersion = () => setVersion(v => v + 1)

  let confirmed: LayoutState = emptyLayoutState(userId)
  let speculative: LayoutState = confirmed
  let pending: PendingEntry[] = []
  let nextSeq = 0
  const createdTileSeqs = new Map<string, number>()
  const submittedCommands: LayoutCommand[] = []
  const flushNowCalls: number[] = []

  const recompute = () => {
    let next = confirmed
    for (const entry of pending)
      next = applyLayoutCommand(next, entry.cmd)
    speculative = next
    bumpVersion()
  }

  const trackCreatedTiles = (cmd: LayoutCommand, seq: number) => {
    for (const tileId of extractCreatedTileIds(cmd))
      createdTileSeqs.set(tileId, seq)
  }

  const pruneCreatedTileSeqs = (ackedSeq: number) => {
    for (const [tileId, seq] of createdTileSeqs) {
      if (seq <= ackedSeq)
        createdTileSeqs.delete(tileId)
    }
  }

  const handle: TestLayoutBridgeHandle = {
    get confirmedState() {
      version()
      return confirmed
    },
    get speculativeState() {
      version()
      return speculative
    },
    get pendingCommands() {
      return pending.map(e => e.cmd)
    },
    submittedCommands,
    flushNowCalls,
    onCommit: undefined,
    onFlushThrough: undefined,
    mutateConfirmed(mutator) {
      confirmed = mutator(confirmed)
      recompute()
    },
    applyRemoteCommand(cmd) {
      confirmed = applyLayoutCommand(confirmed, cmd)
      recompute()
    },
    ackPending(throughSeq?: number) {
      const limit = throughSeq ?? nextSeq
      const remaining: PendingEntry[] = []
      for (const entry of pending) {
        if (entry.seq <= limit)
          confirmed = applyLayoutCommand(confirmed, entry.cmd)
        else
          remaining.push(entry)
      }
      pending = remaining
      pruneCreatedTileSeqs(limit)
      recompute()
    },
    setConfirmedState(next) {
      confirmed = next
      recompute()
    },
    setWorkspaceId(next) {
      setActiveWorkspaceId(next)
    },
    rootTileId,
    userId,
    workspaceId,
    bridge: null as unknown as LayoutBridge,
    dispose: () => {
      if (activeTestHandle === handle)
        activeTestHandle = null
      setLayoutBridge(null)
    },
  }

  const bridge: LayoutBridge = {
    workspaceId: () => activeWorkspaceId(),
    confirmedState: () => {
      version()
      return confirmed
    },
    speculativeState: () => {
      version()
      return speculative
    },
    steps: () => {
      version()
      let state = confirmed
      return pending.map(({ seq, cmd }) => {
        const transition = projectLayoutCommand(state, cmd)
        state = transition.state
        return { cmd, clientSeq: seq, idempotencyKey: String(seq), effect: transition.effects }
      })
    },
    awaitPlacement: (workspaceId, tileId) => {
      const seq = createdTileSeqs.get(tileId)
      if (!seq)
        return undefined
      return bridge.flushThrough(seq).then(() => {
        if (speculative.nodes[tileId]?.workspaceId !== workspaceId)
          throw new Error('The tile is unavailable.')
        return BigInt(seq)
      })
    },
    enqueue: (cmd) => {
      const seq = ++nextSeq
      pending.push({ seq, cmd })
      submittedCommands.push(cmd)
      trackCreatedTiles(cmd, seq)
      speculative = applyLayoutCommand(speculative, cmd)
      bumpVersion()
      return seq
    },
    commit: async (cmd, commitOpts) => {
      const seq = ++nextSeq
      commitOpts?.onAllocated?.(seq, String(seq))
      const entry: PendingEntry = { seq, cmd }
      pending.push(entry)
      submittedCommands.push(cmd)
      trackCreatedTiles(cmd, seq)
      recompute()
      if (handle.onCommit) {
        const outcome = await handle.onCommit(cmd, commitOpts)
        batch(() => {
          const alreadyCovered = !pending.includes(entry)
          pending = pending.filter(e => e !== entry)
          if (!alreadyCovered && outcome.kind === 'committed') {
            handle.ackPending(seq - 1)
            confirmed = applyLayoutCommand(confirmed, cmd)
          }
          pruneCreatedTileSeqs(seq)
          commitOpts?.onSettled?.(outcome)
          recompute()
        })
        return outcome
      }
      handle.ackPending(seq - 1)
      const closedArtifactPlacements = collectClosedArtifactPlacements(confirmed, cmd)
      pending = pending.filter(e => e !== entry)
      const transition = projectLayoutCommand(confirmed, cmd)
      confirmed = transition.state
      const outcome: LayoutCommandOutcome = {
        kind: 'committed',
        value: create(LayoutCommandCommittedSchema, {
          rev: BigInt(seq),
          closedArtifactPlacements,
          ...(transition.effects && { effects: transition.effects }),
        }),
      }
      commitOpts?.onSettled?.(outcome)
      pruneCreatedTileSeqs(seq)
      recompute()
      return outcome
    },
    submitConfirmed: async (cmd, commitOpts) => {
      const seq = ++nextSeq
      submittedCommands.push(cmd)
      if (handle.onCommit) {
        const outcome = await handle.onCommit(cmd, commitOpts)
        if (outcome.kind === 'committed') {
          handle.ackPending(seq - 1)
          confirmed = applyLayoutCommand(confirmed, cmd)
          recompute()
        }
        return outcome
      }
      handle.ackPending(seq - 1)
      const closedArtifactPlacements = collectClosedArtifactPlacements(confirmed, cmd)
      confirmed = applyLayoutCommand(confirmed, cmd)
      recompute()
      return {
        kind: 'committed',
        value: create(LayoutCommandCommittedSchema, {
          rev: BigInt(seq),
          closedArtifactPlacements,
        }),
      }
    },
    flushThrough: async (clientSeq) => {
      if (handle.onFlushThrough)
        return handle.onFlushThrough(clientSeq)
      handle.ackPending(clientSeq)
    },
    flushNow: () => {
      flushNowCalls.push(pending.length)
    },
    latestSeqForTile: tileId => createdTileSeqs.get(tileId) ?? 0,
  }

  ;(handle as { bridge: LayoutBridge }).bridge = bridge
  activeTestHandle = handle
  seedWorkspace(handle, workspaceId, rootTileId)
  setLayoutBridge(bridge)
  return handle
}

/**
 * Runs `body` inside a Solid `createRoot` with a freshly installed test layout
 * bridge, disposing the reactive root and clearing the global bridge when
 * `body` returns or settles.
 */
export function withTestLayoutBridge<T>(
  body: (harness: TestLayoutBridgeHandle) => T,
  opts?: Parameters<typeof installTestLayoutBridge>[0],
): T {
  return createRoot((dispose) => {
    const harness = installTestLayoutBridge(opts)
    let disposed = false
    const safeDispose = () => {
      if (disposed)
        return
      disposed = true
      dispose()
    }
    try {
      const result = body(harness)
      if (result && typeof (result as { then?: unknown }).then === 'function') {
        const promise = result as unknown as Promise<unknown>
        return promise.then(
          (v) => {
            safeDispose()
            return v
          },
          (err: unknown) => {
            safeDispose()
            throw err
          },
        ) as unknown as T
      }
      safeDispose()
      return result
    }
    catch (err) {
      safeDispose()
      throw err
    }
  })
}
