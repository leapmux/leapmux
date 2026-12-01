import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import type { Tab } from '~/stores/tab.types'
import { workerAgent, workerTerminal } from '~/api/workerRpc'
import { BACKGROUND_TASK_ROLE_CAPABILITIES } from '~/generated/contracts/background-task-roles'
import { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabHydrationStatus, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createLogger } from '~/lib/logger'
import { activityInterruptsWork } from '~/stores/agentActivity.store'
import { isActiveBackgroundTaskStatus } from '~/stores/chatBackgroundTasks'
import { isSubagentTab, tabDisplayLabel } from '~/stores/tab.helpers'

const log = createLogger('tabBusyProbe')

export interface TabBusyTerminalProcess {
  readonly pid: number
  readonly name: string
}

/** Why stopping a tab or app would interrupt work, and what that work is. */
export type TabBusyReason
  = | {
    kind: 'agent-work'
    activeBackgroundTasks: readonly string[]
    activeChildAgents: readonly string[]
  }
  | { kind: 'terminal-processes', processes: readonly TabBusyTerminalProcess[], totalCount: number }

/** One busy tab and the reason, for the aggregated bulk-close prompt. */
export interface BusyTab {
  tab: Tab
  title: string
  reason: TabBusyReason
}

export interface TabBusyProbeDeps {
  /** The tab's background-task rows, scoped to that tab (root roll-up or a child's own). */
  tasksFor: (agentId: string) => BackgroundTaskItem[]
  /**
   * Write the level the Worker PUBLISHED into the display store --
   * AgentActivityStore.seedPublished.
   *
   * A write, and never a read: which state the guard asks about is the whole
   * reason this probe exists (see below).
   */
  seedActivity: (agentId: string, state: AgentActivityState) => void
}

/**
 * Answers "would closing this tab interrupt running work".
 *
 * BOTH kinds ask the Worker, and the answer is the Worker's exact word:
 *
 * - a TERMINAL asks because nothing watches a terminal's process tree
 *   continuously and nothing should: the answer is wanted once, at the moment
 *   of the close.
 * - an AGENT asks because the level this client holds is DEBOUNCED. The Worker
 *   holds a settle for three seconds so the completion sound does not ring for
 *   work that resumes, which means the store says "busy" for that long after
 *   the work finished. A guard reading it would raise a confirmation dialog over
 *   nothing, and would disagree with the CLI guard, which reads the exact
 *   state. One round trip per worker buys one answer for both surfaces.
 *
 * The agent round trip also REPAIRS the display store on its way past. It
 * already holds the Worker's own answer, so it corrects a level that drifted --
 * a WORKING left over from a link that dropped with no offline sweep, which no
 * later transition would correct because the Worker has nothing left to
 * announce. That write takes the PUBLISHED level, never the exact one beside
 * it: the exact value ignores the settle window, so writing it would drop the
 * spinner early and a resume inside the window broadcasts nothing.
 *
 * Ordinary close callers use the available busy reasons. Destructive
 * worktree actions also need to know whether any Worker failed to answer.
 */
export function createTabBusyProbe(deps: TabBusyProbeDeps) {
  /**
   * A subagent tab closes in the UI only: the worker treats CloseTab of a
   * child agent as tab-close-only, the transcript survives and the tab can be
   * revived. Nothing stops, so there is nothing to warn about.
   */
  const guardedAgentTab = (tab: Tab): boolean => tab.type === TabType.AGENT && !isSubagentTab(tab)

  const idsByWorker = (tabs: readonly Tab[], want: (tab: Tab) => boolean): Map<string, string[]> => {
    const byWorker = new Map<string, string[]>()
    for (const tab of tabs) {
      if (!want(tab) || !tab.workerId)
        continue
      const ids = byWorker.get(tab.workerId)
      if (ids)
        ids.push(tab.id)
      else
        byWorker.set(tab.workerId, [tab.id])
    }
    return byWorker
  }

  /**
   * Ask every worker that hosts one of these agents for the EXACT activity
   * state, one request per worker.
   *
   * activityInterruptsWork, not "busy". They differ for an agent blocked on a
   * permission prompt. The indicator must not spin at somebody who is being
   * asked a question, but its turn is still in flight and this close kills it
   * along with every background task under it.
   */
  const agentReasons = async (tabs: readonly Tab[], errors: unknown[]): Promise<Map<string, TabBusyReason>> => {
    const out = new Map<string, TabBusyReason>()
    await Promise.all([
      ...idsByWorker(tabs, guardedAgentTab),
    ].map(async ([workerId, tabIds]) => {
      try {
        const resp = await workerAgent.inspectAgentActivity(workerId, { tabIds })
        const checked = new Set(resp.verdicts.filter(v => v.status === TabHydrationStatus.ABSENT).map(v => v.tabId))
        for (const info of resp.agents) {
          if (info.activityState === AgentActivityState.UNSPECIFIED || info.publishedActivityState === AgentActivityState.UNSPECIFIED)
            continue
          const id = info.tabId
          checked.add(id)
          // Every agent the reply mentions, busy or not: an agent that drifted
          // to a stale WORKING is exactly the one this answer corrects.
          deps.seedActivity(id, info.publishedActivityState)
          if (!activityInterruptsWork(info.activityState))
            continue
          const activeBackgroundTasks: string[] = []
          const activeChildAgents: string[] = []
          // Every working row matters to closing, including activity-only children.
          // Partition once by role so callers receive task and child-agent titles directly.
          for (const row of deps.tasksFor(id)) {
            if (!isActiveBackgroundTaskStatus(row.status))
              continue
            const role = BACKGROUND_TASK_ROLE_CAPABILITIES[row.role]
            if (role?.countsAsTask)
              activeBackgroundTasks.push(row.title)
            else if (role?.canonicalChildActivity === true)
              activeChildAgents.push(row.title)
          }
          out.set(id, {
            kind: 'agent-work',
            activeBackgroundTasks,
            activeChildAgents,
          })
        }
        if (tabIds.some(id => !checked.has(id)))
          errors.push(new Error('The Worker did not report activity for every requested tab'))
      }
      catch (err) {
        errors.push(err)
        log.warn('Could not check agent activity', err)
      }
    }))
    return out
  }

  /**
   * Ask every worker that hosts one of these terminals, concurrently, and merge
   * the answers. One request per WORKER rather than per tab: closing a tile of
   * eight terminals on one machine is one round trip.
   */
  const terminalReasons = async (tabs: readonly Tab[], errors: unknown[]): Promise<Map<string, TabBusyReason>> => {
    const out = new Map<string, TabBusyReason>()
    await Promise.all([
      ...idsByWorker(tabs, t => t.type === TabType.TERMINAL),
    ].map(async ([workerId, terminalIds]) => {
      try {
        const resp = await workerTerminal.inspectTerminalProcesses(workerId, { terminalIds })
        for (const entry of resp.terminals) {
          if (entry.processes.length === 0)
            continue
          out.set(entry.terminalId, {
            kind: 'terminal-processes',
            processes: entry.processes,
            totalCount: entry.totalCount,
          })
        }
      }
      catch (err) {
        errors.push(err)
        log.warn('Could not check terminal activity', err)
      }
    }))
    return out
  }

  /**
   * The whole set at once, for the aggregated prompt a tile/grid/window close
   * shows before it starts closing.
   */
  const checkMany = async (tabs: readonly Tab[]): Promise<TabActivityCheck> => {
    const errors: unknown[] = []
    // Both kinds concurrently: a tile that mixes them is still one round of
    // requests, not two in sequence.
    const [terminals, agents] = await Promise.all([
      terminalReasons(tabs, errors),
      agentReasons(tabs, errors),
    ])
    const out: BusyTab[] = []
    for (const tab of tabs) {
      const reason = tab.type === TabType.TERMINAL
        ? terminals.get(tab.id) ?? null
        : agents.get(tab.id) ?? null
      if (reason) {
        out.push({
          tab,
          title: tabDisplayLabel(tab),
          reason,
        })
      }
    }
    return { busyTabs: out, errors }
  }

  const probeMany = async (tabs: readonly Tab[]): Promise<BusyTab[]> =>
    (await checkMany(tabs)).busyTabs

  /**
   * One tab, through the same dispatch the bulk probe uses, so the two cannot
   * disagree about how a tab's reason is resolved. A tab that is not busy
   * produces no row, so an empty answer means "nothing to warn about".
   */
  const probe = async (tab: Tab): Promise<TabBusyReason | null> =>
    (await probeMany([tab]))[0]?.reason ?? null

  return { checkMany, probe, probeMany }
}

export interface TabActivityCheck {
  busyTabs: BusyTab[]
  errors: unknown[]
}

export type TabBusyProbe = ReturnType<typeof createTabBusyProbe>
