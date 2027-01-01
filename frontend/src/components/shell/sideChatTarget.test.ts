import type { SelectionSource } from '~/components/common/selectionDestination'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createSideChatAgents } from './sideChatTarget'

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

function agents(tabs: Tab[], opts: { visible?: string[], offline?: string[], busy?: string[] } = {}) {
  return createSideChatAgents({
    mruTabs: () => tabs,
    visibleAgentIds: () => new Set(opts.visible),
    checkout: tab => tab.gitToplevel ?? '',
    isWorkerOnline: id => !opts.offline?.includes(id),
    isBusy: id => opts.busy?.includes(id) === true,
    branchLabel: () => 'main',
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

  it('takes the most recent agent without a source Worker', () => {
    expect(agents([remote, visible]).resolve({})?.agentId).toBe('remote')
  })
})
