/// <reference types="vitest/globals" />
import type { GatewayUnavailableReason } from '~/components/shell/createWorkerReconnect'
import { create } from '@bufbuild/protobuf'
import { render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import * as platformBridgeModule from '~/api/platformBridge'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import {
  SshErrorCode,
  SshHostConfigSchema,
  SshHostSchema,
  SshHostStage,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import * as systemInfo from '~/lib/systemInfo'
import { WorkerContextMenu } from './WorkerContextMenu'

const showInfoToast = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', () => ({ showInfoToast }))

const copyTextToClipboard = vi.hoisted(() => vi.fn(async (_text: string) => true))
vi.mock('~/lib/clipboard', () => ({ copyTextToClipboard }))

// Mock the modules that affect visibility.
vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    desktopHub: () => null,
    isTunnelAvailable: vi.fn(() => false),
  }
})

function renderMenu(opts?: { hasTunnels?: boolean, autoRegistered?: boolean, online?: boolean, workerMention?: string }) {
  const onAddTunnel = vi.fn()
  const onDeleteAllTunnels = vi.fn()
  const onDeregister = vi.fn()
  const insert = vi.fn(() => true)

  render(() => (
    <ContextSelectionComposer.Provider value={() => ({
      title: 'Recent agent',
      insert,
      formatSourcePath: path => path,
    })}
    >
      <WorkerContextMenu
        worker={{
          info: {
            name: 'test',
            os: 'linux',
            arch: 'amd64',
            homeDir: '/home',
            version: '1.0',
            commitHash: '',
            buildTime: '',
            updatedAt: Date.now(),
          },
          autoRegistered: opts?.autoRegistered ?? false,
          online: opts?.online ?? true,
          hasTunnels: opts?.hasTunnels ?? false,
          onAddTunnel,
          onDeleteAllTunnels,
          onDeregister,
        }}
        workerMention={opts?.workerMention}
      />
    </ContextSelectionComposer.Provider>
  ))

  // Open the dropdown.
  const trigger = screen.getByRole('button')
  trigger.click()

  return {
    onAddTunnel,
    onDeleteAllTunnels,
    onDeregister,
    insert,
  }
}

describe('WorkerContextMenu', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    showInfoToast.mockClear()
    copyTextToClipboard.mockClear()
    copyTextToClipboard.mockImplementation(async () => true)
  })

  it('separates Mention from Worker info and Deregister', () => {
    const { insert } = renderMenu({ workerMention: 'Worker test_name' })
    const items = Array.from(document.querySelector('menu')!.children, item =>
      item.tagName === 'HR'
        ? 'divider'
        : item.textContent?.trim())
    expect(items[0]).toContain('linux (amd64)')
    expect(items.slice(1)).toEqual([
      'divider',
      'Mention in Chat',
      'divider',
      'Deregister…',
    ])
    screen.getByTestId('worker-mention-button').click()
    expect(insert).toHaveBeenCalledExactlyOnceWith('[Worker test_name](leapmux:worker/test_name)', 'inline')
  })

  it('places Check Agents and Developer Tools directly below Mention in Chat and above SSH and tunnel items', async () => {
    const { isTunnelAvailable } = await import('~/api/platformBridge')
    vi.mocked(isTunnelAvailable).mockReturnValue(true)
    const onCheckAgents = vi.fn()
    const onDevtools = vi.fn()
    const onRestartHermesGateway = vi.fn()
    render(() => (
      <ContextSelectionComposer.Provider value={() => ({
        title: 'Recent agent',
        insert: vi.fn(() => true),
        formatSourcePath: path => path,
      })}
      >
        <WorkerContextMenu
          worker={{
            info: {
              name: 'build-box',
              os: 'linux',
              arch: 'amd64',
              homeDir: '/home',
              version: '1.0',
              commitHash: '',
              buildTime: '',
              updatedAt: Date.now(),
            },
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onCheckAgents,
            onDevtools,
            onRestartHermesGateway,
            onDeregister: vi.fn(),
          }}
          workerMention="Worker build-box"
        />
      </ContextSelectionComposer.Provider>
    ))
    screen.getByRole('button').click()
    const items = Array.from(document.querySelector('menu')!.children, item =>
      item.tagName === 'HR'
        ? 'divider'
        : item.textContent?.trim())
    const mentionIdx = items.indexOf('Mention in Chat')
    const checkAgentsIdx = items.indexOf('Check Agents…')
    const devToolsIdx = items.indexOf('Developer Tools…')
    const tunnelIdx = items.indexOf('Add Tunnel…')
    expect(mentionIdx).toBeGreaterThan(-1)
    expect(checkAgentsIdx).toBe(mentionIdx + 1)
    expect(devToolsIdx).toBe(checkAgentsIdx + 1)
    expect(items.indexOf('Restart Hermes Gateway…')).toBe(devToolsIdx + 1)
    screen.getByText('Restart Hermes Gateway…').click()
    expect(onRestartHermesGateway).toHaveBeenCalledOnce()
    expect(tunnelIdx).toBeGreaterThan(devToolsIdx)

    screen.getByTestId('worker-menu-check-agents').click()
    expect(onCheckAgents).toHaveBeenCalledOnce()

    screen.getByTestId('worker-menu-devtools').click()
    expect(onDevtools).toHaveBeenCalledOnce()
  })

  it('separates Add Tunnel from Worker info when onDevtools is omitted and separates Developer tools when no composer is mounted', async () => {
    const { isTunnelAvailable } = await import('~/api/platformBridge')
    vi.mocked(isTunnelAvailable).mockReturnValue(true)

    renderMenu({ online: true })
    const itemsWithoutDevTools = Array.from(document.querySelector('menu')!.children, item =>
      item.tagName === 'HR'
        ? 'divider'
        : item.textContent?.trim())
    const tunnelIdx = itemsWithoutDevTools.indexOf('Add Tunnel…')
    expect(tunnelIdx).toBeGreaterThan(0)
    expect(itemsWithoutDevTools[tunnelIdx - 1]).toBe('divider')

    // Render without ContextSelectionComposer while passing both workerMention and onDevtools.
    document.body.innerHTML = ''
    render(() => (
      <WorkerContextMenu
        worker={{
          info: {
            name: 'build-box',
            os: 'linux',
            arch: 'amd64',
            homeDir: '/home',
            version: '1.0',
            commitHash: '',
            buildTime: '',
            updatedAt: Date.now(),
          },
          autoRegistered: false,
          online: true,
          hasTunnels: false,
          onAddTunnel: vi.fn(),
          onDeleteAllTunnels: vi.fn(),
          onDevtools: vi.fn(),
          onDeregister: vi.fn(),
        }}
        workerMention="Worker build-box"
      />
    ))
    screen.getByRole('button').click()
    const itemsNoComposer = Array.from(document.querySelector('menu')!.children, item =>
      item.tagName === 'HR'
        ? 'divider'
        : item.textContent?.trim())
    const devToolsIdx = itemsNoComposer.indexOf('Developer Tools…')
    expect(devToolsIdx).toBeGreaterThan(0)
    expect(itemsNoComposer[devToolsIdx - 1]).toBe('divider')
  })

  it('"add tunnel..." hidden when tunnel not available', async () => {
    const { isTunnelAvailable } = await import('~/api/platformBridge')
    vi.mocked(isTunnelAvailable).mockReturnValue(false)

    renderMenu()
    expect(screen.queryByText('Add Tunnel…')).not.toBeInTheDocument()
  })

  it('"add tunnel..." visible when tunnels are available and worker is online', async () => {
    const { isTunnelAvailable } = await import('~/api/platformBridge')
    vi.mocked(isTunnelAvailable).mockReturnValue(true)

    renderMenu({ online: true })
    expect(screen.getByText('Add Tunnel…')).toBeInTheDocument()
  })

  it('"add tunnel..." hidden when worker is offline while keeping delete-all for existing tunnels', async () => {
    const { isTunnelAvailable } = await import('~/api/platformBridge')
    vi.mocked(isTunnelAvailable).mockReturnValue(true)

    renderMenu({ online: false, hasTunnels: true })
    expect(screen.queryByText('Add Tunnel…')).not.toBeInTheDocument()
    expect(screen.getByText('Delete All Desktop Tunnels…')).toBeInTheDocument()
  })

  it('clicking "add tunnel..." calls onAddTunnel', async () => {
    const { isTunnelAvailable } = await import('~/api/platformBridge')
    vi.mocked(isTunnelAvailable).mockReturnValue(true)

    const { onAddTunnel } = renderMenu()
    screen.getByText('Add Tunnel…').click()
    expect(onAddTunnel).toHaveBeenCalled()
  })

  it.each([
    ['online', true],
    ['offline', false],
  ])('"deregister..." visible for a manually-registered %s worker', (_label, online) => {
    renderMenu({ autoRegistered: false, online })
    expect(screen.getByText('Deregister…')).toBeInTheDocument()
  })

  it('"deregister..." hidden for a connected bundled worker', () => {
    // The hub refuses this request while the bundled worker is connected, so
    // the menu item would always fail.
    renderMenu({ autoRegistered: true, online: true })
    expect(screen.queryByText('Deregister…')).not.toBeInTheDocument()
  })

  it('"deregister..." visible for an offline bundled worker', () => {
    // An orphan from a lost solo state file stays offline for ever, and this
    // item is the only way that the browser can remove it.
    renderMenu({ autoRegistered: true, online: false })
    expect(screen.getByText('Deregister…')).toBeInTheDocument()
  })

  describe('copying worker info', () => {
    it('copies the info JSON and confirms', async () => {
      renderMenu()
      screen.getByText('linux (amd64)').click()

      await waitFor(() => expect(copyTextToClipboard).toHaveBeenCalled())
      expect(copyTextToClipboard.mock.calls[0]?.[0]).toContain('linux')
      expect(showInfoToast).toHaveBeenCalledWith('Worker info copied to clipboard')
    })

    // The toast used to fire unconditionally, so it claimed success on any
    // platform without a clipboard (a non-secure origin exposes none) and even
    // when there was nothing to copy at all.
    it('stays silent when the copy does not land', async () => {
      copyTextToClipboard.mockImplementation(async () => false)
      renderMenu()
      screen.getByText('linux (amd64)').click()

      await waitFor(() => expect(copyTextToClipboard).toHaveBeenCalled())
      expect(showInfoToast).not.toHaveBeenCalled()
    })
  })

  describe('ssh host actions', () => {
    function makeSshHost(state: SshHostState, gatewayWorkerId = 'gw-1') {
      return {
        gatewayWorkerId,
        host: create(SshHostSchema, {
          id: 'ssh-1',
          workerId: 'w-1',
          config: create(SshHostConfigSchema, {
            target: 'gpu-box',
            displayName: 'GPU Box',
            user: 'alice',
            port: 2222,
          }),
          status: create(SshHostStatusSchema, { state }),
        }),
      }
    }

    it('shows ssh target, disconnect, edit, and remove actions when connected', () => {
      const entry = makeSshHost(SshHostState.CONNECTED)
      const onDisconnect = vi.fn()
      const onEdit = vi.fn()
      const onRemove = vi.fn()
      render(() => (
        <WorkerContextMenu
          worker={{
            info: {
              name: 'gpu-box',
              os: 'linux',
              arch: 'arm64',
              homeDir: '/home/alice',
              version: '0.4.0',
              commitHash: '',
              buildTime: '',
              updatedAt: Date.now(),
            },
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onDeregister: vi.fn(),
          }}
          sshHost={entry}
          sshActions={{
            onVerifyKey: vi.fn(),
            onConnect: vi.fn(),
            onDisconnect,
            onEdit,
            onRemove,
          }}
        />
      ))
      screen.getByRole('button').click()

      expect(screen.getByText('alice@gpu-box:2222')).toBeInTheDocument()
      expect(screen.getByText('GPU Box')).toBeInTheDocument()
      expect(screen.queryByText('Gateway:')).not.toBeInTheDocument()
      expect(screen.getByText('Disconnect SSH')).toBeInTheDocument()
      expect(screen.getByText('Edit SSH Host…')).toBeInTheDocument()
      expect(screen.getByText('Remove SSH Host…')).toBeInTheDocument()
      expect(screen.queryByText('Deregister…')).not.toBeInTheDocument()

      screen.getByText('Disconnect SSH').click()
      screen.getByText('Edit SSH Host…').click()
      screen.getByText('Remove SSH Host…').click()
      expect(onDisconnect).toHaveBeenCalledExactlyOnceWith(entry)
      expect(onEdit).toHaveBeenCalledExactlyOnceWith(entry)
      expect(onRemove).toHaveBeenCalledExactlyOnceWith(entry)
    })

    it('shows Gateway row and includes gateway in copied JSON when gatewayName is supplied', async () => {
      const entry = makeSshHost(SshHostState.CONNECTED, 'gw-bastion')
      render(() => (
        <WorkerContextMenu
          worker={{
            info: {
              name: 'gpu-box',
              os: 'linux',
              arch: 'arm64',
              homeDir: '/home/alice',
              version: '0.4.0',
              commitHash: '',
              buildTime: '',
              updatedAt: Date.now(),
            },
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onDeregister: vi.fn(),
          }}
          sshHost={entry}
          gatewayName="VPC Bastion"
          sshActions={{
            onVerifyKey: vi.fn(),
            onConnect: vi.fn(),
            onDisconnect: vi.fn(),
            onEdit: vi.fn(),
            onRemove: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()

      expect(screen.getByText('Gateway:')).toBeInTheDocument()
      expect(screen.getByText('VPC Bastion')).toBeInTheDocument()

      screen.getByText('VPC Bastion').click()
      await waitFor(() => expect(copyTextToClipboard).toHaveBeenCalled())
      const copied = JSON.parse(copyTextToClipboard.mock.calls[0]![0]) as Record<string, unknown>
      expect(copied.gateway).toBe('VPC Bastion')
      expect(copied.sshTarget).toBe('alice@gpu-box:2222')
    })

    it('keeps Deregister... accessible on an SSH-linked Worker when SSH management is unavailable', () => {
      const entry = makeSshHost(SshHostState.CONNECTED)
      const onDeregister = vi.fn()
      render(() => (
        <WorkerContextMenu
          worker={{
            info: null,
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onDeregister,
          }}
          sshHost={entry}
        />
      ))
      screen.getByRole('button').click()

      expect(screen.queryByText('Disconnect SSH')).not.toBeInTheDocument()
      expect(screen.queryByText('Remove SSH Host…')).not.toBeInTheDocument()
      screen.getByText('Deregister…').click()
      expect(onDeregister).toHaveBeenCalledOnce()
    })

    it.each([
      ['disconnected', SshHostState.DISCONNECTED, 'Reconnect SSH'],
      ['failed', SshHostState.ERROR, 'Reconnect SSH'],
      ['connected', SshHostState.CONNECTED, 'Reconnect SSH'],
      ['connecting', SshHostState.CONNECTING, 'Reconnect SSH'],
      ['reconnecting', SshHostState.RECONNECTING, 'Reconnect SSH'],
    ])('dispatches reconnect and any independent disconnect for a %s SSH host', (_label, state, expectedLabel) => {
      const entry = makeSshHost(state)
      const onConnect = vi.fn()
      const onDisconnect = vi.fn()
      const onVerifyKey = vi.fn()
      const run = vi.fn()
      render(() => (
        <WorkerContextMenu
          sshHost={entry}
          sshAction={{
            kind: 'ssh',
            menuLabel: 'Reconnect SSH',
            busy: false,
            run,
          }}
          sshActions={{
            onVerifyKey,
            onConnect,
            onDisconnect,
            onEdit: vi.fn(),
            onRemove: vi.fn(),
          }}
        />
      ))
      const trigger = screen.getByRole('button')
      trigger.click()

      expect(screen.getByText(expectedLabel)).toBeInTheDocument()
      screen.getByText(expectedLabel).click()
      expect(run).toHaveBeenCalledOnce()
      expect(onDisconnect).not.toHaveBeenCalled()
      trigger.click()
      if (state === SshHostState.ERROR || state === SshHostState.DISCONNECTED) {
        expect(screen.queryByRole('menuitem', { name: 'Disconnect SSH' })).not.toBeInTheDocument()
      }
      else {
        screen.getByRole('menuitem', { name: 'Disconnect SSH' }).click()
        expect(onDisconnect).toHaveBeenCalledExactlyOnceWith(entry)
        expect(run).toHaveBeenCalledOnce()
      }
      expect(onConnect).not.toHaveBeenCalled()
      expect(onVerifyKey).not.toHaveBeenCalled()
    })

    it.each([
      ['offline', 'The SSH gateway is offline.'],
      ['refused', 'The connection to the Hub is unavailable.'],
      ['unavailable', 'The SSH gateway is unavailable.'],
    ] as const)('disables only connection actions when the gateway is %s', (reason, description) => {
      const entry = makeSshHost(SshHostState.CONNECTED, 'second')
      const onDisconnect = vi.fn()
      const run = vi.fn()
      render(() => (
        <WorkerContextMenu
          sshHost={entry}
          gatewayUnavailableReason={reason}
          sshActions={{
            onConnect: vi.fn(),
            onVerifyKey: vi.fn(),
            onDisconnect,
            onEdit: vi.fn(),
            onRemove: vi.fn(),
          }}
          sshAction={{
            kind: 'ssh',
            menuLabel: 'Reconnect SSH',
            busy: false,
            run,
          }}
        />
      ))
      screen.getByRole('button').click()
      for (const item of ['Reconnect SSH', 'Disconnect SSH']) {
        const button = screen.getByRole('menuitem', { name: item })
        expect(button).toBeDisabled()
        expect(button).toHaveAccessibleDescription(description)
        button.click()
      }
      expect(run).not.toHaveBeenCalled()
      expect(onDisconnect).not.toHaveBeenCalled()
      expect(screen.queryByText('Gateway offline')).toBeNull()
      expect(screen.getByText('Edit SSH Host…')).toBeEnabled()
    })

    it('explains why the SSH connect item is disabled while a connection is in progress and prefers gateway unavailability', () => {
      const entry = makeSshHost(SshHostState.RECONNECTING, 'second')
      const [reason, setReason] = createSignal<GatewayUnavailableReason>()
      render(() => (
        <WorkerContextMenu
          sshHost={entry}
          gatewayUnavailableReason={reason()}
          sshActions={{
            onConnect: vi.fn(),
            onVerifyKey: vi.fn(),
            onDisconnect: vi.fn(),
            onEdit: vi.fn(),
            onRemove: vi.fn(),
          }}
          sshAction={{
            kind: 'ssh',
            menuLabel: 'Reconnect SSH',
            busy: true,
            run: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const connect = screen.getByRole('menuitem', { name: 'Reconnect SSH' })
      const disconnect = screen.getByRole('menuitem', { name: 'Disconnect SSH' })
      expect(connect).toBeDisabled()
      expect(connect).toHaveAccessibleDescription('SSH connection is in progress.')
      expect(disconnect).toBeEnabled()

      setReason('offline')
      expect(connect).toBeDisabled()
      expect(connect).toHaveAccessibleDescription('The SSH gateway is offline.')
      expect(disconnect).toBeDisabled()
      expect(disconnect).toHaveAccessibleDescription('The SSH gateway is offline.')
    })

    it('keeps management available when an open SSH menu loses the relay', () => {
      const entry = makeSshHost(SshHostState.CONNECTED)
      const [reason, setReason] = createSignal<GatewayUnavailableReason>()
      const run = vi.fn()
      const onDisconnect = vi.fn()
      const onEdit = vi.fn()
      render(() => (
        <WorkerContextMenu
          sshHost={entry}
          gatewayUnavailableReason={reason()}
          sshActions={{
            onConnect: vi.fn(),
            onVerifyKey: vi.fn(),
            onDisconnect,
            onEdit,
            onRemove: vi.fn(),
          }}
          sshAction={{
            kind: 'ssh',
            menuLabel: 'Reconnect SSH',
            busy: false,
            run,
          }}
        />
      ))
      screen.getByRole('button').click()
      const menu = screen.getByRole('list')
      const connect = within(menu).getByRole('menuitem', { name: 'Reconnect SSH' })
      const disconnect = within(menu).getByRole('menuitem', { name: 'Disconnect SSH' })
      expect(connect).toBeEnabled()
      expect(disconnect).toBeEnabled()

      setReason('offline')
      expect(within(menu).queryByText('Gateway offline')).not.toBeInTheDocument()
      expect(connect).toBeDisabled()
      expect(disconnect).toBeDisabled()
      expect(connect).toHaveAccessibleDescription('The SSH gateway is offline.')
      expect(disconnect).toHaveAccessibleDescription('The SSH gateway is offline.')
      setReason('refused')
      expect(menu).toBeVisible()
      expect(connect).toBeDisabled()
      expect(disconnect).toBeDisabled()
      expect(connect).toHaveAccessibleDescription('The connection to the Hub is unavailable.')
      expect(disconnect).toHaveAccessibleDescription('The connection to the Hub is unavailable.')
      connect.click()
      disconnect.click()
      expect(run).not.toHaveBeenCalled()
      expect(onDisconnect).not.toHaveBeenCalled()

      const edit = within(menu).getByRole('menuitem', { name: 'Edit SSH Host…' })
      expect(edit).toBeEnabled()
      edit.click()
      expect(onEdit).toHaveBeenCalledExactlyOnceWith(entry)
    })

    it.each(['refresh', 'streams', 'wake'] as const)('activates the distinct %s item once and separates groups', (kind) => {
      const run = vi.fn()
      const entry = makeSshHost(SshHostState.ERROR, 'other')
      entry.host.status!.errorCode = SshErrorCode.HOST_KEY_CHANGED
      const onVerifyKey = vi.fn()
      render(() => (
        <WorkerContextMenu
          sshHost={entry}
          workerAction={{
            kind,
            menuLabel: 'Retry',
            busy: false,
            run,
          }}
          sshActions={{
            onConnect: vi.fn(),
            onVerifyKey,
            onDisconnect: vi.fn(),
            onEdit: vi.fn(),
            onRemove: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const menu = document.querySelector('menu')!
      expect(menu.querySelector('hr:first-child, hr + hr')).toBeNull()
      screen.getByText('Retry').click()
      screen.getByText('Verify Key').click()
      expect(run).toHaveBeenCalledOnce()
      expect(onVerifyKey).toHaveBeenCalledExactlyOnceWith(entry)
    })

    it('renders Sign In via SSH when auth is required and restricts Forget saved password to local desktop gateways', () => {
      const authRequiredEntry = {
        gatewayWorkerId: 'gw-local',
        host: create(SshHostSchema, {
          id: 'ssh-auth',
          workerId: 'w-1',
          config: create(SshHostConfigSchema, { target: 'prod-api', displayName: 'Prod API' }),
          status: create(SshHostStatusSchema, {
            state: SshHostState.ERROR,
            errorCode: SshErrorCode.AUTH_REQUIRED,
            stage: SshHostStage.AWAITING_AUTH,
          }),
        }),
      }
      const onConnect = vi.fn()
      const onForgetPassword = vi.fn()
      const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue({
        mode: 'tauri-desktop-solo',
        tunnels: true,
        localWorker: false,
        appControl: true,
        windowControl: true,
        systemPermissions: true,
        localSolo: true,
        sshInteractiveAuth: true,
        seeThroughWindow: false,
      })

      try {
        const localRender = render(() => (
          <WorkerContextMenu
            sshHost={authRequiredEntry}
            isLocalGateway={true}
            sshActions={{
              onVerifyKey: vi.fn(),
              onConnect,
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
              onForgetPassword,
            }}
          />
        ))
        screen.getByRole('button').click()

        expect(screen.getByText('Sign In via SSH')).toBeInTheDocument()
        expect(screen.queryByText('Reconnect SSH')).not.toBeInTheDocument()
        const forgetBtn = screen.getByTestId('worker-menu-forget-ssh-password')
        expect(forgetBtn).toHaveTextContent('Forget Saved Password')

        screen.getByText('Sign In via SSH').click()
        forgetBtn.click()
        expect(onConnect).toHaveBeenCalledExactlyOnceWith(authRequiredEntry)
        expect(onForgetPassword).toHaveBeenCalledExactlyOnceWith(authRequiredEntry)
        localRender.unmount()

        authRequiredEntry.host.config!.nonInteractiveOnly = true
        const batch = render(() => (
          <WorkerContextMenu
            sshHost={authRequiredEntry}
            isLocalGateway
            sshActions={{
              onVerifyKey: vi.fn(),
              onConnect,
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
              onForgetPassword,
            }}
          />
        ))
        screen.getByRole('button').click()
        expect(screen.queryByText('Sign In via SSH')).not.toBeInTheDocument()
        expect(screen.getByTestId('worker-menu-forget-ssh-password')).toBeEnabled()
        screen.getByText('Reconnect SSH').click()
        expect(onConnect).toHaveBeenCalledTimes(2)
        batch.unmount()
        authRequiredEntry.host.config!.nonInteractiveOnly = false

        // Remote gateway keeps Reconnect SSH and hides Forget saved password even when sshInteractiveAuth is true.
        const remoteRender = render(() => (
          <WorkerContextMenu
            sshHost={authRequiredEntry}
            isLocalGateway={false}
            sshActions={{
              onVerifyKey: vi.fn(),
              onConnect,
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
              onForgetPassword,
            }}
          />
        ))
        screen.getByRole('button').click()
        expect(screen.getByText('Reconnect SSH')).toBeInTheDocument()
        expect(screen.queryByText('Sign In via SSH')).not.toBeInTheDocument()
        expect(screen.queryByTestId('worker-menu-forget-ssh-password')).not.toBeInTheDocument()
        remoteRender.unmount()

        // Non-interactive capability keeps Reconnect SSH and hides Forget saved password even on local gateway.
        capsSpy.mockReturnValue({
          mode: 'web',
          tunnels: false,
          localWorker: false,
          appControl: false,
          windowControl: false,
          systemPermissions: false,
          localSolo: false,
          sshInteractiveAuth: false,
          seeThroughWindow: false,
        })
        render(() => (
          <WorkerContextMenu
            sshHost={authRequiredEntry}
            isLocalGateway={true}
            sshActions={{
              onVerifyKey: vi.fn(),
              onConnect,
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
              onForgetPassword,
            }}
          />
        ))
        screen.getByRole('button').click()
        expect(screen.getByText('Reconnect SSH')).toBeInTheDocument()
        expect(screen.queryByText('Sign In via SSH')).not.toBeInTheDocument()
        expect(screen.queryByTestId('worker-menu-forget-ssh-password')).not.toBeInTheDocument()
      }
      finally {
        capsSpy.mockRestore()
      }
    })
  })

  describe('developer tools action', () => {
    it('renders Developer tools… for a registered Worker and omits it for an unlinked SSH host', () => {
      const onDevtools = vi.fn()
      const { unmount } = render(() => (
        <WorkerContextMenu
          worker={{
            info: null,
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onDevtools,
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const item = screen.getByTestId('worker-menu-devtools')
      expect(item).toHaveTextContent('Developer Tools…')
      item.click()
      expect(onDevtools).toHaveBeenCalledOnce()
      unmount()

      const onAutomationRuns = vi.fn()
      const { unmount: unmountOnline } = render(() => (
        <WorkerContextMenu
          worker={{
            info: null,
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onAutomationRuns,
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const runsItem = screen.getByTestId('worker-menu-automation-runs')
      expect(runsItem).toHaveTextContent('Automation Runs…')
      runsItem.click()
      expect(onAutomationRuns).toHaveBeenCalledOnce()
      unmountOnline()

      const { unmount: unmountOffline } = render(() => (
        <WorkerContextMenu
          worker={{
            info: null,
            autoRegistered: false,
            online: false,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onAutomationRuns: vi.fn(),
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      expect(screen.getByTestId('worker-menu-automation-runs')).toBeDisabled()
      unmountOffline()

      render(() => (
        <WorkerContextMenu
          sshHost={{
            gatewayWorkerId: 'gw-1',
            host: create(SshHostSchema, {
              id: 'ssh-unlinked',
              config: create(SshHostConfigSchema, { target: 'box' }),
              status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
            }),
          }}
          sshActions={{
            onVerifyKey: vi.fn(),
            onConnect: vi.fn(),
            onDisconnect: vi.fn(),
            onEdit: vi.fn(),
            onRemove: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      expect(screen.queryByTestId('worker-menu-devtools')).not.toBeInTheDocument()
    })
  })

  describe('rename action', () => {
    it('renders Rename when onRename is provided and invokes it on click', () => {
      const onRename = vi.fn()
      render(() => (
        <WorkerContextMenu
          onRename={onRename}
          worker={{
            info: null,
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const item = screen.getByTestId('worker-menu-rename')
      expect(item).toHaveTextContent('Rename')
      item.click()
      expect(onRename).toHaveBeenCalledOnce()
    })

    it('omits Rename when onRename is undefined', () => {
      render(() => (
        <WorkerContextMenu
          worker={{
            info: null,
            autoRegistered: false,
            online: false,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      expect(screen.queryByTestId('worker-menu-rename')).not.toBeInTheDocument()
    })
  })

  describe('version mismatch and SSH update action', () => {
    it('shows the Hub version and a single pair of lifecycle actions for SSH', () => {
      const hubSpy = vi.spyOn(systemInfo, 'getBackendBuildInfo').mockReturnValue({
        version: '0.0.1-dev',
        commitHash: 'fad9377',
        commitTime: '',
        buildTime: '',
        branch: 'main',
      })
      try {
        const open = vi.fn()
        const entry = {
          gatewayWorkerId: 'gw-1',
          host: create(SshHostSchema, {
            id: 'h-1',
            workerId: 'w-ssh',
            config: create(SshHostConfigSchema, { target: 'devbox' }),
            status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
          }),
        }
        render(() => (
          <WorkerContextMenu
            worker={{
              workerLifecycle: {
                open,
                observe: vi.fn(),
                availability: () => ({ restart: '', stop: '' }),
              },
              info: {
                name: 'devbox',
                os: 'linux',
                arch: 'amd64',
                homeDir: '/home/dev',
                version: '0.0.1-dev',
                commitHash: 'f9a8603',
                buildTime: '',
                updatedAt: 1,
              },
              autoRegistered: false,
              online: true,
              hasTunnels: false,
              onAddTunnel: vi.fn(),
              onDeleteAllTunnels: vi.fn(),
              onDeregister: vi.fn(),
            }}
            sshHost={entry}
            sshActions={{
              onVerifyKey: vi.fn(),
              onConnect: vi.fn(),
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
            }}
          />
        ))

        screen.getByRole('button').click()
        expect(screen.getByText('Hub version:')).toBeInTheDocument()
        expect(screen.getByText('0.0.1-dev (fad9377) (mismatch)')).toBeInTheDocument()

        expect(screen.queryByTestId('worker-menu-update-ssh')).toBeNull()
        expect(screen.getAllByText('Stop Worker…')).toHaveLength(1)
        screen.getByText('Restart Worker…').click()
        expect(open).toHaveBeenCalledExactlyOnceWith('restart')
      }
      finally {
        hubSpy.mockRestore()
      }
    })

    it('attaches disabled lifecycle reasons via DisabledReasonMenuItem without inline status rows', () => {
      const [availability, setAvailability] = createSignal({
        restart: 'This Worker shares a process with the Hub.',
        stop: 'This Worker shares a process with the Hub.',
      })
      render(() => (
        <WorkerContextMenu
          worker={{
            workerLifecycle: {
              open: vi.fn(),
              observe: vi.fn(),
              availability,
            },
            info: null,
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const restart = screen.getByTestId('worker-menu-restart')
      const stop = screen.getByTestId('worker-menu-stop')
      expect(restart).toBeDisabled()
      expect(stop).toBeDisabled()
      expect(screen.queryByRole('status')).toBeNull()
      expect(restart).toHaveAccessibleDescription('This Worker shares a process with the Hub.')
      expect(stop).toHaveAccessibleDescription('This Worker shares a process with the Hub.')

      setAvailability({
        restart: 'Restart LeapMux Desktop to replace this Worker.',
        stop: 'Stop this Worker on its own device.',
      })
      expect(screen.queryByRole('status')).toBeNull()
      expect(restart).toHaveAccessibleDescription('Restart LeapMux Desktop to replace this Worker.')
      expect(stop).toHaveAccessibleDescription('Stop this Worker on its own device.')

      setAvailability({ restart: '', stop: '' })
      expect(restart).toBeEnabled()
      expect(stop).toBeEnabled()
      expect(restart).not.toHaveAttribute('aria-describedby')
      expect(stop).not.toHaveAttribute('aria-describedby')
    })

    it('offers Change Icon & Color when online and disables it with a reason when offline', () => {
      const onEditAppearance = vi.fn()
      const onlineView = render(() => (
        <WorkerContextMenu
          worker={{
            info: null,
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onEditAppearance,
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const item = screen.getByTestId('worker-menu-appearance')
      expect(item).toHaveTextContent('Change Icon & Color…')
      expect(item).toBeEnabled()
      item.click()
      expect(onEditAppearance).toHaveBeenCalledOnce()
      onlineView.unmount()

      render(() => (
        <WorkerContextMenu
          worker={{
            info: null,
            autoRegistered: false,
            online: false,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onEditAppearance: vi.fn(),
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const offlineItem = screen.getByTestId('worker-menu-appearance')
      expect(offlineItem).toBeDisabled()
      expect(offlineItem).toHaveAccessibleDescription('Reconnect the Worker to change its icon and color.')
    })

    it('places section dividers around Change Icon & Color cleanly with and without Worker info rows', () => {
      // No info rows, no tunnels, appearance is the first item -> no leading <hr>, one divider before Deregister.
      const withoutInfo = render(() => (
        <WorkerContextMenu
          worker={{
            info: null,
            autoRegistered: false,
            online: false,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onEditAppearance: vi.fn(),
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const menuNoInfo = screen.getByTestId('worker-menu-appearance').closest('menu')!
      expect(menuNoInfo.querySelector('hr:first-child, hr + hr')).toBeNull()
      expect(menuNoInfo.querySelectorAll('hr')).toHaveLength(1)
      withoutInfo.unmount()

      // With info rows, appearance as sole primary action, tunnels, and Deregister -> three dividers (info | primary | tunnels | destructive).
      render(() => (
        <WorkerContextMenu
          worker={{
            info: {
              name: 'GPU Box',
              os: 'linux',
              arch: 'amd64',
              homeDir: '/home/dev',
              version: '1.0.0',
              commitHash: 'abc1234',
              commitTime: '',
              branch: 'main',
              buildTime: '2026-01-01',
              sshHostsEnabled: false,
              sshAvailable: false,
              sshManaged: false,
              updatedAt: 1,
            },
            autoRegistered: false,
            online: true,
            hasTunnels: false,
            onAddTunnel: vi.fn(),
            onDeleteAllTunnels: vi.fn(),
            onEditAppearance: vi.fn(),
            onDeregister: vi.fn(),
          }}
        />
      ))
      screen.getByRole('button').click()
      const menuWithInfo = screen.getByTestId('worker-menu-appearance').closest('menu')!
      expect(menuWithInfo.querySelector('hr:first-child, hr + hr')).toBeNull()
      expect(menuWithInfo.querySelectorAll('hr')).toHaveLength(3)
    })
  })
})
