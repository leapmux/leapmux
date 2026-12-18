import { expect } from '@playwright/test'
import { withCleanup } from '../helpers/cleanup'
import { openChildTabFromRow } from '../helpers/subagentRegistry'
import { messageContents, tabById, toolCallRow, userBubbles } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { runningChild } from './childScenario'

hermesTest('opens a separate native child tab and keeps its own messages after reload', async ({ native }) => {
  const { page } = native
  const child = await runningChild(native)
  await withCleanup(async () => {
    expect(await openChildTabFromRow(page, child.row)).toBe(child.childId)
    await expect(userBubbles(page).filter({ hasText: child.task })).toHaveCount(1)
    await expect(toolCallRow(page, child.readCallId)).toBeVisible()
    await expect(messageContents(page).filter({ hasText: child.fileText }).first()).toBeVisible()
    await tabById(page, child.parentId).click()
    await expect(toolCallRow(page, child.readCallId)).toHaveCount(0)
  }, child.finish)
  await tabById(page, child.childId).click()
  for (const reload of [false, true]) {
    if (reload)
      await page.reload()
    await expect(messageContents(page).filter({ hasText: child.report })).toHaveCount(1)
    await expect(userBubbles(page).filter({ hasText: child.task })).toHaveCount(1)
  }
})
