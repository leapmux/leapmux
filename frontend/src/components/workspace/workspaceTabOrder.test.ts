import type { LocationSortOrder, TabSortOrder } from '~/lib/sidebarSort'
import type { Tab } from '~/stores/tab.types'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { setLocationSortOrder, setTabSortOrder } from './workspaceListState'
import { createWorkspaceTabOrder } from './workspaceTabOrder'
import { buildTree, orderLocations } from './workspaceTabTree.model'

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

  it('uses opaque IDs for unsaved locations whose names and branches tie', () => {
    const git = createRepoGitStore()
    const tabs = ['first', 'second'].map((workerId) => {
      git.upsert(`${workerId}\0/payments`, { workerId, toplevel: '/payments', branch: 'main' })
      return row(workerId, 'a', { workerId, workingDir: '/payments', gitToplevel: '/payments' })
    })

    const sort = { key: 'name', direction: 'asc' } as const
    for (const names of [['Alpha', 'Beta'], ['Zulu', 'Beta']]) {
      const workers = (id: string) => ({
        name: names[id === 'first' ? 0 : 1]!,
        os: '',
        arch: '',
        homeDir: '',
        version: '',
        commitHash: '',
        buildTime: '',
        updatedAt: 0,
      })
      const checkouts = buildTree(tabs, git, undefined, workers).places.filter(p => p.kind === 'checkout')
      const identities = new Map(checkouts.map(p => [p.key, p.workerId === 'first' ? 'ff' : '11']))
      const identity = (key: string) => identities.get(key)
      expect(orderLocations(checkouts, sort, undefined, undefined, identity).map(p => p.workerId)).toEqual(['second', 'first'])
      const saved = new Map(checkouts.filter(p => p.workerId === 'first').map(p => [p.key, 0]))
      expect(orderLocations(checkouts, sort, saved, undefined, identity).map(p => p.workerId)).toEqual(['first', 'second'])
    }
  })

  it.each<[TabSortOrder, string[]]>([
    [{ key: 'title', direction: 'asc' }, ['t', 'a', 'p', 'c2', 'c1']],
    [{ key: 'title', direction: 'desc' }, ['p', 'c2', 'c1', 't', 'a']],
    [{ key: 'created', direction: 'asc' }, ['a', 'p', 'c2', 'c1', 't']],
    [{ key: 'created', direction: 'desc' }, ['t', 'p', 'c2', 'c1', 'a']],
    [{ key: 'type', direction: 'asc' }, ['a', 'p', 'c2', 'c1', 't']],
    [{ key: 'type', direction: 'desc' }, ['t', 'p', 'c2', 'c1', 'a']],
  ])('orders roots and nested siblings for %j', (sort, expected) => createRoot((dispose) => {
    const tabs: Tab[] = [
      row('a', 'c', { title: 'alpha', createdRev: 1n }),
      row('p', 'b', { title: 'middle', createdRev: 2n }),
      { ...row('t', 'a', { title: 'alpha', createdRev: 3n }), type: TabType.TERMINAL },
      { ...row('c1', 'b', { title: 'tie', createdRev: 5n, parentTabId: 'p' }), type: TabType.TERMINAL },
      { ...row('c2', 'a', { title: 'tie', createdRev: 5n, parentTabId: 'p' }), type: TabType.TERMINAL },
    ]
    setTabSortOrder(sort)
    const order = createWorkspaceTabOrder({ workspaceId: 'ws', repoGitStore: createRepoGitStore(), tabs })
    expect(order.keysForTile('one')?.map(key => key.slice(key.indexOf(':') + 1))).toEqual(expected)
    dispose()
  }))

  it.each<[LocationSortOrder, string[]]>([
    [{ key: 'name', direction: 'asc' }, ['folder-a', 'repo-alpha', 'repo-beta', 'folder-z']],
    [{ key: 'name', direction: 'desc' }, ['folder-z', 'repo-beta', 'repo-alpha', 'folder-a']],
    [{ key: 'worker', direction: 'asc' }, ['repo-beta', 'folder-z', 'folder-a', 'repo-alpha']],
    [{ key: 'worker', direction: 'desc' }, ['repo-alpha', 'folder-a', 'folder-z', 'repo-beta']],
    [{ key: 'checkouts', direction: 'asc' }, ['repo-alpha', 'repo-beta', 'folder-a', 'folder-z']],
    [{ key: 'checkouts', direction: 'desc' }, ['repo-beta', 'repo-alpha', 'folder-z', 'folder-a']],
  ])('orders checkout and folder groups for %j', (sort, expected) => createRoot((dispose) => {
    const git = createRepoGitStore()
    const tabs = [
      row('folder-a', 'a', { workerId: 'z', workingDir: '/a' }),
      row('repo-alpha', 'b', { workerId: 'z', workingDir: '/repo/alpha', gitToplevel: '/repo/alpha' }),
      row('repo-beta', 'c', { workerId: 'a', workingDir: '/repo/beta', gitToplevel: '/repo/beta' }),
      row('folder-z', 'd', { workerId: 'a', workingDir: '/z' }),
    ]
    const workerInfoFn = (id: string) => ({
      name: id === 'a' ? 'Alpha' : 'Zulu',
      os: '',
      arch: '',
      homeDir: '',
      version: '',
      commitHash: '',
      buildTime: '',
      updatedAt: 0,
    })
    setLocationSortOrder(sort)
    const order = createWorkspaceTabOrder({ workspaceId: 'ws', repoGitStore: git, tabs, workerInfoFn })
    expect(order.tree().places.map(group => group.nodes[0]?.tab.id)).toEqual(expected)
    dispose()
  }))

  it('reads a deep forest iteratively', () => createRoot((dispose) => {
    const tabs = Array.from({ length: 5000 }, (_, i) => row(String(i), 'n', { parentTabId: i ? String(i - 1) : '' }))
    const order = createWorkspaceTabOrder({ workspaceId: 'ws', repoGitStore: createRepoGitStore(), tabs })
    expect(order.keysForTile('one')).toEqual(tabs.map(t => `1:${t.id}`))
    dispose()
  }))
})
