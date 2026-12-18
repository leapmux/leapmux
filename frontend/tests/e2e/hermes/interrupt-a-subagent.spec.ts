import { expect } from '@playwright/test'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { openChildTabFromRow, stopChildWithInterrupt } from '../helpers/subagentRegistry'
import { tabById } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { runningChild } from './childScenario'

hermesTest('interrupts only the running child and leaves its parent able to accept a prompt', async ({ native }) => {
  const { page } = native
  const child = await runningChild(native)
  await openChildTabFromRow(page, child.row)
  await stopChildWithInterrupt(page, child.row, 'interrupted')
  await expect(page.locator('[data-testid="result-divider"]:visible').filter({ hasText: /interrupted/i })).toHaveCount(1)
  await tabById(page, child.parentId).click()
  // Hermes reports the interrupted child to the parent in a turn of its own.
  await child.waitForReport()
  await sendNativeAnswer(native, 'Continue the parent after the child interruption.', 'The native parent remained available.')
  await page.reload()
  await expect(child.row).toHaveAttribute('data-status', 'interrupted')
})
