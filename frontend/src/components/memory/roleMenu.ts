import type { MemoryFolder } from './memoryShell'
import type { MemoryRoleView, RoleFile } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore } from '~/stores/memory.store'
import type { AgentTab, TabRoleMenu, TabRoleMenuGroup } from '~/stores/tab.types'
import { levelKey } from './levelKeys'
import { openMemory } from './memoryShell'

/** What a menu says for an agent without a role. */
export const NO_ROLE = 'No Role'

/** Prefix of every role read from `.leapmux/conf/roles.yaml`. */
export const REPOSITORY_ROLE_PREFIX = 'repository:'

/** Whether `roleId` identifies a role from a repository's `.leapmux/conf/roles.yaml`. */
export function isRepositoryRole(roleId: string): boolean {
  return roleId.startsWith(REPOSITORY_ROLE_PREFIX)
}

/** The name inside the ID of a role from a repository, or empty for any other ID. */
export function repositoryRoleName(roleId: string): string {
  return isRepositoryRole(roleId)
    ? roleId.slice(REPOSITORY_ROLE_PREFIX.length)
    : ''
}

/** The display name of a role from `roles`, or from a repository-role ID when the file no longer has it. */
export function roleDisplayName(roles: readonly MemoryRoleView[], roleId: string): string | undefined {
  if (!roleId)
    return undefined
  return roles.find(view => view.roleId === roleId)?.role?.name || repositoryRoleName(roleId) || undefined
}

/** The short name of a repository for a group header such as "Roles in payments-api". */
export function repositoryShortName(file: Pick<RoleFile, 'repository' | 'path'>): string {
  const repo = file.repository.trim()
  if (repo) {
    const cleaned = repo.replace(/^local:/, '').replace(/[\\/]+$/, '')
    const part = cleaned.split(/[\\/]/).at(-1)
    if (part)
      return part
  }
  const path = file.path.replace(/[\\/]\.leapmux[\\/]conf[\\/]roles\.yaml$/i, '').replace(/[\\/]+$/, '')
  return path.split(/[\\/]/).at(-1) || 'repository'
}

/** The heading of the repository-roles group, such as "Roles in payments-api". */
export function repositoryRolesGroupLabel(file: Pick<RoleFile, 'repository' | 'path'>): string {
  return `Roles in ${repositoryShortName(file)}`
}

/** Whether a view offers a role: while one exists, or while the shared memory is on. */
export function offersRoles(store: MemoryStore | undefined, extraRoles?: readonly MemoryRoleView[]): boolean {
  return store !== undefined && (store.roles().length > 0 || (extraRoles !== undefined && extraRoles.length > 0) || store.settings()?.enabled === true)
}

/** Open the memory view at the role `selected`, or at the first one. Without any role, it opens at the user. */
export function manageRoles(roles: readonly Pick<MemoryRoleView, 'roleId'>[], selected: string, folder?: MemoryFolder): void {
  const { roleId } = roles.find(role => role.roleId === selected) ?? roles[0] ?? {}
  openMemory({
    ...(roleId !== undefined && { level: levelKey('role', roleId) }),
    ...(folder !== undefined && { folder }),
  })
}

/** The submenu **Role** of an agent tab. Undefined while there is no role to give. */
export function roleMenuOf(store: MemoryStore, tab: AgentTab, onSelect: (roleId: string) => void): TabRoleMenu | undefined {
  const value = tab.roleId ?? ''
  if (!offersRoles(store) && !isRepositoryRole(value))
    return undefined
  const folder: MemoryFolder | undefined = tab.workerId && tab.workingDir && !tab.scratchId
    ? { workerId: tab.workerId, directory: tab.workingDir }
    : undefined
  const folderKey = folder ? `${folder.workerId}\0${folder.directory}` : undefined

  const loadRepositoryGroup = folder && typeof store.rolesOfFolder === 'function'
    ? async (signal: AbortSignal): Promise<TabRoleMenuGroup | undefined> => {
      const response = await store.rolesOfFolder(folder.workerId, folder.directory, signal)
      if (signal.aborted)
        return undefined
      const fromRepo = response.roles.filter(view => isRepositoryRole(view.roleId))
      if (!response.file || fromRepo.length === 0)
        return undefined
      return {
        label: repositoryRolesGroupLabel(response.file),
        roles: fromRepo.map(({ roleId, role }) => ({ id: roleId, name: role?.name ?? repositoryRoleName(roleId) })),
      }
    }
    : undefined

  return {
    value,
    roles: store.roles().map(({ roleId, role }) => ({ id: roleId, name: role?.name ?? '' })),
    folderKey,
    loadRepositoryGroup,
    onSelect,
    onManage: (repositoryGroup?: TabRoleMenuGroup) => manageRoles(
      [...store.roles(), ...(repositoryGroup?.roles.map(({ id }) => ({ roleId: id })) ?? [])],
      value,
      folder,
    ),
  }
}

/**
 * Whether nobody can give a role any more. A store that did not load does not know it.
 * A repository role never counts as deleted here: a fork with history copies the source,
 * and a fresh launch lets the Worker check `.leapmux/conf/roles.yaml`.
 */
export function isRoleGone(store: MemoryStore | undefined, roleId: string): boolean {
  if (isRepositoryRole(roleId))
    return false
  return store?.status().kind === 'loaded' && !store.roles().some(role => role.roleId === roleId)
}
