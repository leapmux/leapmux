import type { GitBranchChange } from '~/generated/proto/leapmux/v1/git_pb'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { GitRepoStatusSchema } from '~/generated/proto/leapmux/v1/common_pb'
import { GetGitFileStatusResponseSchema, GitBranchChangeSchema } from '~/generated/proto/leapmux/v1/git_pb'
import {
  applyFullGitStatusUpsert,
  byReviewRisk,
  compareReviewRisk,
  findCanonicalRepoKey,
  focusedRepoKeyFromTab,
  gitStatusProbePath,
  hasDiffStats,
  hasHealthyRepoForProbe,
  hasPreservableRepoGitState,
  isStampOnlyRepoGitState,
  migrateErrorHintFromForResolvedRepo,
  patchFromNonRepoGetGitFileStatus,
  protoToRepoGitPatch,
  repoGitView,
  repoKey,
  toFileOpenSource,
  toGitFilterTab,
  upsertRepoGitFromProtoStatus,
} from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'

describe('hasDiffStats', () => {
  it('returns true only when at least one diff counter is positive', () => {
    expect(hasDiffStats(undefined)).toBe(false)
    expect(hasDiffStats(null)).toBe(false)
    expect(hasDiffStats({ added: 0, deleted: 0, untracked: 0 })).toBe(false)
    expect(hasDiffStats({ added: 1, deleted: 0, untracked: 0 })).toBe(true)
    expect(hasDiffStats({ added: 0, deleted: 2, untracked: 0 })).toBe(true)
    expect(hasDiffStats({ added: 0, deleted: 0, untracked: 3 })).toBe(true)
  })
})

describe('gitStatusProbePath', () => {
  it('prefers gitToplevel over workingDir', () => {
    expect(gitStatusProbePath({ gitToplevel: '/repo', workingDir: '/repo/pkg' })).toBe('/repo')
  })

  it('falls back to workingDir when toplevel is unset', () => {
    expect(gitStatusProbePath({ workingDir: '/repo/pkg' })).toBe('/repo/pkg')
  })
})

describe('focusedRepoKeyFromTab', () => {
  it('falls back to the probe path when gitToplevel is unset', () => {
    expect(focusedRepoKeyFromTab({ workerId: 'w1', workingDir: '/repo/pkg' })).toBe('w1\x00/repo/pkg')
  })

  it('uses ctx probe path for file tabs before gitToplevel resolves', () => {
    const tab = { workerId: 'w1', workingDir: '/repo/pkg' }
    const ctx = { gitToplevel: '/repo', workingDir: '/repo/pkg' }
    expect(focusedRepoKeyFromTab(tab, ctx)).toBe('w1\x00/repo')
  })

  it('resolves the canonical toplevel key from store state', () => {
    const store = createRepoGitStore()
    store.upsert(repoKey('w1', '/repo'), {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'main',
    })
    const tab = { workerId: 'w1', workingDir: '/repo/pkg' }
    expect(focusedRepoKeyFromTab(tab, tab, store)).toBe('w1\x00/repo')
  })
})

describe('findCanonicalRepoKey', () => {
  it('returns the longest matching toplevel for a nested probe path', () => {
    const store = createRepoGitStore()
    store.upsert(repoKey('w1', '/repo'), { workerId: 'w1', toplevel: '/repo', branch: 'main' })
    expect(findCanonicalRepoKey(store, 'w1', '/repo/pkg')).toBe('w1\x00/repo')
  })
})

describe('hasPreservableRepoGitState', () => {
  it('treats metadata-only clean repos as preservable', () => {
    expect(hasPreservableRepoGitState({
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'main',
      repoRoot: '',
      originUrl: '',
      repositoryKey: '',
      isWorktree: false,
      ahead: 0,
      behind: 0,
      conflicted: false,
      stashed: false,
      deleted: false,
      renamed: false,
      modified: false,
      typeChanged: false,
      added: false,
      untracked: false,
      diffAdded: 0,
      diffDeleted: 0,
      diffUntracked: 0,
      files: [],
      errorHint: '',
      gitStatusSeen: true,
    })).toBe(true)
  })

  it('excludes stamp-only seeds', () => {
    const stampOnly = {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'feature',
      branchPinnedUntilRefresh: true,
      repoRoot: '',
      originUrl: '',
      repositoryKey: '',
      isWorktree: false,
      ahead: 0,
      behind: 0,
      conflicted: false,
      stashed: false,
      deleted: false,
      renamed: false,
      modified: false,
      typeChanged: false,
      added: false,
      untracked: false,
      diffAdded: 0,
      diffDeleted: 0,
      diffUntracked: 0,
      files: [],
      errorHint: '',
    }
    expect(isStampOnlyRepoGitState(stampOnly)).toBe(true)
    expect(hasPreservableRepoGitState(stampOnly)).toBe(false)
  })
})

describe('hasHealthyRepoForProbe', () => {
  it('matches hasPreservableRepoGitState for hint and canonical keys', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'main',
      gitStatusSeen: true,
    })
    expect(hasHealthyRepoForProbe(store, 'w1', '/repo/pkg', key)).toBe(true)

    store.clear(key)
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'feature',
      branchPinnedUntilRefresh: true,
    })
    expect(hasHealthyRepoForProbe(store, 'w1', '/repo', key)).toBe(false)
  })
})

describe('applyFullGitStatusUpsert', () => {
  it('keeps a stamped branch when refresh returns a stale branch name', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'feature',
      branchPinnedUntilRefresh: true,
    })

    applyFullGitStatusUpsert(store, {
      key,
      patch: {
        workerId: 'w1',
        toplevel: '/repo',
        branch: 'main',
        diffAdded: 3,
      },
    })

    expect(store.get(key)?.branch).toBe('feature')
    expect(store.get(key)?.branchPinnedUntilRefresh).toBe(true)
    expect(store.get(key)?.diffAdded).toBe(3)
  })

  it('clears the pin when refresh confirms the stamped branch', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'feature',
      branchPinnedUntilRefresh: true,
    })

    applyFullGitStatusUpsert(store, {
      key,
      patch: { workerId: 'w1', toplevel: '/repo', branch: 'feature' },
    })

    expect(store.get(key)?.branch).toBe('feature')
    expect(store.get(key)?.branchPinnedUntilRefresh).toBe(false)
  })
})

describe('migrateErrorHintFromForResolvedRepo', () => {
  it('returns the orphan probe-path key when toplevel resolves to a different key', () => {
    const tab = { workingDir: '/repo/pkg' }
    const status = create(GitRepoStatusSchema, { toplevel: '/repo', branch: 'main' })
    expect(migrateErrorHintFromForResolvedRepo('w1', tab, status)).toBe('w1\x00/repo/pkg')
  })

  it('returns undefined when tab already has gitToplevel', () => {
    const tab = { gitToplevel: '/repo', workingDir: '/repo/pkg' }
    const status = create(GitRepoStatusSchema, { toplevel: '/repo', branch: 'main' })
    expect(migrateErrorHintFromForResolvedRepo('w1', tab, status)).toBeUndefined()
  })

  // A tip needs a tab that the store wrote BEFORE this status resolved. Derive
  // the tab from the response itself and the two cases exclude each other, so
  // there is never anything to migrate. Both shapes below are what
  // `protoToAgentTabFields` produces for one response.
  it('has nothing to migrate for a tab derived from this very status', () => {
    const resolved = create(GitRepoStatusSchema, { toplevel: '/repo', branch: 'main' })
    expect(
      migrateErrorHintFromForResolvedRepo('w1', { workingDir: '/repo/pkg', gitToplevel: '/repo' }, resolved),
      'a resolved toplevel is on the tab too, so there is no orphan key',
    ).toBeUndefined()

    const unresolved = create(GitRepoStatusSchema, { branch: 'main' })
    expect(
      migrateErrorHintFromForResolvedRepo('w1', { workingDir: '/repo/pkg' }, unresolved),
      'an unresolved toplevel leaves no key to migrate TO',
    ).toBeUndefined()
  })
})

describe('patchFromNonRepoGetGitFileStatus', () => {
  it('clears git fields and keeps errorHint on the hinted key', () => {
    const key = repoKey('w1', '/repo')
    const mapped = patchFromNonRepoGetGitFileStatus('w1', create(GetGitFileStatusResponseSchema, {
      repoRoot: '',
      files: [],
      errorHint: 'not a git repository',
    }), key)

    expect(mapped.key).toBe(key)
    expect(mapped.patch).toMatchObject({
      workerId: 'w1',
      toplevel: '',
      branch: '',
      errorHint: 'not a git repository',
      files: [],
      diffAdded: 0,
      diffDeleted: 0,
      diffUntracked: 0,
      gitStatusSeen: true,
      branchPinnedUntilRefresh: false,
    })
  })
})

describe('protoToRepoGitPatch', () => {
  it('maps metadata fields only', () => {
    const patch = protoToRepoGitPatch('w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'feature',
      ahead: 2,
    }))
    expect(patch).toEqual({
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'feature',
      originUrl: '',
      repositoryKey: '',
      isWorktree: false,
      ahead: 2,
      behind: 0,
      conflicted: false,
      stashed: false,
      deleted: false,
      renamed: false,
      modified: false,
      typeChanged: false,
      added: false,
      untracked: false,
    })
    expect(patch).not.toHaveProperty('files')
  })
})

describe('upsertRepoGitFromProtoStatus', () => {
  it('preserves files when branch and toplevel are unchanged', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    const files = [
      { path: 'a.txt' } as never,
    ]
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'main',
      diffAdded: 5,
      files,
    })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
      ahead: 1,
    }))

    expect(store.get(key)?.ahead).toBe(1)
    expect(store.get(key)?.diffAdded).toBe(5)
    expect(store.get(key)?.files).toEqual(files)
  })

  it('keeps file-derived fields when branch changes on metadata upsert', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    const files = [
      { path: 'a.txt' } as never,
    ]
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'main',
      diffAdded: 5,
      files,
    })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'feature',
    }))

    expect(store.get(key)?.branch).toBe('feature')
    expect(store.get(key)?.diffAdded).toBe(5)
    expect(store.get(key)?.files).toEqual(files)
  })

  it('clears a probe-path orphan without copying its errorHint onto a resolved repo', () => {
    const store = createRepoGitStore()
    const orphanKey = repoKey('w1', '/repo/pkg')
    store.upsert(orphanKey, { workerId: 'w1', errorHint: 'not a git repository' })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
    }), { migrateErrorHintFrom: orphanKey })

    expect(store.get(orphanKey)).toBeUndefined()
    expect(store.get(repoKey('w1', '/repo'))?.errorHint).toBe('')
    expect(store.get(repoKey('w1', '/repo'))?.gitStatusSeen).toBe(true)
  })

  it('clears a probe-path orphan even when it has no errorHint', () => {
    const store = createRepoGitStore()
    const orphanKey = repoKey('w1', '/repo/pkg')
    store.upsert(orphanKey, { workerId: 'w1', errorHint: '' })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
    }), { migrateErrorHintFrom: orphanKey })

    expect(store.get(orphanKey)).toBeUndefined()
    expect(store.get(repoKey('w1', '/repo'))?.toplevel).toBe('/repo')
  })

  it('clears errorHint on identity-stable metadata upsert after recovery', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'main',
      errorHint: 'not a git repository',
    })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
      ahead: 1,
    }))

    expect(store.get(key)?.errorHint).toBe('')
    expect(store.get(key)?.ahead).toBe(1)
  })

  it('preserves a hydrated-repo errorHint across identity-stable metadata', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'main',
      repoRoot: '/repo',
      errorHint: 'dubious ownership',
      gitStatusSeen: true,
    })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
      ahead: 1,
    }))

    expect(store.get(key)?.errorHint).toBe('dubious ownership')
    expect(store.get(key)?.ahead).toBe(1)
  })

  it('does not keep a stale tip when the resolving status is otherwise hydrated', () => {
    const store = createRepoGitStore()
    const orphanKey = repoKey('w1', '/repo/pkg')
    store.upsert(orphanKey, { workerId: 'w1', errorHint: 'not a git repository' })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
      originUrl: 'git@example.com:o/r.git',
      repositoryKey: 'example.com/o/r',
      ahead: 2,
    }), { migrateErrorHintFrom: orphanKey })

    const key = repoKey('w1', '/repo')
    expect(store.get(key)?.errorHint).toBe('')
    expect(store.get(key)?.originUrl).toBe('git@example.com:o/r.git')
    expect(store.get(key)?.repositoryKey).toBe('example.com/o/r')

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
      originUrl: 'git@example.com:o/r.git',
      ahead: 2,
    }))

    expect(store.get(key)?.errorHint).toBe('')
  })

  it('clears errorHint when toplevel first resolves on a non-repo stub', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '',
      branch: '',
      errorHint: 'not a git repository',
    })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
    }))

    expect(store.get(key)?.errorHint).toBe('')
    expect(store.get(key)?.toplevel).toBe('/repo')
  })

  it('keeps pinned branch and files when a stale broadcast arrives', () => {
    const store = createRepoGitStore()
    const key = repoKey('w1', '/repo')
    const files = [
      { path: 'a.txt' } as never,
    ]
    store.upsert(key, {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'feature',
      branchPinnedUntilRefresh: true,
      diffAdded: 5,
      files,
    })

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/repo',
      branch: 'main',
      ahead: 1,
    }))

    expect(store.get(key)?.branch).toBe('feature')
    expect(store.get(key)?.diffAdded).toBe(5)
    expect(store.get(key)?.files).toEqual(files)
    expect(store.get(key)?.ahead).toBe(1)
  })
})

describe('repoGitView', () => {
  it('joins a tab repo identity to keyed store state', () => {
    const store = createRepoGitStore()
    store.upsert(repoKey('w1', '/repo'), {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'main',
      originUrl: 'git@example.com:o/r.git',
      repositoryKey: 'example.com/o/r',
      isWorktree: true,
      ahead: 2,
      behind: 1,
      conflicted: true,
      diffAdded: 10,
      diffDeleted: 3,
      diffUntracked: 1,
    })

    const view = repoGitView({ workerId: 'w1', gitToplevel: '/repo' }, store)

    expect(view.key).toBe('w1\x00/repo')
    expect(view.branchLabel).toBe('main')
    expect(view.originUrl).toBe('git@example.com:o/r.git')
    expect(view.repositoryKey).toBe('example.com/o/r')
    expect(view.isWorktree).toBe(true)
    expect(view.ahead).toBe(2)
    expect(view.behind).toBe(1)
    expect(view.conflicted).toBe(true)
    expect(view.diffStats).toEqual({ added: 10, deleted: 3, untracked: 1 })
    expect(view.isGitRepo).toBe(true)
  })

  it('returns the empty view when the tab has no repo key', () => {
    const store = createRepoGitStore()
    store.upsert(repoKey('w1', '/repo'), { workerId: 'w1', toplevel: '/repo', branch: 'main' })

    const view = repoGitView({ workerId: 'w1' }, store)

    expect(view.key).toBeUndefined()
    expect(view.branchLabel).toBeUndefined()
    expect(view.isGitRepo).toBe(false)
    expect(view.diffStats).toEqual({ added: 0, deleted: 0, untracked: 0 })
  })

  it('returns a keyed empty view when the store has no entry yet', () => {
    const store = createRepoGitStore()

    const view = repoGitView({ workerId: 'w1', gitToplevel: '/repo' }, store)

    expect(view.key).toBe('w1\x00/repo')
    expect(view.toplevel).toBe('/repo')
    expect(view.branchLabel).toBeUndefined()
    expect(view.originUrl).toBeUndefined()
    expect(view.repositoryKey).toBeUndefined()
    expect(view.isGitRepo).toBe(false)
    expect(view.diffStats).toEqual({ added: 0, deleted: 0, untracked: 0 })
  })

  it('does not treat a probe-path key as toplevel when the store has no entry', () => {
    const store = createRepoGitStore()
    const view = repoGitView(
      { workerId: 'w1', workingDir: '/repo/pkg' },
      store,
      { workingDir: '/repo/pkg' },
    )

    expect(view.key).toBe('w1\x00/repo/pkg')
    expect(view.toplevel).toBeUndefined()
    expect(view.isGitRepo).toBe(false)
  })

  it('reads canonical repo state for a file tab without gitToplevel', () => {
    const store = createRepoGitStore()
    store.upsert(repoKey('w1', '/repo'), {
      workerId: 'w1',
      toplevel: '/repo',
      branch: 'feature',
      diffAdded: 4,
    })

    const view = repoGitView(
      { workerId: 'w1', workingDir: '/repo/pkg' },
      store,
      { workingDir: '/repo/pkg' },
    )

    expect(view.key).toBe('w1\x00/repo')
    expect(view.branchLabel).toBe('feature')
    expect(view.repoRoot).toBeUndefined()
    expect(view.diffStats).toEqual({ added: 4, deleted: 0, untracked: 0 })
  })

  it('hydrates repoRoot from proto status and preserves it when a later proto omits repoRoot', () => {
    const store = createRepoGitStore()
    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/work/app-wt',
      repoRoot: '/work/app',
      branch: 'hotfix',
      isWorktree: true,
    }))

    expect(repoGitView({ workerId: 'w1', gitToplevel: '/work/app-wt' }, store).repoRoot).toBe('/work/app')

    upsertRepoGitFromProtoStatus(store, 'w1', create(GitRepoStatusSchema, {
      toplevel: '/work/app-wt',
      branch: 'hotfix-2',
      isWorktree: true,
    }))

    const view = repoGitView({ workerId: 'w1', gitToplevel: '/work/app-wt' }, store)
    expect(view.branchLabel).toBe('hotfix-2')
    expect(view.repoRoot).toBe('/work/app')
  })
})

describe('byReviewRisk', () => {
  const file = (path: string, linesAdded = 1, linesDeleted = 0) => create(GitBranchChangeSchema, { path, linesAdded, linesDeleted })
  const order = (files: GitBranchChange[]) => files.toSorted(byReviewRisk).map(f => f.path)

  it('puts schemas first, then the build, the source, the tests, and the documents', () => {
    const groups = [
      ['db/00001_initial.sql', 'proto/v1/git.proto', 'contracts/wire.json'],
      ['Taskfile.yaml', 'docker/Dockerfile.dev', '.github/workflows/ci.yaml', 'bun.lock', 'backend/go.sum', 'web/package-lock.json'],
      ['src/app.ts', 'package.json', 'src/contest.go', 'src/latest.ts'],
      ['src/app.test.ts', 'src/scope_test.go', 'tests/e2e/login.ts', 'testdata/case.json', 'pkg/test_login.py', 'src/app.spec.tsx'],
      ['README.md', 'docs/guide.html', 'site/intro.mdx'],
    ]
    const paths = groups.flat()
    const position = new Map(order(paths.toReversed().map(path => file(path))).map((path, i) => [path, i]))
    let first = 0
    for (const group of groups) {
      expect(group.map(path => position.get(path)!).toSorted((a, b) => a - b)).toEqual(group.map((_, i) => first + i))
      first += group.length
    }
  })

  it('puts the file with more changed lines first in a group, and then the path', () => {
    expect(order([file('b.ts', 3, 3), file('a.ts', 1), file('c.ts', 0, 9), file('Z.ts', 1)])).toEqual(['c.ts', 'b.ts', 'Z.ts', 'a.ts'])
  })

  it('compares review risk without flipping ties so desc puts highest risk first', () => {
    const schema = file('db/00001_initial.sql', 1)
    const docs = file('README.md', 50)
    const srcSmall = file('a.ts', 2)
    const srcLarge = file('b.ts', 20)
    const srcEqual = file('c.ts', 2)
    expect(compareReviewRisk(schema, docs)).toBeGreaterThan(0)
    expect(compareReviewRisk(docs, schema)).toBeLessThan(0)
    expect(compareReviewRisk(srcLarge, srcSmall)).toBeGreaterThan(0)
    expect(compareReviewRisk(srcSmall, srcEqual)).toBe(0)
  })
})

describe('toGitFilterTab and toFileOpenSource', () => {
  it('maps PrimaryFilesTab and UncommittedSubFilter cleanly', () => {
    expect(toGitFilterTab('all')).toBe('all')
    expect(toGitFilterTab('branch')).toBe('branch')
    expect(toGitFilterTab('changes', 'all')).toBe('changed')
    expect(toGitFilterTab('changes', 'staged')).toBe('staged')
    expect(toGitFilterTab('changes', 'unstaged')).toBe('unstaged')

    expect(toFileOpenSource('all')).toBe('all')
    expect(toFileOpenSource('branch')).toBe('branch')
    expect(toFileOpenSource('changes', 'all')).toBe('changed')
    expect(toFileOpenSource('changes', 'staged')).toBe('staged')
    expect(toFileOpenSource('changes', 'unstaged')).toBe('changed')
  })
})
