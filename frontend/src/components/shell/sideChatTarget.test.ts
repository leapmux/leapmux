import type { SelectionSource } from '~/components/common/selectionDestination'
import type { AvailableAgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentProvider, AvailableOptionGroupSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { touchMruProvider } from '~/lib/mruAgentProviders'
import { sideChatProvider } from '~/test-support/sideChats'
import { createSideChatAgents } from './sideChatTarget'
import '~/components/chat/providers'

function agent(id: string, fields: Partial<AgentTab> = {}): AgentTab {
  return {
    id,
    title: id,
    type: TabType.AGENT,
    workspaceId: 'workspace',
    workerId: 'worker',
    workingDir: '/repo',
    gitToplevel: '/repo',
    agentProvider: AgentProvider.CLAUDE_CODE,
    supportsSideQuestion: true,
    ...fields,
  }
}

function agents(tabs: Tab[], opts: { visible?: string[], offline?: string[], busy?: string[], providers?: readonly AvailableAgentProvider[] | undefined, archived?: boolean } = {}) {
  return createSideChatAgents({
    mruTabs: () => tabs,
    visibleAgentIds: () => new Set(opts.visible),
    checkout: tab => tab.gitToplevel ?? '',
    isWorkerOnline: id => !opts.offline?.includes(id),
    isBusy: id => opts.busy?.includes(id) === true,
    branchLabel: () => 'main',
    // These Workers listed their providers, and none of them can answer on its own.
    providers: () => 'providers' in opts ? opts.providers : [],
    isWorkspaceArchived: () => opts.archived === true,
  })
}

const source = { workerId: 'worker', gitToplevel: '/repo', workingDir: '/repo' }
const remote = agent('remote', { workerId: 'other' })
const elsewhere = agent('elsewhere', { gitToplevel: '/other', workingDir: '/other' })
const hidden = agent('hidden')
const visible = agent('visible')
const owner = agent('owner')

describe('createSideChatAgents', () => {
  it('ranks the source agent, a visible and then a hidden agent of the checkout, and then the Worker', () => {
    const resolve = (...tabs: Tab[]) => agents(tabs, { visible: ['visible', 'remote', 'elsewhere'] })
      .resolve({ source: { ...source, agentId: 'owner' } })
      ?.agentId
    expect(resolve(remote, elsewhere, hidden, visible, owner)).toBe('owner')
    expect(resolve(remote, elsewhere, hidden, visible)).toBe('visible')
    expect(resolve(remote, elsewhere, hidden)).toBe('hidden')
    expect(resolve(remote, elsewhere)).toBe('elsewhere')
    expect(resolve(remote)).toBeUndefined()
  })

  it('finds the checkout of a source agent that cannot answer', () => {
    const silent = agent('silent', { supportsSideQuestion: false })
    const resolve = (...tabs: Tab[]) => agents(tabs, { visible: ['visible', 'elsewhere'] })
      .resolve({ source: { workerId: 'worker', agentId: 'silent' } })
      ?.agentId
    expect(resolve(elsewhere, hidden, visible, silent)).toBe('visible')
    expect(resolve(elsewhere, hidden, silent)).toBe('hidden')
    expect(resolve(elsewhere, silent)).toBe('elsewhere')
    expect(resolve(silent)).toBeUndefined()
    // A surface that does not know its folder passes it as undefined, and the agent still supplies its own.
    expect(agents([elsewhere, hidden, silent]).resolve({ source: { workerId: 'worker', agentId: 'silent', gitToplevel: undefined } })?.agentId).toBe('hidden')
  })

  it('never chooses the source agent on another Worker, and takes no checkout from it', () => {
    const resolve = (source: SelectionSource, ...tabs: Tab[]) => agents(tabs, { visible: ['visible', 'remote', 'elsewhere'] })
      .resolve({ source })
      ?.agentId
    const bound = { workerId: 'worker', agentId: 'remote' }
    expect(resolve(bound, remote)).toBeUndefined()
    expect(resolve(bound, remote, visible)).toBe('visible')
    // The same path on another Worker is another checkout, so the folder of the source decides.
    expect(resolve(bound, remote, elsewhere, visible)).toBe('elsewhere')
    expect(resolve({ ...bound, gitToplevel: '/repo' }, remote, elsewhere, visible)).toBe('visible')
  })

  it('keeps a follow-up on the Worker of the chat, also when the source is on another one', () => {
    const resolve = (source: SelectionSource) => agents([visible, remote]).resolve({ source, chatWorkerId: 'other' })?.agentId
    expect(resolve({ workerId: 'worker', agentId: 'remote' })).toBe('remote')
    expect(resolve({ workerId: 'worker', agentId: 'visible' })).toBeUndefined()
    expect(resolve({})).toBe('remote')
  })

  it('offers an agent of another Worker for the first question, but not for a follow-up', () => {
    const resolver = agents([remote, visible])
    expect(resolver.agents({ source }).map(item => item.agentId)).toEqual(['remote', 'visible'])
    expect(resolver.agents({ source, chatWorkerId: 'worker' }).map(item => item.agentId)).toEqual(['visible'])
    expect(resolver.resolve({ source, chatWorkerId: 'other' })?.agentId).toBeUndefined()
  })

  it('prefers the agent of the last turn while it is open', () => {
    expect(agents([visible, owner]).resolve({ source, chatWorkerId: 'worker', lastAgentId: 'owner' })?.agentId).toBe('owner')
    expect(agents([visible]).resolve({ source, chatWorkerId: 'worker', lastAgentId: 'owner' })?.agentId).toBe('visible')
  })

  it('leaves out an agent that cannot answer, and keeps a busy one', () => {
    const unsupported = agent('unsupported', { supportsSideQuestion: false })
    const terminal: Tab = { id: 'terminal', type: TabType.TERMINAL, workspaceId: 'workspace', workerId: 'worker' }
    expect(agents([unsupported, terminal]).agents({ source })).toEqual([])
    expect(agents([visible], { offline: ['worker'] }).agents({ source })).toEqual([])
    expect(agents([visible], { busy: ['visible'] }).resolve({ source })).toMatchObject({ agentId: 'visible', isBusy: true, workerId: 'worker' })
    // A read-only subagent takes no message, but it can answer beside its transcript.
    expect(agents([agent('child', { parentAgentId: 'owner', acceptsMessages: false })]).resolve({ source })?.agentId).toBe('child')
  })

  it('knows the additional folders of the agent, which its completion also searches', () => {
    const wide = agent('wide', { additionalDirs: ['/web', '/docs'] })
    expect(agents([wide]).resolve({ source })?.additionalDirs).toEqual(['/web', '/docs'])
    expect(agents([visible]).agents({ source }).map(item => item.additionalDirs)).toEqual([[]])
  })

  it('says why nobody can ask in an archived workspace, and why a provider cannot answer', () => {
    expect(agents([visible], { archived: true }).workspaceRefusal()).toBe('Unarchive this workspace to ask.')
    expect(agents([visible]).workspaceRefusal()).toBeUndefined()
    const codex = { provider: AgentProvider.CODEX, options: {} }
    const refusal = (providers: readonly AvailableAgentProvider[] | undefined) => agents([visible], { providers }).settingsRefusal('worker', codex)
    expect(refusal([sideChatProvider(AgentProvider.CODEX, { sol: [] })])).toBeUndefined()
    expect(refusal([sideChatProvider(AgentProvider.CLAUDE_CODE, { opus: [] })])).toBe('Codex cannot answer on this Worker.')
    expect(refusal([sideChatProvider(AgentProvider.CODEX, { sol: [] }, false)])).toBe('Codex cannot answer on this Worker.')
    // Before the Worker lists its providers, nobody knows.
    expect(refusal(undefined)).toBeUndefined()
  })

  it('takes the most recent agent without a source Worker', () => {
    expect(agents([remote, visible]).resolve({})?.agentId).toBe('remote')
  })

  describe('with an agent whose own provider cannot answer', () => {
    const hermes = agent('hermes', { agentProvider: AgentProvider.HERMES, supportsSideQuestion: false })
    const resolve = (providers: readonly AvailableAgentProvider[] | undefined, tab = hermes) => {
      const target = createSideChatAgents({
        mruTabs: () => [tab],
        visibleAgentIds: () => new Set(),
        checkout: item => item.gitToplevel ?? '',
        isWorkerOnline: () => true,
        isBusy: () => false,
        branchLabel: () => '',
        providers: () => providers,
        isWorkspaceArchived: () => false,
      })
      expect(target.accepts(tab)).toBe(target.resolve({ source }) !== undefined)
      return target.resolve({ source })
    }
    const none = sideChatProvider(AgentProvider.HERMES, { any: [] }, false)
    const claude = sideChatProvider(AgentProvider.CLAUDE_CODE, { opus: [] })
    const codex = sideChatProvider(AgentProvider.CODEX, { sol: [] })

    it('takes another provider of the Worker, and prefers the one that the user started last', () => {
      expect(resolve([none, codex, claude])).toMatchObject({ agentId: 'hermes', answers: false, settings: { provider: AgentProvider.CLAUDE_CODE, options: {} } })
      touchMruProvider(AgentProvider.CODEX)
      expect(resolve([none, codex, claude])?.settings).toEqual({ provider: AgentProvider.CODEX, options: {} })
    })

    it('accepts no agent when the Worker offers nobody who can answer, and waits for the list otherwise', () => {
      expect(resolve([none])).toBeUndefined()
      expect(resolve(undefined)).toMatchObject({ agentId: 'hermes', answers: false, settings: undefined })
    })

    it('believes the list when the agent does not know yet that its provider can answer', () => {
      const early = agent('early', { supportsSideQuestion: false, optionValues: { model: 'opus', permissionMode: 'bypass' } })
      expect(resolve([claude], early)).toMatchObject({ answers: true, settings: { provider: AgentProvider.CLAUDE_CODE } })
    })
  })

  it('takes only the model and the effort from the settings of the agent', () => {
    const grok = agent('grok', {
      agentProvider: AgentProvider.GROK_BUILD,
      optionValues: { model: 'grok-5', reasoning_effort: 'high', permissionMode: 'bypass' },
      optionGroups: ['model', 'reasoning_effort', 'permissionMode'].map(id => create(AvailableOptionGroupSchema, { id })),
    })
    expect(agents([grok]).resolve({ source })?.settings).toEqual({ provider: AgentProvider.GROK_BUILD, options: { model: 'grok-5', reasoning_effort: 'high' } })
  })
})
