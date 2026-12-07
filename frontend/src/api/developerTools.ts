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

function deduplicateMachines(machines: SetupMachine[]): SetupMachine[] {
  const desktop = machines.find(m => m.route === 'desktop')
  if (!desktop)
    return machines

  const desktopDestId = desktop.status?.destinationId
  const desktopWorkerId = desktop.status?.workerId
  const aliases = new Set<string>(desktop.aliasWorkerIds ?? [])
  if (desktopWorkerId)
    aliases.add(desktopWorkerId)

  const filtered: SetupMachine[] = []
  for (const m of machines) {
    if (m.route === 'desktop') {
      filtered.push(m)
      continue
    }
    const matchesDest = Boolean(desktopDestId && m.status?.destinationId && m.status.destinationId === desktopDestId)
    const matchesWorker = Boolean(desktopWorkerId && m.workerId && m.workerId === desktopWorkerId)
    if (matchesDest || matchesWorker) {
      if (m.workerId)
        aliases.add(m.workerId)
      continue
    }
    filtered.push(m)
  }

  if (aliases.size > 0 && filtered[0]?.route === 'desktop') {
    filtered[0] = {
      ...filtered[0],
      aliasWorkerIds: [...aliases],
    }
  }
  return filtered
}

export async function inspectMachines(
  signal: AbortSignal,
  onUpdate?: (state: SetupDiscovery) => void,
): Promise<SetupDiscovery> {
  const desktop = isTauriApp()
  const machines: SetupMachine[] = desktop
    ? [
        {
          route: 'desktop',
          label: 'This computer',
          os: '',
          online: true,
          loading: true,
        },
      ]
    : []
  let listingError: string | undefined

  const snapshot = (): SetupDiscovery => {
    signal.throwIfAborted()
    return {
      machines: deduplicateMachines(machines.map(m => ({ ...m }))),
      listingError,
    }
  }
  const publish = () => onUpdate?.(snapshot())

  async function inspectOne(machine: SetupMachine): Promise<SetupMachine> {
    if (!machine.online)
      return { ...machine, loading: false }
    try {
      const resp = await developerToolsClient(machine.workerId).get({}, { signal })
      const status = resp.status
      if (!status?.destinationId || (machine.workerId && status.workerId && machine.workerId !== status.workerId))
        throw new Error('The destination identity changed. Refresh its status.')
      const identity = status.account && status.hostname
        ? `${status.account}@${status.hostname}`
        : status.hostname || status.account || machine.label
      if (!machine.workerId) {
        return {
          ...machine,
          status,
          os: status.os,
          label: identity
            ? `This computer · ${identity}`
            : 'This computer',
          loading: false,
          error: undefined,
        }
      }
      let name = ''
      try {
        name = (await workerSystem.getWorkerSystemInfo(machine.workerId, {}, { signal })).name.trim()
      }
      catch {
        signal.throwIfAborted()
      }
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

  const localJob = desktop
    ? inspectOne(machines[0]!).then((row) => {
        machines[0] = {
          ...row,
          aliasWorkerIds: machines[0]?.aliasWorkerIds,
        }
        publish()
      })
    : undefined

  const workerJob = (async () => {
    try {
      const workers = await listAllWorkers(signal)
      const remoteRows: SetupMachine[] = []
      const preExcludedAliases: string[] = []
      for (const w of workers) {
        if (desktop && isCurrentLocalWorker(workers, w.id)) {
          preExcludedAliases.push(w.id)
          continue
        }
        remoteRows.push({
          route: w.id,
          workerId: w.id,
          label: `Worker ${w.id}`,
          os: '',
          online: w.online,
          loading: w.online,
        })
      }
      if (desktop && preExcludedAliases.length > 0 && machines[0]) {
        const merged = new Set([
          ...(machines[0].aliasWorkerIds ?? []),
          ...preExcludedAliases,
        ])
        machines[0] = {
          ...machines[0],
          aliasWorkerIds: [...merged],
        }
      }
      const start = machines.length
      machines.push(...remoteRows)
      publish()
      await mapWithConcurrency(
        remoteRows.map((machine, index) => ({ machine, index })),
        4,
        async ({ machine, index }) => {
          machines[start + index] = await inspectOne(machine)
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
