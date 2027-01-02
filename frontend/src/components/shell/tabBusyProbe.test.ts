import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createTabBusyProbe } from '~/components/shell/tabBusyProbe'
import { AgentActivityState, BackgroundTaskRole } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabHydrationStatus, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerBlockedReason, ComputerController, ComputerSessionMode, ComputerSessionStatus, ListComputerSessionsResponseSchema } from '~/generated/proto/leapmux/v1/computer_pb'

const mockInspect = vi.fn()
const mockInspectAgentActivity = vi.fn()
const mockListComputerSessions = vi.fn()
vi.mock('~/api/workerRpc', () => ({
  workerTerminal: {
    inspectTerminalProcesses: (...args: unknown[]) => mockInspect(...args),
  },
  workerAgent: {
    inspectAgentActivity: (...args: unknown[]) => mockInspectAgentActivity(...args),
  },
  workerComputer: {
    listComputerSessions: (...args: unknown[]) => mockListComputerSessions(...args),
  },
}))

function agentTab(id: string, extra: Partial<Tab> = {}): Tab {
  return {
    type: TabType.AGENT,
    id,
    workspaceId: 'ws-1',
    workerId: 'w-1',
    ...extra,
  } as Tab
}

function terminalTab(id: string, workerId = 'w-1'): Tab {
  return {
    type: TabType.TERMINAL,
    id,
    workspaceId: 'ws-1',
    workerId,
  } as Tab
}

function computerTab(id: string, workerId = 'w-1'): Tab {
  return {
    type: TabType.COMPUTER,
    id,
    workspaceId: 'ws-1',
    workerId,
  } as Tab
}

function task(overrides: Partial<BackgroundTaskItem> = {}): BackgroundTaskItem {
  return {
    role: overrides.role ?? BackgroundTaskRole.TASK_OUTCOME,
    rowKey: 'r1',
    kind: 'subagent',
    title: 'Research the API',
    activity: 'Researching',
    status: 'running',
    ...overrides,
  }
}

function makeProbe(tasks: BackgroundTaskItem[] = []) {
  const seeded = vi.fn()
  return {
    probe: createTabBusyProbe({
      tasksFor: () => tasks,
      seedActivity: seeded,
    }),
    seeded,
  }
}

/**
 * What the worker reports for one agent, as InspectAgentActivity returns it.
 *
 * The two levels differ only inside the Worker's settle window, so they default
 * to one value and a case that needs the window states both.
 */
function agentIs(id: string, activityState: AgentActivityState, publishedActivityState = activityState) {
  mockInspectAgentActivity.mockResolvedValue({
    agents: [
      { tabId: id, activityState, publishedActivityState },
    ],
    verdicts: [],
  })
}

describe('createTabBusyProbe', () => {
  beforeEach(() => {
    mockInspect.mockReset()
    mockInspect.mockResolvedValue({ terminals: [] })
    mockInspectAgentActivity.mockReset()
    mockInspectAgentActivity.mockResolvedValue({ agents: [], verdicts: [] })
    mockListComputerSessions.mockReset()
    mockListComputerSessions.mockResolvedValue(create(ListComputerSessionsResponseSchema, {}))
  })

  describe('agent tabs', () => {
    it('distinguishes an absent tab from a reply that omitted its activity', async () => {
      const { probe } = makeProbe()
      mockInspectAgentActivity.mockResolvedValue({
        agents: [],
        verdicts: [
          { tabId: 'absent', status: TabHydrationStatus.ABSENT },
        ],
      })
      const result = await probe.checkMany([
        agentTab('absent'),
        agentTab('unspecified'),
      ])
      expect(result.busyTabs).toEqual([])
      expect(result.errors).toHaveLength(1)

      expect(await probe.checkMany([
        agentTab('absent'),
      ])).toEqual({ busyTabs: [], errors: [] })
    })

    it('reports a working agent, with its active tasks', async () => {
      const { probe } = makeProbe([
        task(),
        task({ rowKey: 'r2', status: 'succeeded' }),
      ])
      agentIs('a1', AgentActivityState.WORKING)

      const reason = await probe.probe(agentTab('a1'))

      expect(reason).toEqual({
        kind: 'agent-work',
        activeBackgroundTasks: ['Research the API'],
        activeChildAgents: [],
      })
      expect(mockInspectAgentActivity).toHaveBeenCalledWith('w-1', {
        tabIds: ['a1'],
      })
      expect(mockInspect).not.toHaveBeenCalled()
    })

    it('asks the worker rather than reading the debounced level', async () => {
      // The Worker holds a settle for three seconds so the completion sound does
      // not ring for work that resumes, which means the level this client holds
      // still says WORKING after the work finished. A guard reading it would
      // raise a confirmation dialog over nothing, and would disagree with the
      // CLI guard.
      const { probe } = makeProbe([
        task(),
      ])
      agentIs('a1', AgentActivityState.IDLE)

      expect(await probe.probe(agentTab('a1'))).toBeNull()
    })

    it('fails open when the worker cannot answer', async () => {
      mockInspectAgentActivity.mockRejectedValue(new Error('worker unreachable'))
      const { probe } = makeProbe([
        task(),
      ])

      // Refusing a close nobody can confirm strands a tab the user has no other
      // way to shut, which is the same rule the terminal branch keeps.
      expect(await probe.probe(agentTab('a1'))).toBeNull()
    })

    it('seeds the published level and answers the close from the exact one', async () => {
      // The two disagree only inside the settle window: the exact value already
      // carries the settled state while the transition announcing it waits the
      // window out. The close reads the exact one, so it never refuses a close
      // for work that finished. The display takes the published one, because a
      // level written from the exact value drops the spinner early -- and if the
      // work then resumes, the Worker derives what it already published and
      // broadcasts nothing, leaving that tab with no spinner for the rest of the
      // turn.
      const { probe, seeded } = makeProbe([
        task(),
      ])
      agentIs('a1', AgentActivityState.IDLE, AgentActivityState.WORKING)

      expect(await probe.probe(agentTab('a1')), 'the exact level answers the close').toBeNull()
      expect(seeded, 'the published level seeds the display').toHaveBeenCalledWith('a1', AgentActivityState.WORKING)
    })

    it('seeds an agent the close does not warn about', async () => {
      // The seed runs before the busy test, so an idle agent still repairs. A
      // WORKING left over from a link that dropped with no offline sweep is
      // exactly the level no later transition corrects, because the Worker has
      // nothing left to announce.
      const { probe, seeded } = makeProbe()
      agentIs('a1', AgentActivityState.IDLE)

      expect(await probe.probe(agentTab('a1'))).toBeNull()
      expect(seeded).toHaveBeenCalledWith('a1', AgentActivityState.IDLE)
    })

    it('seeds every agent in the batch, on every worker', async () => {
      // The seed sits before the busy test, so a BUSY agent takes one too --
      // the `continue` below it must never skip the repair.
      mockInspectAgentActivity.mockImplementation((workerId: string) => Promise.resolve({
        agents: workerId === 'w-1'
          ? [
              { tabId: 'a1', activityState: AgentActivityState.WORKING, publishedActivityState: AgentActivityState.WORKING },
            ]
          : [
              { tabId: 'a2', activityState: AgentActivityState.IDLE, publishedActivityState: AgentActivityState.IDLE },
            ],
        verdicts: [],
      }))
      const { probe, seeded } = makeProbe()

      await probe.probeMany([
        agentTab('a1'),
        agentTab('a2', { workerId: 'w-2' }),
      ])

      expect(seeded).toHaveBeenCalledTimes(2)
      expect(seeded, 'a busy agent seeds too').toHaveBeenCalledWith('a1', AgentActivityState.WORKING)
      expect(seeded).toHaveBeenCalledWith('a2', AgentActivityState.IDLE)
    })

    it('seeds nothing when the worker cannot answer', async () => {
      mockInspectAgentActivity.mockRejectedValue(new Error('worker unreachable'))
      const { probe, seeded } = makeProbe()

      expect(await probe.probe(agentTab('a1'))).toBeNull()
      expect(seeded, 'a reply that never arrived states no level').not.toHaveBeenCalled()
    })

    it('reports an idle agent as not busy', async () => {
      const { probe } = makeProbe()
      agentIs('a1', AgentActivityState.IDLE)

      expect(await probe.probe(agentTab('a1'))).toBeNull()
    })

    it('reports a working agent with no background tasks', async () => {
      const { probe } = makeProbe()
      agentIs('a1', AgentActivityState.WORKING)

      expect(await probe.probe(agentTab('a1'))).toEqual({
        kind: 'agent-work',
        activeBackgroundTasks: [],
        activeChildAgents: [],
      })
    })

    it('warns about an agent waiting on a permission prompt', async () => {
      // The state the indicator deliberately does NOT spin for. Its turn is
      // still in flight, so this close kills it along with every background task
      // under it -- which is why the guard reads activityInterruptsWork.
      const { probe } = makeProbe([
        task(),
      ])
      agentIs('a1', AgentActivityState.WAITING_FOR_USER)

      expect(await probe.probe(agentTab('a1'))).toEqual({
        kind: 'agent-work',
        activeBackgroundTasks: ['Research the API'],
        activeChildAgents: [],
      })
    })

    it('never reports a subagent tab, even a busy one', async () => {
      const { probe, seeded } = makeProbe([
        task(),
      ])
      agentIs('child-1', AgentActivityState.WORKING)

      // A child tab closes in the UI only: the worker treats CloseTab of a
      // child agent as tab-close-only, the transcript survives and the tab can be
      // revived. Nothing stops, so there is nothing to warn about.
      expect(await probe.probe(agentTab('child-1', { parentAgentId: 'a1' }))).toBeNull()
      expect(mockInspectAgentActivity, 'and it is not even asked about').not.toHaveBeenCalled()
      expect(seeded, 'so nothing seeds for it').not.toHaveBeenCalled()
    })
  })

  describe('terminal tabs', () => {
    it('reports the running processes', async () => {
      mockInspect.mockResolvedValue({
        terminals: [
          {
            terminalId: 't1',
            processes: [
              { pid: 51234, name: 'node' },
            ],
            totalCount: 1,
          },
        ],
      })
      const { probe } = makeProbe()

      const reason = await probe.probe(terminalTab('t1'))

      expect(reason).toEqual({
        kind: 'terminal-processes',
        processes: [
          { pid: 51234, name: 'node' },
        ],
        totalCount: 1,
      })
      expect(mockInspect).toHaveBeenCalledWith('w-1', {
        terminalIds: ['t1'],
      })
    })

    it('reports an idle terminal as not busy', async () => {
      const { probe } = makeProbe()

      expect(await probe.probe(terminalTab('t1'))).toBeNull()
    })

    it('treats an empty process list as idle', async () => {
      // The worker omits an idle terminal, but a zero-length list means the same
      // thing and must not raise a prompt about nothing.
      mockInspect.mockResolvedValue({
        terminals: [
          { terminalId: 't1', processes: [], totalCount: 0 },
        ],
      })
      const { probe } = makeProbe()

      expect(await probe.probe(terminalTab('t1'))).toBeNull()
    })

    it('fails open when the worker cannot answer', async () => {
      mockInspect.mockRejectedValue(new Error('worker unreachable'))
      const { probe } = makeProbe()

      // A probe that cannot answer must never block a close. Refusing one nobody
      // can confirm strands a tab the user has no other way to shut.
      expect(await probe.probe(terminalTab('t1'))).toBeNull()
    })
  })

  describe('computer tabs', () => {
    const { AGENT, LOCAL, NOBODY, VIEWER } = ComputerController
    const { PHYSICAL, VIRTUAL } = ComputerSessionMode
    const { ACTIVE, AWAITING_HANDBACK, OFFLINE, PREFLIGHT } = ComputerSessionStatus

    const use = (loses: { recordings?: 'running' | 'saved', applications?: true }) =>
      ({ kind: 'computer-use', recordings: false, applications: false, ...loses })

    it.each([
      ['a recording', { controller: LOCAL, recording: true }, use({ recordings: 'running' })],
      ['a recording under the control of an agent', { controller: AGENT, recording: true }, use({ recordings: 'running' })],
      ['a recording under the control of the user', { controller: VIEWER, recording: true }, use({ recordings: 'running' })],
      ['no use', { controller: LOCAL }, null],
      // The applications of a physical desktop stay, and an agent can open another tab.
      ['a physical desktop under the control of an agent', { controller: AGENT }, null],
      ['a physical desktop under the control of the user', { controller: VIEWER }, null],
      ['a physical desktop in Private Entry', { controller: VIEWER, privateEntry: true }, null],
      ['a virtual desktop under the control of an agent', { mode: VIRTUAL, controller: AGENT }, use({ applications: true })],
      ['a virtual desktop under the control of the user', { mode: VIRTUAL, controller: VIEWER }, use({ applications: true })],
      // An agent loses its control after some minutes, and its applications stay.
      ['a virtual desktop that nobody controls', { mode: VIRTUAL, controller: NOBODY }, use({ applications: true })],
      ['a paused virtual desktop', { mode: VIRTUAL, status: AWAITING_HANDBACK, blockedReason: ComputerBlockedReason.LOCAL_KILL_SWITCH }, use({ applications: true })],
      ['a virtual desktop with a recording', { mode: VIRTUAL, controller: AGENT, recording: true }, use({ recordings: 'running', applications: true })],
      ['a virtual desktop without a session', { mode: VIRTUAL, status: OFFLINE }, null],
      ['a virtual desktop that never started', { mode: VIRTUAL, status: PREFLIGHT, blockedReason: ComputerBlockedReason.COMPANION_DISCONNECTED }, null],
      ['a virtual desktop that ended with LeapMux Computer Use', { mode: VIRTUAL, status: AWAITING_HANDBACK, blockedReason: ComputerBlockedReason.COMPANION_DISCONNECTED }, null],
      ['a virtual desktop that ended with Computer Use', { mode: VIRTUAL, status: AWAITING_HANDBACK, blockedReason: ComputerBlockedReason.POLICY_DISABLED }, null],
    ])('answers for %s', async (_name, state, reason) => {
      const { probe } = makeProbe()
      mockListComputerSessions.mockResolvedValue(create(ListComputerSessionsResponseSchema, {
        sessions: [{ tabId: 'another-tab', recording: true }, { tabId: 'c1', mode: PHYSICAL, status: ACTIVE, controller: LOCAL, ...state }],
      }))
      expect(await probe.probe(computerTab('c1'))).toEqual(reason)
    })

    // The recordings are on the disk, and the close deletes them also when no session runs.
    it.each([
      ['without a session', { status: OFFLINE }, use({ recordings: 'saved' })],
      ['under the control of an agent', { controller: AGENT }, use({ recordings: 'saved' })],
      ['while one more runs', { recording: true }, use({ recordings: 'running' })],
      ['beside a virtual desktop', { mode: VIRTUAL, status: ACTIVE }, use({ recordings: 'saved', applications: true })],
    ])('reports saved recordings %s', async (_name, state, reason) => {
      const { probe } = makeProbe()
      mockListComputerSessions.mockResolvedValue(create(ListComputerSessionsResponseSchema, { sessions: [{ tabId: 'c1', ...state }], recordedTabIds: ['c1'] }))
      expect(await probe.probe(computerTab('c1'))).toEqual(reason)
    })

    it('asks each Worker once, and lists the tabs that lose something beside the busy agents', async () => {
      const { probe } = makeProbe()
      agentIs('a1', AgentActivityState.WORKING)
      mockListComputerSessions.mockImplementation(async (workerId: string) => create(ListComputerSessionsResponseSchema, {
        sessions: workerId === 'w-1'
          ? [{ tabId: 'c1', recording: true }, { tabId: 'c2', controller: AGENT }]
          : [{ tabId: 'c3' }],
        recordedTabIds: workerId === 'w-1' ? [] : ['c3'],
      }))
      const { busyTabs, errors } = await probe.checkMany([computerTab('c1'), agentTab('a1'), computerTab('c2'), computerTab('c3', 'w-2')])
      expect(busyTabs.map(({ tab, reason }) => [tab.id, reason.kind])).toEqual([['c1', 'computer-use'], ['a1', 'agent-work'], ['c3', 'computer-use']])
      expect(errors).toEqual([])
      expect(mockListComputerSessions.mock.calls.map(([workerId]) => workerId)).toEqual(['w-1', 'w-2'])
    })

    // The Hub closes the tab without its Worker, and the session ends when the Worker connects again. The tab has no
    // folder, so a missing answer says nothing about a worktree, and its deletion must not wait for the Worker.
    it('fails open when the Worker cannot answer, as while it is offline, and reports no error', async () => {
      const { probe } = makeProbe()
      mockListComputerSessions.mockRejectedValue(new Error('worker is offline'))
      expect(await probe.probe(computerTab('c1'))).toBeNull()
      expect(await probe.checkMany([computerTab('c1')])).toEqual({ busyTabs: [], errors: [] })
    })
  })

  describe('probeMany', () => {
    it('asks each worker once, not once per tab', async () => {
      mockInspect.mockResolvedValue({ terminals: [] })
      const { probe } = makeProbe()

      await probe.probeMany([
        terminalTab('t1'),
        terminalTab('t2'),
        terminalTab('t3', 'w-2'),
      ])

      expect(mockInspect).toHaveBeenCalledTimes(2)
      expect(mockInspect).toHaveBeenCalledWith('w-1', {
        terminalIds: ['t1', 't2'],
      })
      expect(mockInspect).toHaveBeenCalledWith('w-2', {
        terminalIds: ['t3'],
      })
    })

    it('returns only the busy tabs, titled', async () => {
      mockInspect.mockResolvedValue({
        terminals: [
          {
            terminalId: 't1',
            processes: [
              { pid: 7, name: 'sleep' },
            ],
            totalCount: 1,
          },
        ],
      })
      const { probe } = makeProbe()
      agentIs('a1', AgentActivityState.WORKING)

      const busy = await probe.probeMany([
        agentTab('a1', { title: 'Refactor' }),
        agentTab('a2', { title: 'Idle one' }),
        terminalTab('t1'),
        terminalTab('t2'),
      ])

      expect(busy.map(b => b.tab.id)).toEqual(['a1', 't1'])
      expect(busy[0]?.title).toBe('Refactor')
      expect(busy[0]?.reason.kind).toBe('agent-work')
      expect(busy[1]?.reason.kind).toBe('terminal-processes')
    })

    it('makes no request for a kind the set does not hold', async () => {
      const { probe } = makeProbe()

      await probe.probeMany([
        agentTab('a1'),
      ])

      expect(mockInspect, 'no terminals, so no terminal request').not.toHaveBeenCalled()
      expect(mockInspectAgentActivity).toHaveBeenCalledWith('w-1', {
        tabIds: ['a1'],
      })
    })

    it('still reports the agents when a terminal worker fails', async () => {
      mockInspect.mockRejectedValue(new Error('down'))
      const { probe } = makeProbe()
      agentIs('a1', AgentActivityState.WORKING)

      const busy = await probe.probeMany([
        agentTab('a1'),
        terminalTab('t1'),
      ])

      // One unreachable worker must not blind the guard to the tabs it CAN
      // answer for.
      expect(busy.map(b => b.tab.id)).toEqual(['a1'])
    })

    it('ignores a tab kind that runs nothing', async () => {
      const { probe } = makeProbe()

      const busy = await probe.probeMany([
        {
          type: TabType.FILE,
          id: 'f1',
          workspaceId: 'ws-1',
          workerId: 'w-1',
        } as Tab,
      ])

      expect(busy).toEqual([])
      expect(mockInspect).not.toHaveBeenCalled()
    })
  })
  it('reports working child activity without claiming a root turn or another task', async () => {
    const marker = task({
      role: BackgroundTaskRole.CHILD_ACTIVITY,
      rowKey: 'activity',
      childAgentId: 'child',
      title: 'Child session',
    })
    const { probe } = makeProbe([marker])
    agentIs('a1', AgentActivityState.WORKING)
    expect(await probe.probe(agentTab('a1'))).toEqual({
      kind: 'agent-work',
      activeBackgroundTasks: [],
      activeChildAgents: ['Child session'],
    })
  })

  it('classifies CHILD_TASK as a background task rather than a child agent', async () => {
    const childTask = task({
      role: BackgroundTaskRole.CHILD_TASK,
      rowKey: 'child-task',
      childAgentId: 'child-2',
      title: 'Run security audit',
    })
    const childActivity = task({
      role: BackgroundTaskRole.CHILD_ACTIVITY,
      rowKey: 'child-activity',
      childAgentId: 'child-3',
      title: 'Inspect logs',
    })
    const { probe } = makeProbe([childTask, childActivity])
    agentIs('a1', AgentActivityState.WORKING)
    expect(await probe.probe(agentTab('a1'))).toEqual({
      kind: 'agent-work',
      activeBackgroundTasks: ['Run security audit'],
      activeChildAgents: ['Inspect logs'],
    })
  })
})
