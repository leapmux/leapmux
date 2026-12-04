import type { ApplySetupRequest, InspectSetupResponse, PreviewSetupResponse, SetupIntent, SetupReceipt } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupMember } from '~/lib/developerToolsReceipts'
import { create } from '@bufbuild/protobuf'
import { ApplySetupRequestSchema } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { desktopSetup, isTauriApp } from './platformBridge'
import { workerSystem } from './workerRpc'

export interface SetupDestination {
  route: string
  label: string
  workerId?: string
  online: boolean
  inventory?: InspectSetupResponse
  error?: string
}

export function setupClient(workerId?: string): typeof desktopSetup {
  if (!workerId) {
    if (!isTauriApp())
      throw new Error('Open LeapMux Desktop to reach this computer.')
    return desktopSetup
  }
  return {
    inspectSetup: (req, opts) => workerSystem.inspectSetup(workerId, req, opts),
    previewSetup: (req, opts) => workerSystem.previewSetup(workerId, req, opts),
    applySetup: (req, opts) => workerSystem.applySetup(workerId, req, opts),
    getSetupResult: (req, opts) => workerSystem.getSetupResult(workerId, req, opts),
    listSetupResults: (req, opts) => workerSystem.listSetupResults(workerId, req, opts),
    resumeSetup: (req, opts) => workerSystem.resumeSetup(workerId, req, opts),
    retireSetup: (req, opts) => workerSystem.retireSetup(workerId, req, opts),
    verifySetup: (req, opts) => workerSystem.verifySetup(workerId, req, opts),
  }
}

/** Limit active Worker channels while preserving the input order. */
export async function visitSetupDestinations<T, R>(items: readonly T[], visit: (item: T) => Promise<R>): Promise<R[]> {
  const results: R[] = []
  let next = 0
  async function run() {
    while (next < items.length) {
      const index = next++
      results[index] = await visit(items[index]!)
    }
  }
  await Promise.all(Array.from({
    length: Math.min(4, items.length),
  }, run))
  return results
}

export function reconcileSetupRoutes(destinations: SetupDestination[]) {
  const local = destinations.find(d => !d.workerId)?.inventory
  const visible = destinations.filter(d => !local?.workerId || !d.workerId
    || d.workerId !== local.workerId || local.destinationId !== d.inventory?.destinationId)
  return visible.map((d) => {
    if (local?.workerId && d.workerId === local.workerId && local.destinationId !== d.inventory?.destinationId)
      return { ...d, error: 'The local Worker association could not be verified.' }
    return d
  })
}

export async function inspectDestinations(signal: AbortSignal): Promise<SetupDestination[]> {
  const routes: SetupDestination[] = []
  let listingError: string | undefined
  try {
    const workers = await listAllWorkers(signal)
    routes.push(...workers.map(w => ({
      route: w.id,
      label: `Worker ${w.id}`,
      workerId: w.id,
      online: w.online,
    })))
  }
  catch (err) {
    signal.throwIfAborted()
    if (!isTauriApp())
      throw err
    listingError = formatErrorMessage(err)
  }
  if (isTauriApp())
    routes.unshift({ route: 'desktop', label: 'This computer', online: true })
  const destinations = await visitSetupDestinations(routes, async (d) => {
    if (!d.online)
      return d
    try {
      const inventory = await setupClient(d.workerId).inspectSetup({}, { signal })
      if (!inventory.destinationId || (d.workerId && d.workerId !== inventory.workerId))
        throw new Error('The destination identity changed. Refresh its status.')
      const identity = `${inventory.account}@${inventory.hostname}`
      return {
        ...d,
        inventory,
        label: d.workerId
          ? identity
          : `This computer · ${identity}`,
      }
    }
    catch (err) {
      signal.throwIfAborted()
      return {
        ...d,
        error: formatErrorMessage(err),
      }
    }
  })
  signal.throwIfAborted()
  const visible = reconcileSetupRoutes(destinations)
  if (listingError) {
    visible.push({
      route: 'worker-list',
      label: 'Worker list unavailable',
      online: false,
      error: listingError,
    })
  }
  return visible
}

export function reviewedRequest(intent: SetupIntent, preview: PreviewSetupResponse, operationId: string): ApplySetupRequest {
  if (preview.destinationId !== intent.destinationId || !preview.reviewDigest)
    throw new Error('The preview does not identify this destination.')
  return create(ApplySetupRequestSchema, {
    intent,
    operationId,
    reviewDigest: preview.reviewDigest,
    approved: preview.changes.filter(change => change.actionable).map(({ id, precondition, unitId }) => ({ changeId: id, precondition, unitId })),
  })
}

export function checkedReceipt(member: SetupMember, receipt: SetupReceipt | undefined) {
  if (!receipt || receipt.operationId !== member.operationId || receipt.destinationId !== member.destinationId)
    throw new Error('The destination returned a different setup result.')
  return receipt
}
