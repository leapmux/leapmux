import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { ComputerDraftForm } from '~/stores/draftTabs.store'
import type { ComputerSessionModeChoice } from '~/stores/tab.types'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { workerInfoStore } from '~/stores/workerInfo.store'

export const COMPUTER_SESSION_MODE_LABELS = {
  [ComputerSessionMode.PHYSICAL]: 'Physical',
  [ComputerSessionMode.VIRTUAL]: 'Virtual',
} as const satisfies Record<ComputerSessionModeChoice, string>

/**
 * The session mode that a launch of `form` opens: the choice of the user, or else the default of the
 * operating system of the Worker. A Linux Worker opens a virtual desktop, as `leapmux computer open`
 * does, because LeapMux cannot control a physical Wayland desktop.
 *
 * The form keeps an absent choice absent. A default in the form would count as a change of the user.
 */
export function computerSessionMode(form: Pick<ComputerDraftForm, 'workerId' | 'mode'>): ComputerSessionModeChoice {
  return form.mode ?? (workerInfoStore.getOs(form.workerId) === 'linux'
    ? ComputerSessionMode.VIRTUAL
    : ComputerSessionMode.PHYSICAL)
}

/** Why the selected Worker cannot open a Computer tab, or undefined when it can. */
export function computerHostIssue(onlineWorkers: readonly Worker[], workerId: string): string | undefined {
  if (!workerId)
    return 'Select an online Worker first.'
  return onlineWorkers.some(worker => worker.id === workerId)
    ? undefined
    : 'The host Worker is offline.'
}
