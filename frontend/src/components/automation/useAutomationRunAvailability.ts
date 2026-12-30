import type { RunsInTheWay } from './automationActions'
import type { AutomationRef } from './automationShell'
import { createEffect, createMemo, createSignal, on } from 'solid-js'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { automationsStore } from '~/stores/automations.store'
import { isAutomationDeleting, NO_RUN_IN_THE_WAY, offlineText, readRunsInTheWay, runNowRefusal } from './automationActions'

/** Only a working run can prevent a manual start. Read its details while the actions are visible. */
export function useAutomationRunAvailability(props: {
  automation: AutomationRef
  isOnline: boolean
  open?: boolean
  isArchived?: boolean
}) {
  const level = createMemo(() => automationsStore.find(props.automation.automationId)?.automation)
  const unavailable = () => {
    if (isAutomationDeleting(props.automation.automationId))
      return 'Deleting Automation…'
    return props.isOnline ? undefined : offlineText(props.automation.workerId)
  }
  const [runs, setRuns] = createSignal<RunsInTheWay>(NO_RUN_IN_THE_WAY)
  const { run: readRuns } = createGuardedFetch<AutomationRef, RunsInTheWay>({
    fetch: readRunsInTheWay,
    applySuccess: setRuns,
    // The Worker also checks for conflicts when it starts a run.
    onError: () => setRuns(NO_RUN_IN_THE_WAY),
  })
  const version = () => {
    if (props.open === false || unavailable() || props.isArchived || !level()?.workingRuns)
      return undefined
    const { workerId, automationId } = props.automation
    return automationsStore.runsVersion(workerId, automationId)
  }
  createEffect(on(version, (current) => {
    if (current === undefined)
      setRuns(NO_RUN_IN_THE_WAY)
    void readRuns(current === undefined ? null : props.automation)
  }))
  return { level, unavailable, runs, runReason: () => unavailable() ?? runNowRefusal(runs()) }
}
