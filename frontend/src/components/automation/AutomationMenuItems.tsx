import type { Component } from 'solid-js'
import type { AutomationRef } from './automationShell'
import { Show } from 'solid-js'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { exportAutomation, folderRefusal, pauseAutomation, resumeAutomation, runNow } from './automationActions'
import { editAutomation, openAutomationDialog } from './automationShell'
import { isPaused } from './automationState'
import { useAutomationRunAvailability } from './useAutomationRunAvailability'

/** What the menu of an Automation does itself: its runs, its state, its form, and its file. A row adds the actions of its workspace. */
export const AutomationMenuItems: Component<{
  automation: AutomationRef
  isOnline: boolean
  /** Its workspace stands in the archive, so nothing of it can start. */
  isArchived: boolean
  /** The menu is open. The runs are read only then. */
  open: boolean
}> = (props) => {
  const { level, unavailable, runs, runReason } = useAutomationRunAvailability(props)
  const paused = () => {
    const automation = level()
    return automation !== undefined && isPaused(automation)
  }
  return (
    <>
      <button type="button" role="menuitem" onClick={() => openAutomationDialog({ kind: 'runs', automation: props.automation })}>Show Runs…</button>
      <Show when={!props.isArchived}>
        <DisabledReasonMenuItem reason={runReason()} onClick={() => void runNow(props.automation)}>Run Now</DisabledReasonMenuItem>
        <Show when={!level()?.terminal}>
          <DisabledReasonMenuItem reason={unavailable() ?? folderRefusal(runs())} onClick={() => openAutomationDialog({ kind: 'text', automation: props.automation })}>Run Now with Text…</DisabledReasonMenuItem>
        </Show>
        <DisabledReasonMenuItem reason={unavailable()} onClick={() => void (paused() ? resumeAutomation : pauseAutomation)(props.automation)}>{paused() ? 'Resume' : 'Pause'}</DisabledReasonMenuItem>
        <DisabledReasonMenuItem reason={unavailable()} onClick={() => editAutomation(props.automation)}>Edit…</DisabledReasonMenuItem>
      </Show>
      <DisabledReasonMenuItem reason={unavailable()} onClick={() => void exportAutomation(props.automation)}>Export…</DisabledReasonMenuItem>
    </>
  )
}
