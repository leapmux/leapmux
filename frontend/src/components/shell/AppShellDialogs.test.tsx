import type { ComponentProps } from 'solid-js'
import type { AppShellDialogStates } from './AppShellDialogs'
import type { TabBusyProbe } from './tabBusyProbe'
import type { TerminalCreationSubmission } from './useTabCreation'
import type { ActiveCloseTree, useTabOperations } from './useTabOperations'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { OpenAgentRequest } from '~/generated/proto/leapmux/v1/agent_pb'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AgentInfoSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { createDialogState, createUpdatableDialogState } from '~/hooks/createDialogState'
import { GitMode } from '~/hooks/useGitModeState'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { makeInspectResp } from '~/test-support/gitBranchFixtures'
/// <reference types="vitest/globals" />
import { testKeyPinHex } from '~/test-support/keyPins'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { pickMenuValue } from '~/test-support/menu'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { workspaceMemory } from '~/test-support/workspaceMemory'
import { AppShellDialogs } from './AppShellDialogs'

// Replace the module wholesale, like the sibling DeleteBranchDialog suite.
// A spread of the real module would pull the whole channel and Noise stack
// plus five generated protobuf modules into this file's graph, for roughly
// 250 ms of extra transform and import work per run. Vitest raises a
// missing export on property ACCESS, not at link time, and no dialog in
// this suite reaches another workerRpc call.
const mockOpenAgent = vi.fn()
const mockOpenTerminal = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    openAgent: (...args: unknown[]) => mockOpenAgent(...args),
  },
  workerTerminal: {
    openTerminal: (...args: unknown[]) => mockOpenTerminal(...args),
  },
  workerGit: {
    inspectBranchDeletion: vi.fn(),
    inspectWorktreeRemoval: vi.fn(),
    deleteBranch: vi.fn(),
    pushBranch: vi.fn(),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
  showErrorToast: vi.fn(),
}))

// This stub replaces the ChangeBranch slot, so a test can fire its callbacks
// in the HOSTILE order (close, then notify). The stub does not drive that
// dialog's git-mode UI. The point under test is the parent closure, not the
// child dialog. The second button covers the workspace guard on
// onTerminalCreated, which the real dialog reaches only after a worktree
// create.
vi.mock('~/components/workspace/ChangeBranchDialog', () => ({
  ChangeBranchDialog: (props: {
    blockedReason?: () => string | undefined
    onBranchChanged?: (branch: string) => void
    createTerminal: (input: TerminalCreationSubmission) => Promise<boolean>
    onClose: () => void
  }) => (
    <>
      <div data-testid="change-branch-blocked">{props.blockedReason?.() ?? ''}</div>
      <button
        type="button"
        data-testid="change-branch-stub"
        onClick={() => {
          props.onClose()
          props.onBranchChanged?.('main')
        }}
      >
        stub
      </button>
      <button
        type="button"
        data-testid="change-branch-terminal-stub"
        onClick={() => props.createTerminal({
          workerId: 'w2',
          request: { workingDir: '/other', title: 'bash' },
          onError: vi.fn(),
        })}
      >
        terminal
      </button>
    </>
  ),
}))

function makeTab(): Tab {
  return {
    type: TabType.AGENT,
    id: 'a1',
    title: 'a1',
    tileId: 'tile-1',
    position: '0',
    workerId: 'w1',
    workingDir: '/repo',
    gitToplevel: '/repo',
  } as Tab
}

function makeDialogs(): AppShellDialogStates {
  return {
    confirmDeleteWs: createDialogState(),
    confirmDeleteAutomation: createDialogState(),
    confirmArchiveWs: createDialogState(),
    confirmArchiveCheckout: createDialogState(),
    confirmEmptyArchive: createDialogState(),
    confirmLink: createDialogState(),
    lastTabConfirm: createUpdatableDialogState(),
    busyTabConfirm: createDialogState(),
    keyPinConfirm: createDialogState(),
    changeBranch: createDialogState(),
    deleteBranch: createDialogState(),
    setGoal: createDialogState(),
    reparentTab: createDialogState(),
    openChildFile: createDialogState(),
    commandPalette: createDialogState(),
  }
}

function renderDialogs(
  activeWorkspace: () => { id: string } | null = () => null,
  opts: {
    placementTileId?: string
    mutatable?: boolean
    readyWorkspaceIds?: string[]
    /** The shell's live Worker registry; absent, as in an isolated test, by default. */
    workerRegistry?: WorkerRegistry
  } = {},
) {
  const dialogs = makeDialogs()
  const onBranchChanged = vi.fn()
  const creation = {
    capturePayloadOpenOrigin: vi.fn(),
    openAgent: vi.fn(async () => true),
    openTerminal: vi.fn(async () => true),
    retryFileOpen: vi.fn(async () => true),
    hasUnresolvedFileOpen: () => false,
    retryArtifactOpen: vi.fn(async () => true),
    hasUnresolvedArtifactOpen: () => false,
    retryArtifactGroupOpen: vi.fn(async () => true),
    hasUnresolvedArtifactGroupOpen: () => false,
    registerPayload: vi.fn(async () => true),
    retireDraft: vi.fn(),
    retireWorkspace: vi.fn(),
  }
  const closeReviewedWorktree = vi.fn().mockResolvedValue(true)
  const closeWorktreeTabsKeeping = vi.fn().mockResolvedValue(true)
  // `placementTileId` answers where a new tab would land — `''` means no
  // projected tree. `hasPlaceableTab` asks exactly this, so one knob drives
  // every guard-reason case.
  const placementTileId = vi.fn(() => opts.placementTileId ?? '')
  // The guard now asks PER WORKSPACE, because a branch dialog places into the
  // branch's own workspace and not into the active one. `readyWorkspaceIds`
  // lists the workspaces whose tree has arrived; with it unset every workspace
  // answers the way `placementTileId` does, which is what the cases that only
  // exercise the active workspace mean.
  const firstLeafIdFor = vi.fn((workspaceId: string) =>
    (opts.readyWorkspaceIds
      ? (opts.readyWorkspaceIds.includes(workspaceId)
          ? 'tile-1'
          : null)
      : (opts.placementTileId || null)))
  // The branch dialogs SELECT their own workspace before they place a tab, so
  // the fixture has to supply this one -- an omitted handler used to throw out
  // of the click handler, which vitest reported as an unhandled error rather
  // than as a failing test.
  // `satisfies` type-checks the fields this fixture DOES fill, so a rename
  // of `closeWorktreeTabsKeeping` or a change to the TabContext shape fails to
  // compile. The one widening cast stays at the render call, because each
  // test makes only the branch dialogs' <Show> conditions truthy, so every
  // other dialog's props stay unread. The alternative constructs eight
  // operational stores (agentOps / termOps / view / metadata / …) that the
  // closed dialogs never ask for.
  const tabOps = {
    closeWorktreeTabsKeeping,
    closeReviewedWorktree,
  } satisfies Pick<ReturnType<typeof useTabOperations>, 'closeWorktreeTabsKeeping' | 'closeReviewedWorktree'>
  const repoGitStore = createRepoGitStore()
  const props = {
    creation,
    dialogs,
    onBranchChanged,
    tabOps: tabOps as unknown as ReturnType<typeof useTabOperations>,
    // The delete-branch dialog scans its group for running work. Nothing is
    // running in these cases; DeleteBranchDialog's own suite covers the scan.
    busyProbe: {
      checkMany: async () => ({ busyTabs: [], errors: [] }),
    } satisfies Pick<TabBusyProbe, 'checkMany'>,
    activeWorkspace,
    isWorkspaceMutatable: () => opts.mutatable ?? true,
    layoutStore: {
      placementTileId,
      firstLeafIdFor,
      hasProjectedTreeFor: (id: string) => !!firstLeafIdFor(id),
    } as unknown as ComponentProps<typeof AppShellDialogs>['layoutStore'],
    repoGitStore,
    getCurrentTabContext: () => ({
      workerId: 'w1',
      workingDir: '/repo',
      homeDir: '/home/u',
      gitToplevel: '/repo',
    }),
    automationStart: () => ({ workerId: 'w1', workingDir: '/repo' }),
  } satisfies Partial<ComponentProps<typeof AppShellDialogs>>
  const dialogsTree = () => <AppShellDialogs {...(props as unknown as ComponentProps<typeof AppShellDialogs>)} />
  const registry = opts.workerRegistry
  render(() => registry
    ? <WorkerRegistryProvider registry={registry}>{dialogsTree()}</WorkerRegistryProvider>
    : dialogsTree())
  return {
    creation,
    dialogs,
    onBranchChanged,
    closeReviewedWorktree,
    placementTileId,
    firstLeafIdFor,
  }
}

async function chooseSwitchToAndConfirm(branch: string) {
  await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
  pickMenuValue('branch-select-menu', branch)
  // ConfirmButton arms on the first click and fires on the second.
  fireEvent.click(screen.getByRole('button', { name: 'Delete Branch' }))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Confirm?' })).toBeInTheDocument())
  fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
}

describe('AppShellDialogs archive of the checkout tabs', () => {
  it.each([
    ['Archive', true],
    ['Cancel', false],
  ])('answers %s once and closes', async (button, answer) => {
    const h = renderDialogs()
    const resolve = vi.fn()
    h.dialogs.confirmArchiveCheckout.open({ resolve })
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('This moves the tabs of this checkout to a new workspace and archives that workspace. The agents and terminals in these tabs stop.')
    fireEvent.click(within(dialog).getByRole('button', { name: button }))
    expect(resolve).toHaveBeenCalledExactlyOnceWith(answer)
    expect(h.dialogs.confirmArchiveCheckout.value()).toBeNull()
  })
})

describe('AppShellDialogs branch dialogs', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    vi.mocked(workerGit.deleteBranch).mockResolvedValue({
      $typeName: 'leapmux.v1.DeleteBranchResponse',
      checkedOutBranch: '',
      deletionError: '',
      deletedCommit: '',
    })
  })

  // Regression: a delete of the checked-out branch left the deleted branch's
  // label on the sidebar, next to a warn toast. Only a page reload repaired
  // it. The dialog closed BEFORE it notified the parent. The parent's
  // callback then read the <Show> children accessor that the close disposed.
  // Solid throws "Stale read from <Show>" there, so the stamp and the
  // git-status refresh never ran.
  //
  // Only a test that drives the dialog THROUGH AppShellDialogs reaches this
  // bug. The dialog's own suite supplies a plain vi.fn(), so it reports
  // success while the real composition stays broken.
  it('delete branch: notifies the parent with the repo identity and shows no warning', async () => {
    const { dialogs, onBranchChanged } = renderDialogs()
    dialogs.deleteBranch.open({
      workerId: 'w1',
      gitToplevel: '/repo',
      isWorktree: false,
      tabs: [
        makeTab(),
      ],
    })

    await chooseSwitchToAndConfirm('main')

    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledTimes(1))
    expect(onBranchChanged).toHaveBeenCalledWith(expect.objectContaining({ workerId: 'w1', gitToplevel: '/repo' }), 'main')
    expect(showWarnToast).not.toHaveBeenCalled()
    // The dialog still closes: the notify must not prevent the close.
    await waitFor(() => expect(dialogs.deleteBranch.value()).toBeNull())
  })

  // The payload's `isWorktree` has to REACH the dialog, and only a test that
  // drives it through this component covers that hop -- the dialog's own suite
  // passes the prop itself, so it stays green even when the parent drops it.
  //
  // Asserted with the inspect RPC still PENDING, because that is the only
  // window in which the seed is the sole source: once the response lands it
  // answers for itself, and a dropped payload field would go unnoticed.
  it('delete branch: seeds the dialog from the payload before the inspect lands', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockReturnValue(new Promise(() => {}))
    const { dialogs } = renderDialogs()
    dialogs.deleteBranch.open({
      workerId: 'w1',
      gitToplevel: '/repo-worktrees/doomed',
      isWorktree: true,
      tabs: [
        makeTab(),
      ],
    })

    await waitFor(() => expect(screen.getByRole('heading', { name: 'Delete Worktree' })).toBeInTheDocument())
  })

  it('delete branch: a reopen with a different repo uses the NEW identity', async () => {
    // A keyed <Show> re-runs its children function on every payload identity
    // change, so each open renders against its own payload. If it did not,
    // the second dialog would notify the parent with the first repo's
    // identity. It would also stamp the branch onto the wrong tabs. That is
    // a worse bug than the one that this commit fixes.
    const { dialogs, onBranchChanged } = renderDialogs()
    dialogs.deleteBranch.open({
      workerId: 'w1',
      gitToplevel: '/repo',
      isWorktree: false,
      tabs: [
        makeTab(),
      ],
    })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
    dialogs.deleteBranch.close()

    dialogs.deleteBranch.open({
      workerId: 'w9',
      gitToplevel: '/second-repo',
      isWorktree: false,
      tabs: [
        makeTab(),
      ],
    })
    await chooseSwitchToAndConfirm('main')

    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledTimes(1))
    expect(onBranchChanged).toHaveBeenCalledWith(expect.objectContaining({ workerId: 'w9', gitToplevel: '/second-repo' }), 'main')
  })

  it('delete branch: a replacing open() re-points the dialog at the new repo', async () => {
    // `createDialogState.open()` replaces a payload without a null step, and
    // its own suite covers this consumer. A keyed <Show> re-runs the children
    // function on that identity change, so the second repo's dialog reports
    // the second repo. A non-keyed <Show> would keep the first payload,
    // because its condition memo collapses every truthy value to one.
    const { dialogs, onBranchChanged } = renderDialogs()
    dialogs.deleteBranch.open({
      workerId: 'w1',
      gitToplevel: '/repo',
      isWorktree: false,
      tabs: [
        makeTab(),
      ],
    })
    await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())

    // No close in between.
    dialogs.deleteBranch.open({
      workerId: 'w9',
      gitToplevel: '/second-repo',
      isWorktree: false,
      tabs: [
        makeTab(),
      ],
    })
    await chooseSwitchToAndConfirm('main')

    await waitFor(() => expect(onBranchChanged).toHaveBeenCalledTimes(1))
    expect(onBranchChanged).toHaveBeenCalledWith(expect.objectContaining({ workerId: 'w9', gitToplevel: '/second-repo' }), 'main')
    expect(vi.mocked(workerGit.deleteBranch).mock.calls[0]?.[1]).toMatchObject({ path: '/second-repo' })
  })

  it('delete branch: the worktree path forwards the payload\'s tab snapshot', async () => {
    // The worktree path is the only consumer that reads `tabs` after an
    // await. Pin that it still receives exactly the tabs that the sidebar
    // opened the dialog with, by identity and not by value.
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: '/wt' }),
    )
    const { dialogs, closeReviewedWorktree, onBranchChanged } = renderDialogs()
    const tabs = [
      makeTab(),
    ]
    dialogs.deleteBranch.open({
      workerId: 'w1',
      gitToplevel: '/repo',
      isWorktree: true,
      tabs,
    })

    await waitFor(() => expect(screen.getByTestId('working-tree-rows')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Delete Worktree' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Confirm?' })).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))

    await waitFor(() => expect(closeReviewedWorktree).toHaveBeenCalledWith({
      workerId: 'w1',
      path: '/wt',
      selectionId: 'reviewed-worktree',
      force: false,
      reviewed: undefined,
      onRefresh: expect.any(Function),
    }))
    // The worktree path removes the tabs outright. There is no branch to
    // stamp, so the dialog must not tell the parent that a branch changed.
    await waitFor(() => expect(dialogs.deleteBranch.value()).toBeNull())
    expect(onBranchChanged).not.toHaveBeenCalled()
  })

  it('delete branch: the parent callback survives a notify that arrives after the close', async () => {
    // Independent of the dialog's call order. A keyed <Show> hands the
    // children function the payload itself, so no callback holds an accessor
    // that the close can dispose. Even a child that closes first and
    // notifies afterwards must therefore reach the parent. This is the half
    // of the fix that makes the class of bug impossible rather than merely
    // absent today.
    const { dialogs, onBranchChanged } = renderDialogs()
    dialogs.changeBranch.open({
      workerId: 'w2',
      gitToplevel: '/other',
      workspaceId: 'ws1',
      branchName: 'feature',
      isWorktree: false,
      initialMode: GitMode.SwitchBranch,
    })

    fireEvent.click(await screen.findByTestId('change-branch-stub'))

    expect(onBranchChanged).toHaveBeenCalledTimes(1)
    expect(onBranchChanged).toHaveBeenCalledWith(expect.objectContaining({ workerId: 'w2', gitToplevel: '/other' }), 'main')
    expect(dialogs.changeBranch.value()).toBeNull()
  })

  // Every payload slot renders under a keyed <Show>, so its callbacks hold
  // the payload itself rather than an accessor the close disposes. These pin
  // the two slots where a stale read would strand a promise forever: the
  // workspace confirms resolve a `new Promise` that AppShell awaits with no
  // timeout, and keyPinConfirm's resolve controls every later key-pin prompt
  // through KeyPinStore's confirm chain.
  it.each([true, false])('resolves the promise of confirmArchiveWs when the user answers %s', async (answer) => {
    const { dialogs } = renderDialogs()
    const resolve = vi.fn()
    dialogs.confirmArchiveWs.open({ workspaceId: 'ws-1', resolve })
    fireEvent.click(await screen.findByRole('button', { name: answer ? 'Archive' : 'Cancel' }))
    expect(resolve).toHaveBeenCalledExactlyOnceWith(answer)
    expect(dialogs.confirmArchiveWs.value()).toBeNull()
  })

  it.each([
    [true, { scratchFolders: [] }],
    [false, undefined],
  ])('resolves the promise of confirmDeleteWs when the user answers %s', async (answer, deletion) => {
    const { dialogs } = renderDialogs()
    const resolve = vi.fn()
    dialogs.confirmDeleteWs.open({
      workspaceId: 'ws-1',
      scratchFolders: () => [],
      checking: () => false,
      workerName: id => id,
      memory: workspaceMemory(),
      resolve,
    })
    if (answer) {
      // The delete confirm is `danger`, so ConfirmDialog wraps it in a
      // ConfirmButton: it arms on the first click and fires on the second.
      fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
      fireEvent.click(await screen.findByRole('button', { name: 'Confirm?' }))
    }
    else {
      fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
    }
    expect(resolve).toHaveBeenCalledExactlyOnceWith(deletion)
    expect(dialogs.confirmDeleteWs.value()).toBeNull()
  })

  it.each([
    [true, 'offline'],
    [false, undefined],
  ])('resolves the promise of confirmDeleteAutomation when the user answers %s', async (answer, result) => {
    // The dialog asks an offline machine nothing. Only the workspace goes, and the Hub does the rest.
    const workers = () => [create(WorkerSchema, { id: 'w1', online: false })]
    const { dialogs } = renderDialogs(undefined, { workerRegistry: { workers, sshGatewayWorkers: () => [], loaded: () => true, error: () => null, refetch: async () => {}, openRegisterWorker: () => {}, openConnectSsh: () => {} } })
    const resolve = vi.fn()
    dialogs.confirmDeleteAutomation!.open({
      automation: { automationId: 'a-1', name: 'Watch payments-api', workerId: 'w1', workspaceId: 'ws-1' },
      memory: workspaceMemory(),
      resolve,
    })
    expect(await screen.findByRole('heading', { name: 'Delete Watch payments-api' })).toBeVisible()
    if (answer) {
      fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
      fireEvent.click(await screen.findByRole('button', { name: 'Confirm?' }))
    }
    else {
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    }
    expect(resolve).toHaveBeenCalledExactlyOnceWith(result)
    expect(dialogs.confirmDeleteAutomation!.value()).toBeNull()
  })

  it('resolves the keyPinConfirm decision, so the confirm chain is not stranded', async () => {
    const { dialogs } = renderDialogs()
    const resolve = vi.fn(() => dialogs.keyPinConfirm.close())
    dialogs.keyPinConfirm.open({
      workerId: 'w1',
      expectedPublicKeyHex: testKeyPinHex('10'),
      actualPublicKeyHex: testKeyPinHex('11'),
      expectedSource: 'browser-pin',
      resolve,
    })

    fireEvent.click(await screen.findByRole('button', { name: /Reject/i }))

    expect(resolve).toHaveBeenCalledExactlyOnceWith('reject')
    expect(dialogs.keyPinConfirm.value()).toBeNull()
  })

  // The branch dialog captures its own workspace in the creation intent,
  // including when another workspace is active.
  it.each(['another-ws', 'ws1'])('captures its destination workspace while %s is active', async (activeId) => {
    const { dialogs, creation, placementTileId } = renderDialogs(() => ({ id: activeId }), { placementTileId: 'tile-1' })
    dialogs.changeBranch.open({
      workerId: 'w2',
      gitToplevel: '/other',
      workspaceId: 'ws1',
      branchName: 'feature',
      isWorktree: false,
      initialMode: GitMode.CreateWorktree,
    })
    fireEvent.click(await screen.findByTestId('change-branch-terminal-stub'))
    expect(creation.openTerminal).toHaveBeenCalledWith(expect.objectContaining({
      workspaceId: 'ws1',
      workerId: 'w2',
      request: expect.objectContaining({ workingDir: '/other' }),
    }))
    expect(placementTileId).not.toHaveBeenCalled()
  })

  // The parent supplies the readiness reason for the dialog's destination.
  // This case targets the active workspace before its tree has arrived.
  it('supplies a readiness reason for an active destination whose tree is missing', async () => {
    const { dialogs } = renderDialogs(() => ({ id: 'ws1' }), { placementTileId: '' })
    dialogs.changeBranch.open({
      workerId: 'w2',
      gitToplevel: '/other',
      workspaceId: 'ws1',
      branchName: 'feature',
      isWorktree: false,
      initialMode: GitMode.SwitchBranch,
    })

    expect(await screen.findByTestId('change-branch-blocked')).toHaveTextContent(/not ready yet/i)
  })

  // Readiness belongs to the branch row's workspace. A non-active destination
  // whose tree has not arrived must also receive a visible reason.
  it('supplies a readiness reason for a non-active destination whose tree is missing', async () => {
    const { dialogs } = renderDialogs(() => ({ id: 'another-ws' }), {
      readyWorkspaceIds: ['another-ws'],
    })
    dialogs.changeBranch.open({
      workerId: 'w2',
      gitToplevel: '/other',
      workspaceId: 'ws1',
      branchName: 'feature',
      isWorktree: false,
      initialMode: GitMode.SwitchBranch,
    })

    expect(await screen.findByTestId('change-branch-blocked')).toHaveTextContent(/not ready yet/i)
  })

  it('change branch: passes no reason once the dialog\'s own workspace is ready', async () => {
    const { dialogs } = renderDialogs(() => ({ id: 'another-ws' }), {
      readyWorkspaceIds: ['another-ws', 'ws1'],
    })
    dialogs.changeBranch.open({
      workerId: 'w2',
      gitToplevel: '/other',
      workspaceId: 'ws1',
      branchName: 'feature',
      isWorktree: false,
      initialMode: GitMode.SwitchBranch,
    })

    expect(await screen.findByTestId('change-branch-blocked')).toHaveTextContent(/^$/)
  })
})

describe('launcher publication', () => {
  function renderForCreate() {
    const harness = installTestLayoutBridge({ workspaceId: 'ws1' })
    const stores = createTestTabStores('ws1')
    const publisher = createCanonicalTabPublisher(harness)
    const repoGitStore = createRepoGitStore()
    mockOpenAgent.mockImplementation(async (workerId: string, request: OpenAgentRequest) => ({
      agent: create(AgentInfoSchema, {
        id: request.creation!.tabId,
        workerId,
        title: 'Agent Mimi',
        workingDir: request.launch!.workingDir,
        agentProvider: request.launch!.agentProvider,
      }),
      publication: publisher.publishCreation(TabType.AGENT, workerId, request.creation),
    }))
    const drafts = createDraftTabStore()
    const draft = drafts.openDraft({ workspaceId: 'ws1', tileId: harness.rootTileId })
    const creation = createTestTabCreation(stores, repoGitStore)
    const launch = (seedGitFromActiveTab = true) => creation.openAgent({
      workspaceId: 'ws1',
      workerId: 'w1',
      retryKey: 'launcher',
      draftOrigin: drafts.originFor(draft),
      request: { launch: { workingDir: '/repo', agentProvider: 1 } },
      seedGitFromActiveTab,
      onObserved: () => drafts.remove(draft.id),
      onError: vi.fn(),
    })
    return {
      drafts,
      launch,
      repoGitStore,
      ...stores,
      rootTileId: harness.rootTileId,
    }
  }

  /**
   * An ACTIVE tab on a DIFFERENT worker, in the same directory the new agent
   * opens in, with its repo already known.
   *
   * A different worker is what makes the seed observable: same-worker opens
   * share a repo key and copy nothing. The directories must match, because
   * `resolveOptimisticGitInfo` refuses to copy across a directory change.
   */
  function seedActiveTabOnOtherWorker(
    stores: ReturnType<typeof renderForCreate>,
  ) {
    addTestTab({
      type: TabType.AGENT,
      id: 'active',
      tileId: stores.rootTileId,
      position: 'p1',
      workerId: 'w-other',
    })
    stores.metadata.patch('active', { workingDir: '/repo', gitToplevel: '/repo' })
    stores.selection.setActive(stores.view.getAgentTab('active')!)
    stores.repoGitStore.upsert(repoKey('w-other', '/repo'), {
      workerId: 'w-other',
      toplevel: '/repo',
      branch: 'feature/sidebar',
      gitStatusSeen: true,
    })
  }

  // Local opens mark the placed tab hydrated directly and write no repo entry
  // because the OpenAgent response carries no git status.
  it('marks the placed agent hydrated and writes no repo entry', async () => {
    const { launch, repoGitStore, view, metadata } = renderForCreate()
    await launch()

    await waitFor(() => expect(view.getAgentTab(mockOpenAgent.mock.calls.at(-1)?.[1].creation.tabId)).toBeDefined())
    // `isHydrated` reads the metadata row, not the assembled tab.
    expect(
      metadata.get(mockOpenAgent.mock.calls.at(-1)?.[1].creation.tabId)?.hydrated,
      'the hydrator must not re-ask for this tab',
    ).toBe(true)
    expect(view.getAgentTab(mockOpenAgent.mock.calls.at(-1)?.[1].creation.tabId)?.gitToplevel, 'the response carries no repo identity').toBeUndefined()
    expect(Object.keys(repoGitStore.repos())).toEqual([])
  })

  /**
   * The OpenAgent response carries no git status, so without a seed the new tab
   * renders outside its repository group for the whole of the agent's startup.
   * The tab-bar path already seeds; this closes the gap for the dialog.
   */
  it('seeds the branch from the active tab when the agent opens in place', async () => {
    const stores = renderForCreate()
    seedActiveTabOnOtherWorker(stores)
    await stores.launch()

    await waitFor(() => expect(stores.view.getAgentTab(mockOpenAgent.mock.calls.at(-1)?.[1].creation.tabId)).toBeDefined())
    expect(
      stores.repoGitStore.get(repoKey('w1', '/repo'))?.branch,
      'the sidebar can group the new tab before the worker reports',
    ).toBe('feature/sidebar')
  })

  /**
   * Every git mode except the plain one redirects the agent -- into a new or
   * existing worktree, or onto a different branch. The active tab's branch is
   * then the wrong answer for the directory the agent lands in, so a seed there
   * would put a confidently wrong label on the tab rather than no label.
   */
  it('seeds nothing when the agent is redirected into a worktree', async () => {
    const stores = renderForCreate()
    seedActiveTabOnOtherWorker(stores)
    await stores.launch(false)

    await waitFor(() => expect(stores.view.getAgentTab(mockOpenAgent.mock.calls.at(-1)?.[1].creation.tabId)).toBeDefined())
    expect(stores.repoGitStore.get(repoKey('w1', '/repo'))).toBeUndefined()
  })

  it('retires the local draft once the agent is placed', async () => {
    const { drafts, launch } = renderForCreate()
    await launch()

    await waitFor(() => expect(drafts.all()).toHaveLength(0))
  })
})

describe('AppShellDialogs bulk confirms', () => {
  function renderConfirms() {
    const dialogs = makeDialogs()
    const props = {
      dialogs,
      activeWorkspace: () => null,
      isActiveWorkspaceMutatable: () => true,
    }
    render(() => <AppShellDialogs {...(props as unknown as ComponentProps<typeof AppShellDialogs>)} />)
    return dialogs
  }

  it('states the count in the empty-archive confirm, and says it is not atomic', async () => {
    const dialogs = renderConfirms()
    const resolve = vi.fn()
    dialogs.confirmEmptyArchive.open({ count: 3, resolve })

    expect(await screen.findByText(/Delete 3 archived workspaces\?/)).toBeInTheDocument()
    // Each workspace is its own RPC, so a failure part way through leaves the
    // rest in the archive. The prompt has to say so.
    expect(screen.getByText(/failure part way through/)).toBeInTheDocument()
  })

  it('says "workspace", singular, for one', async () => {
    const dialogs = renderConfirms()
    dialogs.confirmEmptyArchive.open({
      count: 1,
      resolve: vi.fn(),
    })

    expect(await screen.findByText(/Delete 1 archived workspace\?/)).toBeInTheDocument()
  })

  it('resolves the empty-archive promise both ways', async () => {
    const dialogs = renderConfirms()
    const resolve = vi.fn()
    dialogs.confirmEmptyArchive.open({ count: 2, resolve })

    fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
    expect(resolve).toHaveBeenCalledWith(false)
    expect(dialogs.confirmEmptyArchive.value()).toBeNull()

    const second = vi.fn()
    dialogs.confirmEmptyArchive.open({ count: 2, resolve: second })
    // ConfirmButton arms on the first click and fires on the second.
    fireEvent.click(await screen.findByRole('button', { name: 'Delete All' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Confirm?' }))
    expect(second).toHaveBeenCalledWith(true)
  })
})
describe('AppShellDialogs close tree and child dialogs', () => {
  it('renders RemoveStaleTabDialog for lost-worker-recovery and CloseTabTreeDialog for close', async () => {
    const dialogs = makeDialogs()
    const [closeTree, setCloseTree] = createSignal<ActiveCloseTree | null>(null)
    const tab = {
      ...makeTab(),
      workspaceId: 'ws1',
    }
    const confirmRecovery = vi.fn<() => Promise<string | undefined>>().mockResolvedValue(undefined)
    const cancelRecovery = vi.fn()
    const props = {
      dialogs,
      activeWorkspace: () => ({ id: 'ws1' }),
      isWorkspaceMutatable: () => true,
      tabOps: { closeTree } as unknown as ReturnType<typeof useTabOperations>,
    }
    render(() => <AppShellDialogs {...(props as unknown as ComponentProps<typeof AppShellDialogs>)} />)

    setCloseTree({
      kind: 'lost-worker-recovery',
      tabs: [tab],
      hints: ['The tab’s Worker is unavailable.'],
      confirm: confirmRecovery,
      cancel: cancelRecovery,
    })

    expect(await screen.findByRole('dialog', { name: 'Remove Stale Tab' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Remove Tab from Layout' }))
    await waitFor(() => expect(confirmRecovery).toHaveBeenCalledOnce())

    setCloseTree({
      kind: 'close',
      review: {
        tabs: [tab],
        busy: [],
        checkouts: [],
        hints: [],
      },
      confirm: vi.fn(async () => undefined),
      preparePush: vi.fn(),
      push: vi.fn(async () => ''),
      cancel: vi.fn(),
    })

    expect(await screen.findByRole('dialog', { name: 'Close Tabs' })).toBeInTheDocument()
  })

  it('forwards onSearchEverything to CommandPaletteDialog so mobile handoff uses the shell dispatcher', async () => {
    const dialogs = makeDialogs()
    const onSearchEverything = vi.fn()
    const props = {
      dialogs,
      activeWorkspace: () => ({ id: 'ws1' }),
      isWorkspaceMutatable: () => true,
      tabOps: {} as unknown as ReturnType<typeof useTabOperations>,
      onSearchEverything,
    }
    render(() => <AppShellDialogs {...(props as unknown as ComponentProps<typeof AppShellDialogs>)} />)

    dialogs.commandPalette?.open({
      content: {
        approvals: [],
        history: [],
        workspaces: [],
        tabs: [],
        memory: [],
        files: [],
        commands: [],
      },
      doubleTapShift: false,
    })

    const searchInput = await screen.findByTestId('command-palette-search')
    fireEvent.input(searchInput, { target: { value: 'retryDelay' } })
    fireEvent.click(await screen.findByTestId('command-palette-search-everything'))

    expect(onSearchEverything).toHaveBeenCalledExactlyOnceWith('retryDelay')
    expect(dialogs.commandPalette?.value()).toBeNull()
  })
})
