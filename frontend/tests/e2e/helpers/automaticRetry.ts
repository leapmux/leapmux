import type { ManagedNativeScenarioContext } from './nativeScenario'
import { expect } from '@playwright/test'
import { AgentInputKind, AgentProvider, MessageSource } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { readNativeInputQueue } from './nativeInputQueueIdle'
import { readNativeMessageSnapshot } from './nativeMessages'
import { currentNativeAgent, nativeTextStep } from './nativeScenario'
import { retryUntilPass } from './retryUntilPass'
import { uniqueMarker } from './shellArguments'
import { observeSettledReceipts, waitForIdleSoundReceipt } from './turnEndSound'
import { assistantBubbles, sendMessage, waitForAgentIdle } from './ui'

export async function scheduledUsageRetry(context: ManagedNativeScenarioContext, agentId: string) {
  const queue = await readNativeInputQueue(context.leapmuxServer, agentId)
  expect(queue.items).toHaveLength(1)
  expect(queue.items[0]?.kind).toBe(AgentInputKind.AUTO_RETRY_USAGE_LIMIT)
  return Date.parse(queue.items[0]!.scheduledAt)
}

export async function expectRetrySettled(context: ManagedNativeScenarioContext, agentId: string, expectedInputs: number) {
  await retryUntilPass(async () => {
    const queue = await readNativeInputQueue(context.leapmuxServer, agentId)
    expect(queue.items).toEqual([])
  })
  // A dispatched continuation also leaves an empty queue. Count the actual accepted inputs.
  const { messages } = await readNativeMessageSnapshot(context, agentId)
  expect(messages.filter(message => message.source === MessageSource.USER)).toHaveLength(expectedInputs)
}

/** One failed service request. A native retry must recover without an extra Worker input. */
export async function exerciseAutomaticRetry(context: ManagedNativeScenarioContext, kind: 'server-error' | 'usage-limit' | 'scheduled-quota') {
  const { modelScript, page } = context
  const agent = await currentNativeAgent(context)
  const after = await observeSettledReceipts(page)
  const quotaResetAt = Math.floor(Date.now() / 1000) + 3600
  const error = kind === 'server-error'
    ? { status: 503, code: 'unavailable', message: 'Service unavailable' }
    : {
        status: 429,
        code: 'rate_limit_error',
        message: 'Individual quota reached. Resets in 1h.',
        quotaResetAt,
      }
  const answer = uniqueMarker('RECOVERED')
  const start = await modelScript.queue({ error }, nativeTextStep(context, answer))
  await sendMessage(page, modelScript.prompt('Complete this request after the service recovers.'))
  if (kind === 'scheduled-quota') {
    await waitForIdleSoundReceipt(page, { agentId: agent.id, after })
    const at = await scheduledUsageRetry(context, agent.id)
    expect(at).toBeGreaterThanOrEqual(quotaResetAt * 1000)
    expect(at).toBeLessThan((quotaResetAt + 90) * 1000)
    expect((await modelScript.status()).nextStep).toBe(start + 1)
    await sendMessage(page, modelScript.prompt('Try again now that the service has recovered.'))
  }
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)
  const failed = await modelScript.requestAt(start)
  const succeeded = await modelScript.requestAt(start + 1)
  if (context.provider === AgentProvider.DEVIN) {
    // A streaming Connect failure travels in the end envelope of an HTTP 200.
    expect(failed.response?.serviceError?.code).toBe(error.status === 503
      ? 'unavailable'
      : 'resource_exhausted')
  }
  else {
    expect(failed.response?.status).toBe(error.status)
  }
  expect(succeeded.response?.serviceError).toBeUndefined()
  expect(succeeded.response?.status).toBe(200)
  await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
  await expectRetrySettled(context, agent.id, kind === 'scheduled-quota'
    ? 2
    : 1)
}
