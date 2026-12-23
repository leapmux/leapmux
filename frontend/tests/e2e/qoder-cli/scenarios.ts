import type { Page } from '@playwright/test'
import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import type { NativeStartupLaunch } from '../helpers/nativeStartupWrapper'
import type { HeldNativeChild, NativeChildScriptContext, RunningChildOptions } from '../helpers/runningChildProof'
import type { ProviderAgent } from '../helpers/workspace'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { managedNativeContext } from '../helpers/nativeScenario'
import { resolveProviderStartupLaunch } from '../helpers/nativeStartupWrapper'
import { gitRepositoryWorkingDir } from '../helpers/providerWorkingDir'
import { heldChildIdentity, heldChildOptions, nativeChildScriptContext, openRunningNativeChild } from '../helpers/runningChildProof'
import { exerciseCapabilityProbe } from '../helpers/unsupportedConfiguration'
import { readQoderToolResult } from './nativeToolResult'

/** How a Qoder agent opens. Its working directory is the root of a git repository of its own. */
export const QODER_AGENT: ProviderAgent = { provider: AgentProvider.QODER, prefix: 'qoder-e2e', workingDir: gitRepositoryWorkingDir }

/** Build the scenario context of Qoder CLI. A tool result can end with reminders of the CLI, so it needs its own reader. */
export async function nativeContext(fixtures: NativeContextFixtures): Promise<ManagedNativeScenarioContext> {
  return managedNativeContext(fixtures, QODER_AGENT, { readToolResult: readQoderToolResult })
}

/** Select the actual isolated executable and hold only its native runtime invocation. */
export function nativeLaunch(context: ManagedNativeScenarioContext): NativeStartupLaunch {
  return resolveProviderStartupLaunch(context.leapmuxServer.agentEnv, context.provider, {
    holdWhen: ['--sdk'],
  })
}

/** Open this provider's actual child task and hold its native final answer. See {@link runningChildOptions}. */
export async function runningChild(context: ManagedNativeScenarioContext, options: { background?: boolean } = {}): Promise<HeldNativeChild> {
  return openRunningNativeChild(context, runningChildOptions(nativeChildScriptContext(context), options))
}

/**
 * The options of one held Qoder CLI child. The spawn call states the background choice, and the default is the
 * foreground.
 *
 * - A child in the foreground needs only the defaults: the parent answers once after the child reports.
 * - A child in the background, which Qoder 1.1.111 runs for a spawn call that states no choice, returns its spawn call
 *   at once. The parent answers before the child ends, and answers once more in the turn of the task notification that
 *   reports the end of the child.
 */
export function runningChildOptions(script: NativeChildScriptContext, options: { background?: boolean } = {}): RunningChildOptions {
  const background = options.background ?? false
  const identity = heldChildIdentity(script, {
    spawn: { background },
  })
  if (!background)
    return heldChildOptions(script, identity)
  return heldChildOptions(script, identity, {
    parentSteps: [
      {
        toolCalls: [identity.spawn],
      },
      script.textStep('The native parent continued while its child ran.'),
      script.textStep('The native parent read the notice of its completed child.'),
    ],
  })
}

/** The related proof of a missing-setting cell: the native model answers one marked prompt. */
export async function relatedNativeProof(context: ManagedNativeScenarioContext): Promise<void> {
  await exerciseCapabilityProbe(context)
}

/** Assert the Qoder mode chip, without matching the separate effort chip. */
export async function expectQoderModeChip(page: Page, mode: string): Promise<void> {
  await expect(page.locator('[data-testid="composer-mode-trigger"]:visible')).toContainText(mode)
}
