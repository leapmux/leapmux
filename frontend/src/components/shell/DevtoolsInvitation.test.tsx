import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SetDevtoolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupNoteKind,
  SetupNoteSeverity,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { emitAccountStateChanged } from '~/lib/sync/accountStateBus'
import { getTabInstanceId } from '~/lib/sync/clientId'
import { setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { devtoolsAttention } from '~/stores/devtoolsAttention'
import { deferred, settle } from '~/test-support/async'
import { setupHost } from '~/test-support/devtools'
import { DevtoolsInvitation } from './DevtoolsInvitation'

const mocks = vi.hoisted(() => ({
  desktop: true,
  workerGet: vi.fn(),
  dismiss: vi.fn(),
  saveAccount: vi.fn(),
  saveDevice: vi.fn(),
  snooze: vi.fn(),
  enabled: (): boolean => true,
  override: null as boolean | null,
  getDevtools: vi.fn(),
  setDevtools: vi.fn(),
  openDevtools: vi.fn(),
}))

vi.mock('~/api/platformBridge', () => ({
  isTauriApp: () => mocks.desktop,
  localWorkerId: () => '',
  getCapabilities: () => ({ localSolo: true }),
  desktopSetup: {
    getDevtools: (...args: unknown[]) => mocks.getDevtools(...args),
    setDevtools: (...args: unknown[]) => mocks.setDevtools(...args),
  },
}))

vi.mock('~/api/clients', () => ({ authClient: {}, systemClient: {}, userClient: { dismissDevtoolsInvitation: mocks.dismiss } }))
vi.mock('~/api/workerRpc', () => ({ workerSystem: { getDevtools: mocks.workerGet } }))
vi.mock('~/lib/listAllWorkers', () => ({ listAllWorkers: vi.fn() }))
vi.mock('~/lib/sshGateways', () => ({ isCurrentLocalWorker: vi.fn() }))
vi.mock('~/stores/workerInfo.store', () => ({ workerInfoStore: {} }))
vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    accountCustomized: () => ({ show_devtools_reminders: false }),
    dual: {
      showDevtoolsReminders: {
        protoKey: 'show_devtools_reminders',
        browser: () => mocks.override,
        setBrowser: mocks.saveDevice,
      },
    },
    showDevtoolsReminders: mocks.enabled,
    snoozeDevtoolsReminders: mocks.snooze,
    updateUserSetting: mocks.saveAccount,
  }),
}))

vi.mock('~/components/shell/UserMenuState', () => ({
  openDevtools: (...args: unknown[]) => mocks.openDevtools(...args),
}))

function renderDesktopInvitation() {
  return render(() => <DevtoolsInvitation ready={true} workers={[]} isConnected={() => true} />)
}

describe('DevtoolsInvitation', () => {
  let scopeController: AbortController
  let clearScopeReader: (() => void) | undefined

  beforeEach(() => {
    scopeController = new AbortController()
    clearScopeReader = setWorkerTrustScopeReader(() => ({
      userId: 'u-1',
      storageAccount: storageAccountFor(TEST_HUB, 'u-1'),
      generation: 1,
      signal: scopeController.signal,
    }))
    mocks.desktop = true
    mocks.workerGet.mockReset()
    mocks.dismiss.mockReset().mockResolvedValue({})
    mocks.enabled = () => true
    mocks.saveAccount.mockReset().mockResolvedValue(undefined)
    mocks.saveDevice.mockReset()
    mocks.snooze.mockReset()
    mocks.override = null
    mocks.getDevtools.mockReset().mockResolvedValue({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.setDevtools.mockReset().mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    mocks.openDevtools.mockReset()
  })

  afterEach(() => {
    cleanup()
    clearScopeReader?.()
    clearScopeReader = undefined
  })

  it('asks before disabling reminders and explains how to restore them', async () => {
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    const dialog = await screen.findByRole('dialog')
    expect(screen.getByRole('button', { name: 'Turn Off on This Device' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Turn Off for Account' })).toBeVisible()
    expect(dialog).toHaveTextContent('Preferences → Developer Tools → Show setup reminders')
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.getByRole('button', { name: 'Set Up' })).toBeVisible()
    expect(mocks.saveAccount).not.toHaveBeenCalled()
    expect(mocks.saveDevice).not.toHaveBeenCalled()
    expect(mocks.snooze).not.toHaveBeenCalled()
    expect(mocks.dismiss).not.toHaveBeenCalled()
  })

  it('defers reminders without changing either preference and checks again after the delay', async () => {
    const [enabled, setEnabled] = createSignal(true)
    mocks.enabled = enabled
    mocks.snooze.mockImplementation(() => setEnabled(false))
    mocks.override = true
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    expect(screen.getByRole('dialog')).toHaveTextContent('24 hours')
    fireEvent.click(screen.getByRole('button', { name: 'Remind Me Later' }))
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(mocks.saveAccount).not.toHaveBeenCalled()
    expect(mocks.saveDevice).not.toHaveBeenCalled()
    const on = { state: SetupCapabilityState.ON }
    mocks.getDevtools.mockResolvedValueOnce({ status: setupHost('local', { terminal: on, agents: on }) })
    setEnabled(true)
    await waitFor(() => expect(mocks.getDevtools).toHaveBeenCalledTimes(2))
    expect(screen.queryByRole('complementary')).toBeNull()
  })

  it('uses Remind Me Later as the default action for Enter', async () => {
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Enter' })
    expect(mocks.snooze).toHaveBeenCalledOnce()
    expect(mocks.dismiss).toHaveBeenCalledExactlyOnceWith({ expectedUserId: 'u-1', clientId: getTabInstanceId() }, { signal: scopeController.signal })
    expect(mocks.saveAccount).not.toHaveBeenCalled()
    expect(mocks.saveDevice).not.toHaveBeenCalled()
  })

  it('closes the dialog when its reminder disappears', async () => {
    const [ready, setReady] = createSignal(true)
    render(() => <DevtoolsInvitation ready={ready()} workers={[]} isConnected={() => true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    expect(screen.getByRole('dialog')).toBeVisible()
    setReady(false)
    expect(screen.queryByRole('dialog')).toBeNull()
    setReady(true)
    expect(screen.getByRole('button', { name: 'Dismiss' })).toBeVisible()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('enables only missing capabilities and dismisses without another write', async () => {
    // Terminal was already ON, Agents was OFF.
    mocks.getDevtools.mockResolvedValue({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    renderDesktopInvitation()
    const setUpBtn = await screen.findByRole('button', { name: 'Set Up' })
    fireEvent.click(setUpBtn)

    await screen.findByText(/Developer tools set up/)
    expect(mocks.setDevtools).toHaveBeenCalledWith(
      { agents: true, expectedDestinationId: 'local' },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )

    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    expect(mocks.openDevtools).toHaveBeenCalledExactlyOnceWith('desktop')

    expect(screen.queryByRole('button', { name: 'Undo' })).toBeNull()
    expect(screen.queryByText(/Open a new terminal/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(mocks.setDevtools).toHaveBeenCalledOnce()
  })

  it('counts real issues after setup', async () => {
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('local', {
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.ON,
          notes: [
            {
              id: 'note-1',
              capability: SetupCapability.TERMINAL,
              kind: SetupNoteKind.PROFILE_MANUAL,
              severity: SetupNoteSeverity.WARNING,
              title: 'Manual profile',
              message: 'Add line manually',
            },
          ],
        },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    expect(await screen.findByText('Set up with 1 issue.')).toBeInTheDocument()
  })

  it('shows both restore paths and rechecks the destination on retry', async () => {
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('local'),
      applyError: 'Partly applied',
      warnings: ['Check permissions'],
      restoreFailures: [
        { instruction: 'Copy the original', sourcePath: '/saved', destinationPath: '/original' },
      ],
    }))
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    await screen.findByText('/saved')
    expect(screen.getByText('/original')).toBeInTheDocument()
    expect(screen.getByText('Check permissions')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Details' })).toBeInTheDocument()
    mocks.getDevtools.mockResolvedValueOnce({
      status: setupHost('new'),
    })
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await screen.findByText(/verify this machine/)
    expect(mocks.getDevtools).toHaveBeenCalledTimes(3)
    expect(mocks.setDevtools).toHaveBeenCalledOnce()
  })

  it('retries only the capability still off on the same destination', async () => {
    const partialStatus = setupHost('local', {
      terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
    })
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: partialStatus,
      applyError: 'Could not set up coding agents.',
    }))
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not set up coding agents.')
    expect(mocks.setDevtools).toHaveBeenCalledExactlyOnceWith(
      { terminal: true, agents: true, expectedDestinationId: 'local' },
      {
        signal: expect.any(AbortSignal),
      },
    )

    const retryInspection = deferred<{ status: typeof partialStatus }>()
    mocks.getDevtools.mockReturnValueOnce(retryInspection.promise)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(mocks.getDevtools).toHaveBeenCalledTimes(3)
    expect(mocks.setDevtools).toHaveBeenCalledOnce()
    retryInspection.resolve({ status: partialStatus })

    expect(await screen.findByRole('status')).toHaveTextContent(/^Developer tools set up\.$/)
    expect(mocks.setDevtools).toHaveBeenCalledTimes(2)
    expect(mocks.setDevtools).toHaveBeenNthCalledWith(
      2,
      { agents: true, expectedDestinationId: 'local' },
      {
        signal: expect.any(AbortSignal),
      },
    )
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps informational commands out of the success count', async () => {
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('local', {
        terminal: {
          state: SetupCapabilityState.ON,
          notes: [
            { kind: SetupNoteKind.EXTERNAL_CLI, severity: SetupNoteSeverity.INFO },
          ],
        },
      }),
      terminalConfigured: true,
    }))
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    await screen.findByText(/Open a new terminal/)
    expect(screen.queryByRole('button', { name: 'Undo' })).toBeNull()
  })

  it('omits private paths from inspection failures and skips the invitation', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      mocks.getDevtools.mockRejectedValueOnce(new Error('/private/skills'))
      renderDesktopInvitation()
      await waitFor(() => expect(warn).toHaveBeenCalled())
      expect(JSON.stringify(warn.mock.calls)).not.toContain('/private/skills')
      expect(screen.queryByRole('complementary')).toBeNull()
    }
    finally {
      warn.mockRestore()
    }
  })

  it('checks only connected Workers, drops disconnected routes and ignores stale reads', async () => {
    mocks.desktop = false
    const workers = [
      create(WorkerSchema, { id: 'offline' }),
      create(WorkerSchema, { id: 'ready', online: true }),
      create(WorkerSchema, { id: 'failed', online: true }),
    ]
    const [connected, setConnected] = createSignal(true)
    const pending = deferred<{ status: ReturnType<typeof setupHost> }>()
    mocks.workerGet.mockReturnValueOnce(pending.promise).mockRejectedValueOnce(new Error('unreachable'))
    render(() => <DevtoolsInvitation ready={true} workers={workers} isConnected={id => id === 'failed' || connected()} />)
    await waitFor(() => expect(mocks.workerGet).toHaveBeenCalledTimes(2))
    expect(mocks.workerGet).toHaveBeenCalledWith('ready', {}, expect.objectContaining({ existingOnly: true }))
    expect(mocks.workerGet).toHaveBeenCalledWith('failed', {}, expect.anything())
    setConnected(false)
    pending.resolve({ status: setupHost('ready') })
    await pending.promise
    expect(screen.queryByRole('complementary')).toBeNull()
    mocks.workerGet.mockResolvedValueOnce({ status: setupHost('ready') })
    setConnected(true)
    fireEvent.click(await screen.findByRole('button', { name: 'Review…' }))
    expect(mocks.openDevtools).toHaveBeenCalledExactlyOnceWith('ready')
    setConnected(false)
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(mocks.workerGet).toHaveBeenCalledTimes(3)
    expect(mocks.getDevtools).not.toHaveBeenCalled()
  })

  it.each([true, false])('uses Desktop for a shared destination when Desktop replies first (%s)', async (desktopFirst) => {
    const desktop = deferred<{ status: ReturnType<typeof setupHost> }>()
    const worker = deferred<{ status: ReturnType<typeof setupHost> }>()
    mocks.getDevtools.mockReturnValueOnce(desktop.promise)
    mocks.workerGet.mockReturnValueOnce(worker.promise)
    const [workers, setWorkers] = createSignal([create(WorkerSchema, { id: 'shared', online: true })])
    render(() => <DevtoolsInvitation ready={true} workers={workers()} isConnected={() => true} />)
    await waitFor(() => expect(mocks.workerGet).toHaveBeenCalledOnce())
    const on = { state: SetupCapabilityState.ON }
    const healthy = { status: setupHost('local', { terminal: on, agents: on }) }
    const issue = { ...on, notes: [{ kind: SetupNoteKind.CLI_OUTDATED, severity: SetupNoteSeverity.WARNING }] }
    const shared = { status: setupHost('shared', { destinationId: 'local', terminal: issue, agents: on }) }
    if (desktopFirst)
      desktop.resolve(healthy)
    else
      worker.resolve(shared)
    await settle()
    expect(screen.queryByRole('complementary')).toBeNull()
    if (desktopFirst)
      worker.resolve(shared)
    else
      desktop.resolve(healthy)
    await settle()
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(devtoolsAttention(scopeController.signal).routes().size).toBe(0)

    mocks.workerGet.mockResolvedValueOnce({ status: setupHost('remote', { terminal: issue, agents: on }) })
    setWorkers(rows => [...rows, create(WorkerSchema, { id: 'remote', online: true })])
    fireEvent.click(await screen.findByRole('button', { name: 'Review…' }))
    expect(mocks.openDevtools).toHaveBeenCalledExactlyOnceWith('remote')
    expect([...devtoolsAttention(scopeController.signal).routes()]).toEqual(['remote'])
  })

  it('shows the Worker reminder if Desktop cannot identify its account', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      mocks.getDevtools.mockRejectedValueOnce(new Error('Unavailable'))
      mocks.workerGet.mockResolvedValueOnce({ status: setupHost('ready') })
      const workers = [create(WorkerSchema, { id: 'ready', online: true })]
      render(() => <DevtoolsInvitation ready={true} workers={workers} isConnected={() => true} />)
      fireEvent.click(await screen.findByRole('button', { name: 'Review…' }))
      expect(mocks.openDevtools).toHaveBeenCalledExactlyOnceWith('ready')
    }
    finally {
      warn.mockRestore()
    }
  })

  it('closes only the current invitation for this account and keeps the repair dot', async () => {
    const attention = devtoolsAttention(scopeController.signal)
    const dismiss = (userId: string) => emitAccountStateChanged({
      accountKey: storageAccountFor(TEST_HUB, userId),
      domain: AccountStateDomain.DEVTOOLS_INVITATION_DISMISSED,
    })
    const on = { state: SetupCapabilityState.ON }
    const row = { route: 'desktop', label: 'Local', os: '', online: true, loading: false }
    const issue = { ...on, notes: [{ severity: SetupNoteSeverity.WARNING }] }
    renderDesktopInvitation()
    await screen.findByRole('button', { name: 'Set Up' })
    attention.replace([{ ...row, status: setupHost('local', { terminal: issue, agents: on }) }], true)
    dismiss('another-user')
    expect(screen.getByRole('button', { name: 'Review…' })).toBeVisible()
    dismiss('u-1')
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(attention.routes().has('desktop')).toBe(true)
    expect(mocks.dismiss).not.toHaveBeenCalled()
    expect(mocks.saveAccount).not.toHaveBeenCalled()
    expect(mocks.saveDevice).not.toHaveBeenCalled()
    attention.replace([{ ...row, status: setupHost('local', { terminal: on, agents: on }) }], true)
    attention.replace([{ ...row, status: setupHost('local') }], true)
    expect(screen.getByRole('button', { name: 'Set Up' })).toBeVisible()
  })

  it('shows a new Worker reminder while the dismissed Worker still needs setup', async () => {
    mocks.desktop = false
    const [workers, setWorkers] = createSignal([create(WorkerSchema, { id: 'first', online: true })])
    mocks.workerGet.mockImplementation(async (id: string) => ({ status: setupHost(id) }))
    render(() => <DevtoolsInvitation ready={true} workers={workers()} isConnected={() => true} />)
    await screen.findByRole('button', { name: 'Review…' })
    emitAccountStateChanged({
      accountKey: storageAccountFor(TEST_HUB, 'u-1'),
      domain: AccountStateDomain.DEVTOOLS_INVITATION_DISMISSED,
    })
    expect(screen.queryByRole('complementary')).toBeNull()
    setWorkers(rows => [...rows, create(WorkerSchema, { id: 'second', online: true })])
    await settle()
    fireEvent.click(screen.getByRole('button', { name: 'Review…' }))
    expect(mocks.openDevtools).toHaveBeenCalledExactlyOnceWith('second')
  })

  it('opens Review even if the notification fails', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      mocks.desktop = false
      mocks.workerGet.mockResolvedValueOnce({ status: setupHost('ready') })
      mocks.dismiss.mockRejectedValueOnce(new Error('Offline'))
      const workers = [create(WorkerSchema, { id: 'ready', online: true })]
      render(() => <DevtoolsInvitation ready={true} workers={workers} isConnected={() => true} />)
      fireEvent.click(await screen.findByRole('button', { name: 'Review…' }))
      expect(mocks.openDevtools).toHaveBeenCalledExactlyOnceWith('ready')
      await waitFor(() => expect(warn).toHaveBeenCalledOnce())
    }
    finally {
      warn.mockRestore()
    }
  })

  it('uses the latest inspection, including failed checks and partial setup', async () => {
    const pending = deferred<{ status: ReturnType<typeof setupHost> }>()
    mocks.getDevtools.mockReturnValueOnce(pending.promise)
    renderDesktopInvitation()
    await waitFor(() => expect(mocks.getDevtools).toHaveBeenCalledOnce())
    const attention = devtoolsAttention(scopeController.signal)
    const row = { route: 'desktop', label: 'Local', os: '', online: true, loading: false }
    const on = { state: SetupCapabilityState.ON }
    const update = (status: ReturnType<typeof setupHost>) => attention.replace([{ ...row, status }], true)
    update(setupHost('local', { terminal: on, agents: on }))
    pending.resolve({ status: setupHost('local') })
    await pending.promise
    expect(screen.queryByRole('complementary')).toBeNull()
    update(setupHost('local', { terminal: on }))
    expect(screen.getByRole('button', { name: 'Set Up' })).toBeVisible()
    for (const kind of [SetupNoteKind.CLI_MISSING, SetupNoteKind.CLI_OUTDATED, SetupNoteKind.SHELL_INCOMPLETE, SetupNoteKind.SKILL_OUTDATED]) {
      update(setupHost('local', { terminal: on, agents: { ...on, notes: [{ kind, severity: SetupNoteSeverity.WARNING }] } }))
      expect(screen.getByRole('button', { name: 'Review…' })).toBeVisible()
    }
    attention.replace([{ ...row, error: 'Disconnected' }], true)
    expect(screen.queryByRole('complementary')).toBeNull()
    update(setupHost('local', { terminal: { ...on, notes: [{ severity: SetupNoteSeverity.INFO }] }, agents: { state: SetupCapabilityState.UNAVAILABLE } }))
    expect(screen.queryByRole('complementary')).toBeNull()
    update(setupHost('local'))
    expect(screen.getByRole('button', { name: 'Set Up' })).toBeVisible()
    attention.replace([], true)
    expect(screen.queryByRole('complementary')).toBeNull()
  })

  it.each([null, true])('turns off reminders on this device alone with override %s', async (override) => {
    const [enabled, setEnabled] = createSignal(false)
    mocks.enabled = enabled
    mocks.override = override
    mocks.saveDevice.mockImplementation((value: boolean) => {
      setEnabled(value)
    })
    renderDesktopInvitation()
    expect(mocks.getDevtools).not.toHaveBeenCalled()
    setEnabled(true)
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    fireEvent.click(screen.getByRole('button', { name: 'Turn Off on This Device' }))
    expect(mocks.dismiss).toHaveBeenCalledOnce()
    expect(mocks.saveDevice).toHaveBeenCalledExactlyOnceWith(false)
    expect(mocks.saveAccount).not.toHaveBeenCalled()
    expect(screen.queryByRole('complementary')).toBeNull()
    setEnabled(true)
    await screen.findByRole('button', { name: 'Set Up' })
    scopeController.abort()
    expect(screen.queryByRole('complementary')).toBeNull()
  })

  it('clears the active override only after a successful account save', async () => {
    mocks.override = true
    const pending = deferred<void>()
    mocks.saveAccount.mockReturnValueOnce(pending.promise)
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    const account = screen.getByRole('button', { name: 'Turn Off for Account' })
    fireEvent.click(account)
    expect(mocks.saveAccount).toHaveBeenCalledExactlyOnceWith('show_devtools_reminders', false)
    expect(mocks.saveDevice).not.toHaveBeenCalled()
    expect(account).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Remind Me Later' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Turn Off on This Device' })).toBeDisabled()
    expect(mocks.dismiss).not.toHaveBeenCalled()
    pending.resolve()
    await waitFor(() => expect(mocks.saveDevice).toHaveBeenCalledExactlyOnceWith(null))
    expect(mocks.dismiss).toHaveBeenCalledOnce()
  })

  it('keeps the override after a failed account save and allows a local choice', async () => {
    mocks.override = true
    mocks.saveAccount.mockRejectedValueOnce(new Error('Save failed'))
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    fireEvent.click(screen.getByRole('button', { name: 'Turn Off for Account' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Save failed')
    expect(mocks.dismiss).not.toHaveBeenCalled()
    expect(mocks.saveDevice).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Turn Off on This Device' }))
    expect(mocks.saveDevice).toHaveBeenCalledExactlyOnceWith(false)
  })

  it('leaves a new session alone when the previous account save finishes', async () => {
    mocks.override = true
    const pending = deferred<void>()
    mocks.saveAccount.mockReturnValueOnce(pending.promise)
    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    fireEvent.click(screen.getByRole('button', { name: 'Turn Off for Account' }))
    scopeController.abort()
    pending.resolve()
    await pending.promise
    expect(mocks.dismiss).not.toHaveBeenCalled()
    expect(mocks.saveDevice).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('aborts an in-flight setDevtools call on trust-scope abort without rendering an error banner', async () => {
    let capturedSignal: AbortSignal | undefined
    let rejectPending!: (reason?: unknown) => void
    mocks.setDevtools.mockImplementation((_req: unknown, opts?: { signal?: AbortSignal }) => {
      capturedSignal = opts?.signal
      return new Promise((_resolve, reject) => {
        rejectPending = reject
      })
    })

    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))

    await waitFor(() => expect(capturedSignal).toBeDefined())
    expect(capturedSignal?.aborted).toBe(false)

    scopeController.abort()
    expect(capturedSignal?.aborted).toBe(true)

    rejectPending(new Error('connection closed after abort'))
    await Promise.resolve()
    await Promise.resolve()

    expect(screen.queryByRole('complementary', { name: 'Developer tools invitation' })).not.toBeInTheDocument()
    expect(screen.queryByText(/connection closed after abort/)).not.toBeInTheDocument()
  })

  it('forwards AbortSignal to getDevtools and omits unavailable capabilities from Set up', async () => {
    mocks.getDevtools.mockResolvedValue({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.UNAVAILABLE, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })

    renderDesktopInvitation()
    const setUpBtn = await screen.findByRole('button', { name: 'Set Up' })
    expect(mocks.getDevtools).toHaveBeenCalledWith({}, expect.objectContaining({
      signal: expect.any(AbortSignal),
    }))

    fireEvent.click(setUpBtn)
    await screen.findByText(/Developer tools set up/)
    expect(mocks.setDevtools).toHaveBeenCalledWith(
      { agents: true, expectedDestinationId: 'local' },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )
  })

  it('accepts a desktop reply whose local workerId appeared during setup', async () => {
    mocks.getDevtools.mockResolvedValue({
      status: setupHost('local', {
        workerId: '',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('local', {
        workerId: 'w-local',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
      warnings: ['Check Fish configuration'],
    }))

    renderDesktopInvitation()
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    await screen.findByText('Developer tools set up.')
    expect(screen.getByText('Check Fish configuration')).toBeInTheDocument()
  })
})
