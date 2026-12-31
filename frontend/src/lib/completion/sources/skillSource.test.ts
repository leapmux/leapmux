import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  ListAgentCommandsResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import {
  invalidateAgentCommandsCache,
  isLeapMuxBtwCommand,
  resetSkillSourceCacheForTests,
  resolveSkillCompletions,
} from './skillSource'

describe('skillSource', () => {
  afterEach(() => {
    resetSkillSourceCacheForTests()
  })

  it('synthesizes LeapMux /btw for live agents with supportsSideQuestion and allowClientBuiltins, omitting it on drafts or non-message mode', async () => {
    const rpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'btw',
          description: 'Backend shadow',
          kind: AgentCommandKind.COMMAND,
          source: AgentCommandSource.BUILTIN,
          leadingText: '/btw ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
        create(AgentCommandSchema, {
          name: 'review',
          description: 'Review diff',
          argumentHint: '[branch]',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          sourceLabel: 'Project',
          leadingText: '/review ',
          inlineText: '$review ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
        create(AgentCommandSchema, {
          name: 'untrusted',
          description: 'Needs trust',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/untrusted ',
          availability: AgentCommandAvailability.TRUST_REQUIRED,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/', '$'],
      revision: 1n,
    }))
    resetSkillSourceCacheForTests(rpc)

    const liveRes = await resolveSkillCompletions(
      { trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 },
      { workerId: 'wk_1', agentId: 'ag_1', supportsSideQuestion: true, allowClientBuiltins: true },
    )
    const btwItem = liveRes.items.find(i => i.label === '/btw')
    expect(btwItem).toBeDefined()
    expect(isLeapMuxBtwCommand(btwItem?.command)).toBe(true)
    expect(btwItem?.command?.fastPathBuiltin).toBe(false)
    expect(btwItem?.badge).toBe('LeapMux')
    expect(liveRes.items.filter(i => i.label === '/btw')).toHaveLength(1)

    const untrustedItem = liveRes.items.find(i => i.label === '/untrusted')
    expect(untrustedItem?.disabled).toBe(true)

    // Omitted in queue-edit/control mode (`allowClientBuiltins: false`).
    const nonBuiltinRes = await resolveSkillCompletions(
      { trigger: 'skill', prefix: '/', query: 'btw', from: 0, to: 4 },
      { workerId: 'wk_1', agentId: 'ag_1', supportsSideQuestion: true, allowClientBuiltins: false },
    )
    expect(nonBuiltinRes.items.some(i => isLeapMuxBtwCommand(i.command))).toBe(false)

    // Draft target shows predicted footer status note and omits /btw.
    rpc.mockResolvedValueOnce(create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'review',
          description: 'Review diff',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/review ',
          inlineText: '$review ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.PREDICTED,
      triggerPrefixes: ['/', '$'],
      revision: 0n,
    }))
    const draftRes = await resolveSkillCompletions(
      { trigger: 'skill', prefix: '$', query: 'rev', from: 0, to: 4 },
      { workerId: 'wk_1', provider: AgentProvider.CODEX, workingDir: '/repo', isDraft: true, supportsSideQuestion: true, allowClientBuiltins: true },
    )
    expect(draftRes.statusNote).toBe('More skills may appear after launch')
    expect(draftRes.items.map(i => i.insertText)).toEqual(['$review '])
    expect(draftRes.items.some(i => isLeapMuxBtwCommand(i.command))).toBe(false)
  })

  it('invalidates cached catalogs by agentId and worker-wide when agentId is empty', async () => {
    const rpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
      commands: [],
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    resetSkillSourceCacheForTests(rpc)

    await resolveSkillCompletions({ trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 }, { workerId: 'wk_1', agentId: 'ag_1' })
    await resolveSkillCompletions({ trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 }, { workerId: 'wk_1', agentId: 'ag_1' })
    expect(rpc).toHaveBeenCalledTimes(1)

    invalidateAgentCommandsCache('wk_1', 'ag_1')
    await resolveSkillCompletions({ trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 }, { workerId: 'wk_1', agentId: 'ag_1' })
    expect(rpc).toHaveBeenCalledTimes(2)

    invalidateAgentCommandsCache('wk_1', '')
    await resolveSkillCompletions({ trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 }, { workerId: 'wk_1', agentId: 'ag_1' })
    expect(rpc).toHaveBeenCalledTimes(3)
  })
})
