import type { RepoKey } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { repoKey } from '~/stores/repoGit'
import { reviewedCheckouts, useReviewedCheckouts } from './useReviewedCheckouts'

function agent(id: string, fields: Partial<Extract<Tab, { type: TabType.AGENT }>> = {}): Tab {
  return { type: TabType.AGENT, id, workspaceId: 'active', workerId: 'w1', gitToplevel: '/repo', agentProvider: AgentProvider.CLAUDE_CODE, ...fields } as Tab
}

const isArchived = (id: string) => id === 'archived'

describe('reviewedCheckouts', () => {
  it('takes each checkout with an open root tab once', () => {
    expect(reviewedCheckouts([
      agent('a'),
      agent('b'),
      agent('c', { gitToplevel: '/other' }),
      agent('d', { workerId: 'w2' }),
    ], isArchived)).toEqual(new Set([repoKey('w1', '/repo'), repoKey('w1', '/other'), repoKey('w2', '/repo')]))
  })

  it('ignores a child tab, a subagent, an archived workspace, and a tab without a checkout', () => {
    expect(reviewedCheckouts([
      agent('child', { parentTabId: 'a' }),
      agent('subagent', { parentAgentId: 'a', rootAgentId: 'a' }),
      agent('archived', { workspaceId: 'archived' }),
      agent('plain', { gitToplevel: '' }),
    ], isArchived)).toEqual(new Set())
  })
})

describe('useReviewedCheckouts', () => {
  function follow(initial: readonly Tab[]) {
    const watch = vi.fn()
    const [tabs, setTabs] = createSignal(initial)
    const [focused, setFocused] = createSignal<{ key: RepoKey, toplevel: string }>()
    const dispose = createRoot((dispose) => {
      useReviewedCheckouts({
        tabs,
        isWorkspaceArchived: isArchived,
        repoGit: {
          branches: { watch } as never,
          focusedKey: () => focused()?.key,
          focusedState: () => focused() as never,
        },
      })
      return dispose
    })
    return { watch, setTabs, setFocused, dispose }
  }

  it('follows the checkout of the Files section also, once it is known to be one', () => {
    const { watch, setFocused, dispose } = follow([agent('a')])
    const pinned = repoKey('w1', '/pinned')
    setFocused({ key: pinned, toplevel: '' })
    expect(watch).toHaveBeenCalledOnce()
    setFocused({ key: pinned, toplevel: '/pinned' })
    expect(watch).toHaveBeenLastCalledWith(new Set([repoKey('w1', '/repo'), pinned]))
    setFocused({ key: repoKey('w1', '/repo'), toplevel: '/repo' })
    expect(watch).toHaveBeenLastCalledWith(new Set([repoKey('w1', '/repo')]))
    dispose()
  })

  it('follows the checkouts, and stays quiet while they are the same', () => {
    const { watch, setTabs, dispose } = follow([agent('a')])
    expect(watch).toHaveBeenCalledExactlyOnceWith(new Set([repoKey('w1', '/repo')]))
    setTabs([agent('a'), agent('b')])
    expect(watch).toHaveBeenCalledOnce()
    setTabs([])
    expect(watch).toHaveBeenLastCalledWith(new Set())
    dispose()
  })
})
