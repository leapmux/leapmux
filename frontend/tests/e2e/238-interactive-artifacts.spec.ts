import type { Locator, Page } from '@playwright/test'
import { readFile } from 'node:fs/promises'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLILocalText, runCLIText } from './helpers/cli'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, assistantBubbles, composerEditor, PLATFORM_MOD, tabById, userBubbles } from './helpers/ui'

const sample = [
  'Saved build diagrams and data',
  '',
  '```mermaid',
  'flowchart LR',
  '  Build --> Deploy',
  '```',
  '',
  '```mermaid',
  'flowchart LR',
  '  Plan --> Review',
  '```',
  '',
  '| Check | Result |',
  '| --- | --- |',
  '| tests | passed |',
  '',
  '```csv',
  'Task,Seconds',
  'Package,0042',
  '```',
  '',
  '```tsv',
  'Agent\tSequence',
  'Runner\t0007',
  '```',
].join('\n')

async function quoteCell(page: Page, cell: Locator) {
  await cell.scrollIntoViewIfNeeded()
  await cell.evaluate((element) => {
    if (!(element instanceof HTMLElement))
      throw new TypeError('The selected cell must be an HTML element.')
    element.tabIndex = -1
    element.focus({ preventScroll: true })
    const range = document.createRange()
    range.selectNodeContents(element)
    const selection = window.getSelection()!
    selection.removeAllRanges()
    selection.addRange(range)
    element.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, composed: true }))
  })
  const quote = page.getByTestId('quote-selection-button').and(page.locator(':visible'))
  await expect(quote).toBeVisible()
  await page.keyboard.press('Tab')
  await expect(quote).toBeFocused()
  await page.keyboard.press('Enter')
}

test('opens inline visuals and quotes and promotes an exact CSV revision without splitting the tile', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace
  const schema = await runCLILocalText(['artifact', 'report-schema'])
  expect(schema.code).toBe(0)
  expect(JSON.parse(schema.stdout)).toMatchObject({ title: 'LeapMux artifact report' })
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the build diagrams and tables', answer: sample })
  const bubble = assistantBubbles(page).filter({ hasText: 'Saved build diagrams and data' }).first()
  await expect(bubble.locator('[data-mermaid-block] svg')).toHaveCount(2)
  await expect(bubble.getByRole('button', { name: 'Open in tab' })).toHaveCount(5)
  await bubble.locator('[data-artifact-title="Mermaid diagram"]').first().getByRole('button', { name: 'Open in tab' }).click()
  const diagramReader = page.getByRole('region', { name: 'Mermaid diagram' }).and(page.locator(':visible'))
  await expect(diagramReader.locator('[data-mermaid-block] svg')).toBeVisible()
  await agentTabs(page).first().click()
  await expect(bubble.getByRole('cell', { name: '0007' })).toBeVisible()
  const csv = bubble.locator('[data-artifact-title="CSV table"]')
  await quoteCell(page, csv.getByRole('cell', { name: '0042' }))
  const draft = composerEditor(page)
  await expect(draft).toContainText('At CSV table v1, row 1:')
  await expect(draft).toContainText('0042')

  const tileCount = await page.getByTestId('tab-list').and(page.locator(':visible')).count()
  await csv.getByRole('button', { name: 'Open in tab' }).click()
  expect(await page.getByTestId('tab-list').and(page.locator(':visible')).count()).toBe(tileCount)
  const viewer = page.getByRole('region', { name: 'CSV table' }).and(page.locator(':visible'))
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  const originalTabID = await page.getByRole('tab', { name: 'CSV table', selected: true }).getAttribute('data-tab-id')
  if (!originalTabID)
    throw new Error('The original CSV tab has no identity.')
  const saved = page.waitForEvent('download')
  await viewer.getByRole('button', { name: 'Download original' }).click()
  const download = await saved
  expect(await readFile(await download.path(), 'utf8')).toMatch(/^Task,Seconds\nPackage,0042\n?$/u)
  await quoteCell(page, viewer.getByRole('cell', { name: '0042' }))
  await expect(draft).toContainText('At CSV table v1, row 1:')
  const step = await modelScript.queue({ text: 'Saved updated data.\n\n```csv\nTask,Seconds\nPackage,0043\n```\n\n```csv\nTask,Seconds\nPackage,0044\n```' })
  await page.keyboard.insertText(modelScript.prompt('Replace the timing samples.'))
  await draft.press(`${PLATFORM_MOD}+Enter`)
  await modelScript.waitForSteps(step + 1)
  await expect(userBubbles(page).filter({ hasText: 'At CSV table v1, row 1:' })).toHaveCount(1)
  const updatedReply = assistantBubbles(page).filter({ hasText: 'Saved updated data.' })
  const replacement = updatedReply.locator('[data-artifact-title="CSV table"]').filter({
    has: page.getByRole('cell', { name: '0044' }),
  })
  await expect(replacement).toBeVisible()
  await replacement.getByRole('button', { name: 'Save as revision' }).click()
  const dialog = page.getByRole('dialog', { name: 'Save as revision' })
  await dialog.getByRole('button', { name: 'Choose a base revision' }).click()
  await dialog.getByRole('menuitemradio', { name: /CSV table v1 · message \d+, block 4/u }).click()
  await dialog.getByRole('button', { name: 'Save revision', exact: true }).click()
  await replacement.getByRole('button', { name: 'Open saved revision 2' }).click()
  await expect(viewer.getByRole('cell', { name: '0044' })).toBeVisible()
  const promotedTabID = await page.getByRole('tab', { name: 'CSV table', selected: true }).getAttribute('data-tab-id')
  if (!promotedTabID || promotedTabID === originalTabID)
    throw new Error('The promoted CSV needs its own revision tab.')
  await page.reload()
  await expect(viewer.getByRole('cell', { name: '0044' })).toBeVisible()
  await tabById(page, originalTabID).click()
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  const desktopViewport = page.viewportSize()
  if (desktopViewport === null)
    throw new Error('The artifact reader test requires a viewport.')
  await page.setViewportSize({ width: 390, height: 700 })
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  const more = viewer.getByRole('button', { name: 'More artifact actions' })
  await more.press('Enter')
  await expect(page.getByRole('menuitem', { name: 'Download original' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(more).toBeFocused()
  await page.setViewportSize(desktopViewport)
  await viewer.getByRole('button', { name: 'Back to message' }).click()
  await expect(agentTabs(page).first()).toHaveAttribute('aria-selected', 'true')
  await expect(bubble.locator('[data-artifact-title="CSV table"]').getByRole('button', { name: 'Open in tab' })).toBeVisible()

  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const closed = await runCLIText(cli, [
    'artifact',
    'close-view',
    '--worker-id',
    leapmuxServer.workerId,
    '--tab-id',
    originalTabID,
  ])
  expect(closed.code).toBe(0)
  await expect(tabById(page, originalTabID)).toHaveCount(0)
  await tabById(page, promotedTabID).click()
  await expect(viewer.getByRole('cell', { name: '0044' })).toBeVisible()
})
