import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { MemoryChangeOutcome, MemoryMode, MemoryRequestState } from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createAccountStoreStore, NoAccountStoreError } from '~/stores/accountStore.store'
import { ACCOUNT_STORE_WAIT_MS } from '~/stores/accountStoreWait'
import { deferred, settle } from '~/test-support/async'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'

vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore, isUnconfirmed, memory, provideMemory } = await import('./memory.store')

const { WAITS_FOR_COPY, WAITS_FOR_FIRST_COPY, CONNECTING } = AccountStoreStatus
const NO_ANSWER = new ChannelError('transport', 'The machine did not answer within 10 seconds.')
const disposers: (() => void)[] = []

async function idle(): Promise<void> {
  if (vi.isFakeTimers())
    await vi.advanceTimersByTimeAsync(0)
  else
    await settle()
}

function harness({ workersLoaded = true, online }: { workersLoaded?: boolean, online?: string[] } = {}) {
  return createRoot((dispose) => {
    disposers.push(dispose)
    const accounts = createAccountStoreStore()
    const worker = (id: string) => create(WorkerSchema, { id, online: true })
    const [workers, setWorkers] = createSignal<Worker[]>((online ?? [...memoryMachines.keys()]).map(worker))
    const [loaded, setLoaded] = createSignal(workersLoaded)
    const store = createMemoryStore({ workers, workersLoaded: loaded, accounts })
    return {
      store,
      accounts,
      dispose,
      setLoaded,
      titles: () => store.entries().map(view => view.entry?.title),
      /** The machines push their levels, and every answer that is ready arrives. */
      async push(...from: string[]) {
        for (const id of from.length > 0
          ? from
          : memoryMachines.keys())
          accounts.applyLevel(id, memoryMachines.get(id)!.level())
        await idle()
      },
      async offline(...ids: string[]) {
        setWorkers(prev => prev.filter(({ id }) => !ids.includes(id)))
        for (const id of ids)
          accounts.forgetWorker(id)
        await idle()
      },
    }
  })
}

beforeEach(() => {
  setStorageAccountForTests('user-1')
})
afterEach(() => {
  for (const dispose of disposers.splice(0))
    dispose()
  memoryMachines.clear()
  vi.useRealTimers()
})

describe('what the store reads', () => {
  it('has everything of the source', async () => {
    const machine = memoryMachine('a')
    machine.give('e1', { title: 'Docker', level: levels.repository('github.com/acme/app') })
    machine.give('gone', { title: 'Gone' }, { deleted: true })
    machine.giveRole('r1', { name: 'Reviewer' })
    machine.giveInstructions(levels.user(), 'Answer in English.')
    machine.ask('q1', { question: { case: 'change', value: { entryId: 'e1' } } })
    machine.repositoryGroups = [['a.example/x', 'b.example/x']]
    machine.machines = [{ workerId: 'a', hasCopy: true }]
    machine.seenUntil = new Date(1000)
    const { store, push, titles } = harness()
    expect(store.status()).toEqual({ kind: 'loading' })
    await push()
    expect(store.status()).toEqual({ kind: 'loaded' })
    expect(titles()).toEqual(['Docker'])
    expect(store.deleted().map(view => view.entryId)).toEqual(['gone'])
    expect(store.roles()[0]?.role?.name).toBe('Reviewer')
    expect(store.instructions()[0]?.instructions?.text).toBe('Answer in English.')
    expect(store.requests().map(view => view.requestId)).toEqual(['q1'])
    expect(store.repositoryGroups()[0]?.repositoryKeys).toEqual(['a.example/x', 'b.example/x'])
    expect(store.machines()[0]?.workerId).toBe('a')
    expect(store.seenUntil()).toEqual(new Date(1000))
    expect(store.settings()).toMatchObject({ enabled: true, mode: MemoryMode.SMART })
  })

  it('believes an online machine about its own copy, because the source heard of it earlier', async () => {
    const [source, laptop] = [memoryMachine('a'), memoryMachine('laptop')]
    source.position = laptop.position = 5n
    source.machines = [
      { workerId: 'a', hasCopy: true, upToDate: true },
      { workerId: 'laptop' },
      { workerId: 'offline', hasCopy: true },
      { workerId: 'laptop', keyChanged: true },
    ]
    const { store, push } = harness()
    await push()
    const states = () => store.machines().map(({ hasCopy, upToDate }) => [hasCopy, upToDate])
    expect(states()).toEqual([[true, true], [true, true], [true, false], [false, false]])
    laptop.position = 4n
    await push()
    expect(states()[1]).toEqual([true, false])
    laptop.status = AccountStoreStatus.WAITS_FOR_COPY
    await push()
    expect(states()[1], 'an old copy is not the whole memory').toEqual([false, false])
  })

  it('reads again only when the memory of the source changed', async () => {
    const machine = memoryMachine('a')
    machine.give('e1', {})
    const { push, titles, store } = harness()
    await push()
    const [first] = store.entries()
    await push()
    expect(machine.requestsOf('listMemory')).toHaveLength(1)
    machine.give('e2', {})
    await push()
    expect(titles()).toEqual(['e2', 'e1'])
    expect(store.entries()[1]).toBe(first)
  })

  it('takes the memory of the next source, also an older one', async () => {
    memoryMachine('a').give('e1', { title: 'New' })
    memoryMachines.get('a')!.position = 9n
    memoryMachine('b').give('e1', { title: 'Old' })
    const { push, titles, offline, store } = harness()
    await push()
    expect(titles()).toEqual(['New'])
    await offline('a')
    expect(titles()).toEqual(['Old'])
    expect(store.status()).toEqual({ kind: 'loaded' })
  })

  it('ignores the answer of a machine that is not the source any more', async () => {
    const [a, b] = [memoryMachine('a'), memoryMachine('b')]
    a.give('e1', { title: 'From a' })
    a.position = 9n
    b.give('e1', { title: 'From b' })
    const held = deferred<void>()
    a.before = () => held.promise
    const { push, titles, offline } = harness()
    await push()
    await offline('a')
    held.resolve()
    await idle()
    expect(titles()).toEqual(['From b'])
  })

  it('tells why it has nothing, and reads again by itself', async () => {
    vi.useFakeTimers()
    const machine = memoryMachine('a')
    machine.give('e1', {})
    machine.before = () => {
      throw NO_ANSWER
    }
    const { push, store, titles } = harness()
    await push()
    expect(store.status()).toEqual({ kind: 'failed', workerId: 'a', reason: 'The machine did not answer within 10 seconds.' })
    machine.before = undefined
    await vi.advanceTimersByTimeAsync(2000)
    expect(store.status()).toEqual({ kind: 'loaded' })
    expect(titles()).toEqual(['e1'])

    // The known entries stay while a later read fails, and Retry does not wait.
    machine.give('e2', {})
    machine.before = () => {
      throw NO_ANSWER
    }
    await push()
    expect(store.status()).toMatchObject({ kind: 'failed' })
    expect(titles()).toEqual(['e1'])
    machine.before = undefined
    store.retry()
    await idle()
    expect(titles()).toEqual(['e2', 'e1'])
  })
})

describe('who can answer', () => {
  it('waits for the first machine, and then says that none is online', async () => {
    vi.useFakeTimers()
    const { store, setLoaded } = harness({ workersLoaded: false, online: [] })
    expect(store.status()).toEqual({ kind: 'loading' })
    setLoaded(true)
    expect(store.status()).toEqual({ kind: 'offline', since: undefined })
  })

  it('gives up on a machine that never answers', async () => {
    vi.useFakeTimers()
    memoryMachine('a').status = CONNECTING
    const { store, push } = harness()
    await push()
    await vi.advanceTimersByTimeAsync(ACCOUNT_STORE_WAIT_MS - 1)
    expect(store.status()).toEqual({ kind: 'loading' })
    await vi.advanceTimersByTimeAsync(1)
    expect(store.status()).toEqual({ kind: 'offline', since: undefined })
  })

  it('keeps what it has when the last machine goes away', async () => {
    vi.useFakeTimers({ now: new Date('2026-12-26T14:02:00Z') })
    const machine = memoryMachine('a')
    machine.give('e1', {})
    const { store, push, offline, titles } = harness()
    await push()
    await offline('a')
    expect(store.status()).toEqual({ kind: 'offline', since: new Date('2026-12-26T14:02:00Z') })
    expect(titles()).toEqual(['e1'])
    expect(store.settings()).toMatchObject({ enabled: true })
    await expect(store.changeEntries([{ entryId: 'e1', change: { case: 'delete', value: {} } }])).rejects.toThrow(NoAccountStoreError)
    await push()
    expect(store.status()).toEqual({ kind: 'loaded' })
  })

  it.each([
    [WAITS_FOR_FIRST_COPY, true],
    [WAITS_FOR_COPY, false],
  ])('says that the only machine waits for a copy: %s', async (status, first) => {
    const machine = memoryMachine('a')
    machine.status = status
    machine.give('old', {})
    const { store, push, titles } = harness()
    await push()
    expect(store.status()).toEqual({ kind: 'waiting', workerId: 'a', first })
    expect(store.settings() === undefined).toBe(first)
    await store.changeEntries([{ entryId: 'e1', change: { case: 'add', value: { title: 'Port', text: '4327', level: levels.user() } } }])
    expect(titles()).toContain('Port')
    expect(store.entries().find(view => view.entryId === 'e1')?.waiting).toBe(true)
  })
})

describe('a change', () => {
  it('shows the answer at once, and an undo brings the entry back', async () => {
    const machine = memoryMachine('a')
    machine.give('e1', { title: 'Docker', text: 'Tests need Docker.' })
    const { store, push, titles } = harness()
    await push()
    const [result] = await store.changeEntries([{ entryId: 'e1', expectedChangeId: 'e1-1', change: { case: 'delete', value: {} } }])
    expect(result?.outcome).toBe(MemoryChangeOutcome.SAVED)
    expect(titles()).toEqual([])
    expect(store.deleted().map(view => view.entryId)).toEqual(['e1'])
    await store.changeEntries([{ entryId: 'e1', expectedChangeId: result!.entry!.changeId, change: { case: 'undo', value: {} } }])
    expect(titles()).toEqual(['Docker'])
    expect(store.deleted()).toEqual([])
  })

  it('shows the present entry after a conflict, and loses no text of the caller', async () => {
    const machine = memoryMachine('a')
    machine.give('e1', { text: 'One' })
    const { store, push } = harness()
    await push()
    machine.give('e1', { text: 'Two' })
    const [result] = await store.changeEntries([{ entryId: 'e1', expectedChangeId: 'e1-1', change: { case: 'edit', value: { text: { case: 'fullText', value: 'Mine' } } } }])
    expect(result?.outcome).toBe(MemoryChangeOutcome.CONFLICT)
    expect(store.entries()[0]?.entry?.text).toBe('Two')
  })

  it('is not overwritten by a read that started before it', async () => {
    const machine = memoryMachine('a')
    machine.give('e1', { title: 'One' })
    const { store, push, titles } = harness()
    await push()
    const held = deferred<void>()
    machine.give('e2', { title: 'Two' })
    machine.after = method => method === 'listMemory'
      ? held.promise
      : undefined
    await push()
    machine.after = undefined
    await store.changeEntries([{ entryId: 'e1', change: { case: 'edit', value: { title: 'Changed' } } }])
    expect(titles()).toContain('Changed')
    held.resolve()
    await idle()
    expect(titles().toSorted()).toEqual(['Changed', 'Two'])
  })

  it('sends more than 100 changes in batches, and a second try changes nothing twice', async () => {
    const machine = memoryMachine('a')
    for (let i = 0; i < 150; i++)
      machine.give(`e${i}`, {})
    const { store, push } = harness()
    await push()
    const changes = store.entries().map(({ entryId }) => ({ entryId, change: { case: 'delete' as const, value: {} } }))
    let answers = 0
    machine.after = (method) => {
      if (method === 'changeMemoryEntries' && ++answers === 2)
        throw NO_ANSWER
    }
    const changeId = 'c'.repeat(48)
    const failed = await store.changeEntries(changes, changeId).catch((err: unknown) => err)
    expect(isUnconfirmed(failed)).toBe(true)
    const results = await store.changeEntries(changes, changeId)
    expect(results).toHaveLength(150)
    expect(store.entries()).toEqual([])
    const ids = machine.requestsOf('changeMemoryEntries').map(request => request.changeId as string)
    expect(ids).toEqual([ids[0], ids[1], ids[0], ids[1]])
    expect(new Set(ids).size).toBe(2)
    for (const id of ids)
      expect(id).toMatch(/^[A-Z0-9-]{1,48}$/i)
    expect(machine.versions.get('e0')).toHaveLength(2)
  })

  it('tells a refusal from an unknown result', () => {
    expect(isUnconfirmed(NO_ANSWER)).toBe(true)
    expect(isUnconfirmed(refused(Code.InvalidArgument, 'This text contains a GitHub token.'))).toBe(false)
    expect(isUnconfirmed(new NoAccountStoreError())).toBe(false)
  })

  it('covers the settings, the roles, the links, and the instructions', async () => {
    const machine = memoryMachine('a')
    const { store, push } = harness()
    await push()
    await store.setSettings({ enabled: false })
    expect(store.settings()).toMatchObject({ enabled: false, mode: MemoryMode.SMART })
    await store.saveRole('r1', { name: 'Reviewer' }, '')
    expect(store.roles()[0]?.role?.name).toBe('Reviewer')
    await expect(store.saveRole('r1', { name: 'Other' }, 'an old change')).rejects.toThrow('Somebody changed this meanwhile')
    await store.deleteRole('r1', store.roles()[0]!.changeId)
    expect(store.roles()).toEqual([])
    await store.linkRepositories(['a.example/x', 'b.example/x'])
    await store.setInstructions(levels.user(), 'Be short.', '')
    await idle()
    expect(store.repositoryGroups()[0]?.repositoryKeys).toEqual(['a.example/x', 'b.example/x'])
    expect(store.instructions()[0]?.instructions?.text).toBe('Be short.')
    await store.unlinkRepository('a.example/x')
    await idle()
    expect(store.repositoryGroups()).toEqual([])
    expect(await store.export([levels.user()])).toBe(machine.markdown)
    expect(machine.requestsOf('exportMemory')[0].levels).toHaveLength(1)
  })

  it('marks the memory as seen, and never earlier than before', async () => {
    const machine = memoryMachine('a')
    machine.seenUntil = new Date(5000)
    const { store, push } = harness()
    await push()
    await store.markSeen(new Date(4000))
    expect(machine.requestsOf('markMemorySeen')).toEqual([])
    await store.markSeen(new Date(9000))
    expect(store.seenUntil()).toEqual(new Date(9000))
    machine.before = method => method === 'markMemorySeen'
      ? Promise.reject(NO_ANSWER)
      : undefined
    await store.markSeen(new Date(10_000)) // No caller waits for it, so it does not fail.
  })
})

describe('a question', () => {
  it('leaves with its answer', async () => {
    const machine = memoryMachine('a')
    machine.ask('q1', { question: { case: 'change', value: { entryId: 'e1' } } })
    machine.ask('q2', { question: { case: 'change', value: { entryId: 'e2' } } })
    const { store, push } = harness()
    await push()
    const decided = await store.decide({ requestId: 'q1', allow: true })
    expect(decided).toMatchObject({ byOther: false, request: { request: { state: MemoryRequestState.ALLOWED } } })
    expect(store.requests().map(view => view.requestId)).toEqual(['q2'])
    // Another device answered this one already.
    machine.requests.get('q2')!.request!.state = MemoryRequestState.DENIED
    await expect(store.decide({ requestId: 'q2', allow: true })).resolves.toMatchObject({ byOther: true, request: { requestId: 'q2', request: { state: MemoryRequestState.DENIED } } })
    expect(store.requests()).toEqual([])
  })

  it('stays when the machine refuses the answer for another reason', async () => {
    const machine = memoryMachine('a')
    machine.ask('q1', { question: { case: 'change', value: { entryId: 'e1' } } })
    const { store, push } = harness()
    await push()
    machine.before = method => method === 'decideMemoryRequest'
      ? Promise.reject(refused(Code.Aborted, 'The entry changed since the agent asked.'))
      : undefined
    await expect(store.decide({ requestId: 'q1', allow: true })).rejects.toThrow('The entry changed')
    // Nobody can say who decided when the machine goes away in between.
    machine.requests.get('q1')!.request!.state = MemoryRequestState.DENIED
    machine.before = (method, r) => method === 'decideMemoryRequest' || (r as { includeDecided?: boolean }).includeDecided
      ? Promise.reject(method === 'decideMemoryRequest' ? refused(Code.Aborted, 'Somebody already decided this question.') : NO_ANSWER)
      : undefined
    await expect(store.decide({ requestId: 'q1', allow: true })).rejects.toThrow('Somebody already decided')
  })

  it('gets the same change ID for the same answer until a machine confirms it', async () => {
    const machine = memoryMachine('a')
    machine.ask('q1', { question: { case: 'change', value: { entryId: 'e1' } } })
    const { store, push } = harness()
    await push()
    machine.before = method => method === 'decideMemoryRequest'
      ? Promise.reject(NO_ANSWER)
      : undefined
    const allow = { requestId: 'q1', expectedChangeId: 'q1-1', allow: true }
    for (const answer of [allow, allow, { ...allow, allow: false }, { ...allow, level: levels.workspace('w1') }, allow])
      await expect(store.decide(answer)).rejects.toThrow('did not answer')
    const ids = machine.requestsOf('decideMemoryRequest').map(request => request.changeId)
    expect(ids[1]).toBe(ids[0])
    expect(ids[4]).toBe(ids[0])
    expect(new Set(ids).size, 'another answer is another change').toBe(3)

    machine.before = undefined
    await store.decide(allow)
    machine.requests.get('q1')!.request!.state = MemoryRequestState.WAITING
    await store.decide(allow)
    const [confirmed, next] = machine.requestsOf('decideMemoryRequest').slice(-2)
    expect(confirmed.changeId).toBe(ids[0])
    expect(next.changeId).not.toBe(ids[0])
  })

  it('hides until a time', async () => {
    memoryMachine('a').ask('q1', { question: { case: 'change', value: { entryId: 'e1' } } })
    const { store, push } = harness()
    await push()
    await store.snooze('q1', new Date(60_000))
    await idle()
    expect(store.requests()[0]?.request?.snoozedUntil?.seconds).toBe(60n)
    await store.snooze('q1', undefined)
    await idle()
    expect(store.requests()[0]?.request?.snoozedUntil).toBeUndefined()
  })
})

describe('the agents', () => {
  it('asks the machine of the agent, and the source for the list', async () => {
    const [source, own] = [memoryMachine('a'), memoryMachine('b')]
    source.position = 9n
    own.give('e1', { title: 'Of the agent' })
    const { store, push } = harness()
    await push()
    const { entries } = await store.memoryOfAgent('b', 'agent-1')
    expect(entries[0]?.entry?.title).toBe('Of the agent')
    expect(own.requestsOf('listMemory')).toEqual([{ agentId: 'agent-1' }])
    await expect(store.memoryOfAgent('gone', 'agent-1')).rejects.toThrow('This machine is offline.')
  })

  it('counts over every online machine, and a machine without an answer counts as nothing', async () => {
    const [a, b, c] = [memoryMachine('a'), memoryMachine('b'), memoryMachine('c')]
    a.give('e1', {}, { runningReaders: 1 })
    a.give('other', {}, { runningReaders: 9 })
    b.give('e1', {}, { runningReaders: 2, deleted: true })
    a.giveRole('r1', { name: 'Reviewer' }, { runningAgents: 1 })
    b.giveRole('r1', { name: 'Reviewer' }, { runningAgents: 1 })
    a.agentsAtNextStart = 3
    b.agentsAtNextStart = 4
    c.before = () => Promise.reject(NO_ANSWER)
    const { store, push } = harness()
    await push('a', 'b')
    await push('c')
    await expect(store.runningReaders(new Set(['e1']))).resolves.toBe(3)
    await expect(store.runningAgentsWithRole('r1')).resolves.toBe(2)
    await expect(store.agentsAtNextStart()).resolves.toBe(7)
  })
})

describe('the account', () => {
  it('leaves nothing to the next user', async () => {
    const machine = memoryMachine('a')
    machine.give('e1', {})
    const { store, push, titles } = harness()
    await push()
    const held = deferred<void>()
    machine.before = () => held.promise
    const late = store.changeEntries([{ entryId: 'e2', change: { case: 'add', value: { title: 'Late', level: levels.user() } } }])
    setStorageAccountForTests('user-2')
    expect(titles()).toEqual([])
    expect(store.settings()).toBeUndefined()
    held.resolve()
    await late
    await idle()
    expect(titles()).toEqual([])
  })
})

describe('the store of the shell', () => {
  it('is there while the shell is', () => {
    const { store } = harness()
    createRoot((dispose) => {
      provideMemory(store)
      expect(memory()).toBe(store)
      dispose()
    })
    expect(memory()).toBeUndefined()
  })
})
