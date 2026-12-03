import type { MemberResult } from './SetupResults'
import type { SetupDestination } from '~/api/developerTools'
import type { SetupResultSummary } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupBatch, SetupMember } from '~/lib/developerToolsReceipts'
import { checkedReceipt, setupClient, visitSetupDestinations } from '~/api/developerTools'
import { SetupRunState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'

export function memberFor(d: SetupDestination, operationId: string): SetupMember {
  if (!d.inventory)
    throw new Error('Refresh this destination before continuing.')
  return {
    destinationId: d.inventory.destinationId,
    ...(d.workerId
      ? { workerId: d.workerId }
      : {}),
    operationId,
  }
}
export function matchingDestination(member: SetupMember, choices: SetupDestination[]) {
  return choices.find(d => d.workerId === member.workerId && d.inventory?.destinationId === member.destinationId && !d.error)
}

async function readOperation(member: SetupMember, choices: SetupDestination[], signal: AbortSignal): Promise<MemberResult> {
  const d = choices.find(d => d.route === (member.workerId ?? 'desktop'))
  const label = d?.label ?? (member.workerId
    ? `Worker ${member.workerId}`
    : 'This computer')
  try {
    if (d && !d.online)
      throw new Error('The reviewed destination is offline.')
    if (d?.inventory && d.inventory.destinationId !== member.destinationId)
      throw new Error('This route now reaches a different destination.')
    // A saved batch can open before inventory discovery returns. The recorded
    // route owns the lookup and the receipt must match both recorded IDs.
    signal.throwIfAborted()
    const result = await setupClient(member.workerId).getSetupResult(member, { signal })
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
export async function readMember(member: SetupMember, choices: SetupDestination[], signal: AbortSignal): Promise<MemberResult> {
  const [result, verifications] = await Promise.all([
    readOperation(member, choices, signal),
    visitSetupDestinations(member.verificationOperationIds ?? [], operationId => readOperation({
      destinationId: member.destinationId,
      ...(member.workerId
        ? { workerId: member.workerId }
        : {}),
      operationId,
    }, choices, signal)),
  ])
  const expected = result.receipt?.verificationParentOperationId ?? member.operationId
  const verifiedChildren = verifications.map((attempt) => {
    if (result.receipt && attempt.receipt && attempt.receipt.state !== SetupRunState.RETIRED && attempt.receipt.verificationParentOperationId !== expected)
      return { member: attempt.member, label: attempt.label, error: 'This verification belongs to another operation.' }
    return attempt
  })
  return { ...result, verifications: verifiedChildren }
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
      const memberIds = new Set(batches.flatMap(b => b.destinations.filter(m => m.workerId === d.workerId && m.destinationId === d.inventory!.destinationId).flatMap(m => [
        m.operationId,
        ...m.verificationOperationIds ?? [],
      ])))
      let cursor = ''
      const seen = new Set<string>()
      do {
        signal.throwIfAborted()
        const page = await setupClient(d.workerId).listSetupResults({ destinationId: d.inventory.destinationId, cursor, limit: 50 }, { signal })
        for (const op of page.results) {
          summaries.set(op.operationId, op)
          if (!memberIds.has(op.operationId)) {
            members.push(memberFor(d, op.operationId))
            memberIds.add(op.operationId)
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
