import type { Locator, Page } from '@playwright/test'
import { readFile } from 'node:fs/promises'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { captureClipboardText } from './helpers/clipboardCapture'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, assistantBubbles, composerEditor, csvBaseRevisionOption, PLATFORM_MOD, readAttached, selectedTabRow, tabById, userBubbles, visibleOnly, waitForEditorDraft } from './helpers/ui'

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
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the build diagrams and tables', answer: sample })
  const bubble = assistantBubbles(page).filter({ hasText: 'Saved build diagrams and data' }).first()
  await expect(bubble.locator('[data-mermaid-block] svg')).toHaveCount(2)
  await expect(bubble.getByRole('button', { name: 'Turn into Artifact' })).toHaveCount(5)
  await expect(bubble.getByRole('button', { name: 'Add as Version…' })).toHaveCount(5)
  await bubble.locator('[data-artifact-title="Mermaid diagram"]').first().getByRole('button', { name: 'Turn into Artifact' }).click()
  const diagramReader = page.getByRole('region', { name: 'Mermaid diagram' }).and(page.locator(':visible'))
  await expect(diagramReader.locator('[data-mermaid-block] svg')).toBeVisible()
  await agentTabs(page).first().click()
  await expect(bubble.getByRole('cell', { name: '0007' })).toBeVisible()
  const csv = bubble.locator('[data-artifact-title="CSV table"]')
  const tileCount = await page.getByTestId('tab-list').and(page.locator(':visible')).count()
  await csv.getByRole('button', { name: 'Turn into Artifact' }).click()
  expect(await page.getByTestId('tab-list').and(page.locator(':visible')).count()).toBe(tileCount)
  const viewer = page.getByRole('region', { name: 'CSV table' }).and(page.locator(':visible'))
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  await agentTabs(page).first().click()
  await expect(csv.getByRole('button', { name: 'Open in Tab' })).toBeVisible()
  const originalCell = csv.getByRole('cell', { name: '0042' })
  await selectCellText(page, originalCell)
  const copyButton = visibleOnly(page.getByTestId('copy-selection-button'))
  expect(await captureClipboardText(page, () => copyButton.click())).toBe('0042')
  await originalCell.scrollIntoViewIfNeeded()
  const prefix = await readAttached(originalCell, 'the original CSV cell', (cells) => {
    const element = cells.find(cell => cell.isConnected)
    if (element === undefined)
      return null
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

  await csv.getByRole('button', { name: 'Open in Tab' }).click()
  expect(await page.getByTestId('tab-list').and(page.locator(':visible')).count()).toBe(tileCount)
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  const originalTabID = await selectedTabRow(page, 'CSV table').getAttribute('data-tab-id')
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
  await viewer.getByRole('button', { name: 'Download Original' }).click()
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
  // The library can hold another version 1 with the same title.
  // Save a second table so a title-only selection cannot pass by chance.
  const other = updatedReply.locator('[data-artifact-title="CSV table"]').filter({
    has: page.getByRole('cell', { name: '0043' }),
  })
  await other.getByRole('button', { name: 'Turn into Artifact' }).click()
  await expect(viewer.getByRole('cell', { name: '0043' })).toBeVisible()
  await agentTabs(page).first().click()
  const replacement = updatedReply.locator('[data-artifact-title="CSV table"]').filter({
    has: page.getByRole('cell', { name: '0044' }),
  })
  await expect(replacement).toBeVisible()
  await replacement.getByRole('button', { name: 'Add as Version…' }).click()
  const dialog = page.getByRole('dialog', { name: 'Save as Version' })
  await dialog.getByRole('button', { name: 'Choose a base version' }).click()
  await csvBaseRevisionOption(dialog, originalRevisionId).click()
  await dialog.getByRole('button', { name: 'Save Version', exact: true }).click()
  await replacement.getByRole('button', { name: 'Open Saved Version 2' }).click()
  await expect(viewer.getByRole('cell', { name: '0044' })).toBeVisible()
  const promotedTabID = await selectedTabRow(page, 'CSV table').getAttribute('data-tab-id')
  expect(promotedTabID).toBe(originalTabID)
  await page.reload()
  await expect(viewer.getByRole('cell', { name: '0044' })).toBeVisible()
  // Selecting Version 1 switches the same tab back in place without opening a new tab.
  const versionTrigger = viewer.getByTestId('artifact-version-trigger')
  await expect(versionTrigger).toHaveText('Version 2')
  await versionTrigger.click()
  await viewer.getByRole('menuitemradio', { name: /^Version 1\b/u }).click()
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  expect(await selectedTabRow(page, 'CSV table').getAttribute('data-tab-id')).toBe(originalTabID)
  // The newer version adds a second button beside the title.
  await viewer.evaluate((el) => {
    el.style.maxWidth = '240px'
  })
  await expect(versionTrigger).toHaveText('v1')
  const update = await viewer.getByRole('button', { name: 'View Version 2' }).boundingBox()
  const modes = await viewer.getByRole('radiogroup', { name: 'Artifact view' }).boundingBox()
  expect(update!.x + update!.width <= modes!.x || update!.y + update!.height <= modes!.y).toBe(true)
  expect((await viewer.getByRole('heading', { name: 'CSV table' }).boundingBox())!.width).toBeGreaterThan(20)
  await viewer.evaluate(el => el.style.removeProperty('max-width'))
  const desktopViewport = page.viewportSize()
  if (desktopViewport === null)
    throw new Error('The artifact reader test requires a viewport.')
  await page.setViewportSize({ width: 390, height: 700 })
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  const more = viewer.getByRole('button', { name: 'More Artifact Actions' })
  await more.press('Enter')
  await expect(page.getByRole('menuitem', { name: 'Download Original' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(more).toBeFocused()
  await page.setViewportSize(desktopViewport)
  await viewer.getByRole('button', { name: 'Back to Message' }).click()
  await expect(agentTabs(page).first()).toHaveAttribute('aria-selected', 'true')
  await expect(bubble.locator('[data-artifact-title="CSV table"]').getByRole('button', { name: 'Open in Tab' })).toBeVisible()

  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the final package timing.',
    answer: 'Final package timing.\n\n```csv\nTask,Seconds\nPackage,0045\n```',
  })
  const finalReply = assistantBubbles(page).filter({ hasText: 'Final package timing.' })
  await finalReply.getByRole('button', { name: 'Add as Version…' }).click()
  await dialog.getByRole('button', { name: 'Choose a base version' }).click()
  await dialog.getByRole('menuitemradio', { name: /CSV table v2 · message \d+/u }).last().click()
  await expect(dialog.getByRole('button', { name: /CSV table v2 · message \d+/u })).toBeVisible()
  await dialog.getByRole('button', { name: 'Save Version', exact: true }).click()
  await finalReply.getByRole('button', { name: 'Open Saved Version 3' }).click()
  await expect(viewer.getByRole('cell', { name: '0045' })).toBeVisible()
  expect(await selectedTabRow(page, 'CSV table').getAttribute('data-tab-id')).toBe(originalTabID)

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
  await reply.getByRole('button', { name: 'Turn into Artifact' }).click()
  const savedLink = visibleOnly(page.getByRole('link', { name: 'Build status' }))
  await expect(savedLink).toHaveAttribute('href', 'https://example.com/build')
  await expect(reply).toBeHidden()
})

test('opens distinct Mermaid diagrams in image tabs and restores them without saving artifacts', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const savedDiagrams = async () => {
    const result = await runCLI(cli, ['artifact', 'list', '--worker', leapmuxServer.workerId, '--kind', 'mermaid']) as {
      artifacts: Array<{ artifactId: string }>
    }
    return result.artifacts.map(item => item.artifactId).sort()
  }
  const before = await savedDiagrams()
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the build and review workflows.',
    answer: 'Two diagrams\n\n```mermaid\ngraph LR\n  Build --> Deploy\n```\n\n> ```mermaid\n> graph LR\n>   Plan --> Review\n> ```',
  })
  const bubble = assistantBubbles(page).filter({ hasText: 'Two diagrams' })
  const dialog = page.getByRole('dialog', { name: 'Mermaid diagram' })
  const surface = visibleOnly(page.locator('[data-panzoom-surface]'))
  const openDiagram = async (index: number, label: string) => {
    await bubble.getByRole('button', { name: 'Expand Diagram' }).nth(index).click()
    await expect(dialog.locator('[data-viewer-header] h2')).toHaveText('Mermaid diagram')
    await dialog.getByRole('button', { name: 'Open in Tab' }).click()
    await expect(dialog).toBeHidden()
    await expect(selectedTabRow(page)).toHaveAttribute('data-tab-type', 'image')
    await expect(surface).toContainText(label)
    return selectedTabRow(page).getAttribute('data-tab-id')
  }
  const second = await openDiagram(1, 'Review')
  await agentTabs(page).first().click()
  const first = await openDiagram(0, 'Deploy')
  expect(first).not.toBe(second)
  await agentTabs(page).first().click()
  expect(await openDiagram(1, 'Review')).toBe(second)
  await page.reload()
  await expect(surface).toContainText('Review')
  const header = visibleOnly(page.getByTestId('image-tab-header'))
  await expect(header.getByRole('button', { name: 'Download SVG' })).toBeVisible()
  const source = await captureClipboardText(page, () => header.getByRole('button', { name: 'Copy Source' }).click())
  expect(source).toContain('Plan --> Review')
  expect(source).not.toContain('Deploy')
  expect(await savedDiagrams()).toEqual(before)
  await agentTabs(page).first().click()
  await expect(bubble.getByRole('button', { name: 'Turn into Artifact' })).toHaveCount(2)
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
  const expand = bubble.getByRole('button', { name: 'Expand Diagram' })
  const dialog = page.getByRole('dialog', { name: 'Mermaid diagram' })
  const reader = page.getByRole('region', { name: 'Mermaid diagram' }).and(page.locator(':visible'))
  const openDiagram = async () => {
    await expand.click()
    await expect(dialog.getByRole('button', { name: 'Copy Source' })).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Download SVG' })).toBeVisible()
    await dialog.getByRole('button', { name: 'Open in Tab' }).click()
    await expect(dialog).toBeHidden()
    await expect(reader.locator('[data-mermaid-block] svg')).toBeVisible()
    await expect(reader.getByRole('button', { name: 'Copy Source' })).toBeVisible()
    await expect(reader.getByRole('button', { name: 'Download SVG' })).toBeVisible()
  }
  await bubble.getByRole('button', { name: 'Turn into Artifact' }).click()
  await expect(reader.locator('[data-mermaid-block] svg')).toBeVisible()
  const revision = await reader.getAttribute('data-artifact-revision')
  expect(revision).toBeTruthy()
  await agentTabs(page).first().click()
  await openDiagram()
  await expect(reader).toHaveAttribute('data-artifact-revision', revision!)
  await reader.getByRole('radio', { name: 'Source' }).click()
  const copy = reader.getByRole('button', { name: 'Copy Source' })
  await expect(copy).toBeVisible()
  expect(await captureClipboardText(page, () => copy.click())).toBe([
    '~~~~mermaid',
    '>   graph LR',
    '>     Build --> Deploy',
    '>   ~~~~',
  ].join('\n'))
})

test('scrolls long artifact content while keeping the top header pinned', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const rows = Array.from({ length: 60 }, (_, index) => `| Row ${index + 1} | Value ${index + 1} |`).join('\n')
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show a long table.',
    answer: `Long table fixture\n\n| Item | Detail |\n| --- | --- |\n${rows}`,
  })
  const reply = assistantBubbles(page).filter({ hasText: 'Long table fixture' }).first()
  await reply.getByRole('button', { name: 'Turn into Artifact' }).click()

  const reader = page.getByRole('region', { name: 'Table' }).and(page.locator(':visible'))
  const header = reader.getByTestId('artifact-tab-header')
  const content = reader.getByTestId('artifact-tab-content')
  await expect(header).toBeVisible()
  await expect(content.getByRole('cell', { name: 'Row 1', exact: true })).toBeVisible()

  const headerBefore = await header.boundingBox()
  expect(headerBefore).not.toBeNull()
  expect(headerBefore!.height).toBeLessThanOrEqual(48)

  const metricsBefore = await content.evaluate(el => ({
    clientHeight: el.clientHeight,
    scrollHeight: el.scrollHeight,
    scrollTop: el.scrollTop,
  }))
  expect(metricsBefore.scrollHeight).toBeGreaterThan(metricsBefore.clientHeight)

  const scrollTopAfter = await content.evaluate((el) => {
    el.scrollTop = el.scrollHeight
    return el.scrollTop
  })
  expect(scrollTopAfter).toBeGreaterThan(0)

  const headerAfter = await header.boundingBox()
  expect(headerAfter).not.toBeNull()
  expect(Math.abs(headerAfter!.y - headerBefore!.y)).toBeLessThanOrEqual(1)
  await expect(content.getByRole('cell', { name: 'Row 60', exact: true })).toBeInViewport()

  // Switching to another tab and back preserves the artifact reader's scroll position.
  const artifactTabId = await selectedTabRow(page, 'Table').getAttribute('data-tab-id')
  expect(artifactTabId).toBeTruthy()
  await agentTabs(page).first().click()
  await expect(reply).toBeVisible()
  await tabById(page, artifactTabId!).click()
  await expect(content.getByRole('cell', { name: 'Row 60', exact: true })).toBeInViewport()
  const scrollTopRestored = await content.evaluate(el => el.scrollTop)
  expect(scrollTopRestored).toBe(scrollTopAfter)

  // Verify the header stays on a single row at mobile width (390px) without overflow.
  const desktopViewport = page.viewportSize()
  expect(desktopViewport).not.toBeNull()
  await page.setViewportSize({ width: 390, height: 700 })
  const headerMobile = await header.boundingBox()
  expect(headerMobile).not.toBeNull()
  expect(headerMobile!.height).toBeLessThanOrEqual(48)
  const mobileOverflow = await header.evaluate(el => el.scrollWidth - el.clientWidth)
  expect(mobileOverflow).toBeLessThanOrEqual(1)
  await expect(header.getByRole('button', { name: 'More Artifact Actions' })).toBeVisible()
  await expect(header.getByRole('button', { name: 'Back to Message' })).toBeVisible()
  await page.setViewportSize(desktopViewport!)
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
    await csv.getByRole('button', { name: 'Turn into Artifact' }).tap()
    await expect(page.getByRole('region', { name: 'CSV table' }).and(page.locator(':visible'))).toBeVisible()
    await agentTabs(page).first().tap()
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
