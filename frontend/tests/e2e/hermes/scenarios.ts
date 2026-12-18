import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import type { ProviderAgent } from '../helpers/workspace'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { managedNativeContext } from '../helpers/nativeScenario'
import { resolveProviderStartupLaunch } from '../helpers/nativeStartupWrapper'
import { exerciseShellToolExecution } from '../helpers/nativeToolExecution'
import { gitRepositoryWorkingDir } from '../helpers/providerWorkingDir'

/**
 * How a Hermes agent opens. Hermes reads the `AGENTS.md` files from the root of the git repository down to the working
 * directory, so each agent works at the root of a repository of its own.
 */
export const HERMES_AGENT: ProviderAgent = { provider: AgentProvider.HERMES, prefix: 'hermes-e2e', workingDir: gitRepositoryWorkingDir }

/** Build the scenario context of Hermes, with every field that its native protocol needs. */
export async function nativeContext(fixtures: NativeContextFixtures): Promise<ManagedNativeScenarioContext> {
  return managedNativeContext(fixtures, HERMES_AGENT)
}

/** The home of the Hermes profile that the agents of a scenario share. */
export function hermesHome(context: Pick<ManagedNativeScenarioContext, 'leapmuxServer'>): string {
  const home = context.leapmuxServer.agentEnv?.HERMES_HOME
  if (!home)
    throw new Error('The private agent environment states no Hermes home.')
  return home
}

/** The launch of Hermes whose attach command a test can hold or fail. */
export function nativeLaunch(context: ManagedNativeScenarioContext) {
  return resolveProviderStartupLaunch(context.leapmuxServer.agentEnv, context.provider, {
    holdWhen: ['gateway', 'attach'],
  })
}

/** The related proof of a missing-setting cell: a real native shell command runs, and its output returns. */
export async function relatedNativeProof(context: ManagedNativeScenarioContext): Promise<void> {
  await exerciseShellToolExecution(context, { includeFailure: false })
}
