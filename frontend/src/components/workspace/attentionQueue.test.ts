import type { ControlRequest } from '~/stores/control.store'
import type { AgentTab, TerminalTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it } from 'vitest'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabKey } from '~/stores/tab.helpers'
import { buildAttentionQueue } from './attentionQueue'

const repoGitStore = createRepoGitStore()

beforeEach(() => {
  repoGitStore.clearAll()
})

function makeWorkspace(id: string, title: string) {
  return create(WorkspaceSchema, { id, title })
}

function makeAgent(overrides: Partial<AgentTab> & { id: string }): AgentTab {
  return {
    type: TabType.AGENT,
    title: overrides.id,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: '0',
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

describe('buildAttentionQueue', () => {
  it('orders Tier 1 FIFO, then Tier 2 newest-first, then Tier 3 newest-first', () => {
    const ws = makeWorkspace('ws-1', 'Backend')
    const aLater = makeAgent({ id: 'a-later', title: 'Later Blocker' })
    const aEarlier = makeAgent({ id: 'a-earlier', title: 'Earlier Blocker' })
    const aErrOld = makeAgent({
      id: 'a-err-old',
      title: 'Old Error',
      attentionEvent: { kind: 'error', at: 100 },
    })
    const tExitNew = makeTerminal({
      id: 't-exit-new',
      title: 'New Exit',
      attentionEvent: { kind: 'exit', at: 200, exitCode: 1 },
    })
    const aDoneOld = makeAgent({
      id: 'a-done-old',
      title: 'Old Done',
      attentionEvent: { kind: 'completed', at: 300 },
    })
    const aDoneNew = makeAgent({
      id: 'a-done-new',
      title: 'New Done',
      attentionEvent: { kind: 'completed', at: 400 },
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

    expect(items.map(i => [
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

  it('includes child and native subagent blockers/errors while excluding child completions', () => {
    const ws = makeWorkspace('ws-1', 'Core')
    const root = makeAgent({ id: 'root', title: 'Planner' })
    const childBlocked = makeAgent({ id: 'child-blocked', title: 'Worker', parentTabId: 'root' })
    const subagentErr = makeAgent({
      id: 'sub-err',
      title: 'Reviewer',
      parentAgentId: 'root',
      attentionEvent: { kind: 'error', at: 500 },
    })
    const childDone = makeAgent({
      id: 'child-done',
      title: 'Helper',
      parentTabId: 'root',
      attentionEvent: { kind: 'completed', at: 600 },
      hasNotification: true,
    })

    const items = buildAttentionQueue({
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [
        root,
        childBlocked,
        subagentErr,
        childDone,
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

    expect(items.map(i => [i.tab.id, i.reasonLabel, i.subtitle])).toEqual([
      ['child-blocked', 'Approve plan', 'Core · Planner'],
      ['sub-err', 'Error', 'Core · Planner'],
    ])
  })

  it('excludes archived workspaces and excludes on-screen tabs for Tiers 2 and 3 only', () => {
    const live = makeWorkspace('ws-live', 'Live')
    const archived = makeWorkspace('ws-arch', 'Archived')
    const visibleBlocker = makeAgent({ id: 'a-vis-blocker', workspaceId: 'ws-live' })
    const visibleDone = makeAgent({
      id: 'a-vis-done',
      workspaceId: 'ws-live',
      attentionEvent: { kind: 'completed', at: 100 },
    })
    const hiddenDone = makeAgent({
      id: 'a-hid-done',
      workspaceId: 'ws-live',
      attentionEvent: { kind: 'completed', at: 100 },
    })
    const archivedBlocker = makeAgent({ id: 'a-arch-blocker', workspaceId: 'ws-arch' })

    const items = buildAttentionQueue({
      workspaces: [live, archived],
      isWorkspaceArchived: id => id === 'ws-arch',
      getTabsForWorkspace: id => id === 'ws-live'
        ? [visibleBlocker, visibleDone, hiddenDone]
        : [archivedBlocker],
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

    expect(items.map(i => i.tab.id)).toEqual(['a-vis-blocker', 'a-hid-done'])
  })

  it('formats checkout and directory subtitles and labels startup failures', () => {
    repoGitStore.upsert(repoKey('w1', '/home/dev/app'), {
      workerId: 'w1',
      toplevel: '/home/dev/app',
      originUrl: 'https://github.com/org/app.git',
      branch: 'feat/ux',
    })
    const ws = makeWorkspace('ws-1', 'Work')
    const gitAgent = makeAgent({
      id: 'a-git',
      workerId: 'w1',
      gitToplevel: '/home/dev/app',
      agentStatus: AgentStatus.STARTUP_FAILED,
      attentionEvent: { kind: 'error', at: 200 },
    })
    const dirTerm = makeTerminal({
      id: 't-dir',
      workerId: 'w1',
      workingDir: '/home/dev/scripts',
      attentionEvent: { kind: 'activity', at: 100 },
    })

    const items = buildAttentionQueue({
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

    expect(items.map(i => [i.tab.id, i.reasonLabel, i.subtitle])).toEqual([
      ['a-git', 'Failed to start', 'Work · app / feat/ux'],
      ['t-dir', 'New output', 'Work · ~/scripts'],
    ])
  })

  it('handles empty input, zero exit code, elicitation/dialog prompts, pendingCount, and input attention events', () => {
    expect(buildAttentionQueue({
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
      attentionEvent: { kind: 'exit', at: 150, exitCode: 0 },
    })
    const inputAgent = makeAgent({
      id: 'a-input',
      attentionEvent: { kind: 'input', at: 120 },
    })
    const childActivityTerm = makeTerminal({
      id: 't-child-bell',
      parentTabId: 'a-input',
      attentionEvent: { kind: 'activity', at: 130 },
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
      workspaces: [ws],
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [
        elicitationAgent,
        dialogAgent,
        zeroExitTerm,
        inputAgent,
        childActivityTerm,
      ],
      getControlRequests: id => requests[id] ?? [],
      repoGitStore,
    })

    expect(items.map(i => [
      i.tab.id,
      i.tier,
      i.reasonLabel,
      i.pendingCount,
    ])).toEqual([
      ['a-elic', 'action', 'API token', 2],
      ['a-dlg', 'action', 'Confirm deploy', 1],
      ['a-input', 'action', 'Needs input', 0],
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
      attentionEvent: { kind: 'exit', exitCode: 0, at: 500 },
    })

    const items = buildAttentionQueue({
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
      attentionEvent: { kind: 'exit', exitCode: 1, at: 500 },
    })
    const floatingAction = makeAgent({
      id: 'a-float-act',
      workspaceId: 'ws-1',
      tileId: 'fw-tile-2',
    })

    const items = buildAttentionQueue({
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

    expect(items.map(i => i.tab.id)).toEqual(['a-float-act'])
  })
})
