import type { ApplySetupRequest, InspectSetupResponse, PreviewSetupResponse, SetupIntent, SetupReceipt } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupMember } from '~/lib/developerToolsReceipts'
import { create } from '@bufbuild/protobuf'
import { ApplySetupRequestSchema, SetupRunState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { desktopSetup, isTauriApp } from './platformBridge'
import { workerSystem } from './workerRpc'

export interface SetupDestination {
  route: string
  label: string
  workerId?: string
  online: boolean
  inventory?: InspectSetupResponse | undefined
  error?: string
}

type SetupResultCall = typeof desktopSetup.getSetupResult
type SetupClient = Omit<typeof desktopSetup, 'getSetupResult'> & {
  getSetupResult: (req: Parameters<SetupResultCall>[0], opts?: { signal?: AbortSignal, retryUnavailable?: boolean }) => ReturnType<SetupResultCall>
}

export function setupClient(workerId?: string): SetupClient {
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
export function visitSetupDestinations<T, R>(items: readonly T[], visit: (item: T) => Promise<R>): Promise<R[]> {
  return mapWithConcurrency(items, 4, visit)
}

export function reconcileSetupRoutes(destinations: SetupDestination[]) {
  const local = destinations.find(d => !d.workerId)?.inventory
  return destinations.map((d) => {
    if (local?.workerId && d.workerId === local.workerId && d.inventory && local.destinationId !== d.inventory.destinationId)
      return { ...d, error: 'The local Worker association could not be verified.' }
    return d
  })
}

export function setupPickerRoutes(destinations: SetupDestination[], selected: string[]): SetupDestination[] {
  const desktop = destinations.find(d => !d.workerId)
  const alias = destinations.find(d => d.workerId && d.workerId === desktop?.inventory?.workerId
    && d.inventory?.destinationId === desktop?.inventory?.destinationId && !d.error)
  if (!desktop || !alias)
    return destinations
  const duplicate = selected.includes(alias.route)
    ? desktop
    : alias
  return destinations.filter(d => d !== duplicate)
}

interface SetupDiscovery {
  destinations: SetupDestination[]
  listingError?: string | undefined
}

export async function inspectDestinations(signal: AbortSignal, progress?: (state: SetupDiscovery) => void): Promise<SetupDiscovery> {
  const desktop = isTauriApp()
  const routes: SetupDestination[] = desktop
    ? [
        { route: 'desktop', label: 'This computer', online: true },
      ]
    : []
  let listingError: string | undefined
  let localPending = desktop
  const snapshot = (): SetupDiscovery => {
    signal.throwIfAborted()
    return {
      destinations: reconcileSetupRoutes(routes.map(d => localPending && d.workerId && d.inventory
        ? { ...d, inventory: undefined }
        : d)),
      listingError,
    }
  }
  const publish = () => progress?.(snapshot())
  async function inspect(d: SetupDestination): Promise<SetupDestination> {
    if (!d.online)
      return d
    try {
      const inventory = await setupClient(d.workerId).inspectSetup({}, { signal })
      if (!inventory.destinationId || (d.workerId && d.workerId !== inventory.workerId))
        throw new Error('The destination identity changed. Refresh its status.')
      const identity = `${inventory.account}@${inventory.hostname}`
      if (!d.workerId)
        return { ...d, inventory, label: `This computer · ${identity}` }
      let name = ''
      try {
        name = (await workerSystem.getWorkerSystemInfo(d.workerId, {}, { signal })).name.trim()
      }
      catch {
        signal.throwIfAborted()
      }
      return {
        ...d,
        inventory,
        label: name && name !== inventory.hostname
          ? `${name} · ${identity}`
          : identity,
      }
    }
    catch (err) {
      signal.throwIfAborted()
      return {
        ...d,
        error: formatErrorMessage(err),
      }
    }
  }
  const local = routes[0]
  const localJob = local && inspect(local).then((row) => {
    routes[0] = row
    localPending = false
    publish()
  })
  const workerJob = (async () => {
    try {
      const workers = await listAllWorkers(signal)
      const rows = workers.map(w => ({
        route: w.id,
        label: `Worker ${w.id}`,
        workerId: w.id,
        online: w.online,
      }))
      const start = routes.length
      routes.push(...rows)
      publish()
      await visitSetupDestinations(rows.map((route, index) => ({ route, index })), async ({ route, index }) => {
        routes[start + index] = await inspect(route)
        publish()
      })
    }
    catch (err) {
      signal.throwIfAborted()
      listingError = formatErrorMessage(err)
      publish()
    }
  })()
  await Promise.all([localJob, workerJob])
  return snapshot()
}

export function reviewedRequest(intent: SetupIntent, preview: PreviewSetupResponse, operationId: string): ApplySetupRequest {
  if (preview.destinationId !== intent.destinationId || !preview.reviewDigest || !preview.recoveryScopeId)
    throw new Error('The preview does not identify this destination.')
  return create(ApplySetupRequestSchema, {
    intent,
    operationId,
    reviewDigest: preview.reviewDigest,
    recoveryScopeId: preview.recoveryScopeId,
    approved: preview.changes.filter(change => change.actionable).map(({ id, precondition, unitId }) => ({ changeId: id, precondition, unitId })),
  })
}

const recognizedSetupStates = new Set<SetupRunState>([
  SetupRunState.IN_PROGRESS,
  SetupRunState.COMPLETE,
  SetupRunState.INTERRUPTED,
  SetupRunState.RETIRED,
])

export function checkedReceipt(member: SetupMember, receipt: SetupReceipt | undefined) {
  if (!receipt || !recognizedSetupStates.has(receipt.state) || receipt.operationId !== member.operationId || receipt.destinationId !== member.destinationId
    || !member.recoveryScopeId || receipt.recoveryScopeId !== member.recoveryScopeId) {
    throw new Error('The destination returned a different setup result.')
  }
  return receipt
}
