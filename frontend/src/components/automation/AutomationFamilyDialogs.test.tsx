import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AutomationChangeKind } from '~/generated/proto/leapmux/v1/automation_pb'
import { ChannelError } from '~/lib/channelError'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred } from '~/test-support/async'
import { forgetAutomations, known, sendAutomations } from '~/test-support/automations'

const changeAutomationState = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', () => ({ workerAutomation: { changeAutomationState } }))
const { AutomationFamilyDialog } = await import('./AutomationFamilyDialogs')

const root = known({ name: 'Weekly CI review' })
const member = (id: string, workerId = 'w-1') => known({ automationId: id, name: id, ancestors: [{ automationId: 'a-1', name: 'Weekly CI review' }] }, workerId)
const { PAUSE, RESUME } = AutomationChangeKind

function open(change: 'pause' | 'resume', machines: Record<string, boolean> = { 'w-1': true, 'w-2': true }) {
  const onClose = vi.fn()
  const registry = { workers: () => Object.entries(machines).map(([id, online]) => ({ id, online })) } as unknown as WorkerRegistry
  render(() => (
    <WorkerRegistryProvider registry={registry}>
      <AutomationFamilyDialog automation={{ automationId: 'a-1', name: 'Weekly CI review', workerId: 'w-1', workspaceId: 'ws-1' }} change={change} onClose={onClose} />
    </WorkerRegistryProvider>
  ))
  return onClose
}
const dialog = () => screen.getByTestId('automation-family-dialog')
const press = (name: string) => fireEvent.click(within(dialog()).getByRole('button', { name }))
const calls = () => changeAutomationState.mock.calls.map(([workerId, request]) => [workerId, request.kind, request.family])

beforeEach(() => {
  changeAutomationState.mockResolvedValue({ keptFolders: [] })
  for (const [id, name] of [['w-1', 'mac-mini'], ['w-2', 'build-server'], ['w-3', 'laptop']])
    workerInfoStore.applyIdentity(id!, { name: name! })
})
afterEach(() => {
  cleanup()
  forgetAutomations()
  vi.clearAllMocks()
})

describe('AutomationFamilyDialog', () => {
  it('pauses only the Automation at the start, and its family with the checkbox', async () => {
    sendAutomations(root, member('b'), member('c', 'w-2'))
    const onClose = open('pause')
    expect(screen.getByRole('heading')).toHaveTextContent('Pause Weekly CI review')
    expect(dialog()).toHaveTextContent('No event starts a run until you resume it. A run that works now goes on until it is done.')
    const box = screen.getByRole('checkbox', { name: 'Pause the 2 Automations that its runs created also' })
    expect(box).not.toBeChecked()
    press('Pause')
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(calls()).toEqual([['w-1', PAUSE, false]])

    cleanup()
    changeAutomationState.mockClear()
    open('pause')
    fireEvent.click(screen.getByRole('checkbox'))
    press('Pause')
    await vi.waitFor(() => expect(calls()).toEqual([['w-2', PAUSE, true], ['w-1', PAUSE, true]]))
  })

  it('says what a resume does', async () => {
    sendAutomations(root, member('b'))
    const onClose = open('resume')
    expect(screen.getByRole('heading')).toHaveTextContent('Resume Weekly CI review')
    expect(dialog()).toHaveTextContent('Times from the pause start nothing. A problem that is still there starts a run.')
    expect(screen.getByRole('checkbox', { name: 'Resume the Automation that its runs created also' })).toBeInTheDocument()
    press('Resume')
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(calls()).toEqual([['w-1', RESUME, false]])
  })

  it('names each offline machine, also one without a known list, and does not ask it', async () => {
    sendAutomations(root, member('b'), member('c', 'w-2'))
    open('pause', { 'w-1': true, 'w-2': false, 'w-3': false })
    expect(within(dialog()).getAllByRole('status').map(note => note.textContent)).toEqual([
      'build-server is offline. Its Automations do not change.',
      'laptop is offline. LeapMux does not know whether it has Automations of this family.',
    ])
    fireEvent.click(screen.getByRole('checkbox', { name: 'Pause the Automation that its runs created also' }))
    press('Pause')
    await vi.waitFor(() => expect(calls()).toEqual([['w-1', PAUSE, true]]))
  })

  it('has no checkbox when every member is on an offline machine', () => {
    sendAutomations(root, member('c', 'w-2'))
    open('pause', { 'w-1': true, 'w-2': false })
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(within(dialog()).getByRole('status')).toHaveTextContent('build-server is offline.')
  })

  it('waits for the answer, and stays open with the reason of a failure', async () => {
    const answer = deferred<object>()
    changeAutomationState.mockReturnValue(answer.promise)
    sendAutomations(root, member('b'))
    const onClose = open('pause')
    press('Pause')
    expect(within(dialog()).getByRole('button', { name: 'Cancel' })).toBeDisabled()
    answer.reject(new ChannelError('rpc', 'The disk is full.', { code: Code.Internal }))
    expect(await screen.findByRole('alert')).toHaveTextContent('The disk is full.')
    expect(onClose).not.toHaveBeenCalled()
    changeAutomationState.mockResolvedValue({ keptFolders: [] })
    press('Pause')
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
