import type { HLC, UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { CrdtOp, OpBatch } from '~/generated/proto/leapmux/v1/user_ops_pb'
import type { StorageWrite } from '~/lib/browserStorage'
import { fromBinary, toBinary } from '@bufbuild/protobuf'
import { OpBatchSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { loadCrdtOutboxBatches, localStorageDrop, localStorageStore, PREFIX_CRDT_OUTBOX_BATCH } from '~/lib/browserStorage'
import { hlcCmp, hlcIsZero } from './hlc'
import { isPinBatch, opHasIdentity, pinWorkspaceId, validPinId } from './ops'

export type OutboxBatchKind = 'pin' | 'ordinary'

export function stageOutboxBatch(batch: OpBatch): StorageWrite {
  return localStorageStore(`${PREFIX_CRDT_OUTBOX_BATCH}${batch.batchId}`, toBinary(OpBatchSchema, batch))
}

export function dropOutboxBatch(batchId: string): StorageWrite {
  return localStorageDrop(`${PREFIX_CRDT_OUTBOX_BATCH}${batchId}`)
}

function isValidStoredPinBatch(id: string, batch: OpBatch): boolean {
  const workspaceId = pinWorkspaceId(batch)
  if (!workspaceId || !validPinId(id) || batch.batchId !== id || batch.epoch <= 0n
    || batch.structuralTabClosePlans.length || batch.tabClosePlans.length) {
    return false
  }
  const seen = new Set<string>()
  const valid = batch.ops.every((op) => {
    const body = op.body
    if (!opHasIdentity(op) || !validPinId(op.opId) || !op.clientHlc || op.canonicalHlc)
      return false
    if (body.case === 'addCheckoutPin')
      return batch.ops.length === 1
    if (body.case !== 'removeCheckoutPin' || body.value.workspaceId !== workspaceId || seen.has(body.value.pinId))
      return false
    seen.add(body.value.pinId)
    return true
  })
  return valid && new Set(batch.ops.map(op => op.opId)).size === batch.ops.length
}

function minBatchClientHlc(batch: OpBatch): HLC | undefined {
  let min: HLC | undefined
  for (const op of batch.ops) {
    if (!op.clientHlc)
      continue
    if (!min || hlcCmp(op.clientHlc, min) < 0)
      min = op.clientHlc
  }
  return min
}

function compareStoredBatches(a: OpBatch, b: OpBatch): number {
  const hlcA = minBatchClientHlc(a)
  const hlcB = minBatchClientHlc(b)
  if (hlcA && hlcB) {
    const diff = hlcCmp(hlcA, hlcB)
    if (diff !== 0)
      return diff
  }
  else if (hlcA) {
    return -1
  }
  else if (hlcB) {
    return 1
  }
  return a.batchId < b.batchId
    ? -1
    : a.batchId > b.batchId
      ? 1
      : 0
}

export async function readOutboxBatches(kind?: OutboxBatchKind): Promise<OpBatch[]> {
  const batches: OpBatch[] = []
  for (const [id, bytes] of await loadCrdtOutboxBatches()) {
    try {
      const batch = fromBinary(OpBatchSchema, bytes)
      if (batch.batchId === '' || batch.batchId !== id || batch.ops.length === 0)
        continue
      const pin = isPinBatch(batch)
      if (kind === 'pin' && !pin)
        continue
      if (kind === 'ordinary' && pin)
        continue
      if (pin && !isValidStoredPinBatch(id, batch))
        continue
      batches.push(batch)
    }
    catch {
      // Skip only the unreadable entry. Other windows own independent edits.
    }
  }
  batches.sort(compareStoredBatches)
  return batches
}

/**
 * Whether replaying batch would overwrite canonical state that is at least as
 * new as the batch's original client HLC. One stale operation drops the whole
 * atomic batch; trimming it would violate server completeness rules.
 */
export function outboxBatchIsStale(batch: OpBatch, state: UserCrdtState, currentEpoch: bigint): boolean {
  if (batch.tabClosePlans.length || batch.structuralTabClosePlans.length)
    return false
  if (isPinBatch(batch))
    return batch.ops.every(op => opIsStale(op, state))
  const previousEpoch = currentEpoch - 1n
  if (batch.epoch <= 0n || (batch.epoch !== currentEpoch && batch.epoch !== previousEpoch))
    return true
  return batch.ops.some(op => opIsStale(op, state))
}

function opIsStale(op: CrdtOp, state: UserCrdtState): boolean {
  const clientHlc = op.clientHlc
  if (!clientHlc)
    return true
  const body = op.body
  switch (body.case) {
    case 'setNodeRegister': {
      const node = state.nodes[body.value.nodeId]
      if (!node)
        return false
      switch (body.value.field.case) {
        case 'parentId':
          return node.parentId !== ''
        case 'kind':
          return registerIsNewer(node.kind?.hlc, clientHlc)
        case 'position':
          return registerIsNewer(node.position?.hlc, clientHlc)
        case 'direction':
          return registerIsNewer(node.direction?.hlc, clientHlc)
        case 'ratios':
          return registerIsNewer(node.ratios?.hlc, clientHlc)
        case 'rows':
          return registerIsNewer(node.rows?.hlc, clientHlc)
        case 'cols':
          return registerIsNewer(node.cols?.hlc, clientHlc)
        case 'rowRatios':
          return registerIsNewer(node.rowRatios?.hlc, clientHlc)
        case 'colRatios':
          return registerIsNewer(node.colRatios?.hlc, clientHlc)
        default:
          return true
      }
    }
    case 'tombstoneNode':
      return registerIsNewer(state.nodes[body.value.nodeId]?.tombstoneAt, clientHlc)
    case 'setTabRegister': {
      const tabId = body.value.tab?.tabId ?? ''
      const tab = state.tabs[tabId]
      if (!tab)
        return false
      switch (body.value.field.case) {
        case 'tileId':
          return registerIsNewer(tab.tileId?.hlc, clientHlc)
        case 'position':
          return registerIsNewer(tab.position?.hlc, clientHlc)
        case 'workerId':
          return registerIsNewer(tab.workerId?.hlc, clientHlc)
        case 'displayMode':
          return registerIsNewer(tab.displayMode?.hlc, clientHlc)
        case 'fileViewMode':
          return registerIsNewer(tab.fileViewMode?.hlc, clientHlc)
        case 'fileDiffBase':
          return registerIsNewer(tab.fileDiffBase?.hlc, clientHlc)
        case 'parentTabId':
          return registerIsNewer(tab.parentTabId?.hlc, clientHlc)
        case 'nativeRootAgentId':
          return registerIsNewer(tab.nativeRootAgentId?.hlc, clientHlc)
        default:
          return true
      }
    }
    case 'tombstoneTab':
      return registerIsNewer(state.tabs[body.value.tab?.tabId ?? '']?.tombstoneAt, clientHlc)
    case 'reviveTab':
      return registerIsNewer(state.tabs[body.value.tab?.tabId ?? '']?.revivedAt, clientHlc)
    case 'setFloatingWindowRegister': {
      const win = state.floatingWindows[body.value.windowId]
      if (!win)
        return false
      switch (body.value.field.case) {
        case 'rootNodeId':
          return win.rootNodeId !== ''
        case 'workspaceId':
          return registerIsNewer(win.workspaceId?.hlc, clientHlc)
        case 'x':
          return registerIsNewer(win.x?.hlc, clientHlc)
        case 'y':
          return registerIsNewer(win.y?.hlc, clientHlc)
        case 'width':
          return registerIsNewer(win.width?.hlc, clientHlc)
        case 'height':
          return registerIsNewer(win.height?.hlc, clientHlc)
        case 'opacity':
          return registerIsNewer(win.opacity?.hlc, clientHlc)
        default:
          return true
      }
    }
    case 'tombstoneFloatingWindow':
      return registerIsNewer(state.floatingWindows[body.value.windowId]?.tombstoneAt, clientHlc)
    case 'addCheckoutPin':
    case 'removeCheckoutPin': {
      if (!opHasIdentity(op))
        return true
      const ws = state.workspaces[body.value.workspaceId]
      if (!ws)
        return true
      const pin = ws.pins[body.value.pinId]
      return body.case === 'addCheckoutPin'
        ? Boolean(pin)
        : !pin || !hlcIsZero(pin.removedAt)
    }
    case 'createWorkspace':
    case 'tombstoneWorkspace':
    default:
      // Hub-only or unknown operations must never be restored from a browser
      // outbox.
      return true
  }
}

function registerIsNewer(current: HLC | undefined, submitted: HLC): boolean {
  return current !== undefined && hlcCmp(current, submitted) >= 0
}
