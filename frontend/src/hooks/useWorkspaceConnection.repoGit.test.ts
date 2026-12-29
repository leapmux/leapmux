import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { useWorkspaceConnection } from '~/hooks/useWorkspaceConnection'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { terminalDisplayStatus } from '~/stores/tab.helpers'
import { TERMINAL_DISCONNECTED } from '~/stores/tab.types'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestQuakeStore, createTestTabStores } from '~/test-support/tabStores'

vi.mock('~/api/workerRpc', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerRpc')>()
  return {
    ...actual,
    workerAgent: {
      ...actual.workerAgent,
      // The tail-reconcile effect asks for the newest page of every agent tab.
      // Answered with an empty page so the hook's own promise chains settle.
      listAgentMessages: vi.fn().mockResolvedValue({ messages: [], hasMore: false }),
    },
    channelManager: {
      getOrOpenChannel: vi.fn().mockResolvedValue('ch-1'),
      hasOpenChannelForWorker: vi.fn().mockReturnValue(true),
      fatalCloseInfo: vi.fn(() => null),
    },
  }
})

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
  showInfoToast: vi.fn(),
  showWarnToastUnlessDisconnected: vi.fn(),
}))

/**
 * The real stream hook dials a channel. Replaced with a capture so a test can
 * report the offline / online transitions itself -- which is the whole input
 * to the sweep effect under test.
 */
const streams = vi.hoisted(() => ({ opts: undefined as unknown }))

vi.mock('~/hooks/useWatchEventsStreams', () => ({
  useWatchEventsStreams: (opts: unknown) => {
    streams.opts = opts
    return {
      reconnectNow: vi.fn(),
      isWaiting: () => false,
      abortSignalFor: () => undefined,
      agentReplaySignal: () => undefined,
    }
  },
}))

beforeEach(() => {
  streams.opts = undefined
})

const WS = 'ws-repo-git-offline'
const WORKER = 'w-1'
const REPO = '/home/dev/repo'

let nextPosition = 0

/**
 * One agent tab and one terminal tab on the same worker, over a real CRDT
 * bridge, with the worker's repo already known to the git store.
 *
 * The agent tab is deliberately left UNSELECTED. A background tab is the whole
 * case: the active tab is refreshed by AppShell whenever its context changes,
 * so it repairs itself and can never show the defect.
 */
function mountConnection() {
  const harness = installTestLayoutBridge({ workspaceId: WS })
  const { view, metadata, selection, workerOnline } = createTestTabStores(WS)
  const repoGitStore = createRepoGitStore()
  const chatStore = createChatStore()

  const place = (type: TabType, id: string) => {
    nextPosition += 1
    addTestTab({
      type,
      id,
      tileId: harness.rootTileId,
      position: `p${nextPosition}`,
      workerId: WORKER,
    })
  }
  place(TabType.AGENT, 'a1')
  place(TabType.TERMINAL, 't1')
  // `workerId` is deliberately absent here: it lives on the projection, and
  // the `addTestTab` above carries it there. TabMetadata has no such field.
  metadata.patch('a1', { workingDir: REPO, gitToplevel: REPO, agentStatus: AgentStatus.ACTIVE })
  metadata.patch('t1', { workingDir: REPO, gitToplevel: REPO, terminalStatus: TerminalStatus.READY })

  repoGitStore.upsert(repoKey(WORKER, REPO), {
    workerId: WORKER,
    toplevel: REPO,
    branch: 'feature/sidebar',
    originUrl: 'git@example.com:org/repo.git',
    gitStatusSeen: true,
  })

  let dispose!: () => void
  createRoot((d) => {
    dispose = d
    useWorkspaceConnection({
      workerOnline,
      chatStore,
      agentInputQueueStore: createAgentInputQueueStore(),
      view,
      metadata,
      visibleKeyForTile: (tileId: string) => selection.activeKeyForTile(tileId),
      controlStore: createControlStore(),
      quakeStore: createTestQuakeStore(),
      getActiveQuakeKeyId: () => null,
      agentSessionStore: createAgentSessionStore(),
      agentActivityStore: createAgentActivityStore(),
      repoGitStore,
      settingsLoading: createLoadingSignal(),
      getActiveWorkspaceId: () => WS,
    })
  })
  return {
    dispose,
    repoGitStore,
    chatStore,
    view,
    metadata,
    workerOnline,
  }
}

/**
 * What a dropped worker link may and may not take with it.
 *
 * `useWatchEventsStreams` reports a worker offline for any transport-shaped
 * failure -- a closed socket, a sleeping laptop, a restarted hub. The sweep
 * that follows used to call `repoGitStore.clearForWorker`, which deleted the
 * branch, the origin URL and the diff stats for every repo on that worker.
 *
 * Three rules kept a BACKGROUND tab from recovering. `useTabHydrators` re-asks
 * only for a tab that is not `hydrated`, and an agent tab stays `hydrated` for
 * the rest of the page. The worker sends a git status at that agent's own turn
 * end. The catch-up replay after a reconnect carries one only for an agent
 * promoted to FULL.
 *
 * Meanwhile `Tab.gitToplevel` survives the outage untouched, and
 * `branchKeys.repoKeyAndLabel` groups a tab by that field alone. So the
 * sidebar kept the repo group and moved every tab under it to the no-branch
 * bucket, until the user clicked the tab or the Files refresh button.
 *
 * The entry is last-known repo state, not a liveness claim. The store already
 * keeps it across one transient bad probe ("keeping last-good repo state" in
 * `RepoGitStore.refresh`), and `RepoGitState.nonRepoProbeIgnored` limits that
 * to one. Permanent removal has its own caller: `useWorkerSection` clears on
 * deregistration.
 */
describe('useWorkspaceConnection worker-offline sweep', () => {
  it('keeps a background tab\'s branch and origin when the worker link drops', () => {
    const { dispose, repoGitStore, workerOnline } = mountConnection()
    try {
      workerOnline.setOnline(WORKER, false)

      const repo = repoGitStore.get(repoKey(WORKER, REPO))
      expect(repo?.branch, 'a transport blip is not news about the working tree').toBe('feature/sidebar')
      expect(repo?.originUrl).toBe('git@example.com:org/repo.git')
    }
    finally {
      dispose()
    }
  })

  it('still knows the branch after the link returns, with no tab click', () => {
    const { dispose, repoGitStore, workerOnline } = mountConnection()
    try {
      workerOnline.setOnline(WORKER, false)
      workerOnline.setOnline(WORKER, true)

      expect(
        repoGitStore.get(repoKey(WORKER, REPO))?.branch,
        'a backgrounded agent tab gets no catch-up git status, so a drop here is permanent',
      ).toBe('feature/sidebar')
    }
    finally {
      dispose()
    }
  })

  it('leaves a repo on a still-connected worker alone', () => {
    const { dispose, repoGitStore, workerOnline } = mountConnection()
    try {
      repoGitStore.upsert(repoKey('w-2', REPO), { workerId: 'w-2', toplevel: REPO, branch: 'main' })
      workerOnline.setOnline(WORKER, false)

      expect(repoGitStore.get(repoKey('w-2', REPO))?.branch).toBe('main')
    }
    finally {
      dispose()
    }
  })

  it('still disconnects the worker\'s running terminals', () => {
    const { dispose, view, workerOnline } = mountConnection()
    try {
      workerOnline.setOnline(WORKER, false)

      expect(terminalDisplayStatus(view.getTerminalTab('t1')!, workerOnline.isOnline)).toBe(TERMINAL_DISCONNECTED)
    }
    finally {
      dispose()
    }
  })

  it('shows background agents as inactive offline and retains the last reported status', () => {
    const { dispose, view, metadata, workerOnline } = mountConnection()
    try {
      expect(view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)
      workerOnline.setOnline(WORKER, false)
      expect(view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.INACTIVE)
      expect(metadata.get('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)
      workerOnline.setOnline(WORKER, true)
      expect(view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)
    }
    finally {
      dispose()
    }
  })
})
