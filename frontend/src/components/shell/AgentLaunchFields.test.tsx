import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentLaunchFieldsProps } from '~/components/shell/AgentLaunchFields'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent, workerGit, workerMemory } from '~/api/workerRpc'
import { AgentLaunchFields } from '~/components/shell/AgentLaunchFields'
import { RESUME_SESSION_LABEL } from '~/components/shell/resumeSession'
import { setupPanel } from '~/components/shell/WorkerLaunchPanel.css'
import { usePreferences } from '~/context/PreferencesContext'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AgentProvider, AvailableAgentProviderSchema, AvailableOptionGroupSchema, AvailableOptionSchema, ListAvailableProvidersResponseSchema, RefreshProviderOptionCatalogResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { GitMode } from '~/hooks/useGitModeState'
import { getRecentLauncherModels } from '~/lib/mruAgentProviders'
import { createDraftTabStore, isDraftDirty } from '~/stores/draftTabs.store'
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
  workerMemory: {
    getMemoryIncorporationPrompt: vi.fn(),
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
    refreshProviderOptionCatalog: vi.fn(async () => ({})),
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
      repoGitStore={createRepoGitStore()}
    />
  )))
}

async function findCreateButton(): Promise<HTMLButtonElement> {
  return await screen.findByTestId('launch-agent') as HTMLButtonElement
}

describe('AgentLaunchFields worker providers', () => {
  it('keeps the checkout identity when the user accepts the same folder again', async () => {
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ checkoutPinId: 'verified' }, false)
    renderDialog(undefined, launch)
    await waitFor(() => expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Claude Code'))
    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(screen.getByRole('button', { name: 'Use Folder' }))
    expect(launch.form.workingDir).toBe('/tmp')
    expect(launch.form.checkoutPinId).toBe('verified')
    fireEvent.click(screen.getByTestId('choose-primary'))
    const input = screen.getByPlaceholderText('Enter path…')
    fireEvent.input(input, {
      target: { value: '/other' },
    })
    fireEvent.keyDown(input, { key: 'Enter' })
    fireEvent.click(screen.getByRole('button', { name: 'Use Folder' }))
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
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`))
    expect(open).toBeEnabled()
    fireEvent.click(open)
    await waitFor(() => expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      agentProvider: AgentProvider.CLAUDE_CODE,
    })))
  })

  it('loads and refreshes the providers for the selected worker', async () => {
    renderDialog()
    const providerPicker = () => screen.getByTestId('launcher-model-picker-trigger')
    await waitFor(() => expect(providerPicker()).toHaveTextContent('Claude Code'))
    expect(workerAgent.listAvailableProviders).toHaveBeenCalledWith('w-1', {}, expect.anything())

    pickMenuValue('worker-select-menu', 'w-2')
    await waitFor(() => expect(providerPicker()).toHaveTextContent('Codex'))
    expect(workerAgent.listAvailableProviders).toHaveBeenLastCalledWith('w-2', {}, expect.anything())

    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([AgentProvider.GROK_BUILD]))
    fireEvent.click(providerPicker())
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Agents and Models' }))
    await waitFor(() => expect(providerPicker()).toHaveTextContent('Grok Build'))
    expect(workerAgent.listAvailableProviders).toHaveBeenLastCalledWith('w-2', {}, expect.anything())
  })
})

describe('AgentLaunchFields model menu refresh', () => {
  const live = (provider: AgentProvider, model: string) => create(AvailableAgentProviderSchema, {
    provider,
    supportsCatalogRefresh: true,
    optionGroups: [
      create(AvailableOptionGroupSchema, {
        id: 'model',
        label: 'Model',
        defaultValue: model,
        currentValue: model,
        mutable: true,
        options: [
          create(AvailableOptionSchema, { id: model, name: model }),
        ],
      }),
    ],
  })
  const refreshedProviders = () => vi.mocked(workerAgent.refreshProviderOptionCatalog).mock.calls.map(([, req]) => req.provider)

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async () => create(ListAvailableProvidersResponseSchema, {
      providers: [
        live(AgentProvider.CLAUDE_CODE, 'claude-old'),
        live(AgentProvider.CODEX, 'codex-old'),
        create(AvailableAgentProviderSchema, { provider: AgentProvider.PI, supportsCatalogRefresh: false }),
      ],
    }))
    vi.mocked(workerAgent.refreshProviderOptionCatalog).mockImplementation(async (_workerId, req) => create(
      RefreshProviderOptionCatalogResponseSchema,
      {
        provider: live(req.provider!, `${AgentProvider[req.provider!].toLowerCase()}-new`),
      },
    ))
  })

  afterEach(() => {
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async workerId => availableProvidersResponse([
      workerId === 'w-1'
        ? AgentProvider.CLAUDE_CODE
        : AgentProvider.CODEX,
    ]))
    vi.mocked(workerAgent.refreshProviderOptionCatalog).mockReset()
  })

  async function openMenuAndRefresh() {
    // The trigger is a different element until the catalogs arrive, so find it again on each try.
    await waitFor(() => expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('claude-old'))
    expect(workerAgent.refreshProviderOptionCatalog).not.toHaveBeenCalled()
    vi.mocked(workerAgent.listAvailableProviders).mockClear()
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Agents and Models' }))
  }

  it('refreshes the provider list and then the live catalog of every listed provider', async () => {
    renderDialog()
    await openMenuAndRefresh()

    await waitFor(() => expect(refreshedProviders()).toEqual([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]))
    expect(workerAgent.listAvailableProviders).toHaveBeenCalledOnce()
    expect(await screen.findByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-claude_code-new`)).toBeInTheDocument()
    fireEvent.click(screen.getByTestId(`launcher-provider-toggle-${AgentProvider.CODEX}`))
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-codex-new`)).toBeInTheDocument()
  })

  it('refreshes only the fixed provider in the fork dialog', async () => {
    const launch = testLaunch('agent', 'w-1', '/tmp', 'source-agent-1')
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        forkHeader={<div>Fork header</div>}
        defaultAgentProvider={AgentProvider.CLAUDE_CODE}
        onCreate={submitCreation}
        repoGitStore={createRepoGitStore()}
      />
    )))
    await openMenuAndRefresh()

    expect(await screen.findByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-claude_code-new`)).toBeInTheDocument()
    expect(workerAgent.listAvailableProviders).toHaveBeenCalledOnce()
    expect(refreshedProviders()).toEqual([AgentProvider.CLAUDE_CODE])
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
    expect(screen.getByTestId('launch-agent')).toBeDisabled()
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
    expect(screen.queryByText('Choose another agent, or use only the primary folder.')).not.toBeInTheDocument()
    expect(submit).toBeDisabled()

    discovery.reject(new Error('Discovery failed'))
    fireEvent.click(await screen.findByRole('button', { name: 'Retry Checking Folder Support' }))
    retry.resolve(create(ListAvailableProvidersResponseSchema, {
      providers: [
        { provider: AgentProvider.CLAUDE_CODE, supportsAdditionalDirs: true, checksAdditionalDirsAtStart: true },
        { provider: AgentProvider.CODEX },
      ],
    }))
    expect(await screen.findByText('The agent checks additional folders when it starts.')).toBeInTheDocument()
    expect(submit).toBeEnabled()
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.CODEX}`))
    expect(await screen.findByText('Choose another agent, or use only the primary folder.')).toBeInTheDocument()
    expect(screen.getByTestId('launcher-folder-popover')).toHaveTextContent('/primary')
    expect(screen.getByTestId('additional-directory')).toHaveTextContent('/additional')
    expect(submit).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Use Primary Only' }))
    expect(screen.queryByTestId('additional-directory')).not.toBeInTheDocument()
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
    fireEvent.click(screen.getByTestId('launcher-options'))
    expect(await screen.findByRole('radio', { name: 'Use native trust' })).toHaveAttribute('aria-checked', 'true')
    discovery.resolve(availableProvidersResponse([AgentProvider.CODEX]))
    await settle()
    await waitFor(() => expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Muse'))
    expect(screen.getByRole('radio', { name: 'Use native trust' })).toHaveAttribute('aria-checked', 'true')

    fireEvent.click(screen.getByRole('button', { name: 'Use Scratch Folder' }))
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
        repoGitStore={createRepoGitStore()}
      />
    )))
    return (provider: AgentProvider) => {
      vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([provider]))
      const trigger = screen.getByTestId('launcher-model-picker-trigger')
      if (trigger.getAttribute('aria-expanded') !== 'true')
        fireEvent.click(trigger)
      fireEvent.click(screen.getByRole('button', { name: 'Refresh Agents and Models' }))
    }
  }

  it('sends the selected startup trust with the exact native provider', async () => {
    mountMuseDialog()
    fireEvent.click(screen.getByTestId('launcher-options'))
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
    fireEvent.click(screen.getByTestId('launcher-options'))
    await fireEvent.click(await screen.findByRole('radio', { name: 'Trust for this agent' }))
    expect(screen.getByRole('radio', { name: 'Trust for this agent' })).toHaveAttribute('aria-checked', 'true')
    setProviders(AgentProvider.CODEX)
    await waitFor(() => expect(screen.queryByRole('radio', { name: 'Trust for this agent' })).toBeNull())
    setProviders(AgentProvider.MUSE_CODE)
    const choice = await screen.findByRole('radio', { name: 'Use native trust' })
    expect(choice).toHaveAttribute('aria-checked', 'true')
  })

  it('keeps pre-launch option overrides separate from provider startup options on submit', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({
      options: { model: 'claude-opus-4-6' },
    }, false)
    renderDialog(undefined, launch)

    const createButton = await findCreateButton()
    await waitFor(() => expect(createButton).toBeEnabled())
    fireEvent.click(createButton)

    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      agentProvider: AgentProvider.CLAUDE_CODE,
      options: expect.objectContaining({ model: 'claude-opus-4-6' }),
    }))
  })

  it('switches provider and model atomically without wiping model override or submitting on OptionAxisChip clicks', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(create(ListAvailableProvidersResponseSchema, {
      providers: [
        {
          provider: AgentProvider.MUSE_CODE,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              label: 'Model',
              defaultValue: 'muse-1',
              mutable: true,
              options: [
                { id: 'muse-1', name: 'Muse 1' },
              ],
            }),
          ],
        },
        {
          provider: AgentProvider.CLAUDE_CODE,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              label: 'Model',
              defaultValue: 'claude-sonnet-4-6',
              mutable: true,
              options: [
                { id: 'claude-sonnet-4-6', name: 'Sonnet 4.6' },
                {
                  id: 'claude-opus-4-6',
                  name: 'Opus 4.6',
                  subGroups: [
                    create(AvailableOptionGroupSchema, {
                      id: 'effort',
                      label: 'Effort',
                      defaultValue: 'medium',
                      mutable: true,
                      options: [
                        { id: 'medium', name: 'Medium' },
                        { id: 'high', name: 'High' },
                      ],
                    }),
                  ],
                },
              ],
            }),
          ],
        },
      ],
    }))
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({
      provider: AgentProvider.MUSE_CODE,
      startupOptions: { workspaceTrust: 'agent' },
      resume: 'old-session',
    }, false)
    renderDialog(undefined, launch)

    await waitFor(() => expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Muse'))
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`launcher-provider-toggle-${AgentProvider.CLAUDE_CODE}`))
    fireEvent.click(screen.getByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-claude-opus-4-6`))

    expect(launch.form.provider).toBe(AgentProvider.CLAUDE_CODE)
    expect(launch.form.options).toEqual({ model: 'claude-opus-4-6' })
    expect(launch.form.startupOptions).toEqual({})
    expect(launch.form.resume).toBe('')
    expect(getRecentLauncherModels()[0]).toEqual({ provider: AgentProvider.CLAUDE_CODE, modelId: 'claude-opus-4-6' })

    // Clicking the Effort OptionAxisChip must never trigger an accidental form submit.
    const effortTrigger = await screen.findByTestId('launcher-effort-trigger')
    fireEvent.click(effortTrigger)
    fireEvent.click(screen.getByRole('menuitemradio', { name: /High/ }))
    expect(openAgentMock).not.toHaveBeenCalled()
    expect(launch.form.options).toEqual({ model: 'claude-opus-4-6', effort: 'high' })

    const createButton = await findCreateButton()
    fireEvent.click(createButton)
    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      agentProvider: AgentProvider.CLAUDE_CODE,
      options: expect.objectContaining({ model: 'claude-opus-4-6', effort: 'high' }),
    }))
  })

  it('keeps the draft identical to the prompt that a send reads after Markdown serialization', async () => {
    const launch = testLaunch('agent', 'w-1', '/tmp')
    let write: ((markdown: string) => void) | undefined
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        writePromptRef={(fn) => { write = fn }}
        onCreate={submitCreation}
        repoGitStore={createRepoGitStore()}
      />
    )))
    await waitFor(() => expect(write).toBeDefined())
    write!('Recover this draft')
    expect(launch.form.prompt).toBe('Recover this draft')
    write!('First paragraph\n\nSecond paragraph')
    expect(launch.form.prompt).toBe('First paragraph\n\nSecond paragraph')
    write!('')
    expect(launch.form.prompt).toBe('')
  })

  it('writes the task of the shared memory into the prompt, and launches with it', async () => {
    const task = (id: string) => `Write facts of the shared memory of LeapMux into AGENTS.md of this repository.

1. Work on a branch.
2. For each entry that you wrote, report the passage that holds its fact:
   leapmux memory set-file <id> --path AGENTS.md --passage "<text>" --branch <branch> --task ${id}

Entries:

[8f2kabcd] The integration tests need Docker
Run \`task test-no-docker\` without it.`
    const answer = deferred<{ prompt: string, taskId: string }>()
    vi.mocked(workerMemory.getMemoryIncorporationPrompt).mockReturnValueOnce(answer.promise as never)
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ prompt: 'Be short.', memoryTask: { repository: 'acme/app', workerId: '', workingDir: '', taskId: '', text: '' } }, false)
    renderDialog(undefined, launch)
    expect(await screen.findByText('The task for AGENTS.md is not here yet.')).toBeVisible()
    await waitFor(() => expect(workerMemory.getMemoryIncorporationPrompt).toHaveBeenCalledWith('w-1', { workingDir: '/tmp' }, expect.anything()))
    expect(screen.getByTestId('launch-agent')).toBeDisabled()
    answer.resolve({ prompt: `${task('task-1')}\n`, taskId: 'task-1' })
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    // What the agent gets has the command as the Worker wrote it.
    expect(launch.form.prompt).toBe(`Be short.\n\n${task('task-1')}`)
    expect(launch.form.memoryTask).toMatchObject({ workerId: 'w-1', workingDir: '/tmp', taskId: 'task-1', text: task('task-1') })
    openAgentMock.mockClear()
    fireEvent.click(screen.getByTestId('launch-agent'))
    await waitFor(() => expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({ initialMessage: `Be short.\n\n${task('task-1')}` })))
  })

  it('says why the task of the shared memory did not arrive', async () => {
    vi.mocked(workerMemory.getMemoryIncorporationPrompt).mockRejectedValueOnce(new Error('The shared memory has no entry for this repository.'))
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ memoryTask: { repository: 'acme/app', workerId: '', workingDir: '', taskId: '', text: '' } }, false)
    renderDialog(undefined, launch)
    expect(await screen.findByTestId('launcher-memory-task-failure')).toHaveTextContent('The task for AGENTS.md did not arrive. The shared memory has no entry for this repository.')
    fireEvent.click(screen.getByRole('button', { name: 'Remove the Task' }))
    expect(screen.queryByTestId('launcher-memory-task-failure')).toBeNull()
    expect(launch.form.memoryTask).toBeUndefined()
  })

  it('preserves typed prompt text in the editor when a foreground launch fails', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
    openAgentMock.mockRejectedValueOnce(new Error('worker boom'))
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ prompt: 'Keep my prompt safe' }, false)
    renderDialog(undefined, launch)

    let editorEl: HTMLElement | null = null
    await waitFor(() => {
      editorEl = document.querySelector<HTMLElement>('[data-testid="launcher-editor"] .ProseMirror')
      expect(editorEl).not.toBeNull()
      expect(editorEl?.textContent).toContain('Keep my prompt safe')
    })
    await settle()
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())

    fireEvent.keyDown(editorEl!, { key: 'Enter', ctrlKey: true })
    expect(await screen.findByRole('alert')).toHaveTextContent('worker boom')
    expect(editorEl!.textContent).toContain('Keep my prompt safe')
    expect(launch.form.prompt).toContain('Keep my prompt safe')
  })

  it('supports attachment-only submit, blocks incompatible attachments after provider switch, and never submits on remove click', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.COMMAND_CODE]))
    const launch = testLaunch('agent', 'w-1', '/tmp')
    renderDialog(undefined, launch)

    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    const attachInput = screen.getByTestId('launcher-attach-input') as HTMLInputElement
    const pdf = new File([
      new Uint8Array([0x25, 0x50, 0x44, 0x46]),
    ], 'doc.pdf', { type: 'application/pdf' })
    const png = new File([
      new Uint8Array([0x89, 0x50, 0x4E, 0x47]),
    ], 'img.png', { type: 'image/png' })
    Object.defineProperty(attachInput, 'files', {
      configurable: true,
      value: [pdf, png],
    })
    fireEvent.change(attachInput)

    await waitFor(() => expect(screen.getAllByTestId('attachment-pill')).toHaveLength(2))
    expect(screen.getByTestId('launch-agent')).toHaveTextContent('Send')

    // Switch to Command Code (no PDF support) -> submit blocks until unsupported file is removed.
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.COMMAND_CODE}`))
    expect(await screen.findByTestId('launcher-incompatible-attachments')).toBeInTheDocument()
    expect(screen.getByTestId('launch-agent')).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: 'Remove Unsupported' }))
    expect(screen.queryByTestId('launcher-incompatible-attachments')).toBeNull()
    expect(screen.getAllByTestId('attachment-pill')).toHaveLength(1)
    expect(screen.getByTestId('launch-agent')).toBeEnabled()

    // Attachment-only submit sends initialAttachments with no initialMessage.
    fireEvent.click(screen.getByTestId('launch-agent'))
    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      agentProvider: AgentProvider.COMMAND_CODE,
      initialAttachments: [
        expect.objectContaining({ filename: 'img.png', mimeType: 'image/png' }),
      ],
    }))

    // Clicking AttachmentStrip remove button never submits the form.
    openAgentMock.mockClear()
    fireEvent.click(screen.getByTestId('attachment-remove'))
    expect(screen.queryByTestId('attachment-pill')).toBeNull()
    expect(openAgentMock).not.toHaveBeenCalled()
  })
})

describe('AgentLaunchFields title', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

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
    // Independent draws can repeat the same name.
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

    fireEvent.click(await screen.findByTestId('git-mode-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Create New Branch', hidden: true }))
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

  it('places Git options directly before Options and reflects active overrides in the collapsed summary', async () => {
    vi.mocked(workerGit.getGitInfo).mockImplementation(async () => ({
      isGitRepo: true,
      isRepoRoot: true,
      repoRoot: '/tmp',
      currentBranch: 'main',
      attachedBranch: 'main',
    }) as never)
    renderDialog()

    const gitSection = await screen.findByRole('region', { name: 'Git options' })
    const options = screen.getByTestId('launcher-options')
    const editor = screen.getByTestId('launcher-editor')
    const optionsPanel = screen.getByTestId('launcher-options-panel')
    expect(gitSection.compareDocumentPosition(options) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(editor.compareDocumentPosition(optionsPanel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByTestId('launcher-options-summary')).toHaveTextContent('Title, resume')

    fireEvent.input(screen.getByLabelText('Title'), {
      target: { value: 'Refactor auth' },
    })
    expect(screen.getByTestId('launcher-options-summary')).toHaveTextContent('Title: Refactor auth')
  })
})

describe('AgentLaunchFields resume session', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('keeps the options expanded when a picked handle is cleared for manual entry', async () => {
    renderDialog()
    const optionsButton = screen.getByTestId('launcher-options')
    fireEvent.click(optionsButton)
    expect(optionsButton).toHaveAttribute('aria-expanded', 'true')
    const input = await screen.findByLabelText(RESUME_SESSION_LABEL, { selector: 'input' })
    fireEvent.input(input, {
      target: { value: 'saved-id' },
    })
    expect(optionsButton).toHaveAttribute('aria-expanded', 'true')
    fireEvent.input(input, {
      target: { value: '' },
    })
    expect(optionsButton).toHaveAttribute('aria-expanded', 'true')
  })

  it('sends a trimmed session ID in sessionSource.resumeSessionId', async () => {
    renderDialog()

    const sessionInput = await screen.findByLabelText(RESUME_SESSION_LABEL, { selector: 'input' })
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
          repoGitStore={createRepoGitStore()}
        />
      </WorkerRegistryProvider>
    )))

    const dialog = screen.getByTestId('worker-launch-panel')
    expect(dialog.classList.contains(setupPanel)).toBe(true)
    expect(screen.getByTestId('worker-setup-panel')).toBeInTheDocument()
    expect(screen.getByTestId('new-tab-blocked-reason')).toHaveTextContent('Create a workspace first.')
    expect(screen.getByTestId('launch-agent')).toBeDisabled()

    setWorkers([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    await waitFor(() => expect(dialog.classList.contains(setupPanel)).toBe(false))
    expect(screen.getByTestId('launch-agent')).toBeInTheDocument()
  })
})

describe('AgentLaunchFields background launch and Keep Draft', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.mocked(workerGit.getGitInfo).mockResolvedValue({} as never)
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async (workerId: string) => availableProvidersResponse([
      workerId === 'w-1'
        ? AgentProvider.CLAUDE_CODE
        : AgentProvider.CODEX,
    ]))
  })

  it('hides Keep Draft on welcome drafts and Fork drafts', async () => {
    const welcomeStore = createDraftTabStore()
    const welcomeDraft = welcomeStore.openDraft({
      workspaceId: '',
      tileId: '__no_workspace__',
      workerId: 'w-1',
      workingDir: '/tmp',
      mode: 'agent',
    })
    const welcomeLaunch = {
      mode: 'agent' as const,
      draft: welcomeDraft,
      form: welcomeDraft.forms.agent,
      isEditing: () => true,
      shortcutsActive: () => true,
      edit: (patch: Parameters<typeof welcomeStore.edit>[1], user?: boolean) => welcomeStore.edit(welcomeDraft.id, patch, user),
      setScratch: (scratch: boolean) => welcomeStore.update(welcomeDraft.id, { scratch }),
      pins: [],
      recent: [],
      confirm: (_: string, accept: () => void) => accept(),
    }
    const first = render(withPreferences(() => (
      <AgentLaunchFields
        launch={welcomeLaunch}
        onCreate={submitCreation}
        repoGitStore={createRepoGitStore()}
      />
    )))
    expect(await screen.findByTestId('launch-agent')).toBeInTheDocument()
    expect(screen.queryByTestId('launcher-keep-draft')).toBeNull()
    first.unmount()

    const forkLaunch = testLaunch('agent', 'w-1', '/tmp', 'source-agent-1')
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={forkLaunch}
        forkHeader={<div>Fork header</div>}
        onCreate={submitCreation}
        repoGitStore={createRepoGitStore()}
      />
    )))
    expect(await screen.findByTestId('launch-agent')).toBeInTheDocument()
    expect(screen.queryByTestId('launcher-keep-draft')).toBeNull()
  })

  it('keeps Alt+Enter foreground in enter-sends mode and fires background launches with clean resets when Keep Draft is checked', async () => {
    const onCreate = vi.fn<(input: AgentCreationSubmission, validate: () => string | undefined, opts?: { background?: boolean }) => Promise<boolean>>(async () => true)
    const launch = testLaunch('agent', 'w-1', '/tmp')
    let setEnterKeyMode: ((mode: 'enter-sends' | 'cmd-enter-sends') => void) | undefined
    render(withPreferences(() => {
      const prefs = usePreferences()
      setEnterKeyMode = prefs.setEnterKeyMode
      return (
        <AgentLaunchFields
          launch={launch}
          onCreate={onCreate}
          repoGitStore={createRepoGitStore()}
        />
      )
    }))
    const createBtn = await findCreateButton()
    await waitFor(() => expect(createBtn).toBeEnabled())

    // Wait for ProseMirror editor mount and initial preferences load.
    const editor = await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-testid="launcher-editor"] .ProseMirror')
      expect(el).toBeTruthy()
      return el!
    })
    await new Promise(resolve => setTimeout(resolve, 20))

    // In enter-sends mode, Alt+Enter inside the editor must stay foreground (no { background: true }).
    setEnterKeyMode?.('enter-sends')
    await waitFor(() => expect(screen.getByTestId('launcher-send-hint').textContent).not.toMatch(/Ctrl|⌘/))
    fireEvent.keyDown(editor, {
      key: 'Enter',
      altKey: true,
      bubbles: true,
      cancelable: true,
    })
    await waitFor(() => expect(onCreate).toHaveBeenCalledTimes(1))
    expect(onCreate.mock.calls[0]?.[2]).toBeUndefined()

    // In cmd-enter-sends mode, $mod+Alt+Enter inside the editor triggers { background: true }.
    setEnterKeyMode?.('cmd-enter-sends')
    await waitFor(() => expect(screen.getByTestId('launcher-send-hint').textContent).toMatch(/Ctrl|⌘/))
    fireEvent.keyDown(editor, {
      key: 'Enter',
      ctrlKey: true,
      altKey: true,
      bubbles: true,
      cancelable: true,
    })
    await waitFor(() => expect(onCreate).toHaveBeenCalledTimes(2))
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(onCreate.mock.calls[1]?.[2]).toEqual({ background: true })
    expect(isDraftDirty(launch.draft)).toBe(false)

    // Check Keep Draft and fire 2 consecutive launches: resets attachments/prompt and keeps draft clean.
    let randomStep = 0
    vi.spyOn(Math, 'random').mockImplementation(() => {
      // Spread draws deterministically across [0, 1) so consecutive title/branch rolls never collide.
      randomStep = (randomStep + 1) % 10
      return randomStep / 10
    })
    vi.mocked(workerGit.getGitInfo).mockResolvedValue({
      $typeName: 'leapmux.v1.GetGitInfoResponse',
      isGitRepo: true,
      isWorktree: false,
      repoRoot: '/tmp',
      mainWorktreeRoot: '/tmp',
      repoDirName: 'tmp',
      isRepoRoot: true,
      isWorktreeRoot: false,
      currentBranch: 'main',
      attachedBranch: 'main',
      originUrl: '',
    } as never)
    const launchBg = testLaunch('agent', 'w-1', '/tmp')
    launchBg.edit({
      prompt: 'First background task',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'wt-alpha',
        worktreeBranchError: null,
        worktreeBaseBranch: 'main',
      },
      initialGitMode: GitMode.CreateWorktree,
    }, false)
    const onCreateBg = vi.fn<(input: AgentCreationSubmission, validate: () => string | undefined, opts?: { background?: boolean }) => Promise<boolean>>(async () => true)
    const bgView = render(withPreferences(() => (
      <AgentLaunchFields
        launch={launchBg}
        onCreate={onCreateBg}
        repoGitStore={createRepoGitStore()}
      />
    )))
    const bgCreateBtn = await waitFor(() => {
      const btn = bgView.getByTestId('launch-agent') as HTMLButtonElement
      expect(btn).toBeEnabled()
      return btn
    })
    const bgKeepDraft = bgView.getByRole('checkbox', { name: 'Keep Draft' })
    fireEvent.click(bgKeepDraft)
    expect(bgKeepDraft).toBeChecked()
    expect(onCreateBg).not.toHaveBeenCalled()

    // Attach a file before launch 1.
    const attachInput = bgView.getByTestId('launcher-attach-input') as HTMLInputElement
    const pngFile = new File([
      new Uint8Array([0x89, 0x50, 0x4E, 0x47]),
    ], 'bg-shot.png', { type: 'image/png' })
    fireEvent.change(attachInput, {
      target: {
        files: [pngFile],
      },
    })
    await waitFor(() => expect(bgView.getByText('bg-shot.png')).toBeInTheDocument())

    fireEvent.click(bgCreateBtn)
    await waitFor(() => expect(onCreateBg).toHaveBeenCalledTimes(1))
    await new Promise(resolve => setTimeout(resolve, 0))
    const firstReq = onCreateBg.mock.calls[0]?.[0].request
    expect(onCreateBg.mock.calls[0]?.[2]).toEqual({ background: true, stickyGitKey: 'w-1:/tmp' })
    expect(firstReq?.initialMessage).toBe('First background task')
    expect(firstReq?.initialAttachments).toHaveLength(1)
    expect(firstReq?.titleAutoGenerated).toBe(true)
    expect(launchBg.form.prompt).toBe('')
    expect(bgView.queryByText('bg-shot.png')).toBeNull()
    expect(isDraftDirty(launchBg.draft)).toBe(false)

    // Wait for branchResetNonce to regenerate a distinct worktree branch, then fire launch 2.
    await waitFor(() => {
      expect(launchBg.form.git?.mode).toBe(GitMode.CreateWorktree)
      if (launchBg.form.git?.mode === GitMode.CreateWorktree)
        expect(launchBg.form.git.worktreeBranch).not.toBe('wt-alpha')
    })
    fireEvent.click(bgCreateBtn)
    await waitFor(() => expect(onCreateBg).toHaveBeenCalledTimes(2))
    await new Promise(resolve => setTimeout(resolve, 0))
    const secondReq = onCreateBg.mock.calls[1]?.[0].request
    expect(onCreateBg.mock.calls[1]?.[2]).toEqual({ background: true, stickyGitKey: 'w-1:/tmp' })
    expect(secondReq?.titleAutoGenerated).toBe(true)
    expect(secondReq?.title).not.toBe(firstReq?.title)
    expect(firstReq?.gitSetup?.mode?.case).toBe('createWorktree')
    expect(secondReq?.gitSetup?.mode?.case).toBe('createWorktree')
    if (firstReq?.gitSetup?.mode?.case === 'createWorktree' && secondReq?.gitSetup?.mode?.case === 'createWorktree')
      expect(secondReq.gitSetup.mode.value.branch).not.toBe(firstReq.gitSetup.mode.value.branch)
    expect(isDraftDirty(launchBg.draft)).toBe(false)
    bgView.unmount()
  })

  it('prunes unsupported effort when switching to a model without an effort sub-group', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValue(
      create(ListAvailableProvidersResponseSchema, {
        providers: [
          create(AvailableAgentProviderSchema, {
            provider: AgentProvider.CLAUDE_CODE,
            optionGroups: [
              create(AvailableOptionGroupSchema, {
                id: 'model',
                label: 'Model',
                defaultValue: 'opus',
                currentValue: 'opus',
                mutable: true,
                order: 1,
                options: [
                  create(AvailableOptionSchema, {
                    id: 'opus',
                    name: 'Opus 4.6',
                    subGroups: [
                      create(AvailableOptionGroupSchema, {
                        id: 'effort',
                        label: 'Effort',
                        defaultValue: 'medium',
                        currentValue: '',
                        mutable: true,
                        order: 2,
                        options: [
                          create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                          create(AvailableOptionSchema, { id: 'high', name: 'High' }),
                        ],
                      }),
                    ],
                  }),
                  create(AvailableOptionSchema, {
                    id: 'haiku',
                    name: 'Haiku 4.5',
                    subGroups: [],
                  }),
                ],
              }),
              create(AvailableOptionGroupSchema, {
                id: 'effort',
                label: 'Effort',
                defaultValue: 'medium',
                currentValue: '',
                mutable: true,
                order: 2,
                options: [
                  create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                  create(AvailableOptionSchema, { id: 'high', name: 'High' }),
                ],
              }),
            ],
          }),
        ],
      }),
    )
    const launch = testLaunch('agent', 'w-2', '/tmp')
    launch.edit({
      provider: AgentProvider.CLAUDE_CODE,
      options: { model: 'opus', effort: 'high' },
    })
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
      />
    )))
    expect(await screen.findByTestId('launcher-effort-trigger')).toBeInTheDocument()

    // Switch to Haiku (no effort sub-group): effort chip must vanish and form.options.effort must be pruned.
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-haiku`))
    await waitFor(() => expect(screen.queryByTestId('launcher-effort-trigger')).toBeNull())
    expect(launch.form.options.model).toBe('haiku')
    expect(launch.form.options.effort).toBeUndefined()
  })

  it('stores effort override when selecting the option matching defaultValue while currentValue is empty', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(
      create(ListAvailableProvidersResponseSchema, {
        providers: [
          create(AvailableAgentProviderSchema, {
            provider: AgentProvider.CLAUDE_CODE,
            optionGroups: [
              create(AvailableOptionGroupSchema, {
                id: 'model',
                label: 'Model',
                defaultValue: 'opus',
                currentValue: 'opus',
                mutable: true,
                order: 1,
                options: [
                  create(AvailableOptionSchema, { id: 'opus', name: 'Opus' }),
                  create(AvailableOptionSchema, { id: 'sonnet', name: 'Sonnet' }),
                ],
              }),
              create(AvailableOptionGroupSchema, {
                id: 'effort',
                label: 'Effort',
                defaultValue: 'xhigh',
                currentValue: '',
                mutable: true,
                order: 2,
                options: [
                  create(AvailableOptionSchema, { id: 'high', name: 'High' }),
                  create(AvailableOptionSchema, { id: 'xhigh', name: 'Extra High' }),
                ],
              }),
            ],
          }),
        ],
      }),
    )
    const launch = testLaunch('agent', 'w-3', '/tmp')
    launch.edit({ provider: AgentProvider.CLAUDE_CODE }, false)
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
      />
    )))

    fireEvent.click(await screen.findByTestId('launcher-effort-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Extra High/ }))
    expect(launch.form.options.effort).toBe('xhigh')
    expect(screen.getByTestId('launcher-effort-trigger')).toHaveTextContent('Extra High')

    // Switching to another tier then back to defaultValue ('xhigh') keeps effort set instead of dropping it.
    fireEvent.click(screen.getByTestId('launcher-effort-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /^High/ }))
    expect(launch.form.options.effort).toBe('high')
    fireEvent.click(screen.getByTestId('launcher-effort-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Extra High/ }))
    expect(launch.form.options.effort).toBe('xhigh')
    expect(screen.getByTestId('launcher-effort-trigger')).toHaveTextContent('Extra High')

    // Re-clicking an already-selected effort option keeps the override instead of toggling it off.
    fireEvent.click(screen.getByTestId('launcher-effort-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Extra High/ }))
    expect(launch.form.options.effort).toBe('xhigh')

    // Switching Model away from launch default ('opus' -> 'sonnet') then back to 'opus' deletes form.options.model and clears dirty.
    launch.edit({ options: {} }, false)
    expect(isDraftDirty(launch.draft)).toBe(false)
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-sonnet`))
    expect(launch.form.options.model).toBe('sonnet')
    expect(isDraftDirty(launch.draft)).toBe(true)
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-opus`))
    expect(launch.form.options.model).toBeUndefined()
    expect(isDraftDirty(launch.draft)).toBe(false)
  })

  it('prevents initialOptions from bleeding back when switching to a model without that sub-group in Fork mode', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockResolvedValueOnce(
      create(ListAvailableProvidersResponseSchema, {
        providers: [
          create(AvailableAgentProviderSchema, {
            provider: AgentProvider.CLAUDE_CODE,
            optionGroups: [
              create(AvailableOptionGroupSchema, {
                id: 'model',
                label: 'Model',
                defaultValue: 'opus',
                currentValue: 'opus',
                mutable: true,
                order: 1,
                options: [
                  create(AvailableOptionSchema, {
                    id: 'opus',
                    name: 'Opus',
                    subGroups: [
                      create(AvailableOptionGroupSchema, {
                        id: 'effort',
                        label: 'Effort',
                        defaultValue: 'medium',
                        currentValue: 'medium',
                        mutable: true,
                        order: 2,
                        options: [
                          create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                          create(AvailableOptionSchema, { id: 'high', name: 'High' }),
                        ],
                      }),
                    ],
                  }),
                  create(AvailableOptionSchema, { id: 'haiku', name: 'Haiku' }),
                ],
              }),
            ],
          }),
        ],
      }),
    )
    const launch = testLaunch('agent', 'w-1', '/tmp')
    const onCreate = vi.fn<AgentLaunchFieldsProps['onCreate']>(async () => true)
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        defaultAgentProvider={AgentProvider.CLAUDE_CODE}
        initialOptions={{ model: 'opus', effort: 'high' }}
        onCreate={onCreate}
        repoGitStore={createRepoGitStore()}
      />
    )))

    await screen.findByTestId('launcher-model-picker-trigger')
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-haiku`))

    fireEvent.click(screen.getByTestId('launch-agent'))
    await waitFor(() => expect(onCreate).toHaveBeenCalledOnce())
    const submitted = onCreate.mock.calls[0]![0]
    expect(submitted.request.options?.model).toBe('haiku')
    expect(submitted.request.options?.effort).toBeUndefined()
  })

  it('skips provider catalog refresh if AgentLaunchFields unmounts while provider discovery is still in flight', async () => {
    let resolveSecondScan!: () => void
    let callCount = 0
    const response = create(ListAvailableProvidersResponseSchema, {
      providers: [
        create(AvailableAgentProviderSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          supportsCatalogRefresh: true,
        }),
      ],
    })
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(() => {
      callCount += 1
      if (callCount === 1)
        return Promise.resolve(response)
      return new Promise((resolve) => {
        resolveSecondScan = () => resolve(response)
      })
    })
    const refreshCatalogSpy = vi.mocked(workerAgent.refreshProviderOptionCatalog)
    refreshCatalogSpy.mockClear()

    const launch = testLaunch('agent', 'w-1', '/tmp')
    let refresh: (() => Promise<void>) | undefined
    const view = render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        refreshRef={(fn) => { refresh = fn }}
        onCreate={vi.fn<AgentLaunchFieldsProps['onCreate']>(async () => true)}
        repoGitStore={createRepoGitStore()}
      />
    )))

    await waitFor(() => expect(callCount).toBe(1))
    const pending = refresh?.()
    await waitFor(() => expect(callCount).toBe(2))

    view.unmount()
    resolveSecondScan()
    await pending

    expect(refreshCatalogSpy).not.toHaveBeenCalled()
  })
})
