/// <reference types="vitest/globals" />
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { WorktreeBranchCleanupSchema, WorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/common_pb'
import { TabCloseOutcomeSchema } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { reportWorktreeRemoval, toastCloseFailure, warnKeptBranch, worktreeRemovalToast } from './closeResultToast'

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
}))

const KEPT_REASON = 'The branch moved to another commit before the Worker could delete it.'

const COMMIT = '4f0c2a7b9d1e6f3a5c8b0d2e4f6a8c1b3d5e7f90'
const copyCommit = {
  label: 'Copy Commit ID',
  run: expect.any(Function),
}

function removed(cleanup?: { branchName: string, keptReason?: string, deletedCommit?: string }): TabCloseOutcome {
  return create(TabCloseOutcomeSchema, {
    worktreeRemoval: WorktreeRemovalOutcome.REMOVED,
    ...(cleanup
      ? { branchCleanup: cleanup }
      : {}),
  })
}

function outcome(worktreeRemoval: WorktreeRemovalOutcome): TabCloseOutcome {
  return create(TabCloseOutcomeSchema, { worktreeRemoval })
}

describe('worktreeRemovalToast', () => {
  it('names a deleted branch beside the removed worktree', () => {
    expect(worktreeRemovalToast(removed({ branchName: 'feature/login' }), true))
      .toBe('Worktree and branch feature/login removed')
  })

  it('reports the removed worktree alone for a kept branch or no branch step', () => {
    expect(worktreeRemovalToast(removed({ branchName: 'feature/login', keptReason: KEPT_REASON }), true))
      .toBe('Worktree removed')
    expect(worktreeRemovalToast(removed(), true)).toBe('Worktree removed')
  })

  it('lets a removal win over a stale untracked snapshot', () => {
    expect(worktreeRemovalToast(removed(), false)).toBe('Worktree removed')
  })

  it('stays silent for a failure, which the close pipeline already warn-toasted', () => {
    expect(worktreeRemovalToast(outcome(WorktreeRemovalOutcome.FAILED), true)).toBeNull()
    expect(worktreeRemovalToast(outcome(WorktreeRemovalOutcome.FAILED), false)).toBeNull()
  })

  it('reports a live reference over a stale untracked snapshot', () => {
    expect(worktreeRemovalToast(outcome(WorktreeRemovalOutcome.STILL_REFERENCED), false))
      .toBe('Worktree still in use elsewhere')
  })

  it('reports "could not confirm" for an absent outcome, whatever the snapshot says', () => {
    expect(worktreeRemovalToast(undefined, true)).toBe('Could not confirm the worktree removal')
    expect(worktreeRemovalToast(undefined, false)).toBe('Could not confirm the worktree removal')
  })

  it('reads the inspect snapshot when the Worker reported no removal', () => {
    expect(worktreeRemovalToast(outcome(WorktreeRemovalOutcome.UNSPECIFIED), true)).toBe('Worktree not removed')
    expect(worktreeRemovalToast(outcome(WorktreeRemovalOutcome.UNSPECIFIED), false))
      .toBe('Worktree kept: LeapMux does not track it')
  })
})

describe('warnKeptBranch', () => {
  beforeEach(() => {
    vi.mocked(showWarnToast).mockClear()
  })

  it('warns with the branch and the Worker\'s reason', () => {
    warnKeptBranch(create(WorktreeBranchCleanupSchema, { branchName: 'feature/login', keptReason: KEPT_REASON }))
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith(`Kept branch feature/login. ${KEPT_REASON}`)
  })

  it.each([
    ['an absent cleanup', undefined],
    [
      'a deleted branch',
      create(WorktreeBranchCleanupSchema, { branchName: 'feature/login' }),
    ],
  ])('stays silent for %s', (_label, cleanup) => {
    warnKeptBranch(cleanup)
    expect(showWarnToast).not.toHaveBeenCalled()
  })
})

describe('reportWorktreeRemoval', () => {
  beforeEach(() => {
    vi.mocked(showInfoToast).mockClear()
    vi.mocked(showWarnToast).mockClear()
  })

  it('reports the branch kept during cancellation recovery without a restore action', () => {
    const keptReason = 'The Worker resumed cleanup after the worktree was gone.'
    reportWorktreeRemoval(removed({ branchName: 'topic', keptReason }), true)
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Worktree removed')
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith(`Kept branch topic. ${keptReason}`)
  })

  it('shows the removal and warns about a kept branch', () => {
    reportWorktreeRemoval(removed({ branchName: 'feature/login', keptReason: KEPT_REASON }), true)
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Worktree removed')
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith(`Kept branch feature/login. ${KEPT_REASON}`)
  })

  it('names a deleted branch and warns about nothing', () => {
    reportWorktreeRemoval(removed({ branchName: 'feature/login' }), true)
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Worktree and branch feature/login removed')
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it('gives the commit of a deleted branch', () => {
    reportWorktreeRemoval(removed({ branchName: 'feature/login', deletedCommit: COMMIT }), true)
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith(
      `Worktree and branch feature/login removed. The branch pointed at commit ${COMMIT}.`,
      copyCommit,
    )
  })

  it('gives the commit of a removed detached HEAD', () => {
    reportWorktreeRemoval(create(TabCloseOutcomeSchema, {
      worktreeRemoval: WorktreeRemovalOutcome.REMOVED,
      detachedHeadCommit: COMMIT,
    }), true)
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith(
      `Worktree removed. The detached HEAD pointed at commit ${COMMIT}.`,
      copyCommit,
    )
  })

  it('stays silent for a failure', () => {
    reportWorktreeRemoval(outcome(WorktreeRemovalOutcome.FAILED), true)
    expect(showInfoToast).not.toHaveBeenCalled()
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it('reports an absent outcome without a branch warning', () => {
    reportWorktreeRemoval(undefined, true)
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Could not confirm the worktree removal')
    expect(showWarnToast).not.toHaveBeenCalled()
  })
})

describe('toastCloseFailure', () => {
  beforeEach(() => {
    vi.mocked(showWarnToast).mockClear()
  })

  it('warns with the message and the detail of a partial failure', () => {
    toastCloseFailure(create(TabCloseOutcomeSchema, {
      failureMessage: 'Failed to remove worktree',
      failureDetail: 'git worktree remove: exit 128',
    }))
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to remove worktree: git worktree remove: exit 128')
  })

  it('warns with the message alone when the detail is empty', () => {
    toastCloseFailure(create(TabCloseOutcomeSchema, { failureMessage: 'Failed to remove worktree' }))
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to remove worktree')
  })

  it.each([
    ['an absent outcome', undefined],
    [
      'an outcome with no failure message',
      create(TabCloseOutcomeSchema, { failureDetail: 'ignored without a message' }),
    ],
  ])('stays silent for %s', (_label, response) => {
    toastCloseFailure(response)
    expect(showWarnToast).not.toHaveBeenCalled()
  })
})
