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
import { VERIFY_MACHINE } from '~/components/settings/devtools/repair'
import { formatErrorMessage } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { isCurrentLocalWorker } from '~/lib/sshGateways'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { desktopSetup, isTauriApp } from './platformBridge'
import { workerSystem } from './workerRpc'

export type { DevtoolsStatus }

export interface SetupMachine {
  route: string
  workerId?: string | undefined
  aliasWorkerIds?: string[] | undefined
  label: string
  os: string
  online: boolean
  status?: DevtoolsStatus | undefined
  loading: boolean
  error?: string | undefined
}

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
  if (!workerId) {
    if (!isTauriApp())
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
  if (isTauriApp() && isCurrentLocalWorker(workers, workerId))
    return 'desktop'
  return workerId
}

function assembleMachines(
  desktopMachine: SetupMachine | undefined,
  remoteMachines: readonly SetupMachine[],
  preExcludedAliases: readonly string[],
): SetupMachine[] {
  if (!desktopMachine)
    return [...remoteMachines]

  const desktopDestId = desktopMachine.status?.destinationId
  const desktopWorkerId = desktopMachine.status?.workerId
  const aliases = new Set<string>(preExcludedAliases)
  for (const id of desktopMachine.aliasWorkerIds ?? [])
    aliases.add(id)
  if (desktopWorkerId)
    aliases.add(desktopWorkerId)

  const filteredRemote: SetupMachine[] = []
  for (const m of remoteMachines) {
    const matchesDest = Boolean(desktopDestId && m.status?.destinationId && m.status.destinationId === desktopDestId)
    const matchesWorker = Boolean(desktopWorkerId && m.workerId && m.workerId === desktopWorkerId)
    if (matchesDest || matchesWorker) {
      if (m.workerId)
        aliases.add(m.workerId)
      continue
    }
    filteredRemote.push(m)
  }

  const nextDesktop = aliases.size > 0
    ? {
        ...desktopMachine,
        aliasWorkerIds: [...aliases],
      }
    : desktopMachine
  return [nextDesktop, ...filteredRemote]
}

function cachedMachine(machine: SetupMachine): SetupMachine {
  const info = machine.workerId && workerInfoStore.workerInfo(machine.workerId)
  return info
    ? { ...machine, label: info.name.trim() || machine.label, os: info.os || machine.os }
    : machine
}

export async function inspectMachine(machine: SetupMachine, signal: AbortSignal, passive = false): Promise<SetupMachine> {
  const row = cachedMachine({
    ...machine,
    loading: false,
    status: undefined,
    error: undefined,
  })
  if (!row.online)
    return row

  const id = row.workerId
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
  const latest = cachedMachine(row)
  const status = reply.status
  const name = info?.name.trim() || latest.label
  if (!status?.destinationId || (id && status.workerId !== id)) {
    return {
      ...latest,
      label: name,
      os: info?.os || latest.os,
      error: reply.error || VERIFY_MACHINE,
    }
  }
  const identity = [status.account, status.hostname].filter(Boolean).join('@')
  const label = id
    ? [info?.name.trim() || workerInfoStore.workerInfo(id)?.name, identity].filter((part, i) => part && (i || part !== status.hostname)).join(' · ') || name
    : ['This computer', identity].filter(Boolean).join(' · ')
  return {
    ...row,
    status,
    label,
    os: status.os || info?.os || latest.os,
  }
}

export async function inspectMachines(
  signal: AbortSignal,
  onUpdate?: (state: SetupDiscovery) => void,
  passive = false,
): Promise<SetupDiscovery> {
  const desktop = isTauriApp()
  let desktopMachine: SetupMachine | undefined = desktop
    ? {
        route: 'desktop',
        label: 'This computer',
        os: '',
        online: true,
        loading: true,
      }
    : undefined
  let remoteMachines: SetupMachine[] = []
  let preExcludedAliases: string[] = []
  let listingError: string | undefined

  const snapshot = (): SetupDiscovery => {
    signal.throwIfAborted()
    return {
      machines: assembleMachines(desktopMachine, remoteMachines, preExcludedAliases),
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
      const nextRemote: SetupMachine[] = []
      const nextExcluded: string[] = []
      for (const w of workers) {
        if (desktop && isCurrentLocalWorker(workers, w.id)) {
          nextExcluded.push(w.id)
          continue
        }
        nextRemote.push(cachedMachine({
          route: w.id,
          workerId: w.id,
          label: `Worker ${nextRemote.length + 1}`,
          os: '',
          online: w.online,
          loading: w.online,
        }))
      }
      preExcludedAliases = nextExcluded
      remoteMachines = nextRemote
      publish()
      await mapWithConcurrency(
        nextRemote.map((machine, index) => ({ machine, index })),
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
