import type { ServerInfo } from './fixtures'
import type { AgentWorkspace } from './helpers/workspace'
import { HERMES_PERMISSION_MODE } from '../../src/generated/contracts/hermes-protocol'
import { prepareHermesInstall, stopHermesGateway } from './helpers/hermesInstall'
import { authenticatedAgentWorkspace } from './helpers/workspace'
import { HERMES_AGENT, nativeContext } from './hermes/scenarios'
import { createProviderProcessTest, createProviderTest } from './provider-fixture-factory'

/**
 * Run the Hermes specs of one worker process: install the shared Python environment before the first agent starts, and
 * stop the gateway of this run at the end. The gateway is a process of its own, which the end of the LeapMux server
 * leaves running.
 */
async function withHermesGateway({ agentEnv }: Pick<ServerInfo, 'agentEnv'>, use: () => Promise<void>): Promise<void> {
  const home = agentEnv.HERMES_HOME
  if (!home)
    throw new Error('The private agent environment states no Hermes home.')
  await prepareHermesInstall()
  try {
    await use()
  }
  finally {
    await stopHermesGateway(home)
  }
}

function withMode(permissionMode: string) {
  return {
    optionValues: { permissionMode },
  }
}

export const hermesTest = createProviderTest({
  agent: HERMES_AGENT,
  nativeContext,
  /** A YOLO agent, which runs every command at once. */
  workspaceName: 'authenticatedHermesWorkspace',
  workspaceOptions: {
    openOptions: withMode(HERMES_PERMISSION_MODE.Yolo),
  },
}).extend<{
  /** An agent with the approval mode of its profile, which asks before a risky command. */
  askingHermesWorkspace: AgentWorkspace
}, { hermesGateway: void }>({
  hermesGateway: [
    async ({ leapmuxServer }, use) => { await withHermesGateway(leapmuxServer, use) },
    { scope: 'worker', auto: true },
  ],
  askingHermesWorkspace: authenticatedAgentWorkspace({
    ...HERMES_AGENT,
    prefix: 'hermes-e2e-ask',
    openOptions: withMode(HERMES_PERMISSION_MODE.Ask),
  }),
})

/** A provider fixture on the separate Hub and Worker that restart scenarios own. */
export const hermesProcessTest = createProviderProcessTest({ agent: HERMES_AGENT, nativeContext })
  .extend<object, { hermesGateway: void }>({
    hermesGateway: [
      async ({ separateHubWorker }, use) => { await withHermesGateway(separateHubWorker, use) },
      { scope: 'worker', auto: true },
    ],
  })
