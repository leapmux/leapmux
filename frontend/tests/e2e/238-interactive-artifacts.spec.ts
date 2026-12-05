import type { Locator, Page } from '@playwright/test'
import { readFile } from 'node:fs/promises'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLILocalText, runCLIText } from './helpers/cli'
import { captureClipboardText } from './helpers/clipboardCapture'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, assistantBubbles, composerEditor, PLATFORM_MOD, tabById, userBubbles, visibleOnly, waitForEditorDraft } from './helpers/ui'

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

async function cellTextPoint(cell: Locator) {
  await cell.scrollIntoViewIfNeeded()
  return cell.evaluate((element) => {
    const range = document.createRange()
    range.selectNodeContents(element)
    const rect = range.getBoundingClientRect()
    return { x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 }
  })
}

async function selectCellText(page: Page, cell: Locator) {
  const point = await cellTextPoint(cell)
  await page.mouse.dblclick(point.x, point.y)
  await expect(visibleOnly(page.getByTestId('quote-selection-popover'))).toHaveCount(1)
}

function readCellSelection(cell: Locator) {
  return cell.evaluate((element) => {
    const selection = window.getSelection()
    if (selection === null)
      return null
    return {
      text: selection.toString(),
      anchorOffset: element.contains(selection.anchorNode)
        ? selection.anchorOffset
        : null,
      focusOffset: element.contains(selection.focusNode)
        ? selection.focusOffset
        : null,
    }
  })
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
  const originalCell = csv.getByRole('cell', { name: '0042' })
  await selectCellText(page, originalCell)
  const copyButton = visibleOnly(page.getByTestId('copy-selection-button'))
  expect(await captureClipboardText(page, () => copyButton.click())).toBe('0042')
  await originalCell.scrollIntoViewIfNeeded()
  const prefix = await originalCell.evaluate((element) => {
    const text = [...element.childNodes].find(node => node instanceof Text && node.data === '0042')
    if (!(text instanceof Text))
      throw new TypeError('The CSV value needs a text node.')
    const range = document.createRange()
    range.setStart(text, 0)
    range.setEnd(text, 2)
    const { left, right, top, height } = range.getBoundingClientRect()
    return { startX: left + 1, endX: right, y: top + height / 2 }
  })
  await page.mouse.move(prefix.startX, prefix.y)
  await page.mouse.down()
  await page.mouse.move(prefix.endX, prefix.y, { steps: 5 })
  await page.mouse.up()
  await expect.poll(() => readCellSelection(originalCell)).toEqual({ text: '00', anchorOffset: 0, focusOffset: 2 })
  await page.keyboard.press('Shift+ArrowRight')
  const inlineExcerpt = '004'
  await expect.poll(() => readCellSelection(originalCell)).toEqual({ text: inlineExcerpt, anchorOffset: 0, focusOffset: 3 })
  const inlineQuote = visibleOnly(page.getByTestId('quote-selection-button'))
  await expect(inlineQuote).toBeVisible()
  await page.keyboard.press('Tab')
  await expect(inlineQuote).toBeFocused()
  await page.keyboard.press('Enter')
  const draft = composerEditor(page)
  await expect(draft).toContainText('At CSV table v1, row 1:')
  await expect(draft.locator('blockquote')).toHaveText(inlineExcerpt)
  await expect(draft).toBeFocused()
  await page.keyboard.insertText('Keep this timing as a baseline.')
  await expect(draft.locator(':scope > p').last()).toHaveText('Keep this timing as a baseline.')

  const tileCount = await page.getByTestId('tab-list').and(page.locator(':visible')).count()
  await csv.getByRole('button', { name: 'Open in tab' }).click()
  expect(await page.getByTestId('tab-list').and(page.locator(':visible')).count()).toBe(tileCount)
  const viewer = page.getByRole('region', { name: 'CSV table' }).and(page.locator(':visible'))
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  const originalTabID = await page.getByRole('tab', { name: 'CSV table', selected: true }).getAttribute('data-tab-id')
  if (!originalTabID)
    throw new Error('The original CSV tab has no identity.')
  const originalRevisionId = await viewer.getAttribute('data-artifact-revision')
  const originalArtifactId = await viewer.getAttribute('data-artifact-id')
  if (!originalRevisionId || !originalArtifactId)
    throw new Error('The original CSV viewer has no exact revision address.')
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const original = await runCLIText(cli, [
    'artifact',
    'get',
    originalArtifactId,
    '--revision',
    originalRevisionId,
    '--source-tab',
    originalTabID,
  ])
  expect(original.code).toBe(0)
  expect(original.stdout).toMatch(/^Task,Seconds\nPackage,0042\n?$/u)
  const saved = page.waitForEvent('download')
  await viewer.getByRole('button', { name: 'Download original' }).click()
  const download = await saved
  expect(await readFile(await download.path(), 'utf8')).toMatch(/^Task,Seconds\nPackage,0042\n?$/u)
  const row = viewer.getByRole('button', { name: 'Select row 1', exact: true })
  await row.press('Enter')
  await expect(row).toHaveAttribute('aria-pressed', 'true')
  await expect(visibleOnly(page.getByTestId('quote-selection-popover'))).toHaveCount(1)
  await page.keyboard.press('Tab')
  const quote = visibleOnly(page.getByTestId('quote-selection-button'))
  await expect(quote).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(row).toBeFocused()
  await page.keyboard.press('Enter')
  await page.keyboard.press('Tab')
  await expect(quote).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(draft.locator('blockquote')).toHaveText([inlineExcerpt, 'Package | 0042'])
  await expect(draft).toBeFocused()
  await page.keyboard.insertText('Compare the whole row.')
  await expect(draft.locator(':scope > p').last()).toHaveText('Compare the whole row.')
  await waitForEditorDraft(page, leapmuxServer.adminUserId, 'Compare the whole row.')
  await page.reload()
  await expect(draft.locator('blockquote')).toHaveText([inlineExcerpt, 'Package | 0042'])
  await expect(draft).toContainText('Keep this timing as a baseline.')
  await expect(draft).toContainText('Compare the whole row.')
  const step = await modelScript.queue({ text: 'Saved updated data.\n\n```csv\nTask,Seconds\nPackage,0043\n```\n\n```csv\nTask,Seconds\nPackage,0044\n```' })
  await draft.locator(':scope > p').last().click()
  await draft.press('End')
  await page.keyboard.insertText(` ${modelScript.prompt('Replace the timing samples.')}`)
  await draft.press(`${PLATFORM_MOD}+Enter`)
  await modelScript.waitForSteps(step + 1)
  const sent = userBubbles(page).filter({ hasText: 'At CSV table v1, row 1:' })
  await expect(sent).toHaveCount(1)
  await expect(sent.locator('blockquote')).toHaveText([inlineExcerpt, 'Package | 0042'])
  await expect(sent).toContainText('Compare the whole row.')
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

  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the final package timing.',
    answer: 'Final package timing.\n\n```csv\nTask,Seconds\nPackage,0045\n```',
  })
  const finalReply = assistantBubbles(page).filter({ hasText: 'Final package timing.' })
  await finalReply.getByRole('button', { name: 'Save as revision' }).click()
  await dialog.getByRole('button', { name: 'Choose a base revision' }).click()
  await dialog.getByRole('menuitemradio', { name: /CSV table v1 · message \d+, block 4/u }).click()
  await expect(dialog.getByRole('button', { name: /CSV table v2 · message \d+/u })).toBeVisible()
  await dialog.getByRole('button', { name: 'Save revision', exact: true }).click()
  await finalReply.getByRole('button', { name: 'Open saved revision 3' }).click()
  await expect(viewer.getByRole('cell', { name: '0045' })).toBeVisible()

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

test('keeps a table reference link in its saved viewer', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the referenced build status.',
    answer: 'Build references\n\n| Check |\n| --- |\n| [Build status][ci] |\n\n[ci]: https://example.com/build',
  })
  const reply = assistantBubbles(page).filter({ hasText: 'Build references' })
  const link = reply.getByRole('link', { name: 'Build status' })
  await expect(link).toHaveAttribute('href', 'https://example.com/build')
  await reply.getByRole('button', { name: 'Open in tab' }).click()
  const savedLink = visibleOnly(page.getByRole('link', { name: 'Build status' }))
  await expect(savedLink).toHaveAttribute('href', 'https://example.com/build')
  await expect(reply).toBeHidden()
})

test('opens a nested diagram and copies the exact Markdown source', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const source = [
    'A nested CI diagram',
    '',
    '> - Review',
    '>',
    '>   ~~~~mermaid',
    '>   graph LR',
    '>     Build --> Deploy',
    '>   ~~~~',
  ].join('\n')
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show a diagram nested in a quote and list', answer: source })
  const bubble = assistantBubbles(page).filter({ hasText: 'A nested CI diagram' }).first()
  await bubble.getByRole('button', { name: 'Open in tab' }).click()
  const reader = page.getByRole('region', { name: 'Mermaid diagram' }).and(page.locator(':visible'))
  await expect(reader.locator('[data-mermaid-block] svg')).toBeVisible()
  await reader.getByRole('radio', { name: 'Source' }).click()
  const copy = reader.getByRole('button', { name: 'Copy source' })
  await expect(copy).toBeVisible()
  expect(await captureClipboardText(page, () => copy.click())).toBe([
    '~~~~mermaid',
    '>   graph LR',
    '>     Build --> Deploy',
    '>   ~~~~',
  ].join('\n'))
})

test.describe('artifact selection with touch', () => {
  test.use({ hasTouch: true })

  test('quotes the CSV cell selected by two taps', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Show the test timing.',
      answer: 'Saved touch fixture.\n\n```csv\nTask,Seconds\nPackage,0042\n```',
    })
    const bubble = assistantBubbles(page).filter({ hasText: 'Saved touch fixture.' })
    const csv = bubble.locator('[data-artifact-title="CSV table"]')
    const cell = csv.getByText('Package', { exact: true })
    const point = await cellTextPoint(cell)
    await page.touchscreen.tap(point.x, point.y)
    await page.touchscreen.tap(point.x, point.y)
    const quote = visibleOnly(page.getByTestId('quote-selection-button'))
    await expect(quote).toHaveCount(1)
    await quote.tap()
    const editor = composerEditor(page)
    await expect(editor).toContainText('At CSV table v1, row 1:')
    await expect(editor.locator('blockquote')).toHaveText('Package')
  })
})
