import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore } from '~/stores/memory.store'
import type { AgentTab, TabRoleMenu } from '~/stores/tab.types'
import { levelKey } from './levelKeys'
import { openMemory } from './memoryShell'

/** What a menu says for an agent without a role. */
export const NO_ROLE = 'No Role'

/** Whether a view offers a role: while one exists, or while the shared memory is on. */
export function offersRoles(store: MemoryStore | undefined): boolean {
  return store !== undefined && (store.roles().length > 0 || store.settings()?.enabled === true)
}

/** Open the memory view at the role `selected`, or at the first one. Without any role, it opens at the user. */
export function manageRoles(roles: readonly MemoryRoleView[], selected: string): void {
  const { roleId } = roles.find(role => role.roleId === selected) ?? roles[0] ?? {}
  openMemory(roleId === undefined ? {} : { level: levelKey('role', roleId) })
}

/** The submenu **Role** of an agent tab. Undefined while there is no role to give. */
export function roleMenuOf(store: MemoryStore, tab: AgentTab, onSelect: (roleId: string) => void): TabRoleMenu | undefined {
  if (!offersRoles(store))
    return undefined
  const value = tab.roleId ?? ''
  return {
    value,
    roles: store.roles().map(({ roleId, role }) => ({ id: roleId, name: role?.name ?? '' })),
    onSelect,
    onManage: () => manageRoles(store.roles(), value),
  }
}

/** Whether nobody can give a role any more. A store that did not load does not know it. */
export function isRoleGone(store: MemoryStore | undefined, roleId: string): boolean {
  return store?.status().kind === 'loaded' && !store.roles().some(role => role.roleId === roleId)
}
