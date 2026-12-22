import { expect } from '@playwright/test'
import { grokTest } from '../grok-fixtures'
import { exerciseAutomaticRetry, expectRetrySettled, scheduledUsageRetry } from '../helpers/automaticRetry'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { openAgentInfoCard } from '../helpers/ui'
import { exhaustWeeklyLimit } from './weeklyLimit'

grokTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})

grokTest('queues one retry after the weekly reset and clears it on early recovery', async ({ native }) => {
  const { agent, sentAt } = await exhaustWeeklyLimit(native)
  const scheduledAt = await scheduledUsageRetry(native, agent.id)
  const delay = 4 * 24 * 60 * 60 * 1000
  expect(scheduledAt).toBeGreaterThanOrEqual(sentAt + delay)
  expect(scheduledAt).toBeLessThanOrEqual(Date.now() + delay + 30_000)

  await sendNativeAnswer(native, 'Retry after the limit clears.', 'WEEKLY-RECOVERED')
  await expectRetrySettled(native, agent.id, 2)
  const card = await openAgentInfoCard(native.page)
  await expect(card).not.toContainText('7-day rate limit')
})
