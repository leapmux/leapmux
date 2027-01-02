import type { Component } from 'solid-js'
import type { LocalBusyWork } from '~/api/platformBridge'
import type { TabBusyAction } from '~/components/shell/TabBusyDetails'
import type { TabBusyReason } from '~/components/shell/tabBusyProbe'
import { createMemo, For } from 'solid-js'
import { SideChatBusyDetails, TabBusyDetails } from '~/components/shell/TabBusyDetails'
import { busyGroupList } from '~/components/shell/TabBusyDetails.css'
import { pluralize } from '~/lib/plural'

/** The count of each kind of work, such as "2 tabs and 1 side chat". */
export function countBusyWork(busyWork: LocalBusyWork): string {
  const tabs = busyWork.agents.length + busyWork.terminals.length + busyWork.computers.length
  const sideChats = busyWork.sideChats.length
  if (sideChats === 0)
    return pluralize(tabs, 'tab')
  return tabs === 0
    ? pluralize(sideChats, 'side chat')
    : `${pluralize(tabs, 'tab')} and ${pluralize(sideChats, 'side chat')}`
}

interface BusyTabEntry {
  title: string
  reason: TabBusyReason
}

/** Each tab whose work `action` stops, with what runs in it, and then each side chat that still answers. */
export const LocalBusyWorkList: Component<{ busyWork: LocalBusyWork, action: TabBusyAction }> = (props) => {
  const tabs = createMemo<BusyTabEntry[]>(() => [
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
    ...props.busyWork.computers.map((tab): BusyTabEntry => ({
      title: tab.title || 'Computer',
      reason: {
        kind: 'computer-use',
        recordings: tab.recording && 'running',
        applications: tab.applications,
      },
    })),
  ])

  return (
    <div class={busyGroupList} data-testid="local-stop-busy-list">
      <For each={tabs()}>
        {tab => (
          <div>
            <strong>{tab.title}</strong>
            <TabBusyDetails reason={tab.reason} action={props.action} />
          </div>
        )}
      </For>
      <For each={props.busyWork.sideChats}>
        {chat => (
          <div>
            <strong>{chat.title || 'Side Chat'}</strong>
            <SideChatBusyDetails action={props.action} />
          </div>
        )}
      </For>
    </div>
  )
}
