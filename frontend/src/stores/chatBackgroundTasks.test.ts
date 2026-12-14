import type { BackgroundTaskItem as ProtoBackgroundTaskItem } from '~/generated/proto/leapmux/v1/agent_pb'
import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import { describe, expect, it } from 'vitest'
import { AgentActivityState, AgentStatus, BackgroundTaskKind, BackgroundTaskRole, BackgroundTaskStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  backgroundTaskEndLabel,
  backgroundTaskEndTooltip,
  backgroundTaskStatusLabel,
  childTabBackgroundTasks,
  chipTasksFor,
  countActiveBackgroundTasks,
  createTabTaskScope,
  filterBackgroundTasksByKind,
  groupBackgroundTasks,
  isActiveBackgroundTaskStatus,
  isOpenBackgroundTaskStatus,
  opensSubagentTranscript,
  protoBackgroundTaskToStore,
  shouldShowBackgroundTasksSection,
  sortBackgroundTasks,
} from '~/stores/chatBackgroundTasks'

function proto(over: { id: string, kind?: BackgroundTaskKind, status: BackgroundTaskStatus, title?: string, activeForm?: string }): ProtoBackgroundTaskItem {
  return {
    role: BackgroundTaskRole.TASK_OUTCOME,
    id: over.id,
    kind: over.kind ?? BackgroundTaskKind.SUBAGENT,
    status: over.status,
    title: over.title ?? '',
    activeForm: over.activeForm ?? '',
    childAgentId: '',
    parentAgentId: '',
    groupKey: '',
    groupLabel: '',
    description: '',
    createdAt: '',
    updatedAt: '',
    endedAt: '',
  } as ProtoBackgroundTaskItem
}

function item(over: Partial<BackgroundTaskItem> & { rowKey: string }): BackgroundTaskItem {
  return {
    role: over.role ?? BackgroundTaskRole.TASK_OUTCOME,
    kind: over.kind ?? 'subagent',
    title: over.title ?? 'T',
    activity: over.activity ?? '',
    status: over.status ?? 'running',
    ...over,
  }
}

describe('protoBackgroundTaskToStore', () => {
  it('keeps unknown-outcome finality without active work or a known result', () => {
    const finished = protoBackgroundTaskToStore(proto({ id: 'finished', status: BackgroundTaskStatus.ENDED_WITH_UNKNOWN_OUTCOME }))
    expect(finished.status).toBe('ended_with_unknown_outcome')
    expect(isActiveBackgroundTaskStatus(finished.status)).toBe(false)
    expect(isOpenBackgroundTaskStatus(finished.status)).toBe(false)
    expect(backgroundTaskEndLabel(finished.status)).toBe('Ended with unknown outcome')
    expect(backgroundTaskEndTooltip(finished.status)).toBe('The provider reports an end without a known outcome')
  })
  it('maps enum statuses to the union', () => {
    expect(protoBackgroundTaskToStore(proto({
      id: 'r1',
      status: BackgroundTaskStatus.RUNNING,
      title: 't',
      activeForm: 'a',
    })))
      .toMatchObject({
        rowKey: 'r1',
        kind: 'subagent',
        status: 'running',
        activity: 'a',
      })
  })

  it('maps a paused wire status to an idle open row', () => {
    const got = protoBackgroundTaskToStore(proto({ id: 'paused', status: BackgroundTaskStatus.PAUSED, activeForm: 'paused' }))
    expect(got.status).toBe('paused')
    expect(got.activity).toBe('paused')
    expect(isActiveBackgroundTaskStatus(got.status)).toBe(false)
    expect(isOpenBackgroundTaskStatus(got.status)).toBe(true)
  })

  it('maps shell kind', () => {
    const got = protoBackgroundTaskToStore(proto({ id: 'r1', kind: BackgroundTaskKind.SHELL, status: BackgroundTaskStatus.SUCCEEDED }))
    expect(got.kind).toBe('shell')
    expect(got.status).toBe('succeeded')
  })

  it('maps workflow kind', () => {
    const got = protoBackgroundTaskToStore(proto({ id: 'r1', kind: BackgroundTaskKind.WORKFLOW, status: BackgroundTaskStatus.RUNNING }))
    expect(got.kind).toBe('workflow')
  })

  it('preserves an unknown kind without subagent behavior', () => {
    const got = protoBackgroundTaskToStore(proto({
      id: 'r1',
      kind: 99 as BackgroundTaskKind,
      status: BackgroundTaskStatus.RUNNING,
    }))
    expect(got.kind).toBe('unknown')
    expect(got.rawKind).toBe(99)
    expect(opensSubagentTranscript({ ...got, childAgentId: 'child-1' })).toBe(false)
  })

  it('collapses empty optionals to undefined', () => {
    const got = protoBackgroundTaskToStore(proto({ id: 'r1', status: BackgroundTaskStatus.PENDING, title: 't' }))
    expect(got.childAgentId).toBeUndefined()
    expect(got.groupKey).toBeUndefined()
  })
})

describe('countActiveBackgroundTasks', () => {
  it('counts pending + running only', () => {
    const items = [
      item({ rowKey: '1', status: 'running' }),
      item({ rowKey: '2', status: 'pending' }),
      item({ rowKey: '3', status: 'succeeded' }),
      item({ rowKey: '4', status: 'failed' }),
      item({ rowKey: '5', status: 'paused' }),
    ]
    expect(countActiveBackgroundTasks(items)).toBe(2)
  })
})

describe('sortBackgroundTasks', () => {
  it('sorts running, pending, paused, and then finished', () => {
    const items = [
      item({ rowKey: 'completed', status: 'succeeded' }),
      item({ rowKey: 'pending', status: 'pending' }),
      item({ rowKey: 'paused', status: 'paused' }),
      item({ rowKey: 'running', status: 'running' }),
    ]
    const sorted = sortBackgroundTasks(items)
    expect(sorted.map(i => i.rowKey)).toEqual([
      'running',
      'pending',
      'paused',
      'completed',
    ])
  })
})

describe('groupBackgroundTasks', () => {
  it('ungrouped first, then groups in first-seen order', () => {
    const items = [
      item({ rowKey: 'g1a', groupKey: 'g1', groupLabel: 'One' }),
      item({ rowKey: 'free' }),
      item({ rowKey: 'g1b', groupKey: 'g1', groupLabel: 'One' }),
      item({ rowKey: 'g2a', groupKey: 'g2', groupLabel: 'Two' }),
    ]
    const grouped = groupBackgroundTasks(items)
    expect(grouped.ungrouped.map(i => i.rowKey)).toEqual(['free'])
    expect(grouped.groups.map(g => g.key)).toEqual(['g1', 'g2'])
    expect(grouped.groups[0]?.items.map(i => i.rowKey)).toEqual(['g1a', 'g1b'])
  })

  it('takes the label of a later row when the first row has none', () => {
    const grouped = groupBackgroundTasks([
      item({ rowKey: 'agent', groupKey: 'g1' }),
      item({
        rowKey: 'run',
        kind: 'workflow',
        groupKey: 'g1',
        groupLabel: 'One',
      }),
    ])
    expect(grouped.groups[0]?.label).toBe('One')
  })

  it('treats a label of only spaces as no label', () => {
    const grouped = groupBackgroundTasks([
      item({ rowKey: 'agent', groupKey: 'g1', groupLabel: '  ' }),
      item({ rowKey: 'other', groupKey: 'g1', groupLabel: 'Other' }),
    ])
    expect(grouped.groups[0]?.label).toBe('Other')
  })

  it('heads an unlabeled workflow group as Workflow', () => {
    const grouped = groupBackgroundTasks([
      item({ rowKey: 'agent', groupKey: 'session/invocation-group/0123abcd' }),
      item({ rowKey: 'run', kind: 'workflow', groupKey: 'session/invocation-group/0123abcd' }),
    ])
    expect(grouped.groups[0]?.label).toBe('Workflow')
  })

  it('keeps the key for an unlabeled group with no workflow row', () => {
    const grouped = groupBackgroundTasks([
      item({ rowKey: 'agent', groupKey: 'team-1' }),
    ])
    expect(grouped.groups[0]?.label).toBe('team-1')
  })
})

describe('backgroundTaskEndLabel', () => {
  it('labels each finished status', () => {
    expect(backgroundTaskEndLabel('succeeded')).toBe('Succeeded')
    expect(backgroundTaskEndLabel('failed')).toBe('Failed')
    expect(backgroundTaskEndLabel('stopped')).toBe('Stopped')
    expect(backgroundTaskEndLabel('interrupted')).toBe('Interrupted')
    expect(backgroundTaskEndLabel('running')).toBe('')
  })
})

describe('backgroundTaskEndTooltip', () => {
  it('explains that interrupted means a worker restart', () => {
    expect(backgroundTaskEndTooltip('interrupted')).toBe('stopped by a worker restart')
  })

  it('returns undefined for statuses whose label is self-explanatory', () => {
    expect(backgroundTaskEndTooltip('succeeded')).toBeUndefined()
    expect(backgroundTaskEndTooltip('failed')).toBeUndefined()
    expect(backgroundTaskEndTooltip('stopped')).toBeUndefined()
    expect(backgroundTaskEndTooltip('running')).toBeUndefined()
  })
})

describe('isActiveBackgroundTaskStatus', () => {
  it('active = pending|running', () => {
    expect(isActiveBackgroundTaskStatus('pending')).toBe(true)
    expect(isActiveBackgroundTaskStatus('running')).toBe(true)
    expect(isActiveBackgroundTaskStatus('paused')).toBe(false)
  })

  it('keeps a paused row open', () => {
    expect(isOpenBackgroundTaskStatus('paused')).toBe(true)
    expect(isOpenBackgroundTaskStatus('succeeded')).toBe(false)
  })

  it('every finished status is inactive', () => {
    for (const status of [
      'succeeded',
      'failed',
      'stopped',
      'interrupted',
    ] as const)
      expect(isActiveBackgroundTaskStatus(status)).toBe(false)
  })
})

describe('chipTasksFor', () => {
  const row = (over: Partial<BackgroundTaskItem> & { rowKey: string }): BackgroundTaskItem => ({
    role: over.role ?? BackgroundTaskRole.TASK_OUTCOME,
    kind: 'subagent',
    title: 't',
    activity: '',
    status: 'running',
    ...over,
  })

  // The registry is keyed by ROOT owner, so a child tab handed the whole thing
  // showed its PARENT's count -- siblings, and its own row, included.
  it('gives a child only the rows it spawned, never its own', () => {
    const tasks = [
      row({ rowKey: 'self', childAgentId: 'child-1', parentAgentId: 'root-1' }),
      row({ rowKey: 'sibling', childAgentId: 'child-2', parentAgentId: 'root-1' }),
      row({ rowKey: 'mine', parentAgentId: 'child-1' }),
      row({ rowKey: 'grandchild', parentAgentId: 'child-2' }),
    ]
    expect(chipTasksFor('child-1', tasks, true).map(t => t.rowKey)).toEqual(['mine'])
  })

  it('is empty for a child that spawned nothing', () => {
    const tasks = [
      row({ rowKey: 'self', childAgentId: 'child-1', parentAgentId: 'root-1' }),
    ]
    expect(chipTasksFor('child-1', tasks, true)).toEqual([])
  })

  // A root owns the registry, so its chip keeps rolling up every descendant --
  // the behaviour it has always had.
  it('gives a root the whole registry, descendants included', () => {
    const tasks = [
      row({ rowKey: 'direct', parentAgentId: 'root-1' }),
      row({ rowKey: 'grandchild', parentAgentId: 'child-1' }),
    ]
    expect(chipTasksFor('root-1', tasks, false).map(t => t.rowKey)).toEqual(['direct', 'grandchild'])
  })
})

describe('backgroundTaskStatusLabel', () => {
  it('names the in-progress states, which share one dot color', () => {
    expect(backgroundTaskStatusLabel('pending')).toBe('Pending')
    expect(backgroundTaskStatusLabel('running')).toBe('Running')
  })

  it('labels a paused child separately from working and final children', () => {
    expect(backgroundTaskStatusLabel('paused')).toBe('Paused')
    expect(backgroundTaskEndLabel('paused')).toBe('')
  })

  it('reuses the final end labels', () => {
    expect(backgroundTaskStatusLabel('succeeded')).toBe('Succeeded')
    expect(backgroundTaskStatusLabel('failed')).toBe('Failed')
    expect(backgroundTaskStatusLabel('stopped')).toBe('Stopped')
    expect(backgroundTaskStatusLabel('interrupted')).toBe('Interrupted')
  })
})

/**
 * The kind filter behind the list's All / Subagents / Shell tabs. A registry
 * that mixes subagents with background shells reads as one undifferentiated
 * list, and the two are looked for separately.
 */
describe('filterBackgroundTasksByKind', () => {
  const mixed = [
    item({ rowKey: 'a', kind: 'subagent' }),
    item({ rowKey: 's', kind: 'shell' }),
    item({ rowKey: 'b', kind: 'subagent' }),
  ]

  it('returns every row for `all`', () => {
    expect(filterBackgroundTasksByKind(mixed, 'all').map(t => t.rowKey)).toEqual(['a', 's', 'b'])
  })

  it('returns only the rows of the named kind', () => {
    expect(filterBackgroundTasksByKind(mixed, 'subagent').map(t => t.rowKey)).toEqual(['a', 'b'])
    expect(filterBackgroundTasksByKind(mixed, 'shell').map(t => t.rowKey)).toEqual(['s'])
  })

  it('keeps the input order within a kind', () => {
    const many = [
      item({ rowKey: 's1', kind: 'shell' }),
      item({ rowKey: 'a1', kind: 'subagent' }),
      item({ rowKey: 's2', kind: 'shell' }),
    ]
    expect(filterBackgroundTasksByKind(many, 'shell').map(t => t.rowKey)).toEqual(['s1', 's2'])
  })

  // `all` hands the same array back, so the identity an upstream memo
  // established survives -- the list's sort-and-group memo keys off it.
  it('returns the input array itself for `all`', () => {
    expect(filterBackgroundTasksByKind(mixed, 'all')).toBe(mixed)
  })

  it('returns an empty array when no row has that kind', () => {
    expect(filterBackgroundTasksByKind([
      item({ rowKey: 'a', kind: 'subagent' }),
    ], 'shell')).toEqual([])
    expect(filterBackgroundTasksByKind([], 'all')).toEqual([])
  })
})

/**
 * Whether the Background tasks section belongs on screen.
 *
 * The failure case is the one worth pinning: the section is hidden when the
 * registry is empty, so a worker that cannot answer used to render exactly like
 * an agent that had run nothing -- and the section left the screen with only a
 * warn in the worker log to explain it.
 */
describe('shouldShowBackgroundTasksSection', () => {
  it('shows the section for any row, finished ones included', () => {
    expect(shouldShowBackgroundTasksSection([
      item({ rowKey: 'a', status: 'running' }),
    ], false)).toBe(true)
    expect(shouldShowBackgroundTasksSection([
      item({ rowKey: 'a', status: 'succeeded' }),
    ], false)).toBe(true)
  })

  it('hides the section for an empty registry that loaded fine', () => {
    expect(shouldShowBackgroundTasksSection([], false)).toBe(false)
  })

  it('shows the section when the load failed, so the failure can say so', () => {
    expect(shouldShowBackgroundTasksSection([], true)).toBe(true)
  })

  // A failure with rows still shows: the rows are what the user came for, and
  // the flag only decides visibility, never what replaces the content.
  it('shows the section when the load failed and rows survive', () => {
    expect(shouldShowBackgroundTasksSection([
      item({ rowKey: 'a' }),
    ], true)).toBe(true)
  })
})

// One predicate for "is this row a link", read by the Background tasks list and
// by the SendMessage card. Each site covers only half of it today, so the cases
// live here.
describe('opensSubagentTranscript', () => {
  it('opens a workflow member with an actual child transcript', () => {
    expect(opensSubagentTranscript(item({ rowKey: 'member', kind: 'workflow', childAgentId: 'child' }))).toBe(true)
    expect(opensSubagentTranscript(item({ rowKey: 'opaque', kind: 'workflow' }))).toBe(false)
  })
  it('reports a subagent row that owns a transcript', () => {
    expect(opensSubagentTranscript(item({ rowKey: 'r1', kind: 'subagent', childAgentId: 'c1' }))).toBe(true)
  })

  it('reports a subagent whose provider never linked one', () => {
    expect(opensSubagentTranscript(item({ rowKey: 'r1', kind: 'subagent' }))).toBe(false)
  })

  // The falsy-empty-string case, which is why the predicate tests truthiness
  // rather than `!== undefined`.
  it('reports a blank child id as no transcript', () => {
    expect(opensSubagentTranscript(item({ rowKey: 'r1', kind: 'subagent', childAgentId: '' }))).toBe(false)
  })

  it('reports a shell row as no transcript, whatever it carries', () => {
    expect(opensSubagentTranscript(item({ rowKey: 'r1', kind: 'shell', childAgentId: 'c1' }))).toBe(false)
  })
})

describe('createTabTaskScope', () => {
  const row = (over: Partial<BackgroundTaskItem> & { rowKey: string }): BackgroundTaskItem => ({
    role: over.role ?? BackgroundTaskRole.TASK_OUTCOME,
    kind: 'subagent',
    title: 't',
    activity: '',
    status: 'running',
    ...over,
  })

  // A registry keyed by ROOT owner, and two tabs reading it: `root-1` owns it,
  // `child-1` is a subagent transcript under it.
  //
  // `type` is not decoration: `isSubagentTab` -- which decides the child
  // scoping below -- tests it at runtime, so a fixture that omits it reads
  // `child-1` as a root. The helper tests `type` because `tabBusyProbe` hands
  // it an unnarrowed tab; the dep here is typed `AgentTab | undefined`, and the
  // real `getAgentTab` answers with an AGENT tab or with nothing.
  const tabs: Record<string, { type: TabType, id: string, parentAgentId?: string, rootAgentId?: string }> = {
    'root-1': { type: TabType.AGENT, id: 'root-1' },
    'child-1': {
      type: TabType.AGENT,
      id: 'child-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
    },
  }
  const scope = (rows: BackgroundTaskItem[]) => createTabTaskScope({
    getAgentTab: id => tabs[id] as never,
    tasksForRoot: rootId => (rootId === 'root-1'
      ? rows
      : []),
  })

  it('resolves a child tab to its registry owner', () => {
    const s = scope([])
    expect(s.rootFor('child-1')).toBe('root-1')
    expect(s.rootFor('root-1')).toBe('root-1')
  })

  it('reads a root agent nothing knows about as its own owner', () => {
    // An optimistic tab, or one hydration has not reached yet. It owns no
    // registry, so resolving it to anything else would read a stranger's rows.
    expect(scope([]).rootFor('never-seen')).toBe('never-seen')
  })

  it('hands a child tab its OWNER\'s registry, not an empty one', () => {
    const rows = [
      row({ rowKey: 'mine', parentAgentId: 'child-1' }),
    ]
    // The whole reason the resolution exists: the dependency's `tasksForRoot('child-1')` answers
    // nothing, because only a root keys a registry.
    expect(scope(rows).rootTasksFor('child-1').map(t => t.rowKey)).toEqual(['mine'])
  })

  it('scopes a tab to the rows IT spawned, and a root to all of them', () => {
    const rows = [
      row({ rowKey: 'self', childAgentId: 'child-1', parentAgentId: 'root-1' }),
      row({ rowKey: 'mine', parentAgentId: 'child-1' }),
    ]
    const s = scope(rows)
    // One definition, shared by the chip on the tab and the close guard that
    // lists what a close would interrupt. The two must not disagree about
    // whose work a tab is running.
    expect(s.tasksForTab('child-1').map(t => t.rowKey)).toEqual(['mine'])
    expect(s.tasksForTab('root-1').map(t => t.rowKey)).toEqual(['self', 'mine'])
  })
})

describe('background task canonical outcome names', () => {
  it.each([
    { wire: BackgroundTaskStatus.SUCCEEDED, token: 'succeeded', label: 'Succeeded' },
    { wire: BackgroundTaskStatus.ENDED_WITH_UNKNOWN_OUTCOME, token: 'ended_with_unknown_outcome', label: 'Ended with unknown outcome' },
  ])('maps wire status $wire to $token without active work', ({ wire, token, label }) => {
    const task = protoBackgroundTaskToStore(proto({ id: 'native-outcome', status: wire }))
    expect(isActiveBackgroundTaskStatus(task.status)).toBe(false)
    expect(isOpenBackgroundTaskStatus(task.status)).toBe(false)
    expect(task.status).toBe(token)
    expect(backgroundTaskEndLabel(task.status)).toBe(label)
    expect(backgroundTaskStatusLabel(task.status)).toBe(label)
  })

  it('explains an ended row without asserting success or failure', () => {
    const task = protoBackgroundTaskToStore(proto({ id: 'unknown-result', status: BackgroundTaskStatus.ENDED_WITH_UNKNOWN_OUTCOME }))
    expect(backgroundTaskEndTooltip(task.status)).toBe('The provider reports an end without a known outcome')
  })
})

describe('background task roles', () => {
  it('preserves activity-only markers without counting another task', () => {
    const marker = protoBackgroundTaskToStore({
      ...proto({ id: 'marker', status: BackgroundTaskStatus.RUNNING }),
      role: BackgroundTaskRole.CHILD_ACTIVITY,
      childAgentId: 'child',
    })
    const outcome = protoBackgroundTaskToStore({
      ...proto({ id: 'outcome', status: BackgroundTaskStatus.RUNNING }),
      role: BackgroundTaskRole.TASK_OUTCOME,
      childAgentId: 'child',
    })
    const combined = protoBackgroundTaskToStore({
      ...proto({ id: 'combined', status: BackgroundTaskStatus.RUNNING }),
      role: BackgroundTaskRole.CHILD_TASK,
      childAgentId: 'another-child',
    })
    expect(marker).toMatchObject({ role: BackgroundTaskRole.CHILD_ACTIVITY })
    expect(countActiveBackgroundTasks([marker])).toBe(0)
    expect(countActiveBackgroundTasks([marker, outcome, combined])).toBe(2)
    expect(shouldShowBackgroundTasksSection([marker], false)).toBe(true)
    expect(opensSubagentTranscript(marker)).toBe(true)
  })
  it('keeps an individual task outcome linked to its child transcript', () => {
    const outcome = protoBackgroundTaskToStore({
      ...proto({ id: 'member', kind: BackgroundTaskKind.SUBAGENT, status: BackgroundTaskStatus.SUCCEEDED }),
      role: BackgroundTaskRole.TASK_OUTCOME,
      childAgentId: 'child',
    })
    expect(opensSubagentTranscript(outcome)).toBe(true)
    const unlinked = { ...outcome }
    delete unlinked.childAgentId
    expect(opensSubagentTranscript(unlinked)).toBe(false)
    expect(opensSubagentTranscript({ ...outcome, kind: 'shell' })).toBe(false)
  })
})

describe('countActiveBackgroundTasks role counter', () => {
  it('does not count an activity marker as another task', () => {
    const marker = Object.assign(item({ rowKey: 'marker', status: 'running', childAgentId: 'child' }), { role: BackgroundTaskRole.CHILD_ACTIVITY })
    const outcome = Object.assign(item({ rowKey: 'task', status: 'running', childAgentId: 'child' }), { role: BackgroundTaskRole.TASK_OUTCOME })
    expect(countActiveBackgroundTasks([marker])).toBe(0)
    expect(countActiveBackgroundTasks([marker, outcome])).toBe(1)
  })
})

describe('protoBackgroundTaskToStore role validation', () => {
  it.each([0, -1, 99, 2147483647])('keeps unsupported role %s out of task counters', (role) => {
    const record = protoBackgroundTaskToStore({
      ...proto({ id: 'unsupported', status: BackgroundTaskStatus.RUNNING }),
      role,
    })
    expect(record.role).toBe(BackgroundTaskRole.UNSPECIFIED)
    if (role !== BackgroundTaskRole.UNSPECIFIED)
      expect(record.rawRole).toBe(role)
    expect(countActiveBackgroundTasks([record])).toBe(0)
  })
})

describe('childTabBackgroundTasks', () => {
  it('lists only direct ordinary agent children of the selected tab with their own activity', () => {
    const agent = { workspaceId: 'workspace', type: TabType.AGENT } as const
    const tasks = childTabBackgroundTasks('terminal-parent', [
      {
        ...agent,
        id: 'working',
        parentTabId: 'terminal-parent',
        workerId: 'worker-2',
        gitToplevel: '/other/repo',
      },
      {
        ...agent,
        id: 'starting',
        parentTabId: 'terminal-parent',
        agentStatus: AgentStatus.STARTING,
      },
      { ...agent, id: 'waiting', parentTabId: 'terminal-parent' },
      {
        ...agent,
        id: 'failed',
        parentTabId: 'terminal-parent',
        agentStatus: AgentStatus.STARTUP_FAILED,
      },
      { ...agent, id: 'grandchild', parentTabId: 'working' },
      { ...agent, id: 'native', nativeRootAgentId: 'working' },
      { ...agent, id: 'top-level', parentTabId: '' },
      {
        type: TabType.TERMINAL,
        id: 'terminal-child',
        parentTabId: 'terminal-parent',
        workspaceId: 'workspace',
      },
    ], (id) => {
      if (id === 'working')
        return AgentActivityState.WORKING
      if (id === 'waiting')
        return AgentActivityState.WAITING_FOR_USER
      return AgentActivityState.IDLE
    })

    expect(tasks.map(task => [task.childTabId, task.childState])).toEqual([
      ['working', 'Working'],
      ['starting', 'Starting'],
      ['waiting', 'Waiting for input'],
      ['failed', 'Failed'],
    ])
    expect(tasks.every(task => !Object.hasOwn(task, 'childAgentId'))).toBe(true)
    expect(countActiveBackgroundTasks(tasks)).toBe(0)
    expect(filterBackgroundTasksByKind(tasks, 'subagent')).toEqual(tasks)
  })

  it('uses cachedTitle when an unhydrated child agent tab has no live title', () => {
    const tasks = childTabBackgroundTasks('parent-1', [
      {
        type: TabType.AGENT,
        id: 'child-cached',
        parentTabId: 'parent-1',
        workspaceId: 'workspace',
        cachedTitle: 'Cached Subagent',
      },
      {
        type: TabType.AGENT,
        id: 'child-live',
        parentTabId: 'parent-1',
        workspaceId: 'workspace',
        title: 'Live Subagent',
        cachedTitle: 'Stale Cached Subagent',
      },
      {
        type: TabType.AGENT,
        id: 'child-untitled',
        parentTabId: 'parent-1',
        workspaceId: 'workspace',
      },
    ], () => AgentActivityState.IDLE)

    expect(tasks.map(t => t.title)).toEqual(['Cached Subagent', 'Live Subagent', 'Agent'])
  })
})
