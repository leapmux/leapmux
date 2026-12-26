import type { SetStoreFunction } from 'solid-js/store'
import type { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import type { CommitOutcome, SyncCommandEnvelope, SyncDispatchOutcome, SyncEngine } from '~/lib/sync/syncEngine'
import { batch, createComputed, createRoot } from 'solid-js'
import { createStore, unwrap } from 'solid-js/store'
import * as workerRpc from '~/api/workerRpc'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { classifySyncRpcError } from '~/lib/sync/errorClassification'
import { createSyncEngine } from '~/lib/sync/syncEngine'
import { registerTestResetHook } from './testResetHooks'

export interface WorkerAppearanceValue {
  readonly icon: string
  readonly color: WorkerColor
}

export type WorkerMetaCommitValue = string | WorkerAppearanceValue

export interface WorkerMetaState {
  readonly workerName: string | undefined
  readonly workerAppearance: WorkerAppearanceValue | undefined
  readonly agentTitles: Readonly<Record<string, string>>
  readonly terminalTitles: Readonly<Record<string, string>>
  /** Unsettled local optimistic mutations (queued, in_flight, or committed_awaiting_ack). */
  readonly pendingWorkerName: string | undefined
  readonly pendingWorkerAppearance: WorkerAppearanceValue | undefined
  readonly pendingAgentTitles: Readonly<Record<string, string>>
  readonly pendingTerminalTitles: Readonly<Record<string, string>>
}

export type WorkerMetaCmd
  = | { kind: 'renameWorker', name: string }
    | { kind: 'updateWorkerAppearance', icon: string, color: WorkerColor }
    | { kind: 'renameAgent', agentId: string, title: string }
    | { kind: 'renameTerminal', terminalId: string, title: string }

export interface WorkerMetaAuthoritativePatch {
  workerName?: string
  workerAppearance?: WorkerAppearanceValue
  agentTitle?: { agentId: string, title: string }
  agentTitles?: ReadonlyMap<string, string>
  agentRemoved?: string
  terminalTitle?: { terminalId: string, title: string }
  terminalTitles?: ReadonlyMap<string, string>
  terminalRemoved?: string
  reconcile?: {
    seenAgentIds: ReadonlySet<string>
    seenTerminalIds: ReadonlySet<string>
  }
}

export type WorkerMetaSender = (
  workerId: string,
  entries: readonly SyncCommandEnvelope<WorkerMetaCmd>[],
  opts: { unload: boolean },
) => Promise<readonly SyncDispatchOutcome<WorkerMetaCommitValue>[]>

const EMPTY_TITLES: Readonly<Record<string, string>> = Object.freeze({})

export function appearancesEqual(a: WorkerAppearanceValue | undefined, b: WorkerAppearanceValue | undefined): boolean {
  return a?.icon === b?.icon && a?.color === b?.color
}

function narrowStringOutcome(outcome: CommitOutcome<WorkerMetaCommitValue>, fallback: string): CommitOutcome<string> {
  if (outcome.kind !== 'committed')
    return outcome
  return {
    kind: 'committed',
    value: typeof outcome.value === 'string' && outcome.value
      ? outcome.value
      : fallback,
  }
}

function narrowAppearanceOutcome(
  outcome: CommitOutcome<WorkerMetaCommitValue>,
  fallback: WorkerAppearanceValue,
): CommitOutcome<WorkerAppearanceValue> {
  if (outcome.kind !== 'committed')
    return outcome
  const val = outcome.value && typeof outcome.value === 'object'
    ? outcome.value
    : fallback
  return {
    kind: 'committed',
    value: {
      icon: val.icon || fallback.icon,
      color: val.color || fallback.color,
    },
  }
}

function compositeKey(workerId: string, entityId: string): string {
  return `${workerId}\0${entityId}`
}

function emptyWorkerMetaState(): WorkerMetaState {
  return {
    workerName: undefined,
    workerAppearance: undefined,
    agentTitles: EMPTY_TITLES,
    terminalTitles: EMPTY_TITLES,
    pendingWorkerName: undefined,
    pendingWorkerAppearance: undefined,
    pendingAgentTitles: EMPTY_TITLES,
    pendingTerminalTitles: EMPTY_TITLES,
  }
}

function reduceWorkerMetaState(state: WorkerMetaState, cmd: WorkerMetaCmd): WorkerMetaState {
  switch (cmd.kind) {
    case 'renameWorker':
      return {
        ...state,
        workerName: cmd.name,
        pendingWorkerName: cmd.name,
      }
    case 'updateWorkerAppearance': {
      const appearance: WorkerAppearanceValue = { icon: cmd.icon, color: cmd.color }
      return {
        ...state,
        workerAppearance: appearance,
        pendingWorkerAppearance: appearance,
      }
    }
    case 'renameAgent':
      return {
        ...state,
        agentTitles: {
          ...state.agentTitles,
          [cmd.agentId]: cmd.title,
        },
        pendingAgentTitles: {
          ...state.pendingAgentTitles,
          [cmd.agentId]: cmd.title,
        },
      }
    case 'renameTerminal':
      return {
        ...state,
        terminalTitles: {
          ...state.terminalTitles,
          [cmd.terminalId]: cmd.title,
        },
        pendingTerminalTitles: {
          ...state.pendingTerminalTitles,
          [cmd.terminalId]: cmd.title,
        },
      }
  }
}

function classifyWorkerMetaError(err: unknown): 'rejected' | 'unknown' {
  return classifySyncRpcError(err)
}

function applyTitleMapPatch(
  prev: Readonly<Record<string, string>>,
  single: { id: string, title: string } | undefined,
  batchEntries: ReadonlyMap<string, string> | undefined,
  removedId: string | undefined,
  reconcileSeenIds: ReadonlySet<string> | undefined,
): Readonly<Record<string, string>> {
  let next: Record<string, string> | undefined
  const ensureMutable = (): Record<string, string> => {
    if (!next)
      next = { ...prev }
    return next
  }

  if (single !== undefined && prev[single.id] !== single.title)
    ensureMutable()[single.id] = single.title

  if (batchEntries !== undefined) {
    for (const [id, title] of batchEntries) {
      const current = (next ?? prev)[id]
      if (current !== title)
        ensureMutable()[id] = title
    }
  }

  if (removedId !== undefined && removedId in (next ?? prev))
    delete ensureMutable()[removedId]

  if (reconcileSeenIds !== undefined) {
    const source = next ?? prev
    let hasStale = false
    for (const id of Object.keys(source)) {
      if (!reconcileSeenIds.has(id)) {
        hasStale = true
        break
      }
    }
    if (hasStale) {
      const filtered: Record<string, string> = {}
      for (const [id, title] of Object.entries(source)) {
        if (reconcileSeenIds.has(id))
          filtered[id] = title
      }
      return filtered
    }
  }

  return next ?? prev
}

function syncPendingRecord(
  workerId: string,
  nextMap: Readonly<Record<string, string>>,
  trackedIds: Set<string>,
  store: Record<string, string | undefined>,
  setter: SetStoreFunction<Record<string, string | undefined>>,
): void {
  const raw = unwrap(store)
  for (const id of [...trackedIds]) {
    if (!(id in nextMap)) {
      trackedIds.delete(id)
      const key = compositeKey(workerId, id)
      if (raw[key] !== undefined)
        setter(key, undefined)
    }
  }
  for (const [id, title] of Object.entries(nextMap)) {
    trackedIds.add(id)
    const key = compositeKey(workerId, id)
    if (raw[key] !== title)
      setter(key, title)
  }
}

async function defaultSendWorkerMeta(
  workerId: string,
  entries: readonly SyncCommandEnvelope<WorkerMetaCmd>[],
): Promise<readonly SyncDispatchOutcome<WorkerMetaCommitValue>[]> {
  const outcomes: SyncDispatchOutcome<WorkerMetaCommitValue>[] = []
  for (const entry of entries) {
    const clientSeq = BigInt(entry.clientSeq)
    try {
      switch (entry.cmd.kind) {
        case 'renameWorker': {
          const resp = await workerRpc.workerSystem.renameWorker(workerId, {
            name: entry.cmd.name,
            clientId: entry.clientId,
            clientSeq,
          })
          outcomes.push({ kind: 'committed', value: resp.name || entry.cmd.name })
          break
        }
        case 'updateWorkerAppearance': {
          const resp = await workerRpc.workerSystem.updateWorkerAppearance(workerId, {
            icon: entry.cmd.icon,
            color: entry.cmd.color,
            clientId: entry.clientId,
            clientSeq,
          })
          outcomes.push({
            kind: 'committed',
            value: {
              icon: resp.icon || entry.cmd.icon,
              color: resp.color || entry.cmd.color,
            },
          })
          break
        }
        case 'renameAgent': {
          const resp = await workerRpc.workerAgent.renameAgent(workerId, {
            agentId: entry.cmd.agentId,
            title: entry.cmd.title,
            clientId: entry.clientId,
            clientSeq,
          })
          outcomes.push({ kind: 'committed', value: resp.title || entry.cmd.title })
          break
        }
        case 'renameTerminal': {
          const resp = await workerRpc.workerTerminal.renameTerminal(workerId, {
            terminalId: entry.cmd.terminalId,
            title: entry.cmd.title,
            clientId: entry.clientId,
            clientSeq,
          })
          outcomes.push({ kind: 'committed', value: resp.title || entry.cmd.title })
          break
        }
      }
    }
    catch (err) {
      const kind = classifyWorkerMetaError(err)
      outcomes.push(
        kind === 'rejected'
          ? { kind: 'rejected', reason: err }
          : { kind: 'unknown', reason: err },
      )
    }
  }
  return outcomes
}

interface WorkerMetaEngineEntry {
  readonly engine: SyncEngine<WorkerMetaState, WorkerMetaCmd, WorkerMetaCommitValue>
  readonly disposeMirror: () => void
  readonly trackedAgentIds: Set<string>
  readonly trackedTerminalIds: Set<string>
}

/**
 * Per-Worker `worker-meta` `SyncEngine` registry shared between
 * `useWorkerPrivateStreams` (which feeds `ackedClientSeq` and `workerBootId`),
 * rename callers (`renameTab` / `workerRename`), and reactive view/store readers
 * (`tabView` / `workerInfoStore`).
 *
 * Unsettled local renames are mirrored into fine-grained per-key SolidJS stores
 * (`pendingWorkerName`, `pendingAgentTitle`, `pendingTerminalTitle`), so a rename
 * invalidates only the single renamed worker or tab and automatically rolls back
 * when a command is rejected or dropped.
 */
function readPending(store: Record<string, string | undefined>, key: string): string | undefined {
  const value = store[key]
  return typeof value === 'string'
    ? value
    : undefined
}

export function createWorkerMetaSyncRegistry(opts?: {
  send?: WorkerMetaSender
  coalesceMs?: number
  /** Reset all engines and pending overlays when the active storage account changes. */
  accountScoped?: boolean
}) {
  const sendFn = opts?.send ?? defaultSendWorkerMeta
  const entries = new Map<string, WorkerMetaEngineEntry>()
  const [pendingWorkers, setPendingWorkers] = createStore<Record<string, string | undefined>>({})
  const [pendingAppearances, setPendingAppearances] = createStore<Record<string, WorkerAppearanceValue | undefined>>({})
  const [pendingAgents, setPendingAgents] = createStore<Record<string, string | undefined>>({})
  const [pendingTerminals, setPendingTerminals] = createStore<Record<string, string | undefined>>({})
  const accountScoped = opts?.accountScoped === true

  const clearPendingForEntry = (workerId: string, entry: WorkerMetaEngineEntry): void => {
    batch(() => {
      if (unwrap(pendingWorkers)[workerId] !== undefined)
        setPendingWorkers(workerId, undefined)
      if (unwrap(pendingAppearances)[workerId] !== undefined)
        setPendingAppearances(workerId, undefined)
      for (const agentId of entry.trackedAgentIds) {
        const key = compositeKey(workerId, agentId)
        if (unwrap(pendingAgents)[key] !== undefined)
          setPendingAgents(key, undefined)
      }
      entry.trackedAgentIds.clear()
      for (const terminalId of entry.trackedTerminalIds) {
        const key = compositeKey(workerId, terminalId)
        if (unwrap(pendingTerminals)[key] !== undefined)
          setPendingTerminals(key, undefined)
      }
      entry.trackedTerminalIds.clear()
    })
  }

  const resetAll = (): void => {
    if (entries.size > 0) {
      batch(() => {
        for (const [workerId, entry] of entries) {
          entry.disposeMirror()
          entry.engine.reset(emptyWorkerMetaState())
          entry.engine.dispose()
          clearPendingForEntry(workerId, entry)
        }
      })
      entries.clear()
    }
    if (accountScoped)
      onStorageAccountChange(resetAll)
  }

  if (accountScoped)
    onStorageAccountChange(resetAll)

  const engineFor = (workerId: string): SyncEngine<WorkerMetaState, WorkerMetaCmd, WorkerMetaCommitValue> => {
    // Re-register on stable function reference so tests that call
    // `resetStorageAccountForTests()` (which clears account listeners) still
    // exercise account-switch cleanup when a new engine is created.
    if (accountScoped)
      onStorageAccountChange(resetAll)
    const existing = entries.get(workerId)
    if (existing)
      return existing.engine
    const engine = createSyncEngine<WorkerMetaState, WorkerMetaCmd, WorkerMetaCommitValue>({
      lane: 'worker-meta',
      seqScope: `worker-meta:${workerId}`,
      initialState: emptyWorkerMetaState(),
      reducer: reduceWorkerMetaState,
      classifyError: classifyWorkerMetaError,
      coalesceMs: opts?.coalesceMs ?? 0,
      send: (batchEntries, sendOpts) => sendFn(workerId, batchEntries, sendOpts),
    })
    const trackedAgentIds = new Set<string>()
    const trackedTerminalIds = new Set<string>()
    let disposeMirror = () => {}
    createRoot((dispose) => {
      disposeMirror = dispose
      createComputed(() => {
        const spec = engine.speculative()
        batch(() => {
          if (unwrap(pendingWorkers)[workerId] !== spec.pendingWorkerName)
            setPendingWorkers(workerId, spec.pendingWorkerName)
          if (!appearancesEqual(unwrap(pendingAppearances)[workerId], spec.pendingWorkerAppearance))
            setPendingAppearances(workerId, spec.pendingWorkerAppearance)
          syncPendingRecord(workerId, spec.pendingAgentTitles, trackedAgentIds, pendingAgents, setPendingAgents)
          syncPendingRecord(workerId, spec.pendingTerminalTitles, trackedTerminalIds, pendingTerminals, setPendingTerminals)
        })
      })
    })
    entries.set(workerId, {
      engine,
      disposeMirror,
      trackedAgentIds,
      trackedTerminalIds,
    })
    return engine
  }

  const applyAuthoritative = (
    workerId: string,
    patch: WorkerMetaAuthoritativePatch,
    ackedClientSeq: bigint,
    applyOpts?: { bootId?: string },
  ): WorkerMetaState => {
    const engine = engineFor(workerId)
    engine.updateAuthoritative((prev) => {
      const workerName = patch.workerName !== undefined
        ? patch.workerName
        : prev.workerName
      const workerAppearance = patch.workerAppearance !== undefined
        ? patch.workerAppearance
        : prev.workerAppearance
      const agentTitles = applyTitleMapPatch(
        prev.agentTitles,
        patch.agentTitle
          ? { id: patch.agentTitle.agentId, title: patch.agentTitle.title }
          : undefined,
        patch.agentTitles,
        patch.agentRemoved,
        patch.reconcile?.seenAgentIds,
      )
      const terminalTitles = applyTitleMapPatch(
        prev.terminalTitles,
        patch.terminalTitle
          ? { id: patch.terminalTitle.terminalId, title: patch.terminalTitle.title }
          : undefined,
        patch.terminalTitles,
        patch.terminalRemoved,
        patch.reconcile?.seenTerminalIds,
      )
      if (
        workerName === prev.workerName
        && appearancesEqual(workerAppearance, prev.workerAppearance)
        && agentTitles === prev.agentTitles
        && terminalTitles === prev.terminalTitles
      ) {
        return prev
      }
      return {
        workerName,
        workerAppearance,
        agentTitles,
        terminalTitles,
        pendingWorkerName: undefined,
        pendingWorkerAppearance: undefined,
        pendingAgentTitles: EMPTY_TITLES,
        pendingTerminalTitles: EMPTY_TITLES,
      }
    }, Number(ackedClientSeq), applyOpts)
    return engine.speculative()
  }

  const advanceAck = (workerId: string, ackedClientSeq: bigint, applyOpts?: { bootId?: string }): void => {
    const entry = entries.get(workerId)
    if (!entry)
      return
    entry.engine.advanceAck(Number(ackedClientSeq), applyOpts)
  }

  const resetWorker = (workerId: string): void => {
    const entry = entries.get(workerId)
    if (!entry)
      return
    entry.disposeMirror()
    entry.engine.reset(emptyWorkerMetaState())
    entry.engine.dispose()
    clearPendingForEntry(workerId, entry)
    entries.delete(workerId)
  }

  const pendingWorkerName = (workerId: string): string | undefined =>
    readPending(pendingWorkers, workerId)

  const pendingWorkerAppearance = (workerId: string): WorkerAppearanceValue | undefined => {
    const val = pendingAppearances[workerId]
    return val && typeof val === 'object'
      ? { icon: val.icon, color: val.color }
      : undefined
  }

  const pendingAgentTitle = (workerId: string, agentId: string): string | undefined =>
    readPending(pendingAgents, compositeKey(workerId, agentId))

  const pendingTerminalTitle = (workerId: string, terminalId: string): string | undefined =>
    readPending(pendingTerminals, compositeKey(workerId, terminalId))

  const commitWorkerName = async (workerId: string, name: string): Promise<CommitOutcome<string>> =>
    narrowStringOutcome(await engineFor(workerId).commit({ kind: 'renameWorker', name }), name)

  const commitWorkerAppearance = async (
    workerId: string,
    appearance: WorkerAppearanceValue,
  ): Promise<CommitOutcome<WorkerAppearanceValue>> =>
    narrowAppearanceOutcome(
      await engineFor(workerId).commit({
        kind: 'updateWorkerAppearance',
        icon: appearance.icon,
        color: appearance.color,
      }),
      appearance,
    )

  const commitAgentTitle = async (workerId: string, agentId: string, title: string): Promise<CommitOutcome<string>> =>
    narrowStringOutcome(await engineFor(workerId).commit({ kind: 'renameAgent', agentId, title }), title)

  const commitTerminalTitle = async (workerId: string, terminalId: string, title: string): Promise<CommitOutcome<string>> =>
    narrowStringOutcome(await engineFor(workerId).commit({ kind: 'renameTerminal', terminalId, title }), title)

  return {
    engineFor,
    getEngine: (workerId: string) => entries.get(workerId)?.engine,
    applyAuthoritative,
    advanceAck,
    commitWorkerName,
    commitWorkerAppearance,
    commitAgentTitle,
    commitTerminalTitle,
    pendingWorkerName,
    pendingWorkerAppearance,
    pendingAgentTitle,
    pendingTerminalTitle,
    speculativeWorkerName: (workerId: string): string | undefined => {
      const pending = pendingWorkerName(workerId)
      if (pending !== undefined)
        return pending
      return entries.get(workerId)?.engine.speculative().workerName
    },
    speculativeAgentTitle: (workerId: string, agentId: string): string | undefined => {
      const pending = pendingAgentTitle(workerId, agentId)
      if (pending !== undefined)
        return pending
      return entries.get(workerId)?.engine.speculative().agentTitles[agentId]
    },
    speculativeTerminalTitle: (workerId: string, terminalId: string): string | undefined => {
      const pending = pendingTerminalTitle(workerId, terminalId)
      if (pending !== undefined)
        return pending
      return entries.get(workerId)?.engine.speculative().terminalTitles[terminalId]
    },
    resetWorker,
    resetAll,
  }
}

export type WorkerMetaSyncRegistry = ReturnType<typeof createWorkerMetaSyncRegistry>

/** Shared per-Worker `worker-meta` `SyncEngine` registry. */
export const workerMetaSync: WorkerMetaSyncRegistry = createWorkerMetaSyncRegistry({ accountScoped: true })
registerTestResetHook(() => workerMetaSync.resetAll())
