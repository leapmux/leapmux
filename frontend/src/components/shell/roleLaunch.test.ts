import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentProvider, AvailableAgentProviderSchema, PermissionPresetKind, RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryRoleSchema, MemoryRoleViewSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { catalogWith } from '~/test-support/roles'
import { agentAtNumber, firstThatStarts, missingModel, roleDetail, roleOptions, rolePermissions } from './roleLaunch'

const { CLAUDE_CODE, CODEX, ANTIGRAVITY_CLI } = AgentProvider
const CATALOG = catalogWith(CLAUDE_CODE, { model: ['sonnet', 'opus'], effort: ['high'], permissionMode: ['default'] })
const CODEX_CATALOG = create(AvailableAgentProviderSchema, {
  provider: CODEX,
  optionGroups: [
    { id: 'model', label: 'Model', mutable: true, currentValue: 'gpt-6', defaultValue: 'gpt-6', options: [{ id: 'gpt-6', name: 'GPT-6' }] },
    { id: 'permissionMode', label: 'Approval', mutable: true, currentValue: 'on-request', defaultValue: 'on-request', options: [{ id: 'on-request', name: 'On Request' }, { id: 'never', name: 'Never' }] },
    { id: 'permission_profile', label: 'Permissions', mutable: true, currentValue: 'workspace', defaultValue: 'workspace', options: [{ id: 'workspace', name: 'Workspace' }, { id: 'full-access', name: 'Full Access' }] },
  ],
  permissionPresets: [
    { kind: PermissionPresetKind.SMART, options: { permissionMode: 'on-request', permission_profile: 'workspace' } },
    { kind: PermissionPresetKind.BYPASS, options: { permissionMode: 'never', permission_profile: 'full-access' } },
  ],
})

function roleWith(agent?: Parameters<typeof create<typeof RoleAgentSchema>>[1], name = 'x') {
  return create(MemoryRoleSchema, { name, agents: agent ? [create(RoleAgentSchema, agent)] : [] })
}

function multiRoleView(
  agents: Parameters<typeof create<typeof RoleAgentSchema>>[1][],
  allowedHere: boolean[] = agents.map(() => true),
) {
  return create(MemoryRoleViewSchema, {
    roleId: 'reviewer',
    role: create(MemoryRoleSchema, {
      name: 'Reviewer',
      agents: agents.map(agent => create(RoleAgentSchema, agent)),
    }),
    allowedHere,
  })
}

describe('roleOptions', () => {
  it.each<[string, ReturnType<typeof roleWith> | undefined, Record<string, string>]>([
    ['no role', undefined, {}],
    ['a role that sets nothing', roleWith(undefined), {}],
    ['each choice', roleWith({ provider: CLAUDE_CODE, model: 'opus', effort: 'high', permissions: { case: 'permissionMode', value: 'plan' } }), { model: 'opus', effort: 'high', permissionMode: 'plan' }],
    ['a preset', roleWith({ permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS } }), { permissionMode: 'bypass' }],
    ['a role of another agent', roleWith({ provider: CODEX, model: 'gpt-6', effort: 'high' }), {}],
  ])('has the options of %s', (_, given, options) => {
    expect(roleOptions(given, CLAUDE_CODE, CATALOG)).toEqual(options)
  })

  it('leaves a preset to the Worker while the machine did not list its options', () => {
    expect(roleOptions(roleWith({ effort: 'high', permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } }), CLAUDE_CODE, undefined)).toEqual({ effort: 'high' })
  })

  it('ignores a permission option in agent.options beside a preset', () => {
    const agent = create(RoleAgentSchema, {
      provider: CODEX,
      permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART },
      options: { permission_profile: 'full-access', service_tier: 'fast' },
    })
    expect(roleOptions(agent, CODEX, CODEX_CATALOG)).toEqual({
      service_tier: 'fast',
      permissionMode: 'on-request',
      permission_profile: 'workspace',
    })
  })
})

describe('rolePermissions', () => {
  it('counts an option that a permission preset sets so the launcher hides the preference', () => {
    const withProfile = create(RoleAgentSchema, {
      provider: CODEX,
      options: { permission_profile: 'full-access' },
    })
    const withNonPerm = create(RoleAgentSchema, {
      provider: CODEX,
      options: { service_tier: 'fast' },
    })
    expect(rolePermissions(withProfile, CODEX, CODEX_CATALOG)).toBeDefined()
    expect(rolePermissions(withNonPerm, CODEX, CODEX_CATALOG)).toBeUndefined()
  })
})

describe('firstThatStarts', () => {
  it('picks the first installed and allowed agent, skipping missing and disallowed ones', () => {
    const view = multiRoleView(
      [{ provider: CODEX, model: 'gpt-6' }, { provider: CLAUDE_CODE, model: 'opus' }, { provider: ANTIGRAVITY_CLI, model: 'gemini' }],
      [false, true, true],
    )
    expect(firstThatStarts(view, [CODEX, CLAUDE_CODE, ANTIGRAVITY_CLI])).toMatchObject({ number: 2, canStart: true, agent: { provider: CLAUDE_CODE } })
    expect(firstThatStarts(view, [CODEX, ANTIGRAVITY_CLI])).toMatchObject({ number: 3, canStart: true, agent: { provider: ANTIGRAVITY_CLI } })
  })

  it('treats every program as installed while the program list is not complete (undefined)', () => {
    const view = multiRoleView([{ provider: CODEX }, { provider: CLAUDE_CODE }], [true, true])
    expect(firstThatStarts(view, undefined)).toMatchObject({ number: 1, canStart: true, agent: { provider: CODEX } })
  })

  it('returns the first agent with its reason when none can start on this machine', () => {
    const notAllowed = multiRoleView([{ provider: CODEX }, { provider: CLAUDE_CODE }], [false, true])
    expect(firstThatStarts(notAllowed, [CODEX])).toMatchObject({ number: 1, canStart: false, reason: 'not_for_machine' })
    const notInstalled = multiRoleView([{ provider: CODEX }], [true])
    expect(firstThatStarts(notInstalled, [CLAUDE_CODE])).toMatchObject({ number: 1, canStart: false, reason: 'not_installed' })
  })

  it('narrows to the selected program, taking the second matching agent when the first is not for this machine', () => {
    const view = multiRoleView(
      [{ provider: CODEX, model: 'gpt-6-gpu' }, { provider: CODEX, model: 'gpt-6-cpu' }],
      [false, true],
    )
    expect(firstThatStarts(view, [CODEX], CODEX)).toMatchObject({ number: 2, canStart: true, agent: { model: 'gpt-6-cpu' } })
    expect(firstThatStarts(view, [CODEX, CLAUDE_CODE], CLAUDE_CODE)).toBeUndefined()
  })

  it('resolves an explicit 1-based agent number with agentAtNumber', () => {
    const view = multiRoleView([{ provider: CODEX }, { provider: CLAUDE_CODE }], [false, true])
    expect(agentAtNumber(view, 1, [CODEX, CLAUDE_CODE])).toMatchObject({ number: 1, canStart: false, reason: 'not_for_machine' })
    expect(agentAtNumber(view, 2, [CODEX, CLAUDE_CODE])).toMatchObject({ number: 2, canStart: true })
    expect(agentAtNumber(view, 3, [CODEX, CLAUDE_CODE])).toBeUndefined()
  })
})

describe('missingModel', () => {
  const wanted = (model: string, provider = CLAUDE_CODE) => roleWith({ provider, model })
  it.each<[string, string | undefined, string | undefined]>([
    ['a model that nobody offers', missingModel(wanted('opus-9'), CLAUDE_CODE, CATALOG, 'opus-9'), 'opus-9'],
    ['a model that the machine offers', missingModel(wanted('opus'), CLAUDE_CODE, CATALOG, 'opus'), undefined],
    ['the name of a model', missingModel(wanted('OPUS'), CLAUDE_CODE, CATALOG, 'OPUS'), undefined],
    ['another model that the user selected', missingModel(wanted('opus-9'), CLAUDE_CODE, CATALOG, 'sonnet'), undefined],
    ['another agent', missingModel(wanted('gpt-6', CODEX), CLAUDE_CODE, CATALOG, 'gpt-6'), undefined],
    ['a machine that listed no model yet', missingModel(wanted('opus-9'), CLAUDE_CODE, undefined, 'opus-9'), undefined],
    ['no role', missingModel(undefined, CLAUDE_CODE, CATALOG, 'opus'), undefined],
  ])('knows %s', (_, missing, expected) => {
    expect(missing).toBe(expected)
  })
})

describe('roleDetail', () => {
  it('has the names of the model and the effort, the agent, or the agent count for multi-agent roles', () => {
    expect(roleDetail(roleWith({ provider: CLAUDE_CODE, model: 'opus', effort: 'high' }), CATALOG)).toBe('Opus, High')
    expect(roleDetail(roleWith({ provider: CLAUDE_CODE, model: 'opus-9' }), CATALOG)).toBe('opus-9')
    expect(roleDetail(roleWith({ provider: CODEX }), undefined)).toBe('Codex')
    expect(roleDetail(roleWith(undefined, ''), undefined)).toBe('')
    expect(roleDetail(create(MemoryRoleSchema, {
      name: 'Reviewer',
      agents: [{ provider: CODEX }, { provider: CLAUDE_CODE }, { provider: ANTIGRAVITY_CLI }],
    }), CATALOG)).toBe('3 agents')
  })
})
