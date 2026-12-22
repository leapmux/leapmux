import { expect } from '@playwright/test'
import { grokTest } from '../grok-fixtures'
import { exerciseNativeQuotaHeaders } from '../helpers/nativeQuota'
import { messageContents, openAgentInfoCard, waitForAgentIdle } from '../helpers/ui'
import { expectNoRateLimitState } from '../helpers/unsupportedRateLimit'
import { exhaustWeeklyLimit, weeklyLimitMessage } from './weeklyLimit'

grokTest('proves a real native quota response without a quota window in the info card', async ({ native }) => {
  await expectNoRateLimitState(native, {
    relatedProof: () => exerciseNativeQuotaHeaders(native),
  })
})

grokTest('shows the exhausted weekly window and a readable refusal before and after reload', async ({ native }) => {
  const { page } = native
  await exhaustWeeklyLimit(native)
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await waitForAgentIdle(page)
    }
    await expect(messageContents(page).filter({ hasText: 'API retry' })).toHaveCount(1)
    await expect(messageContents(page).filter({ hasText: weeklyLimitMessage })).toHaveCount(1)
    await expect(messageContents(page).filter({ hasText: /json-rpc error|usage_pricing_required/ })).toHaveCount(0)
    const card = await openAgentInfoCard(page)
    await expect(card).toContainText('7-day rate limit (estimated reset)')
    await expect(card).toContainText('Exceeded, resets in')
  }
})
