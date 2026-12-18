import type { AgentStoredSecret } from '~/generated/proto/leapmux/v1/agent_pb'
import { workerAgent } from '~/api/workerRpc'
import { AgentSecretScope } from '~/generated/proto/leapmux/v1/agent_pb'

/**
 * The secrets that the runtime of a running agent stores for the agent's shell
 * commands, such as the API keys that OpenCode keeps after the agent asked for
 * them. The Worker states each one by name and scope, and never holds a value
 * (WorkerAgentService.ListAgentSecrets and RemoveAgentSecret).
 */
export interface StoredSecretsActions {
  /** The stored secrets, ordered by name, then by scope. */
  list: () => Promise<readonly AgentStoredSecret[]>
  /** Remove one stored secret. The error states the reason of a failed removal. */
  remove: (secret: AgentStoredSecret) => Promise<void>
}

/** The actions of the stored secrets of agent `agentId` on worker `workerId`. */
export function storedSecretsActions(workerId: string, agentId: string): StoredSecretsActions {
  return {
    list: async () => (await workerAgent.listAgentSecrets(workerId, { agentId })).secrets,
    remove: async (secret) => {
      await workerAgent.removeAgentSecret(workerId, { agentId, secret })
    },
  }
}

/** The label of a scope: Project for the project of the agent's working directory, and Global for every project. */
export function storedSecretScopeLabel(scope: AgentSecretScope): string {
  switch (scope) {
    case AgentSecretScope.PROJECT:
      return 'Project'
    case AgentSecretScope.GLOBAL:
      return 'Global'
    default:
      return 'Unknown scope'
  }
}

/** A key that identifies one stored secret: its name and its scope. */
export function storedSecretKey(secret: AgentStoredSecret): string {
  return `${secret.scope}:${secret.name}`
}
