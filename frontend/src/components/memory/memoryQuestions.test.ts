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
const GONE_ENTRY = 'This question does not wait any more. The entry was deleted.'
let machine: FakeMemoryWorker
let dispose: () => void

async function harness() {
  const parts = createRoot((end) => {
    dispose = end
    const accounts = createAccountStoreStore()
    const [workers, setWorkers] = createSignal([create(WorkerSchema, { id: 'a', online: true })])
    const store = createMemoryStore({ workers, workersLoaded: () => true, accounts })
    provideMemoryShell({
      activeWorkspaces: () => [{ id: 'w1', title: 'Token store' }],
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

describe('the words of a question', () => {
  it('describe a file match question', async () => {
    const present = machine.present('e1')!
    machine.ask('q1', {
      question: {
        case: 'fileMatch',
        value: {
          entryId: 'e1',
          passage: { repositoryKey: 'github.com/acme/payments-api', path: 'AGENTS.md', passage: '- Run task test.', defaultBranch: 'main' },
        },
      },
      askedAt: timestampFromDate(new Date(Date.UTC(2026, 11, 26, 11))),
    }, { present })
    const { only } = await harness()
    expect(only()).toMatchObject({
      subject: { kind: 'fileMatch' },
      title: 'Delete an entry',
      reason: 'In AGENTS.md on main',
      place: 'acme/payments-api',
      words: { deny: 'Keep', allow: 'Delete' },
      refusal: undefined,
      reviewReason: undefined,
      askedAt: Date.UTC(2026, 11, 26, 11),
    })
    expect(only().entryTitle).toBe('Tests')
    expect(only().entryText).toBe('Run task test before each push.')
  })

  it('describe a remote change question and require Review…', async () => {
    machine.ask('q1', {
      question: {
        case: 'remoteChange',
        value: {
          workerId: 'a',
          folder: '/work/payments-api',
          previousKey: 'github.com/acme/old',
          presentKey: 'github.com/acme/new',
        },
      },
    })
    const { only } = await harness()
    expect(only()).toMatchObject({
      subject: { kind: 'remoteChange' },
      title: 'payments-api',
      reason: 'The remote changed',
      place: 'Keep its memory?',
      reviewReason: 'Review both repositories before keeping their shared memory.',
      words: { deny: 'Start Empty', allow: 'Keep' },
      entryTitle: '',
      entryText: '',
    })
  })

  it('hides questions while Shared Memory is Off or the store is blocked', async () => {
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } })
    machine.enabled = false
    const { questions, push } = await harness()
    expect(questions()).toEqual([])
    machine.enabled = true
    machine.position++
    await push()
    expect(questions()).toHaveLength(1)
    machine.status = AccountStoreStatus.WAITS_FOR_FIRST_COPY
    await push()
    expect(questions()).toEqual([])
  })
})

describe('answering a question', () => {
  it('sends requestId, expectedChangeId, and allow without removed proposal fields', async () => {
    const present = machine.present('e1')!
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } }, { present })
    machine.ask('q2', { question: { case: 'fileMatch', value: { entryId: 'e1' } } }, { present })
    const { store, questions } = await harness()
    const [q1, q2] = questions()
    await expect(answerQuestion(store, q1!, { allow: true })).resolves.toBe('answered')
    await expect(answerQuestion(store, q2!, { allow: false })).resolves.toBe('answered')
    const [allowReq, denyReq] = machine.requestsOf('decideMemoryRequest')
    expect(allowReq).toMatchObject({ requestId: 'q1', expectedChangeId: q1!.view.changeId, allow: true })
    expect(allowReq.seenTargetChangeId).toBeUndefined()
    expect(denyReq).toMatchObject({ requestId: 'q2', expectedChangeId: q2!.view.changeId, allow: false })
    expect(denyReq.seenTargetChangeId).toBeUndefined()
  })

  it('reports when another device already answered or when the question was withdrawn', async () => {
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } })
    machine.ask('q2', { question: { case: 'fileMatch', value: { entryId: 'e1' } } })
    const { store, questions } = await harness()
    const [q1, q2] = questions()
    machine.requests.get('q1')!.request!.state = MemoryRequestState.DENIED
    await expect(answerQuestion(store, q1!, { allow: true })).resolves.toBe('ended')
    expect(toast.showInfoToast).toHaveBeenCalledWith('Someone already answered this. The entry was kept.')
    machine.endQuestion('q2', 'The entry was deleted.')
    await expect(answerQuestion(store, q2!, { allow: true })).resolves.toBe('ended')
    expect(toast.showInfoToast).toHaveBeenCalledWith(GONE_ENTRY)
  })

  it('reports transport errors and refusals in warning toasts', async () => {
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } })
    const { store, only } = await harness()
    const transportErr = new ChannelError('transport', 'The machine did not answer within 10 seconds.')
    machine.before = () => Promise.reject(transportErr)
    await expect(answerQuestion(store, only(), { allow: true })).resolves.toBe('failed')
    expect(toast.showWarnToastWithLoggedCause).toHaveBeenCalledOnce()

    machine.before = () => Promise.reject(refused(Code.Aborted, 'The entry changed after you looked at it.'))
    await expect(answerQuestion(store, only(), { allow: true })).resolves.toBe('failed')
    expect(toast.showWarnToast).toHaveBeenCalledWith('The entry changed after you looked at it.', expect.anything())
  })
})
