import type { ListAgentCommandsResponse } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  ListAgentCommandsResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { claudeSettings, settingGroup } from '~/test-support/agentSettings'
import { deferred } from '~/test-support/async'
import {
  getCachedTriggerPrefixes,
  invalidateAgentCommandsCache,
  isLeapMuxBtwCommand,
  loadAgentCommands,
  peekCachedAgentCommands,
  resetSkillSourceCacheForTests,
  resolveSettingOptions,
  resolveSkillCompletions,
} from './skillSource'
import '~/components/chat/providers'

describe('skillSource', () => {
  afterEach(() => {
    resetSkillSourceCacheForTests()
  })

  it('offers /emoji only to picker hosts and leaves provider collisions intact', async () => {
    const match = { trigger: 'skill', prefix: '/', query: 'emoji', from: 0, to: 6 } as const
    const target = { workerId: 'worker', agentId: 'agent', supportsCharacterPicker: true }
    resetSkillSourceCacheForTests(async () => create(ListAgentCommandsResponseSchema))
    for (const host of [target, { ...target, agentId: undefined, isDraft: true, provider: AgentProvider.CODEX }]) {
      const results = await resolveSkillCompletions(match, host)
      expect(results.items).toMatchObject([{
        label: '/emoji',
        badge: 'LeapMux',
        detail: 'Open the visual emoji picker',
        insertText: '',
      }])
      expect((await resolveSkillCompletions({ ...match, prefix: '$' }, host)).items).toEqual([])
      expect((await resolveSkillCompletions(match, { ...host, supportsCharacterPicker: false })).items).toEqual([])
      expect(peekCachedAgentCommands(host)?.commands).toEqual([])
    }

    resetSkillSourceCacheForTests(async () => create(ListAgentCommandsResponseSchema, {
      commands: [create(AgentCommandSchema, {
        name: 'Emoji',
        leadingText: '/Emoji ',
        source: AgentCommandSource.PROJECT,
        userInvocable: true,
      })],
    }))
    expect((await resolveSkillCompletions(match, target)).items).toMatchObject([{ label: '/Emoji', insertText: '/Emoji ', badge: 'Project' }])
    const unicode = { ...match, query: 'unicode', to: 8 }
    expect((await resolveSkillCompletions(unicode, target)).items).toMatchObject([{
      label: '/unicode',
      badge: 'LeapMux',
      pickerMode: 'unicode',
      insertText: '',
      detail: 'Open the visual Unicode character picker',
    }])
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

  it('preserves root order, expires old predictions and clears on account changes', async () => {
    const rpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, { origin: AgentCommandOrigin.PREDICTED }))
    resetSkillSourceCacheForTests(rpc)
    const target = { workerId: 'wk', provider: AgentProvider.CODEX, additionalDirs: ['/a', '/b'] }
    const now = vi.spyOn(Date, 'now').mockReturnValue(1000)
    try {
      expect.soft(getCachedTriggerPrefixes(target)).toContain('$')
      await loadAgentCommands(target)
      await loadAgentCommands({ ...target, additionalDirs: ['/b', '/a'] })
      expect.soft(rpc).toHaveBeenCalledTimes(2)
      now.mockReturnValue(61_000)
      expect.soft(peekCachedAgentCommands(target)).toBeUndefined()
      await loadAgentCommands(target)
      setStorageAccountForTests('another-user')
      expect(peekCachedAgentCommands(target)).toBeUndefined()
    }
    finally {
      now.mockRestore()
    }
  })

  it('uses a Worker draft when no agent is selected', async () => {
    const rpc = vi.fn(async () => create(ListAgentCommandsResponseSchema))
    resetSkillSourceCacheForTests(rpc)
    await loadAgentCommands({ workerId: 'w' })
    expect(rpc).toHaveBeenCalledWith('w', expect.objectContaining({ target: expect.objectContaining({ case: 'draft' }) }))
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

  it('isolates caller AbortSignals on shared in-flight requests so aborting keystroke 1 never fails keystroke 2', async () => {
    const reqDeferred = deferred<ListAgentCommandsResponse>()
    const rpc = vi.fn((_workerId: string, _req: unknown, opts?: { signal?: AbortSignal }) => {
      if (opts?.signal) {
        return new Promise<ListAgentCommandsResponse>((resolve, reject) => {
          opts.signal!.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')), { once: true })
          void reqDeferred.promise.then(resolve, reject)
        })
      }
      return reqDeferred.promise
    })
    resetSkillSourceCacheForTests(rpc)

    const target = { workerId: 'wk_1', agentId: 'ag_1' }
    const abort1 = new AbortController()
    const abort2 = new AbortController()

    const first = resolveSkillCompletions(
      { trigger: 'skill', prefix: '/', query: 'r', from: 0, to: 2 },
      target,
      abort1.signal,
    )
    // Simulate rapid typing: controller aborts keystroke 1 synchronously right before starting keystroke 2.
    abort1.abort()
    const second = resolveSkillCompletions(
      { trigger: 'skill', prefix: '/', query: 're', from: 0, to: 3 },
      target,
      abort2.signal,
    )

    reqDeferred.resolve(create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'review',
          description: 'Review diff',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/review ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))

    const [firstRes, secondRes] = await Promise.all([first, second])
    expect(firstRes.items).toEqual([])
    expect(secondRes.items.map(i => i.label)).toEqual(['/review'])
    expect(rpc).toHaveBeenCalledTimes(1)
  })

  it('prevents an invalidated in-flight RPC from writing stale data into catalogCache', async () => {
    const staleRpc = deferred<ListAgentCommandsResponse>()
    const freshRpc = deferred<ListAgentCommandsResponse>()
    let call = 0
    const rpc = vi.fn(() => {
      call++
      return call === 1 ? staleRpc.promise : freshRpc.promise
    })
    resetSkillSourceCacheForTests(rpc)

    const target = { workerId: 'wk_1', agentId: 'ag_1' }
    const first = resolveSkillCompletions({ trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 }, target)

    // Invalidation pulse arrives while first RPC is still in flight.
    invalidateAgentCommandsCache('wk_1', 'ag_1')

    const second = resolveSkillCompletions({ trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 }, target)
    freshRpc.resolve(create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'fresh',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/fresh ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/'],
      revision: 2n,
    }))
    await second

    // Stale first RPC settles later and must NOT overwrite the cached fresh catalog.
    staleRpc.resolve(create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'stale',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/stale ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    expect((await first).items).toEqual([])

    expect(peekCachedAgentCommands(target)?.commands.map(c => c.name)).toEqual(['fresh'])

    // Worker-wide invalidation while a request is in flight also blocks stale cache population.
    const workerStale = deferred<ListAgentCommandsResponse>()
    rpc.mockReturnValueOnce(workerStale.promise)
    invalidateAgentCommandsCache('wk_1', '')
    const third = resolveSkillCompletions({ trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 }, target)
    invalidateAgentCommandsCache('wk_1', '')
    workerStale.resolve(create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'worker-stale',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/worker-stale ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/'],
      revision: 3n,
    }))
    await third
    expect(peekCachedAgentCommands(target)).toBeUndefined()
  })
})

describe('setting commands in the skill source', () => {
  const command = (name: string) => create(AgentCommandSchema, { name, leadingText: `/${name} `, source: AgentCommandSource.BUILTIN, userInvocable: true })
  const slash = (query: string) => ({ trigger: 'skill', prefix: '/', query, from: 0, to: query.length + 1 }) as const
  const target = { workerId: 'worker', agentId: 'agent', getAgentSettings: () => claudeSettings() }
  const complete = async (query: string, host: Parameters<typeof resolveSkillCompletions>[1] = target) =>
    (await resolveSkillCompletions(slash(query), host)).items

  beforeEach(() => {
    resetSkillSourceCacheForTests(async () => create(ListAgentCommandsResponseSchema, { commands: [command('model'), command('review')] }))
  })
  afterEach(() => resetSkillSourceCacheForTests())

  it('replaces the command of the agent only while the setting can change', async () => {
    expect((await complete('model')).filter(item => item.label === '/model')).toMatchObject([
      { iconKind: 'setting', badge: 'LeapMux', insertText: '/model ', argumentHint: '[model]', settingAction: undefined },
    ])
    expect(await complete('model', { ...target, getAgentSettings: undefined })).toMatchObject([{ label: '/model', iconKind: 'skill' }])
    const locked = () => claudeSettings({ optionGroups: [settingGroup({ id: 'model', mutable: false, options: [{ id: 'one' }] })] })
    expect((await complete('model', { ...target, getAgentSettings: locked })).filter(item => item.label === '/model')).toMatchObject([{ iconKind: 'skill' }])
  })

  it('lists the commands without their options for an empty query', async () => {
    expect((await complete('')).map(item => item.label)).toEqual(['/effort', '/model', '/permissions', '/plan', '/review'])
  })

  it('offers a direct option first and keeps an exact skill above a setting', async () => {
    expect((await complete('xhigh'))[0]).toMatchObject({ label: 'Effort: Extra High', badge: 'Setting', insertText: '', settingAction: {} })
    expect((await complete('review'))[0]).toMatchObject({ label: '/review' })
    expect((await complete('plan'))[0]).toMatchObject({ label: '/plan', detail: 'Enter Plan Mode', settingAction: {} })
    expect((await resolveSkillCompletions({ ...slash('opus'), prefix: '$' }, target)).items).toEqual([])
  })

  it('keeps the settings when the command catalog fails', async () => {
    resetSkillSourceCacheForTests(() => Promise.reject(new Error('offline')))
    expect((await complete('opus')).map(item => item.label)).toEqual(['Model: Claude Opus 5.6'])
  })

  it('lists the options of a typed command without a request', () => {
    const rpc = vi.fn()
    resetSkillSourceCacheForTests(rpc)
    const result = resolveSettingOptions({ ...slash(''), settingCommand: 'model' }, target)
    expect(result.items).toMatchObject([
      { label: 'Claude Sonnet 5.6', badge: 'Current', settingAction: { isCurrent: true } },
      { label: 'Claude Opus 5.6', badge: undefined },
    ])
    expect(resolveSettingOptions({ ...slash('opus'), settingCommand: 'model' }, target).items).toHaveLength(1)
    expect(rpc).not.toHaveBeenCalled()
  })
})
