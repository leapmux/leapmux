import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentLaunchChoices, AgentLaunchFieldsProps, LaunchPart } from '~/components/shell/AgentLaunchFields'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { ListAgentCommandsRequest } from '~/generated/proto/leapmux/v1/agent_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent, workerGit, workerMemory } from '~/api/workerRpc'
import { AgentLaunchFields } from '~/components/shell/AgentLaunchFields'
import { RESUME_SESSION_LABEL } from '~/components/shell/resumeSession'
import { setupPanel } from '~/components/shell/WorkerLaunchPanel.css'
import { usePreferences } from '~/context/PreferencesContext'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
  DefaultPermission,
  ListAgentCommandsResponseSchema,
  ListAvailableProvidersResponseSchema,
  PermissionPresetKind,
  RefreshProviderOptionCatalogResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { GitMode } from '~/hooks/useGitModeState'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { getRecentLauncherModels, touchMruProvider } from '~/lib/mruAgentProviders'
import { createDraftTabStore, isDraftDirty } from '~/stores/draftTabs.store'
import { provideMemory } from '~/stores/memory.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred, settle } from '~/test-support/async'
import { holdFileReads } from '~/test-support/fileReads'
import { testLaunch } from '~/test-support/launch'
/// <reference types="vitest/globals" />
import { pickMenuValue } from '~/test-support/menu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { catalogWith, roleStore, roleView } from '~/test-support/roles'
import { reasonOf } from '~/test-support/tooltipReason'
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
      launch: expect.objectContaining({
        agentProvider: AgentProvider.CODEX,
      }),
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
      launch: expect.objectContaining({
        agentProvider: AgentProvider.CLAUDE_CODE,
      }),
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
        create(AvailableAgentProviderSchema, { provider: AgentProvider.PI }),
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

    await waitFor(() => expect(refreshedProviders()).toEqual([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX, AgentProvider.PI]))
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
        header={<div>Fork header</div>}
        providerLocked
        onRefreshProviders={refreshSelected => void refreshSelected()}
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
      launch: expect.objectContaining({
        agentProvider: AgentProvider.MUSE_CODE,
        options: expect.objectContaining({ workspaceTrust: 'native' }),
        scratch: true,
      }),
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
      launch: expect.objectContaining({
        agentProvider: AgentProvider.MUSE_CODE,
        options: expect.objectContaining({ workspaceTrust: 'agent' }),
      }),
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
      launch: expect.objectContaining({
        agentProvider: AgentProvider.CLAUDE_CODE,
        options: expect.objectContaining({ model: 'claude-opus-4-6' }),
      }),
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
      launch: expect.objectContaining({
        agentProvider: AgentProvider.CLAUDE_CODE,
        options: expect.objectContaining({ model: 'claude-opus-4-6', effort: 'high' }),
      }),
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
    const composerBox = screen.getByTestId('launcher-box')
    const strip = within(composerBox).getByTestId('attachment-strip')
    const editor = within(composerBox).getByTestId('launcher-editor')
    expect(strip.compareDocumentPosition(editor) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByTestId('launch-agent')).toHaveTextContent('Send')

    // Switch to Command Code (no PDF support) -> submit blocks until unsupported file is removed.
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.COMMAND_CODE}`))
    const incompatibleBanner = await screen.findByTestId('launcher-incompatible-attachments')
    expect(incompatibleBanner).toBeInTheDocument()
    expect(composerBox.contains(incompatibleBanner)).toBe(false)
    expect(within(composerBox).getByTestId('attachment-strip')).toBeInTheDocument()
    expect(screen.getByTestId('launch-agent')).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: 'Remove Unsupported' }))
    expect(screen.queryByTestId('launcher-incompatible-attachments')).toBeNull()
    expect(screen.getAllByTestId('attachment-pill')).toHaveLength(1)
    expect(screen.getByTestId('launch-agent')).toBeEnabled()

    // Attachment-only submit sends initialAttachments with no initialMessage.
    fireEvent.click(screen.getByTestId('launch-agent'))
    await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
    expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      launch: expect.objectContaining({
        agentProvider: AgentProvider.COMMAND_CODE,
      }),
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

  it('starts no agent while a file is still being read, and sends the file after the read', async () => {
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ prompt: 'See the log' }, false)
    renderDialog(undefined, launch)
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    const reads = holdFileReads()
    try {
      const attachInput = screen.getByTestId('launcher-attach-input') as HTMLInputElement
      Object.defineProperty(attachInput, 'files', {
        configurable: true,
        value: [new File(['x'], 'log.txt', { type: 'text/plain' })],
      })
      fireEvent.change(attachInput)
      await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeDisabled())
      expect(screen.getByRole('alert')).toHaveTextContent('LeapMux still reads an attached file.')

      reads.finish(0)
      await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
      expect(screen.queryByRole('alert')).toBeNull()
      fireEvent.click(screen.getByTestId('launch-agent'))
      await waitFor(() => expect(openAgentMock).toHaveBeenCalledOnce())
      expect(openAgentMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
        initialAttachments: [expect.objectContaining({ filename: 'log.txt' })],
      }))
    }
    finally {
      vi.restoreAllMocks()
    }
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
    expect(openAgentMock.mock.calls[0]?.[1].launch.gitSetup).toEqual({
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
    expect(req.launch.workingDir).toBe('/tmp')
    expect(req.launch.gitSetup).toBeUndefined()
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
        header={<div>Fork header</div>}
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
    expect(firstReq?.launch?.gitSetup?.mode?.case).toBe('createWorktree')
    expect(secondReq?.launch?.gitSetup?.mode?.case).toBe('createWorktree')
    if (firstReq?.launch?.gitSetup?.mode?.case === 'createWorktree' && secondReq?.launch?.gitSetup?.mode?.case === 'createWorktree')
      expect(secondReq.launch?.gitSetup.mode.value.branch).not.toBe(firstReq.launch?.gitSetup.mode.value.branch)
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
    expect(submitted.request.launch?.options?.model).toBe('haiku')
    expect(submitted.request.launch?.options?.effort).toBeUndefined()
  })

  it('skips provider catalog refresh if AgentLaunchFields unmounts while provider discovery is still in flight', async () => {
    let resolveSecondScan!: () => void
    let callCount = 0
    const response = create(ListAvailableProvidersResponseSchema, {
      providers: [
        create(AvailableAgentProviderSchema, {
          provider: AgentProvider.CLAUDE_CODE,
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

describe('AgentLaunchFields in another form', () => {
  const CLAUDE = catalogWith(AgentProvider.CLAUDE_CODE, { model: ['opus', 'haiku'], effort: ['medium', 'high'], permissionMode: ['default', 'auto', 'bypass', 'plan'] })
  /** A preset with two options, as the one of Codex. */
  const CODEX = create(AvailableAgentProviderSchema, { ...catalogWith(AgentProvider.CODEX, { approval: ['ask', 'auto'], sandbox: ['read', 'write', 'none'] }), permissionPresets: [{ $typeName: 'leapmux.v1.PermissionPreset', kind: PermissionPresetKind.SMART, options: { approval: 'auto', sandbox: 'write' } }] })
  /** A program with permission modes that offers no Smart preset. */
  const ZCODE = create(AvailableAgentProviderSchema, { ...catalogWith(AgentProvider.ZCODE, { model: ['glm'], permissionMode: ['default', 'bypass'] }), permissionPresets: [{ $typeName: 'leapmux.v1.PermissionPreset', kind: PermissionPresetKind.BYPASS, options: { permissionMode: 'bypass' } }] })

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async () => create(ListAvailableProvidersResponseSchema, { providers: [CLAUDE, CODEX, ZCODE] }))
  })
  afterEach(() => vi.mocked(workerAgent.listAvailableProviders).mockReset())

  function open(props: Partial<AgentLaunchFieldsProps> = {}, provider = AgentProvider.CLAUDE_CODE) {
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ provider }, false)
    const onCreate = vi.fn<AgentLaunchFieldsProps['onCreate']>(async () => true)
    let choices: AgentLaunchChoices | undefined
    const keep = (now: AgentLaunchChoices | undefined) => {
      choices = now
    }
    render(withPreferences(() => <AgentLaunchFields launch={launch} onCreate={onCreate} repoGitStore={createRepoGitStore()} choicesRef={keep} {...props} />))
    return { launch, onCreate, choices: () => choices! }
  }
  const ready = () => waitFor(() => expect(screen.getByTestId('launcher-model-picker-trigger')).not.toHaveAttribute('disabled'))
  const mode = () => screen.findByTestId('launcher-mode-trigger')
  const pickModel = async (model: string) => {
    fireEvent.click(await screen.findByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-${model}`))
  }

  it('leaves out each part that the host hides', async () => {
    const parts: Record<LaunchPart, string> = { 'worker': 'worker-select-menu-trigger', 'worker-setup': '', 'title': '', 'attachments': 'launcher-attach-button', 'workspace-memory': '', 'usage': '', 'submit': 'launch-agent' }
    open({ hide: new Set(Object.keys(parts) as LaunchPart[]), resumable: false })
    await mode()
    for (const id of Object.values(parts).filter(Boolean))
      expect(screen.queryByTestId(id), id).toBeNull()
    expect(screen.queryByTestId('launcher-options'), 'an empty box').toBeNull()
  })

  it('cannot resume a session when the host says so', async () => {
    open({ resumable: false })
    expect(await screen.findByTestId('launcher-options-summary')).toHaveTextContent('Title')
    fireEvent.click(screen.getByTestId('launcher-options'))
    expect(screen.queryByText(RESUME_SESSION_LABEL)).toBeNull()
  })

  it('shows the present Worker, with the reason why it stays', async () => {
    open({ workerLockedReason: 'It stays here.' })
    const trigger = await screen.findByTestId('worker-select-menu-trigger')
    expect(trigger).toBeDisabled()
    expect(reasonOf(trigger)).toBe('It stays here.')
  })

  it('changes the recent models only when the host remembers the choices', async () => {
    const { launch } = open({ remembersChoices: false })
    await pickModel('haiku')
    expect(launch.form.options).toEqual({ model: 'haiku' })
    expect(getRecentLauncherModels()).toEqual([])
    cleanup()
    open()
    await pickModel('haiku')
    expect(getRecentLauncherModels()).toEqual([{ provider: AgentProvider.CLAUDE_CODE, modelId: 'haiku' }])
  })

  const smartDefault = { provider: AgentProvider.UNSPECIFIED, model: '', effort: '', permission: DefaultPermission.SMART } as const
  const bypassDefault = { provider: AgentProvider.UNSPECIFIED, model: '', effort: '', permission: DefaultPermission.BYPASS } as const

  it('shows the launch default permissions, and states them only after a change of the user', async () => {
    const { launch, onCreate, choices } = open({ launchDefault: smartDefault })
    expect(await mode()).toHaveTextContent('Auto')
    const options = async () => {
      const button = await findCreateButton()
      await waitFor(() => expect(button).toBeEnabled())
      const before = onCreate.mock.calls.length
      fireEvent.click(button)
      await waitFor(() => expect(onCreate.mock.calls.length).toBeGreaterThan(before))
      return onCreate.mock.calls.at(-1)![0].request.launch!.options
    }
    expect(await options()).toEqual({})
    expect(choices().options()).toEqual({})
    fireEvent.click(await mode())
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Default' }))
    expect(launch.form.options).toEqual({ permissionMode: 'default' })
    expect(await options()).toEqual({ permissionMode: 'default' })
    fireEvent.click(await mode())
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Auto' }))
    expect(launch.form.options, 'the launch default again').toEqual({})
  })

  it('states the rest of a launch default preset when the user changes a part of it', async () => {
    const { launch, choices } = open({ launchDefault: smartDefault }, AgentProvider.CODEX)
    await ready()
    await waitFor(() => expect(choices().permissionPresets()).toHaveLength(1))
    launch.edit({ options: { sandbox: 'none' } })
    // The Worker gives up the whole preset then, and the menus still show "auto".
    expect(choices().options()).toEqual({ approval: 'auto', sandbox: 'none' })
  })

  it('shows no launch default preset that the program does not have', async () => {
    const { choices } = open({ launchDefault: bypassDefault }, AgentProvider.CODEX)
    await waitFor(() => expect(choices().permissionPresets()).toHaveLength(1))
    expect(choices().options()).toEqual({})
  })

  it('updates launch default permissions when switching between programs with and without the preset', async () => {
    const { choices } = open({ launchDefault: smartDefault })
    expect(await mode()).toHaveTextContent('Auto')
    expect(choices().options()).toEqual({})

    fireEvent.click(await screen.findByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`agent-provider-option-${AgentProvider.ZCODE}`))
    await waitFor(() => expect(choices().provider()).toBe(AgentProvider.ZCODE))
    expect(await mode()).toHaveTextContent('Default')
    expect(choices().options()).toEqual({})

    fireEvent.click(await screen.findByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`))
    await waitFor(() => expect(choices().provider()).toBe(AgentProvider.CLAUDE_CODE))
    expect(await mode()).toHaveTextContent('Auto')
    expect(choices().options()).toEqual({})
  })

  it('pre-fills agent, model, effort, and permissions from launchDefault and handles overrides and opus -> haiku -> opus cleanly', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async () => create(ListAvailableProvidersResponseSchema, {
      providers: [
        create(AvailableAgentProviderSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              label: 'Model',
              mutable: true,
              currentValue: 'sonnet',
              defaultValue: 'sonnet',
              options: [
                create(AvailableOptionSchema, {
                  id: 'opus',
                  name: 'Opus',
                  subGroups: [create(AvailableOptionGroupSchema, {
                    id: 'effort',
                    label: 'Effort',
                    mutable: true,
                    currentValue: 'medium',
                    defaultValue: 'medium',
                    options: [
                      create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                      create(AvailableOptionSchema, { id: 'xhigh', name: 'Extra High' }),
                    ],
                  })],
                }),
                create(AvailableOptionSchema, {
                  id: 'sonnet',
                  name: 'Sonnet',
                  subGroups: [create(AvailableOptionGroupSchema, {
                    id: 'effort',
                    label: 'Effort',
                    mutable: true,
                    currentValue: 'medium',
                    defaultValue: 'medium',
                    options: [
                      create(AvailableOptionSchema, { id: 'low', name: 'Low' }),
                      create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                    ],
                  })],
                }),
                create(AvailableOptionSchema, { id: 'haiku', name: 'Haiku' }),
              ],
            }),
            create(AvailableOptionGroupSchema, {
              id: 'permissionMode',
              label: 'Mode',
              mutable: true,
              currentValue: 'default',
              defaultValue: 'default',
              options: [
                create(AvailableOptionSchema, { id: 'default', name: 'Default' }),
                create(AvailableOptionSchema, { id: 'auto', name: 'Auto' }),
              ],
            }),
          ],
          permissionPresets: [{ kind: PermissionPresetKind.SMART, options: { permissionMode: 'auto' } }],
        }),
        create(AvailableAgentProviderSchema, {
          provider: AgentProvider.CODEX,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              label: 'Model',
              mutable: true,
              currentValue: 'gpt-5.5',
              defaultValue: 'gpt-5.5',
              options: [
                create(AvailableOptionSchema, {
                  id: 'gpt-5.5',
                  name: 'gpt-5.5',
                  subGroups: [create(AvailableOptionGroupSchema, {
                    id: 'effort',
                    label: 'Effort',
                    mutable: true,
                    currentValue: 'medium',
                    defaultValue: 'medium',
                    options: [
                      create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                      create(AvailableOptionSchema, { id: 'xhigh', name: 'Extra High' }),
                    ],
                  })],
                }),
              ],
            }),
            create(AvailableOptionGroupSchema, {
              id: 'effort',
              label: 'Effort',
              mutable: true,
              currentValue: 'medium',
              defaultValue: 'medium',
              options: [
                create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                create(AvailableOptionSchema, { id: 'xhigh', name: 'Extra High' }),
              ],
            }),
            create(AvailableOptionGroupSchema, {
              id: 'permissionMode',
              label: 'Approval Policy',
              mutable: true,
              currentValue: 'default',
              defaultValue: 'default',
              options: [
                create(AvailableOptionSchema, { id: 'default', name: 'Default' }),
                create(AvailableOptionSchema, { id: 'auto', name: 'Auto' }),
              ],
            }),
          ],
          permissionPresets: [{ kind: PermissionPresetKind.SMART, options: { permissionMode: 'auto' } }],
        }),
      ],
    }))

    const launch = testLaunch('agent', 'w-1', '/tmp')
    const onCreate = vi.fn<AgentLaunchFieldsProps['onCreate']>(async () => true)
    let choices!: AgentLaunchChoices
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        onCreate={onCreate}
        repoGitStore={createRepoGitStore()}
        launchDefault={{
          provider: AgentProvider.CLAUDE_CODE,
          model: 'opus',
          effort: 'xhigh',
          permission: DefaultPermission.SMART,
        }}
        choicesRef={(value) => {
          if (value)
            choices = value
        }}
      />
    )))

    await waitFor(() => expect(choices.provider()).toBe(AgentProvider.CLAUDE_CODE))
    expect(await screen.findByTestId('launcher-model-picker-trigger')).toHaveTextContent('Opus')
    expect(await screen.findByTestId('launcher-effort-trigger')).toHaveTextContent('Extra High')
    expect(await mode()).toHaveTextContent('Auto')

    const submit = async () => {
      const button = await findCreateButton()
      await waitFor(() => expect(button).toBeEnabled())
      const before = onCreate.mock.calls.length
      fireEvent.click(button)
      await waitFor(() => expect(onCreate.mock.calls.length).toBeGreaterThan(before))
      return onCreate.mock.calls.at(-1)![0].request.launch!.options
    }

    // Explicitly override effort back to program's default ("medium"): must send effort without breaking Smart preset.
    fireEvent.click(screen.getByTestId('launcher-effort-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Medium' }))
    expect(await submit()).toEqual({ effort: 'medium' })

    // Switch opus -> haiku (no effort axis) -> opus: restores opus + xhigh cleanly without stale "" tombstone.
    await pickModel('haiku')
    expect(screen.queryByTestId('launcher-effort-trigger')).toBeNull()
    expect(await submit()).toEqual({ model: 'haiku' })

    await pickModel('opus')
    expect(await screen.findByTestId('launcher-effort-trigger')).toHaveTextContent('Extra High')
    expect(await submit()).toEqual({})

    // Switch provider to Codex: clears Claude default model/effort (shows Codex's Medium, not Claude's Extra High)
    // while preserving Smart permissions (Auto).
    fireEvent.click(await screen.findByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`agent-provider-option-${AgentProvider.CODEX}`))
    await waitFor(() => expect(choices.provider()).toBe(AgentProvider.CODEX))
    expect(await screen.findByTestId('launcher-effort-trigger')).toHaveTextContent('Medium')
    expect(choices.options()).toEqual({})
    fireEvent.click(screen.getByTestId('launcher-more-options-trigger'))
    const moreMenu = await screen.findByTestId('launcher-more-options-menu')
    expect(within(moreMenu).getByTestId('launcher-opt-permissionMode-trigger')).toHaveTextContent('Auto')
    expect(within(moreMenu).getByTestId(`launcher-preset-${PermissionPresetKind.SMART}`)).toHaveAttribute('aria-checked', 'true')
    const codexOptions = await submit()
    expect(codexOptions).not.toHaveProperty('model')
    expect(codexOptions).not.toHaveProperty('effort')
  })

  it('preserves explicit empty clears across model switches and emits defaultOptions when clearing a launch default', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async () => create(ListAvailableProvidersResponseSchema, {
      providers: [
        create(AvailableAgentProviderSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              label: 'Model',
              mutable: true,
              currentValue: '',
              defaultValue: '',
              options: [
                create(AvailableOptionSchema, {
                  id: 'opus',
                  name: 'Opus',
                  subGroups: [create(AvailableOptionGroupSchema, {
                    id: 'effort',
                    label: 'Effort',
                    mutable: true,
                    currentValue: '',
                    defaultValue: '',
                    options: [
                      create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                      create(AvailableOptionSchema, { id: 'xhigh', name: 'Extra High' }),
                    ],
                  })],
                }),
                create(AvailableOptionSchema, { id: 'haiku', name: 'Haiku' }),
              ],
            }),
          ],
        }),
      ],
    }))

    const launch = testLaunch('agent', 'w-1', '/tmp')
    const onCreate = vi.fn<AgentLaunchFieldsProps['onCreate']>(async () => true)
    let choices!: AgentLaunchChoices
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        onCreate={onCreate}
        repoGitStore={createRepoGitStore()}
        launchDefault={{
          provider: AgentProvider.CLAUDE_CODE,
          model: 'opus',
          effort: 'xhigh',
          permission: DefaultPermission.SMART,
        }}
        choicesRef={(value) => {
          if (value)
            choices = value
        }}
      />
    )))

    await waitFor(() => expect(choices.provider()).toBe(AgentProvider.CLAUDE_CODE))
    expect(await screen.findByTestId('launcher-effort-trigger')).toHaveTextContent('Extra High')

    // User explicitly clears effort back to provider default (even though catalog defaultValue === '').
    launch.edit({ options: { effort: '' } })
    expect(choices.defaultOptions()).toEqual(['effort'])

    // Switching opus -> haiku -> opus preserves the explicit user clear (`effort: ''`).
    await pickModel('haiku')
    await pickModel('opus')
    expect(launch.form.options).toEqual({ effort: '' })
    expect(choices.defaultOptions()).toEqual(['effort'])

    // Submitting sends `defaultOptions: ['effort']` so the Worker does not re-apply launchDefault.effort.
    const button = await findCreateButton()
    await waitFor(() => expect(button).toBeEnabled())
    fireEvent.click(button)
    await waitFor(() => expect(onCreate).toHaveBeenCalledTimes(1))
    expect(onCreate.mock.calls[0]![0].request.launch!.defaultOptions).toEqual(['effort'])
    expect(onCreate.mock.calls[0]![0].request.launch!.options).not.toHaveProperty('effort')

    // Clearing model (`model: ''`) does not fall back to launchDefault.model when projecting effort.
    launch.edit({ options: { model: '' } })
    expect(choices.defaultOptions()).toEqual(['model'])
  })

  it('falls back cleanly when launchDefault provider or model is unavailable on a Worker, re-selects when switching to a Worker that has it, and skips same-provider absent model/effort', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async (workerId: string) => create(ListAvailableProvidersResponseSchema, {
      providers: workerId === 'w-2'
        ? [
            create(AvailableAgentProviderSchema, { provider: AgentProvider.CLAUDE_CODE }),
            create(AvailableAgentProviderSchema, { provider: AgentProvider.OPENCODE }),
          ]
        : [
            create(AvailableAgentProviderSchema, {
              provider: AgentProvider.CLAUDE_CODE,
              optionGroups: [
                create(AvailableOptionGroupSchema, {
                  id: 'model',
                  label: 'Model',
                  mutable: true,
                  currentValue: 'sonnet',
                  defaultValue: 'sonnet',
                  options: [
                    create(AvailableOptionSchema, {
                      id: 'sonnet',
                      name: 'Sonnet',
                      subGroups: [create(AvailableOptionGroupSchema, {
                        id: 'effort',
                        label: 'Effort',
                        mutable: true,
                        currentValue: 'medium',
                        defaultValue: 'medium',
                        options: [
                          create(AvailableOptionSchema, { id: 'low', name: 'Low' }),
                          create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                        ],
                      })],
                    }),
                  ],
                }),
              ],
            }),
          ],
    }))

    // 1. Unavailable default provider on w-1 falls back to Claude Code without blocking submit;
    //    switching Worker to w-2 (which has OpenCode installed) automatically re-selects OpenCode.
    const launch = testLaunch('agent', 'w-1', '/tmp')
    let choices!: AgentLaunchChoices
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
        launchDefault={{
          provider: AgentProvider.OPENCODE,
          model: 'missing-model',
          effort: 'unsupported-effort',
          permission: DefaultPermission.SMART,
        }}
        choicesRef={(value) => {
          if (value)
            choices = value
        }}
      />
    )))

    await waitFor(() => expect(choices.provider()).toBe(AgentProvider.CLAUDE_CODE))
    expect(await findCreateButton()).toBeEnabled()

    pickMenuValue('worker-select-menu', 'w-2')
    await waitFor(() => expect(choices.provider()).toBe(AgentProvider.OPENCODE))
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('OpenCode')
    expect(screen.getByTestId('launcher-model-picker-trigger')).not.toHaveTextContent('unavailable')

    // 2. Matching provider (Claude Code) with absent model and unsupported effort skips both without blocking submit.
    cleanup()
    const sameProviderLaunch = testLaunch('agent', 'w-1', '/tmp')
    let sameChoices!: AgentLaunchChoices
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={sameProviderLaunch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
        launchDefault={{
          provider: AgentProvider.CLAUDE_CODE,
          model: 'missing-model',
          effort: 'unsupported-effort',
          permission: DefaultPermission.SMART,
        }}
        choicesRef={(value) => {
          if (value)
            sameChoices = value
        }}
      />
    )))

    await waitFor(() => expect(sameChoices.provider()).toBe(AgentProvider.CLAUDE_CODE))
    expect(sameChoices.options()).toEqual({})
    expect(await findCreateButton()).toBeEnabled()
  })

  it('selects launchDefault provider ahead of localStorage MRU when installed', async () => {
    touchMruProvider(AgentProvider.CLAUDE_CODE)
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async () => create(ListAvailableProvidersResponseSchema, {
      providers: [
        create(AvailableAgentProviderSchema, { provider: AgentProvider.CLAUDE_CODE }),
        create(AvailableAgentProviderSchema, { provider: AgentProvider.CODEX }),
      ],
    }))

    const launch = testLaunch('agent', 'w-1', '/tmp')
    let choices!: AgentLaunchChoices
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
        launchDefault={{
          provider: AgentProvider.CODEX,
          model: '',
          effort: '',
          permission: DefaultPermission.SMART,
        }}
        choicesRef={(value) => {
          if (value)
            choices = value
        }}
      />
    )))

    await waitFor(() => expect(choices.provider()).toBe(AgentProvider.CODEX))
  })

  it('applies default effort against catalog defaultValue when launchDefault.model and currentValue are empty', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async () => create(ListAvailableProvidersResponseSchema, {
      providers: [
        create(AvailableAgentProviderSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              label: 'Model',
              mutable: true,
              currentValue: '',
              defaultValue: 'sonnet',
              options: [
                create(AvailableOptionSchema, {
                  id: 'sonnet',
                  name: 'Sonnet',
                  subGroups: [create(AvailableOptionGroupSchema, {
                    id: 'effort',
                    label: 'Effort',
                    mutable: true,
                    currentValue: 'medium',
                    defaultValue: 'medium',
                    options: [
                      create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
                      create(AvailableOptionSchema, { id: 'high', name: 'High' }),
                    ],
                  })],
                }),
              ],
            }),
          ],
        }),
      ],
    }))

    const launch = testLaunch('agent', 'w-1', '/tmp')
    let choices!: AgentLaunchChoices
    render(withPreferences(() => (
      <AgentLaunchFields
        launch={launch}
        onCreate={vi.fn(async () => true)}
        repoGitStore={createRepoGitStore()}
        launchDefault={{
          provider: AgentProvider.CLAUDE_CODE,
          model: '',
          effort: 'high',
          permission: DefaultPermission.SMART,
        }}
        choicesRef={(value) => {
          if (value)
            choices = value
        }}
      />
    )))

    await waitFor(() => expect(choices.provider()).toBe(AgentProvider.CLAUDE_CODE))
    await waitFor(() => expect(choices.options()).toEqual({ effort: 'high' }))
  })

  it('lets a role with a permission mode override the launch default permission', async () => {
    const roles = [
      roleView('reviewer', {
        name: 'Reviewer',
        agents: [{
          provider: AgentProvider.CLAUDE_CODE,
          permissions: { case: 'permissionMode', value: 'plan' },
        }],
      }),
      roleView('on-call', {
        name: 'On call',
        agents: [{
          provider: AgentProvider.CLAUDE_CODE,
          permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS },
        }],
      }),
    ]
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ provider: AgentProvider.CLAUDE_CODE }, false)
    const onCreate = vi.fn<AgentLaunchFieldsProps['onCreate']>(async () => true)
    render(withPreferences(() => {
      provideMemory(roleStore(roles).store)
      return (
        <AgentLaunchFields
          launch={launch}
          onCreate={onCreate}
          repoGitStore={createRepoGitStore()}
          launchDefault={smartDefault}
        />
      )
    }))

    expect(await mode()).toHaveTextContent('Auto')

    const submitOptions = async () => {
      const button = await findCreateButton()
      await waitFor(() => expect(button).toBeEnabled())
      const before = onCreate.mock.calls.length
      fireEvent.click(button)
      await waitFor(() => expect(onCreate.mock.calls.length).toBeGreaterThan(before))
      return onCreate.mock.calls.at(-1)![0].request.launch!.options
    }

    pickMenuValue('launcher-role', 'reviewer')
    await waitFor(async () => expect(await mode()).toHaveTextContent('Plan'))
    expect(await submitOptions()).toEqual({ permissionMode: 'plan' })

    pickMenuValue('launcher-role', 'on-call')
    await waitFor(async () => expect(await mode()).toHaveTextContent('Bypass'))
    expect(await submitOptions()).toEqual({ permissionMode: 'bypass' })
  })

  it('says whether the launch is complete, and forgets the host at its end', async () => {
    const { launch, choices } = open()
    await waitFor(() => expect(choices().isComplete()).toBe(true))
    expect(choices().provider()).toBe(AgentProvider.CLAUDE_CODE)
    launch.edit({ provider: AgentProvider.PI })
    expect(choices().isComplete(), 'the machine has no Pi').toBe(false)
    cleanup()
    expect(choices()).toBeUndefined()
  })

  it.each(['enter-sends', 'cmd-enter-sends'] as const)('adds a line with Enter in a text for later, with the preference %s', async (enterKeyMode) => {
    const launch = testLaunch('agent', 'w-1', '/tmp')
    const onCreate = vi.fn<AgentLaunchFieldsProps['onCreate']>(async () => false)
    render(withPreferences(() => {
      usePreferences().setEnterKeyMode(enterKeyMode)
      return <AgentLaunchFields launch={launch} onCreate={onCreate} repoGitStore={createRepoGitStore()} enterMode="new-line" editorLabel="Instruction" beforeEditor={<p>Read this first.</p>} />
    }))
    const editor = await screen.findByLabelText('Instruction')
    expect(editor.closest('[data-testid="automation-text-editor"]')).not.toBeNull()
    expect(screen.getByText('Read this first.').compareDocumentPosition(editor)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    await waitFor(async () => expect(await findCreateButton()).toBeEnabled())
    fireEvent.keyDown(editor, { key: 'Enter', keyCode: 13, bubbles: true, cancelable: true })
    await settle()
    expect(onCreate).not.toHaveBeenCalled()
    fireEvent.keyDown(editor, { key: 'Enter', keyCode: 13, ctrlKey: true, bubbles: true, cancelable: true })
    await waitFor(() => expect(onCreate).toHaveBeenCalledOnce())
  })
})

describe('AgentLaunchFields completion', () => {
  afterEach(() => {
    resetSkillSourceCacheForTests()
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async workerId => availableProvidersResponse([
      workerId === 'w-1'
        ? AgentProvider.CLAUDE_CODE
        : AgentProvider.CODEX,
    ]))
  })

  it('refreshes predicted draft skills when switching provider or working directory and omits /btw', async () => {
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async () => availableProvidersResponse([
      AgentProvider.CLAUDE_CODE,
      AgentProvider.CODEX,
    ]))
    const listCommandsRpc = vi.fn(async (_workerId: string, req: ListAgentCommandsRequest) => {
      const draft = req.target.case === 'draft' ? req.target.value : undefined
      const providerTag = draft?.provider === AgentProvider.CODEX ? 'codex' : 'claude'
      const dirTag = draft?.workingDir === '/repo-b' ? 'repo-b' : 'repo-a'
      const skillName = `${providerTag}-${dirTag}`
      return create(ListAgentCommandsResponseSchema, {
        commands: [
          create(AgentCommandSchema, {
            name: skillName,
            description: `Skill for ${skillName}`,
            kind: AgentCommandKind.SKILL,
            source: AgentCommandSource.PROJECT,
            leadingText: `/${skillName} `,
            inlineText: draft?.provider === AgentProvider.CODEX ? `$${skillName} ` : '',
            availability: AgentCommandAvailability.AVAILABLE,
            userInvocable: true,
          }),
        ],
        origin: AgentCommandOrigin.PREDICTED,
        triggerPrefixes: draft?.provider === AgentProvider.CODEX ? ['/', '$'] : ['/'],
        revision: 0n,
      })
    })
    resetSkillSourceCacheForTests(listCommandsRpc)

    const launch = testLaunch('agent', 'w-1', '/repo-a')
    renderDialog(undefined, launch)

    // Initial prefetch targets Claude Code + /repo-a.
    await waitFor(() => expect(listCommandsRpc).toHaveBeenCalledWith('w-1', expect.objectContaining({
      target: {
        case: 'draft',
        value: expect.objectContaining({
          provider: AgentProvider.CLAUDE_CODE,
          workingDir: '/repo-a',
        }),
      },
    })))

    const editorHost = await screen.findByTestId('launcher-editor')
    const pm = await waitFor(() => {
      const el = editorHost.querySelector<HTMLElement>('.ProseMirror')
      expect(el).toBeTruthy()
      return el!
    })
    const pasteText = (text: string) => {
      pm.focus()
      const event = new Event('paste', { bubbles: true, cancelable: true })
      Object.defineProperty(event, 'clipboardData', {
        value: {
          getData: (mime: string) => (mime === 'text/plain' ? text : ''),
          items: [],
          files: [],
          types: ['text/plain'],
        },
      })
      pm.dispatchEvent(event)
    }

    pasteText('/')
    expect(await screen.findByRole('option', { name: /\/claude-repo-a/ })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: /\/btw/ })).toBeNull()

    // Switching provider to Codex refreshes draft skills for Codex + /repo-a (still omitting /btw).
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.CODEX}`))
    await waitFor(() => expect(listCommandsRpc).toHaveBeenCalledWith('w-1', expect.objectContaining({
      target: {
        case: 'draft',
        value: expect.objectContaining({
          provider: AgentProvider.CODEX,
          workingDir: '/repo-a',
        }),
      },
    })))
    // Retrigger `/` to inspect refreshed options.
    pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    pasteText('cod')
    expect(await screen.findByRole('option', { name: /\/codex-repo-a/ })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: /\/btw/ })).toBeNull()

    // Switching working directory to /repo-b refreshes draft skills for Codex + /repo-b.
    fireEvent.click(screen.getByTestId('choose-primary'))
    const dirInput = screen.getByPlaceholderText('Enter path…')
    fireEvent.input(dirInput, { target: { value: '/repo-b' } })
    fireEvent.keyDown(dirInput, { key: 'Enter' })
    fireEvent.click(screen.getByRole('button', { name: 'Use Folder' }))
    await waitFor(() => expect(listCommandsRpc).toHaveBeenCalledWith('w-1', expect.objectContaining({
      target: {
        case: 'draft',
        value: expect.objectContaining({
          provider: AgentProvider.CODEX,
          workingDir: '/repo-b',
        }),
      },
    })))
    pasteText('ex')
    expect(await screen.findByRole('option', { name: /\/codex-repo-b/ })).toBeInTheDocument()
  })
})
