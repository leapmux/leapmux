import type { CloseCheckout, CloseTabTreeReview, PreparedPush } from './CloseTabTreeDialog'
import type { BranchGitState } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCommitComparisonBasis, GitCommitComparisonFailure, LastTabCloseTarget, TabCloseCheckoutDisposition, TabCloseCheckoutReviewSchema, TabCloseReviewedPushSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { deferred } from '~/test-support/async'
import { makeCommitLoss, makeWorktreeRemovalVerdict, splitBranchGitFixture } from '~/test-support/gitBranchFixtures'
import { CloseTabTreeDialog } from './CloseTabTreeDialog'
import { RemoveStaleTabDialog } from './RemoveStaleTabDialog'

function checkout(path: string, token: string): CloseCheckout {
  return {
    workerId: 'worker',
    review: create(TabCloseCheckoutReviewSchema, {
      target: LastTabCloseTarget.WORKTREE,
      checkoutPath: path,
      branchName: path.slice(1),
      disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
      removalSelectionId: token,
    }),
  }
}

const reviewedPush = create(TabCloseReviewedPushSchema, {
  selectionId: 'push-proof',
  sourceRef: 'refs/heads/main',
  sourceCommit: 'abcdef1234567890',
  destinationLabel: 'repository',
  destinationRef: 'refs/heads/main',
})

describe('CloseTabTreeDialog', () => {
  it('counts a File in both checkout rows and distinguishes identical paths on different Workers', () => {
    const tab = {
      type: TabType.FILE,
      id: 'file',
      workspaceId: 'ws',
    } satisfies FileTab
    const [liveTab, setLiveTab] = createSignal<FileTab>()
    const working = checkout('/working', 'working-proof')
    const linked = checkout('/linked', 'linked-proof')
    const otherWorker = {
      ...checkout('/working', 'other-proof'),
      workerId: 'other-worker',
    }
    const dependency = create(TabIdentSchema, { tabId: tab.id, tabType: tab.type })
    working.review.tabs = [dependency]
    linked.review.tabs = [dependency]
    otherWorker.review.tabs = [
      create(TabIdentSchema, { tabId: 'other-file', tabType: TabType.FILE }),
    ]
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [tab],
          busy: [],
          hints: [],
          checkouts: [working, linked, otherWorker],
        }}
        lookupTab={(type, id) => type === tab.type && id === tab.id
          ? liveTab()
          : undefined}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const dialog = within(screen.getByRole('dialog'))
    expect(dialog.getByRole('button', { name: 'Cancel' })).toHaveClass('outline')
    expect(dialog.getByText('File', { exact: true })).toBeVisible()
    setLiveTab({ ...tab, filePath: '/linked/README.md' })
    expect(dialog.getAllByText('README.md')).toHaveLength(1)
    expect(within(dialog.getByRole('group', { name: 'working · Worker worker' })).getByText('1 tab uses this checkout')).toBeVisible()
    expect(within(dialog.getByRole('group', { name: 'linked' })).getByText('1 tab uses this checkout')).toBeVisible()
    expect(within(dialog.getByRole('group', { name: 'working · Worker other-worker' })).getByText('1 tab uses this checkout')).toBeVisible()
  })

  it('explains a checkout whose reviewed push is unavailable', () => {
    const review: CloseTabTreeReview = {
      tabs: [],
      busy: [],
      hints: [],
      checkouts: [
        {
          workerId: 'worker',
          review: create(TabCloseCheckoutReviewSchema, {
            target: LastTabCloseTarget.BRANCH,
            branchName: 'main',
            checkoutPath: '/repository',
            pushUnavailableReason: 'This checkout has multiple Push destinations.',
          }),
        },
      ],
    }
    render(() => <CloseTabTreeDialog review={review} onCancel={vi.fn()} onCloseTabs={vi.fn()} onPreparePush={vi.fn()} onPush={vi.fn()} />)

    expect(screen.getByText('This checkout has multiple Push destinations.')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Push Reviewed Commits…' })).not.toBeInTheDocument()
  })

  it('checks the push only when the user opens it, and keeps the close available meanwhile', async () => {
    const row = checkout('/repo', '')
    row.review.pushWorkingDir = '/repo'
    const reply = deferred<PreparedPush>()
    const preparePush = vi.fn<(row: CloseCheckout) => Promise<PreparedPush>>()
      .mockReturnValueOnce(reply.promise)
      .mockResolvedValueOnce({ push: reviewedPush })
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          checkouts: [row],
          hints: [],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={preparePush}
        onPush={vi.fn()}
      />
    ))
    expect(preparePush).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Push Reviewed Commits…' }))
    expect(preparePush).toHaveBeenCalledExactlyOnceWith(row)
    expect(screen.getByRole('button', { name: 'Checking Push' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Close 0 Tabs' })).toBeEnabled()

    reply.resolve({ unavailableReason: 'The Worker could not verify Push access.' })
    await waitFor(() => expect(screen.getByText('The Worker could not verify Push access.')).toBeVisible())
    expect(screen.queryByRole('button', { name: 'Push Commit' })).not.toBeInTheDocument()

    // The user can try again, for example after a sign-in.
    fireEvent.click(screen.getByRole('button', { name: 'Push Reviewed Commits…' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Push Commit' })).toBeEnabled())
    expect(screen.queryByText('The Worker could not verify Push access.')).not.toBeInTheDocument()
  })

  it('states that deleting a reviewed worktree also deletes its branch', () => {
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          checkouts: [
            checkout('/child', 'child-proof'),
          ],
          hints: [],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const group = within(screen.getByRole('group', { name: 'child' }))
    const note = 'Deleting the worktree also deletes its branch.'
    expect(group.getAllByText(note).filter(element => element.tagName === 'P')).toHaveLength(1)
    expect(group.queryByText('Deleting the worktree keeps the branch.')).toBeNull()
  })

  it('states an unverified worktree error once and keeps its removal refused', () => {
    const row = checkout('/linked', '')
    row.review.disposition = TabCloseCheckoutDisposition.UNVERIFIED
    row.review.errorHint = 'Could not verify the linked checkout.'
    row.review.worktreeRemovalVerdict = makeWorktreeRemovalVerdict(row.review.errorHint)
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          checkouts: [row],
          hints: [],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const group = within(screen.getByRole('group', { name: 'linked' }))
    const notes = (text: string) => group.getAllByText(text).filter(element => element.tagName === 'P')
    // The refused option also carries the reason as its tooltip description.
    expect(notes('Could not verify the linked checkout.')).toHaveLength(1)
    expect(group.getByRole('radio', { name: 'Delete Worktree' })).toHaveAttribute('aria-disabled', 'true')
  })

  it('adds the removal refusal when it differs from the verification error', () => {
    const row = checkout('/linked', '')
    row.review.disposition = TabCloseCheckoutDisposition.UNVERIFIED
    row.review.errorHint = 'Could not verify the linked checkout.'
    row.review.worktreeRemovalVerdict = makeWorktreeRemovalVerdict('The selected checkout changed.')
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          checkouts: [row],
          hints: [],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const group = within(screen.getByRole('group', { name: 'linked' }))
    const notes = (text: string) => group.getAllByText(text).filter(element => element.tagName === 'P')
    expect(notes('Could not verify the linked checkout.')).toHaveLength(1)
    const alert = group.getByRole('alert')
    expect(alert).toHaveAttribute('data-variant', 'danger')
    expect(alert).toHaveTextContent('The selected checkout changed.')
  })

  it('shows one comparison notice for a verified checkout that can still be deleted', () => {
    const row = checkout('/linked', 'linked-proof')
    row.review.gitState = {
      $typeName: 'leapmux.v1.BranchGitState',
      comparison: {
        $typeName: 'leapmux.v1.GitCommitComparison',
        basis: GitCommitComparisonBasis.UPSTREAM,
        result: { case: 'unavailable', value: GitCommitComparisonFailure.NO_ORIGIN },
      },
    } as BranchGitState
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          checkouts: [row],
          hints: [],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const group = within(screen.getByRole('group', { name: 'linked' }))
    expect(group.getAllByText('Commit comparison is unavailable because origin is not configured.')).toHaveLength(1)
    expect(group.getAllByText('linked')).toHaveLength(1)
    expect(group.getAllByText('/linked')).toHaveLength(1)
    expect(group.queryByTestId('working-tree-rows')).toBeNull()
    expect(group.getByRole('radio', { name: 'Delete Worktree' })).toBeEnabled()
  })

  it('shows an unverified regular checkout diagnostic within its review row', () => {
    const row = checkout('/linked-file', '')
    row.review.target = LastTabCloseTarget.BRANCH
    row.review.disposition = TabCloseCheckoutDisposition.UNVERIFIED
    row.review.errorHint = 'Could not verify the linked checkout.'
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          checkouts: [row],
          hints: [],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const group = within(screen.getByRole('group', { name: 'linked-file' }))
    expect(group.getByText(row.review.errorHint)).toBeVisible()
  })

  it('keeps tabs live during a reviewed push and clears only the changed removal choice', async () => {
    const branch: CloseCheckout = {
      workerId: 'worker',
      review: create(TabCloseCheckoutReviewSchema, {
        target: LastTabCloseTarget.BRANCH,
        checkoutPath: '/primary',
        branchName: 'main',
        disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
        pushWorkingDir: '/primary',
      }),
    }
    const stable = checkout('/stable', 'stable-proof')
    const [review, setReview] = createSignal<CloseTabTreeReview>({
      tabs: [
        {
          type: TabType.AGENT,
          id: 'agent',
          title: 'Busy child',
          workspaceId: 'ws',
        },
      ],
      checkouts: [
        branch,
        checkout('/changed', 'old-proof'),
        stable,
      ],
      hints: ['The Worker could not inspect terminal activity.'],
      busy: [
        {
          tab: { type: TabType.AGENT, id: 'agent', workspaceId: 'ws' },
          title: 'Busy child',
          reason: { kind: 'agent-work', activeBackgroundTasks: [], activeChildAgents: [] },
        },
      ],
    })
    const reply = deferred<string>()
    const close = vi.fn()
    const push = vi.fn(() => reply.promise)
    const preparePush = vi.fn(() => Promise.resolve({ push: reviewedPush }))
    render(() => (
      <CloseTabTreeDialog review={review()} onCancel={() => {}} onCloseTabs={close} onPreparePush={preparePush} onPush={push} />
    ))
    const dialog = screen.getByRole('dialog')
    const changed = () => within(dialog).getByRole('group', { name: 'changed' })
    const keep = () => within(dialog).getByRole('group', { name: 'stable' })
    expect(within(dialog).getByRole('region', { name: 'Activity for Busy child' })).toBeVisible()
    expect(within(dialog).getByText('The Worker could not inspect terminal activity.')).toBeVisible()
    expect(within(dialog).getByText('Keep files')).toBeVisible()
    fireEvent.click(within(changed()).getByRole('radio', { name: 'Delete Worktree' }))
    fireEvent.click(within(keep()).getByRole('radio', { name: 'Delete Worktree' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Push Reviewed Commits…' }))
    await waitFor(() => expect(within(dialog).getByText(/abcdef1234/)).toBeVisible())
    fireEvent.click(within(dialog).getByRole('button', { name: 'Push Commit' }))
    expect(push).toHaveBeenCalledExactlyOnceWith(branch, reviewedPush)
    expect(within(dialog).getByRole('button', { name: /Close 1 Tab/ })).toBeDisabled()
    expect(close).not.toHaveBeenCalled()
    setReview(previous => ({
      ...previous,
      checkouts: [
        branch,
        checkout('/changed', ''),
        stable,
      ],
    }))
    reply.resolve('The remote update could not be confirmed.')
    await waitFor(() => expect(within(dialog).getByText('The remote update could not be confirmed.')).toBeVisible())
    expect(within(changed()).getByRole('radio', { name: 'Keep Worktree' })).toHaveAttribute('aria-checked', 'true')
    expect(within(keep()).getByRole('radio', { name: 'Delete Worktree' })).toHaveAttribute('aria-checked', 'true')
    expect(within(dialog).getByRole('button', { name: 'Close 1 Tab and Delete 1 Worktree' })).toBeEnabled()
  })

  it('shows a non-destructive reassurance note when closing a tree containing artifact tabs', () => {
    const review: CloseTabTreeReview = {
      tabs: [
        {
          type: TabType.AGENT,
          id: 'ag-1',
          title: 'Planner',
          workspaceId: 'ws',
        },
        {
          type: TabType.ARTIFACT,
          id: 'art-1',
          title: 'Architecture Plan',
          workspaceId: 'ws',
        },
      ],
      busy: [],
      checkouts: [],
      hints: [],
    }
    const { unmount } = render(() => (
      <CloseTabTreeDialog review={review} onCancel={vi.fn()} onCloseTabs={vi.fn()} onPreparePush={vi.fn()} onPush={vi.fn()} />
    ))
    expect(screen.getByTestId('close-tab-tree-artifact-note')).toHaveTextContent(
      'Artifact tabs close as viewers; saved artifacts remain in the Artifacts catalog.',
    )
    unmount()

    render(() => (
      <CloseTabTreeDialog
        review={{
          ...review,
          tabs: [review.tabs[0]!],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    expect(screen.queryByTestId('close-tab-tree-artifact-note')).toBeNull()
  })

  it('renders Force delete pill and warning callout for forceable checkouts, updates footer label, and forwards the chosen checkout', async () => {
    const forceable = checkout('/submod', 'submod-proof')
    forceable.review.worktreeRemovalVerdict = makeWorktreeRemovalVerdict(undefined, [
      'Initialized submodule "vendor/lib" (its contents were not inspected)',
    ])
    const blocked = checkout('/locked', '')
    blocked.review.worktreeRemovalVerdict = makeWorktreeRemovalVerdict('This worktree is locked. Unlock it with `git worktree unlock` first.')
    const onCloseTabs = vi.fn<(selected: ReadonlySet<string>) => Promise<string | undefined>>(async () => undefined)
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [
            {
              type: TabType.AGENT,
              id: 'a-1',
              title: 'Claude',
              workspaceId: 'ws',
            },
          ],
          busy: [],
          hints: [],
          checkouts: [forceable, blocked],
        }}
        onCancel={vi.fn()}
        onCloseTabs={onCloseTabs}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))

    const submodGroup = within(screen.getByRole('group', { name: 'submod' }))
    expect(submodGroup.getByText('Initialized submodule "vendor/lib" (its contents were not inspected)')).toBeVisible()
    const forceRadio = submodGroup.getByRole('radio', { name: 'Force Delete' })
    expect(forceRadio).toBeEnabled()

    const lockedGroup = within(screen.getByRole('group', { name: 'locked' }))
    expect(lockedGroup.getByRole('radio', { name: 'Delete Worktree' })).toHaveAttribute('aria-disabled', 'true')
    const lockedAlert = lockedGroup.getByRole('alert')
    expect(lockedAlert).toHaveAttribute('data-variant', 'danger')
    expect(lockedAlert).toHaveTextContent('This worktree is locked.')
    expect(lockedGroup.getByRole('heading', { level: 4, name: 'locked' })).toBeInTheDocument()
    expect(lockedGroup.getByRole('img', { name: 'Worktree' })).toBeInTheDocument()

    fireEvent.click(forceRadio)
    const submitBtn = screen.getByRole('button', { name: 'Close 1 Tab and Force Delete 1 Worktree' })
    fireEvent.click(submitBtn)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Confirm Close 1 Tab and Force Delete 1 Worktree' })).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Close 1 Tab and Force Delete 1 Worktree' }))

    await waitFor(() => expect(onCloseTabs).toHaveBeenCalledOnce())
    const selectedKeys = onCloseTabs.mock.calls[0]![0]
    expect(selectedKeys.size).toBe(1)
    expect(selectedKeys.has(JSON.stringify(['worker', '/submod', 'submod']))).toBe(true)
  })

  // Keep deletes nothing, so a close that keeps each worktree states no loss.
  it('states the lost commits only for a worktree that is set to Force delete', () => {
    const loss = makeCommitLoss(2, 'feat')
    const row = checkout('/feat', 'feat-proof')
    row.review.worktreeRemovalVerdict = makeWorktreeRemovalVerdict(undefined, [], loss)
    row.review.gitState = splitBranchGitFixture({ unpushedCommitCount: 5 }).gitState
    const onCloseTabs = vi.fn<(selected: ReadonlySet<string>) => Promise<string | undefined>>(async () => undefined)
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          hints: [],
          checkouts: [row],
        }}
        onCancel={vi.fn()}
        onCloseTabs={onCloseTabs}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const group = within(screen.getByRole('group', { name: 'feat' }))
    const expectKeep = () => {
      expect(group.queryByText(loss.reason)).toBeNull()
      expect(group.queryByRole('alert')).toBeNull()
      expect(group.getByText(/5 commits/)).toHaveTextContent('5 commits not pushed.')
      expect(screen.getByRole('button', { name: 'Close 0 Tabs' })).toBeEnabled()
    }
    expectKeep()

    fireEvent.click(group.getByRole('radio', { name: 'Force Delete' }))
    expect(group.getByRole('alert')).toHaveTextContent(loss.reason)
    expect(group.queryByText(/not pushed/)).toBeNull()
    expect(group.getByText('Deleting the worktree also deletes its branch.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Close 0 Tabs and Force Delete 1 Worktree' })).toBeEnabled()

    fireEvent.click(group.getByRole('radio', { name: 'Keep Worktree' }))
    expectKeep()
    fireEvent.click(screen.getByRole('button', { name: 'Close 0 Tabs' }))
    expect(onCloseTabs).toHaveBeenCalledExactlyOnceWith(new Set())
  })

  it('keeps the warning about uncommitted changes beside Keep and adds the lost commits for Force delete', () => {
    const loss = makeCommitLoss(1, 'feat')
    const uncommitted = 'The worktree has uncommitted or untracked changes'
    const row = checkout('/feat', 'feat-proof')
    row.review.worktreeRemovalVerdict = makeWorktreeRemovalVerdict(undefined, [uncommitted], loss)
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          hints: [],
          checkouts: [row],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const group = within(screen.getByRole('group', { name: 'feat' }))
    const reasons = () => within(group.getByRole('alert')).getAllByRole('listitem').map(item => item.textContent)
    expect(reasons()).toEqual([uncommitted])
    fireEvent.click(group.getByRole('radio', { name: 'Force Delete' }))
    expect(reasons()).toEqual([uncommitted, loss.reason])
    expect(group.getByText('Force deleting removes this worktree, discards uncommitted or uninspected contents, and deletes its branch.')).toBeVisible()
  })

  it('suppresses the clean summary when force reasons mark the working tree uninspected and labels main checkouts', () => {
    const submod = checkout('/submod', 'submod-proof')
    submod.review.worktreeRemovalVerdict = makeWorktreeRemovalVerdict(undefined, [
      'Initialized submodule "vendor/lib" (its contents were not inspected)',
    ])
    submod.review.gitState = {
      $typeName: 'leapmux.v1.BranchGitState',
      hasUncommittedChanges: false,
      upstreamExists: true,
      comparison: {
        $typeName: 'leapmux.v1.GitCommitComparison',
        basis: GitCommitComparisonBasis.UPSTREAM,
        result: { case: 'aheadCount', value: 0 },
      },
    } as BranchGitState
    const main = checkout('/main', '')
    main.review.target = LastTabCloseTarget.BRANCH
    main.review.disposition = TabCloseCheckoutDisposition.STILL_IN_USE
    render(() => (
      <CloseTabTreeDialog
        review={{
          tabs: [],
          busy: [],
          hints: [],
          checkouts: [submod, main],
        }}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn()}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const submodGroup = within(screen.getByRole('group', { name: 'submod' }))
    expect(submodGroup.queryByText('No uncommitted changes or commits ahead of the upstream.')).toBeNull()
    const mainGroup = within(screen.getByRole('group', { name: 'main' }))
    expect(mainGroup.getByRole('img', { name: 'Branch' })).toBeInTheDocument()
  })

  it('disables close submit and shows warning alert and Pinned badges when review contains pinned tabs (with and without onMove)', () => {
    const pinnedReview: CloseTabTreeReview = {
      tabs: [
        { type: TabType.AGENT, id: 'a-1', title: 'Backend API', workspaceId: 'ws', pinned: true },
        { type: TabType.TERMINAL, id: 't-1', title: 'Terminal — logs', workspaceId: 'ws', pinned: true },
        { type: TabType.AGENT, id: 'a-2', title: 'Review PR', workspaceId: 'ws', pinned: false },
      ],
      busy: [],
      checkouts: [],
      hints: [],
    }
    const onMove = vi.fn()
    const onCancel = vi.fn()
    const onCloseTabs = vi.fn(async () => undefined)
    const { unmount } = render(() => (
      <CloseTabTreeDialog
        review={pinnedReview}
        onMove={onMove}
        onCancel={onCancel}
        onCloseTabs={onCloseTabs}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))

    const alert = screen.getByTestId('close-tab-tree-pinned-alert')
    expect(alert).toHaveAttribute('data-variant', 'warning')
    expect(alert).toHaveTextContent('2 pinned tabs cannot be closed. Unpin them first, or move all tabs to another tile.')
    expect(screen.getAllByText('Pinned')).toHaveLength(2)
    expect(screen.getByRole('button', { name: 'Close 3 Tabs' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Move Tabs' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Move Tabs' }))
    expect(onMove).toHaveBeenCalledOnce()
    unmount()

    render(() => (
      <CloseTabTreeDialog
        review={{ ...pinnedReview, tabs: [pinnedReview.tabs[0]!, pinnedReview.tabs[2]!] }}
        onCancel={onCancel}
        onCloseTabs={onCloseTabs}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const singularAlert = screen.getByTestId('close-tab-tree-pinned-alert')
    expect(singularAlert).toHaveTextContent('1 pinned tab cannot be closed. Unpin it first.')
    expect(singularAlert.textContent).not.toContain('move all tabs')
    expect(screen.getByRole('button', { name: 'Close 2 Tabs' })).toBeDisabled()
  })
})

describe('CloseTabTreeDialog with a pin that changes while it is open', () => {
  const pinnedTab = { type: TabType.AGENT as const, id: 'a-1', title: 'Backend API', workspaceId: 'ws', pinned: true }

  it('follows the present pin of each tab', () => {
    const [live, setLive] = createSignal<Tab | undefined>(pinnedTab)
    render(() => (
      <CloseTabTreeDialog
        review={{ tabs: [pinnedTab], busy: [], checkouts: [], hints: [] }}
        lookupTab={() => live()}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn(async () => undefined)}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    const expectBlocked = (blocked: boolean) => {
      expect(screen.queryAllByTestId('close-tab-tree-pinned-alert')).toHaveLength(blocked ? 1 : 0)
      expect(screen.queryAllByText('Pinned')).toHaveLength(blocked ? 1 : 0)
      const button = screen.getByRole('button', { name: 'Close 1 Tab' })
      if (blocked)
        expect(button).toBeDisabled()
      else
        expect(button).toBeEnabled()
    }
    expectBlocked(true)
    setLive({ ...pinnedTab, pinned: false })
    expectBlocked(false)
    setLive(pinnedTab)
    expectBlocked(true)
    // A pinned tab that somebody unpinned and closed must not block the dialog.
    setLive(undefined)
    expectBlocked(false)
  })

  it('keeps the button disabled while a worktree is selected, and offers the move for one tab', () => {
    render(() => (
      <CloseTabTreeDialog
        review={{ tabs: [pinnedTab], busy: [], checkouts: [checkout('/working', 'working-proof')], hints: [] }}
        onMove={vi.fn()}
        onCancel={vi.fn()}
        onCloseTabs={vi.fn(async () => undefined)}
        onPreparePush={vi.fn()}
        onPush={vi.fn()}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: /Delete/ }))
    expect(screen.getByRole('button', { name: 'Close 1 Tab and Delete 1 Worktree' })).toBeDisabled()
    expect(screen.getByTestId('close-tab-tree-pinned-alert'))
      .toHaveTextContent('1 pinned tab cannot be closed. Unpin it first, or move all tabs to another tile.')
  })
})

describe('RemoveStaleTabDialog', () => {
  it('renders the stale tab recovery prompt and surfaces errors from removal', async () => {
    const tab = {
      type: TabType.AGENT as const,
      id: 'agent-stale',
      title: 'Stale Agent',
      workspaceId: 'ws',
    }
    const onRemove = vi.fn<() => Promise<string | undefined>>().mockResolvedValueOnce('The tab changed.')
    const onCancel = vi.fn()
    render(() => (
      <RemoveStaleTabDialog
        tabs={[tab]}
        hints={['The tab’s Worker is unavailable. Remove this tab from the workspace layout.']}
        onCancel={onCancel}
        onRemove={onRemove}
      />
    ))
    const dialog = screen.getByRole('dialog', { name: 'Remove Stale Tab' })
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveClass('outline')
    expect(within(dialog).getByText('Stale Agent')).toBeVisible()
    expect(within(dialog).getByText(/Worker is unavailable/)).toBeVisible()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove Tab from Layout' }))
    await waitFor(() => expect(within(dialog).getByText('The tab changed.')).toBeVisible())
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(onCancel).toHaveBeenCalledOnce()
  })

  it('prevents duplicate submits while pending, formats thrown errors, and resolves live labels via lookupTab', async () => {
    const tab = {
      type: TabType.AGENT as const,
      id: 'agent-stale',
      title: 'Old Title',
      workspaceId: 'ws',
    }
    const pending = deferred<string | undefined>()
    const onRemove = vi.fn<() => Promise<string | undefined>>(() => pending.promise)
    const onCancel = vi.fn()
    render(() => (
      <RemoveStaleTabDialog
        tabs={[tab]}
        hints={[]}
        lookupTab={() => ({ ...tab, title: 'Live Title' })}
        onCancel={onCancel}
        onRemove={onRemove}
      />
    ))
    const dialog = screen.getByRole('dialog', { name: 'Remove Stale Tab' })
    expect(within(dialog).getByText('Live Title')).toBeVisible()
    const removeButton = within(dialog).getByRole('button', { name: 'Remove Tab from Layout' })
    fireEvent.click(removeButton)
    expect(removeButton).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDisabled()
    fireEvent.click(removeButton)
    expect(onRemove).toHaveBeenCalledOnce()

    pending.reject(new Error('network reset'))
    await waitFor(() => expect(within(dialog).getByText('network reset')).toBeVisible())
    expect(removeButton).toBeEnabled()
  })
})
