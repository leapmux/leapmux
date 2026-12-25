import type { TerminalCreationSubmission } from './useTabCreation'
import type { TerminalLaunchFieldsProps } from '~/components/shell/TerminalLaunchFields'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit, workerTerminal } from '~/api/workerRpc'
import * as footerStyles from '~/components/shell/LauncherComposerFooter.css'
import { TerminalLaunchFields } from '~/components/shell/TerminalLaunchFields'
import { setupPanel } from '~/components/shell/WorkerLaunchPanel.css'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { draftTabLabel, isDraftDirty } from '~/stores/draftTabs.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { testLaunch } from '~/test-support/launch'
import { pickMenuValue } from '~/test-support/menu'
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

function renderDialog(blockedReason?: () => string | undefined, launch = testLaunch('terminal', 'w-1', '/tmp')) {
  return render(withPreferences(() => (
    <TerminalLaunchFields
      launch={launch}
      {...(blockedReason !== undefined
        ? { blockedReason }
        : {})}
      onCreate={submitCreation}
      repoGitStore={createRepoGitStore()}
    />
  )))
}

async function findCreateButton(): Promise<HTMLButtonElement> {
  await screen.findByRole('button', { name: 'Open Terminal' })
  return screen.getByRole('button', { name: 'Open Terminal' }) as HTMLButtonElement
}

describe('TerminalLaunchFields tab-placement guard', () => {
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
    expect(screen.getByRole('button', { name: 'Open Terminal' })).toBeDisabled()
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

describe('TerminalLaunchFields title', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('keeps a deliberately empty title invalid across remount', async () => {
    const launch = testLaunch('terminal', 'w-1', '/tmp')
    const mounted = renderDialog(undefined, launch)
    await waitFor(async () => expect(await findCreateButton()).toBeEnabled())
    fireEvent.input(screen.getByTestId('title-input'), {
      target: { value: '' },
    })
    mounted.unmount()

    renderDialog(undefined, launch)
    expect(await screen.findByTestId('title-input')).toHaveValue('')
    expect(screen.getByText('Name must not be empty')).toBeInTheDocument()
    expect(await findCreateButton()).toBeDisabled()
    fireEvent.input(screen.getByTestId('title-input'), {
      target: { value: 'Corrected title' },
    })
    await waitFor(async () => expect(await findCreateButton()).toBeEnabled())
  })

  it('pre-fills a title from the shared pool', async () => {
    renderDialog()

    const input = await screen.findByTestId('title-input') as HTMLInputElement
    expect(input.value).toMatch(/^Terminal [A-Z][A-Za-z]+$/)
  })

  it('re-rolls the title from the refresh button', async () => {
    renderDialog()

    const input = await screen.findByTestId('title-input') as HTMLInputElement
    // Independent draws can repeat the same name.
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

describe('TerminalLaunchFields shell field', () => {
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
describe('TerminalLaunchFields git setup', () => {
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

    fireEvent.click(await screen.findByTestId('git-mode-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Create New Branch', hidden: true }))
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

  it('asks the Worker for a scratch folder, and sends no folder', async () => {
    const launch = testLaunch('terminal', 'w-1', '')
    launch.setScratch(true)
    renderDialog(undefined, launch)

    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openTerminalMock).toHaveBeenCalledOnce())
    const [, req] = openTerminalMock.mock.calls[0] ?? []
    expect(req).toMatchObject({ scratch: true, workingDir: '' })
    expect(req.gitSetup).toBeUndefined()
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

describe('TerminalLaunchFields zero-worker setup', () => {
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

    const launch = testLaunch('terminal')
    render(withPreferences(() => (
      <WorkerRegistryProvider registry={registry}>
        <TerminalLaunchFields
          launch={launch}
          blockedReason={() => 'Create a workspace first.'}
          onCreate={submitCreation}
          repoGitStore={createRepoGitStore()}
        />
      </WorkerRegistryProvider>
    )))

    const dialog = screen.getByTestId('worker-launch-panel')
    expect(dialog.classList.contains(setupPanel)).toBe(true)
    expect(screen.getByTestId('worker-setup-panel')).toBeInTheDocument()
    expect(screen.getByTestId('new-tab-blocked-reason')).toHaveTextContent('Create a workspace first.')
    expect(screen.queryByRole('button', { name: 'Open Terminal' })).not.toBeInTheDocument()

    setWorkers([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    expect(await screen.findByRole('button', { name: 'Open Terminal' })).toBeInTheDocument()
    expect(dialog.classList.contains(setupPanel)).toBe(false)
  })
})

describe('TerminalLaunchFields quick focus and Enter submit', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('focuses the initial command input when ready and submits on bare Enter', async () => {
    renderDialog()
    const createButton = await findCreateButton()
    const commandInput = screen.getByTestId('terminal-initial-command')
    await waitFor(() => expect(createButton).toBeEnabled())
    await waitFor(() => expect(commandInput).toHaveFocus())

    fireEvent.keyDown(commandInput, { key: 'Enter' })
    await waitFor(() => expect(openTerminalMock).toHaveBeenCalledOnce())
    expect(openTerminalMock.mock.calls[0]?.[1].initialCommand).toBeUndefined()
  })

  it('sends the trimmed initial command on Enter, updates the button and tab label, and allows Shift+Enter for new lines', async () => {
    const launch = testLaunch('terminal', 'w-1', '/tmp')
    renderDialog(undefined, launch)
    const commandInput = await screen.findByTestId('terminal-initial-command') as HTMLTextAreaElement
    await waitFor(() => expect(screen.getByTestId('launch-terminal')).toBeEnabled())

    // Whitespace-only input keeps the draft clean and button as Open terminal.
    fireEvent.input(commandInput, {
      target: { value: '   ' },
    })
    expect(isDraftDirty(launch.draft)).toBe(false)
    expect(screen.getByTestId('launch-terminal')).toHaveTextContent('Open Terminal')

    fireEvent.input(commandInput, {
      target: { value: '  git status  ' },
    })
    expect(isDraftDirty(launch.draft)).toBe(true)
    expect(draftTabLabel(launch.draft)).toBe('git status')
    expect(screen.getByTestId('launch-terminal')).toHaveTextContent('Run in Terminal')

    // Shift+Enter does not submit.
    fireEvent.keyDown(commandInput, { key: 'Enter', shiftKey: true })
    expect(openTerminalMock).not.toHaveBeenCalled()

    // Bare Enter submits with the trimmed initialCommand.
    fireEvent.keyDown(commandInput, { key: 'Enter' })
    await waitFor(() => expect(openTerminalMock).toHaveBeenCalledOnce())
    expect(openTerminalMock.mock.calls[0]?.[1]).toEqual(expect.objectContaining({
      workingDir: '/tmp',
      initialCommand: 'git status',
    }))
  })

  it('falls back to focusing the worker selector when no working directory is selected yet', async () => {
    const launch = testLaunch('terminal', 'w-1', '')
    render(withPreferences(() => (
      <TerminalLaunchFields
        launch={launch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
      />
    )))
    const workerTrigger = await screen.findByTestId('worker-select-menu-trigger')
    await waitFor(() => expect(workerTrigger).toHaveFocus())
  })

  it('passes { background: true } when Keep Draft is checked, keeps the regenerated title clean, and matches Agent footer sizing', async () => {
    const onCreate = vi.fn<(input: TerminalCreationSubmission, validate: () => string | undefined, opts?: { background?: boolean }) => Promise<boolean>>(async () => true)
    const launch = testLaunch('terminal', 'w-1', '/tmp')
    render(withPreferences(() => (
      <TerminalLaunchFields
        launch={launch}
        onCreate={onCreate}
        repoGitStore={createRepoGitStore()}
      />
    )))
    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).toBeEnabled())
    expect(createButton.className).toContain(footerStyles.primaryBtn)

    const keepDraftLabel = screen.getByTestId('launcher-keep-draft')
    expect(keepDraftLabel.className).toContain(footerStyles.keepDraftToggle)
    const keepDraftCheckbox = screen.getByRole('checkbox', { name: 'Keep Draft' })
    fireEvent.click(keepDraftCheckbox)
    expect(keepDraftCheckbox).toBeChecked()
    expect(onCreate).not.toHaveBeenCalled()

    const commandInput = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    fireEvent.input(commandInput, {
      target: { value: 'echo hi' },
    })
    expect(isDraftDirty(launch.draft)).toBe(true)

    fireEvent.click(screen.getByTestId('launch-terminal'))
    await waitFor(() => expect(onCreate).toHaveBeenCalledOnce())
    expect(onCreate.mock.calls[0]?.[0].request.initialCommand).toBe('echo hi')
    expect(onCreate.mock.calls[0]?.[2]).toEqual({ background: true })
    await waitFor(() => expect(launch.form.initialCommand).toBe(''))
    expect(isDraftDirty(launch.draft)).toBe(false)
    await waitFor(() => expect(commandInput).toHaveFocus())
  })

  it('syncs initialShell from the Worker defaultShell after reloading an overridden shell so reverting clears dirty', async () => {
    const launch = testLaunch('terminal', 'w-1', '/tmp')
    // Simulate a hydrated draft reloaded with an overridden shell ('zsh') and no persisted initialShell.
    launch.edit({ shell: 'zsh' }, true)
    expect(launch.form.initialShell).toBeUndefined()
    expect(isDraftDirty(launch.draft)).toBe(true)

    render(withPreferences(() => (
      <TerminalLaunchFields
        launch={launch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
      />
    )))

    // Worker's defaultShell ('bash') arrives; shell stays 'zsh' (dirty), and reverting back to 'bash' clears dirty.
    await waitFor(() => expect(launch.form.initialShell).toBe('bash'))
    expect(launch.form.shell).toBe('zsh')
    expect(isDraftDirty(launch.draft)).toBe(true)

    pickMenuValue('shell-select-menu', 'bash')
    await waitFor(() => expect(launch.form.shell).toBe('bash'))
    expect(isDraftDirty(launch.draft)).toBe(false)
  })

  it('clears stale shellState user selection when refreshed shells drop the chosen shell', async () => {
    const launch = testLaunch('terminal', 'w-1', '/tmp')
    const onCreate = vi.fn<TerminalLaunchFieldsProps['onCreate']>(async () => true)
    render(withPreferences(() => (
      <TerminalLaunchFields
        launch={launch}
        onCreate={onCreate}
        repoGitStore={createRepoGitStore()}
      />
    )))

    await waitFor(() => expect(launch.form.shell).toBe('bash'))
    pickMenuValue('shell-select-menu', 'zsh')
    await waitFor(() => expect(launch.form.shell).toBe('zsh'))

    // Worker refresh removes 'zsh' from available shells.
    vi.mocked(workerTerminal.listAvailableShells).mockResolvedValueOnce({
      shells: ['bash'],
      defaultShell: 'bash',
    } as never)
    fireEvent.click(screen.getByTestId('shell-selector-refresh'))
    await waitFor(() => expect(launch.form.shell).toBe('bash'))

    fireEvent.click(screen.getByTestId('launch-terminal'))
    await waitFor(() => expect(onCreate).toHaveBeenCalledOnce())
    expect(onCreate.mock.calls[0]![0].request.shell).toBe('bash')
  })

  it('does not submit on bare Enter when the command ends with a backslash or has an unclosed quote, and updates the hint', async () => {
    const onCreate = vi.fn<TerminalLaunchFieldsProps['onCreate']>(async () => true)
    const launch = testLaunch('terminal', 'w-1', '/tmp')
    render(withPreferences(() => (
      <TerminalLaunchFields
        launch={launch}
        onCreate={onCreate}
        repoGitStore={createRepoGitStore()}
      />
    )))

    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).toBeEnabled())
    const commandInput = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    const hint = screen.getByTestId('terminal-send-hint')

    expect(hint.textContent).toContain('to open')

    // Safari/WebKit IME confirmation fires keydown with keyCode 229 and isComposing false; must not submit.
    fireEvent.keyDown(commandInput, { key: 'Enter', keyCode: 229 })
    expect(onCreate).not.toHaveBeenCalled()

    // Trailing unescaped backslash: bare Enter inserts a newline instead of submitting.
    fireEvent.input(commandInput, {
      target: { value: 'echo foo \\' },
    })
    expect(hint.textContent).toContain('to run · ⏎ for a new line')
    const continuationEvent = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    commandInput.dispatchEvent(continuationEvent)
    expect(continuationEvent.defaultPrevented).toBe(false)
    expect(onCreate).not.toHaveBeenCalled()

    // Unclosed double quote: bare Enter also does not submit.
    fireEvent.input(commandInput, {
      target: { value: 'echo "hello' },
    })
    expect(hint.textContent).toContain('to run · ⏎ for a new line')
    const unclosedQuoteEvent = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    commandInput.dispatchEvent(unclosedQuoteEvent)
    expect(unclosedQuoteEvent.defaultPrevented).toBe(false)
    expect(onCreate).not.toHaveBeenCalled()

    // Closing the quote makes the full command complete: bare Enter submits even
    // when the caret sits in the middle of the quoted string.
    fireEvent.input(commandInput, {
      target: { value: 'echo "hello world"' },
    })
    commandInput.setSelectionRange(11, 11)
    expect(hint.textContent).toContain('⏎ to run')
    const completeEvent = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    commandInput.dispatchEvent(completeEvent)
    expect(completeEvent.defaultPrevented).toBe(true)
    await waitFor(() => expect(onCreate).toHaveBeenCalledOnce())
    expect(onCreate.mock.calls[0]![0].request.initialCommand).toBe('echo "hello world"')
  })

  it('uses PowerShell backtick continuation and PS> prompt when pwsh is selected', async () => {
    vi.mocked(workerTerminal.listAvailableShells).mockResolvedValueOnce({
      shells: ['pwsh', 'bash'],
      defaultShell: 'pwsh',
    } as never)
    const onCreate = vi.fn<TerminalLaunchFieldsProps['onCreate']>(async () => true)
    const launch = testLaunch('terminal', 'w-1', '/tmp')
    render(withPreferences(() => (
      <TerminalLaunchFields
        launch={launch}
        onCreate={onCreate}
        repoGitStore={createRepoGitStore()}
      />
    )))

    await waitFor(() => expect(launch.form.shell).toBe('pwsh'))
    expect(screen.getByTestId('terminal-command-prompt').textContent).toBe('PS>')

    const commandInput = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    fireEvent.input(commandInput, {
      target: { value: 'Get-ChildItem `' },
    })
    const backtickEvent = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    commandInput.dispatchEvent(backtickEvent)
    expect(backtickEvent.defaultPrevented).toBe(false)
    expect(onCreate).not.toHaveBeenCalled()

    // In PowerShell a trailing backslash is a literal path separator, not continuation.
    fireEvent.input(commandInput, {
      target: { value: 'cd C:\\' },
    })
    const pathEvent = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    commandInput.dispatchEvent(pathEvent)
    expect(pathEvent.defaultPrevented).toBe(true)
    await waitFor(() => expect(onCreate).toHaveBeenCalledOnce())
    expect(onCreate.mock.calls[0]![0].request.initialCommand).toBe('cd C:\\')
  })

  it('places the expanded Options panel below the command input and omits Start shell in', async () => {
    const launch = testLaunch('terminal', 'w-1', '/tmp')
    render(withPreferences(() => (
      <TerminalLaunchFields
        launch={launch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
      />
    )))

    const optionsToggle = screen.getByTestId('launcher-options')
    expect(screen.getByTestId('launcher-options-summary')).toHaveTextContent('Title')
    fireEvent.click(optionsToggle)

    const commandInput = screen.getByTestId('terminal-initial-command')
    const launchButton = screen.getByTestId('launch-terminal')
    const optionsPanel = screen.getByTestId('launcher-options-panel')
    expect(optionsPanel).not.toHaveAttribute('hidden')
    expect(commandInput.compareDocumentPosition(optionsPanel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(launchButton.compareDocumentPosition(optionsPanel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.queryByLabelText('Start shell in')).toBeNull()
  })
})
