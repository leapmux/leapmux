import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { MemoryRequestState } from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'
import { idle } from '~/test-support/memoryView'
import { provideMemoryShell } from './memoryShell'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn(), showWarningNotificationToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore } = await import('~/stores/memory.store')
const { workerInfoStore } = await import('~/stores/workerInfo.store')
const { createMemoryNames } = await import('./memoryNames')
const { answerQuestion, createMemoryQuestions } = await import('./memoryQuestions')

const APP = levels.repository('github.com/acme/payments-api')
let machine: FakeMemoryWorker
let dispose: () => void

async function harness(active = ['w1']) {
  const parts = createRoot((end) => {
    dispose = end
    const accounts = createAccountStoreStore()
    const [workers, setWorkers] = createSignal([create(WorkerSchema, { id: 'a', online: true })])
    const store = createMemoryStore({ workers, workersLoaded: () => true, accounts })
    provideMemoryShell({
      activeWorkspaces: () => active.map(id => ({ id, title: 'Token store' })),
      workspaceTitle: id => id === 'w1' ? 'Token store' : undefined,
      workspacesLoaded: () => true,
      repositories: () => [],
      incorporate: () => {},
    })
    return { store, accounts, setWorkers, questions: createMemoryQuestions(store, createMemoryNames(store)) }
  })
  const push = async () => {
    parts.accounts.applyLevel('a', machine.level())
    await idle()
  }
  await push()
  return { ...parts, push, only: () => parts.questions()[0]! }
}

beforeEach(() => {
  setStorageAccountForTests('user-1')
  machine = memoryMachine('a')
  machine.give('e1', { title: 'Tests', text: 'Run task test before each push.', level: APP })
  vi.spyOn(workerInfoStore, 'getName').mockReturnValue('mac-mini')
  vi.clearAllMocks()
})
afterEach(() => {
  dispose()
  memoryMachines.clear()
})

const texts = (pieces: readonly { kind: string, text: string }[]) => pieces.map(({ kind, text }) => `${kind}: ${text.trim()}`)

describe('the words of a question', () => {
  it('say what an agent wants to do with an entry', async () => {
    machine.askChange('q1', 'e1', { text: 'Run task test-backend before each push.' })
    const { only } = await harness()
    expect(only()).toMatchObject({ change: 'edit', title: 'Change an entry', reason: 'Codex asks', place: 'acme/payments-api', refusal: undefined, canEdit: true, askedAt: Date.UTC(2026, 11, 26, 11) })
    expect(texts(only().pieces)).toEqual(['same: Run task', 'old: test', 'new: test-backend', 'same: before each push.'])
    expect(only().workspaceOnly).toEqual({ level: levels.workspace('w1'), name: 'Token store', stays: 'The entry in acme/payments-api stays as it is.' })
  })

  it.each<[string, () => void, object, string[]]>([
    ['a new entry', () => machine.askChange('q1', 'e2', { text: 'Answer in English.' }), { change: 'add', title: 'Add an entry', place: 'You', workspaceOnly: { level: levels.workspace('w1'), name: 'Token store', stays: undefined } }, ['same: Answer in English.']],
    ['a move', () => machine.askChange('q1', 'e1', { level: levels.user() }), { change: 'move', title: 'Move an entry', place: 'acme/payments-api → You', canEdit: true }, ['same: Run task test before each push.']],
    ['a deletion', () => machine.askChange('q1', 'e1', undefined), { change: 'delete', title: 'Delete an entry', place: 'acme/payments-api', canEdit: false }, ['same: Run task test before each push.']],
    ['a new title', () => machine.askChange('q1', 'e1', { title: 'Checks' }), { change: 'edit' }, ['old: Tests', 'new: Checks']],
    ['a new title with a new text', () => machine.askChange('q1', 'e1', { title: 'Checks', text: 'Run them.' }), { change: 'edit' }, ['old: Tests', 'new: Checks', 'same: ', 'same: Run', 'old: task test before each push.', 'new: them.']],
    ['the return of a deleted entry', () => machine.askChange('q1', 'e1', {}), { change: 'restore', title: 'Restore an entry' }, ['same: Run task test before each push.']],
  ])('say it for %s', async (_, ask, words, pieces) => {
    ask()
    const { only } = await harness()
    expect(only()).toMatchObject(words)
    expect(texts(only().pieces)).toEqual(pieces)
  })

  it('compare an outdated question with the text that the agent saw', async () => {
    machine.askChange('q1', 'e1', { text: 'Run A.' }, { seen: { title: 'Tests', text: 'Run B.', level: APP }, outdated: true })
    machine.askChange('q2', 'e1', undefined, { outdated: true })
    const { questions } = await harness()
    const [edit, deletion] = questions()
    expect(texts(edit!.pieces)).toEqual(['same: Run', 'old: B.', 'new: A.'])
    expect(edit).toMatchObject({ refusal: 'The entry changed since the agent asked. Edit the text, or deny.', workspaceOnly: undefined, canEdit: true })
    expect(deletion).toMatchObject({ refusal: 'The entry changed since the agent asked, so you can only deny.', canEdit: false })
  })

  it.each<[string, () => void, string[]?]>([
    ['the level of the workspace', () => machine.askChange('q1', 'e2', { level: levels.workspace('w2') })],
    ['a move', () => machine.askChange('q1', 'e1', { level: levels.user() })],
    ['a deletion', () => machine.askChange('q1', 'e1', undefined)],
    ['an agent of an archived workspace', () => machine.askChange('q1', 'e2', { text: 'x' }), []],
  ])('offer no level of the workspace for %s', async (_, ask, active) => {
    ask()
    const { only } = await harness(active)
    expect(only().workspaceOnly).toBeUndefined()
  })

  it('promise nothing about an entry of this workspace, which the change itself changes', async () => {
    machine.give('e2', { title: 'Port', text: 'It is 4327.', level: levels.workspace('w1') })
    machine.askChange('q1', 'e2', { text: 'It is 4328.', level: APP })
    const { only } = await harness()
    expect(only()).toMatchObject({ change: 'edit', workspaceOnly: { name: 'Token store', stays: undefined } })
  })

  it('ask about a file that holds a confirmed entry now', async () => {
    const passage = { repositoryKey: 'github.com/acme/payments-api', path: 'AGENTS.md', passage: '- Run task test.', branch: 'main', defaultBranch: 'main' }
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1', passage } } }, { present: machine.present('e1')! })
    machine.ask('q2', { question: { case: 'fileMatch', value: { entryId: 'gone', passage: { ...passage, defaultBranch: '' } } } }, { outdated: true })
    const { questions } = await harness()
    expect(questions()[0]).toMatchObject({ change: undefined, title: 'Delete an entry', reason: 'In AGENTS.md on main', place: 'acme/payments-api', canEdit: false, words: { deny: 'Keep', allow: 'Delete' }, refusal: undefined })
    expect(texts(questions()[0]!.pieces)).toEqual(['same: Run task test before each push.'])
    expect(questions()[1]).toMatchObject({ reason: 'In AGENTS.md', place: 'acme/payments-api', pieces: [], refusal: expect.stringContaining('only keep it') })
  })

  it.each([
    ['/home/me/src/payments-api', 'payments-api'],
    ['C:\\src\\payments-api', 'payments-api'],
    ['/', '/'],
  ])('ask about a changed remote of %s', async (folder, title) => {
    machine.ask('q1', { question: { case: 'remoteChange', value: { workerId: 'a', folder, previousKey: 'github.com/acme/old', presentKey: 'github.com/acme/new' } } })
    const { only } = await harness()
    expect(only()).toMatchObject({ change: undefined, title, reason: 'The remote changed', place: 'Keep its memory?', pieces: [], words: { deny: 'Start Empty', allow: 'Keep' } })
  })

  it('leave out a question that this version does not know', async () => {
    machine.ask('q1', {})
    const { questions, store } = await harness()
    expect(store.requests()).toHaveLength(1)
    expect(questions()).toEqual([])
  })
})

describe('the questions', () => {
  it('are there while the memory is on and a machine can save an answer', async () => {
    machine.askChange('q1', 'e1', { text: 'x' }, { snoozedUntil: timestampFromDate(new Date(9e12)) })
    const { questions, push, setWorkers, accounts } = await harness()
    expect(questions(), 'the queue hides a snoozed one').toHaveLength(1)
    machine.enabled = false
    machine.position++
    await push()
    expect(questions()).toEqual([])
    machine.enabled = true
    machine.position++
    await push()
    expect(questions()).toHaveLength(1)
    machine.status = AccountStoreStatus.WAITS_FOR_COPY
    await push()
    expect(questions()).toEqual([])
    machine.status = AccountStoreStatus.READY
    await push()
    expect(questions()).toHaveLength(1)
    setWorkers([])
    accounts.forgetWorker('a')
    await idle()
    expect(questions()).toEqual([])
  })
})

describe('answerQuestion for this workspace only', () => {
  const allowHere = async (from = APP) => {
    machine.give('e1', { title: 'Tests', text: 'Run task test before each push.', level: from })
    machine.askChange('q1', 'e1', { text: 'Run task test-backend before each push.' })
    const parts = await harness()
    const question = parts.only()
    const before = machine.versions.get('e1')!.length
    await expect(answerQuestion(parts.store, question, { allow: true, level: question.workspaceOnly!.level })).resolves.toBe(true)
    expect(machine.versions.get('e1'), 'the entry stays as it is').toHaveLength(before)
    return parts
  }

  it.each<[string, typeof APP, string]>([
    ['a repository', APP, 'acme/payments-api'],
    ['the user', levels.user(), 'You'],
    ['a role', levels.role('r1'), 'On call'],
  ])('says that the entry of %s stays, and takes the new one back', async (_, from, name) => {
    machine.giveRole('r1', { name: 'On call' })
    await allowHere(from)
    const [text, action] = toast.showInfoToast.mock.calls[0]!
    expect(text).toBe(`Saved for Token store only. The entry in ${name} stays as it is.`)
    expect(action.label).toBe('Undo')
    const saved = machine.versions.get('new-q1')!.at(0)!.changeId
    action.run()
    await idle()
    expect(machine.requestsOf('changeMemoryEntries')).toMatchObject([{ changes: [{ entryId: 'new-q1', expectedChangeId: saved, change: { case: 'undo' } }] }])
    expect(machine.versions.get('new-q1')!.at(0)!.deleted).toBe(true)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it('says so when the undo does not arrive', async () => {
    await allowHere()
    machine.before = (method) => {
      if (method === 'changeMemoryEntries')
        throw new ChannelError('transport', 'The machine did not answer within 10 seconds.')
    }
    toast.showInfoToast.mock.calls[0]![1].run()
    await idle()
    expect(toast.showWarningNotificationToast.mock.calls).toMatchObject([[{ title: 'mac-mini did not answer, so LeapMux does not know whether the change is saved.', destination: { label: 'Retry' } }, expect.anything()]])
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it('says nothing for a new entry, which nobody loses', async () => {
    machine.askChange('q1', 'e2', { text: 'Answer in English.' })
    const { store, only } = await harness()
    await answerQuestion(store, only(), { allow: true, level: only().workspaceOnly!.level })
    expect(toast.showInfoToast).not.toHaveBeenCalled()
  })
})

describe('answerQuestion', () => {
  it('sends the version that the user saw', async () => {
    machine.askChange('q1', 'e1', { text: 'x' })
    const { store, only } = await harness()
    await expect(answerQuestion(store, only(), { allow: true, text: 'Mine.' })).resolves.toBe(true)
    expect(machine.requestsOf('decideMemoryRequest')).toEqual([expect.objectContaining({ requestId: 'q1', expectedChangeId: 'q1-1', allow: true, text: 'Mine.' })])
    expect(toast.showInfoToast).not.toHaveBeenCalled()
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it.each<[string, () => void, MemoryRequestState, string]>([
    ['a change', () => machine.askChange('q1', 'e1', { text: 'x' }), MemoryRequestState.ALLOWED, 'The entry was allowed.'],
    ['a change', () => machine.askChange('q1', 'e1', { text: 'x' }), MemoryRequestState.DENIED, 'The entry was denied.'],
    ['a change for one workspace', () => machine.askChange('q1', 'e1', { text: 'x' }), MemoryRequestState.ALLOWED, 'The change was saved as a new entry.'],
    ['a file', () => machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } }), MemoryRequestState.ALLOWED, 'The entry was deleted.'],
    ['a file', () => machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } }), MemoryRequestState.DENIED, 'The entry was kept.'],
    ['a remote', () => machine.ask('q1', { question: { case: 'remoteChange', value: { folder: '/x' } } }), MemoryRequestState.ALLOWED, 'The memory was kept.'],
    ['a remote', () => machine.ask('q1', { question: { case: 'remoteChange', value: { folder: '/x' } } }), MemoryRequestState.DENIED, 'The memory of the new remote starts empty.'],
  ])('says what another device decided about %s', async (_, ask, state, text) => {
    ask()
    const { store, only, questions } = await harness()
    const question = only()
    machine.requests.get('q1')!.request!.state = state
    if (text.includes('new entry'))
      machine.requests.get('q1')!.request!.savedEntryId = 'new-q1'
    await expect(answerQuestion(store, question, { allow: true })).resolves.toBe(true)
    expect(toast.showInfoToast).toHaveBeenCalledExactlyOnceWith(`Someone already answered this. ${text}`)
    expect(questions()).toEqual([])
  })

  it('says that nobody knows whether an answer is saved, or why a machine refused it', async () => {
    machine.askChange('q1', 'e1', { text: 'x' })
    const { store, only } = await harness()
    const lost = new ChannelError('transport', 'The machine did not answer within 10 seconds.')
    machine.before = method => method === 'decideMemoryRequest'
      ? Promise.reject(lost)
      : undefined
    await expect(answerQuestion(store, only(), { allow: true })).resolves.toBe(false)
    // `showWarnToast` would show the message of the error in the place of this text.
    expect(toast.showWarnToastWithLoggedCause).toHaveBeenCalledExactlyOnceWith('mac-mini did not answer, so LeapMux does not know whether your answer is saved. Try again.', expect.objectContaining({ workerId: 'a', cause: lost }))
    expect(toast.showWarnToast).not.toHaveBeenCalled()
    machine.before = method => method === 'decideMemoryRequest'
      ? Promise.reject(refused(Code.InvalidArgument, 'The text holds a secret.'))
      : undefined
    await expect(answerQuestion(store, only(), { allow: true })).resolves.toBe(false)
    expect(toast.showWarnToast.mock.lastCall?.[0]).toContain('The text holds a secret.')
  })
})
