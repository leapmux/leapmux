import type { Component } from 'solid-js'
import type { LocalBusyWork } from '~/api/platformBridge'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { countBusyTabs, LocalBusyWorkList } from '~/components/desktop/LocalBusyWorkList'
import { pluralize } from '~/lib/plural'

export type LocalStopIntent = 'quit' | 'switch-mode' | 'stop-worker'

export interface LocalStopConfirmDialogProps {
  intent: LocalStopIntent
  busyWork: LocalBusyWork
  onConfirm: () => void
  onCancel: () => void
}

export const LocalStopConfirmDialog: Component<LocalStopConfirmDialogProps> = (props) => {
  const title = () => {
    switch (props.intent) {
      case 'quit':
        return 'Quit LeapMux'
      case 'switch-mode':
        return 'Switch Mode'
      case 'stop-worker':
        return 'Stop Local Worker'
    }
  }
  const confirmLabel = () => {
    switch (props.intent) {
      case 'quit':
        return 'Quit Anyway'
      case 'switch-mode':
        return 'Switch Mode Anyway'
      case 'stop-worker':
        return 'Stop Local Worker Anyway'
    }
  }
  const lead = () => {
    const count = pluralize(countBusyTabs(props.busyWork), 'tab')
    switch (props.intent) {
      case 'quit':
        return `Quitting stops work in ${count}:`
      case 'switch-mode':
        return `Switching mode stops work in ${count}:`
      case 'stop-worker':
        return `Stopping the local Worker stops work in ${count}:`
    }
  }

  return (
    <ConfirmDialog
      title={title()}
      confirmLabel={confirmLabel()}
      danger
      data-testid="local-stop-confirm-dialog"
      confirmTestId="local-stop-confirm-confirm"
      cancelTestId="local-stop-confirm-cancel"
      onConfirm={() => props.onConfirm()}
      onCancel={() => props.onCancel()}
    >
      <p>{lead()}</p>
      <LocalBusyWorkList busyWork={props.busyWork} action={props.intent} />
    </ConfirmDialog>
  )
}
