import type { LayoutBaseline } from './layoutSync'
import type { LayoutState } from './state'
import type { StorageAccount } from '~/lib/browserStorage'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { LayoutTabRecordSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { LayoutRecordsSchema, LayoutSyncSchema, LayoutTabGroupSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import {
  canAdoptLayoutCheckpoint,
  hasLayoutCheckpointReadAuthority,
  KEY_LAYOUT_CHECKPOINT,
  localStorageDrop,
  localStorageStore,
  onAccountDataDeleted,
  onStorageAccountChange,
  readPreparedLayoutCheckpoint,
  storageAccountId,
  storageAccountUserId,
} from '~/lib/browserStorage'
import { cancelIdle, requestIdle } from '~/lib/idleCallback'
import { applyLayoutRecords } from './layoutSync'
import { comparePinnedFirst } from './state'

const MAX_BYTES = 2 * 1024 * 1024
const WRITE_INTERVAL_MS = 5000

export interface LayoutCheckpointAttempt {
  baseline: LayoutBaseline | undefined
  isValid: () => boolean
}

interface Candidate {
  account: StorageAccount
  generation: number
  expiresAt: number
  baseline: LayoutBaseline
}

export async function loadLayoutCheckpoint(account: StorageAccount): Promise<Candidate | undefined> {
  try {
    const row = await readPreparedLayoutCheckpoint(account)
    if (!row || !(row.value instanceof Uint8Array) || row.value.length > MAX_BYTES)
      return
    const sync = fromBinary(LayoutSyncSchema, row.value)
    if (sync.baseId || sync.body.case !== 'records')
      return
    const baseline = applyLayoutRecords(sync, sync.body.value, storageAccountUserId(account))
    return { account, generation: row.generation, expiresAt: row.expiresAt, baseline }
  }
  catch {
    // Unavailable storage and malformed graphs both require a full bootstrap.
    return undefined
  }
}

let prepared: Candidate | undefined

function usable(candidate: Candidate | undefined): candidate is Candidate {
  return !!candidate && candidate.account === storageAccountId()
    && canAdoptLayoutCheckpoint(candidate.account, candidate.generation, candidate.expiresAt)
}

export function handOffLayoutCheckpoint(candidate?: Candidate): void {
  prepared = usable(candidate) ? candidate : undefined
}

function takeLayoutCheckpoint(account: StorageAccount): Candidate | undefined {
  const candidate = prepared
  prepared = undefined
  if (usable(candidate) && candidate.account === account)
    return candidate
  return undefined
}

function compare(a: string, b: string) {
  return a < b ? -1 : Number(a > b)
}

function encode(baseline: LayoutBaseline) {
  const { id, state } = baseline
  const records = create(LayoutRecordsSchema, {
    workspaces: Object.values(state.workspaces).map(ws => ({ ...ws, pins: [...ws.pins] })),
    nodes: Object.values(state.nodes).map(n => ({
      ...n,
      ratios: [...n.ratios],
      rowRatios: [...n.rowRatios],
      colRatios: [...n.colRatios],
    })),
    floatingWindows: Object.values(state.floatingWindows),
  })
  const tabs = Object.values(state.tabs).sort((a, b) =>
    compare(a.workspaceId, b.workspaceId) || compare(a.tileId, b.tileId) || compare(a.workerId, b.workerId)
    || comparePinnedFirst(a, b) || compare(a.position, b.position) || compare(a.tabId, b.tabId))
  let previous = ''
  for (const { workspaceId, tileId, workerId, tabId, tabType, position, ...fields } of tabs) {
    let group = records.groups.at(-1)
    if (!group || group.workspaceId !== workspaceId || group.tileId !== tileId || group.workerId !== workerId) {
      group = create(LayoutTabGroupSchema, { workspaceId, tileId, workerId })
      records.groups.push(group)
      previous = ''
    }
    let prefix = 0
    while (prefix < position.length && previous[prefix] === position[prefix])
      prefix++
    group.sharedPrefixLengths.push(prefix)
    group.tabs.push(create(LayoutTabRecordSchema, { ...fields, tab: { tabId, tabType }, position: position.slice(prefix) }))
    previous = position
  }
  return toBinary(LayoutSyncSchema, create(LayoutSyncSchema, {
    userId: state.userId,
    rev: state.rev,
    snapshotId: id,
    body: { case: 'records', value: records },
  }))
}

export function saveLayoutCheckpoint(account: StorageAccount, baseline: LayoutBaseline): void {
  if (account !== storageAccountId() || baseline.state.userId !== storageAccountUserId(account))
    return
  const bytes = encode(baseline)
  if (bytes.length > MAX_BYTES)
    localStorageDrop(KEY_LAYOUT_CHECKPOINT)
  else
    localStorageStore(KEY_LAYOUT_CHECKPOINT, bytes)
}

function sameGraph(a: LayoutState | undefined, b: LayoutState) {
  return a && a.tabs === b.tabs && a.nodes === b.nodes
    && a.workspaces === b.workspaces && a.floatingWindows === b.floatingWindows
}

// Each layout runtime owns its pending write. Storage captures the account,
// generation and bytes synchronously, so no completion can change this state.
export function createLayoutCheckpointStream() {
  let current: LayoutBaseline | undefined
  let candidate: Candidate | undefined
  let saved: LayoutState | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let idle: number | undefined
  let nextWrite = 0
  let resetGeneration = 0

  function reset() {
    resetGeneration++
    if (idle !== undefined)
      cancelIdle(idle)
    clearTimeout(timer)
    timer = undefined
    idle = undefined
    current = undefined
    candidate = undefined
    saved = undefined
    nextWrite = 0
  }

  const unsubscribe = onStorageAccountChange(reset)
  const forget = onAccountDataDeleted(() => handOffLayoutCheckpoint())

  function accept(next: LayoutBaseline) {
    const account = storageAccountId()
    candidate = undefined
    current = next
    if (!account || sameGraph(saved, next.state) || idle !== undefined || timer !== undefined)
      return
    function schedule() {
      timer = undefined
      idle = requestIdle(() => {
        idle = undefined
        if (!account || !current || sameGraph(saved, current.state))
          return
        saveLayoutCheckpoint(account, current)
        saved = current.state
        nextWrite = performance.now() + WRITE_INTERVAL_MS
      })
    }
    const delay = nextWrite - performance.now()
    if (delay > 0)
      timer = setTimeout(schedule, delay)
    else
      schedule()
  }

  return {
    beginAttempt(account: StorageAccount | null): LayoutCheckpointAttempt {
      if (!current && account)
        candidate ??= takeLayoutCheckpoint(account)
      if (candidate && (!usable(candidate) || candidate.account !== account))
        candidate = undefined
      if (candidate)
        saved = candidate.baseline.state
      const storageGeneration = candidate?.generation
      const attemptGeneration = resetGeneration
      return {
        baseline: current ?? candidate?.baseline,
        // Expiry limits new attempts. Each response still requires permission
        // to use the storage generation that supplied its baseline.
        isValid: () => resetGeneration === attemptGeneration && (storageGeneration === undefined
          || (account !== null && account === storageAccountId() && hasLayoutCheckpointReadAuthority(account, storageGeneration))),
      }
    },
    accept,
    reset,
    discard(reason: 'scope' | 'invalid') {
      reset()
      if (reason === 'invalid' && storageAccountId())
        localStorageDrop(KEY_LAYOUT_CHECKPOINT)
    },
    dispose() {
      unsubscribe()
      forget()
      reset()
    },
  }
}
