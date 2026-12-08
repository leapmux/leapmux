import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import type { NativeStartupLaunch } from '../helpers/nativeStartupWrapper'
import type { ProviderAgent } from '../helpers/workspace'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { exerciseConversationContext } from '../helpers/nativeConversation'
import { managedNativeContext } from '../helpers/nativeScenario'
import { resolveProviderStartupLaunch } from '../helpers/nativeStartupWrapper'
import { writePrivateJSON } from '../helpers/privateConfigFile'

/** How a Claude Code agent opens. */
export const CLAUDE_AGENT: ProviderAgent = { provider: AgentProvider.CLAUDE_CODE, prefix: 'claude-e2e' }

/**
 * Write the Claude Code project settings file in `workingDir`. LeapMux launches Claude Code with the project
 * settings source, so the next launch of an agent in the directory reads the file.
 */
export function writeClaudeProjectSettings(workingDir: string, settings: Record<string, unknown>): void {
  const settingsDir = join(workingDir, '.claude')
  mkdirSync(settingsDir, { recursive: true })
  writePrivateJSON(join(settingsDir, 'settings.json'), settings)
}

/** Build the scenario context of Claude Code. Its native protocol needs no field beyond the provider. */
export async function nativeContext(fixtures: NativeContextFixtures): Promise<ManagedNativeScenarioContext> {
  return managedNativeContext(fixtures, CLAUDE_AGENT)
}

/** Select the actual isolated executable and hold only its native runtime invocation. */
export function nativeLaunch(context: ManagedNativeScenarioContext): NativeStartupLaunch {
  return resolveProviderStartupLaunch(context.leapmuxServer.agentEnv, context.provider, {
    holdWhen: ['--input-format', 'stream-json'],
  })
}

/** The related proof of a missing-setting cell: a later native request carries the earlier prompt and answer. */
export async function relatedNativeProof(context: ManagedNativeScenarioContext): Promise<void> {
  await exerciseConversationContext(context)
}
