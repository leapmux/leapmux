import { addSetupBatch, appendSetupVerification, confirmSetupAdmission, deleteSetupBatch, listSetupBatches } from './browserStorage'
import { randomUUID } from './idGenerator'
import { createLogger } from './logger'
import { currentWorkerTrustScope } from './workerTrustScope'

export interface SetupMember {
  destinationId: string
  workerId?: string
  operationId: string
  recoveryScopeId?: string
  confirmedOperationIds?: string[]
  verificationOperationIds?: string[]
}

export interface SetupBatch {
  batchId: string
  destinations: SetupMember[]
}

const log = createLogger('developerToolsReceipts')
const uuid = /^[\da-f]{8}-[\da-f]{4}-[\da-f]{4}-[\da-f]{4}-[\da-f]{12}$/

export function validateSetupBatch(batch: SetupBatch): void {
  if (typeof batch.batchId !== 'string' || !uuid.test(batch.batchId) || !Array.isArray(batch.destinations) || !batch.destinations.length)
    throw new Error('Stored setup history contains an invalid batch.')
  const operations = new Set<string>()
  for (const member of batch.destinations) {
    if (!member || typeof member.destinationId !== 'string' || !member.destinationId
      || (member.workerId !== undefined && (typeof member.workerId !== 'string' || !member.workerId))
      || (member.recoveryScopeId !== undefined && (typeof member.recoveryScopeId !== 'string' || !member.recoveryScopeId))
      || typeof member.operationId !== 'string' || !uuid.test(member.operationId) || operations.has(member.operationId)) {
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
    const confirmed = member.confirmedOperationIds
    if (confirmed !== undefined && (!Array.isArray(confirmed) || confirmed.some(id =>
      typeof id !== 'string' || (id !== member.operationId && !member.verificationOperationIds?.includes(id))))) {
      throw new Error('Stored setup history contains an invalid admission confirmation.')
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
  async function readBatches() {
    check()
    const batches = await listSetupBatches(account)
    check()
    return batches
  }
  return {
    signal: scope.signal,
    check,
    async history() {
      const batches = await readBatches()
      batches.forEach(validateSetupBatch)
      return batches
    },
    async readHistory() {
      const batches: SetupBatch[] = []
      const invalidBatchIds: string[] = []
      for (const batch of await readBatches()) {
        try {
          validateSetupBatch(batch)
          batches.push(batch)
        }
        catch {
          invalidBatchIds.push(String(batch.batchId))
        }
      }
      return { batches, invalidBatchIds }
    },
    async confirmAdmission(batchId: string, member: SetupMember, operationId: string) {
      check()
      try {
        await confirmSetupAdmission(account, batchId, member, operationId)
      }
      catch (err) {
        // An authenticated receipt establishes admission even when the cache write fails.
        log.warn('Could not save setup admission confirmation', err)
      }
      check()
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
    async forget(batch: SetupBatch) {
      check()
      await deleteSetupBatch(account, batch)
      check()
    },
  }
}
