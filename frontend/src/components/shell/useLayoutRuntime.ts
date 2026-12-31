import type {
  LayoutCommand,
  LayoutCommandCommitted,
  LayoutEffects,
} from '~/generated/proto/leapmux/v1/layout_pb'
import type { UserSyncBootstrap, UserSyncDelta } from '~/generated/proto/leapmux/v1/user_sync_pb'
import type { LayoutTabChange } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { LayoutBridge, LayoutCommandOutcome, LayoutCommitOptions, LayoutState, Projection } from '~/lib/layout'
import type { LayoutCheckpointAttempt } from '~/lib/layout/layoutCheckpoint'
import type { LayoutBaseline } from '~/lib/layout/layoutSync'
import type { EnqueueOptions, FlushNowOptions, SyncCommandEnvelope, SyncDispatchOutcome, SyncEngine } from '~/lib/sync/syncEngine'
import type { ArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import { clone, create, fromJsonString, toJsonString } from '@bufbuild/protobuf'
import { batch, createComputed, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { layoutClient, layoutUnloadClient, workspaceClient } from '~/api/clients'
import { MAX_KEEPALIVE_BODY_BYTES } from '~/api/transport'
import { showWarnToast } from '~/components/common/Toast'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  AddCheckoutPinCommandSchema,
  ExecuteLayoutCommandsRequestSchema,
  ExpectedLayoutLeafSchema,
  LayoutCommandEnvelopeSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
  NodeKind,
  RemoveCheckoutPinCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { LayoutTabChangeKind } from '~/generated/proto/leapmux/v1/workspace_pb'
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
  applyLayoutReceipt,
  createLayoutProjectionMemo,
  extractCreatedTileIds,
  layoutStateFromSnapshot,
  placementInputs,
  projectLayoutCommand,
  setLayoutBridge,
  withArchivedLayouts,
} from '~/lib/layout'
import { createLayoutCheckpointStream } from '~/lib/layout/layoutCheckpoint'
import { locationMoveForState } from '~/lib/layout/reducer'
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
  archive?: ArchivedWorkspacesStore
  reconnect?: () => Promise<void>
  /** Optional overrides for tests. */
  client?: typeof layoutClient
  unloadClient?: typeof layoutClient
}

export interface LayoutRuntime {
  locateReplacement: (agentId: string, signal: AbortSignal) => Promise<string | undefined>
  retryablePinEdits: () => readonly RetryablePinEdit[]
  retryPinEdit: (idempotencyKey: string) => Promise<LayoutCommandOutcome>
  recordUnknownPinCommand: (entry: PendingPinCommand) => void
  /** The layout of the active workspaces, and of the archived ones that the user opened. */
  layoutState: () => LayoutState | null
  archiveOrderPending: (workspaceId: string) => boolean
  /** The confirmed graph of the active workspaces. */
  liveLayoutState: () => LayoutState | null
  confirmedLayoutState: () => LayoutState | null
  projection: () => Projection | null
  layoutStream: {
    beginAttempt: () => LayoutCheckpointAttempt
    accept: (next: LayoutBaseline) => void
    discard: (reason: 'scope' | 'invalid') => void
  }
  applySyncBootstrap: (msg: UserSyncBootstrap, next?: LayoutBaseline) => void
  applySyncDelta: (msg: UserSyncDelta, next?: LayoutBaseline) => readonly LayoutTabChange[]
  setEffectiveClientId: (clientId: string) => void
  effectiveClientId: () => string
  ownClientId: () => string
}

const SILENT_NOT_FOUND_GESTURES = new Set<LayoutCommand['kind']['case']>([
  'updateSplitRatios',
  'updateGridRatios',
  'updateFloatingWindow',
  'setTabPresentation',
  'setTabAttentionMode',
])

function placementCompletion() {
  let resolve!: (rev: bigint | undefined) => void
  const promise = new Promise<bigint | undefined>((finish) => {
    resolve = finish
  })
  return { promise, resolve }
}

interface PlacementProof {
  key: string
  workspaceId: string
  tileId: string
  promotedFrom: string | undefined
  destinationTileId: string
  rev?: bigint
  completion: ReturnType<typeof placementCompletion>
}

function matchesPlacementProof(proof: PlacementProof, effects: LayoutEffects): boolean {
  if (proof.promotedFrom) {
    return effects.promotions.some(promotion =>
      promotion.fromTileId === proof.promotedFrom && promotion.toTileId === proof.tileId)
  }
  return !proof.destinationTileId || effects.destinationTileId === proof.destinationTileId
}

function orderWorkspace({ kind }: LayoutCommand) {
  if (kind.case === 'reorderTabs' || kind.case === 'moveLocation' || kind.case === 'setLocationOrder')
    return kind.value.workspaceId
  return undefined
}

function safeOnReload(cmd: LayoutCommand): boolean {
  if (cmd.expectedLeaves.length)
    return false
  const { kind } = cmd
  switch (kind.case) {
    case 'reorderTabs':
    case 'moveLocation':
    case 'setLocationOrder':
    case 'moveTabsAndClose':
    case 'setTabParent':
    case 'moveTab':
    case undefined:
      return false
    case 'addFloatingWindow':
      return !kind.value.popOut
    case 'setTabPinned':
      return kind.value.expectedWorkspaceId === undefined
    case 'closeTile':
      return kind.value.expectedWorkspaceId === undefined
        && kind.value.tabGuards.length === 0
        && !kind.value.enforceExpectedPhysicalTabs
        && kind.value.additionalCloseTabs.length === 0
    case 'closeFloatingWindow':
      if (kind.value.mode.case === 'emptySweep')
        return false
      if (kind.value.mode.case === 'closeTabs') {
        const ct = kind.value.mode.value
        return ct.expectedWorkspaceId === undefined
          && ct.tabGuards.length === 0
          && !ct.enforceExpectedPhysicalTabs
          && ct.additionalCloseTabs.length === 0
      }
      return true
    case 'replaceGridWithLeaf':
      return kind.value.tabGuards.length === 0
        && !kind.value.enforceExpectedPhysicalTabs
        && kind.value.additionalCloseTabs.length === 0
    case 'closeTabs':
      return kind.value.guards.length === 0
    case 'splitTile':
    case 'makeGrid':
    case 'updateSplitRatios':
    case 'updateGridRatios':
    case 'rewriteWorkspaceLayout':
    case 'updateFloatingWindow':
    case 'setTabPresentation':
    case 'addCheckoutPin':
    case 'removeCheckoutPin':
    case 'swapTiles':
    case 'setTabAttentionMode':
      return true
    default: {
      const exhaustive: never = kind
      return exhaustive
    }
  }
}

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
        if (!safeOnReload(command))
          break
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
  const inFlightPinRetries = new Map<string, Promise<LayoutCommandOutcome>>()
  let currentAccount: StorageAccount | null = null
  let disposed = false
  let reloadCommands = new Map<string, LayoutCommand>()
  let restored = false
  let bootstrapPinRetryPending = false
  const checkpoints = createLayoutCheckpointStream()
  onCleanup(checkpoints.dispose)
  let httpRevision = 0n
  const pendingTabReplacements = new Map<string, LayoutTabChange>()

  function resetRecovery() {
    reloadCommands = new Map()
    restored = false
    bootstrapPinRetryPending = false
  }
  onCleanup(onStorageAccountChange(resetRecovery))

  const archive = opts.archive
  let cachedCombineLive: LayoutState | null | undefined
  let cachedCombineArchived: readonly LayoutState[] | undefined
  let cachedCombineIds: ReadonlySet<string> | undefined
  let cachedCombineResult: LayoutState | null = null
  const combine = (state: LayoutState | null) => {
    const archived = opts.archivedLayouts?.() ?? []
    const archivedIds = archive?.archivedIds()
    if (Object.is(state, cachedCombineLive) && Object.is(archived, cachedCombineArchived) && Object.is(archivedIds, cachedCombineIds))
      return cachedCombineResult
    cachedCombineLive = state
    cachedCombineArchived = archived
    cachedCombineIds = archivedIds
    cachedCombineResult = withArchivedLayouts(state, archived, archivedIds)
    return cachedCombineResult
  }
  let epoch = 0
  let refreshing = false
  const [archivePending, setArchivePending] = createSignal<ReadonlyMap<string, number>>(new Map())
  interface CommandMeta {
    archiveScope?: { workspaceId: string, lifetime: symbol }
    dependencies?: PlacementProof[]
    isolated?: boolean
  }
  const commandMeta = new Map<string, CommandMeta>()
  const awaitingCoverage = new Map<string, { rev: bigint, scope?: { workspaceId: string, lifetime: symbol } | undefined }>()
  const completions = new Map<string, (outcome: LayoutCommandOutcome) => void>()
  const deferredPlacements = new Map<string, { entry: SyncCommandEnvelope<LayoutCommand>, outcome: LayoutCommandOutcome }>()
  const proofsByProducer = new Map<string, PlacementProof[]>()

  const engine: SyncEngine<LayoutState | null, LayoutCommand, LayoutCommandCommitted, LayoutEffects | undefined> = createSyncEngine({
    lane: 'layout',
    initialState: null,
    reducer: applyLayoutCommand,
    combine,
    project: (state, cmd, idempotencyKey) => {
      if (!state || !hasCurrentDispatchScope(cmd, idempotencyKey))
        return { state, effect: undefined }
      const result = projectLayoutCommand(state, cmd)
      return { state: result.state, effect: result.effects }
    },
    batchKey: (_cmd, key) => {
      const meta = commandMeta.get(key)
      return meta?.isolated ? key : (meta?.archiveScope?.workspaceId ?? '')
    },
    canResend: (cmd, key) => !commandMeta.get(key)?.dependencies && safeOnReload(cmd),
    retainOnAck: (_cmd, key, settled) => {
      if (settled || awaitingCoverage.has(key))
        return awaitingCoverage.has(key)
      const scope = commandMeta.get(key)?.archiveScope
      return scope !== undefined && scope.lifetime === archive?.lifetime(scope.workspaceId)
    },
    awaitingDependency: (_cmd, key) => commandMeta.get(key)?.dependencies?.some(proof => awaitingCoverage.has(proof.key)) ?? false,
    prepare,
    applyBatch,
    onSettled: settle,
    classifyError: classifySyncRpcError,
    enqueueUnknownRetries: 1,
    send: async (entries, sendOpts) => {
      const req = create(ExecuteLayoutCommandsRequestSchema, {
        clientId: sendOpts.duplicateUnload ? '' : engine.clientId(),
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
      const outcomes: SyncDispatchOutcome<LayoutCommandCommitted>[] = entries.map((entry) => {
        const res = bySeq.get(entry.clientSeq)
        if (resp.results.length > entries.length || !res || res.idempotencyKey !== entry.idempotencyKey || bySeq.size !== resp.results.length)
          return { kind: 'unknown' }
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
      if (canPersist() && !sendOpts.duplicateUnload && anyCommitted && typeof window !== 'undefined')
        window.dispatchEvent(new CustomEvent('leapmux:layout-saved'))
      return outcomes
    },
    onCommandFailure: (cmd, outcome) => {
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

  function hasCurrentDispatchScope(cmd: LayoutCommand, idempotencyKey: string) {
    const workspaceId = orderWorkspace(cmd)
    return !workspaceId || commandMeta.get(idempotencyKey)?.archiveScope?.lifetime === archive?.lifetime(workspaceId)
  }

  function reconcile(workspaceId?: string, minimumRevision = 0n) {
    const accountEpoch = epoch
    const archiveLifetime = workspaceId && archive?.lifetime(workspaceId)
    if (workspaceId && archiveLifetime && archive) {
      if (archive.layout(workspaceId)) {
        void archive.refreshLayout(workspaceId, minimumRevision).catch(() => {
          if (accountEpoch === epoch && archive.lifetime(workspaceId) === archiveLifetime)
            showWarnToast('Could not refresh the archived workspace. Open it again.')
        })
      }
      return
    }
    if (refreshing || !opts.reconnect)
      return
    refreshing = true
    void opts.reconnect().catch(() => {
      if (accountEpoch === epoch)
        refreshing = false
    })
  }

  function releaseCovered(liveRev: bigint) {
    const release = new Set<string>()
    for (const [key, { rev, scope }] of awaitingCoverage) {
      const covered = scope
        ? archive?.lifetime(scope.workspaceId) !== scope.lifetime || (archive.layout(scope.workspaceId)?.rev ?? 0n) >= rev
        : liveRev >= rev
      if (covered) {
        awaitingCoverage.delete(key)
        release.add(key)
      }
    }
    if (!release.size)
      return
    engine.release(release)
    for (const key of release) {
      const pending = deferredPlacements.get(key)
      if (pending) {
        deferredPlacements.delete(key)
        settle(pending.entry, pending.outcome)
      }
      else {
        commandMeta.delete(key)
      }
    }
    engine.flushNow()
  }

  function applyBatch(
    live: LayoutState | null,
    entries: readonly SyncCommandEnvelope<LayoutCommand>[],
    outcomes: readonly SyncDispatchOutcome<LayoutCommandCommitted>[],
    eligible: boolean,
  ): LayoutState | null {
    const scope = commandMeta.get(entries[0]!.idempotencyKey)?.archiveScope
    const before = scope ? archive?.layout(scope.workspaceId) : live
    const changes = outcomes.flatMap((result, i) => result.kind === 'committed' ? [{ entry: entries[i]!, value: result.value }] : [])
    const first = changes[0]?.value
    const unknown = outcomes.flatMap((result, i) => result.kind === 'unknown' ? [entries[i]!] : [])
    const refresh = (uncovered: readonly typeof changes[number][]) => {
      const workspaces = new Map<string | undefined, bigint>(unknown.map(entry => [orderWorkspace(entry.cmd), 0n]))
      for (const { entry, value } of uncovered) {
        const workspaceId = orderWorkspace(entry.cmd)
        const previous = workspaces.get(workspaceId) ?? 0n
        const required = hasCurrentDispatchScope(entry.cmd, entry.idempotencyKey) && value.rev > previous ? value.rev : previous
        workspaces.set(workspaceId, required)
      }
      for (const [workspaceId, required] of workspaces)
        reconcile(workspaceId, required)
    }
    if (!first) {
      refresh([])
      return live
    }
    if (!before || changes.some(({ entry, value }) => !hasCurrentDispatchScope(entry.cmd, entry.idempotencyKey)
      || Boolean(scope) !== (value.previousArchivedLayoutRev !== undefined))) {
      refresh(changes)
      return live
    }
    const coverage = scope ? before.rev : httpRevision || before.rev
    const uncovered = changes.filter(change => change.value.rev > coverage)
    if (!uncovered.length) {
      refresh([])
      return live
    }
    const predecessor = scope ? first.previousArchivedLayoutRev : first.previousLayoutRev
    const valid = eligible && !unknown.length && predecessor !== undefined && predecessor <= coverage
      && (!scope || (predecessor > 0n && first.rev >= archive!.marker(scope.workspaceId)))
      && changes.every(({ value }) => value.rev === first.rev && value.previousLayoutRev === first.previousLayoutRev
        && value.previousArchivedLayoutRev === first.previousArchivedLayoutRev)
    let changed = false
    let candidate = valid ? before : undefined
    for (const { entry, value } of changes) {
      if (!candidate)
        break
      if (!value.effects && (orderWorkspace(entry.cmd) || placementInputs(entry.cmd, candidate).length)) {
        candidate = undefined
        break
      }
      const applied = applyLayoutReceipt(candidate, entry.cmd, value.effects)
      if (!applied) {
        candidate = undefined
        break
      }
      // Hub reports whether the command mutated layout state; a satisfied no-op
      // still returns the account head, which may include unrelated writes.
      changed ||= !value.unchanged
      candidate = applied
    }
    if (!candidate) {
      for (const { entry, value } of uncovered)
        awaitingCoverage.set(entry.idempotencyKey, { rev: value.rev, scope })
      refresh(uncovered)
      return live
    }
    if (!changed)
      return live
    if (scope) {
      archive!.acceptOrderResult(scope.workspaceId, scope.lifetime, { ...candidate, rev: first.rev })
      return live
    }
    httpRevision = first.rev
    return candidate
  }

  function prepare(cmd: LayoutCommand, idempotencyKey: string): { kind: 'ready', cmd: LayoutCommand } | { kind: 'reject', reason: unknown } {
    // Maintenance ahead of this move can satisfy its inventory. Decide once,
    // before dispatch, so an intervening push cannot change a retry.
    const { kind } = cmd
    if (kind.case === 'moveLocation' && kind.value.inventory) {
      const state = untrack(() => combine(engine.confirmed()))
      const move = state && locationMoveForState(state, kind.value)
      if (move && move !== kind.value)
        return { kind: 'ready', cmd: { ...cmd, kind: { case: 'moveLocation', value: move } } }
    }
    const captured = commandMeta.get(idempotencyKey)?.dependencies
    if (!captured)
      return { kind: 'ready', cmd }
    const copy = clone(LayoutCommandSchema, cmd)
    for (const proof of captured) {
      if (!proof.rev || !isCurrentLeaf(proof))
        return { kind: 'reject', reason: new Error('The destination tile changed. Try again.') }
      copy.expectedLeaves.push(create(ExpectedLayoutLeafSchema, { workspaceId: proof.workspaceId, tileId: proof.tileId, leafRev: proof.rev }))
    }
    return { kind: 'ready', cmd: copy }
  }

  function isCurrentLeaf(proof: PlacementProof) {
    const node = engine.confirmed()?.nodes[proof.tileId]
    return node?.workspaceId === proof.workspaceId && node.kind === NodeKind.LEAF
  }

  function visiblePlacementProofs(state: LayoutState): Map<string, PlacementProof> {
    const visible = new Map<string, PlacementProof>()
    if (!proofsByProducer.size)
      return visible
    const pending = new Map(engine.steps().map(step => [step.idempotencyKey, step]))
    for (const [key, proofs] of proofsByProducer) {
      const step = pending.get(key)
      for (const proof of proofs) {
        const node = state.nodes[proof.tileId]
        if (node?.kind !== NodeKind.LEAF || node.workspaceId !== proof.workspaceId)
          continue
        // An acknowledged entry leaves the fold while its HTTP response still owns the proof.
        if (step ? step.effect && matchesPlacementProof(proof, step.effect) : isCurrentLeaf(proof))
          visible.set(proof.tileId, proof)
      }
    }
    return visible
  }

  function allocate(cmd: LayoutCommand, seq: number, key: string, options?: LayoutCommitOptions) {
    const current = engine.speculative()
    const inputs = current ? [...new Set(placementInputs(cmd, current).filter(Boolean))] : []
    const meta: CommandMeta = {}
    if (current && inputs.length) {
      const visible = visiblePlacementProofs(current)
      const captured = inputs.flatMap(id => visible.get(id) ?? [])
      if (captured.length)
        meta.dependencies = captured
    }
    const ws = orderWorkspace(cmd)
    const token = ws && archive?.lifetime(ws)
    if (ws && token) {
      meta.archiveScope = { workspaceId: ws, lifetime: token }
      setArchivePending(prev => new Map(prev).set(ws, (prev.get(ws) ?? 0) + 1))
    }
    if (options?.onSettled)
      completions.set(key, options.onSettled)
    const createdIds = extractCreatedTileIds(cmd)
    if (current && (inputs.length || createdIds.length)) {
      meta.isolated = true
      const predicted = projectLayoutCommand(current, cmd)
      const created = new Set(createdIds)
      const proofs: PlacementProof[] = []
      for (const promotion of predicted.effects?.promotions ?? [])
        created.add(promotion.toTileId)
      for (const tileId of created) {
        const node = predicted.state.nodes[tileId]
        if (node?.kind !== NodeKind.LEAF || !predicted.accepted)
          continue
        const proof: PlacementProof = {
          key,
          tileId,
          workspaceId: node.workspaceId,
          promotedFrom: predicted.effects?.promotions.find(p => p.toTileId === tileId)?.fromTileId,
          destinationTileId: predicted.effects?.destinationTileId ?? '',
          completion: placementCompletion(),
        }
        proofs.push(proof)
      }
      if (proofs.length)
        proofsByProducer.set(key, proofs)
    }
    if (meta.dependencies || meta.archiveScope || meta.isolated)
      commandMeta.set(key, meta)
    options?.onAllocated?.(seq, key)
  }

  function settle(entry: SyncCommandEnvelope<LayoutCommand>, outcome: LayoutCommandOutcome) {
    const { cmd, idempotencyKey } = entry
    const meta = commandMeta.get(idempotencyKey)
    // A receipt across a gap proves the write but cannot establish the
    // surviving destination until the matching graph arrives.
    if (awaitingCoverage.has(idempotencyKey) && meta?.isolated) {
      deferredPlacements.set(idempotencyKey, { entry, outcome })
      return
    }
    const scope = meta?.archiveScope
    if (scope) {
      setArchivePending((prev) => {
        const next = new Map(prev)
        const remaining = (prev.get(scope.workspaceId) ?? 1) - 1
        if (remaining)
          next.set(scope.workspaceId, remaining)
        else
          next.delete(scope.workspaceId)
        return next
      })
    }
    const proofs = proofsByProducer.get(idempotencyKey) ?? []
    proofsByProducer.delete(idempotencyKey)
    const result = outcome.kind === 'committed' ? outcome.value : undefined
    for (const proof of proofs) {
      if (result?.effects && result.rev > 0n && isCurrentLeaf(proof) && matchesPlacementProof(proof, result.effects))
        proof.rev = result.rev
      proof.completion.resolve(proof.rev)
    }
    if (outcome.kind === 'rejected' && isLayoutRejectedPayload(outcome.reason) && outcome.reason.reason === LayoutCommandRejectionReason.ORDER_CHANGED) {
      const workspaceId = orderWorkspace(cmd)
      const confirmed = workspaceId && archive?.lifetime(workspaceId) ? archive.layout(workspaceId) : engine.confirmed()
      if (!hasCurrentDispatchScope(cmd, idempotencyKey) || !confirmed || projectLayoutCommand(confirmed, cmd).accepted)
        reconcile(workspaceId)
    }
    if (!awaitingCoverage.has(idempotencyKey))
      commandMeta.delete(idempotencyKey)
    notifyCompletion(idempotencyKey, outcome)
  }

  function notifyCompletion(key: string, outcome: LayoutCommandOutcome) {
    const observer = completions.get(key)
    completions.delete(key)
    try {
      observer?.(outcome)
    }
    catch (error) {
      log.warn('A layout settlement observer failed', { error })
    }
  }

  const layoutState = engine.speculative
  const confirmedLayoutState = createMemo(() => combine(engine.confirmed()))
  createComputed(() => {
    archive?.layouts()
    releaseCovered(engine.confirmed()?.rev ?? 0n)
  })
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

  async function runCommit(
    cmd: LayoutCommand,
    commitOpts?: LayoutCommitOptions,
    mode: 'commit' | 'submitConfirmed' = 'commit',
  ): Promise<LayoutCommandOutcome> {
    const lifetime = epoch
    const engineCommitOpts = {
      ...commitOpts,
      onAllocated: (seq: number, key: string) => {
        allocate(cmd, seq, key, commitOpts)
      },
    }
    const outcomePromise = mode === 'commit'
      ? engine.commit(cmd, engineCommitOpts)
      : engine.submitConfirmed(cmd, engineCommitOpts)
    const outcome = await outcomePromise
    if (lifetime !== epoch)
      return { kind: 'unknown', idempotencyKey: outcome.kind === 'unknown' ? outcome.idempotencyKey : '' }
    if (outcome.kind === 'unknown') {
      const pendingPin = pinCommandToPending(cmd, outcome.idempotencyKey)
      if (pendingPin)
        recordUnknownPinCommand(pendingPin)
      else if (commitOpts?.reportRejection)
        showWarnToast('The Hub did not confirm the layout change. Check the current layout.')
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
    const lifetime = epoch
    const promise = engine.commit(cmd, { idempotencyKey }).then((outcome) => {
      if (epoch !== lifetime)
        return outcome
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
  ): boolean {
    if (fromBootstrap)
      refreshing = false
    const ackedClientSeq = Number(ackedClientSeqs.layout ?? 0n)
    // Keep decoding intermediate stream patches, but only let a graph
    // that includes our HTTP receipts replace the displayed state.
    if (nextConfirmed.rev < httpRevision) {
      bootstrapPinRetryPending ||= fromBootstrap
      return false
    }
    httpRevision = 0n
    const autoRetryPins = fromBootstrap || bootstrapPinRetryPending
    bootstrapPinRetryPending = false
    batch(() => {
      engine.applyAuthoritative(nextConfirmed, ackedClientSeq)
      releaseCovered(nextConfirmed.rev)
      // Only the first matching bootstrap can restore a batch. Allocate
      // fresh sequences after applying the Hub watermark and before new work.
      if (fromBootstrap && !restored && currentAccount && currentAccount === storageAccountId()) {
        restored = true
        reloadCommands = readReloadCommands()
        for (const [idempotencyKey, command] of reloadCommands)
          engine.enqueue(command, { idempotencyKey, optimistic: false })
        if (reloadCommands.size)
          engine.flushNow()
      }
      reconcilePendingPins(nextConfirmed, { autoRetry: autoRetryPins })
    })
    return true
  }

  function resetAccountState(): void {
    epoch++
    for (const proofs of proofsByProducer.values()) {
      for (const proof of proofs)
        proof.completion.resolve(undefined)
    }
    proofsByProducer.clear()
    commandMeta.clear()
    setArchivePending(new Map())
    awaitingCoverage.clear()
    deferredPlacements.clear()
    for (const idempotencyKey of completions.keys())
      notifyCompletion(idempotencyKey, { kind: 'unknown', idempotencyKey })
    refreshing = false
    checkpoints.reset()
    pendingTabReplacements.clear()
    httpRevision = 0n
    resetRecovery()
    inFlightPinRetries.clear()
    setPendingPins([])
    setEffectiveClientId('')
    engine.reset(null)
    setLayoutBridge(null)
  }

  const bridge: LayoutBridge = {
    workspaceId: opts.getWorkspaceId,
    confirmedState: confirmedLayoutState,
    steps: engine.steps,
    awaitPlacement: (workspaceId, tileId) => {
      const current = engine.speculative()
      const proof = current && visiblePlacementProofs(current).get(tileId)
      if (!proof)
        return undefined
      engine.flushNow()
      const lifetime = epoch
      return proof.completion.promise.then((rev) => {
        if (!rev || lifetime !== epoch || workspaceId !== proof.workspaceId || !isCurrentLeaf(proof))
          throw new Error('The destination tile changed. Review it before launching.')
        return rev
      })
    },
    speculativeState: engine.speculative,
    enqueue: (cmd: LayoutCommand, enqueueOpts?: EnqueueOptions) => {
      return engine.enqueue(cmd, {
        ...enqueueOpts,
        onAllocated: (seq, key) => {
          allocate(cmd, seq, key)
          enqueueOpts?.onAllocated?.(seq, key)
        },
      })
    },
    commit: (cmd: LayoutCommand, commitOpts?: LayoutCommitOptions) => runCommit(cmd, commitOpts, 'commit'),
    submitConfirmed: (cmd: LayoutCommand, commitOpts?: LayoutCommitOptions) => runCommit(cmd, commitOpts, 'submitConfirmed'),
    flushNow: (flushOpts?: FlushNowOptions) => engine.flushNow(flushOpts),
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
    pendingTabReplacements.clear()
    applyLayoutSnapshot(state, msg.ackedClientSeqs, true)
  }

  const applySyncDelta = (msg: UserSyncDelta, next?: LayoutBaseline): readonly LayoutTabChange[] => {
    const state = next?.state ?? (msg.layout && layoutStateFromSnapshot(msg.layout))
    if (!state)
      return []
    const previous = engine.confirmed()
    for (const fact of msg.tabReplacements) {
      if (fact.kind === LayoutTabChangeKind.CLOSED && fact.tab?.tabType === TabType.AGENT
        && fact.replacementTab?.tabType === TabType.AGENT) {
        pendingTabReplacements.set(fact.tab.tabId, fact)
      }
    }
    // Intermediate sync frames can carry facts before their layouts reach the
    // revision of an HTTP receipt that the client already applied.
    if (!applyLayoutSnapshot(state, msg.ackedClientSeqs, false))
      return []
    const replacements: LayoutTabChange[] = []
    for (const [retired, fact] of pendingTabReplacements) {
      if (!previous?.tabs[retired] || state.tabs[retired])
        continue
      let successor = fact.replacementTab
      for (let hops = 0; successor && hops < 16; hops++) {
        if (state.tabs[successor.tabId]?.tabType === TabType.AGENT) {
          replacements.push({ ...fact, replacementTab: successor })
          break
        }
        successor = pendingTabReplacements.get(successor.tabId)?.replacementTab
      }
    }
    pendingTabReplacements.clear()
    return replacements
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
    async locateReplacement(agentId, signal) {
      const resolved = await workspaceClient.locateTab({ tabId: agentId, tabType: TabType.AGENT }, { signal })
      const successor = resolved.tab?.tab?.tabId
      return successor && successor !== agentId ? successor : undefined
    },
    retryablePinEdits,
    retryPinEdit: (idempotencyKey: string) => retryPendingPin(idempotencyKey, { background: false }),
    recordUnknownPinCommand,
    layoutState,
    liveLayoutState: engine.confirmed,
    confirmedLayoutState,
    archiveOrderPending: id => archivePending().has(id),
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
