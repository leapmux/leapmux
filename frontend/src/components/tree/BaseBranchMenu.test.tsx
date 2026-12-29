import type { BranchChanges } from '~/stores/branchChanges'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { GitBranchChangeSchema, ListGitBranchesResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { repoKey } from '~/stores/repoGit'
import { resetReviewBases, reviewBaseOf, reviewBases, setReviewBase } from '~/stores/reviewBases'
import { settle } from '~/test-support/async'
import { menuOptionLabels } from '~/test-support/menu'
import { BaseBranchMenu } from './BaseBranchMenu'

vi.mock('~/api/workerRpc', () => ({ workerGit: { listGitBranches: vi.fn() } }))

const listBranches = vi.mocked(workerGit.listGitBranches)
const KEY = repoKey('w1', '/repo')
const MENU = 'files-base-branch-menu'

function changes(init: Partial<BranchChanges> & { count?: number } = {}): BranchChanges {
  const { count = 4, ...rest } = init
  return {
    repoRoot: '/repo',
    branch: 'feat',
    baseRef: 'main',
    chosenBase: '',
    defaultBaseRef: 'main',
    files: Array.from({ length: count }, (_, i) => create(GitBranchChangeSchema, { path: `${i}.ts` })),
    truncated: false,
    error: '',
    ...rest,
  }
}

const trigger = () => screen.getByTestId('files-base-branch')

async function open() {
  fireEvent.click(trigger())
  await settle()
}

const pick = (value: string) => fireEvent.click(screen.getByTestId(`files-base-branch-option-${value}`))

beforeEach(() => {
  vi.resetAllMocks()
  resetReviewBases()
  setReviewBase(KEY, '')
  listBranches.mockResolvedValue(create(ListGitBranchesResponseSchema, {
    currentBranch: 'feat',
    branches: [{ name: 'feat' }, { name: 'main' }, { name: 'release/1.4' }, { name: 'origin/feat', isRemote: true }, { name: 'origin/main', isRemote: true }],
  }))
})

describe('BaseBranchMenu', () => {
  it.each([
    [undefined, 'Loading changes…'],
    [changes(), '4 changed since main'],
    [changes({ baseRef: 'refs/heads/release/1.4', count: 0 }), '0 changed since release/1.4'],
    [changes({ baseRef: 'refs/remotes/origin/main', truncated: true }), '4+ changed since origin/main'],
    [changes({ baseRef: 'refs/heads/release/1.4', count: 0, error: 'no common history' }), 'Changes since release/1.4'],
    [changes({ baseRef: '', count: 0, error: 'no default base' }), 'Choose a Base Branch'],
  ])('says how much the branch changes', (state, label) => {
    render(() => <BaseBranchMenu repoKey={KEY} changes={state} />)
    expect(trigger()).toHaveTextContent(label)
    expect(listBranches).not.toHaveBeenCalled()
  })

  it('loads the branches when it opens, and offers all but the current one', async () => {
    render(() => <BaseBranchMenu repoKey={KEY} changes={changes()} />)
    await open()
    expect(listBranches).toHaveBeenCalledExactlyOnceWith('w1', { path: '/repo' })
    expect(menuOptionLabels(MENU)).toEqual(['Default Base', 'main', 'release/1.4', 'origin/feat', 'origin/main'])
    expect(screen.getByTestId('files-base-branch-option-default')).toHaveTextContent('main')
    expect(screen.getByTestId('files-base-branch-option-default')).toHaveAttribute('aria-checked', 'true')
  })

  it('stores the full ref of a choice, and Default Base stores an empty entry', async () => {
    render(() => <BaseBranchMenu repoKey={KEY} changes={changes()} />)
    await open()
    pick('refs/heads/release/1.4')
    expect(reviewBases()).toEqual({ [KEY]: 'refs/heads/release/1.4' })
    await open()
    expect(screen.getByTestId('files-base-branch-option-refs/heads/release/1.4')).toHaveAttribute('aria-checked', 'true')
    pick('refs/remotes/origin/main')
    expect(reviewBases()).toEqual({ [KEY]: 'refs/remotes/origin/main' })
    await open()
    pick('default')
    // Without the entry, an open file tab would go back to the base of its opening.
    expect(reviewBases()).toEqual({ [KEY]: '' })
  })

  it('finds a branch by a part of its name', async () => {
    render(() => <BaseBranchMenu repoKey={KEY} changes={changes()} />)
    await open()
    const filter = screen.getByPlaceholderText('Filter branches…')
    fireEvent.input(filter, { target: { value: 'rel' } })
    expect(menuOptionLabels(MENU)).toEqual(['release/1.4'])
    fireEvent.keyDown(filter, { key: 'Enter' })
    expect(reviewBaseOf(KEY)).toBe('refs/heads/release/1.4')
  })

  it('keeps Default Base usable while the branches do not load', async () => {
    listBranches.mockRejectedValueOnce(new Error('the Worker is offline'))
    setReviewBase(KEY, 'refs/heads/release/1.4')
    render(() => <BaseBranchMenu repoKey={KEY} changes={changes({ error: 'x' })} />)
    await open()
    expect(screen.getByTestId(MENU)).toHaveTextContent('the Worker is offline')
    expect(menuOptionLabels(MENU)).toEqual(['Default Base'])
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Branches', hidden: true }))
    await settle()
    expect(screen.getByTestId(MENU)).not.toHaveTextContent('the Worker is offline')
    expect(menuOptionLabels(MENU)).toHaveLength(5)
    pick('default')
    expect(reviewBaseOf(KEY)).toBe('')
  })

  it('ignores an answer that arrives after the menu is gone', async () => {
    const [shown, setShown] = createSignal(true)
    render(() => <Show when={shown()}><BaseBranchMenu repoKey={KEY} changes={changes()} /></Show>)
    fireEvent.click(trigger())
    setShown(false)
    await settle()
    expect(screen.queryByTestId(MENU)).toBeNull()
  })
})
