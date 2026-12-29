import type { LevelKey, LevelKind } from './levelKeys'
import type { ChangeActor } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore } from '~/stores/memory.store'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createMemo } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { isLocalRepoKey } from '~/components/workspace/branchKeys'
import { MemoryBranchState } from '~/generated/proto/leapmux/v1/memory_pb'
import { formatLongDay } from '~/lib/dateFormat'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { keyOfLevel, levelKey, levelParts, USER_LEVEL } from './levelKeys'
import { memoryShell } from './memoryShell'
import { isRepositoryRole, repositoryRoleName } from './roleMenu'

/** A level that the view shows or that an entry can move to. */
export interface LevelRow {
  key: LevelKey
  kind: LevelKind
  name: string
}

/** The level that the list at the left shows, with the number of its entries. */
export interface CountedLevel extends LevelRow {
  /** Undefined for a level that holds only instructions. */
  count: number | undefined
}

const KINDS: readonly LevelKind[] = ['user', 'repository', 'workspace', 'role']

/** The headers of the levels in the list and in the menus. The level of the user has none. */
export const LEVEL_GROUPS: Record<LevelKind, string | undefined> = {
  user: undefined,
  repository: 'Repositories',
  workspace: 'Workspaces',
  role: 'Roles',
}

/** The name of a machine, or the start of its ID while nobody knows the name. */
export function machineName(workerId: string): string {
  return workerInfoStore.getName(workerId) || workerId.slice(0, 8)
}

/** Several names as one phrase: "mac-mini or build-box". */
export function anyOf(names: readonly string[]): string {
  return new Intl.ListFormat('en', { type: 'disjunction' }).format(names)
}

/** "github.com/acme/app" without its host. */
function withoutHost(label: string): string {
  return label.split('/').slice(1).join('/') || label
}

const SHORT_COMMIT_LENGTH = 7

/** The branch from which the text of an entry comes. */
export interface EntryBranch {
  /** What the row of the entry says. Undefined when the branch is merged. */
  mark: string | undefined
  /** What a version in the history says, such as "on feat/oven at 0d9c3e1, merged since". */
  short: string
  /** `short`, with the reason why LeapMux calls a branch gone. It starts inside a sentence, and it ends one. */
  long: string
}

/** Undefined when nobody knows the branch. `now` decides whether a day needs its year. */
export function entryBranch({ entry, originState, originMissingSince }: MemoryEntryView, now: Date = new Date()): EntryBranch | undefined {
  const { branch = '', commit = '', defaultBranch = false } = entry?.origin ?? {}
  if (!branch && !commit)
    return undefined
  const short = commit.slice(0, SHORT_COMMIT_LENGTH)
  const place = branch
    ? `on ${branch} at ${short}`
    : `at commit ${short}`
  if (defaultBranch)
    return { mark: undefined, short: place, long: `${place}.` }
  const mark = branch
    ? `from ${branch}`
    : `from commit ${short}`
  switch (originState) {
    case MemoryBranchState.MERGED:
      return { mark: undefined, short: `${place}, merged since`, long: `${place}, merged since.` }
    case MemoryBranchState.GONE: {
      const date = originMissingSince && timestampDate(originMissingSince)
      const since = date
        ? ` since ${formatLongDay(date, { year: date.getFullYear() !== now.getFullYear() })}`
        : ''
      return {
        mark,
        short: `${place}, gone${since}`,
        long: `${place}. None of your machines has the branch${since}. LeapMux did not find its changes on the default branch.`,
      }
    }
    default:
      return { mark, short: `${place}, not merged yet`, long: `${place}, not merged yet.` }
  }
}

/** When and on which branch somebody wrote the text of an entry. Undefined when nobody knows the day. */
export function writtenText(view: MemoryEntryView): string | undefined {
  const statedAt = view.entry?.statedAt
  if (!statedAt)
    return undefined
  const day = formatLongDay(timestampDate(statedAt), { year: true })
  const branch = entryBranch(view)
  return branch
    ? `Written on ${day}, ${branch.long}`
    : `Written on ${day}.`
}

/** The names of the levels and of the actors, for every part of the view. */
export function createMemoryNames(store: MemoryStore) {
  const roles = createMemo(() => new Map(store.roles().map(({ roleId, role }) => [roleId, role?.name ?? ''])))
  const gone = createMemo(() => new Map(store.goneLevels().map(({ level, name }) => [keyOfLevel(level), name])))
  const labels = createMemo(() => new Map(memoryShell()?.repositories().map(({ key, label }) => [key, label])))

  /** How many entries each level holds. A level with instructions and without an entry has 0. */
  const counts = createMemo(() => {
    const byLevel = new Map<LevelKey, number>()
    const add = (key: LevelKey | undefined, entries: number) => key && byLevel.set(key, (byLevel.get(key) ?? 0) + entries)
    for (const { entry } of store.entries())
      add(keyOfLevel(entry?.level), 1)
    for (const { instructions } of store.instructions())
      add(keyOfLevel(instructions?.level), 0)
    // A linked repository shows also without an entry, so the user can separate it again.
    for (const { repositoryKeys } of store.repositoryGroups()) {
      for (const key of repositoryKeys)
        add(levelKey('repository', key), 0)
    }
    for (const id of roles().keys())
      add(levelKey('role', id), 0)
    return byLevel
  })

  /** How many repositories have a name when it lacks the host, because two hosts can have the same one. */
  const shortNames = createMemo(() => {
    const listed = [...counts().keys()].map(levelParts).filter(({ kind }) => kind === 'repository').map(({ id }) => id)
    const uses = new Map<string, number>()
    for (const key of new Set([...labels().keys(), ...listed])) {
      const name = withoutHost(labels().get(key) ?? key).toLowerCase()
      uses.set(name, (uses.get(name) ?? 0) + 1)
    }
    return uses
  })

  /** The whole name of a repository, with its host. */
  const repositoryLabel = (key: string) => labels().get(key) ?? (isLocalRepoKey(key)
    ? 'Repository without a remote'
    : key)

  const nameOf = (key: LevelKey): string => {
    const { kind, id } = levelParts(key)
    switch (kind) {
      case 'user':
        return 'You'
      case 'repository': {
        const label = repositoryLabel(id)
        if (isLocalRepoKey(id))
          return label
        const short = withoutHost(label)
        return (shortNames().get(short.toLowerCase()) ?? 0) > 1
          ? label
          : short
      }
      case 'workspace':
        return memoryShell()?.workspaceTitle(id) ?? (gone().get(key) || 'Deleted workspace')
      case 'role':
        return roles().get(id) ?? (repositoryRoleName(id) || (gone().get(key) || 'Deleted role'))
    }
  }

  /** Whether a level does not exist any more, so that nothing can return to it. */
  const isGone = (key: LevelKey): boolean => {
    const { kind, id } = levelParts(key)
    if (kind === 'role' && isRepositoryRole(id))
      return false
    if (gone().has(key))
      return true
    const shell = memoryShell()
    return kind === 'role'
      ? !roles().has(id)
      : kind === 'workspace' && shell !== undefined && shell.workspacesLoaded() && shell.workspaceTitle(id) === undefined
  }

  /** The last name of a level that is gone. Empty when nobody knows it. */
  const goneName = (key: LevelKey): string => gone().get(key) ?? ''

  const sorted = <T extends LevelRow>(rows: T[]): T[] => rows.sort((a, b) =>
    KINDS.indexOf(a.kind) - KINDS.indexOf(b.kind) || a.name.localeCompare(b.name) || (a.key < b.key ? -1 : 1))

  const row = (key: LevelKey): LevelRow => ({ key, kind: levelParts(key).kind, name: nameOf(key) })

  /** The user, and each level that holds something. `also` shows in any case. */
  const levels = (also: LevelKey | undefined): CountedLevel[] => {
    const keys = new Set<LevelKey>([USER_LEVEL, ...counts().keys(), ...(also ? [also] : [])])
    return sorted([...keys].map(key => ({
      ...row(key),
      // Without an entry, the level shows only its instructions or its role.
      count: counts().get(key) || (counts().has(key)
        ? undefined
        : 0),
    })))
  }

  /** Each level that an entry can move to, also one that holds nothing yet. */
  const targets = (except: LevelKey | undefined): LevelRow[] => {
    const shell = memoryShell()
    const keys = new Set<LevelKey>([
      USER_LEVEL,
      ...counts().keys(),
      ...[...labels().keys()].map(key => levelKey('repository', key)),
      ...(shell?.activeWorkspaces() ?? []).map(({ id }) => levelKey('workspace', id)),
    ])
    // Nothing can move to an archived or a deleted workspace.
    const open = new Set(shell?.activeWorkspaces().map(({ id }) => levelKey('workspace', id)))
    return sorted([...keys].filter(key => key !== except && (levelParts(key).kind !== 'workspace' || open.has(key))).map(row))
  }

  /** The repositories that the user declared to be the same as `key`, without it. */
  const linkedWith = (key: string): readonly string[] =>
    store.repositoryGroups().find(({ repositoryKeys }) => repositoryKeys.includes(key))?.repositoryKeys.filter(other => other !== key) ?? []

  /** What stands below the name of a level. */
  const aboutLevel = (key: LevelKey): string => {
    const { kind, id } = levelParts(key)
    switch (kind) {
      case 'user':
        return 'Every agent on every machine'
      case 'repository': {
        const linked = linkedWith(id).map(other => nameOf(levelKey('repository', other)))
        return [
          repositoryLabel(id),
          ...(linked.length > 0 ? [`the same repository as ${new Intl.ListFormat('en').format(linked)}`] : []),
          'every agent in this repository',
        ].join(' · ')
      }
      case 'workspace':
        return 'Every agent in this workspace'
      case 'role':
        return 'A role. You or an agent gives it to an agent.'
    }
  }

  /** Who made a change: "You", "Codex in Token store", or "Codex (Fix the retry)" when the workspace has no title here. */
  const actorName = (actor: ChangeActor | undefined): string => {
    if (actor?.actor.case !== 'agent')
      return 'You'
    const { provider, title, workspaceId } = actor.actor.value
    const label = agentProviderLabel(provider)
    const workspace = memoryShell()?.workspaceTitle(workspaceId)
    return workspace
      ? `${label} in ${workspace}`
      : title
        ? `${label} (${title})`
        : label
  }

  /** Where the present text of an entry comes from. */
  const sourceOf = ({ entry, changedBy, revision }: MemoryEntryView): string =>
    entry?.importedFrom && changedBy?.actor.case !== 'agent' && revision <= 1n
      ? `${agentProviderLabel(entry.importedFrom.program)}, imported by you`
      : actorName(changedBy)

  return { nameOf, repositoryLabel, aboutLevel, isGone, goneName, levels, targets, linkedWith, actorName, sourceOf }
}

export type MemoryNames = ReturnType<typeof createMemoryNames>
