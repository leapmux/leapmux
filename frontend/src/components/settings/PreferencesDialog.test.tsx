import type { SetupDiscovery } from '~/api/devtools'
import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import { MemoryRouter, Route } from '@solidjs/router'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DropdownMenuOpen } from '~/components/common/DropdownMenu'
import { UserMenuItems } from '~/components/shell/UserMenuItems'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { SetupCapabilityState, SetupNoteSeverity } from '~/generated/proto/leapmux/v1/setup_pb'
import { reportDesktopShellRefusals, resetDesktopShellStatusForTests } from '~/lib/desktopShellStatus'
import { promptForElevation, setElevationPrompter } from '~/lib/elevationPrompt'
import { accountWireDescriptors } from '~/test-support/accountSchema'
import { deferred, settle } from '~/test-support/async'
import { setupHost } from '~/test-support/devtools'
import { stubMatchMedia } from '~/test-support/matchMediaStub'

import { PreferencesDialog } from './PreferencesDialog'

const listUserSettings = vi.hoisted(() => vi.fn().mockResolvedValue({ descriptors: [], values: [] }))
const listSettings = vi.hoisted(() => vi.fn().mockResolvedValue({ descriptors: [], values: [] }))
const updateSettings = vi.hoisted(() => vi.fn())
const isAdmin = vi.hoisted(() => vi.fn(() => false))
const solo = vi.hoisted(() => vi.fn(() => false))
// Solo over local IPC: the hub asks for no step-up and reports no deadline, so
// the dialog unlocks the administration settings with no window at all.
const autoAuthenticated = vi.hoisted(() => vi.fn(() => false))
const [elevationExpiresAt, setElevationExpiresAt] = createSignal<{ seconds: bigint, nanos: number }>()
const dropElevation = vi.fn(async () => {
  setElevationExpiresAt(undefined)
})

vi.mock('~/api/clients', () => ({
  userClient: {
    listUserSettings,
    updateUserSetting: vi.fn(),
    resetUserSetting: vi.fn(),
  },
  adminSettingsClient: {
    listSettings,
    updateSettings,
    resetSettings: vi.fn(),
  },
  // The hub-wide registrations row's custom editor lists apps through this.
  appClient: {
    listApps: vi.fn().mockResolvedValue({ apps: [] }),
  },
  authClient: {},
}))

// The account behind `user()` is a real Solid SIGNAL, and `refreshUser`
// rewrites it with an equal-valued object -- exactly what the context does when
// a surface re-reads the account. A plain accessor over a fabricated object
// would track nothing, so the dialog's own reaction to a re-read could not be
// tested at all.
//
// The elevation members are real here too, not stubs: the panel renders the
// verified-session state at the top of every group that holds an
// elevation-guarded row, and `elevationExpiresAt` is what decides whether that
// state exists. A test drives it through the hoisted mock.
let dialogScope: WorkerTrustScope
const inspectMachines = vi.hoisted(() => vi.fn())
vi.mock('~/api/devtools', () => ({ inspectMachines }))
const refreshUser = vi.hoisted(() => vi.fn())
vi.mock('~/context/AuthContext', async () => {
  const { createSignal } = await import('solid-js')
  const [account, setAccount] = createSignal({ username: 'admin' })
  refreshUser.mockImplementation(() => {
    setAccount({ username: 'admin' })
    return Promise.resolve()
  })
  return {
    useOptionalAuth: () => undefined,
    useAuth: () => ({
      workerTrustScope: () => dialogScope,
      user: () => ({
        ...account(),
        isAdmin: isAdmin(),
      }),
      elevationExpiresAt,
      dropElevation,
      refreshUser,
    }),
  }
})

// `isDesktopApp` defaults to FALSE, the environment every case below was
// written for. Only the Desktop group needs the other answer.
const desktop = vi.hoisted(() => vi.fn(() => false))
vi.mock('~/lib/systemInfo', async importOriginal => ({
  ...(await importOriginal<typeof import('~/lib/systemInfo')>()),
  isSoloMode: () => solo(),
  isDesktopApp: () => desktop(),
  isAutoAuthenticated: () => autoAuthenticated(),
}))

function renderDialog(category = 'appearance') {
  return render(() => (
    <PreferencesProvider>
      <PreferencesDialog category={category} onCategory={() => {}} onClose={() => {}} />
    </PreferencesProvider>
  ))
}

/** A deadline two hours out: `isElevationCurrent` reads it as a live window. */
function inTwoHours() {
  return {
    seconds: BigInt(Math.floor(Date.now() / 1000) + 7200),
    nanos: 0,
  }
}

/** The one hub key several describes below need: a session-duration integer. */
function adminGeneralSettings() {
  return {
    descriptors: [
      {
        key: 'session_duration_seconds',
        category: 'general',
        title: 'Session duration',
        summary: '',
        order: 10,
        hiddenInSolo: false,
        restart: false,
        fields: [
          {
            name: '',
            label: 'Session duration',
            help: '',
            kind: 2,
            enumValues: [],
            unit: 'seconds',
            secret: false,
            placeholder: '',
            min: 300n,
          },
        ],
      },
    ],
    values: [],
  }
}

beforeEach(() => {
  // Call HISTORY, not the implementations (`vi.clearAllMocks` leaves those
  // alone). A test that counts the loads a dialog issues reads a per-test
  // number, rather than the running total of every test before it.
  vi.clearAllMocks()
  dialogScope = {
    signal: new AbortController().signal,
    userId: null,
    storageAccount: null,
    generation: 1,
  }
  // Every account row takes its SHAPE from this reply: the hub declares
  // each key's category, control kind, enum values and limits, and the
  // registry joins only the text a user reads onto it. A dialog that wants
  // Theme, the font stacks or the keyboard-shortcuts editor therefore needs
  // the real schema here.
  listUserSettings.mockResolvedValue({
    descriptors: accountWireDescriptors(),
    values: [],
  })
  listSettings.mockResolvedValue({ descriptors: [], values: [] })
  isAdmin.mockReturnValue(false)
  solo.mockReturnValue(false)
  desktop.mockReturnValue(false)
  autoAuthenticated.mockReturnValue(false)
  setElevationExpiresAt(undefined)
  resetDesktopShellStatusForTests()
})

afterEach(() => {
  cleanup()
  setElevationPrompter(null)
  vi.useRealTimers()
})

// The desktop shell can refuse what the account already stored: a Linux
// desktop with no status-icon library shows no tray, and an operating system
// can decline a login item. The dialog is what routes that message to a USER
// group, where until now only an admin group carried an inline error.
describe('PreferencesDialog desktop shell refusal', () => {
  it('shows the refusal on the row that owns it', async () => {
    desktop.mockReturnValue(true)
    reportDesktopShellRefusals([
      {
        setting: 'trayEnabled',
        message: 'LeapMux could not create a tray icon on this desktop',
      },
    ])
    renderDialog('desktop')

    expect((await screen.findByTestId('setting-error-desktop.trayEnabled')).textContent)
      .toContain('LeapMux could not create a tray icon on this desktop')
  })

  it('shows nothing while the shell refused nothing', async () => {
    desktop.mockReturnValue(true)
    renderDialog('desktop')

    // The row itself must be there, or the assertion below passes for the
    // wrong reason. The tray toggle, not one of the rows beneath it: those
    // stay hidden while the tray is off, which is the built-in default.
    await screen.findByText('Tray icon')
    expect(screen.queryByTestId('setting-error-desktop.trayEnabled')).toBeNull()
  })

  // The two refusable choices fail INDEPENDENTLY, so one push can be refused
  // twice and the dialog must route each message to its own row. `startOnLogin`
  // is visible here because the tray refusal does not hide it.
  it('shows every refusal of one push, each on its own row', async () => {
    desktop.mockReturnValue(true)
    reportDesktopShellRefusals([
      { setting: 'trayEnabled', message: 'no status-icon library' },
      { setting: 'startOnLogin', message: 'the system declined the login item' },
    ])
    renderDialog('desktop')

    expect((await screen.findByTestId('setting-error-desktop.trayEnabled')).textContent)
      .toContain('no status-icon library')
    expect((await screen.findByTestId('setting-error-desktop.startOnLogin')).textContent)
      .toContain('the system declined the login item')
  })
})

// The ADMIN side of the same prop is covered one level down, in
// SettingsPanel.test.tsx: `writeErrors` carrying a bare snake_case hub key
// places its message on that row. The dialog's own share of it is the wrapper
// `adminStore.state.writeError ? [adminStore.state.writeError] : []`, and
// driving a real hub write to a rejection from here needs scaffolding no case
// in this file has -- an int row does not commit on blur, and a failed write
// also surfaces through SettingRow's own error signal, so a test here would
// pass without proving which channel carried it.

describe('PreferencesDialog admin restriction', () => {
  // The hub-wide register row reaches the ADMINISTRATION side alone (see
  // ./registry/admin): an administrator gets it under Hub-Wide Apps, and the
  // user-level Apps section never lists it -- which is the whole reason the
  // admin tier exists rather than a browser-registry entry.
  it('renders the hub-wide registrations row for administrators alone', async () => {
    isAdmin.mockReturnValue(true)
    renderDialog('admin-apps')
    await waitFor(() => expect(screen.getByText('Hub-wide app registrations')).toBeTruthy())

    cleanup()
    isAdmin.mockReturnValue(false)
    renderDialog('admin-apps')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.queryByText('Hub-wide app registrations')).toBeNull()
  })

  it('shows the administration groups only to admins', async () => {
    isAdmin.mockReturnValue(true)
    // A current window, so the administration settings load on open.
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'session_duration_seconds',
          category: 'general',
          title: 'Session duration',
          summary: '',
          order: 10,
          hiddenInSolo: false,
          restart: false,
          fields: [
            {
              name: '',
              label: 'Session duration',
              help: '',
              kind: 2,
              enumValues: [],
              unit: 'seconds',
              secret: false,
              placeholder: '',
              min: 300n,
            },
          ],
        },
      ],
      values: [],
    })
    renderDialog('admin-general')
    await waitFor(() => expect(screen.getByRole('separator', { name: 'Administration' })).toBeTruthy())
    expect(screen.getByRole('separator', { name: 'Preferences' })).toBeTruthy()
    expect(screen.getByTestId('preferences-nav-admin-general')).toBeTruthy()
    expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy()

    cleanup()
    isAdmin.mockReturnValue(false)
    renderDialog()
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.queryByTestId('preferences-nav-admin-general')).toBeNull()
    expect(screen.queryByRole('separator', { name: 'Administration' })).toBeNull()
    expect(screen.getByRole('separator', { name: 'Preferences' })).toBeTruthy()
  })

  // An account re-read must leave an open panel exactly where it stands.
  //
  // Three surfaces re-read the account while this dialog is open, and one of
  // them is an editor INSIDE it: Network access stores the solo account's
  // password and then re-reads it. Each re-read replaces the User object with
  // an equal one, and the dialog derived `isAdmin` straight from it -- so
  // `adminRows` rebuilt, `<For>` reconciled by reference, and every admin
  // editor remounted. A half-typed address list was discarded, and the status
  // line of the write that caused the re-read was replaced by the empty one of
  // a fresh editor.
  it('keeps an open admin editor mounted through an account re-read', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'session_duration_seconds',
          category: 'general',
          title: 'Session duration',
          summary: '',
          order: 10,
          hiddenInSolo: false,
          restart: false,
          fields: [
            {
              name: '',
              label: 'Session duration',
              help: '',
              kind: 2,
              enumValues: [],
              unit: 'seconds',
              secret: false,
              placeholder: '',
              min: 300n,
            },
          ],
        },
      ],
      values: [],
    })
    renderDialog('admin-general')
    await waitFor(() => expect(document.querySelector('[data-setting-id="session_duration_seconds"]')).toBeTruthy())
    const row = document.querySelector('[data-setting-id="session_duration_seconds"]')

    await refreshUser()

    // The SAME node, not merely a node: a remount renders an identical row and
    // detaches this one, which every assertion about the markup would pass.
    expect(document.querySelector('[data-setting-id="session_duration_seconds"]')).toBe(row)
    expect(row!.isConnected).toBe(true)
  })

  it('marks admin groups that hold restart-class settings', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'queue_budget',
          category: 'advanced',
          title: 'Queue budgets',
          summary: '',
          order: 20,
          hiddenInSolo: false,
          restart: true,
          fields: [
            {
              name: 'relay_bytes',
              label: 'Relay',
              help: '',
              kind: 2,
              enumValues: [],
              unit: 'bytes',
              secret: false,
              placeholder: '',
            },
          ],
        },
      ],
      values: [],
    })
    renderDialog('admin-advanced')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-admin-advanced').textContent).toContain('\u26A0'))
  })

  // Derived from the VISIBLE rows, in ONE place that both the nav mark and
  // the panel warning read: a group whose restart rows are all hidden has
  // nothing in it that needs a restart, so saying so would be false.
  it('neither marks nor warns when the only restart row is hidden', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    solo.mockReturnValue(true)
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'session_duration_seconds',
          category: 'general',
          title: 'Session duration',
          summary: '',
          order: 10,
          hiddenInSolo: false,
          restart: false,
          fields: [
            {
              name: '',
              label: 'Session duration',
              help: '',
              kind: 2,
              enumValues: [],
              unit: 'seconds',
              secret: false,
              placeholder: '',
              min: 300n,
            },
          ],
        },
        {
          key: 'hidden_restart_setting',
          category: 'general',
          title: 'Hidden restart setting',
          summary: '',
          order: 20,
          hiddenInSolo: true,
          restart: true,
          fields: [
            {
              name: '',
              label: 'Hidden restart setting',
              help: '',
              kind: 1,
              enumValues: [],
              unit: '',
              secret: false,
              placeholder: '',
            },
          ],
        },
      ],
      values: [],
    })
    renderDialog('admin-general')
    await waitFor(() => expect(screen.getByText('Session duration')).toBeTruthy())
    expect(screen.getByTestId('preferences-nav-admin-general').textContent).not.toContain('\u26A0')
    expect(screen.queryByText('Changes in this group apply after a restart of the Hub.')).toBeNull()
  })

  // The nav badge and the panel warning are derived from ONE row list, so a
  // restart-class row marks both whichever source it came from. Both used to
  // read `group.admin ? adminRows() : []`, so a USER-scope restart row got
  // neither -- the badge in the list and the warning in the panel agreed
  // only because neither one could see it.
  it('marks a USER group whose row the hub declares restart-class', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: accountWireDescriptors().map(d => (d.key === 'theme'
        ? { ...d, restart: true }
        : d)),
      values: [],
    })
    renderDialog('appearance')
    await waitFor(() =>
      expect(screen.getByText('Changes in this group apply after a restart of the Hub.')).toBeTruthy())
    expect(screen.getByTestId('preferences-nav-appearance').textContent).toContain('⚠')
    // Only the group that holds it, not every user group.
    expect(screen.getByTestId('preferences-nav-chat').textContent).not.toContain('⚠')
  })

  it('renders the restart warning on restart groups', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'queue_budget',
          category: 'advanced',
          title: 'Queue budgets',
          summary: '',
          order: 20,
          hiddenInSolo: false,
          restart: true,
          fields: [
            {
              name: 'relay_bytes',
              label: 'Relay',
              help: '',
              kind: 2,
              enumValues: [],
              unit: 'bytes',
              secret: false,
              placeholder: '',
            },
          ],
        },
      ],
      values: [
        {
          key: 'queue_budget',
          valueJson: '',
          effectiveJson: '{"relay_bytes":0}',
          customized: false,
          secretSet: {},
        },
      ],
    })
    renderDialog('admin-advanced')
    await waitFor(() => expect(screen.getByText('Changes in this group apply after a restart of the Hub.')).toBeTruthy())
  })
})

// The administration settings load only when the session holds a window (or
// the hub asks for no step-up at all). The dialog otherwise offers the unlock
// entry, so opening Preferences never opens an unrequested step-up prompt.
describe('PreferencesDialog admin unlock', () => {
  it('sends no call and offers the unlock entry when the window has lapsed', async () => {
    isAdmin.mockReturnValue(true)
    renderDialog()

    await waitFor(() => expect(screen.getByTestId('preferences-nav-unlock-admin')).toBeTruthy())
    expect(screen.getByText('Administration')).toBeTruthy()
    expect(listSettings).not.toHaveBeenCalled()
  })

  it('sends no call when the window ends between render and the effects', async () => {
    vi.useFakeTimers()
    const deadline = Date.parse('2026-01-01T09:30:00Z')
    vi.setSystemTime(deadline - 1)
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt({
      seconds: BigInt(deadline / 1000),
      nanos: 0,
    })

    function EndWindowDuringRender() {
      vi.setSystemTime(deadline)
      return null
    }
    render(() => (
      <PreferencesProvider>
        <PreferencesDialog category="admin-general" onCategory={() => {}} onClose={() => {}} />
        <EndWindowDuringRender />
      </PreferencesProvider>
    ))
    await vi.advanceTimersByTimeAsync(0)

    expect(listSettings).not.toHaveBeenCalled()
    expect(screen.getByTestId('preferences-nav-unlock-admin')).toBeInTheDocument()
  })

  it('loads on open and offers no entry when the window is current', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue(adminGeneralSettings())
    renderDialog('admin-general')

    await waitFor(() => expect(listSettings).toHaveBeenCalled())
    expect(screen.queryByTestId('preferences-nav-unlock-admin')).toBeNull()
    await waitFor(() => expect(screen.getByText('Session duration')).toBeTruthy())
  })

  // Solo over local IPC: the hub asks for no step-up and reports no deadline,
  // so a missing deadline does not mean a lapsed window here.
  it('loads on open and offers no entry for an auto-authenticated administrator', async () => {
    isAdmin.mockReturnValue(true)
    autoAuthenticated.mockReturnValue(true)
    listSettings.mockResolvedValue(adminGeneralSettings())
    renderDialog('admin-general')

    await waitFor(() => expect(listSettings).toHaveBeenCalled())
    expect(screen.queryByTestId('preferences-nav-unlock-admin')).toBeNull()
    await waitFor(() => expect(screen.getByText('Session duration')).toBeTruthy())
  })

  // The transport opens the step-up prompt on the hub's refusal and rethrows
  // the refusal when the user dismisses it (one `false` covers a dismissal and
  // an absent prompter). The dialog must say why the load failed and keep the
  // entry, so the user can ask again.
  it('keeps the unlock entry and shows the refusal after the user dismisses the prompt', async () => {
    setElevationPrompter(async () => false)
    listSettings.mockImplementation(async () => {
      if (!(await promptForElevation()))
        throw new Error('permission denied: this action requires a recent sign-in')
      return { descriptors: [], values: [] }
    })
    isAdmin.mockReturnValue(true)
    renderDialog()

    fireEvent.click(await screen.findByTestId('preferences-nav-unlock-admin'))
    const alert = await waitFor(() => {
      const found = screen.getAllByRole('alert').find(el => el.getAttribute('data-variant') === 'error')
      expect(found).toBeTruthy()
      return found!
    })
    expect(alert.textContent).toContain('requires a recent sign-in')
    expect(screen.getByTestId('preferences-nav-unlock-admin')).toBeTruthy()
  })

  it('loads the catalog when another account action grants a window while Preferences is open', async () => {
    isAdmin.mockReturnValue(true)
    listSettings.mockResolvedValue(adminGeneralSettings())
    renderDialog('admin-general')

    expect(await screen.findByTestId('preferences-nav-unlock-admin')).toBeInTheDocument()
    expect(listSettings).not.toHaveBeenCalled()
    expect(screen.queryByTestId('preferences-nav-admin-general')).not.toBeInTheDocument()

    setElevationExpiresAt(inTwoHours())

    await settle()
    expect(listSettings).toHaveBeenCalledOnce()
    expect(screen.getByTestId('preferences-nav-admin-general')).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByText('Session duration')).toBeInTheDocument()
    expect(screen.queryByTestId('preferences-nav-unlock-admin')).not.toBeInTheDocument()
  })

  it('lets an in-flight Unlock load finish when its step-up updates the mirror', async () => {
    isAdmin.mockReturnValue(true)
    const catalog = deferred<ReturnType<typeof adminGeneralSettings>>()
    listSettings.mockReturnValue(catalog.promise)
    renderDialog('admin-general')

    fireEvent.click(await screen.findByTestId('preferences-nav-unlock-admin'))
    setElevationExpiresAt(inTwoHours())
    expect(listSettings).toHaveBeenCalledOnce()

    catalog.resolve(adminGeneralSettings())
    expect(await screen.findByText('Session duration')).toBeInTheDocument()
    expect(listSettings).toHaveBeenCalledOnce()
  })

  it('lets Unlock replace a pending catalogue from an ended window', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    const oldCatalogue = deferred<ReturnType<typeof adminGeneralSettings>>()
    const newCatalogue = deferred<ReturnType<typeof adminGeneralSettings>>()
    listSettings.mockReturnValueOnce(oldCatalogue.promise).mockReturnValueOnce(newCatalogue.promise)
    renderDialog('admin-general')
    expect(listSettings).toHaveBeenCalledOnce()

    setElevationExpiresAt(undefined)
    fireEvent.click(screen.getByTestId('preferences-nav-unlock-admin'))
    setElevationExpiresAt(inTwoHours())
    expect(listSettings).toHaveBeenCalledTimes(2)

    oldCatalogue.resolve(adminGeneralSettings())
    await settle()
    expect(screen.queryByText('Session duration')).not.toBeInTheDocument()
    expect(screen.getByTestId('preferences-nav-admin-apps')).toBeInTheDocument()

    newCatalogue.resolve(adminGeneralSettings())
    expect(await screen.findByText('Session duration')).toBeInTheDocument()
    expect(listSettings).toHaveBeenCalledTimes(2)
  })

  it.each(['drop', 'expiry'] as const)('hides settings in navigation, the panel, and search on %s', async (end) => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-01-01T09:30:00Z'))
    const until = {
      seconds: BigInt(Date.now() / 1000 + 60),
      nanos: 0,
    }
    isAdmin.mockReturnValue(true)
    listSettings.mockResolvedValue(adminGeneralSettings())
    setElevationExpiresAt(until)
    const onCategory = vi.fn()
    render(() => (
      <PreferencesProvider>
        <PreferencesDialog category="admin-general" onCategory={onCategory} onClose={() => {}} />
      </PreferencesProvider>
    ))
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByTestId('preferences-nav-admin-general')).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByText('Session duration')).toBeInTheDocument()
    const search = screen.getByTestId('preferences-search')
    fireEvent.input(search, {
      target: { value: 'Session duration' },
    })
    expect(screen.getByRole('button', { name: /Session duration/ })).toBeInTheDocument()
    fireEvent.input(search, {
      target: { value: '' },
    })

    if (end === 'drop') {
      fireEvent.click(screen.getByTestId('elevation-drop'))
      await vi.advanceTimersByTimeAsync(0)
      expect(dropElevation).toHaveBeenCalledOnce()
    }
    else {
      await vi.advanceTimersByTimeAsync(59_999)
      expect(screen.getByText('Session duration')).toBeInTheDocument()
      await vi.advanceTimersByTimeAsync(1)
    }

    expect(screen.queryByTestId('preferences-nav-admin-general')).not.toBeInTheDocument()
    expect(screen.queryByText('Session duration')).not.toBeInTheDocument()
    expect(screen.getByTestId('preferences-nav-admin-apps')).toBeInTheDocument()
    expect(screen.getByTestId('preferences-nav-unlock-admin')).toBeInTheDocument()
    fireEvent.input(search, {
      target: { value: 'Session duration' },
    })
    expect(screen.queryByRole('button', { name: /Session duration/ })).not.toBeInTheDocument()
    fireEvent.input(search, {
      target: { value: '' },
    })
    expect(listSettings).toHaveBeenCalledOnce()
    expect(onCategory).not.toHaveBeenCalled()

    const renewedCatalog = deferred<ReturnType<typeof adminGeneralSettings>>()
    listSettings.mockReturnValueOnce(renewedCatalog.promise)
    setElevationExpiresAt(inTwoHours())

    expect(listSettings).toHaveBeenCalledTimes(2)
    expect(screen.queryByTestId('preferences-nav-admin-general')).not.toBeInTheDocument()
    expect(screen.queryByText('Session duration')).not.toBeInTheDocument()
    expect(screen.getByTestId('preferences-nav-admin-apps')).toBeInTheDocument()
    expect(screen.queryByTestId('preferences-nav-unlock-admin')).not.toBeInTheDocument()
    fireEvent.input(search, {
      target: { value: 'Session duration' },
    })
    expect(screen.queryByRole('button', { name: /Session duration/ })).not.toBeInTheDocument()
    fireEvent.input(search, {
      target: { value: '' },
    })

    renewedCatalog.resolve(adminGeneralSettings())
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByTestId('preferences-nav-admin-general')).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByText('Session duration')).toBeInTheDocument()
    expect(listSettings).toHaveBeenCalledTimes(2)
    expect(onCategory).not.toHaveBeenCalled()
  })

  it('refreshes the catalogue when a grant arrives after expiry but before its timer runs', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-01-01T09:30:00Z'))
    isAdmin.mockReturnValue(true)
    const endsAt = inTwoHours()
    setElevationExpiresAt(endsAt)
    listSettings.mockResolvedValue(adminGeneralSettings())
    renderDialog('admin-general')
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByText('Session duration')).toBeInTheDocument()

    vi.setSystemTime(Number(endsAt.seconds) * 1000)
    const renewedCatalogue = deferred<ReturnType<typeof adminGeneralSettings>>()
    listSettings.mockReturnValueOnce(renewedCatalogue.promise)
    setElevationExpiresAt(inTwoHours())
    expect(listSettings).toHaveBeenCalledTimes(2)
    expect(screen.queryByText('Session duration')).not.toBeInTheDocument()

    renewedCatalogue.resolve(adminGeneralSettings())
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByText('Session duration')).toBeInTheDocument()
  })

  it('offers no entry and sends no call for a plain user', async () => {
    renderDialog()

    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.queryByTestId('preferences-nav-unlock-admin')).toBeNull()
    expect(screen.queryByText('Administration')).toBeNull()
    expect(listSettings).not.toHaveBeenCalled()
  })

  // The unlock entry asks for a step-up; it must not double as a report that
  // the admin catalog is empty or failed to load. A CURRENT window whose load
  // failed or described zero keys also leaves zero descriptors with nothing
  // loading, and reading that emptiness as "Administration is locked" shows
  // the entry to a user for whom a step-up changes nothing.
  it('hides the unlock entry for a failed or empty catalog, though a genuine elevation refusal keeps it', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockRejectedValue(new Error('hub unreachable'))
    renderDialog()
    await waitFor(() => expect(listSettings).toHaveBeenCalled())
    await waitFor(() => {
      const found = screen.getAllByRole('alert').find(el => el.getAttribute('data-variant') === 'error')
      expect(found).toBeTruthy()
    })
    expect(screen.queryByTestId('preferences-nav-unlock-admin')).toBeNull()
    cleanup()

    const emptyCatalogue = deferred<{ descriptors: never[], values: never[] }>()
    listSettings.mockReturnValueOnce(emptyCatalogue.promise)
    renderDialog()
    await waitFor(() => expect(listSettings).toHaveBeenCalledTimes(2))
    emptyCatalogue.resolve({ descriptors: [], values: [] })
    await waitFor(() => {
      const error = screen.queryAllByRole('alert').find(el => el.getAttribute('data-variant') === 'error')
      expect(error).toBeUndefined()
    })
    expect(screen.queryByTestId('preferences-nav-unlock-admin')).toBeNull()
    cleanup()

    // The genuine case: the window has lapsed and the user dismisses the
    // step-up prompt. The entry stays, so the user can ask again.
    setElevationExpiresAt(undefined)
    setElevationPrompter(async () => false)
    listSettings.mockImplementation(async () => {
      if (!(await promptForElevation()))
        throw new Error('permission denied: this action requires a recent sign-in')
      return { descriptors: [], values: [] }
    })
    renderDialog()
    fireEvent.click(await screen.findByTestId('preferences-nav-unlock-admin'))
    await waitFor(() => {
      const found = screen.getAllByRole('alert').find(el => el.getAttribute('data-variant') === 'error')
      expect(found).toBeTruthy()
    })
    expect(screen.getByTestId('preferences-nav-unlock-admin')).toBeTruthy()
  })
})

describe('PreferencesDialog deep link', () => {
  // The category lives in the ADDRESS, so the dialog holds no copy of it: it
  // shows what the prop says and reports every pick. A private copy needed a
  // request counter beside the category, because a caller that asked for the
  // section already open wrote the same string and moved nothing.
  it('reports a picked section instead of selecting it itself', async () => {
    const picks: string[] = []
    const [category, setCategory] = createSignal('appearance')
    render(() => (
      <PreferencesProvider>
        <PreferencesDialog category={category()} onCategory={id => picks.push(id)} onClose={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())

    fireEvent.click(screen.getByTestId('preferences-nav-notifications'))

    await waitFor(() => expect(picks).toEqual(['notifications']))
    // Nothing moved on the click alone: the address is what moves it.
    expect(screen.getByTestId('preferences-nav-appearance').getAttribute('aria-selected')).toBe('true')

    setCategory('notifications')
    await waitFor(() =>
      expect(screen.getByTestId('preferences-nav-notifications').getAttribute('aria-selected')).toBe('true'))
    expect(screen.getByTestId('preferences-nav-appearance').getAttribute('aria-selected')).toBe('false')
  })

  // A search result reports the same way, so a jump from the results list is
  // an address change like any other.
  it('reports the category a search result jumps to', async () => {
    const picks: string[] = []
    render(() => (
      <PreferencesProvider>
        <PreferencesDialog category="appearance" onCategory={id => picks.push(id)} onClose={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    const search = screen.getByTestId('preferences-search') as HTMLInputElement
    fireEvent.input(search, {
      target: { value: 'volume' },
    })
    await waitFor(() => expect(screen.getByTestId('preferences-search-results')).toBeTruthy())

    fireEvent.click(screen.getByRole('button', { name: /Turn-end volume/ }))

    await waitFor(() => expect(picks).toEqual(['notifications']))
    await waitFor(() => expect(search.value).toBe(''))
  })

  // The dialog unmounts on close, so an unpaired media-query listener
  // accumulated one handler per open, each writing into a disposed scope.
  it('removes its viewport listener on close, every time', async () => {
    const mm = stubMatchMedia()
    try {
      const query = '(max-width: 639px)'
      renderDialog()
      await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
      expect(mm.handlersFor(query)).toHaveLength(1)
      cleanup()
      expect(mm.handlersFor(query)).toHaveLength(0)

      renderDialog()
      await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
      expect(mm.handlersFor(query)).toHaveLength(1)
      cleanup()
      expect(mm.handlersFor(query)).toHaveLength(0)
    }
    finally {
      mm.restore()
    }
  })
})

describe('PreferencesDialog solo mode', () => {
  // Solo hides MOST of Account, not all of it, and the survivor is the point.
  //
  // Password stays, because solo does not refuse ChangePassword: that password
  // is what lets the hub answer on a network address at all, so a solo owner
  // must be able to set the first one and replace it. Sessions stays for the
  // browsers that signed in with it.
  // The four rows that move a durable identity hide, because solo has no
  // sign-up, no passkey, no recovery and no provider link behind them.
  //
  // A solo hub also authorizes apps like any other -- the solo rung yields to a
  // presented bearer, so a scoped credential binds there too -- so its owner
  // must be able to see what they authorized and disconnect it.
  it('keeps Account in solo for the password and the sessions, and Apps for connected apps', async () => {
    solo.mockReturnValue(true)
    renderDialog('account')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.getByTestId('preferences-nav-account')).toBeTruthy()
    // Connected apps is an APPS row, so the app errand stays reachable through
    // its own group rather than through the one solo reduced.
    expect(screen.getByTestId('preferences-nav-apps')).toBeTruthy()
    const panel = document.querySelector('#preferences-panel')!
    expect(panel.querySelector('[data-setting-id="account.password"]')).toBeTruthy()
    expect(panel.querySelector('[data-setting-id="account.sessions"]')).toBeTruthy()
    for (const id of [
      'account.profile',
      'account.email',
      'account.passkeys',
      'account.linkedProviders',
    ])
      expect(panel.querySelector(`[data-setting-id="${id}"]`), `${id} must stay hidden in solo`).toBeNull()
  })

  // The scope chip is a DIALOG-level fact -- the row reads its value from two
  // tiers, and the chip says which one answers -- and solo changes neither
  // tier for a preference like the theme.
  it('still marks a dual row with its scope chip', async () => {
    solo.mockReturnValue(true)
    renderDialog('appearance')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.getByTestId('scope-chip-appearance.theme')).toBeTruthy()
  })

  it('hides administration groups that have no visible rows', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    solo.mockReturnValue(true)
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'session_duration_seconds',
          category: 'general',
          title: 'Session duration',
          summary: '',
          order: 10,
          hiddenInSolo: false,
          restart: false,
          fields: [
            {
              name: '',
              label: 'Session duration',
              help: '',
              kind: 2,
              enumValues: [],
              unit: 'seconds',
              secret: false,
              placeholder: '',
              min: 300n,
            },
          ],
        },
        {
          key: 'captcha.enabled',
          category: 'captcha',
          title: 'Bot protection enabled',
          summary: '',
          order: 10,
          hiddenInSolo: true,
          restart: false,
          fields: [
            {
              name: '',
              label: 'Bot protection enabled',
              help: '',
              kind: 1,
              enumValues: [],
              unit: '',
              secret: false,
              placeholder: '',
            },
          ],
        },
        {
          key: 'rate_limit.elevation',
          category: 'rate-limits',
          title: 'Rate limit',
          summary: '',
          order: 10,
          hiddenInSolo: true,
          restart: false,
          fields: [
            {
              name: 'enabled',
              label: 'Enabled',
              help: '',
              kind: 1,
              enumValues: [],
              unit: '',
              secret: false,
              placeholder: '',
            },
          ],
        },
      ],
      values: [],
    })
    renderDialog('admin-general')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-admin-general')).toBeTruthy())
    expect(screen.queryByTestId('preferences-nav-admin-captcha')).toBeNull()
    expect(screen.queryByTestId('preferences-nav-admin-rate-limits')).toBeNull()
  })

  it('falls back when a deep link targets a solo-hidden admin group', async () => {
    isAdmin.mockReturnValue(true)
    solo.mockReturnValue(true)
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'session_duration_seconds',
          category: 'general',
          title: 'Session duration',
          summary: '',
          order: 10,
          hiddenInSolo: false,
          restart: false,
          fields: [
            {
              name: '',
              label: 'Session duration',
              help: '',
              kind: 2,
              enumValues: [],
              unit: 'seconds',
              secret: false,
              placeholder: '',
              min: 300n,
            },
          ],
        },
        {
          key: 'captcha.enabled',
          category: 'captcha',
          title: 'Bot protection enabled',
          summary: '',
          order: 10,
          hiddenInSolo: true,
          restart: false,
          fields: [
            {
              name: '',
              label: 'Bot protection enabled',
              help: '',
              kind: 1,
              enumValues: [],
              unit: '',
              secret: false,
              placeholder: '',
            },
          ],
        },
      ],
      values: [],
    })
    renderDialog('admin-captcha')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.queryByTestId('preferences-nav-admin-captcha')).toBeNull()
    // The FIRST visible group, which is Account: solo keeps its Password row,
    // so the fallback stops at the group the navigation leads with.
    expect(screen.getByTestId('preferences-nav-account').getAttribute('aria-selected')).toBe('true')
  })
})

describe('PreferencesDialog search', () => {
  it('focuses the search box on / when not already in an input', async () => {
    renderDialog()
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    fireEvent.keyDown(document, { key: '/' })
    await waitFor(() => expect(document.activeElement).toBe(screen.getByTestId('preferences-search')))
  })

  it('hides the navigation while searching and groups results by category', async () => {
    renderDialog()
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    const search = screen.getByTestId('preferences-search') as HTMLInputElement
    fireEvent.input(search, {
      target: { value: 'volume' },
    })
    await waitFor(() => expect(screen.queryByTestId('preferences-nav-appearance')).toBeNull())
    await waitFor(() => expect(screen.getByTestId('preferences-search-results')).toBeTruthy())
    // Turn-end sound (keyword) + Turn-end volume (label) both hit.
    expect(screen.getByText(/Turn-end sound/)).toBeTruthy()
    expect(screen.getByText(/Turn-end volume/)).toBeTruthy()
  })

  it('escape clears the search before closing the dialog', async () => {
    const onClose = vi.fn()
    render(() => (
      <PreferencesProvider>
        <PreferencesDialog category="appearance" onCategory={() => {}} onClose={onClose} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    const search = screen.getByTestId('preferences-search') as HTMLInputElement
    fireEvent.input(search, {
      target: { value: 'theme' },
    })
    await waitFor(() => expect(screen.getByTestId('preferences-search-results')).toBeTruthy())

    fireEvent.keyDown(search, { key: 'Escape' })
    await waitFor(() => expect(search.value).toBe(''))
    // Navigation is back; nothing asked the dialog to close.
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(onClose).not.toHaveBeenCalled()
  })

  it('shows an empty-results message when nothing matches', async () => {
    renderDialog()
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    const search = screen.getByTestId('preferences-search') as HTMLInputElement
    fireEvent.input(search, {
      target: { value: 'xyzzy-no-such-setting' },
    })
    await waitFor(() => expect(screen.getByText(/No settings match/)).toBeTruthy())
    expect(screen.getByText(/xyzzy-no-such-setting/)).toBeTruthy()
  })
})

describe('PreferencesDialog load failure', () => {
  // A failed admin load leaves zero descriptors, occupiedNavGroups then
  // drops every ADMINISTRATION group, and the dialog reads exactly like a
  // non-admin session. Saying so is the difference between "this hub is
  // broken" and "you are not an admin".
  it('states a failed admin load instead of silently showing no admin groups', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockRejectedValue(new Error('hub unavailable'))
    renderDialog()

    const alert = await waitFor(() => {
      const found = screen.getAllByRole('alert').find(el => el.getAttribute('data-variant') === 'error')
      expect(found).toBeTruthy()
      return found!
    })
    // The hub's own reason, not a generic fallback — that is what tells an
    // operator whether to retry or to look at the hub.
    expect(alert.textContent).toContain('hub unavailable')
    expect(screen.queryByTestId('preferences-nav-admin-general')).toBeNull()
  })

  it('says nothing when the load succeeds', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    renderDialog()
    await waitFor(() => expect(listSettings).toHaveBeenCalled())
    expect(screen.queryAllByRole('alert').filter(el => el.getAttribute('data-variant') === 'error')).toEqual([])
  })

  /** The dialog's one error banner, once it appears. */
  async function errorAlert() {
    return waitFor(() => {
      const found = screen.getAllByRole('alert').find(el => el.getAttribute('data-variant') === 'error')
      expect(found).toBeTruthy()
      return found!
    })
  }

  // The hub declares every account key's shape, so a failed load leaves the
  // dialog with NO account row to build -- rather than a row at a control
  // and a default this client invented, which a user would then save over
  // their real stored value. The banner is what makes the absence legible.
  it('states a failed account load and renders no account row', async () => {
    listUserSettings.mockRejectedValue(new Error('account settings unavailable'))
    renderDialog('notifications')

    const alert = await errorAlert()
    expect(alert.textContent).toContain('account settings unavailable')
    expect(alert.textContent).toContain('Settings saved to your account are not listed')

    // The browser-only row of this group survives; its two account rows do
    // not, and Appearance holds account rows ONLY, so that group drops out.
    // Keyboard shortcuts keeps its group for the setting of the command palette.
    expect(screen.getByText('Desktop notifications')).toBeTruthy()
    expect(screen.queryByText('Turn-end sound')).toBeNull()
    expect(screen.queryByText('Turn-end volume')).toBeNull()
    expect(screen.queryByTestId('preferences-nav-appearance')).toBeNull()
    expect(screen.queryByTestId('preferences-nav-shortcuts')).not.toBeNull()
  })

  // The context loads once, at PROVIDER mount. A load that failed with no
  // identity change behind it -- an unreachable hub, a timeout, a 500 -- has
  // nothing else to retry it: `usePreferencesForIdentity` fires
  // on a sign-in, and this page never has one. Every account row's shape
  // comes off that reply, so the dialog asks again rather than staying short
  // of two whole groups for the session.
  it('retries a failed account load when it is opened again', async () => {
    listUserSettings.mockRejectedValueOnce(new Error('account settings unavailable'))
    const [open, setOpen] = createSignal(true)
    render(() => (
      <PreferencesProvider>
        <Show when={open()}>
          <PreferencesDialog category="appearance" onCategory={() => {}} onClose={() => {}} />
        </Show>
      </PreferencesProvider>
    ))
    await errorAlert()
    expect(screen.queryByTestId('preferences-nav-appearance')).toBeNull()

    setOpen(false)
    setOpen(true)
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.getByText('Theme')).toBeTruthy()
    expect(screen.queryAllByRole('alert').filter(el => el.getAttribute('data-variant') === 'error')).toEqual([])
  })

  // A load that SUCCEEDED described a key set that does not change while the
  // page is open, so reopening the dialog must not ask again.
  it('does not ask again after a load that succeeded', async () => {
    const [open, setOpen] = createSignal(true)
    render(() => (
      <PreferencesProvider>
        <Show when={open()}>
          <PreferencesDialog category="appearance" onCategory={() => {}} onClose={() => {}} />
        </Show>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(listUserSettings).toHaveBeenCalledTimes(1)

    setOpen(false)
    setOpen(true)
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(listUserSettings).toHaveBeenCalledTimes(1)
  })
})

describe('PreferencesDialog search index', () => {
  const captchaDescriptor = {
    key: 'captcha.turnstile',
    category: 'captcha',
    title: 'Cloudflare Turnstile',
    summary: '',
    order: 50,
    hiddenInSolo: true,
    restart: false,
    fields: [
      {
        name: 'site_key',
        label: 'Turnstile site key',
        help: '',
        kind: 4,
        enumValues: [],
        unit: '',
        secret: false,
        placeholder: '',
        dependsOn: {
          key: 'captcha.selected',
          field: '',
          in: ['turnstile'],
        },
      },
    ],
  }

  // The index is built from the rows the panel renders, so "searchable"
  // and "visible" are the same predicate. A hand-written second derivation
  // applied only half the visibility rules, and a hit then jumped to a
  // panel that does not show the row.
  it('omits a row whose dependsOn condition does not hold', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [captchaDescriptor],
      values: [
        {
          key: 'captcha.selected',
          valueJson: '"altcha"',
          effectiveJson: '"altcha"',
          customized: false,
          secretSet: {},
        },
      ],
    })
    renderDialog()
    await waitFor(() => expect(listSettings).toHaveBeenCalled())

    fireEvent.input(screen.getByTestId('preferences-search'), {
      target: { value: 'Turnstile site key' },
    })
    const results = await waitFor(() => screen.getByTestId('preferences-search-results'))
    // Assert on the RESULT BUTTONS: the empty-state message echoes the query
    // back, so a text match on the query proves nothing either way.
    expect(results.querySelectorAll('button')).toHaveLength(0)
  })

  it('includes the same row once its condition holds', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [captchaDescriptor],
      values: [
        {
          key: 'captcha.selected',
          valueJson: '"turnstile"',
          effectiveJson: '"turnstile"',
          customized: false,
          secretSet: {},
        },
      ],
    })
    renderDialog()
    await waitFor(() => expect(listSettings).toHaveBeenCalled())

    fireEvent.input(screen.getByTestId('preferences-search'), {
      target: { value: 'Turnstile site key' },
    })
    const results = await waitFor(() => screen.getByTestId('preferences-search-results'))
    await waitFor(() => expect(results.querySelectorAll('button').length).toBeGreaterThan(0))
    expect(results.textContent).toContain('Turnstile site key')
  })
})

describe('a failed account-settings load', () => {
  // The context fetches the account settings ONCE at mount and hands the
  // reply to every reader. The dialog's own store reads that reply rather
  // than asking again, so it can never fail — which left a failed load
  // completely silent: every row rendered its built-in default, and the
  // first change the user made overwrote their real stored value.
  it('appears in the dialog', async () => {
    listUserSettings.mockRejectedValue(new Error('network is unreachable'))
    renderDialog()

    await waitFor(() => {
      expect(screen.getByText(/network is unreachable/)).toBeTruthy()
    })
  })

  it('leaves no error banner when the load succeeds', async () => {
    renderDialog()
    await waitFor(() => expect(screen.getByText('Appearance')).toBeTruthy())
    expect(screen.queryByText(/Failed to load account settings/)).toBeNull()
  })
})

/**
 * The one hub key both describes below need: a scalar bool whose read-time
 * rule (dev mode holds sign-up open) makes the applied value differ from
 * the configured one.
 */
const signupDescriptor = {
  key: 'signup_enabled',
  category: 'signup',
  title: 'Open sign-up',
  summary: '',
  order: 10,
  hiddenInSolo: false,
  restart: false,
  fields: [
    {
      name: '',
      label: 'Open sign-up',
      help: '',
      kind: 1,
      enumValues: [],
      unit: '',
      secret: false,
      placeholder: '',
      customId: '',
    },
  ],
}

/**
 * One wire value for that key. `mergedJson` DEFAULTS to the effective
 * document, which is the shape of every key no read-time rule touches; a
 * test about such a rule states the two documents apart.
 */
function signupValue(effectiveJson: string, overrides: Record<string, unknown> = {}) {
  return {
    key: 'signup_enabled',
    valueJson: '',
    mergedJson: effectiveJson,
    effectiveJson,
    customized: false,
    secretSet: {},
    ...overrides,
  }
}

describe('a hub-setting write keeps the row it came from', () => {
  // Building a control eagerly read a setting value, which made the row
  // memo depend on EVERY value. One successful write then rebuilt every
  // row object, and `<For>` reconciles by reference identity — so the write
  // re-created the DOM of the control that issued it. A keyboard user who
  // flips a toggle with Space lost focus to the document body.
  it('does not re-create the control the user just used', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [signupDescriptor],
      values: [
        signupValue('false'),
      ],
    })
    updateSettings.mockResolvedValue({
      values: [
        signupValue('true', { valueJson: 'true', customized: true }),
      ],
    })

    renderDialog('admin-signup')
    const toggle = await screen.findByRole('switch', { name: 'Open sign-up' })

    fireEvent.click(toggle)
    await waitFor(() => expect(screen.getByText('Customized')).toBeTruthy())

    expect(screen.getByRole('switch', { name: 'Open sign-up' })).toBe(toggle)
  })
})

/**
 * A row a read-time rule overrides shows BOTH facts: the control carries
 * the configured value, and the note beside it carries the value the hub
 * enforces.
 *
 * Both halves used to read the effective document, so the note printed the
 * control's own value straight back and the configured value never reached
 * the screen. Assert the two together, because either one alone passes
 * while the pair says nothing.
 */
describe('a hub setting a read-time rule overrides', () => {
  it('edits the configured value and notes the enforced one', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [signupDescriptor],
      // Nothing stored, so the code default is what an edit replaces; dev
      // mode holds sign-up open until an operator stores a row.
      values: [
        signupValue('true', { mergedJson: 'false' }),
      ],
    })

    renderDialog('admin-signup')
    const toggle = await screen.findByRole<HTMLInputElement>('switch', { name: 'Open sign-up' })

    expect(toggle.checked).toBe(false)
    // The note speaks the switch's own vocabulary, not the JSON literal
    // the wire carries.
    expect(screen.getByText(/Currently in effect:\s*On/)).toBeTruthy()
  })

  it('drops the note once the configured value is the enforced one', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue({
      descriptors: [signupDescriptor],
      values: [
        signupValue('true', { valueJson: 'true', mergedJson: 'true', customized: true }),
      ],
    })

    renderDialog('admin-signup')
    const toggle = await screen.findByRole<HTMLInputElement>('switch', { name: 'Open sign-up' })

    expect(toggle.checked).toBe(true)
    expect(screen.queryByText(/Currently in effect/)).toBeNull()
  })
})

/**
 * Account LEADS the navigation.
 *
 * It is the group a user opens the dialog for deliberately -- a password, a
 * passkey, an address -- where the rest are preferences they adjust while
 * they are already here. Asserted as a POSITION rather than as "is present",
 * because the group was always present; it simply sat eighth.
 */
describe('PreferencesDialog section order', () => {
  it('puts Account first under PREFERENCES', async () => {
    renderDialog('appearance')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())

    const tabs = screen.getAllByRole('tab').map(el => el.getAttribute('data-testid'))
    expect(tabs[0]).toBe('preferences-nav-account')
    expect(tabs).toContain('preferences-nav-appearance')
  })

  // Account SURVIVES solo, because its Password row does: ChangePassword is
  // the one account verb solo does not refuse, and that password is what lets
  // the hub answer on a network address. So the fallback has nothing to move
  // past, and the deep link lands where it asked -- still first in the list.
  //
  // The four rows that move a durable identity stay hidden. Solo offers no
  // sign-up, no passkey, no recovery and no provider link, so those editors
  // would render controls whose ceremony cannot run.
  it('lands a solo deep link on Account, which leads the list there too', async () => {
    solo.mockReturnValue(true)
    renderDialog('account')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.getByTestId('preferences-nav-account')).toHaveAttribute('aria-selected', 'true')
    expect(screen.getAllByRole('tab').map(el => el.getAttribute('data-testid'))[0])
      .toBe('preferences-nav-account')
  })
})

/**
 * The verified-session state, at the top of every group whose rows the hub
 * refuses without a recently proven factor.
 *
 * It used to live inside ONE account editor, which put it half way down the
 * Account panel under a Save button it had nothing to do with -- and left
 * every ADMINISTRATION panel without it, although the same window governs
 * every hub-settings write.
 */
describe('PreferencesDialog verified-session state', () => {
  it('shows it on an administration group while the session is verified', async () => {
    isAdmin.mockReturnValue(true)
    setElevationExpiresAt(inTwoHours())
    listSettings.mockResolvedValue(adminGeneralSettings())

    renderDialog('admin-general')
    await waitFor(() => expect(screen.getByTestId('elevation-status')).toBeTruthy())
    expect(screen.getByTestId('elevation-drop')).toBeTruthy()
  })

  it('hides the protected group while the session is unverified', async () => {
    isAdmin.mockReturnValue(true)
    listSettings.mockResolvedValue(adminGeneralSettings())

    renderDialog('admin-general')
    expect(await screen.findByTestId('preferences-nav-unlock-admin')).toBeInTheDocument()
    expect(screen.queryByTestId('preferences-nav-admin-general')).not.toBeInTheDocument()
    expect(screen.queryByTestId('elevation-status')).not.toBeInTheDocument()
  })

  // A browser preference is not elevation-guarded, so a verified session is
  // not news there. Marking every group would make the state meaningless.
  it('shows nothing on a group with no elevation-guarded row', async () => {
    setElevationExpiresAt(inTwoHours())

    renderDialog('appearance')
    await waitFor(() => expect(screen.getByTestId('preferences-nav-appearance')).toBeTruthy())
    expect(screen.queryByTestId('elevation-status')).toBeNull()
  })
})

describe('PreferencesDialog developer tools navigation', () => {
  it('shares the pending passive read between the app menu and Preferences', async () => {
    const controller = new AbortController()
    dialogScope = { ...dialogScope, userId: 'owner', signal: controller.signal }
    const inspection = deferred<SetupDiscovery>()
    inspectMachines.mockReturnValueOnce(inspection.promise)
    const [menuOpen, setMenuOpen] = createSignal(false)
    const [preferencesOpen, setPreferencesOpen] = createSignal(false)
    const MenuAndPreferences = () => (
      <PreferencesProvider>
        <DropdownMenuOpen.Provider value={menuOpen}>
          <UserMenuItems />
        </DropdownMenuOpen.Provider>
        <Show when={preferencesOpen()}>
          <PreferencesDialog category="appearance" onCategory={() => {}} onClose={() => {}} />
        </Show>
      </PreferencesProvider>
    )
    render(() => (
      <MemoryRouter>
        <Route path="/" component={MenuAndPreferences} />
      </MemoryRouter>
    ))

    await settle()
    expect(inspectMachines).not.toHaveBeenCalled()
    setMenuOpen(true)
    await waitFor(() => expect(inspectMachines).toHaveBeenCalledExactlyOnceWith(controller.signal, undefined, true))

    setPreferencesOpen(true)
    const preferencesItem = screen.getByRole('tab', { name: 'Developer Tools' })
    const menuItem = screen.getByRole('menuitem', { name: 'Developer Tools…' })
    await settle()
    expect(inspectMachines).toHaveBeenCalledOnce()
    expect(screen.queryByTestId('devtools-attention')).toBeNull()

    inspection.resolve({
      machines: [
        {
          route: 'desktop',
          label: 'This computer',
          online: true,
          os: 'linux',
          loading: false,
          status: setupHost('local', {
            terminal: {
              state: SetupCapabilityState.ON,
              notes: [
                { severity: SetupNoteSeverity.WARNING },
              ],
            },
          }),
        },
      ],
    })
    await waitFor(() => expect(screen.getAllByTestId('devtools-attention')).toHaveLength(2))
    expect(menuItem).toHaveAttribute('aria-description', 'Developer tools need attention')
    expect(preferencesItem).toHaveAttribute('aria-description', 'Developer tools need attention')

    setPreferencesOpen(false)
    setPreferencesOpen(true)
    const reopenedItem = screen.getByRole('tab', { name: 'Developer Tools' })
    await settle()
    expect(inspectMachines).toHaveBeenCalledOnce()
    expect(reopenedItem).toHaveAttribute('aria-description', 'Developer tools need attention')

    controller.abort()
    expect(screen.queryByTestId('devtools-attention')).toBeNull()
    expect(menuItem).not.toHaveAttribute('aria-description')
    expect(reopenedItem).not.toHaveAttribute('aria-description')
  })

  it('routes tool names and shell searches to the permanent user category', async () => {
    const select = vi.fn()
    render(() => <PreferencesProvider><PreferencesDialog category="appearance" onCategory={select} onClose={() => {}} /></PreferencesProvider>)
    await settle()
    const search = screen.getByRole('searchbox', { name: 'Search settings' })
    for (const query of [
      'CLI',
      'lmx',
      'PATH',
      'completion',
      'Bash',
      'zsh',
      'fish',
      'Nushell',
      'Elvish',
      'PowerShell',
      'Agent Skills',
      'Terminal',
      'Coding agents',
    ]) {
      select.mockClear()
      fireEvent.input(search, {
        target: { value: query },
      })
      const link = screen.getByRole('button', { name: /Developer Tools.*Developer tools/i })
      fireEvent.click(link)
      expect(select).toHaveBeenLastCalledWith('devtools')
    }
  })

  it('skips passive attention check when opened directly on developer tools', async () => {
    const controller = new AbortController()
    dialogScope = { ...dialogScope, userId: 'owner', signal: controller.signal }
    inspectMachines.mockResolvedValue({ machines: [] })
    renderDialog('devtools')
    await settle()
    expect(inspectMachines).not.toHaveBeenCalledWith(controller.signal, undefined, true)
  })
})
