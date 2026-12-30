import type { Tab } from '~/stores/tab.types'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { setLocationSortOrder, setTabSortOrder } from './workspaceListState'
import { createWorkspaceTabOrder } from './workspaceTabOrder'

function row(id: string, position: string, extra: Partial<Extract<Tab, { type: TabType.AGENT }>> = {}): Tab {
  return { id, title: id, position, workspaceId: 'ws', tileId: 'one', workerId: 'host', workingDir: '/payments', type: TabType.AGENT, ...extra }
}

describe('createWorkspaceTabOrder', () => {
  it('visits children before the next sibling and partitions pins per tile', () => createRoot((dispose) => {
    const repoGitStore = createRepoGitStore()
    repoGitStore.upsert('host\0/payments', { workerId: 'host', toplevel: '/payments', branch: 'main' })
    const [tabs, setTabs] = createSignal([
      row('Backoff', 'd'),
      row('Debug', 'e'),
      row('Notes.md', 'g', { workingDir: '/briefs' }),
      row('Spec', 'l', { pinned: true, workingDir: '/briefs' }),
      row('Tests', 'm', { parentTabId: 'Backoff', workerId: 'other', workingDir: '/elsewhere' }),
    ])
    const order = createWorkspaceTabOrder({ workspaceId: 'ws', repoGitStore, get tabs() {
      return tabs()
    } })
    const before = order.keysForTile('one')
    expect(before).toEqual(['1:Spec', '1:Backoff', '1:Tests', '1:Debug', '1:Notes.md'])
    expect(order.row('1:Backoff')?.siblings).toEqual(['1:Backoff', '1:Debug'])
    setTabs(old => old.map(t => ({ ...t, hasNotification: true })))
    expect(order.keysForTile('one')).toBe(before)
    setTabs(old => old.map(t => t.id === 'Tests' ? { ...t, tileId: 'two', pinned: true } : t))
    expect(order.keysForTile('two')).toEqual(['1:Tests'])
    expect(order.row('1:Tests')?.parent).toBe('1:Backoff')
    expect(order.keysForTile('empty')).toBeUndefined()
    setLocationSortOrder({ key: 'name', direction: 'asc' })
    setTabSortOrder({ key: 'title', direction: 'desc' })
    expect(order.keysForTile('one')).toEqual(['1:Spec', '1:Notes.md', '1:Debug', '1:Backoff'])
    dispose()
  }))

  it('uses the title only for title and type sorts and never rounds creation revisions', () => createRoot((dispose) => {
    const [tabs, setTabs] = createSignal([row('a2', 'z', { createdRev: 2n ** 60n }), row('a10', 'e', { createdRev: 2n ** 60n + 1n }), row('other', 'b')])
    const order = createWorkspaceTabOrder({ workspaceId: 'ws', repoGitStore: createRepoGitStore(), get tabs() {
      return tabs()
    } })
    setTabSortOrder({ key: 'created', direction: 'desc' })
    expect(order.keysForTile('one')).toEqual(['1:a10', '1:a2', '1:other'])
    setTabSortOrder({ key: 'title', direction: 'asc' })
    expect(order.keysForTile('one')).toEqual(['1:a2', '1:a10', '1:other'])
    setTabs(old => old.map(t => t.id === 'other' ? { ...t, title: 'a1' } : t))
    expect(order.keysForTile('one')).toEqual(['1:other', '1:a2', '1:a10'])
    dispose()
  }))

  it('reads a deep forest iteratively', () => createRoot((dispose) => {
    const tabs = Array.from({ length: 5000 }, (_, i) => row(String(i), 'n', { parentTabId: i ? String(i - 1) : '' }))
    const order = createWorkspaceTabOrder({ workspaceId: 'ws', repoGitStore: createRepoGitStore(), tabs })
    expect(order.keysForTile('one')).toEqual(tabs.map(t => `1:${t.id}`))
    dispose()
  }))
})
