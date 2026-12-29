import type { RepoKey } from '~/stores/repoGit'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { repoKey } from '~/stores/repoGit'
import { titledWorkspace } from '~/test-support/workspaceTitles'
import { reviewDebt } from './reviewDebt'

function agent(gitToplevel: string, fields: Partial<AgentTab> = {}): Tab {
  return { type: TabType.AGENT, id: gitToplevel || 'plain', workspaceId: 'w', workerId: 'w1', gitToplevel, ...fields }
}

function debtOf(workspaces: Record<string, Tab[] | { pinned: true, tabs: Tab[] }>, lines: Record<string, number>) {
  const debt = reviewDebt({
    workspaces: Object.entries(workspaces).map(([id, value]) => titledWorkspace(id, id, { pinned: !Array.isArray(value) })),
    tabsOf: (id) => {
      const value = workspaces[id]!
      return Array.isArray(value)
        ? value
        : value.tabs
    },
    unreviewedLines: (key: RepoKey) => lines[key] ?? 0,
  })
  return {
    lines: debt.lines,
    workspaces: debt.workspaces.map(({ workspace, ...rest }) => ({ id: workspace.id, ...rest })),
  }
}

const [A, B, C] = [repoKey('w1', '/a'), repoKey('w1', '/b'), repoKey('w1', '/c')]
const LINES = { [A]: 10, [B]: 200, [C]: 3 }

describe('reviewDebt', () => {
  it('gives the lines of each workspace, its largest checkout, and the sum', () => {
    expect(debtOf({ one: [agent('/a')], two: [agent('/c'), agent('/b')], reviewed: [agent('/done')], empty: [] }, LINES)).toEqual({
      lines: 213,
      workspaces: [{ id: 'one', lines: 10, checkout: A }, { id: 'two', lines: 203, checkout: B }],
    })
  })

  it('counts the lines of a shared checkout once in the sum, and in each workspace that shows it', () => {
    expect(debtOf({ one: [agent('/a')], two: [agent('/a'), agent('/c')] }, LINES)).toEqual({
      lines: 13,
      workspaces: [{ id: 'one', lines: 10, checkout: A }, { id: 'two', lines: 13, checkout: A }],
    })
  })

  it('ignores a pinned workspace, a child tab, a subagent, and a tab without a checkout', () => {
    expect(debtOf({
      pinned: { pinned: true, tabs: [agent('/a')] },
      child: [agent('/b', { parentTabId: 'parent' })],
      subagent: [agent('/b', { parentAgentId: 'parent', rootAgentId: 'parent' })],
      plain: [agent('')],
    }, LINES)).toEqual({ workspaces: [], lines: 0 })
  })
})
