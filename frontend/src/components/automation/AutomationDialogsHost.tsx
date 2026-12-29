import type { Component } from 'solid-js'
import type { AutomationFormHostProps } from './AutomationFormHost'
import type { AutomationDialogTarget } from './automationShell'
import { onCleanup, Show } from 'solid-js'
import { AutomationFamilyDialog } from './AutomationFamilyDialogs'
import { AutomationFormHost } from './AutomationFormHost'
import { AutomationReviewDialog } from './AutomationReviewDialog'
import { AutomationRunsDialog } from './AutomationRunsDialog'
import { AutomationRunsSettingDialog } from './AutomationRunsSettingDialog'
import {
  automationDialogTarget,
  automationRunsSettingTarget,
  closeAutomationDialog,
  closeAutomationRunsSetting,
} from './automationShell'
import { RunWithTextDialog } from './RunWithTextDialog'

function dialogOf(target: AutomationDialogTarget) {
  switch (target.kind) {
    case 'text':
      return <RunWithTextDialog automation={target.automation} onClose={closeAutomationDialog} />
    case 'review':
      return <AutomationReviewDialog known={target.known} onClose={closeAutomationDialog} />
    case 'runs':
      return <AutomationRunsDialog automation={target.automation} onClose={closeAutomationDialog} />
    default:
      return <AutomationFamilyDialog automation={target.automation} change={target.kind} onClose={closeAutomationDialog} />
  }
}

/** Every dialog of an Automation that a menu, the palette, or an entry of Needs Attention asked for. Mount it once in the shell. */
export const AutomationDialogsHost: Component<AutomationFormHostProps> = (props) => {
  onCleanup(() => {
    closeAutomationDialog()
    closeAutomationRunsSetting()
  })
  return (
    <>
      <AutomationFormHost {...props} />
      <Show when={automationDialogTarget()} keyed>
        {dialogOf}
      </Show>
      <Show when={automationRunsSettingTarget()} keyed>
        {workerId => <AutomationRunsSettingDialog workerId={workerId} onClose={closeAutomationRunsSetting} />}
      </Show>
    </>
  )
}
