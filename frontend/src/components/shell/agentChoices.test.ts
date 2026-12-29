import type { AgentChoices } from './agentChoices'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentProvider, AvailableAgentProviderSchema, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { choicesOf, effortOptions, modelLabel, offeredModel, permissionOptions, permissionsOf, withAgentAndModel } from './agentChoices'

const effort = (...ids: string[]) => ({ id: 'effort', label: 'Effort', mutable: true, options: ids.map(id => ({ id, name: id[0]!.toUpperCase() + id.slice(1) })) })
const claude = create(AvailableAgentProviderSchema, {
  provider: AgentProvider.CLAUDE_CODE,
  optionGroups: [
    { id: 'model', label: 'Model', mutable: true, currentValue: 'opus', options: [{ id: 'opus', name: 'Opus', subGroups: [effort('low', 'high')] }, { id: 'haiku', name: 'Haiku', subGroups: [effort('low')] }] },
    effort('low', 'high'),
    { id: 'permissionMode', label: 'Permission Mode', mutable: true, options: [{ id: 'default', name: 'Default' }, { id: 'auto', name: 'Auto' }] },
  ],
  permissionPresets: [{ kind: PermissionPresetKind.SMART, options: { permissionMode: 'auto' } }],
})
const codex = create(AvailableAgentProviderSchema, { provider: AgentProvider.CODEX })
const { CLAUDE_CODE, CODEX, UNSPECIFIED } = AgentProvider

function choices(values: Partial<AgentChoices>): AgentChoices {
  return { provider: CLAUDE_CODE, model: '', effort: '', permissions: '', ...values }
}

function texts(options: ReturnType<typeof effortOptions>): string[] {
  return options.map(({ label, tag }) => tag
    ? `${label} (${tag})`
    : label)
}

describe('the choices of an agent', () => {
  it('keeps a value that this machine does not offer', () => {
    const other = choices({ effort: 'max', permissions: 'mode:strict' })
    expect(texts(effortOptions(claude, other))).toEqual(['Not set', 'Low', 'High', 'max (unavailable)'])
    expect(texts(permissionOptions(claude, other))).toEqual(['Not set', 'Smart', 'Default', 'Auto', 'strict (unavailable)'])
    expect(texts(permissionOptions(claude, choices({ permissions: 'preset:bypass' })))).toEqual(['Not set', 'Smart', 'Bypass (unavailable)', 'Default', 'Auto'])
  })

  it('does not call a value unavailable before the machine listed its options', () => {
    const other = choices({ model: 'opus', effort: 'max', permissions: 'mode:strict' })
    for (const catalog of [undefined, codex]) {
      expect(texts(effortOptions(catalog, other))).toEqual(['Not set', 'max'])
      expect(texts(permissionOptions(catalog, other)).at(-1)).toBe('strict')
    }
  })

  it('offers the effort of the chosen model', () => {
    expect(texts(effortOptions(claude, choices({ model: 'haiku' })))).toEqual(['Not set', 'Low'])
    // The command line saves the name of a model.
    expect(texts(effortOptions(claude, choices({ model: 'HAIKU' })))).toEqual(['Not set', 'Low'])
  })

  it('offers only the presets without an agent', () => {
    expect(texts(permissionOptions(undefined, choices({ provider: UNSPECIFIED })))).toEqual(['Not set', 'Smart', 'Bypass'])
  })

  it('finds a model by its ID first, and then by its name in any case', () => {
    const models = [{ id: 'a', name: 'b' }, { id: 'b', name: 'c' }] as never
    expect(offeredModel(models, 'b')?.id).toBe('b')
    expect(offeredModel(models, 'C')?.id).toBe('b')
    expect(offeredModel(models, 'd')).toBeUndefined()
    expect([modelLabel(claude, 'opus'), modelLabel(claude, 'gpt-9'), modelLabel(undefined, 'opus')]).toEqual(['Opus', 'gpt-9', 'opus'])
  })

  it('reads and writes the permissions', () => {
    for (const permissions of [
      { case: undefined },
      { case: 'permissionMode' as const, value: 'auto' },
      { case: 'permissionPreset' as const, value: PermissionPresetKind.BYPASS },
    ])
      expect(permissionsOf(choicesOf({ provider: UNSPECIFIED, model: '', effort: '', permissions }).permissions)).toEqual(permissions)
    expect(choicesOf(undefined)).toEqual(choices({ provider: UNSPECIFIED }))
  })
})

describe('withAgentAndModel', () => {
  const full = choices({ model: 'opus', effort: 'high', permissions: 'mode:auto' })

  it.each([
    ['another agent clears the model, the effort, and the mode', full, codex, CODEX, '', choices({ provider: CODEX })],
    ['another agent keeps Smart', { ...full, permissions: 'preset:smart' }, codex, CODEX, 'gpt-6', choices({ provider: CODEX, model: 'gpt-6', permissions: 'preset:smart' })],
    ['no agent keeps Bypass', { ...full, permissions: 'preset:bypass' }, undefined, UNSPECIFIED, '', choices({ provider: UNSPECIFIED, permissions: 'preset:bypass' })],
    ['another model drops an effort that it does not offer', full, claude, CLAUDE_CODE, 'haiku', choices({ model: 'haiku', permissions: 'mode:auto' })],
    ['another model keeps an effort that it offers', { ...full, effort: 'low' }, claude, CLAUDE_CODE, 'haiku', choices({ model: 'haiku', effort: 'low', permissions: 'mode:auto' })],
    ['no model keeps an effort of the agent', full, claude, CLAUDE_CODE, '', choices({ effort: 'high', permissions: 'mode:auto' })],
  ])('%s', (_, before, catalog, provider, model, after) => {
    expect(withAgentAndModel(before, catalog, provider, model)).toEqual(after)
  })

  it('changes nothing for the same agent and model, also when the effort is unavailable', () => {
    const unavailable = { ...full, effort: 'max' }
    expect(withAgentAndModel(unavailable, claude, CLAUDE_CODE, 'opus')).toBe(unavailable)
  })
})
