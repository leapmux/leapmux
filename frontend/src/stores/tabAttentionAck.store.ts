import type { Tab } from './tab.types'
import type { AckTabAttentionResponse, TabAttentionState } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createEffect, createSignal, getOwner, onCleanup, untrack } from 'solid-js'
import { createStore, produce, reconcile, unwrap } from 'solid-js/store'
import { workerPrivate } from '~/api/workerRpc'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { hasStorageAccount, KEY_PENDING_ATTENTION_ACKS, localStorageGet, localStorageHas, localStorageRemove, localStorageSet, onStorageAccountChange, onStorageChanged, storedKeyFor } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createLogger } from '~/lib/logger'

const log = createLogger('tabAttentionAck')

export type AttentionTabKind = 'agent' | 'terminal'

export interface AttentionTabRef {
  workerId: string
  tabType: AttentionTabKind
  tabId: string
}

export interface ConfirmedAttentionSeq {
  attentionSeq: number | bigint
  ackSeq: number | bigint
}

export type PersistedPendingAttentionAcks = Record<string, Record<string, number>>

export const DEFAULT_ATTENTION_ACK_BASE_BACKOFF_MS = 2000
export const DEFAULT_ATTENTION_ACK_MAX_BACKOFF_MS = 60_000

export function attentionStorageTabKey(tabType: AttentionTabKind, tabId: string): string {
  return `${tabType}:${tabId}`
}

export function attentionTabKindFromProto(tabType: TabType): AttentionTabKind | null {
  if (tabType === TabType.AGENT)
    return 'agent'
  if (tabType === TabType.TERMINAL)
    return 'terminal'
  return null
}

export function protoTabTypeFromAttentionKind(tabType: AttentionTabKind): TabType {
  return tabType === 'agent'
    ? TabType.AGENT
    : TabType.TERMINAL
}

function parseAttentionStorageTabKey(key: string): { tabType: AttentionTabKind, tabId: string } | null {
  if (key.startsWith('agent:')) {
    const tabId = key.slice('agent:'.length)
    return tabId
      ? { tabType: 'agent', tabId }
      : null
  }
  if (key.startsWith('terminal:')) {
    const tabId = key.slice('terminal:'.length)
    return tabId
      ? { tabType: 'terminal', tabId }
      : null
  }
  return null
}

function normalizeThroughSeq(seq: number | bigint): number {
  const num = typeof seq === 'bigint'
    ? Number(seq)
    : seq
  return Number.isSafeInteger(num) && num > 0
    ? num
    : 0
}

function compositePendingKey(workerId: string, tabKey: string): string {
  return `${workerId}\0${tabKey}`
}

function isPermanentAckRejection(err: unknown): boolean {
  const code = err instanceof ChannelError
    ? (err.source === 'rpc'
        ? err.code
        : undefined)
    : (err instanceof ConnectError
        ? err.code
        : undefined)
  return (
    code === Code.NotFound
    || code === Code.PermissionDenied
    || code === Code.FailedPrecondition
    || code === Code.InvalidArgument
  )
}

function loadPersistedPendingAcks(): PersistedPendingAttentionAcks {
  if (!hasStorageAccount())
    return {}
  const raw = localStorageGet<unknown>(KEY_PENDING_ATTENTION_ACKS)
  if (!raw || typeof raw !== 'object' || Array.isArray(raw))
    return {}
  const out: PersistedPendingAttentionAcks = {}
  for (const [workerId, workerMap] of Object.entries(raw as Record<string, unknown>)) {
    if (!workerId || !workerMap || typeof workerMap !== 'object' || Array.isArray(workerMap))
      continue
    const cleanWorker: Record<string, number> = {}
    let hasEntries = false
    for (const [tabKey, rawSeq] of Object.entries(workerMap as Record<string, unknown>)) {
      if (!parseAttentionStorageTabKey(tabKey))
        continue
      const seq = typeof rawSeq === 'number'
        ? normalizeThroughSeq(rawSeq)
        : 0
      if (seq > 0) {
        cleanWorker[tabKey] = seq
        hasEntries = true
      }
    }
    if (hasEntries)
      out[workerId] = cleanWorker
  }
  return out
}

function snapshotPendingAcks(byWorker: PersistedPendingAttentionAcks): PersistedPendingAttentionAcks {
  const raw = unwrap(byWorker)
  const clean: PersistedPendingAttentionAcks = {}
  for (const [workerId, workerMap] of Object.entries(raw)) {
    if (!workerId || !workerMap)
      continue
    const cleanWorker: Record<string, number> = {}
    let hasEntries = false
    for (const [tabKey, seq] of Object.entries(workerMap)) {
      if (seq > 0) {
        cleanWorker[tabKey] = seq
        hasEntries = true
      }
    }
    if (hasEntries)
      clean[workerId] = cleanWorker
  }
  return clean
}

function persistPendingAcks(byWorker: PersistedPendingAttentionAcks): void {
  if (!hasStorageAccount())
    return
  const clean = snapshotPendingAcks(byWorker)
  if (Object.keys(clean).length === 0) {
    if (localStorageHas(KEY_PENDING_ATTENTION_ACKS))
      localStorageRemove(KEY_PENDING_ATTENTION_ACKS)
    return
  }
  localStorageSet(KEY_PENDING_ATTENTION_ACKS, clean)
}

export interface CreateTabAttentionAckStoreOpts {
  /** Override RPC sender for tests; defaults to `workerPrivate.ackTabAttention`. */
  sendAck?: (
    workerId: string,
    tab: { tabType: TabType, tabId: string },
    throughSeq: bigint,
  ) => Promise<AckTabAttentionResponse | undefined>
  /** Clock source for retry backoff; defaults to `Date.now`. */
  now?: () => number
  /** Base exponential backoff delay in milliseconds after a transient RPC failure. */
  baseBackoffMs?: number
  /** Maximum backoff delay in milliseconds after repeated transient RPC failures. */
  maxBackoffMs?: number
}

interface BackoffState {
  attempts: number
  nextAllowedAt: number
}

/**
 * Reactive optimistic Needs Attention ack store with account-scoped offline
 * persistence (`KEY_PENDING_ATTENTION_ACKS`), per-`(workerId, tabKey)` backoff
 * on transient failures, and bootstrap/live confirmation pruning.
 */
export function createTabAttentionAckStore(opts: CreateTabAttentionAckStoreOpts = {}) {
  const sendAck = opts.sendAck
    ?? ((workerId, tab, throughSeq) => workerPrivate.ackTabAttention(workerId, { tab, throughSeq }))
  const now = opts.now ?? Date.now
  const baseBackoffMs = opts.baseBackoffMs ?? DEFAULT_ATTENTION_ACK_BASE_BACKOFF_MS
  const maxBackoffMs = opts.maxBackoffMs ?? DEFAULT_ATTENTION_ACK_MAX_BACKOFF_MS

  const [state, setState] = createStore<{ byWorker: PersistedPendingAttentionAcks }>({
    byWorker: loadPersistedPendingAcks(),
  })

  const inFlight = new Map<string, number>()
  const backoff = new Map<string, BackoffState>()
  let generation = 0

  const currentPending = (workerId: string, tabKey: string): number =>
    unwrap(state.byWorker)[workerId]?.[tabKey] ?? 0

  const setPendingSeq = (workerId: string, tabKey: string, seq: number): boolean => {
    const prev = currentPending(workerId, tabKey)
    if (seq <= prev)
      return false
    setState(produce((s) => {
      const workerMap = s.byWorker[workerId] ?? {}
      workerMap[tabKey] = seq
      s.byWorker[workerId] = workerMap
    }))
    persistPendingAcks(state.byWorker)
    return true
  }

  const pruneEntries = (workerId: string, tabKeys: readonly string[]): void => {
    if (tabKeys.length === 0)
      return
    let changed = false
    setState(produce((s) => {
      const workerMap = s.byWorker[workerId]
      if (!workerMap)
        return
      for (const tabKey of tabKeys) {
        if (workerMap[tabKey] !== undefined) {
          delete workerMap[tabKey]
          changed = true
        }
      }
      if (Object.keys(workerMap).length === 0)
        delete s.byWorker[workerId]
    }))
    if (changed)
      persistPendingAcks(state.byWorker)
  }

  const dispatchAck = (
    workerId: string,
    tabType: AttentionTabKind,
    tabId: string,
    tabKey: string,
    targetSeq: number,
  ): void => {
    const compKey = compositePendingKey(workerId, tabKey)
    inFlight.set(compKey, targetSeq)
    const callGeneration = generation
    const protoType = protoTabTypeFromAttentionKind(tabType)

    let promise: Promise<AckTabAttentionResponse | undefined>
    try {
      promise = Promise.resolve(sendAck(workerId, { tabType: protoType, tabId }, BigInt(targetSeq)))
    }
    catch (err) {
      promise = Promise.reject(err)
    }

    void promise
      .then((resp) => {
        if (callGeneration !== generation)
          return
        inFlight.delete(compKey)
        backoff.delete(compKey)
        const latest = currentPending(workerId, tabKey)
        if (latest === 0)
          return
        if (latest > targetSeq) {
          dispatchAck(workerId, tabType, tabId, tabKey, latest)
          return
        }
        const confirmed = resp?.state
        if (!confirmed) {
          pruneEntries(workerId, [tabKey])
          return
        }
        const confirmedAck = Number(confirmed.ackSeq)
        const confirmedAttention = Number(confirmed.attentionSeq)
        if (confirmedAck >= latest || confirmedAck >= confirmedAttention)
          pruneEntries(workerId, [tabKey])
      })
      .catch((err: unknown) => {
        if (callGeneration !== generation)
          return
        inFlight.delete(compKey)
        if (isPermanentAckRejection(err)) {
          backoff.delete(compKey)
          pruneEntries(workerId, [tabKey])
          log.debug('Pruned attention ack after permanent rejection', { workerId, tabKey, err })
          return
        }
        const prev = backoff.get(compKey)
        const attempts = (prev?.attempts ?? 0) + 1
        const delay = Math.min(maxBackoffMs, baseBackoffMs * (2 ** (attempts - 1)))
        backoff.set(compKey, {
          attempts,
          nextAllowedAt: now() + delay,
        })
        log.debug('Queued attention ack after transient failure', {
          workerId,
          tabKey,
          attempts,
          delay,
          err,
        })
      })
  }

  const reloadForAccount = (): void => {
    generation += 1
    inFlight.clear()
    backoff.clear()
    setState('byWorker', reconcile(loadPersistedPendingAcks()))
  }

  const unsubscribeAccount = onStorageAccountChange(reloadForAccount)
  const unsubscribeChanges = onStorageChanged((keys) => {
    if (keys === null) {
      setState('byWorker', reconcile(loadPersistedPendingAcks()))
      return
    }
    const storedKey = storedKeyFor(KEY_PENDING_ATTENTION_ACKS)
    if (storedKey !== null && keys.has(storedKey))
      setState('byWorker', reconcile(loadPersistedPendingAcks()))
  })
  if (getOwner()) {
    onCleanup(() => {
      unsubscribeAccount()
      unsubscribeChanges()
    })
  }

  return {
    /**
     * Reactive highest optimistic `throughSeq` awaiting Worker confirmation for
     * `(workerId, tabType, tabId)`, or `0` when none is pending.
     */
    pendingAckSeq(workerId: string, tabType: AttentionTabKind | TabType, tabId: string): number {
      if (!workerId || !tabId)
        return 0
      const kind = typeof tabType === 'string'
        ? tabType
        : attentionTabKindFromProto(tabType)
      if (!kind)
        return 0
      return state.byWorker[workerId]?.[attentionStorageTabKey(kind, tabId)] ?? 0
    },

    /**
     * Optimistically acknowledge Needs Attention through `throughSeq` (0 ms UI
     * hide), persist to `KEY_PENDING_ATTENTION_ACKS`, and send `AckTabAttention`
     * unless an RPC is already in flight or backed off for this tab.
     */
    ack(tab: AttentionTabRef, throughSeq: number | bigint): void {
      if (!tab.workerId || !tab.tabId)
        return
      const seq = normalizeThroughSeq(throughSeq)
      if (seq <= 0)
        return
      const tabKey = attentionStorageTabKey(tab.tabType, tab.tabId)
      setPendingSeq(tab.workerId, tabKey, seq)
      const effectiveTarget = currentPending(tab.workerId, tabKey)
      if (effectiveTarget <= 0)
        return
      const compKey = compositePendingKey(tab.workerId, tabKey)
      if (inFlight.has(compKey))
        return
      const wait = backoff.get(compKey)
      if (wait && now() < wait.nextAllowedAt)
        return
      dispatchAck(tab.workerId, tab.tabType, tab.tabId, tabKey, effectiveTarget)
    },

    /**
     * Prune a pending ack when a live `TabAttentionState` update confirms
     * `ackSeq >= throughSeq` or clears the row (`attentionSeq === 0 && ackSeq === 0`).
     */
    observeConfirmedAttention(
      workerId: string,
      attention: Pick<TabAttentionState, 'tab' | 'attentionSeq' | 'ackSeq'>,
    ): void {
      if (!workerId || !attention.tab?.tabId)
        return
      const kind = attentionTabKindFromProto(attention.tab.tabType)
      if (!kind)
        return
      const tabKey = attentionStorageTabKey(kind, attention.tab.tabId)
      const pending = currentPending(workerId, tabKey)
      if (pending <= 0)
        return
      const ackSeq = Number(attention.ackSeq)
      const attentionSeq = Number(attention.attentionSeq)
      if (ackSeq >= pending || (attentionSeq === 0 && ackSeq === 0)) {
        backoff.delete(compositePendingKey(workerId, tabKey))
        pruneEntries(workerId, [tabKey])
      }
    },

    /** Drop any pending ack and backoff state for a removed tab. */
    pruneTab(workerId: string, tabType: AttentionTabKind, tabId: string): void {
      if (!workerId || !tabId)
        return
      const tabKey = attentionStorageTabKey(tabType, tabId)
      backoff.delete(compositePendingKey(workerId, tabKey))
      pruneEntries(workerId, [tabKey])
    },

    /**
     * Reconcile persisted pending acks for `workerId` at `WorkerBootstrapComplete`:
     * - Prune entries whose tab is absent from `openTabKeys`.
     * - Prune entries already confirmed (`confirmed.ackSeq >= throughSeq` or zero row).
     * - Clear backoff and replay remaining unconfirmed entries immediately.
     */
    reconcileWorkerBootstrap(
      workerId: string,
      confirmedAttention: ReadonlyMap<string, ConfirmedAttentionSeq>,
      openTabKeys: ReadonlySet<string>,
    ): void {
      if (!workerId)
        return
      const workerEntries = unwrap(state.byWorker)[workerId]
      if (!workerEntries)
        return
      const toPrune: string[] = []
      const toReplay: Array<{ tabType: AttentionTabKind, tabId: string, tabKey: string, throughSeq: number }> = []
      for (const [tabKey, throughSeq] of Object.entries(workerEntries)) {
        const parsed = parseAttentionStorageTabKey(tabKey)
        const compKey = compositePendingKey(workerId, tabKey)
        if (!parsed || !openTabKeys.has(tabKey)) {
          backoff.delete(compKey)
          toPrune.push(tabKey)
          continue
        }
        const confirmed = confirmedAttention.get(tabKey)
        if (confirmed !== undefined) {
          const confirmedAck = Number(confirmed.ackSeq)
          const confirmedAtt = Number(confirmed.attentionSeq)
          if (confirmedAck >= throughSeq || (confirmedAtt === 0 && confirmedAck === 0)) {
            backoff.delete(compKey)
            toPrune.push(tabKey)
            continue
          }
        }
        backoff.delete(compKey)
        toReplay.push({
          tabType: parsed.tabType,
          tabId: parsed.tabId,
          tabKey,
          throughSeq,
        })
      }
      if (toPrune.length > 0)
        pruneEntries(workerId, toPrune)
      for (const item of toReplay) {
        const compKey = compositePendingKey(workerId, item.tabKey)
        if (!inFlight.has(compKey))
          dispatchAck(workerId, item.tabType, item.tabId, item.tabKey, item.throughSeq)
      }
    },

    /** Clear in-memory state and fence any in-flight RPCs on account end. */
    reset(): void {
      generation += 1
      inFlight.clear()
      backoff.clear()
      setState('byWorker', reconcile({}))
    },
  }
}

export type TabAttentionAckStore = ReturnType<typeof createTabAttentionAckStore>

export interface VisibleFocusedAttentionAutoAckOpts {
  attentionAck: Pick<TabAttentionAckStore, 'ack' | 'pendingAckSeq'>
  activeWorkspaceTabs: () => readonly Tab[]
  isTabVisible: (tab: Tab) => boolean
  isWorkspaceArchived: (workspaceId: string) => boolean
  canWriteTab?: (tab: Tab) => boolean
}

function readWindowVisibleAndFocused(): boolean {
  if (typeof document === 'undefined')
    return false
  return document.visibilityState === 'visible' && document.hasFocus()
}

/**
 * Automatically acknowledge Needs Attention for any tab currently visible in
 * the active workspace while the document is visible AND focused, skipping
 * archived workspaces and read-only sessions.
 */
export function useVisibleFocusedAttentionAutoAck(opts: VisibleFocusedAttentionAutoAckOpts): void {
  const [windowVisibleAndFocused, setWindowVisibleAndFocused] = createSignal(readWindowVisibleAndFocused())

  if (typeof document !== 'undefined' && typeof window !== 'undefined') {
    const syncFocusState = () => {
      setWindowVisibleAndFocused(readWindowVisibleAndFocused())
    }
    document.addEventListener('visibilitychange', syncFocusState)
    window.addEventListener('focus', syncFocusState)
    window.addEventListener('blur', syncFocusState)
    onCleanup(() => {
      document.removeEventListener('visibilitychange', syncFocusState)
      window.removeEventListener('focus', syncFocusState)
      window.removeEventListener('blur', syncFocusState)
    })
  }

  createEffect(() => {
    if (!windowVisibleAndFocused())
      return
    const tabs = opts.activeWorkspaceTabs()
    const toAck: Array<{ ref: AttentionTabRef, seq: number }> = []
    for (const tab of tabs) {
      const workerId = tab.workerId
      if (!workerId)
        continue
      const tabType = attentionTabKindFromProto(tab.type)
      if (!tabType)
        continue
      const attentionSeq = Number(tab.attentionSeq ?? 0n)
      if (attentionSeq <= 0)
        continue
      if (!opts.isTabVisible(tab))
        continue
      if (opts.isWorkspaceArchived(tab.workspaceId))
        continue
      if (opts.canWriteTab && !opts.canWriteTab(tab))
        continue
      const ackSeq = Number(tab.ackSeq ?? 0n)
      // Read pendingAckSeq untracked so a permanent rejection pruning it back
      // to 0 never re-triggers this effect in a tight retry loop.
      const pending = untrack(() => opts.attentionAck.pendingAckSeq(workerId, tabType, tab.id))
      if (attentionSeq <= Math.max(ackSeq, pending))
        continue
      toAck.push({
        ref: { workerId, tabType, tabId: tab.id },
        seq: attentionSeq,
      })
    }
    if (toAck.length === 0)
      return
    batch(() => {
      for (const item of toAck)
        opts.attentionAck.ack(item.ref, item.seq)
    })
  })
}
