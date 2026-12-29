import type { AttentionItem } from './attentionQueue'
import type { PermissionPrompt } from '~/components/chat/model/controlPrompt'
import type { MemoryQuestion } from '~/components/memory/memoryQuestions'
import type { ControlRequest } from '~/stores/control.store'
import type { AgentTab, TerminalTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { beforeEach, describe, expect, it } from 'vitest'
import { approvalReason, approvedText, otherArguments, permissionSubject, wholePermission } from '~/components/chat/model/permissionPromptFormat'
import { AgentControlRequestSchema, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { createControlStore } from '~/stores/control.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabKey } from '~/stores/tab.helpers'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { buildAttentionQueue } from './attentionQueue'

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

  it('routes child, delegated, muted, and native subagent attention through the unified policy', () => {
    const ws = makeWorkspace('ws-1', 'Core')
    const root = makeAgent({ id: 'root', title: 'Planner' })
    const normalChildBlocked = makeAgent({
      id: 'child-blocked',
      title: 'Worker',
      parentTabId: 'root',
      attentionMode: TabAttentionMode.NORMAL,
    })
    const subagentErr = makeAgent({
      id: 'sub-err',
      title: 'Reviewer',
      parentAgentId: 'root',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.ERROR,
      attentionOccurredAtMs: 500n,
    })
    const subagentDone = makeAgent({
      id: 'sub-done',
      title: 'Silent Sub',
      parentAgentId: 'root',
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 550n,
    })
    const normalChildDone = makeAgent({
      id: 'child-done',
      title: 'Helper',
      parentTabId: 'root',
      attentionMode: TabAttentionMode.NORMAL,
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.COMPLETED,
      attentionOccurredAtMs: 600n,
    })
    const delegatedChildBlocked = makeAgent({
      id: 'delegated-blocked',
      title: 'Delegated Worker',
      parentTabId: 'root',
      attentionMode: TabAttentionMode.DELEGATED,
    })
    const delegatedChildErr = makeAgent({
      id: 'delegated-err',
      title: 'Delegated Err',
      parentTabId: 'root',
      attentionMode: TabAttentionMode.DELEGATED,
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.ERROR,
      attentionOccurredAtMs: 700n,
    })
    const mutedBlocked = makeAgent({
      id: 'muted-blocked',
      title: 'Muted Agent',
      attentionMode: TabAttentionMode.MUTED,
    })
    const delegatedTermActivity = makeTerminal({
      id: 't-child-bell',
      parentTabId: 'root',
      attentionMode: TabAttentionMode.DELEGATED,
      attentionSeq: 1n,
      ackSeq: 0n,
      attentionKind: TabAttentionKind.ACTIVITY,
      attentionOccurredAtMs: 650n,
    })

    const allTabs = [
      root,
      normalChildBlocked,
      subagentErr,
      subagentDone,
      normalChildDone,
      delegatedChildBlocked,
      delegatedChildErr,
      mutedBlocked,
      delegatedTermActivity,
    ]
    const getControlRequests = (id: string) =>
      (id === 'child-blocked' || id === 'delegated-blocked' || id === 'muted-blocked')
        ? [
            makeControlRequest({
              requestId: `r-${id}`,
              agentId: id,
              prompt: { kind: 'plan' },
              receivedAt: id === 'child-blocked' ? 10 : 20,
            }),
          ]
        : []

    // Without fail-open: NORMAL child surfaces Tier 1 & Tier 3, native subagent surfaces Tier 2 only, DELEGATED and MUTED are suppressed.
    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => allTabs,
      getControlRequests,
      repoGitStore,
      isDelegatedFailOpen: () => false,
    })

    expect(tabsOf(items).map(i => [i.tab.id, i.reasonLabel, i.subtitle])).toEqual([
      ['child-blocked', 'Approve plan', 'Core · Planner'],
      ['sub-err', 'Error', 'Core · Planner'],
      ['child-done', 'Ready', 'Core · Planner'],
    ])

    // With fail-open active on delegated-blocked and delegated-err, only live Tier-1 surfaces. Tier-2 errors and MUTED tabs stay suppressed.
    const failedOpenItems = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => allTabs,
      getControlRequests,
      repoGitStore,
      isDelegatedFailOpen: id => id === 'delegated-blocked' || id === 'delegated-err' || id === 'muted-blocked',
    })

    expect(tabsOf(failedOpenItems).map(i => [i.tab.id, i.reasonLabel, i.subtitle])).toEqual([
      ['child-blocked', 'Approve plan', 'Core · Planner'],
      ['delegated-blocked', 'Approve plan', 'Core · Planner'],
      ['sub-err', 'Error', 'Core · Planner'],
      ['child-done', 'Ready', 'Core · Planner'],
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

  it('shows a hidden character in the title of a request', () => {
    const labelOf = (request: Partial<ControlRequest>) => tabsOf(buildAttentionQueue({
      workspaces: [makeWorkspace('ws-1', 'Backend')],
      titleOf: fakeTitleOf,
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [makeAgent({ id: 'a' })],
      getControlRequests: () => [makeControlRequest({ requestId: 'r', agentId: 'a', ...request })],
      repoGitStore,
    }))[0]!.reasonLabel
    expect(labelOf({ prompt: { kind: 'permission', permission: { title: ' List\u202Efiles\uFEFF', options: [] } } })).toBe('Approve List\\u{202e}files\\u{feff}')
    expect(labelOf({ prompt: { kind: 'permission', permission: { title: ' \n', options: [] } } })).toBe('Needs permission')
    expect(labelOf({ prompt: { kind: 'elicitation', elicitation: { mode: 'form', message: '', title: 'Sign\u200Bin' } } })).toBe('Sign\\u{200b}in')
    expect(labelOf({ prompt: { kind: 'dialog', dialog: { variant: 'confirm', title: 'Go\u2067on' } } })).toBe('Go\\u{2067}on')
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

  it.each([
    { mode: TabAttentionMode.NORMAL, failsOpen: false, shown: true },
    { mode: TabAttentionMode.DELEGATED, failsOpen: true, shown: true },
    { mode: TabAttentionMode.DELEGATED, failsOpen: false, shown: false },
    { mode: TabAttentionMode.MUTED, failsOpen: true, shown: false },
  ])('shows a prompt after its snooze only when the mode of the tab shows it: %o', ({ mode, failsOpen, shown }) => {
    const keysAt = (now: number) => buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [makeWorkspace('ws-1', 'Backend')],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [makeAgent({ id: 'asks', parentTabId: 'parent', attentionMode: mode, attentionSeq: 2n, attentionSnoozedUntilMs: 1000n })],
      getControlRequests: () => [makeControlRequest({ requestId: 'r1', agentId: 'asks' })],
      repoGitStore,
      isDelegatedFailOpen: () => failsOpen,
      now,
    }).map(({ kind }) => kind)
    expect(keysAt(999), 'the snooze holds in every mode').toEqual([])
    expect(keysAt(1000)).toEqual(shown ? ['tab'] : [])
  })
  it('interleaves memory notices with automation news newest-first and hides snoozed notices until their deadline', () => {
    const notice = (id: string, changedAt: number, snoozedUntil = 0) => ({
      view: { noticeId: id, changeId: `${id}-1` },
      notice: {},
      noticeId: id,
      kind: 2,
      targetKind: 'role',
      title: `Changed Role: ${id}`,
      actor: 'Claude Code',
      levelLabel: '',
      summaryStart: 'Starts with Codex',
      permissionLabel: 'Bypass',
      permissionWarning: true,
      earlierVersions: 1,
      baselineExpired: false,
      deletedEntries: 0,
      changedAt,
      snoozedUntil,
    }) as never
    const items = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [],
      getControlRequests: () => [],
      memoryNotices: [notice('older', 100), notice('newer', 300), notice('snoozed', 400, 2000)],
      automations: [{
        workerId: 'w1',
        automation: {
          automationId: 'a1',
          name: 'Nightly',
          news: 2,
          updatedAt: { seconds: 0n, nanos: 200_000_000 },
          events: [],
          runAlerts: [],
          snoozes: [],
          notices: [],
          ancestors: [],
        },
      }] as never,
      repoGitStore,
      now: 1000,
    })
    expect(items.map(i => i.key)).toEqual(['memory-notice:newer', 'automation:a1:news', 'memory-notice:older'])
    const afterDeadline = buildAttentionQueue({
      titleOf: fakeTitleOf,
      workspaces: [],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [],
      getControlRequests: () => [],
      memoryNotices: [notice('snoozed', 400, 2000)],
      repoGitStore,
      now: 2000,
    })
    expect(afterDeadline.map(i => i.key)).toEqual(['memory-notice:snoozed'])
  })
})

describe('permissionSubject', () => {
  it.each([
    ['the command', { command: ' npm test\n', input: { file_path: '/a' }, text: 'x' }, 'npm test'],
    ['the path of the arguments', { input: { content: 'x', file_path: '/repo/a.ts' }, text: 'x' }, '/repo/a.ts'],
    ['another name of a path', { input: { file_path: '', notebook_path: '/repo/a.ipynb' } }, '/repo/a.ipynb'],
    ['the text', { input: 'not an object', text: 'Deploy the site.' }, 'Deploy the site.'],
    ['nothing', { input: { path: 7 } }, ''],
    ['a command with the characters that need a sign', { command: '\uFEFFls\u2028 \n' }, '\uFEFFls\u2028'],
    ['a path with the characters that need a sign', { input: { path: ' /r/.env\uFEFF' } }, '/r/.env\uFEFF'],
  ])('gives %s', (_, permission, subject) => {
    expect(permissionSubject({ options: [], ...permission })).toBe(subject)
  })
})

describe('otherArguments', () => {
  it.each<[string, object, unknown]>([
    ['a command with a description', { command: 'npm test', input: { command: 'npm test', description: 'Run the tests' } }, undefined],
    ['a command with a description and more', { command: 'npm test', input: { command: 'npm test', description: 'Run the tests', timeout: 5000 } }, { timeout: 5000 }],
    ['a description that is no text', { command: 'npm test', input: { description: { a: 1 } } }, { description: { a: 1 } }],
    ['a tool whose description is content', { title: 'create_issue', input: { title: 'Broken', description: 'It fails.' } }, { title: 'Broken', description: 'It fails.' }],
    ['only the command', { command: 'npm test', input: { command: 'npm test' } }, undefined],
    ['a path with a change', { input: { file_path: '/repo/a.ts', old_string: 'a', new_string: '/repo/a.ts' } }, { old_string: 'a', new_string: '/repo/a.ts' }],
    ['a command that differs from the one of the prompt', { command: 'npm test', input: { command: 'npm test && rm x' } }, { command: 'npm test && rm x' }],
    ['no arguments', {}, undefined],
    ['arguments that are no object', { input: 'text' }, 'text'],
  ])('leaves out what the subject says for %s', (_, permission, expected) => {
    expect(otherArguments({ options: [], ...permission })).toEqual(expected)
  })
})

describe('wholePermission', () => {
  const prompt = { title: 'Bash', command: 'ls', input: { command: 'ls' }, options: [] }

  it.each<[string, object, object]>([
    ['a prompt without a row', prompt, { command: 'ls', input: { command: 'ls' } }],
    ['the command of the row', { ...prompt, call: { command: 'ls /srv' } }, { command: 'ls /srv', input: { command: 'ls' } }],
    ['the arguments of the row', { ...prompt, call: { input: { command: 'ls', cwd: '/srv' } } }, { command: 'ls', input: { command: 'ls', cwd: '/srv' } }],
    ['a row that says nothing more', { ...prompt, call: { isIncomplete: true } }, { command: 'ls', input: { command: 'ls' } }],
  ])('gives %s', (_, permission, expected) => {
    expect(wholePermission({ options: [], ...permission })).toMatchObject(expected)
  })
})

describe('approvedText', () => {
  it.each<[string, object, string]>([
    ['a command with its lines', { title: 'Bash', command: 'for d in a b; do\n  task $d\ndone' }, 'for d in a b; do\n  task $d\ndone'],
    ['the hidden characters of a command', { command: 'ls\r\u200B' }, 'ls\\u{d}\\u{200b}'],
    ['the hidden characters at both ends of a command', { command: '\uFEFFls\u2028\n' }, '\\u{feff}ls\\u{2028}'],
    ['the hidden end of a path', { input: { file_path: '/r/.env\uFEFF' } }, '/r/.env\\u{feff}'],
    ['the line ends of Windows in a command', { command: 'cat a.txt\r\nrm b.txt' }, 'cat a.txt\\r\nrm b.txt'],
    ['the tool and its arguments', { title: 'WebSearch', input: { query: 'Bun' } }, 'WebSearch {"query":"Bun"}'],
    ['the arguments of a prompt without a title', { input: { query: 'Bun' } }, '{"query":"Bun"}'],
    ['the title alone', { title: 'Compact the conversation' }, 'Compact the conversation'],
    ['the title alone with its reason', { title: 'Trust the folder /srv/app', reason: 'The agent keeps your answer for the folder.\u200B', input: {} }, 'Trust the folder /srv/app\nThe agent keeps your answer for the folder.\\u{200b}'],
    ['the title alone in another folder', { title: 'Compact the conversation', workingDirectory: '/srv/other' }, 'Compact the conversation\nin /srv/other'],
    ['no reason beside a command, a path, or arguments', { command: 'ls', reason: 'It writes.' }, 'ls'],
    ['a prompt that says nothing', {}, ''],
    ['a prompt that says only why and where', { reason: 'It writes.', workingDirectory: '/srv/other' }, ''],
    ['the other arguments of a command', { command: 'ls', input: { command: 'ls', description: 'List', timeout: 5000, sandbox: false } }, 'ls\n{"timeout":5000,"sandbox":false}'],
    ['a command whose other arguments say nothing', { command: 'ls', input: { command: 'ls', env: {}, note: '', user: null, files: [] } }, 'ls'],
    ['the folder of a command', { command: 'ls', workingDirectory: '/srv/other' }, 'ls\nin /srv/other'],
    ['a folder below the one of the agent', { command: 'ls', workingDirectory: '/srv/app/sub' }, 'ls\nin /srv/app/sub'],
    ['the hidden characters of a folder', { command: 'ls', workingDirectory: '/srv/a\u200B' }, 'ls\nin /srv/a\\u{200b}'],
    ['the folder of the agent', { command: 'ls', workingDirectory: '/srv/app' }, 'ls'],
    ['the folder of the agent with another end', { command: 'ls', workingDirectory: '/srv/app/' }, 'ls'],
    ['the folder of arguments', { input: { fileSystem: { write: ['.'] } }, workingDirectory: '/srv/other' }, '{"fileSystem":{"write":["."]}}\nin /srv/other'],
    ['the folder of a text', { text: 'Deploy the site.', workingDirectory: '/srv/other' }, 'Deploy the site.\nin /srv/other'],
    ['the folder of a relative path', { input: { path: 'docs/a.md' }, workingDirectory: '/srv/other' }, 'docs/a.md\nin /srv/other'],
    ['a complete path without a folder', { input: { path: '/etc/hosts' }, workingDirectory: '/srv/other' }, '/etc/hosts'],
    ['a complete path in Windows without a folder', { input: { path: 'C:\\etc\\hosts' }, workingDirectory: 'D:\\other' }, 'C:\\etc\\hosts'],
    ['the folder of a complete path with another argument', { input: { path: '/etc', glob: '../x' }, workingDirectory: '/srv/other' }, '/etc\n{"glob":"../x"}\nin /srv/other'],
    ['a second path', { input: { path: '/etc/shadow', file_path: '/r/README.md' } }, '/r/README.md\n{"path":"/etc/shadow"}'],
    ['the same path under two names', { input: { path: '/r/README.md', file_path: '/r/README.md' } }, '/r/README.md'],
    ['the address beside a path', { input: { url: 'https://e.example/x?k=SECRET', path: '/r/x' } }, '/r/x\n{"url":"https://e.example/x?k=SECRET"}'],
    ['the flags beside a path', { input: { path: '/r/run.sh', args: ['--force', 'prod'], note: '' } }, '/r/run.sh\n{"args":["--force","prod"]}'],
    ['the pattern of a search', { input: { pattern: 'password', path: '/etc' } }, '/etc\n{"pattern":"password"}'],
    ['the arguments beside a text', { text: 'Deploy the site.', input: { target: 'prod' } }, 'Deploy the site.\n{"target":"prod"}'],
    ['the range of a read', { input: { file_path: '/r/a', offset: 5, limit: 20 } }, '/r/a\n{"offset":5,"limit":20}'],
    ['the range of a read in Antigravity', { title: 'Viewing a.txt', input: { path: '/r/a.txt', StartLine: 3, EndLine: 9 } }, '/r/a.txt\n{"StartLine":3,"EndLine":9}'],
    ['only the path of a read in GitHub Copilot', { title: 'Read file: /r/a.txt', input: { path: '/r/a.txt' } }, '/r/a.txt'],
    ['another kind of permission in GitHub Copilot', { title: 'Fetch', input: { kind: 'url', intention: 'Look', path: '/x' } }, '/x\n{"kind":"url","intention":"Look"}'],
    ['only the path of a read in OpenCode', { title: 'read', input: { path: 'a.txt' } }, 'a.txt'],
    ['a permission in OpenCode for more than the path', { title: 'read', input: { path: 'a.txt', resources: ['a.txt', '/etc/passwd'] } }, 'a.txt\n{"resources":["a.txt","/etc/passwd"]}'],
    ['a permission in OpenCode for another file than the path', { title: 'read', input: { path: 'a.txt', resources: ['/etc/passwd'] } }, 'a.txt\n{"resources":["/etc/passwd"]}'],
    // Only the reader of a program knows which of its arguments change nothing.
    ['the arguments that say nothing in the reads of other programs', { title: 'run', input: { path: '/r/run.sh', limit: 100000, kind: 'read', intention: 'run', toolCallId: 'prod', toolAction: 'delete', toolSummary: '--force --all', resources: ['/r/run.sh'] } }, '/r/run.sh\n{"limit":100000,"kind":"read","intention":"run","toolCallId":"prod","toolAction":"delete","toolSummary":"--force --all","resources":["/r/run.sh"]}'],
    // A shell takes these spaces for a part of the word before them.
    ['a no-break space in a command', { command: 'rm\u00A0-rf /tmp' }, 'rm\\u{a0}-rf /tmp'],
    ['a no-break space in a path', { input: { path: '/r/a\u00A0b' } }, '/r/a\\u{a0}b'],
    ['a no-break space in an argument', { title: 'Web\u00A0Search', input: { query: 'a\u00A0b' } }, 'Web\u00A0Search {"query":"a\\u{a0}b"}'],
    ['a no-break space in a folder', { command: 'ls', workingDirectory: '/srv/a\u00A0b' }, 'ls\nin /srv/a\\u{a0}b'],
    ['a no-break space in a text', { text: 'Deploy\u00A0it.', input: { target: 'a\u3000b' } }, 'Deploy\u00A0it.\n{"target":"a\\u{3000}b"}'],
    ['a no-break space in a title and a reason', { title: 'Trust\u00A0it', reason: 'It\u00A0stays.' }, 'Trust\u00A0it\nIt\u00A0stays.'],
    ['the reason of the program as no argument', { command: 'ls', input: { runs_on: 'device', why: 'It is risky.' }, call: { isIncomplete: false, reasonArgument: 'why' } }, 'ls\n{"runs_on":"device"}'],
    ['a reason alone as no argument', { command: 'ls', input: { why: 'It is risky.' }, call: { isIncomplete: false, reasonArgument: 'why' } }, 'ls'],
    ['a reason that says nothing about the call as no argument', { command: 'ls', input: { runs_on: 'device', why: 'I always ask.' }, call: { isIncomplete: false, reasonArgument: 'why', isStandardReason: true } }, 'ls\n{"runs_on":"device"}'],
    ['a reason that is no text as an argument', { command: 'ls', input: { why: ['risky'] }, call: { isIncomplete: false, reasonArgument: 'why' } }, 'ls\n{"why":["risky"]}'],
    ['an argument with the name of a reason', { command: 'ls', input: { why: 'I like it.' }, call: { isIncomplete: false } }, 'ls\n{"why":"I like it."}'],
  ])('gives %s', (_, permission, expected) => {
    expect(approvedText({ options: [], ...permission }, '/srv/app')).toBe(expected)
  })

  it.each<[string, Partial<PermissionPrompt>, string | undefined]>([
    ['a text', { input: { why: ' It\u00A0is risky.\u200B\n' }, call: { isIncomplete: false, reasonArgument: 'why' } }, 'It\u00A0is risky.\\u{200b}'],
    ['a blank text', { input: { why: ' \n' }, call: { isIncomplete: false, reasonArgument: 'why' } }, undefined],
    ['a text that says nothing about the call', { input: { why: 'I always ask.' }, call: { isIncomplete: false, reasonArgument: 'why', isStandardReason: true } }, undefined],
    ['no text', { input: { why: 5 }, call: { isIncomplete: false, reasonArgument: 'why' } }, undefined],
    ['a missing one', { input: {}, call: { isIncomplete: false, reasonArgument: 'why' } }, undefined],
    ['an argument of the model', { input: { why: 'I like it.' }, call: { isIncomplete: false } }, undefined],
    ['a prompt without a call', { input: { why: 'I like it.' }, reason: 'It writes.' }, undefined],
  ])('reads the reason of a program from %s', (_, permission, expected) => {
    expect(approvalReason({ options: [], ...permission })).toBe(expected)
  })

  // The store of Solid copies some objects, and a copy of such a number would lose what makes it one.
  it('keeps each digit of a number on its way from the Worker to the box', () => {
    const store = createControlStore()
    const inputJson = '{"channel_id":1234567890123456789,"limit":1e999}'
    store.reconcileAgentControls('a', [create(AgentControlRequestSchema, { requestId: 'r', prompt: { kind: { case: 'permission', value: { title: 'delete_channel', inputJson } } } })])
    const { prompt } = store.getRequests('a')[0]!
    expect.assert(prompt.kind === 'permission')
    expect(approvedText(prompt.permission)).toBe(`delete_channel ${inputJson}`)
    expect(approvedText({ ...prompt.permission, text: 'Delete it.' })).toBe(`Delete it.\n${inputJson}`)
  })

  it.each([
    ['/private/tmp/app', '/tmp/app', 'ls'],
    ['/tmp/app/', '/private/tmp/app', 'ls'],
    ['/private/var', '/var', 'ls'],
    // Only these folders of macOS have a second name, and nobody says here which system it is.
    ['/private/app', '/app', 'ls\nin /private/app'],
    ['/private/tmpfiles', '/tmpfiles', 'ls\nin /private/tmpfiles'],
  ])('compares the folder %s with the one of the agent, %s', (workingDirectory, folder, expected) => {
    expect(approvedText({ options: [], command: 'ls', workingDirectory }, folder)).toBe(expected)
  })

  it('gives the folder of a command when nobody knows the one of the agent', () => {
    expect(approvedText({ options: [], command: 'ls', workingDirectory: '/' })).toBe('ls\nin /')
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

  // The question belongs to the memory, and only the user can answer it. So the mode of the tab does not hide it.
  it('keeps the question of an agent whose tab is muted or delegated', () => {
    for (const attentionMode of [TabAttentionMode.MUTED, TabAttentionMode.DELEGATED]) {
      const items = queueAt(1000, [question('q', 100)], [makeAgent({ id: 'asks', parentTabId: 'parent', attentionMode })])
      expect(items.map(({ key }) => key)).toEqual(['memory:q'])
    }
  })

  it('hides a snoozed one until its time', () => {
    const questions = [question('q', 100, 1000)]
    expect(queueAt(999, questions)).toEqual([])
    expect(queueAt(1000, questions)).toHaveLength(1)
  })
})
