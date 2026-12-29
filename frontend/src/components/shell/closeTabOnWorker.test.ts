import type { MessageInitShape } from '@bufbuild/protobuf'
import type { CloseTabRequestSchema } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType, WorktreeAction, WorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/common_pb'
import { CloseTabResponseSchema, TabCloseOutcomeSchema } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { deliverTabCloseOutcome } from '~/lib/tabCloseOutcomes'
import { answerCloseTab } from '~/test-support/tabCloseOutcomes'
import { REMOVE_REVIEWED, REVIEWED_HEAD } from '~/test-support/worktreeCloseChoices'
import { closeTabOnWorker, KEEP_WORKTREE, NO_WORKTREE_CHOICE } from './closeTabOnWorker'

const closeTab = vi.hoisted(() => vi.fn<(workerId: string, request: MessageInitShape<typeof CloseTabRequestSchema>) => Promise<unknown>>())
vi.mock('~/api/workerRpc', () => ({
  workerTab: {
    closeTab,
  },
  // awaitTabCloseOutcome reads the identity signal of the open scope.
  channelManager: {
    captureOpenScope: () => ({
      identity: { signal: new AbortController().signal },
    }),
  },
}))

const showWarnToast = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', () => ({ showWarnToast }))

beforeEach(() => {
  closeTab.mockReset()
  showWarnToast.mockReset()
})

describe('closeTabOnWorker', () => {
  it('sends the tab, the worktree action, and the waiter\'s close id, and resolves with the outcome event', async () => {
    closeTab.mockImplementation(answerCloseTab({ worktreeRemoval: WorktreeRemovalOutcome.REMOVED }))

    const result = await closeTabOnWorker('w-1', { type: TabType.FILE, id: 'f-1' }, REMOVE_REVIEWED, 'Failed to close tab')

    expect(closeTab).toHaveBeenCalledExactlyOnceWith('w-1', {
      tab: { tabType: TabType.FILE, tabId: 'f-1' },
      worktreeAction: WorktreeAction.REMOVE,
      closeId: expect.any(String),
      expectedHeadCommit: REVIEWED_HEAD,
      forceWorktreeRemoval: false,
    })
    expect(closeTab.mock.calls[0]?.[1].closeId).not.toBe('')
    expect(result?.worktreeRemoval).toBe(WorktreeRemovalOutcome.REMOVED)
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it.each([
    [
      'a close without an answer says so',
      NO_WORKTREE_CHOICE,
      { worktreeAction: WorktreeAction.UNSPECIFIED },
    ],
    [
      'a KEEP close carries no pin',
      KEEP_WORKTREE,
      { worktreeAction: WorktreeAction.KEEP },
    ],
    [
      'a REMOVE close carries its pin and force=false',
      { action: WorktreeAction.REMOVE, expectedHeadCommit: 'c1' } as const,
      { worktreeAction: WorktreeAction.REMOVE, expectedHeadCommit: 'c1', forceWorktreeRemoval: false },
    ],
    [
      'a forced REMOVE close carries forceWorktreeRemoval=true and reviewedForceReasons',
      {
        action: WorktreeAction.REMOVE,
        expectedHeadCommit: 'c1',
        force: true,
        reviewedForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
      } as const,
      {
        worktreeAction: WorktreeAction.REMOVE,
        expectedHeadCommit: 'c1',
        forceWorktreeRemoval: true,
        reviewedForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
      },
    ],
    [
      'a non-forced REMOVE close omits reviewedForceReasons even when supplied',
      {
        action: WorktreeAction.REMOVE,
        expectedHeadCommit: 'c1',
        force: false,
        reviewedForceReasons: ['The worktree has uncommitted or untracked changes'],
      } as const,
      { worktreeAction: WorktreeAction.REMOVE, expectedHeadCommit: 'c1', forceWorktreeRemoval: false },
    ],
    [
      'a REMOVE close of an unborn HEAD carries the empty pin',
      { action: WorktreeAction.REMOVE, expectedHeadCommit: '' } as const,
      { worktreeAction: WorktreeAction.REMOVE, expectedHeadCommit: '', forceWorktreeRemoval: false },
    ],
  ])('sends the exact request: %s', async (_label, worktree, expected) => {
    closeTab.mockImplementation(answerCloseTab({}))

    await closeTabOnWorker('w-1', { type: TabType.AGENT, id: 'a-1' }, worktree, 'Failed to close agent')

    const { closeId, ...request } = closeTab.mock.calls[0]![1]
    expect(closeId).not.toBe('')
    expect(request).toStrictEqual({
      tab: { tabType: TabType.AGENT, tabId: 'a-1' },
      ...expected,
    })
  })

  it('resolves with an outcome that arrives before the reply', async () => {
    let acknowledge: (() => void) | undefined
    closeTab.mockImplementation((workerId, request) => {
      deliverTabCloseOutcome(workerId, request.closeId ?? '', create(TabCloseOutcomeSchema, { worktreeRemoval: WorktreeRemovalOutcome.STILL_REFERENCED }))
      return new Promise((resolve) => {
        acknowledge = () => resolve(create(CloseTabResponseSchema))
      })
    })

    const closing = closeTabOnWorker('w-1', { type: TabType.AGENT, id: 'a-1' }, REMOVE_REVIEWED, 'Failed to close agent')
    acknowledge?.()

    expect((await closing)?.worktreeRemoval).toBe(WorktreeRemovalOutcome.STILL_REFERENCED)
  })

  it('shows a partial failure of the outcome, and still resolves with the outcome', async () => {
    closeTab.mockImplementation(answerCloseTab({ failureMessage: 'Could not remove the worktree', failureDetail: 'locked' }))

    const result = await closeTabOnWorker('w-1', { type: TabType.AGENT, id: 'a-1' }, REMOVE_REVIEWED, 'Failed to close agent')

    expect(result?.failureMessage).toBe('Could not remove the worktree')
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not remove the worktree: locked')
  })

  it('shows the failure label and resolves undefined when the RPC rejects', async () => {
    const error = new Error('worker unreachable')
    closeTab.mockRejectedValue(error)

    const result = await closeTabOnWorker('w-1', { type: TabType.TERMINAL, id: 't-1' }, KEEP_WORKTREE, 'Failed to close terminal')

    expect(result).toBeUndefined()
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to close terminal', error)
  })

  it('sends nothing without a worker, and warns that a REMOVE cannot reach the worktree', async () => {
    const result = await closeTabOnWorker('', { type: TabType.AGENT, id: 'a-1' }, REMOVE_REVIEWED, 'Failed to close agent')

    expect(result).toBeUndefined()
    expect(closeTab).not.toHaveBeenCalled()
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Closed the tab, but could not remove its worktree (no connection to the Worker).')
  })

  it('sends nothing and warns about nothing without a worker for a KEEP', async () => {
    const result = await closeTabOnWorker('', { type: TabType.AGENT, id: 'a-1' }, KEEP_WORKTREE, 'Failed to close agent')

    expect(result).toBeUndefined()
    expect(closeTab).not.toHaveBeenCalled()
    expect(showWarnToast).not.toHaveBeenCalled()
  })
})
