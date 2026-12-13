import type { DevtoolsStatus, SetupCapabilityStatus, SetupNote, SetupSkillHealth } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupCapabilityState, SetupNoteKind, SetupNoteSeverity } from '~/generated/proto/leapmux/v1/setup_pb'

export interface SetupMachine {
  route: string
  workerId?: string | undefined
  /** Worker routes represented by this Desktop row after deduplication. */
  aliasWorkerIds?: string[] | undefined
  /** Worker IDs excluded before inspection by the current Desktop locality check. */
  localWorkerAliasIds?: string[] | undefined
  /** Label shown when the Worker and its installation have no display name. */
  label: string
  workerName?: string | undefined
  os: string
  online: boolean
  status?: DevtoolsStatus | undefined
  loading: boolean
  error?: string | undefined
}

export const DEVTOOLS_HELP = 'The leapmux CLI and bundled skills already work inside LeapMux tabs. Turn them on per machine to use them in your own terminals and external coding agents.'
export const VERIFY_MACHINE = 'Couldn’t verify this machine. Refresh to check again.'
export type CapabilityKey = 'terminal' | 'agents'
export const capabilityLabels = { terminal: 'Terminal', agents: 'Coding agents' }

export function formatMachineOS(os: string) {
  switch (os.toLowerCase()) {
    case 'darwin': return 'macOS'
    case 'linux': return 'Linux'
    case 'windows': return 'Windows'
    default: return os
  }
}

export function skillSummary(h: SetupSkillHealth) {
  const total = h.current + h.modified + h.unmanaged + h.needsReview + h.outdated + h.missing
  return [
    `${h.current} of ${total} copies current`,
    h.modified && `${h.modified} edited`,
    h.unmanaged && `${h.unmanaged} unmanaged`,
    h.outdated && `${h.outdated} outdated`,
    h.missing && `${h.missing} missing`,
    h.needsReview && `${h.needsReview} need review`,
  ].filter(Boolean).join(' · ')
}

function isIssue(note: SetupNote) {
  return note.severity === SetupNoteSeverity.WARNING || note.severity === SetupNoteSeverity.ERROR
}

export function issueCount(status?: SetupCapabilityStatus) {
  return status?.notes.filter(isIssue).length ?? 0
}

export function isReplacement(note: SetupNote) {
  return note.kind === SetupNoteKind.SKILL_EDITED || note.kind === SetupNoteKind.SKILL_UNMANAGED || note.kind === SetupNoteKind.CONFLICT_CLI
}

export function verifiedMachine(machine: SetupMachine) {
  return machine.online && !machine.loading && !machine.error && Boolean(machine.status?.destinationId)
    && (!machine.workerId || machine.workerId === machine.status?.workerId)
}

export type DestinationIdentity = Pick<DevtoolsStatus, 'destinationId' | 'workerId'>

export function sameDestination(
  left: DestinationIdentity,
  right: DestinationIdentity,
  requireWorkerId = true,
): boolean {
  return left.destinationId === right.destinationId
    && (!requireWorkerId || left.workerId === right.workerId)
}

/**
 * Compare two destinations for a specific route. Desktop's `workerId` can
 * appear or disappear when the local Worker starts or stops, so Desktop routes
 * match by `destinationId` alone while Worker routes also verify `workerId`.
 */
export function sameRouteDestination(
  route: string,
  left: DestinationIdentity,
  right: DestinationIdentity,
): boolean {
  return sameDestination(left, right, route !== 'desktop')
}

export function assembleMachines(machines: SetupMachine[], previousDesktop?: SetupMachine): SetupMachine[] {
  const desktop = machines.find(machine => machine.route === 'desktop')
  if (!desktop)
    return machines

  const localWorkerAliasIds = desktop.localWorkerAliasIds ?? previousDesktop?.localWorkerAliasIds
  const localAliases = new Set(localWorkerAliasIds)
  const aliases = new Set(localAliases)
  const destination = desktop.status?.destinationId
  if (desktop.status?.workerId)
    aliases.add(desktop.status.workerId)

  if (previousDesktop?.status && desktop.status && sameRouteDestination('desktop', previousDesktop.status, desktop.status)) {
    // Keep aliases during partial discovery until a check verifies a separate destination.
    const previousLocalAliases = new Set(previousDesktop.localWorkerAliasIds)
    for (const id of previousDesktop.aliasWorkerIds ?? []) {
      if (!previousLocalAliases.has(id))
        aliases.add(id)
    }
  }

  const distinctMachines = machines.filter((machine) => {
    if (machine === desktop)
      return false
    const id = machine.workerId
    if (id && localAliases.has(id))
      return false
    if (machine.status) {
      if (destination && machine.status.destinationId === destination) {
        if (id)
          aliases.add(id)
        return false
      }
      if (id)
        aliases.delete(id)
      return true
    }
    return !id || !aliases.has(id)
  })
  return [
    {
      ...desktop,
      localWorkerAliasIds,
      aliasWorkerIds: aliases.size
        ? [...aliases]
        : undefined,
    },
    ...distinctMachines,
  ]
}

export function repairPlan(machine: SetupMachine, cap?: CapabilityKey) {
  const notes = new Map<string, SetupNote>()
  if (verifiedMachine(machine)) {
    for (const status of cap
      ? [machine.status?.[cap]]
      : [machine.status?.terminal, machine.status?.agents]) {
      if (status?.state !== SetupCapabilityState.ON)
        continue
      for (const note of status.notes) {
        if (note.id && isIssue(note) && note.canResolve)
          notes.set(note.id, note)
      }
    }
  }
  const selected = [
    ...notes.values(),
  ]
  return {
    notes: selected,
    replacements: selected.filter(isReplacement),
  }
}

export function selectionKey(machine: SetupMachine, notes: SetupNote[]) {
  return JSON.stringify([
    machine.route,
    machine.status?.destinationId,
    notes.map(n => n.id),
  ])
}
