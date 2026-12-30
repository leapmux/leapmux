import { beforeEach, describe, expect, it } from 'vitest'
import { repoGitView, repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import {
  branchKey,
  branchNameSegment,
  checkoutPlaceKey,
  compactDirectoryLabel,
  directoryPlaceKey,
  directorySegmentCount,
  disambiguateTrailingSegments,
  formatGitOriginUrl,
  isLocalRepoKey,
  repoIdentity,
  repoKeyAndLabel,
  repoKeyForLocal,
  shortRepoLabel,
  tabBranchKey,
  tabGitToplevelForKey,
} from './branchKeys'

describe('branchNameSegment', () => {
  it('returns a sentinel for null', () => {
    const seg = branchNameSegment(null)
    expect(seg).not.toBe('')
    expect(seg).not.toBe('(no branch)')
  })

  it('does not collide with a real branch literally named "(no branch)"', () => {
    expect(branchNameSegment(null)).not.toBe(branchNameSegment('(no branch)'))
  })

  it('passes a real branch name through unchanged', () => {
    expect(branchNameSegment('main')).toBe('main')
    expect(branchNameSegment('feature/x')).toBe('feature/x')
  })
})

describe('branchKey', () => {
  it('keys distinct (branch, worker, toplevel) triples to distinct strings', () => {
    const a = branchKey('feature', 'w1', '/p')
    const b = branchKey('feature', 'w2', '/p')
    const c = branchKey('feature', 'w1', '/q')
    const d = branchKey('other', 'w1', '/p')
    const keys = new Set([a, b, c, d])
    expect(keys.size).toBe(4)
  })

  it('separates the null-branch bucket from a real branch literally named "(no branch)"', () => {
    expect(branchKey(null, 'w1', '/p')).not.toBe(branchKey('(no branch)', 'w1', '/p'))
  })

  it('keeps a colliding worker:path/branch:worker pair distinct', () => {
    const a = branchKey('feature', 'a:b', '/p')
    const b = branchKey('feature:a', 'b', '/p')
    expect(a).not.toBe(b)
  })
})

describe('repoKeyForLocal / isLocalRepoKey', () => {
  it('returns a local key that is recognised as local', () => {
    expect(isLocalRepoKey(repoKeyForLocal('w1', '/home/me/projects/alpha'))).toBe(true)
  })

  it('recognises the local ID of a Worker', () => {
    expect(isLocalRepoKey('local/0123456789abcdef')).toBe(true)
  })

  it('returns false for the key of a remote', () => {
    expect(isLocalRepoKey('github.com/o/r')).toBe(false)
    expect(isLocalRepoKey('localhost/o/r')).toBe(false)
  })

  it('keeps one path on two machines apart', () => {
    expect(repoKeyForLocal('w1', '/x')).not.toBe(repoKeyForLocal('w2', '/x'))
  })

  it('cannot collide with a key of a Worker (control byte prefix)', () => {
    expect(repoKeyForLocal('w1', '/x').charCodeAt(0)).toBeLessThan(0x20)
  })
})

describe('repoIdentity', () => {
  const identity = (repositoryKey: string | undefined, originUrl: string | undefined) =>
    repoIdentity({ workerId: 'w1', repositoryKey, originUrl, root: '/work/app', name: 'app' })

  it.each([
    ['git@github.com:Acme/Payments-API.git', 'github.com/acme/payments-api', 'github.com/Acme/Payments-API'],
    ['https://github.com/Acme/Payments-API', 'github.com/acme/payments-api', 'github.com/Acme/Payments-API'],
    // A fork: the key is the repository that it comes from.
    ['git@github.com:me/payments-api.git', 'github.com/acme/payments-api', 'github.com/acme/payments-api'],
    // An SSH alias, and a URL form without a short spelling.
    ['work:acme/api', 'github.com/acme/api', 'github.com/acme/api'],
    ['ssh://git@github.com/acme/api.git', 'github.com/acme/api', 'github.com/acme/api'],
    // Only the remote `upstream` exists.
    ['', 'github.com/acme/api', 'github.com/acme/api'],
  ])('labels %s with the key %s', (originUrl, key, label) => {
    expect(identity(key, originUrl)).toEqual({ key, label })
  })

  it('names a repository without a remote after its folder', () => {
    expect(identity('local/abc', '')).toEqual({ key: 'local/abc', label: 'app' })
    expect(identity(undefined, undefined)).toEqual({ key: repoKeyForLocal('w1', '/work/app'), label: 'app' })
    // A clone of a folder that is gone: the Worker finds no key for its remote.
    expect(identity('', '/srv/gone')).toEqual({ key: repoKeyForLocal('w1', '/work/app'), label: 'app' })
  })
})

describe('checkoutPlaceKey / directoryPlaceKey / shortRepoLabel', () => {
  it('keys checkout places by worker and toplevel without branchName', () => {
    expect(checkoutPlaceKey('w1', '/repo')).toBe(checkoutPlaceKey('w1', '/repo'))
    expect(checkoutPlaceKey('w1', '/repo')).not.toBe(checkoutPlaceKey('w2', '/repo'))
    expect(checkoutPlaceKey('w1', '/repo-a')).not.toBe(checkoutPlaceKey('w1', '/repo-b'))
    expect(checkoutPlaceKey('w1', '/repo')).not.toBe(directoryPlaceKey('w1', '/repo'))
  })

  it('shortens repo labels to the requested trailing segment count', () => {
    expect(shortRepoLabel('github.com/org/repo-a')).toBe('repo-a')
    expect(shortRepoLabel('github.com/org-a/repo', 2)).toBe('org-a/repo')
    expect(shortRepoLabel('github.com/org-a/repo', 3)).toBe('github.com/org-a/repo')
    expect(shortRepoLabel('local-repo', 2)).toBe('local-repo')
  })
})

describe('disambiguateTrailingSegments', () => {
  it('escalates cross-host repos and nested groups to their minimal distinguishing suffix', () => {
    const items = [
      { id: 'gh', label: 'github.com/org/repo' },
      { id: 'gl', label: 'gitlab.com/org/repo' },
      { id: 'sub-a', label: 'gitlab.com/team/sub-a/svc' },
      { id: 'sub-b', label: 'gitlab.com/team/sub-b/svc' },
      { id: 'unique', label: 'github.com/org/unique' },
    ]
    const labels = disambiguateTrailingSegments(items, {
      identity: item => item.id,
      format: (item, n) => shortRepoLabel(item.label, n),
      maxSegments: item => item.label.split('/').filter(Boolean).length,
    })
    expect(items.map(item => labels.get(item))).toEqual([
      'github.com/org/repo',
      'gitlab.com/org/repo',
      'sub-a/svc',
      'sub-b/svc',
      'unique',
    ])
  })

  it('does not escalate items sharing the same identity', () => {
    const a = { id: 'same-repo', label: 'github.com/org/app' }
    const b = { id: 'same-repo', label: 'github.com/org/app' }
    const labels = disambiguateTrailingSegments([a, b], {
      identity: item => item.id,
      format: (item, n) => shortRepoLabel(item.label, n),
      maxSegments: item => item.label.split('/').filter(Boolean).length,
    })
    expect(labels.get(a)).toBe('app')
    expect(labels.get(b)).toBe('app')
  })

  it('escalates 5-segment directory collisions to the first differing ancestor', () => {
    const a = '~/alpha/shared/team/sub/notes'
    const b = '~/beta/shared/team/sub/notes'
    const labels = disambiguateTrailingSegments([a, b], {
      identity: path => path,
      format: (path, n) => compactDirectoryLabel(path, n),
      maxSegments: path => directorySegmentCount(path),
    })
    expect(labels.get(a)).toBe('~/alpha/shared/team/sub/notes')
    expect(labels.get(b)).toBe('~/beta/shared/team/sub/notes')
  })

  it('handles empty inputs, asymmetric depths, Windows paths, and unresolvable ties without looping', () => {
    expect(disambiguateTrailingSegments([], {
      identity: (x: string) => x,
      format: x => x,
      maxSegments: () => 1,
    }).size).toBe(0)

    const local = { id: 'local', label: 'app' }
    const remote = { id: 'remote', label: 'github.com/org/app' }
    const repoLabels = disambiguateTrailingSegments([local, remote], {
      identity: item => item.id,
      format: (item, n) => shortRepoLabel(item.label, n),
      maxSegments: item => item.label.split('/').filter(Boolean).length,
    })
    expect(repoLabels.get(local)).toBe('app')
    expect(repoLabels.get(remote)).toBe('org/app')

    const winA = 'C:\\Users\\dev\\alpha\\notes'
    const winB = 'C:\\Users\\dev\\beta\\notes'
    const winLabels = disambiguateTrailingSegments([winA, winB], {
      identity: path => path,
      format: (path, n) => compactDirectoryLabel(path, n),
      maxSegments: path => directorySegmentCount(path),
    })
    expect(winLabels.get(winA)).toBe('…\\alpha\\notes')
    expect(winLabels.get(winB)).toBe('…\\beta\\notes')

    const tieA = { id: 'id-1', label: 'same' }
    const tieB = { id: 'id-2', label: 'same' }
    const tieLabels = disambiguateTrailingSegments([tieA, tieB], {
      identity: item => item.id,
      format: item => item.label,
      maxSegments: () => 1,
    })
    expect(tieLabels.get(tieA)).toBe('same')
    expect(tieLabels.get(tieB)).toBe('same')
  })
})

describe('tabBranchKey', () => {
  // A FRESH store per case. One store shared across the block made the cases
  // order-dependent: `agrees with branchKey for the same triple` seeds
  // `w1 /repo -> main` and the next case overwrites that same key with `''`,
  // so a reordered or `.only`-run case read a different fixture.
  let store = createRepoGitStore()
  beforeEach(() => {
    store = createRepoGitStore()
  })
  const tab = (gitToplevel?: string, workerId?: string) => ({ gitToplevel, workerId })

  function seedBranch(workerId: string, gitToplevel: string, branch: string) {
    store.upsert(repoKey(workerId, gitToplevel), { workerId, toplevel: gitToplevel, branch })
  }

  it('agrees with branchKey for the same triple', () => {
    seedBranch('w1', '/repo', 'main')
    expect(tabBranchKey(tab('/repo', 'w1'), store)).toBe(branchKey('main', 'w1', '/repo'))
  })

  it('maps a tab with no branch to the no-branch bucket, not to an empty name', () => {
    seedBranch('w1', '/repo', '')
    expect(tabBranchKey(tab('/repo', 'w1'), store)).toBe(branchKey(null, 'w1', '/repo'))
  })

  it('keeps two clones of one repo on the same branch apart', () => {
    seedBranch('w1', '/a', 'main')
    seedBranch('w1', '/b', 'main')
    expect(tabBranchKey(tab('/a', 'w1'), store)).not.toBe(tabBranchKey(tab('/b', 'w1'), store))
    expect(tabBranchKey(tab('/a', 'w1'), store)).not.toBe(tabBranchKey(tab('/a', 'w2'), store))
  })

  it('treats absent workerId and toplevel as empty rather than throwing', () => {
    expect(tabBranchKey(tab('/repo', undefined), store)).toBe(branchKey(null, '', '/repo'))
    expect(tabBranchKey({}, store)).toBe(branchKey(null, '', ''))
  })

  it('uses store toplevel when tab gitToplevel is absent', () => {
    const local = createRepoGitStore()
    local.upsert(repoKey('w1', '/repo'), { workerId: 'w1', toplevel: '/repo', branch: 'feature' })
    expect(tabBranchKey({ workerId: 'w1', workingDir: '/repo/pkg' }, local))
      .toBe(branchKey('feature', 'w1', '/repo'))
  })

  /**
   * The worker answered "not a git repository" for this path, and the row's
   * `gitToplevel` is stale -- the repository was removed while the link was
   * down. Believing the row files the tab under a repository that is not there,
   * with no branch name, for the rest of the page.
   */
  it('believes an explicit non-repo answer over a stale row toplevel', () => {
    const local = createRepoGitStore()
    local.upsert(repoKey('w1', '/gone'), {
      workerId: 'w1',
      toplevel: '',
      errorHint: 'not a git repository',
      gitStatusSeen: true,
    })

    expect(tabGitToplevelForKey({ workerId: 'w1', gitToplevel: '/gone' }, local)).toBe('')
  })

  // No key resolves without a worker id, so there is no answer to believe and
  // the row is the only thing anyone knows.
  it('keeps the row toplevel when no store key resolves', () => {
    const local = createRepoGitStore()
    expect(tabGitToplevelForKey({ gitToplevel: '/repo' }, local)).toBe('/repo')
  })

  // An unprobed key is not an answer either.
  it('keeps the row toplevel when the store has no entry yet', () => {
    const local = createRepoGitStore()
    expect(tabGitToplevelForKey({ workerId: 'w1', gitToplevel: '/repo' }, local)).toBe('/repo')
  })
})

// Passing the already-resolved view must be equivalent to letting the helper
// resolve it: the tree hoists one resolution per tab and threads it through
// every key, and a divergence here would mis-key the sidebar's groups.
describe('branchKeys accept a precomputed view', () => {
  it('returns the same answer from tabGitToplevelForKey with and without the view', () => {
    const store = createRepoGitStore()
    const tab = { workerId: 'w1', gitToplevel: '/repo', workingDir: '/repo' }
    const view = repoGitView(tab, store)
    expect(tabGitToplevelForKey(tab, store, view))
      .toBe(tabGitToplevelForKey(tab, store))
  })

  it('returns the same key from tabBranchKey with and without the view', () => {
    const store = createRepoGitStore()
    const tab = { workerId: 'w1', gitToplevel: '/repo', workingDir: '/repo' }
    const view = repoGitView(tab, store)
    expect(tabBranchKey(tab, store, view))
      .toBe(tabBranchKey(tab, store))
  })
})

describe('repoKeyAndLabel', () => {
  // A FRESH store per case, for the same reason as `tabBranchKey` above.
  let store = createRepoGitStore()
  beforeEach(() => {
    store = createRepoGitStore()
  })

  function seedRepo(workerId: string, toplevel: string, patch: Record<string, unknown>) {
    store.upsert(repoKey(workerId, toplevel), { workerId, toplevel, ...patch })
  }

  it('keys a repository by the key of its Worker', () => {
    seedRepo('w1', '/repo', { originUrl: 'git@github.com:Org/repo.git', repositoryKey: 'github.com/org/repo' })
    expect(repoKeyAndLabel({ workerId: 'w1', gitToplevel: '/repo' }, store))
      .toEqual({ key: 'github.com/org/repo', label: 'github.com/Org/repo' })
  })

  it('groups an SSH clone and an HTTPS clone on two workers', () => {
    seedRepo('w1', '/a', { originUrl: 'git@example.com:o/r.git', repositoryKey: 'example.com/o/r' })
    seedRepo('w2', '/b', { originUrl: 'https://example.com/o/r', repositoryKey: 'example.com/o/r' })
    expect(repoKeyAndLabel({ workerId: 'w1', gitToplevel: '/a' }, store))
      .toEqual(repoKeyAndLabel({ workerId: 'w2', gitToplevel: '/b' }, store))
  })

  it('keys an origin-less repo by its toplevel, labelled with the basename', () => {
    seedRepo('w1', '/home/me/alpha', {})
    expect(repoKeyAndLabel({ workerId: 'w1', gitToplevel: '/home/me/alpha' }, store))
      .toEqual({
        key: repoKeyForLocal('w1', '/home/me/alpha'),
        label: 'alpha',
      })
  })

  it('keeps one path on two workers apart without a key', () => {
    seedRepo('w1', '/home/me/alpha', {})
    seedRepo('w2', '/home/me/alpha', {})
    expect(repoKeyAndLabel({ workerId: 'w1', gitToplevel: '/home/me/alpha' }, store)?.key)
      .not
      .toBe(repoKeyAndLabel({ workerId: 'w2', gitToplevel: '/home/me/alpha' }, store)?.key)
  })

  it('keeps two origin-less repos on one worker apart', () => {
    seedRepo('w1', '/home/me/alpha', {})
    seedRepo('w1', '/home/me/beta', {})
    expect(repoKeyAndLabel({ workerId: 'w1', gitToplevel: '/home/me/alpha' }, store)?.key)
      .not
      .toBe(repoKeyAndLabel({ workerId: 'w1', gitToplevel: '/home/me/beta' }, store)?.key)
  })

  it('answers null for a tab with neither an origin nor a toplevel', () => {
    expect(repoKeyAndLabel({ workerId: 'w1' }, store)).toBeNull()
  })

  it('labels an origin-less linked worktree by its shared main repoRoot', () => {
    seedRepo('w1', '/work/leapmux-hotfix', { repoRoot: '/work/leapmux', isWorktree: true })
    expect(repoKeyAndLabel({ workerId: 'w1', gitToplevel: '/work/leapmux-hotfix' }, store))
      .toEqual({
        key: repoKeyForLocal('w1', '/work/leapmux'),
        label: 'leapmux',
      })
  })

  it('strips a trailing .git suffix when labelling a bare repoRoot', () => {
    seedRepo('w1', '/work/app-wt', { repoRoot: '/repos/app.git', isWorktree: true })
    expect(repoKeyAndLabel({ workerId: 'w1', gitToplevel: '/work/app-wt' }, store))
      .toEqual({
        key: repoKeyForLocal('w1', '/repos/app.git'),
        label: 'app',
      })
  })

  it('accepts a pre-resolved view rather than resolving a second time', () => {
    seedRepo('w1', '/repo', { originUrl: 'https://example.com/o/r.git', repositoryKey: 'example.com/o/r' })
    const tab = { workerId: 'w1', gitToplevel: '/repo' }
    expect(repoKeyAndLabel(tab, store, repoGitView(tab, store)))
      .toEqual(repoKeyAndLabel(tab, store))
  })
})

describe('formatGitOriginUrl', () => {
  // One case covers the protocol strip AND the `.git` strip; a second case
  // asserting the identical input and expectation covered nothing more.
  it('strips the https protocol and the trailing .git', () => {
    expect(formatGitOriginUrl('https://github.com/org/repo.git'))
      .toBe('github.com/org/repo')
  })

  it('strips http protocol', () => {
    expect(formatGitOriginUrl('http://github.com/org/repo.git'))
      .toBe('github.com/org/repo')
  })

  it('converts SSH format', () => {
    expect(formatGitOriginUrl('git@github.com:org/repo.git'))
      .toBe('github.com/org/repo')
  })

  it('handles URL without .git suffix', () => {
    expect(formatGitOriginUrl('https://github.com/org/repo'))
      .toBe('github.com/org/repo')
  })

  it('strips trailing slash', () => {
    expect(formatGitOriginUrl('https://github.com/org/repo/'))
      .toBe('github.com/org/repo')
  })

  it('returns empty string for empty input', () => {
    expect(formatGitOriginUrl('')).toBe('')
  })

  it('handles SSH with nested path', () => {
    expect(formatGitOriginUrl('git@gitlab.com:group/subgroup/repo.git'))
      .toBe('gitlab.com/group/subgroup/repo')
  })
})

describe('compactDirectoryLabel', () => {
  it('keeps empty and short paths intact', () => {
    expect(compactDirectoryLabel('')).toBe('')
    expect(compactDirectoryLabel('/')).toBe('/')
    expect(compactDirectoryLabel('~')).toBe('~')
    expect(compactDirectoryLabel('~/notes')).toBe('~/notes')
    expect(compactDirectoryLabel('/tmp/notes')).toBe('/tmp/notes')
    expect(compactDirectoryLabel('C:\\')).toBe('C:\\')
    expect(compactDirectoryLabel('C:\\notes')).toBe('C:\\notes')
  })

  it('compacts deep POSIX, tilde, and Windows paths to their trailing segments', () => {
    expect(compactDirectoryLabel('/private/tmp/leapmux-e2e/scratch-notes')).toBe('…/scratch-notes')
    expect(compactDirectoryLabel('/private/tmp/leapmux-e2e/scratch-notes', 2)).toBe('…/leapmux-e2e/scratch-notes')
    expect(compactDirectoryLabel('~/work/clients/acme/docs')).toBe('~/…/docs')
    expect(compactDirectoryLabel('~/work/clients/acme/docs', 2)).toBe('~/…/acme/docs')
    expect(compactDirectoryLabel('C:\\Users\\dev\\work\\notes')).toBe('…\\notes')
    expect(compactDirectoryLabel('C:\\Users\\dev\\work\\notes', 2)).toBe('…\\work\\notes')
  })

  it('clamps non-positive trailingSegments to 1 and keeps paths whose depth fits', () => {
    expect(compactDirectoryLabel('/a/b/c/notes', 0)).toBe('…/notes')
    expect(compactDirectoryLabel('/a/b/c/notes', -2)).toBe('…/notes')
    expect(compactDirectoryLabel('~/a/b', 2)).toBe('~/a/b')
    expect(compactDirectoryLabel('/a/b/c', 3)).toBe('/a/b/c')
  })
})
