import { expect } from '@playwright/test'
import { AgentInputKind } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { grokTest } from '../grok-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { readNativeInputQueue } from '../helpers/nativeInputQueueIdle'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { openAgentInfoCard } from '../helpers/ui'
import { exhaustWeeklyLimit } from './weeklyLimit'

grokTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})

grokTest('queues one retry after the weekly reset and clears it on early recovery', async ({ native }) => {
  const { agent, sentAt } = await exhaustWeeklyLimit(native)
  const queue = await readNativeInputQueue(native.leapmuxServer, agent.id)
  expect(queue.items).toHaveLength(1)
  expect(queue.items[0]?.kind).toBe(AgentInputKind.AUTO_RETRY_USAGE_LIMIT)
  const scheduledAt = Date.parse(queue.items[0]!.scheduledAt)
  const delay = 4 * 24 * 60 * 60 * 1000
  expect(scheduledAt).toBeGreaterThanOrEqual(sentAt + delay)
  expect(scheduledAt).toBeLessThanOrEqual(Date.now() + delay + 30_000)

  await sendNativeAnswer(native, 'Retry after the limit clears.', 'WEEKLY-RECOVERED')
  await retryUntilPass(async () => {
    expect((await readNativeInputQueue(native.leapmuxServer, agent.id)).items).toEqual([])
  })
  const card = await openAgentInfoCard(native.page)
  await expect(card).not.toContainText('7-Day Rate Limit')
})
