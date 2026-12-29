import type { ScratchFolderRef } from './scratchFolders'
import type { WorkspaceMemory } from '~/components/memory/workspaceMemory'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AutomationChangeKind } from '~/generated/proto/leapmux/v1/automation_pb'
import { ChannelError } from '~/lib/channelError'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred } from '~/test-support/async'
import { forgetAutomations, known, sendAutomations } from '~/test-support/automations'
import { workspaceMemory } from '~/test-support/workspaceMemory'

const automationRpc = vi.hoisted(() => ({ changeAutomationState: vi.fn(), getAutomation: vi.fn() }))
const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn(), showWarningNotificationToast: vi.fn() }))
vi.mock('~/api/workerRpc', () => ({ workerAutomation: automationRpc }))
vi.mock('~/components/common/Toast', () => toast)
const { DeleteAutomationDialog, DeleteWorkspaceDialog } = await import('./DeleteWorkspaceDialog')

const folder = (workerId: string, scratchId: string): ScratchFolderRef => ({ workerId, scratchId, path: `/data/scratch/${scratchId}` })

function setup(initial: readonly ScratchFolderRef[] = [], loading = false, memory: Partial<WorkspaceMemory> = {}) {
  const [folders, setFolders] = createSignal(initial)
  const [checking, setChecking] = createSignal(loading)
  const onAnswer = vi.fn()
  const parts = workspaceMemory(memory)
  render(() => (
    <DeleteWorkspaceDialog
      scratchFolders={folders()}
      checking={checking()}
      workerName={id => id === 'w1' ? 'imac' : 'gpu-01'}
      memory={parts}
      onAnswer={onAnswer}
    />
  ))
  return { setFolders, setChecking, onAnswer, move: parts.move }
}

const boxes = () => screen.queryAllByRole('checkbox')

async function confirm() {
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Confirm?' }))
}

describe('DeleteWorkspaceDialog', () => {
  it('offers no folder for a workspace without one', async () => {
    const h = setup()
    expect(screen.getByRole('dialog')).toHaveTextContent('This closes every tab of the workspace, and running work stops. Worktrees stay on disk.')
    expect(boxes()).toEqual([])
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [] })
  })

  it('keeps the folder unless the user chooses it', async () => {
    const h = setup([folder('w1', 's1')])
    expect(boxes()[0]).not.toBeChecked()
    expect(boxes()[0]).toHaveAccessibleName(/^Also delete the scratch folder on imac/)
    expect(boxes()[0]).toHaveAccessibleDescription('This deletes every file in the folder. You cannot undo it.')
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [] })
  })

  it('answers with the chosen folders alone', async () => {
    const h = setup([folder('w1', 's1'), folder('w1', 's2'), folder('w2', 's3')])
    // Two folders on one Worker need their paths.
    const options = screen.getAllByTestId('delete-scratch-folder')
    expect(options[0]).toHaveTextContent('s1')
    expect(options[2]).not.toHaveTextContent('s3')
    fireEvent.click(boxes()[1]!)
    fireEvent.click(boxes()[2]!)
    fireEvent.click(boxes()[2]!)
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [folder('w1', 's2')] })
  })

  it('shows a folder that loads later, and drops a chosen one that disappears', async () => {
    const h = setup([], true)
    expect(screen.getByRole('status')).toHaveTextContent('Looking for scratch folders')
    h.setFolders([folder('w1', 's1')])
    h.setChecking(false)
    expect(screen.queryByRole('status')).toBeNull()
    fireEvent.click(boxes()[0]!)
    // Its Worker went offline.
    h.setFolders([])
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [] })
  })

  it('answers nothing after a cancel', () => {
    const h = setup([folder('w1', 's1')])
    fireEvent.click(boxes()[0]!)
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
    expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith(undefined)
  })
})

describe('the memory in DeleteWorkspaceDialog', () => {
  const APP = { key: 'github.com/acme/payments-api', name: 'acme/payments-api' }
  const WEB = { key: 'github.com/acme/web', name: 'acme/web' }
  const box = () => screen.getByTestId('delete-workspace-memory')
  const move = () => within(box()).getByRole('radio', { name: /^Move/ })
  const drop = () => within(box()).getByRole('radio', { name: /^Delete/ })

  it('says nothing about a workspace without a memory', () => {
    setup([], false, { repositories: () => [APP] })
    expect(screen.queryByTestId('delete-workspace-memory')).toBeNull()
  })

  it('moves the entries to the only repository first', async () => {
    const moved = deferred<string | undefined>()
    const h = setup([], false, { entries: () => 5, repositories: () => [APP], move: vi.fn(() => moved.promise) })
    expect(box()).toHaveTextContent('The memory of this workspace has 5 entries.')
    expect(box()).toHaveTextContent('Deleted entries stay under Memory → Deleted for 30 days.')
    expect(move()).toHaveAccessibleName('Move them to acme/payments-api')
    expect(move()).toBeChecked()
    await confirm()
    expect(h.move).toHaveBeenCalledExactlyOnceWith(APP.key)
    expect(h.onAnswer).not.toHaveBeenCalled()
    expect(screen.getByTestId('confirm-dialog-spinner')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    moved.resolve(undefined)
    await vi.waitFor(() => expect(h.onAnswer).toHaveBeenCalledExactlyOnceWith({ scratchFolders: [] }))
  })

  it('keeps the workspace when the entries did not move, and tries again', async () => {
    const reasons = ['mac-mini did not answer.', undefined]
    const h = setup([], false, { entries: () => 5, repositories: () => [APP], move: vi.fn(async () => reasons.shift()) })
    await confirm()
    expect(await screen.findByRole('alert')).toHaveTextContent('mac-mini did not answer. The workspace is still here.')
    expect(h.onAnswer).not.toHaveBeenCalled()
    await confirm()
    await vi.waitFor(() => expect(h.onAnswer).toHaveBeenCalledOnce())
    expect(h.move).toHaveBeenCalledTimes(2)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('moves nothing when the user deletes the entries', async () => {
    const h = setup([], false, { entries: () => 1, repositories: () => [APP] })
    expect(move()).toHaveAccessibleName('Move it to acme/payments-api')
    fireEvent.click(drop())
    expect(move()).not.toBeChecked()
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledOnce()
    expect(h.move).not.toHaveBeenCalled()
  })

  it('moves to one of several repositories only when the user says so', async () => {
    const h = setup([], false, { entries: () => 5, repositories: () => [APP, WEB] })
    expect(drop()).toBeChecked()
    fireEvent.click(within(box()).getByRole('button', { name: /Repository/ }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'acme/web' }))
    expect(move()).toBeChecked()
    await confirm()
    await vi.waitFor(() => expect(h.onAnswer).toHaveBeenCalledOnce())
    expect(h.move).toHaveBeenCalledExactlyOnceWith(WEB.key)
  })

  it.each<[string, Partial<WorkspaceMemory>, string]>([
    ['entries without a repository', { entries: () => 5 }, 'Its 5 entries go to Memory → Deleted for 30 days.'],
    ['one entry without a repository', { entries: () => 1 }, 'Its 1 entry goes to Memory → Deleted for 30 days.'],
    ['entries and instructions', { entries: () => 5, hasInstructions: () => true }, 'Its 5 entries go to Memory → Deleted for 30 days. The instructions of the workspace end with it.'],
    ['only instructions', { hasInstructions: () => true, repositories: () => [APP] }, 'This also deletes the instructions that you wrote for the agents of this workspace.'],
  ])('only says what happens with %s', async (_, memory, text) => {
    const h = setup([], false, memory)
    expect(box().textContent).toBe(text)
    expect(within(box()).queryByRole('radio')).toBeNull()
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledOnce()
    expect(h.move).not.toHaveBeenCalled()
  })

  it('offers no move while no machine can save it', async () => {
    const h = setup([], false, { entries: () => 5, repositories: () => [APP], block: () => 'No machine is online.' })
    expect(move()).toBeDisabled()
    expect(drop()).toBeChecked()
    await confirm()
    expect(h.onAnswer).toHaveBeenCalledOnce()
    expect(h.move).not.toHaveBeenCalled()
  })

  it('offers a repository that a tab of an archived workspace shows later', async () => {
    const [repositories, setRepositories] = createSignal<{ key: string, name: string }[]>([])
    const h = setup([], true, { entries: () => 5, repositories })
    expect(within(box()).queryByRole('radio')).toBeNull()
    setRepositories([APP])
    expect(move()).toBeChecked()
    await confirm()
    expect(h.move).toHaveBeenCalledExactlyOnceWith(APP.key)
  })
})

describe('DeleteAutomationDialog', () => {
  const member = (id: string, workerId = 'w-1') => known({ automationId: id, name: id, ancestors: [{ automationId: 'a-1', name: 'Weekly CI review' }] }, workerId)
  const refused = (message: string) => new ChannelError('rpc', message, { code: Code.Unavailable })

  interface Setup {
    memory?: Partial<WorkspaceMemory>
    machines?: Record<string, boolean>
  }

  async function open({ memory = {}, machines = { 'w-1': true, 'w-2': true } }: Setup = {}) {
    const [online, setOnline] = createSignal(machines)
    const registry = { workers: () => Object.entries(online()).map(([id, isOnline]) => ({ id, online: isOnline })) } as unknown as WorkerRegistry
    const [onAnswer, onClose] = [vi.fn(), vi.fn()]
    const parts = workspaceMemory(memory)
    const { unmount } = render(() => (
      <WorkerRegistryProvider registry={registry}>
        <DeleteAutomationDialog automation={{ automationId: 'a-1', name: 'Weekly CI review', workerId: 'w-1', workspaceId: 'ws-1' }} memory={parts} onAnswer={onAnswer} onClose={onClose} />
      </WorkerRegistryProvider>
    ))
    await Promise.resolve()
    await Promise.resolve()
    // The shell takes the dialog away.
    onClose.mockImplementation(unmount)
    return { onAnswer, onClose, move: parts.move, setOnline }
  }
  const dialog = () => screen.getByTestId('delete-automation-dialog')
  const press = (name: string) => fireEvent.click(within(dialog()).getByRole('button', { name }))
  const calls = () => automationRpc.changeAutomationState.mock.calls.map(([workerId, request]) => [workerId, request.kind, request.family, request.deleteScratch ?? false])
  const { DELETE } = AutomationChangeKind

  beforeEach(() => {
    automationRpc.changeAutomationState.mockResolvedValue({ keptFolders: [] })
    automationRpc.getAutomation.mockResolvedValue({ scratchFolders: 0 })
    for (const [id, name] of [['w-1', 'mac-mini'], ['w-2', 'build-server'], ['w-3', 'laptop']])
      workerInfoStore.applyIdentity(id!, { name: name! })
  })
  afterEach(() => {
    cleanup()
    forgetAutomations()
    vi.clearAllMocks()
  })

  it('has the name in its title, no checkbox without a reason for one, and deletes at the machine', async () => {
    sendAutomations(known())
    const { onAnswer, onClose } = await open()
    expect(screen.getByRole('heading')).toHaveTextContent('Delete Weekly CI review')
    expect(dialog()).toHaveTextContent('This closes its workspace, and a run that works now stops. Its worktrees stay on disk.')
    expect(boxes()).toEqual([])
    await confirm()
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(calls()).toEqual([['w-1', DELETE, false, false]])
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('deleted')
    expect(toast.showWarningNotificationToast).not.toHaveBeenCalled()
  })

  it('leaves the family and the scratch folders alone until the user chooses them', async () => {
    sendAutomations(known(), member('b'), member('c'), member('d', 'w-2'))
    automationRpc.getAutomation.mockResolvedValue({ scratchFolders: 6 })
    const { onClose } = await open()
    expect(boxes().map(box => [box.closest('label')!.querySelector('span')!.textContent, (box as HTMLInputElement).checked])).toEqual([
      ['Also delete the 6 scratch folders of its runs', false],
      ['Delete the 3 Automations that its runs created also', false],
    ])
    expect(boxes()[0]).toHaveAccessibleDescription('This deletes every file in the folders. You cannot undo it.')
    for (const box of boxes())
      fireEvent.click(box)
    automationRpc.changeAutomationState.mockResolvedValue({ keptFolders: [{ path: '/scratch/x', reason: 'A tab in another workspace uses it' }] })
    await confirm()
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    // The other machine first, and the scratch folders only of this Automation.
    expect(calls()).toEqual([['w-2', DELETE, true, false], ['w-1', DELETE, true, true]])
    expect(toast.showWarningNotificationToast).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ title: 'A scratch folder stays.', body: '/scratch/x: A tab in another workspace uses it' }))
  })

  it('writes one folder without a number', async () => {
    automationRpc.getAutomation.mockResolvedValue({ scratchFolders: 1 })
    await open()
    expect(boxes()[0]).toHaveAccessibleName(/^Also delete the scratch folder of its runs/)
  })

  it('says that it looks for the folders, and that they stay when the machine cannot count them', async () => {
    const answer = deferred<never>()
    automationRpc.getAutomation.mockReturnValue(answer.promise)
    await open()
    expect(within(dialog()).getByRole('status')).toHaveTextContent('Looking for scratch folders…')
    answer.reject(new Error('x'))
    expect(await screen.findByText('LeapMux could not count the scratch folders of its runs. They stay on disk.')).toBeVisible()
    expect(boxes()).toEqual([])
  })

  it('moves the entries first, and keeps the Automation when that fails', async () => {
    const memory = { entries: () => 5, repositories: () => [{ key: 'r', name: 'acme/payments-api' }], move: vi.fn(async () => 'Somebody changed the memory.') }
    const { onClose } = await open({ memory })
    expect(screen.getByTestId('delete-workspace-memory')).toHaveTextContent('The memory of this workspace has 5 entries.')
    await confirm()
    expect(await screen.findByRole('alert')).toHaveTextContent('Somebody changed the memory. The Automation is still here.')
    expect(calls()).toEqual([])
    memory.move.mockResolvedValue(undefined as never)
    await confirm()
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(memory.move).toHaveBeenCalledTimes(2)
    expect(calls()).toHaveLength(1)
  })

  it('stays open with the reason of a step that failed, and a second click goes on', async () => {
    sendAutomations(known(), member('d', 'w-2'))
    automationRpc.changeAutomationState.mockRejectedValueOnce(refused('The disk is full.'))
    const { onAnswer, onClose } = await open()
    fireEvent.click(boxes()[0]!)
    await confirm()
    expect(await screen.findByRole('alert')).toHaveTextContent('The disk is full.')
    expect(calls()).toEqual([['w-2', DELETE, true, false]])
    expect(onAnswer).not.toHaveBeenCalled()
    await confirm()
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(calls().slice(1)).toEqual([['w-2', DELETE, true, false], ['w-1', DELETE, true, false]])
  })

  it('can be closed while the machine waits for the programs, and answers when the Automation is gone', async () => {
    const answer = deferred<object>()
    automationRpc.changeAutomationState.mockReturnValue(answer.promise)
    const { onAnswer, onClose } = await open()
    await confirm()
    expect(within(dialog()).getByRole('status')).toHaveTextContent('LeapMux waits for its programs. You can close this dialog.')
    expect(within(dialog()).getByRole('button', { name: 'Delete' })).toBeDisabled()
    fireEvent.click(within(dialog().querySelector('footer')!).getByRole('button', { name: 'Close' }))
    expect(onClose).toHaveBeenCalledOnce()
    expect(onAnswer).not.toHaveBeenCalled()
    answer.resolve({ keptFolders: [] })
    await vi.waitFor(() => expect(onAnswer).toHaveBeenCalledExactlyOnceWith('deleted'))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('reports a failure in a message when the dialog is closed already', async () => {
    const answer = deferred<object>()
    automationRpc.changeAutomationState.mockReturnValue(answer.promise)
    const { onAnswer } = await open()
    await confirm()
    fireEvent.click(within(dialog().querySelector('footer')!).getByRole('button', { name: 'Close' }))
    answer.reject(refused('The disk is full.'))
    await vi.waitFor(() => expect(onAnswer).toHaveBeenCalledExactlyOnceWith(undefined))
    expect(toast.showWarnToastWithLoggedCause).toHaveBeenCalledExactlyOnceWith('LeapMux could not delete “Weekly CI review”. The disk is full.', expect.anything())
  })

  it('leaves the workspace to the Hub while the machine is offline, and says what happens later', async () => {
    sendAutomations(known(), member('d', 'w-2'))
    const { onAnswer, onClose } = await open({ machines: { 'w-1': false, 'w-2': true } })
    expect(within(dialog()).getByRole('alert')).toHaveTextContent('mac-mini is offline. When it is back, the Automation pauses there, and Needs Attention asks you what to do.')
    expect(boxes()).toEqual([])
    expect(automationRpc.getAutomation).not.toHaveBeenCalled()
    await confirm()
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('offline')
    expect(onClose).toHaveBeenCalledOnce()
    expect(calls()).toEqual([])
  })

  it('counts the folders when the machine comes back', async () => {
    automationRpc.getAutomation.mockResolvedValue({ scratchFolders: 2 })
    const { setOnline } = await open({ machines: { 'w-1': false } })
    setOnline({ 'w-1': true })
    await vi.waitFor(() => expect(boxes()).toHaveLength(1))
  })

  it('answers nothing after a cancel', async () => {
    const { onAnswer, onClose } = await open()
    press('Cancel')
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(undefined)
    expect(onClose).toHaveBeenCalledOnce()
    expect(calls()).toEqual([])
  })
})
