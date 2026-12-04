import type { NewTabTarget } from './AppShellDialogs'
import type { BrowserAgentDirectoryDeps } from './browserAgentDirectory'
import type { AgentTab, BrowserTab, Tab } from '~/stores/tab.types'
import { describe, expect, it, vi } from 'vitest'
import { branchKey } from '~/components/workspace/branchKeys'
import { NO_BRANCH_LABEL } from '~/components/workspace/workspaceTabTree.model'
import { AgentActivityState, QueueHeadDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createBrowserAgentDirectory } from './browserAgentDirectory'

const BROWSER: BrowserTab = {
  type: TabType.BROWSER,
  id: 'b1',
  workspaceId: 'ws',
  workerId: 'w-1',
  workingDir: '/repo/app',
  url: '',
  ownerTabId: '',
  boundAgentId: '',
  networkWorkerId: '',
}

function agent(id: string, fields: Partial<AgentTab> = {}): AgentTab {
  return {
    type: TabType.AGENT,
    id,
    workspaceId: 'ws',
    workerId: 'w-1',
    gitToplevel: '/repo',
    ...fields,
  }
}

/** `activity` states the level that each agent's Worker published. */
function setup(tabs: Tab[], activity: Record<string, AgentActivityState> = {}) {
  const repoGitStore = createRepoGitStore()
  const agentActivityStore = createAgentActivityStore()
  for (const [agentId, state] of Object.entries(activity))
    agentActivityStore.seedPublished(agentId, state)
  const openAgent = vi.fn<(target: NewTabTarget) => Promise<string | undefined>>(async () => undefined)
  const deps: BrowserAgentDirectoryDeps = {
    view: {
      // The order of `tabs` is the MRU order.
      mruOrder: workspaceId => tabs.filter(tab => tab.workspaceId === workspaceId),
      getAgentTab: id => tabs.find((tab): tab is AgentTab => tab.type === TabType.AGENT && tab.id === id),
    },
    repoGitStore,
    agentActivityStore,
    openAgent,
  }
  return {
    deps,
    repoGitStore,
    agentActivityStore,
    openAgent,
  }
}

describe('createBrowserAgentDirectory', () => {
  it('lists the steerable agents of the workspace across Workers, most recent first', () => {
    const { deps } = setup([
      agent('recent'),
      {
        type: TabType.TERMINAL,
        id: 't1',
        workspaceId: 'ws',
        workerId: 'w-1',
      },
      agent('elsewhere', { workerId: 'w-2' }),
      agent('read-only-child', { parentAgentId: 'recent', acceptsMessages: false }),
      agent('writable-child', { parentAgentId: 'recent', acceptsMessages: true }),
      agent('other-workspace', { workspaceId: 'ws-2' }),
      agent('older'),
    ])
    const directory = createBrowserAgentDirectory(deps, () => BROWSER)
    expect(directory.agents().map(a => a.id)).toEqual([
      'recent',
      'elsewhere',
      'writable-child',
      'older',
    ])
  })

  it('lists no agent before the tab has a Worker, or with no tab', () => {
    const { deps } = setup([
      agent('a1'),
    ])
    expect(createBrowserAgentDirectory(deps, () => ({ ...BROWSER, workerId: undefined })).agents()).toEqual([])
    expect(createBrowserAgentDirectory(deps, () => undefined).agents()).toEqual([])
  })

  it('groups by the branch that the repository store reports', () => {
    const { deps, repoGitStore } = setup([])
    repoGitStore.upsert(repoKey('w-1', '/repo'), { workerId: 'w-1', toplevel: '/repo', branch: 'fix-auth' })
    const directory = createBrowserAgentDirectory(deps, () => BROWSER)
    expect(directory.branchOf(agent('a1'))).toEqual({
      key: branchKey('fix-auth', 'w-1', '/repo'),
      label: 'fix-auth',
    })
  })

  it('labels an agent whose branch is not known yet as no branch', () => {
    const { deps } = setup([])
    const directory = createBrowserAgentDirectory(deps, () => BROWSER)
    expect(directory.branchOf(agent('a1')).label).toBe(NO_BRANCH_LABEL)
  })

  // The published level reaches a hidden agent tab, and a prompt that holds
  // the turn is still a turn that a queued pick waits for.
  it('reports an agent as working while its Worker publishes WORKING or WAITING_FOR_USER', () => {
    const { deps } = setup([], {
      working: AgentActivityState.WORKING,
      prompting: AgentActivityState.WAITING_FOR_USER,
      idle: AgentActivityState.IDLE,
    })
    const directory = createBrowserAgentDirectory(deps, () => BROWSER)
    expect(directory.isWorking('working')).toBe(true)
    expect(directory.isWorking('prompting')).toBe(true)
    expect(directory.isWorking('idle')).toBe(false)
    expect(directory.isWorking('unreported')).toBe(false)
  })

  it('follows the level that the Worker publishes next', () => {
    const { deps, agentActivityStore } = setup([], { a1: AgentActivityState.IDLE })
    const directory = createBrowserAgentDirectory(deps, () => BROWSER)
    agentActivityStore.apply('a1', AgentActivityState.WORKING)
    expect(directory.isWorking('a1')).toBe(true)
    agentActivityStore.apply('a1', AgentActivityState.IDLE)
    expect(directory.isWorking('a1')).toBe(false)
  })

  it('lets a steer join only a working agent whose provider steers', () => {
    const { deps } = setup([
      agent('steers', { queueHeadDispatch: QueueHeadDispatch.STEER }),
      agent('prompting', { queueHeadDispatch: QueueHeadDispatch.STEER }),
      agent('preempts', { queueHeadDispatch: QueueHeadDispatch.PREEMPT }),
      agent('idle', { queueHeadDispatch: QueueHeadDispatch.STEER }),
      agent('unknown', { queueHeadDispatch: QueueHeadDispatch.STEER }),
    ], {
      steers: AgentActivityState.WORKING,
      prompting: AgentActivityState.WAITING_FOR_USER,
      preempts: AgentActivityState.WORKING,
      idle: AgentActivityState.IDLE,
    })
    const directory = createBrowserAgentDirectory(deps, () => BROWSER)
    expect(directory.canSteer('steers')).toBe(true)
    expect(directory.canSteer('prompting')).toBe(true)
    expect(directory.canSteer('preempts')).toBe(false)
    expect(directory.canSteer('idle')).toBe(false)
    expect(directory.canSteer('unknown')).toBe(false)
    expect(directory.canSteer('no-such-agent')).toBe(false)
  })

  // The To: menu chooses the agent that it opened, so the id must come back.
  it('opens a new agent at the tab\'s Worker and working directory, and resolves with its id', async () => {
    const { deps, openAgent } = setup([])
    openAgent.mockResolvedValue('new-agent')
    await expect(createBrowserAgentDirectory(deps, () => BROWSER).openAgentOnBranch()).resolves.toBe('new-agent')
    expect(openAgent).toHaveBeenCalledExactlyOnceWith({ workerId: 'w-1', workingDir: '/repo/app' })
  })

  it('resolves with no id when no agent opened', async () => {
    const { deps, openAgent } = setup([])
    openAgent.mockResolvedValue(undefined)
    await expect(createBrowserAgentDirectory(deps, () => BROWSER).openAgentOnBranch()).resolves.toBeUndefined()
  })

  it('leaves the target to the current tab context when the tab states none', async () => {
    const { deps, openAgent } = setup([])
    await createBrowserAgentDirectory(deps, () => ({ ...BROWSER, workerId: undefined, workingDir: undefined })).openAgentOnBranch()
    expect(openAgent).toHaveBeenCalledExactlyOnceWith({})
  })

  // A Browser tab that runs on another Worker than its target has an empty
  // directory. The target then omits the directory, so `handleOpenAgent`
  // takes it from the current tab context.
  it('states the Worker alone when the tab\'s working directory is empty', async () => {
    const { deps, openAgent } = setup([])
    await createBrowserAgentDirectory(deps, () => ({ ...BROWSER, workingDir: '' })).openAgentOnBranch()
    expect(openAgent).toHaveBeenCalledExactlyOnceWith({ workerId: 'w-1' })
  })

  it('leaves the whole target open once the tab is gone', async () => {
    const { deps, openAgent } = setup([])
    await createBrowserAgentDirectory(deps, () => undefined).openAgentOnBranch()
    expect(openAgent).toHaveBeenCalledExactlyOnceWith({})
  })

  // The directory reads the tab each time, so a tab whose payload arrives
  // after the pane mounted lists the agents of its Worker from then on.
  it('follows the tab when its Worker becomes known', () => {
    const { deps } = setup([
      agent('a1'),
    ])
    let tab: BrowserTab | undefined = { ...BROWSER, workerId: undefined }
    const directory = createBrowserAgentDirectory(deps, () => tab)
    expect(directory.agents()).toEqual([])
    tab = BROWSER
    expect(directory.agents().map(a => a.id)).toEqual(['a1'])
  })
})
