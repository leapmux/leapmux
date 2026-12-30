import type { CheckoutPlace, DirectoryPlace, PendingPlace, PendingReason, PlaceGroup, ScratchPlace, TabTree, ViewersPlace } from './workspaceTabTree.model'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { AgentTab, ArtifactTab, BrowserTab, FileTab, ImageTab, Tab, TerminalTab } from '~/stores/tab.types'
import { beforeEach, describe, expect, it } from 'vitest'
import { AgentProvider, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabKey } from '~/stores/tab.helpers'
import { checkoutPlaceKey, formatGitOriginUrl } from './branchKeys'
import {
  anyTabHasNotification,
  buildBranchRef,
  buildTree,
  childContextFor,
  mergedPlace,
  nestSubagentTabs,
  NO_BRANCH_LABEL,
  sumDiffStatsFromTabs,
  tabBuildKey,
  tabChildCounts,
  workerProjectionsEqual,
  workspacePlaceText,
} from './workspaceTabTree.model'

let repoGitStore = createRepoGitStore()

beforeEach(() => {
  repoGitStore = createRepoGitStore()
})

function seedRepo(
  workerId: string,
  toplevel: string,
  git: {
    branch?: string
    originUrl?: string
    repoRoot?: string
    isWorktree?: boolean
    diffAdded?: number
    diffDeleted?: number
    diffUntracked?: number
  } = {},
) {
  repoGitStore.upsert(repoKey(workerId, toplevel), {
    workerId,
    toplevel,
    repoRoot: git.repoRoot ?? '',
    branch: git.branch ?? '',
    originUrl: git.originUrl ?? '',
    repositoryKey: formatGitOriginUrl(git.originUrl ?? '').toLowerCase(),
    isWorktree: git.isWorktree ?? false,
    diffAdded: git.diffAdded ?? 0,
    diffDeleted: git.diffDeleted ?? 0,
    diffUntracked: git.diffUntracked ?? 0,
  })
}

function makeAgent(overrides: Partial<AgentTab> & { id: string }): AgentTab {
  return {
    type: TabType.AGENT,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: 'n',
    parentTabId: '',
    ...overrides,
  }
}

function makeTerminal(overrides: Partial<TerminalTab> & { id: string }): TerminalTab {
  return {
    type: TabType.TERMINAL,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: 'n',
    parentTabId: '',
    ...overrides,
  }
}

function makeFile(overrides: Partial<FileTab> & { id: string }): FileTab {
  return {
    type: TabType.FILE,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: 'n',
    parentTabId: '',
    ...overrides,
  }
}

function makeImage(overrides: Partial<ImageTab> & { id: string }): ImageTab {
  return {
    type: TabType.IMAGE,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: 'n',
    parentTabId: '',
    ...overrides,
  }
}

function makeArtifact(overrides: Partial<ArtifactTab> & { id: string }): ArtifactTab {
  return {
    type: TabType.ARTIFACT,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: 'n',
    parentTabId: '',
    ...overrides,
  }
}

function makeBrowser(overrides: Partial<BrowserTab> & { id: string }): BrowserTab {
  return {
    type: TabType.BROWSER,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: 'n',
    parentTabId: '',
    ...overrides,
  }
}

function checkoutsOf(tree: TabTree): CheckoutPlace[] {
  return tree.places.filter((p): p is CheckoutPlace => p.kind === 'checkout')
}

function directoriesOf(tree: TabTree): DirectoryPlace[] {
  return tree.places.filter((p): p is DirectoryPlace => p.kind === 'directory')
}

function viewersOf(tree: TabTree): ViewersPlace[] {
  return tree.places.filter((p): p is ViewersPlace => p.kind === 'viewers')
}

function pendingsOf(tree: TabTree): PendingPlace[] {
  return tree.places.filter((p): p is PendingPlace => p.kind === 'pending')
}

function makeWorkerInfo(overrides: Partial<WorkerInfo>): WorkerInfo {
  return {
    name: 'devbox',
    os: 'linux',
    arch: 'amd64',
    homeDir: '/home/dev',
    version: '1.0.0',
    commitHash: 'abc1234',
    buildTime: '2026-01-01T00:00:00Z',
    updatedAt: 1,
    ...overrides,
  }
}

describe('buildTree (Unified Flat-Place Tree)', () => {
  it('returns an empty tree for empty input', () => {
    const tree = buildTree([], repoGitStore)
    expect(tree.places).toEqual([])
    expect(tree.roots).toEqual([])
  })

  it('orders Places as checkout -> directory -> viewers -> pending', () => {
    seedRepo('w1', '/home/dev/repo-a', {
      originUrl: 'git@github.com:org/repo-a.git',
      branch: 'main',
    })
    const tabs: Tab[] = [
      makeAgent({ id: 'pending-1', workerId: 'w1' }),
      makeArtifact({ id: 'art-1', workerId: 'w1', title: 'Report' }),
      makeTerminal({ id: 'dir-1', workerId: 'w1', workingDir: '/home/dev/notes' }),
      makeAgent({ id: 'git-1', workerId: 'w1', gitToplevel: '/home/dev/repo-a' }),
    ]
    const tree = buildTree(tabs, repoGitStore, ['tile-1'], () => makeWorkerInfo({}))
    expect(tree.places.map((p: PlaceGroup) => p.kind)).toEqual([
      'checkout',
      'directory',
      'viewers',
      'pending',
    ])
    expect(checkoutsOf(tree)[0]?.displayLabel).toBe('repo-a · main')
    expect(directoriesOf(tree)[0]?.displayLabel).toBe('~/notes')
    expect(viewersOf(tree)[0]?.displayLabel).toBe('Viewers')
    expect(pendingsOf(tree)[0]?.displayLabel).toBe('Pending')
  })

  it('uses stable checkoutPlaceKey independent of branchName across branch switches', () => {
    seedRepo('w1', '/repo', {
      originUrl: 'https://github.com/org/app.git',
      branch: 'main',
    })
    const tab = makeAgent({ id: 'a1', workerId: 'w1', gitToplevel: '/repo' })
    const before = checkoutsOf(buildTree([tab], repoGitStore))[0]!

    seedRepo('w1', '/repo', {
      originUrl: 'https://github.com/org/app.git',
      branch: 'feat/flat-places',
    })
    const after = checkoutsOf(buildTree([tab], repoGitStore))[0]!

    expect(before.key).toBe(checkoutPlaceKey('w1', '/repo'))
    expect(after.key).toBe(before.key)
    expect(before.displayLabel).toBe('app · main')
    expect(after.displayLabel).toBe('app · feat/flat-places')
  })

  it('disambiguates colliding short repo names and same-branch clones across workers/paths', () => {
    seedRepo('w1', '/a/app', { originUrl: 'https://github.com/org-a/app.git', branch: 'main' })
    seedRepo('w1', '/b/app', { originUrl: 'https://github.com/org-b/app.git', branch: 'main' })
    seedRepo('w2', '/a/app', { originUrl: 'https://github.com/org-a/app.git', branch: 'main' })

    const infoByWorker: Record<string, WorkerInfo> = {
      w1: makeWorkerInfo({ name: 'laptop', homeDir: '/a' }),
      w2: makeWorkerInfo({ name: 'server', homeDir: '/a' }),
    }
    const tabs: Tab[] = [
      makeAgent({ id: 't1', workerId: 'w1', gitToplevel: '/a/app' }),
      makeAgent({ id: 't2', workerId: 'w1', gitToplevel: '/b/app' }),
      makeAgent({ id: 't3', workerId: 'w2', gitToplevel: '/a/app' }),
    ]
    const places = checkoutsOf(buildTree(tabs, repoGitStore, undefined, id => infoByWorker[id] ?? null))
    expect(places.map(p => p.displayLabel)).toEqual([
      'org-a/app · main',
      'org-a/app · main',
      'org-b/app · main',
    ])
    expect(places.map(p => p.workerLabel)).toEqual([
      'laptop',
      'server',
      '',
    ])
  })

  it('orders remotes before local repos and unborn HEAD after named branches', () => {
    seedRepo('w1', '/local-z', { branch: 'main' })
    seedRepo('w1', '/remote-main', { originUrl: 'https://github.com/org/zeta.git', branch: 'main' })
    seedRepo('w1', '/remote-unborn', { originUrl: 'https://github.com/org/zeta.git', branch: '' })

    const tabs: Tab[] = [
      makeAgent({ id: 'l1', workerId: 'w1', gitToplevel: '/local-z' }),
      makeAgent({ id: 'u1', workerId: 'w1', gitToplevel: '/remote-unborn' }),
      makeAgent({ id: 'r1', workerId: 'w1', gitToplevel: '/remote-main' }),
    ]
    const places = checkoutsOf(buildTree(tabs, repoGitStore))
    expect(places.map(p => [p.displayLabel, p.branchName])).toEqual([
      ['zeta · main', 'main'],
      [`zeta · ${NO_BRANCH_LABEL}`, null],
      ['local-z · main', 'main'],
    ])
  })

  it('keeps cross-repo children under their root without creating a ghost checkout Place', () => {
    seedRepo('w1', '/repo-a', { originUrl: 'https://github.com/org/repo-a.git', branch: 'main', diffAdded: 10 })
    seedRepo('w1', '/repo-b', { originUrl: 'https://github.com/org/repo-b.git', branch: 'feat', diffAdded: 3 })

    const root = makeAgent({
      id: 'a1',
      workerId: 'w1',
      gitToplevel: '/repo-a',
      position: 'a',
    })
    const child = makeTerminal({
      id: 't2',
      workerId: 'w1',
      gitToplevel: '/repo-b',
      parentTabId: 'a1',
      position: 'b',
    })
    const tree = buildTree([root, child], repoGitStore)

    expect(checkoutsOf(tree)).toHaveLength(1)
    expect(checkoutsOf(tree)[0]?.gitToplevel).toBe('/repo-a')
    expect(checkoutsOf(tree)[0]?.nodes).toHaveLength(1)
    expect(checkoutsOf(tree)[0]?.nodes[0]?.children.map(c => c.tab.id)).toEqual(['t2'])

    // Structured pill captures repo-b checkout context for the child.
    const pill = childContextFor(child, root, repoGitStore)
    expect(pill).toMatchObject({
      kind: 'checkout',
      gitToplevel: '/repo-b',
      branchName: 'feat',
      displayLabel: 'repo-b · feat',
      diffAdded: 3,
    })

    // buildBranchRef still finds the cross-repo child when targeting repo-b!
    const ref = buildBranchRef('ws-1', {
      workerId: 'w1',
      gitToplevel: '/repo-b',
      isWorktree: false,
      branchName: 'feat',
    }, [root, child], repoGitStore)
    expect(ref.tabs.map(t => t.id)).toEqual(['t2'])

    // Workspace diff stats sum both repo-a and repo-b.
    expect(sumDiffStatsFromTabs([root, child], repoGitStore)).toEqual({
      added: 13,
      deleted: 0,
      untracked: 0,
    })
  })

  it('anchors non-git terminals to shellStartDir so cd does not move them out of their DirectoryPlace', () => {
    const term = makeTerminal({
      id: 't1',
      workerId: 'w1',
      shellStartDir: '/home/dev/notes',
      workingDir: '/tmp/somewhere-else',
    })
    const file = makeFile({
      id: 'f1',
      workerId: 'w1',
      filePath: '/home/dev/notes/todo.md',
    })
    const tree = buildTree([term, file], repoGitStore, undefined, () => makeWorkerInfo({}))
    const dirs = directoriesOf(tree)
    expect(dirs).toHaveLength(1)
    expect(dirs[0]?.dir).toBe('/home/dev/notes')
    expect(dirs[0]?.displayLabel).toBe('~/notes')
    expect(dirs[0]?.nodes.map(n => n.tab.id)).toEqual(['f1', 't1'])
  })

  it('compacts deep non-git directory labels and disambiguates colliding leaf names', () => {
    const a = makeTerminal({ id: 't1', workerId: 'w1', shellStartDir: '/var/data/alpha/notes' })
    const b = makeTerminal({ id: 't2', workerId: 'w1', shellStartDir: '/var/data/beta/notes' })
    const c = makeTerminal({ id: 't3', workerId: 'w1', shellStartDir: '/var/data/gamma/scratch' })

    const tree = buildTree([a, b, c], repoGitStore, undefined, () => makeWorkerInfo({}))
    const dirs = directoriesOf(tree)
    expect(dirs.map(d => d.displayLabel)).toEqual([
      '…/alpha/notes',
      '…/beta/notes',
      '…/scratch',
    ])
  })

  it('labels a local linked worktree with its shared main repo name rather than the worktree folder name', () => {
    seedRepo('w1', '/work/leapmux', { repoRoot: '/work/leapmux', branch: 'main' })
    seedRepo('w1', '/work/leapmux-hotfix', { repoRoot: '/work/leapmux', branch: 'hotfix-auth', isWorktree: true })
    const mainTab = makeAgent({ id: 'a1', workerId: 'w1', gitToplevel: '/work/leapmux' })
    const wtTab = makeTerminal({ id: 't1', workerId: 'w1', gitToplevel: '/work/leapmux-hotfix' })

    const places = checkoutsOf(buildTree([mainTab, wtTab], repoGitStore))
    expect(places.map(p => p.displayLabel)).toEqual([
      'leapmux · hotfix-auth',
      'leapmux · main',
    ])
  })

  it('disambiguates deep directories incrementally to the first differing ancestor', () => {
    const a = makeTerminal({ id: 't1', workerId: 'w1', shellStartDir: '/mnt/a/shared/notes' })
    const b = makeTerminal({ id: 't2', workerId: 'w1', shellStartDir: '/mnt/b/shared/notes' })

    const dirs = directoriesOf(buildTree([a, b], repoGitStore, undefined, () => makeWorkerInfo({})))
    expect(dirs.map(d => d.displayLabel)).toEqual([
      '…/a/shared/notes',
      '…/b/shared/notes',
    ])
  })

  it('disambiguates cross-host repos, nested GitLab groups, and duplicate checkout toplevels incrementally', () => {
    seedRepo('w1', '/work/gh-app', { originUrl: 'https://github.com/org/app.git', branch: 'main' })
    seedRepo('w1', '/work/gl-app', { originUrl: 'https://gitlab.com/org/app.git', branch: 'main' })
    seedRepo('w1', '/work/clone-1/svc', { originUrl: 'https://gitlab.com/team/sub-a/svc.git', branch: 'main' })
    seedRepo('w1', '/work/clone-2/svc', { originUrl: 'https://gitlab.com/team/sub-a/svc.git', branch: 'main' })
    seedRepo('w1', '/work/sub-b/svc', { originUrl: 'https://gitlab.com/team/sub-b/svc.git', branch: 'main' })

    const tabs: Tab[] = [
      makeAgent({ id: 'a1', workerId: 'w1', gitToplevel: '/work/gh-app' }),
      makeAgent({ id: 'a2', workerId: 'w1', gitToplevel: '/work/gl-app' }),
      makeAgent({ id: 'a3', workerId: 'w1', gitToplevel: '/work/clone-1/svc' }),
      makeAgent({ id: 'a4', workerId: 'w1', gitToplevel: '/work/clone-2/svc' }),
      makeAgent({ id: 'a5', workerId: 'w1', gitToplevel: '/work/sub-b/svc' }),
    ]
    const places = checkoutsOf(buildTree(tabs, repoGitStore, undefined, () => makeWorkerInfo({})))
    expect(places.map(p => p.displayLabel)).toEqual([
      'github.com/org/app · main',
      'gitlab.com/org/app · main',
      'sub-a/svc · main (…/clone-1/svc)',
      'sub-a/svc · main (…/clone-2/svc)',
      'sub-b/svc · main',
    ])
  })

  it('compacts deep non-git directory pills on child tabs and invalidates tabBuildKey when repoRoot arrives', () => {
    seedRepo('w1', '/work/app-wt', { branch: 'hotfix', isWorktree: true })
    const parent = makeAgent({ id: 'p1', workerId: 'w1', gitToplevel: '/work/app-wt' })
    const child = makeTerminal({
      id: 'c1',
      workerId: 'w1',
      parentTabId: 'p1',
      shellStartDir: '/private/tmp/run-1/scratch',
    })

    const beforeKey = tabBuildKey(parent, repoGitStore)
    seedRepo('w1', '/work/app-wt', { branch: 'hotfix', repoRoot: '/work/app', isWorktree: true })
    const afterKey = tabBuildKey(parent, repoGitStore)
    expect(afterKey).not.toBe(beforeKey)

    expect(childContextFor(child, parent, repoGitStore, () => makeWorkerInfo({}))).toMatchObject({
      kind: 'directory',
      displayLabel: '…/scratch',
    })
  })

  it('uses fixed Viewers title and pins Artifacts Library first inside ViewersPlace', () => {
    const art = makeArtifact({
      id: 'art-1',
      workerId: 'w1',
      title: 'Report',
      position: 'a',
    })
    const img = makeImage({
      id: 'img-1',
      workerId: 'w1',
      title: 'Screenshot',
      position: 'b',
    })
    const lib: Tab = {
      id: 'lib-1',
      type: TabType.ARTIFACTS,
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo',
      position: 'z',
    }

    expect(viewersOf(buildTree([art], repoGitStore))[0]?.displayLabel).toBe('Viewers')
    expect(viewersOf(buildTree([img], repoGitStore))[0]?.displayLabel).toBe('Viewers')
    const combined = buildTree([art, img, lib], repoGitStore)
    const viewers = viewersOf(combined)
    expect(viewers).toHaveLength(1)
    expect(viewers[0]?.displayLabel).toBe('Viewers')
    // ARTIFACTS tab must not leak into DirectoryPlace despite carrying workingDir, and pins first.
    expect(combined.places.filter(p => p.kind === 'directory')).toHaveLength(0)
    expect(viewers[0]?.nodes.map(n => n.tab.id)).toEqual(['lib-1', 'art-1', 'img-1'])
  })

  it('places live Browser tabs without a workingDir in Viewers while keeping directory and checkout Browser tabs in their places', () => {
    seedRepo('w1', '/home/dev/repo-a', {
      originUrl: 'git@github.com:org/repo-a.git',
      branch: 'main',
    })
    const gitBrowser: Tab = {
      type: TabType.BROWSER,
      id: 'b-git',
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      position: 'a',
      parentTabId: '',
      workerId: 'w1',
      workingDir: '/home/dev/repo-a',
      gitToplevel: '/home/dev/repo-a',
      url: 'http://localhost:5173',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: 'w1',
      offline: false,
    }
    const dirBrowser: Tab = {
      type: TabType.BROWSER,
      id: 'b-dir',
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      position: 'b',
      parentTabId: '',
      workerId: 'w1',
      workingDir: '/home/dev/notes',
      url: 'http://localhost:3000',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: 'w1',
      offline: false,
    }
    const emptyDirBrowser: Tab = {
      type: TabType.BROWSER,
      id: 'b-viewer',
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      position: 'c',
      parentTabId: '',
      workerId: 'w1',
      workingDir: '',
      url: 'http://doc-1.doc.leapmux.invalid/index.html',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: 'w1',
      offline: true,
    }
    const offlineWorkerBrowser: Tab = {
      type: TabType.BROWSER,
      id: 'b-offline-worker',
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      position: 'd',
      parentTabId: '',
      workerId: 'w-off',
      workingDir: '',
      url: 'about:blank',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: 'w-off',
      offline: false,
    }

    const tree = buildTree(
      [
        gitBrowser,
        dirBrowser,
        emptyDirBrowser,
        offlineWorkerBrowser,
      ],
      repoGitStore,
      ['tile-1'],
      id => makeWorkerInfo({
        name: id === 'w-off'
          ? 'gpu-box'
          : 'dev',
      }),
      id => (id === 'w-off'
        ? 'offline'
        : 'loading'),
    )

    expect(checkoutsOf(tree).map(p => p.nodes.map(n => n.tab.id))).toEqual([
      ['b-git'],
    ])
    expect(directoriesOf(tree).map(p => p.nodes.map(n => n.tab.id))).toEqual([
      ['b-dir'],
    ])
    expect(viewersOf(tree).map(p => p.nodes.map(n => n.tab.id))).toEqual([
      ['b-viewer'],
    ])
    expect(pendingsOf(tree)).toHaveLength(1)
    expect(pendingsOf(tree)[0]).toMatchObject({
      reason: 'offline',
      displayLabel: 'Offline (gpu-box)',
    })
    expect(pendingsOf(tree)[0]?.nodes.map(n => n.tab.id)).toEqual(['b-offline-worker'])
  })

  it('keeps an unhydrated online Browser tab in Pending until its payload arrives', () => {
    const unhydratedBrowser: Tab = {
      type: TabType.BROWSER,
      id: 'b-unhydrated',
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      position: 'a',
      parentTabId: '',
      workerId: 'w1',
      url: '',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: '',
      offline: false,
    }
    const tree = buildTree(
      [unhydratedBrowser],
      repoGitStore,
      ['tile-1'],
      () => makeWorkerInfo({ name: 'dev' }),
      () => 'loading',
    )
    expect(viewersOf(tree)).toHaveLength(0)
    expect(pendingsOf(tree)).toHaveLength(1)
    expect(pendingsOf(tree)[0]?.reason).toBe('loading')
    expect(pendingsOf(tree)[0]?.nodes.map(n => n.tab.id)).toEqual(['b-unhydrated'])
  })

  it('labels offline pending places with the worker name when worker is known offline', () => {
    const tab = makeAgent({ id: 'a-off', workerId: 'w-off' })
    const tree = buildTree(
      [tab],
      repoGitStore,
      undefined,
      () => makeWorkerInfo({ name: 'gpu-box' }),
      id => (id === 'w-off'
        ? 'offline'
        : 'loading'),
    )
    expect(pendingsOf(tree)[0]).toMatchObject({
      reason: 'offline',
      displayLabel: 'Offline (gpu-box)',
    })
  })

  it('sorts root tabs by tileOrder then position then id', () => {
    seedRepo('w1', '/repo', { originUrl: 'https://github.com/org/repo.git', branch: 'main' })
    const tabs: Tab[] = [
      makeAgent({
        id: 'b',
        workerId: 'w1',
        gitToplevel: '/repo',
        tileId: 'tile-2',
        position: 'a',
      }),
      makeAgent({
        id: 'c',
        workerId: 'w1',
        gitToplevel: '/repo',
        tileId: 'tile-1',
        position: 'z',
      }),
      makeAgent({
        id: 'a',
        workerId: 'w1',
        gitToplevel: '/repo',
        tileId: 'tile-1',
        position: 'a',
      }),
    ]
    const place = checkoutsOf(buildTree(tabs, repoGitStore, ['tile-1', 'tile-2']))[0]!
    expect(place.nodes.map(n => n.tab.id)).toEqual(['a', 'c', 'b'])
  })
})

describe('tabChildCounts', () => {
  it('counts direct children across tiles and uses native parents once known', () => {
    const root = makeAgent({ id: 'root' })
    const child = makeTerminal({ id: 'shell', parentTabId: 'root', tileId: 'other-tile' })
    const native = makeAgent({ id: 'nested', nativeRootAgentId: 'root' })
    const grandchild = makeAgent({ id: 'deep', parentAgentId: 'nested', nativeRootAgentId: 'root' })
    expect(tabChildCounts([grandchild, native, child, root])).toEqual({
      [tabKey(root)]: 2,
      [tabKey(native)]: 1,
    })
  })

  it('excludes cycles, absent parents and tabs in other workspaces', () => {
    expect(tabChildCounts([])).toEqual({})
    expect(tabChildCounts([
      makeAgent({ id: 'a', parentTabId: 'b' }),
      makeAgent({ id: 'b', parentTabId: 'a' }),
      makeTerminal({ id: 'x', parentTabId: 'a', workspaceId: 'other' }),
      makeTerminal({ id: 'orphan', parentTabId: 'gone' }),
    ])).toEqual({})
  })
})

describe('scratch places', () => {
  const FOLDER = '/data/scratch/V1StGXR8Z5jdHi6B'
  const scratchOf = (tree: TabTree) => tree.places.filter((p): p is ScratchPlace => p.kind === 'scratch')
  const shape = (tree: TabTree) => tree.places.map(p => [p.kind, p.nodes.map(n => n.tab.id)])

  it('puts an agent and a terminal of one scratch folder in one place, whichever tab knows the scratch ID', () => {
    const agent = makeAgent({ id: 'a', workerId: 'w1', workingDir: FOLDER, scratchId: 's1' })
    const own = makeTerminal({ id: 't', workerId: 'w1', workingDir: FOLDER, scratchId: 's1' })
    // It opened in the folder later, so it is no scratch terminal of its own.
    const later = makeTerminal({ id: 'u', workerId: 'w1', workingDir: FOLDER, shellStartDir: FOLDER })
    const file = makeFile({ id: 'f', workerId: 'w1', filePath: `${FOLDER}/data.csv` })
    expect(shape(buildTree([agent, own, later, file], repoGitStore))).toEqual([['scratch', ['a', 'f', 't', 'u']]])
    expect(shape(buildTree([own, later], repoGitStore))).toEqual([['scratch', ['t', 'u']]])
    // No tab of the folder says that it is one.
    expect(shape(buildTree([later, file], repoGitStore))).toEqual([['directory', ['f', 'u']]])
  })

  it('makes the place a checkout after `git init`', () => {
    seedRepo('w1', FOLDER, { branch: 'main' })
    const agent = makeAgent({ id: 'a', workerId: 'w1', workingDir: FOLDER, scratchId: 's1', gitToplevel: FOLDER })
    const terminal = makeTerminal({ id: 't', workerId: 'w1', workingDir: FOLDER, scratchId: 's1', gitToplevel: FOLDER })
    expect(shape(buildTree([agent, terminal], repoGitStore))).toEqual([['checkout', ['a', 't']]])
  })

  it('separates two scratch folders and two Workers', () => {
    const other = '/data/scratch/q9uJ0kT4mWcYx7Pa'
    const tree = buildTree([
      makeAgent({ id: 'a', workerId: 'w1', workingDir: FOLDER, scratchId: 's1' }),
      makeAgent({ id: 'b', workerId: 'w1', workingDir: other, scratchId: 's2' }),
      makeAgent({ id: 'c', workerId: 'w2', workingDir: FOLDER, scratchId: 's1' }),
    ], repoGitStore, undefined, id => makeWorkerInfo({ name: id === 'w1' ? 'imac' : 'gpu' }))
    expect(scratchOf(tree).map(p => [p.displayLabel, p.dir])).toEqual([
      ['Scratch · gpu', FOLDER],
      ['Scratch · imac (q9uJ0k)', other],
      ['Scratch · imac (V1StGX)', FOLDER],
    ])
    expect(new Set(tree.places.map(p => p.key)).size).toBe(3)
  })

  it('waits as pending until the folder of the tab is known', () => {
    expect(shape(buildTree([makeAgent({ id: 'a', workerId: 'w1', scratchId: 's1' })], repoGitStore))).toEqual([['pending', ['a']]])
  })
})

describe('mergedPlace', () => {
  const agent = (id: string, workingDir: string, over: Partial<AgentTab> = {}) => makeAgent({ id, workerId: 'w1', workingDir, ...over })
  const mergedOf = (...tabs: Tab[]) => mergedPlace(buildTree(tabs, repoGitStore))

  it('is the only checkout, folder, or scratch folder of a workspace', () => {
    seedRepo('w1', '/repo', { branch: 'main' })
    expect(mergedOf(agent('a', '/repo', { gitToplevel: '/repo' }), agent('b', '/repo/sub', { gitToplevel: '/repo' }))?.kind).toBe('checkout')
    expect(mergedOf(agent('a', '/notes'))?.kind).toBe('directory')
    expect(mergedOf(agent('a', '/data/scratch/x', { scratchId: 'x' }))?.kind).toBe('scratch')
  })

  it('is absent for no place, for two places, and for a place that is no folder', () => {
    expect(mergedOf()).toBeUndefined()
    expect(mergedOf(agent('a', '/notes'), agent('b', '/other'))).toBeUndefined()
    expect(mergedOf(agent('a', '/notes'), makeArtifact({ id: 'v' }))).toBeUndefined()
    expect(mergedOf(makeArtifact({ id: 'v' }))).toBeUndefined()
    expect(mergedOf(makeAgent({ id: 'p', workerId: 'w1' }))).toBeUndefined()
  })
})

describe('workspacePlaceText', () => {
  const agent = (workingDir: string, over: Partial<AgentTab> = {}) => makeAgent({ id: workingDir, workerId: 'w1', workingDir, ...over })
  const placeOf = (title: string, ...tabs: Tab[]) => workspacePlaceText(buildTree(tabs, repoGitStore), title)
  const checkout = agent('/repo', { gitToplevel: '/repo' })
  const scratch = agent('/data/scratch/V1StGXR8', { scratchId: 'V1StGXR8' })

  it.each<[string, Tab, string]>([
    ['the branch of a checkout', checkout, 'feat/pkce'],
    ['the label of a folder', agent('/home/dev/meeting-notes'), '…/meeting-notes'],
    ['the label of a folder on Windows', agent('C:\\dev\\meeting-notes'), '…\\meeting-notes'],
    ['a scratch folder without its random name', scratch, 'Scratch'],
  ])('is %s, unless the title says the same', (_label, tab, text) => {
    seedRepo('w1', '/repo', { branch: 'feat/pkce' })
    expect(placeOf('Notes', tab)).toBe(text)
    expect(placeOf(`${text} again`, tab)).toBe(text)
    expect(placeOf(text, tab)).toBeUndefined()
  })

  it('is absent when only the name of the folder is the title', () => {
    expect(placeOf('meeting-notes', agent('/home/dev/meeting-notes'))).toBeUndefined()
    expect(placeOf('meeting-notes', agent('C:\\dev\\meeting-notes'))).toBeUndefined()
    expect(placeOf('notes', agent('/home/dev/meeting-notes'))).toBe('…/meeting-notes')
    // The folder of a checkout is not what the row shows, so its name does not count.
    seedRepo('w1', '/repo', { branch: 'main' })
    expect(placeOf('repo', checkout)).toBe('main')
  })

  it('says that a checkout has no branch', () => {
    seedRepo('w1', '/repo')
    expect(placeOf('Notes', checkout)).toBe(NO_BRANCH_LABEL)
  })

  it('is absent without a single place', () => {
    seedRepo('w1', '/repo', { branch: 'main' })
    expect(placeOf('Notes')).toBeUndefined()
    expect(placeOf('Notes', checkout, scratch)).toBeUndefined()
    expect(placeOf('Notes', makeArtifact({ id: 'v' }))).toBeUndefined()
  })
})

describe('nestSubagentTabs', () => {
  it('nests native subagents via nativeRootAgentId before parentAgentId hydrates', () => {
    const root = makeAgent({ id: 'root', parentTabId: '' })
    const preHydratedSub = makeAgent({
      id: 'sub-1',
      parentTabId: undefined,
      nativeRootAgentId: 'root',
    })
    const roots = nestSubagentTabs([preHydratedSub, root])
    expect(roots).toHaveLength(1)
    expect(roots[0]?.tab.id).toBe('root')
    expect(roots[0]?.children.map(c => c.tab.id)).toEqual(['sub-1'])
  })

  it('breaks parent cycles defensively without dropping nodes', () => {
    const a = makeAgent({ id: 'a', parentTabId: 'b' })
    const b = makeAgent({ id: 'b', parentTabId: 'a' })
    const roots = nestSubagentTabs([a, b])
    expect(roots.map(r => r.tab.id)).toEqual(['a', 'b'])
  })

  it('handles empty input, self-parent links, absent parents, multi-level nesting, and same-id terminal isolation', () => {
    expect(nestSubagentTabs([])).toEqual([])

    const selfLoop = makeAgent({ id: 'self', parentTabId: 'self' })
    expect(nestSubagentTabs([selfLoop]).map(r => r.tab.id)).toEqual(['self'])

    const orphan = makeAgent({ id: 'orphan', parentAgentId: 'missing' })
    expect(nestSubagentTabs([orphan]).map(r => r.tab.id)).toEqual(['orphan'])

    const grandparent = makeAgent({ id: 'gp', parentTabId: '' })
    const parent = makeAgent({ id: 'p', parentAgentId: 'gp' })
    const child = makeAgent({ id: 'c', parentAgentId: 'p' })
    const nested = nestSubagentTabs([child, parent, grandparent])
    expect(nested).toHaveLength(1)
    expect(nested[0]?.tab.id).toBe('gp')
    expect(nested[0]?.children[0]?.tab.id).toBe('p')
    expect(nested[0]?.children[0]?.children[0]?.tab.id).toBe('c')

    // A subagent must not adopt a terminal sharing its parent's ID.
    const sameIdTerm = makeTerminal({ id: 'shared-id' })
    const subForAgent = makeAgent({ id: 'sub-x', parentAgentId: 'shared-id' })
    const isolated = nestSubagentTabs([sameIdTerm, subForAgent])
    expect(isolated.map(r => r.tab.id)).toEqual(['shared-id', 'sub-x'])
  })
})

describe('sumDiffStatsFromTabs', () => {
  it('returns all-zero on empty input and skips non-git tabs', () => {
    expect(sumDiffStatsFromTabs([], repoGitStore)).toEqual({ added: 0, deleted: 0, untracked: 0 })
    const plain = makeTerminal({ id: 't-plain', workerId: 'w1', shellStartDir: '/tmp/notes' })
    expect(sumDiffStatsFromTabs([plain], repoGitStore)).toEqual({ added: 0, deleted: 0, untracked: 0 })
  })

  it('deduplicates tabs sharing the same checkout while summing distinct checkouts and workers', () => {
    seedRepo('w1', '/repo-a', {
      originUrl: 'https://github.com/org/a.git',
      branch: 'main',
      diffAdded: 4,
      diffDeleted: 2,
      diffUntracked: 1,
    })
    seedRepo('w1', '/repo-a-wt', {
      originUrl: 'https://github.com/org/a.git',
      branch: 'feat',
      isWorktree: true,
      diffAdded: 3,
      diffDeleted: 1,
      diffUntracked: 0,
    })
    seedRepo('w2', '/repo-a', {
      originUrl: 'https://github.com/org/a.git',
      branch: 'main',
      diffAdded: 5,
      diffDeleted: 0,
      diffUntracked: 2,
    })

    const t1 = makeAgent({ id: 'a1', workerId: 'w1', gitToplevel: '/repo-a' })
    const t2 = makeTerminal({ id: 't2', workerId: 'w1', gitToplevel: '/repo-a' })
    const t3 = makeAgent({ id: 'a3', workerId: 'w1', gitToplevel: '/repo-a-wt' })
    const t4 = makeAgent({ id: 'a4', workerId: 'w2', gitToplevel: '/repo-a' })

    expect(sumDiffStatsFromTabs([t1, t2, t3, t4], repoGitStore)).toEqual({
      added: 12,
      deleted: 3,
      untracked: 3,
    })
  })
})

describe('tabBuildKey', () => {
  it('tracks structural fields and ignores live display/attention fields', () => {
    const base = makeAgent({
      id: 'a1',
      workerId: 'w1',
      workingDir: '/dir',
      title: 'Before',
      agentProvider: AgentProvider.CLAUDE_CODE,
      agentStatus: AgentStatus.ACTIVE,
      hasNotification: false,
    })
    const mutatedDisplay = {
      ...base,
      title: 'After',
      hasNotification: true,
      attentionEvent: { kind: 'completed' as const, at: 1234 },
    }
    expect(tabBuildKey(base, repoGitStore)).toBe(tabBuildKey(mutatedDisplay, repoGitStore))

    const movedDir = { ...base, workingDir: '/other' }
    expect(tabBuildKey(base, repoGitStore)).not.toBe(tabBuildKey(movedDir, repoGitStore))

    const gainedParent = { ...base, parentAgentId: 'root-1' }
    expect(tabBuildKey(base, repoGitStore)).not.toBe(tabBuildKey(gainedParent, repoGitStore))

    const term = makeTerminal({
      id: 't1',
      status: TerminalStatus.READY,
      shellStartDir: '/start',
    })
    expect(tabBuildKey(term, repoGitStore)).not.toBe(tabBuildKey({ ...term, shellStartDir: '/other' }, repoGitStore))

    expect(tabBuildKey(term, repoGitStore)).not.toBe(tabBuildKey({ ...term, scratchId: 's1' }, repoGitStore))

    const browser = makeBrowser({ id: 'b1', workerId: 'w1' })
    expect(tabBuildKey(browser, repoGitStore)).not.toBe(
      tabBuildKey({ ...browser, url: 'https://example.com' }, repoGitStore),
    )
    expect(tabBuildKey(browser, repoGitStore)).not.toBe(
      tabBuildKey({ ...browser, offline: true }, repoGitStore),
    )
  })
})

describe('diagnostic PendingPlace grouping', () => {
  it('groups pending tabs by diagnostic reason with descriptive labels', () => {
    const infoByWorker: Record<string, WorkerInfo> = {
      w1: makeWorkerInfo({ name: 'devbox' }),
      w2: makeWorkerInfo({ name: 'gpu-1' }),
      w3: makeWorkerInfo({ name: 'mac-mini' }),
      w4: makeWorkerInfo({ name: 'old-box' }),
      w5: makeWorkerInfo({ name: 'offline-box' }),
      w6: makeWorkerInfo({ name: 'fresh-box' }),
      w7: makeWorkerInfo({ name: 'flaky-box' }),
    }
    const reasons: Record<string, PendingReason> = {
      w1: 'version_mismatch',
      w2: 'stalled',
      w3: 'key_pin_rejected',
      w4: 'unavailable',
      w5: 'offline',
      w6: 'loading',
      w7: 'disconnected',
    }
    const tabs: Tab[] = [
      makeAgent({ id: 'a1', workerId: 'w1' }),
      makeAgent({ id: 'a1b', workerId: 'w1' }),
      makeAgent({ id: 'a2', workerId: 'w2' }),
      makeAgent({ id: 'a3', workerId: 'w3' }),
      makeAgent({ id: 'a4', workerId: 'w4' }),
      makeAgent({ id: 'a5', workerId: 'w5' }),
      makeAgent({ id: 'a6', workerId: 'w6' }),
      makeAgent({ id: 'a7', workerId: 'w7' }),
    ]
    const callsByWorker = new Map<string, number>()
    const tree = buildTree(
      tabs,
      repoGitStore,
      undefined,
      id => infoByWorker[id] ?? null,
      (id) => {
        callsByWorker.set(id, (callsByWorker.get(id) ?? 0) + 1)
        return reasons[id] ?? 'loading'
      },
      [],
    )
    expect(callsByWorker.get('w1')).toBe(1)
    const places = pendingsOf(tree)
    expect(places.map(p => ({
      label: p.displayLabel,
      reason: p.reason,
      workerId: p.workerId,
    }))).toEqual([
      {
        label: 'Build mismatch (devbox)',
        reason: 'version_mismatch',
        workerId: 'w1',
      },
      {
        label: 'Connection failed (flaky-box)',
        reason: 'disconnected',
        workerId: 'w7',
      },
      {
        label: 'Connection stalled (gpu-1)',
        reason: 'stalled',
        workerId: 'w2',
      },
      {
        label: 'Key verification needed (mac-mini)',
        reason: 'key_pin_rejected',
        workerId: 'w3',
      },
      {
        label: 'Offline (offline-box)',
        reason: 'offline',
        workerId: 'w5',
      },
      {
        label: 'Pending',
        reason: 'loading',
        workerId: '',
      },
      {
        label: 'Unavailable (old-box)',
        reason: 'unavailable',
        workerId: 'w4',
      },
    ])
  })
})

describe('workerProjectionsEqual and anyTabHasNotification', () => {
  it('ignores updatedAt changes, compares worker info fields, absent records, and id sets', () => {
    const a = [
      {
        id: 'w1',
        info: makeWorkerInfo({ updatedAt: 1 }),
      },
    ]
    const b = [
      {
        id: 'w1',
        info: makeWorkerInfo({ updatedAt: 999 }),
      },
    ]
    const c = [
      {
        id: 'w1',
        info: makeWorkerInfo({ name: 'renamed', updatedAt: 999 }),
      },
    ]
    const absent = [
      { id: 'w1', info: null },
    ]
    const otherId = [
      {
        id: 'w2',
        info: makeWorkerInfo({ updatedAt: 1 }),
      },
    ]
    expect(workerProjectionsEqual(a, b)).toBe(true)
    expect(workerProjectionsEqual(a, c)).toBe(false)
    expect(workerProjectionsEqual(a, absent)).toBe(false)
    expect(workerProjectionsEqual(a, otherId)).toBe(false)
  })

  it('detects any tab with hasNotification === true', () => {
    expect(anyTabHasNotification([])).toBe(false)
    expect(anyTabHasNotification([
      makeAgent({ id: 'a1', hasNotification: false }),
    ])).toBe(false)
    expect(anyTabHasNotification([
      makeAgent({ id: 'a1', hasNotification: true }),
    ])).toBe(true)
  })
})

describe('pinned places', () => {
  it('merges verified IDs into a single empty place without adding tabs or trusting a replacement', () => {
    const pin = {
      workerId: 'w',
      path: '/repo',
      state: 'ready' as const,
      branchName: 'dev',
      isWorktree: true,
      repoLabel: 'repo',
      gitToplevel: '/repo',
    }
    const tree = buildTree([], repoGitStore, [], undefined, undefined, [
      { ...pin, pinId: 'a' },
      { ...pin, pinId: 'b' },
      { ...pin, pinId: 'c', state: 'replaced' },
    ])
    expect(tree.roots).toEqual([])
    expect(tree.places).toHaveLength(2)
    expect(tree.places[0]).toMatchObject({
      kind: 'checkout',
      nodes: [],
      pinIds: ['a', 'b'],
      branchName: 'dev',
    })
    expect(tree.places[1]).toMatchObject({
      kind: 'unavailable',
      nodes: [],
      pinIds: ['c'],
      displayLabel: '/repo',
      statusLabel: 'Replaced',
    })
  })

  it('groups a pin with the repository of its Worker, and keeps the URL to copy', () => {
    const pin = (pinId: string, workerId: string, originUrl: string) => ({
      pinId,
      workerId,
      path: '/repo',
      gitToplevel: '/repo',
      repoLabel: 'repo',
      branchName: 'main',
      state: 'ready' as const,
      originUrl,
      repositoryKey: 'github.com/org/app',
    })
    const tree = buildTree([], repoGitStore, [], undefined, undefined, [
      pin('ssh', 'w1', 'git@github.com:Org/App.git'),
      pin('https', 'w2', 'https://github.com/org/app'),
    ])
    expect(tree.places).toMatchObject([
      { repoKey: 'github.com/org/app', repoLabel: 'github.com/org/app', originUrl: 'https://github.com/org/app' },
      { repoKey: 'github.com/org/app', repoLabel: 'github.com/Org/App', originUrl: 'git@github.com:Org/App.git' },
    ])
  })

  it('keeps pinned checkout, directory, and unresolved labels stable across offline, loading, and unknown states', () => {
    const workerInfo = makeWorkerInfo({ homeDir: '/home/dev' })
    const checkoutPin = {
      workerId: 'w',
      pinId: 'pin-checkout',
      path: '/home/dev/app',
      gitToplevel: '/home/dev/app',
      repoLabel: 'app',
      branchName: 'main',
      isWorktree: false,
    }
    const homePin = {
      workerId: 'w',
      pinId: 'pin-home',
      path: '/home/dev',
    }
    const dirPin = {
      workerId: 'w',
      pinId: 'pin-dir',
      path: '/home/dev/notes',
    }
    const unresolvedPin = {
      workerId: 'w',
      pinId: 'pin-cold',
      path: '',
    }

    const stableStates = [
      'ready',
      'offline',
      'loading',
      'unknown',
    ] as const
    for (const state of stableStates) {
      const tree = buildTree([], repoGitStore, [], () => workerInfo, undefined, [
        { ...checkoutPin, state },
        { ...homePin, state },
        { ...dirPin, state },
        { ...unresolvedPin, state },
      ])
      expect(tree.places.map(p => ({ kind: p.kind, displayLabel: p.displayLabel }))).toEqual([
        { kind: 'checkout', displayLabel: 'app · main' },
        { kind: 'directory', displayLabel: '~' },
        { kind: 'directory', displayLabel: '~/notes' },
        { kind: 'unavailable', displayLabel: 'Pinned location' },
      ])
    }

    for (const [state, suffix] of [
      ['missing', 'Missing'],
      ['replaced', 'Replaced'],
      ['inaccessible', 'Inaccessible'],
    ] as const) {
      const tree = buildTree([], repoGitStore, [], () => workerInfo, undefined, [
        { ...checkoutPin, state },
        { ...homePin, state },
        { ...dirPin, state },
        { ...unresolvedPin, state },
      ])
      expect(tree.places).toMatchObject([
        { kind: 'unavailable', displayLabel: '~/app', statusLabel: suffix },
        { kind: 'unavailable', displayLabel: '~', statusLabel: suffix },
        { kind: 'unavailable', displayLabel: '~/notes', statusLabel: suffix },
        { kind: 'unavailable', displayLabel: 'Pinned location', statusLabel: suffix },
      ])
    }
  })

  it('merges an offline checkout pin with its live tab place instead of creating an unavailable row', () => {
    const workerInfo = makeWorkerInfo({ homeDir: '/home/dev' })
    seedRepo('w', '/home/dev/app', {
      branch: 'main',
      originUrl: 'https://github.com/org/app.git',
    })
    const liveTab = makeAgent({
      id: 't1',
      workerId: 'w',
      workingDir: '/home/dev/app',
      gitToplevel: '/home/dev/app',
    })
    const tree = buildTree([liveTab], repoGitStore, [], () => workerInfo, undefined, [
      {
        workerId: 'w',
        pinId: 'pin-offline',
        path: '/home/dev/app',
        gitToplevel: '/home/dev/app',
        repoLabel: 'app',
        branchName: 'main',
        state: 'offline',
      },
    ])
    expect(tree.places).toHaveLength(1)
    expect(tree.places[0]).toMatchObject({
      kind: 'checkout',
      displayLabel: 'app · main',
      pinIds: ['pin-offline'],
    })
  })

  it('includes pinned in tabBuildKey and sorts pinned tabs first across places, children, native subagents, and viewers', () => {
    const unpinned = makeAgent({ id: 'a1', workerId: 'w1', workingDir: '/home/dev/dir', position: 'a', pinned: false })
    const pinned = { ...unpinned, pinned: true }
    expect(tabBuildKey(unpinned, repoGitStore)).not.toBe(tabBuildKey(pinned, repoGitStore))

    // Split tiles in the same directory place: pinned tab in tile-2 sorts ahead of unpinned tab in tile-1.
    const rootU = makeAgent({ id: 'u1', workerId: 'w1', workingDir: '/home/dev/dir', tileId: 'tile-1', position: 'a', pinned: false })
    const rootP = makeAgent({ id: 'p1', workerId: 'w1', workingDir: '/home/dev/dir', tileId: 'tile-2', position: 'z', pinned: true })
    // Ordinary children under rootU: pinned child sorts ahead of earlier unpinned child.
    const childU = makeTerminal({ id: 'cu1', workerId: 'w1', workingDir: '/home/dev/dir', parentTabId: 'u1', tileId: 'tile-1', position: 'a', pinned: false })
    const childP = makeTerminal({ id: 'cp1', workerId: 'w1', workingDir: '/home/dev/dir', parentTabId: 'u1', tileId: 'tile-1', position: 'z', pinned: true })
    // Native subagent children under rootP: pinned subagent sorts ahead of earlier unpinned subagent.
    const subU = makeAgent({ id: 'su1', workerId: 'w1', workingDir: '/home/dev/dir', parentTabId: undefined, parentAgentId: 'p1', nativeRootAgentId: 'p1', tileId: 'tile-2', position: 'a', pinned: false })
    const subP = makeAgent({ id: 'sp1', workerId: 'w1', workingDir: '/home/dev/dir', parentTabId: undefined, parentAgentId: 'p1', nativeRootAgentId: 'p1', tileId: 'tile-2', position: 'z', pinned: true })

    // Viewers: pinned artifact and pinned artifacts-library precede unpinned artifacts-library and unpinned image.
    const libUnpinned: Tab = { type: TabType.ARTIFACTS, id: 'lib-u', workspaceId: 'ws-1', tileId: 'tile-1', position: 'a', pinned: false }
    const artPinned = makeArtifact({ id: 'art-p', workerId: 'w1', tileId: 'tile-1', position: 'z', pinned: true })
    const libPinned: Tab = { type: TabType.ARTIFACTS, id: 'lib-p', workspaceId: 'ws-1', tileId: 'tile-1', position: 'z', pinned: true }
    const imgUnpinned = makeImage({ id: 'img-u', workerId: 'w1', tileId: 'tile-1', position: 'b', pinned: false })

    const tree = buildTree(
      [rootU, rootP, childU, childP, subU, subP, libUnpinned, artPinned, libPinned, imgUnpinned],
      repoGitStore,
      ['tile-1', 'tile-2'],
    )

    const dirPlace = directoriesOf(tree)[0]!
    expect(dirPlace.nodes.map(n => n.tab.id)).toEqual(['p1', 'u1'])
    expect(dirPlace.nodes[0]!.children.map(n => n.tab.id)).toEqual(['sp1', 'su1'])
    expect(dirPlace.nodes[1]!.children.map(n => n.tab.id)).toEqual(['cp1', 'cu1'])

    const viewersPlace = viewersOf(tree)[0]!
    expect(viewersPlace.nodes.map(n => n.tab.id)).toEqual(['lib-p', 'art-p', 'lib-u', 'img-u'])
  })

  // The tab bar, the Hub, and the CLI compare bytes. A locale order would show the
  // same two tabs in a different order here.
  it('breaks a tie of the position as the tab bar does', () => {
    const at = (id: string) => makeAgent({ id, workerId: 'w1', workingDir: '/home/dev/dir', tileId: 'tile-1', position: 'n' })
    const tree = buildTree([at('ax7QpLm'), at('Zx7QpLm')], repoGitStore, ['tile-1'])
    expect(directoriesOf(tree)[0]!.nodes.map(n => n.tab.id)).toEqual(['Zx7QpLm', 'ax7QpLm'])
  })

  it.each([
    ['scratch', (id: string, workerId: string, pinned: boolean) => makeAgent({ id, workerId, workingDir: '/scratch', scratchId: `s-${id}`, position: id, pinned })],
    ['pending', (id: string, workerId: string, pinned: boolean) => makeAgent({ id, workerId, position: id, pinned })],
  ])('keeps the order of the %s places when a tab inside one gets pinned', (kind, makeTab) => {
    // Both Workers show one name, so only the key of a place can order them.
    const places = (pinned: boolean) => buildTree([makeTab('a', 'w1', false), makeTab('b', 'w2', pinned)], repoGitStore, [], () => makeWorkerInfo({ name: 'Studio' }), () => 'offline')
      .places
      .filter(place => place.kind === kind)
      .map(place => place.key)
    expect(places(false)).toHaveLength(2)
    expect(places(true)).toEqual(places(false))
  })
})
