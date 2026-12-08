import type { NewTabTarget } from './AppShellDialogs'
import type { BrowserAgentDirectory } from '~/components/browser/BrowserBindMenu'
import type { AgentActivityStore } from '~/stores/agentActivity.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { AgentTab, BrowserTab, Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { tabBranchKey } from '~/components/workspace/branchKeys'
import { NO_BRANCH_LABEL } from '~/components/workspace/workspaceTabTree.model'
import { QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { activityInterruptsWork } from '~/stores/agentActivity.store'
import { repoGitView } from '~/stores/repoGit'
import { isSteerableAgentTab } from '~/stores/tab.helpers'
import { isAgentTab } from '~/stores/tab.types'

export interface BrowserAgentDirectoryDeps {
  view: Pick<TabView, 'mruOrder' | 'getAgentTab'>
  repoGitStore: RepoGitStore
  agentActivityStore: Pick<AgentActivityStore, 'publishedState'>
  /**
   * Open a new agent at `target`, on the path that the new-tab menu takes,
   * beside the Browser tab. Resolves with the id of the new agent tab, or
   * undefined when no agent opened.
   */
  openAgent: (target: NewTabTarget) => Promise<string | undefined>
}

function isCandidate(tab: Tab): tab is AgentTab {
  return isAgentTab(tab) && isSteerableAgentTab(tab) && Boolean(tab.workerId)
}

/**
 * The agents that a Browser tab's picks can go to, from the shell's stores.
 *
 * - The list includes steerable agents across all Workers in the Browser
 *   tab's workspace, most recently used first.
 * - The branches come from the repository store, as the sidebar groups tabs.
 * - An agent works while the activity level that its Worker published says
 *   so, as the spinner of its tab does. That level reaches every agent tab of
 *   the workspace, hidden ones included. The input queue's own snapshot does
 *   not: a hidden tab receives none.
 * - A steer can join an agent's turn while the agent works and its provider
 *   steers (`queuedInputDispatch` STEER). The Worker decides at the steer itself.
 * - A new agent opens at the Browser tab's Worker and working directory.
 */
export function createBrowserAgentDirectory(
  deps: BrowserAgentDirectoryDeps,
  browserTab: () => BrowserTab | undefined,
): BrowserAgentDirectory {
  const isWorking = (agentId: string) => activityInterruptsWork(deps.agentActivityStore.publishedState(agentId))
  return {
    agents: () => {
      const tab = browserTab()
      if (!tab?.workerId)
        return []
      return deps.view.mruOrder(tab.workspaceId).filter(isCandidate)
    },
    branchOf: (agent) => {
      const git = repoGitView(agent, deps.repoGitStore)
      return {
        key: tabBranchKey(agent, deps.repoGitStore, git),
        label: git.branchLabel ?? NO_BRANCH_LABEL,
      }
    },
    isWorking,
    canSteer: agentId => isWorking(agentId)
      && deps.view.getAgentTab(agentId)?.queuedInputDispatch === QueuedInputDispatch.STEER,
    openAgentOnBranch: () => {
      const tab = browserTab()
      return deps.openAgent({
        ...(tab?.workerId
          ? { workerId: tab.workerId }
          : {}),
        ...(tab?.workingDir
          ? { workingDir: tab.workingDir }
          : {}),
      })
    },
  }
}
