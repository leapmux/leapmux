import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore, RoleDraft } from '~/stores/memory.store'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { AvailableAgentProviderSchema, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryRoleViewSchema } from '~/generated/proto/leapmux/v1/memory_pb'

export function roleView(roleId: string, role: RoleDraft): MemoryRoleView {
  return create(MemoryRoleViewSchema, { roleId, role })
}

/** A store that knows only roles and the switch, for the views that need nothing else of the memory. */
export function roleStore(first: readonly MemoryRoleView[], on = true) {
  const [roles, setRoles] = createSignal(first)
  const [enabled, setEnabled] = createSignal(on)
  const store = {
    roles,
    settings: () => ({ enabled: enabled() }),
    status: () => ({ kind: 'loaded' }),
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
