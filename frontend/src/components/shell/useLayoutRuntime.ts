import type {
  LayoutCommand,
  LayoutCommandCommitted,
} from '~/generated/proto/leapmux/v1/layout_pb'
import type { UserSyncBootstrap, UserSyncDelta } from '~/generated/proto/leapmux/v1/user_sync_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { LayoutBridge, LayoutCommandOutcome, LayoutCommitOptions, LayoutState, Projection } from '~/lib/layout'
import type { LayoutCheckpointAttempt } from '~/lib/layout/layoutCheckpoint'
import type { LayoutBaseline } from '~/lib/layout/layoutSync'
import type { EnqueueOptions, FlushNowOptions, SyncDispatchOutcome } from '~/lib/sync/syncEngine'
import { create, fromJsonString, toJsonString } from '@bufbuild/protobuf'
import { batch, createComputed, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { layoutClient, layoutUnloadClient } from '~/api/clients'
import { MAX_KEEPALIVE_BODY_BYTES } from '~/api/transport'
import { showWarnToast } from '~/components/common/Toast'
import {
  AddCheckoutPinCommandSchema,
  ExecuteLayoutCommandsRequestSchema,
  LayoutCommandEnvelopeSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
  NodeKind,
  RemoveCheckoutPinCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import {
  hasStorageAccount,
  KEY_LAYOUT_RELOAD,
  KEY_PENDING_PIN_COMMANDS,
  localStorageGet,
  localStorageRemove,
  localStorageSet,
  onStorageAccountChange,
  sessionStorageGet,
  sessionStorageRemove,
  sessionStorageSet,
  storageAccountId,
  storageAccountUserId,
} from '~/lib/browserStorage'
import {
  applyLayoutCommand,
  createLayoutProjectionMemo,
  extractCreatedTileIds,
  layoutStateFromSnapshot,
  setLayoutBridge,
  withArchivedLayouts,
} from '~/lib/layout'
import { createLayoutCheckpointStream } from '~/lib/layout/layoutCheckpoint'
import { isLayoutRejectedPayload, layoutRejectionLabel } from '~/lib/layout/rejectionLabel'
import { createLogger } from '~/lib/logger'
import { getTabInstanceId } from '~/lib/sync/clientId'
import { classifySyncRpcError } from '~/lib/sync/errorClassification'
import { createSyncEngine } from '~/lib/sync/syncEngine'

const log = createLogger('useLayoutRuntime')

/**
 * Persisted shape for `KEY_PENDING_PIN_COMMANDS` (`'pending-pin-commands'`).
 * Only checkout-pin commands whose commit outcome was `'unknown'` (offline or
 * ambiguous transport failure) are stored here for reconnect/manual retry.
 */
export interface PendingPinCommand {
  idempotencyKey: string
  kind: 'add' | 'remove'
  workspaceId: string
  workerId?: string
  pinId: string
}

export interface RetryablePinEdit {
  readonly idempotencyKey: string
  readonly workspaceId: string
}

export interface UseLayoutRuntimeOpts {
  storageAccount: () => StorageAccount | null
  onAccountEnd: (listener: (account: StorageAccount) => void) => () => void
  getWorkspaceId: () => string | null
  canWriteWorkspace?: (workspaceId: string) => boolean
  /** The layouts of the archived workspaces that the user opened, which the Hub does not push. */
  archivedLayouts?: () => readonly LayoutState[]
  /** Optional overrides for tests. */
  client?: typeof layoutClient
  unloadClient?: typeof layoutClient
}

export interface LayoutRuntime {
  retryablePinEdits: () => readonly RetryablePinEdit[]
  retryPinEdit: (idempotencyKey: string) => Promise<LayoutCommandOutcome>
  recordUnknownPinCommand: (entry: PendingPinCommand) => void
  /** The layout of the active workspaces, and of the archived ones that the user opened. */
  layoutState: () => LayoutState | null
  /** The layout that the Hub pushes, with the pending edits. It holds the active workspaces only. */
  liveLayoutState: () => LayoutState | null
  confirmedLayoutState: () => LayoutState | null
  projection: () => Projection | null
  layoutStream: {
    beginAttempt: () => LayoutCheckpointAttempt
    accept: (next: LayoutBaseline) => void
    discard: (reason: 'scope' | 'invalid') => void
  }
  applySyncBootstrap: (msg: UserSyncBootstrap, next?: LayoutBaseline) => void
  applySyncDelta: (msg: UserSyncDelta, next?: LayoutBaseline) => void
  setEffectiveClientId: (clientId: string) => void
  effectiveClientId: () => string
  ownClientId: () => string
}

const SILENT_NOT_FOUND_GESTURES = new Set<LayoutCommand['kind']['case']>([
  'updateSplitRatios',
  'updateGridRatios',
  'updateFloatingWindow',
  'reorderTabs',
  'setTabPresentation',
  'setTabAttentionMode',
])

// Keep the original commands and deduplication keys together. Page identity
// and lane sequence numbers belong to the previous document and must expire.
function saveReloadCommands(commands: ReadonlyMap<string, LayoutCommand>): void {
  if (!commands.size) {
    sessionStorageRemove(KEY_LAYOUT_RELOAD)
    return
  }
  const batch = create(ExecuteLayoutCommandsRequestSchema, {
    commands: Array.from(commands, ([idempotencyKey, command]) => ({ idempotencyKey, command })),
  })
  sessionStorageSet(KEY_LAYOUT_RELOAD, toJsonString(ExecuteLayoutCommandsRequestSchema, batch))
}

function readReloadCommands(): Map<string, LayoutCommand> {
  const stored = sessionStorageGet<unknown>(KEY_LAYOUT_RELOAD)
  if (stored === undefined)
    return new Map()
  // A new page can inherit a copy of the opener's session storage.
  const navigation = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming | undefined
  if (navigation?.type === 'reload' && typeof stored === 'string') {
    try {
      const batch = fromJsonString(ExecuteLayoutCommandsRequestSchema, stored)
      const commands = new Map<string, LayoutCommand>()
      for (const { idempotencyKey, command } of batch.commands) {
        if (!command?.kind.case || !idempotencyKey || commands.has(idempotencyKey))
          throw new Error('Invalid layout command in reload data')
        commands.set(idempotencyKey, command)
      }
      return commands
    }
    catch {
      log.warn('Could not read the layout edits saved before reload')
    }
  }
  sessionStorageRemove(KEY_LAYOUT_RELOAD)
  return new Map()
}

export const rejectionLabel = layoutRejectionLabel

function pinCommandToPending(cmd: LayoutCommand, idempotencyKey: string): PendingPinCommand | null {
  if (cmd.kind.case === 'addCheckoutPin') {
    const v = cmd.kind.value
    return {
      idempotencyKey,
      kind: 'add',
      workspaceId: v.workspaceId,
      workerId: v.workerId,
      pinId: v.pinId,
    }
  }
  if (cmd.kind.case === 'removeCheckoutPin') {
    const v = cmd.kind.value
    return {
      idempotencyKey,
      kind: 'remove',
      workspaceId: v.workspaceId,
      pinId: v.pinId,
    }
  }
  return null
}

function pendingPinToCommand(entry: PendingPinCommand): LayoutCommand {
  if (entry.kind === 'add') {
    return create(LayoutCommandSchema, {
      kind: {
        case: 'addCheckoutPin',
        value: create(AddCheckoutPinCommandSchema, {
          workspaceId: entry.workspaceId,
          workerId: entry.workerId ?? '',
          pinId: entry.pinId,
        }),
      },
    })
  }
  return create(LayoutCommandSchema, {
    kind: {
      case: 'removeCheckoutPin',
      value: create(RemoveCheckoutPinCommandSchema, {
        workspaceId: entry.workspaceId,
        pinId: entry.pinId,
      }),
    },
  })
}

function loadPendingPins(): PendingPinCommand[] {
  if (!hasStorageAccount())
    return []
  const raw = localStorageGet<unknown>(KEY_PENDING_PIN_COMMANDS)
  if (!Array.isArray(raw))
    return []
  const valid: PendingPinCommand[] = []
  for (const item of raw) {
    if (typeof item !== 'object' || item === null)
      continue
    const rec = item as Record<string, unknown>
    const kind = rec.kind
    const idempotencyKey = rec.idempotencyKey
    const workspaceId = rec.workspaceId
    const pinId = rec.pinId
    const workerId = rec.workerId
    if ((kind !== 'add' && kind !== 'remove')
      || typeof idempotencyKey !== 'string' || !idempotencyKey
      || typeof workspaceId !== 'string' || !workspaceId
      || typeof pinId !== 'string' || !pinId) {
      continue
    }
    if (kind === 'add' && (typeof workerId !== 'string' || !workerId))
      continue
    valid.push({
      idempotencyKey,
      kind,
      workspaceId,
      ...(typeof workerId === 'string' && workerId
        ? { workerId }
        : {}),
      pinId,
    })
  }
  return valid
}

function savePendingPins(entries: readonly PendingPinCommand[]): void {
  if (!hasStorageAccount())
    return
  if (entries.length === 0)
    localStorageRemove(KEY_PENDING_PIN_COMMANDS)
  else
    localStorageSet(KEY_PENDING_PIN_COMMANDS, [...entries])
}

export function useLayoutRuntime(opts: UseLayoutRuntimeOpts): LayoutRuntime {
  const client = opts.client ?? layoutClient
  const unloadClient = opts.unloadClient ?? layoutUnloadClient

  const [effectiveClientId, setEffectiveClientId] = createSignal('')
  const [pendingPins, setPendingPins] = createSignal<PendingPinCommand[]>([])
  const tileCreationSeqs = new Map<string, number>()
  const inFlightPinRetries = new Map<string, Promise<LayoutCommandOutcome>>()
  let currentAccount: StorageAccount | null = null
  let disposed = false
  let reloadCommands = new Map<string, LayoutCommand>()
  let restored = false
  let bootstrapPinRetryPending = false
  const checkpoints = createLayoutCheckpointStream()
  onCleanup(checkpoints.dispose)
  let httpRevision = 0n

  function resetRecovery() {
    reloadCommands = new Map()
    restored = false
    bootstrapPinRetryPending = false
  }
  onCleanup(onStorageAccountChange(resetRecovery))

  const engine = createSyncEngine<LayoutState | null, LayoutCommand, LayoutCommandCommitted>({
    lane: 'layout',
    initialState: null,
    reducer: applyLayoutCommand,
    // Advance the authoritative baseline immediately on HTTP commit (for
    // entries not yet acked by a trailing WebSocket UserSyncDelta) so
    // submitConfirmed callers such as CloseTabs see the updated state without
    // racing against the push stream.
    // A deduplicated receipt can predate the bootstrap. Applying it to a
    // newer snapshot would undo the edits that followed the original call.
    applyCommittedValue: (prev, cmd, value) => {
      if (prev && value.rev > 0n && value.rev <= prev.rev)
        return prev
      const next = applyLayoutCommand(prev, cmd)
      if (next && value.rev > httpRevision)
        httpRevision = value.rev
      return next
    },
    classifyError: classifySyncRpcError,
    enqueueUnknownRetries: 1,
    send: async (entries, sendOpts) => {
      const req = create(ExecuteLayoutCommandsRequestSchema, {
        clientId: engine.clientId(),
        commands: entries.map(e => create(LayoutCommandEnvelopeSchema, {
          clientSeq: BigInt(e.clientSeq),
          idempotencyKey: e.idempotencyKey,
          command: e.cmd,
        })),
      })
      const account = currentAccount
      const saved = reloadCommands
      const canPersist = () => !disposed && account !== null && account === storageAccountId() && saved === reloadCommands
      // Connect sends JSON. Even a single command can hold a long list of tabs.
      const canUseKeepalive = sendOpts.unload
        && new TextEncoder().encode(toJsonString(ExecuteLayoutCommandsRequestSchema, req)).byteLength <= MAX_KEEPALIVE_BODY_BYTES
      if (sendOpts.unload && !canUseKeepalive && canPersist()) {
        for (const entry of entries)
          saved.set(entry.idempotencyKey, entry.cmd)
        saveReloadCommands(saved)
      }

      const activeClient = canUseKeepalive ? unloadClient : client
      const resp = await activeClient.executeLayoutCommands(req).catch((error: unknown) => {
        if (canPersist() && saved.size && classifySyncRpcError(error) === 'rejected') {
          for (const entry of entries)
            saved.delete(entry.idempotencyKey)
          saveReloadCommands(saved)
        }
        throw error
      })
      const responseAckedSeq = Number(resp.ackedClientSeq ?? 0n)
      const bySeq = new Map(resp.results.map(r => [
        Number(r.clientSeq),
        r,
      ]))
      let anyCommitted = false
      const outcomes: SyncDispatchOutcome<LayoutCommandCommitted>[] = entries.map((entry, idx) => {
        const res = bySeq.get(entry.clientSeq) ?? resp.results[idx]
        if (res?.outcome.case === 'committed') {
          anyCommitted = true
          return {
            kind: 'committed',
            value: res.outcome.value,
            ...(responseAckedSeq > 0
              ? { ackedClientSeq: responseAckedSeq }
              : {}),
          }
        }
        if (res?.outcome.case === 'rejected') {
          return {
            kind: 'rejected',
            reason: res.outcome.value,
            ...(responseAckedSeq > 0
              ? { ackedClientSeq: responseAckedSeq }
              : {}),
          }
        }
        return {
          kind: 'unknown',
          ...(responseAckedSeq > 0
            ? { ackedClientSeq: responseAckedSeq }
            : {}),
        }
      })
      if (canPersist() && saved.size) {
        let changed = false
        for (const [index, entry] of entries.entries()) {
          if (outcomes[index]?.kind !== 'unknown' && saved.delete(entry.idempotencyKey))
            changed = true
        }
        if (changed)
          saveReloadCommands(saved)
      }
      if (anyCommitted && typeof window !== 'undefined')
        window.dispatchEvent(new CustomEvent('leapmux:layout-saved'))
      return outcomes
    },
    onCommandFailure: (cmd, outcome) => {
      clearFailedCreatedTiles(cmd)
      if (outcome.kind === 'rejected') {
        if (SILENT_NOT_FOUND_GESTURES.has(cmd.kind.case)
          && isLayoutRejectedPayload(outcome.reason)
          && outcome.reason.reason === LayoutCommandRejectionReason.NOT_FOUND) {
          return
        }
        showWarnToast(rejectionLabel(outcome.reason))
      }
      else if (outcome.kind === 'unknown') {
        const pendingPin = pinCommandToPending(cmd, outcome.idempotencyKey)
        if (pendingPin) {
          recordUnknownPinCommand(pendingPin)
          return
        }
        if (!SILENT_NOT_FOUND_GESTURES.has(cmd.kind.case)) {
          showWarnToast('The layout change could not reach the Hub. Try again.')
        }
      }
    },
  })

  const layoutState = createMemo(() => withArchivedLayouts(engine.speculative(), opts.archivedLayouts?.() ?? []))
  const projection = createLayoutProjectionMemo(layoutState)

  function setAndPersistPendingPins(next: PendingPinCommand[]): void {
    setPendingPins(next)
    savePendingPins(next)
  }

  function prunePendingPin(idempotencyKey: string): void {
    const cur = pendingPins()
    const next = cur.filter(entry => entry.idempotencyKey !== idempotencyKey)
    if (next.length !== cur.length)
      setAndPersistPendingPins(next)
  }

  function recordUnknownPinCommand(entry: PendingPinCommand): void {
    if (disposed || !opts.storageAccount())
      return
    const cur = pendingPins()
    const next = [
      ...cur.filter(existing => existing.idempotencyKey !== entry.idempotencyKey),
      entry,
    ]
    setAndPersistPendingPins(next)
  }

  function recordCreatedTiles(cmd: LayoutCommand, seq: number): void {
    if (seq <= 0)
      return
    for (const tileId of extractCreatedTileIds(cmd))
      tileCreationSeqs.set(tileId, seq)
  }

  function clearFailedCreatedTiles(cmd: LayoutCommand, failedSeq?: number): void {
    for (const tileId of extractCreatedTileIds(cmd)) {
      const recorded = tileCreationSeqs.get(tileId)
      if (recorded !== undefined && (failedSeq === undefined || recorded === failedSeq))
        tileCreationSeqs.delete(tileId)
    }
  }

  function pruneCreatedTiles(confirmed: LayoutState, ackedSeq: number): void {
    for (const [tileId, seq] of tileCreationSeqs) {
      if (seq <= ackedSeq || confirmed.nodes[tileId]?.kind === NodeKind.LEAF)
        tileCreationSeqs.delete(tileId)
    }
  }

  async function runCommit(
    cmd: LayoutCommand,
    commitOpts?: LayoutCommitOptions,
    mode: 'commit' | 'submitConfirmed' = 'commit',
  ): Promise<LayoutCommandOutcome> {
    let allocatedSeq = 0
    const engineCommitOpts = {
      ...(commitOpts?.idempotencyKey !== undefined
        ? { idempotencyKey: commitOpts.idempotencyKey }
        : {}),
      onAllocated: (seq: number) => {
        allocatedSeq = seq
        recordCreatedTiles(cmd, seq)
      },
    }
    const outcomePromise = mode === 'commit'
      ? engine.commit(cmd, engineCommitOpts)
      : engine.submitConfirmed(cmd, engineCommitOpts)
    const outcome = await outcomePromise
    if (outcome.kind !== 'committed') {
      clearFailedCreatedTiles(cmd, allocatedSeq)
    }
    if (outcome.kind === 'unknown') {
      const pendingPin = pinCommandToPending(cmd, outcome.idempotencyKey)
      if (pendingPin)
        recordUnknownPinCommand(pendingPin)
    }
    else if (outcome.kind === 'rejected' && commitOpts?.reportRejection) {
      showWarnToast(rejectionLabel(outcome.reason))
    }
    return outcome
  }

  function retryPendingPin(idempotencyKey: string, retryOpts: { background: boolean }): Promise<LayoutCommandOutcome> {
    const existing = inFlightPinRetries.get(idempotencyKey)
    if (existing)
      return existing
    const entry = pendingPins().find(candidate => candidate.idempotencyKey === idempotencyKey)
    const confirmed = engine.confirmed()
    if (!entry || !confirmed || !confirmed.workspaces[entry.workspaceId] || opts.canWriteWorkspace?.(entry.workspaceId) === false)
      return Promise.resolve({ kind: 'unknown', idempotencyKey })

    const cmd = pendingPinToCommand(entry)
    const promise = engine.commit(cmd, { idempotencyKey }).then((outcome) => {
      if (outcome.kind === 'committed') {
        prunePendingPin(idempotencyKey)
      }
      else if (outcome.kind === 'rejected') {
        prunePendingPin(idempotencyKey)
        if (retryOpts.background)
          showWarnToast(rejectionLabel(outcome.reason))
      }
      return outcome
    }).finally(() => {
      if (inFlightPinRetries.get(idempotencyKey) === promise)
        inFlightPinRetries.delete(idempotencyKey)
    })
    inFlightPinRetries.set(idempotencyKey, promise)
    return promise
  }

  function reconcilePendingPins(confirmed: LayoutState, reconcileOpts: { autoRetry: boolean }): void {
    const cur = pendingPins()
    if (cur.length === 0)
      return
    const kept: PendingPinCommand[] = []
    for (const entry of cur) {
      const ws = confirmed.workspaces[entry.workspaceId]
      if (!ws || opts.canWriteWorkspace?.(entry.workspaceId) === false)
        continue
      const hasPin = ws.pins.some(p => p.pinId === entry.pinId)
      if (entry.kind === 'add' && hasPin)
        continue
      if (entry.kind === 'remove' && !hasPin)
        continue
      kept.push(entry)
    }
    if (kept.length !== cur.length)
      setAndPersistPendingPins(kept)

    if (reconcileOpts.autoRetry) {
      for (const entry of kept)
        void retryPendingPin(entry.idempotencyKey, { background: true })
    }
  }

  function applyLayoutSnapshot(
    nextConfirmed: LayoutState,
    ackedClientSeqs: Readonly<Record<string, bigint>>,
    fromBootstrap: boolean,
  ): void {
    const ackedClientSeq = Number(ackedClientSeqs.layout ?? 0n)
    // Keep decoding intermediate stream patches, but only let a graph
    // that includes our HTTP receipts replace the displayed state.
    if (nextConfirmed.rev < httpRevision) {
      bootstrapPinRetryPending ||= fromBootstrap
      return
    }
    httpRevision = 0n
    const autoRetryPins = fromBootstrap || bootstrapPinRetryPending
    bootstrapPinRetryPending = false
    batch(() => {
      engine.applyAuthoritative(nextConfirmed, ackedClientSeq)
      pruneCreatedTiles(nextConfirmed, ackedClientSeq)
      // Only the first matching bootstrap can restore a batch. Allocate
      // fresh sequences after applying the Hub watermark and before new work.
      if (fromBootstrap && !restored && currentAccount && currentAccount === storageAccountId()) {
        restored = true
        reloadCommands = readReloadCommands()
        for (const [idempotencyKey, command] of reloadCommands) {
          const seq = engine.enqueue(command, { idempotencyKey, optimistic: false })
          recordCreatedTiles(command, seq)
        }
        if (reloadCommands.size)
          engine.flushNow()
      }
      reconcilePendingPins(nextConfirmed, { autoRetry: autoRetryPins })
    })
  }

  function resetAccountState(): void {
    checkpoints.reset()
    httpRevision = 0n
    resetRecovery()
    tileCreationSeqs.clear()
    inFlightPinRetries.clear()
    setPendingPins([])
    setEffectiveClientId('')
    engine.reset(null)
    setLayoutBridge(null)
  }

  const bridge: LayoutBridge = {
    workspaceId: opts.getWorkspaceId,
    confirmedState: engine.confirmed,
    speculativeState: engine.speculative,
    enqueue: (cmd: LayoutCommand, enqueueOpts?: EnqueueOptions) => {
      const seq = engine.enqueue(cmd, enqueueOpts)
      recordCreatedTiles(cmd, seq)
      return seq
    },
    commit: (cmd: LayoutCommand, commitOpts?: LayoutCommitOptions) => runCommit(cmd, commitOpts, 'commit'),
    submitConfirmed: (cmd: LayoutCommand, commitOpts?: LayoutCommitOptions) => runCommit(cmd, commitOpts, 'submitConfirmed'),
    flushThrough: (clientSeq: number) => engine.flushThrough(clientSeq),
    flushNow: (flushOpts?: FlushNowOptions) => engine.flushNow(flushOpts),
    latestSeqForTile: (tileId: string) => {
      const recorded = tileCreationSeqs.get(tileId)
      if (recorded !== undefined)
        return recorded
      const confirmed = engine.confirmed()
      if (confirmed?.nodes[tileId]?.kind === NodeKind.LEAF)
        return 0
      if (engine.speculative()?.nodes[tileId]?.kind === NodeKind.LEAF)
        return engine.latestPendingSeq()
      return 0
    },
  }

  createComputed(() => {
    const account = opts.storageAccount()
    untrack(() => {
      if (!account) {
        currentAccount = null
        resetAccountState()
        return
      }
      if (currentAccount && currentAccount !== account)
        resetAccountState()
      currentAccount = account
      setPendingPins(loadPendingPins())
      setLayoutBridge(bridge)
    })
  })

  onCleanup(opts.onAccountEnd((account) => {
    if (account === storageAccountId())
      sessionStorageRemove(KEY_LAYOUT_RELOAD)
    currentAccount = null
    resetAccountState()
  }))

  const hubUserId = () => {
    const account = opts.storageAccount()
    return account
      ? storageAccountUserId(account)
      : ''
  }

  const applySyncBootstrap = (msg: UserSyncBootstrap, next?: LayoutBaseline): void => {
    const state = next?.state ?? (msg.layout && layoutStateFromSnapshot(msg.layout))
    if (!state)
      return
    const expectedUid = hubUserId()
    if (!expectedUid || (msg.userId && msg.userId !== expectedUid) || (state.userId && state.userId !== expectedUid)) {
      log.warn('refusing layout bootstrap for another tenant')
      return
    }
    applyLayoutSnapshot(state, msg.ackedClientSeqs, true)
  }

  const applySyncDelta = (msg: UserSyncDelta, next?: LayoutBaseline): void => {
    const state = next?.state ?? (msg.layout && layoutStateFromSnapshot(msg.layout))
    if (state)
      applyLayoutSnapshot(state, msg.ackedClientSeqs, false)
  }

  if (typeof window !== 'undefined') {
    const handlePageHide = () => {
      engine.flushNow({ unload: true })
    }
    window.addEventListener('pagehide', handlePageHide)
    onCleanup(() => window.removeEventListener('pagehide', handlePageHide))
  }

  const retryablePinEdits = (): readonly RetryablePinEdit[] =>
    pendingPins().map(entry => ({
      idempotencyKey: entry.idempotencyKey,
      workspaceId: entry.workspaceId,
    }))

  onCleanup(() => {
    disposed = true
    resetAccountState()
    engine.dispose()
  })

  return {
    retryablePinEdits,
    retryPinEdit: (idempotencyKey: string) => retryPendingPin(idempotencyKey, { background: false }),
    recordUnknownPinCommand,
    layoutState,
    liveLayoutState: engine.speculative,
    confirmedLayoutState: engine.confirmed,
    layoutStream: {
      beginAttempt: () => checkpoints.beginAttempt(currentAccount),
      accept: checkpoints.accept,
      discard: checkpoints.discard,
    },
    projection,
    applySyncBootstrap,
    applySyncDelta,
    setEffectiveClientId,
    effectiveClientId,
    ownClientId: getTabInstanceId,
  }
}
