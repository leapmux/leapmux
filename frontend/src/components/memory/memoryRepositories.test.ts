import type { RepoGitState } from '~/stores/repoGit'
import { describe, expect, it } from 'vitest'
import { checkoutOf, repositoriesOf } from './memoryRepositories'

function checkout(state: Partial<RepoGitState>): RepoGitState {
  return { workerId: 'a', toplevel: '/src/app', repoRoot: '', branch: 'main', originUrl: '', repositoryKey: 'github.com/acme/app', isWorktree: false, ...state } as RepoGitState
}

describe('repositoriesOf', () => {
  it('lists each repository once, in the spelling of its URL, and a local one by its folder', () => {
    expect(repositoriesOf({
      1: checkout({ originUrl: 'git@github.com:Acme/App.git' }),
      2: checkout({ workerId: 'b' }),
      3: checkout({ repositoryKey: 'local/1', toplevel: '/src/worktree', repoRoot: '/src/notes' }),
      4: checkout({ repositoryKey: '' }),
    })).toEqual([{ key: 'github.com/acme/app', label: 'github.com/Acme/App' }, { key: 'local/1', label: 'notes' }])
  })
})

describe('checkoutOf', () => {
  const online = (id: string) => id !== 'off'
  const KEYS = ['github.com/acme/app', 'git.example.com/acme/app']

  it('takes a main checkout on an online machine before a worktree', () => {
    expect(checkoutOf({
      1: checkout({ workerId: 'off' }),
      2: checkout({ toplevel: '/src/app-worktrees/x', isWorktree: true }),
      3: checkout({ workerId: 'b', repositoryKey: 'git.example.com/acme/app', branch: 'dev' }),
    }, KEYS, online)).toEqual({ kind: 'repo', workerId: 'b', gitToplevel: '/src/app', isWorktree: false, currentBranch: 'dev' })
  })

  it('takes a worktree when nothing else is there, and nothing without a checkout', () => {
    expect(checkoutOf({ 1: checkout({ isWorktree: true }) }, KEYS, online)).toMatchObject({ isWorktree: true })
    expect(checkoutOf({ 1: checkout({ workerId: 'off' }), 2: checkout({ repositoryKey: 'x/y' }), 3: checkout({ toplevel: '' }) }, KEYS, online)).toBeUndefined()
  })
})
