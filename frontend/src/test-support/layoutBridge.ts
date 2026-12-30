import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { LayoutCommand, LayoutEffects } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutTabPlacement } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { HubUserId } from '~/lib/browserStorage'
import type { LayoutBridge, LayoutCommandOutcome, LayoutCommitOptions, LayoutState } from '~/lib/layout'
import type { EnqueueOptions } from '~/lib/sync/syncEngine'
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
  applyLayoutReceipt,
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
  readonly idempotencyKey: string
  readonly cmd: LayoutCommand
  readonly optimistic: boolean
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
  /** Optional override for `awaitPlacement(workspaceId, tileId)` (e.g. to test Worker `Open*` barrier). */
  onAwaitPlacement?: ((workspaceId: string, tileId: string, seq: number) => Promise<bigint>) | undefined
  /** Mutates `confirmedState` (e.g. Hub publication or peer delta) and recomputes `speculativeState`. */
  mutateConfirmed: (mutator: (state: LayoutState) => LayoutState) => void
  /** Applies a peer command and validates any supplied effects. */
  applyRemoteCommand: (cmd: LayoutCommand, effects?: LayoutEffects) => void
  /** Acknowledges through `throughSeq` (default: all), using the supplied graph when present. */
  ackPending: (throughSeq?: number, authoritative?: LayoutState) => void
  /** Replaces the confirmed graph and replays pending commands. */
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
      for (const ident of cmd.kind.value.additionalCloseTabs)
        recordIfArtifact(ident.tabId)
      for (const ident of cmd.kind.value.expectedPhysicalTabs)
        recordIfArtifact(ident.tabId)
      break
    case 'closeFloatingWindow':
      if (cmd.kind.value.mode.case === 'closeTabs') {
        for (const ident of cmd.kind.value.mode.value.additionalCloseTabs)
          recordIfArtifact(ident.tabId)
        for (const ident of cmd.kind.value.mode.value.expectedPhysicalTabs)
          recordIfArtifact(ident.tabId)
      }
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
  let acknowledgedSeq = 0
  const createdTileSeqs = new Map<string, number>()
  const submittedCommands: LayoutCommand[] = []
  const flushNowCalls: number[] = []

  const recompute = () => {
    let next = confirmed
    for (const entry of pending) {
      if (entry.optimistic)
        next = applyLayoutCommand(next, entry.cmd)
    }
    speculative = next
    bumpVersion()
  }

  const trackPlacementTiles = (before: LayoutState, cmd: LayoutCommand, seq: number) => {
    for (const tileId of extractCreatedTileIds(cmd))
      createdTileSeqs.set(tileId, seq)
    const transition = projectLayoutCommand(before, cmd)
    for (const promotion of transition.effects?.promotions ?? [])
      createdTileSeqs.set(promotion.toTileId, seq)
  }

  const pruneCreatedTileSeqs = (ackedSeq: number) => {
    for (const [tileId, seq] of createdTileSeqs) {
      if (seq <= ackedSeq)
        createdTileSeqs.delete(tileId)
    }
  }

  const applyAuthoritative = (cmd: LayoutCommand, effects?: LayoutEffects) => {
    const next = effects ? applyLayoutReceipt(confirmed, cmd, effects) : applyLayoutCommand(confirmed, cmd)
    if (!next)
      throw new Error(`The test receipt for ${cmd.kind.case} does not apply to the confirmed layout.`)
    confirmed = next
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
    onAwaitPlacement: undefined,
    mutateConfirmed(mutator) {
      confirmed = mutator(confirmed)
      recompute()
    },
    applyRemoteCommand(cmd, effects) {
      applyAuthoritative(cmd, effects)
      recompute()
    },
    ackPending(throughSeq = nextSeq, authoritative) {
      if (throughSeq < acknowledgedSeq)
        return
      if (authoritative) {
        confirmed = authoritative
      }
      else {
        for (const entry of pending) {
          if (entry.seq <= throughSeq)
            confirmed = applyLayoutCommand(confirmed, entry.cmd)
        }
      }
      acknowledgedSeq = throughSeq
      pending = pending.filter(entry => entry.seq > throughSeq)
      pruneCreatedTileSeqs(throughSeq)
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

  async function submit(cmd: LayoutCommand, opts: LayoutCommitOptions | undefined, optimistic: boolean): Promise<LayoutCommandOutcome> {
    // A synchronous observer can install a newer graph during recompute.
    const previous = speculative
    const seq = ++nextSeq
    const idempotencyKey = opts?.idempotencyKey ?? String(seq)
    opts?.onAllocated?.(seq, idempotencyKey)
    submittedCommands.push(cmd)
    if (optimistic) {
      pending.push({ seq, idempotencyKey, cmd, optimistic: true })
      trackPlacementTiles(previous, cmd, seq)
      recompute()
    }
    const receipt = handle.onCommit ? await handle.onCommit(cmd, opts) : undefined
    return batch(() => {
      const covered = seq <= acknowledgedSeq || (receipt?.kind === 'committed'
        && receipt.value.rev > 0n && receipt.value.rev <= confirmed.rev)
      let outcome = receipt
      if (!outcome) {
        const closedArtifactPlacements = collectClosedArtifactPlacements(previous, cmd)
        const transition = projectLayoutCommand(previous, cmd)
        if (!covered) {
          handle.ackPending(seq - 1)
          confirmed = transition.state
        }
        outcome = {
          kind: 'committed',
          value: create(LayoutCommandCommittedSchema, {
            rev: BigInt(seq),
            closedArtifactPlacements,
            ...(transition.effects && { effects: transition.effects }),
          }),
        }
      }
      else if (!covered && outcome.kind === 'committed') {
        handle.ackPending(seq - 1)
        applyAuthoritative(cmd, outcome.value.effects)
      }
      if (!covered && outcome.kind === 'committed' && outcome.value.rev > confirmed.rev)
        confirmed = { ...confirmed, rev: outcome.value.rev }
      pending = pending.filter(entry => entry.seq !== seq)
      pruneCreatedTileSeqs(seq)
      recompute()
      opts?.onSettled?.(outcome)
      return outcome
    })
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
      const result: Array<{ cmd: LayoutCommand, clientSeq: number, idempotencyKey: string, effect: LayoutEffects | undefined }> = []
      for (const { seq, idempotencyKey, cmd, optimistic } of pending) {
        if (!optimistic)
          continue
        const transition = projectLayoutCommand(state, cmd)
        state = transition.state
        result.push({ cmd, clientSeq: seq, idempotencyKey, effect: transition.effects })
      }
      return result
    },
    awaitPlacement: (workspaceId, tileId) => {
      const seq = createdTileSeqs.get(tileId)
      if (!seq)
        return undefined
      const wait = handle.onAwaitPlacement
        ? handle.onAwaitPlacement(workspaceId, tileId, seq)
        : Promise.resolve().then(() => {
            handle.ackPending(seq)
            return BigInt(seq)
          })
      return wait.then((rev) => {
        if (speculative.nodes[tileId]?.workspaceId !== workspaceId)
          throw new Error('The tile is unavailable.')
        return rev
      })
    },
    enqueue: (cmd, enqueueOpts?: EnqueueOptions) => {
      const previous = speculative
      const seq = ++nextSeq
      const idempotencyKey = enqueueOpts?.idempotencyKey ?? String(seq)
      const optimistic = enqueueOpts?.optimistic ?? true
      enqueueOpts?.onAllocated?.(seq, idempotencyKey)
      pending.push({ seq, idempotencyKey, cmd, optimistic })
      submittedCommands.push(cmd)
      if (optimistic) {
        trackPlacementTiles(previous, cmd, seq)
        speculative = applyLayoutCommand(speculative, cmd)
      }
      bumpVersion()
      return seq
    },
    commit: (cmd, opts) => submit(cmd, opts, true),
    submitConfirmed: (cmd, opts) => submit(cmd, opts, false),
    flushNow: () => {
      flushNowCalls.push(pending.length)
    },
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
