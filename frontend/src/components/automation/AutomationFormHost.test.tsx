import type { MessageInitShape } from '@bufbuild/protobuf'
import type { LaunchLocation } from '~/components/shell/launchContext'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationAnswer, GetAutomationResponseSchema, SaveAutomationResponseSchema, TestAutomationCommandResponseSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { automationSpec, checkEvent, form, idle, nextRun, press, saveButton, timeEvent, type } from '~/test-support/automationForm'
import { automationWorkerRpc, REPOSITORY } from '~/test-support/automationWorker'
import { withPreferences } from '~/test-support/preferencesProvider'
import { reasonOf } from '~/test-support/tooltipReason'
import { automationFormTarget, editAutomation, newAutomation } from './automationShell'
import '~/components/chat/providers'

vi.mock('~/api/workerRpc', async () => (await import('~/test-support/automationWorker')).automationWorkerRpc)
const { AutomationFormHost } = await import('./AutomationFormHost')
const calls = automationWorkerRpc.workerAutomation

const refusal = (code: Code, message: string) => new ChannelError('rpc', message, { code })
const present = (spec = automationSpec(), revision = 3n) => create(GetAutomationResponseSchema, { automation: { automationId: 'a-1', revision }, spec })
const saved = (init: MessageInitShape<typeof SaveAutomationResponseSchema> = { automation: { automationId: 'a-1' } }) => create(SaveAutomationResponseSchema, init)
const stored = { automationId: 'a-1', name: 'Watch payments-api', workerId: 'w-1', workspaceId: 'ws-1' }

async function mount(shown: LaunchLocation = { workerId: 'w-1', workingDir: REPOSITORY }, online = true) {
  const of = (isOnline: boolean) => [create(WorkerSchema, { id: 'w-1', online: isOnline }), create(WorkerSchema, { id: 'w-2', online: true })]
  const [workers, setWorkers] = createSignal(of(online))
  const view = render(withPreferences(() => (
    <WorkerRegistryProvider registry={{ workers, sshGatewayWorkers: () => [], loaded: () => true, error: () => null, refetch: async () => {}, openRegisterWorker: () => {}, openConnectSsh: () => {} }}>
      <AutomationFormHost shown={() => shown} repoGitStore={createRepoGitStore()} />
    </WorkerRegistryProvider>
  )))
  await idle()
  return {
    ...view,
    setOnline: async (isOnline: boolean) => {
      setWorkers(of(isOnline))
      await idle()
    },
  }
}
async function edit() {
  editAutomation(stored)
  await idle()
}
const name = () => within(form()).getByLabelText('Name')
const folder = () => screen.getByTestId('choose-primary')

beforeEach(() => {
  setStorageAccountForTests('user-1')
  calls.getAutomation.mockResolvedValue(present())
  calls.saveAutomation.mockResolvedValue(saved())
  calls.previewAutomationTime.mockResolvedValue(nextRun('2026-12-28T00:00:00Z'))
})
afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('AutomationFormHost for a new Automation', () => {
  it('shows nothing until somebody asks for the form, and closes it with the shell', async () => {
    const { unmount } = await mount()
    expect(screen.queryByTestId('automation-dialog')).toBeNull()
    newAutomation()
    await idle()
    expect(within(form()).getByRole('heading', { name: 'New Automation' })).toBeVisible()
    expect(calls.getAutomation).not.toHaveBeenCalled()
    unmount()
    expect(automationFormTarget()).toBeUndefined()
  })

  it('starts in the folder of the tab on screen, with Smart', async () => {
    await mount()
    newAutomation()
    await idle()
    expect(folder()).toHaveAttribute('data-full-path', REPOSITORY)
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Auto')
  })

  it('does not start at a machine that is offline', async () => {
    await mount(undefined, false)
    newAutomation()
    await idle()
    expect(folder()).not.toHaveAttribute('data-full-path', REPOSITORY)
    expect(reasonOf(saveButton())).toBe('Add an event first.')
  })

  it('creates it at the selected machine, and closes', async () => {
    await mount()
    newAutomation({ workerId: 'w-1', spec: automationSpec() })
    await idle()
    fireEvent.click(saveButton())
    await idle()
    expect(calls.saveAutomation).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: expect.stringMatching(/.+/), expectedRevision: 0n, spec: expect.objectContaining({ name: 'Watch payments-api' }) })
    expect(screen.queryByTestId('automation-dialog')).toBeNull()
    expect(automationFormTarget()).toBeUndefined()
  })

  it('stores the changed values over the ones of a save whose answer did not arrive', async () => {
    await mount()
    newAutomation({ workerId: 'w-1', spec: automationSpec() })
    await idle()
    calls.saveAutomation
      .mockRejectedValueOnce(new Error('The machine did not answer.'))
      .mockRejectedValueOnce(refusal(Code.AlreadyExists, 'This machine has another Automation with this ID.'))
    calls.getAutomation.mockResolvedValue(present(automationSpec(), 1n))
    fireEvent.click(saveButton())
    await idle()
    expect(screen.getByText('The machine did not answer.')).toBeVisible()
    await type(name(), 'Better name')
    fireEvent.click(saveButton())
    await idle()
    const [first, second, third] = calls.saveAutomation.mock.calls.map(([, request]) => request)
    expect([second!.automationId, third!.automationId]).toEqual([first!.automationId, first!.automationId])
    expect(third).toMatchObject({ expectedRevision: 1n, spec: { name: 'Better name' } })
    expect(screen.queryByTestId('automation-dialog'), 'the user has one Automation').toBeNull()
  })
})

describe('AutomationFormHost for a stored Automation', () => {
  it('reads it from its machine, and saves the version that the user saw', async () => {
    await mount()
    await edit()
    expect(calls.getAutomation).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1' }, { signal: expect.any(AbortSignal) })
    expect(within(form()).getByRole('heading', { name: 'Edit Watch payments-api' })).toBeVisible()
    await type(name(), 'Other')
    await press('Save')
    expect(calls.saveAutomation).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', expectedRevision: 3n, spec: expect.objectContaining({ name: 'Other' }) })
    expect(screen.queryByTestId('automation-dialog')).toBeNull()
  })

  it('offers another try after a failed read', async () => {
    calls.getAutomation.mockRejectedValueOnce(refusal(Code.NotFound, 'This Automation does not exist any more.'))
    await mount()
    await edit()
    expect(within(form()).getByRole('alert')).toHaveTextContent('This Automation does not exist any more.')
    await press('Retry')
    expect(name()).toHaveValue('Watch payments-api')
  })

  it('asks an offline machine nothing, and reads as soon as it is back', async () => {
    const { setOnline } = await mount(undefined, false)
    await edit()
    expect(calls.getAutomation).not.toHaveBeenCalled()
    expect(within(form()).getByRole('alert')).toHaveTextContent('is offline. You can change this Automation when it is back.')
    await setOnline(true)
    expect(name()).toHaveValue('Watch payments-api')
    await setOnline(false)
    await setOnline(true)
    expect(calls.getAutomation, 'the open form keeps its version').toHaveBeenCalledOnce()
  })

  it('shows each fault of the machine at its field', async () => {
    calls.saveAutomation.mockResolvedValueOnce(saved({ faults: [{ field: 'name', text: 'The name is wrong.' }, { field: 'stop_after', text: 'The time limit is wrong.' }, { field: '', text: 'Everything is wrong.' }] }))
    await mount()
    await edit()
    await type(name(), 'Other')
    await press('Save')
    expect(document.getElementById(name().getAttribute('aria-describedby')!)).toHaveTextContent('The name is wrong.')
    expect(name()).toHaveFocus()
    expect(screen.getByText('The time limit is wrong.')).toBeVisible()
    expect(screen.getByText('Everything is wrong.')).toBeVisible()
  })

  it('shows the present version when somebody else saved another one', async () => {
    calls.saveAutomation.mockRejectedValueOnce(refusal(Code.Aborted, 'This Automation changed after you looked at it.'))
    await mount()
    await edit()
    calls.getAutomation.mockResolvedValueOnce(present(automationSpec({ events: [checkEvent({ intervalSeconds: 60 })] }), 9n))
    await type(name(), 'Mine')
    await press('Save')
    expect(screen.getByText('Their version: every minute in place of every 5 minutes.')).toBeVisible()
    await press('Save Mine')
    expect(calls.saveAutomation.mock.calls[1]![1]).toMatchObject({ expectedRevision: 9n, spec: { name: 'Mine' } })
    expect(screen.queryByTestId('automation-dialog')).toBeNull()
  })

  it('tests a command until its end, and only once', async () => {
    calls.testAutomationCommand.mockResolvedValueOnce(create(TestAutomationCommandResponseSchema, { outcome: { answer: AutomationAnswer.RUN, exitCode: 1, durationMs: 400, output: 'full' } }))
    await mount()
    await edit()
    await press('Test Check')
    expect(calls.testAutomationCommand).toHaveBeenCalledExactlyOnceWith('w-1', { command: { case: 'check', value: { command: 'df -Pk /', shell: '', intervalSeconds: 300 } }, launch: expect.objectContaining({ workingDir: REPOSITORY, permissionPreset: PermissionPresetKind.SMART }) }, { signal: expect.any(AbortSignal), waitWhileConnected: true, retryUnavailable: false })
    expect(screen.getByText('Exit code 1 after 0.4 seconds. The check found a problem. A run would start.')).toBeVisible()
  })

  it('asks the machine for the next run', async () => {
    calls.getAutomation.mockResolvedValue(present(automationSpec({ events: [timeEvent()] })))
    await mount()
    await edit()
    await vi.waitFor(() => expect(screen.getByText('Next run: Monday, December 28, at 09:00')).toBeVisible())
    expect(calls.previewAutomationTime).toHaveBeenCalledExactlyOnceWith('w-1', { time: { expression: 'weekdays 09:00', timeZone: 'Asia/Seoul', randomDelaySeconds: 0 } }, { signal: expect.any(AbortSignal) })
  })
})
