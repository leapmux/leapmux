import type { ResolvedPin } from '~/stores/checkoutPins.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { KEY_COLLAPSED_WORKSPACE_GROUPS, KEY_WORKSPACE_REPOSITORIES, localStorageGet, localStorageSet, resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { runTestResetHooks } from '~/lib/testResetHooks'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { setGroupsByRepository } from './workspaceListState'
import { createWorkspaceRepositories, isWorkspaceGroupCollapsed, setWorkspaceGroupCollapsed } from './workspaceRepositories'

let repoGitStore = createRepoGitStore()
const disposers: (() => void)[] = []

const tab = (id: string, over: Partial<AgentTab> = {}): Tab => ({ id, type: TabType.AGENT, workspaceId: 'ws', parentTabId: '', workerId: 'w1', ...over })
/** A tab in a checkout, as an online Worker reports it. */
const inRepo = (id: string, toplevel: string, over: Partial<AgentTab> = {}) => tab(id, { workingDir: toplevel, gitToplevel: toplevel, ...over })
const pin = (pinId: string, over: Partial<ResolvedPin> = {}): ResolvedPin => ({ pinId, workerId: 'w1', path: `/${pinId}`, state: 'ready', ...over })

function clone(toplevel: string, url: string, repositoryKey = url.toLowerCase()) {
  repoGitStore.upsert(repoKey('w1', toplevel), { workerId: 'w1', toplevel, repoRoot: toplevel, originUrl: `https://${url}.git`, repositoryKey, branch: 'main' })
}

function open(tabs: Record<string, Tab[]>, { pins = {}, linked = [], pinned = [], automations = () => ({}) }: { pins?: Record<string, ResolvedPin[]>, linked?: string[], pinned?: string[], automations?: () => Record<string, string | null> } = {}) {
  return createRoot((dispose) => {
    disposers.push(dispose)
    const [all, setAll] = createSignal(tabs)
    const repositories = createWorkspaceRepositories({
      workspaceIds: () => [...new Set([...Object.keys(all()), ...Object.keys(pins)])],
      tabsOf: id => all()[id] ?? [],
      pinsOf: id => pins[id] ?? [],
      isPinned: id => pinned.includes(id),
      automationRepository: (id) => {
        const repositoryKey = automations()[id]
        return repositoryKey === undefined ? undefined : { automationId: `automation-of-${id}`, repositoryKey }
      },
      repoGitStore,
      linkedWith: key => linked.includes(key) ? linked.filter(other => other !== key) : [],
    })
    return { repositories, setAll, groupsOf: () => Object.fromEntries(Object.keys(all()).map(id => [id, repositories.groupOf(id)])) }
  })
}

beforeEach(async () => {
  await resetBrowserStorageForTests()
  setStorageAccountForTests('user-1')
  runTestResetHooks('afterStorageAccount')
  repoGitStore = createRepoGitStore()
  setGroupsByRepository(true)
})
afterEach(() => {
  for (const dispose of disposers.splice(0))
    dispose()
})

describe('the group of a workspace', () => {
  it('comes from every tab, also a child tab and a pin', () => {
    clone('/app', 'github.com/acme/app')
    clone('/web', 'github.com/acme/web')
    const { groupsOf } = open({
      one: [inRepo('a', '/app'), tab('b', { workingDir: '/tmp/scratch' })],
      child: [inRepo('c', '/app'), inRepo('d', '/web', { parentTabId: 'c' })],
      pinned: [tab('e', { workingDir: '/notes' })],
      folder: [tab('f', { workingDir: '/notes' })],
      empty: [],
    }, { pins: { pinned: [pin('p', { repositoryKey: 'github.com/acme/web', gitToplevel: '/web', originUrl: 'https://github.com/acme/web' })] } })
    expect(groupsOf()).toEqual({
      one: 'repository:github.com/acme/app',
      child: 'several',
      pinned: 'repository:github.com/acme/web',
      folder: 'none',
      empty: 'none',
    })
  })

  it('counts linked repositories as one, under one name', () => {
    clone('/app', 'github.com/acme/app')
    clone('/moved', 'gitlab.com/acme/App', 'gitlab.com/acme/app')
    const { groupsOf, repositories } = open({ a: [inRepo('1', '/app')], b: [inRepo('2', '/moved')], both: [inRepo('3', '/app'), inRepo('4', '/moved')] }, { linked: ['gitlab.com/acme/app', 'github.com/acme/app'] })
    expect(new Set(Object.values(groupsOf()))).toEqual(new Set(['repository:github.com/acme/app']))
    expect(repositories.nameOf('github.com/acme/app')).toBe('app')
    // The filter finds the workspace by the name that the header shows.
    expect(repositories.searchableNames('b')).toEqual(['app'])
  })

  it('names two repositories with one name by their owner also', () => {
    clone('/a', 'github.com/acme/api')
    clone('/b', 'github.com/globex/api')
    clone('/c', 'github.com/acme/Web')
    const { repositories } = open({ x: [inRepo('1', '/a'), inRepo('2', '/b'), inRepo('3', '/c')] })
    expect(repositories.nameOf('github.com/acme/api')).toBe('acme/api')
    expect(repositories.nameOf('github.com/globex/api')).toBe('globex/api')
    expect(repositories.nameOf('github.com/acme/web'), 'with the spelling of its URL').toBe('Web')
    expect(repositories.searchableNames('x')).toEqual(['acme/api', 'globex/api', 'Web'])
  })

  it('is one of its own for a repository without a remote', () => {
    clone('/notes', '', '')
    const { groupsOf, repositories } = open({ tab: [inRepo('a', '/notes')], other: [inRepo('b', '/notes')] }, { pins: { pinned: [pin('p', { path: '/draft', gitToplevel: '/draft', repoRoot: '/draft', repoLabel: 'draft' })] } })
    const key = groupsOf().tab!
    expect(key).toMatch(/^repository:/)
    expect(groupsOf().other).toBe(key)
    expect(repositories.nameOf(key.replace('repository:', ''))).toBe('notes')
    expect(repositories.searchableNames('pinned')).toEqual(['draft'])
  })

  it('comes from the folder of an Automation until its workspace has a tab', () => {
    clone('/app', 'github.com/acme/app')
    const [automations, setAutomations] = createSignal<Record<string, string | null>>({ one: 'github.com/acme/web', outside: '', silent: null })
    const { groupsOf, repositories, setAll } = open({ one: [], outside: [], silent: [], user: [] }, { automations })
    expect(groupsOf()).toMatchObject({ one: 'repository:github.com/acme/web', outside: 'none', silent: 'unknown' })
    expect(repositories.nameOf('github.com/acme/web')).toBe('web')
    setAutomations({ one: null, outside: '', silent: 'github.com/acme/app' })
    expect(groupsOf(), 'the last known folder').toMatchObject({ one: 'repository:github.com/acme/web', silent: 'repository:github.com/acme/app' })
    setAll({ one: [inRepo('a', '/app')] })
    expect(groupsOf(), 'its tabs win').toEqual({ one: 'repository:github.com/acme/app' })
  })

  it('is absent while the groups are off, and nothing is stored', () => {
    setGroupsByRepository(false)
    clone('/app', 'github.com/acme/app')
    const { repositories } = open({ one: [inRepo('a', '/app')] })
    expect(repositories.enabled()).toBe(false)
    expect(repositories.searchableNames('one')).toEqual([])
    expect(localStorageGet(KEY_WORKSPACE_REPOSITORIES)).toBeUndefined()
    setGroupsByRepository(true)
    expect(repositories.groupOf('one')).toBe('repository:github.com/acme/app')
  })
})

describe('what the browser remembers', () => {
  it('keeps each workspace in its group after a reload with an offline Worker', () => {
    clone('/app', 'github.com/acme/app')
    open({ one: [inRepo('a', '/app')], folder: [tab('b', { workingDir: '/notes' })] }, { pins: { pinned: [pin('p', { repositoryKey: 'github.com/acme/web', originUrl: 'https://github.com/acme/web' })] } })
    disposers.pop()!()
    // A new page knows only the tabs, because the Worker says nothing.
    repoGitStore = createRepoGitStore()
    runTestResetHooks('afterStorageAccount')
    const { repositories, groupsOf } = open({ one: [tab('a')], folder: [tab('b')], other: [tab('c')] }, { pins: { pinned: [pin('p', { path: '', state: 'offline' })] } })
    expect(groupsOf()).toEqual({ one: 'repository:github.com/acme/app', folder: 'none', other: 'unknown' })
    expect(repositories.groupOf('pinned')).toBe('repository:github.com/acme/web')
    expect(repositories.nameOf('github.com/acme/app')).toBe('app')
  })

  it('takes over what a Worker says later', () => {
    clone('/app', 'github.com/acme/app')
    const { setAll, groupsOf } = open({ one: [tab('a')] })
    expect(groupsOf()).toEqual({ one: 'unknown' })
    setAll({ one: [inRepo('a', '/app')] })
    expect(groupsOf()).toEqual({ one: 'repository:github.com/acme/app' })
    setAll({ one: [tab('a', { workingDir: '/notes' })] })
    expect(groupsOf()).toEqual({ one: 'none' })
    setAll({ one: [tab('a')] })
    expect(groupsOf(), 'the last known folder').toEqual({ one: 'none' })
  })

  it('knows no repository while the state of a checkout did not load', () => {
    const { groupsOf } = open({ one: [inRepo('a', '/app')] })
    expect(groupsOf()).toEqual({ one: 'unknown' })
    clone('/app', 'github.com/acme/app')
    expect(groupsOf()).toEqual({ one: 'repository:github.com/acme/app' })
  })

  it('ignores a damaged value', () => {
    localStorageSet(KEY_WORKSPACE_REPOSITORIES, [['a', 'github.com/acme/app', 'github.com/acme/app'], ['b', 5], 'c', [], ['d']] as never)
    runTestResetHooks('afterStorageAccount')
    const { groupsOf } = open({ a: [tab('a')], b: [tab('b')], c: [tab('c')], d: [tab('d')] })
    expect(groupsOf()).toEqual({ a: 'repository:github.com/acme/app', b: 'unknown', c: 'unknown', d: 'none' })
  })

  it('keeps at most 1000 tabs, and always those of the open workspaces', () => {
    clone('/app', 'github.com/acme/app')
    const { setAll } = open({ first: [inRepo('first', '/app')] })
    setAll({ first: [inRepo('first', '/app')], many: Array.from({ length: 1005 }, (_, i) => inRepo(`t${i}`, '/app')) })
    const ids = () => (localStorageGet(KEY_WORKSPACE_REPOSITORIES) as string[][]).map(([id]) => id)
    expect(ids()).toHaveLength(1006)
    setAll({ first: [inRepo('first', '/app')], next: [inRepo('next', '/app')] })
    expect(ids()).toHaveLength(1000)
    expect(ids()).toEqual(expect.arrayContaining(['first', 'next']))
  })
})

describe('the closed groups', () => {
  it('stand in the browser, and open for a workspace', () => {
    clone('/app', 'github.com/acme/app')
    const { repositories } = open({ one: [inRepo('a', '/app')] })
    setWorkspaceGroupCollapsed('repository:github.com/acme/app', true)
    setWorkspaceGroupCollapsed('none', true)
    expect(localStorageGet(KEY_COLLAPSED_WORKSPACE_GROUPS)).toEqual(['repository:github.com/acme/app', 'none'])
    repositories.reveal('one')
    repositories.reveal('gone')
    expect(isWorkspaceGroupCollapsed('repository:github.com/acme/app')).toBe(false)
    expect(isWorkspaceGroupCollapsed('none')).toBe(true)
  })

  it('stay closed for a pinned workspace, which stands above them', () => {
    clone('/app', 'github.com/acme/app')
    const { repositories } = open({ one: [inRepo('a', '/app')] }, { pinned: ['one'] })
    setWorkspaceGroupCollapsed('repository:github.com/acme/app', true)
    repositories.reveal('one')
    expect(isWorkspaceGroupCollapsed('repository:github.com/acme/app')).toBe(true)
  })
})

// The page "Encryption and Data" promises 30 days without use for everything that says which repositories a user has.
describe('how long the browser keeps the repositories', () => {
  const DAY_MS = 24 * 60 * 60 * 1000
  const KEYS = [KEY_COLLAPSED_WORKSPACE_GROUPS, KEY_WORKSPACE_REPOSITORIES] as const
  const stored = () => KEYS.map(key => localStorageGet(key) !== undefined)

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    clone('/app', 'github.com/acme/app')
    open({ one: [inRepo('a', '/app')] })
    setWorkspaceGroupCollapsed('none', true)
    expect(stored()).toEqual([true, true])
  })
  afterEach(() => vi.useRealTimers())

  it('is 30 days without use', () => {
    vi.setSystemTime(Date.now() + 30 * DAY_MS)
    expect(stored()).toEqual([false, false])
  })

  it('starts again with each new page', () => {
    for (let week = 0; week < 10; week++) {
      vi.setSystemTime(Date.now() + 7 * DAY_MS)
      runTestResetHooks('afterStorageAccount')
      expect(isWorkspaceGroupCollapsed('none')).toBe(true)
      expect(open({ one: [tab('a')] }).groupsOf()).toEqual({ one: 'repository:github.com/acme/app' })
    }
  })

  it('starts again while one page stays open', () => {
    const { setAll } = open({ one: [inRepo('a', '/app')] })
    for (let week = 0; week < 10; week++) {
      vi.setSystemTime(Date.now() + 7 * DAY_MS)
      setAll({ one: [inRepo('a', '/app')] })
      expect(isWorkspaceGroupCollapsed('none')).toBe(true)
    }
    vi.setSystemTime(Date.now() + 29 * DAY_MS)
    expect(stored()).toEqual([true, true])
  })
})
