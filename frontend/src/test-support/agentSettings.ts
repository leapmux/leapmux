import type { AgentSettingsSnapshot } from '~/lib/completion/agentSettings'
import { create } from '@bufbuild/protobuf'
import { AgentProvider, AvailableOptionGroupSchema } from '~/generated/proto/leapmux/v1/agent_pb'

type GroupInit = NonNullable<Parameters<typeof create<typeof AvailableOptionGroupSchema>>[1]>

export function settingGroup(init: GroupInit) {
  return create(AvailableOptionGroupSchema, { mutable: true, ...init })
}

/** A Claude Code agent with a model, an effort, and a permission mode that also holds Plan Mode. */
export function claudeSettings(fields: Partial<AgentSettingsSnapshot> = {}): AgentSettingsSnapshot {
  return {
    targetId: 'agent:claude',
    provider: AgentProvider.CLAUDE_CODE,
    optionGroups: [
      settingGroup({
        id: 'model',
        label: 'Model',
        currentValue: 'sonnet',
        order: 1,
        options: [
          { id: 'sonnet', name: 'Claude Sonnet 5.6' },
          { id: 'opus', name: 'Claude Opus 5.6', description: 'Best for difficult work', clears: [{ groupId: 'effort', value: 'high' }] },
        ],
      }),
      settingGroup({
        id: 'effort',
        label: 'Effort',
        currentValue: 'high',
        order: 2,
        options: [{ id: 'high', name: 'High' }, { id: 'xhigh', name: 'Extra High' }],
      }),
      settingGroup({
        id: 'permissionMode',
        label: 'Permission Mode',
        currentValue: 'acceptEdits',
        order: 3,
        options: [
          { id: 'default', name: 'Default' },
          { id: 'acceptEdits', name: 'Accept Edits' },
          { id: 'plan', name: 'Plan' },
          { id: 'auto', name: 'Auto' },
          { id: 'bypassPermissions', name: 'Skip All Checks' },
        ],
      }),
    ],
    optionValues: {},
    permissionPresets: {
      smart: { sets: { permissionMode: 'auto' } },
      bypass: { sets: { permissionMode: 'bypassPermissions' } },
    },
    applySetting: () => {},
    ...fields,
  }
}
