import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import type { NativeStartupLaunch } from '../helpers/nativeStartupWrapper'
import type { ProviderAgent } from '../helpers/workspace'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { KIMI_BLOCKED_PROMPT_MARKER, KIMI_BLOCKED_PROMPT_REASON } from '../helpers/kimiEnvironment'
import { ruleRequest } from '../helpers/mockModelScript'
import { newNativeWorkingDir, openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { exerciseModelRetry } from '../helpers/nativeModelRetry'
import { currentNativeAgent, managedNativeContext } from '../helpers/nativeScenario'
import { resolveProviderStartupLaunch } from '../helpers/nativeStartupWrapper'
import { exerciseShellToolExecution, runNativeToolTurn } from '../helpers/nativeToolExecution'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { kimiAgentSwarmToolCall } from '../helpers/providerToolCalls'
import { uniqueMarker } from '../helpers/shellArguments'
import { messageContents, sendMessage, waitForAgentIdle } from '../helpers/ui'
import { KIMI_SUBAGENT_REMINDER } from './childScenario'
import { kimiModelContextText } from './modelContextText'
import { kimiModelTurns } from './modelTurns'

/** How a Kimi Code agent opens. */
export const KIMI_AGENT: ProviderAgent = { provider: AgentProvider.KIMI_CODE, prefix: 'kimi-e2e' }

/**
 * Build the scenario context of Kimi Code, with every field that its native protocol needs.
 * The generic model-context reader reads the JSON body, where a quote arrives escaped, so the context reads the text
 * of each native message. That reader refuses a message whose content is not text.
 * The turn reader classifies the engine's own reminder rows as context, so a prompt check
 * never steps over them by hand.
 */
export async function nativeContext(fixtures: NativeContextFixtures): Promise<ManagedNativeScenarioContext> {
  return managedNativeContext(fixtures, KIMI_AGENT, { readModelContext: kimiModelContextText, readConversationTurns: kimiModelTurns })
}

/** Select the actual isolated executable and hold only its native runtime invocation. */
export function nativeLaunch(context: ManagedNativeScenarioContext): NativeStartupLaunch {
  return resolveProviderStartupLaunch(context.leapmuxServer.agentEnv, context.provider, {
    holdWhen: ['web'],
    lazy: false,
  })
}

/** The related proof of a missing-setting cell: a real native shell command runs, and its output returns. */
export async function relatedNativeProof(context: ManagedNativeScenarioContext): Promise<void> {
  await exerciseShellToolExecution(context, { includeFailure: false })
}

/** Kimi removes the running partial item before it reports the failed step. The retry remains visible. */
export async function exerciseKimiModelRetry(context: ManagedNativeScenarioContext): Promise<void> {
  await exerciseModelRetry(context, {
    errors: [
      { status: 500, message: 'The stream failed.', midStream: true },
    ],
    answer: 'RETRIED-ANSWER',
    failedAttempt: 'discarded',
  })
}

/** A blocked prompt starts no turn, and its reply releases the queue for the next prompt. */
export async function exerciseKimiBlockedPrompt(context: ManagedNativeScenarioContext): Promise<void> {
  const { page, modelScript } = context
  await sendMessage(page, modelScript.prompt(`${KIMI_BLOCKED_PROMPT_MARKER} Do not run this prompt.`))
  const detail = `Hook UserPromptSubmit blocked: ${KIMI_BLOCKED_PROMPT_REASON}`
  await expect(messageContents(page).filter({ hasText: detail })).toHaveCount(1)
  await expect(page.locator('[data-testid="result-divider"]:visible')).toHaveCount(0)
  await waitForAgentIdle(page)
  await sendNativeAnswer(context, 'Run the prompt after the hook refusal.', 'The next prompt completed.')
  await page.reload()
  await waitForAgentIdle(page)
  await expect(messageContents(page).filter({ hasText: detail })).toHaveCount(1)
}

/** Start a real profile after its instruction file exceeds Kimi's recommended size. */
export async function exerciseKimiInstructionWarning(context: ManagedNativeScenarioContext): Promise<void> {
  const workingDir = newNativeWorkingDir(context, 'kimi-large-instructions-')
  const instructions = 'Keep changes in this workspace.\n'.repeat(1500).slice(0, 44 * 1024)
  writeFileSync(join(workingDir, 'AGENTS.md'), instructions)
  await openNativeAgent(context, { workingDir })
  await currentNativeAgent(context)
  const warning = () => messageContents(context.page).filter({ hasText: 'AGENTS.md total' })
  await expect(warning()).toHaveCount(1)
  await sendNativeAnswer(context, 'Confirm the profile warning does not block this prompt.', 'The instruction profile remains usable.')
  await expect(warning()).toHaveCount(1)
  await context.page.reload()
  await waitForAgentIdle(context.page)
  await expect(warning()).toHaveCount(1)
}

/** Kimi advertises AgentSwarm in both modes. An enabled swarm dispatches both members. */
export async function expectKimiSwarmMode(context: ManagedNativeScenarioContext, enabled: boolean) {
  const marker = uniqueMarker('MEMBER')
  const callId = uniqueMarker('swarm')
  const members = [`${marker}A`, `${marker}B`]
  const rules = members.map(member => ({
    name: `swarm member ${member}`,
    when: { system: KIMI_SUBAGENT_REMINDER, userHistory: `Reply with exactly ${member}\\.` },
    respond: { text: member },
  }))
  for (const rule of rules)
    await context.modelScript.rule(rule)
  const { resultRequest } = await runNativeToolTurn(context, {
    toolCalls: [
      kimiAgentSwarmToolCall(callId, 'Check the current swarm setting', context.modelScript.prompt('Reply with exactly {{item}}.'), members),
    ],
    prompt: 'Check the current swarm setting.',
    answer: 'The swarm check finished.',
  })
  const result = nativeToolResult(resultRequest, callId)
  const status = await context.modelScript.status()
  for (const rule of rules) {
    expect(status.ruleMatches[rule.name] ?? 0).toBe(enabled ? 1 : 0)
    if (enabled) {
      const member = rule.respond.text
      const user = kimiModelTurns(ruleRequest(status, rule.name)).findLast(turn => turn.role === 'user')
      expect(user?.text).toContain(`Reply with exactly ${member}.`)
    }
  }
  if (!enabled) {
    expect(result).toContain('Swarm mode is off')
    return
  }
  const swarmResult = /(?:^|\n)<agent_swarm_result>\n([^\n]+)\n([\s\S]*)\n<\/agent_swarm_result>$/u.exec(result)
  if (!swarmResult)
    throw new Error('Kimi did not return a swarm result.')
  expect(swarmResult[1]).toBe(`<summary>completed: ${members.length}</summary>`)
  const runs = swarmResult[2]!.split('\n').map((line) => {
    const entry = /^<subagent agent_id="([^"]+)" item="([^"]+)" outcome="([^"]+)">([^<]*)<\/subagent>$/u.exec(line)
    if (!entry)
      throw new Error(`Kimi returned a malformed swarm member result: ${line}`)
    const [, id, item, outcome, body] = entry
    return { id, item, outcome, body }
  })
  expect(runs).toHaveLength(members.length)
  expect(new Set(runs.map(run => run.id)).size).toBe(members.length)
  for (const member of members) {
    expect(runs).toContainEqual({
      id: expect.any(String),
      item: member,
      outcome: 'completed',
      body: member,
    })
  }
}
