import type { AutomationTabViewProps } from './AutomationTabView'
import type { SaveAutomationResponse } from '~/generated/proto/leapmux/v1/automation_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AutomationNews, AutomationPauseReason, AutomationRunSchema, AutomationRunStatus, GetAutomationResponseSchema, SaveAutomationResponseSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { SETTLE_MS } from '~/lib/settling'
import { automationsStore } from '~/stores/automations.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred, settle } from '~/test-support/async'
import { automationSpec, idle, saveButton, type } from '~/test-support/automationForm'
import { at, automation, checkState, forgetAutomations, known, sendAutomations, timeState } from '~/test-support/automations'
import { automationWorkerRpc } from '~/test-support/automationWorker'
import { withPreferences } from '~/test-support/preferencesProvider'
import { provideAutomationShell, refOf } from './automationShell'
import '~/components/chat/providers'

const rpc = vi.hoisted(() => ({
  runAutomation: vi.fn(),
  listAutomationRuns: vi.fn(),
  getAutomationSettings: vi.fn(),
  restoreAutomation: vi.fn(),
}))
vi.mock('~/api/workerRpc', async () => {
  const worker = (await import('~/test-support/automationWorker')).automationWorkerRpc
  return { ...worker, workerAutomation: { ...worker.workerAutomation, ...rpc } }
})
const warn = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', async importOriginal => ({ ...await importOriginal<typeof import('../common/Toast')>(), showWarnToastWithLoggedCause: warn }))
const { AutomationTabView } = await import('./AutomationTabView')
const calls = automationWorkerRpc.workerAutomation
const ref = refOf(known())
const run = () => screen.getByRole('button', { name: 'Run Now' })
const select = (name: string) => fireEvent.click(screen.getByRole('radio', { name }))
const present = (revision = 3n, name = ref.name) => create(GetAutomationResponseSchema, { automation: automation({ revision, name }), spec: automationSpec({ name }) })

function mount(initial?: AutomationTabViewProps['target']) {
  const [visible, setVisible] = createSignal(true)
  const [target, setTarget] = createSignal(initial)
  const openRun = vi.fn()
  const unregister = vi.fn()
  let guard!: () => Promise<boolean>
  const workers = () => [create(WorkerSchema, { id: 'w-1', online: true })]
  const view = render(withPreferences(() => {
    provideAutomationShell({ openRun, openWorkspace: vi.fn(), deleteAutomation: vi.fn() })
    return (
      <WorkerRegistryProvider registry={{ workers, sshGatewayWorkers: () => [], loaded: () => true, error: () => null, refetch: async () => {}, openRegisterWorker: () => {}, openConnectSsh: () => {} }}>
        <AutomationTabView
          automation={ref}
          visible={visible()}
          repoGitStore={createRepoGitStore()}
          target={target()}
          registerCloseGuard={(check) => {
            guard = check
            return unregister
          }}
        />
      </WorkerRegistryProvider>
    )
  }))
  return { ...view, openRun, guard, unregister, setVisible, setTarget }
}

beforeEach(() => {
  setStorageAccountForTests('user-1')
  rpc.listAutomationRuns.mockResolvedValue({ runs: [], hasMore: false })
  rpc.getAutomationSettings.mockResolvedValue({ settings: { keepRuns: 10 } })
  calls.getAutomation.mockResolvedValue(present())
  calls.saveAutomation.mockResolvedValue(create(SaveAutomationResponseSchema, { automation: automation() }))
})

afterEach(() => {
  cleanup()
  forgetAutomations()
  vi.useRealTimers()
  vi.clearAllMocks()
})

describe('AutomationTabView', () => {
  it('shows the schedule as it arrives and updates the next check without promising a run', async () => {
    vi.useFakeTimers({ now: new Date(2026, 11, 14, 8, 59, 45) })
    mount()
    expect(screen.getByRole('heading')).toHaveTextContent(ref.name)
    expect(screen.getByText('Loading…')).toBeVisible()
    sendAutomations(known({ events: [
      timeState({ nextDueAt: at(new Date(2026, 11, 14, 10).toISOString()) }),
      checkState({ nextDueAt: at(new Date(2026, 11, 14, 9).toISOString()) }),
    ] }))
    expect(screen.getByText('Weekdays at 09:00 · Asia/Seoul')).toBeVisible()
    expect(screen.getByText('The disk is full · Every 5 minutes')).toBeVisible()
    expect(screen.getByText('Next check').nextElementSibling).toHaveTextContent('09:00')
    expect(screen.queryByText('Next run')).toBeNull()
    await vi.advanceTimersByTimeAsync(30_000)
    expect(screen.getByText('Next check').nextElementSibling).toHaveTextContent('09:05')
    automationsStore.applyLevel(ref.workerId, automation({ events: [] }))
    expect(screen.getByText('Manual only')).toBeVisible()
    expect(screen.getByText('Not scheduled')).toBeVisible()
    expect(screen.getByText('No runs yet')).toBeVisible()
    expect(run()).toBeEnabled()
    expect(rpc.runAutomation).not.toHaveBeenCalled()
  })

  it('keeps the schedule offline and uses the right Worker when two Workers have the same ID for an Automation', async () => {
    sendAutomations(known({ name: 'Other' }, 'w-2'), known())
    automationsStore.markOffline('w-1')
    mount()
    expect(screen.getByRole('heading')).toHaveTextContent(ref.name)
    expect(screen.getByText('Status').nextElementSibling).toHaveTextContent('w-1 is offline.')
    expect(screen.getByText(/Weekdays at/)).toBeVisible()
    expect(screen.queryByText('Next run')).toBeNull()
    expect(run()).toBeDisabled()
    select('Configuration')
    expect(within(screen.getByTestId('automation-configuration')).getByText('w-1 is offline.')).toBeVisible()
    expect(calls.getAutomation).not.toHaveBeenCalled()
    sendAutomations(known())
    await idle()
    expect(screen.getByLabelText('Name')).toHaveValue(ref.name)
    select('Runs')
    expect(screen.getByText('Next run')).toBeVisible()
    expect(run()).toBeEnabled()
  })

  it('shows only runs when the workspace enters the archive and preserves the draft on return', async () => {
    sendAutomations(known())
    mount({ view: 'edit', nonce: 1 })
    await idle()
    await type(screen.getByLabelText('Name'), 'Keep this edit')
    sendAutomations(known({ pauseReason: AutomationPauseReason.WORKSPACE_ARCHIVED }))
    await idle()
    expect(screen.getByTestId('automation-configuration')).not.toBeVisible()
    expect(screen.getByTestId('automation-summary')).toBeVisible()
    expect(screen.queryByRole('radio', { name: 'Versions' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Run Now' })).toBeNull()
    sendAutomations(known())
    await idle()
    expect(screen.getByTestId('automation-configuration')).toBeVisible()
    expect(screen.getByLabelText('Name')).toHaveValue('Keep this edit')
  })

  it('disables the open editor during a disconnect and keeps its draft when the Worker returns', async () => {
    sendAutomations(known())
    mount({ view: 'edit', nonce: 1 })
    await idle()
    await type(screen.getByLabelText('Name'), 'Changed')
    automationsStore.markOffline(ref.workerId)
    expect(saveButton()).toBeDisabled()
    sendAutomations(known())
    await idle()
    expect(screen.getByLabelText('Name')).toHaveValue('Changed')
    expect(saveButton()).toBeEnabled()
  })

  it('prevents a duplicate start and re-enables Run Now after the Worker refuses it', async () => {
    sendAutomations(known())
    const answer = deferred<void>()
    rpc.runAutomation.mockReturnValueOnce(answer.promise)
    mount()
    fireEvent.click(run())
    expect(run()).toBeDisabled()
    fireEvent.click(run())
    expect(rpc.runAutomation).toHaveBeenCalledExactlyOnceWith(ref.workerId, { automationId: ref.automationId, requestId: expect.any(String), text: '' })
    answer.reject(new Error('Could not start the run'))
    await vi.waitFor(() => expect(run()).toBeEnabled())
    expect(warn).toHaveBeenCalledOnce()
  })

  it('disables a second manual run only while the first is working', async () => {
    rpc.listAutomationRuns.mockResolvedValue({ runs: [create(AutomationRunSchema, { runId: 'r', status: AutomationRunStatus.WORKING, eventId: '' })] })
    sendAutomations(known({ workingRuns: 1 }))
    mount()
    await vi.waitFor(() => expect(run()).toBeDisabled())
    sendAutomations(known({ workingRuns: 0 }))
    expect(run()).toBeEnabled()
  })

  it('keeps an expanded run and earlier pages when opening its agent and changing views', async () => {
    const first = create(AutomationRunSchema, { runId: 'new' })
    const older = create(AutomationRunSchema, { runId: 'old', text: '1\n2\n3\n4', agentId: 'agent' })
    rpc.listAutomationRuns.mockImplementation(async (_, { beforeRunId }) => beforeRunId
      ? { runs: [older], hasMore: false }
      : { runs: [first], hasMore: true })
    sendAutomations(known())
    const { openRun, setVisible } = mount()
    fireEvent.click(await screen.findByRole('button', { name: 'Show More' }))
    const row = await screen.findByTestId('automation-run-row-old')
    fireEvent.click(within(row).getByRole('button', { name: 'Show All' }))
    fireEvent.click(within(row).getByRole('button', { name: 'Open' }))
    expect(openRun).toHaveBeenCalledExactlyOnceWith(['agent'], ref.workspaceId)
    setVisible(false)
    setVisible(true)
    select('Versions')
    await settle()
    expect(screen.getByText('No earlier versions.')).toBeVisible()
    select('Runs')
    expect(rpc.listAutomationRuns).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('automation-run-row-old')).toBe(row)
    expect(within(row).getByRole('button', { name: 'Show Less' })).toBeVisible()
    expect(row).toHaveAttribute('aria-current', 'true')
    expect(screen.getByTestId('automation-run-row-new')).not.toHaveAttribute('aria-current')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('loads a new revision into a clean form and focuses a refused inline option', async () => {
    sendAutomations(known())
    const { guard, unmount } = mount({ view: 'edit', nonce: 0 })
    await idle()
    calls.getAutomation.mockResolvedValue(present(4n, 'Renamed'))
    sendAutomations(known({ revision: 4n, name: 'Renamed' }))
    await idle()
    expect(screen.getByLabelText('Name')).toHaveValue('Renamed')
    const command = screen.getByLabelText('Only if')
    await type(command, 'x'.repeat(16_385))
    expect(saveButton()).toBeDisabled()
    expect(command).toHaveAttribute('aria-invalid', 'true')
    await type(command, 'test')
    calls.saveAutomation.mockResolvedValueOnce(create(SaveAutomationResponseSchema, { faults: [{ field: 'only_if', text: 'Invalid command.' }] }))
    fireEvent.click(saveButton())
    await idle()
    expect(command).toHaveFocus()
    expect(screen.getByText('Invalid command.')).toBeVisible()
    expect(screen.queryByRole('dialog')).toBeNull()
    const close = guard()
    unmount()
    expect(await close).toBe(false)
  })

  it('keeps inline options and configuration changes across requests and asks outside a hidden tab before closing', async () => {
    sendAutomations(known())
    const { guard, setVisible, setTarget, unmount, unregister } = mount({ view: 'edit', nonce: 0 })
    await idle()
    expect(await guard()).toBe(true)
    await type(screen.getByLabelText('Only if'), 'test -f ready')
    select('Tell Me')
    select('Runs')
    setTarget({ view: 'edit', nonce: 0 })
    expect(screen.getByRole('radio', { name: 'Runs' })).toBeChecked()
    setTarget({ view: 'edit', nonce: 1 })
    expect(screen.getByLabelText('Only if')).toHaveValue('test -f ready')
    expect(screen.getByRole('radio', { name: 'Tell Me' })).toBeChecked()
    expect(screen.queryByRole('dialog')).toBeNull()
    select('Versions')
    setVisible(false)
    const close = guard()
    const confirm = screen.getByRole('dialog', { name: 'Discard Your Changes' })
    expect(screen.getByTestId('automation-tab')).not.toContainElement(confirm)
    expect(await guard()).toBe(false)
    fireEvent.click(within(confirm).getByRole('button', { name: 'Keep Editing' }))
    expect(await close).toBe(false)
    setVisible(true)
    select('Configuration')
    expect(screen.getByLabelText('Only if')).toHaveValue('test -f ready')
    const discard = guard()
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    expect(await discard).toBe(true)
    unmount()
    expect(unregister).toHaveBeenCalledOnce()
  })

  it('keeps a draft on its original revision, blocks closing during a save and resolves conflicts', async () => {
    sendAutomations(known())
    const { guard } = mount({ view: 'edit', nonce: 1 })
    await idle()
    await type(screen.getByLabelText('Only if'), 'test -f ready')
    select('Tell Me')
    select('Runs')
    calls.getAutomation.mockResolvedValue(present(4n, 'Another name'))
    sendAutomations(known({ revision: 4n, name: 'Another name' }))
    select('Configuration')
    const save = deferred<SaveAutomationResponse>()
    calls.saveAutomation.mockReturnValueOnce(save.promise)
    fireEvent.click(saveButton())
    expect(await guard()).toBe(false)
    expect(calls.saveAutomation).toHaveBeenCalledWith('w-1', expect.objectContaining({
      expectedRevision: 3n,
      spec: expect.objectContaining({ onlyIf: expect.objectContaining({ command: 'test -f ready' }), notifyWhenDone: true }),
    }))
    save.reject(new ChannelError('rpc', 'Another version', { code: Code.Aborted }))
    fireEvent.click(await screen.findByRole('button', { name: 'Save Mine' }))
    await settle()
    expect(calls.saveAutomation.mock.calls[1]?.[1].expectedRevision).toBe(4n)
    expect(await guard()).toBe(true)
    expect(screen.getByRole('radio', { name: 'Runs' })).toBeChecked()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('restores the displayed revision without dismissing the tab', async () => {
    vi.useFakeTimers()
    const changed = known({ news: AutomationNews.CHANGED, earlierVersions: 1 })
    sendAutomations(changed)
    calls.getAutomation.mockResolvedValueOnce(create(GetAutomationResponseSchema, {
      automation: changed.automation,
      spec: automationSpec(),
      earlierVersions: [{ number: 1 }],
    }))
    rpc.restoreAutomation.mockResolvedValue({ faults: [] })
    mount({ view: 'versions', nonce: 2 })
    await vi.advanceTimersByTimeAsync(SETTLE_MS)
    fireEvent.click(screen.getByRole('button', { name: 'Restore Version 1' }))
    await vi.advanceTimersByTimeAsync(0)
    expect(rpc.restoreAutomation).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', expectedRevision: 3n, version: 1 })
    expect(screen.getByText('No earlier versions.')).toBeVisible()
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})
