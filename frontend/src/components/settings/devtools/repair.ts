import type { SetupMachine } from '~/api/devtools'
import type { SetupCapabilityStatus, SetupNote, SetupSkillHealth } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupCapabilityState, SetupNoteKind, SetupNoteSeverity } from '~/generated/proto/leapmux/v1/setup_pb'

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
