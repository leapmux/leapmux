import { addSetupBatch, appendSetupVerification, deleteSetupBatch, listSetupBatches } from './browserStorage'
import { randomUUID } from './idGenerator'
import { currentWorkerTrustScope } from './workerTrustScope'

export interface SetupMember {
  destinationId: string
  workerId?: string
  operationId: string
  verificationOperationIds?: string[]
}

export interface SetupBatch {
  batchId: string
  destinations: SetupMember[]
}

const uuid = /^[\da-f]{8}-[\da-f]{4}-[\da-f]{4}-[\da-f]{4}-[\da-f]{12}$/

export function validateSetupBatch(batch: SetupBatch): void {
  if (!uuid.test(batch.batchId) || !Array.isArray(batch.destinations) || !batch.destinations.length)
    throw new Error('Stored setup history contains an invalid batch.')
  const operations = new Set<string>()
  for (const member of batch.destinations) {
    if (!member || typeof member.destinationId !== 'string' || !member.destinationId
      || (member.workerId !== undefined && (typeof member.workerId !== 'string' || !member.workerId))
      || !uuid.test(member.operationId) || operations.has(member.operationId)) {
      throw new Error('Stored setup history contains an invalid destination.')
    }
    operations.add(member.operationId)
    if (member.verificationOperationIds !== undefined && !Array.isArray(member.verificationOperationIds))
      throw new Error('Stored setup history contains invalid verification attempts.')
    for (const id of member.verificationOperationIds ?? []) {
      if (typeof id !== 'string' || !uuid.test(id) || operations.has(id))
        throw new Error('Stored setup history contains an invalid verification ID.')
      operations.add(id)
    }
  }
}

export function setupSession() {
  const scope = currentWorkerTrustScope()
  if (!scope?.storageAccount || !scope.userId || scope.signal.aborted)
    throw new Error('Sign in before opening developer tools.')
  const account = scope.storageAccount
  const check = () => {
    scope.signal.throwIfAborted()
    if (currentWorkerTrustScope() !== scope)
      throw new Error('The sign-in session changed. Open developer tools again.')
  }
  return {
    signal: scope.signal,
    check,
    async history() {
      check()
      const batches = await listSetupBatches(account)
      check()
      batches.forEach(validateSetupBatch)
      return batches
    },
    async remember(destinations: SetupMember[], known: SetupBatch[]) {
      const batch = {
        batchId: randomUUID(),
        destinations,
      }
      validateSetupBatch(batch)
      check()
      await addSetupBatch(account, batch, known)
      check()
      return batch
    },
    async linkVerification(batchId: string, parent: SetupMember, operationId: string, known: SetupBatch[]) {
      check()
      if (!uuid.test(operationId) || known.some(b => b.destinations.some(m => m.operationId === operationId || m.verificationOperationIds?.includes(operationId))))
        throw new Error('The verification requires a new operation ID.')
      const saved = await appendSetupVerification(account, batchId, parent, operationId, known)
      check()
      return saved
    },
    async forget(batchId: string) {
      check()
      await deleteSetupBatch(account, batchId)
      check()
    },
  }
}
