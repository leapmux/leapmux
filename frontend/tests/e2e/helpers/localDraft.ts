import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { cssAttributeValue } from './cssAttribute'

/**
 * Open a new launcher draft in `tile`, type `text` into its prompt, and return its tab.
 *
 * A draft in a small tile opens in the full view over all the tiles. The helper leaves that view again, so the caller
 * gets the same layout for each tile size.
 */
export async function openLocalDraft(page: Page, text: string, tile: Locator = page.locator('body')) {
  await tile.locator('[data-testid="new-tab-button"]:visible').first().click()
  const selectedDraft = tile.getByTestId('draft-tab').filter({
    has: page.getByRole('tab', { selected: true }),
  })
  const id = await selectedDraft.getAttribute('data-draft-id')
  expect(id).toBeTruthy()
  const ofDraft = `[data-draft-id="${cssAttributeValue(id!)}"]`
  const launcher = page.locator(`[data-testid="tab-launcher"]${ofDraft}:visible`)
  await launcher.locator('[data-testid="launcher-editor"] .ProseMirror').fill(text)
  if (await launcher.getAttribute('data-full') === 'true') {
    await page.getByTestId('launcher-full-view-close').click()
    await expect(page.getByTestId('launcher-full-view')).toHaveCount(0)
  }
  return page.locator(`[data-testid="draft-tab"]${ofDraft}`)
}
