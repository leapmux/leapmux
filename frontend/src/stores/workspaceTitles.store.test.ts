import type { MessageInitShape } from '@bufbuild/protobuf'
import type { SetWorkspaceTitleRequest } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkspaceTitle } from '~/lib/workspaceTitle'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStoreLevelSchema, AccountStoreStatus, ListWorkspaceInfoResponseSchema, SetWorkspaceTitleRequestSchema, SetWorkspaceTitleResponseSchema, WorkspaceInfoViewSchema } from '~/generated/proto/leapmux/v1/account_store_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { deleteAccountData, deliverStorageChangeForTests, flushStorageWrites, KEY_WORKSPACE_TITLES, localStorageGet, localStorageSet, setStorageAccountForTests, storageAccountId, storedKeyFor } from '~/lib/browserStorage'
import { updateKvTransaction } from '~/lib/browserStorageDb'
import { ChannelError } from '~/lib/channelError'
import { createAccountStoreStore, NoAccountStoreError } from '~/stores/accountStore.store'
import { ACCOUNT_STORE_WAIT_MS } from '~/stores/accountStoreWait'
import { deferred, settle } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'

const { READY, WAITS_FOR_COPY, WAITS_FOR_FIRST_COPY, CONNECTING } = AccountStoreStatus

interface FakeTitle { title: string, changeId: string, waiting?: boolean, automationId?: string }

/** A machine of the user. Its calls behave as `workspace_info.go` does. */
class FakeMachine {
  status = READY
  position = 0
  readonly titles = new Map<string, FakeTitle>()
  /** Every change that the account has. */
  private readonly known = new Set<string>()
  /** Fails each call, or makes it wait. */
  before: (() => Promise<void> | void) | undefined
  readonly reads: boolean[] = []
  readonly changes: SetWorkspaceTitleRequest[] = []

  give(id: string, title: string, changeId = `change-of-${title}`): this {
    this.position++
    this.titles.set(id, { title, changeId })
    this.known.add(changeId)
    return this
  }

  level() {
    return create(AccountStoreLevelSchema, {
      status: this.status,
      position: BigInt(this.position),
      workspacePosition: BigInt(this.position),
      waitingChanges: [...this.titles.values()].filter(({ waiting }) => waiting).length,
    })
  }

  view(id: string) {
    const { title, changeId, waiting = false, automationId = '' } = this.titles.get(id)!
    return create(WorkspaceInfoViewSchema, { workspaceId: id, info: { title, automationId, automationWorkerId: automationId && 'mac-mini' }, changeId, waiting })
  }

  async list({ refresh }: { refresh: boolean }) {
    this.reads.push(refresh)
    const reply = () => create(ListWorkspaceInfoResponseSchema, { level: this.level(), workspaces: [...this.titles.keys()].map(id => this.view(id)) })
    // The content is the one of the moment of the call, and the answer can come later.
    const answer = refresh
      ? undefined
      : reply()
    await this.before?.()
    return answer ?? reply()
  }

  async set(request: SetWorkspaceTitleRequest) {
    this.changes.push(request)
    await this.before?.()
    // The answer has the present title, and not the one of the request.
    const reply = () => create(SetWorkspaceTitleResponseSchema, { workspace: this.view(request.workspaceId), level: this.level() })
    if (this.known.has(request.changeId))
      return reply()
    const present = this.titles.get(request.workspaceId)
    if ((request.expectedChangeId && request.expectedChangeId !== present?.changeId) || (request.expectedUntitled && present))
      throw new ChannelError('rpc', 'Another device renamed this workspace.', { code: Code.Aborted })
    if (this.status !== READY) {
      this.titles.set(request.workspaceId, { title: request.title, changeId: request.changeId, waiting: true })
    }
    else if (!request.newWorkspace || !present || present.waiting) {
      this.give(request.workspaceId, request.title, request.changeId)
    }
    return reply()
  }
}

const machines = new Map<string, FakeMachine>()
vi.mock('~/api/workerRpc', () => ({
  workerPrivate: {
    listWorkspaceInfo: (workerId: string, request: { refresh: boolean }) => machines.get(workerId)!.list(request),
    setWorkspaceTitle: (workerId: string, request: MessageInitShape<typeof SetWorkspaceTitleRequestSchema>) => machines.get(workerId)!.set(create(SetWorkspaceTitleRequestSchema, request)),
  },
}))

const { createWorkspaceTitlesStore } = await import('./workspaceTitles.store')

function machine(id: string): FakeMachine {
  const added = new FakeMachine()
  machines.set(id, added)
  return added
}

function workspace(id: string): Workspace {
  return create(WorkspaceSchema, { id })
}

/** Every answer that is ready arrives. */
async function idle(): Promise<void> {
  if (vi.isFakeTimers())
    await vi.advanceTimersByTimeAsync(0)
  else
    await settle()
}

const disposers: (() => void)[] = []

function harness(ids: readonly string[] = ['w1']) {
  return createRoot((dispose) => {
    disposers.push(dispose)
    const accounts = createAccountStoreStore()
    const [workspaces, setWorkspaces] = createSignal(ids.map(workspace))
    const [workspacesLoaded, setWorkspacesLoaded] = createSignal(true)
    const [workers, setWorkers] = createSignal<Worker[]>([...machines.keys()].map(id => create(WorkerSchema, { id, online: true })))
    const [workersLoaded, setWorkersLoaded] = createSignal(true)
    const titles = createWorkspaceTitlesStore({ workspaces, workspacesLoaded, workers, workersLoaded, accounts })
    return {
      titles,
      accounts,
      setWorkers,
      setWorkersLoaded,
      setWorkspacesLoaded,
      setWorkspaces: (next: readonly string[]) => setWorkspaces(next.map(workspace)),
      /** The machines push their levels. */
      async push(...from: string[]) {
        for (const id of from.length > 0
          ? from
          : machines.keys())
          accounts.applyLevel(id, machines.get(id)!.level())
        await idle()
      },
      offline: (id: string) => {
        accounts.forgetWorker(id)
        setWorkers(prev => prev.map(worker => worker.id === id
          ? { ...worker, online: false }
          : worker))
      },
      show: (id = 'w1') => shown(titles.titleOf(workspace(id))),
      dispose,
    }
  })
}

/** The title, or what stands in its place. */
function shown(title: WorkspaceTitle): string {
  return title.kind === 'known'
    ? title.title || '(untitled)'
    : `(${title.kind})`
}

function stored() {
  return localStorageGet<{ position: number, titles: Record<string, FakeTitle>, pending: Record<string, FakeTitle> }>(KEY_WORKSPACE_TITLES)
}

/** Another tab of this browser writes the row. */
function peerWrites(position: number, titles: Record<string, FakeTitle>, pending: Record<string, FakeTitle> = {}): void {
  localStorageSet(KEY_WORKSPACE_TITLES, { position, titles, pending })
  deliverStorageChangeForTests(new Set([storedKeyFor(KEY_WORKSPACE_TITLES)!]))
}

let account = 0
beforeEach(() => {
  machines.clear()
  setStorageAccountForTests(`user-${++account}`)
})
afterEach(() => {
  for (const dispose of disposers.splice(0))
    dispose()
  vi.useRealTimers()
})

describe('reading the titles', () => {
  it('reads all titles of the freshest machine, and again when its position rises', async () => {
    machine('old').give('w1', 'Older')
    const fresh = machine('fresh').give('w1', 'Older').give('w1', 'Newer').give('w2', 'Second')
    const h = harness(['w1', 'w2'])
    await h.push('fresh', 'old')
    expect([h.show('w1'), h.show('w2')]).toEqual(['Newer', 'Second'])
    fresh.give('w2', 'Second, renamed')
    await h.push('fresh')
    expect(h.show('w2')).toBe('Second, renamed')
    expect(machines.get('old')!.reads).toEqual([])
    expect(fresh.reads).toEqual([false, false])
  })

  it('does not read again for a level that changes no title', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    h.accounts.applyLevel('a', create(AccountStoreLevelSchema, { ...a.level(), position: 99n, memoryPosition: 99n }))
    await idle()
    expect(a.reads).toHaveLength(1)
  })

  it('does not tell the row of a workspace whose title stays', async () => {
    const a = machine('a').give('w1', 'One').give('w2', 'Two')
    const h = harness(['w1', 'w2'])
    await h.push()
    const seen = vi.fn()
    const first = h.titles.titleOf(workspace('w1'))
    createRoot(() => createEffect(() => seen(h.titles.titleOf(workspace('w1')) === first)))
    a.give('w2', 'Two, renamed')
    await h.push()
    expect(seen.mock.calls.every(([same]) => same === true)).toBe(true)
  })

  it('takes nothing older than what it has, and adds what it lacks', async () => {
    machine('fresh').give('w1', 'Older').give('w1', 'Newer')
    const behind = machine('behind').give('w1', 'Older')
    behind.titles.set('w2', { title: 'Only here', changeId: 'x' })
    const h = harness(['w1', 'w2'])
    await h.push('fresh')
    h.offline('fresh')
    await h.push('behind')
    expect([h.show('w1'), h.show('w2')]).toEqual(['Newer', 'Only here'])
  })

  it('keeps a title that an answer does not have', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    a.titles.delete('w1')
    a.position++
    await h.push()
    expect(h.show()).toBe('Title')
  })

  it('tries again after a failed read', async () => {
    vi.useFakeTimers()
    const a = machine('a').give('w1', 'Title')
    a.before = () => Promise.reject(new ChannelError('transport', 'the socket dropped'))
    const h = harness()
    await h.push()
    expect(h.show()).toBe('(loading)')
    a.before = undefined
    await vi.advanceTimersByTimeAsync(1500)
    expect(h.show()).toBe('Title')
  })
})

describe('the workspace of an Automation', () => {
  const ofAutomation = { automationId: 'a-1', workerId: 'mac-mini' }

  it('says which Automation has it, also before anybody answers', async () => {
    const a = machine('a').give('w1', 'Nightly data check').give('w2', 'My work')
    a.titles.get('w1')!.automationId = 'a-1'
    const first = harness(['w1', 'w2'])
    expect(first.titles.automationOf(workspace('w1'))).toBeUndefined()
    await first.push()
    expect(first.titles.automationOf(workspace('w1'))).toEqual(ofAutomation)
    expect(first.titles.automationOf(workspace('w2'))).toBeUndefined()
    first.dispose()

    machines.clear()
    const h = harness(['w1', 'w2'])
    expect(h.show('w1')).toBe('Nightly data check')
    expect(h.titles.automationOf(workspace('w1')), 'the browser keeps it').toEqual(ofAutomation)
    expect(h.titles.automationOf(workspace('w2'))).toBeUndefined()
  })

  it('is known also while its first title waits for the Hub', async () => {
    const a = machine('a').give('w1', 'Nightly data check')
    Object.assign(a.titles.get('w1')!, { automationId: 'a-1', waiting: true })
    const h = harness()
    await h.push()
    expect(h.titles.automationOf(workspace('w1'))).toEqual(ofAutomation)
  })

  it('stays the one of the Automation after another title', async () => {
    const a = machine('a').give('w1', 'Nightly data check')
    a.titles.get('w1')!.automationId = 'a-1'
    const h = harness()
    await h.push()
    a.give('w1', 'Data check')
    a.titles.get('w1')!.automationId = 'a-1'
    await h.push()
    expect(h.show('w1')).toBe('Data check')
    expect(h.titles.automationOf(workspace('w1'))).toEqual(ofAutomation)
  })

  it('takes nothing of another form from the copy of the browser', () => {
    localStorageSet(KEY_WORKSPACE_TITLES, { position: 3, titles: { w1: { title: 'Title', changeId: 'x', automation: { automationId: 7 } } }, pending: {} })
    const h = harness()
    expect(h.show()).toBe('Title')
    expect(h.titles.automationOf(workspace('w1'))).toBeUndefined()
  })
})

describe('the copy of the browser', () => {
  it('shows the last known titles before anybody answers, and asks nobody for the same position', async () => {
    const a = machine('a').give('w1', 'Title')
    const first = harness()
    await first.push()
    first.dispose()

    const h = harness()
    expect(h.show()).toBe('Title')
    a.reads.length = 0
    await h.push()
    expect(h.show()).toBe('Title')
    expect(a.reads).toEqual([])
  })

  it('has no title of another account', async () => {
    machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    setStorageAccountForTests(`user-${++account}`)
    expect(h.show()).not.toBe('Title')
    expect(stored()).toBeUndefined()
  })

  it('drops an answer that belongs to the account before', async () => {
    const held = deferred<void>()
    machine('a').give('w1', 'Title').before = () => held.promise
    const h = harness()
    await h.push()
    setStorageAccountForTests(`user-${++account}`)
    held.resolve()
    await idle()
    expect(h.show()).not.toBe('Title')
    expect(stored()).toBeUndefined()
  })

  describe('after Delete Data', () => {
    useTestStorage()

    /** Whether the database has the row, which is what another tab of the browser reads. */
    async function isInDatabase(): Promise<boolean> {
      await flushStorageWrites()
      const keys = await updateKvTransaction(tx => tx.keysWithPrefix(''))
      return keys.includes(storedKeyFor(KEY_WORKSPACE_TITLES)!)
    }

    it('stays absent, also while a page is still open and gets new titles', async () => {
      const a = machine('a').give('w1', 'Title')
      const h = harness(['w1', 'new'])
      await h.push()
      a.before = () => Promise.reject(new ChannelError('transport', 'the socket dropped'))
      h.titles.setFirstTitle('new', 'My work', 'a')
      await idle()
      expect(stored()).toMatchObject({ titles: { w1: { title: 'Title' } }, pending: { new: { title: 'My work' } } })
      expect(await isInDatabase()).toBe(true)

      await expect(deleteAccountData(storageAccountId()!)).resolves.toBe(true)
      a.before = undefined
      a.give('w1', 'Title, renamed')
      await h.push()
      h.titles.setFirstTitle('later', 'Later work', 'a')
      await idle()
      expect(h.show('w1'), 'the page still reads the titles').toBe('Title, renamed')
      expect(stored()).toBeUndefined()
      expect(await isInDatabase()).toBe(false)
    })
  })

  it.each([
    ['a row of another form', 'text'],
    ['a row without a position', { titles: { w1: { title: 'Title', changeId: 'x' } } }],
    ['a title of another form', { position: 3, titles: { w1: { title: 7, changeId: 'x' }, w2: null }, pending: 'text' }],
  ])('ignores %s', (_, value) => {
    localStorageSet(KEY_WORKSPACE_TITLES, value)
    const h = harness()
    expect(h.show()).toBe('(unavailable)')
  })

  describe('with a second tab of the browser', () => {
    it('takes the titles of the higher position', async () => {
      machine('a').give('w1', 'Title')
      const h = harness()
      await h.push()
      peerWrites(5, { w1: { title: 'Renamed', changeId: 'y' } })
      expect(h.show()).toBe('Renamed')
    })

    it('puts its own titles back over older ones', async () => {
      machine('a').give('w1', 'Older').give('w1', 'Title')
      const h = harness()
      await h.push()
      peerWrites(1, { w1: { title: 'Older', changeId: 'x' }, w2: { title: 'Second', changeId: 'z' } })
      expect(h.show()).toBe('Title')
      expect(stored()).toMatchObject({ position: 2, titles: { w1: { title: 'Title' }, w2: { title: 'Second' } } })
    })

    it('puts back a first title that waits, and does not answer without a need', async () => {
      const a = machine('a')
      a.before = () => Promise.reject(new Error('no answer'))
      const h = harness()
      h.titles.setFirstTitle('new', 'My work', 'a')
      await idle()
      peerWrites(0, {})
      expect(stored()?.pending).toMatchObject({ new: { title: 'My work' } })
      // The other tab has everything now, so this tab leaves its row alone.
      const row = { w9: { title: 'Deleted here', changeId: 'q' } }
      const { new: pending } = stored()!.pending
      peerWrites(0, row, { new: pending! })
      expect(stored()).toEqual({ position: 0, titles: row, pending: { new: pending } })
    })
  })
})

describe('a workspace without a known title', () => {
  it('loads until the machines answered, and has no title then', async () => {
    const a = machine('a').give('w2', 'Second')
    const held = deferred<void>()
    a.before = () => held.promise
    const h = harness()
    expect(h.show()).toBe('(loading)')
    await h.push()
    expect(h.show()).toBe('(loading)')
    held.resolve()
    await idle()
    expect(h.show()).toBe('(untitled)')
  })

  it('is unavailable at once when no machine is online', () => {
    const h = harness()
    expect(h.show()).toBe('(unavailable)')
    expect(h.titles.noneAvailable()).toBe('offline')
  })

  it('loads while the list of the machines is not here yet', () => {
    const h = harness()
    h.setWorkersLoaded(false)
    expect(h.show()).toBe('(loading)')
    expect(h.titles.noneAvailable()).toBeUndefined()
  })

  it('waits for each online machine, but not longer than the limit', async () => {
    vi.useFakeTimers()
    machine('silent')
    const waiting = machine('new')
    waiting.status = WAITS_FOR_FIRST_COPY
    const h = harness()
    await h.push('new')
    expect(h.show()).toBe('(loading)')
    await vi.advanceTimersByTimeAsync(ACCOUNT_STORE_WAIT_MS - 1)
    expect(h.show()).toBe('(loading)')
    await vi.advanceTimersByTimeAsync(1)
    expect(h.show()).toBe('(unavailable)')
    expect(h.titles.noneAvailable(), 'a machine answers, and it has no copy yet').toBeUndefined()
    // The next machine gets its own time.
    machine('third').status = CONNECTING
    h.setWorkers(prev => [...prev, create(WorkerSchema, { id: 'third', online: true })])
    expect(h.show()).toBe('(loading)')
    await vi.advanceTimersByTimeAsync(ACCOUNT_STORE_WAIT_MS)
    expect(h.show()).toBe('(unavailable)')
  })

  it.each([
    ['does not reach the Hub', true],
    ['does not even send its level', false],
  ])('is unavailable while an online machine %s, and nobody says that no machine is online', async (_label, sends) => {
    vi.useFakeTimers()
    machine('a').status = CONNECTING
    const h = harness()
    if (sends)
      await h.push()
    expect(h.titles.renameBlockedReason(workspace('w1'))).toBe('The present title did not arrive yet.')
    await vi.advanceTimersByTimeAsync(ACCOUNT_STORE_WAIT_MS)
    expect(h.show()).toBe('(unavailable)')
    expect(h.titles.noneAvailable()).toBe('silent')
    expect(h.titles.renameBlockedReason(workspace('w1'))).toBe('None of your online machines answers.')
  })

  it('counts the time again for the next account', async () => {
    vi.useFakeTimers()
    machine('silent')
    const h = harness()
    await vi.advanceTimersByTimeAsync(ACCOUNT_STORE_WAIT_MS)
    expect(h.show()).toBe('(unavailable)')
    setStorageAccountForTests(`user-${++account}`)
    expect(h.show()).toBe('(loading)')
  })

  it('loads for a moment when it is new, because its title arrives after it', async () => {
    vi.useFakeTimers()
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    h.setWorkspaces(['w1', 'w2', 'w3'])
    expect([h.show('w2'), h.show('w3')]).toEqual(['(loading)', '(loading)'])
    a.give('w2', 'Second')
    await h.push()
    expect(h.show('w2')).toBe('Second')
    await vi.advanceTimersByTimeAsync(ACCOUNT_STORE_WAIT_MS)
    expect(h.show('w3')).toBe('(untitled)')
  })

  it('has no title, and does not load, when the first list had it already', async () => {
    machine('a').give('w2', 'Second')
    const h = harness()
    h.setWorkspacesLoaded(false)
    h.setWorkspacesLoaded(true)
    await h.push()
    expect(h.show()).toBe('(untitled)')
  })

  it('says that no title is available only when it holds for all of them', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness(['w1', 'w2'])
    await h.push()
    h.offline('a')
    expect([h.show('w1'), h.show('w2')]).toEqual(['Title', '(unavailable)'])
    expect(h.titles.noneAvailable()).toBeUndefined()
    h.setWorkspaces(['w2'])
    expect(h.titles.noneAvailable()).toBe('offline')
    h.setWorkspaces([])
    expect(h.titles.noneAvailable()).toBeUndefined()
    expect(a.reads).toHaveLength(1)
  })
})

describe('the first title of a workspace', () => {
  it('shows at once, and goes to the machine of the launch', async () => {
    const launch = machine('launch')
    machine('source').give('w1', 'Title').give('w2', 'Second')
    const held = deferred<void>()
    launch.before = () => held.promise
    const h = harness()
    await h.push()
    h.titles.setFirstTitle('new', 'My work', 'launch')
    expect(h.show('new')).toBe('My work')
    expect(stored()?.pending).toMatchObject({ new: { title: 'My work' } })
    held.resolve()
    await idle()
    expect(launch.changes).toMatchObject([{ workspaceId: 'new', title: 'My work', newWorkspace: true }])
    expect(stored()?.pending).toEqual({})
    expect(stored()?.titles).toMatchObject({ new: { title: 'My work', changeId: launch.changes[0]!.changeId } })
  })

  it('goes out again with the same ID until a ready machine has it', async () => {
    const launch = machine('launch')
    launch.before = () => Promise.reject(new ChannelError('transport', 'the socket dropped'))
    const h = harness()
    await h.push()
    h.titles.setFirstTitle('new', 'My work', 'launch')
    await idle()
    expect(launch.changes).toHaveLength(1)
    // Nothing changed, so nobody tries again.
    await idle()
    expect(launch.changes).toHaveLength(1)
    launch.before = undefined
    launch.position++
    await h.push('launch')
    expect(launch.titles.get('new')?.title).toBe('My work')
    expect(new Set(launch.changes.map(({ changeId }) => changeId)).size).toBe(1)
  })

  it('goes to another machine when the one of the launch only keeps it', async () => {
    const launch = machine('launch')
    launch.status = WAITS_FOR_FIRST_COPY
    const h = harness()
    await h.push('launch')
    h.titles.setFirstTitle('new', 'My work', 'launch')
    await idle()
    expect(stored()?.pending).toMatchObject({ new: { title: 'My work' } })
    h.offline('launch')
    const other = machine('other').give('w1', 'Title')
    await h.push('other')
    expect(other.titles.get('new')?.title).toBe('My work')
    expect(stored()?.pending).toEqual({})
  })

  it('survives a reload', async () => {
    const launch = machine('launch')
    launch.before = () => Promise.reject(new Error('no answer'))
    const before = harness()
    before.titles.setFirstTitle('new', 'My work', 'launch')
    await idle()
    before.dispose()
    launch.before = undefined
    const h = harness(['new'])
    expect(h.show('new')).toBe('My work')
    await h.push()
    expect(launch.titles.get('new')?.title).toBe('My work')
  })

  it('gives way to a title that the workspace got meanwhile', async () => {
    const a = machine('a').give('new', 'Renamed on the phone')
    const h = harness()
    h.titles.setFirstTitle('new', 'My work', 'a')
    await idle()
    expect(h.show('new')).toBe('Renamed on the phone')
    expect(a.titles.get('new')?.title).toBe('Renamed on the phone')
    // The browser knows the title now, so a repeated launch sends none.
    h.titles.setFirstTitle('new', 'My work', 'a')
    await idle()
    expect(a.changes).toHaveLength(1)
  })

  it.each([Code.NotFound, Code.InvalidArgument])('ends when the machine refuses it for good (code %i)', async (code) => {
    const a = machine('a')
    const h = harness()
    a.before = () => Promise.reject(new ChannelError('transport', 'the socket dropped'))
    h.titles.setFirstTitle('new', 'My work', 'a')
    await idle()
    const { new: title } = stored()!.pending
    a.before = () => Promise.reject(new ChannelError('rpc', 'no', { code }))
    await h.push()
    expect(stored()?.pending).toEqual({})
    // Another tab of the browser did not hear of it yet, and offers the title again.
    peerWrites(0, {}, { new: title! })
    a.position++
    await h.push()
    expect(a.changes).toHaveLength(2)
    expect(h.show('new')).not.toBe('My work')
  })

  // The answer gets lost, and somebody renames the workspace before the title goes out again.
  it('does not hide a later rename when it goes out again', async () => {
    const a = machine('a')
    const h = harness(['new'])
    await h.push()
    const set = a.set.bind(a)
    a.set = async (request) => {
      await set(request)
      throw new ChannelError('transport', 'the socket dropped')
    }
    h.titles.setFirstTitle('new', 'My work', 'a')
    await idle()
    a.set = set
    a.give('new', 'Release 1.5')
    await h.push()
    expect(h.show('new')).toBe('Release 1.5')
    expect(stored()?.pending).toEqual({})
  })

  it('of another client that waits at a machine also goes out from here', async () => {
    const stuck = machine('stuck')
    stuck.status = WAITS_FOR_FIRST_COPY
    stuck.titles.set('new', { title: 'From the CLI', changeId: 'c1', waiting: true })
    const h = harness()
    await h.push('stuck')
    expect(h.show('new')).toBe('From the CLI')
    const ready = machine('ready')
    await h.push('ready')
    expect(ready.titles.get('new')).toMatchObject({ title: 'From the CLI', changeId: 'c1' })
  })
})

describe('a rename', () => {
  it('goes to the source with the version that the user saw', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    expect(await h.titles.rename('w1', 'Renamed', 'change-of-Title')).toEqual({ kind: 'renamed' })
    expect(a.changes).toMatchObject([{ workspaceId: 'w1', title: 'Renamed', expectedChangeId: 'change-of-Title', newWorkspace: false }])
    expect(h.show()).toBe('Renamed')
  })

  it('loses against an earlier one, and shows its title', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    a.give('w1', 'Release 1.5')
    expect(await h.titles.rename('w1', 'Renamed', 'change-of-Title')).toMatchObject({ kind: 'conflict', title: { title: 'Release 1.5' } })
    expect(h.show()).toBe('Release 1.5')
    expect(a.reads).toEqual([false, true])
  })

  it('does not lose its title to a read that began before it', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    const held = deferred<void>()
    a.before = () => held.promise
    a.give('w2', 'Second')
    await h.push()
    a.before = undefined
    await h.titles.rename('w1', 'Renamed', 'change-of-Title')
    held.resolve()
    await idle()
    expect([h.show('w1'), h.show('w2')]).toEqual(['Renamed', 'Second'])
  })

  // The machine applies this rename and a later one in one pass. It pushes its level first, and then it answers.
  it('does not hide a later one whose level arrives before the answer', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    const held = deferred<void>()
    const set = a.set.bind(a)
    a.set = async (request) => {
      const answer = await set(request)
      a.give('w1', 'From the phone')
      a.before = () => held.promise
      h.accounts.applyLevel('a', a.level())
      return answer
    }
    expect(await h.titles.rename('w1', 'Mine', 'change-of-Title')).toEqual({ kind: 'renamed' })
    held.resolve()
    await idle()
    expect(h.show()).toBe('From the phone')
  })

  it('loses its answer when the browser has a newer title already', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    await h.push()
    const set = a.set.bind(a)
    a.set = async (request) => {
      const answer = await set(request)
      a.give('w1', 'From the phone')
      await h.push()
      return answer
    }
    await h.titles.rename('w1', 'Mine', 'change-of-Title')
    expect(h.show()).toBe('From the phone')
  })

  it('of a workspace without a title loses against the first title of another device', async () => {
    const a = machine('a').give('w2', 'Second')
    const h = harness()
    await h.push()
    expect(h.show()).toBe('(untitled)')
    expect(h.titles.renameBlockedReason(workspace('w1'))).toBeUndefined()
    a.give('w1', 'From the phone')
    expect(await h.titles.rename('w1', 'Mine', '')).toMatchObject({ kind: 'conflict', title: { title: 'From the phone' } })
    expect(a.titles.get('w1')?.title).toBe('From the phone')
  })

  it('needs the present title first, because the user must see what it replaces', async () => {
    const a = machine('a').give('w1', 'Title')
    const held = deferred<void>()
    a.before = () => held.promise
    const h = harness()
    await h.push()
    expect(h.titles.renameBlockedReason(workspace('w1'))).toBe('The present title did not arrive yet.')
    held.resolve()
    await idle()
    expect(h.titles.renameBlockedReason(workspace('w1'))).toBeUndefined()
  })

  it('waits for the first title of the workspace', async () => {
    const a = machine('a')
    const held = deferred<void>()
    a.before = () => held.promise
    const h = harness()
    await h.push()
    h.titles.setFirstTitle('new', 'My work', 'a')
    const seen = h.titles.titleOf(workspace('new'))
    const renamed = h.titles.rename('new', 'Renamed', seen.kind === 'known'
      ? seen.changeId
      : '')
    held.resolve()
    a.before = undefined
    expect(await renamed).toEqual({ kind: 'renamed' })
    expect(a.titles.get('new')?.title).toBe('Renamed')
  })

  it('fails while the first title cannot arrive, so that no title gets lost', async () => {
    const a = machine('a')
    a.status = WAITS_FOR_COPY
    const h = harness()
    await h.push()
    h.titles.setFirstTitle('new', 'My work', 'a')
    await idle()
    await expect(h.titles.rename('new', 'Renamed', '')).rejects.toThrow('did not reach your machines yet')
    expect(h.show('new')).toBe('My work')
  })

  it('needs a machine that is online', async () => {
    const h = harness()
    expect(h.titles.renameBlockedReason(workspace('w1'))).toBe('No machine is online.')
    await expect(h.titles.rename('w1', 'Renamed', '')).rejects.toThrow(NoAccountStoreError)
    machine('a')
    await h.push()
    expect(h.titles.renameBlockedReason(workspace('w1'))).toBeUndefined()
  })
})

describe('the title for a repeated launch', () => {
  it('comes from the machine of the launch, after it asked the Hub', async () => {
    const a = machine('a').give('w1', 'Title')
    const h = harness()
    expect(await h.titles.readTitle('w1', 'a')).toBe('Title')
    expect(await h.titles.readTitle('w2', 'a')).toBe('')
    expect(a.reads).toEqual([true, true])
  })
})

describe('the titles of deleted workspaces', () => {
  it('leave with their workspace, also while a machine still lists them', async () => {
    const a = machine('a').give('w1', 'One').give('w2', 'Two')
    const h = harness(['w1', 'w2'])
    await h.push()
    h.titles.sweep(() => true)
    h.titles.sweep(id => id !== 'w2')
    expect(Object.keys(stored()!.titles)).toEqual(['w1'])
    a.give('w1', 'One, renamed')
    await h.push()
    expect(Object.keys(stored()!.titles)).toEqual(['w1'])
  })

  it('come back when only an old list of the sections lacked the workspace', async () => {
    machine('a').give('w1', 'One')
    const h = harness()
    await h.push()
    h.titles.sweep(() => true)
    h.titles.sweep(() => false)
    expect(h.show()).toBe('(untitled)')
    h.titles.sweep(() => true)
    await idle()
    expect(h.show()).toBe('One')
  })

  it('leave when the workspace was deleted while the page was closed', async () => {
    machine('a').give('w1', 'One')
    const before = harness()
    await before.push()
    before.dispose()
    const h = harness([])
    h.titles.sweep(() => false)
    expect(stored()?.titles).toEqual({})
  })

  it('stay while the browser did not hear of the new workspace yet', async () => {
    const h = harness([])
    machine('a').give('new', 'From the CLI')
    await h.push()
    h.titles.sweep(() => false)
    expect(h.show('new')).toBe('From the CLI')
  })
})
