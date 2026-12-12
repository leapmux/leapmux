import type { TerminalCreationSubmission } from './useTabCreation'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit, workerTerminal } from '~/api/workerRpc'
import { tall as tallClass, wide as wideClass } from '~/components/common/Dialog.css'
import { NewTerminalDialog } from '~/components/shell/NewTerminalDialog'
import { setupDialog } from '~/components/shell/WorkerCreationDialogShell.css'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
/// <reference types="vitest/globals" />
import { withPreferences } from '~/test-support/preferencesProvider'

// The dialog's own guard wiring — the parent computes the reason, but THIS
// component is what stops the worker RPC: the notice renders, submit
// disables, and a form submit fires no openTerminal. The AppShellDialogs
// suite covers the reason's computation with stubbed dialogs; this file
// renders the real one, so its worker/shell/git fetches are mocked at the
// API boundary.
vi.mock('~/api/clients', () => ({
  workerClient: {
    // The dialog context filters the fleet to ONLINE workers before it
    // applies the preselection, so the one mock worker must be online.
    listWorkers: vi.fn(async () => ({
      workers: [
        create(WorkerSchema, { id: 'w-1', online: true }),
      ],
    })),
  },
}))

// Bare-success shapes are enough: the dialog only reads resp fields it
// needs, and the point of these mocks is to let the tree mount — a MISSING
// export throws inside the render chain and takes the shells effect down
// with it, which is exactly what these mocks exist to prevent.
vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    getGitWorkingTreeState: vi.fn(async () => ({ $typeName: 'leapmux.v1.GetGitWorkingTreeStateResponse', isDirty: false })),
    getGitInfo: vi.fn(async () => ({})),
    // GitOptions loads each list when the active mode needs it.
    listGitBranches: vi.fn(async () => ({
      branches: [
        { name: 'main', isRemote: false },
      ],
      currentBranch: 'main',
      attachedBranch: 'main',
    })),
    listGitWorktrees: vi.fn(async () => ({ worktrees: [] })),
  },
  workerSystem: {
    getWorkerSystemInfo: vi.fn(async () => ({})),
  },
  workerTerminal: {
    listAvailableShells: vi.fn(async () => ({
      shells: ['bash', 'zsh'],
      defaultShell: 'bash',
    })),
    openTerminal: vi.fn(async () => ({ terminalId: 'tid-1', title: 'Terminal 1' })),
  },
  workerFile: {
    statFile: vi.fn(async () => ({})),
    listDirectory: vi.fn(async () => ({
      listings: [
        {
          path: '',
          entries: [],
          truncated: false,
          totalEntries: 0,
        },
      ],
    })),
  },
}))

const openTerminalMock = workerTerminal.openTerminal as unknown as ReturnType<typeof vi.fn>

async function submitCreation(input: TerminalCreationSubmission): Promise<boolean> {
  await workerTerminal.openTerminal(input.workerId, input.request)
  return true
}

function renderDialog(blockedReason?: () => string | undefined) {
  return render(withPreferences(() => (
    <NewTerminalDialog
      defaultWorkerId="w-1"
      defaultWorkingDir="/tmp"
      {...(blockedReason !== undefined
        ? { blockedReason }
        : {})}
      onCreate={submitCreation}
      onClose={() => {}}
      repoGitStore={createRepoGitStore()}
    />
  )))
}

async function findCreateButton(): Promise<HTMLButtonElement> {
  await screen.findByRole('button', { name: 'Create' })
  return screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement
}

describe('NewTerminalDialog tab-placement guard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('shows the blocked reason, disables submit, and fires no openTerminal', async () => {
    renderDialog(() => 'Create a workspace first — a tab lives inside a workspace.')

    expect(await screen.findByTestId('new-tab-blocked-reason'))
      .toHaveTextContent(/create a workspace first/i)
    expect(await findCreateButton()).toBeDisabled()

    // The footer's button is `type=submit`, but programmatic submits (Enter
    // in an input) reach the same form handler — which re-checks the gate
    // and bails before the RPC (and before the loading state, which is why
    // the label stays "Create").
    const form = document.querySelector('form')
    expect(form, 'the shell wraps body + footer in a form').toBeTruthy()
    fireEvent.submit(form!)

    expect(openTerminalMock, 'the blocked guard holds before the worker RPC').not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Create' })).toBeDisabled()
  })

  it('keeps submit enabled once the placement precondition passes', async () => {
    // The companion that proves the BLOCKED reason is the disabler above:
    // with no reason and the same worker/dir/shell state, submit arms.
    renderDialog()

    await waitFor(async () => {
      expect(await findCreateButton()).not.toBeDisabled()
    })
    expect(screen.queryByTestId('new-tab-blocked-reason')).toBeNull()
  })
})

describe('NewTerminalDialog title', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('pre-fills a title from the shared pool', async () => {
    renderDialog()

    const input = await screen.findByTestId('title-input') as HTMLInputElement
    expect(input.value).toMatch(/^Terminal [A-Z][A-Za-z]+$/)
  })

  it('re-rolls the title from the refresh button', async () => {
    renderDialog()

    const input = await screen.findByTestId('title-input') as HTMLInputElement
    // The pool has hundreds of names, so a single re-roll can legitimately
    // repeat. Click until the value changes rather than asserting one click
    // differs, which would be flaky by construction.
    const first = input.value
    for (let i = 0; i < 50 && input.value === first; i++)
      fireEvent.click(screen.getByTestId('title-regenerate'))
    expect(input.value).not.toBe(first)
    expect(input.value).toMatch(/^Terminal [A-Z][A-Za-z]+$/)
  })

  it('sends the cleaned title to the worker', async () => {
    renderDialog()

    fireEvent.input(await screen.findByTestId('title-input'), {
      target: { value: '  Build   logs  ' },
    })
    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openTerminalMock).toHaveBeenCalledOnce())
    expect(openTerminalMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      title: 'Build logs',
    }))
  })

  // An empty title must not reach the worker: it would silently re-name the
  // tab from its own pool, so the user's cleared field would look ignored.
  it('disables submit and fires no RPC when the title is emptied', async () => {
    renderDialog()

    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.input(screen.getByTestId('title-input'), {
      target: { value: '   ' },
    })

    await waitFor(() => expect(createButton).toBeDisabled())
    expect(screen.getByText('Name must not be empty')).toBeInTheDocument()
    fireEvent.submit(document.querySelector('form')!)
    expect(openTerminalMock).not.toHaveBeenCalled()
  })
})

describe('NewTerminalDialog shell field', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('re-issues listAvailableShells from the refresh button', async () => {
    renderDialog()

    // Wait for the mount-time fetch to settle, so the click's fetch is the
    // second call rather than a race with the first.
    await waitFor(() => expect(workerTerminal.listAvailableShells).toHaveBeenCalledOnce())
    fireEvent.click(screen.getByTestId('shell-selector-refresh'))

    await waitFor(() => expect(workerTerminal.listAvailableShells).toHaveBeenCalledTimes(2))
  })

  // A failed load writes the dialog's error banner (the RPC's own message,
  // per formatErrorMessage), and nothing used to withdraw it: the refresh
  // button repopulated the menu and armed Create while the banner still
  // reported the failure -- the one state that button exists to leave.
  it('clears the load failure once a refresh succeeds', async () => {
    vi.mocked(workerTerminal.listAvailableShells).mockRejectedValueOnce(new Error('worker offline'))
    renderDialog()

    await waitFor(() => expect(screen.getByText('worker offline')).toBeInTheDocument())
    const createButton = await findCreateButton()
    expect(createButton).toBeDisabled()

    fireEvent.click(screen.getByTestId('shell-selector-refresh'))

    await waitFor(() => expect(screen.queryByText('worker offline')).not.toBeInTheDocument())
    await waitFor(() => expect(createButton).not.toBeDisabled())
  })
})

// The git mode reaches the worker as ONE git_setup. Outside a repository the
// mode is the current state, which is the absent setup: the worker uses the
// directory as it is.
describe('NewTerminalDialog git setup', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  afterEach(() => {
    vi.mocked(workerGit.getGitInfo).mockImplementation(async () => ({}) as never)
  })

  it('sends the create-branch setup with the typed name and the base branch', async () => {
    vi.mocked(workerGit.getGitInfo).mockImplementation(async () => ({
      isGitRepo: true,
      isRepoRoot: true,
      repoRoot: '/tmp',
      currentBranch: 'main',
      attachedBranch: 'main',
    }) as never)
    renderDialog()

    fireEvent.click(await screen.findByLabelText('Create new branch'))
    fireEvent.input(await screen.findByPlaceholderText('feature-branch'), {
      target: { value: 'feature-x' },
    })
    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openTerminalMock).toHaveBeenCalledOnce())
    expect(openTerminalMock.mock.calls[0]?.[1].gitSetup).toEqual({
      mode: {
        case: 'createBranch',
        value: { name: 'feature-x', baseBranch: 'refs/heads/main' },
      },
    })
  })

  it('sends no git setup for a directory outside a repository', async () => {
    renderDialog()

    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openTerminalMock).toHaveBeenCalledOnce())
    const [workerId, req] = openTerminalMock.mock.calls[0] ?? []
    expect(workerId).toBe('w-1')
    expect(req.workingDir).toBe('/tmp')
    expect(req.gitSetup).toBeUndefined()
  })
})

describe('NewTerminalDialog zero-worker setup', () => {
  it('shrinks to compact worker setup when zero workers are online and expands on worker arrival', async () => {
    const [workers, setWorkers] = createSignal<Worker[]>([])
    const registry: WorkerRegistry = {
      workers,
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn().mockResolvedValue(undefined),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }

    render(withPreferences(() => (
      <WorkerRegistryProvider registry={registry}>
        <NewTerminalDialog
          blockedReason={() => 'Create a workspace first.'}
          onCreate={submitCreation}
          onClose={() => {}}
          repoGitStore={createRepoGitStore()}
        />
      </WorkerRegistryProvider>
    )))

    const dialog = document.querySelector('dialog')!
    expect(dialog.classList.contains(setupDialog)).toBe(true)
    expect(dialog.classList.contains(tallClass)).toBe(false)
    expect(dialog.classList.contains(wideClass)).toBe(false)
    expect(screen.getByTestId('worker-setup-panel')).toBeInTheDocument()
    expect(screen.getByTestId('new-tab-blocked-reason')).toHaveTextContent('Create a workspace first.')
    expect(screen.queryByRole('button', { name: 'Create' })).not.toBeInTheDocument()

    setWorkers([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    expect(await screen.findByRole('button', { name: 'Create' })).toBeInTheDocument()
    expect(dialog.classList.contains(setupDialog)).toBe(false)
    expect(dialog.classList.contains(tallClass)).toBe(true)
    expect(dialog.classList.contains(wideClass)).toBe(true)
  })
})
