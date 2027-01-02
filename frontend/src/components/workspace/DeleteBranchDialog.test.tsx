/// <reference types="vitest/globals" />
import type { ParentComponent } from 'solid-js'
import type { BusyTab } from '~/components/shell/tabBusyProbe'
import type { DeleteBranchResponse, GitBranchEntry, InspectBranchDeletionResponse } from '~/generated/proto/leapmux/v1/git_pb'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Suspense } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent, workerComputer, workerGit, workerTerminal } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { createTabBusyProbe } from '~/components/shell/tabBusyProbe'
import { InspectAgentActivityResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { TabHydrationStatus, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GetGitInfoResponseSchema, GitCheckoutDiscovery, PushBranchResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { InspectTerminalProcessesResponseSchema, TerminalProcessSchema } from '~/generated/proto/leapmux/v1/terminal_pb'
import { ChannelError } from '~/lib/channelError'
import { deferred, settle } from '~/test-support/async'
import { makeBranches, makeCommitLoss, makeInspectResp } from '~/test-support/gitBranchFixtures'
import { checkoutCases } from '~/test-support/gitCheckoutChoices'
import { menuOptionValues, menuTrigger, openMenu, pickMenuValue } from '~/test-support/menu'
import { reasonOf } from '~/test-support/tooltipReason'
import { DeleteBranchDialog } from './DeleteBranchDialog'

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    inspectAgentActivity: vi.fn(),
  },
  workerComputer: {
    listComputerSessions: vi.fn(),
  },
  workerTerminal: {
    inspectTerminalProcesses: vi.fn(),
  },
  workerGit: {
    inspectBranchDeletion: vi.fn(),
    inspectWorktreeRemoval: vi.fn(),
    getGitInfo: vi.fn(),
    deleteBranch: vi.fn(),
    pushBranch: vi.fn(),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
  showErrorToast: vi.fn(),
}))

function makeAgentTab(id: string): Tab {
  return {
    type: TabType.AGENT,
    id,
    title: id,
    tileId: 'tile-1',
    position: '0',
    workerId: 'w1',
    workingDir: '/repo',
  } as Tab
}

function makeTerminalTab(id: string): Tab {
  return {
    type: TabType.TERMINAL,
    id,
    title: id,
    tileId: 'tile-1',
    position: '0',
    workerId: 'w1',
    workingDir: '/repo',
  } as Tab
}

function makeFileTab(id: string): Tab {
  return {
    type: TabType.FILE,
    id,
    title: id,
    tileId: 'tile-1',
    position: '0',
    workerId: 'w1',
    workingDir: '/repo',
    filePath: `/repo/${id}.ts`,
  } as Tab
}

function makeBrowserTab(id: string): Tab {
  return {
    type: TabType.BROWSER,
    id,
    tileId: 'tile-1',
    position: '0',
    workerId: 'w1',
    workingDir: '/repo',
    url: 'http://localhost:5173/',
    ownerTabId: '',
    boundAgentId: '',
  } as Tab
}

function makeCloseWorktreeTabsKeeping() {
  return vi.fn(async () => true)
}

function renderDialog(props: Partial<Parameters<typeof DeleteBranchDialog>[0]> = {}, wrapper?: ParentComponent) {
  const tabs = props.tabs ?? [
    makeAgentTab('a1'),
  ]
  const defaults = {
    workerId: 'w1',
    gitToplevel: '/repo',
    // The row's seed. Every test here resolves the inspect RPC, and its
    // `isWorktree` overrules this the moment it lands -- see `seeds the title`
    // below, which is the one case that reads the seed on its own.
    isWorktree: false,
    tabs,
    closeWorktreeTabsKeeping: makeCloseWorktreeTabsKeeping(),
    closeReviewedWorktree: vi.fn(async (_options: { workerId: string, path: string, selectionId: string, force: boolean }) => true),
    // Nothing running, unless a case says otherwise.
    checkActivity: async () => ({ busyTabs: [], errors: [] }),
    onUncertainDeletion: vi.fn(),
    onClose: vi.fn(),
  }
  const merged = {
    ...defaults,
    ...props,
  }
  render(() => <DeleteBranchDialog {...merged} />, wrapper
    ? { wrapper }
    : undefined)
  return merged
}

/**
 * The submit button, including while the spinner still reads "Deleting…"
 * after the request settles. The disabled state follows the request itself.
 *
 * It is named after what it destroys -- "Delete Worktree" removes a directory,
 * "Delete Branch" does not -- so a locator pinned to one spelling would fail on
 * half these tests. The tests that assert WHICH noun do so explicitly.
 */
function deleteButton(): HTMLButtonElement {
  return screen.getByRole('button', { name: /^(?:Delete (?:Branch|Worktree)|Deleting…)$/ }) as HTMLButtonElement
}

async function clickDelete() {
  // ConfirmButton arms on first click, fires on the second.
  fireEvent.click(deleteButton())
  await waitFor(() => expect(screen.getByRole('button', { name: 'Confirm?' })).toBeInTheDocument())
  fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
}

function inventory(locals: string[], remotes: string[]): GitBranchEntry[] {
  return [
    ...makeBranches(locals),
    ...makeBranches(remotes).map(branch => ({
      ...branch,
      isRemote: true,
      checkoutBranch: branch.name.slice(branch.name.indexOf('/') + 1),
    })),
  ]
}

const pushable = { canPush: true, unpushedCommitCount: 1 }
const branchMenu = 'branch-select-menu'
const pushButton = () => screen.getByRole('button', { name: 'Push' })
const cancelButton = () => screen.getByRole('button', { name: 'Cancel' })

async function selectSwitchTarget(target: string) {
  await waitFor(() => expect(menuTrigger(branchMenu)).toBeEnabled())
  pickMenuValue(branchMenu, target)
  expect(menuTrigger(branchMenu)).toHaveAttribute('data-value', target)
  expect(deleteButton()).toBeEnabled()
}

async function expectExpiredReview() {
  await waitFor(() => expect(cancelButton()).toBeEnabled())
  expect(deleteButton()).toBeDisabled()
  expect(menuTrigger(branchMenu)).toBeDisabled()
  expect(pushButton()).toBeDisabled()
  fireEvent.click(deleteButton())
  expect(screen.queryByRole('button', { name: 'Confirm?' })).toBeNull()
}

describe('DeleteBranchDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(workerGit.deleteBranch).mockResolvedValue({
      $typeName: 'leapmux.v1.DeleteBranchResponse',
      checkedOutBranch: '',
      deletionError: '',
      deletedCommit: '',
    })
    vi.mocked(workerGit.pushBranch).mockResolvedValue(create(PushBranchResponseSchema))
  })

  // The dialog names what it destroys. A worktree delete removes a whole
  // directory; announcing that as "Delete Branch" is how a user destroys a
  // directory they meant to keep.
  describe('naming the target', () => {
    it('says worktree in the title, the button and the status rows', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
        makeInspectResp({ isWorktree: true, worktreePath: '/home/dev/repos/lm-worktrees/wt' }),
      )
      renderDialog({ isWorktree: true })

      await waitFor(() => expect(screen.getByRole('heading', { name: 'Delete Worktree' })).toBeInTheDocument())
      expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeInTheDocument()
      expect(screen.getByText('Worktree branch')).toBeInTheDocument()
      expect(screen.getByTestId('working-tree-directory').textContent)
        .toBe('/home/dev/repos/lm-worktrees/wt')
    })

    it('says branch in the title, the button and the status rows', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({ isWorktree: false }))
      renderDialog({ isWorktree: false })

      await waitFor(() => expect(screen.getByRole('heading', { name: 'Delete Branch' })).toBeInTheDocument())
      expect(screen.getByRole('button', { name: 'Delete Branch' })).toBeInTheDocument()
      expect(screen.getByText('Branch')).toBeInTheDocument()
      // The directory the dialog is locked to. A branch response carries no
      // worktree path, so `gitToplevel` is the only source for this row.
      expect(screen.getByTestId('working-tree-directory').textContent).toBe('/repo')
    })

    // Before the inspect RPC lands there is nothing else to go on, and a title
    // that flips from "branch" to "worktree" a beat later is worse than one
    // that was right from the start.
    it('seeds the title from the row while the inspect RPC is in flight', () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockReturnValue(new Promise<InspectBranchDeletionResponse>(() => {}))
      renderDialog({ isWorktree: true })

      expect(screen.getByRole('heading', { name: 'Delete Worktree' })).toBeInTheDocument()
    })

    // The seed is the sidebar bucket's view of the path, and the bucket keeps
    // the first tab's answer. The worker's own answer wins over it.
    it('lets the inspect response overrule a wrong seed', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
        makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
      )
      renderDialog({ isWorktree: false })

      await waitFor(() => expect(screen.getByRole('heading', { name: 'Delete Worktree' })).toBeInTheDocument())
    })

    it('states what a worktree delete destroys', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
        makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
      )
      renderDialog({ isWorktree: true })

      await waitFor(() => expect(screen.getByTestId('branch-delete-consequence').textContent)
        .toBe('Deleting removes this worktree directory and its branch.'))
      expect(screen.queryByTestId('force-delete-warning')).toBeNull()
    })

    it('states what a branch delete does to the working directory', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({ isWorktree: false }))
      renderDialog({ isWorktree: false })

      await waitFor(() => expect(screen.getByTestId('branch-delete-consequence').textContent)
        .toBe('Deleting removes the branch. This working directory switches to the branch you pick below.'))
    })

    // The "only branch" case offers no delete at all, so promising a switch
    // target the dialog cannot give would be a lie.
    it('states no consequence when there is no other branch to switch to', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
        makeInspectResp({ isWorktree: false, branches: [] }),
      )
      renderDialog({ isWorktree: false })

      await waitFor(() => expect(screen.getByText(/no local branch to delete/)).toBeInTheDocument())
      expect(screen.queryByTestId('branch-delete-consequence')).toBeNull()
    })
  })

  it('shows a loader while inspecting branch state', async () => {
    let resolve: (r: InspectBranchDeletionResponse) => void = () => {}
    vi.mocked(workerGit.inspectBranchDeletion).mockReturnValue(
      new Promise<InspectBranchDeletionResponse>((r) => { resolve = r }),
    )
    renderDialog()
    expect(screen.getByText(/Inspecting branch state/)).toBeInTheDocument()
    // Unblock the resource so the dialog doesn't leak the promise.
    resolve(makeInspectResp({ isWorktree: true, worktreePath: '/wt' }))
  })

  it('names the running work the delete would interrupt', async () => {
    // This flow closes a whole branch group AND deletes its working directory,
    // and it runs below handleTabClose, so nothing else asks. BranchStatusInfo
    // only counts the tabs ("2 terminals will be stopped"); it never names the
    // process still writing into the directory about to be removed.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const busyTab = makeTerminalTab('t-busy')
    renderDialog({
      tabs: [busyTab],
      checkActivity: async () => ({
        errors: [],
        busyTabs: [
          {
            tab: busyTab,
            title: 'dev server',
            reason: {
              kind: 'terminal-processes',
              processes: [
                create(TerminalProcessSchema, { pid: 51234, name: 'node' }),
              ],
              totalCount: 1,
            },
          },
        ],
      }),
    })

    await waitFor(() => expect(screen.getByTestId('branch-delete-busy')).toBeInTheDocument())
    expect(screen.getByText('dev server')).toBeInTheDocument()
    expect(screen.getByText('node (pid 51234)')).toBeInTheDocument()
  })

  it('keeps the same dialog open and Delete disabled while the activity check runs', async () => {
    const inspection = deferred<InspectBranchDeletionResponse>()
    const activity = deferred<BusyTab[]>()
    vi.mocked(workerGit.inspectBranchDeletion).mockReturnValue(inspection.promise)
    const tab = makeAgentTab('busy-agent')
    renderDialog({
      isWorktree: true,
      tabs: [tab],
      checkActivity: async () => ({ busyTabs: await activity.promise, errors: [] }),
    }, props => <Suspense fallback={<p>Loading the workspace</p>}>{props.children}</Suspense>)

    const dialog = screen.getByRole('dialog', { name: 'Delete Worktree' })
    expect(screen.getByText('Inspecting branch state')).toBeInTheDocument()
    inspection.resolve(makeInspectResp({ isWorktree: true, worktreePath: '/wt' }))
    await inspection.promise
    expect(screen.queryByText('Loading the workspace')).toBeNull()
    expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument()
    expect(screen.getByRole('dialog', { name: 'Delete Worktree' })).toBe(dialog)
    expect(deleteButton()).toBeDisabled()
    expect(screen.getByRole('status')).toHaveTextContent('Checking tab activity')

    activity.resolve([
      {
        tab,
        title: 'Busy agent',
        reason: { kind: 'agent-work', activeBackgroundTasks: [], activeChildAgents: [] },
      },
    ])
    await waitFor(() => expect(deleteButton()).toBeEnabled())
    expect(screen.getByTestId('branch-delete-busy')).toHaveTextContent('Busy agent')
    expect(screen.getByRole('dialog', { name: 'Delete Worktree' })).toBe(dialog)
    expect(screen.queryByRole('status')).toBeNull()
  })

  // The Computer tab under the agent has no folder, so its Worker says nothing about this worktree.
  it.each([
    ['Delete Worktree', ''],
    ['Close Tabs, Keep Worktree', 'Worktree is locked'],
  ])('permits %s while the Worker of a Computer tab that closes with it is offline', async (button, worktreeRemovalBlockedReason) => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({ isWorktree: true, worktreeRemovalBlockedReason }))
    vi.mocked(workerAgent.inspectAgentActivity).mockResolvedValue(create(InspectAgentActivityResponseSchema, {
      verdicts: [{ tabId: 'agent', status: TabHydrationStatus.ABSENT }],
    }))
    vi.mocked(workerComputer.listComputerSessions).mockRejectedValue(new Error('worker is offline'))
    renderDialog({
      tabs: [
        makeAgentTab('agent'),
        { type: TabType.COMPUTER, id: 'computer', title: 'Computer', tileId: 'tile-1', position: '1', workerId: 'w2' } as Tab,
      ],
      checkActivity: createTabBusyProbe({
        tasksFor: () => [],
        seedActivity: vi.fn(),
      }).checkMany,
    })
    await waitFor(() => expect(screen.getByRole('button', { name: button })).toBeEnabled())
    expect(workerComputer.listComputerSessions).toHaveBeenCalledWith('w2', {})
    expect(screen.queryByText('worker is offline')).toBeNull()
  })

  it('keeps Delete disabled when a Worker activity RPC fails', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({ isWorktree: true }))
    vi.mocked(workerTerminal.inspectTerminalProcesses).mockRejectedValueOnce(new Error('Terminal scan failed'))
    const { closeWorktreeTabsKeeping } = renderDialog({
      tabs: [
        makeTerminalTab('terminal'),
      ],
      checkActivity: createTabBusyProbe({
        tasksFor: () => [],
        seedActivity: vi.fn(),
      }).checkMany,
    })

    expect(await screen.findByRole('alert')).toHaveTextContent('Terminal scan failed')
    expect(deleteButton()).toBeDisabled()
    expect(closeWorktreeTabsKeeping).not.toHaveBeenCalled()
    vi.mocked(workerTerminal.inspectTerminalProcesses).mockResolvedValueOnce(create(InspectTerminalProcessesResponseSchema))
    fireEvent.click(screen.getByRole('button', { name: 'Retry Activity Check' }))
    await waitFor(() => expect(deleteButton()).toBeEnabled())
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps the worktree and its tabs while the activity check is pending', async () => {
    const activity = deferred<BusyTab[]>()
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
      isWorktree: true,
      worktreeRemovalBlockedReason: 'Worktree is locked',
    }))
    const { closeWorktreeTabsKeeping } = renderDialog({
      checkActivity: async () => ({ busyTabs: await activity.promise, errors: [] }),
    })
    const keep = await screen.findByRole('button', { name: 'Close Tabs, Keep Worktree' })
    expect(keep).toBeDisabled()
    expect(closeWorktreeTabsKeeping).not.toHaveBeenCalled()
    activity.resolve([])
    await waitFor(() => expect(keep).toBeEnabled())
  })

  it('leaves tabs running during in-place branch deletion without asking for activity', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    const checkActivity = vi.fn(async () => ({ busyTabs: [], errors: [] }))
    renderDialog({
      isWorktree: true,
      tabs: [
        makeAgentTab('a1'),
        makeFileTab('f1'),
      ],
      checkActivity,
    })

    expect(await screen.findByText('1 agent will keep running.')).toBeInTheDocument()
    expect(checkActivity).not.toHaveBeenCalled()
    expect(screen.queryByText(/file will be closed/)).toBeNull()
  })

  it.each([true, false])('pushes from the exact live subdirectory only when still owned (%s)', async (present) => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({ canPush: true, unpushedCommitCount: 1 }))
    vi.mocked(workerGit.pushBranch).mockResolvedValue(create(PushBranchResponseSchema))
    const tab = {
      ...makeAgentTab('subdirectory'),
      workingDir: '/repo/subdir',
      gitToplevel: '/repo',
    }
    let live = true
    const liveTab = vi.fn(() => live ? tab : undefined)
    renderDialog({
      tabs: [tab],
      liveTab,
      checkoutPinId: 'pin-id',
    })
    const push = await screen.findByRole('button', { name: 'Push' })
    live = present
    fireEvent.click(push)
    if (present)
      await waitFor(() => expect(workerGit.pushBranch).toHaveBeenCalledExactlyOnceWith('w1', { workingDir: '/repo/subdir' }))
    else
      expect(workerGit.pushBranch).not.toHaveBeenCalled()
  })

  it('explains why a pushable pinned checkout needs an owned tab and hides close-tabs when none exist', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
      isWorktree: true,
      canPush: true,
      unpushedCommitCount: 1,
      worktreeRemovalForceReasons: ['The worktree has uncommitted or untracked changes'],
    }))
    renderDialog({ tabs: [] })
    const notice = await screen.findByText('Open a tab in this checkout to push changes.')
    expect(notice).toBeVisible()
    expect(notice.closest('footer')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Push' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Close Tabs, Keep Worktree' })).toBeNull()
  })

  it('disables worktree deletion until Push and its refresh have settled', async () => {
    const push = deferred<Awaited<ReturnType<typeof workerGit.pushBranch>>>()
    const refresh = deferred<InspectBranchDeletionResponse>()
    const info = makeInspectResp({ isWorktree: true, canPush: true, unpushedCommitCount: 1 })
    vi.mocked(workerGit.pushBranch).mockReturnValueOnce(push.promise)
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValueOnce(info).mockReturnValueOnce(refresh.promise)
    const { closeWorktreeTabsKeeping } = renderDialog()
    await waitFor(() => expect(deleteButton()).toBeEnabled())

    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    expect(deleteButton()).toBeDisabled()
    push.resolve(create(PushBranchResponseSchema))
    await waitFor(() => expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(2))
    expect(deleteButton()).toBeDisabled()
    expect(closeWorktreeTabsKeeping).not.toHaveBeenCalled()
    refresh.resolve(info)
    await waitFor(() => expect(deleteButton()).toBeEnabled())
  })

  it('reports a failed activity check inside the dialog and keeps Delete disabled', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const { closeWorktreeTabsKeeping } = renderDialog({
      isWorktree: true,
      checkActivity: async () => { throw new Error('Activity check failed') },
    })

    expect(await screen.findByRole('alert')).toHaveTextContent('Activity check failed')
    expect(screen.getByRole('dialog', { name: 'Delete Worktree' })).toBeInTheDocument()
    expect(deleteButton()).toBeDisabled()
    expect(closeWorktreeTabsKeeping).not.toHaveBeenCalled()
  })

  it('forwards all tabs and the original checkout selection to the coordinator', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const tabs = [
      makeAgentTab('a1'),
      makeFileTab('f1'),
      makeTerminalTab('t1'),
    ]
    const affectedTabs = [
      ...tabs,
      makeAgentTab('child-in-another-checkout'),
    ]
    const props = renderDialog({ tabs, affectedTabs })
    await waitFor(() => expect(deleteButton()).toBeEnabled())

    expect(workerGit.inspectBranchDeletion).toHaveBeenCalledWith('w1', {
      path: '/repo',
      prepareWorktreeRemoval: true,
    }, expect.anything())
    expect(workerGit.inspectWorktreeRemoval).not.toHaveBeenCalled()
    expect(props.closeReviewedWorktree).not.toHaveBeenCalled()
    await clickDelete()

    await waitFor(() => expect(props.onClose).toHaveBeenCalledTimes(1))
    expect(workerGit.inspectWorktreeRemoval).not.toHaveBeenCalled()
    expect(props.closeReviewedWorktree).toHaveBeenCalledExactlyOnceWith({
      workerId: 'w1',
      path: '/wt',
      selectionId: 'reviewed-worktree',
      force: false,
    })
    expect(props.closeWorktreeTabsKeeping).not.toHaveBeenCalled()
  })

  it('uses the reviewed selection for an untracked checkout', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        isWorktree: true,
        worktreePath: '/wt',
        worktreeId: '',
        removalSelectionId: 'untracked-selection',
      }),
    )
    const { closeReviewedWorktree } = renderDialog()
    await waitFor(() => expect(deleteButton()).toBeEnabled())

    await clickDelete()

    await waitFor(() => expect(closeReviewedWorktree).toHaveBeenCalledExactlyOnceWith({
      workerId: 'w1',
      path: '/wt',
      selectionId: 'untracked-selection',
      force: false,
    }))
  })

  it('waits for the reviewed close to report its outcome', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const completion = deferred<boolean>()
    const closeReviewedWorktree = vi.fn(() => completion.promise)
    const props = renderDialog({ closeReviewedWorktree })
    await waitFor(() => expect(deleteButton()).toBeEnabled())

    await clickDelete()

    await waitFor(() => expect(closeReviewedWorktree).toHaveBeenCalledTimes(1))
    expect(screen.getByRole('button', { name: /Deleting/ })).toBeInTheDocument()
    expect(props.onClose).not.toHaveBeenCalled()
    completion.resolve(true)
    await waitFor(() => expect(props.onClose).toHaveBeenCalledTimes(1))
  })

  it('keeps the worktree dialog open when the coordinator refuses deletion', async () => {
    // The refusals git states up front are raised while the dialog is still
    // open, because a closed dialog can render none of them. Nothing may be
    // destroyed on this path: the tabs are the user's only route back to
    // the worktree.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const closeReviewedWorktree = vi.fn(async () => false)
    const closeWorktreeTabsKeeping = makeCloseWorktreeTabsKeeping()
    const props = renderDialog({ closeWorktreeTabsKeeping, closeReviewedWorktree })
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())

    await clickDelete()

    await waitFor(() => expect(closeReviewedWorktree).toHaveBeenCalledOnce())
    expect(screen.getByRole('dialog', { name: 'Delete Worktree' })).toBeInTheDocument()
    expect(closeWorktreeTabsKeeping).not.toHaveBeenCalled()
    expect(props.onClose).not.toHaveBeenCalled()
    expect(showInfoToast).not.toHaveBeenCalled()
  })

  it('keeps the dialog open when the coordinator cannot verify deletion', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const closeReviewedWorktree = vi.fn(async () => false)
    const props = renderDialog({ closeReviewedWorktree })
    await waitFor(() => expect(deleteButton()).toBeEnabled())

    await clickDelete()

    await waitFor(() => expect(closeReviewedWorktree).toHaveBeenCalledOnce())
    expect(screen.getByRole('dialog', { name: 'Delete Worktree' })).toBeInTheDocument()
    expect(props.closeWorktreeTabsKeeping).not.toHaveBeenCalled()
    expect(props.onClose).not.toHaveBeenCalled()
  })

  it('worktree variant: a blocked reason on the OPEN inspect disables Delete up front', async () => {
    // The user must learn the refusal BEFORE arming a destructive two-click
    // confirm, not after firing it. The verdict rides on the same open-time
    // inspect that populated the dialog, so it costs no extra round trip --
    // exactly what the last-tab dialog already does with the same verdict.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        isWorktree: true,
        worktreePath: '/wt',
        worktreeRemovalBlockedReason: 'This worktree is locked (held for review). Unlock it with `git worktree unlock` first.',
      }),
    )
    const closeWorktreeTabsKeeping = makeCloseWorktreeTabsKeeping()
    renderDialog({ closeWorktreeTabsKeeping })
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())

    const del = deleteButton()
    expect(del.disabled).toBe(true)
    expect(reasonOf(del)).toContain('held for review')
    // Visible text, not the tooltip alone: a greyed-out destructive option
    // with no stated reason looks like a defect.
    expect(screen.getAllByText(/held for review/).length).toBeGreaterThan(0)
    // Nothing was armed, so the dialog proved no selection either.
    expect(workerGit.inspectWorktreeRemoval).not.toHaveBeenCalled()
    expect(closeWorktreeTabsKeeping).not.toHaveBeenCalled()
  })

  it('worktree variant: a blocked reason offers the close-tabs escape hatch', async () => {
    // A refused removal must not leave Cancel as the dialog's one enabled
    // action. The tabs are still closable -- only the removal is refused --
    // so this is the counterpart of the last-tab dialog's "Close anyway".
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        isWorktree: true,
        worktreePath: '/wt',
        worktreeRemovalBlockedReason: 'This worktree is locked. Unlock it with `git worktree unlock` first.',
      }),
    )
    const closeWorktreeTabsKeeping = makeCloseWorktreeTabsKeeping()
    const tabs = [
      makeAgentTab('a1'),
    ]
    const props = renderDialog({ tabs, closeWorktreeTabsKeeping })
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())

    fireEvent.click(screen.getByRole('button', { name: 'Close Tabs, Keep Worktree' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))

    await waitFor(() => expect(closeWorktreeTabsKeeping).toHaveBeenCalledExactlyOnceWith())
    await waitFor(() => expect(props.onClose).toHaveBeenCalledTimes(1))
  })

  it('worktree variant: no blocked reason leaves Delete enabled and offers no escape hatch', async () => {
    // The mirror, and the case that matters most: a field read that goes
    // wrong here disables Delete on every worktree branch.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    renderDialog()
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())

    const del = deleteButton()
    expect(del.disabled).toBe(false)
    expect(del.title).toBe('')
    expect(screen.queryByRole('button', { name: 'Close Tabs, Keep Worktree' })).not.toBeInTheDocument()
  })

  it('non-worktree variant: a stray blocked reason cannot disable the in-place delete', async () => {
    // The in-place delete removes no worktree, so the removal verdict must
    // not restrict it. The worker sets the field only for a worktree, and
    // the dialog restates that gate so the two cannot disagree.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: false, worktreeRemovalBlockedReason: 'This worktree is locked.' }),
    )
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'main')

    expect(screen.queryByText(/This worktree is locked/)).not.toBeInTheDocument()
    expect((deleteButton()).disabled).toBe(false)
  })

  it('non-worktree variant: sends no removal proof', async () => {
    // The in-place delete removes no worktree, so the coordinator proves no
    // selection for it. The dialog itself never proves one.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'main')

    await clickDelete()

    await waitFor(() => expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1))
    expect(workerGit.inspectWorktreeRemoval).not.toHaveBeenCalled()
  })

  it('passes both File tabs to the reviewed checkout close', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const tabs = [
      makeFileTab('f1'),
      makeFileTab('f2'),
    ]
    const props = renderDialog({ tabs })
    await waitFor(() => expect(deleteButton()).toBeEnabled())

    await clickDelete()

    await waitFor(() => expect(props.closeReviewedWorktree).toHaveBeenCalledExactlyOnceWith({
      workerId: 'w1',
      path: '/wt',
      selectionId: 'reviewed-worktree',
      force: false,
    }))
    await waitFor(() => expect(props.onClose).toHaveBeenCalledTimes(1))
  })

  // Every Browser tab of the group is counted, and the count reads as closed
  // viewers: a browser session holds no process of the branch.
  it('worktree variant counts the group\'s browser tabs', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    renderDialog({
      tabs: [
        makeAgentTab('a1'),
        makeBrowserTab('b1'),
        makeBrowserTab('b2'),
      ],
    })
    await waitFor(() => expect(screen.getByText('1 agent will be stopped, 2 browsers will be closed.')).toBeInTheDocument())
  })

  it('worktree variant counts a lone browser tab in the singular', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    renderDialog({
      tabs: [
        makeBrowserTab('b1'),
      ],
    })
    await waitFor(() => expect(screen.getByText('1 browser will be closed.')).toBeInTheDocument())
  })

  it('non-worktree variant: Delete disabled until switch-to is chosen', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())

    const del = deleteButton()
    expect(del.disabled).toBe(true)

    pickMenuValue('branch-select-menu', 'main')
    await waitFor(() => expect(del.disabled).toBe(false))
  })

  it('non-worktree variant: fires onBranchChanged with the chosen switch-to branch', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    const onBranchChanged = vi.fn()
    const closeWorktreeTabsKeeping = makeCloseWorktreeTabsKeeping()
    renderDialog({ onBranchChanged, closeWorktreeTabsKeeping })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'main')

    await clickDelete()
    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledTimes(1))
    expect(onBranchChanged).toHaveBeenCalledWith('main')
    // The branch path switches the working dir and leaves the tabs running
    // on the new branch — unlike the worktree path, it must NOT close any
    // tab. Pins the worktree-vs-branch behavioral split from the branch side.
    expect(closeWorktreeTabsKeeping).not.toHaveBeenCalled()
  })

  it('non-worktree variant: notifies onBranchChanged BEFORE onClose', async () => {
    // The order changes the behavior; it is not cosmetic. `onClose` tears
    // down the subtree that owns this dialog in AppShellDialogs. A parent
    // callback that runs after the close can read disposed state, and Solid
    // answers such a read with a thrown string. The close ran first, so it
    // discarded the sidebar stamp and the git-status refresh. The deleted
    // branch's label stayed on screen until a reload.
    //
    // The dialog's own try/catch — not this order — is what keeps a
    // callback throw out of `run`'s "Delete failed" banner.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    const calls: string[] = []
    const onBranchChanged = vi.fn(() => {
      calls.push('onBranchChanged')
    })
    const onClose = vi.fn(() => {
      calls.push('onClose')
    })
    renderDialog({ onBranchChanged, onClose })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'main')

    await clickDelete()
    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1))
    expect(calls).toEqual(['onBranchChanged', 'onClose'])
  })

  it('non-worktree variant: closes even when no onBranchChanged is supplied', async () => {
    // `onBranchChanged` is optional, and the close now runs AFTER it. An
    // absent callback must therefore still reach `props.onClose()`. The
    // optional call must not drop the close -- so this render supplies no
    // callback at all rather than a present-undefined one.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    const props = renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'main')

    await clickDelete()
    await waitFor(() => expect(props.onClose).toHaveBeenCalledTimes(1))
    expect(showInfoToast).toHaveBeenCalledWith('Branch deleted')
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it('non-worktree variant: stamps the local name when switching to a remote-tracking ref', async () => {
    // The worker's deleteBranchInDir routes through checkoutBranchInDir,
    // which resolves 'origin/foo' to the local branch 'foo' before
    // deleting. The sidebar shows the local name, so onBranchChanged
    // must too. Regression for a bug where the raw remote ref was
    // stamped onto every tab in the branch group, leaving the sidebar
    // label disagreeing with HEAD until something else triggered a
    // refresh.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        branches: inventory(['main', 'doomed'], ['origin/foo']),
      }),
    )
    const onBranchChanged = vi.fn()
    renderDialog({ onBranchChanged })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'origin/foo')

    await clickDelete()
    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledTimes(1))
    expect(onBranchChanged).toHaveBeenCalledWith('foo')
  })

  it('non-worktree variant: keeps a local-branch name verbatim even when it contains "/"', async () => {
    // A legitimate local branch like `feature/auth` must NOT have its
    // prefix stripped — otherwise the sidebar would stamp `auth` on
    // every tab in the group while HEAD is actually on `feature/auth`.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        branches: [
          { $typeName: 'leapmux.v1.GitBranchEntry', name: 'feature/auth', isRemote: false },
          { $typeName: 'leapmux.v1.GitBranchEntry', name: 'doomed', isRemote: false },
        ] as GitBranchEntry[],
      }),
    )
    const onBranchChanged = vi.fn()
    renderDialog({ onBranchChanged })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'feature/auth')

    await clickDelete()
    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledTimes(1))
    expect(onBranchChanged).toHaveBeenCalledWith('feature/auth')
  })

  it('mounts with exactly one inspectBranchDeletion call (no separate list-branches RPC)', async () => {
    // The inspect RPC carries the branch picker list inline (worker-side
    // fan-out), so the dialog needs only one round trip at open time.
    // A regression that re-introduces a second fetch would either fail
    // this count assertion or trip the mock (no `listGitBranches` is
    // declared in the workerRpc mock above).
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(1)
  })

  it('asks the Worker to prepare the worktree removal and sends no branch hint', async () => {
    // The Worker reads the branch from the checkout itself. A branch label
    // from the row that opened the dialog could be stale, so the request
    // carries the path only.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    renderDialog()
    await waitFor(() => expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(1))
    const inspectCall = vi.mocked(workerGit.inspectBranchDeletion).mock.calls[0]
    if (inspectCall === undefined)
      throw new Error('expected the inspect call to have fired')
    const [, req] = inspectCall
    expect(req).toEqual({ path: '/repo', prepareWorktreeRemoval: true })
  })

  it('submits the refreshed tip after Push on the same branch', async () => {
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp({
        ...pushable,
        reviewedTip: 'a'.repeat(40),
      }))
      .mockResolvedValueOnce(makeInspectResp({
        reviewedTip: 'b'.repeat(40),
      }))
    renderDialog()
    await selectSwitchTarget('main')
    fireEvent.click(pushButton())
    await waitFor(() => expect(showInfoToast).toHaveBeenCalledWith('Branch pushed successfully'))
    await clickDelete()
    expect(vi.mocked(workerGit.deleteBranch).mock.calls[0]?.[1]).toMatchObject({
      reviewedTip: 'b'.repeat(40),
    })
  })

  it('locks the picker during Push and expires the review if the branch changes', async () => {
    const refresh = deferred<ReturnType<typeof makeInspectResp>>()
    const push = deferred<Awaited<ReturnType<typeof workerGit.pushBranch>>>()
    vi.mocked(workerGit.pushBranch).mockReturnValueOnce(push.promise)
    const snapshot = (branchName: string) => makeInspectResp({
      ...pushable,
      branchName,
      branchNames: ['doomed', 'main', 'release'],
    })
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(snapshot('doomed'))
      .mockReturnValueOnce(refresh.promise)
    renderDialog()
    await selectSwitchTarget('release')
    fireEvent.click(pushButton())
    expect.soft(menuTrigger(branchMenu)).toBeDisabled()
    push.resolve(create(PushBranchResponseSchema))
    await waitFor(() => expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(2))
    expect.soft(menuTrigger(branchMenu)).toBeDisabled()
    refresh.resolve(snapshot('main'))
    await waitFor(() => expect(showInfoToast).toHaveBeenCalledWith('Branch pushed successfully'))
    await expectExpiredReview()
    expect(screen.getByText(/checkout changed/i)).toBeInTheDocument()
    expect(workerGit.deleteBranch).not.toHaveBeenCalled()
  })

  it('blocks an unborn branch even with another checkout available', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
      branchName: 'unborn',
      branches: inventory(['main'], ['origin/other']),
    }))
    renderDialog()
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())
    expect(deleteButton()).toBeDisabled()
    expect(screen.queryByTestId(branchMenu)).toBeNull()
    expect(screen.getByText(/no local branch to delete/i)).toBeInTheDocument()
  })

  it('re-runs inspect once and re-populates the branch list on refreshInspect after push', async () => {
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp({
        ...pushable,
        branches: inventory(['doomed', 'main'], ['origin/release']),
      }))
      .mockResolvedValueOnce(makeInspectResp({
        branches: inventory(['main', 'feature', 'doomed'], ['origin/doomed', 'origin/new']),
      }))
    renderDialog({
      tabs: [
        makeTerminalTab('t1'),
      ],
    })
    await selectSwitchTarget('origin/release')
    expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(1)
    fireEvent.click(pushButton())
    await waitFor(() => expect(showInfoToast).toHaveBeenCalledWith('Branch pushed successfully'))
    expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(2)
    expect.soft(menuOptionValues(branchMenu)).toEqual(['main', 'feature', 'origin/new'])
    expect.soft(menuTrigger(branchMenu)).toHaveAttribute('data-value', '')
    expect.soft(deleteButton()).toBeDisabled()
    await selectSwitchTarget('origin/new')
  })

  it.each([true, false])('checks switch identity across two refreshes with replacement %s', async (replace) => {
    const target = 'origin/release'
    const snapshot = (locals: string[]) => makeInspectResp({
      ...pushable,
      branches: inventory(locals, [target]),
    })
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(snapshot(['doomed']))
      .mockResolvedValueOnce(snapshot(replace
        ? ['doomed', target]
        : ['doomed']))
      .mockResolvedValueOnce(snapshot(['doomed']))
    renderDialog()
    await selectSwitchTarget(target)
    for (const count of [1, 2]) {
      fireEvent.click(pushButton())
      await waitFor(() => expect(showInfoToast).toHaveBeenCalledTimes(count))
      expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(count + 1)
      expect.soft(menuTrigger(branchMenu)).toHaveAttribute('data-value', replace ? '' : target)
      expect.soft(deleteButton().disabled).toBe(replace)
      expect(workerGit.deleteBranch).not.toHaveBeenCalled()
    }
    if (replace)
      await selectSwitchTarget(target)
  })

  it('worktree response carries no branch list (worker contract: empty when isWorktree)', async () => {
    // The worker leaves InspectBranchDeletionResponse.branches empty
    // when isWorktree is true, since the dialog renders no picker.
    // Pin the contract so a regression that always populates the list
    // (wasting bytes on every worktree open) trips this test.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    renderDialog({ isWorktree: true })
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())
    expect(screen.queryByText(/Switch this working directory to:/)).toBeNull()
  })

  it('preserves the branch when deleting its worktree', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const onBranchChanged = vi.fn()
    const props = renderDialog({ onBranchChanged })
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())
    await clickDelete()
    await waitFor(() => expect(props.closeReviewedWorktree).toHaveBeenCalled())
    expect(workerGit.getGitInfo).not.toHaveBeenCalled()
    expect(onBranchChanged).not.toHaveBeenCalled()
  })

  it('non-worktree variant fires deleteBranch with the chosen switch target', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())

    pickMenuValue('branch-select-menu', 'main')

    await clickDelete()

    await waitFor(() => expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1))
    expect(vi.mocked(workerGit.deleteBranch).mock.calls[0]?.[1]).toMatchObject({
      branchToDelete: 'doomed',
      switchToBranch: 'refs/heads/main',
      path: '/repo',
    })
  })

  it.each(checkoutCases.filter(c => c.deleting))('$why', async ({ branches, deleting, expected }) => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
      branchName: deleting!,
      branches,
    }))
    renderDialog()
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())
    if (expected.length === 0) {
      expect(screen.queryByTestId(branchMenu)).toBeNull()
      expect(deleteButton()).toBeDisabled()
    }
    else {
      expect(menuOptionValues(branchMenu)).toEqual(expected)
    }
  })

  it('non-worktree variant filters out the current branch from the switch-to list', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        branchNames: ['doomed', 'main', 'feature'],
      }),
    )
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    const optionValues = menuOptionValues('branch-select-menu')
    // Exact set: the
    // doomed/current branch is filtered out, the rest preserve order.
    expect(optionValues).toEqual(['main', 'feature'])
  })

  it('only-branch case disables Delete and shows the explanatory copy', async () => {
    // Only the doomed branch in the candidate list ⇒ after filtering,
    // the picker has no candidates and Delete stays disabled.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        branchNames: ['doomed'],
      }),
    )
    renderDialog()
    await waitFor(() =>
      expect(screen.getByText(/Cannot delete the only branch/)).toBeInTheDocument(),
    )
    const del = deleteButton()
    expect(del.disabled).toBe(true)
  })

  it.each([
    {
      branchName: 'main',
      locals: ['main'],
      remotes: ['origin/main'],
    },
    {
      branchName: 'main',
      locals: ['main'],
      remotes: ['origin/main', 'upstream/main'],
    },
    {
      branchName: 'feature/auth',
      locals: ['feature/auth'],
      remotes: ['origin/feature/auth'],
    },
    {
      branchName: 'main',
      locals: [],
      remotes: ['origin/main'],
    },
    {
      branchName: 'origin/main',
      locals: [],
      remotes: ['origin/main'],
    },
  ])('blocks deletion when all other refs resolve to the current branch with %j', async ({ branchName, locals, remotes }) => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
      branchName,
      branches: inventory(locals, remotes),
    }))
    renderDialog()
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())
    const reason = locals.length ? /Cannot delete the only branch/ : /no local branch to delete/
    expect(screen.getByText(reason)).toBeInTheDocument()
    expect(screen.queryByTestId('branch-delete-consequence')).toBeNull()
    expect(screen.queryByTestId(branchMenu)).toBeNull()
    expect(screen.queryByText(/will keep running|will be stopped/)).toBeNull()
    expect(deleteButton()).toBeDisabled()
    fireEvent.click(deleteButton())
    expect(workerGit.deleteBranch).not.toHaveBeenCalled()
  })

  it('only-branch case hides the affected-tabs line (delete cannot proceed)', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        branchNames: ['doomed'],
      }),
    )
    renderDialog({
      tabs: [
        makeAgentTab('a1'),
        makeTerminalTab('t1'),
      ],
    })
    await waitFor(() => expect(screen.getByText(/Cannot delete the only branch/)).toBeInTheDocument())
    // Neither "stopped" nor "kept-running" wording should appear when
    // the delete can't go through.
    expect(screen.queryByText(/will be stopped/)).toBeNull()
    expect(screen.queryByText(/will keep running/)).toBeNull()
  })

  it('shows the Commit and Push button when canPush is true', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ canPush: true, hasUncommittedChanges: true, diffAdded: 1 }),
    )
    renderDialog()
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Commit and Push/ })).toBeInTheDocument()
    })
  })

  it('hides the Commit and Push button when canPush is false', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ canPush: false, hasUncommittedChanges: false, unpushedCommitCount: 0 }),
    )
    renderDialog()
    // Wait for the dialog to settle into the non-worktree layout.
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    expect(screen.queryByRole('button', { name: /Commit and Push/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Push' })).toBeNull()
  })

  it('hides the Push button when canPush is true but the branch is already clean', async () => {
    // Even when the Worker allows Push, a clean tree whose fetched
    // destination is up to date has nothing to publish.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        canPush: true,
        hasUncommittedChanges: false,
        unpushedCommitCount: 0,
        upstreamExists: true,
        remoteBranchMissing: false,
      }),
    )
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    expect(screen.getByText(/No uncommitted changes or commits ahead of the upstream/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Commit and Push/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Push' })).toBeNull()
  })

  it('shows the Push button when only upstream is missing (no other pending work)', async () => {
    // With no upstream, the fixture reports a NOT_FETCHED destination.
    // That publication state keeps Push available even on a clean tree.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        canPush: true,
        hasUncommittedChanges: false,
        unpushedCommitCount: 0,
        upstreamExists: false,
        remoteBranchMissing: false,
      }),
    )
    renderDialog()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument())
  })

  it('shows the Push button when only the remote branch is missing (upstream still set)', async () => {
    // A missing remote branch also produces NOT_FETCHED, even with an upstream.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        canPush: true,
        hasUncommittedChanges: false,
        unpushedCommitCount: 0,
        upstreamExists: true,
        remoteBranchMissing: true,
      }),
    )
    renderDialog()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument())
  })

  it('pushes from the group\'s dir whatever kinds of tab it holds', async () => {
    // No anchor tab, and so no kind preference to get wrong. The push
    // specifies a DIRECTORY, which every tab in a branch group shares by
    // construction and which is client-side metadata on the joined tab -- so
    // it needs no worker-side row. Anchoring on a tab used to mean a FILE tab
    // could be chosen whose `worker_tab_payloads` row a peer's close
    // hard-deleted, and the push failed with "tab payload not found" while a
    // healthy terminal sat beside it.
    const inspectResp = makeInspectResp({ canPush: true, unpushedCommitCount: 1 })
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(inspectResp)
    renderDialog({
      tabs: [
        makeFileTab('f1'),
        makeTerminalTab('t1'),
      ],
    })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument())

    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => expect(workerGit.pushBranch).toHaveBeenCalledTimes(1))
    expect(vi.mocked(workerGit.pushBranch).mock.calls[0]?.[1]).toEqual({ workingDir: '/repo' })
  })

  it('offers push for a group made only of FILE tabs', async () => {
    // This group had no push affordance at all while FILE tabs could not
    // anchor one -- the user had to open a terminal in the branch just to push
    // it before deleting. There is nothing special about the group: its tabs
    // name a working dir, so the worker can commit and push from it.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ canPush: true, unpushedCommitCount: 1 }),
    )
    renderDialog({
      tabs: [
        makeFileTab('f1'),
        makeFileTab('f2'),
      ],
    })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument())

    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => expect(workerGit.pushBranch).toHaveBeenCalledTimes(1))
    expect(vi.mocked(workerGit.pushBranch).mock.calls[0]?.[1]).toEqual({ workingDir: '/repo' })
  })

  it('hides the push button when no tab in the group holds a directory', async () => {
    // The edge the Show gate covers: a branch row whose tabs all closed while
    // the dialog was open has no dir to push from, and a button that sends an
    // empty one is worse than no button.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ canPush: true, unpushedCommitCount: 1 }),
    )
    renderDialog({ tabs: [] })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    expect(screen.queryByRole('button', { name: /Commit and Push|^Push$/ })).toBeNull()
  })

  it('push button sends the group\'s working dir to pushBranch', async () => {
    const inspectResp = makeInspectResp({ canPush: true, unpushedCommitCount: 2 })
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(inspectResp)
    renderDialog({
      tabs: [
        makeTerminalTab('t1'),
      ],
    })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument())

    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => expect(workerGit.pushBranch).toHaveBeenCalledTimes(1))
    // The worker always re-probes pushStatus to avoid acting on a
    // stale snapshot, so no hint rides the request.
    expect(vi.mocked(workerGit.pushBranch).mock.calls[0]?.[1]).toEqual({ workingDir: '/repo' })
  })

  it('cancel closes without firing any worker RPC', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    const closeWorktreeTabsKeeping = makeCloseWorktreeTabsKeeping()
    renderDialog({ closeWorktreeTabsKeeping })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(workerGit.deleteBranch).not.toHaveBeenCalled()
    expect(closeWorktreeTabsKeeping).not.toHaveBeenCalled()
  })

  it('disables Cancel while DeleteBranch is in flight', async () => {
    // The Dialog `busy` flag covers Escape, the backdrop click, and the X
    // button, but it never reaches a custom footer button. Without an
    // explicit `disabled` the user can dismiss the dialog mid-delete: the
    // RPC keeps running, and a failure then calls setError on a disposed
    // dialog, so the user sees no error at all for a delete that did not
    // happen. DialogFormFooter's own Cancel carries the same gate.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    // Never resolves: holds the dialog in its submitting state.
    vi.mocked(workerGit.deleteBranch).mockReturnValue(new Promise<DeleteBranchResponse>(() => {}))
    const props = renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'main')

    await clickDelete()
    await waitFor(() => expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1))

    const cancel = screen.getByRole('button', { name: 'Cancel' }) as HTMLButtonElement
    expect(cancel.disabled).toBe(true)
    fireEvent.click(cancel)
    expect(props.onClose).not.toHaveBeenCalled()
  })

  it('renders affected-tab counts based on the tabs prop', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    renderDialog({
      tabs: [
        makeAgentTab('a1'),
        makeAgentTab('a2'),
        makeTerminalTab('t1'),
      ],
    })
    await waitFor(() =>
      expect(screen.getByText('2 agents and 1 terminal will be stopped.')).toBeInTheDocument(),
    )
  })

  it('renders the affected-tab counts derived from the tabs snapshot', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    renderDialog({
      tabs: [
        makeAgentTab('a1'),
        makeAgentTab('a2'),
        makeAgentTab('a3'),
        makeAgentTab('a4'),
        makeAgentTab('a5'),
        makeTerminalTab('t1'),
        makeTerminalTab('t2'),
        makeTerminalTab('t3'),
        makeTerminalTab('t4'),
      ],
    })
    await waitFor(() =>
      expect(screen.getByText('5 agents and 4 terminals will be stopped.')).toBeInTheDocument(),
    )
  })

  it('hides the affected-tab line entirely when the snapshot has zero agents/terminals', async () => {
    // The worktree variant counts every tab (agents + terminals) as
    // "will be stopped"; zero counts must hide the line entirely so we
    // don't render "0 agents will be stopped" copy.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    renderDialog({ tabs: [] })
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())
    expect(screen.queryByText(/will be stopped/)).toBeNull()
  })

  it('inspect failure surfaces an error in the dialog and disables Delete', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockRejectedValue(new Error('worker offline'))
    renderDialog()
    await waitFor(() => expect(screen.getByText('worker offline')).toBeInTheDocument())
    const del = deleteButton()
    expect(del.disabled).toBe(true)
  })

  it('keeps remote branches in the non-worktree switch-to picker', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        branches: [
          { $typeName: 'leapmux.v1.GitBranchEntry', name: 'main', isRemote: false },
          { $typeName: 'leapmux.v1.GitBranchEntry', name: 'doomed', isRemote: false },
          {
            $typeName: 'leapmux.v1.GitBranchEntry',
            name: 'origin/release',
            isRemote: true,
            checkoutBranch: 'release',
          },
        ] as GitBranchEntry[],
      }),
    )
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    const optionValues = menuOptionValues('branch-select-menu')
    // Exact set: the doomed/current
    // local branch is dropped, the remote branch survives.
    expect(optionValues).toEqual(['main', 'origin/release'])
  })

  it.each([
    {
      locals: ['main', 'origin/main', 'feature/main'],
      remotes: [
        'origin/main',
        'upstream/main',
        'origin/feature/main',
        'origin/release',
        'fork/topic/main',
      ],
      expected: [
        'origin/main',
        'feature/main',
        'origin/release',
        'fork/topic/main',
      ],
      target: 'origin/main',
    },
    {
      locals: ['main', 'origin/literal'],
      remotes: ['origin/literal'],
      expected: ['origin/literal'],
      target: 'origin/literal',
    },
  ])('preserves a literal local name and unrelated remote targets for $target', async ({ locals, remotes, expected, target }) => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
      branchName: 'main',
      branches: inventory(locals, remotes),
    }))
    const onBranchChanged = vi.fn()
    renderDialog({ onBranchChanged })
    await waitFor(() => expect(menuTrigger(branchMenu)).toBeEnabled())
    expect(menuOptionValues(branchMenu)).toEqual(expected)
    await selectSwitchTarget(target)
    await clickDelete()
    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledWith(target))
    expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1)
    expect(vi.mocked(workerGit.deleteBranch).mock.calls[0]?.[1]).toEqual({
      path: '/repo',
      branchToDelete: 'main',
      reviewedTip: 'a'.repeat(40),
      switchToBranch: `refs/heads/${target}`,
      operationId: expect.any(String),
    })
  })

  it('non-worktree variant says tabs will keep running, not stopped', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    renderDialog({
      tabs: [
        makeAgentTab('a1'),
        makeTerminalTab('t1'),
      ],
    })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    expect(screen.getByText('1 agent and 1 terminal will keep running.')).toBeInTheDocument()
  })

  // An in-place delete closes no tab, so a Browser tab stays open and is not
  // counted as closed.
  it('non-worktree variant leaves the browser tabs out of the count', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    renderDialog({
      tabs: [
        makeAgentTab('a1'),
        makeBrowserTab('b1'),
      ],
    })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    expect(screen.getByText('1 agent will keep running.')).toBeInTheDocument()
    expect(screen.queryByText(/browser/)).toBeNull()
  })

  it('calls a non-worktree checkout a branch, not a worktree', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: false, worktreePath: '' }),
    )
    renderDialog()
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    expect(screen.queryByText('Worktree branch')).toBeNull()
    expect(screen.getByText('Branch')).toBeInTheDocument()
  })

  const primary = (attachedBranch: string) => create(GetGitInfoResponseSchema, {
    checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
    isGitRepo: true,
    isRepoRoot: true,
    currentBranch: attachedBranch || 'a1b2c3d',
    attachedBranch,
  })

  // The Worker refuses a branch that moved, or that lost the last other ref to
  // its commits, after the review. The dialog then shows the current state, so
  // the user can review it without a new dialog.
  it.each([
    { refusal: 'a branch that moved', message: 'the checked out branch or its tip changed after review', reason: RpcErrorReason.UNSPECIFIED },
    { refusal: 'commits that need the force', message: `force deletion is required: ${makeCommitLoss(1).reason}`, reason: RpcErrorReason.FORCE_REQUIRED },
  ])('shows the new state after the Worker refuses $refusal', async ({ message, reason }) => {
    const loss = makeCommitLoss(1)
    const refreshed = deferred<InspectBranchDeletionResponse>()
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp(pushable))
      .mockReturnValueOnce(refreshed.promise)
    vi.mocked(workerGit.deleteBranch).mockRejectedValueOnce(new ChannelError('rpc', message, { code: Code.FailedPrecondition, reason }))
    vi.mocked(workerGit.getGitInfo).mockResolvedValue(primary('doomed'))
    const { onClose } = renderDialog()
    await selectSwitchTarget('main')
    await clickDelete()
    await waitFor(() => expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(2))
    expect(deleteButton()).toBeDisabled()

    refreshed.resolve(makeInspectResp({
      ...pushable,
      reviewedTip: 'b'.repeat(40),
      commitLoss: loss,
    }))
    const forceBtn = await screen.findByRole('button', { name: 'Force Delete Branch' })
    expect(screen.getByText(loss.reason)).toBeInTheDocument()
    await waitFor(() => expect(screen.getByText('The review is out of date, so nothing was deleted. Review the current state of the branch, then delete it again.')).toBeInTheDocument())
    expect(document.body).not.toHaveTextContent(message)
    expect(document.body).not.toHaveTextContent(/reopen/i)
    expect(forceBtn).toBeDisabled()
    expect(menuTrigger(branchMenu)).toHaveAttribute('data-value', 'main')

    fireEvent.click(screen.getByRole('checkbox'))
    await waitFor(() => expect(forceBtn).toBeEnabled())
    fireEvent.click(forceBtn)
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Force Delete?' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(vi.mocked(workerGit.deleteBranch).mock.calls[1]?.[1]).toMatchObject({
      branchToDelete: 'doomed',
      reviewedTip: 'b'.repeat(40),
      force: true,
    })
  })

  it('expires a refused review when the Worker cannot inspect the branch again', async () => {
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp(pushable))
      .mockRejectedValueOnce(new Error('worker offline'))
    vi.mocked(workerGit.deleteBranch).mockRejectedValueOnce(new ChannelError('rpc', 'The branch changed.', { code: Code.FailedPrecondition }))
    vi.mocked(workerGit.getGitInfo).mockResolvedValue(primary('doomed'))
    renderDialog()
    await selectSwitchTarget('main')
    await clickDelete()
    await waitFor(() => expect(screen.getByText('worker offline')).toBeInTheDocument())
    await expectExpiredReview()
  })

  it('expires a refused review when the checkout changes before the new inspection', async () => {
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp(pushable))
      .mockResolvedValueOnce(makeInspectResp({
        ...pushable,
        branchName: 'other',
        branchNames: ['main', 'other'],
      }))
    vi.mocked(workerGit.deleteBranch).mockRejectedValueOnce(new ChannelError('rpc', 'The branch changed.', { code: Code.FailedPrecondition }))
    vi.mocked(workerGit.getGitInfo).mockResolvedValue(primary('doomed'))
    renderDialog()
    await selectSwitchTarget('main')
    await clickDelete()
    await waitFor(() => expect(screen.getByText(/The checkout changed\. Close and reopen the dialog/)).toBeInTheDocument())
    await expectExpiredReview()
    expect(workerGit.deleteBranch).toHaveBeenCalledOnce()
  })

  async function startDeletion(onBranchChanged = vi.fn()) {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp(pushable))
    const props = renderDialog({ onBranchChanged })
    await selectSwitchTarget('main')
    await clickDelete()
    expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1)
    return { onBranchChanged, onClose: props.onClose }
  }

  it('reports a completed checkout without a second probe after partial deletion', async () => {
    vi.mocked(workerGit.deleteBranch).mockResolvedValueOnce({
      $typeName: 'leapmux.v1.DeleteBranchResponse',
      checkedOutBranch: 'release',
      deletionError: 'checkout succeeded, but Git refused to delete doomed',
      deletedCommit: '',
    })
    const { onBranchChanged, onClose } = await startDeletion()
    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledWith('release'))
    expect(workerGit.getGitInfo).not.toHaveBeenCalled()
    expect(screen.getByText(/Git refused to delete doomed/)).toBeInTheDocument()
    expect(onClose).not.toHaveBeenCalled()
    expect(showInfoToast).not.toHaveBeenCalled()
    await expectExpiredReview()
  })

  it('shows a deleteBranch failure inline and permits retry after a confirmed refusal on the original branch', async () => {
    const deletion = deferred<DeleteBranchResponse>()
    vi.mocked(workerGit.deleteBranch).mockReturnValueOnce(deletion.promise)
    vi.mocked(workerGit.getGitInfo).mockResolvedValue(primary('doomed'))
    const { onBranchChanged, onClose } = await startDeletion()
    expect.soft(vi.mocked(workerGit.deleteBranch).mock.calls[0]?.[2]).toEqual({ timeoutMs: 90_000, retryUnavailable: false })
    expect(workerGit.getGitInfo).not.toHaveBeenCalled()
    deletion.reject(new ChannelError('rpc', 'branch in use'))
    await waitFor(() => expect(screen.getByText('branch in use')).toBeInTheDocument())
    expect(workerGit.getGitInfo).toHaveBeenCalledExactlyOnceWith('w1', { path: '/repo' })
    expect(onClose).not.toHaveBeenCalled()
    expect(onBranchChanged).not.toHaveBeenCalled()
    expect(showInfoToast).not.toHaveBeenCalled()
    await waitFor(() => expect(cancelButton()).toBeEnabled())
    expect(deleteButton()).toBeEnabled()
    expect(menuTrigger(branchMenu)).toBeEnabled()
    expect(pushButton()).toBeEnabled()
    await clickDelete()
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(workerGit.deleteBranch).toHaveBeenCalledTimes(2)
    expect(workerGit.getGitInfo).toHaveBeenCalledOnce()
    expect(onBranchChanged).toHaveBeenCalledExactlyOnceWith('main')
  })

  it('expires a failed deletion without a sidebar callback when the checkout changed', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp(pushable))
    vi.mocked(workerGit.deleteBranch).mockRejectedValueOnce(new ChannelError('rpc', 'branch in use'))
    vi.mocked(workerGit.getGitInfo).mockResolvedValueOnce(primary('feature/auth'))
    const { onClose } = renderDialog()
    await selectSwitchTarget('main')
    await clickDelete()
    await expectExpiredReview()
    expect(screen.getByText(/branch in use/)).toHaveTextContent(/close and reopen/i)
    expect(screen.getByTestId('working-tree-rows')).toHaveTextContent('doomed')
    expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1)
    expect(onClose).not.toHaveBeenCalled()
  })

  it('refreshes the sidebar without retargeting a failed deletion', async () => {
    const query = deferred<ReturnType<typeof primary>>()
    vi.mocked(workerGit.deleteBranch).mockRejectedValueOnce(new ChannelError('rpc', 'checkout succeeded but deletion failed'))
    vi.mocked(workerGit.getGitInfo).mockReturnValueOnce(query.promise)
    const { onBranchChanged, onClose } = await startDeletion()
    await settle()
    expect(workerGit.getGitInfo).toHaveBeenCalledExactlyOnceWith('w1', { path: '/repo' })
    expect(cancelButton()).toBeDisabled()
    expect(deleteButton()).toBeDisabled()
    fireEvent.click(deleteButton())
    expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1)
    query.resolve(primary('release'))
    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledExactlyOnceWith('release'))
    expect(screen.getByText(/checkout succeeded but deletion failed/)).toHaveTextContent(/close and reopen/i)
    expect(screen.getByTestId('working-tree-rows')).toHaveTextContent('doomed')
    await expectExpiredReview()
    expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(1)
    expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1)
    expect(showInfoToast).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('locks the switch picker from submission through review expiry', async () => {
    const deletion = deferred<DeleteBranchResponse>()
    const query = deferred<ReturnType<typeof primary>>()
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
      ...pushable,
      branchNames: ['doomed', 'main', 'other'],
    }))
    vi.mocked(workerGit.deleteBranch).mockReturnValueOnce(deletion.promise)
    vi.mocked(workerGit.getGitInfo).mockReturnValueOnce(query.promise)
    renderDialog()
    await selectSwitchTarget('main')
    openMenu(branchMenu)
    expect(menuTrigger(branchMenu)).toHaveAttribute('aria-expanded', 'true')
    const other = screen.getByTestId('loading-menu-option-other')

    await clickDelete()
    expect.soft(menuTrigger(branchMenu)).toBeDisabled()
    expect.soft(menuTrigger(branchMenu)).toHaveAttribute('aria-expanded', 'false')
    deletion.reject(new ChannelError('rpc', 'branch in use'))
    await waitFor(() => expect(workerGit.getGitInfo).toHaveBeenCalledOnce())
    expect.soft(menuTrigger(branchMenu)).toBeDisabled()
    fireEvent.click(other)
    expect.soft(menuTrigger(branchMenu)).toHaveAttribute('data-value', 'main')

    query.resolve(primary('release'))
    await expectExpiredReview()
    fireEvent.click(other)
    expect(menuTrigger(branchMenu)).toHaveAttribute('data-value', 'main')
    expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1)
  })

  it.each([
    { reason: 'failed query', result: null },
    {
      reason: 'no checkout',
      result: {
        ...primary('release'),
        checkoutDiscovery: GitCheckoutDiscovery.NO_WORKTREE,
      },
    },
    {
      reason: 'unknown checkout',
      result: {
        ...primary('release'),
        checkoutDiscovery: GitCheckoutDiscovery.INDETERMINATE,
      },
    },
    {
      reason: 'linked checkout',
      result: {
        ...primary('release'),
        isRepoRoot: false,
        isWorktree: true,
        isWorktreeRoot: true,
      },
    },
    {
      reason: 'detached HEAD',
      result: primary(''),
    },
    {
      reason: 'sidebar failure',
      result: primary('release'),
    },
  ])('keeps the deletion failure visible after $reason', async ({ reason, result }) => {
    vi.mocked(workerGit.deleteBranch).mockRejectedValueOnce(new ChannelError('rpc', 'branch in use'))
    if (result)
      vi.mocked(workerGit.getGitInfo).mockResolvedValueOnce(result)
    else
      vi.mocked(workerGit.getGitInfo).mockRejectedValueOnce(new Error('query failed'))
    const onBranchChanged = vi.fn(() => {
      throw new Error('stamp failed')
    })
    const { onClose } = await startDeletion(onBranchChanged)
    await waitFor(() => expect(screen.getByText(/branch in use/)).toBeInTheDocument())
    const message = screen.getByText(/branch in use/)
    if (reason === 'sidebar failure') {
      expect(onBranchChanged).toHaveBeenCalledExactlyOnceWith('release')
      expect(message).toHaveTextContent(/sidebar.*stamp failed/i)
    }
    else {
      expect(onBranchChanged).not.toHaveBeenCalled()
      expect(message).toHaveTextContent(/could not confirm.*checkout/i)
      if (!result)
        expect(message).toHaveTextContent('query failed')
    }
    expect(message).toHaveTextContent(/close and reopen/i)
    await expectExpiredReview()
    expect(onClose).not.toHaveBeenCalled()
    expect(showInfoToast).not.toHaveBeenCalled()
  })

  it.each([
    {
      error: new ChannelError('client', 'request timed out'),
      attached: 'doomed',
    },
    {
      error: new ChannelError('transport', 'disconnected'),
      attached: 'doomed',
    },
    {
      error: new ChannelError('transport', 'disconnected'),
      attached: 'release',
    },
    {
      error: new Error('missing reply'),
      attached: 'doomed',
    },
  ])('blocks retries after $error.message with $attached attached', async ({ error, attached }) => {
    vi.mocked(workerGit.deleteBranch).mockRejectedValueOnce(error)
    vi.mocked(workerGit.getGitInfo).mockResolvedValueOnce(primary(attached))
    const onUncertainDeletion = vi.fn()
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp(pushable))
    const { onBranchChanged, onClose } = renderDialog({
      onUncertainDeletion,
      onBranchChanged: vi.fn(),
    })
    await selectSwitchTarget('main')
    await clickDelete()
    await settle()
    const operationId = vi.mocked(workerGit.deleteBranch).mock.calls[0]?.[1].operationId
    expect(operationId).toBeTruthy()
    expect(onUncertainDeletion).toHaveBeenCalledExactlyOnceWith(operationId)
    expect.soft(document.body).toHaveTextContent(error.message)
    expect.soft(document.body).toHaveTextContent(/may still.*verif/i)
    expect(document.body).not.toHaveTextContent(/reopen/i)
    await expectExpiredReview()
    expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1)
    expect(workerGit.getGitInfo).toHaveBeenCalledTimes(1)
    if (attached === 'release')
      expect(onBranchChanged).toHaveBeenCalledExactlyOnceWith('release')
    else
      expect(onBranchChanged).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('non-worktree variant: holds the dialog open until deleteBranch resolves, then stamps and closes', async () => {
    // Branch deletion blocks: while DeleteBranch is in flight the dialog
    // stays open (onClose not called) and the stamp/toast hold; once it
    // resolves, onBranchChanged stamps the local name, the success toast
    // fires, and the dialog closes.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    let resolveDelete!: (r: DeleteBranchResponse) => void
    vi.mocked(workerGit.deleteBranch).mockReturnValue(
      new Promise<DeleteBranchResponse>((r) => { resolveDelete = r }),
    )
    const onBranchChanged = vi.fn()
    const props = renderDialog({ onBranchChanged })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'main')

    await clickDelete()

    expect(workerGit.getGitInfo).not.toHaveBeenCalled()
    // DeleteBranch is still pending: dialog stays open, nothing stamped.
    await waitFor(() => expect(workerGit.deleteBranch).toHaveBeenCalledTimes(1))
    expect(props.onClose).not.toHaveBeenCalled()
    expect(onBranchChanged).not.toHaveBeenCalled()
    expect(showInfoToast).not.toHaveBeenCalled()

    resolveDelete({
      $typeName: 'leapmux.v1.DeleteBranchResponse',
      checkedOutBranch: '',
      deletionError: '',
      deletedCommit: '',
    })
    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledWith('main'))
    await waitFor(() => expect(showInfoToast).toHaveBeenCalledWith('Branch deleted'))
    await waitFor(() => expect(props.onClose).toHaveBeenCalledTimes(1))
    expect(workerGit.getGitInfo).not.toHaveBeenCalled()
  })

  it('non-worktree variant: gives the commit that the deleted branch pointed at', async () => {
    const commit = 'c'.repeat(40)
    vi.mocked(workerGit.deleteBranch).mockResolvedValue({
      $typeName: 'leapmux.v1.DeleteBranchResponse',
      checkedOutBranch: 'main',
      deletionError: '',
      deletedCommit: commit,
    })
    const { onClose } = await startDeletion()
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith(
      `Branch deleted. The branch pointed at commit ${commit}.`,
      {
        label: 'Copy Commit ID',
        run: expect.any(Function),
      },
    )
  })

  it('non-worktree variant: a throwing onBranchChanged does not masquerade as a delete failure', async () => {
    // The delete succeeded on the worker; onBranchChanged only stamps the
    // sidebar label. A throw from it must NOT propagate into the dialog's
    // error sink and show "Delete failed" for a delete that worked. The
    // try/catch around the stamp is what guarantees that, and the stamp
    // failure surfaces as its own warn toast. (S11)
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    const onBranchChanged = vi.fn(() => {
      throw new Error('stamp boom')
    })

    const props = renderDialog({ onBranchChanged })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    pickMenuValue('branch-select-menu', 'main')

    await clickDelete()

    await waitFor(() => expect(showInfoToast).toHaveBeenCalledWith('Branch deleted'))
    await waitFor(() => expect(props.onClose).toHaveBeenCalledTimes(1))
    expect(onBranchChanged).toHaveBeenCalledWith('main')
    // The stamp failure is surfaced as a warn toast, not the inline
    // "Delete failed" fallback.
    expect(showWarnToast).toHaveBeenCalledWith('Branch deleted, but failed to update the sidebar label', expect.any(Error))
    expect(screen.queryByText('Delete failed')).toBeNull()
  })

  // After Push, inspect.refresh() replaces one truthy snapshot with another.
  // Solid keeps the same <Show> children. Reading the snapshot only once
  // would leave the old commit count in the body after the footer updates.
  it('body re-renders when refreshInspect replaces info() with a new truthy value', async () => {
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp({ canPush: true, unpushedCommitCount: 2 }))
      .mockResolvedValueOnce(makeInspectResp({ canPush: false, unpushedCommitCount: 0 }))
    vi.mocked(workerGit.pushBranch).mockResolvedValue(create(PushBranchResponseSchema))

    renderDialog({
      tabs: [
        makeTerminalTab('t1'),
      ],
    })
    // First inspect — push needed, two commits ahead.
    await waitFor(() => expect(screen.getByText(/2 commits not pushed/)).toBeInTheDocument())
    expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument()

    // Push fires the second inspect; after it resolves, BranchStatusInfo
    // must re-read the refreshed gitState.
    fireEvent.click(screen.getByRole('button', { name: 'Push' }))

    // The clean copy is the canonical "everything is fine" line that
    // BranchStatusInfo renders when neither uncommitted nor unpushed
    // remain — so its presence implies the refreshed gitState flowed
    // through.
    await waitFor(() => expect(screen.getByText(/No uncommitted changes or commits ahead of the upstream/)).toBeInTheDocument())
    expect(screen.queryByText(/2 commits not pushed/)).toBeNull()
    // The footer also reads the refreshed Git state through hasPushableWork.
    expect(screen.queryByRole('button', { name: /Commit and Push|^Push$/ })).toBeNull()
  })

  // Reading the first tab used to crash on an empty snapshot. Without a
  // working directory from a tab the dialog must omit Push.
  it('does not render the Push button when tabs is empty even if canPush is true', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        isWorktree: true,
        worktreePath: '/wt',
        canPush: true,
        unpushedCommitCount: 2,
      }),
    )
    renderDialog({ tabs: [] })
    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())
    expect(screen.queryByRole('button', { name: /Commit and Push|^Push$/ })).toBeNull()
  })

  // Regression: the dialog used to show stale pre-push BranchStatusInfo
  // during the post-push inspect.refresh() because the spinner gate
  // depended only on !info() && !error(). The refresh indicator must
  // appear when inspect.loading() is true even after the first inspect
  // landed.
  it('shows a refresh indicator while inspect.refresh() is in flight after a successful push', async () => {
    let resolveSecond!: (r: InspectBranchDeletionResponse) => void
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp({ canPush: true, unpushedCommitCount: 1 }))
      .mockReturnValueOnce(new Promise<InspectBranchDeletionResponse>((r) => { resolveSecond = r }))
    vi.mocked(workerGit.pushBranch).mockResolvedValue(create(PushBranchResponseSchema))

    renderDialog({
      tabs: [
        makeTerminalTab('t1'),
      ],
    })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Push' })).toBeInTheDocument())

    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => expect(screen.getByTestId('delete-branch-refresh-indicator')).toBeInTheDocument())
    // Body stays visible; the indicator is additive, not a replacement.
    expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument()
    // Unblock the refresh so the test doesn't leak the promise.
    resolveSecond(makeInspectResp({ canPush: false, unpushedCommitCount: 0 }))
  })

  // Regression: the dialog's error block lives outside the body's
  // <Show when={info()}> gate, so a refresh that fails AFTER the
  // initial inspect succeeded must surface the error alongside the
  // still-rendered body — not replace it. The earlier Switch+Match
  // structure made one of the two cases (info-set, error-set)
  // unreachable when both were truthy at the same time.
  it('renders error AND body together when a post-inspect refresh fails', async () => {
    // Initial inspect succeeds with canPush:true so the Push button renders.
    // The post-Push refresh fires inspectBranchDeletion again — fail it.
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp({ canPush: true, unpushedCommitCount: 1 }))
      .mockRejectedValueOnce(new Error('worker offline'))
    vi.mocked(workerGit.pushBranch).mockResolvedValue(create(PushBranchResponseSchema))

    renderDialog({
      tabs: [
        makeTerminalTab('t1'),
      ],
    })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    // Body rendered: the branch/directory rows and the switch-to picker.
    expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument()

    await selectSwitchTarget('main')
    // Push succeeds, then inspect.refresh() fails.
    fireEvent.click(screen.getByRole('button', { name: 'Push' }))
    await waitFor(() => expect(screen.getByText('worker offline')).toBeInTheDocument())
    // The body must still be visible — error never replaces it.
    expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument()
    expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument()
    await waitFor(() => expect(showInfoToast).toHaveBeenCalledWith('Branch pushed successfully'))
    expect(screen.queryByTestId('delete-branch-refresh-indicator')).toBeNull()
    await expectExpiredReview()
    expect(workerGit.deleteBranch).not.toHaveBeenCalled()
  })

  describe('commits that the deletion loses', () => {
    const forceButton = (kind: 'Branch' | 'Worktree') => screen.getByRole('button', { name: `Force Delete ${kind}` })

    it('requires the checkbox and sends the force for a branch in place', async () => {
      const loss = makeCommitLoss(2)
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
        canPush: true,
        unpushedCommitCount: 5,
        commitLoss: loss,
      }))
      const { onClose } = renderDialog()
      await waitFor(() => expect(menuTrigger(branchMenu)).toBeEnabled())
      pickMenuValue(branchMenu, 'main')

      expect(screen.getByText('Force delete is required to delete this branch:')).toBeInTheDocument()
      expect(screen.getByText(loss.reason)).toBeInTheDocument()
      expect(screen.queryByText(/not pushed/)).toBeNull()
      expect(screen.getByTestId('branch-delete-consequence').textContent)
        .toBe('Deleting removes the branch. This working directory switches to the branch you pick below.')
      // An in-place deletion closes no tab, so no button offers to close them.
      expect(screen.queryByRole('button', { name: 'Close Tabs, Keep Worktree' })).toBeNull()

      expect(forceButton('Branch')).toBeDisabled()
      fireEvent.click(screen.getByRole('checkbox', { name: 'Force delete branch and lose the commits that nothing else holds' }))
      fireEvent.click(forceButton('Branch'))
      fireEvent.click(screen.getByRole('button', { name: 'Confirm Force Delete?' }))
      await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
      expect(vi.mocked(workerGit.deleteBranch).mock.calls[0]?.[1]).toEqual({
        path: '/repo',
        branchToDelete: 'doomed',
        reviewedTip: 'a'.repeat(40),
        switchToBranch: 'refs/heads/main',
        operationId: expect.any(String),
        force: true,
      })
    })

    it('keeps the switch target required beside the checkbox', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
        commitLoss: makeCommitLoss(1),
      }))
      renderDialog()
      fireEvent.click(await screen.findByRole('checkbox'))
      expect(forceButton('Branch')).toBeDisabled()
      pickMenuValue(branchMenu, 'main')
      expect(forceButton('Branch')).toBeEnabled()
    })

    it('requires the checkbox when the Worker could not count the commits, and keeps the push count', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
        unpushedCommitCount: 5,
        commitLoss: makeCommitLoss(0),
      }))
      renderDialog()
      expect(await screen.findByText(/^The Worker could not check whether another branch/)).toBeInTheDocument()
      expect(screen.getByText(/5 commits/)).toHaveTextContent('5 commits not pushed.')
      expect(forceButton('Branch')).toBeDisabled()
    })

    it('asks for no force when the branch is the only one, because nothing can be deleted', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
        branchNames: ['doomed'],
        commitLoss: makeCommitLoss(1),
      }))
      renderDialog()
      await waitFor(() => expect(screen.getByText(/Cannot delete the only branch/)).toBeInTheDocument())
      expect(screen.queryByTestId('force-delete-warning')).toBeNull()
      expect(deleteButton()).toBeDisabled()
    })

    it('drops the checkbox after Push puts the commits on the remote', async () => {
      vi.mocked(workerGit.inspectBranchDeletion)
        .mockResolvedValueOnce(makeInspectResp({
          ...pushable,
          commitLoss: makeCommitLoss(1),
        }))
        .mockResolvedValueOnce(makeInspectResp({ canPush: true }))
      renderDialog()
      expect(await screen.findByRole('checkbox')).toBeInTheDocument()
      fireEvent.click(pushButton())
      await waitFor(() => expect(screen.queryByRole('checkbox')).toBeNull())
      await selectSwitchTarget('main')
      await clickDelete()
      await waitFor(() => expect(workerGit.deleteBranch).toHaveBeenCalledOnce())
      expect(vi.mocked(workerGit.deleteBranch).mock.calls[0]?.[1]).not.toHaveProperty('force')
    })

    it('requires the checkbox and sends the force for a worktree', async () => {
      const loss = makeCommitLoss(1)
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp({
        isWorktree: true,
        worktreePath: '/wt',
        unpushedCommitCount: 1,
        commitLoss: loss,
      }))
      const props = renderDialog({ isWorktree: true })
      expect(await screen.findByText(loss.reason)).toBeInTheDocument()
      expect(screen.getByTestId('branch-delete-consequence').textContent)
        .toBe('Deleting removes this worktree directory and its branch.')
      expect(screen.queryByText(/not pushed/)).toBeNull()
      await waitFor(() => expect(screen.getByRole('button', { name: 'Close Tabs, Keep Worktree' })).toBeEnabled())
      expect(forceButton('Worktree')).toBeDisabled()

      fireEvent.click(screen.getByRole('checkbox', { name: 'Force delete worktree and lose the commits that nothing else holds' }))
      fireEvent.click(forceButton('Worktree'))
      fireEvent.click(screen.getByRole('button', { name: 'Confirm Force Delete?' }))
      await waitFor(() => expect(props.closeReviewedWorktree).toHaveBeenCalledExactlyOnceWith({
        workerId: 'w1',
        path: '/wt',
        selectionId: 'reviewed-worktree',
        force: true,
      }))
    })
  })

  describe('force delete worktree', () => {
    it('renders force reasons, enables keep escape hatch, requires checkbox before enabling Force delete worktree, and forwards force=true', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
        makeInspectResp({
          isWorktree: true,
          worktreePath: '/wt',
          worktreeRemovalForceReasons: [
            'The worktree has uncommitted or untracked changes.',
            'Initialized submodule "vendor/lib" (its contents were not inspected)',
          ],
        }),
      )
      const props = renderDialog({ isWorktree: true })
      await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())

      expect(screen.getByText('The worktree has uncommitted or untracked changes.')).toBeInTheDocument()
      expect(screen.getByText('Initialized submodule "vendor/lib" (its contents were not inspected)')).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Close Tabs, Keep Worktree' })).toBeEnabled()

      const forceBtn = screen.getByRole('button', { name: 'Force Delete Worktree' }) as HTMLButtonElement
      expect(forceBtn).toBeDisabled()

      const checkbox = screen.getByRole('checkbox') as HTMLInputElement
      expect(checkbox.checked).toBe(false)
      fireEvent.click(checkbox)
      await waitFor(() => expect(forceBtn).toBeEnabled())

      fireEvent.click(forceBtn)
      await waitFor(() => expect(screen.getByRole('button', { name: 'Confirm Force Delete?' })).toBeInTheDocument())
      fireEvent.click(screen.getByRole('button', { name: 'Confirm Force Delete?' }))

      await waitFor(() => expect(props.closeReviewedWorktree).toHaveBeenCalledExactlyOnceWith({
        workerId: 'w1',
        path: '/wt',
        selectionId: 'reviewed-worktree',
        force: true,
      }))
      await waitFor(() => expect(props.onClose).toHaveBeenCalledTimes(1))
    })

    it('resets the force confirmation checkbox when Push refreshes inspect state', async () => {
      const initial = makeInspectResp({
        isWorktree: true,
        worktreePath: '/wt',
        canPush: true,
        unpushedCommitCount: 1,
        worktreeRemovalForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
      })
      const refreshed = makeInspectResp({
        isWorktree: true,
        worktreePath: '/wt',
        canPush: false,
        unpushedCommitCount: 0,
        worktreeRemovalForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
      })
      vi.mocked(workerGit.inspectBranchDeletion)
        .mockResolvedValueOnce(initial)
        .mockResolvedValueOnce(refreshed)
      renderDialog({ isWorktree: true })
      await waitFor(() => expect(screen.getByRole('checkbox')).toBeInTheDocument())

      const checkbox = screen.getByRole('checkbox') as HTMLInputElement
      fireEvent.click(checkbox)
      expect(checkbox.checked).toBe(true)
      expect(screen.getByRole('button', { name: 'Force Delete Worktree' })).toBeEnabled()

      fireEvent.click(screen.getByRole('button', { name: 'Push' }))
      await waitFor(() => expect(workerGit.inspectBranchDeletion).toHaveBeenCalledTimes(2))
      await waitFor(() => expect((screen.getByRole('checkbox') as HTMLInputElement).checked).toBe(false))
      expect(screen.getByRole('button', { name: 'Force Delete Worktree' })).toBeDisabled()
    })

    it('renders no force checkbox when a hard block exists', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
        makeInspectResp({
          isWorktree: true,
          worktreePath: '/wt',
          worktreeRemovalBlockedReason: 'This worktree is locked. Unlock it with `git worktree unlock` first.',
          worktreeRemovalForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
        }),
      )
      renderDialog({ isWorktree: true })
      await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())

      expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeDisabled()
    })

    it('suppresses the clean summary when force reasons mark contents uninspected', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
        makeInspectResp({
          isWorktree: true,
          worktreePath: '/wt',
          hasUncommittedChanges: false,
          unpushedCommitCount: 0,
          upstreamExists: true,
          worktreeRemovalForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
        }),
      )
      renderDialog({ isWorktree: true })
      await waitFor(() => expect(screen.getByTestId('force-delete-warning')).toBeInTheDocument())

      expect(screen.queryByText('No uncommitted changes or commits ahead of the upstream.')).toBeNull()
    })

    it('renders errorHint and suppresses the clean summary on an uninspected non-worktree checkout', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
        makeInspectResp({
          isWorktree: false,
          hasUncommittedChanges: false,
          unpushedCommitCount: 0,
          upstreamExists: true,
          errorHint: 'The checkout defines local Git filters; working files were not inspected',
        }),
      )
      renderDialog({ isWorktree: false })
      const hint = await screen.findByTestId('branch-delete-error-hint')
      expect(hint).toHaveTextContent('The checkout defines local Git filters; working files were not inspected')
      expect(screen.queryByText('No uncommitted changes or commits ahead of the upstream.')).toBeNull()
    })

    it('blocks clean worktree deletion when pinned tabs exist', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValueOnce(
        makeInspectResp({
          isWorktree: true,
          worktreePath: '/wt',
        }),
      )
      const pinnedAgent = { ...makeAgentTab('a-pin'), pinned: true }
      renderDialog({
        isWorktree: true,
        tabs: [pinnedAgent, makeTerminalTab('t-1')],
      })
      const alert = await screen.findByTestId('branch-delete-pinned-alert')
      expect(alert).toHaveAttribute('data-variant', 'warning')
      expect(alert).toHaveTextContent('1 pinned tab cannot be closed. Unpin it first.')
      expect(within(alert).getByRole('listitem')).toHaveTextContent('a-pin')
      await waitFor(() => expect(screen.queryByText('Checking tab activity')).toBeNull())
      await screen.findByText('No uncommitted changes or commits ahead of the upstream.')
      expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeDisabled()
    })

    // The review of the worktree lists its tabs in the order of their random IDs.
    it('lists the pinned tabs in the order of the tab bar', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValueOnce(makeInspectResp({ isWorktree: true, worktreePath: '/wt' }))
      const pinned = (id: string, title: string, position: string) => ({ ...makeTerminalTab(id), title, position, pinned: true })
      const reviewed = [pinned('t-a', 'Third', 'p'), pinned('t-b', 'First', 'n'), pinned('t-c', 'Second', 'o')]
      renderDialog({ isWorktree: true, tabs: reviewed, affectedTabs: reviewed })

      const alert = await screen.findByTestId('branch-delete-pinned-alert')
      expect(within(alert).getAllByRole('listitem').map(item => item.textContent)).toEqual(['First', 'Second', 'Third'])
      await screen.findByText('No uncommitted changes or commits ahead of the upstream.')
    })

    it('gives the title of a pinned child in another checkout, and follows its present pin', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValueOnce(makeInspectResp({ isWorktree: true, worktreePath: '/wt' }))
      const parent = makeAgentTab('a-parent')
      const children = ['Release notes', 'Build log'].map((title, index) => ({ ...makeTerminalTab(`t-${index}`), title, pinned: true }))
      const [live, setLive] = createSignal<Tab[]>([parent, ...children])
      renderDialog({
        isWorktree: true,
        tabs: [parent],
        affectedTabs: [parent, ...children],
        liveTab: tab => live().find(candidate => candidate.id === tab.id),
      })
      const alert = await screen.findByTestId('branch-delete-pinned-alert')
      expect(alert).toHaveTextContent('2 pinned tabs cannot be closed. Unpin them first.')
      expect(alert.textContent).not.toContain('worktree')
      expect(within(alert).getAllByRole('listitem').map(item => item.textContent)).toEqual(['Release notes', 'Build log'])
      await screen.findByText('No uncommitted changes or commits ahead of the upstream.')
      await waitFor(() => expect(screen.queryByText('Checking tab activity')).toBeNull())
      expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeDisabled()

      setLive([parent, { ...children[0]!, pinned: false }])
      expect(screen.queryByTestId('branch-delete-pinned-alert')).toBeNull()
      expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeEnabled()
    })

    it('blocks worktree tab close and force deletion when pinned tabs exist', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValueOnce(
        makeInspectResp({
          isWorktree: true,
          worktreePath: '/wt',
          worktreeRemovalForceReasons: ['The worktree has uncommitted changes'],
        }),
      )
      const pinnedAgent = { ...makeAgentTab('a-pin'), pinned: true }
      renderDialog({
        isWorktree: true,
        tabs: [pinnedAgent, makeTerminalTab('t-1')],
      })
      await screen.findByTestId('branch-delete-pinned-alert')
      await waitFor(() => expect(screen.queryByText('Checking tab activity')).toBeNull())
      const checkbox = await screen.findByRole('checkbox') as HTMLInputElement
      fireEvent.click(checkbox)
      expect(checkbox.checked).toBe(true)
      expect(screen.getByRole('button', { name: 'Close Tabs, Keep Worktree' })).toBeDisabled()
      expect(screen.getByRole('button', { name: 'Force Delete Worktree' })).toBeDisabled()
    })

    it('keeps non-worktree branch deletion enabled even when tabs are pinned', async () => {
      vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValueOnce(
        makeInspectResp({ isWorktree: false }),
      )
      renderDialog({
        isWorktree: false,
        tabs: [{ ...makeAgentTab('a-pin'), pinned: true }],
      })
      await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
      expect(screen.queryByTestId('branch-delete-pinned-alert')).toBeNull()
      pickMenuValue('branch-select-menu', 'main')
      expect(deleteButton()).toBeEnabled()
    })
  })
})
