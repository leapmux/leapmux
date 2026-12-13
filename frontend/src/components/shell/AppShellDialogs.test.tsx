import type { ComponentProps } from 'solid-js'
import type { AppShellDialogStates } from './AppShellDialogs'
import type { TabBusyProbe } from './tabBusyProbe'
import type { AgentCreationSubmission, TerminalCreationSubmission } from './useTabCreation'
import type { ActiveCloseTree, useTabOperations } from './useTabOperations'
import type { NewBrowserTabChoice, NewBrowserTabDialogProps } from '~/components/browser/NewBrowserTabDialog'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { OpenAgentRequest } from '~/generated/proto/leapmux/v1/agent_pb'
import type { OpenTerminalRequest } from '~/generated/proto/leapmux/v1/terminal_pb'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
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
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createSectionStore } from '~/stores/section.store'
import { emitAddTab } from '~/stores/tabOps'
import { installTestBridge } from '~/test-support/crdtBridge'
import { makeInspectResp } from '~/test-support/gitBranchFixtures'
/// <reference types="vitest/globals" />
import { testKeyPinHex } from '~/test-support/keyPins'
import { pickMenuValue } from '~/test-support/menu'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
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

// These stubs submit captured configuration through the same callbacks as the forms.
vi.mock('~/components/shell/NewAgentDialog', () => ({
  NewAgentDialog: (props: {
    blockedReason?: () => string | undefined
    defaultWorkerId?: string
    defaultWorkingDir?: string
    onCreate: (input: AgentCreationSubmission) => Promise<boolean>
  }) => {
    const submit = (seedGitFromActiveTab: boolean) => props.onCreate({
      workerId: props.defaultWorkerId ?? 'w1',
      request: { workingDir: props.defaultWorkingDir ?? '/repo', agentProvider: 1 },
      seedGitFromActiveTab,
      onError: vi.fn(),
    })
    return (
      <>
        <div data-testid="new-agent-stub">{props.blockedReason?.() ?? ''}</div>
        <div data-testid="new-agent-target">{`${props.defaultWorkerId ?? ''}|${props.defaultWorkingDir ?? ''}`}</div>
        <button type="button" data-testid="new-agent-created" disabled={Boolean(props.blockedReason?.())} onClick={() => submit(true)}>create</button>
        <button type="button" data-testid="new-agent-created-worktree" disabled={Boolean(props.blockedReason?.())} onClick={() => submit(false)}>create in a worktree</button>
      </>
    )
  },
}))

vi.mock('~/components/shell/NewTerminalDialog', () => ({
  NewTerminalDialog: (props: {
    blockedReason?: () => string | undefined
    defaultWorkerId?: string
    defaultWorkingDir?: string
    onCreate: (input: TerminalCreationSubmission) => Promise<boolean>
    onClose: () => void
  }) => (
    <>
      <div data-testid="new-terminal-stub">{props.blockedReason?.() ?? ''}</div>
      <div data-testid="new-terminal-target">{`${props.defaultWorkerId ?? ''}|${props.defaultWorkingDir ?? ''}`}</div>
      <button
        type="button"
        data-testid="new-terminal-created"
        onClick={() => props.onCreate({
          workerId: props.defaultWorkerId ?? 'w1',
          request: { workingDir: props.defaultWorkingDir ?? '/repo' },
          onError: vi.fn(),
        })}
      >
        create
      </button>
    </>
  ),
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

// This stub states what the shell hands the New browser tab dialog, and
// answers through the same two callbacks as the real form. `mounts` counts
// each mount, so a case can see the keyed <Show> remount the dialog.
const newBrowserTabDialog = vi.hoisted(() => ({
  mounts: 0,
  choice: undefined as undefined | NewBrowserTabChoice,
}))
vi.mock('~/components/browser/NewBrowserTabDialog', () => ({
  NewBrowserTabDialog: (props: NewBrowserTabDialogProps) => {
    newBrowserTabDialog.mounts += 1
    return (
      <>
        <div data-testid="new-browser-initial">{props.initialWorkerId}</div>
        <div data-testid="new-browser-workers">{props.workers().map(w => w.id).join(',')}</div>
        <button type="button" data-testid="new-browser-open" onClick={() => props.onOpen(newBrowserTabDialog.choice!)}>open</button>
        <button type="button" data-testid="new-browser-close" onClick={() => props.onClose()}>close</button>
      </>
    )
  },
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
    newAgent: createDialogState(),
    newTerminal: createDialogState(),
    newWorkspace: createDialogState(),
    confirmDeleteWs: createDialogState(),
    confirmArchiveWs: createDialogState(),
    confirmEmptyArchive: createDialogState(),
    confirmLink: createDialogState(),
    sectionName: createDialogState(),
    confirmDeleteSection: createDialogState(),
    lastTabConfirm: createUpdatableDialogState(),
    busyTabConfirm: createDialogState(),
    newBrowserTab: createDialogState(),
    keyPinConfirm: createDialogState(),
    changeBranch: createDialogState(),
    deleteBranch: createDialogState(),
    setGoal: createDialogState(),
    reparentTab: createDialogState(),
    newChildTab: createDialogState(),
    openChildFile: createDialogState(),
    forkAgent: createDialogState(),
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
    acceptsEarlyMetadata: () => false,
    capturePayloadOpenOrigin: vi.fn(),
    openAgent: vi.fn(async () => true),
    openTerminal: vi.fn(async () => true),
    retryFileOpen: vi.fn(async () => true),
    hasUnresolvedFileOpen: () => false,
    retryArtifactOpen: vi.fn(async () => true),
    hasUnresolvedArtifactOpen: () => false,
    registerPayload: vi.fn(async () => true),
    openWorkspace: vi.fn(async () => true),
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
  const openBrowserFromDialog = vi.fn()
  const tabOps = {
    closeWorktreeTabsKeeping,
    closeReviewedWorktree,
    openBrowserFromDialog,
  } satisfies Pick<ReturnType<typeof useTabOperations>, 'closeWorktreeTabsKeeping' | 'closeReviewedWorktree' | 'openBrowserFromDialog'>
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
    layoutStore: { placementTileId, firstLeafIdFor } as unknown as ComponentProps<typeof AppShellDialogs>['layoutStore'],
    repoGitStore,
    getCurrentTabContext: () => ({
      workerId: 'w1',
      workingDir: '/repo',
      homeDir: '/home/u',
      gitToplevel: '/repo',
    }),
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
    openBrowserFromDialog,
    placementTileId,
    firstLeafIdFor,
  }
}

async function chooseSwitchToAndConfirm(branch: string) {
  await waitFor(() => expect(screen.getByText(/Switch this working directory to:/)).toBeInTheDocument())
  pickMenuValue('branch-select-menu', branch)
  // ConfirmButton arms on the first click and fires on the second.
  fireEvent.click(screen.getByRole('button', { name: 'Delete branch' }))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Confirm?' })).toBeInTheDocument())
  fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
}

describe('AppShellDialogs branch dialogs', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(makeInspectResp())
    vi.mocked(workerGit.deleteBranch).mockResolvedValue({ $typeName: 'leapmux.v1.DeleteBranchResponse', checkedOutBranch: '', deletionError: '' })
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

    await waitFor(() => expect(screen.getByRole('heading', { name: 'Delete worktree' })).toBeInTheDocument())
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
    fireEvent.click(screen.getByRole('button', { name: 'Delete worktree' }))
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
  it.each([
    ['confirmDeleteWs', true],
    ['confirmDeleteWs', false],
    ['confirmArchiveWs', true],
    ['confirmArchiveWs', false],
  ] as const)('%s resolves its promise when the user answers %s', async (which, answer) => {
    const { dialogs } = renderDialogs()
    const resolve = vi.fn()
    dialogs[which].open({ workspaceId: 'ws-1', resolve })

    if (!answer) {
      fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
    }
    else if (which === 'confirmDeleteWs') {
      // The delete confirm is `danger`, so ConfirmDialog wraps it in a
      // ConfirmButton: it arms on the first click and fires on the second.
      fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
      fireEvent.click(await screen.findByRole('button', { name: 'Confirm?' }))
    }
    else {
      fireEvent.click(await screen.findByRole('button', { name: 'Archive' }))
    }

    expect(resolve).toHaveBeenCalledTimes(1)
    expect(resolve).toHaveBeenCalledWith(answer)
    expect(dialogs[which].value()).toBeNull()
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

  // The parent supplies destination-readiness reasons to the creation dialogs.
  // These cases verify each unavailable destination before dispatch.
  describe('new-tab guard reason', () => {
    it('tells the dialogs to block creation when there is no workspace at all', async () => {
      const { dialogs } = renderDialogs(() => null)
      dialogs.newAgent.open({})

      expect(await screen.findByTestId('new-agent-stub')).toHaveTextContent(/create a workspace first/i)
    })

    it('blocks while the active workspace has no projected tree yet', async () => {
      // placementTileId '' — the tree never arrived, so nothing can take a tab.
      const { dialogs } = renderDialogs(() => ({ id: 'ws1' }), { placementTileId: '' })
      dialogs.newTerminal.open({})

      expect(await screen.findByTestId('new-terminal-stub')).toHaveTextContent(/not ready yet/i)
    })

    it('blocks when the active workspace is archived', async () => {
      // An archived workspace keeps its tree, so only the mutatability case
      // fires — the same refusal every quick-action path applies.
      const { dialogs } = renderDialogs(() => ({ id: 'ws1' }), { placementTileId: 'tile-1', mutatable: false })
      dialogs.newAgent.open({})

      expect(await screen.findByTestId('new-agent-stub')).toHaveTextContent(/archived/i)
    })

    it('follows the current tab context for an empty target', async () => {
      const { dialogs } = renderDialogs(() => ({ id: 'ws1' }), { placementTileId: 'tile-1' })
      dialogs.newAgent.open({})
      dialogs.newTerminal.open({})

      // The tab bar and the shortcuts open with `{}`, and both dialogs must
      // then start where the focused tab is.
      expect(await screen.findByTestId('new-agent-target')).toHaveTextContent('w1|/repo')
      expect(await screen.findByTestId('new-terminal-target')).toHaveTextContent('w1|/repo')
    })

    it('prefills the branch\'s own checkout when the target identifies one', async () => {
      const { dialogs } = renderDialogs(() => ({ id: 'ws1' }), { placementTileId: 'tile-1' })
      dialogs.newAgent.open({ workerId: 'w2', workingDir: '/other/worktree' })
      dialogs.newTerminal.open({ workerId: 'w2', workingDir: '/other/worktree' })

      // The branch row is often on a different machine than the focused tab,
      // so neither field may fall back to the tab context here.
      expect(await screen.findByTestId('new-agent-target')).toHaveTextContent('w2|/other/worktree')
      expect(await screen.findByTestId('new-terminal-target')).toHaveTextContent('w2|/other/worktree')
    })

    it('re-points an already-open dialog at a second target', async () => {
      // The keyed <Show> is what makes this work: an unkeyed one would keep the
      // first payload's dialog mounted and the user would type into a form
      // pointed at the branch they no longer picked.
      const { dialogs } = renderDialogs(() => ({ id: 'ws1' }), { placementTileId: 'tile-1' })
      dialogs.newAgent.open({ workerId: 'w2', workingDir: '/first' })
      expect(await screen.findByTestId('new-agent-target')).toHaveTextContent('w2|/first')

      dialogs.newAgent.open({ workerId: 'w3', workingDir: '/second' })
      expect(await screen.findByTestId('new-agent-target')).toHaveTextContent('w3|/second')
    })

    it('passes no reason once the workspace can take a tab', async () => {
      const { dialogs } = renderDialogs(
        () => ({ id: 'ws1' }),
        { placementTileId: 'tile-1' },
      )
      dialogs.newAgent.open({})

      expect(await screen.findByTestId('new-agent-stub')).toHaveTextContent(/^$/)
    })
  })
})

/**
 * What the parent writes when a new agent or terminal appears.
 *
 * These tests check the published tab and its selection with the real stores.
 * A separate render helper keeps the branch dialog tests independent of them.
 */
describe('AppShellDialogs tab creation', () => {
  function renderForCreate() {
    const harness = installTestBridge({ workspaceId: 'ws1' })
    const stores = createTestTabStores('ws1')
    const publisher = createCanonicalTabPublisher(harness)
    const repoGitStore = createRepoGitStore()
    const dialogs = makeDialogs()
    const [activeWorkspace, setActiveWorkspace] = createSignal({ id: 'ws1' })
    const props = {
      dialogs,
      activeWorkspace,
      isWorkspaceMutatable: () => true,
      layoutStore: stores.layoutStore,
      view: stores.view,
      metadata: stores.metadata,
      selection: stores.selection,
      repoGitStore,
      // Called unguarded from the created-agent handler, on the next frame.
      focusEditor: vi.fn(),
      getCurrentTabContext: () => ({
        workerId: 'w1',
        workingDir: '/repo',
        homeDir: '/home/u',
        gitToplevel: '/repo',
      }),
    }
    mockOpenAgent.mockImplementation(async (workerId: string, request: OpenAgentRequest) => ({
      agent: create(AgentInfoSchema, {
        id: request.creation!.tabId,
        workerId,
        title: 'Agent Mimi',
        workingDir: request.workingDir,
        agentProvider: request.agentProvider,
      }),
      publication: publisher.publishCreation(TabType.AGENT, workerId, request.creation),
    }))
    mockOpenTerminal.mockImplementation(async (workerId: string, request: OpenTerminalRequest) => {
      if (request.target.case !== 'creation')
        throw new Error('Expected a new terminal tab.')
      const creation = request.target.value
      return {
        terminalId: creation.tabId,
        title: 'Shell',
        publication: publisher.publishCreation(TabType.TERMINAL, workerId, creation),
      }
    })
    render(() => {
      const creation = createTestTabCreation(stores, repoGitStore)
      return <AppShellDialogs {...(props as unknown as ComponentProps<typeof AppShellDialogs>)} creation={creation} />
    })
    return {
      dialogs,
      setActiveWorkspace,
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
    emitAddTab({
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

  // Both facts belong to `openedAgentTabFields`, whose doc comment states why:
  // it carries `hydrated: true`, and it writes no repo entry because the
  // OpenAgent response carries no git status.
  it('marks the placed agent hydrated and writes no repo entry', async () => {
    const { dialogs, repoGitStore, view, metadata } = renderForCreate()
    dialogs.newAgent.open({})

    fireEvent.click(await screen.findByTestId('new-agent-created'))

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
    stores.dialogs.newAgent.open({})

    fireEvent.click(await screen.findByTestId('new-agent-created'))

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
    stores.dialogs.newAgent.open({})

    fireEvent.click(await screen.findByTestId('new-agent-created-worktree'))

    await waitFor(() => expect(stores.view.getAgentTab(mockOpenAgent.mock.calls.at(-1)?.[1].creation.tabId)).toBeDefined())
    expect(stores.repoGitStore.get(repoKey('w1', '/repo'))).toBeUndefined()
  })

  it.each([
    { dialog: 'newAgent', button: 'new-agent-created', type: TabType.AGENT },
    { dialog: 'newTerminal', button: 'new-terminal-created', type: TabType.TERMINAL },
  ] as const)('completes $dialog when the workspace refreshes during submission', async ({ dialog, button, type }) => {
    const stores = renderForCreate()
    seedActiveTabOnOtherWorker(stores)
    const { dialogs, setActiveWorkspace, selection, view } = stores
    dialogs[dialog].open({})
    fireEvent.click(await screen.findByTestId(button))
    setActiveWorkspace({ id: 'ws1' })
    await waitFor(() => expect(dialogs[dialog].value()).toBeNull())
    const created = view.all().find(tab => tab.id !== 'active')
    expect(created?.type).toBe(type)
    expect(selection.activeTabForWorkspace('ws1')?.id).toBe(created?.id)
  })

  it('leaves a replacement dialog open when the original request completes', async () => {
    const { dialogs, view } = renderForCreate()
    dialogs.newTerminal.open({})
    fireEvent.click(await screen.findByTestId('new-terminal-created'))
    dialogs.newTerminal.open({ workerId: 'w2', workingDir: '/second' })
    await waitFor(() => expect(view.all().some(tab => tab.type === TabType.TERMINAL)).toBe(true))
    expect(screen.getByTestId('new-terminal-target')).toHaveTextContent('w2|/second')
  })

  it('closes the dialog once the agent is placed', async () => {
    const { dialogs } = renderForCreate()
    dialogs.newAgent.open({})

    fireEvent.click(await screen.findByTestId('new-agent-created'))

    await waitFor(() => expect(dialogs.newAgent.value()).toBeNull())
  })
})

/**
 * The two confirms whose COPY lives only here: one prompt for the whole
 * archive, and one that states where a deleted section's workspaces go.
 */
describe('AppShellDialogs section and bulk confirms', () => {
  function renderConfirms() {
    const dialogs = makeDialogs()
    const props = {
      dialogs,
      activeWorkspace: () => null,
      isActiveWorkspaceMutatable: () => true,
      loadSections: async () => {},
      sectionStore: createSectionStore(),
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
    fireEvent.click(await screen.findByRole('button', { name: 'Delete all' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Confirm?' }))
    expect(second).toHaveBeenCalledWith(true)
  })

  it('states where a deleted section\'s workspaces go, which is what the hub does', async () => {
    const dialogs = renderConfirms()
    dialogs.confirmDeleteSection.open({ sectionId: 'sec-1', sectionName: 'Reviews' })

    expect(await screen.findByText(/Delete "Reviews"\? Its workspaces move to In progress\./))
      .toBeInTheDocument()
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
      sectionStore: createSectionStore(),
      loadSections: async () => {},
    }
    render(() => <AppShellDialogs {...(props as unknown as ComponentProps<typeof AppShellDialogs>)} />)

    setCloseTree({
      kind: 'lost-worker-recovery',
      tabs: [tab],
      hints: ['The tab’s Worker is unavailable.'],
      confirm: confirmRecovery,
      cancel: cancelRecovery,
    })

    expect(await screen.findByRole('dialog', { name: 'Remove stale tab' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Remove tab from layout' }))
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
      push: vi.fn(async () => ''),
      cancel: vi.fn(),
    })

    expect(await screen.findByRole('dialog', { name: 'Close tabs' })).toBeInTheDocument()
  })

  it('routes newChildTab into newAgent or warns when the parent tab left the workspace', async () => {
    const dialogs = makeDialogs()
    const parent: Tab = {
      ...makeTab(),
      workspaceId: 'ws1',
    }
    let liveParent: Tab | undefined = parent
    const props = {
      creation: {
        acceptsEarlyMetadata: () => false,
        openAgent: vi.fn(async () => true),
        openTerminal: vi.fn(async () => true),
        retryFileOpen: vi.fn(async () => true),
        hasUnresolvedFileOpen: () => false,
        registerPayload: vi.fn(async () => true),
        openWorkspace: vi.fn(async () => true),
      },
      dialogs,
      activeWorkspace: () => ({ id: 'ws1' }),
      isWorkspaceMutatable: () => true,
      layoutStore: {
        firstLeafIdFor: () => 'tile-1',
      },
      getCurrentTabContext: () => ({
        workerId: 'w1',
        workingDir: '/repo',
        homeDir: '/home/u',
        gitToplevel: '/repo',
      }),
      tabView: {
        get: () => liveParent,
        forWorkspace: () => (liveParent
          ? [liveParent]
          : []),
      },
      sectionStore: createSectionStore(),
      loadSections: async () => {},
    }
    render(() => <AppShellDialogs {...(props as unknown as ComponentProps<typeof AppShellDialogs>)} />)

    dialogs.newChildTab!.open(parent)
    fireEvent.click(await screen.findByRole('button', { name: 'Continue' }))
    expect(dialogs.newChildTab!.value()).toBeNull()
    expect(dialogs.newAgent.value()).toEqual({
      parentTabId: parent.id,
      workspaceId: 'ws1',
      workerId: 'w1',
      workingDir: '/repo',
    })

    // Parent disappeared from the workspace before clicking Continue.
    liveParent = undefined
    dialogs.newChildTab!.open(parent)
    fireEvent.click(await screen.findByRole('button', { name: 'Continue' }))
    expect(showWarnToast).toHaveBeenCalledWith('The parent tab is no longer in this workspace. Choose an open tab.')
    expect(dialogs.newChildTab!.value()).toBe(parent)
  })
})

describe('AppShellDialogs new browser tab', () => {
  beforeEach(() => {
    newBrowserTabDialog.mounts = 0
    newBrowserTabDialog.choice = undefined
  })

  function registryOf(workers: Array<{ id: string, online: boolean }>): WorkerRegistry {
    return {
      workers: () => workers.map(w => create(WorkerSchema, w)),
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn().mockResolvedValue(undefined),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
  }

  const origin = {
    workspaceId: 'ws',
    isCurrent: () => true,
    registerPayload: vi.fn(),
  }

  it('renders nothing until the dialog opens', () => {
    renderDialogs()
    expect(screen.queryByTestId('new-browser-initial')).toBeNull()
    expect(newBrowserTabDialog.mounts).toBe(0)
  })

  // The dialog's answer goes back WITH the state that opened it: the target's
  // working directory applies on the target's Worker only, and only the shell
  // knows the target.
  it('opens the chosen tab with the state that opened the dialog', async () => {
    const { dialogs, openBrowserFromDialog } = renderDialogs()
    const state = { hostWorkerId: 'w2', workingDir: '/srv/repo', origin }
    dialogs.newBrowserTab.open(state)
    expect(await screen.findByTestId('new-browser-initial')).toHaveTextContent('w2')

    const choice = {
      hostWorkerId: 'w1',
      networkWorkerId: 'w2',
      url: 'http://localhost:5173/',
      profile: 'work',
    }
    newBrowserTabDialog.choice = choice
    fireEvent.click(screen.getByTestId('new-browser-open'))
    expect(openBrowserFromDialog).toHaveBeenCalledExactlyOnceWith(state, choice)
  })

  it('closes the dialog from its own close', async () => {
    const { dialogs, openBrowserFromDialog } = renderDialogs()
    dialogs.newBrowserTab.open({ hostWorkerId: 'w1', workingDir: '/repo', origin })
    fireEvent.click(await screen.findByTestId('new-browser-close'))
    expect(dialogs.newBrowserTab.value()).toBeNull()
    await waitFor(() => expect(screen.queryByTestId('new-browser-initial')).toBeNull())
    expect(openBrowserFromDialog).not.toHaveBeenCalled()
  })

  // Read once by the dialog, so another target must remount it instead of
  // moving the choice under the user.
  it('remounts the dialog for another target', async () => {
    const { dialogs } = renderDialogs()
    dialogs.newBrowserTab.open({ hostWorkerId: 'w1', workingDir: '/repo', origin })
    await screen.findByTestId('new-browser-initial')
    dialogs.newBrowserTab.open({ hostWorkerId: 'w2', workingDir: '/srv/repo', origin })
    await waitFor(() => expect(screen.getByTestId('new-browser-initial')).toHaveTextContent('w2'))
    expect(newBrowserTabDialog.mounts).toBe(2)
  })

  // An offline Worker can neither run the browser nor carry its network.
  it('offers the online Workers of the registry only', async () => {
    const { dialogs } = renderDialogs(() => null, {
      workerRegistry: registryOf([
        { id: 'w1', online: true },
        { id: 'w2', online: false },
        { id: 'w3', online: true },
      ]),
    })
    dialogs.newBrowserTab.open({ hostWorkerId: 'w1', workingDir: '/repo', origin })
    expect(await screen.findByTestId('new-browser-workers')).toHaveTextContent('w1,w3')
  })

  it('offers no Worker without a registry', async () => {
    const { dialogs } = renderDialogs()
    dialogs.newBrowserTab.open({ hostWorkerId: 'w1', workingDir: '/repo', origin })
    expect(await screen.findByTestId('new-browser-workers')).toBeEmptyDOMElement()
  })
})
