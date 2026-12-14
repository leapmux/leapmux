import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { cssAttributeValue } from './cssAttribute'

export async function openLocalDraft(page: Page, text: string, tile: Locator = page.locator('body')) {
  await tile.locator('[data-testid="new-tab-button"]:visible').first().click()
  const selectedDraft = tile.getByTestId('draft-tab').filter({
    has: page.getByRole('tab', { selected: true }),
  })
  const id = await selectedDraft.getAttribute('data-draft-id')
  expect(id).toBeTruthy()
  await tile.locator('[data-testid="launcher-editor"]:visible .ProseMirror').fill(text)
  return page.locator(`[data-testid="draft-tab"][data-draft-id="${cssAttributeValue(id!)}"]`)
}
