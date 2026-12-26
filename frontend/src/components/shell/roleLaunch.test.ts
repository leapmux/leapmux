import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentProvider, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryRoleSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { catalogWith } from '~/test-support/roles'
import { missingModel, roleDetail, roleOptions } from './roleLaunch'

const { CLAUDE_CODE, CODEX } = AgentProvider
const CATALOG = catalogWith(CLAUDE_CODE, { model: ['sonnet', 'opus'], effort: ['high'], permissionMode: ['default'] })
const role = (init: Parameters<typeof create<typeof MemoryRoleSchema>>[1]) => create(MemoryRoleSchema, init)

describe('roleOptions', () => {
  it.each<[string, ReturnType<typeof role> | undefined, Record<string, string>]>([
    ['no role', undefined, {}],
    ['a role that sets nothing', role({ name: 'x' }), {}],
    ['each choice', role({ provider: CLAUDE_CODE, model: 'opus', effort: 'high', permissions: { case: 'permissionMode', value: 'plan' } }), { model: 'opus', effort: 'high', permissionMode: 'plan' }],
    ['a preset', role({ permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS } }), { permissionMode: 'bypass' }],
    ['a role of another agent', role({ provider: CODEX, model: 'gpt-6', effort: 'high' }), {}],
  ])('has the options of %s', (_, given, options) => {
    expect(roleOptions(given, CLAUDE_CODE, CATALOG)).toEqual(options)
  })

  it('leaves a preset to the Worker while the machine did not list its options', () => {
    expect(roleOptions(role({ effort: 'high', permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } }), CLAUDE_CODE, undefined)).toEqual({ effort: 'high' })
  })
})

describe('missingModel', () => {
  const wanted = (model: string, provider = CLAUDE_CODE) => role({ provider, model })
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
  it('has the names of the model and the effort, or else the agent', () => {
    expect(roleDetail(role({ provider: CLAUDE_CODE, model: 'opus', effort: 'high' }), CATALOG)).toBe('Opus, High')
    expect(roleDetail(role({ provider: CLAUDE_CODE, model: 'opus-9' }), CATALOG)).toBe('opus-9')
    expect(roleDetail(role({ provider: CODEX }), undefined)).toBe('Codex')
    expect(roleDetail(role({}), undefined)).toBe('')
  })
})
