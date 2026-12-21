import type { Component } from 'solid-js'
import type { LocalBusyWork } from '~/api/platformBridge'
import type { TabBusyReason } from '~/components/shell/tabBusyProbe'
import { createMemo, For } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { TabBusyDetails } from '~/components/shell/TabBusyDetails'
import { busyGroupList } from '~/components/shell/TabBusyDetails.css'
import { pluralize } from '~/lib/plural'

export type LocalStopIntent = 'quit' | 'switch-mode' | 'stop-worker' | 'logout'

export interface LocalStopConfirmDialogProps {
  intent: LocalStopIntent
  busyWork: LocalBusyWork
  onConfirm: () => void
  onCancel: () => void
}

interface BusyTabEntry {
  title: string
  reason: TabBusyReason
}

export const LocalStopConfirmDialog: Component<LocalStopConfirmDialogProps> = (props) => {
  const items = createMemo<BusyTabEntry[]>(() => {
    const out: BusyTabEntry[] = []
    for (const agent of props.busyWork.agents) {
      out.push({
        title: agent.title || 'Agent',
        reason: {
          kind: 'agent-work',
          activeBackgroundTasks: agent.activeBackgroundTasks,
          activeChildAgents: agent.activeChildAgents,
        },
      })
    }
    for (const terminal of props.busyWork.terminals) {
      out.push({
        title: terminal.title || 'Terminal',
        reason: {
          kind: 'terminal-processes',
          processes: terminal.processes,
          totalCount: terminal.totalCount,
        },
      })
    }
    return out
  })

  const totalTabs = () => items().length
  const title = () => {
    switch (props.intent) {
      case 'quit':
        return 'Quit LeapMux'
      case 'switch-mode':
        return 'Switch mode'
      case 'stop-worker':
        return 'Stop local worker'
      case 'logout':
        return 'Sign out'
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
      case 'logout':
        return 'Sign Out Anyway'
    }
  }
  const lead = () => {
    const count = pluralize(totalTabs(), 'tab')
    switch (props.intent) {
      case 'quit':
        return `Quitting stops work in ${count}:`
      case 'switch-mode':
        return `Switching mode stops work in ${count}:`
      case 'stop-worker':
        return `Stopping the local Worker stops work in ${count}:`
      case 'logout':
        return `Signing out stops work in ${count}:`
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
      <div class={busyGroupList} data-testid="local-stop-busy-list">
        <For each={items()}>
          {item => (
            <div>
              <strong>{item.title}</strong>
              <TabBusyDetails reason={item.reason} action={props.intent} />
            </div>
          )}
        </For>
      </div>
    </ConfirmDialog>
  )
}
