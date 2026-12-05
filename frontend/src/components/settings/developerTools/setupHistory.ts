import type { SetupDestination } from '~/api/developerTools'
import type { SetupReceipt, SetupResultItem, SetupResultSummary } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupBatch, SetupMember } from '~/lib/developerToolsReceipts'
import { checkedReceipt, setupClient, visitSetupDestinations } from '~/api/developerTools'
import { SetupOutcome, SetupRecovery, SetupRunState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'

export interface MemberResult {
  member: SetupMember
  label: string
  receipt?: SetupReceipt
  error?: string
  verifications?: MemberResult[]
  parentReceipt?: SetupReceipt | undefined
}

export function memberFor(d: SetupDestination, operationId: string, recoveryScopeId = d.inventory?.recoveryScopeId): SetupMember & { recoveryScopeId: string } {
  if (!d.inventory || !recoveryScopeId)
    throw new Error('Refresh this destination before continuing.')
  return {
    destinationId: d.inventory.destinationId,
    ...(d.workerId
      ? { workerId: d.workerId }
      : {}),
    operationId,
    recoveryScopeId,
  }
}
export function matchingDestination(member: Pick<SetupMember, 'destinationId' | 'workerId' | 'recoveryScopeId'>, choices: SetupDestination[]) {
  return choices.find(d => d.workerId === member.workerId && d.inventory?.destinationId === member.destinationId
    && !!member.recoveryScopeId && d.inventory.recoveryScopeId === member.recoveryScopeId && !d.error)
}

export async function readOperation(member: SetupMember, choices: SetupDestination[], signal: AbortSignal, options?: { retryUnavailable: boolean }): Promise<MemberResult> {
  const d = choices.find(d => d.route === (member.workerId ?? 'desktop'))
  const label = d?.label ?? (member.workerId
    ? `Worker ${member.workerId}`
    : 'This computer')
  try {
    if (!member.recoveryScopeId)
      throw new Error('The original recovery route for this saved operation is unavailable.')
    if (d && !d.online)
      throw new Error('The reviewed destination is offline.')
    if (d?.inventory && d.inventory.destinationId !== member.destinationId)
      throw new Error('This route now reaches a different destination.')
    // A saved batch can open before inventory discovery returns. The recorded
    // route owns the lookup. The receipt must also match the recorded scope.
    signal.throwIfAborted()
    const result = await setupClient(member.workerId).getSetupResult(member, { signal, ...options })
    return {
      member,
      label,
      receipt: checkedReceipt(member, result.receipt),
    }
  }
  catch (err) {
    signal.throwIfAborted()
    return {
      member,
      label,
      error: formatErrorMessage(err),
    }
  }
}
export async function admissionConfirmed(member: SetupMember, operationId: string, choices: SetupDestination[], signal: AbortSignal): Promise<boolean> {
  const { receipt } = await readOperation({ ...member, operationId }, choices, signal)
  if (!receipt)
    return false
  if (operationId === member.operationId || receipt.state === SetupRunState.RETIRED || receipt.verificationParentOperationId === member.operationId)
    return true
  if (receipt.verificationParentOperationId !== '')
    return false
  // Standalone retries carry an empty parent ID. The original receipt proves
  // that this member was a standalone check.
  return (await readOperation(member, choices, signal)).receipt?.verificationParentOperationId === ''
}

export async function readMember(member: SetupMember, choices: SetupDestination[], signal: AbortSignal): Promise<MemberResult> {
  const [result, verifications] = await Promise.all([
    readOperation(member, choices, signal),
    visitSetupDestinations(member.verificationOperationIds ?? [], operationId => readOperation({
      destinationId: member.destinationId,
      ...(member.workerId
        ? { workerId: member.workerId }
        : {}),
      operationId,
      ...member.recoveryScopeId
        ? { recoveryScopeId: member.recoveryScopeId }
        : {},
    }, choices, signal)),
  ])
  const parentId = result.receipt?.verificationParentOperationId
  const expected = parentId ?? member.operationId
  const parentReceipt = parentId
    ? (await readOperation({ ...member, operationId: parentId }, choices, signal)).receipt
    : result.receipt
  const verifiedChildren = verifications.map((attempt) => {
    if (attempt.receipt && attempt.receipt.state !== SetupRunState.RETIRED && attempt.receipt.verificationParentOperationId !== expected)
      return { member: attempt.member, label: attempt.label, error: 'This verification belongs to another operation.' }
    return { ...attempt, parentReceipt }
  })
  return {
    ...result,
    verifications: verifiedChildren,
    parentReceipt: parentId ? parentReceipt : undefined,
  }
}

export function settledVerification(parent: SetupReceipt | undefined, resourceId: string, revision: string) {
  return !!resourceId && !!revision && !!parent?.items.some(item => item.resourceId === resourceId
    && item.expectedRevision === revision && item.verifiedRevision === revision)
}

const settledOutcomes = new Set([
  SetupOutcome.APPLIED,
  SetupOutcome.UNCHANGED,
  SetupOutcome.KEPT,
  SetupOutcome.SKIPPED,
])

export function verificationReceipt(receipt: SetupReceipt | undefined): boolean {
  return receipt?.verificationParentOperationId !== undefined
}

export function latestVerification(row: MemberResult, item: SetupResultItem) {
  const parent = row.receipt?.verificationParentOperationId ?? row.member.operationId
  return row.verifications?.findLast(({ receipt }) => receipt
    && receipt.state !== SetupRunState.RETIRED
    && receipt.verificationParentOperationId === parent
    && receipt.items.some(candidate => candidate.resourceId === item.resourceId && candidate.expectedRevision === item.expectedRevision))
}

export function verificationRecovery(receipt: SetupReceipt, item: SetupResultItem): SetupRecovery {
  if (receipt.state === SetupRunState.COMPLETE && item.nextAction === SetupRecovery.REINSPECT)
    return SetupRecovery.REINSPECT
  if (receipt.state === SetupRunState.INTERRUPTED || (receipt.state === SetupRunState.COMPLETE && item.nextAction === SetupRecovery.VERIFY))
    return SetupRecovery.VERIFY
  return SetupRecovery.UNSPECIFIED
}

export function hasFinished(result: MemberResult, dismissReinspection = false): boolean {
  const parent = result.receipt?.verificationParentOperationId ?? result.member.operationId
  const verified = new Map<string, Set<string>>()
  // Batch membership records verification attempts in dispatch order. Only
  // a later success can settle an earlier interrupted or failed attempt.
  for (const row of [
    ...(result.verifications ?? []),
  ].reverse().concat(result)) {
    const receipt = row.receipt
    if (!receipt || row.error)
      return false
    if (receipt.state === SetupRunState.RETIRED)
      continue
    if (row !== result && receipt.verificationParentOperationId !== parent)
      return false
    const verifying = verificationReceipt(receipt)
    const interrupted = verifying && receipt.state === SetupRunState.INTERRUPTED && receipt.items.length > 0
    if (!verifying && receipt.state === SetupRunState.INTERRUPTED && receipt.items.length > 0
      && receipt.items.every(item => item.nextAction === SetupRecovery.UNSPECIFIED
        && (settledOutcomes.has(item.outcome) || (!!item.successorOperationId && !!item.successorUnitId)))) {
      continue
    }
    if (receipt.state !== SetupRunState.COMPLETE && !interrupted)
      return false

    for (const item of receipt.items) {
      if (item.nextAction === SetupRecovery.UNSPECIFIED && !interrupted)
        continue
      if (verifying && dismissReinspection && receipt.state === SetupRunState.COMPLETE
        && item.outcome === SetupOutcome.FAILED && item.nextAction === SetupRecovery.REINSPECT) {
        continue
      }
      if (verifying && settledVerification(row.parentReceipt, item.resourceId, item.expectedRevision))
        continue
      if (!verifying || verificationRecovery(receipt, item) === SetupRecovery.UNSPECIFIED
        || !verified.get(item.resourceId)?.has(item.expectedRevision)) {
        return false
      }
    }
    if (!verifying || interrupted)
      continue
    for (const item of receipt.items) {
      if (item.nextAction !== SetupRecovery.UNSPECIFIED || item.outcome !== SetupOutcome.APPLIED
        || !item.resourceId || !item.expectedRevision || item.verifiedRevision !== item.expectedRevision) {
        continue
      }
      let revisions = verified.get(item.resourceId)
      if (!revisions) {
        revisions = new Set()
        verified.set(item.resourceId, revisions)
      }
      revisions.add(item.expectedRevision)
    }
  }
  return true
}

export interface DestinationHistory {
  destination: SetupDestination
  members: SetupMember[]
  summaries: Map<string, SetupResultSummary>
  error?: string
}
export async function discoverHistory(destinations: SetupDestination[], batches: SetupBatch[], signal: AbortSignal): Promise<DestinationHistory[]> {
  return visitSetupDestinations(destinations, async (d) => {
    const members: SetupMember[] = []
    const summaries = new Map<string, SetupResultSummary>()
    try {
      if (!d.inventory || d.error)
        throw new Error(d.error ?? 'Offline')
      const memberIds = new Set(batches.flatMap(b => b.destinations.filter(m => m.workerId === d.workerId && m.destinationId === d.inventory!.destinationId).flatMap(m =>
        [
          m.operationId,
          ...m.verificationOperationIds ?? [],
        ].map(id => JSON.stringify([m.recoveryScopeId, id])))))
      let cursor = ''
      const seen = new Set<string>()
      do {
        signal.throwIfAborted()
        const page = await setupClient(d.workerId).listSetupResults({ destinationId: d.inventory.destinationId, cursor, limit: 50 }, { signal })
        for (const op of page.results) {
          if (!op.recoveryScopeId)
            throw new Error('The destination returned a result without its recovery scope.')
          if (op.recoveryScopeId === d.inventory.recoveryScopeId)
            summaries.set(op.operationId, op)
          const membership = JSON.stringify([op.recoveryScopeId, op.operationId])
          if (!memberIds.has(membership)) {
            members.push(memberFor(d, op.operationId, op.recoveryScopeId))
            memberIds.add(membership)
          }
        }
        cursor = page.nextCursor
        if (cursor && seen.has(cursor))
          throw new Error('The destination returned a repeated history cursor.')
        seen.add(cursor)
      } while (cursor)
      return { destination: d, members, summaries }
    }
    catch (err) {
      signal.throwIfAborted()
      return {
        destination: d,
        members,
        summaries,
        error: formatErrorMessage(err),
      }
    }
  })
}
