/**
 * The repositories of the workspaces, as this browser knows them.
 *
 * Only a Worker knows the repository of a folder. So the browser remembers the last one of each tab and each pin, and a
 * workspace stays in its group while its Worker is offline. All of this runs only while the groups are on.
 */

import type { FolderRepository, WorkspaceGroupKey } from './workspaceGroups'
import type { ResolvedPin } from '~/stores/checkoutPins.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { createEffect, createMemo, untrack } from 'solid-js'
import { createAccountScopedSignal, createAccountScopedStringSet } from '~/lib/accountScopedSignal'
import { KEY_COLLAPSED_WORKSPACE_GROUPS, KEY_WORKSPACE_REPOSITORIES } from '~/lib/browserStorage'
import { capMapInsertionOrder } from '~/lib/mapLru'
import { basename } from '~/lib/paths'
import { registerTestResetHook } from '~/lib/testResetHooks'
import { repoGitView } from '~/stores/repoGit'
import { disambiguateTrailingSegments, isLocalRepoKey, repoIdentity, repoKeyAndLabel, shortRepoLabel, tabGitToplevelForKey } from './branchKeys'
import { workspaceGroupKey } from './workspaceGroups'
import { groupsByRepository } from './workspaceListState'
import { isPendingCandidateTab } from './workspaceTabTree.model'

/** How many tabs and pins the browser remembers. Those of the open workspaces always count. */
const MAX_REMEMBERED = 1000

interface Repository {
  key: string
  /** Its whole name, such as "github.com/acme/app". */
  label: string
}

/** What is known of the folder of a tab or a pin. `null` is a folder outside of Git. */
type Known = Repository | null

const NOTHING: ReadonlyMap<string, Known> = new Map()

function decode(raw: unknown): ReadonlyMap<string, Known> {
  if (!Array.isArray(raw))
    return NOTHING
  return new Map(raw.flatMap((row: unknown): [string, Known][] => {
    if (!Array.isArray(row) || !row.every((part): part is string => typeof part === 'string'))
      return []
    const [id, key, label] = row
    if (id === undefined)
      return []
    return [[id, key && label
      ? { key, label }
      : null]]
  }))
}

/** By the ID of the tab, of the pin, or of an Automation without a tab. */
const remembered = createAccountScopedSignal<ReadonlyMap<string, Known>>(NOTHING, {
  storageKey: KEY_WORKSPACE_REPOSITORIES,
  decode,
  encode: known => [...known].map(([id, repository]) => repository
    ? [id, repository.key, repository.label]
    : [id]),
})
const collapsed = createAccountScopedStringSet(KEY_COLLAPSED_WORKSPACE_GROUPS)

/** Whether the user closed a group. Reactive. */
export function isWorkspaceGroupCollapsed(key: WorkspaceGroupKey): boolean {
  return collapsed.has(key)
}

export function setWorkspaceGroupCollapsed(key: WorkspaceGroupKey, on: boolean): void {
  collapsed.setMany([key], on)
}

registerTestResetHook(() => {
  remembered.reset()
  collapsed.reset()
}, 'afterStorageAccount')

/** What the Worker of a tab says about its folder, or undefined while it says nothing. */
function repositoryOfTab(tab: Tab, store: RepoGitStore): Known | undefined {
  const git = repoGitView(tab, store)
  if (tabGitToplevelForKey(tab, store, git)) {
    // The tab knows its checkout before the state of the checkout arrives, and only this state has the repository. A
    // repository without a remote has no key there, and `repoKeyAndLabel` then takes its folder.
    return git.key && store.get(git.key)
      ? repoKeyAndLabel(tab, store, git)
      : undefined
  }
  return isPendingCandidateTab(tab)
    ? undefined
    : null
}

function repositoryOfPin(pin: ResolvedPin): Known | undefined {
  if (!pin.gitToplevel && !pin.repositoryKey) {
    return pin.state === 'ready'
      ? null
      : undefined
  }
  const root = pin.repoRoot || pin.gitToplevel || pin.path
  return repoIdentity({
    workerId: pin.workerId,
    repositoryKey: pin.repositoryKey,
    originUrl: pin.originUrl,
    root,
    name: pin.repoLabel || basename(root) || root,
  })
}

function repositoryOfAutomation(repositoryKey: string | null): Known | undefined {
  if (repositoryKey === null)
    return undefined
  return repositoryKey === ''
    ? null
    : { key: repositoryKey, label: isLocalRepoKey(repositoryKey) ? 'Repository without a remote' : repositoryKey }
}

export interface WorkspaceRepositoriesDeps {
  /** The workspaces that are not archived. */
  workspaceIds: () => readonly string[]
  tabsOf: (workspaceId: string) => readonly Tab[]
  pinsOf: (workspaceId: string) => readonly ResolvedPin[]
  /** Whether the workspace stands above the groups, in the list of the pinned ones. */
  isPinned: (workspaceId: string) => boolean
  repoGitStore: RepoGitStore
  /**
   * The repository of the Automation that has a workspace: its key, or an empty text outside of Git. Undefined for a workspace of the user, and
   * `null` while its machine did not say it.
   */
  automationRepository: (workspaceId: string) => { automationId: string, repositoryKey: string | null } | undefined
  /** The repositories that the user declared to be the same one, without `key`. */
  linkedWith: (key: string) => readonly string[]
}

export function createWorkspaceRepositories(deps: WorkspaceRepositoriesDeps) {
  /** What the Workers say now, for each tab and each pin of each workspace, and for an Automation without them. */
  const reported = createMemo(() => {
    const byWorkspace = new Map<string, Map<string, Known | undefined>>()
    if (!groupsByRepository())
      return byWorkspace
    for (const workspaceId of deps.workspaceIds()) {
      const folders = new Map([
        ...deps.tabsOf(workspaceId).map(tab => [tab.id, repositoryOfTab(tab, deps.repoGitStore)] as const),
        ...deps.pinsOf(workspaceId).map(pin => [pin.pinId, repositoryOfPin(pin)] as const),
      ])
      // Before its first run, the folder of an Automation decides.
      const automation = folders.size === 0 ? deps.automationRepository(workspaceId) : undefined
      if (automation)
        folders.set(automation.automationId, repositoryOfAutomation(automation.repositoryKey))
      byWorkspace.set(workspaceId, folders)
    }
    return byWorkspace
  })

  createEffect(() => {
    const now = [...reported().values()].flatMap(folders => [...folders])
    const before = untrack(remembered.get)
    const changed = now.filter(([id, repository]) => repository !== undefined
      && (!before.has(id) || before.get(id)?.key !== repository?.key || before.get(id)?.label !== repository?.label))
    if (changed.length === 0)
      return
    const next = new Map(before)
    for (const [id, repository] of changed) {
      next.delete(id)
      next.set(id, repository!)
    }
    remembered.set(capMapInsertionOrder(next, MAX_REMEMBERED, { protect: new Set(now.map(([id]) => id)) }))
  })

  /** Linked repositories count as one, under the first of their keys. */
  const canonical = (key: string) => [key, ...deps.linkedWith(key)].sort()[0]!

  /** The repositories of each workspace. A folder that no Worker knows now has the last known one. */
  const folders = createMemo(() => new Map([...reported()].map(([workspaceId, byId]) => [
    workspaceId,
    [...byId].map(([id, repository]): Known | undefined => repository === undefined
      ? remembered.get().get(id)
      : repository),
  ])))

  const groups = createMemo(() => new Map([...folders()].map(([workspaceId, known]) => [
    workspaceId,
    workspaceGroupKey(known.map((repository): FolderRepository => repository && canonical(repository.key))),
  ])))

  /** The shortest name of each repository. Two repositories with one name show their owner also. */
  const names = createMemo(() => {
    const labels = new Map<string, string>()
    for (const { key, label } of [...folders().values()].flat().filter(repository => repository != null)) {
      const id = canonical(key)
      // The name of the first key, or of the only one that a workspace uses.
      if (!labels.has(id) || key === id)
        labels.set(id, label)
    }
    const short = disambiguateTrailingSegments([...labels], {
      identity: ([key]) => key,
      format: ([, label], segments) => shortRepoLabel(label, segments),
      maxSegments: ([, label]) => label.split('/').filter(Boolean).length,
    })
    return new Map([...short].map(([[key], name]) => [key, name]))
  })
  const nameOf = (repository: string) => names().get(repository) ?? shortRepoLabel(repository)

  return {
    enabled: groupsByRepository,
    groupOf: (workspaceId: string): WorkspaceGroupKey => groups().get(workspaceId) ?? 'none',
    nameOf,
    /** What a search finds a workspace by, besides its title. Nothing while the groups are off. */
    searchableNames: (workspaceId: string): readonly string[] =>
      (folders().get(workspaceId) ?? []).flatMap(repository => repository ? [nameOf(canonical(repository.key))] : []),
    /** Whether the workspace has at least one tab, pin, or Automation whose repository is known. */
    hasResolvedFolders: (workspaceId: string): boolean => {
      const map = reported().get(workspaceId)
      return map !== undefined && map.size > 0 && [...map.values()].every(value => value !== undefined)
    },
    /** Open the group of a workspace, for each jump to it. A pinned workspace stands in no group. */
    reveal: (workspaceId: string): void => {
      const key = untrack(groups).get(workspaceId)
      if (key !== undefined && !untrack(() => deps.isPinned(workspaceId)))
        setWorkspaceGroupCollapsed(key, false)
    },
  }
}

export type WorkspaceRepositories = ReturnType<typeof createWorkspaceRepositories>
