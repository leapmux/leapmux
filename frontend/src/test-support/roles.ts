import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ListMemoryRolesResponse, MemoryRoleView, RoleFileSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore, RoleDraft } from '~/stores/memory.store'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { AvailableAgentProviderSchema, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { ListMemoryRolesResponseSchema, MemoryRoleViewSchema, RoleFileSchema as RoleFileProtoSchema } from '~/generated/proto/leapmux/v1/memory_pb'

export function roleView(
  roleId: string,
  role: RoleDraft,
  extra: Partial<Pick<MemoryRoleView, 'entries' | 'runningAgents' | 'allowedHere' | 'onlyWorker'>> = {},
): MemoryRoleView {
  return create(MemoryRoleViewSchema, { roleId, role, ...extra })
}

export interface RoleStoreOptions {
  /** Source Worker ID reported by `store.workerId()`. */
  workerId?: string
  /** Optional custom responder for `rolesOfFolder(workerId, directory)`. */
  rolesOfFolder?: (workerId: string, directory: string, signal?: AbortSignal) => Promise<ListMemoryRolesResponse>
  /** Repository roles and file metadata returned by default `rolesOfFolder` keyed by directory. */
  folderRoles?: Readonly<Record<string, { roles?: readonly MemoryRoleView[], file?: MessageInitShape<typeof RoleFileSchema> }>>
}

/** A store that knows only roles and the switch, for the views that need nothing else of the memory. */
export function roleStore(first: readonly MemoryRoleView[], on = true, options: RoleStoreOptions = {}) {
  const [roles, setRoles] = createSignal(first)
  const [enabled, setEnabled] = createSignal(on)
  const defaultRolesOfFolder = (workerId: string, directory: string): Promise<ListMemoryRolesResponse> => {
    void workerId
    const entry = directory ? options.folderRoles?.[directory] : undefined
    return Promise.resolve(create(ListMemoryRolesResponseSchema, {
      roles: [...roles(), ...(entry?.roles ?? [])],
      ...(entry?.file ? { file: create(RoleFileProtoSchema, entry.file) } : {}),
    }))
  }
  const store = {
    roles,
    workerId: () => options.workerId ?? '',
    settings: () => ({ enabled: enabled() }),
    status: () => ({ kind: 'loaded' }),
    rolesOfFolder: options.rolesOfFolder ?? defaultRolesOfFolder,
  } as unknown as MemoryStore
  return { store, setRoles, setEnabled }
}

/** What a machine offers for a program with models, efforts, modes, and both presets. The first value of each group is the present one. */
export function catalogWith(provider: AgentProvider, groups: Record<string, string[]>) {
  return create(AvailableAgentProviderSchema, {
    provider,
    optionGroups: Object.entries(groups).map(([id, values]) => ({
      id,
      label: id,
      mutable: true,
      currentValue: values[0]!,
      defaultValue: values[0]!,
      options: values.map(value => ({ id: value, name: value[0]!.toUpperCase() + value.slice(1) })),
    })),
    permissionPresets: groups.permissionMode
      ? [
          { kind: PermissionPresetKind.SMART, options: { permissionMode: 'auto' } },
          { kind: PermissionPresetKind.BYPASS, options: { permissionMode: 'bypass' } },
        ]
      : [],
  })
}
