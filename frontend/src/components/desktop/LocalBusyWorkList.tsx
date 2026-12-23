import type { Component } from 'solid-js'
import type { LocalBusyWork } from '~/api/platformBridge'
import type { TabBusyAction } from '~/components/shell/TabBusyDetails'
import type { TabBusyReason } from '~/components/shell/tabBusyProbe'
import { createMemo, For } from 'solid-js'
import { TabBusyDetails } from '~/components/shell/TabBusyDetails'
import { busyGroupList } from '~/components/shell/TabBusyDetails.css'

export function countBusyTabs(busyWork: LocalBusyWork): number {
  return busyWork.agents.length + busyWork.terminals.length
}

interface BusyTabEntry {
  title: string
  reason: TabBusyReason
}

/** Each tab whose work `action` stops, with what runs in it. */
export const LocalBusyWorkList: Component<{ busyWork: LocalBusyWork, action: TabBusyAction }> = (props) => {
  const items = createMemo<BusyTabEntry[]>(() => [
    ...props.busyWork.agents.map((agent): BusyTabEntry => ({
      title: agent.title || 'Agent',
      reason: {
        kind: 'agent-work',
        activeBackgroundTasks: agent.activeBackgroundTasks,
        activeChildAgents: agent.activeChildAgents,
      },
    })),
    ...props.busyWork.terminals.map((terminal): BusyTabEntry => ({
      title: terminal.title || 'Terminal',
      reason: {
        kind: 'terminal-processes',
        processes: terminal.processes,
        totalCount: terminal.totalCount,
      },
    })),
  ])

  return (
    <div class={busyGroupList} data-testid="local-stop-busy-list">
      <For each={items()}>
        {item => (
          <div>
            <strong>{item.title}</strong>
            <TabBusyDetails reason={item.reason} action={props.action} />
          </div>
        )}
      </For>
    </div>
  )
}
