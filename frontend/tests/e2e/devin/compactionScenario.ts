import type { MockModelRequestRecord, MockModelRule } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { compactionIndicator } from '../helpers/compaction'
import { DEVIN_COMPACTION_MODEL, DEVIN_MODEL_ID } from '../helpers/devinSurface'
import { requestNativeCompaction } from '../helpers/manualCompaction'
import { currentNativeAgent, nativeScenarioModelContextText, nativeTextStep } from '../helpers/nativeScenario'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { readToolCall } from '../helpers/providerToolCalls'
import { uniqueMarker } from '../helpers/shellArguments'
import { queuedInputRow } from '../helpers/steer'
import { assistantBubbles, sendMessage, waitForAgentIdle } from '../helpers/ui'
import { requestsOfModel } from './housekeeping'

/** The rule that answers the summary request of a compaction. It is newer than the housekeeping rule, so it matches first. */
function summaryRule(name: string, respond: MockModelRule['respond']): MockModelRule {
  return {
    name,
    priority: 'high',
    when: requestsOfModel(DEVIN_COMPACTION_MODEL),
    respond,
  }
}

/** Run one turn whose tool result holds a marker that no message repeats, and return the marker. */
async function seedToolResult(context: ManagedNativeScenarioContext): Promise<string> {
  const marker = uniqueMarker('TOOLRESULT')
  const path = join((await currentNativeAgent(context)).workingDir, 'devin-compaction-source.txt')
  writeFileSync(path, `${marker}\n`)
  const { resultRequest } = await runNativeToolTurn(context, {
    toolCalls: [
      readToolCall(context.provider, 'devin-compaction-read', path),
    ],
    prompt: 'Read the source of the compaction probe.',
    answer: 'I read the source of the compaction probe.',
  })
  expect(nativeScenarioModelContextText(context, resultRequest)).toContain(marker)
  return marker
}

/**
 * Run one native `/compact` and prove what Devin keeps.
 *
 * Devin replaces the tool calls and their results with the summary, and it keeps the text of the chat. So the shared
 * compaction scenario, which requires that an old answer leaves the context, cannot run here.
 *
 * Devin answers the prompt `/compact` before the compaction starts, and a prompt that arrives before its end replaces the
 * compaction. The message that the reader sends meanwhile must therefore wait in the queue.
 */
export async function exerciseDevinCompaction(context: ManagedNativeScenarioContext): Promise<MockModelRequestRecord> {
  const { page, modelScript } = context
  const toolResult = await seedToolResult(context)
  const summary = uniqueMarker('COMPACTSUMMARY')
  const gate = 'devin-compaction'
  await modelScript.rule(summaryRule('devin-held-summary', { text: `<summary>${summary}</summary>`, gate }))
  const answer = 'The compacted session continued.'
  const next = await modelScript.queue(nativeTextStep(context, answer))
  const queued = uniqueMarker('QUEUED')
  await requestNativeCompaction(context, {
    summaryGate: gate,
    onHeld: async () => {
      await expect(compactionIndicator(page)).toBeVisible()
      await sendMessage(page, modelScript.prompt(`Continue after the summary. ${queued}`))
      await expect(queuedInputRow(page, queued)).toBeVisible()
      expect((await modelScript.status()).nextStep, 'the message waits for the end of the compaction').toBe(next)
    },
  })
  await modelScript.waitForSteps(next + 1)
  await waitForAgentIdle(page)
  await expect(compactionIndicator(page)).toHaveCount(0)
  await expect(queuedInputRow(page, queued)).toHaveCount(0)
  const request = await modelScript.requestAt(next)
  const text = nativeScenarioModelContextText(context, request)
  expect(text).toContain(summary)
  expect(text).toContain(queued)
  expect(text, 'the summary replaced the tool result').not.toContain(toolResult)
  await expect(assistantBubbles(page).filter({ hasText: answer })).toBeVisible()
  await expect(assistantBubbles(page).filter({ hasText: summary }), 'the summary draws no answer').toHaveCount(0)
  return request
}

/** The last message of each summary request. */
const SUMMARY_REQUEST = 'summarize the conversation above'

/**
 * Run one native `/compact` whose summary requests fail. Devin asks its compaction model first, and then the model of the
 * session. The tool result stays in the context.
 */
export async function exerciseFailedDevinCompaction(context: ManagedNativeScenarioContext): Promise<void> {
  const { page, modelScript } = context
  const toolResult = await seedToolResult(context)
  const refusal = {
    error: { status: 400, code: 'invalid_argument', message: 'probe compaction refused' },
  }
  await modelScript.rule(
    summaryRule('devin-failed-summary', refusal),
    {
      name: 'devin-failed-fallback-summary',
      priority: 'high',
      when: {
        ...requestsOfModel(DEVIN_MODEL_ID),
        user: SUMMARY_REQUEST,
      },
      respond: refusal,
    },
  )
  await requestNativeCompaction(context)
  await expect.poll(async () => (await modelScript.status()).ruleMatches['devin-failed-fallback-summary'] ?? 0, 'the second summary request reached the model').toBeGreaterThan(0)
  expect((await modelScript.status()).ruleMatches['devin-failed-summary']).toBeGreaterThan(0)
  await waitForAgentIdle(page)
  await expect(compactionIndicator(page)).toHaveCount(0)
  const answer = 'The session continued without a summary.'
  const next = await modelScript.queue(nativeTextStep(context, answer))
  await sendMessage(page, modelScript.prompt('Continue after the failed summary.'))
  await modelScript.waitForSteps(next + 1)
  await waitForAgentIdle(page)
  expect(nativeScenarioModelContextText(context, await modelScript.requestAt(next))).toContain(toolResult)
}
