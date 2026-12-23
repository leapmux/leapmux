import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { exerciseContextUsage } from '../helpers/contextUsage'
import { openAgentInfoCard, sendMessage, waitForAgentIdle } from '../helpers/ui'

claudeTest('shows native context usage and restores it after reload', async ({ native }) => {
  await exerciseContextUsage(native)
})

claudeTest('measures the context against the compaction threshold that /autocompact changes', async ({ native }) => {
  const { page } = native
  await exerciseContextUsage(native)
  // Claude Code reserves 33,000 tokens of every window. 150K is below the window of each model, and above the 100K minimum.
  await sendMessage(page, '/autocompact 150k')
  await waitForAgentIdle(page)
  // 12,040 of the 117,000 tokens that start a compaction are 10%. They are 8% of the window.
  const row = /Context\s*12\.0k \/ 150\.0k \(10%, compacts at 117\.0k\)/
  await expect(await openAgentInfoCard(page)).toContainText(row)
  await page.reload()
  await expect(await openAgentInfoCard(page)).toContainText(row)
})
