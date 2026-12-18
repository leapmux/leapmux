import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import type { NativeStartupLaunch } from '../helpers/nativeStartupWrapper'
import type { ProviderAgent } from '../helpers/workspace'
import { join } from 'node:path'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { managedNativeContext } from '../helpers/nativeScenario'
import { resolveProviderStartupLaunch } from '../helpers/nativeStartupWrapper'
import { exerciseShellToolExecution } from '../helpers/nativeToolExecution'
import { gitRepositoryWorkingDir } from '../helpers/providerWorkingDir'

/**
 * How a Devin agent opens. Its working directory is the root of a Git repository of its own.
 *
 * Devin loads the rules and the hooks of each directory from the Git root down to the working directory. The run directory
 * sits inside the LeapMux checkout, whose root holds such files. A repository of its own holds none of them.
 */
export const DEVIN_AGENT: ProviderAgent = { provider: AgentProvider.DEVIN, prefix: 'devin-e2e', workingDir: gitRepositoryWorkingDir }

/**
 * Build the scenario context of Devin. The mock gives each request to the script as a Chat Completions body, so the context
 * needs no reader of its own (`../helpers/devinSurface.ts`).
 */
export async function nativeContext(fixtures: NativeContextFixtures): Promise<ManagedNativeScenarioContext> {
  return managedNativeContext(fixtures, DEVIN_AGENT)
}

/** Select the actual isolated executable and hold only its native runtime invocation. */
export function nativeLaunch(context: ManagedNativeScenarioContext): NativeStartupLaunch {
  return resolveProviderStartupLaunch(context.leapmuxServer.agentEnv, context.provider, {
    holdWhen: ['acp'],
    lazy: false,
  })
}

/** The related proof of a missing-setting cell: a real native shell command runs, and its output returns. */
export async function relatedNativeProof(context: ManagedNativeScenarioContext): Promise<void> {
  await exerciseShellToolExecution(context, { includeFailure: false })
}

/** The directory of the user configuration that the isolated agent reads (`../helpers/devinEnvironment.ts`). */
export function devinConfigDirectory(context: Pick<ManagedNativeScenarioContext, 'leapmuxServer'>): string {
  const configHome = context.leapmuxServer.agentEnv?.XDG_CONFIG_HOME
  if (!configHome)
    throw new Error('The scenario requires the isolated configuration directory of Devin.')
  return join(configHome, 'devin')
}
