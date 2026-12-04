import type { NewTabTarget } from './AppShellDialogs'
import type { BrowserAgentDirectory } from '~/components/browser/BrowserBindMenu'
import type { AgentActivityStore } from '~/stores/agentActivity.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { AgentTab, BrowserTab, Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { tabBranchKey } from '~/components/workspace/branchKeys'
import { NO_BRANCH_LABEL } from '~/components/workspace/workspaceTabTree.model'
import { QueueHeadDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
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

/** A steerable agent tab on `workerId`. */
function isCandidate(tab: Tab, workerId: string): tab is AgentTab {
  return isAgentTab(tab) && isSteerableAgentTab(tab) && tab.workerId === workerId
}

/**
 * The agents that a Browser tab's picks can go to, from the shell's stores.
 *
 * - The agents are the steerable agent tabs of the tab's workspace on the
 *   tab's own Worker, most recently used first. `BindBrowserTab` refuses an
 *   agent of another Worker, and such an agent's `leapmux browser` reaches its
 *   own Worker, not this tab.
 * - The branches come from the repository store, as the sidebar groups tabs.
 * - An agent works while the activity level that its Worker published says
 *   so, as the spinner of its tab does. That level reaches every agent tab of
 *   the workspace, hidden ones included. The input queue's own snapshot does
 *   not: a hidden tab receives none.
 * - A steer can join an agent's turn while the agent works and its provider
 *   steers (`queueHeadDispatch` STEER). The Worker decides at the steer itself.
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
      const workerId = tab?.workerId
      if (!tab || !workerId)
        return []
      return deps.view.mruOrder(tab.workspaceId).filter(candidate => isCandidate(candidate, workerId))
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
      && deps.view.getAgentTab(agentId)?.queueHeadDispatch === QueueHeadDispatch.STEER,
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
