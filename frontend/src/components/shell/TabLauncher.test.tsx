// @vitest-environment jsdom
import type { NewTabTarget } from './AppShellDialogs'
import type { TabCreationOrigin } from './useTabCreation'
import type { DraftTab, LaunchMode } from '~/stores/draftTabs.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerAgent, workerComputer, workerGit, workerTerminal } from '~/api/workerRpc'
import { usePreferences } from '~/context/PreferencesContext'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AccountStoreLevelSchema, AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { AgentActivityState, AgentProvider, AgentStatus, AvailableAgentProviderSchema, AvailableOptionGroupSchema, AvailableOptionSchema, DefaultPermission, LaunchDefaultSchema, LaunchDefaultsSchema, ListAgentsResponseSchema, ListAvailableProvidersResponseSchema, PermissionPresetKind, RefreshProviderOptionCatalogResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerAvailabilitySchema, ComputerPolicyMode, ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { GetGitFileStatusResponseSchema, GetGitInfoResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { ListAvailableShellsResponseSchema, ListTerminalsResponseSchema, OpenTerminalRequestSchema, OpenTerminalResponseSchema } from '~/generated/proto/leapmux/v1/terminal_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { ChannelError } from '~/lib/channelError'
import { formatShortcut } from '~/lib/shortcuts/display'
import { accountStore } from '~/stores/accountStore.store'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createClosedTabStore } from '~/stores/closedTabs.store'
import { deserializeDraftTabs, serializeDraftTabs } from '~/stores/draftTabs.persistence'
import { createDraftTabStore, isDraftDirty, newDraft } from '~/stores/draftTabs.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { srOnly } from '~/styles/shared.css'
import { settle } from '~/test-support/async'
import { testAttachment } from '~/test-support/attachments'
import { withTestLayoutBridge } from '~/test-support/layoutBridge'
import { menuOptionLabels, pickMenuValue } from '~/test-support/menu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { availableProvidersResponse } from '~/test-support/workerRpcMocks'
import { draftGreeting, draftGreetings } from './draftGreeting'
import { LauncherFullViewOverlay } from './LauncherFullViewOverlay'
import { formatLauncherSendHint, formatTerminalCommandHint } from './launcherHelpers'
import { isCrampedTile, TabLauncher } from './TabLauncher'
import * as launcherCss from './TabLauncher.css'
import { useLauncher } from './useLauncher'
import * as UserMenuState from './UserMenuState'

async function waitForPromptEditor(): Promise<HTMLElement> {
  let el: HTMLElement | null = null
  await waitFor(() => {
    el = document.querySelector<HTMLElement>('[data-testid="launcher-editor"] .ProseMirror')
    expect(el).not.toBeNull()
  })
  await settle()
  return el!
}

const workerOs = vi.hoisted(() => new Map<string, string>())
vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    fetchWorkerInfo: vi.fn(),
    workerInfo: vi.fn(),
    getOs: (id: string) => workerOs.get(id),
    getHomeDir: () => undefined,
    getName: (id: string) => id,
    getAppearance: () => null,
  },
  shouldPrefetchOnline: () => false,
  resetOnlinePrefetch: vi.fn(),
}))

afterEach(() => {
  cleanup()
  workerOs.clear()
})

function setup(mode: LaunchMode, registry = true, initialTabs: Tab[] = [], parentTabId?: string, online = true, targetSeed?: Pick<NewTabTarget, 'workerId' | 'workingDir' | 'shellStartDir'> & { forkId?: string, initialPrompt?: string }, multiTile = false) {
  const [ready, setReady] = createSignal(true)
  const [visible, setVisible] = createSignal(true)
  const stores = createTestTabStores('ws-test')
  const tileId = stores.layoutStore.firstLeafIdFor('ws-test')!
  const layout = multiTile
    ? {
        ...stores.layoutStore,
        tileOrderFor: (workspaceId: string) => workspaceId === 'ws-test'
          ? [tileId, 'second-tile']
          : stores.layoutStore.tileOrderFor(workspaceId),
      }
    : stores.layoutStore
  const [tabs, setTabs] = createSignal(initialTabs)
  const view = {
    ...stores.view,
    forWorkspace: initialTabs.length ? tabs : stores.view.forWorkspace,
    getAgentTab: initialTabs.length
      ? (id: string) => tabs().find((tab): tab is AgentTab => tab.id === id && tab.type === TabType.AGENT)
      : stores.view.getAgentTab,
  }
  const openChildFile = vi.fn()
  const onDraftClosed = vi.fn()
  const closedTabs = createClosedTabStore()
  const repoGitStore = createRepoGitStore()
  const drafts = createDraftTabStore()
  const browser = vi.fn(async (_draft: DraftTab, _origin: TabCreationOrigin) => true)
  const computer = vi.fn(async (_draft: DraftTab, _origin: TabCreationOrigin) => true)
  const launcher = useLauncher({
    metadata: stores.metadata,
    drafts,
    view,
    selection: stores.selection,
    layout,
    activeWorkspace: () => 'ws-test',
    writable: () => true,
    ready,
    retry: vi.fn(),
    creation: createTestTabCreation(stores),
    browser,
    computer,
    selectWorkspace: vi.fn(),
    selectTab: vi.fn(),
    openChildFile,
    onDraftClosed,
    closedTabs,
    pins: createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: repoGitStore,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    }),
  })
  const seed = {
    mode,
    tileId,
    workspaceId: 'ws-test',
    workerId: 'host',
    workingDir: '/checkout',
    parentTabId,
    ...targetSeed,
    exact: targetSeed?.workingDir !== undefined,
  }
  const draft = mode === 'agent' && !parentTabId && !seed.forkId
    ? drafts.empty(seed)
    : drafts.openDraft(seed)
  const [workers, setWorkers] = createSignal((online
    ? ['host', 'network', 'offline']
    : []).map(id => create(WorkerSchema, { id, online: id !== 'offline' })))
  const target = {
    workers,
    sshGatewayWorkers: () => [],
    loaded: () => true,
    error: () => null,
    refetch: vi.fn(),
    openRegisterWorker: vi.fn(),
    openConnectSsh: vi.fn(),
  }
  let capturedPrefs: ReturnType<typeof usePreferences> | undefined
  const PrefsProbe = () => {
    capturedPrefs = usePreferences()
    return null
  }
  const panel = () => (
    <>
      <PrefsProbe />
      <div data-testid="tab-bar" data-tab-bar-tile-id={tileId}>
        <button type="button" role="tab" aria-selected="true">File</button>
        <button type="button" data-testid="new-tab-button">New Tab</button>
      </div>
      <Show when={visible() && (drafts.selected(tileId) ?? drafts.get(draft.id))} keyed>
        {active => <TabLauncher draft={active} launcher={launcher} view={view} repoGitStore={repoGitStore} activity={() => undefined} />}
      </Show>
      <LauncherFullViewOverlay launcher={launcher} view={view} repoGitStore={repoGitStore} activity={() => undefined} />
    </>
  )
  render(withPreferences(() => registry
    ? <WorkerRegistryProvider registry={target}>{panel()}</WorkerRegistryProvider>
    : panel()))
  return {
    draft,
    setReady,
    setVisible,
    drafts,
    closedTabs,
    browser,
    computer,
    launcher,
    tileId,
    openChildFile,
    onDraftClosed,
    setTabs,
    setWorkers,
    workers,
    refetch: target.refetch,
    get prefs() {
      return capturedPrefs!
    },
  }
}

describe('launcher lifetime', () => {
  it('takes focus from the closing workspace menu before the prompt is ready', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    const { getByText } = render(() => (
      <>
        <button type="button">Workspace</button>
        <div popover="auto">
          <button type="button">New Agent</button>
        </div>
      </>
    ))
    const item = getByText('New Agent')
    item.parentElement!.showPopover()
    const { drafts, tileId } = setup('agent')
    await waitForPromptEditor()
    item.focus()
    drafts.openDraft({
      mode: 'agent',
      workspaceId: 'ws-test',
      tileId,
      workerId: 'host',
      workingDir: '/checkout',
    })
    await Promise.resolve()
    if (document.activeElement === item)
      getByText('Workspace').focus()
    expect(await waitForPromptEditor()).toHaveFocus()
  }))

  it('focuses the terminal initial command input when configuration opens', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      shells: ['/bin/sh'],
      defaultShell: '/bin/sh',
    } as never)
    setup('terminal')
    await waitFor(() => expect(screen.getByTestId('launch-terminal')).toBeEnabled())
    await waitFor(() => expect(screen.getByTestId('terminal-initial-command')).toHaveFocus())
  }))

  it('focuses the worker selector instead of initial command when Terminal opens without a working directory', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      shells: ['/bin/sh'],
      defaultShell: '/bin/sh',
    } as never)
    setup('terminal', true, [], undefined, true, {
      workerId: 'host',
      workingDir: '',
    })
    const workerTrigger = await screen.findByTestId('worker-select-menu-trigger')
    await waitFor(() => expect(workerTrigger).toHaveFocus())
  }))

  it('submits the checkout and separate shell starting folder after an exact Worker reconnects', () => withTestLayoutBridge(async (harness) => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      shells: ['/bin/sh'],
      defaultShell: '/bin/sh',
    } as never)
    using _list = vi.spyOn(workerTerminal, 'listTerminals').mockResolvedValue(create(ListTerminalsResponseSchema))
    const publisher = createCanonicalTabPublisher(harness)
    using open = vi.spyOn(workerTerminal, 'openTerminal').mockImplementation(async (workerId, request) => {
      const target = create(OpenTerminalRequestSchema, request).target
      if (target.case !== 'creation')
        throw new Error('Expected ordinary Terminal creation.')
      return create(OpenTerminalResponseSchema, {
        terminalId: target.value.tabId,
        publication: publisher.publishCreation(TabType.TERMINAL, workerId, target.value),
      })
    })
    const { draft, setWorkers } = setup('terminal', true, [], undefined, false, {
      workerId: 'host',
      workingDir: '/checkout',
      shellStartDir: '/checkout/subfolder',
    })
    expect(draft.forms.terminal).toMatchObject({
      workerId: 'host',
      workingDir: '/checkout',
      shellStartDir: '/checkout/subfolder',
    })
    expect(open).not.toHaveBeenCalled()
    setWorkers([
      create(WorkerSchema, { id: 'host', online: true }),
    ])
    const launch = await screen.findByRole('button', { name: 'Open Terminal' })
    await waitFor(() => expect(launch).toBeEnabled())
    fireEvent.submit(launch.closest('form')!)
    await waitFor(() => expect(open).toHaveBeenCalledExactlyOnceWith('host', expect.objectContaining({
      workingDir: '/checkout',
      shellStartDir: '/checkout/subfolder',
    }), expect.anything()))
  }))

  it('focuses an available Worker setup action when no Worker is online', () => withTestLayoutBridge(async () => {
    setup('terminal', true, [], undefined, false)
    await waitFor(() => expect(screen.getByTestId('worker-setup-register-worker')).toHaveFocus())
  }))

  it('opens File at top level using the seeded Worker after explicit correction', () => withTestLayoutBridge(async () => {
    const original = {
      type: TabType.TERMINAL,
      id: 'parent',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
    } as const
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue(create(GetGitInfoResponseSchema))
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    const { openChildFile, setTabs, tileId } = setup('agent', true, [original], original.id)
    setTabs([])
    await settle()
    fireEvent.click(screen.getByRole('radio', { name: 'File' }))
    const action = await screen.findByTestId('file-launch-action')
    expect(action).toBeDisabled()
    fireEvent.click(screen.getByRole('radio', { name: 'Top-level' }))
    await waitFor(() => expect(action).toBeEnabled())
    fireEvent.click(action)
    expect(openChildFile).toHaveBeenCalledExactlyOnceWith({
      tileId,
      workspaceId: 'ws-test',
      parentTabId: null,
      workerId: 'host',
      workingDir: '/checkout',
    })
  }))

  it('corrects a moved parent in the File launcher and uses the replacement’s Worker and directory', () => withTestLayoutBridge(async () => {
    const original = {
      type: TabType.TERMINAL,
      id: 'parent',
      title: 'Original',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
    } as const
    const replacement = {
      ...original,
      id: 'replacement',
      title: 'Replacement',
      workerId: 'network',
      workingDir: '/replacement',
    }
    const { openChildFile, setTabs, launcher, draft } = setup('agent', true, [original, replacement], original.id)
    expect(screen.queryByRole('radio', { name: 'Browser' })).not.toBeInTheDocument()
    launcher.changeMode(draft, 'browser')
    expect(draft.mode).toBe('agent')
    fireEvent.click(screen.getByRole('radio', { name: 'File' }))
    expect(openChildFile).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ workerId: 'host', workingDir: '/checkout', parentTabId: original.id }))

    openChildFile.mockClear()
    setTabs([replacement])
    await settle()
    fireEvent.click(screen.getByRole('radio', { name: 'File' }))
    expect(openChildFile).not.toHaveBeenCalled()
    expect(await screen.findByTestId('file-launch-action')).toBeDisabled()
    expect(screen.getByRole('status')).toHaveTextContent('The selected parent is unavailable.')
    fireEvent.click(screen.getByRole('button', { name: 'Choose Parent Tab' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Replacement/ }))
    const open = screen.getByRole('button', { name: 'Open File' })
    await waitFor(() => expect(open).toBeEnabled())
    fireEvent.click(open)
    expect(openChildFile).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ workerId: 'network', workingDir: '/replacement', parentTabId: replacement.id }))
  }))

  it.each([
    { mode: 'agent', mounted: true },
    { mode: 'terminal', mounted: true },
    { mode: 'agent', mounted: false },
    { mode: 'terminal', mounted: false },
  ] as const)('keeps the $mode child placement unresolved through mode changes (mounted $mounted)', ({ mode, mounted }) => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      shells: ['/bin/sh'],
      defaultShell: '/bin/sh',
    } as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    const parent = {
      type: TabType.TERMINAL,
      id: 'parent',
      title: 'Original',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
    } as const
    const { setTabs, launcher, drafts, draft } = setup(mode, true, [parent])
    drafts.edit(draft.id, { optionsOpen: true }, false)
    await waitFor(() => expect(screen.getByTestId(`launch-${mode}`)).toBeEnabled())
    fireEvent.click(screen.getByRole('radio', { name: 'Child tab' }))
    fireEvent.click(screen.getByRole('button', { name: 'Choose Parent Tab' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Original/ }))
    await waitFor(() => expect(screen.getByTestId(`launch-${mode}`)).toBeEnabled())
    if (!mounted)
      launcher.changeMode(draft, 'browser')
    setTabs([])
    if (!mounted) {
      launcher.changeMode(draft, mode)
      drafts.edit(draft.id, { optionsOpen: true }, false)
    }
    expect(screen.getByText('The selected parent is unavailable. Choose another tab.')).toBeInTheDocument()
    expect(screen.getByTestId(`launch-${mode}`)).toBeDisabled()

    launcher.changeMode(draft, 'browser')
    setTabs([parent])
    launcher.changeMode(draft, mode)
    drafts.edit(draft.id, { optionsOpen: true }, false)
    expect(screen.getByRole('radio', { name: 'Child tab' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByText('The selected parent is unavailable. Choose another tab.')).toBeInTheDocument()
    expect(screen.getByTestId(`launch-${mode}`)).toBeDisabled()

    fireEvent.click(screen.getByRole('radio', { name: 'Top-level' }))
    await waitFor(() => expect(screen.getByTestId(`launch-${mode}`)).toBeEnabled())
  }))

  it('restores the Fork parent after remount and submits top-level after explicit correction', () => withTestLayoutBridge(async () => {
    const source = {
      type: TabType.AGENT,
      id: 'source',
      title: 'Source agent',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
      agentProvider: AgentProvider.CODEX,
      agentStatus: AgentStatus.ACTIVE,
    } as const
    const alternate = {
      type: TabType.TERMINAL,
      id: 'alternate',
      title: 'Alternate shell',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
    } as const
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    using _source = vi.spyOn(workerAgent, 'listAgents').mockResolvedValue(create(ListAgentsResponseSchema, {
      agents: [
        {
          id: source.id,
          workerId: source.workerId,
          agentProvider: source.agentProvider,
          status: source.agentStatus,
          activityState: AgentActivityState.IDLE,
          supportsFork: true,
        },
      ],
    }))
    using openAgent = vi.spyOn(workerAgent, 'openAgent').mockRejectedValue(new Error('No agent needed for the placement assertion'))
    const { draft, drafts, setVisible } = setup('agent', true, [source, alternate], undefined, true, { forkId: source.id })
    drafts.edit(draft.id, { optionsOpen: true }, false)
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    fireEvent.click(screen.getByRole('radio', { name: 'Child tab' }))
    fireEvent.click(screen.getByRole('button', { name: 'Parent tab, Source agent' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Alternate shell/ }))

    setVisible(false)
    setVisible(true)
    expect(screen.getByRole('radio', { name: 'Child tab' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('button', { name: 'Parent tab, Alternate shell' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('radio', { name: 'Top-level' }))
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    fireEvent.click(screen.getByTestId('launch-agent'))
    await waitFor(() => expect(openAgent).toHaveBeenCalledOnce())
    expect(openAgent.mock.calls[0]?.[1]).toMatchObject({
      creation: {
        placement: { parentTabId: '' },
      },
    })
  }))

  it('ignores account launch defaults on a fork draft', () => withTestLayoutBridge(async () => {
    accountStore.applyLevel('host', create(AccountStoreLevelSchema, {
      status: AccountStoreStatus.READY,
      launchDefaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          model: 'opus',
          effort: 'high',
          permission: DefaultPermission.BYPASS,
        }),
      }),
    }))
    try {
      const source = {
        id: 'source-agent-fork',
        type: TabType.AGENT,
        workspaceId: 'ws-test',
        parentTabId: '',
        workerId: 'host',
        title: 'Source agent',
        agentProvider: AgentProvider.CLAUDE_CODE,
        agentStatus: AgentStatus.ACTIVE,
        workingDir: '/repo',
      } as const
      const effortGroup = create(AvailableOptionGroupSchema, {
        id: 'effort',
        label: 'Effort',
        mutable: true,
        currentValue: 'medium',
        defaultValue: 'medium',
        options: [
          create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
          create(AvailableOptionSchema, { id: 'high', name: 'High' }),
        ],
      })
      using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
      using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(create(ListAvailableProvidersResponseSchema, {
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
                  create(AvailableOptionSchema, { id: 'sonnet', name: 'Sonnet', subGroups: [effortGroup] }),
                  create(AvailableOptionSchema, { id: 'opus', name: 'Opus', subGroups: [effortGroup] }),
                ],
              }),
              effortGroup,
              create(AvailableOptionGroupSchema, {
                id: 'permissionMode',
                label: 'Mode',
                mutable: true,
                currentValue: 'default',
                defaultValue: 'default',
                options: [
                  create(AvailableOptionSchema, { id: 'default', name: 'Default' }),
                  create(AvailableOptionSchema, { id: 'bypass', name: 'Bypass' }),
                ],
              }),
            ],
            permissionPresets: [{ kind: PermissionPresetKind.BYPASS, options: { permissionMode: 'bypass' } }],
          }),
          create(AvailableAgentProviderSchema, { provider: AgentProvider.CODEX }),
        ],
      }))
      using _source = vi.spyOn(workerAgent, 'listAgents').mockResolvedValue(create(ListAgentsResponseSchema, {
        agents: [{
          id: source.id,
          workerId: source.workerId,
          agentProvider: source.agentProvider,
          status: source.agentStatus,
          activityState: AgentActivityState.IDLE,
          supportsFork: true,
        }],
      }))
      using openAgent = vi.spyOn(workerAgent, 'openAgent').mockRejectedValue(new Error('captured'))
      setup('agent', true, [source], undefined, true, { forkId: source.id })
      await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
      expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Sonnet')
      expect(screen.getByTestId('launcher-model-picker-trigger')).not.toHaveTextContent('Opus')
      expect(screen.getByTestId('launcher-effort-trigger')).toHaveTextContent('Medium')
      expect(screen.getByTestId('launcher-effort-trigger')).not.toHaveTextContent('High')
      expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Default')
      expect(screen.getByTestId('launcher-mode-trigger')).not.toHaveTextContent('Bypass')
      fireEvent.click(screen.getByTestId('launch-agent'))
      await waitFor(() => expect(openAgent).toHaveBeenCalledOnce())
      expect(openAgent.mock.calls[0]?.[1]?.launch?.agentProvider).toBe(AgentProvider.CLAUDE_CODE)
      expect(openAgent.mock.calls[0]?.[1]?.launch?.options).toEqual({})
    }
    finally {
      accountStore.clear()
    }
  }))

  it('omits launch defaults while resuming a session in TabLauncher', () => withTestLayoutBridge(async () => {
    accountStore.applyLevel('host', create(AccountStoreLevelSchema, {
      status: AccountStoreStatus.READY,
      position: 1n,
      launchDefaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          model: 'opus',
          effort: 'high',
          permission: DefaultPermission.BYPASS,
        }),
      }),
    }))
    try {
      const effortGroup = create(AvailableOptionGroupSchema, {
        id: 'effort',
        label: 'Effort',
        mutable: true,
        currentValue: 'medium',
        defaultValue: 'medium',
        options: [
          create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
          create(AvailableOptionSchema, { id: 'high', name: 'High' }),
        ],
      })
      using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
      using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(create(ListAvailableProvidersResponseSchema, {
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
                  create(AvailableOptionSchema, { id: 'sonnet', name: 'Sonnet', subGroups: [effortGroup] }),
                  create(AvailableOptionSchema, { id: 'opus', name: 'Opus', subGroups: [effortGroup] }),
                ],
              }),
              effortGroup,
              create(AvailableOptionGroupSchema, {
                id: 'permissionMode',
                label: 'Mode',
                mutable: true,
                currentValue: 'default',
                defaultValue: 'default',
                options: [
                  create(AvailableOptionSchema, { id: 'default', name: 'Default' }),
                  create(AvailableOptionSchema, { id: 'bypass', name: 'Bypass' }),
                ],
              }),
            ],
            permissionPresets: [{ kind: PermissionPresetKind.BYPASS, options: { permissionMode: 'bypass' } }],
          }),
        ],
      }))
      const { draft, drafts } = setup('agent')
      drafts.edit(draft.id, { workingDir: '/repo', directoryChoice: 'selected', resume: 'sess-resume-1' })
      await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
      expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Sonnet')
      expect(screen.getByTestId('launcher-model-picker-trigger')).not.toHaveTextContent('Opus')
      expect(screen.getByTestId('launcher-effort-trigger')).toHaveTextContent('Medium')
      expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Default')
    }
    finally {
      accountStore.clear()
    }
  }))

  it('starts an agent in a scratch folder that the user chose in the mode Terminal', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(create(ListAvailableProvidersResponseSchema, {
      providers: [create(AvailableAgentProviderSchema, {
        provider: AgentProvider.CLAUDE_CODE,
        supportsAdditionalDirs: true,
        supportsAdditionalDirsOnResume: true,
      })],
    }))
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({ shells: ['/bin/sh'], defaultShell: '/bin/sh' } as never)
    using openAgent = vi.spyOn(workerAgent, 'openAgent').mockRejectedValue(new Error('captured'))
    const { draft, drafts } = setup('agent')
    drafts.edit(draft.id, { workingDir: '/checkout', directoryChoice: 'selected', additionalDirs: ['/srv/lib'], resume: 'session-1' })

    fireEvent.click(screen.getByRole('radio', { name: 'Terminal' }))
    await settle()
    fireEvent.click(screen.getByTestId('launcher-scratch'))
    fireEvent.click(screen.getByRole('radio', { name: 'Agent' }))
    await settle()
    expect(screen.getByTestId('launcher-scratch')).toHaveAttribute('aria-pressed', 'true')

    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    fireEvent.click(screen.getByTestId('launch-agent'))
    await waitFor(() => expect(openAgent).toHaveBeenCalledOnce())
    const request = openAgent.mock.calls[0]![1]
    expect(request.launch).toMatchObject({ scratch: true, workingDir: '', additionalDirs: [] })
    expect(request.sessionSource?.case).toBeUndefined()
    expect(request.launch?.gitSetup).toBeUndefined()
  }))

  it('keeps an explicit same-host route and raw URL across mode changes', () => withTestLayoutBridge(async () => {
    const { drafts, draft, launcher } = setup('agent')
    drafts.edit(draft.id, { prompt: 'Keep these edits' })
    launcher.changeMode(draft, 'browser')
    await screen.findByTestId('new-browser-tab-network-trigger')
    pickMenuValue('new-browser-tab-network', 'host')
    fireEvent.input(screen.getByLabelText('URL'), {
      target: { value: ' 5173 ' },
    })

    launcher.changeMode(draft, 'agent')
    launcher.changeMode(draft, 'browser')
    expect(await screen.findByLabelText('URL')).toHaveValue(' 5173 ')
    pickMenuValue('new-browser-tab-host', 'network')
    expect(screen.getByTestId('new-browser-tab-network-trigger')).toHaveTextContent('host')
    expect(draft.forms.browser.networkWorkerId).toBe('host')
  }))

  it('shows, restores, and dismisses an inline Restore chip on empty drafts backed by closedTabs', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      shells: ['/bin/sh'],
      defaultShell: '/bin/sh',
    } as never)
    const { drafts, closedTabs, tileId } = setup('terminal')
    const saved = newDraft({
      workspaceId: 'ws-test',
      tileId,
      workerId: 'host',
      workingDir: '/saved-checkout',
      mode: 'terminal',
    }, drafts.generation())
    saved.forms.terminal.initialCommand = 'git status'

    closedTabs.push({
      workspaceId: 'ws-test',
      label: 'git status',
      items: [
        { kind: 'draft', label: 'git status', draft: saved },
      ],
    })

    const restoreBtn = await screen.findByTestId('launcher-restore-draft-action')
    expect(restoreBtn).toHaveTextContent('Restore')
    expect(restoreBtn).toHaveTextContent('git status')
    fireEvent.click(restoreBtn)
    await waitFor(() => expect(screen.getByTestId('terminal-initial-command')).toHaveValue('git status'))
    expect(screen.queryByTestId('launcher-restore-draft')).not.toBeInTheDocument()

    // Dismissing hides the chip and removes the saved draft from closedTabs.
    drafts.editForm(drafts.selected(tileId)!.id, 'terminal', { initialCommand: '' })
    closedTabs.push({
      workspaceId: 'ws-test',
      label: 'git status',
      items: [
        { kind: 'draft', label: 'git status', draft: saved },
      ],
    })
    const dismissBtn = await screen.findByTestId('launcher-restore-draft-dismiss')
    fireEvent.click(dismissBtn)
    expect(screen.queryByTestId('launcher-restore-draft')).not.toBeInTheDocument()
    expect(closedTabs.forWorkspace('ws-test')).toHaveLength(0)
  }))

  it('restores saved Agent prompt and attachments into a mounted targeted Agent draft via the inline Restore chip', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
    const { draft, drafts, closedTabs, tileId } = setup('agent', true, [], undefined, true, {
      workerId: 'host',
      workingDir: '/targeted',
    })
    drafts.editForm(draft.id, 'agent', { directoryChoice: 'selected' })
    const editor = await waitForPromptEditor()

    const attachment = testAttachment({ filename: 'wireframe.png', mimeType: 'image/png' })
    const saved = newDraft({
      workspaceId: 'ws-test',
      tileId,
      workerId: 'host',
      workingDir: '/other-repo',
      mode: 'agent',
    }, drafts.generation())
    saved.forms.agent.prompt = 'Check the wireframe'
    saved.forms.agent.attachments = [
      {
        id: attachment.id,
        filename: attachment.filename,
        mimeType: attachment.mimeType,
        size: attachment.size,
      },
    ]
    closedTabs.push({
      workspaceId: 'ws-test',
      label: 'Check the wireframe',
      items: [
        {
          kind: 'draft',
          label: 'Check the wireframe',
          draft: saved,
          attachments: [attachment],
        },
      ],
    })

    const restoreBtn = await screen.findByTestId('launcher-restore-draft-action')
    expect(restoreBtn).toHaveTextContent('Check the wireframe')
    fireEvent.click(restoreBtn)

    await waitFor(() => expect(editor.textContent).toContain('Check the wireframe'))
    await waitFor(() => expect(screen.getByText('wireframe.png')).toBeInTheDocument())
    expect(draft.forms.agent.workingDir).toBe('/targeted')
    expect(screen.queryByTestId('launcher-restore-draft')).not.toBeInTheDocument()
  }))

  it('checks workspace access before retrying a frozen launch', () => withTestLayoutBridge(async () => {
    const { draft, drafts, setReady } = setup('agent')
    setReady(false)
    const send = vi.fn(async () => true)
    drafts.originFor(draft).onPrepared('pending', TabType.AGENT, 'host', send)
    drafts.fail(draft.id, 'retry', false)
    const retry = await screen.findByRole('button', { name: 'Retry Same Launch' })
    expect(retry).toBeDisabled()
    fireEvent.click(retry)
    expect(send).not.toHaveBeenCalled()
    setReady(true)
    fireEvent.click(retry)
    expect(send).toHaveBeenCalledOnce()
    expect(retry).toBeDisabled()
  }))

  it('closes an edited explicit draft immediately on Escape and records it via onDraftClosed', () => withTestLayoutBridge(async () => {
    const { draft, drafts, onDraftClosed } = setup('agent')
    drafts.promote(draft.id)
    drafts.edit(draft.id, { prompt: 'Unsaved prompt' })
    const input = await waitForPromptEditor()
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    input.dispatchEvent(escape)
    expect(drafts.get(draft.id)).toBeUndefined()
    expect(onDraftClosed).toHaveBeenCalledOnce()
    expect(onDraftClosed.mock.calls[0]![0]).toMatchObject({
      id: draft.id,
      forms: expect.objectContaining({
        agent: expect.objectContaining({
          prompt: expect.stringContaining('Unsaved prompt'),
        }),
      }),
    })
    expect(escape.defaultPrevented).toBe(true)
  }))

  it.each([false, true])('returns focus to the File tab after keyboard close with edits %s', dirty => withTestLayoutBridge(async () => {
    const { draft, drafts } = setup('agent')
    drafts.promote(draft.id)
    const prompt = await waitForPromptEditor()
    expect(screen.getByRole('textbox', { name: 'Agent prompt' })).toBe(prompt)
    if (dirty)
      drafts.edit(draft.id, { prompt: 'Draft prompt' })
    prompt.focus()

    fireEvent.keyDown(prompt, { key: 'Escape' })

    await waitFor(() => expect(screen.getByRole('tab', { name: 'File' })).toHaveFocus())
    expect(screen.queryByTestId('tab-launcher')).toBeNull()
  }))

  it('describes and retries distinct pending Agent and Terminal targets', () => withTestLayoutBridge(async () => {
    const { draft: visible, drafts, tileId } = setup('agent')
    drafts.edit(visible.id, { prompt: 'Another draft' })
    const addPending = (mode: LaunchMode, type: TabType, shellStartDir = '', initialCommand = '') => {
      const draft = drafts.openDraft({
        mode,
        workspaceId: 'ws-test',
        tileId,
        workerId: 'host',
        workingDir: '/checkout',
      })
      drafts.edit(draft.id, { shellStartDir, initialCommand })
      const retry = vi.fn(async () => false)
      drafts.originFor(draft).onPrepared(draft.id, type, 'host', retry)
      drafts.fail(draft.id, 'Connection lost', false)
      drafts.closeDraft(draft.id)
      return retry
    }
    const agent = addPending('agent', TabType.AGENT)
    const firstShell = addPending('terminal', TabType.TERMINAL, '/checkout/first')
    const secondShell = addPending('terminal', TabType.TERMINAL, '/checkout/second', '  git status -sb  ')
    await settle()
    const name = 'Retry Same Launch'
    expect(screen.getAllByRole('button', { name })).toHaveLength(3)
    const agentButton = screen.getByRole('button', { name, description: /Agent.*Worker: host.*\/checkout/ })
    const firstButton = screen.getByRole('button', { name, description: /Terminal.*Shell starts in: \/checkout\/first/ })
    const secondButton = screen.getByRole('button', { name, description: /Terminal.*Shell starts in: \/checkout\/second.*Command: git status -sb/ })

    fireEvent.click(secondButton)
    expect(secondShell).toHaveBeenCalledOnce()
    expect(firstShell).not.toHaveBeenCalled()
    expect(agent).not.toHaveBeenCalled()
    fireEvent.click(firstButton)
    expect(firstShell).toHaveBeenCalledOnce()
    expect(agent).not.toHaveBeenCalled()
    fireEvent.click(agentButton)
    expect(agent).toHaveBeenCalledOnce()
  }))

  it('promotes a composing implicit draft without remounting the MarkdownEditor or dispatching Enter', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    const { draft, drafts, tileId } = setup('agent')
    const input = await waitForPromptEditor()
    const submit = vi.fn()
    screen.getByTestId('launch-agent').addEventListener('click', submit)
    expect(drafts.stripForTile(tileId, [])).toHaveLength(0)
    fireEvent.compositionStart(input)
    fireEvent.input(input)
    drafts.edit(draft.id, { prompt: '한글' })
    fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true, isComposing: true })
    expect(submit).not.toHaveBeenCalled()
    fireEvent.compositionEnd(input)
    expect(document.querySelector('[data-testid="launcher-editor"] .ProseMirror')).toBe(input)
    expect(drafts.selected(tileId)).toBe(draft)
    expect(draft.forms.agent.prompt).toBe('한글')
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
  }))

  it('renders the utility footer only on the no-workspace welcome screen and hides TipOfTheDay on short workspace tiles', () => withTestLayoutBridge(async () => {
    using openPrefs = vi.spyOn(UserMenuState, 'openPreferences').mockImplementation(() => {})
    using setAbout = vi.spyOn(UserMenuState, 'setShowAboutDialog').mockImplementation(() => true)

    // Workspace tile: no utility footer, TipOfTheDay shown on roomy tile.
    setup('agent')
    expect(screen.queryByTestId('launcher-footer')).toBeNull()
    const workspaceTip = screen.getByTestId('launcher-tip')
    expect(workspaceTip).toBeInTheDocument()
    const tipLink = screen.getByTestId('launcher-tip-link')
    expect(tipLink.getAttribute('href')).toMatch(/^https:\/\/leapmux\.dev\/docs\//)
    expect(tipLink).toHaveAttribute('target', '_blank')
    expect(tipLink).toHaveAttribute('rel', 'noopener noreferrer')
    cleanup()

    // Short workspace tile (< 520px height): hides TipOfTheDay too.
    {
      using _shortRect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({
        width: 700,
        height: 480,
        top: 0,
        left: 0,
        right: 700,
        bottom: 480,
        x: 0,
        y: 0,
        toJSON: () => ({}),
      })
      setup('agent')
      expect(screen.queryByTestId('launcher-footer')).toBeNull()
      await waitFor(() => expect(screen.queryByTestId('launcher-tip')).toBeNull())
      cleanup()
    }

    // No-workspace welcome screen: renders both TipOfTheDay and utility footer with ThemeChooser + links.
    const stores = createTestTabStores('ws-test')
    const repoGitStore = createRepoGitStore()
    const drafts = createDraftTabStore()
    const launcher = useLauncher({
      metadata: stores.metadata,
      drafts,
      view: stores.view,
      selection: stores.selection,
      layout: stores.layoutStore,
      activeWorkspace: () => null,
      writable: () => true,
      ready: () => true,
      retry: vi.fn(),
      creation: createTestTabCreation(stores),
      browser: vi.fn(async () => true),
      computer: vi.fn(async () => true),
      selectWorkspace: vi.fn(),
      selectTab: vi.fn(),
      openChildFile: vi.fn(),
      pins: createCheckoutPinsStore({
        online: () => true,
        visible: () => true,
        repoGit: repoGitStore,
        retryablePinEdits: () => [],
        retryPinEdit: vi.fn(),
      }),
    })
    const welcomeDraft = launcher.welcomeDraft()
    render(withPreferences(() => (
      <TabLauncher draft={welcomeDraft} launcher={launcher} view={stores.view} repoGitStore={repoGitStore} activity={() => undefined} />
    )))

    const footer = screen.getByTestId('launcher-footer')
    expect(footer).toBeInTheDocument()
    expect(screen.getByTestId('theme-chooser')).toBeInTheDocument()
    const welcomeTip = screen.getByTestId('launcher-tip')
    expect(welcomeTip.compareDocumentPosition(footer) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Appearance' }))
    expect(openPrefs).toHaveBeenCalledWith('appearance')
    fireEvent.click(screen.getByRole('button', { name: 'Dev Tools' }))
    expect(openPrefs).toHaveBeenCalledWith('devtools')
    fireEvent.click(screen.getByRole('button', { name: 'About' }))
    expect(setAbout).toHaveBeenCalledWith(true)
    expect(screen.getByRole('link', { name: 'Homepage' })).toHaveAttribute('href', 'https://leapmux.dev/')
    expect(screen.getByRole('link', { name: 'GitHub' })).toHaveAttribute('href', 'https://github.com/leapmux/leapmux')
  }))

  it('classifies cramped multi-tile panels without collapsing mobile phones or normal splits', () => {
    expect(isCrampedTile(0, 0, 1440, 900)).toBe(false)
    // Mobile phone (tile already fills viewport) stays on the responsive inline form.
    expect(isCrampedTile(320, 600, 320, 650)).toBe(false)
    expect(isCrampedTile(650, 260, 650, 320)).toBe(false)
    // Roomy 2-column split and >= 440x420 2x2 grid stay inline.
    expect(isCrampedTile(470, 820, 1440, 900)).toBe(false)
    expect(isCrampedTile(440, 420, 1280, 720)).toBe(false)
    // 3x2 (388x375), short 2x2 (585x375), or smaller tiles trigger compact / Full view.
    expect(isCrampedTile(388, 375, 1440, 900)).toBe(true)
    expect(isCrampedTile(585, 375, 1440, 900)).toBe(true)
    expect(isCrampedTile(450, 200, 1440, 900)).toBe(true)
    expect(isCrampedTile(260, 300, 1280, 720)).toBe(true)
    expect(isCrampedTile(140, 80, 1280, 720)).toBe(true)
  })

  it('shows quick-start buttons on a cramped implicit tile and opens Full view on click', () => withTestLayoutBridge(async () => {
    const originalWidth = window.innerWidth
    const originalHeight = window.innerHeight
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
    using _rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({
      width: 280,
      height: 180,
      top: 0,
      left: 0,
      right: 280,
      bottom: 180,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    try {
      const { draft } = setup('agent', true, [], undefined, true, undefined, true)
      await waitFor(() => expect(screen.getByTestId('launcher-compact')).toBeInTheDocument())
      expect(screen.getByTestId('tab-launcher')).toHaveAttribute('data-full', 'false')
      expect(screen.getByTestId('draft-greeting').textContent).toBe(draftGreeting(draft.id))
      expect(screen.queryByTestId('launcher-footer')).toBeNull()

      fireEvent.click(screen.getByTestId('launcher-quick-terminal'))
      expect(draft.mode).toBe('terminal')
      await waitFor(() => expect(screen.getByTestId('launcher-full-view')).toHaveAttribute('data-launcher-overlay-open', 'true'))
      expect(screen.getByTestId('tab-launcher')).toHaveAttribute('data-full', 'true')
      expect(screen.queryByTestId('launcher-compact')).toBeNull()
    }
    finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalHeight })
    }
  }))

  it('auto-opens center-area Full view for an explicit draft in a cramped tile and closes via Exit full view', () => withTestLayoutBridge(async () => {
    const originalWidth = window.innerWidth
    const originalHeight = window.innerHeight
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
    using _rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({
      width: 150,
      height: 90,
      top: 0,
      left: 0,
      right: 150,
      bottom: 90,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    try {
      setup('terminal', true, [], undefined, true, undefined, true)
      await waitFor(() => expect(screen.getByTestId('launcher-full-view')).toHaveAttribute('data-launcher-overlay-open', 'true'))
      expect(screen.getByTestId('tab-launcher')).toHaveAttribute('data-full', 'true')
      expect(screen.queryByTestId('launcher-compact')).toBeNull()
      expect(screen.getByTestId('launcher-full-view-close')).toHaveTextContent('Exit Full View')

      fireEvent.click(screen.getByTestId('launcher-full-view-close'))
      await waitFor(() => expect(screen.getByTestId('launcher-compact')).toBeInTheDocument())
      expect(screen.getByTestId('tab-launcher')).toHaveAttribute('data-full', 'false')
      expect(screen.getByTestId('launcher-open-full')).toBeInTheDocument()
    }
    finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalHeight })
    }
  }))

  // New Tab reuses the launcher of an empty tile when it wants the same folder,
  // so the tile keeps its launcher component.
  it('opens the Full View when New Tab takes over the launcher of an empty cramped tile, and only once', () => withTestLayoutBridge(async () => {
    const originalWidth = window.innerWidth
    const originalHeight = window.innerHeight
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
    using _rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({
      width: 280,
      height: 180,
      top: 0,
      left: 0,
      right: 280,
      bottom: 180,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    try {
      const { draft, drafts } = setup('agent', true, [], undefined, true, undefined, true)
      await waitFor(() => expect(screen.getByTestId('launcher-compact')).toBeInTheDocument())
      expect(screen.queryByTestId('launcher-full-view')).toBeNull()

      const newTab = () => drafts.openDraft({
        mode: 'agent',
        tileId: draft.tileId,
        workspaceId: 'ws-test',
        workerId: 'host',
        workingDir: '/checkout',
        exact: false,
      })
      expect(newTab().id).toBe(draft.id)
      await waitFor(() => expect(screen.getByTestId('launcher-full-view')).toHaveAttribute('data-launcher-overlay-open', 'true'))

      fireEvent.click(screen.getByTestId('launcher-full-view-close'))
      await waitFor(() => expect(screen.getByTestId('launcher-compact')).toBeInTheDocument())
      expect(screen.getByTestId('tab-launcher')).toHaveAttribute('data-full', 'false')
    }
    finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalHeight })
    }
  }))

  it('keeps an offline Browser unsubmitted without a registry', () => withTestLayoutBridge(() => {
    const { browser } = setup('browser', false)
    const open = screen.getByRole('button', { name: 'Open' })
    expect(open).toBeDisabled()
    fireEvent.click(open)
    expect(browser).not.toHaveBeenCalled()
  }))

  it('uses only online endpoints and leaves a newer draft selected on late observation', () => withTestLayoutBridge(async () => {
    const { draft, drafts, launcher, browser, tileId } = setup('browser')
    await waitFor(() => expect(menuOptionLabels('new-browser-tab-network')).toEqual(['host', 'network']))
    pickMenuValue('new-browser-tab-network', 'network')
    fireEvent.input(screen.getByLabelText('URL'), {
      target: { value: 'https://example.org/path' },
    })
    expect(browser).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Open' }))
    expect(browser).toHaveBeenCalledOnce()
    const [submitted, origin] = browser.mock.calls[0]!
    expect(submitted.forms.browser).toMatchObject({
      workerId: 'host',
      networkWorkerId: 'network',
      workingDir: '/checkout',
      url: 'https://example.org/path',
    })
    expect(origin.draftOrigin?.tileId).toBe(tileId)
    origin.draftOrigin!.onPrepared('pending', TabType.BROWSER, 'host', vi.fn())
    launcher.close(draft)
    expect(drafts.pending()).toHaveLength(1)
    const next = launcher.open('browser', { workerId: 'network', workingDir: '/new' }, tileId)!
    expect(origin.draftOrigin?.isCurrent()).toBe(false)
    origin.onObserved?.()
    expect(drafts.pending()).toEqual([])
    expect(drafts.selected(tileId)).toBe(next)
    expect(next.forms.browser.workingDir).toBe('/new')
  }))

  describe('the Computer form', () => {
    const openButton = () => screen.getByTestId('computer-launch-action')

    it('offers the local command before a first Computer tab and drops it on Worker change', () => withTestLayoutBridge(async () => {
      const enableCommand = 'leapmux daemon worker computer enable --data-dir /tmp/demo'
      using _availability = vi.spyOn(workerComputer, 'getComputerAvailability').mockImplementation(async workerId => create(ComputerAvailabilitySchema, {
        effectivePolicy: workerId === 'host' ? ComputerPolicyMode.OFF : ComputerPolicyMode.CONTROL,
        enableCommand,
      }))
      setup('computer')
      expect(await screen.findByTestId('computer-launch-enable')).toHaveTextContent(`${enableCommand} --mode control`)
      pickMenuValue('computer-launch-worker', 'network')
      await waitFor(() => expect(screen.queryByTestId('computer-launch-enable')).toBeNull())
    }))

    const modePill = (label: string) => screen.getByRole('radio', { name: label })

    it('clears an inherited Worker that is offline and leaves the choice between several online Workers to the user', () => withTestLayoutBridge(async () => {
      const { computer, draft } = setup('computer', true, [], undefined, true, { workerId: 'offline' })
      await waitFor(() => expect(menuOptionLabels('computer-launch-worker')).toEqual(['host', 'network']))
      expect(draft.forms.computer.workerId).toBe('')
      expect(openButton()).toBeDisabled()
      fireEvent.keyDown(screen.getByTestId('tab-launcher'), { key: 'Enter', ctrlKey: true })
      expect(computer).not.toHaveBeenCalled()
      expect(isDraftDirty(draft)).toBe(false)

      pickMenuValue('computer-launch-worker', 'network')
      expect(openButton()).toBeEnabled()
      fireEvent.click(openButton())
      expect(computer).toHaveBeenCalledOnce()
      expect(computer.mock.calls[0]![0].forms.computer.workerId).toBe('network')
    }))

    it('keeps an offline Worker that a menu gave, and refuses to open on it', () => withTestLayoutBridge(async () => {
      const { computer, draft } = setup('computer', true, [], undefined, true, { workerId: 'offline', workingDir: '/checkout' })
      await waitFor(() => expect(openButton()).toBeDisabled())
      expect(draft.forms.computer.workerId).toBe('offline')
      fireEvent.click(openButton())
      expect(computer).not.toHaveBeenCalled()
    }))

    it('selects the only online Worker', () => withTestLayoutBridge(async () => {
      const { draft, setWorkers } = setup('computer', true, [], undefined, true, { workerId: '' })
      expect(openButton()).toBeDisabled()
      setWorkers([create(WorkerSchema, { id: 'network', online: true }), create(WorkerSchema, { id: 'offline', online: false })])
      await waitFor(() => expect(openButton()).toBeEnabled())
      expect(draft.forms.computer.workerId).toBe('network')
    }))

    it('opens the tab with Mod+Enter', () => withTestLayoutBridge(async () => {
      const { computer } = setup('computer')
      await waitFor(() => expect(openButton()).toBeEnabled())
      fireEvent.keyDown(screen.getByTestId('tab-launcher'), { key: 'Enter', ctrlKey: true })
      await waitFor(() => expect(computer).toHaveBeenCalledOnce())
    }))

    it('uses the default session mode of the operating system without a change of the draft', () => withTestLayoutBridge(async () => {
      workerOs.set('host', 'linux')
      workerOs.set('network', 'darwin')
      const { draft } = setup('computer')
      await waitFor(() => expect(modePill('Virtual')).toBeChecked())
      expect(isDraftDirty(draft)).toBe(false)

      pickMenuValue('computer-launch-worker', 'network')
      expect(modePill('Physical')).toBeChecked()
      expect(draft.forms.computer.mode).toBeUndefined()

      fireEvent.click(modePill('Virtual'))
      expect(draft.forms.computer.mode).toBe(ComputerSessionMode.VIRTUAL)
      expect(isDraftDirty(draft)).toBe(true)
    }))

    it('salvages no draft for a session mode that the user selected before another launch', () => withTestLayoutBridge(async () => {
      const { computer, browser, draft, launcher, onDraftClosed } = setup('computer')
      await waitFor(() => expect(openButton()).toBeEnabled())
      fireEvent.click(modePill('Virtual'))
      launcher.changeMode(draft, 'browser')
      fireEvent.click(await screen.findByRole('button', { name: 'Open' }))
      await waitFor(() => expect(browser).toHaveBeenCalledOnce())
      browser.mock.calls[0]![1].onObserved?.()
      expect(onDraftClosed).not.toHaveBeenCalled()
      expect(computer).not.toHaveBeenCalled()
    }))
  })

  it('formats the Agent send hint per platform and updates live with the enterKeyMode preference', () => withTestLayoutBridge(async () => {
    expect(formatLauncherSendHint(false, 'mac')).toBe('⌘⏎ to send · ⏎ for a new line')
    expect(formatLauncherSendHint(true, 'mac')).toBe('⏎ to send · ⇧⏎ for a new line')
    expect(formatLauncherSendHint(false, 'linux')).toBe('Ctrl+⏎ to send · ⏎ for a new line')
    expect(formatLauncherSendHint(true, 'linux')).toBe('⏎ to send · Shift+⏎ for a new line')
    expect(formatLauncherSendHint(false, 'windows')).toBe('Ctrl+⏎ to send · ⏎ for a new line')
    expect(formatLauncherSendHint(true, 'windows')).toBe('⏎ to send · Shift+⏎ for a new line')

    const { prefs } = setup('agent')
    const hint = await screen.findByTestId('launcher-send-hint')
    expect(hint.textContent).toBe(formatShortcut('$mod+Enter'))
    expect(hint.textContent).not.toContain('Cmd / Ctrl')

    prefs.setEnterKeyMode('enter-sends')
    expect(hint.textContent).toBe(formatShortcut('Enter'))

    prefs.setEnterKeyMode('cmd-enter-sends')
    expect(hint.textContent).toBe(formatShortcut('$mod+Enter'))
  }))

  it('formats the Terminal command hint per platform and submits incomplete commands with $mod+Enter', () => withTestLayoutBridge(async (harness) => {
    expect(formatTerminalCommandHint({ hasCommand: false, incomplete: false }, 'mac')).toBe('⏎ to open · ⇧⏎ for a new line')
    expect(formatTerminalCommandHint({ hasCommand: true, incomplete: false }, 'mac')).toBe('⏎ to run · ⇧⏎ for a new line')
    expect(formatTerminalCommandHint({ hasCommand: true, incomplete: true }, 'mac')).toBe('⌘⏎ to run · ⏎ for a new line')
    expect(formatTerminalCommandHint({ hasCommand: false, incomplete: false }, 'linux')).toBe('⏎ to open · Shift+⏎ for a new line')
    expect(formatTerminalCommandHint({ hasCommand: true, incomplete: false }, 'windows')).toBe('⏎ to run · Shift+⏎ for a new line')
    expect(formatTerminalCommandHint({ hasCommand: true, incomplete: true }, 'linux')).toBe('Ctrl+⏎ to run · ⏎ for a new line')

    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      shells: ['/bin/sh'],
      defaultShell: '/bin/sh',
    } as never)
    using _list = vi.spyOn(workerTerminal, 'listTerminals').mockResolvedValue(create(ListTerminalsResponseSchema))
    const publisher = createCanonicalTabPublisher(harness)
    using open = vi.spyOn(workerTerminal, 'openTerminal').mockImplementation(async (workerId, request) => {
      const target = create(OpenTerminalRequestSchema, request).target
      if (target.case !== 'creation')
        throw new Error('Expected ordinary Terminal creation.')
      return create(OpenTerminalResponseSchema, {
        terminalId: target.value.tabId,
        publication: publisher.publishCreation(TabType.TERMINAL, workerId, target.value),
      })
    })

    setup('terminal')
    const commandInput = await screen.findByTestId('terminal-initial-command')
    await waitFor(() => expect(screen.getByTestId('launch-terminal')).toBeEnabled())

    fireEvent.input(commandInput, {
      target: { value: 'echo "unclosed' },
    })

    // Bare Enter does not submit while incomplete.
    fireEvent.keyDown(commandInput, { key: 'Enter' })
    expect(open).not.toHaveBeenCalled()

    // $mod+Enter submits even when the command looks incomplete.
    fireEvent.keyDown(commandInput, { key: 'Enter', metaKey: true })
    await waitFor(() => expect(open).toHaveBeenCalledOnce())
    expect(open.mock.calls[0]?.[1]).toEqual(expect.objectContaining({
      initialCommand: 'echo "unclosed',
    }))
  }))

  it('does not promote an untouched implicit draft when typing in a menu filter input', () => withTestLayoutBridge(async () => {
    const { draft } = setup('agent')
    expect(draft.implicit).toBe(true)
    const filter = document.querySelector<HTMLInputElement>('[data-testid="loading-menu-filter"]')
    expect(filter).not.toBeNull()
    fireEvent.input(filter!, {
      target: { value: 'hos' },
    })
    expect(draft.implicit).toBe(true)
    expect(isDraftDirty(draft)).toBe(false)
  }))

  it('allows Escape and $mod+Enter while a hover tooltip popover is open, but blocks both when a menu popover is open', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    using openAgent = vi.spyOn(workerAgent, 'openAgent').mockRejectedValue(new ChannelError('rpc', 'captured', { code: Code.InvalidArgument }))
    const { draft, drafts } = setup('agent')
    drafts.promote(draft.id)
    const panel = screen.getByTestId('tab-launcher')
    const editor = await waitForPromptEditor()
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())

    const menuPopover = document.createElement('div')
    menuPopover.setAttribute('popover', 'manual')
    menuPopover.setAttribute('role', 'menu')
    menuPopover.setAttribute('data-popover-open', '')
    document.body.append(menuPopover)
    try {
      fireEvent.keyDown(editor, { key: 'Enter', ctrlKey: true })
      await settle()
      expect(openAgent).not.toHaveBeenCalled()
      fireEvent.keyDown(panel, { key: 'Escape' })
      expect(drafts.get(draft.id)).toBeDefined()
    }
    finally {
      menuPopover.remove()
    }

    const tooltipPopover = document.createElement('div')
    tooltipPopover.setAttribute('popover', 'manual')
    tooltipPopover.setAttribute('role', 'tooltip')
    tooltipPopover.setAttribute('data-popover-open', '')
    document.body.append(tooltipPopover)
    try {
      fireEvent.keyDown(editor, { key: 'Enter', ctrlKey: true })
      await waitFor(() => expect(openAgent).toHaveBeenCalledOnce())
      await settle()
      fireEvent.keyDown(panel, { key: 'Escape' })
      expect(drafts.get(draft.id)).toBeUndefined()
    }
    finally {
      tooltipPopover.remove()
    }
  }))

  it('resets IME composing state if the user switches mode before compositionEnd fires', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    using openAgent = vi.spyOn(workerAgent, 'openAgent').mockRejectedValue(new Error('captured'))
    const { draft, drafts, launcher } = setup('agent')
    const input = await waitForPromptEditor()
    fireEvent.compositionStart(input)
    launcher.changeMode(draft, 'browser')
    await waitFor(() => expect(document.querySelector('[data-testid="launcher-editor"] .ProseMirror')).toBeNull())
    launcher.changeMode(draft, 'agent')
    const nextInput = await waitForPromptEditor()
    expect(nextInput).not.toBe(input)
    drafts.edit(draft.id, { prompt: 'Ready to send' })
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    const ev = new KeyboardEvent('keydown', {
      key: 'Enter',
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
    })
    nextInput.dispatchEvent(ev)
    expect(ev.defaultPrevented).toBe(true)
    await waitFor(() => expect(openAgent).toHaveBeenCalledOnce())
  }))

  it.each(['cmd-enter-sends', 'enter-sends'] as const)('submits Agent once on $mod+Enter in %s mode without double-submit', mode => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    using openAgent = vi.spyOn(workerAgent, 'openAgent').mockRejectedValue(new Error('captured'))
    const { prefs } = setup('agent')
    prefs.setEnterKeyMode(mode)
    const editor = await waitForPromptEditor()
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    fireEvent.keyDown(editor, { key: 'Enter', ctrlKey: true })
    await waitFor(() => expect(openAgent).toHaveBeenCalledOnce())
  }))

  it.each(['cmd-enter-sends', 'enter-sends'] as const)('submits Agent once in background on $mod+Alt+Enter in %s mode without double-submit', mode => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    using openAgent = vi.spyOn(workerAgent, 'openAgent').mockImplementation(() => new Promise(() => {}) as never)
    const { draft, drafts, prefs } = setup('agent')
    prefs.setEnterKeyMode(mode)
    drafts.edit(draft.id, { prompt: 'Background chord' })
    const editor = await waitForPromptEditor()
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())
    fireEvent.keyDown(editor, { key: 'Enter', ctrlKey: true, altKey: true })
    await waitFor(() => expect(openAgent).toHaveBeenCalledOnce())
    await settle()
    expect(openAgent).toHaveBeenCalledTimes(1)
    expect(draft.phase).toBe('editing')
    expect(draft.forms.agent.prompt).toBe('')
    expect(drafts.pending().some(item => item.detached && item.id !== draft.id)).toBe(true)
  }))

  it.each(['agent', 'terminal', 'browser'] as const)('observes [data-launcher-center] ResizeObserver and protects the focused %s editor', mode => withTestLayoutBridge(async () => {
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue(create(ListAvailableShellsResponseSchema, {
      shells: ['/bin/sh'],
      defaultShell: '/bin/sh',
    }))
    const previousResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const center = document.createElement('div')
    center.setAttribute('data-launcher-center', '')
    const tileHost = document.createElement('div')
    const [slot, setSlot] = createSignal(tileHost)
    center.append(tileHost)
    document.body.append(center)
    let centerSize = { width: 900, height: 800 }
    const tileRect = { width: 388, height: 375 }
    const makeRect = (s: { width: number, height: number }) => ({
      width: s.width,
      height: s.height,
      top: 0,
      left: 0,
      right: s.width,
      bottom: s.height,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    vi.spyOn(center, 'getBoundingClientRect').mockImplementation(() => makeRect(centerSize))
    vi.spyOn(tileHost, 'getBoundingClientRect').mockImplementation(() => makeRect(tileRect))
    try {
      const drafts = createDraftTabStore()
      const stores = createTestTabStores('ws-test')
      const tileId = stores.layoutStore.firstLeafIdFor('ws-test')!
      const draft = drafts.empty({ workspaceId: 'ws-test', tileId, mode, workingDir: '/repo' })
      const [canExpand, setCanExpand] = createSignal(true)
      const [tileCount, setTileCount] = createSignal(2)
      const repoGitStore = createRepoGitStore()
      const creation = createTestTabCreation(stores)
      const launcher = useLauncher({
        metadata: stores.metadata,
        drafts,
        creation,
        view: stores.view,
        selection: stores.selection,
        layout: {
          ...stores.layoutStore,
          focusedTileId: () => tileId,
          setFocusedTile: vi.fn(),
          tileOrderFor: () => (canExpand()
            ? [tileId, 'tile-2']
            : [tileId]),
          tileCountForWorkspace: () => (canExpand()
            ? tileCount()
            : 1),
          tiles: () => (canExpand()
            ? [
                { id: tileId },
                { id: 'tile-2' },
              ]
            : [
                { id: tileId },
              ]),
        } as never,
        activeWorkspace: () => 'ws-test',
        writable: () => true,
        ready: () => true,
        retry: vi.fn(),
        browser: vi.fn(async () => false),
        computer: vi.fn(async () => false),
        selectWorkspace: vi.fn(),
        selectTab: vi.fn(),
        openChildFile: vi.fn(),
        pins: createCheckoutPinsStore({
          online: () => true,
          visible: () => true,
          repoGit: repoGitStore,
          retryablePinEdits: () => [],
          retryPinEdit: vi.fn(),
        }),
      })
      const workers = [
        create(WorkerSchema, { id: 'host', online: true }),
      ]
      render(withPreferences(() => (
        <WorkerRegistryProvider
          registry={{
            workers: () => workers,
            sshGatewayWorkers: () => [],
            loaded: () => true,
            error: () => null,
            refetch: vi.fn(),
            openRegisterWorker: vi.fn(),
            openConnectSsh: vi.fn(),
          }}
        >
          <TabLauncher
            slot={slot}
            draft={draft}
            launcher={launcher}
            view={stores.view}
            repoGitStore={repoGitStore}
            activity={() => undefined}
          />
        </WorkerRegistryProvider>
      )), { container: tileHost })

      await triggerResizeObserverFor(tileHost)
      await triggerResizeObserverFor(center)
      await waitFor(() => expect(screen.getByTestId('launcher-compact')).toBeInTheDocument())

      const replacement = document.createElement('div')
      center.append(replacement)
      const replacementRect = { width: 850, height: 750 }
      vi.spyOn(replacement, 'getBoundingClientRect').mockImplementation(() => makeRect(replacementRect))
      setSlot(replacement)
      await waitFor(() => expect(screen.queryByTestId('launcher-compact')).toBeNull())
      await triggerResizeObserverFor(tileHost)
      expect(screen.queryByTestId('launcher-compact')).toBeNull()
      Object.assign(replacementRect, tileRect)
      await triggerResizeObserverFor(replacement)
      await waitFor(() => expect(screen.getByTestId('launcher-compact')).toBeInTheDocument())

      // Shrinking [data-launcher-center] to match the tile (388x375) exits cramped mode because Full View gains no room.
      centerSize = { width: 388, height: 375 }
      await triggerResizeObserverFor(center)
      await waitFor(() => expect(screen.queryByTestId('launcher-compact')).toBeNull())

      // Re-expanding [data-launcher-center] restores cramped mode, then canExpand=false disables it again.
      const editor = mode === 'agent'
        ? await waitForPromptEditor()
        : await screen.findByTestId(mode === 'terminal' ? 'terminal-initial-command' : 'new-browser-tab-url')
      editor.focus()
      expect(editor).toHaveFocus()
      centerSize = { width: 900, height: 800 }
      await triggerResizeObserverFor(center)
      expect.soft(editor.isConnected).toBe(true)
      expect.soft(editor).toHaveFocus()
      const outside = document.createElement('button')
      center.append(outside)
      outside.focus()
      await waitFor(() => expect(screen.getByTestId('launcher-compact')).toBeInTheDocument())
      setCanExpand(false)
      setTileCount(1)
      await waitFor(() => expect(screen.queryByTestId('launcher-compact')).toBeNull())
    }
    finally {
      center.remove()
      globalThis.ResizeObserver = previousResizeObserver
    }
  }))

  it('submits Terminal and Browser on universal $mod+Enter', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _shells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      shells: ['/bin/sh'],
      defaultShell: '/bin/sh',
    } as never)
    using openTerminal = vi.spyOn(workerTerminal, 'openTerminal').mockRejectedValue(new Error('captured'))
    const term = setup('terminal')
    await waitFor(() => expect(screen.getByTestId('launch-terminal')).toBeEnabled())
    fireEvent.keyDown(screen.getByTestId('tab-launcher'), { key: 'Enter', ctrlKey: true })
    await waitFor(() => expect(openTerminal).toHaveBeenCalledOnce())
    expect(term.draft.mode).toBe('terminal')
    cleanup()

    const { browser } = setup('browser')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Open' })).toBeEnabled())
    fireEvent.keyDown(screen.getByTestId('new-browser-tab-url'), { key: 'Enter', ctrlKey: true })
    await waitFor(() => expect(browser).toHaveBeenCalledOnce())
  }))

  it('keeps a read-only MarkdownEditor fallback with typed prompt text when a Fork source disappears', () => withTestLayoutBridge(async () => {
    const source = {
      type: TabType.AGENT,
      id: 'source-gone',
      title: 'Source agent',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
      agentProvider: AgentProvider.CODEX,
      agentStatus: AgentStatus.ACTIVE,
    } as const
    const { draft, drafts, setTabs } = setup('agent', true, [source], undefined, true, { forkId: source.id })
    drafts.edit(draft.id, { prompt: 'Copyable fork prompt' })
    setTabs([])
    expect(await screen.findByRole('alert')).toHaveTextContent('The source agent is no longer available in this workspace.')
    const fallbackEditor = await waitForPromptEditor()
    expect(fallbackEditor.textContent).toContain('Copyable fork prompt')
    expect(fallbackEditor.getAttribute('contenteditable')).toBe('false')
  }))

  it('does not trap a single-tile workspace in compact mode when canExpand is false', () => withTestLayoutBridge(async () => {
    const originalWidth = window.innerWidth
    const originalHeight = window.innerHeight
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
    using _rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({
      width: 300,
      height: 200,
      top: 0,
      left: 0,
      right: 300,
      bottom: 200,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    try {
      const { draft, launcher } = setup('agent')
      expect(launcher.canExpand(draft)).toBe(false)
      await settle()
      expect(screen.queryByTestId('launcher-compact')).toBeNull()
    }
    finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalHeight })
    }
  }))

  it('renders a Close button in compact quick-mode view for an explicit tile draft', () => withTestLayoutBridge(async () => {
    const originalWidth = window.innerWidth
    const originalHeight = window.innerHeight
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
    using _rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({
      width: 280,
      height: 180,
      top: 0,
      left: 0,
      right: 280,
      bottom: 180,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    try {
      const { draft, drafts, launcher } = setup('terminal', true, [], undefined, true, undefined, true)
      await waitFor(() => expect(screen.getByTestId('launcher-full-view')).toHaveAttribute('data-launcher-overlay-open', 'true'))
      launcher.collapse(draft.id)
      await waitFor(() => expect(screen.getByTestId('launcher-compact')).toBeInTheDocument())
      expect(screen.getByTestId('launcher-quick-agent')).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Close' }))
      expect(drafts.get(draft.id)).toBeUndefined()
    }
    finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalHeight })
    }
  }))

  it('switches top mode pills to icon-only with accessible labels at <= 460px tile width', () => withTestLayoutBridge(async () => {
    using _rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({
      width: 440,
      height: 600,
      top: 0,
      left: 0,
      right: 440,
      bottom: 600,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    setup('agent')
    await waitFor(() => {
      const agentRadio = screen.getByRole('radio', { name: 'Agent' })
      expect(agentRadio.querySelector('svg')).not.toBeNull()
      expect(agentRadio.textContent?.trim()).toBe('')
    })
    expect(screen.getByRole('radio', { name: 'Terminal' }).querySelector('svg')).not.toBeNull()
    expect(screen.getByRole('radio', { name: 'Browser' }).querySelector('svg')).not.toBeNull()
  }))

  it('restores focus to the Agent prompt editor when a picker popover closes', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    setup('agent')
    const editor = await waitForPromptEditor()
    const workerTrigger = screen.getByTestId('worker-select-menu-trigger')
    workerTrigger.focus()
    fireEvent.click(workerTrigger)
    const workerMenu = screen.getByTestId('worker-select-menu')
    // Closing the popover (leaving focus on body or trigger) returns focus to the prompt editor.
    ;(document.activeElement as HTMLElement | null)?.blur()
    workerMenu.hidePopover()
    await waitFor(() => expect(editor.contains(document.activeElement) || document.activeElement === editor).toBe(true))
  }))

  it('clears dirty when switching Child tab back to Top-level while remembering the picked parent', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    const parentTab: Tab = {
      type: TabType.AGENT,
      id: 'parent-a',
      title: 'Parent Alpha',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
      agentProvider: AgentProvider.CODEX,
      agentStatus: AgentStatus.ACTIVE,
    }
    const { draft, drafts } = setup('agent', true, [parentTab])
    drafts.edit(draft.id, { optionsOpen: true }, false)
    await waitFor(() => expect(screen.getByTestId('launch-agent')).toBeEnabled())

    fireEvent.click(screen.getByRole('radio', { name: 'Child tab' }))
    fireEvent.click(screen.getByRole('button', { name: 'Choose Parent Tab' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Parent Alpha/ }))
    expect(isDraftDirty(draft)).toBe(true)
    expect(draft.forms.agent.parent).toEqual({ placement: 'child', status: 'selected', tabId: 'parent-a' })

    fireEvent.click(screen.getByRole('radio', { name: 'Top-level' }))
    expect(isDraftDirty(draft)).toBe(false)
    expect(draft.forms.agent.parent).toEqual({ placement: 'top-level', lastParentTabId: 'parent-a' })

    fireEvent.click(screen.getByRole('radio', { name: 'Child tab' }))
    expect(isDraftDirty(draft)).toBe(true)
    expect(draft.forms.agent.parent).toEqual({ placement: 'child', status: 'selected', tabId: 'parent-a' })
  }))

  it('shows unavailable parent warning after reload when sharedParent was invalidated before persistence', () => withTestLayoutBridge(async () => {
    const original: Tab = {
      type: TabType.AGENT,
      id: 'parent-orig',
      title: 'Original parent',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
      agentProvider: AgentProvider.CODEX,
      agentStatus: AgentStatus.ACTIVE,
    }
    const other: Tab = {
      type: TabType.AGENT,
      id: 'parent-other',
      title: 'Other parent',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
      agentProvider: AgentProvider.CODEX,
      agentStatus: AgentStatus.ACTIVE,
    }
    const { draft, drafts, setTabs } = setup('file', true, [original, other], original.id)
    setTabs([other])
    await waitFor(() => expect(draft.sharedParent).toEqual({ placement: 'child', status: 'unavailable' }))

    const snapshot = serializeDraftTabs(drafts)
    const restored = deserializeDraftTabs(snapshot)
    cleanup()

    const reloadedDrafts = createDraftTabStore()
    reloadedDrafts.hydratePersisted(restored)
    const reloaded = reloadedDrafts.get(draft.id)!
    const stores = createTestTabStores('ws-test')
    const reloadedView = {
      ...stores.view,
      forWorkspace: () => [other],
    }
    const launcher = useLauncher({
      metadata: stores.metadata,
      drafts: reloadedDrafts,
      view: reloadedView,
      selection: stores.selection,
      layout: stores.layoutStore,
      creation: createTestTabCreation(stores),
      activeWorkspace: () => 'ws-test',
      writable: () => true,
      ready: () => true,
      retry: vi.fn(),
      pins: createCheckoutPinsStore({
        online: () => true,
        visible: () => true,
        repoGit: createRepoGitStore(),
        retryablePinEdits: () => [],
        retryPinEdit: vi.fn(),
      }),
      selectWorkspace: vi.fn(),
      selectTab: vi.fn(),
      openChildFile: vi.fn(),
      browser: vi.fn(async () => true),
      computer: vi.fn(async () => true),
    })
    render(withPreferences(() => (
      <TabLauncher
        launcher={launcher}
        draft={reloaded}
        view={reloadedView}
        repoGitStore={createRepoGitStore()}
        activity={() => undefined}
      />
    )))
    expect(screen.getByRole('status')).toHaveTextContent('The selected parent is unavailable. Choose another tab.')
    expect(launcher.blocked(reloaded)).toContain('The selected parent is unavailable.')
  }))

  it('refreshes workers, providers before the selected live catalog, and Git state on Agent draft refresh', () => withTestLayoutBridge(async () => {
    const order: string[] = []
    using listProviders = vi.spyOn(workerAgent, 'listAvailableProviders').mockImplementation(async () => {
      order.push('listAvailableProviders')
      return create(ListAvailableProvidersResponseSchema, {
        providers: [
          { provider: AgentProvider.CODEX },
          { provider: AgentProvider.CLAUDE_CODE },
        ],
      })
    })
    using refreshCatalog = vi.spyOn(workerAgent, 'refreshProviderOptionCatalog').mockImplementation(async (_workerId, req) => {
      order.push(`refreshCatalog:${req.provider}`)
      return create(RefreshProviderOptionCatalogResponseSchema, {
        provider: create(AvailableAgentProviderSchema, {
          ...(req.provider !== undefined
            ? { provider: req.provider }
            : {}),
        }),
      })
    })
    using getGitInfo = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue(create(GetGitInfoResponseSchema, {
      isGitRepo: true,
      repoRoot: '/checkout',
      mainWorktreeRoot: '/checkout',
      repoDirName: 'checkout',
      isRepoRoot: true,
      currentBranch: 'main',
      attachedBranch: 'main',
    }))
    using getGitFileStatus = vi.spyOn(workerGit, 'getGitFileStatus').mockResolvedValue(create(GetGitFileStatusResponseSchema, {
      repoRoot: '/checkout',
      files: [],
    }))

    const { draft, launcher, refetch } = setup('agent')
    await waitFor(() => expect(listProviders).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(getGitInfo).toHaveBeenCalledTimes(1))

    order.length = 0
    refetch.mockClear()
    listProviders.mockClear()
    refreshCatalog.mockClear()
    getGitInfo.mockClear()
    getGitFileStatus.mockClear()

    await launcher.refresh(draft.id)

    expect(refetch).toHaveBeenCalledOnce()
    expect(getGitInfo).toHaveBeenCalledOnce()
    expect(getGitFileStatus).toHaveBeenCalledOnce()
    expect(order).toEqual(['listAvailableProviders', `refreshCatalog:${AgentProvider.CODEX}`])
    expect(refreshCatalog).toHaveBeenCalledTimes(1)
  }))

  it('refreshes workers, shells, and Git state on Terminal draft refresh', () => withTestLayoutBridge(async () => {
    using listShells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      $typeName: 'leapmux.v1.ListAvailableShellsResponse',
      shells: ['/bin/zsh', '/bin/bash'],
      defaultShell: '/bin/zsh',
    })
    using getGitInfo = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue(create(GetGitInfoResponseSchema, {}))

    const { draft, launcher, refetch } = setup('terminal')
    await waitFor(() => expect(listShells).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(getGitInfo).toHaveBeenCalledTimes(1))

    refetch.mockClear()
    listShells.mockClear()
    getGitInfo.mockClear()

    await launcher.refresh(draft.id)

    expect(refetch).toHaveBeenCalledOnce()
    expect(listShells).toHaveBeenCalledOnce()
    expect(getGitInfo).toHaveBeenCalledOnce()
  }))

  it('shows refreshing state on the header button and deduplicates concurrent refreshes', () => withTestLayoutBridge(async () => {
    let resolveProviders!: () => void
    let callCount = 0
    using listProviders = vi.spyOn(workerAgent, 'listAvailableProviders').mockImplementation(() => {
      callCount += 1
      const response = create(ListAvailableProvidersResponseSchema, {
        providers: [
          { provider: AgentProvider.PI },
        ],
      })
      if (callCount === 1)
        return Promise.resolve(response)
      return new Promise((resolve) => {
        resolveProviders = () => resolve(response)
      })
    })
    using refreshCatalog = vi.spyOn(workerAgent, 'refreshProviderOptionCatalog').mockResolvedValue(
      create(RefreshProviderOptionCatalogResponseSchema, {
        provider: create(AvailableAgentProviderSchema, { provider: AgentProvider.PI }),
      }),
    )
    using _gitInfo = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue(create(GetGitInfoResponseSchema, {}))

    const { draft, launcher } = setup('agent')
    await waitFor(() => expect(listProviders).toHaveBeenCalledTimes(1))

    const button = screen.getByTestId('launcher-refresh')
    expect(button).not.toHaveAttribute('data-refreshing', 'true')

    fireEvent.click(button)
    await waitFor(() => expect(button).toHaveAttribute('data-refreshing', 'true'))

    // Second refresh while in flight returns the same promise and does not trigger another scan.
    const second = launcher.refresh(draft.id)
    expect(listProviders).toHaveBeenCalledTimes(2)

    resolveProviders()
    await second
    expect(refreshCatalog).toHaveBeenCalledTimes(1)
    expect(refreshCatalog).toHaveBeenCalledWith('host', { provider: AgentProvider.PI }, expect.anything())
    await waitFor(() => expect(button).not.toHaveAttribute('data-refreshing', 'true'))
  }))

  it('disables refresh when draft is not editing and hands refresh ownership to Full view overlay cleanly', () => withTestLayoutBridge(async () => {
    using listProviders = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(
      create(ListAvailableProvidersResponseSchema, {
        providers: [
          { provider: AgentProvider.PI },
        ],
      }),
    )
    using refreshCatalog = vi.spyOn(workerAgent, 'refreshProviderOptionCatalog').mockResolvedValue(
      create(RefreshProviderOptionCatalogResponseSchema, {
        provider: create(AvailableAgentProviderSchema, { provider: AgentProvider.PI }),
      }),
    )
    using _gitInfo = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue(create(GetGitInfoResponseSchema, {}))

    const { draft, drafts, launcher, refetch } = setup('agent', true, [], undefined, true, undefined, true)
    await waitFor(() => expect(listProviders).toHaveBeenCalledTimes(1))

    // Non-editing phase: button is disabled and launcher.refresh is a no-op.
    drafts.update(draft.id, { phase: 'sending' })
    const button = screen.getByTestId('launcher-refresh')
    expect(button).toBeDisabled()
    refetch.mockClear()
    listProviders.mockClear()
    refreshCatalog.mockClear()
    await launcher.refresh(draft.id)
    expect(refetch).not.toHaveBeenCalled()
    expect(listProviders).not.toHaveBeenCalled()
    expect(refreshCatalog).not.toHaveBeenCalled()

    // Restoring editing + expanding into Full view transfers refresh ownership cleanly.
    drafts.update(draft.id, { phase: 'editing' })
    launcher.expand(draft.id)
    await waitFor(() => expect(screen.getByTestId('launcher-full-view')).toBeInTheDocument())
    await waitFor(() => expect(listProviders).toHaveBeenCalledTimes(1))
    refetch.mockClear()
    listProviders.mockClear()
    refreshCatalog.mockClear()

    await launcher.refresh(draft.id)
    expect(refetch).toHaveBeenCalledOnce()
    expect(listProviders).toHaveBeenCalledOnce()
    expect(refreshCatalog).toHaveBeenCalledOnce()

    // Collapsing back restores tile refresh ownership.
    launcher.collapse(draft.id)
    await waitFor(() => expect(screen.getByTestId('tab-launcher')).toBeInTheDocument())
    refetch.mockClear()
    listProviders.mockClear()
    refreshCatalog.mockClear()

    await launcher.refresh(draft.id)
    expect(refetch).toHaveBeenCalledOnce()
    expect(listProviders).toHaveBeenCalledOnce()
    expect(refreshCatalog).toHaveBeenCalledOnce()
  }))

  it('invalidates an in-flight refresh when switching launcher modes so the new mode refreshes immediately', () => withTestLayoutBridge(async () => {
    let resolveProviders!: () => void
    let callCount = 0
    using listProviders = vi.spyOn(workerAgent, 'listAvailableProviders').mockImplementation(() => {
      callCount += 1
      const response = create(ListAvailableProvidersResponseSchema, {
        providers: [
          { provider: AgentProvider.PI },
        ],
      })
      if (callCount === 1)
        return Promise.resolve(response)
      return new Promise((resolve) => {
        resolveProviders = () => resolve(response)
      })
    })
    using _refreshCatalog = vi.spyOn(workerAgent, 'refreshProviderOptionCatalog').mockResolvedValue(
      create(RefreshProviderOptionCatalogResponseSchema, {
        provider: create(AvailableAgentProviderSchema, { provider: AgentProvider.PI }),
      }),
    )
    using listShells = vi.spyOn(workerTerminal, 'listAvailableShells').mockResolvedValue({
      $typeName: 'leapmux.v1.ListAvailableShellsResponse',
      shells: ['/bin/zsh'],
      defaultShell: '/bin/zsh',
    })
    using _gitInfo = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue(create(GetGitInfoResponseSchema, {}))

    const { draft, drafts, launcher } = setup('agent')
    await waitFor(() => expect(listProviders).toHaveBeenCalledTimes(1))

    const staleRefresh = launcher.refresh(draft.id)
    await waitFor(() => expect(screen.getByTestId('launcher-refresh')).toHaveAttribute('data-refreshing', 'true'))

    // Switch mode while the Agent refresh is still pending: refreshing clears immediately.
    drafts.update(draft.id, { mode: 'terminal' })
    await waitFor(() => expect(screen.getByTestId('launcher-refresh')).not.toHaveAttribute('data-refreshing', 'true'))
    await waitFor(() => expect(listShells).toHaveBeenCalledTimes(1))

    // Terminal mode can refresh right away without being blocked by the stale Agent promise.
    listShells.mockClear()
    await launcher.refresh(draft.id)
    expect(listShells).toHaveBeenCalledOnce()

    // Stale Agent promise resolving afterward does not disturb the new mode's state.
    resolveProviders()
    await staleRefresh
    expect(screen.getByTestId('launcher-refresh')).not.toHaveAttribute('data-refreshing', 'true')
  }))

  it('keeps each greeting when its draft changes mode or expands and preserves the launch context', () => withTestLayoutBridge(async () => {
    const { draft, launcher } = setup('agent', false, [], undefined, true, undefined, true)
    const greeting = draftGreeting(draft.id)
    const headingFor = (text: string) => {
      const heading = within(screen.getByTestId('tab-launcher')).getByTestId('launcher-heading')
      expect(heading).not.toHaveClass(srOnly)
      expect(within(heading).getByTestId('draft-greeting').textContent).toBe(text)
      return heading
    }
    headingFor(greeting)
    expect(screen.queryByTestId('launcher-new-workspace-note')).toBeNull()
    launcher.changeMode(draft, 'terminal')
    expect(draft.mode).toBe('terminal')
    headingFor(greeting)
    launcher.expand(draft.id)
    await waitFor(() => expect(screen.getByTestId('launcher-full-view')).toBeInTheDocument())
    expect(headingFor(greeting)).toHaveClass(launcherCss.headingRow)
    launcher.collapse(draft.id)
    await waitFor(() => expect(screen.getByTestId('tab-launcher')).toBeInTheDocument())
    headingFor(greeting)
    cleanup()

    const parentTab: Tab = {
      type: TabType.AGENT,
      id: 'parent-1',
      title: 'Parent agent',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
      agentProvider: AgentProvider.CODEX,
      agentStatus: AgentStatus.ACTIVE,
    }
    const child = setup('agent', false, [parentTab], parentTab.id, true, undefined, true)
    const childGreeting = draftGreeting(child.draft.id)
    expect(headingFor(childGreeting)).toHaveTextContent('New Child Tab')
    child.launcher.expand(child.draft.id)
    await waitFor(() => expect(screen.getByTestId('launcher-full-view')).toBeInTheDocument())
    expect(headingFor(childGreeting)).toHaveTextContent('New Child Tab')
    cleanup()

    const fork = setup('agent', false, [parentTab], parentTab.id, true, { forkId: parentTab.id }, true)
    const forkGreeting = draftGreeting(fork.draft.id)
    expect(headingFor(forkGreeting)).toHaveTextContent('Fork Agent')
    fork.launcher.expand(fork.draft.id)
    await waitFor(() => expect(screen.getByTestId('launcher-full-view')).toBeInTheDocument())
    expect(headingFor(forkGreeting)).toHaveTextContent('Fork Agent')
    cleanup()
  }))

  it('shows a greeting and explains where the first tab opens on the welcome screen', () => withTestLayoutBridge(async () => {
    const stores = createTestTabStores('ws-welcome')
    const repoGitStore = createRepoGitStore()
    const drafts = createDraftTabStore()
    const welcomeLauncher = useLauncher({
      metadata: stores.metadata,
      drafts,
      view: stores.view,
      selection: stores.selection,
      layout: stores.layoutStore,
      activeWorkspace: () => null,
      writable: () => true,
      ready: () => true,
      retry: vi.fn(),
      creation: createTestTabCreation(stores),
      browser: vi.fn(async () => true),
      computer: vi.fn(async () => true),
      selectWorkspace: vi.fn(),
      selectTab: vi.fn(),
      openChildFile: vi.fn(),
      pins: createCheckoutPinsStore({
        online: () => true,
        visible: () => true,
        repoGit: repoGitStore,
        retryablePinEdits: () => [],
        retryPinEdit: vi.fn(),
      }),
    })
    render(withPreferences(() => (
      <TabLauncher
        draft={welcomeLauncher.welcomeDraft()}
        launcher={welcomeLauncher}
        view={stores.view}
        repoGitStore={repoGitStore}
        activity={() => undefined}
      />
    )))
    const welcomeHeading = screen.getByTestId('launcher-heading')
    expect(draftGreetings).toContain(welcomeHeading.textContent)
    expect(screen.getByTestId('launcher-new-workspace-note')).toHaveTextContent(
      'Opens in a new workspace. It can use any folder or machine. Only your devices and Workers can read its title.',
    )
    expect(welcomeHeading).toHaveClass(launcherCss.headingRow)
    expect(welcomeHeading).not.toHaveClass(srOnly)
  }))

  it('prepends a prepared skill into a mounted standard agent draft while preserving existing prompt text', () => withTestLayoutBridge(async () => {
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    const { draft, launcher } = setup('agent', true, [], undefined, true, { initialPrompt: 'check billing' })
    const editor = await waitForPromptEditor()
    expect(editor.textContent).toContain('check billing')
    expect(launcher.prependDraftPrompt(draft.id, '/review ')).toBe(true)
    expect(draft.forms.agent.prompt).toBe('/review check billing')
    await waitFor(() => expect(editor.textContent).toContain('/review check billing'))
  }))

  it('prepends a prepared skill into a mounted Fork agent draft through ForkLaunchFields writePromptRef', () => withTestLayoutBridge(async () => {
    const source = {
      type: TabType.AGENT,
      id: 'fork-source-prepend',
      title: 'Source agent',
      workspaceId: 'ws-test',
      parentTabId: '',
      workerId: 'host',
      workingDir: '/checkout',
      agentProvider: AgentProvider.CODEX,
      agentStatus: AgentStatus.ACTIVE,
    } as const
    using _git = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({} as never)
    using _providers = vi.spyOn(workerAgent, 'listAvailableProviders').mockResolvedValue(availableProvidersResponse([AgentProvider.CODEX]))
    using _source = vi.spyOn(workerAgent, 'listAgents').mockResolvedValue(create(ListAgentsResponseSchema, {
      agents: [
        {
          id: source.id,
          workerId: source.workerId,
          agentProvider: source.agentProvider,
          status: source.agentStatus,
          activityState: AgentActivityState.IDLE,
          supportsFork: true,
        },
      ],
    }))
    const { draft, launcher } = setup('agent', true, [source], undefined, true, { forkId: source.id, initialPrompt: 'focus on retries' })
    const editor = await waitForPromptEditor()
    expect(editor.textContent).toContain('focus on retries')
    expect(launcher.prependDraftPrompt(draft.id, '$deploy ')).toBe(true)
    expect(draft.forms.agent.prompt).toBe('$deploy focus on retries')
    await waitFor(() => expect(editor.textContent).toContain('$deploy focus on retries'))
  }))
})
