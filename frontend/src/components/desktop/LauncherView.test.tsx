import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { KEY_BROWSER_PREFS, localStorageClearForTests, localStorageGet, resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { pageTitle, resetPageTitleForTests, setWorkspaceTitle } from '~/lib/pageTitle'
import { applyTheme, DEFAULT_THEME_VALUE } from '~/lib/themeStore'
import { deferred } from '~/test-support/async'
import { TEST_USER_ID } from '~/test-support/testAccount'
import { LauncherView } from './LauncherView'

const bridgeMocks = vi.hoisted(() => ({
  getRuntimeState: vi.fn(),
  getStartupInfo: vi.fn(),
  checkFullDiskAccess: vi.fn(),
  launcherPermissions: vi.fn(),
  restart: vi.fn(),
  restoreWindowGeometry: vi.fn(),
  connectDistributed: vi.fn(),
  connectSolo: vi.fn(),
  getDesktopLogFile: vi.fn(),
}))

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    desktopHub: () => null,
    getRuntimeState: bridgeMocks.getRuntimeState,
    restoreWindowGeometry: bridgeMocks.restoreWindowGeometry,
    platformBridge: {
      ...actual.platformBridge,
      getStartupInfo: bridgeMocks.getStartupInfo,
      checkFullDiskAccess: bridgeMocks.checkFullDiskAccess,
      launcherPermissions: bridgeMocks.launcherPermissions,
      restart: bridgeMocks.restart,
      connectDistributed: bridgeMocks.connectDistributed,
      connectSolo: bridgeMocks.connectSolo,
      getDesktopLogFile: bridgeMocks.getDesktopLogFile,
    },
  }
})

describe('LauncherView', () => {
  beforeEach(() => {
    window.history.replaceState({}, '', '/?cleanup_error=lease%20release%20failed')
    bridgeMocks.getRuntimeState.mockResolvedValue({ shellMode: 'launcher', connected: false })
    bridgeMocks.getStartupInfo.mockResolvedValue({
      config: {
        mode: '',
        hub_url: '',
        window_width: 0,
        window_height: 0,
        window_mode: 'normal',
      },
      buildInfo: {
        version: '',
        commitHash: '',
        commitTime: '',
        buildTime: '',
        branch: '',
      },
    })
    bridgeMocks.checkFullDiskAccess.mockResolvedValue(true)
    bridgeMocks.restart.mockReset()
    bridgeMocks.connectSolo.mockReset().mockResolvedValue({ status: 'connected' })
    bridgeMocks.launcherPermissions.mockReset().mockImplementation(async ({ enabled = false }) => ({
      enabled,
      recording: false,
      control: true,
      file_steps: ['Open *Full Disk Access* and click *+*.', 'Choose *LeapMux Desktop* in Applications, and click *Add*.', '*Bypass System Protections* / Choose Folders', '*OK* / *Turn On Full Disk Access*'],
      recording_steps: ['Turn on *LeapMux Computer Use*.'],
      control_steps: [],
      password: 'Click Quit Later.',
      problem: '',
    }))
    bridgeMocks.restoreWindowGeometry.mockResolvedValue(undefined)
    bridgeMocks.connectDistributed.mockReset()
    bridgeMocks.connectDistributed.mockResolvedValue(undefined)
    bridgeMocks.getDesktopLogFile.mockReset()
    bridgeMocks.getDesktopLogFile.mockResolvedValue('/state/desktop/logs/start.log')
    localStorageClearForTests()
    applyTheme(DEFAULT_THEME_VALUE)
  })

  afterEach(() => {
    localStorageClearForTests()
    resetPageTitleForTests()
    applyTheme(DEFAULT_THEME_VALUE)
  })

  it('resets a stale workspace title to the base app title on mount', async () => {
    setWorkspaceTitle('Old Workspace', 'Old Tab')
    render(() => <LauncherView onConnected={() => {}} />)
    expect(await screen.findByText('lease release failed')).toBeInTheDocument()
    expect(pageTitle()).toBe('LeapMux Web')
    expect(document.title).toBe('LeapMux Web')
  })

  it('surfaces a cleanup warning carried across committed navigation', async () => {
    render(() => <LauncherView onConnected={() => {}} />)
    expect(await screen.findByText('lease release failed')).toBeInTheDocument()
  })

  // This view renders OUTSIDE every provider (see app.tsx), and it is the only
  // surface in the app that does. That is exactly why it carries no theme
  // control: every stored preference is scoped to an account, and the launcher
  // exists before there is a hub connection, let alone an account.
  it('offers no theme picker', async () => {
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    expect(screen.queryByTestId('theme-chooser')).toBeNull()
  })

  // The load-bearing half of the pair: with no provider above it, the palette
  // still has to be right, and `~/lib/themeStore` is what answers.
  it('paints the default palette with no provider above it', async () => {
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    expect(document.documentElement.getAttribute('data-ui-theme')).toBe('default')
  })

  // With NO ACCOUNT SET, which is the state the launcher actually renders in:
  // it is the screen shown before there is a hub connection, let alone an
  // identity. Every account-scoped read and write throws there, so a component
  // that touched storage would take the render down.
  //
  // The suite signs itself in (see `vitest.setup.ts`), so the account has to be
  // dropped here. Asserting "no key was written" under the suite's account
  // would pass for free -- `beforeEach` clears the store -- and would still
  // pass if the launcher read storage on every render.
  it('renders with no account set, so it touches no account-scoped key', async () => {
    resetStorageAccountForTests()
    try {
      render(() => <LauncherView onConnected={() => {}} />)
      await screen.findByText('lease release failed')
      expect(document.documentElement.getAttribute('data-ui-theme')).toBe('default')
    }
    finally {
      setStorageAccountForTests(TEST_USER_ID)
    }
    expect(localStorageGet(KEY_BROWSER_PREFS)).toBeUndefined()
  })

  // The shell decides the launch state, because only it knows both the launch
  // arguments and the cached tray setting, and it knows them before this view
  // exists. This is the one seam that carries the decision from
  // `getStartupInfo` into `restoreWindowGeometry`, and a one-sided edit to
  // either end would leave a login launch silently opening a window.
  it('forwards the shell launch decision into the geometry restore', async () => {
    bridgeMocks.getStartupInfo.mockResolvedValue({
      config: {
        mode: '',
        hub_url: '',
        window_width: 1280,
        window_height: 800,
        window_mode: 'maximized',
      },
      buildInfo: {
        version: '',
        commitHash: '',
        commitTime: '',
        buildTime: '',
        branch: '',
      },
      launchVisibility: 'hidden',
    })

    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')

    await vi.waitFor(() => {
      expect(bridgeMocks.restoreWindowGeometry).toHaveBeenCalledWith(1280, 800, 'maximized', 'hidden')
    })
  })

  /** Selects the distributed mode card and types a Hub URL. */
  async function chooseDistributed(hubUrl: string) {
    fireEvent.click(await screen.findByRole('button', { name: /Distributed/ }))
    fireEvent.input(await screen.findByLabelText('Hub URL'), {
      target: { value: hubUrl },
    })
  }

  // E3: the distributed branch runs its connect call and then hands control
  // over, exactly as the solo branch does -- it does not wait for the shell to
  // replace the page.
  it('runs onConnected once after a distributed connect succeeds', async () => {
    const onConnected = vi.fn()
    render(() => <LauncherView onConnected={onConnected} />)
    await screen.findByText('lease release failed')

    await chooseDistributed('https://hub.example')
    fireEvent.click(await screen.findByRole('button', { name: 'Connect' }))

    await vi.waitFor(() => {
      expect(onConnected).toHaveBeenCalledTimes(1)
    })
    expect(bridgeMocks.connectDistributed).toHaveBeenCalledExactlyOnceWith('https://hub.example')
  })

  // A failure restores the launcher and reports why, and no connection is
  // announced.
  it('shows the message when a distributed connect fails', async () => {
    const onConnected = vi.fn()
    bridgeMocks.connectDistributed.mockReset()
    bridgeMocks.connectDistributed.mockRejectedValue(new Error('no such hub'))
    render(() => <LauncherView onConnected={onConnected} />)
    await screen.findByText('lease release failed')

    await chooseDistributed('https://hub.example')
    fireEvent.click(await screen.findByRole('button', { name: 'Connect' }))

    expect(await screen.findByText('no such hub')).toBeInTheDocument()
    expect(onConnected).not.toHaveBeenCalled()
    expect(bridgeMocks.connectDistributed).toHaveBeenCalledExactlyOnceWith('https://hub.example')
  })

  describe('enter in the Hub URL field', () => {
    async function renderDistributed(hubUrl: string) {
      const onConnected = vi.fn()
      render(() => <LauncherView onConnected={onConnected} />)
      await screen.findByText('lease release failed')
      await chooseDistributed(hubUrl)
      return {
        onConnected,
        field: screen.getByLabelText('Hub URL'),
      }
    }

    it('connects to the Hub', async () => {
      const { onConnected, field } = await renderDistributed('  hub.example  ')

      fireEvent.keyDown(field, { key: 'Enter' })

      await vi.waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1))
      expect(bridgeMocks.connectDistributed).toHaveBeenCalledExactlyOnceWith('hub.example')
    })

    it.each([
      ['an empty address', ''],
      ['a blank address', '   '],
      ['an invalid address', 'https://'],
    ])('does nothing for %s, for which Connect is disabled', async (_label, hubUrl) => {
      const { field } = await renderDistributed(hubUrl)
      expect(screen.getByRole('button', { name: 'Connect' })).toBeDisabled()

      fireEvent.keyDown(field, { key: 'Enter' })

      expect(bridgeMocks.connectDistributed).not.toHaveBeenCalled()
    })

    it.each([
      [
        'another key',
        { key: 'a' },
      ],
      [
        'an Enter that commits IME text',
        { key: 'Enter', isComposing: true },
      ],
      [
        'an Enter that WebKit reports after the composition',
        { key: 'Enter', keyCode: 229 },
      ],
      [
        'a held Enter',
        { key: 'Enter', repeat: true },
      ],
    ])('ignores %s', async (_label, init) => {
      const { field } = await renderDistributed('https://hub.example')

      fireEvent.keyDown(field, init)

      expect(bridgeMocks.connectDistributed).not.toHaveBeenCalled()
    })

    it('starts no second connection while one is in progress', async () => {
      const pending = deferred<void>()
      bridgeMocks.connectDistributed.mockReturnValue(pending.promise)
      const { onConnected, field } = await renderDistributed('https://hub.example')

      fireEvent.keyDown(field, { key: 'Enter' })
      fireEvent.keyDown(field, { key: 'Enter' })
      expect(screen.getByRole('button', { name: 'Connecting…' })).toBeDisabled()
      pending.resolve()

      await vi.waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1))
      fireEvent.keyDown(field, { key: 'Enter' })
      expect(bridgeMocks.connectDistributed).toHaveBeenCalledTimes(1)
    })

    it('tries again after a failure', async () => {
      bridgeMocks.connectDistributed.mockRejectedValueOnce(new Error('no such hub'))
      const { onConnected, field } = await renderDistributed('https://hub.example')
      fireEvent.keyDown(field, { key: 'Enter' })
      expect(await screen.findByText('no such hub')).toBeInTheDocument()
      expect(onConnected).not.toHaveBeenCalled()

      fireEvent.keyDown(field, { key: 'Enter' })

      await vi.waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1))
      expect(bridgeMocks.connectDistributed).toHaveBeenCalledTimes(2)
    })
  })

  it('returns to the original card with Escape and remembers the address', async () => {
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    expect(screen.queryByRole('button', { name: 'Connect' })).toBeNull()
    await chooseDistributed('example.org')
    fireEvent.keyDown(window, { key: 'Escape' })
    await vi.waitFor(() => expect(screen.getByRole('button', { name: /Distributed/ })).toHaveFocus())
    expect(screen.queryByLabelText('Hub URL')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /Distributed/ }))
    expect(await screen.findByLabelText('Hub URL')).toHaveValue('example.org')
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    expect(screen.queryByLabelText('Hub URL')).toBeNull()
  })

  it('launches immediately on Solo with access and leaves a failed launch on the first page', async () => {
    bridgeMocks.connectSolo.mockRejectedValueOnce(new Error('busy'))
    const connected = vi.fn()
    render(() => <LauncherView onConnected={connected} />)
    await screen.findByText('lease release failed')
    const card = screen.getByRole('button', { name: /Solo/ })
    fireEvent.click(card)
    expect(await screen.findByText(/Could not launch.*busy/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Launch' })).toBeNull()
    fireEvent.click(card)
    await vi.waitFor(() => expect(connected).toHaveBeenCalledTimes(1))
  })

  // The log belongs to the error: a start screen without a problem shows no path.
  it('shows the log file with an error and hides it with the error', async () => {
    window.history.replaceState({}, '', '/')
    bridgeMocks.connectDistributed.mockReset()
    bridgeMocks.connectDistributed.mockRejectedValue(new Error('no such hub'))
    render(() => <LauncherView onConnected={() => {}} />)
    await chooseDistributed('https://hub.example')
    expect(screen.queryByTestId('desktop-log-file')).toBeNull()

    fireEvent.click(await screen.findByRole('button', { name: 'Connect' }))

    expect(await screen.findByText('/state/desktop/logs/start.log')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Open Log Folder' })).toBeInTheDocument()

    fireEvent.input(screen.getByLabelText('Hub URL'), {
      target: { value: 'https://hub2.example' },
    })
    expect(screen.queryByText('no such hub')).toBeNull()
    expect(screen.queryByTestId('desktop-log-file')).toBeNull()
  })

  it('renders Lucide icons on mode cards and an outline Full Disk Access button without emoji', async () => {
    bridgeMocks.checkFullDiskAccess.mockResolvedValue(false)
    const { container } = render(() => <LauncherView onConnected={() => {}} />)

    const soloButton = screen.getByRole('button', { name: /Solo/ })
    const distributedButton = screen.getByRole('button', { name: /Distributed/ })
    expect(soloButton.querySelector('svg')).not.toBeNull()
    expect(distributedButton.querySelector('svg')).not.toBeNull()
    await screen.findByText('lease release failed')
    fireEvent.click(soloButton)
    const fdaButton = await screen.findByRole('button', { name: 'Open System Settings' })
    await vi.waitFor(() => expect(fdaButton.closest('[inert]')).toBeNull())
    expect(fdaButton).toHaveClass('outline')
    const steps = screen.getByRole('list')
    expect(steps.tagName).toBe('OL')
    expect(steps.children).toHaveLength(4)
    expect(steps.children[0]).toHaveTextContent('Open Full Disk Access and click +.')
    expect(steps.children[1]).toHaveTextContent('Choose LeapMux Desktop in Applications, and click Add.')
    expect(steps.children[2]).toHaveTextContent(/Bypass System Protections.*Choose Folders/)
    expect(steps.children[3]).toHaveTextContent(/OK.*Turn On Full Disk Access/)
    expect(screen.queryByText('LeapMux restarts once when you launch it.')).toBeNull()
    expect(screen.getByRole('button', { name: 'Launch' })).toBeDisabled()
    expect(container.textContent).not.toMatch(/[\u{1F4BB}\u{1F310}\u{1F512}]/u)
  })

  it('allows a single restart only on Launch with partial optional grants', async () => {
    bridgeMocks.checkFullDiskAccess.mockResolvedValueOnce(false)
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    const toggle = await screen.findByRole('switch', { name: 'Computer Use' })
    expect(toggle).not.toBeChecked()
    fireEvent.click(toggle)
    expect(await screen.findByText('Record the screen')).toBeInTheDocument()
    expect(bridgeMocks.launcherPermissions).toHaveBeenCalledWith({ enabled: true })
    const connect = screen.getByRole('button', { name: 'Launch' })
    await vi.waitFor(() => expect(connect).toBeEnabled(), { timeout: 3000 })
    expect(screen.getByText('LeapMux restarts once when you launch it.')).toBeInTheDocument()
    expect(bridgeMocks.restart).not.toHaveBeenCalled()
    fireEvent.click(connect)
    await vi.waitFor(() => expect(bridgeMocks.restart).toHaveBeenCalledTimes(1))
    expect(bridgeMocks.launcherPermissions).toHaveBeenCalledWith({ connectAfterRestart: true })
  })

  it('does not ask about the helper on a later launch with access', async () => {
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    await vi.waitFor(() => expect(bridgeMocks.connectSolo).toHaveBeenCalledOnce())
    expect(screen.queryByRole('switch')).toBeNull()
    expect(bridgeMocks.launcherPermissions).not.toHaveBeenCalled()
  })

  it('checks direct access only after local opt-in and offers a retry after denial', async () => {
    bridgeMocks.checkFullDiskAccess.mockResolvedValue(false)
    const state = { enabled: false, recording: false, control: false, file_steps: [], control_steps: [], recording_steps: [], problem: '', direct_access: 'Click Allow.' }
    bridgeMocks.launcherPermissions.mockImplementation(async ({ enabled, verifyScreen }) => {
      if (verifyScreen)
        throw new Error('denied')
      return { ...state, enabled: enabled === true, recording: enabled === true }
    })
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    const toggle = await screen.findByRole('switch', { name: 'Computer Use' })
    expect(bridgeMocks.launcherPermissions).not.toHaveBeenCalledWith({ verifyScreen: true })
    fireEvent.click(toggle)
    const retry = await screen.findByRole('button', { name: 'Check Again' })
    expect(screen.queryByText('Granted')).toBeNull()
    expect(bridgeMocks.launcherPermissions).toHaveBeenCalledWith({ verifyScreen: true })
    bridgeMocks.launcherPermissions.mockResolvedValue({ ...state, enabled: true, recording: true })
    fireEvent.click(retry)
    expect(await screen.findByText('Granted')).toBeInTheDocument()
  })

  it.each([true, false])('restores a rejected change from %s and clears the error on success', async (enabled) => {
    bridgeMocks.checkFullDiskAccess.mockResolvedValue(false)
    const state = { enabled, recording: true, control: true, file_steps: [], control_steps: [], recording_steps: [], problem: '' }
    bridgeMocks.launcherPermissions.mockResolvedValue(state)
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    const toggle = await screen.findByRole('switch', { name: 'Computer Use' })
    bridgeMocks.launcherPermissions.mockRejectedValueOnce(new Error('busy Worker'))
    fireEvent.click(toggle)
    await screen.findByText('busy Worker')
    expect((toggle as HTMLInputElement).checked).toBe(enabled)
    bridgeMocks.launcherPermissions.mockResolvedValue({ ...state, enabled: !enabled })
    fireEvent.click(toggle)
    await vi.waitFor(() => expect(screen.queryByText('busy Worker')).toBeNull())
    expect((toggle as HTMLInputElement).checked).toBe(!enabled)
  })

  it.each(['Back', 'Escape'])('ignores a late error after %s and reloads the saved toggle', async (method) => {
    bridgeMocks.checkFullDiskAccess.mockResolvedValue(false)
    const pending = deferred<void>()
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    const toggle = await screen.findByRole('switch', { name: 'Computer Use' })
    bridgeMocks.launcherPermissions.mockReturnValueOnce(pending.promise)
    fireEvent.click(toggle)
    if (method === 'Back')
      fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    else fireEvent.keyDown(window, { key: 'Escape' })
    await chooseDistributed('test.local')
    pending.reject(new Error('late rejection'))
    await pending.promise.catch(() => {})
    expect(screen.queryByText('late rejection')).toBeNull()
    fireEvent.keyDown(window, { key: 'Escape' })
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    const restored = await screen.findByRole('switch', { name: 'Computer Use' })
    await vi.waitFor(() => expect(restored).toBeEnabled())
    expect(restored).not.toBeChecked()
  })

  it('checks again on focus after revoking and restoring Screen Recording', async () => {
    bridgeMocks.checkFullDiskAccess.mockResolvedValue(false)
    let enabled = false
    let recording = true
    let checks = 0
    bridgeMocks.launcherPermissions.mockImplementation(async (request) => {
      enabled = request.enabled ?? enabled
      if (request.verifyScreen)
        checks++
      return { enabled, recording, control: true, file_steps: [], recording_steps: [], control_steps: [], problem: '' }
    })
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    fireEvent.click(await screen.findByRole('switch', { name: 'Computer Use' }))
    await vi.waitFor(() => expect(screen.getAllByText('Granted')).toHaveLength(2))
    expect(checks).toBe(1)
    recording = false
    window.dispatchEvent(new Event('focus'))
    await vi.waitFor(() => expect(screen.getAllByText('Granted')).toHaveLength(1))
    recording = true
    window.dispatchEvent(new Event('focus'))
    await vi.waitFor(() => expect(checks).toBe(2))
    expect(screen.getAllByText('Granted')).toHaveLength(2)
  })

  it('can retry after a rejected disable interrupts the direct access check', async () => {
    bridgeMocks.checkFullDiskAccess.mockResolvedValue(false)
    const pending = deferred<void>()
    const state = { enabled: true, recording: true, control: true, file_steps: [], problem: '', control_steps: [], recording_steps: [] }
    bridgeMocks.launcherPermissions.mockResolvedValueOnce({ ...state, enabled: false })
      .mockResolvedValueOnce(state)
      .mockReturnValueOnce(pending.promise)
      .mockRejectedValueOnce(new Error('disable refused'))
      .mockResolvedValue(state)
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    const toggle = await screen.findByRole('switch', { name: 'Computer Use' })
    fireEvent.click(toggle)
    await vi.waitFor(() => expect(bridgeMocks.launcherPermissions).toHaveBeenCalledWith({ verifyScreen: true }))
    fireEvent.click(toggle)
    await screen.findByText('disable refused')
    pending.resolve()
    await pending.promise
    expect(toggle).toBeChecked()
    fireEvent.click(await screen.findByRole('button', { name: 'Check Again' }))
    await vi.waitFor(() => expect(screen.getAllByText('Granted')).toHaveLength(2))
    expect(screen.queryByText('disable refused')).toBeNull()
  })

  it('keeps granted rows when a permission check fails and retries automatically', async () => {
    bridgeMocks.checkFullDiskAccess.mockResolvedValue(false)
    let phase: 'granted' | 'failed' | 'recovered' = 'granted'
    let checks = 0
    const base = { enabled: true, file_steps: [], recording_steps: [], control_steps: [] }
    bridgeMocks.launcherPermissions.mockImplementation(async (request) => {
      if (request.verifyScreen)
        return { ...base, recording: true, control: true, problem: '' }
      checks++
      if (phase === 'failed') {
        phase = 'recovered'
        return {
          ...base,
          recording: false,
          control: false,
          problem: 'Could not check Computer Use permissions right now. LeapMux will try again.',
        }
      }
      return { ...base, recording: true, control: true, problem: '' }
    })
    render(() => <LauncherView onConnected={() => {}} />)
    await screen.findByText('lease release failed')
    fireEvent.click(screen.getByRole('button', { name: /Solo/ }))
    await vi.waitFor(() => expect(screen.getAllByText('Granted')).toHaveLength(2))
    expect(checks).toBe(1)

    phase = 'failed'
    window.dispatchEvent(new Event('focus'))
    await screen.findByText('Could not check Computer Use permissions right now. LeapMux will try again.')
    // Both rows must stay Granted while the error is shown.
    expect(screen.getAllByText('Granted')).toHaveLength(2)
    // Automatic retry clears the error without losing grants.
    await vi.waitFor(() => expect(screen.queryByText('Could not check Computer Use permissions right now. LeapMux will try again.')).toBeNull(), { timeout: 3000 })
    expect(screen.getAllByText('Granted')).toHaveLength(2)
    expect(checks).toBeGreaterThanOrEqual(3)
  })

  it('shows the stop command with Copy and the log file when Solo already runs', async () => {
    window.history.replaceState({}, '', '/')
    bridgeMocks.connectSolo
      .mockResolvedValueOnce({ status: 'already_running', stopCommand: 'leapmux down' })
      .mockResolvedValueOnce({ status: 'connected' })
    const onConnected = vi.fn()
    render(() => <LauncherView onConnected={onConnected} />)

    const soloCard = await screen.findByRole('button', { name: /Solo/ })
    fireEvent.click(soloCard)

    const alert = await screen.findByTestId('solo-already-running')
    expect(alert).toHaveAttribute('role', 'alert')
    expect(alert).toHaveTextContent('LeapMux already runs in the background on this computer. Stop it with this command, then click Solo again.')
    const command = screen.getByTestId('solo-stop-command')
    expect(command.tagName).toBe('CODE')
    expect(command).toHaveTextContent('leapmux down')
    expect(screen.getByTestId('solo-stop-command-copy')).toBeInTheDocument()
    expect(screen.getByText('/state/desktop/logs/start.log')).toBeInTheDocument()
    expect(onConnected).not.toHaveBeenCalled()

    // Retrying after stopping clears the alert and connects.
    fireEvent.click(soloCard)
    await vi.waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1))
    expect(screen.queryByTestId('solo-already-running')).toBeNull()
  })
})
