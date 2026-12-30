import type { AutomationChangeKind as ChangeKind } from '~/generated/proto/leapmux/v1/automation_pb'
import type { KnownAutomation } from '~/stores/automations.store'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AutomationChangeKind, AutomationNews, AutomationRunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { ChannelError } from '~/lib/channelError'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred } from '~/test-support/async'
import { automationSpec } from '~/test-support/automationForm'
import { automation, forgetAutomations, known, sendAutomations, sendList } from '~/test-support/automations'

const rpc = vi.hoisted(() => ({
  changeAutomationState: vi.fn(),
  restoreAutomation: vi.fn(),
  getAutomation: vi.fn(),
  listAutomationRuns: vi.fn(),
  retryAutomationEvent: vi.fn(),
  runAutomation: vi.fn(),
  saveAutomation: vi.fn(),
  setAutomationNotice: vi.fn(),
  stopAutomationRun: vi.fn(),
}))
const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn(), showWarningNotificationToast: vi.fn() }))
const saveBytesFile = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', () => ({ workerAutomation: rpc }))
vi.mock('~/components/common/Toast', () => toast)
vi.mock('~/lib/fileDownload', () => ({ saveBytesFile }))
const actions = await import('./automationActions')
const { automationDialogTarget, closeAutomationDialog, provideAutomationShell, refOf } = await import('./automationShell')

const { PAUSE, RESUME, DELETE } = AutomationChangeKind
const refusal = (code: Code, message: string) => new ChannelError('rpc', message, { code })
const lost = () => new ChannelError('transport', 'channel disconnected')
const root = known()
const ref = refOf(root)
const member = (id: string, workerId = 'w-1') => known({ automationId: id, workspaceId: `ws-${id}`, name: id, ancestors: [{ automationId: 'a-1', name: 'Watch payments-api' }] }, workerId)
const workers = (online: Record<string, boolean>) => Object.entries(online).map(([id, isOnline]) => create(WorkerSchema, { id, online: isOnline }))
/** The calls that change a state, as `<machine> <kind>` with their options. */
const changes = () => rpc.changeAutomationState.mock.calls.map(([workerId, request]) => `${workerId} ${AutomationChangeKind[request.kind]}${request.family ? ' family' : ''}${request.deleteScratch ? ' scratch' : ''}`)
const warned = () => toast.showWarnToastWithLoggedCause.mock.calls.map(([message]) => message as string)

beforeEach(() => {
  for (const call of Object.values(rpc))
    call.mockResolvedValue({ keptFolders: [], runs: [] })
  for (const [id, name] of [['w-1', 'mac-mini'], ['w-2', 'build-server'], ['w-3', 'laptop']])
    workerInfoStore.applyIdentity(id!, { name: name! })
})
afterEach(() => {
  closeAutomationDialog()
  forgetAutomations()
  vi.clearAllMocks()
})

describe('failureText', () => {
  it('has the words of the machine, and own words for a connection that is gone', () => {
    expect(actions.failureText(refusal(Code.FailedPrecondition, 'A run that you started still works.'), 'w-1')).toBe('A run that you started still works.')
    expect(actions.failureText(lost(), 'w-1')).toBe('mac-mini did not answer. Try again.')
    expect(actions.failureText('?', 'w-1')).toBe('mac-mini did not answer. Try again.')
  })
})

describe('changeState', () => {
  it('asks only the machine of the Automation without a family', async () => {
    await actions.changeState(ref, PAUSE)
    expect(changes()).toEqual(['w-1 PAUSE'])
  })

  it('asks each machine with a member one time, and a deletion asks the own machine only after the others answered', async () => {
    const other = deferred<unknown>()
    rpc.changeAutomationState.mockImplementationOnce(() => other.promise)
    const done = actions.changeState(ref, DELETE, { members: [member('b', 'w-2'), member('c', 'w-2'), member('d')], deleteScratch: true })
    await Promise.resolve()
    expect(changes()).toEqual(['w-2 DELETE family'])
    other.resolve({ keptFolders: [] })
    await done
    // The other machine finds its members alone, and only the own one has the scratch folders.
    expect(changes()).toEqual(['w-2 DELETE family', 'w-1 DELETE family scratch'])
  })

  it('keeps the Automation when a member on another machine stays, because it still identifies the family', async () => {
    rpc.changeAutomationState.mockRejectedValueOnce(lost())
    await expect(actions.changeState(ref, DELETE, { members: [member('b', 'w-2')] })).rejects.toThrow('build-server did not answer. Try again.')
    expect(changes()).toEqual(['w-2 DELETE family'])
  })

  it.each([PAUSE, RESUME] as ChangeKind[])('goes on after a failure of one machine for a pause and a resume (%s), and reports it', async (kind) => {
    rpc.changeAutomationState.mockRejectedValueOnce(refusal(Code.Internal, 'The disk is full.'))
    await expect(actions.changeState(ref, kind as typeof PAUSE, { members: [member('b', 'w-2'), member('c', 'w-3')] })).rejects.toThrow('The disk is full.')
    expect(changes()).toHaveLength(3)
  })
})

describe('pauseAutomation and resumeAutomation', () => {
  it('change the Automation at once without a family', async () => {
    sendAutomations(root)
    expect(await actions.pauseAutomation(ref)).toBe(true)
    expect(await actions.resumeAutomation(ref)).toBe(true)
    expect(changes()).toEqual(['w-1 PAUSE', 'w-1 RESUME'])
    expect(automationDialogTarget()).toBeUndefined()
  })

  it('ask first with a family, also with one on another machine', async () => {
    sendAutomations(root, member('b', 'w-2'))
    expect(await actions.pauseAutomation(ref)).toBe(false)
    expect(automationDialogTarget()).toEqual({ kind: 'pause', automation: ref })
    expect(await actions.resumeAutomation(ref)).toBe(false)
    expect(automationDialogTarget()).toEqual({ kind: 'resume', automation: ref })
    expect(rpc.changeAutomationState).not.toHaveBeenCalled()
  })

  it('report a failure', async () => {
    rpc.changeAutomationState.mockRejectedValue(refusal(Code.Internal, 'The disk is full.'))
    expect(await actions.pauseAutomation(ref)).toBe(false)
    expect(warned()).toEqual(['The disk is full.'])
  })
})

describe('familyReach', () => {
  it('has the members of the online machines, and says what an offline one has', () => {
    sendAutomations(root, member('b'), member('c', 'w-2'), member('gone', 'w-3'))
    sendList('w-4', [])
    const reach = actions.familyReach('a-1', workers({ 'w-1': true, 'w-2': true, 'w-3': false, 'w-4': false, 'w-5': false }))
    expect(reach.members.map(each => each.automation.automationId)).toEqual(['b', 'c'])
    // The list of w-4 is known, and it has no member. Nobody knows the one of w-5, such as after a reload.
    expect(reach.offline).toEqual([{ workerId: 'w-3', hasMember: true }, { workerId: 'w-5', hasMember: undefined }])
    workerInfoStore.applyIdentity('w-5', { name: 'old-box' })
    expect(actions.offlineNotes(reach)).toEqual([
      'laptop is offline. Its Automations do not change.',
      'old-box is offline. LeapMux does not know whether it has Automations of this family.',
    ])
  })

  it('leaves out a member that an agent deleted', () => {
    const deleted: KnownAutomation = known({ automationId: 'b', news: AutomationNews.DELETED, ancestors: [{ automationId: 'a-1', name: 'x' }] })
    sendAutomations(root, deleted)
    expect(actions.familyReach('a-1', workers({ 'w-1': true })).members).toEqual([])
    expect(actions.hasFamily('a-1')).toBe(false)
  })
})

describe('deleteOnMachines', () => {
  it('says which Automations go while the machine waits for their programs', async () => {
    const answer = deferred<unknown>()
    rpc.changeAutomationState.mockReturnValue(answer.promise)
    const done = actions.deleteOnMachines(ref, { members: [member('b')] })
    expect(['a-1', 'b', 'c'].map(actions.isAutomationDeleting)).toEqual([true, true, false])
    await vi.waitFor(() => expect(rpc.changeAutomationState).toHaveBeenCalledWith('w-1', expect.anything(), { waitWhileConnected: true, retryUnavailable: false }))
    const kept = [{ path: '/scratch/x', reason: 'a tab uses it' }]
    answer.resolve({ keptFolders: kept })
    expect(await done).toEqual(kept)
    expect(['a-1', 'b'].map(actions.isAutomationDeleting)).toEqual([false, false])
  })

  it('ends this state after a failure also', async () => {
    rpc.changeAutomationState.mockRejectedValue(lost())
    await expect(actions.deleteOnMachines(ref)).rejects.toThrow('channel')
    expect(actions.isAutomationDeleting('a-1')).toBe(false)
  })

  it('counts an Automation that is gone already as deleted', async () => {
    rpc.changeAutomationState.mockRejectedValue(refusal(Code.NotFound, 'This Automation does not exist.'))
    expect(await actions.deleteOnMachines(ref)).toEqual([])
  })
})

describe('reportKeptFolders', () => {
  it('says nothing without a folder, and otherwise each path with its reason', () => {
    actions.reportKeptFolders([])
    expect(toast.showWarningNotificationToast).not.toHaveBeenCalled()
    actions.reportKeptFolders([{ path: '/s/1', reason: 'A tab uses it' }, { path: '/s/2', reason: 'It is pinned' }] as never)
    expect(toast.showWarningNotificationToast).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      title: '2 scratch folders stay.',
      body: '/s/1: A tab uses it\n/s/2: It is pinned',
      destination: expect.objectContaining({ label: 'Copy Paths' }),
    }))
  })
})

describe('deleteAutomation', () => {
  it('asks the shell, and deletes nothing without one', async () => {
    expect(await actions.deleteAutomation(ref)).toBe(false)
    const deleteAutomation = vi.fn(async () => true)
    const end = createRoot((dispose) => {
      provideAutomationShell({ deleteAutomation, openRun: () => {}, openWorkspace: () => {} })
      return dispose
    })
    expect(await actions.deleteAutomation(ref)).toBe(true)
    expect(deleteAutomation).toHaveBeenCalledExactlyOnceWith(ref)
    end()
    expect(await actions.deleteAutomation(ref)).toBe(false)
  })
})

describe('readRunsInTheWay', () => {
  const { STARTING, WORKING, FINISHED } = AutomationRunStatus
  const worktree = { gitSetup: { mode: { case: 'createWorktree' as const, value: { branch: 'automation/x' } } } }
  const read = (runs: { status: AutomationRunStatus, eventId: string }[], launch: object = {}) => {
    rpc.listAutomationRuns.mockResolvedValue({ runs })
    rpc.getAutomation.mockResolvedValue({ automation: automation(), spec: automationSpec({ launch: { workingDir: '/src/api', ...launch } }) })
    return actions.readRunsInTheWay(ref)
  }

  it('finds a run by hand that starts or works', async () => {
    expect(await read([{ status: STARTING, eventId: '' }])).toEqual({ byHand: true, inFolder: false })
    expect(await read([{ status: WORKING, eventId: '' }], worktree)).toEqual({ byHand: true, inFolder: false })
    expect(await read([{ status: FINISHED, eventId: '' }])).toEqual({ byHand: false, inFolder: false })
  })

  it('finds another run only in a folder that every run shares', async () => {
    const other = [{ status: WORKING, eventId: 'e-1' }]
    expect(await read(other)).toEqual({ byHand: false, inFolder: true })
    expect(await read(other, { gitSetup: { mode: { case: 'createBranch', value: { name: 'x' } } } })).toEqual({ byHand: false, inFolder: true })
    expect(await read(other, worktree)).toEqual({ byHand: false, inFolder: false })
    expect(await read(other, { scratch: true })).toEqual({ byHand: false, inFolder: false })
  })

  it('says why each command is off', () => {
    const refusals = (byHand: boolean, inFolder: boolean) => [actions.runNowRefusal({ byHand, inFolder }), actions.folderRefusal({ byHand, inFolder })]
    expect(refusals(false, false)).toEqual([undefined, undefined])
    expect(refusals(true, false)).toEqual(['A run that you started still works.', undefined])
    expect(refusals(false, true)).toEqual(['Another run works in this folder.', 'Another run works in this folder.'])
    // The agent of the run by hand gets the text as a message, so the folder does not matter.
    expect(refusals(true, true)).toEqual(['A run that you started still works.', undefined])
  })
})

describe('the runs', () => {
  it('start with a new request each time', async () => {
    expect(await actions.runNow(ref)).toBe(true)
    await actions.runNow(ref)
    const requests = rpc.runAutomation.mock.calls.map(([, request]) => request)
    expect(requests).toEqual([1, 2].map(() => ({ automationId: 'a-1', requestId: expect.stringMatching(/.+/), text: '' })))
    expect(requests[0].requestId).not.toBe(requests[1].requestId)
  })

  it('say why a run did not start or stop', async () => {
    rpc.runAutomation.mockRejectedValue(refusal(Code.FailedPrecondition, 'Another run works in this folder.'))
    rpc.stopAutomationRun.mockRejectedValue(lost())
    expect([await actions.runNow(ref), await actions.stopRun('w-1', 'run-1')]).toEqual([false, false])
    expect(warned()).toEqual(['Another run works in this folder.', 'mac-mini did not answer. Try again.'])
  })

  it('wait for the whole round of a retry', async () => {
    expect(await actions.retryEvent(ref, 'e-1')).toBe(true)
    expect(rpc.retryAutomationEvent).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', eventId: 'e-1' }, { waitWhileConnected: true, retryUnavailable: false })
  })
})

describe('the answers to an entry', () => {
  it('state the revision that the user saw', async () => {
    rpc.restoreAutomation.mockResolvedValue({ faults: [] })
    expect(await actions.restoreAutomation(root, 2)).toEqual({ kind: 'restored' })
    expect(rpc.restoreAutomation).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', version: 2, expectedRevision: 3n })
    expect(await actions.dismissEntry(root, 'news')).toBe(true)
    expect(rpc.setAutomationNotice).toHaveBeenLastCalledWith('w-1', { automationId: 'a-1', change: { case: 'dismiss', value: 'news' }, expectedRevision: 3n })
    const until = new Date('2026-12-24T10:00:00Z')
    await actions.snoozeEntry(root, 'check/e-1', until)
    expect(rpc.setAutomationNotice).toHaveBeenLastCalledWith('w-1', { automationId: 'a-1', change: { case: 'snooze', value: { entry: 'check/e-1', until: timestampFromDate(until) } }, expectedRevision: 3n })
  })

  it('show the reason of a refusal, and keep the entry', async () => {
    const text = 'This Automation changed after you looked at it, so nothing was saved. Look at it again.'
    rpc.restoreAutomation.mockRejectedValue(refusal(Code.Aborted, text))
    rpc.setAutomationNotice.mockRejectedValue(lost())
    expect(await actions.restoreAutomation(root, 1)).toEqual({ kind: 'failed' })
    expect(await actions.dismissEntry(root, 'news')).toBe(false)
    expect(warned()).toEqual([text, 'mac-mini did not answer. Try again.'])
    await expect(actions.snoozeEntry(root, 'news', new Date())).rejects.toThrow('mac-mini did not answer. Try again.')
  })
})

describe('renameAutomation', () => {
  const present = (name: string, revision: bigint, instruction = 'Fix it.') => ({ automation: { automationId: 'a-1', revision }, spec: automationSpec({ name, instruction }) })
  const saves = () => rpc.saveAutomation.mock.calls.map(([, request]) => [request.spec.name, request.spec.instruction, request.expectedRevision])

  beforeEach(() => {
    rpc.getAutomation.mockResolvedValue(present('Old', 4n))
    rpc.saveAutomation.mockResolvedValue({ faults: [] })
  })

  it('changes only the name of the present version', async () => {
    expect(await actions.renameAutomation(ref, 'New', 'Old')).toEqual({ kind: 'renamed' })
    expect(saves()).toEqual([['New', 'Fix it.', 4n]])
  })

  it('saves nothing over a name that somebody else gave', async () => {
    rpc.getAutomation.mockResolvedValue(present('Theirs', 5n))
    expect(await actions.renameAutomation(ref, 'New', 'Old')).toEqual({ kind: 'conflict', name: 'Theirs' })
    expect(saves()).toEqual([])
  })

  it('keeps a change that somebody else saves at the same moment', async () => {
    rpc.saveAutomation.mockRejectedValueOnce(refusal(Code.Aborted, 'It changed.'))
    rpc.getAutomation.mockResolvedValueOnce(present('Old', 4n)).mockResolvedValueOnce(present('Old', 5n, 'Fix it, and test it.'))
    expect(await actions.renameAutomation(ref, 'New', 'Old')).toEqual({ kind: 'renamed' })
    expect(saves()).toEqual([['New', 'Fix it.', 4n], ['New', 'Fix it, and test it.', 5n]])
  })

  it('gives up when the Automation changes at each try', async () => {
    rpc.saveAutomation.mockRejectedValue(refusal(Code.Aborted, 'It changed.'))
    await expect(actions.renameAutomation(ref, 'New', 'Old')).rejects.toThrow('This Automation changed at the same moment, so it has its old name. Try again.')
    expect(saves()).toHaveLength(3)
  })

  it('gives the fault of a wrong name', async () => {
    rpc.saveAutomation.mockResolvedValue({ faults: [{ field: 'name', text: 'The name has 129 bytes. Use at most 128.' }] })
    await expect(actions.renameAutomation(ref, 'New', 'Old')).rejects.toThrow('The name has 129 bytes. Use at most 128.')
  })
})

describe('exportAutomation', () => {
  const exported = () => saveBytesFile.mock.calls.map(([bytes, name]) => [new TextDecoder().decode(bytes as Uint8Array), name])

  it('saves the file of the machine with the name of the Automation', async () => {
    rpc.getAutomation.mockResolvedValue({ file: 'name: Watch\n' })
    saveBytesFile.mockResolvedValueOnce('/Users/kim/watch.yaml').mockResolvedValue(null)
    await actions.exportAutomation(ref)
    await actions.exportAutomation({ ...ref, name: ' 매일 점검! ' })
    await actions.exportAutomation({ ...ref, name: '???' })
    expect(exported()).toEqual([['name: Watch\n', 'watch-payments-api.yaml'], ['name: Watch\n', '매일-점검.yaml'], ['name: Watch\n', 'automation.yaml']])
    // The browser shows its own download, and only the desktop app gives a path.
    expect(toast.showInfoToast.mock.calls).toEqual([['Saved to /Users/kim/watch.yaml.']])
  })

  it('says whether the machine or the disk is the problem', async () => {
    rpc.getAutomation.mockRejectedValueOnce(lost())
    await actions.exportAutomation(ref)
    expect(saveBytesFile).not.toHaveBeenCalled()
    expect(warned()).toEqual(['mac-mini did not answer. Try again.'])
    rpc.getAutomation.mockResolvedValue({ file: 'x' })
    const error = new Error('No space left')
    saveBytesFile.mockRejectedValue(error)
    await actions.exportAutomation(ref)
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('LeapMux could not save the file.', error)
  })
})
