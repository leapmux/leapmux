import type {
  LayoutCommand,
  LayoutCommandCommitted,
  LayoutCommandRejected,
  LayoutStateSnapshot,
} from '~/generated/proto/leapmux/v1/layout_pb'
import type { UserSyncBootstrap, UserSyncDelta } from '~/generated/proto/leapmux/v1/user_sync_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { LayoutBridge, LayoutCommandOutcome, LayoutCommitOptions, LayoutState, Projection } from '~/lib/layout'
import type { createActiveClientStore } from '~/lib/presence/activeClient'
import type { EnqueueOptions, FlushNowOptions, SyncDispatchOutcome } from '~/lib/sync/syncEngine'
import type { FatalCloseInfo } from '~/lib/wsCloseCodes'
import { create, toBinary } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createComputed, createSignal, onCleanup, untrack } from 'solid-js'
import { layoutClient, layoutUnloadClient } from '~/api/clients'
import { MAX_KEEPALIVE_BODY_BYTES } from '~/api/transport'
import { channelManager } from '~/api/workerRpc'
import { showStickyWarnToast, showWarnToast } from '~/components/common/Toast'
import {
  AddCheckoutPinCommandSchema,
  ExecuteLayoutCommandsRequestSchema,
  LayoutCommandEnvelopeSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
  RemoveCheckoutPinCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import {
  hasStorageAccount,
  KEY_PENDING_PIN_COMMANDS,
  localStorageGet,
  localStorageRemove,
  localStorageSet,
  storageAccountUserId,
} from '~/lib/browserStorage'
import { fatalCloseMessage } from '~/lib/fatalCloseMessage'
import {
  applyLayoutCommand,
  createLayoutProjectionMemo,
  extractCreatedTileIds,
  layoutStateFromSnapshot,
  setLayoutBridge,
} from '~/lib/layout'
import { createLogger } from '~/lib/logger'
import { getTabInstanceId } from '~/lib/sync/clientId'
import { createSyncEngine } from '~/lib/sync/syncEngine'
import { useUserEvents } from './useUserEvents'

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
  readonly batchId: string
  readonly idempotencyKey: string
  readonly workspaceId: string
}

export interface UseLayoutRuntimeOpts {
  storageAccount: () => StorageAccount | null
  onAccountEnd: (listener: (account: StorageAccount) => void) => () => void
  getWorkspaceId: () => string | null
  canWriteWorkspace?: (workspaceId: string) => boolean
  activeClient: ReturnType<typeof createActiveClientStore>
  /** Optional overrides for tests. */
  client?: typeof layoutClient
  unloadClient?: typeof layoutClient
  buildWsUrl?: (workspaceIds: string[], clientId: string) => string
}

export interface LayoutRuntime {
  retryablePinEdits: () => readonly RetryablePinEdit[]
  retryPinEdit: (idempotencyKey: string) => Promise<LayoutCommandOutcome>
  recordUnknownPinCommand: (entry: PendingPinCommand) => void
  layoutState: () => LayoutState | null
  confirmedLayoutState: () => LayoutState | null
  projection: () => Projection | null
  userEvents: ReturnType<typeof useUserEvents>
  effectiveClientId: () => string
  ownClientId: () => string
}

const SILENT_NOT_FOUND_GESTURES = new Set<LayoutCommand['kind']['case']>([
  'updateSplitRatios',
  'updateGridRatios',
  'updateFloatingWindow',
  'reorderTabs',
  'setTabPresentation',
])

function isRejectedPayload(reason: unknown): reason is LayoutCommandRejected {
  return typeof reason === 'object' && reason !== null && 'reason' in reason
}

function classifyTransportError(err: unknown): 'rejected' | 'unknown' {
  if (err instanceof ConnectError) {
    switch (err.code) {
      case Code.InvalidArgument:
      case Code.PermissionDenied:
      case Code.FailedPrecondition:
      case Code.NotFound:
      case Code.Unauthenticated:
        return 'rejected'
      default:
        return 'unknown'
    }
  }
  return 'unknown'
}

export function rejectionLabel(reason: unknown): string {
  if (isRejectedPayload(reason)) {
    switch (reason.reason) {
      case LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE:
        return 'You do not have permission to edit this workspace.'
      case LayoutCommandRejectionReason.UNKNOWN_WORKSPACE:
        return 'This workspace no longer exists.'
      case LayoutCommandRejectionReason.NOT_FOUND:
        return 'The target tab or tile no longer exists.'
      case LayoutCommandRejectionReason.ROOT_NODE_PROTECTED:
        return 'The workspace root tile cannot be closed.'
      case LayoutCommandRejectionReason.TAB_PLACEMENT_INVALID:
        return 'The target tile is no longer valid.'
      case LayoutCommandRejectionReason.VALUE_DOMAIN:
        return 'The layout change contained invalid values.'
      case LayoutCommandRejectionReason.INVALID_WORKER_REF:
        return 'The target Worker is unavailable.'
      case LayoutCommandRejectionReason.TAB_PARENT_INVALID:
        return 'The target parent tab is no longer valid.'
      case LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED:
        return 'The tab hierarchy changed before this action could finish. Try again.'
      case LayoutCommandRejectionReason.IDEMPOTENCY_CONFLICT:
        return 'A conflicting layout request used the same key.'
      case LayoutCommandRejectionReason.WORKSPACE_ARCHIVED:
        return 'This workspace is archived and cannot be modified.'
      case LayoutCommandRejectionReason.FLOATING_MOVE_WITH_DESCENDANTS:
        return 'Close or move tabs out of the floating window before moving it to another workspace.'
      case LayoutCommandRejectionReason.DUPLICATE_ID:
        return 'A layout item with that ID already exists.'
      default:
        return reason.message || 'The Hub rejected this layout change.'
    }
  }
  if (reason instanceof ConnectError && reason.rawMessage)
    return reason.rawMessage
  if (reason instanceof Error && reason.message)
    return reason.message
  return 'The Hub rejected this layout change.'
}

function formatRejectionToast(reason: unknown): string {
  return rejectionLabel(reason)
}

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
  let lastAllocatedSeq = 0
  let currentAccount: StorageAccount | null = null
  let disposed = false

  const engine = createSyncEngine<LayoutState | null, LayoutCommand, LayoutCommandCommitted>({
    lane: 'layout',
    initialState: null,
    reducer: applyLayoutCommand,
    classifyError: classifyTransportError,
    send: async (entries, sendOpts) => {
      const req = create(ExecuteLayoutCommandsRequestSchema, {
        clientId: engine.clientId(),
        commands: entries.map(e => create(LayoutCommandEnvelopeSchema, {
          clientSeq: BigInt(e.clientSeq),
          idempotencyKey: e.idempotencyKey,
          command: e.cmd,
        })),
      })
      const activeClient = sendOpts.unload
        && toBinary(ExecuteLayoutCommandsRequestSchema, req).byteLength <= MAX_KEEPALIVE_BODY_BYTES
        ? unloadClient
        : client

      const resp = await activeClient.executeLayoutCommands(req)
      const bySeq = new Map(resp.results.map(r => [
        Number(r.clientSeq),
        r,
      ]))
      let anyCommitted = false
      const outcomes: SyncDispatchOutcome<LayoutCommandCommitted>[] = entries.map((entry, idx) => {
        const res = bySeq.get(entry.clientSeq) ?? resp.results[idx]
        if (res?.outcome.case === 'committed') {
          anyCommitted = true
          return { kind: 'committed', value: res.outcome.value }
        }
        if (res?.outcome.case === 'rejected')
          return { kind: 'rejected', reason: res.outcome.value }
        return { kind: 'unknown' }
      })
      if (anyCommitted && typeof window !== 'undefined')
        window.dispatchEvent(new CustomEvent('leapmux:layout-saved'))
      return outcomes
    },
    onCommandFailure: (cmd, outcome) => {
      if (outcome.kind === 'rejected') {
        if (SILENT_NOT_FOUND_GESTURES.has(cmd.kind.case)
          && isRejectedPayload(outcome.reason)
          && outcome.reason.reason === LayoutCommandRejectionReason.NOT_FOUND) {
          return
        }
        showWarnToast(formatRejectionToast(outcome.reason))
      }
    },
  })

  const projection = createLayoutProjectionMemo(engine.speculative)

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

  function pruneCreatedTiles(confirmed: LayoutState, ackedSeq: number): void {
    for (const [tileId, seq] of tileCreationSeqs) {
      if (seq <= ackedSeq || confirmed.nodes[tileId] !== undefined)
        tileCreationSeqs.delete(tileId)
    }
  }

  async function runCommit(
    cmd: LayoutCommand,
    commitOpts?: LayoutCommitOptions,
    mode: 'commit' | 'submitConfirmed' = 'commit',
  ): Promise<LayoutCommandOutcome> {
    const seq = ++lastAllocatedSeq
    recordCreatedTiles(cmd, seq)
    const engineCommitOpts = commitOpts?.idempotencyKey !== undefined
      ? { idempotencyKey: commitOpts.idempotencyKey }
      : undefined
    const outcomePromise = mode === 'commit'
      ? engine.commit(cmd, engineCommitOpts)
      : engine.submitConfirmed(cmd, engineCommitOpts)
    const outcome = await outcomePromise
    if (outcome.kind === 'unknown') {
      const pendingPin = pinCommandToPending(cmd, outcome.idempotencyKey)
      if (pendingPin)
        recordUnknownPinCommand(pendingPin)
    }
    else if (outcome.kind === 'rejected' && commitOpts?.reportRejection) {
      showWarnToast(formatRejectionToast(outcome.reason))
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
    lastAllocatedSeq++
    const promise = engine.commit(cmd, { idempotencyKey }).then((outcome) => {
      if (outcome.kind === 'committed') {
        prunePendingPin(idempotencyKey)
      }
      else if (outcome.kind === 'rejected') {
        prunePendingPin(idempotencyKey)
        if (retryOpts.background)
          showWarnToast(formatRejectionToast(outcome.reason))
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

  function applyLayoutSnapshot(snapshot: LayoutStateSnapshot, ackedClientSeq: number, autoRetryPins: boolean): void {
    const nextConfirmed = layoutStateFromSnapshot(snapshot)
    batch(() => {
      engine.applyAuthoritative(nextConfirmed, ackedClientSeq)
      pruneCreatedTiles(nextConfirmed, ackedClientSeq)
      reconcilePendingPins(nextConfirmed, { autoRetry: autoRetryPins })
    })
  }

  function resetAccountState(): void {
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
      if (seq > lastAllocatedSeq)
        lastAllocatedSeq = seq
      recordCreatedTiles(cmd, seq)
      return seq
    },
    commit: (cmd: LayoutCommand, commitOpts?: LayoutCommitOptions) => runCommit(cmd, commitOpts, 'commit'),
    submitConfirmed: (cmd: LayoutCommand, commitOpts?: LayoutCommitOptions) => runCommit(cmd, commitOpts, 'submitConfirmed'),
    flushThrough: (clientSeq: number) => engine.flushThrough(clientSeq),
    flushNow: (flushOpts?: FlushNowOptions) => engine.flushNow(flushOpts),
    latestSeqForTile: (tileId: string) => tileCreationSeqs.get(tileId) ?? 0,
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

  onCleanup(opts.onAccountEnd(() => {
    currentAccount = null
    resetAccountState()
  }))

  const hubUserId = () => {
    const account = opts.storageAccount()
    return account
      ? storageAccountUserId(account)
      : ''
  }

  const announceFatalClose = (info: FatalCloseInfo) => {
    showStickyWarnToast(fatalCloseMessage(info))
  }

  const userEvents = useUserEvents({
    userId: hubUserId,
    activeClient: opts.activeClient,
    ...(opts.buildWsUrl !== undefined
      ? { buildWsUrl: opts.buildWsUrl }
      : {}),
    onSubscriberClientId: setEffectiveClientId,
    onSyncBootstrap: (msg: UserSyncBootstrap) => {
      if (msg.layout) {
        const expectedUid = hubUserId()
        if (!expectedUid || (msg.layout.userId && msg.layout.userId !== expectedUid)) {
          log.warn('refusing layout bootstrap for another tenant', { expected: expectedUid, got: msg.layout.userId })
          return
        }
        const acked = Number(msg.ackedClientSeqs.layout ?? 0n)
        applyLayoutSnapshot(msg.layout, acked, true)
      }
    },
    onSyncDelta: (msg: UserSyncDelta) => {
      if (msg.layout) {
        const acked = Number(msg.ackedClientSeqs.layout ?? 0n)
        applyLayoutSnapshot(msg.layout, acked, false)
      }
    },
    onFatalClose: (info: FatalCloseInfo) => {
      void channelManager.closeAll()
      announceFatalClose(info)
    },
  })

  onCleanup(channelManager.onFatalClose(announceFatalClose))

  const retryablePinEdits = (): readonly RetryablePinEdit[] =>
    pendingPins().map(entry => ({
      batchId: entry.idempotencyKey,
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
    layoutState: engine.speculative,
    confirmedLayoutState: engine.confirmed,
    projection,
    userEvents,
    effectiveClientId,
    ownClientId: getTabInstanceId,
  }
}
