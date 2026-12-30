/**
 * A machine of the user with a shared memory, for the tests of the store and of the views.
 *
 * It keeps the versions of each entry, as a Worker does, and it knows no rule about who may change
 * what. A test mocks `~/api/workerRpc` with `memoryWorkerRpc`, and adds its machines to
 * `memoryMachines`.
 */

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AccountStoreMachineSchema } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { AvailableAgentProviderSchema, LaunchDefaults } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  ImportableMemorySchema,
  MemoryEntry,
  MemoryEntrySchema,
  MemoryEntryView,
  MemoryInstructionsView,
  MemoryLevel,
  MemoryNoticeDifference,
  MemoryNoticeEarlierVersion,
  MemoryNoticeSchema,
  MemoryNoticeView,
  MemoryNoticeViewSchema,
  MemoryProgramSchema,
  MemoryRequestView,
  MemoryRequestViewSchema,
  MemoryRoleSchema,
  MemoryRoleView,
} from '~/generated/proto/leapmux/v1/memory_pb'
import { create, equals } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { AccountStoreLevelSchema, AccountStoreStatus, GetAccountStoreResponseSchema, SetLaunchDefaultsResponseSchema } from '~/generated/proto/leapmux/v1/account_store_pb'
import { DefaultPermission, LaunchDefaultSchema, LaunchDefaultsSchema, ListAvailableProvidersResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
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
type Method = keyof typeof WorkerMemoryService.method | 'getAccountStore' | 'setLaunchDefaults'
/** An entry while the changes of one call work on it. */
interface EntryDraft { entry: MemoryEntry, deleted: boolean }

export class FakeMemoryWorker {
  status = AccountStoreStatus.READY
  position = 1n
  memoryPosition: bigint | undefined
  enabled = true
  agentsAtNextStart = 0
  launchDefaults = create(LaunchDefaultsSchema, {
    newTabs: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
    openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
    newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
  })

  launchDefaultsChangeId = ''

  readonly versions = new Map<string, MemoryEntryView[]>()
  readonly requests = new Map<string, MemoryRequestView>()
  readonly notices = new Map<string, MemoryNoticeView>()
  readonly noticeDetails = new Map<string, { earlierVersions: MemoryNoticeEarlierVersion[], totalDifferences: MemoryNoticeDifference[] }>()
  readonly roles = new Map<string, MemoryRoleView>()
  readonly deletedRoles = new Map<string, MemoryRoleView>()
  /** Repository roles and file metadata keyed by directory path, returned by `listMemoryRoles(directory)`. */
  readonly folderRoles = new Map<string, { roles: MemoryRoleView[], file?: pb.RoleFile }>()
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
  tidyStatus: MessageInitShape<typeof pb.GetMemoryTidyStatusResponseSchema> = { minChanges: 10 }
  tidyNext: MessageInitShape<typeof pb.NextMemoryTidyPageResponseSchema> = { text: '', finished: true }
  tidyCheck: MessageInitShape<typeof pb.CheckMemoryEntryResponseSchema> = { text: '' }
  seenUntil: Date | undefined
  /** Optional deduplicated reader count returned by `listMemory({ entryIds })`. */
  distinctRunningReaders: ((entryIds: ReadonlySet<string>) => number) | undefined
  /** Fails a call, or makes it wait. It runs before the call changes anything. */
  before: ((method: Method, request: unknown) => Promise<void> | void) | undefined
  /** Runs after the call changed something, so that a test can lose an answer. */
  after: ((method: Method, request: unknown) => Promise<void> | void) | undefined
  readonly calls: { method: Method, request: any }[] = []
  private changes = 0
  private readonly answered = new Map<string, unknown>()

  /** The time of the next change. */
  private nextTime() {
    return timestampFromDate(new Date(Date.UTC(2026, 11, 26, 12, 0, this.changes + 1)))
  }

  /** Write a version of an entry. */
  give(entryId: string, entry: EntryInit, view: ViewInit = {}): MemoryEntryView {
    const versions = this.versions.get(entryId) ?? []
    this.position++
    const changedAt = this.nextTime()
    this.changes++
    const next = create(pb.MemoryEntryViewSchema, {
      entryId,
      revision: BigInt(versions.length + 1),
      entry: { title: entryId, level: levels.user(), statedAt: changedAt, ...entry },
      changedBy: { actor: { case: 'user', value: {} } },
      changedAt,
      changeId: `${entryId}-${versions.length + 1}`,
      replacesChangeId: versions[0]?.changeId ?? '',
      ...view,
    })
    this.versions.set(entryId, [next, ...versions])
    return next
  }

  giveRole(roleId: string, role: MessageInitShape<typeof MemoryRoleSchema>, view: Partial<Pick<MemoryRoleView, 'entries' | 'runningAgents' | 'allowedHere' | 'onlyWorker'>> = {}): MemoryRoleView {
    this.position++
    const next = create(pb.MemoryRoleViewSchema, { roleId, role, changeId: `${roleId}-${++this.changes}`, ...view })
    this.roles.set(roleId, next)
    return next
  }

  /** Register repository roles (and/or a file fault) for `directory`. */
  giveRepositoryRoles(directory: string, file: MessageInitShape<typeof pb.RoleFileSchema>, roles: readonly MemoryRoleView[] = []): void {
    this.folderRoles.set(directory, {
      file: create(pb.RoleFileSchema, file),
      roles: [...roles],
    })
  }

  /** Write the instructions of a level. An empty text removes them. */
  giveInstructions(level: MemoryLevel, text: string): MemoryInstructionsView {
    this.position++
    const at = this.instructions.findIndex(view => sameLevel(view.instructions?.level, level))
    const next = create(pb.MemoryInstructionsViewSchema, { instructions: { level, text }, changeId: `instructions-${++this.changes}`, revision: 1n })
    this.instructions.splice(at < 0 ? this.instructions.length : at, at < 0 ? 0 : 1, ...(text === '' ? [] : [next]))
    return next
  }

  ask(requestId: string, request: MessageInitShape<typeof MemoryRequestViewSchema>['request'], view: Partial<Pick<MemoryRequestView, 'refusal' | 'present'>> = {}): MemoryRequestView {
    this.position++
    const next = create(pb.MemoryRequestViewSchema, { requestId, request: { state: pb.MemoryRequestState.WAITING, ...request }, changeId: `${requestId}-1`, ...view })
    this.requests.set(requestId, next)
    return next
  }

  giveNotice(
    noticeId: string,
    notice: MessageInitShape<typeof MemoryNoticeSchema>,
    view: Omit<MessageInitShape<typeof MemoryNoticeViewSchema>, '$typeName' | 'noticeId' | 'notice'> = {},
    detail: {
      earlierVersions?: readonly MessageInitShape<typeof pb.MemoryNoticeEarlierVersionSchema>[]
      totalDifferences?: readonly MessageInitShape<typeof pb.MemoryNoticeDifferenceSchema>[]
    } = {},
  ): MemoryNoticeView {
    this.position++
    const earlierVersions = (detail.earlierVersions ?? []).map(v => create(pb.MemoryNoticeEarlierVersionSchema, v))
    const totalDifferences = (detail.totalDifferences ?? []).map(d => create(pb.MemoryNoticeDifferenceSchema, d))
    const next = create(pb.MemoryNoticeViewSchema, {
      noticeId,
      revision: BigInt(++this.changes),
      changeId: `${noticeId}-${this.changes}`,
      notice,
      earlierVersions: view.earlierVersions ?? earlierVersions.length,
      ...view,
    })
    this.notices.set(noticeId, next)
    this.noticeDetails.set(noticeId, { earlierVersions, totalDifferences })
    return next
  }

  /** End a question without an answer, as the Worker does when nobody can allow it any more. */
  endQuestion(requestId: string, reason: string): void {
    const view = this.requests.get(requestId)!
    this.position++
    this.requests.set(requestId, {
      ...view,
      request: { ...view.request!, state: pb.MemoryRequestState.WITHDRAWN, endedReason: reason },
      refusal: `This question does not wait any more. ${reason}`,
    })
  }

  present(entryId: string): MemoryEntryView | undefined {
    return this.versions.get(entryId)?.[0]
  }

  level() {
    return create(AccountStoreLevelSchema, {
      status: this.status,
      position: this.position,
      memoryPosition: this.memoryPosition ?? this.position,
      launchDefaults: this.launchDefaults,
      launchDefaultsChangeId: this.launchDefaultsChangeId,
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
    return { enabled: this.enabled, agentsAtNextStart: this.agentsAtNextStart }
  }

  private mergeLaunchDefaults(patch: LaunchDefaults | undefined, changeId?: string): void {
    this.launchDefaults = create(LaunchDefaultsSchema, {
      newTabs: patch?.newTabs ?? this.launchDefaults.newTabs,
      openedByAgents: patch?.openedByAgents ?? this.launchDefaults.openedByAgents,
      newAutomations: patch?.newAutomations ?? this.launchDefaults.newAutomations,
    })
    if (changeId)
      this.launchDefaultsChangeId = changeId
  }

  private answer(method: Method, r: any): object {
    switch (method) {
      case 'getAccountStore':
        return create(GetAccountStoreResponseSchema, { level: this.level(), machines: this.machines })
      case 'setLaunchDefaults': {
        if (r.expectedChangeId !== undefined && r.expectedChangeId !== this.launchDefaultsChangeId)
          throw refused(Code.Aborted, 'Launch defaults changed after you looked at them.')
        this.mergeLaunchDefaults(r.defaults, r.changeId)
        this.position++
        return create(SetLaunchDefaultsResponseSchema, {
          defaults: this.launchDefaults,
          changeId: this.launchDefaultsChangeId,
        })
      }
      case 'getMemoryState':
        return create(pb.GetMemoryStateResponseSchema, { state: this.state() })
      case 'listMemory': {
        const requestedIds = Array.isArray(r.entryIds) && r.entryIds.length > 0 ? new Set<string>(r.entryIds) : undefined
        const entries = this.newestFirst().filter(view => (r.includeDeleted || !view.deleted) && (!requestedIds || requestedIds.has(view.entryId)))
        const runningReaders = requestedIds
          ? (this.distinctRunningReaders?.(requestedIds) ?? entries.reduce((sum, view) => sum + view.runningReaders, 0))
          : 0
        return create(pb.ListMemoryResponseSchema, {
          state: this.state(),
          entries,
          runningReaders,
          instructions: this.instructions,
          position: this.position,
          repositoryGroups: this.repositoryGroups.map(repositoryKeys => ({ repositoryKeys })),
          goneLevels: r.includeDeleted
            ? this.goneLevels
            : [],
          ...(this.seenUntil && { seenUntil: timestampFromDate(this.seenUntil) }),
        })
      }
      case 'getMemoryEntry':
        return create(pb.GetMemoryEntryResponseSchema, { entry: this.present(r.entryId), history: this.versions.get(r.entryId) ?? [] })
      case 'listMemoryRequests':
        return create(pb.ListMemoryRequestsResponseSchema, { requests: [...this.requests.values()].filter(view => r.includeDecided || view.request?.state === pb.MemoryRequestState.WAITING) })
      case 'listMemoryNotices':
        return create(pb.ListMemoryNoticesResponseSchema, { notices: [...this.notices.values()] })
      case 'getMemoryNotice': {
        const notice = this.notices.get(r.noticeId)
        if (!notice)
          throw refused(Code.NotFound, 'This notice does not exist.')
        const detail = this.noticeDetails.get(r.noticeId) ?? { earlierVersions: [], totalDifferences: [] }
        const sorted = [...detail.earlierVersions].toSorted((a, b) => b.number - a.number)
        const initial = sorted.length > 20 ? [...sorted.slice(0, 19), sorted.at(-1)!] : sorted
        return create(pb.GetMemoryNoticeResponseSchema, {
          notice,
          earlierVersions: initial,
          totalDifferences: detail.totalDifferences,
        })
      }
      case 'listMemoryNoticeVersions': {
        const notice = this.notices.get(r.noticeId)
        if (!notice)
          throw refused(Code.NotFound, 'This notice does not exist.')
        const detail = this.noticeDetails.get(r.noticeId) ?? { earlierVersions: [], totalDifferences: [] }
        const before = r.beforeVersion && r.beforeVersion > 0 ? r.beforeVersion : Number.POSITIVE_INFINITY
        const pageSize = Math.min(Math.max(r.pageSize || 20, 1), 100)
        const matching = detail.earlierVersions.filter(v => v.number < before).toSorted((a, b) => b.number - a.number)
        return create(pb.ListMemoryNoticeVersionsResponseSchema, {
          versions: matching.slice(0, pageSize),
          hasMore: matching.length > pageSize,
        })
      }
      case 'setMemoryNotice': {
        const view = this.notices.get(r.noticeId)
        if (!view)
          throw refused(Code.NotFound, 'This notice does not exist.')
        if (r.expectedChangeId && r.expectedChangeId !== view.changeId)
          throw refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.')
        this.position++
        if (r.action?.case === 'dismiss') {
          this.notices.delete(r.noticeId)
          this.noticeDetails.delete(r.noticeId)
          return create(pb.SetMemoryNoticeResponseSchema, {})
        }
        if (r.action?.case === 'snooze') {
          const prevUntil = view.notice?.snoozedUntil
          const nextUntil = r.action.value.until
          if ((prevUntil?.seconds ?? 0n) === (nextUntil?.seconds ?? 0n) && (prevUntil?.nanos ?? 0) === (nextUntil?.nanos ?? 0)) {
            return create(pb.SetMemoryNoticeResponseSchema, {})
          }
          const { snoozedUntil: _, ...notice } = view.notice!
          const nextChangeId = r.changeId || `${r.noticeId}-${++this.changes}`
          const next = create(pb.MemoryNoticeViewSchema, {
            ...view,
            revision: view.revision + 1n,
            changeId: nextChangeId,
            notice: create(pb.MemoryNoticeSchema, { ...notice, ...(nextUntil && { snoozedUntil: nextUntil }) } as any),
          })
          this.notices.set(r.noticeId, next)
          return create(pb.SetMemoryNoticeResponseSchema, { changeId: nextChangeId })
        }
        return create(pb.SetMemoryNoticeResponseSchema, {})
      }
      case 'restoreMemoryRole': {
        const existing = this.roles.get(r.roleId) ?? this.deletedRoles.get(r.roleId)
        if (!existing)
          throw refused(Code.NotFound, 'This role does not exist.')
        if (r.expectedChangeId && r.expectedChangeId !== existing.changeId)
          throw refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.')
        this.deletedRoles.delete(r.roleId)
        const restored = this.giveRole(r.roleId, existing.role ?? { name: r.roleId }, { entries: existing.entries, runningAgents: existing.runningAgents })
        return create(pb.RestoreMemoryRoleResponseSchema, { role: restored, restoredEntries: existing.entries, skippedEntries: 0 })
      }
      case 'restoreMemoryNoticeTarget': {
        const view = this.notices.get(r.noticeId)
        if (!view)
          throw refused(Code.NotFound, 'This notice does not exist.')
        if (r.expectedChangeId && r.expectedChangeId !== view.changeId)
          throw refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.')
        const detail = this.noticeDetails.get(r.noticeId)
        if ((detail?.earlierVersions.length ?? 0) === 0 && view.earlierVersions === 0)
          throw refused(Code.FailedPrecondition, 'This notice has no earlier version to restore.')
        this.position++
        this.notices.delete(r.noticeId)
        this.noticeDetails.delete(r.noticeId)
        return create(pb.RestoreMemoryNoticeTargetResponseSchema, {
          restoredEntries: view.notice?.kind === pb.MemoryNoticeKind.DELETED ? view.deletedEntries : 0,
          skippedEntries: 0,
        })
      }
      case 'listMemoryRoles': {
        const dir = typeof r?.directory === 'string' ? r.directory : ''
        const folder = dir ? this.folderRoles.get(dir) : undefined
        const roles = [
          ...this.roles.values(),
          ...(r?.includeDeleted ? [...this.deletedRoles.values()] : []),
          ...(folder?.roles ?? []),
        ]
        return create(pb.ListMemoryRolesResponseSchema, {
          roles,
          ...(folder?.file ? { file: folder.file } : {}),
        })
      }
      case 'exportMemory':
        return create(pb.ExportMemoryResponseSchema, { markdown: this.markdown })
      case 'changeMemoryEntries':
        return this.changeEntries(create(pb.ChangeMemoryEntriesRequestSchema, r))
      case 'setMemoryInstructions':
        return create(pb.SetMemoryInstructionsResponseSchema, { instructions: this.giveInstructions(create(pb.MemoryLevelSchema, r.level), r.text) })
      case 'setMemorySettings':
        this.enabled = r.enabled ?? this.enabled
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
          throw refused(Code.Aborted, view.refusal || 'Somebody already decided this question.')
        if (r.allow && view.refusal)
          throw refused(Code.Aborted, view.refusal)
        // As `checkSeen` of the Worker: only what the user saw counts, and a denial needs no version.
        if (r.allow && r.expectedChangeId && r.expectedChangeId !== view.changeId)
          throw refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.')
        view.request!.state = r.allow
          ? pb.MemoryRequestState.ALLOWED
          : pb.MemoryRequestState.DENIED
        this.position++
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
      case 'getMemoryTidyStatus':
        return create(pb.GetMemoryTidyStatusResponseSchema, this.tidyStatus)
      case 'nextMemoryTidyPage':
        return create(pb.NextMemoryTidyPageResponseSchema, this.tidyNext)
      case 'checkMemoryEntry':
        return create(pb.CheckMemoryEntryResponseSchema, this.tidyCheck)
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
          const next: MemoryEntry = { ...entry, title, text: text.case === 'fullText' ? text.value : entry.text, confirmed: true }
          if (!equals(pb.MemoryEntrySchema, entry, next))
            next.statedAt = this.nextTime()
          draft = !deleted
            ? { entry: next, deleted }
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
    workerPrivate: { getAccountStore: at('getAccountStore'), setLaunchDefaults: at('setLaunchDefaults') },
    workerAgent: { listAvailableProviders: async () => create(ListAvailableProvidersResponseSchema, { providers: providers() }) },
  }
}
