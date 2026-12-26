/**
 * A machine of the user with a shared memory, for the tests of the store and of the views.
 *
 * It keeps the versions of each entry, as a Worker does, and it knows no rule about who may change
 * what. A test mocks `~/api/workerRpc` with `memoryWorkerRpc`, and adds its machines to
 * `memoryMachines`.
 */

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AccountStoreMachineSchema } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { AvailableAgentProviderSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  ImportableMemorySchema,
  MemoryEntry,
  MemoryEntrySchema,
  MemoryEntryView,
  MemoryInstructionsView,
  MemoryLevel,
  MemoryProgramSchema,
  MemoryRequest,
  MemoryRequestView,
  MemoryRequestViewSchema,
  MemoryRoleSchema,
  MemoryRoleView,
} from '~/generated/proto/leapmux/v1/memory_pb'
import { create, equals } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { AccountStoreLevelSchema, AccountStoreStatus, GetAccountStoreResponseSchema } from '~/generated/proto/leapmux/v1/account_store_pb'
import { AgentProvider, ChangeActorSchema, ListAvailableProvidersResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import * as pb from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerMemoryService } from '~/generated/proto/leapmux/v1/memory_pb'
import { assertNever } from '~/lib/assertNever'
import { ChannelError } from '~/lib/channelError'

/** The levels of the tests. */
export const levels = {
  user: (): MemoryLevel => create(pb.MemoryLevelSchema, { level: { case: 'user', value: {} } }),
  repository: (key: string): MemoryLevel => create(pb.MemoryLevelSchema, { level: { case: 'repositoryKey', value: key } }),
  workspace: (id: string): MemoryLevel => create(pb.MemoryLevelSchema, { level: { case: 'workspaceId', value: id } }),
  role: (id: string): MemoryLevel => create(pb.MemoryLevelSchema, { level: { case: 'roleId', value: id } }),
}

/** What a Worker answers for a call that it refuses. */
export function refused(code: Code, message: string): ChannelError {
  return new ChannelError('rpc', message, { code })
}

type EntryInit = Omit<MessageInitShape<typeof MemoryEntrySchema>, '$typeName'>
type ViewInit = Omit<MessageInitShape<typeof pb.MemoryEntryViewSchema>, '$typeName' | 'entry' | 'entryId'>
interface ChangeInit extends Partial<Pick<MemoryRequest, 'reason' | 'askedAt' | 'snoozedUntil'>> {
  /** What the agent saw. Without it, the agent saw the present entry. */
  seen?: EntryInit
  outdated?: boolean
  agent?: Partial<{ provider: AgentProvider, title: string, workspaceId: string }>
}
type Method = keyof typeof WorkerMemoryService.method | 'getAccountStore'
/** An entry while the changes of one call work on it. */
interface EntryDraft { entry: MemoryEntry, deleted: boolean }

export class FakeMemoryWorker {
  status = AccountStoreStatus.READY
  position = 1n
  enabled = true
  mode = pb.MemoryMode.SMART
  agentsAtNextStart = 0
  readonly versions = new Map<string, MemoryEntryView[]>()
  readonly requests = new Map<string, MemoryRequestView>()
  readonly roles = new Map<string, MemoryRoleView>()
  readonly instructions: MemoryInstructionsView[] = []
  repositoryGroups: string[][] = []
  /** The last name of each deleted workspace and role. */
  goneLevels: { level: MemoryLevel, name: string }[] = []
  machines: MessageInitShape<typeof AccountStoreMachineSchema>[] = []
  programs: MessageInitShape<typeof MemoryProgramSchema>[] = []
  /** What an import can take, of every source. A saved item gets the state SAVED. */
  items: MessageInitShape<typeof ImportableMemorySchema>[] = []
  /** The items whose text changed between the list and the import. */
  changedItems: MessageInitShape<typeof ImportableMemorySchema>[] = []
  markdown = '<!-- leapmux-memory-export 1 -->\n'
  seenUntil: Date | undefined
  /** Fails a call, or makes it wait. It runs before the call changes anything. */
  before: ((method: Method, request: unknown) => Promise<void> | void) | undefined
  /** Runs after the call changed something, so that a test can lose an answer. */
  after: ((method: Method, request: unknown) => Promise<void> | void) | undefined
  readonly calls: { method: Method, request: any }[] = []
  private changes = 0
  private readonly answered = new Map<string, unknown>()

  /** Write a version of an entry. */
  give(entryId: string, entry: EntryInit, view: ViewInit = {}): MemoryEntryView {
    const versions = this.versions.get(entryId) ?? []
    this.position++
    const next = create(pb.MemoryEntryViewSchema, {
      entryId,
      revision: BigInt(versions.length + 1),
      entry: { title: entryId, level: levels.user(), ...entry },
      changedBy: { actor: { case: 'user', value: {} } },
      changedAt: timestampFromDate(new Date(Date.UTC(2026, 11, 26, 12, 0, ++this.changes))),
      changeId: `${entryId}-${versions.length + 1}`,
      replacesChangeId: versions[0]?.changeId ?? '',
      ...view,
    })
    this.versions.set(entryId, [next, ...versions])
    return next
  }

  giveRole(roleId: string, role: MessageInitShape<typeof MemoryRoleSchema>, view: Partial<Pick<MemoryRoleView, 'entries' | 'runningAgents'>> = {}): MemoryRoleView {
    this.position++
    const next = create(pb.MemoryRoleViewSchema, { roleId, role, changeId: `${roleId}-${++this.changes}`, ...view })
    this.roles.set(roleId, next)
    return next
  }

  /** Write the instructions of a level. An empty text removes them. */
  giveInstructions(level: MemoryLevel, text: string): MemoryInstructionsView {
    this.position++
    const at = this.instructions.findIndex(view => sameLevel(view.instructions?.level, level))
    const next = create(pb.MemoryInstructionsViewSchema, { instructions: { level, text }, changeId: `instructions-${++this.changes}`, revision: 1n })
    this.instructions.splice(at < 0 ? this.instructions.length : at, at < 0 ? 0 : 1, ...(text === '' ? [] : [next]))
    return next
  }

  ask(requestId: string, request: MessageInitShape<typeof MemoryRequestViewSchema>['request'], view: Partial<Pick<MemoryRequestView, 'outdated' | 'present' | 'proposed'>> = {}): MemoryRequestView {
    this.position++
    const next = create(pb.MemoryRequestViewSchema, { requestId, request: { state: pb.MemoryRequestState.WAITING, ...request }, changeId: `${requestId}-1`, ...view })
    this.requests.set(requestId, next)
    return next
  }

  /** Let an agent ask about an entry. `proposed` is the part that the change replaces. Without it, the agent wants to delete the entry. */
  askChange(requestId: string, entryId: string, proposed: EntryInit | undefined, { seen, outdated = false, agent = {}, ...request }: ChangeInit = {}): MemoryRequestView {
    const present = this.present(entryId)
    const draft = (entry: EntryInit) => create(pb.MemoryEntryDraftSchema, { title: entry.title ?? entryId, text: entry.text ?? '', level: entry.level ?? levels.user() })
    const before = seen ?? present?.entry
    const next = proposed && draft({ ...before, ...proposed })
    const change = create(pb.MemoryEntryChangeSchema, {
      entryId,
      change: !next
        ? { case: 'delete', value: {} }
        : before
          ? { case: 'edit', value: { text: { case: 'fullText', value: next.text } } }
          : { case: 'add', value: next },
    })
    const actor = create(ChangeActorSchema, { actor: { case: 'agent', value: { agentId: 'agent-1', provider: AgentProvider.CODEX, title: 'Token rotation', workspaceId: 'w1', ...agent } } })
    return this.ask(requestId, create(pb.MemoryRequestSchema, {
      question: { case: 'change', value: change },
      state: pb.MemoryRequestState.WAITING,
      askedBy: actor,
      askedAt: timestampFromDate(new Date(Date.UTC(2026, 11, 26, 11))),
      ...(before && { seen: draft(before) }),
      ...request,
    }), { outdated, ...(present && { present }), ...(next && { proposed: next }) })
  }

  present(entryId: string): MemoryEntryView | undefined {
    return this.versions.get(entryId)?.[0]
  }

  level() {
    return create(AccountStoreLevelSchema, {
      status: this.status,
      position: this.position,
      memoryPosition: this.position,
      waitingChanges: [...this.versions.values()].filter(([view]) => view!.waiting).length,
    })
  }

  requestsOf(method: Method): any[] {
    return this.calls.filter(call => call.method === method).map(call => call.request)
  }

  async call(method: Method, request: any): Promise<unknown> {
    this.calls.push({ method, request })
    await this.before?.(method, request)
    const changeId = request?.changeId as string | undefined
    let answer = changeId
      ? this.answered.get(changeId)
      : undefined
    if (answer === undefined) {
      answer = this.answer(method, request)
      if (changeId)
        this.answered.set(changeId, answer)
    }
    await this.after?.(method, request)
    return answer
  }

  private newestFirst(): MemoryEntryView[] {
    const age = (view: MemoryEntryView) => Number(view.changedAt?.seconds ?? 0n)
    return [...this.versions.values()].map(([view]) => view!).toSorted((a, b) => age(b) - age(a))
  }

  private state() {
    return { enabled: this.enabled, mode: this.mode, agentsAtNextStart: this.agentsAtNextStart }
  }

  private answer(method: Method, r: any): object {
    switch (method) {
      case 'getAccountStore':
        return create(GetAccountStoreResponseSchema, { level: this.level(), machines: this.machines })
      case 'getMemoryState':
        return create(pb.GetMemoryStateResponseSchema, { state: this.state() })
      case 'listMemory':
        return create(pb.ListMemoryResponseSchema, {
          state: this.state(),
          entries: this.newestFirst().filter(view => r.includeDeleted || !view.deleted),
          instructions: this.instructions,
          position: this.position,
          repositoryGroups: this.repositoryGroups.map(repositoryKeys => ({ repositoryKeys })),
          goneLevels: r.includeDeleted
            ? this.goneLevels
            : [],
          ...(this.seenUntil && { seenUntil: timestampFromDate(this.seenUntil) }),
        })
      case 'getMemoryEntry':
        return create(pb.GetMemoryEntryResponseSchema, { entry: this.present(r.entryId), history: this.versions.get(r.entryId) ?? [] })
      case 'listMemoryRequests':
        return create(pb.ListMemoryRequestsResponseSchema, { requests: [...this.requests.values()].filter(view => r.includeDecided || view.request?.state === pb.MemoryRequestState.WAITING) })
      case 'listMemoryRoles':
        return create(pb.ListMemoryRolesResponseSchema, { roles: [...this.roles.values()] })
      case 'exportMemory':
        return create(pb.ExportMemoryResponseSchema, { markdown: this.markdown })
      case 'changeMemoryEntries':
        return this.changeEntries(create(pb.ChangeMemoryEntriesRequestSchema, r))
      case 'setMemoryInstructions':
        return create(pb.SetMemoryInstructionsResponseSchema, { instructions: this.giveInstructions(create(pb.MemoryLevelSchema, r.level), r.text) })
      case 'setMemorySettings':
        this.enabled = r.enabled ?? this.enabled
        this.mode = r.mode ?? this.mode
        this.position++
        return create(pb.SetMemorySettingsResponseSchema, { state: this.state() })
      case 'markMemorySeen':
        this.seenUntil = new Date(Number(r.seenUntil.seconds) * 1000)
        this.position++
        return create(pb.MarkMemorySeenResponseSchema, {})
      case 'decideMemoryRequest': {
        const view = this.requests.get(r.requestId)
        if (!view)
          throw refused(Code.NotFound, 'This question does not exist.')
        if (view.request!.state !== pb.MemoryRequestState.WAITING)
          throw refused(Code.Aborted, 'Somebody already decided this question.')
        if (r.expectedChangeId && r.expectedChangeId !== view.changeId)
          throw refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.')
        view.request!.state = r.allow
          ? pb.MemoryRequestState.ALLOWED
          : pb.MemoryRequestState.DENIED
        this.position++
        const kept = view.present
        // As `allowElsewhere` of the Worker: the entry of another level stays, and the level gets a new entry.
        if (r.allow && r.level && kept && view.request!.question.case === 'change' && view.request!.question.value.change.case === 'edit') {
          const entryId = `new-${r.requestId}`
          view.request!.savedEntryId = entryId
          return create(pb.DecideMemoryRequestResponseSchema, {
            request: view,
            savedEntry: this.give(entryId, { title: kept.entry!.title, text: r.text ?? view.proposed!.text, level: r.level }),
          })
        }
        return create(pb.DecideMemoryRequestResponseSchema, { request: view })
      }
      case 'snoozeMemoryRequest': {
        const view = this.requests.get(r.requestId)!
        const { snoozedUntil: _, ...request } = view.request!
        // A new version of the question, so an answer to the one before is a conflict.
        this.requests.set(r.requestId, {
          ...view,
          request: create(pb.MemoryRequestSchema, { ...request, ...(r.until && { snoozedUntil: r.until }) } as any),
          changeId: r.changeId,
        })
        this.position++
        return create(pb.SnoozeMemoryRequestResponseSchema, {})
      }
      case 'saveMemoryRole': {
        const present = this.roles.get(r.roleId)
        if ((present?.changeId ?? '') !== r.expectedChangeId)
          throw refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.')
        return create(pb.SaveMemoryRoleResponseSchema, { role: this.giveRole(r.roleId, r.role, { entries: present?.entries ?? 0, runningAgents: present?.runningAgents ?? 0 }) })
      }
      case 'deleteMemoryRole':
        this.roles.delete(r.roleId)
        this.position++
        return create(pb.DeleteMemoryRoleResponseSchema, { deletedEntries: 0 })
      case 'linkMemoryRepositories':
        this.repositoryGroups = [...this.repositoryGroups, r.repositories.map((level: any) => level.level.value)]
        this.position++
        return create(pb.LinkMemoryRepositoriesResponseSchema, { repositoryKeys: this.repositoryGroups.at(-1)! })
      case 'unlinkMemoryRepository':
        this.repositoryGroups = this.repositoryGroups.map(group => group.filter(key => key !== r.repository.level.value)).filter(group => group.length > 1)
        this.position++
        return create(pb.UnlinkMemoryRepositoryResponseSchema, {})
      case 'listMemoryPrograms':
        return create(pb.ListMemoryProgramsResponseSchema, { programs: this.programs })
      case 'listImportableMemories':
        return create(pb.ListImportableMemoriesResponseSchema, { items: this.items })
      case 'importMemories': {
        const changed = new Set(this.changedItems.map(item => item.itemId))
        const saved = r.selections.filter((selection: any) => !changed.has(selection.itemId))
        const isEntry = (id: string) => this.items.find(item => item.itemId === id)?.other?.case === undefined
        this.items = this.items.map((item) => {
          if (changed.has(item.itemId))
            return this.changedItems.find(({ itemId }) => itemId === item.itemId)!
          return saved.some((selection: any) => selection.itemId === item.itemId)
            ? { ...item, state: pb.MemoryImportState.SAVED }
            : item
        })
        return create(pb.ImportMemoriesResponseSchema, {
          entries: saved.filter((selection: any) => isEntry(selection.itemId)).map((selection: any) => this.give(`imported-${selection.itemId}`, { title: selection.itemId, text: selection.text ?? '', level: selection.level })),
          others: saved.filter((selection: any) => !isEntry(selection.itemId)).length,
          changed: this.changedItems,
        })
      }
      case 'getMemoryIncorporationPrompt':
        return create(pb.GetMemoryIncorporationPromptResponseSchema, { prompt: `Write facts into AGENTS.md. --task task-of-${r.workingDir}`, taskId: `task-of-${r.workingDir}` })
      default:
        return assertNever(method)
    }
  }

  /** As a Worker does, the changes of one entry in one call make one version, and none when they change nothing. */
  private changeEntries(r: pb.ChangeMemoryEntriesRequest): pb.ChangeMemoryEntriesResponse {
    const ids = [...new Set(r.changes.map(({ entryId }) => entryId))]
    const drafts = ids.map(entryId => ({ entryId, next: this.applied(entryId, r.changes.filter(change => change.entryId === entryId)) }))
    const conflict = drafts.some(({ next }) => next === undefined)
      || r.changes.some(({ entryId, expectedChangeId }) => expectedChangeId && expectedChangeId !== this.present(entryId)?.changeId)
    if (!conflict) {
      for (const { entryId, next } of drafts)
        this.write(entryId, next!, r.changeId)
    }
    const outcome = conflict
      ? pb.MemoryChangeOutcome.CONFLICT
      : pb.MemoryChangeOutcome.SAVED
    return create(pb.ChangeMemoryEntriesResponseSchema, { results: r.changes.map(({ entryId }) => ({ outcome, entry: this.present(entryId) })) })
  }

  private write(entryId: string, next: EntryDraft, changeId: string): void {
    const present = this.present(entryId)
    if (present && present.deleted === next.deleted && (next.deleted || equals(pb.MemoryEntrySchema, present.entry!, next.entry)))
      return
    this.give(entryId, next.entry, {
      deleted: next.deleted,
      changeId,
      ...(present
        ? { runningReaders: present.runningReaders }
        : { waiting: this.status !== AccountStoreStatus.READY }),
    })
  }

  /** What an entry is after some changes. Undefined for a conflict. */
  private applied(entryId: string, changes: readonly pb.MemoryEntryChange[]): EntryDraft | undefined {
    const present = this.present(entryId)
    let draft: EntryDraft | undefined = present && { entry: present.entry!, deleted: present.deleted }
    for (const { change } of changes) {
      if (change.case === 'add') {
        draft = { entry: create(pb.MemoryEntrySchema, { ...withoutType(change.value), confirmed: true }), deleted: false }
        continue
      }
      if (!draft)
        throw refused(Code.NotFound, 'This entry does not exist.')
      const { entry, deleted }: EntryDraft = draft
      switch (change.case) {
        case 'edit': {
          const { title = entry.title, text } = change.value
          draft = !deleted
            ? { entry: { ...entry, title, text: text.case === 'fullText' ? text.value : entry.text, confirmed: true }, deleted }
            : undefined
          break
        }
        case 'moveTo':
          draft = !deleted
            ? { entry: { ...entry, level: change.value }, deleted }
            : undefined
          break
        case 'delete':
          draft = { entry, deleted: true }
          break
        case 'undo': {
          const before = this.versions.get(entryId)![1]
          // The undo of a new entry deletes it.
          draft = { entry: before?.entry ?? entry, deleted: before?.deleted ?? true }
          break
        }
        case 'restoreChangeId':
          draft = { entry: this.versions.get(entryId)!.find(v => v.changeId === change.value)?.entry ?? entry, deleted: false }
          break
        default:
          throw new Error(`The fake machine does not know the change ${change.case}.`)
      }
      if (!draft)
        return undefined
    }
    return draft
  }
}

function withoutType<T extends { $typeName: string }>({ $typeName: _, ...rest }: T): Omit<T, '$typeName'> {
  return rest
}

function sameLevel(a: MemoryLevel | undefined, b: MemoryLevel): boolean {
  return a?.level.case === b.level.case && (a?.level.case === 'user' || a?.level.value === b.level.value)
}

/** The machines that are online, by the Worker ID. */
export const memoryMachines = new Map<string, FakeMemoryWorker>()

export function memoryMachine(workerId: string): FakeMemoryWorker {
  const machine = new FakeMemoryWorker()
  memoryMachines.set(workerId, machine)
  return machine
}

/** What a test puts in the place of `~/api/workerRpc`. */
export function memoryWorkerRpc(providers: () => MessageInitShape<typeof AvailableAgentProviderSchema>[] = () => []) {
  const at = (method: Method) => async (workerId: string, request: unknown) => {
    const machine = memoryMachines.get(workerId)
    if (!machine)
      throw new ChannelError('transport', 'The machine did not answer within 10 seconds.')
    return machine.call(method, request)
  }
  return {
    workerMemory: Object.fromEntries(WorkerMemoryService.methods.map(({ localName }) => [localName, at(localName as Method)])),
    workerPrivate: { getAccountStore: at('getAccountStore') },
    workerAgent: { listAvailableProviders: async () => create(ListAvailableProvidersResponseSchema, { providers: providers() }) },
  }
}
