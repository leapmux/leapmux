import type { AvailableAgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryStatus, MemoryStore } from '~/stores/memory.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent, workerPrivate } from '~/api/workerRpc'
import * as pillStyles from '~/components/common/PillGroup.css'
import { showWarnToast } from '~/components/common/Toast'
import { AccountStoreLevelSchema, AccountStoreStatus, SetLaunchDefaultsResponseSchema } from '~/generated/proto/leapmux/v1/account_store_pb'
import {
  AgentProvider,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
  DefaultPermission,
  LaunchDefaultSchema,
  LaunchDefaultsSchema,
  ListAvailableProvidersResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { accountStore } from '~/stores/accountStore.store'
import { provideMemory } from '~/stores/memory.store'
import { LaunchDefaults } from './LaunchDefaults'

vi.mock('~/api/workerRpc', () => ({
  workerPrivate: {
    setLaunchDefaults: vi.fn(),
  },
  workerAgent: {
    listAvailableProviders: vi.fn(),
    refreshProviderOptionCatalog: vi.fn(),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
}))

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    getName: (id: string) => ({ 'w-1': 'macbook-pro', 'w-2': 'linux-box' }[id] ?? id),
  },
}))

function makeCatalog(provider: AgentProvider, models: { id: string, name: string, efforts?: string[] }[]): AvailableAgentProvider {
  return create(AvailableAgentProviderSchema, {
    provider,
    optionGroups: [
      create(AvailableOptionGroupSchema, {
        id: 'model',
        label: 'Model',
        defaultValue: models[0]?.id ?? '',
        options: models.map(m => create(AvailableOptionSchema, {
          id: m.id,
          name: m.name,
          ...(m.efforts
            ? {
                subGroups: [create(AvailableOptionGroupSchema, {
                  id: 'effort',
                  label: 'Effort',
                  defaultValue: m.efforts[0] ?? '',
                  options: m.efforts.map(e => create(AvailableOptionSchema, { id: e, name: e[0]!.toUpperCase() + e.slice(1) })),
                })],
              }
            : {}),
        })),
      }),
    ],
  })
}

const W1_PROVIDERS: AvailableAgentProvider[] = [
  makeCatalog(AgentProvider.CODEX, [
    { id: 'gpt-5.5', name: 'gpt-5.5', efforts: ['medium', 'high', 'xhigh'] },
    { id: 'gpt-5.4-mini', name: 'gpt-5.4-mini' },
  ]),
  makeCatalog(AgentProvider.CLAUDE_CODE, [
    { id: 'opus', name: 'Opus', efforts: ['medium', 'high', 'max'] },
    { id: 'sonnet', name: 'Sonnet', efforts: ['low', 'medium', 'high'] },
  ]),
]

const W2_PROVIDERS: AvailableAgentProvider[] = [
  makeCatalog(AgentProvider.OPENCODE, [
    { id: 'opencode-pro', name: 'OpenCode Pro' },
  ]),
]

function setWorkerLevel(
  workerId: string,
  status: AccountStoreStatus,
  defaults?: {
    newTabs?: Partial<{ provider: AgentProvider, model: string, effort: string, permission: DefaultPermission }>
    openedByAgents?: Partial<{ provider: AgentProvider, model: string, effort: string, permission: DefaultPermission }>
    newAutomations?: Partial<{ provider: AgentProvider, model: string, effort: string, permission: DefaultPermission }>
  },
  changeId = 'chg-1',
  position = 1n,
) {
  accountStore.applyLevel(workerId, create(AccountStoreLevelSchema, {
    status,
    position,
    launchDefaultsChangeId: changeId,
    ...(defaults
      ? {
          launchDefaults: create(LaunchDefaultsSchema, {
            ...(defaults.newTabs ? { newTabs: create(LaunchDefaultSchema, defaults.newTabs) } : {}),
            ...(defaults.openedByAgents ? { openedByAgents: create(LaunchDefaultSchema, defaults.openedByAgents) } : {}),
            ...(defaults.newAutomations ? { newAutomations: create(LaunchDefaultSchema, defaults.newAutomations) } : {}),
          }),
        }
      : {}),
  }))
}

describe('LaunchDefaults', () => {
  beforeEach(() => {
    accountStore.clear()
    vi.clearAllMocks()
    vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async workerId =>
      create(ListAvailableProvidersResponseSchema, {
        providers: workerId === 'w-2' ? W2_PROVIDERS : W1_PROVIDERS,
      }),
    )
  })

  afterEach(() => {
    accountStore.clear()
  })

  it('renders all three contexts with saved agent, model, effort, and permissions and lists providers without Smart', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', effort: 'high', permission: DefaultPermission.SMART },
      openedByAgents: { permission: DefaultPermission.AGENT_DEFAULT },
      newAutomations: { provider: AgentProvider.CLAUDE_CODE, model: 'sonnet', effort: 'medium', permission: DefaultPermission.BYPASS },
    })

    render(() => <LaunchDefaults />)

    const newTabsRow = screen.getByTestId('launch-defaults-newTabs')
    expect(within(newTabsRow).getByRole('radio', { name: 'Smart' })).toHaveAttribute('aria-checked', 'true')
    await waitFor(() => {
      expect(within(newTabsRow).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Codex')
      expect(within(newTabsRow).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('gpt-5.5')
      expect(within(newTabsRow).getByTestId('launch-defaults-newTabs-effort-trigger')).toHaveTextContent('High')
    })

    const openedRow = screen.getByTestId('launch-defaults-openedByAgents')
    expect(within(openedRow).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Agent: Not set')
    expect(within(openedRow).getByRole('radio', { name: 'Agent’s Default' })).toHaveAttribute('aria-checked', 'true')
    expect(within(openedRow).getByTestId('launch-defaults-openedByAgents-effort-trigger')).toBeDisabled()

    const autoRow = screen.getByTestId('launch-defaults-newAutomations')
    expect(within(autoRow).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Claude Code')
    expect(within(autoRow).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Sonnet')
    expect(within(autoRow).getByRole('radio', { name: 'Bypass' })).toHaveAttribute('aria-checked', 'true')
    expect(within(autoRow).getByTestId('launch-defaults-newAutomations-effort-trigger')).toHaveTextContent('Medium')

    expect(screen.getByText(
      'Command Code, Hermes, Oh My Pi, OpenCode, and ZCode have no Smart permissions, so they start with their own default. Pi always works without asking.',
    )).toBeInTheDocument()
    expect(screen.queryByTestId('launch-defaults-catalog-worker-trigger')).toBeNull()
  })

  it('saves consecutive edits with updated expectedChangeId and clears stale effort when switching agent', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', effort: 'xhigh', permission: DefaultPermission.SMART },
    }, 'chg-10')

    vi.mocked(workerPrivate.setLaunchDefaults)
      .mockResolvedValueOnce(create(SetLaunchDefaultsResponseSchema, {
        changeId: 'chg-11',
        defaults: create(LaunchDefaultsSchema, {
          newTabs: create(LaunchDefaultSchema, {
            provider: AgentProvider.CLAUDE_CODE,
            model: 'sonnet',
            effort: '',
            permission: DefaultPermission.SMART,
          }),
          openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
          newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        }),
      }))
      .mockResolvedValueOnce(create(SetLaunchDefaultsResponseSchema, {
        changeId: 'chg-12',
        defaults: create(LaunchDefaultsSchema, {
          newTabs: create(LaunchDefaultSchema, {
            provider: AgentProvider.CLAUDE_CODE,
            model: 'sonnet',
            effort: '',
            permission: DefaultPermission.BYPASS,
          }),
          openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
          newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        }),
      }))

    render(() => <LaunchDefaults />)
    const row = screen.getByTestId('launch-defaults-newTabs')
    await waitFor(() => {
      expect(workerAgent.listAvailableProviders).toHaveBeenCalledTimes(1)
    })

    // Open model picker, expand Claude Code, and choose Sonnet (switches provider, clearing stale xhigh effort).
    fireEvent.click(within(row).getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId(`launcher-provider-toggle-${AgentProvider.CLAUDE_CODE}`))
    fireEvent.click(await screen.findByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-sonnet`))

    await waitFor(() => {
      expect(workerPrivate.setLaunchDefaults).toHaveBeenNthCalledWith(1, 'w-1', expect.objectContaining({
        expectedChangeId: 'chg-10',
        defaults: {
          newTabs: expect.objectContaining({
            provider: AgentProvider.CLAUDE_CODE,
            model: 'sonnet',
            effort: '',
            permission: DefaultPermission.SMART,
          }),
        },
      }))
    })
    expect(accountStore.launchDefaultsChangeId()).toBe('chg-11')

    // Wait for first save to finish so radios re-enable, then perform second consecutive edit.
    await waitFor(() => expect(within(row).getByRole('radio', { name: 'Bypass' })).toBeEnabled())
    fireEvent.click(within(row).getByRole('radio', { name: 'Bypass' }))
    await waitFor(() => {
      expect(workerPrivate.setLaunchDefaults).toHaveBeenNthCalledWith(2, 'w-1', expect.objectContaining({
        expectedChangeId: 'chg-11',
        defaults: {
          newTabs: expect.objectContaining({
            provider: AgentProvider.CLAUDE_CODE,
            model: 'sonnet',
            effort: '',
            permission: DefaultPermission.BYPASS,
          }),
        },
      }))
    })
    expect(accountStore.launchDefaultsChangeId()).toBe('chg-12')
  })

  it('clears provider, model, and effort while preserving permission when Not set is selected', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', effort: 'high', permission: DefaultPermission.BYPASS },
    }, 'chg-20')

    vi.mocked(workerPrivate.setLaunchDefaults).mockResolvedValueOnce(create(SetLaunchDefaultsResponseSchema, {
      changeId: 'chg-21',
      defaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, { permission: DefaultPermission.BYPASS }),
        openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
      }),
    }))

    render(() => <LaunchDefaults />)
    const row = screen.getByTestId('launch-defaults-newTabs')
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalled())

    fireEvent.click(within(row).getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(await screen.findByTestId('launcher-no-agent'))

    await waitFor(() => {
      expect(workerPrivate.setLaunchDefaults).toHaveBeenCalledWith('w-1', expect.objectContaining({
        defaults: {
          newTabs: expect.objectContaining({
            provider: AgentProvider.UNSPECIFIED,
            model: '',
            effort: '',
            permission: DefaultPermission.BYPASS,
          }),
        },
      }))
    })
  })

  it('saves effort changes and rolls back with a warning toast on RPC failure', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', effort: 'medium', permission: DefaultPermission.SMART },
    }, 'chg-30')

    vi.mocked(workerPrivate.setLaunchDefaults)
      .mockResolvedValueOnce(create(SetLaunchDefaultsResponseSchema, {
        changeId: 'chg-31',
        defaults: create(LaunchDefaultsSchema, {
          newTabs: create(LaunchDefaultSchema, { provider: AgentProvider.CODEX, model: 'gpt-5.5', effort: 'high', permission: DefaultPermission.SMART }),
          openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
          newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        }),
      }))
      .mockRejectedValueOnce(new Error('permission denied'))

    render(() => <LaunchDefaults />)
    const row = screen.getByTestId('launch-defaults-newTabs')
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalled())

    fireEvent.click(within(row).getByTestId('launch-defaults-newTabs-effort-trigger'))
    fireEvent.click(await screen.findByTestId('launch-defaults-newTabs-effort-high'))

    await waitFor(() => {
      expect(workerPrivate.setLaunchDefaults).toHaveBeenCalledWith('w-1', expect.objectContaining({
        defaults: {
          newTabs: expect.objectContaining({ effort: 'high' }),
        },
      }))
    })

    // Wait for effort save to settle before triggering the failing permission save.
    await waitFor(() => expect(within(row).getByRole('radio', { name: 'Bypass' })).toBeEnabled())
    fireEvent.click(within(row).getByRole('radio', { name: 'Bypass' }))
    await waitFor(() => {
      expect(showWarnToast).toHaveBeenCalledWith('permission denied')
    })
    expect(within(row).getByRole('radio', { name: 'Smart' })).toHaveAttribute('aria-checked', 'true')
  })

  it('disables controls when offline, waiting for copy, connecting, or loading memory', () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', effort: 'high', permission: DefaultPermission.BYPASS },
    })
    const [status, setStatus] = createSignal<MemoryStatus>({ kind: 'loaded' })
    render(() => {
      provideMemory({ status } as unknown as MemoryStore)
      return <LaunchDefaults />
    })

    // Waiting for copy disables with status hint.
    setWorkerLevel('w-1', AccountStoreStatus.WAITS_FOR_COPY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', effort: 'high', permission: DefaultPermission.BYPASS },
    })
    expect(screen.getByRole('status')).toHaveTextContent('waits for a copy')
    const row = screen.getByTestId('launch-defaults-newTabs')
    expect(within(row).getByRole('radio', { name: 'Smart' })).toBeDisabled()
    expect(within(row).getByTestId('launcher-model-picker-trigger')).toBeDisabled()

    // Offline disables with offline message while retaining last known values.
    accountStore.forgetWorker('w-1')
    expect(screen.getByRole('status')).toHaveTextContent('No machine is online. Start one to change this.')
    expect(within(row).getByRole('radio', { name: 'Bypass' })).toHaveAttribute('aria-checked', 'true')

    // While memory is loading, no offline banner appears, and leaving loading reveals the offline banner.
    setStatus({ kind: 'loading' })
    expect(screen.queryByRole('status')).toBeNull()
    expect(within(row).getByRole('radio', { name: 'Bypass' })).toBeDisabled()
    setStatus({ kind: 'offline', since: undefined })
    expect(screen.getByRole('status')).toHaveTextContent('No machine is online. Start one to change this.')

    // Connecting keeps controls disabled without an offline banner, and becoming READY enables them.
    setWorkerLevel('w-1', AccountStoreStatus.CONNECTING)
    expect(screen.queryByRole('status')).toBeNull()
    expect(within(row).getByRole('radio', { name: 'Bypass' })).toBeDisabled()
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', effort: 'high', permission: DefaultPermission.BYPASS },
    })
    expect(screen.queryByRole('status')).toBeNull()
    expect(within(row).getByRole('radio', { name: 'Bypass' })).toBeEnabled()
  })

  it('does not invent a client changeId when setLaunchDefaults returns an empty changeId', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', permission: DefaultPermission.SMART },
    }, '')

    vi.mocked(workerPrivate.setLaunchDefaults).mockResolvedValueOnce(create(SetLaunchDefaultsResponseSchema, {
      changeId: '',
      defaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, { provider: AgentProvider.CODEX, model: 'gpt-5.5', permission: DefaultPermission.BYPASS }),
        openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
      }),
    }))

    render(() => <LaunchDefaults />)
    const row = screen.getByTestId('launch-defaults-newTabs')
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalled())
    fireEvent.click(within(row).getByRole('radio', { name: 'Bypass' }))
    await waitFor(() => expect(workerPrivate.setLaunchDefaults).toHaveBeenCalledTimes(1))
    expect(accountStore.launchDefaultsChangeId()).toBe('')
  })

  it('renders a saved unavailable provider/model cleanly with an unavailable indicator', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.OPENCODE, model: 'opencode-pro', permission: DefaultPermission.SMART },
      newAutomations: { provider: AgentProvider.CODEX, model: 'missing-codex-model', permission: DefaultPermission.SMART },
    })
    render(() => <LaunchDefaults />)
    const row = screen.getByTestId('launch-defaults-newTabs')
    const autoRow = screen.getByTestId('launch-defaults-newAutomations')
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalled())
    expect(within(row).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('OpenCode')
    expect(within(row).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('opencode-pro')
    expect(within(row).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('unavailable')
    expect(within(autoRow).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Codex')
    expect(within(autoRow).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('missing-codex-model')
    expect(within(autoRow).getByTestId('launcher-model-picker-trigger')).toHaveTextContent('unavailable')
  })

  it('shows Models from switcher only when >= 2 online Workers exist and falls back when the selected Worker goes offline', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, undefined, 'chg-1', 2n)
    setWorkerLevel('w-2', AccountStoreStatus.READY, undefined, 'chg-1', 1n)

    render(() => <LaunchDefaults />)

    const switcher = screen.getByTestId('launch-defaults-catalog-worker-trigger')
    expect(switcher).toHaveTextContent('macbook-pro')
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalledWith('w-1', {}, expect.anything()))

    // Switch to linux-box (w-2) -> fetches w-2's catalog.
    fireEvent.click(switcher)
    fireEvent.click(await screen.findByTestId('launch-defaults-catalog-worker-w-2'))
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalledWith('w-2', {}, expect.anything()))
    expect(switcher).toHaveTextContent('linux-box')

    // When w-2 disconnects, switcher hides and catalogWorkerId falls back to w-1.
    accountStore.forgetWorker('w-2')
    expect(screen.queryByTestId('launch-defaults-catalog-worker-trigger')).toBeNull()
    const newTabsRow = screen.getByTestId('launch-defaults-newTabs')
    fireEvent.click(within(newTabsRow).getByTestId('launcher-model-picker-trigger'))
    expect(await screen.findByText('Codex')).toBeInTheDocument()
  })

  it('keeps all pill groups enabled, focused, and undimmed while a pill save is in flight', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.5', permission: DefaultPermission.SMART },
      openedByAgents: { permission: DefaultPermission.SMART },
      newAutomations: { permission: DefaultPermission.SMART },
    }, 'chg-40')

    let resolveSave!: (resp: ReturnType<typeof create<typeof SetLaunchDefaultsResponseSchema>>) => void
    vi.mocked(workerPrivate.setLaunchDefaults).mockImplementationOnce(() => new Promise((resolve) => {
      resolveSave = resolve
    }))

    render(() => <LaunchDefaults />)
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalled())

    const newTabsRow = screen.getByTestId('launch-defaults-newTabs')
    const openedRow = screen.getByTestId('launch-defaults-openedByAgents')
    const autoRow = screen.getByTestId('launch-defaults-newAutomations')

    const bypassRadio = within(newTabsRow).getByRole('radio', { name: 'Bypass' })
    fireEvent.click(bypassRadio)

    // Selection updates immediately while the RPC is still pending, without dimming or disabling any row.
    expect(bypassRadio).toHaveAttribute('aria-checked', 'true')
    expect(document.activeElement).toBe(bypassRadio)
    for (const row of [newTabsRow, openedRow, autoRow]) {
      const group = within(row).getByRole('radiogroup')
      expect(group).not.toHaveClass(pillStyles.pillGroupDisabled)
      for (const radio of within(group).getAllByRole('radio'))
        expect(radio).toBeEnabled()
      expect(within(row).getByTestId('launcher-model-picker-trigger')).toBeEnabled()
    }

    resolveSave(create(SetLaunchDefaultsResponseSchema, {
      changeId: 'chg-41',
      defaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, { provider: AgentProvider.CODEX, model: 'gpt-5.5', permission: DefaultPermission.BYPASS }),
        openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
      }),
    }))

    await waitFor(() => expect(accountStore.launchDefaultsChangeId()).toBe('chg-41'))
    expect(bypassRadio).toHaveAttribute('aria-checked', 'true')
    expect(document.activeElement).toBe(bypassRadio)
  })

  it('serializes and coalesces rapid clicks across pill groups without reverting in-flight selections', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { permission: DefaultPermission.SMART },
      openedByAgents: { permission: DefaultPermission.SMART },
      newAutomations: { permission: DefaultPermission.SMART },
    }, 'chg-50')

    const resolvers: Array<(resp: ReturnType<typeof create<typeof SetLaunchDefaultsResponseSchema>>) => void> = []
    vi.mocked(workerPrivate.setLaunchDefaults).mockImplementation(() => new Promise((resolve) => {
      resolvers.push(resolve)
    }))

    render(() => <LaunchDefaults />)
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalled())

    const newTabsRow = screen.getByTestId('launch-defaults-newTabs')
    const openedRow = screen.getByTestId('launch-defaults-openedByAgents')
    const autoRow = screen.getByTestId('launch-defaults-newAutomations')

    // Click 1 starts RPC #1 for newTabs = BYPASS.
    fireEvent.click(within(newTabsRow).getByRole('radio', { name: 'Bypass' }))
    expect(workerPrivate.setLaunchDefaults).toHaveBeenCalledTimes(1)

    // Rapid follow-up clicks while RPC #1 is still in flight: same row + both other rows.
    fireEvent.click(within(openedRow).getByRole('radio', { name: 'Bypass' }))
    fireEvent.click(within(autoRow).getByRole('radio', { name: 'Agent’s Default' }))
    fireEvent.click(within(newTabsRow).getByRole('radio', { name: 'Agent’s Default' }))

    // Second RPC must wait until RPC #1 settles so expectedChangeId stays serialized.
    expect(workerPrivate.setLaunchDefaults).toHaveBeenCalledTimes(1)
    expect(within(newTabsRow).getByRole('radio', { name: 'Agent’s Default' })).toHaveAttribute('aria-checked', 'true')
    expect(within(openedRow).getByRole('radio', { name: 'Bypass' })).toHaveAttribute('aria-checked', 'true')
    expect(within(autoRow).getByRole('radio', { name: 'Agent’s Default' })).toHaveAttribute('aria-checked', 'true')

    // Resolve RPC #1 with stale Bypass for newTabs — UI must NOT snap newTabs back to Bypass.
    resolvers[0]!(create(SetLaunchDefaultsResponseSchema, {
      changeId: 'chg-51',
      defaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, { permission: DefaultPermission.BYPASS }),
        openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
      }),
    }))

    await waitFor(() => expect(workerPrivate.setLaunchDefaults).toHaveBeenCalledTimes(2))
    expect(within(newTabsRow).getByRole('radio', { name: 'Agent’s Default' })).toHaveAttribute('aria-checked', 'true')
    expect(within(openedRow).getByRole('radio', { name: 'Bypass' })).toHaveAttribute('aria-checked', 'true')
    expect(within(autoRow).getByRole('radio', { name: 'Agent’s Default' })).toHaveAttribute('aria-checked', 'true')

    expect(workerPrivate.setLaunchDefaults).toHaveBeenNthCalledWith(2, 'w-1', expect.objectContaining({
      expectedChangeId: 'chg-51',
      defaults: {
        newTabs: expect.objectContaining({ permission: DefaultPermission.AGENT_DEFAULT }),
        openedByAgents: expect.objectContaining({ permission: DefaultPermission.BYPASS }),
        newAutomations: expect.objectContaining({ permission: DefaultPermission.AGENT_DEFAULT }),
      },
    }))

    resolvers[1]!(create(SetLaunchDefaultsResponseSchema, {
      changeId: 'chg-52',
      defaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, { permission: DefaultPermission.AGENT_DEFAULT }),
        openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.BYPASS }),
        newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.AGENT_DEFAULT }),
      }),
    }))

    await waitFor(() => expect(accountStore.launchDefaultsChangeId()).toBe('chg-52'))
    expect(within(newTabsRow).getByRole('radio', { name: 'Agent’s Default' })).toHaveAttribute('aria-checked', 'true')
    expect(within(openedRow).getByRole('radio', { name: 'Bypass' })).toHaveAttribute('aria-checked', 'true')
    expect(within(autoRow).getByRole('radio', { name: 'Agent’s Default' })).toHaveAttribute('aria-checked', 'true')
  })

  it('rolls back only the failed edit while still flushing a queued edit on another row', async () => {
    setWorkerLevel('w-1', AccountStoreStatus.READY, {
      newTabs: { permission: DefaultPermission.SMART },
      openedByAgents: { permission: DefaultPermission.SMART },
      newAutomations: { permission: DefaultPermission.SMART },
    }, 'chg-60')

    let rejectFirst!: (err: Error) => void
    let resolveSecond!: (resp: ReturnType<typeof create<typeof SetLaunchDefaultsResponseSchema>>) => void
    vi.mocked(workerPrivate.setLaunchDefaults)
      .mockImplementationOnce(() => new Promise((_, reject) => {
        rejectFirst = reject
      }))
      .mockImplementationOnce(() => new Promise((resolve) => {
        resolveSecond = resolve
      }))

    render(() => <LaunchDefaults />)
    await waitFor(() => expect(workerAgent.listAvailableProviders).toHaveBeenCalled())

    const newTabsRow = screen.getByTestId('launch-defaults-newTabs')
    const openedRow = screen.getByTestId('launch-defaults-openedByAgents')

    fireEvent.click(within(newTabsRow).getByRole('radio', { name: 'Bypass' }))
    fireEvent.click(within(openedRow).getByRole('radio', { name: 'Bypass' }))

    rejectFirst(new Error('temporary conflict'))

    await waitFor(() => expect(showWarnToast).toHaveBeenCalledWith('temporary conflict'))
    await waitFor(() => expect(workerPrivate.setLaunchDefaults).toHaveBeenCalledTimes(2))
    expect(within(newTabsRow).getByRole('radio', { name: 'Smart' })).toHaveAttribute('aria-checked', 'true')
    expect(within(openedRow).getByRole('radio', { name: 'Bypass' })).toHaveAttribute('aria-checked', 'true')
    expect(workerPrivate.setLaunchDefaults).toHaveBeenNthCalledWith(2, 'w-1', expect.objectContaining({
      expectedChangeId: 'chg-60',
      defaults: {
        openedByAgents: expect.objectContaining({ permission: DefaultPermission.BYPASS }),
      },
    }))

    resolveSecond(create(SetLaunchDefaultsResponseSchema, {
      changeId: 'chg-61',
      defaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.BYPASS }),
        newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
      }),
    }))

    await waitFor(() => expect(accountStore.launchDefaultsChangeId()).toBe('chg-61'))
    expect(within(openedRow).getByRole('radio', { name: 'Bypass' })).toHaveAttribute('aria-checked', 'true')
  })
})
