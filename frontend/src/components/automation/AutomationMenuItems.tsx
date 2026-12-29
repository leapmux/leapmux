import type { Component } from 'solid-js'
import type { RunsInTheWay } from './automationActions'
import type { AutomationRef } from './automationShell'
import { createEffect, createSignal, on, Show } from 'solid-js'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { automationsStore } from '~/stores/automations.store'
import { exportAutomation, folderRefusal, NO_RUN_IN_THE_WAY, offlineText, pauseAutomation, readRunsInTheWay, resumeAutomation, runNow, runNowRefusal } from './automationActions'
import { editAutomation, openAutomationDialog } from './automationShell'
import { isPaused } from './automationState'

/** What the menu of an Automation does itself: its runs, its state, its form, and its file. A row adds the actions of its workspace. */
export const AutomationMenuItems: Component<{
  automation: AutomationRef
  isOnline: boolean
  /** Its workspace stands in the archive, so nothing of it can start. */
  isArchived: boolean
  /** The menu is open. The runs are read only then. */
  open: boolean
}> = (props) => {
  const level = () => automationsStore.find(props.automation.automationId)?.automation
  const [runs, setRuns] = createSignal<RunsInTheWay>(NO_RUN_IN_THE_WAY)
  const { run: readRuns } = createGuardedFetch<void, RunsInTheWay>({
    fetch: (_, signal) => readRunsInTheWay(props.automation, signal),
    applySuccess: setRuns,
    // The machine refuses a run that cannot start, so the menu works without this answer.
    onError: () => setRuns(NO_RUN_IN_THE_WAY),
  })
  const runsVersion = () => automationsStore.runsVersion(props.automation.workerId, props.automation.automationId)
  createEffect(on(() => props.open && props.isOnline && !props.isArchived && (level()?.workingRuns ?? 0) > 0 && runsVersion(), (version) => {
    if (version !== false)
      void readRuns()
    else
      setRuns(NO_RUN_IN_THE_WAY)
  }))

  const offline = () => props.isOnline ? undefined : offlineText(props.automation.workerId)
  const paused = () => {
    const automation = level()
    return automation !== undefined && isPaused(automation)
  }
  return (
    <>
      <button type="button" role="menuitem" onClick={() => openAutomationDialog({ kind: 'runs', automation: props.automation })}>Show Runs…</button>
      <Show when={!props.isArchived}>
        <DisabledReasonMenuItem reason={offline() ?? runNowRefusal(runs())} onClick={() => void runNow(props.automation)}>Run Now</DisabledReasonMenuItem>
        <DisabledReasonMenuItem reason={offline() ?? folderRefusal(runs())} onClick={() => openAutomationDialog({ kind: 'text', automation: props.automation })}>Run Now with Text…</DisabledReasonMenuItem>
        <DisabledReasonMenuItem reason={offline()} onClick={() => void (paused() ? resumeAutomation : pauseAutomation)(props.automation)}>{paused() ? 'Resume' : 'Pause'}</DisabledReasonMenuItem>
        <DisabledReasonMenuItem reason={offline()} onClick={() => editAutomation(props.automation)}>Edit…</DisabledReasonMenuItem>
      </Show>
      <DisabledReasonMenuItem reason={offline()} onClick={() => void exportAutomation(props.automation)}>Export…</DisabledReasonMenuItem>
    </>
  )
}
