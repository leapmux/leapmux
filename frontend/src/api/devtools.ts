import type { MessageInitShape } from '@bufbuild/protobuf'
import type {
  DevtoolsStatus,
  DiffWorkerSkillsRequestSchema,
  DiffWorkerSkillsResponse,
  GetDevtoolsRequestSchema,
  GetDevtoolsResponse,
  SetDevtoolsRequestSchema,
  SetDevtoolsResponse,
} from '~/generated/proto/leapmux/v1/setup_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SetupMachine } from '~/lib/devtoolsRepair'
import { VERIFY_MACHINE } from '~/lib/devtoolsRepair'
import { formatErrorMessage } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { isCurrentLocalWorker } from '~/lib/sshGateways'
import { isDesktopApp } from '~/lib/systemInfo'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { desktopSetup, getCapabilities, localWorkerId } from './platformBridge'
import { workerSystem } from './workerRpc'

export type { DevtoolsStatus, SetupMachine }

export interface SetupDiscovery {
  machines: SetupMachine[]
  listingError?: string | undefined
}

export interface DevtoolsClient {
  get: (
    req?: MessageInitShape<typeof GetDevtoolsRequestSchema>,
    opts?: { signal?: AbortSignal },
  ) => Promise<GetDevtoolsResponse>
  set: (
    req: MessageInitShape<typeof SetDevtoolsRequestSchema>,
    opts?: { signal?: AbortSignal },
  ) => Promise<SetDevtoolsResponse>
  diffSkills: (
    req: MessageInitShape<typeof DiffWorkerSkillsRequestSchema>,
    opts?: { signal?: AbortSignal },
  ) => Promise<DiffWorkerSkillsResponse>
}

export function devtoolsClient(workerId?: string): DevtoolsClient {
  if (workerId === '')
    throw new Error(VERIFY_MACHINE)
  if (workerId === undefined) {
    if (!isDesktopApp())
      throw new Error('Open LeapMux Desktop to reach this computer.')
    return {
      get: (req = {}, opts) => desktopSetup.getDevtools(req, opts),
      set: (req, opts) => desktopSetup.setDevtools(req, opts),
      diffSkills: (req, opts) => desktopSetup.diffDeveloperSkills(req, opts),
    }
  }
  return {
    get: (req = {}, opts) => workerSystem.getDevtools(workerId, req, opts),
    set: (req, opts) => workerSystem.setDevtools(workerId, req, { ...opts, retryUnavailable: false, waitWhileConnected: true }),
    diffSkills: (req, opts) => workerSystem.diffWorkerSkills(workerId, req, opts),
  }
}

export function canonicalRouteForWorker(workers: readonly Worker[], workerId: string): string {
  if (isDesktopApp() && isCurrentLocalWorker(workers, workerId))
    return 'desktop'
  return workerId
}

export async function inspectMachine(machine: SetupMachine, signal: AbortSignal, passive = false): Promise<SetupMachine> {
  const row = {
    ...machine,
    aliasWorkerIds: undefined,
    loading: false,
    status: undefined,
    error: undefined,
  }
  if (!row.online)
    return row

  const id = row.workerId
  if (id === '')
    return { ...row, error: VERIFY_MACHINE }
  const metadata = !passive && id && !workerInfoStore.workerInfo(id)?.name
    ? workerSystem.getWorkerSystemInfo(id, {}, { signal }).catch(() => undefined)
    : undefined
  const inspection = passive && id
    ? workerSystem.getDevtools(id, {}, { signal, existingOnly: true, retryUnavailable: false })
    : devtoolsClient(id).get({}, { signal })
  const [reply, info] = await Promise.all([
    inspection.then(response => ({ status: response.status, error: undefined }), (err: unknown) => ({
      status: undefined,
      error: formatErrorMessage(err),
    })),
    metadata,
  ])
  signal.throwIfAborted()
  const status = reply.status
  const inspected = {
    ...row,
    workerName: info?.name.trim() || row.workerName,
    os: info?.os || row.os,
  }
  if (!status?.destinationId || (id && status.workerId !== id))
    return { ...inspected, error: reply.error || VERIFY_MACHINE }
  return { ...inspected, status, os: status.os || inspected.os }
}

export function desktopSetupMachine(): SetupMachine | undefined {
  return isDesktopApp()
    ? { route: 'desktop', label: 'This computer', os: '', online: true, loading: true }
    : undefined
}

export function workerSetupMachines(workers: readonly Worker[]) {
  const caps = isDesktopApp()
    ? getCapabilities()
    : undefined
  const currentLocalId = caps && localWorkerId(caps)
  const machines: SetupMachine[] = []
  const localWorkerAliasIds: string[] = []
  for (const w of workers) {
    if (w.id && (w.id === currentLocalId || (caps?.localSolo && w.autoRegistered))) {
      localWorkerAliasIds.push(w.id)
      continue
    }
    machines.push({
      route: w.id,
      workerId: w.id,
      label: `Worker ${machines.length + 1}`,
      os: '',
      online: w.online,
      loading: w.online,
    })
  }
  return { machines, localWorkerAliasIds }
}

export async function inspectMachines(
  signal: AbortSignal,
  onUpdate?: (state: SetupDiscovery) => void,
  passive = false,
): Promise<SetupDiscovery> {
  let desktopMachine = desktopSetupMachine()
  let remoteMachines: SetupMachine[] = []
  let localWorkerAliasIds: string[] | undefined
  let listingError: string | undefined

  const snapshot = (): SetupDiscovery => {
    signal.throwIfAborted()
    const machines = desktopMachine
      ? [
          { ...desktopMachine, localWorkerAliasIds },
          ...remoteMachines,
        ]
      : [...remoteMachines]
    return {
      machines,
      listingError,
    }
  }
  const publish = () => onUpdate?.(snapshot())

  const localJob = desktopMachine
    ? inspectMachine(desktopMachine, signal).then((row) => {
        desktopMachine = row
        publish()
      })
    : undefined

  const workerJob = (async () => {
    try {
      const workers = await listAllWorkers(signal)
      const listing = workerSetupMachines(workers)
      localWorkerAliasIds = listing.localWorkerAliasIds
      remoteMachines = listing.machines
      publish()
      await mapWithConcurrency(
        remoteMachines.map((machine, index) => ({ machine, index })),
        4,
        async ({ machine, index }) => {
          remoteMachines[index] = await inspectMachine(machine, signal, passive)
          publish()
        },
      )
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
