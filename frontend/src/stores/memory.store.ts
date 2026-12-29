/**
 * The shared memory, as the machine that the app asks has it.
 *
 * Every Worker of the user keeps the whole memory. This store reads it from the source of
 * `accountStore.store.ts`, and it reads again when the source has a new change or when another
 * machine becomes the source. It applies no rule: each change is a call to a Worker, and the answer
 * replaces what the store had. Nothing of the memory goes into the browser storage.
 */

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor } from 'solid-js'
import type { AccountStoreMachine } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  GetMemoryNoticeResponse,
  GetMemoryTidyStatusResponse,
  ImportableMemory,
  ImportMemoriesResponse,
  ListMemoryNoticeVersionsResponse,
  ListMemoryRequestsResponse,
  ListMemoryRolesResponse,
  MemoryChangeResult,
  MemoryEntryChangeSchema,
  MemoryEntryView,
  MemoryGoneLevel,
  MemoryImportSelectionSchema,
  MemoryInstructionsView,
  MemoryLevel,
  MemoryNoticeView,
  MemoryProgram,
  MemoryRepositoryGroup,
  MemoryRequestView,
  MemoryRoleSchema,
  MemoryRoleView,
  MemoryState,
  RestoreMemoryNoticeTargetResponse,
  RestoreMemoryRoleResponse,
  SetMemorySettingsRequestSchema,
} from '~/generated/proto/leapmux/v1/memory_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { AccountStoreStore } from '~/stores/accountStore.store'
import { create, equals, toJsonString } from '@bufbuild/protobuf'
import { timestampDate, timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerMemory, workerPrivate } from '~/api/workerRpc'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { DecideMemoryRequestRequestSchema, MemoryChangeOutcome, MemoryEntryViewSchema, MemoryLevelSchema, MemoryNoticeViewSchema, MemoryRepositoryGroupSchema, MemoryRequestState, MemoryRequestViewSchema, MemoryRoleViewSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { refusalCode } from '~/lib/channelError'
import { formatErrorMessage } from '~/lib/errors'
import { createKeyedReload } from '~/lib/keyedReload'
import { createLogger } from '~/lib/logger'
import { createExponentialBackoff } from '~/lib/retry'
import { generateId } from '~/lib/sync/id'
import { accountStore, NoAccountStoreError } from '~/stores/accountStore.store'
import { createAccountStoreWait } from '~/stores/accountStoreWait'

const log = createLogger('memory')

/** How long a machine has to answer for a sum over all machines. One that is slower counts as 0. */
const SUM_LIMIT_MS = 3000

/**
 * What the view can say about the memory.
 *
 * - `loading`: nothing is known yet, and a machine can still answer.
 * - `loaded`: the entries are the ones of the source.
 * - `failed`: the source did not give the memory. The entries are the last known ones.
 * - `offline`: nobody can answer. The entries are the ones of `since`, or nothing is known.
 * - `waiting`: the source is the only online machine, and it waits for a copy. With `first`, it never
 *   had one, so it does not know the settings either.
 */
export type MemoryStatus
  = | { kind: 'loading' }
    | { kind: 'loaded' }
    | { kind: 'failed', workerId: string, reason: string }
    | { kind: 'offline', since: Date | undefined }
    | { kind: 'waiting', workerId: string, first: boolean }

interface MemoryContent {
  workerId: string
  state: MemoryState | undefined
  entries: readonly MemoryEntryView[]
  deleted: readonly MemoryEntryView[]
  instructions: readonly MemoryInstructionsView[]
  goneLevels: readonly MemoryGoneLevel[]
  repositoryGroups: readonly MemoryRepositoryGroup[]
  requests: readonly MemoryRequestView[]
  notices: readonly MemoryNoticeView[]
  roles: readonly MemoryRoleView[]
  machines: readonly AccountStoreMachine[]
  seenUntil: Date | undefined
}

const NOTHING: Omit<MemoryContent, 'workerId'> = {
  state: undefined,
  entries: [],
  deleted: [],
  instructions: [],
  goneLevels: [],
  repositoryGroups: [],
  requests: [],
  notices: [],
  roles: [],
  machines: [],
  seenUntil: undefined,
}

export type EntryChange = MessageInitShape<typeof MemoryEntryChangeSchema>
export type QuestionAnswer = Omit<MessageInitShape<typeof DecideMemoryRequestRequestSchema>, '$typeName' | 'changeId'> & { requestId: string }
export type RoleDraft = MessageInitShape<typeof MemoryRoleSchema>
/** The notes of a program, or the content of an exported file. */
export type ImportOrigin = { case: 'program', value: AgentProvider } | { case: 'exportFile', value: Uint8Array }
export type ImportSelection = MessageInitShape<typeof MemoryImportSelectionSchema>

/** What a change of entries did. The machine saves them in batches, and the first batch that it does not save ends the change. */
export interface EntriesChange {
  /** The results of the saved batches. */
  saved: readonly MemoryChangeResult[]
  /**
   * The versions that this change made, one for each entry. An entry that was already as the change wants it has none:
   * its result holds the version of an earlier change, so an undo of that version would take back something else.
   */
  made: readonly MemoryEntryView[]
  /** Somebody changed an entry of the next batch meanwhile, so nothing of this batch is saved. */
  conflict: boolean
  /** Why the next batch is not saved. When the machine refuses the first one, the change rejects, because nothing is saved then. */
  refusal?: unknown
}

/** How a question ended. */
export interface DecidedQuestion {
  request: MemoryRequestView | undefined
  /** Another device was first, so this answer changed nothing. */
  byOther: boolean
}

export interface MemoryStoreDeps {
  workers: Accessor<readonly Worker[]>
  workersLoaded: Accessor<boolean>
  /** Which Worker to ask (defaults to the shared `accountStore`). */
  accounts?: Pick<AccountStoreStore, 'call' | 'callAt' | 'levels' | 'source'>
}

/** Keep the object of a view that did not change, so its row does not render again. */
function keepSame<T>(prev: readonly T[], next: readonly T[], id: (item: T) => string, same: (a: T, b: T) => boolean): readonly T[] {
  const known = new Map(prev.map(item => [id(item), item]))
  const merged = next.map((item) => {
    const before = known.get(id(item))
    return before !== undefined && same(before, item)
      ? before
      : item
  })
  return merged.length === prev.length && merged.every((item, i) => item === prev[i])
    ? prev
    : merged
}

const sameEntry = (a: MemoryEntryView, b: MemoryEntryView) => equals(MemoryEntryViewSchema, a, b)
const entryId = (view: MemoryEntryView) => view.entryId

/** Put one object in the place of its earlier version, or at the start. `undefined` removes it. */
function replaced<T>(items: readonly T[], id: string, idOf: (item: T) => string, next: T | undefined): readonly T[] {
  const at = items.findIndex(item => idOf(item) === id)
  if (next === undefined) {
    return at < 0
      ? items
      : items.toSpliced(at, 1)
  }
  return at < 0
    ? [next, ...items]
    : items.with(at, next)
}

/** The text of a level, which is the same for two messages of one level. */
function levelId(level: MemoryLevel | undefined): string {
  return level
    ? toJsonString(MemoryLevelSchema, level)
    : ''
}

/** Replace each group that has one of `members` with the group of `keys`. A group needs at least two repositories. */
function regrouped(groups: readonly MemoryRepositoryGroup[], members: readonly string[], keys: readonly string[]): readonly MemoryRepositoryGroup[] {
  const others = groups.filter(({ repositoryKeys }) => !repositoryKeys.some(key => members.includes(key)))
  return keys.length < 2
    ? others
    : [...others, create(MemoryRepositoryGroupSchema, { repositoryKeys: [...keys] })]
}

/** A machine did not answer a call. The message is the one of the cause. */
export class NoAnswerError extends Error {
  /** The machine that got the call. Another one can be the source when the error arrives. */
  readonly workerId: string

  constructor(workerId: string, cause: unknown) {
    super(formatErrorMessage(cause), { cause })
    this.name = 'NoAnswerError'
    this.workerId = workerId
  }
}

/**
 * Whether nobody knows if a change is saved: the machine did not answer. A second call with the same
 * change ID then changes nothing twice.
 */
export function isUnconfirmed(err: unknown): err is NoAnswerError {
  return err instanceof NoAnswerError
}

/** The change ID of one batch of a change. The Worker accepts at most 48 characters. */
function batchId(changeId: string, batch: number): string {
  const suffix = `-${batch}`
  return changeId.slice(0, 48 - suffix.length) + suffix
}

export function createMemoryStore(deps: MemoryStoreDeps) {
  const accounts = deps.accounts ?? accountStore
  const [content, setContent] = createSignal<MemoryContent>()
  const [failure, setFailure] = createSignal<{ workerId: string, reason: string }>()
  /** The time at which the last source went away. */
  const [lostAt, setLostAt] = createSignal<Date>()
  /** Counts up with each account, so a late answer never reaches the next one. */
  const [session, setSession] = createSignal(0)
  /** Counts the answers to changes. A read that started before one can lack the change. */
  let answers = 0
  /** The change IDs of the answers that no machine confirmed. The same answer again then changes nothing twice. */
  const unconfirmedAnswers = new Map<string, string>()
  const wait = createAccountStoreWait({ accounts, workers: deps.workers, workersLoaded: deps.workersLoaded, session })

  // ---- Reading ----

  const retry = createExponentialBackoff<'read'>({ initialMs: 1000, maxMs: 30_000 })

  const reload = createKeyedReload<'memory'>(async (_, current) => {
    const workerId = untrack(accounts.source)?.workerId
    if (!workerId)
      return
    const started = untrack(session)
    const seenAnswers = answers
    // Another machine can be the source meanwhile. One more read follows then.
    const usable = () => current() && untrack(session) === started && untrack(accounts.source)?.workerId === workerId
    try {
      const [memory, questions, notices, roles, store] = await Promise.all([
        workerMemory.listMemory(workerId, { includeDeleted: true }),
        workerMemory.listMemoryRequests(workerId, {}),
        workerMemory.listMemoryNotices(workerId, {}),
        workerMemory.listMemoryRoles(workerId, {}),
        workerPrivate.getAccountStore(workerId, {}),
      ])
      if (!usable())
        return
      if (answers !== seenAnswers) {
        void reload.request('memory')
        return
      }
      retry.reset('read')
      setFailure(undefined)
      setContent((prev = { workerId, ...NOTHING }) => ({
        workerId,
        state: memory.state,
        entries: keepSame(prev.entries, memory.entries.filter(view => !view.deleted), entryId, sameEntry),
        deleted: keepSame(prev.deleted, memory.entries.filter(view => view.deleted), entryId, sameEntry),
        instructions: memory.instructions,
        goneLevels: memory.goneLevels,
        repositoryGroups: memory.repositoryGroups,
        requests: keepSame(prev.requests, questions.requests, view => view.requestId, (a, b) => equals(MemoryRequestViewSchema, a, b)),
        notices: keepSame(prev.notices, notices.notices, view => view.noticeId, (a, b) => equals(MemoryNoticeViewSchema, a, b)),
        roles: keepSame(prev.roles, roles.roles, view => view.roleId, (a, b) => equals(MemoryRoleViewSchema, a, b)),
        machines: store.machines,
        seenUntil: memory.seenUntil && timestampDate(memory.seenUntil),
      }))
    }
    catch (err) {
      if (!usable())
        return
      log.warn('Failed to read the shared memory', { workerId, err })
      setFailure({ workerId, reason: formatErrorMessage(err) })
      retry.schedule('read', () => void reload.request('memory'))
    }
  }, 1)

  /** What a read depends on: the machine, and what it has. */
  const revision = createMemo(() => {
    const at = accounts.source()
    // When online (`READY`), every committed memory change advances `memoryPosition`; ignoring
    // `waitingChanges` avoids reloading all memory whenever an unrelated workspace title writes.
    const waiting = at?.level.status === AccountStoreStatus.READY ? 0 : at?.level.waitingChanges
    return at && [at.workerId, at.level.status, at.level.memoryPosition, waiting].join(' ')
  })
  createEffect((before: string | undefined) => {
    const now = revision()
    if (now) {
      retry.cancelTimer('read')
      setLostAt(undefined)
      void reload.request('memory')
    }
    else if (before) {
      setLostAt(new Date())
    }
    return now
  })

  const status = createMemo((): MemoryStatus => {
    const at = accounts.source()
    if (!at) {
      return wait.missing() || content()
        ? { kind: 'offline', since: content() && lostAt() }
        : { kind: 'loading' }
    }
    if (at.level.status !== AccountStoreStatus.READY)
      return { kind: 'waiting', workerId: at.workerId, first: at.level.status === AccountStoreStatus.WAITS_FOR_FIRST_COPY }
    const failed = failure()
    if (failed)
      return { kind: 'failed', ...failed }
    return content()
      ? { kind: 'loaded' }
      : { kind: 'loading' }
  })

  const known = createMemo(() => content() ?? { workerId: '', ...NOTHING })
  /** The shared memory switch. A machine without any copy does not know it yet. */
  const settings = createMemo((): MemoryState | undefined => {
    const at = status()
    return at.kind === 'waiting' && at.first
      ? undefined
      : content()?.state
  })

  // ---- Calls ----

  /**
   * Run a call at the source, or at the machine `at`. `apply` takes the answer in, unless the account or the source is
   * another one now: what the store has then comes from another machine.
   */
  async function ask<T>(run: (workerId: string) => Promise<T>, apply?: (answer: T) => void, at?: string): Promise<T> {
    const started = untrack(session)
    let asked = ''
    const call = (workerId: string) => {
      asked = workerId
      return run(workerId)
    }
    let answer: T
    try {
      answer = await (at === undefined
        ? accounts.call(call)
        : accounts.callAt(at, call))
    }
    catch (err) {
      throw refusalCode(err) !== undefined || err instanceof NoAccountStoreError
        ? err
        : new NoAnswerError(asked, err)
    }
    if (untrack(session) === started && untrack(accounts.source)?.workerId === asked)
      apply?.(answer)
    return answer
  }

  // ---- Changes ----

  /** Run a change as `ask` does, and read the memory again after it. */
  async function change<T>(run: (workerId: string) => Promise<T>, apply?: (answer: T) => void, at?: string): Promise<T> {
    const started = untrack(session)
    try {
      return await ask(run, (answer) => {
        answers++
        apply?.(answer)
      }, at)
    }
    finally {
      // Also after a failure, because nobody knows then what the machine has.
      if (untrack(session) === started)
        void reload.request('memory')
    }
  }

  function update(next: (prev: MemoryContent) => Partial<MemoryContent>): void {
    setContent(prev => prev && { ...prev, ...next(prev) })
  }

  function takeEntries(views: readonly (MemoryEntryView | undefined)[]): void {
    update((prev) => {
      let { entries, deleted, notices } = prev
      const touchedIds = new Set<string>()
      for (const view of views) {
        if (!view)
          continue
        touchedIds.add(view.entryId)
        entries = replaced(entries, view.entryId, entryId, view.deleted
          ? undefined
          : view)
        deleted = replaced(deleted, view.entryId, entryId, view.deleted
          ? view
          : undefined)
      }
      if (touchedIds.size > 0) {
        notices = notices.filter(v => !(v.notice?.target?.target.case === 'entryId' && touchedIds.has(v.notice.target.target.value)))
      }
      return { entries, deleted, notices }
    })
  }

  /**
   * Change entries. Every batch of 100 arrives completely or not at all. A repeated call with the same
   * `changeId` changes nothing twice, so it also continues after a missing answer, which rejects.
   */
  async function changeEntries(changes: readonly EntryChange[], changeId = generateId()): Promise<EntriesChange> {
    const saved: MemoryChangeResult[] = []
    const made = new Map<string, MemoryEntryView>()
    const end = (rest: Pick<EntriesChange, 'conflict' | 'refusal'>): EntriesChange => ({ saved, made: [...made.values()], ...rest })
    for (let start = 0; start < changes.length; start += MEMORY_LIMITS.changesPerBatch) {
      const batch = changes.slice(start, start + MEMORY_LIMITS.changesPerBatch)
      const id = changes.length > MEMORY_LIMITS.changesPerBatch
        ? batchId(changeId, start / MEMORY_LIMITS.changesPerBatch)
        : changeId
      try {
        const { results } = await change(
          workerId => workerMemory.changeMemoryEntries(workerId, { changeId: id, changes: [...batch] }),
          ({ results }) => takeEntries(results.map(result => result.entry)),
        )
        if (results.some(({ outcome }) => outcome === MemoryChangeOutcome.CONFLICT))
          return end({ conflict: true })
        saved.push(...results)
        for (const { entry } of results) {
          if (entry?.changeId === id)
            made.set(entry.entryId, entry)
        }
      }
      catch (err) {
        if (saved.length === 0 || isUnconfirmed(err))
          throw err
        return end({ conflict: false, refusal: err })
      }
    }
    return end({ conflict: false })
  }

  /** A decided question, or `undefined` while it waits, and when nobody can say it. `remove` takes a decided one away. */
  async function decidedQuestion(requestId: string, remove?: () => void): Promise<MemoryRequestView | undefined> {
    const decided = ({ requests }: ListMemoryRequestsResponse) =>
      requests.find(view => view.requestId === requestId && view.request?.state !== MemoryRequestState.WAITING)
    try {
      return decided(await ask(
        workerId => workerMemory.listMemoryRequests(workerId, { includeDecided: true }),
        answer => decided(answer) && remove?.(),
      ))
    }
    catch (err) {
      log.debug('Failed to read a decided question', { err })
      return undefined
    }
  }

  /** Answer a question. The first answer of all devices counts. */
  async function decide(request: QuestionAnswer): Promise<DecidedQuestion> {
    const key = toJsonString(DecideMemoryRequestRequestSchema, create(DecideMemoryRequestRequestSchema, request))
    const changeId = unconfirmedAnswers.get(key) ?? generateId()
    const remove = () => update(prev => ({ requests: replaced(prev.requests, request.requestId, view => view.requestId, undefined) }))
    try {
      const answer = await change(workerId => workerMemory.decideMemoryRequest(workerId, { ...request, changeId }), remove)
      unconfirmedAnswers.delete(key)
      return { request: answer.request, byOther: false }
    }
    catch (err) {
      if (isUnconfirmed(err) || err instanceof NoAccountStoreError)
        unconfirmedAnswers.set(key, changeId)
      else
        unconfirmedAnswers.delete(key)
      const decided = refusalCode(err) === Code.Aborted
        ? await decidedQuestion(request.requestId, remove)
        : undefined
      if (!decided)
        throw err
      return { request: decided, byOther: true }
    }
  }

  // ---- Sums over every online machine ----

  /** Only the machine of an agent knows it, so a number of agents is a sum. */
  async function sumOverMachines(count: (workerId: string, signal: AbortSignal) => Promise<number>): Promise<number> {
    const signal = AbortSignal.timeout(SUM_LIMIT_MS)
    const counts = await Promise.allSettled([...untrack(accounts.levels).keys()].map(workerId => count(workerId, signal)))
    return counts.reduce((sum, result) => sum + (result.status === 'fulfilled'
      ? result.value
      : 0), 0)
  }

  onCleanup(onStorageAccountChange(() => {
    setSession(n => n + 1)
    unconfirmedAnswers.clear()
    reload.clear()
    retry.cancelAll()
    setContent(undefined)
    setFailure(undefined)
    setLostAt(undefined)
  }))
  onCleanup(() => {
    setSession(n => n + 1)
    reload.clear()
    retry.cancelAll()
  })

  /** An online machine knows where it stands before the source hears of it, so its own level counts. */
  const machines = createMemo((): readonly AccountStoreMachine[] => {
    const levels = accounts.levels()
    const ready = [...levels.values()].filter(level => level.status === AccountStoreStatus.READY)
    const head = ready.reduce((max, { position }) => position > max ? position : max, 0n)
    return known().machines.map((machine) => {
      const level = levels.get(machine.workerId)
      if (!level || machine.keyChanged)
        return machine
      const hasCopy = level.status === AccountStoreStatus.READY
      return { ...machine, hasCopy, upToDate: hasCopy && level.position === head }
    })
  })

  return {
    status,
    settings,
    /** The entries that are not deleted, the newest first. Reactive. */
    entries: () => known().entries,
    deleted: () => known().deleted,
    instructions: () => known().instructions,
    /** The deleted workspaces and roles of the deleted entries, with their last names. Reactive. */
    goneLevels: () => known().goneLevels,
    /** The repositories that the user linked, each group as a whole. Reactive. */
    repositoryGroups: () => known().repositoryGroups,
    roles: () => known().roles,
    /** The questions that wait for the user, also the snoozed ones. Reactive. */
    requests: () => known().requests,
    /** Active post-change notices for agent changes, including snoozed ones. Reactive. */
    notices: () => known().notices,
    /** Every machine that is registered. Reactive. */
    machines,
    /** The machine that answers now, or the one that answered last. Empty before any answer. Reactive. */
    workerId: () => accounts.source()?.workerId ?? known().workerId,
    /** Every Worker of the account, also the offline ones. Reactive. */
    workers: deps.workers,
    /** The last level of each online machine. Reactive. A new one can mean that `machines` changed. */
    levels: accounts.levels,
    /** Ask again which machine has which copy. Nothing else depends on it, so a failure keeps the last answer. */
    refreshMachines: async (): Promise<void> => {
      try {
        await ask(
          // The last answer that the source got from the Hub can be older than the copy of another machine.
          workerId => workerPrivate.getAccountStore(workerId, { refresh: true }),
          ({ machines }) => update(() => ({ machines })),
        )
      }
      catch (err) {
        log.debug('Failed to read the state of the machines', { err })
      }
    },
    /** The user saw every change up to this time. Reactive. */
    seenUntil: () => known().seenUntil,
    retry: () => {
      retry.cancelTimer('read')
      void reload.request('memory')
    },

    changeEntries,
    setInstructions: async (level: MemoryLevel, text: string, expectedChangeId: string, changeId = generateId()): Promise<void> => {
      await change(
        workerId => workerMemory.setMemoryInstructions(workerId, { level, text, expectedChangeId, changeId }),
        // A level without a text has no instructions.
        ({ instructions: saved }) => update(prev => ({
          instructions: replaced(prev.instructions, levelId(level), view => levelId(view.instructions?.level), saved?.instructions?.text
            ? saved
            : undefined),
        })),
      )
    },
    setSettings: async (next: Omit<MessageInitShape<typeof SetMemorySettingsRequestSchema>, '$typeName' | 'changeId'>, changeId = generateId()): Promise<void> => {
      await change(
        workerId => workerMemory.setMemorySettings(workerId, { ...next, changeId }),
        ({ state }) => update(() => ({ state })),
      )
    },
    /** Create a role with an empty `expectedChangeId`, or change the one that the user saw. */
    saveRole: async (roleId: string, role: RoleDraft, expectedChangeId: string, changeId = generateId()): Promise<void> => {
      await change(
        workerId => workerMemory.saveMemoryRole(workerId, { roleId, role, expectedChangeId, changeId }),
        ({ role: saved }) => update(prev => ({ roles: replaced(prev.roles, roleId, view => view.roleId, saved) })),
      )
    },
    deleteRole: async (roleId: string, expectedChangeId: string, changeId = generateId()): Promise<void> => {
      await change(
        workerId => workerMemory.deleteMemoryRole(workerId, { roleId, expectedChangeId, changeId }),
        () => update(prev => ({
          roles: replaced(prev.roles, roleId, view => view.roleId, undefined),
          notices: prev.notices.filter(v => !(v.notice?.target?.target.case === 'roleId' && v.notice.target.target.value === roleId)),
        })),
      )
    },
    restoreRole: async (
      roleId: string,
      opts?: { expectedChangeId?: string, restoreChangeId?: string, version?: number },
      changeId = generateId(),
    ): Promise<RestoreMemoryRoleResponse> => change(
      workerId => workerMemory.restoreMemoryRole(workerId, {
        roleId,
        expectedChangeId: opts?.expectedChangeId ?? '',
        restoreChangeId: opts?.restoreChangeId ?? '',
        version: opts?.version ?? 0,
        changeId,
      }),
      ({ role }) => role && update(prev => ({
        roles: replaced(prev.roles, roleId, view => view.roleId, role.deleted ? undefined : role),
      })),
    ),
    getNotice: (noticeId: string, signal?: AbortSignal): Promise<GetMemoryNoticeResponse> =>
      ask(workerId => workerMemory.getMemoryNotice(workerId, { noticeId }, signal && { signal })),
    listNoticeVersions: (noticeId: string, beforeVersion = 0, pageSize = 20, signal?: AbortSignal): Promise<ListMemoryNoticeVersionsResponse> =>
      ask(workerId => workerMemory.listMemoryNoticeVersions(workerId, { noticeId, beforeVersion, pageSize }, signal && { signal })),
    dismissNotice: async (noticeId: string, expectedChangeId = '', changeId = generateId()): Promise<void> => {
      await change(
        workerId => workerMemory.setMemoryNotice(workerId, {
          noticeId,
          expectedChangeId,
          action: { case: 'dismiss', value: {} },
          changeId,
        }),
        () => update(prev => ({ notices: replaced(prev.notices, noticeId, view => view.noticeId, undefined) })),
      )
    },
    snoozeNotice: async (noticeId: string, until: Date | undefined, expectedChangeId = '', changeId = generateId()): Promise<void> => {
      const snoozed = until && { snoozedUntil: timestampFromDate(until) }
      await change(
        workerId => workerMemory.setMemoryNotice(workerId, {
          noticeId,
          expectedChangeId,
          action: { case: 'snooze', value: snoozed ? { until: snoozed.snoozedUntil } : {} },
          changeId,
        }),
        resp => update(({ notices }) => ({
          notices: notices.map((view) => {
            if (view.noticeId !== noticeId || !view.notice)
              return view
            const { snoozedUntil: _, ...notice } = view.notice
            return {
              ...view,
              notice: { ...notice, ...snoozed },
              ...(resp.changeId ? { changeId: resp.changeId } : {}),
            }
          }),
        })),
      )
    },
    restoreNoticeTarget: async (
      noticeId: string,
      opts?: { expectedChangeId?: string, restoreChangeId?: string, version?: number },
      changeId = generateId(),
    ): Promise<RestoreMemoryNoticeTargetResponse> => change(
      workerId => workerMemory.restoreMemoryNoticeTarget(workerId, {
        noticeId,
        expectedChangeId: opts?.expectedChangeId ?? '',
        restoreChangeId: opts?.restoreChangeId ?? '',
        version: opts?.version ?? 0,
        changeId,
      }),
      resp => update(prev => ({
        notices: replaced(prev.notices, noticeId, view => view.noticeId, resp.notice),
      })),
    ),
    linkRepositories: async (keys: readonly string[], changeId = generateId()): Promise<void> => {
      await change(
        workerId => workerMemory.linkMemoryRepositories(workerId, {
          repositories: keys.map(value => ({ level: { case: 'repositoryKey', value } })),
          changeId,
        }),
        ({ repositoryKeys }) => update(prev => ({ repositoryGroups: regrouped(prev.repositoryGroups, repositoryKeys, repositoryKeys) })),
      )
    },
    unlinkRepository: async (key: string, changeId = generateId()): Promise<void> => {
      await change(
        workerId => workerMemory.unlinkMemoryRepository(workerId, { repository: { level: { case: 'repositoryKey', value: key } }, changeId }),
        () => update(({ repositoryGroups: groups }) => ({
          repositoryGroups: regrouped(groups, [key], groups.flatMap(({ repositoryKeys }) => (repositoryKeys.includes(key)
            ? repositoryKeys.filter(other => other !== key)
            : []))),
        })),
      )
    },
    decide,
    /** A question that does not wait any more, or `undefined` when no machine can say it. */
    endedQuestion: (requestId: string): Promise<MemoryRequestView | undefined> => decidedQuestion(requestId),
    /** Hide a question until a time. Without one, it shows again. */
    snooze: async (requestId: string, until: Date | undefined, changeId = generateId()): Promise<void> => {
      const snoozed = until && { snoozedUntil: timestampFromDate(until) }
      await change(
        workerId => workerMemory.snoozeMemoryRequest(workerId, { requestId, ...(snoozed && { until: snoozed.snoozedUntil }), changeId }),
        () => update(({ requests }) => ({
          requests: requests.map((view) => {
            if (view.requestId !== requestId || !view.request)
              return view
            const { snoozedUntil: _, ...request } = view.request
            // The snooze is a new version of the question, and an answer states the version that it belongs to.
            return { ...view, request: { ...request, ...snoozed }, changeId }
          }),
        })),
      )
    },
    /** The user closed the view. Nothing depends on the answer, so a failure costs only a mark. */
    markSeen: async (until: Date): Promise<void> => {
      const seen = untrack(known).seenUntil
      if (seen && until <= seen)
        return
      update(() => ({ seenUntil: until }))
      try {
        await change(workerId => workerMemory.markMemorySeen(workerId, { seenUntil: timestampFromDate(until) }))
      }
      catch (err) {
        log.debug('Failed to mark the shared memory as seen', { err })
      }
    },

    /** The versions of an entry, the newest first. */
    history: async (id: string): Promise<readonly MemoryEntryView[]> =>
      (await accounts.call(workerId => workerMemory.getMemoryEntry(workerId, { entryId: id, history: true }))).history,
    /** The memory as Markdown. Without a level, it is all of it. */
    export: async (levels: readonly MemoryLevel[] = []): Promise<string> =>
      (await accounts.call(workerId => workerMemory.exportMemory(workerId, { levels: [...levels] }))).markdown,
    /** The start values and changed-entry counts for Tidy Up Regularly, with the machine that answered. */
    tidyStatus: async (): Promise<{ workerId: string, response: GetMemoryTidyStatusResponse }> =>
      accounts.call(async workerId => ({ workerId, response: await workerMemory.getMemoryTidyStatus(workerId, {}) })),
    /** The programs that keep notes on a machine. */
    importPrograms: async (workerId: string): Promise<readonly MemoryProgram[]> =>
      (await accounts.callAt(workerId, at => workerMemory.listMemoryPrograms(at, {}))).programs,
    /** What an import can take. The notes of a program stand on one machine, and every machine can read a file. */
    importable: async (origin: ImportOrigin, workerId?: string): Promise<readonly ImportableMemory[]> =>
      (await ask(at => workerMemory.listImportableMemories(at, { origin: { origin } }), undefined, workerId)).items,
    /** Import what the user selected. It can take longer than a usual call, so it waits while the machine is connected. */
    importItems: (origin: ImportOrigin, selections: readonly ImportSelection[], workerId?: string, changeId = generateId()): Promise<ImportMemoriesResponse> =>
      change(at => workerMemory.importMemories(at, { changeId, origin: { origin }, selections: [...selections] }, { waitWhileConnected: true, retryUnavailable: false }), undefined, workerId),
    /** What an agent has. Only the machine of the agent knows it. */
    memoryOfAgent: (workerId: string, agentId: string, signal?: AbortSignal) =>
      accounts.callAt(workerId, at => workerMemory.listMemory(at, { agentId }, signal && { signal })),
    /** The roles of the user and of the repository of `directory`, as `workerId` sees them. */
    rolesOfFolder: (workerId: string, directory: string, signal?: AbortSignal): Promise<ListMemoryRolesResponse> =>
      accounts.callAt(workerId, at => workerMemory.listMemoryRoles(at, { directory }, signal && { signal })),

    /** How many running agents have read one of the entries. */
    runningReaders: (ids: ReadonlySet<string>): Promise<number> => sumOverMachines(async (workerId, signal) => {
      if (ids.size === 0)
        return 0
      const response = await workerMemory.listMemory(workerId, { includeDeleted: true, entryIds: [...ids] }, { signal })
      return response.runningReaders
    }),
    runningAgentsWithRole: (roleId: string): Promise<number> => sumOverMachines(async (workerId, signal) => {
      const { roles } = await workerMemory.listMemoryRoles(workerId, {}, { signal })
      return roles.find(view => view.roleId === roleId)?.runningAgents ?? 0
    }),
    /** How many running agents change their own memory at their next start. */
    agentsAtNextStart: (): Promise<number> => sumOverMachines(async (workerId, signal) =>
      (await workerMemory.getMemoryState(workerId, {}, { signal })).state?.agentsAtNextStart ?? 0),
  }
}

export type MemoryStore = ReturnType<typeof createMemoryStore>

const [provided, setProvided] = createSignal<MemoryStore>()

/** Make the store of the shell the one that `memory()` returns, until the owner ends. */
export function provideMemory(store: MemoryStore): void {
  setProvided(store)
  onCleanup(() => setProvided(prev => prev === store
    ? undefined
    : prev))
}

/** The store of the shell. Preferences and the dialogs render outside the shell, so this is no context. */
export const memory = provided
