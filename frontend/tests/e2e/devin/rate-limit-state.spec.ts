import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { DEVIN_E2E_QUOTA } from '../helpers/devinSurface'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { closeComposerMenus, openAgentInfoCard, waitForNativeSettingsHydrated } from '../helpers/ui'

const WINDOWS = [
  { label: /^Daily quota at \d{4}-\d{2}-\d{2} \d{2}:\d{2} UTC$/, used: 100 - DEVIN_E2E_QUOTA.dailyRemainingPercent },
  { label: /^Weekly quota at \d{4}-\d{2}-\d{2} \d{2}:\d{2} UTC$/, used: 100 - DEVIN_E2E_QUOTA.weeklyRemainingPercent },
]

async function expectQuota(page: Page): Promise<void> {
  const popover = await openAgentInfoCard(page)
  for (const { label, used } of WINDOWS) {
    const row = popover.getByText(label).locator('..')
    await expect(row).toContainText(`${used}% used`)
    await expect(row).toContainText('resets in')
  }
  await closeComposerMenus(page)
}

// Devin sends no quota to a client. Its CLI writes the state of the account into its cache when it starts, so the card states
// the time of the value.
devinTest('shows both quota windows with the time of their value, also after a turn and a reload', async ({ native, page }) => {
  await waitForNativeSettingsHydrated(page)
  await expectQuota(page)
  await sendNativeAnswer(native, 'Reply once beside the quota of the account.', 'The turn beside the quota ended.')
  await expectQuota(page)
  await page.reload()
  await waitForNativeSettingsHydrated(page)
  await expectQuota(page)
})
