import type { AgentCreationSubmission } from './useTabCreation'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent, workerGit } from '~/api/workerRpc'
import { AgentLaunchFields } from '~/components/shell/AgentLaunchFields'
import { RESUME_SESSION_LABEL } from '~/components/shell/resumeSession'
import { setupPanel } from '~/components/shell/WorkerLaunchPanel.css'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AgentProvider, ListAvailableProvidersResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred, settle } from '~/test-support/async'
import { testLaunch } from '~/test-support/launch'
/// <reference types="vitest/globals" />
import { pickMenuValue } from '~/test-support/menu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { availableProvidersResponse } from '~/test-support/workerRpcMocks'
import '~/components/chat/providers'

// The agent dialog's own guard wiring, mirroring the terminal twin: the
// parent computes the reason (AppShellDialogs suite), but THIS component
// stops the worker RPC — the notice renders, submit disables, and a form
// submit fires no openAgent. The wiring is token-identical to
// TerminalLaunchFields's today; without this file it had no component-level
// pin, so dropping the `blockedReason` field or the notice passed every
// suite (the AppShellDialogs stub replaces the component entirely).
vi.mock('~/api/clients', () => ({
  workerClient: {
    // The picker only shows online workers.
    listWorkers: vi.fn(async () => ({
      workers: [
        create(WorkerSchema, { id: 'w-1', online: true }),
        create(WorkerSchema, { id: 'w-2', online: true }),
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
  workerAgent: {
    openAgent: vi.fn(async () => ({})),
    listAgentSessions: vi.fn(async () => ({ sessions: [] })),
    listAvailableProviders: vi.fn(async (workerId: string) => availableProvidersResponse([
      workerId === 'w-1'
        ? AgentProvider.CLAUDE_CODE
        : AgentProvider.CODEX,
    ])),
  },
}))

const openAgentMock = workerAgent.openAgent as unknown as ReturnType<typeof vi.fn>

async function submitCreation(input: AgentCreationSubmission): Promise<boolean> {
  await workerAgent.openAgent(input.workerId, input.request)
  return true
}

function renderDialog(blockedReason?: () => string | undefined, launch = testLaunch('agent', 'w-1', '/tmp')) {
  return render(withPreferences(() => (
    <AgentLaunchFields
      launch={launch}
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
  await screen.findByRole('button', { name: 'Open without sending' })
  return screen.getByRole('button', { name: 'Open without sending' }) as HTMLButtonElement
}

describe('AgentLaunchFields worker providers', () => {
  it('keeps the checkout identity when the user accepts the same folder again', async () => {
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ checkoutPinId: 'verified' }, false)
    renderDialog(undefined, launch)
    await waitFor(() => expect(screen.getByTestId('agent-provider-selector-trigger')).toHaveTextContent('Claude Code'))
    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(screen.getByRole('button', { name: 'Use folder' }))
    expect(launch.form.workingDir).toBe('/tmp')
    expect(launch.form.checkoutPinId).toBe('verified')
    fireEvent.click(screen.getByTestId('choose-primary'))
    const input = screen.getByPlaceholderText('Enter path...')
    fireEvent.input(input, {
      target: { value: '/other' },
    })
    fireEvent.keyDown(input, { key: 'Enter' })
    fireEvent.click(screen.getByRole('button', { name: 'Use folder' }))
    expect(launch.form.workingDir).toBe('/other')
    expect(launch.form.checkoutPinId).toBe('')
  })

  it('launches with the requested provider when it is second in the cold discovery result', async () => {
    const discovery = deferred<Awaited<ReturnType<typeof workerAgent.listAvailableProviders>>>()
    vi.mocked(workerAgent.listAvailableProviders).mockReturnValueOnce(discovery.promise)
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ provider: AgentProvider.CODEX }, false)
    renderDialog(undefined, launch)

    const open = await findCreateButton()
    expect(open).toBeDisabled()
    discovery.resolve(availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]))
    await waitFor(() => expect(open).toBeEnabled())
    fireEvent.click(open)
    await waitFor(() => expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      agentProvider: AgentProvider.CODEX,
    })))
  })

  it('requires an explicit replacement for an unavailable requested provider', async () => {
    vi.clearAllMocks()
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ provider: AgentProvider.CODEX }, false)
    renderDialog(undefined, launch)

    expect(await screen.findByRole('alert')).toHaveTextContent('Codex is unavailable on this Worker.')
    const open = await findCreateButton()
    expect(open).toBeDisabled()
    expect(openAgentMock).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('agent-provider-selector-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`))
    expect(open).toBeEnabled()
    fireEvent.click(open)
    await waitFor(() => expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      agentProvider: AgentProvider.CLAUDE_CODE,
    })))
  })

  it('loads and refreshes the providers for the selected worker', async () => {
    renderDialog()
    const providerPicker = () => screen.getByTestId('agent-provider-selector-trigger')
    await waitFor(() => expect(providerPicker()).toHaveTextContent('Claude Code'))
    expect(workerAgent.listAvailableProviders).toHaveBeenCalledWith('w-1', {}, expect.anything())

    pickMenuValue('worker-select-menu', 'w-2')
    await waitFor(() => expect(providerPicker()).toHaveTextContent('Codex'))
    expect(workerAgent.listAvailableProviders).toHaveBeenLastCalledWith('w-2', {}, expect.anything())

    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CURSOR]))
    fireEvent.click(screen.getByRole('button', { name: 'Refresh available providers' }))
    await waitFor(() => expect(providerPicker()).toHaveTextContent('Cursor'))
    expect(workerAgent.listAvailableProviders).toHaveBeenLastCalledWith('w-2', {}, expect.anything())
  })
})

describe('AgentLaunchFields tab-placement guard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('shows the blocked reason, disables submit, and fires no openAgent', async () => {
    renderDialog(() => 'Create a workspace first — a tab lives inside a workspace.')

    expect(await screen.findByTestId('new-tab-blocked-reason'))
      .toHaveTextContent(/create a workspace first/i)
    expect(await findCreateButton()).toBeDisabled()

    // The footer's button is `type=submit`, but programmatic submits (Enter
    // in an input) reach the same form handler — which re-checks the gate
    // and bails before the RPC.
    const form = document.querySelector('form')
    expect(form, 'the shell wraps body + footer in a form').toBeTruthy()
    fireEvent.submit(form!)

    expect(openAgentMock, 'the blocked guard holds before the worker RPC').not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Open without sending' })).toBeDisabled()
  })

  it('keeps submit enabled once the placement precondition passes', async () => {
    // The companion that proves the BLOCKED reason is the disabler above:
    // with no reason and the same worker/dir state, submit arms.
    renderDialog()

    await waitFor(async () => {
      expect(await findCreateButton()).not.toBeDisabled()
    })
    expect(screen.queryByTestId('new-tab-blocked-reason')).toBeNull()
  })
})

describe('AgentLaunchFields directory support', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  afterEach(() => {
    vi.mocked(workerAgent.listAvailableProviders).mockReset()
    vi.mocked(workerAgent.openAgent).mockReset()
  })

  it('preserves selected folders during discovery, failure, startup negotiation and refusal', async () => {
    const discovery = deferred<Awaited<ReturnType<typeof workerAgent.listAvailableProviders>>>()
    const retry = deferred<Awaited<ReturnType<typeof workerAgent.listAvailableProviders>>>()
    vi.mocked(workerAgent.listAvailableProviders).mockReturnValueOnce(discovery.promise).mockReturnValueOnce(retry.promise)
    const launch = testLaunch('agent', 'w-1', '/primary')
    launch.edit({
      additionalDirs: ['/additional'],
    }, false)
    renderDialog(undefined, launch)
    const submit = await findCreateButton()
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalledWith('w-1', {}, expect.anything()))
    expect(launch.form.additionalDirs).toEqual(['/additional'])
    expect(await screen.findByText('Checking additional folder support…')).toBeInTheDocument()
    expect(screen.queryByText('Change provider or use only the primary folder.')).not.toBeInTheDocument()
    expect(submit).toBeDisabled()

    discovery.reject(new Error('Discovery failed'))
    fireEvent.click(await screen.findByRole('button', { name: 'Retry checking folder support' }))
    retry.resolve(create(ListAvailableProvidersResponseSchema, {
      providers: [
        { provider: AgentProvider.CLAUDE_CODE, supportsAdditionalDirs: true, checksAdditionalDirsAtStart: true },
        { provider: AgentProvider.CODEX },
      ],
    }))
    expect(await screen.findByText('The provider checks additional folders at startup.')).toBeInTheDocument()
    expect(submit).toBeEnabled()
    fireEvent.click(screen.getByTestId('agent-provider-selector-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.CODEX}`))
    expect(await screen.findByText('Change provider or use only the primary folder.')).toBeInTheDocument()
    expect(screen.getByText('/primary')).toBeInTheDocument()
    expect(screen.getByText('/additional')).toBeInTheDocument()
    expect(submit).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Use primary only' }))
    expect(screen.queryByText('/additional')).not.toBeInTheDocument()
    expect(submit).toBeEnabled()
  })

  it('shows the startup options from the selected Worker when an older discovery arrives late', async () => {
    const discovery = deferred<Awaited<ReturnType<typeof workerAgent.listAvailableProviders>>>()
    vi.mocked(workerAgent.listAvailableProviders).mockReturnValueOnce(discovery.promise)
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([AgentProvider.MUSE_CODE]))
    const launch = testLaunch('agent', 'w-1')
    renderDialog(undefined, launch)
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalledWith('w-1', {}, expect.anything()))
    pickMenuValue('worker-select-menu', 'w-2')
    expect(await screen.findByRole('radio', { name: 'Use native trust' })).toHaveAttribute('aria-checked', 'true')
    discovery.resolve(availableProvidersResponse([AgentProvider.CODEX]))
    await settle()
    await waitFor(() => expect(screen.getByTestId('agent-provider-selector-trigger')).toHaveTextContent('Muse'))
    expect(screen.getByRole('radio', { name: 'Use native trust' })).toHaveAttribute('aria-checked', 'true')

    fireEvent.click(screen.getByRole('button', { name: /^Scratch$/ }))
    vi.mocked(workerAgent.openAgent).mockRejectedValueOnce(new Error('The provider refused workspace trust.'))
    fireEvent.click(await findCreateButton())
    expect(await screen.findByRole('alert')).toHaveTextContent('The provider refused workspace trust.')
    expect(vi.mocked(workerAgent.openAgent)).toHaveBeenLastCalledWith('w-2', expect.objectContaining({
      agentProvider: AgentProvider.MUSE_CODE,
      options: expect.objectContaining({ workspaceTrust: 'native' }),
      scratch: true,
    }))
  })
})

describe('AgentLaunchFields startup options', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  function mountMuseDialog() {
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([AgentProvider.MUSE_CODE]))
    const launch = testLaunch('agent', 'w-1', '/native/workspace')
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        onCreate={submitCreation}
        onClose={() => {}}
        repoGitStore={createRepoGitStore()}
      />
    )))
    return (provider: AgentProvider) => {
      vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([provider]))
      fireEvent.click(screen.getByRole('button', { name: 'Refresh available providers' }))
    }
  }

  it('sends the selected startup trust with the exact native provider', async () => {
    mountMuseDialog()
    await fireEvent.click(await screen.findByRole('radio', { name: 'Trust for this agent' }))
    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    await fireEvent.click(createButton)
    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      agentProvider: AgentProvider.MUSE_CODE,
      options: expect.objectContaining({ workspaceTrust: 'agent' }),
    }))
  })

  it('resets a startup choice after each provider change', async () => {
    const setProviders = mountMuseDialog()
    await fireEvent.click(await screen.findByRole('radio', { name: 'Trust for this agent' }))
    expect(screen.getByRole('radio', { name: 'Trust for this agent' })).toHaveAttribute('aria-checked', 'true')
    setProviders(AgentProvider.CODEX)
    await waitFor(() => expect(screen.queryByRole('radio', { name: 'Trust for this agent' })).toBeNull())
    setProviders(AgentProvider.MUSE_CODE)
    const choice = await screen.findByRole('radio', { name: 'Use native trust' })
    expect(choice).toHaveAttribute('aria-checked', 'true')
  })
})

describe('AgentLaunchFields title', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  // The pre-filled default has to keep the shape the worker's plan-mode
  // auto-rename accepts (`^Agent [A-Z][A-Za-z]+$`). A title the user leaves
  // alone is then still overwritable by a plan title, exactly as the
  // worker-picked name it replaced was.
  it('keeps a deliberately empty title invalid across remount', async () => {
    const launch = testLaunch('agent', 'w-1', '/tmp')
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
    expect(input.value).toMatch(/^Agent [A-Z][A-Za-z]+$/)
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
    expect(input.value).toMatch(/^Agent [A-Z][A-Za-z]+$/)
  })

  it('sends the cleaned title to the worker, and reports that the user chose it', async () => {
    renderDialog()

    fireEvent.input(await screen.findByTestId('title-input'), {
      target: { value: '  Auth  fix  ' },
    })
    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      title: 'Auth fix',
      // The user typed over the suggestion, so plan mode must not replace it.
      titleAutoGenerated: false,
    }))
  })

  // The other half, and the one only this side can answer: the pre-filled
  // `Agent <Name>` reaches the worker looking exactly like a typed title, so
  // the dialog has to say that nobody chose it.
  it('reports a title the user left alone as auto-generated', async () => {
    renderDialog()

    await screen.findByTestId('title-input')
    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    const agentCall = openAgentMock.mock.calls[0]
    expect(agentCall).toBeDefined()
    const [, req] = agentCall ?? []
    expect(req.titleAutoGenerated).toBe(true)
    expect(req.title).toMatch(/^Agent [A-Z][A-Za-z]+$/)
  })

  // Re-rolling is still the generator choosing, so the tab stays overwritable.
  it('reports a re-rolled title as auto-generated', async () => {
    renderDialog()

    await screen.findByTestId('title-input')
    fireEvent.click(screen.getByTestId('title-regenerate'))
    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock.mock.calls[0]?.[1].titleAutoGenerated).toBe(true)
  })

  it('disables submit and fires no RPC when the title is emptied', async () => {
    renderDialog()

    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.input(screen.getByTestId('title-input'), {
      target: { value: '' },
    })

    await waitFor(() => expect(createButton).toBeDisabled())
    expect(screen.getByText('Name must not be empty')).toBeInTheDocument()
    fireEvent.submit(document.querySelector('form')!)
    expect(openAgentMock).not.toHaveBeenCalled()
  })
})

// The git mode reaches the worker as ONE git_setup. Outside a repository the
// mode is the current state, which is the absent setup: the worker uses the
// directory as it is.
describe('AgentLaunchFields git setup', () => {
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

    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock.mock.calls[0]?.[1].gitSetup).toEqual({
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

    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    const [workerId, req] = openAgentMock.mock.calls[0] ?? []
    expect(workerId).toBe('w-1')
    expect(req.workingDir).toBe('/tmp')
    expect(req.gitSetup).toBeUndefined()
  })
})

describe('AgentLaunchFields resume session', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('keeps the options expanded when a picked handle is cleared for manual entry', async () => {
    renderDialog()
    const input = await screen.findByLabelText(RESUME_SESSION_LABEL)
    const options = input.closest('details')!
    options.open = true
    fireEvent.input(input, {
      target: { value: 'saved-id' },
    })
    expect(options.open).toBe(true)
    fireEvent.input(input, {
      target: { value: '' },
    })
    expect(options.open).toBe(true)
  })

  it('sends a trimmed session ID in sessionSource.resumeSessionId', async () => {
    renderDialog()

    const sessionInput = await screen.findByLabelText(RESUME_SESSION_LABEL)
    fireEvent.input(sessionInput, {
      target: { value: '  sess-resume-1  ' },
    })
    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).not.toBeDisabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock.mock.calls[0]?.[1]).toMatchObject({
      sessionSource: {
        case: 'resumeSessionId',
        value: 'sess-resume-1',
      },
    })
  })
})

describe('AgentLaunchFields zero-worker setup', () => {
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

    const launch = testLaunch('agent')
    render(withPreferences(() => (
      <WorkerRegistryProvider registry={registry}>
        <AgentLaunchFields
          launch={launch}
          blockedReason={() => 'Create a workspace first.'}
          onCreate={submitCreation}
          onClose={() => {}}
          repoGitStore={createRepoGitStore()}
        />
      </WorkerRegistryProvider>
    )))

    const dialog = screen.getByTestId('worker-launch-panel')
    expect(dialog.classList.contains(setupPanel)).toBe(true)
    expect(screen.getByTestId('worker-setup-panel')).toBeInTheDocument()
    expect(screen.getByTestId('new-tab-blocked-reason')).toHaveTextContent('Create a workspace first.')
    expect(screen.queryByRole('button', { name: 'Open without sending' })).not.toBeInTheDocument()

    setWorkers([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    expect(await screen.findByRole('button', { name: 'Open without sending' })).toBeInTheDocument()
    expect(dialog.classList.contains(setupPanel)).toBe(false)
  })
})
