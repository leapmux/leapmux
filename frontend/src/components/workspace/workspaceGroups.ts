/** The groups of the workspaces by the repository of their folders. */

import { compareNames } from '~/lib/fileSort'

/**
 * The repository of a folder that a tab or a pin works in. `null` is a folder outside of Git, which decides no group.
 * `undefined` is a folder that nobody knows, because its Worker is offline and this browser never saw it.
 */
export type FolderRepository = string | null | undefined

/** `repository:<key>` for one repository. The other groups hold the workspaces that have no single one. */
export type WorkspaceGroupKey = `repository:${string}` | 'several' | 'none' | 'unknown'

export interface WorkspaceGroup {
  key: WorkspaceGroupKey
  name: string
  workspaceIds: readonly string[]
}

export interface WorkspaceReorderScope {
  pinned: boolean
  archived: boolean
  group: WorkspaceGroupKey | undefined
  peers: readonly string[]
}

/** The displayed order at input and the live membership used to validate it. */
export interface WorkspaceRowDragData {
  sectionId: string
  /** The rows of its group, in the order that the user sees. Undefined for a row that stands in no group. */
  groupRows: () => readonly string[] | undefined
  scope: () => WorkspaceReorderScope | undefined
  liveGroup: (workspaceId: string) => WorkspaceGroupKey | undefined
}

export const REPOSITORY_GROUP_PREFIX = 'repository:'
const REPOSITORY = REPOSITORY_GROUP_PREFIX

/** Whether `event` is an unmodified `Alt+ArrowUp` or `Alt+ArrowDown` reorder shortcut. */
export function isReorderArrow(event: KeyboardEvent): boolean {
  return !event.defaultPrevented && !event.isComposing && event.altKey && !event.shiftKey && !event.ctrlKey && !event.metaKey
    && (event.key === 'ArrowUp' || event.key === 'ArrowDown')
}

/** The groups below the repositories, in their order. */
const OTHER_GROUPS = ['several', 'none', 'unknown'] as const satisfies readonly WorkspaceGroupKey[]
const OTHER_NAMES: Record<typeof OTHER_GROUPS[number], string> = {
  several: 'Several repositories',
  none: 'No repository',
  unknown: 'Repository not known',
}

/** The group of a workspace whose folders have these repositories. */
export function workspaceGroupKey(folders: readonly FolderRepository[]): WorkspaceGroupKey {
  const repositories = new Set(folders.filter(folder => typeof folder === 'string'))
  const [first] = repositories
  if (first !== undefined) {
    return repositories.size === 1
      ? `${REPOSITORY}${first}`
      : 'several'
  }
  return folders.includes(undefined)
    ? 'unknown'
    : 'none'
}

/**
 * Group workspaces. Each one appears once, and the order inside a group is the one of `workspaceIds`. The repositories
 * stand in the order of their names, so no group moves when an agent becomes active.
 */
export function groupWorkspaces(
  workspaceIds: readonly string[],
  keyOf: (workspaceId: string) => WorkspaceGroupKey,
  nameOf: (repository: string) => string,
): WorkspaceGroup[] {
  const members = new Map<WorkspaceGroupKey, string[]>()
  for (const id of workspaceIds) {
    const key = keyOf(id)
    const group = members.get(key)
    if (group)
      group.push(id)
    else
      members.set(key, [id])
  }
  const repositories = [...members.keys()]
    .filter(key => key.startsWith(REPOSITORY))
    .map(key => ({ key, name: nameOf(key.slice(REPOSITORY.length)) }))
    .sort((a, b) => compareNames(a.name, b.name) || (a.key < b.key ? -1 : 1))
  return [...repositories, ...OTHER_GROUPS.map(key => ({ key, name: OTHER_NAMES[key] }))]
    .flatMap(({ key, name }) => {
      const ids = members.get(key)
      return ids
        ? [{ key, name, workspaceIds: ids }]
        : []
    })
}

/**
 * Where a workspace lands after a drop on another row of its group: directly after the row above it, or directly before
 * the first other row at the top of the group. The rows of the other groups in between do not count. Undefined for a
 * drop outside of the group.
 */
export function anchorInGroup(rows: readonly string[], dragged: string, target: string): { anchorWorkspaceId: string, afterAnchor: boolean } | undefined {
  const from = rows.indexOf(dragged)
  const to = rows.indexOf(target)
  if (from < 0 || to < 0 || from === to)
    return undefined
  // A row that moves down takes the place after its target, and one that moves up the place before it.
  const above = from < to
    ? target
    : rows[to - 1]
  return above === undefined
    ? { anchorWorkspaceId: target, afterAnchor: false }
    : { anchorWorkspaceId: above, afterAnchor: true }
}
