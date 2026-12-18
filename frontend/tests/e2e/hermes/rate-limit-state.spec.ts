import { expect } from '@playwright/test'
import { exerciseNativeQuotaHeaders, exerciseNativeQuotaRefusal } from '../helpers/nativeQuota'
import { messageContents, openAgentInfoCard } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

// Hermes reads the quota headers of the model service and passes them on with the usage of the session.
hermesTest('shows the quota window that the model service reported, before and after reload', async ({ native }) => {
  const { page } = native
  await exerciseNativeQuotaHeaders(native)
  for (const reload of [false, true]) {
    if (reload)
      await page.reload()
    const card = await openAgentInfoCard(page)
    // The service states that no request remains in this minute.
    await expect(card).toContainText(/Requests per minute\s*Exceeded/)
  }
})

hermesTest('waits after a quota refusal and completes the turn', async ({ native }) => {
  await exerciseNativeQuotaRefusal(native, {
    error: { status: 429, message: 'Rate limit reached for requests.' },
    queueAfterFailure: 'running',
    receiptProof: request => expect(request.response?.status).toBe(429),
  })
  await expect(messageContents(native.page).filter({ hasText: /API retry.*succeeded/ })).toHaveCount(1)
})
