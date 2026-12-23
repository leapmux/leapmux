/// <reference types="vitest/globals" />
import type {
  PlatformCapabilities,
  SshAuthDiagnostics,
  SshAuthSettings,
  SshAuthSettingsState,
} from '~/api/platformBridge'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { SshAuthSettingRow } from './SshAuthSettingRow'

const SOLO_CAPS: PlatformCapabilities = {
  mode: 'tauri-desktop-solo',
  tunnels: true,
  localWorker: false,
  appControl: true,
  windowControl: true,
  systemPermissions: true,
  localSolo: true,
  sshInteractiveAuth: true,
  seeThroughWindow: false,
}

const mockCaps = vi.hoisted(() => ({
  value: {
    mode: 'tauri-desktop-solo',
    tunnels: true,
    localWorker: false,
    appControl: true,
    windowControl: true,
    systemPermissions: true,
    localSolo: true,
    sshInteractiveAuth: true,
    seeThroughWindow: false,
  } as PlatformCapabilities,
}))

const mockGetSettings = vi.hoisted(() => vi.fn())
const mockUpdateSettings = vi.hoisted(() => vi.fn())
const mockLockCredentials = vi.hoisted(() => vi.fn())
const mockUnlisten = vi.hoisted(() => vi.fn())
const stateListeners = vi.hoisted(() => [] as Array<(diag: SshAuthDiagnostics) => void>)

vi.mock('~/api/platformBridge', () => ({
  getCapabilities: () => mockCaps.value,
  platformBridge: {
    getSshAuthSettings: (...a: unknown[]) => mockGetSettings(...a),
    updateSshAuthSettings: (...a: unknown[]) => mockUpdateSettings(...a),
    lockSshCredentials: (...a: unknown[]) => mockLockCredentials(...a),
    onSshAuthStateChanged: vi.fn(async (cb: (diag: SshAuthDiagnostics) => void) => {
      stateListeners.push(cb)
      return mockUnlisten
    }),
  },
}))

function makeState(
  settingsOverrides: Partial<SshAuthSettings> = {},
  diagOverrides: Partial<SshAuthDiagnostics> = {},
): SshAuthSettingsState {
  return {
    settings: {
      interactiveAuthEnabled: true,
      idleTimeout: '4h',
      maxLifetime: '12h',
      lockOnSleepOrScreenLock: false,
      ...settingsOverrides,
    },
    diagnostics: {
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.9p1',
      interactiveSupported: true,
      agentSource: 'login_shell',
      agentDetail: '/tmp/ssh-agent.sock',
      keyringAvailable: true,
      keyringLabel: 'macOS Keychain',
      keyringUnavailableReason: '',
      unlockedKeyCount: 2,
      sessionPasswordCount: 1,
      ...diagOverrides,
    },
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  stateListeners.length = 0
  mockCaps.value = { ...SOLO_CAPS }
  mockGetSettings.mockResolvedValue(makeState())
  mockUpdateSettings.mockImplementation(async (next: SshAuthSettings) => makeState(next))
  mockLockCredentials.mockResolvedValue(makeState().diagnostics)
})

afterEach(() => {
  cleanup()
})

describe('SshAuthSettingRow', () => {
  it('stays hidden when capabilities.sshInteractiveAuth is false', () => {
    mockCaps.value = {
      ...SOLO_CAPS,
      mode: 'web',
      sshInteractiveAuth: false,
      seeThroughWindow: false,
      localSolo: false,
    }
    const { container } = render(() => <SshAuthSettingRow />)
    expect(container.firstChild).toBeNull()
    expect(mockGetSettings).not.toHaveBeenCalled()
  })

  it('loads settings and diagnostics, updates toggles and PillGroup presets, and hides active controls when disabled', async () => {
    const { container } = render(() => <SshAuthSettingRow />)

    expect(await screen.findByTestId('ssh-auth-unlocked-summary')).toHaveTextContent('Unlocked: 2 keys · 1 password')
    expect(screen.getByTestId('ssh-auth-diag-openssh')).toHaveTextContent('OpenSSH_9.9p1 (interactive supported)')
    expect(screen.getByTestId('ssh-auth-diag-agent')).toHaveTextContent('Login shell SSH_AUTH_SOCK (/tmp/ssh-agent.sock)')
    expect(screen.getByTestId('ssh-auth-diag-keyring')).toHaveTextContent('macOS Keychain (available)')
    expect(container.querySelector('select')).toBeNull()
    expect(mockGetSettings).toHaveBeenCalledExactlyOnceWith(false)

    // Select 1 hour idle timeout pill.
    fireEvent.click(screen.getByRole('radio', { name: '1 hour' }))
    await waitFor(() => {
      expect(mockUpdateSettings).toHaveBeenCalledWith(expect.objectContaining({
        idleTimeout: '1h',
      }))
    })

    // Select 8 hours max lifetime pill.
    fireEvent.click(screen.getByRole('radio', { name: '8 hours' }))
    await waitFor(() => {
      expect(mockUpdateSettings).toHaveBeenCalledWith(expect.objectContaining({
        idleTimeout: '1h',
        maxLifetime: '8h',
      }))
    })

    // Toggle lock on sleep or screen lock ON.
    fireEvent.click(screen.getByTestId('ssh-auth-lock-on-sleep-toggle'))
    await waitFor(() => {
      expect(mockUpdateSettings).toHaveBeenCalledWith(expect.objectContaining({
        lockOnSleepOrScreenLock: true,
      }))
    })

    // Toggle interactive SSH authentication OFF -> collapses active controls.
    fireEvent.click(screen.getByTestId('ssh-auth-enabled-toggle'))
    await waitFor(() => {
      expect(mockUpdateSettings).toHaveBeenCalledWith(expect.objectContaining({
        interactiveAuthEnabled: false,
      }))
      expect(screen.queryByTestId('ssh-auth-active-controls')).not.toBeInTheDocument()
    })
  })

  it('updates unlocked counts live on ssh-auth:state-changed, locks credentials via Lock now, and refreshes diagnostics', async () => {
    mockLockCredentials.mockResolvedValueOnce({
      ...makeState().diagnostics,
      unlockedKeyCount: 0,
      sessionPasswordCount: 0,
    })
    const { unmount } = render(() => <SshAuthSettingRow />)

    expect(await screen.findByTestId('ssh-auth-unlocked-summary')).toHaveTextContent('Unlocked: 2 keys · 1 password')
    await waitFor(() => expect(stateListeners).toHaveLength(1))

    // Live state-changed event updates unlocked count without reloading settings.
    stateListeners[0]!({
      ...makeState().diagnostics,
      unlockedKeyCount: 1,
      sessionPasswordCount: 0,
    })
    await waitFor(() => {
      expect(screen.getByTestId('ssh-auth-unlocked-summary')).toHaveTextContent('Unlocked: 1 key · 0 passwords')
    })

    // Lock now invokes lockSshCredentials and displays zero counts.
    fireEvent.click(screen.getByTestId('ssh-auth-lock-now'))
    await waitFor(() => {
      expect(mockLockCredentials).toHaveBeenCalledOnce()
      expect(screen.getByTestId('ssh-auth-unlocked-summary')).toHaveTextContent('Unlocked: 0 keys · 0 passwords')
    })

    // Refresh calls getSshAuthSettings(true) and renders OpenSSH < 8.5 warning alert when unsupported.
    mockGetSettings.mockResolvedValueOnce(makeState({}, {
      sshVersion: 'OpenSSH_8.4p1',
      interactiveSupported: false,
      agentSource: 'none',
      agentDetail: '',
      keyringAvailable: false,
      keyringLabel: 'Linux Secret Service',
      keyringUnavailableReason: 'secret-tool not found',
    }))
    fireEvent.click(screen.getByTestId('ssh-auth-refresh-diagnostics'))
    await waitFor(() => {
      expect(mockGetSettings).toHaveBeenLastCalledWith(true)
      expect(screen.getByTestId('ssh-auth-openssh-warning')).toHaveTextContent(/OpenSSH_8\.4p1.*OpenSSH 8\.5/)
      expect(screen.getByTestId('ssh-auth-diag-keyring')).toHaveTextContent('Linux Secret Service (unavailable: secret-tool not found)')
    })

    unmount()
    expect(mockUnlisten).toHaveBeenCalledOnce()
  })

  it('shows error banner and reverts toggle when updateSshAuthSettings rejects', async () => {
    mockUpdateSettings.mockRejectedValueOnce(new Error('disk full'))
    render(() => <SshAuthSettingRow />)

    const toggle = await screen.findByTestId('ssh-auth-enabled-toggle') as HTMLInputElement
    await waitFor(() => expect(toggle).not.toBeDisabled())
    expect(toggle.checked).toBe(true)

    fireEvent.click(toggle)
    expect(await screen.findByTestId('ssh-auth-error')).toHaveTextContent('disk full')
    await waitFor(() => expect(toggle.checked).toBe(true))
  })

  it('clears refreshing when a setting toggle overlaps an in-flight diagnostics refresh', async () => {
    render(() => <SshAuthSettingRow />)

    const refreshBtn = await screen.findByTestId('ssh-auth-refresh-diagnostics') as HTMLButtonElement
    const lockToggle = await screen.findByTestId('ssh-auth-lock-on-sleep-toggle') as HTMLInputElement
    await waitFor(() => expect(refreshBtn).not.toBeDisabled())

    const refreshGate = deferred<SshAuthSettingsState>()
    mockGetSettings.mockReturnValueOnce(refreshGate.promise)
    fireEvent.click(refreshBtn)
    await waitFor(() => expect(refreshBtn).toBeDisabled())

    // Overlapping settings update completes while Refresh is still in flight.
    fireEvent.click(lockToggle)
    await waitFor(() => {
      expect(mockUpdateSettings).toHaveBeenCalledWith(expect.objectContaining({
        lockOnSleepOrScreenLock: true,
      }))
    })

    // Once Refresh settles, its refreshing flag must clear so Refresh becomes enabled again.
    refreshGate.resolve(makeState({ lockOnSleepOrScreenLock: false }))
    await waitFor(() => expect(refreshBtn).not.toBeDisabled())
    // Stale Refresh must not overwrite the newer toggle value.
    expect(lockToggle.checked).toBe(true)
  })

  it('prevents a stale in-flight refresh from overwriting Lock now zero counts and clears refreshing', async () => {
    render(() => <SshAuthSettingRow />)

    const refreshBtn = await screen.findByTestId('ssh-auth-refresh-diagnostics') as HTMLButtonElement
    const lockNowBtn = await screen.findByTestId('ssh-auth-lock-now') as HTMLButtonElement
    expect(await screen.findByTestId('ssh-auth-unlocked-summary')).toHaveTextContent('Unlocked: 2 keys · 1 password')

    const staleRefresh = deferred<SshAuthSettingsState>()
    mockGetSettings.mockReturnValueOnce(staleRefresh.promise)
    mockLockCredentials.mockResolvedValueOnce({
      ...makeState().diagnostics,
      unlockedKeyCount: 0,
      sessionPasswordCount: 0,
    })

    // Start Refresh, then click Lock now before Refresh resolves.
    fireEvent.click(refreshBtn)
    await waitFor(() => expect(refreshBtn).toBeDisabled())

    fireEvent.click(lockNowBtn)
    await waitFor(() => {
      expect(mockLockCredentials).toHaveBeenCalledOnce()
      expect(screen.getByTestId('ssh-auth-unlocked-summary')).toHaveTextContent('Unlocked: 0 keys · 0 passwords')
    })

    // Pre-lock Refresh resolves afterwards with stale non-zero counts.
    staleRefresh.resolve(makeState({}, { unlockedKeyCount: 2, sessionPasswordCount: 1 }))
    await waitFor(() => expect(refreshBtn).not.toBeDisabled())
    expect(screen.getByTestId('ssh-auth-unlocked-summary')).toHaveTextContent('Unlocked: 0 keys · 0 passwords')
  })
})
