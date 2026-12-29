import type { MessageInitShape } from '@bufbuild/protobuf'
import type { SetWorkspaceTitleRequest } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { expect, it, vi } from 'vitest'
import { AccountStoreLevelSchema, AccountStoreStatus, ListWorkspaceInfoResponseSchema, SetWorkspaceTitleRequestSchema, SetWorkspaceTitleResponseSchema } from '~/generated/proto/leapmux/v1/account_store_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { deliverStorageChangeForTests, KEY_WORKSPACE_TITLES, localStorageGet, setStorageAccountForTests, storedKeyFor } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createAccountStoreStore } from '~/stores/accountStore.store'

const { READY, WAITS_FOR_FIRST_COPY } = AccountStoreStatus

// The store against a small copy of the account: one order of changes at the Hub, two machines
// that read it with a delay, a phone that renames also, and two tabs of one browser that share
// their storage. Each message can arrive late, and a machine can go offline with its messages.
// At the end, everything arrives, and each tab must show the title that the account has.

interface Title { title: string, changeId: string }

/** The order of the Hub: one entry for each change. */
class Account {
  readonly log: { id: string, title: Title | null }[] = []
  readonly workspaces = new Set<string>()
  at(position: number): Map<string, Title> {
    const out = new Map<string, Title>()
    for (const { id, title } of this.log.slice(0, position)) {
      if (title)
        out.set(id, title)
      else
        out.delete(id)
    }
    return out
  }

  known(position: number, changeId: string): boolean {
    return this.log.slice(0, position).some(entry => entry.title?.changeId === changeId)
  }
}

class Machine {
  position = 0
  first = false
  online = true
  waiting = new Map<string, Title>()
  loseNext = false
  inbox: (() => void)[] = []
  outbox: (() => void)[] = []
  pending = new Set<(err: Error) => void>()
  phone: (() => void) | undefined
  onLevel: ((m: Machine) => void) | undefined
  last = ''
  constructor(readonly account: Account) {}

  call<R>(fn: () => R): Promise<R> {
    return new Promise<R>((resolve, reject) => {
      if (!this.online) {
        reject(new ChannelError('transport', 'offline'))
        return
      }
      const drop = (err: Error) => reject(err)
      this.pending.add(drop)
      this.inbox.push(() => {
        let done: () => void
        try {
          const got = fn()
          done = () => resolve(got)
        }
        catch (err) {
          done = () => reject(err as Error)
        }
        this.tell()
        this.outbox.push(() => {
          this.pending.delete(drop)
          done()
        })
      })
    })
  }

  /** Push the level when it changed. It leaves before the answer to the change. */
  tell(): void {
    const level = this.level()
    const now = JSON.stringify([level.status, Number(level.workspacePosition), level.waitingChanges])
    if (now === this.last || !this.online)
      return
    this.last = now
    this.outbox.push(() => this.levels(level))
  }

  levels: (level: ReturnType<Machine['level']>) => void = () => {}
  cut(): void {
    this.online = false
    this.inbox = []
    this.outbox = []
    this.last = ''
    for (const drop of [...this.pending])
      drop(new ChannelError('transport', 'offline'))
    this.pending.clear()
  }

  get status() { return this.first ? WAITS_FOR_FIRST_COPY : READY }
  sync(): void {
    if (this.first)
      return
    this.position = this.account.log.length
    for (const [id, title] of [...this.waiting]) {
      this.waiting.delete(id)
      if (this.account.workspaces.has(id) && !this.account.at(this.position).has(id) && !this.account.known(this.position, title.changeId)) {
        this.account.log.push({ id, title })
        this.position++
      }
    }
  }

  level() {
    const position = this.first ? 0 : this.position
    return create(AccountStoreLevelSchema, { status: this.status, position: BigInt(position), workspacePosition: BigInt(position), waitingChanges: this.waiting.size })
  }

  list(refresh: boolean) {
    if (!this.online)
      throw new ChannelError('transport', 'offline')
    if (refresh)
      this.sync()
    const titles = this.first ? new Map<string, Title>() : this.account.at(this.position)
    const view = (waiting: boolean) => ([workspaceId, { title, changeId }]: [string, Title]) => ({ workspaceId, info: { title }, changeId, waiting })
    const workspaces = [...[...titles].map(view(false)), ...[...this.waiting].map(view(true))]
    return create(ListWorkspaceInfoResponseSchema, { level: this.level(), workspaces })
  }

  set(r: SetWorkspaceTitleRequest) {
    if (!this.online)
      throw new ChannelError('transport', 'offline')
    const answer = this.setNow(r)
    if (this.loseNext) {
      this.loseNext = false
      throw new ChannelError('transport', 'the answer is lost')
    }
    return answer
  }

  private setNow(r: SetWorkspaceTitleRequest) {
    const reply = ({ title, changeId }: Title, waiting: boolean) =>
      create(SetWorkspaceTitleResponseSchema, { workspace: { workspaceId: r.workspaceId, info: { title }, changeId, waiting }, level: this.level() })
    const mine = { title: r.title, changeId: r.changeId }
    if (this.first) {
      const waits = this.waiting.get(r.workspaceId)
      if (waits?.changeId === r.changeId)
        return reply(waits, true)
      if (!r.newWorkspace || waits)
        throw new ChannelError('rpc', 'waits', { code: Code.FailedPrecondition })
      this.waiting.set(r.workspaceId, mine)
      return reply(mine, true)
    }
    this.sync()
    if (!this.account.workspaces.has(r.workspaceId))
      throw new ChannelError('rpc', 'gone', { code: Code.NotFound })
    const present = this.account.at(this.position).get(r.workspaceId)
    // The answer has the present title, also for a repeated change.
    if (present && (r.newWorkspace || this.account.known(this.position, r.changeId)))
      return reply(present, false)
    if ((r.expectedChangeId && r.expectedChangeId !== present?.changeId) || (r.expectedUntitled && present))
      throw new ChannelError('rpc', 'renamed', { code: Code.Aborted })
    this.account.log.push({ id: r.workspaceId, title: mine })
    // Another machine can write before this one reads its own change back.
    this.phone?.()
    this.phone = undefined
    this.position = this.account.log.length
    return reply(this.account.at(this.position).get(r.workspaceId)!, false)
  }
}

const machines = new Map<string, Machine>()
vi.mock('~/api/workerRpc', () => ({
  workerPrivate: {
    listWorkspaceInfo: (id: string, { refresh }: { refresh: boolean }) => machines.get(id)!.call(() => machines.get(id)!.list(refresh)),
    setWorkspaceTitle: (id: string, r: MessageInitShape<typeof SetWorkspaceTitleRequestSchema>) => machines.get(id)!.call(() => machines.get(id)!.set(create(SetWorkspaceTitleRequestSchema, r))),
  },
}))
const { createWorkspaceTitlesStore } = await import('./workspaceTitles.store')

function tab() {
  return createRoot((dispose) => {
    const accounts = createAccountStoreStore()
    const [workspaces, setWorkspaces] = createSignal<Workspace[]>([])
    const [workers] = createSignal<Worker[]>([...machines.keys()].map(id => create(WorkerSchema, { id, online: true })))
    const titles = createWorkspaceTitlesStore({ workspaces, workspacesLoaded: () => true, workers, workersLoaded: () => true, accounts })
    return { titles, accounts, setWorkspaces, dispose }
  })
}

function random(seed: number) {
  let s = seed
  return (n: number) => {
    s = (s * 1103515245 + 12345) % 2147483648
    return Math.floor(s / 65536) % n
  }
}

let storageAccount = 0
async function run(seed: number, steps: number): Promise<string | undefined> {
  const next = random(seed)
  setStorageAccountForTests(`fuzz-${++storageAccount}`)
  machines.clear()
  const account = new Account()
  machines.set('a', new Machine(account))
  machines.set('b', new Machine(account))
  const tabs = [tab(), tab()]
  for (const [id, m] of machines) {
    m.levels = (level) => {
      for (const t of tabs)
        t.accounts.applyLevel(id, level)
    }
    m.tell()
  }
  const trace: string[] = []
  let n = 0
  const key = () => storedKeyFor(KEY_WORKSPACE_TITLES)!
  const storageSettles = (): boolean => {
    for (let i = 0; i < 20; i++) {
      const before = JSON.stringify(localStorageGet(KEY_WORKSPACE_TITLES))
      deliverStorageChangeForTests(new Set([key()]))
      if (JSON.stringify(localStorageGet(KEY_WORKSPACE_TITLES)) === before)
        return true
    }
    return false
  }
  const sections = (t: ReturnType<typeof tab>) => {
    t.setWorkspaces([...account.workspaces].map(id => create(WorkspaceSchema, { id })))
    t.titles.sweep(id => account.workspaces.has(id))
  }
  const fail = (why: string) => `seed ${seed}: ${why}\n  ${trace.join('\n  ')}`
  const ticks = async (count: number) => {
    for (let i = 0; i < count; i++)
      await Promise.resolve()
  }
  try {
    for (let step = 0; step < steps; step++) {
      const t = next(2)
      const m = ['a', 'b'][next(2)]!
      const machine = machines.get(m)!
      const ids = [...account.workspaces]
      const id = ids[next(Math.max(ids.length, 1))]
      switch (next(16)) {
        case 0: {
          const created = `w${++n}`
          account.workspaces.add(created)
          trace.push(`tab ${t} launches ${created} on ${m}`)
          tabs[t]!.titles.setFirstTitle(created, `First ${n}`, m)
          break
        }
        case 1:
        case 2: {
          if (!id)
            break
          const seen = tabs[t]!.titles.titleOf({ id })
          const title = `Renamed ${++n}`
          if (seen.kind === 'known') {
            trace.push(`tab ${t} renames ${id} from ${seen.title} to ${title}`)
            void tabs[t]!.titles.rename(id, title, seen.changeId).then(r => trace.push(`  ${title}: ${r.kind}`), (err: unknown) => trace.push(`  ${title}: ${String(err)}`))
          }
          break
        }
        case 3:
          if (next(3) !== 0)
            break
          if (machine.online) {
            machine.cut()
            for (const each of tabs)
              each.accounts.forgetWorker(m)
          }
          else {
            machine.online = true
            machine.tell()
          }
          trace.push(`${m} online=${machine.online}`)
          break
        case 4:
          if (!id || !account.at(account.log.length).has(id))
            break
          if (next(2) === 0) {
            const title = `Phone ${++n}`
            account.log.push({ id, title: { title, changeId: title } })
            trace.push(`the phone renames ${id} to ${title}`)
          }
          else {
            const title = `Phone ${++n}`
            machine.phone = () => {
              if (account.workspaces.has(id)) {
                account.log.push({ id, title: { title, changeId: title } })
                trace.push(`the phone renames ${id} to ${title} before ${m} reads back`)
              }
            }
          }
          break
        case 5:
        case 6:
          machine.sync()
          if (machine.online)
            machine.tell()
          trace.push(`${m} synchronizes`)
          break
        case 7:
          if (next(3) !== 0)
            break
          tabs[t]!.dispose()
          tabs[t] = tab()
          for (const [other, each] of machines) {
            if (each.online)
              tabs[t]!.accounts.applyLevel(other, each.level())
          }
          trace.push(`tab ${t} loads again`)
          sections(tabs[t]!)
          break
        case 8:
          sections(tabs[t]!)
          break
        case 9:
        case 10:
        case 11: {
          const request = machine.inbox.shift()
          if (request) {
            request()
            trace.push(`${m} works on a request, position ${machine.position}`)
          }
          break
        }
        default: {
          const item = machine.outbox.shift()
          if (item) {
            item()
            trace.push(`a message of ${m} arrives`)
          }
          break
        }
      }
      await ticks(1 + next(12))
      // The two tabs hear of each other at once, so the known clobbering of the row does not count.
      if (!storageSettles())
        return fail('the two tabs write without an end')
    }
    trace.push('--- everything arrives ---')
    for (let round = 0; round < 6; round++) {
      for (const m of machines.values()) {
        m.online = true
        m.loseNext = false
        m.phone = undefined
        m.sync()
        m.tell()
        for (let i = 0; i < 60 && m.inbox.length + m.outbox.length > 0; i++) {
          m.inbox.shift()?.()
          m.outbox.shift()?.()
          await ticks(12)
        }
      }
      for (const t of tabs)
        sections(t)
      await ticks(30)
      if (!storageSettles())
        return fail('the two tabs write without an end')
    }
    const present = account.at(account.log.length)
    for (const id of account.workspaces) {
      const want = present.get(id)?.title
      if (want === undefined)
        return fail(`the first title of ${id} is lost`)
      for (const [i, t] of tabs.entries()) {
        const got = t.titles.titleOf({ id })
        if (got.kind !== 'known' || got.title !== want)
          return fail(`tab ${i} shows ${JSON.stringify(got)} for ${id}, and the account has ${want}`)
      }
    }
    return undefined
  }
  finally {
    for (const t of tabs)
      t.dispose()
  }
}

it('shows the title of the account after any order of the messages', async () => {
  const failures: string[] = []
  for (let seed = 1; seed <= 2000; seed++) {
    const failure = await run(seed, 10 + seed % 60)
    if (failure)
      failures.push(failure)
  }
  // The shortest history explains the most.
  expect(failures.toSorted((a, b) => a.length - b.length).slice(0, 1)).toEqual([])
})
