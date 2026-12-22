/// <reference types="vitest/globals" />
import type { LastTabCloseChoice, LastTabConfirmState } from './LastTabCloseDialog'
import type { CommitLoss, InspectLastTabCloseResponse } from '~/generated/proto/leapmux/v1/git_pb'
import type { BranchGitFixture } from '~/test-support/gitBranchFixtures'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LastTabCloseTarget, PushBranchResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { TerminalProcessSchema } from '~/generated/proto/leapmux/v1/terminal_pb'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred } from '~/test-support/async'
import { makeCommitLoss, makeWorktreeRemovalVerdict, splitBranchGitFixture } from '~/test-support/gitBranchFixtures'
import { reasonOf } from '~/test-support/tooltipReason'
import { LastTabCloseDialog } from './LastTabCloseDialog'

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    pushBranch: vi.fn(),
    inspectLastTabClose: vi.fn(),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
  showErrorToast: vi.fn(),
}))

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    fetchWorkerInfo: vi.fn().mockResolvedValue(undefined),
    workerInfo: () => null,
    getHomeDir: () => '/home/u',
    getOs: () => undefined,
  },
}))

function makeState(overrides: Partial<LastTabConfirmState> & BranchGitFixture & {
  worktreeRemovalBlockedReason?: string
  worktreeRemovalForceReasons?: string[]
  commitLoss?: CommitLoss
} = {}): LastTabConfirmState {
  const {
    gitState: defaultGitState,
    rest: {
      gitState,
      worktreeRemovalBlockedReason,
      worktreeRemovalForceReasons,
      commitLoss,
      worktreeRemovalVerdict,
      ...rest
    },
  } = splitBranchGitFixture(overrides)
  const verdict = worktreeRemovalVerdict ?? makeWorktreeRemovalVerdict(worktreeRemovalBlockedReason, worktreeRemovalForceReasons, commitLoss)
  return {
    $typeName: 'leapmux.v1.InspectLastTabCloseResponse',
    target: LastTabCloseTarget.BRANCH,
    shouldPrompt: true,
    repoRoot: '/repo',
    workingDir: '/repo',
    worktreePath: '',
    worktreeId: '',
    ...(verdict !== undefined
      ? { worktreeRemovalVerdict: verdict }
      : {}),
    // Empty for an unborn HEAD, and outside a WORKTREE prompt.
    headCommit: '',
    branchName: 'feature',
    gitState: gitState ?? defaultGitState,
    workerId: 'w1',
    tabId: 't1',
    tabType: TabType.AGENT,
    resolve: vi.fn(),
    ...rest,
  } as LastTabConfirmState
}

function renderDialog(
  state: LastTabConfirmState,
  onDismiss = vi.fn(),
  onStatusRefreshed?: (s: InspectLastTabCloseResponse) => void,
) {
  render(() => (
    <LastTabCloseDialog
      state={state}
      onDismiss={onDismiss}
      {...(onStatusRefreshed !== undefined
        ? { onStatusRefreshed }
        : {})}
    />
  ))
  return { onDismiss, onStatusRefreshed }
}

describe('LastTabCloseDialog', () => {
  it.each([true, false])('offers distinct Keep recovery actions after a pin refusal (%s)', (retry) => {
    const keep = vi.fn(async () => {})
    const state = makeState({ keep, pinError: 'The Worker refused the pin.' })
    renderDialog(state)
    expect(screen.getByRole('alert')).toHaveTextContent('The Worker refused the pin.')
    expect(screen.getByRole('button', { name: 'Retry' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Close Without Pinning' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', {
      name: retry ? 'Retry' : 'Close Without Pinning',
    }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
    expect(keep).toHaveBeenCalledExactlyOnceWith(retry)
    expect(state.resolve).not.toHaveBeenCalled()
  })

  it('holds both definite-failure choices while a retry is pending and leaves Cancel available', () => {
    const keep = vi.fn(async () => {})
    const state = makeState({ keep, pinError: 'The Worker refused the pin.', pinPending: true })
    renderDialog(state)
    for (const name of ['Retry', 'Close Without Pinning']) {
      const action = screen.getByRole('button', { name })
      expect(action).toBeDisabled()
      fireEvent.click(action)
    }
    expect(keep).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(state.resolve).toHaveBeenCalledExactlyOnceWith({ kind: 'cancel' })
  })

  it('allows Cancel and only an exact pin retry after an unknown result', () => {
    const keep = vi.fn(async () => {})
    const state = makeState({ keep, retryBatchId: 'lost-receipt', pinError: 'The Hub has not confirmed the pin change.' })
    renderDialog(state)
    expect(screen.queryByRole('button', { name: 'Close Without Pinning' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry Pin Change' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
    expect(keep).toHaveBeenCalledExactlyOnceWith(true)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(state.resolve).toHaveBeenCalledExactlyOnceWith({ kind: 'cancel' })
  })

  it('leaves cancellation available but excludes Push, Keep and Delete while a pin is pending', () => {
    const state = makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/wt',
      worktreeId: 'id',
      canPush: true,
      unpushedCommitCount: 1,
      keep: vi.fn(),
      pinPending: true,
    })
    renderDialog(state)
    expect(screen.getByRole('checkbox', { name: 'Pin checkout in this workspace' })).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Push' })).toBeDisabled()
    expect(screen.getByRole('button', { name: /Delete Worktree/ })).toBeDisabled()
    expect(screen.getByRole('button', { name: /Close Anyway/ })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(state.resolve).toHaveBeenCalledExactlyOnceWith({ kind: 'cancel' })
  })

  it('renders the worktree variant with its directory and a Delete Worktree button', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      branchName: 'wt-branch',
    }))
    expect(screen.getByText('This closes the last tab for this worktree.')).toBeInTheDocument()
    // The kind and the directory come from the shared status rows now. The
    // intro sentence used to print the path too, raw and unabbreviated, so the
    // same string reached the reader twice in two different spellings.
    expect(screen.getByText('Worktree branch')).toBeInTheDocument()
    expect(screen.getByTestId('working-tree-directory').textContent).toBe('/tmp/wt')
    expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeInTheDocument()
  })

  it('names the running work when this prompt supersedes the busy one', () => {
    // The two prompts are mutually exclusive and this one wins, so it has to
    // carry the busy fact rather than drop it. The status rows only COUNT the
    // tab ("1 terminal will be stopped"); the user about to click "Delete
    // worktree" is the one who most needs to hear that a process is still
    // writing into that directory.
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      tabType: TabType.TERMINAL,
      busyReason: {
        kind: 'terminal-processes',
        processes: [
          create(TerminalProcessSchema, { pid: 51234, name: 'node' }),
        ],
        totalCount: 1,
      },
    }))

    expect(screen.getByText(/1 process still runs in this terminal/)).toBeInTheDocument()
    expect(screen.getByText('node (pid 51234)')).toBeInTheDocument()
  })

  it('shows no busy block when nothing is running', () => {
    renderDialog(makeState({ target: LastTabCloseTarget.WORKTREE, worktreePath: '/tmp/wt' }))

    expect(screen.queryByTestId('busy-processes')).toBeNull()
    expect(screen.queryByTestId('busy-background-tasks')).toBeNull()
  })

  it('worktree variant states the kind once and omits the branch sentence', () => {
    // Pin the Show/fallback split: rendering the worktree intro must not also
    // render the branch intro.
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      branchName: 'wt-branch',
    }))
    // `.tagName`, not `.closest('p')`: `getByText` returns the paragraph itself
    // (the sentence is its whole text), so `closest('p')` returns that same
    // node and can never be null -- an assertion that states nothing.
    expect(screen.getByText('This closes the last tab for this worktree.').tagName).toBe('P')
    expect(screen.queryByText(/last non-worktree tab/)).toBeNull()
  })

  it('states that Delete Worktree also deletes the branch on a worktree prompt', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      branchName: 'wt-branch',
    }))
    expect(screen.getByTestId('last-tab-delete-consequence').textContent)
      .toBe('Delete Worktree removes this directory and its branch.')
    expect(screen.queryByTestId('force-delete-warning')).toBeNull()
  })

  it('states no deletion consequence on a branch prompt', () => {
    renderDialog(makeState({ target: LastTabCloseTarget.BRANCH, hasUncommittedChanges: true }))
    expect(screen.queryByTestId('last-tab-delete-consequence')).toBeNull()
  })

  it('renders the branch variant with its directory and no Delete button', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.BRANCH,
      hasUncommittedChanges: true,
      diffAdded: 3,
    }))
    expect(screen.getByText('This closes the last non-worktree tab for this branch.')).toBeInTheDocument()
    // A branch close acts on the main repo root, so THAT is the directory the
    // rows name -- `worktreePath` is empty on this target.
    expect(screen.getByText('Branch')).toBeInTheDocument()
    expect(screen.getByTestId('working-tree-directory').textContent).toBe('/repo')
    expect(screen.queryByRole('button', { name: /^Delete/ })).not.toBeInTheDocument()
  })

  it('branch variant states the kind once and omits the worktree sentence', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.BRANCH,
      branchName: 'release/v1',
      worktreePath: '',
    }))
    expect(screen.getByText('This closes the last non-worktree tab for this branch.').tagName).toBe('P')
    expect(screen.getByTestId('working-tree-name').textContent).toBe('release/v1')
    expect(screen.queryByText(/closes the last tab for this worktree/)).toBeNull()
  })

  it('renders BranchStatusInfo with agentCount=1 when tabType is AGENT', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      tabType: TabType.AGENT,
    }))
    expect(screen.getByText('1 agent will be stopped.')).toBeInTheDocument()
  })

  it('renders BranchStatusInfo with terminalCount=1 when tabType is TERMINAL', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      tabType: TabType.TERMINAL,
    }))
    expect(screen.getByText('1 terminal will be stopped.')).toBeInTheDocument()
  })

  it('renders BranchStatusInfo with fileCount=1 and a Delete button when tabType is FILE', () => {
    // Regression guard for the original bug: a FILE tab being the
    // last tab on a worktree must surface the worktree-variant dialog
    // (Delete button + "will be closed" verb), not silently skip the
    // confirmation entirely.
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      tabType: TabType.FILE,
    }))
    expect(screen.getByText('1 file will be closed.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeInTheDocument()
    // FILE closes stop no running process, so the agent/terminal verb
    // must not appear at all.
    expect(screen.queryByText(/will be stopped/)).toBeNull()
    expect(screen.queryByText(/will keep running/)).toBeNull()
  })

  // A Browser tab ends a browser session and stops no process of the branch,
  // so it reads like a file viewer, not like an agent.
  it('renders BranchStatusInfo with one browser and a Delete button when tabType is BROWSER', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      tabType: TabType.BROWSER,
    }))
    expect(screen.getByText('1 browser will be closed.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeInTheDocument()
    expect(screen.queryByText(/will be stopped/)).toBeNull()
    expect(screen.queryByText(/will keep running/)).toBeNull()
  })

  it('cancel resolves cancel and dismisses', () => {
    const resolve = vi.fn<(c: LastTabCloseChoice) => void>()
    const { onDismiss } = renderDialog(makeState({ resolve }))
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(resolve).toHaveBeenCalledExactlyOnceWith({ kind: 'cancel' })
    expect(onDismiss).toHaveBeenCalled()
  })

  it('close anyway → arms then resolves close-anyway', async () => {
    const resolve = vi.fn<(c: LastTabCloseChoice) => void>()
    const { onDismiss } = renderDialog(makeState({ resolve }))
    fireEvent.click(screen.getByRole('button', { name: 'Close Anyway' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
    expect(resolve).toHaveBeenCalledExactlyOnceWith({ kind: 'close-anyway' })
    expect(onDismiss).toHaveBeenCalled()
  })

  it('worktree Delete → arms then resolves schedule-delete with the reviewed commit', async () => {
    const resolve = vi.fn<(c: LastTabCloseChoice) => void>()
    const { onDismiss } = renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      headCommit: 'c1',
      resolve,
    }))
    fireEvent.click(screen.getByRole('button', { name: 'Delete Worktree' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
    expect(resolve).toHaveBeenCalledExactlyOnceWith({
      kind: 'schedule-delete',
      expectedHeadCommit: 'c1',
      force: false,
      reviewedForceReasons: [],
    })
    expect(onDismiss).toHaveBeenCalled()
  })

  it('pins the commit of the latest state after a refresh', async () => {
    // onStatusRefreshed replaces the state after a push, so the pin must be
    // the commit that the dialog shows when the user confirms.
    const resolve = vi.fn<(c: LastTabCloseChoice) => void>()
    const worktree = { target: LastTabCloseTarget.WORKTREE, worktreePath: '/tmp/wt', resolve }
    const [state, setState] = createSignal(makeState({ ...worktree, headCommit: 'c1' }))
    render(() => <LastTabCloseDialog state={state()} onDismiss={vi.fn()} />)
    setState(makeState({ ...worktree, headCommit: 'c2' }))
    fireEvent.click(screen.getByRole('button', { name: 'Delete Worktree' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
    expect(resolve).toHaveBeenCalledExactlyOnceWith({
      kind: 'schedule-delete',
      expectedHeadCommit: 'c2',
      force: false,
      reviewedForceReasons: [],
    })
  })

  it('disables Delete and states why when the worker reports the removal blocked', () => {
    // The removal runs after this dialog is gone, so the dialog must state
    // a refusal while it can. The reason rides on the same inspect response
    // that opened the dialog, so it costs no round trip.
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      worktreeRemovalBlockedReason: 'This worktree is locked (held for review). Unlock it with `git worktree unlock` first.',
    }))
    const del = screen.getByRole('button', { name: 'Delete Worktree' }) as HTMLButtonElement
    expect(del.disabled).toBe(true)
    // Visible, not in the tooltip alone: a greyed-out destructive option with
    // no stated reason looks like a defect.
    //
    // ONE node carries the sentence, and it is the one the button points at.
    // It used to be two -- the visible reason, plus an offscreen copy the
    // Tooltip rendered for aria-describedby -- so a screen reader announced
    // the reason and then announced it again, and every locator that matched
    // on the TEXT resolved to two elements. The dialog now passes its own
    // element's id as `describedBy`, so the tooltip renders no copy.
    const carrying = screen.getAllByText(/held for review/)
    expect(carrying).toHaveLength(1)
    expect(carrying[0]!.id).toBe(del.getAttribute('aria-describedby'))
    expect(reasonOf(del)).toContain('held for review')
    // The tab is still closable — only the removal is refused.
    expect((screen.getByRole('button', { name: 'Close Anyway' }) as HTMLButtonElement).disabled).toBe(false)
    expect((screen.getByRole('button', { name: 'Cancel' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('a disabled Delete cannot resolve schedule-delete', () => {
    // The gate must hold at the CLICK, not in the styling alone: a resolved
    // schedule-delete closes the tab with WorktreeAction.REMOVE.
    const resolve = vi.fn<(c: LastTabCloseChoice) => void>()
    const { onDismiss } = renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      worktreeRemovalBlockedReason: 'This worktree is locked. Unlock it with `git worktree unlock` first.',
      resolve,
    }))
    fireEvent.click(screen.getByRole('button', { name: 'Delete Worktree' }))
    expect(screen.queryByRole('button', { name: 'Confirm?' })).not.toBeInTheDocument()
    expect(resolve).not.toHaveBeenCalled()
    expect(onDismiss).not.toHaveBeenCalled()
  })

  it('leaves Delete enabled and states nothing when no reason is reported', () => {
    // The mirror case. An empty reason is the normal one, so a field read
    // that goes wrong here disables Delete on every worktree close.
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      worktreeRemovalBlockedReason: '',
      worktreeRemovalForceReasons: [],
    }))
    const del = screen.getByRole('button', { name: 'Delete Worktree' }) as HTMLButtonElement
    expect(del.disabled).toBe(false)
    expect(del).not.toHaveAttribute('aria-describedby')
  })

  it('renders no removal warning on a non-worktree prompt', () => {
    // The notice and the button it explains read ONE predicate. Read
    // separately, a reason arriving on a BRANCH target renders a warning
    // about a Delete button that target never draws -- a refusal for a
    // control the user cannot see.
    renderDialog(makeState({
      target: LastTabCloseTarget.BRANCH,
      worktreeRemovalBlockedReason: 'This worktree is locked. Unlock it with `git worktree unlock` first.',
    }))
    expect(screen.queryByText(/worktree is locked/)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Delete/ })).not.toBeInTheDocument()
  })

  it('disarms an armed Delete when the removal becomes blocked', () => {
    // `disabled` is reactive here: a post-push refresh re-runs the inspect,
    // and the worktree can be locked by then. A disabled button that still
    // reads "Confirm?" offers a confirmation for an action that nobody can take,
    // and neither the 10-second timer nor a blur clears it -- the pointer no
    // longer reaches the control.
    const [state, setState] = createSignal(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      worktreeRemovalBlockedReason: '',
      worktreeRemovalForceReasons: [],
    }))
    render(() => <LastTabCloseDialog state={state()} onDismiss={vi.fn()} />)

    fireEvent.click(screen.getByRole('button', { name: 'Delete Worktree' }))
    expect(screen.getByRole('button', { name: 'Confirm?' })).toBeInTheDocument()

    setState(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      worktreeRemovalBlockedReason: 'This worktree is locked. Unlock it with `git worktree unlock` first.',
    }))

    const del = screen.getByRole('button', { name: 'Delete Worktree' }) as HTMLButtonElement
    expect(del.disabled).toBe(true)
    expect(screen.queryByRole('button', { name: 'Confirm?' })).not.toBeInTheDocument()
  })

  it('states that the worker skipped the removal check', () => {
    // An empty reason is also what a clean worktree sends, so a skipped
    // check and an accepted removal look identical without this. The worker
    // sets error_hint when a probe it needed did not answer.
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      errorHint: 'could not check whether git will remove this worktree',
    }))
    expect(screen.getByText(/could not check whether git will remove this worktree/)).toBeInTheDocument()
    expect((screen.getByRole('button', { name: 'Delete Worktree' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('push button is "Commit and Push" when uncommitted changes exist', () => {
    renderDialog(makeState({ canPush: true, hasUncommittedChanges: true, diffAdded: 1 }))
    expect(screen.getByRole('button', { name: /Commit and Push/ })).toBeInTheDocument()
  })

  it('push button is "Push" when only unpushed commits exist (no uncommitted)', () => {
    renderDialog(makeState({ canPush: true, unpushedCommitCount: 2 }))
    expect(screen.getByRole('button', { name: /^Push/ })).toBeInTheDocument()
  })

  it('hides Push entirely when canPush is false', () => {
    renderDialog(makeState({ canPush: false }))
    expect(screen.queryByRole('button', { name: /Push/ })).not.toBeInTheDocument()
  })

  it('hides Push when canPush is true but the branch is already clean', () => {
    // canPush is a capability check (origin exists, valid branch name),
    // not "there's something to push". A clean tree against an existing
    // upstream has no work to do, so the button must not render even
    // though the capability is there.
    renderDialog(makeState({
      canPush: true,
      hasUncommittedChanges: false,
      unpushedCommitCount: 0,
      upstreamExists: true,
      remoteBranchMissing: false,
    }))
    // Exact-name matchers — `/Push/` also matches "Pushed" etc., which
    // would mask a regression where copy changes leave the button visible.
    expect(screen.queryByRole('button', { name: 'Push' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Commit and Push' })).not.toBeInTheDocument()
  })

  it('shows Push when only upstream is missing (no other pending work)', () => {
    // The first push sets the upstream — the button must remain visible
    // in that case even though there are zero unpushed commits relative
    // to a missing upstream. Isolated to the upstreamExists trigger
    // (remoteBranchMissing left at default false) so a regression that
    // drops the !upstreamExists branch of hasPushableWork fails this test.
    renderDialog(makeState({
      canPush: true,
      upstreamExists: false,
      remoteBranchMissing: false,
    }))
    expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument()
  })

  it('shows Push when only the remote branch is missing (upstream still set)', () => {
    // Pins the remoteBranchMissing trigger of hasPushableWork in isolation:
    // upstream is configured (e.g. tracking origin/<name>) but origin
    // doesn't actually have the ref yet — a pre-push state where the
    // upstream metadata exists but nobody pushed a commit yet.
    renderDialog(makeState({
      canPush: true,
      upstreamExists: true,
      remoteBranchMissing: true,
      hasUncommittedChanges: false,
      unpushedCommitCount: 0,
    }))
    expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument()
  })

  it('pushes via workerRpc and re-inspects when Push is clicked', async () => {
    vi.mocked(workerGit.pushBranch).mockResolvedValueOnce({} as never)
    vi.mocked(workerGit.inspectLastTabClose).mockResolvedValueOnce(makeState({ shouldPrompt: true }) as never)
    const state = makeState({
      canPush: true,
      unpushedCommitCount: 1,
      workerId: 'w7',
      tabId: 't9',
      tabType: TabType.AGENT,
      workingDir: '/repo',
    })
    renderDialog(state)
    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => {
      // The worker always re-probes pushStatus to avoid acting on a stale
      // snapshot, so no hint rides the request -- and the push specifies the DIR
      // the worker itself resolved and echoed back on this very inspect
      // response, not a tab id it would have to resolve again.
      expect(workerGit.pushBranch).toHaveBeenCalledWith('w7', { workingDir: '/repo' })
      expect(workerGit.inspectLastTabClose).toHaveBeenCalledWith('w7', {
        tab: { tabType: TabType.AGENT, tabId: 't9' },
      })
    })
  })

  it('invokes onStatusRefreshed with the refreshed response after Push', async () => {
    // Regression guard for the Q#7 refactor: the dialog no longer holds
    // a local status shadow; the parent owns `state` and must be notified
    // so it can merge the refreshed fields back in.
    const refreshed = makeState({ shouldPrompt: false })
    vi.mocked(workerGit.pushBranch).mockResolvedValueOnce({} as never)
    vi.mocked(workerGit.inspectLastTabClose).mockResolvedValueOnce(refreshed as never)
    const onStatusRefreshed = vi.fn<(s: InspectLastTabCloseResponse) => void>()
    renderDialog(makeState({ canPush: true, hasUncommittedChanges: true, diffAdded: 1 }), vi.fn(), onStatusRefreshed)
    fireEvent.click(screen.getByRole('button', { name: /Commit and Push/ }))
    await waitFor(() => {
      expect(onStatusRefreshed).toHaveBeenCalledTimes(1)
      expect(onStatusRefreshed).toHaveBeenCalledWith(refreshed)
    })
  })

  it('disables closing until Push and its refresh have settled', async () => {
    const push = deferred<Awaited<ReturnType<typeof workerGit.pushBranch>>>()
    const refresh = deferred<InspectLastTabCloseResponse>()
    const state = makeState({ target: LastTabCloseTarget.WORKTREE, canPush: true, unpushedCommitCount: 1 })
    vi.mocked(workerGit.pushBranch).mockReturnValueOnce(push.promise)
    vi.mocked(workerGit.inspectLastTabClose).mockReturnValueOnce(refresh.promise)
    renderDialog(state)

    fireEvent.click(screen.getByRole('button', { name: /^Push$/ }))
    const removal = screen.getByRole('button', { name: 'Delete Worktree' })
    const close = screen.getByRole('button', { name: 'Close Anyway' })
    expect(removal).toBeDisabled()
    expect(close).toBeDisabled()
    push.resolve(create(PushBranchResponseSchema))
    await waitFor(() => expect(workerGit.inspectLastTabClose).toHaveBeenCalled())
    expect(removal).toBeDisabled()
    expect(close).toBeDisabled()
    expect(state.resolve).not.toHaveBeenCalled()
    refresh.resolve(state)
    await waitFor(() => expect(removal).toBeEnabled())
    expect(close).toBeEnabled()
  })

  it('does not throw when Push completes and onStatusRefreshed is not provided', async () => {
    // onStatusRefreshed is optional — the legacy call shape (without it)
    // must still complete a Push cleanly. Guards against a future
    // refactor accidentally requiring the callback.
    vi.mocked(workerGit.pushBranch).mockResolvedValueOnce({} as never)
    vi.mocked(workerGit.inspectLastTabClose).mockResolvedValueOnce(makeState({ shouldPrompt: false }) as never)
    renderDialog(makeState({ canPush: true, unpushedCommitCount: 1 }))
    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => expect(workerGit.inspectLastTabClose).toHaveBeenCalled())
  })

  it('post-push inspect failure: success toast still fires, no "Failed to push" warn toast', async () => {
    // Regression guard: refreshStatus is invoked from PushBranchButton
    // inside useDialogSubmit.run, so any rejection would route into the
    // submit's onError → showWarnToast('Failed to push branch') even
    // though the push itself succeeded, and the success toast (queued
    // AFTER the await) would never fire. The fix discards the inspect
    // rejection so the user-visible signal matches the actual outcome
    // (push succeeded; refresh failed silently).
    const { showInfoToast, showWarnToast } = await import('~/components/common/Toast')
    vi.mocked(workerGit.pushBranch).mockResolvedValueOnce({} as never)
    vi.mocked(workerGit.inspectLastTabClose).mockRejectedValueOnce(new Error('worker hiccup'))
    const onStatusRefreshed = vi.fn<(s: InspectLastTabCloseResponse) => void>()
    renderDialog(makeState({ canPush: true, unpushedCommitCount: 1 }), vi.fn(), onStatusRefreshed)
    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => expect(showInfoToast).toHaveBeenCalledWith('Branch pushed successfully'))
    expect(showWarnToast).not.toHaveBeenCalled()
    // The refresh failed silently, so the parent is not notified — the
    // pre-push status it already holds is the most-recent good copy.
    expect(onStatusRefreshed).not.toHaveBeenCalled()
  })

  it('post-push degraded refresh: error_hint surfaces a warn toast, parent still notified', async () => {
    // The push succeeded, but the re-probe hit a degraded state (worktree
    // vanished mid-push, transient git failure) — inspect returns a
    // response (not a rejection) with shouldPrompt=false + errorHint. The
    // dialog stays open showing the pre-push state, but it skipped the
    // post-push safety check, so it must warn the user (mirrors
    // useTabOperations.handleTabClose's error_hint handling). The parent
    // is still notified so it can merge the refreshed (degraded) status.
    const { showWarnToast } = await import('~/components/common/Toast')
    const degraded = makeState({ shouldPrompt: false, errorHint: 'git state unavailable; closed without checking for uncommitted or unpushed changes' })
    vi.mocked(workerGit.pushBranch).mockResolvedValueOnce({} as never)
    vi.mocked(workerGit.inspectLastTabClose).mockResolvedValueOnce(degraded as never)
    const onStatusRefreshed = vi.fn<(s: InspectLastTabCloseResponse) => void>()
    renderDialog(makeState({ canPush: true, unpushedCommitCount: 1 }), vi.fn(), onStatusRefreshed)
    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => {
      expect(showWarnToast).toHaveBeenCalledWith('git state unavailable; closed without checking for uncommitted or unpushed changes')
    })
    // The refresh resolved (did not reject), so the parent is notified —
    // unlike the rejection case above, a degraded response is real data.
    expect(onStatusRefreshed).toHaveBeenCalledWith(degraded)
  })

  it('renders both uncommitted-change and unpushed-commit lines when both apply', () => {
    renderDialog(makeState({
      hasUncommittedChanges: true,
      diffAdded: 5,
      diffDeleted: 2,
      diffUntracked: 1,
      unpushedCommitCount: 3,
      canPush: true,
    }))
    expect(screen.getByText(/Uncommitted changes:/)).toBeInTheDocument()
    expect(screen.getByText(/3 commits/)).toBeInTheDocument()
  })

  it('reports a missing upstream separately from reachable commits', () => {
    renderDialog(makeState({
      remoteBranchMissing: true,
      upstreamExists: true,
      canPush: true,
    }))
    expect(screen.getByText('Upstream branch is missing locally.')).toBeInTheDocument()
    expect(screen.getByText('All commits are reachable from fetched origin branches.')).toBeInTheDocument()
  })

  it('shows the "no changes" line when the branch is clean', () => {
    renderDialog(makeState())
    expect(screen.getByText('No uncommitted changes or commits ahead of the upstream.')).toBeInTheDocument()
  })

  /**
   * The home-dir fetch is keyed to the WORKER ID, not to the mount.
   *
   * `AppShellDialogs` renders this dialog under a deliberately NON-keyed
   * `<Show>`, so a second `open()` re-points the same component instance
   * without remounting it. Two tab groups closing in sequence on different
   * workers reach exactly that: an `onMount` fetch warms the first worker and
   * never the second, and the second prompt then prints a raw absolute path
   * while every other surface shortens it.
   */
  it('fetches the home dir again when the payload swaps to another worker', async () => {
    const [state, setState] = createSignal(makeState({ workerId: 'w1' }))
    render(() => <LastTabCloseDialog state={state()} onDismiss={vi.fn()} />)

    await waitFor(() => expect(workerInfoStore.fetchWorkerInfo).toHaveBeenCalledWith('w1'))

    setState(makeState({ workerId: 'w2' }))

    await waitFor(() => expect(workerInfoStore.fetchWorkerInfo).toHaveBeenCalledWith('w2'))
  })

  it('shortens the directory against the worker home dir', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/home/u/w/feature',
      branchName: 'feature',
    }))

    expect(screen.getByTestId('working-tree-directory').textContent).toBe('~/w/feature')
  })

  it('requires force confirmation checkbox when worktreeRemovalForceReasons are present and resolves force=true', () => {
    const resolve = vi.fn<(c: LastTabCloseChoice) => void>()
    const { onDismiss } = renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      headCommit: 'c9',
      worktreeRemovalForceReasons: [
        'The worktree has uncommitted or untracked changes.',
        'Initialized submodule "vendor/lib" (its contents were not inspected)',
      ],
      resolve,
    }))

    expect(screen.getByText('The worktree has uncommitted or untracked changes.')).toBeInTheDocument()
    expect(screen.getByText('Initialized submodule "vendor/lib" (its contents were not inspected)')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Close Anyway' })).toBeEnabled()

    const forceBtn = screen.getByRole('button', { name: 'Force Delete Worktree' }) as HTMLButtonElement
    expect(forceBtn).toBeDisabled()

    fireEvent.click(screen.getByRole('checkbox'))
    expect(forceBtn).toBeEnabled()

    fireEvent.click(forceBtn)
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Force Delete?' }))

    expect(resolve).toHaveBeenCalledExactlyOnceWith({
      kind: 'schedule-delete',
      expectedHeadCommit: 'c9',
      force: true,
      reviewedForceReasons: [
        'The worktree has uncommitted or untracked changes.',
        'Initialized submodule "vendor/lib" (its contents were not inspected)',
      ],
    })
    expect(onDismiss).toHaveBeenCalled()
  })

  it.each([
    {
      reasons: [],
      label: 'Force delete worktree and lose the commits that nothing else holds',
    },
    {
      reasons: ['The worktree has uncommitted or untracked changes'],
      label: 'Force delete worktree, discard uncommitted or uninspected contents, and lose the commits that nothing else holds',
    },
  ])('requires the checkbox "$label" to lose commits, and sends the reviewed loss', ({ reasons, label }) => {
    const resolve = vi.fn<(c: LastTabCloseChoice) => void>()
    const loss = makeCommitLoss(2, 'feature')
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      headCommit: 'c9',
      unpushedCommitCount: 5,
      worktreeRemovalForceReasons: reasons,
      commitLoss: loss,
      resolve,
    }))

    // One statement about the commits: the reason, without the push count and
    // without a second sentence about lost commits.
    expect(screen.getByText('Branch "feature" has 2 commits that no other branch, tag, or remote holds')).toBeInTheDocument()
    expect(screen.queryByText(/not pushed/)).toBeNull()
    expect(screen.getByTestId('last-tab-delete-consequence')).not.toHaveTextContent(/lost/)

    const forceBtn = screen.getByRole('button', { name: 'Force Delete Worktree' })
    expect(forceBtn).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Close Anyway' })).toBeEnabled()
    fireEvent.click(screen.getByRole('checkbox', { name: label }))
    fireEvent.click(forceBtn)
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Force Delete?' }))

    expect(resolve).toHaveBeenCalledExactlyOnceWith({
      kind: 'schedule-delete',
      expectedHeadCommit: 'c9',
      force: true,
      reviewedForceReasons: [...reasons, loss.reason],
    })
  })

  it('closes without the checkbox when the worktree and its commits stay', () => {
    const resolve = vi.fn<(c: LastTabCloseChoice) => void>()
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      commitLoss: makeCommitLoss(1),
      resolve,
    }))
    fireEvent.click(screen.getByRole('button', { name: 'Close Anyway' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
    expect(resolve).toHaveBeenCalledExactlyOnceWith({ kind: 'close-anyway' })
  })

  it('requires the checkbox for commits that the Worker could not count, and keeps the push count', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      unpushedCommitCount: 5,
      commitLoss: makeCommitLoss(0),
    }))
    expect(screen.getByText(/^The Worker could not check whether another branch/)).toBeInTheDocument()
    expect(screen.getByText(/5 commits/)).toHaveTextContent('5 commits not pushed.')
    expect(screen.getByRole('button', { name: 'Force Delete Worktree' })).toBeDisabled()
  })

  it('needs no checkbox after a push puts the commits on a remote', () => {
    const worktree = { target: LastTabCloseTarget.WORKTREE, worktreePath: '/tmp/wt', headCommit: 'c1' }
    const [state, setState] = createSignal(makeState({
      ...worktree,
      commitLoss: makeCommitLoss(1),
    }))
    render(() => <LastTabCloseDialog state={state()} onDismiss={vi.fn()} />)
    expect(screen.getByRole('checkbox')).toBeInTheDocument()

    setState(makeState(worktree))
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeEnabled()
  })

  it('renders no force checkbox when a hard block is present', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      worktreeRemovalBlockedReason: 'This worktree is locked. Unlock it with `git worktree unlock` first.',
      worktreeRemovalForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
    }))
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeDisabled()
  })

  it('resets the force checkbox when refreshed state replaces the dialog payload', () => {
    const worktree = {
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      worktreeRemovalForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
    }
    const [state, setState] = createSignal(makeState({ ...worktree, headCommit: 'c1' }))
    render(() => <LastTabCloseDialog state={state()} onDismiss={vi.fn()} />)

    const checkbox = screen.getByRole('checkbox') as HTMLInputElement
    fireEvent.click(checkbox)
    expect(checkbox.checked).toBe(true)
    expect(screen.getByRole('button', { name: 'Force Delete Worktree' })).toBeEnabled()

    setState(makeState({ ...worktree, headCommit: 'c2' }))
    expect((screen.getByRole('checkbox') as HTMLInputElement).checked).toBe(false)
    expect(screen.getByRole('button', { name: 'Force Delete Worktree' })).toBeDisabled()
  })

  it('suppresses the clean summary when force reasons mark contents uninspected', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.WORKTREE,
      worktreePath: '/tmp/wt',
      hasUncommittedChanges: false,
      unpushedCommitCount: 0,
      upstreamExists: true,
      worktreeRemovalForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
    }))
    expect(screen.getByTestId('force-delete-warning')).toBeInTheDocument()
    expect(screen.queryByText('No uncommitted changes or commits ahead of the upstream.')).toBeNull()
  })

  it('renders errorHint and suppresses the clean summary on an uninspected non-worktree branch prompt', () => {
    renderDialog(makeState({
      target: LastTabCloseTarget.BRANCH,
      hasUncommittedChanges: false,
      unpushedCommitCount: 0,
      upstreamExists: true,
      errorHint: 'The checkout defines local Git filters; working files were not inspected',
    }))
    expect(screen.getByText('The checkout defines local Git filters; working files were not inspected')).toBeInTheDocument()
    expect(screen.queryByText('No uncommitted changes or commits ahead of the upstream.')).toBeNull()
  })
})
