import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentSecretScope, AgentStoredSecretSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { storedSecretKey, storedSecretsActions, storedSecretScopeLabel } from './storedSecrets'

const rpc = vi.hoisted(() => ({
  listAgentSecrets: vi.fn(),
  removeAgentSecret: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerAgent: rpc }))

beforeEach(() => {
  rpc.listAgentSecrets.mockReset()
  rpc.removeAgentSecret.mockReset()
})

const projectKey = create(AgentStoredSecretSchema, { name: 'API_KEY', scope: AgentSecretScope.PROJECT })

describe('storedSecretsActions', () => {
  it('lists the secrets of the agent on its worker', async () => {
    rpc.listAgentSecrets.mockResolvedValue({
      secrets: [projectKey],
    })
    const secrets = await storedSecretsActions('worker-1', 'agent-1').list()
    expect(rpc.listAgentSecrets).toHaveBeenCalledWith('worker-1', { agentId: 'agent-1' })
    expect(secrets).toEqual([projectKey])
  })

  it('removes the one secret of the agent on its worker, and passes on a refusal', async () => {
    rpc.removeAgentSecret.mockResolvedValueOnce({})
    const actions = storedSecretsActions('worker-1', 'agent-1')
    await actions.remove(projectKey)
    expect(rpc.removeAgentSecret).toHaveBeenCalledWith('worker-1', { agentId: 'agent-1', secret: projectKey })

    rpc.removeAgentSecret.mockRejectedValueOnce(new Error('OpenCode refused to remove API_KEY: HTTP 400'))
    await expect(actions.remove(projectKey)).rejects.toThrow('OpenCode refused to remove API_KEY: HTTP 400')
  })
})

describe('storedSecretScopeLabel', () => {
  it('labels each scope', () => {
    expect(storedSecretScopeLabel(AgentSecretScope.PROJECT)).toBe('Project')
    expect(storedSecretScopeLabel(AgentSecretScope.GLOBAL)).toBe('Global')
    expect(storedSecretScopeLabel(AgentSecretScope.UNSPECIFIED)).toBe('Unknown scope')
  })
})

describe('storedSecretKey', () => {
  it('tells apart one name in two scopes', () => {
    expect(storedSecretKey(projectKey)).not.toBe(storedSecretKey(create(AgentStoredSecretSchema, { name: 'API_KEY', scope: AgentSecretScope.GLOBAL })))
  })
})
