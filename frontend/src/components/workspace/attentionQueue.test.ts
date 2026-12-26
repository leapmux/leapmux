import type { AttentionItem } from './attentionQueue'
import type { MemoryQuestion } from '~/components/memory/memoryQuestions'
import type { ControlRequest } from '~/stores/control.store'
import type { AgentTab, TerminalTab } from '~/stores/tab.types'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { beforeEach, describe, expect, it } from 'vitest'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabKey } from '~/stores/tab.helpers'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { buildAttentionQueue, permissionSubject } from './attentionQueue'

const repoGitStore = createRepoGitStore()

beforeEach(() => {
  repoGitStore.clearAll()
})

function makeWorkspace(id: string, title: string) {
  return titledWorkspace(id, title)
}

function makeAgent(overrides: Partial<AgentTab> & { id: string }): AgentTab {
  return {
    type: TabType.AGENT,
    title: overrides.id,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: '0',
    workerId: 'w1',
    ...overrides,
  }
}

function makeTerminal(overrides: Partial<TerminalTab> & { id: string }): TerminalTab {
  return {
    type: TabType.TERMINAL,
    title: overrides.id,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: '0',
    workerId: 'w1',
    ...overrides,
  }
}

function makeControlRequest(overrides: Partial<ControlRequest> & { requestId: string, agentId: string }): ControlRequest {
  return {
    prompt: {
      kind: 'permission',
      permission: {
        title: 'Bash',
        options: [],
      },
    },
    editorRole: 'none',
    payload: {},
    ...overrides,
  }
}

const tabsOf = (items: AttentionItem[]) => items.filter(item => item.kind === 'tab')

describe('buildAttentionQueue', () => {
  it('orders Tier 1 FIFO, then Tier 2 newest-first, then Tier 3 newest-first from synced Worker attention', () => {
    const ws = makeWorkspace('ws-1', 'Backend')
    const aLater = makeAgent({ id: 'a-later', title: 'Later Blocker' })
    const aEarlier = makeAgent({ id: 'a-earlier', title: 'Earlier Blocker' })
    const aErrOld = makeAgent({
      id: 'a-err-old',
      title: 'Old Error',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.ERROR,
      attentionOccurredAtMs: 100n,
    })
    const tExitNew = makeTerminal({
      id: 't-exit-new',
      title: 'New Exit',
      attentionSeq: 2n,
      ackSeq: 1n,
      attentionKind: TabAttentionKind.EXIT,
      attentionExitCode: 1,
      attentionOccurredAtMs: 200n,
    })
    const aDoneOld = makeAgent({
      id: 'a-done-old',
      title: 'Old Done',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 300n,
    })
    const aDoneNew = makeAgent({
      id: 'a-done-new',
      title: 'New Done',
      attentionSeq: 3n,
      ackSeq: 2n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 400n,
    })

    const requests: Record<string, ControlRequest[]> = {
      'a-later': [
        makeControlRequest({ requestId: 'r2', agentId: 'a-later', receivedAt: 50 }),
      ],
      'a-earlier': [
        makeControlRequest({
          requestId: 'r1',
          agentId: 'a-earlier',
          receivedAt: 10,
          prompt: { kind: 'question', questions: [] },
          nonBlocking: true,
        }),
      ],
    }

    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [
        aLater,
        aEarlier,
        aErrOld,
        tExitNew,
        aDoneOld,
        aDoneNew,
      ],
      getControlRequests: id => requests[id] ?? [],
      repoGitStore,
    })

    expect(tabsOf(items).map(i => [
      i.tab.id,
      i.tier,
      i.reasonLabel,
      i.dismissable,
    ])).toEqual([
      [
        'a-earlier',
        'action',
        'Needs answer',
        false,
      ],
      [
        'a-later',
        'action',
        'Approve Bash',
        false,
      ],
      [
        't-exit-new',
        'error',
        'Exited (1)',
        true,
      ],
      ['a-err-old', 'error', 'Error', true],
      ['a-done-new', 'ready', 'Ready', true],
      ['a-done-old', 'ready', 'Ready', true],
    ])
  })

  it('lists an agent that asked for input only while its request waits', () => {
    const ws = makeWorkspace('ws-1', 'Ops')
    const tabs = [
      makeAgent({
        id: 'a-local-input',
        attentionEvent: { kind: 'input', at: 120 },
      }),
      makeAgent({
        id: 'a-worker-input',
        attentionSeq: 1n,
        attentionKind: TabAttentionKind.INPUT,
        attentionOccurredAtMs: 120n,
      }),
    ]
    const queue = (requests: ControlRequest[]) => buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => tabs,
      getControlRequests: agentId => requests.filter(request => request.agentId === agentId),
      repoGitStore,
    })

    expect(queue([])).toEqual([])
    expect(queue([
      makeControlRequest({ requestId: 'r1', agentId: 'a-worker-input' }),
    ]).map(item => [item.kind === 'tab' && item.tab.id, item.tier])).toEqual([
      ['a-worker-input', 'action'],
    ])
  })

  it('hides items where attentionSeq <= Math.max(ackSeq, localPendingAckSeq) and reveals newer attentionSeq', () => {
    const ws = makeWorkspace('ws-1', 'Sync')
    const ackedRemotely = makeAgent({
      id: 'a-acked',
      attentionSeq: 4n,
      ackSeq: 4n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 100n,
    })
    const pendingLocalAck = makeTerminal({
      id: 't-pending',
      attentionSeq: 2n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.EXIT,
      attentionExitCode: 1,
      attentionOccurredAtMs: 200n,
    })
    const newerThanPending = makeAgent({
      id: 'a-newer',
      attentionSeq: 5n,
      ackSeq: 2n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 300n,
    })

    const pendingByTab: Record<string, number> = {
      't-pending': 2,
      'a-newer': 4,
    }

    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [ackedRemotely, pendingLocalAck, newerThanPending],
      getControlRequests: () => [],
      getPendingAckSeq: tab => pendingByTab[tab.id] ?? 0,
      repoGitStore,
    })

    expect(tabsOf(items).map(i => i.tab.id)).toEqual(['a-newer'])
  })

  it('includes child and native subagent blockers/errors while excluding child completions and activity', () => {
    const ws = makeWorkspace('ws-1', 'Core')
    const root = makeAgent({ id: 'root', title: 'Planner' })
    const childBlocked = makeAgent({ id: 'child-blocked', title: 'Worker', parentTabId: 'root' })
    const subagentErr = makeAgent({
      id: 'sub-err',
      title: 'Reviewer',
      parentAgentId: 'root',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.ERROR,
      attentionOccurredAtMs: 500n,
    })
    const childDone = makeAgent({
      id: 'child-done',
      title: 'Helper',
      parentTabId: 'root',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 600n,
    })
    const childActivityTerm = makeTerminal({
      id: 't-child-bell',
      parentTabId: 'root',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.ACTIVITY,
      attentionOccurredAtMs: 650n,
    })

    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [
        root,
        childBlocked,
        subagentErr,
        childDone,
        childActivityTerm,
      ],
      getControlRequests: id => id === 'child-blocked'
        ? [
            makeControlRequest({
              requestId: 'r1',
              agentId: id,
              prompt: { kind: 'plan' },
              receivedAt: 10,
            }),
          ]
        : [],
      repoGitStore,
    })

    expect(tabsOf(items).map(i => [i.tab.id, i.reasonLabel, i.subtitle])).toEqual([
      ['child-blocked', 'Approve plan', 'Core · Planner'],
      ['sub-err', 'Error', 'Core · Planner'],
    ])
  })

  it('excludes archived workspaces from all tiers and excludes on-screen tabs for Tiers 2 and 3 only', () => {
    const live = makeWorkspace('ws-live', 'Live')
    const archived = makeWorkspace('ws-arch', 'Archived')
    const visibleBlocker = makeAgent({ id: 'a-vis-blocker', workspaceId: 'ws-live' })
    const visibleDone = makeAgent({
      id: 'a-vis-done',
      workspaceId: 'ws-live',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 100n,
    })
    const hiddenDone = makeAgent({
      id: 'a-hid-done',
      workspaceId: 'ws-live',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 100n,
    })
    const archivedBlocker = makeAgent({ id: 'a-arch-blocker', workspaceId: 'ws-arch' })
    const archivedError = makeTerminal({
      id: 't-arch-exit',
      workspaceId: 'ws-arch',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.EXIT,
      attentionExitCode: 2,
      attentionOccurredAtMs: 200n,
    })

    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [live, archived],
      isWorkspaceArchived: id => id === 'ws-arch',
      getTabsForWorkspace: id => id === 'ws-live'
        ? [visibleBlocker, visibleDone, hiddenDone]
        : [archivedBlocker, archivedError],
      getControlRequests: id => (id === 'a-vis-blocker' || id === 'a-arch-blocker')
        ? [
            makeControlRequest({ requestId: 'r1', agentId: id, receivedAt: 10 }),
          ]
        : [],
      repoGitStore,
      visibleTabKeys: new Set([
        tabKey(visibleBlocker),
        tabKey(visibleDone),
      ]),
    })

    expect(tabsOf(items).map(i => i.tab.id)).toEqual(['a-vis-blocker', 'a-hid-done'])
  })

  it('formats checkout and directory subtitles and labels startup failures', () => {
    repoGitStore.upsert(repoKey('w1', '/home/dev/app'), {
      workerId: 'w1',
      toplevel: '/home/dev/app',
      originUrl: 'https://github.com/org/app.git',
      repositoryKey: 'github.com/org/app',
      branch: 'feat/ux',
    })
    const ws = makeWorkspace('ws-1', 'Work')
    const gitAgent = makeAgent({
      id: 'a-git',
      workerId: 'w1',
      gitToplevel: '/home/dev/app',
      agentStatus: AgentStatus.STARTUP_FAILED,
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.ERROR,
      attentionOccurredAtMs: 200n,
    })
    const dirTerm = makeTerminal({
      id: 't-dir',
      workerId: 'w1',
      workingDir: '/home/dev/scripts',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.ACTIVITY,
      attentionOccurredAtMs: 100n,
    })

    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [gitAgent, dirTerm],
      getControlRequests: () => [],
      repoGitStore,
      workerInfoFn: () => ({
        name: 'dev',
        os: 'linux',
        arch: 'amd64',
        homeDir: '/home/dev',
        version: '1',
        commitHash: '',
        buildTime: '',
        updatedAt: 1,
      }),
    })

    expect(tabsOf(items).map(i => [i.tab.id, i.reasonLabel, i.subtitle])).toEqual([
      ['a-git', 'Failed to start', 'Work · app · feat/ux'],
      ['t-dir', 'New output', 'Work · ~/scripts'],
    ])

    const titled = (title: string) => buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [makeWorkspace('ws-1', title)],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [gitAgent],
      getControlRequests: () => [],
      repoGitStore,
    }).map(i => i.subtitle)
    // A title that already says the branch or the repository shows it once.
    expect(titled('feat/ux')).toEqual(['feat/ux · app'])
    expect(titled('app')).toEqual(['app · feat/ux'])
  })

  it('handles empty input, zero exit code, elicitation/dialog prompts, and pendingCount', () => {
    expect(buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [],
      getControlRequests: () => [],
      repoGitStore,
    })).toEqual([])

    const ws = makeWorkspace('ws-1', 'Ops')
    const elicitationAgent = makeAgent({ id: 'a-elic', title: 'Elicitor' })
    const dialogAgent = makeAgent({ id: 'a-dlg', title: 'Prompted' })
    const zeroExitTerm = makeTerminal({
      id: 't-zero',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.EXIT,
      attentionExitCode: 0,
      attentionOccurredAtMs: 150n,
    })

    const requests: Record<string, ControlRequest[]> = {
      'a-elic': [
        makeControlRequest({
          requestId: 'r-new',
          agentId: 'a-elic',
          receivedAt: 200,
          prompt: {
            kind: 'elicitation',
            elicitation: { mode: 'form', message: 'Fill form', title: 'API token' },
          },
        }),
        makeControlRequest({
          requestId: 'r-old',
          agentId: 'a-elic',
          receivedAt: 5,
          prompt: {
            kind: 'elicitation',
            elicitation: { mode: 'form', message: 'Fill form' },
          },
        }),
      ],
      'a-dlg': [
        makeControlRequest({
          requestId: 'r-dlg',
          agentId: 'a-dlg',
          receivedAt: 100,
          prompt: {
            kind: 'dialog',
            dialog: { title: 'Confirm deploy', variant: 'confirm' },
          },
        }),
      ],
    }

    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [
        elicitationAgent,
        dialogAgent,
        zeroExitTerm,
      ],
      getControlRequests: id => requests[id] ?? [],
      repoGitStore,
    })

    expect(tabsOf(items).map(i => [
      i.tab.id,
      i.tier,
      i.reasonLabel,
      i.pendingCount,
    ])).toEqual([
      ['a-elic', 'action', 'API token', 2],
      ['a-dlg', 'action', 'Confirm deploy', 1],
      ['t-zero', 'error', 'Exited', 0],
    ])
  })

  it('compacts deep non-git directory subtitles to their trailing folder name', () => {
    const ws = makeWorkspace('ws-ops', 'Release Pipeline')
    const exited = makeTerminal({
      id: 't-deploy',
      workspaceId: 'ws-ops',
      title: 'Deploy staging',
      shellStartDir: '/private/tmp/leapmux-e2e/scratch-notes',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.EXIT,
      attentionExitCode: 0,
      attentionOccurredAtMs: 500n,
    })

    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [exited],
      getControlRequests: () => [],
      repoGitStore,
    })

    expect(items).toHaveLength(1)
    expect(items[0]?.subtitle).toBe('Release Pipeline · …/scratch-notes')
  })

  it('suppresses Tiers 2 and 3 via isTabVisible predicate while keeping Tier 1 action requests visible', () => {
    const ws = makeWorkspace('ws-1', 'Work')
    const floatingError = makeTerminal({
      id: 't-float-err',
      workspaceId: 'ws-1',
      tileId: 'fw-tile-1',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.EXIT,
      attentionExitCode: 1,
      attentionOccurredAtMs: 500n,
    })
    const floatingAction = makeAgent({
      id: 'a-float-act',
      workspaceId: 'ws-1',
      tileId: 'fw-tile-2',
    })

    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [floatingError, floatingAction],
      getControlRequests: id => (id === 'a-float-act'
        ? [
            makeControlRequest({ requestId: 'r1', agentId: 'a-float-act' }),
          ]
        : []),
      repoGitStore,
      isTabVisible: tab => tab.tileId?.startsWith('fw-tile-') ?? false,
    })

    expect(tabsOf(items).map(i => i.tab.id)).toEqual(['a-float-act'])
  })

  it('gives the request that the entry shows, and hides a snoozed tab of each tier until its time', () => {
    const asked = makeControlRequest({ requestId: 'r1', agentId: 'asks' })
    const tabs = [
      makeAgent({ id: 'asks', attentionSeq: 2n, attentionSnoozedUntilMs: 1000n }),
      makeAgent({ id: 'ready', attentionSeq: 1n, attentionKind: TabAttentionKind.COMPLETED, attentionSnoozedUntilMs: 2000n }),
      makeAgent({ id: 'error', attentionSeq: 1n, attentionKind: TabAttentionKind.ERROR }),
    ]
    const entriesAt = (now: number) => tabsOf(buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [makeWorkspace('ws-1', 'Backend')],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => tabs,
      getControlRequests: id => id === 'asks'
        ? [asked]
        : [],
      repoGitStore,
      now,
    })).map(({ tab, request }) => [tab.id, request?.requestId])
    expect(entriesAt(999)).toEqual([['error', undefined]])
    expect(entriesAt(1000)).toEqual([['asks', 'r1'], ['error', undefined]])
    expect(entriesAt(2000)).toEqual([['asks', 'r1'], ['error', undefined], ['ready', undefined]])
  })
})

describe('permissionSubject', () => {
  it.each([
    ['the command', { command: ' npm test\n', input: { file_path: '/a' }, text: 'x' }, 'npm test'],
    ['the path of the arguments', { input: { content: 'x', file_path: '/repo/a.ts' }, text: 'x' }, '/repo/a.ts'],
    ['another name of a path', { input: { file_path: '', notebook_path: '/repo/a.ipynb' } }, '/repo/a.ipynb'],
    ['the text', { input: 'not an object', text: 'Deploy the site.' }, 'Deploy the site.'],
    ['nothing', { input: { path: 7 } }, ''],
  ])('gives %s', (_, permission, subject) => {
    expect(permissionSubject({ options: [], ...permission })).toBe(subject)
  })
})

describe('buildAttentionQueue with questions about the memory', () => {
  const question = (requestId: string, askedAt: number, snoozedUntil?: number) => ({
    view: { requestId, changeId: `${requestId}-1` },
    request: { ...(snoozedUntil !== undefined && { snoozedUntil: timestampFromMs(snoozedUntil) }) },
    title: `Question ${requestId}`,
    reason: 'Codex asks',
    place: 'acme/app',
    askedAt,
  }) as unknown as MemoryQuestion
  const queueAt = (now: number, memoryQuestions: MemoryQuestion[], tabs: AgentTab[] = []) => buildAttentionQueue({
    titleOf: fakeTitleOf,
    workspaces: [makeWorkspace('ws-1', 'Backend')],
    isWorkspaceArchived: () => false,
    getTabsForWorkspace: () => tabs,
    getControlRequests: id => id === 'asks'
      ? [makeControlRequest({ requestId: 'r1', agentId: 'asks', receivedAt: 900 })]
      : [],
    memoryQuestions,
    repoGitStore,
    now,
  })

  it('puts them below each prompt and above each error, the oldest first', () => {
    const items = queueAt(1000, [question('new', 500), question('old', 100)], [
      makeAgent({ id: 'error', attentionSeq: 1n, attentionKind: TabAttentionKind.ERROR, attentionOccurredAtMs: 999n }),
      makeAgent({ id: 'asks' }),
    ])
    expect(items.map(({ kind, tier, title }) => [kind, tier, title])).toEqual([
      ['tab', 'action', 'asks'],
      ['memory', 'question', 'Question old'],
      ['memory', 'question', 'Question new'],
      ['tab', 'error', 'error'],
    ])
    expect(items[1]).toMatchObject({ key: 'memory:old', reasonLabel: 'Codex asks', subtitle: 'acme/app', timestamp: 100, dismissable: false })
  })

  it('hides a snoozed one until its time', () => {
    const questions = [question('q', 100, 1000)]
    expect(queueAt(999, questions)).toEqual([])
    expect(queueAt(1000, questions)).toHaveLength(1)
  })
})
