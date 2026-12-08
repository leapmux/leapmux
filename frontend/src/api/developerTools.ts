import type { MessageInitShape } from '@bufbuild/protobuf'
import type {
  DeveloperToolsStatus,
  DiffWorkerSkillsRequestSchema,
  DiffWorkerSkillsResponse,
  GetDeveloperToolsRequestSchema,
  GetDeveloperToolsResponse,
  SetDeveloperToolsRequestSchema,
  SetDeveloperToolsResponse,
} from '~/generated/proto/leapmux/v1/setup_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { formatErrorMessage } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { isCurrentLocalWorker } from '~/lib/sshGateways'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { desktopSetup, isTauriApp } from './platformBridge'
import { workerSystem } from './workerRpc'

export type { DeveloperToolsStatus }

export interface SetupMachine {
  route: string
  workerId?: string | undefined
  aliasWorkerIds?: string[] | undefined
  label: string
  os: string
  online: boolean
  status?: DeveloperToolsStatus | undefined
  loading: boolean
  error?: string | undefined
}

export interface SetupDiscovery {
  machines: SetupMachine[]
  listingError?: string | undefined
}

export interface DeveloperToolsClient {
  get: (
    req?: MessageInitShape<typeof GetDeveloperToolsRequestSchema>,
    opts?: { signal?: AbortSignal },
  ) => Promise<GetDeveloperToolsResponse>
  set: (
    req: MessageInitShape<typeof SetDeveloperToolsRequestSchema>,
    opts?: { signal?: AbortSignal },
  ) => Promise<SetDeveloperToolsResponse>
  diffSkills: (
    req: MessageInitShape<typeof DiffWorkerSkillsRequestSchema>,
    opts?: { signal?: AbortSignal },
  ) => Promise<DiffWorkerSkillsResponse>
}

export function developerToolsClient(workerId?: string): DeveloperToolsClient {
  if (!workerId) {
    if (!isTauriApp())
      throw new Error('Open LeapMux Desktop to reach this computer.')
    return {
      get: (req = {}, opts) => desktopSetup.getDeveloperTools(req, opts),
      set: (req, opts) => desktopSetup.setDeveloperTools(req, opts),
      diffSkills: (req, opts) => desktopSetup.diffDeveloperSkills(req, opts),
    }
  }
  return {
    get: (req = {}, opts) => workerSystem.getDeveloperTools(workerId, req, opts),
    set: (req, opts) => workerSystem.setDeveloperTools(workerId, req, opts),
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

export async function inspectMachines(
  signal: AbortSignal,
  onUpdate?: (state: SetupDiscovery) => void,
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

  async function inspectOne(machine: SetupMachine): Promise<SetupMachine> {
    if (!machine.online)
      return { ...machine, loading: false }
    try {
      const workerId = machine.workerId
      const cachedName = workerId
        ? workerInfoStore.workerInfo(workerId)?.name?.trim() ?? ''
        : ''
      const namePromise = workerId && !cachedName
        ? workerSystem.getWorkerSystemInfo(workerId, {}, { signal })
            .then(info => info.name.trim())
            .catch(() => {
              signal.throwIfAborted()
              return ''
            })
        : Promise.resolve(cachedName)

      const [resp, name] = await Promise.all([
        developerToolsClient(workerId).get({}, { signal }),
        namePromise,
      ])
      const status = resp.status
      if (!status?.destinationId || (workerId && status.workerId !== workerId))
        throw new Error('The destination identity changed. Refresh its status.')

      const rawIdentity = status.account && status.hostname
        ? `${status.account}@${status.hostname}`
        : status.hostname || status.account || ''
      if (!workerId) {
        return {
          ...machine,
          status,
          os: status.os,
          label: rawIdentity
            ? `This computer · ${rawIdentity}`
            : 'This computer',
          loading: false,
          error: undefined,
        }
      }
      const identity = rawIdentity || machine.label
      const label = name && name !== status.hostname
        ? `${name} · ${identity}`
        : identity
      return {
        ...machine,
        status,
        os: status.os,
        label,
        loading: false,
        error: undefined,
      }
    }
    catch (err) {
      signal.throwIfAborted()
      return {
        ...machine,
        loading: false,
        error: formatErrorMessage(err),
      }
    }
  }

  const localJob = desktopMachine
    ? inspectOne(desktopMachine).then((row) => {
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
        nextRemote.push({
          route: w.id,
          workerId: w.id,
          label: `Worker ${w.id}`,
          os: '',
          online: w.online,
          loading: w.online,
        })
      }
      preExcludedAliases = nextExcluded
      remoteMachines = nextRemote
      publish()
      await mapWithConcurrency(
        nextRemote.map((machine, index) => ({ machine, index })),
        4,
        async ({ machine, index }) => {
          remoteMachines[index] = await inspectOne(machine)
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
