import { readFileSync } from 'node:fs'
import { chromium, expect } from '@playwright/test'
import { waitForWorkerPin } from '../tests/e2e/helpers/storage'
import { expandSidebarSection, loginViaUI, sidebarSectionHeader } from '../tests/e2e/helpers/ui'

const { hubUrl, workerId, username, password, adminUserId } = JSON.parse(readFileSync(0, 'utf8'))
const browser = await chromium.launch()
try {
  const context = await browser.newContext({ baseURL: hubUrl })
  const page = await context.newPage()
  await loginViaUI(page, username, password)
  const section = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(section)
  const row = section.locator(`[data-worker-id="${workerId}"]:visible`)
  // Ordinary inspection establishes the pin before opening the restricted menu.
  if (!adminUserId)
    throw new Error('The isolated login did not identify its account.')
  await waitForWorkerPin(page, { hubUrl, adminUserId }, workerId)
  await row.hover()
  await row.locator('button[aria-expanded]').click()
  await expect(row.getByTestId('worker-menu-stop')).toBeDisabled()
  await expect(row.getByTestId('worker-menu-stop')).toHaveAccessibleDescription(/Use the container manager/)
  await row.getByTestId('worker-menu-restart').click()
  const dialog = page.getByTestId('worker-lifecycle-dialog')
  await expect(dialog).toContainText('Recreate the container to change images')
  await dialog.getByTestId('worker-lifecycle-confirm').click()
  await expect(dialog).toContainText('The replacement reconnected with the same registration.')
}
finally {
  await browser.close()
}
