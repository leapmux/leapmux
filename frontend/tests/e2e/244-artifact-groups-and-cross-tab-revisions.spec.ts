import type { Locator, Page } from '@playwright/test'
import type { ModelScript } from './helpers/modelScriptFixture'
import { Buffer } from 'node:buffer'
import { cp, mkdir, readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { test as base } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { captureClipboardText } from './helpers/clipboardCapture'
import { settleFrames } from './helpers/frames'
import { approveNativeToolsUntil } from './helpers/nativeToolExecution'
import { withNativeWorker } from './helpers/nativeWorker'
import { encodePng } from './helpers/png'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { agentTabs, archiveWorkspaceViaUI, openWorkspace, selectedTabRow, sendMessage, tabById, visibleOnly, waitForAgentIdle } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { initGitRepo } from './helpers/worktree'

const TITLE = 'Checkout Flow Verification'

/** An image of one color. Each size is above the limit of a thumbnail, so the Worker must make one. */
function solidPng(width: number, height: number, rgb: readonly [number, number, number]): Buffer {
  const row = Buffer.alloc(1 + width * 3)
  row.fill(Buffer.from(rgb), 1)
  return encodePng({ width, height, colorType: 2, scanlines: Buffer.alloc(row.length * height).fill(row) })
}

/** Write the eight results of one checkout. `shade` makes the first screenshot of two checkouts differ. */
async function writeResults(directory: string, shade: number): Promise<void> {
  const results = join(directory, 'results')
  await mkdir(join(results, 'desktop'), { recursive: true })
  await mkdir(join(results, 'mobile'), { recursive: true })
  await writeFile(join(results, 'summary.md'), '# Audit result\n\nAll six captures passed. See [the notes](notes.txt).\n')
  await writeFile(join(results, 'timings.csv'), 'viewport,step,p95_ms\n1440x900,cart,142\n390x844,cart,189\n')
  const steps = ['step-1-cart', 'step-2-payment', 'step-3-receipt']
  for (const [index, step] of steps.entries()) {
    const color = [index === 0 ? shade : 20, 110 + index * 40, 110] as const
    await writeFile(join(results, 'desktop', `${step}.png`), solidPng(1440, 900, color))
    await writeFile(join(results, 'mobile', `${step}.png`), solidPng(390, 844, color))
  }
}

const test = base.extend<{ agentWorkingDir: string }>({
  agentWorkingDir: async ({}, use) => {
    const directory = createTestDirectory('artifact-groups-')
    initGitRepo(directory)
    await writeFile(join(directory, 'notes.txt'), 'Notes of the first checkout\n')
    await writeResults(directory, 20)
    await use(directory)
  },
})

/** Let the agent of the selected tab run the commands in one turn. */
async function runInAgentTab(page: Page, modelScript: ModelScript, prompt: string, commands: ReturnType<typeof bashToolCall>[]): Promise<void> {
  const step = await modelScript.queue({ toolCalls: commands }, { text: `Finished: ${prompt}` })
  await sendMessage(page, modelScript.prompt(prompt))
  await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
  await modelScript.waitForSteps(step + 2)
  await waitForAgentIdle(page)
}

async function publishGroup(page: Page, modelScript: ModelScript, title = TITLE): Promise<{ card: Locator, groupId: string }> {
  await runInAgentTab(page, modelScript, 'Publish the results as one group.', [
    bashToolCall(AgentProvider.CLAUDE_CODE, 'publish-group', `leapmux artifact group publish results --title "${title}" --summary "Six viewport captures" --json`),
  ])
  const card = visibleOnly(page.locator('section[data-artifact-group]'))
  await expect(card).toHaveCount(1)
  const groupId = await card.getAttribute('data-artifact-group')
  if (!groupId)
    throw new Error('The group card has no group ID.')
  return { card, groupId }
}

const groupTab = (page: Page) => visibleOnly(page.getByTestId('artifact-group-tab'))
const treeItem = (page: Page, name: string) => groupTab(page).getByRole('treeitem', { name, exact: true })
const treeRow = (page: Page, name: string) => treeItem(page, name).locator('> div').first()
const leafCards = (page: Page) => groupTab(page).locator('[data-artifact-group-leaf]')
const shownArtifact = (page: Page) => groupTab(page).locator('[data-artifact-revision]')

/** The number of images in `scope` that the browser decoded. */
function loadedImages(scope: Locator): Promise<number> {
  return scope.locator('img').evaluateAll(images =>
    images.filter(image => image instanceof HTMLImageElement && image.complete && image.naturalWidth > 0).length)
}

/** The names of the entries of a ZIP file, from its central directory. */
function zipEntryNames(bytes: Buffer): string[] {
  const names: string[] = []
  const signature = Buffer.from([0x50, 0x4B, 0x01, 0x02])
  for (let at = bytes.indexOf(signature); at >= 0; at = bytes.indexOf(signature, at + 4)) {
    const length = bytes.readUInt16LE(at + 28)
    names.push(bytes.subarray(at + 46, at + 46 + length).toString('utf8'))
  }
  return names.toSorted()
}

/** One entry of `leapmux artifact group get --json`. */
interface GroupEntry {
  path: string
  artifactId?: string
  revisionId?: string
  groupId?: string
  revision?: number
  children?: GroupEntry[]
}

function flatEntries(entries: readonly GroupEntry[]): GroupEntry[] {
  return entries.flatMap(entry => [entry, ...flatEntries(entry.children ?? [])])
}

test('shows one card for a published folder, and lists the group in the sidebar and the library', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace
  const { card, groupId } = await publishGroup(page, modelScript)
  await expect(card).toContainText('8 items · 2 subgroups')
  await expect(card).toContainText('6 Images')
  // One card stands for all eight artifacts.
  await expect(visibleOnly(page.locator('[data-artifact-id]'))).toHaveCount(0)

  const strip = card.getByRole('list', { name: 'Image previews' })
  await strip.scrollIntoViewIfNeeded()
  await expect.poll(() => loadedImages(strip)).toBe(4)
  await expect(strip).toContainText('+2 more')

  // The content opens inside the card.
  await card.getByRole('button', { name: 'View Contents (8)' }).click()
  await card.getByRole('button', { name: /^mobile/u }).click()
  const viewer = page.getByTestId('artifact-expand-dialog')
  const tabs = visibleOnly(page.getByTestId('tab'))
  const initialTabs = await tabs.count()
  await card.getByRole('button', { name: /^step-3-receipt\.png/u }).click()
  await expect(viewer).toBeVisible()
  await expect.poll(() => loadedImages(viewer)).toBe(1)
  const prev = viewer.getByRole('button', { name: 'Previous Item' })
  const next = viewer.getByRole('button', { name: 'Next Item' })
  await expect(next).toBeDisabled()
  await expect(viewer).toContainText('8 / 8')
  await page.keyboard.press('[')
  await expect(viewer).toHaveAccessibleName('step-2-payment.png')
  await next.click()
  await expect(next).toBeDisabled()
  await page.keyboard.press('[')
  await expect(viewer).toContainText('7 / 8')
  await expect(tabs).toHaveCount(initialTabs)
  await page.keyboard.press('Escape')
  await expect(viewer).toBeHidden()

  await card.getByRole('button', { name: /^summary\.md/u }).press('Enter')
  await expect(viewer.getByRole('heading', { name: 'Audit result' })).toBeVisible()
  await expect(viewer).toContainText('All six captures passed.')
  await expect(prev).toBeDisabled()
  await page.keyboard.press('[')
  await expect(viewer).toContainText('1 / 8')
  await expect(viewer.getByRole('group', { name: 'Item navigation' }).getByRole('button')).toHaveCount(8)
  await viewer.getByRole('heading', { name: 'Audit result' }).hover()
  await page.mouse.wheel(120, 0)
  await expect(viewer).toHaveAccessibleName('timings.csv')
  await viewer.getByRole('button', { name: 'Go to Item 1' }).click()
  await expect(viewer).toHaveAccessibleName('summary.md')
  await viewer.getByRole('button', { name: 'Go to Item 2' }).click()
  await expect(viewer).toContainText('142')
  await page.keyboard.press('Home')
  await expect(viewer).toHaveAccessibleName('summary.md')
  await viewer.getByRole('button', { name: 'Search Items' }).click()
  await viewer.getByRole('searchbox').fill('mobile/step-2')
  await expect(viewer).toContainText('7 / 8')
  await page.keyboard.press('Escape')
  await expect(viewer.getByRole('searchbox')).toBeHidden()
  await page.keyboard.press('Home')
  await expect(viewer.getByRole('heading', { name: 'Audit result' })).toBeVisible()
  await test.info().attach('expanded-report', { body: await viewer.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
  await viewer.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(viewer).toBeHidden()
  await card.getByRole('button', { name: /^timings\.csv/u }).click()
  await expect(viewer).toContainText('142')
  const download = page.waitForEvent('download')
  await viewer.getByRole('button', { name: 'Download Original' }).click()
  expect(await readFile(await (await download).path(), 'utf8')).toContain('1440x900,cart,142')
  await page.keyboard.press('Escape')
  await expect(viewer).toBeHidden()
  await expect(tabs).toHaveCount(initialTabs)
  await card.getByRole('listitem').filter({ has: page.getByRole('button', { name: /^mobile/u }) }).getByRole('button', { name: 'Open Group in Tab' }).click()
  await expect(selectedTabRow(page, 'mobile')).toBeVisible()
  await expect(leafCards(page)).toHaveCount(3)
  await agentTabs(page).first().click()

  // A thumbnail expands the full image. Only the explicit action opens the group tab.
  await strip.getByRole('button', { name: 'Open step-2-payment.png' }).click()
  await expect(viewer).toBeVisible()
  await expect(viewer.locator('img')).toHaveJSProperty('naturalWidth', 1440)
  await expect(viewer.getByRole('button', { name: 'Copy Image' })).toBeVisible()
  await test.info().attach('expanded-image', { body: await viewer.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
  await viewer.getByRole('button', { name: 'Zoom In' }).click()
  await expect(viewer).toContainText('4 / 8')
  await next.click()
  await expect(viewer).toHaveAccessibleName('step-3-receipt.png')
  await page.keyboard.press(']')
  await expect(viewer.locator('img')).toHaveJSProperty('naturalWidth', 390)
  await expect(viewer).toContainText('6 / 8')
  await prev.click()
  await expect(viewer.locator('img')).toHaveJSProperty('naturalWidth', 1440)
  await expect(tabs).toHaveCount(initialTabs + 1)
  await viewer.getByRole('button', { name: 'Open in Tab' }).click()
  await expect(viewer).toBeHidden()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-title', 'step-3-receipt.png')
  await expect(groupTab(page).getByRole('navigation', { name: 'Path in the group' })).toContainText('desktop')

  const sidebar = page.getByTestId('artifacts-sidebar-section')
  await expect(sidebar.getByRole('button', { name: new RegExp(`^${TITLE}`, 'u') })).toContainText('Group · 8 items')

  await visibleOnly(page.getByTestId('sidebar-artifacts-expand')).first().click()
  const library = visibleOnly(page.getByTestId('artifacts-library-tab'))
  const table = library.getByRole('treegrid', { name: 'Artifacts', exact: true })
  const groupRow = table.locator(`[data-artifact-row="${groupId}"]`)
  await expect(groupRow).toContainText('Group (8)')
  await expect(groupRow).toHaveAttribute('aria-expanded', 'false')
  await groupRow.getByRole('button', { name: 'Expand Group' }).click()
  await expect(groupRow).toHaveAttribute('aria-expanded', 'true')
  // Inside a group, a row shows the file name and not the title of the document.
  await expect(table.getByRole('button', { name: 'summary.md', exact: true })).toBeVisible()
  await expect(library).toBeVisible()
  await groupRow.getByRole('button', { name: 'Collapse Group' }).click()
  await expect(table.getByRole('button', { name: 'summary.md', exact: true })).toHaveCount(0)

  // A search finds a file inside the group, and opens the way to it.
  const search = library.getByRole('searchbox', { name: 'Search artifacts' })
  await search.fill('step-3-receipt')
  await expect(table.getByRole('button', { name: 'step-3-receipt.png', exact: true })).toHaveCount(2)
  await expect(table.getByRole('button', { name: 'step-1-cart.png', exact: true })).toHaveCount(0)
  await search.fill('')

  // Hide the whole group, bring it back, and see the CLI follow.
  await groupRow.getByRole('checkbox', { name: `Select ${TITLE}` }).check()
  await library.getByRole('region', { name: 'Selection actions' }).getByRole('button', { name: /^Hide/u }).click()
  await expect(groupRow).toHaveCount(0)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const worker = ['--worker', leapmuxServer.workerId]
  const listed = async () => (await runCLI(cli, ['artifact', 'group', 'list', '--query', TITLE, ...worker]) as { artifacts: { groupId?: string }[] })
    .artifacts
    .filter(entry => entry.groupId === groupId)
    .length
  expect(await listed()).toBe(0)
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect(groupRow).toBeVisible()
  expect(await listed()).toBe(1)
  await runCLI(cli, ['artifact', 'group', 'hide', groupId, ...worker])
  await expect(groupRow).toHaveCount(0)
  await runCLI(cli, ['artifact', 'group', 'hide', groupId, '--undo', ...worker])
  await expect(groupRow).toBeVisible()
})

test('previews group items on a phone and closes the preview when following a local link', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const { card } = await publishGroup(page, modelScript)
  await page.setViewportSize({ width: 390, height: 844 })
  const viewer = page.getByTestId('artifact-expand-dialog')
  await card.getByRole('button', { name: 'Open step-2-payment.png' }).click()
  await expect.poll(() => loadedImages(viewer)).toBe(1)
  await expect(viewer.getByRole('button', { name: 'Open in Tab' })).toBeInViewport({ ratio: 1 })
  await viewer.getByRole('button', { name: 'Previous Item' }).click()
  await expect(viewer).toHaveAccessibleName('step-1-cart.png')
  expect(await viewer.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  await viewer.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(viewer).toBeHidden()

  await card.getByRole('button', { name: 'View Contents (8)' }).click()
  await card.getByRole('button', { name: /^summary\.md/u }).click()
  await viewer.locator('[data-local-link="notes.txt"]').click()
  await expect(viewer).toBeHidden()
  await expect(visibleOnly(page.getByText('Notes of the first checkout'))).toBeVisible()
})

test('opens a group on its gallery, and steps through the filtered artifacts', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const { card } = await publishGroup(page, modelScript)
  await card.getByRole('button', { name: 'Open in Tab', exact: true }).first().click()
  const tab = groupTab(page)
  await expect(tab.getByRole('radio', { name: 'Gallery', exact: true })).toHaveAttribute('aria-checked', 'true')
  const desktop = tab.locator('[data-artifact-group-folder]').filter({ hasText: 'desktop' })
  await expect.poll(() => loadedImages(desktop)).toBe(3)
  await expect(desktop).toContainText('3 Images')
  await expect(leafCards(page).filter({ hasText: 'summary.md' })).toContainText('All six captures passed.')
  await expect(leafCards(page).filter({ hasText: 'timings.csv' })).toContainText('142')

  await tab.getByRole('radio', { name: 'List', exact: true }).click()
  await expect(tab.locator('img')).toHaveCount(0)
  await tab.getByRole('radio', { name: 'Gallery', exact: true }).click()
  await tab.getByRole('radio', { name: 'All Items' }).click()
  await expect(leafCards(page)).toHaveCount(8)
  await tab.getByRole('button', { name: '6 Images' }).click()
  await expect(leafCards(page)).toHaveCount(6)
  // A card loads its image when it comes into view.
  await leafCards(page).last().scrollIntoViewIfNeeded()
  await expect.poll(() => loadedImages(leafCards(page))).toBe(6)

  await leafCards(page).nth(2).click()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-title', 'step-3-receipt.png')
  await expect(tab.locator('header')).toHaveCount(1)
  await expect(tab.locator('header')).toContainText('3 / 6')
  await tab.getByRole('button', { name: 'Next Item' }).click()
  await expect(tab.locator('header')).toContainText('4 / 6')
  await page.keyboard.press(']')
  await expect(tab.locator('header')).toContainText('5 / 6')
  await page.keyboard.press('[')
  await expect(tab.locator('header')).toContainText('4 / 6')
  await page.keyboard.press('[')
  await expect(tab.locator('header')).toContainText('3 / 6')
  await page.keyboard.press('Escape')
  await expect(leafCards(page)).toHaveCount(6)
  await expect(leafCards(page).nth(2)).toBeFocused()

  // A subgroup opens in place, and in its own tab only on request.
  const tabsBefore = await visibleOnly(page.getByTestId('tab')).count()
  await treeRow(page, 'mobile').click()
  await expect(leafCards(page)).toHaveCount(3)
  await expect(visibleOnly(page.getByTestId('tab'))).toHaveCount(tabsBefore)
  await treeRow(page, 'mobile').hover()
  await treeItem(page, 'mobile').getByRole('button', { name: 'Open Group in Tab' }).click()
  await expect(selectedTabRow(page, 'mobile')).toBeVisible()
  await expect(visibleOnly(page.getByTestId('tab'))).toHaveCount(tabsBefore + 1)
  await expect(leafCards(page)).toHaveCount(3)
})

test('keeps the group path and viewer actions separate as the pane narrows', async ({ page, authenticatedWorkspace, agentWorkingDir, modelScript }) => {
  void authenticatedWorkspace
  await page.setViewportSize({ width: 1920, height: 900 })
  const folder = join(agentWorkingDir, 'results', 'desktop', 'checkout')
  const filename = '05-Preview-and-compare-the-completed-checkout.png'
  await mkdir(folder)
  await writeFile(join(folder, filename), solidPng(800, 600, [20, 120, 130]))
  const { card } = await publishGroup(page, modelScript)
  await card.getByRole('button', { name: 'Open in Tab', exact: true }).first().click()
  const tab = groupTab(page)
  await tab.getByRole('radio', { name: 'All Items' }).click()
  await leafCards(page).filter({ hasText: filename }).click()
  const header = tab.getByTestId('artifact-tab-header')
  const path = tab.getByRole('navigation', { name: 'Path in the group' })
  const gallery = path.getByRole('button', { name: 'Gallery' })
  const version = header.getByTestId('artifact-version-trigger')
  await expect(header.getByRole('button', { name: 'Copy Image' })).toBeVisible()
  const resize = async (width: number) => {
    await tab.evaluate((el, value) => {
      el.style.maxWidth = `${value}px`
    }, width)
    await settleFrames(page)
  }
  const checkLayout = async () => {
    // The header can fit while a button extends beyond its own list item.
    expect(await header.evaluate((element) => {
      const row = element.getBoundingClientRect()
      const items = [...element.querySelectorAll('button, h2, li > span[aria-hidden]')]
        .filter(item => !item.closest('[popover]'))
        .map(item => ({ label: item.getAttribute('aria-label') ?? item.textContent, box: item.getBoundingClientRect() }))
      return items.filter(({ box }, index) => box.left < row.left || box.right > row.right
        || items.slice(index + 1).some(({ box: other }) => box.right > other.left && other.right > box.left
          && box.bottom > other.top && other.bottom > box.top)).map(item => item.label)
    })).toEqual([])
    const title = path.getByRole('heading', { name: filename })
    expect((await title.boundingBox())!.width).toBeGreaterThan(40)
  }
  await resize(950)
  await checkLayout()
  await expect(header).toHaveCSS('height', '40px')
  await expect(version).toHaveText('v1')
  await page.mouse.move(0, 0)
  await expect(gallery).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)')
  expect(await gallery.evaluate(el => getComputedStyle(el).color === getComputedStyle(el.parentElement!).color)).toBe(true)
  await header.getByRole('button', { name: 'More Artifact Actions' }).click()
  await expect(header.getByRole('menuitem', { name: 'Open in Tab' })).toBeVisible()
  await page.keyboard.press('Escape')

  const divider = tab.getByRole('separator', { name: 'Width of the contents' })
  await divider.press('End')
  await resize(800)
  await checkLayout()
  const next = header.getByRole('button', { name: 'Next Item' })
  expect((await version.boundingBox())!.y).toBeGreaterThan((await next.boundingBox())!.y + 20)
  await resize(600)
  await expect(divider).toHaveAttribute('aria-valuenow', '280')
  await checkLayout()
  await resize(390)
  await expect(divider).toHaveCount(0)
  await checkLayout()
  const treeBottom = await tab.getByRole('tree').evaluate(el => el.parentElement!.getBoundingClientRect().bottom)
  expect(treeBottom).toBeLessThanOrEqual((await header.boundingBox())!.y)
  await resize(950)
  await expect(divider).toHaveAttribute('aria-valuenow', '480')
  await tab.getByRole('button', { name: 'Hide Contents' }).click()
  await resize(320)
  await checkLayout()
  const ancestors = path.getByRole('button', { name: 'Parent Folders' })
  await ancestors.press('Enter')
  await expect(path.getByRole('menuitem', { name: 'desktop', exact: true })).toBeVisible()
  await path.getByRole('menuitem', { name: 'checkout', exact: true }).click()
  await expect(path.getByRole('heading')).toHaveText('checkout')
  await resize(1200)
  await expect(path.getByRole('button', { name: 'desktop' })).toBeVisible()
  await gallery.click()
  await expect(path).toHaveCount(0)
})

test('downloads a group as a ZIP file with its folders', async ({ page, authenticatedWorkspace, agentWorkingDir, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace
  const { card, groupId } = await publishGroup(page, modelScript)
  await card.getByRole('button', { name: 'Open in Tab', exact: true }).first().click()
  const saved = page.waitForEvent('download')
  await groupTab(page).getByRole('button', { name: 'Download Archive' }).click()
  const download = await saved
  expect(download.suggestedFilename()).toMatch(/\.zip$/u)
  const expected = [
    'desktop/step-1-cart.png',
    'desktop/step-2-payment.png',
    'desktop/step-3-receipt.png',
    'mobile/step-1-cart.png',
    'mobile/step-2-payment.png',
    'mobile/step-3-receipt.png',
    'summary.md',
    'timings.csv',
  ]
  const names = zipEntryNames(await readFile(await download.path()))
  expect(names.filter(name => !name.endsWith('/'))).toEqual(expected)

  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const output = join(agentWorkingDir, 'group.zip')
  // The command writes the file and prints nothing, so its answer is no JSON envelope.
  await runCLIText(cli, ['artifact', 'group', 'get', groupId, '--output', output, '--worker', leapmuxServer.workerId])
  expect(zipEntryNames(await readFile(output)).filter(name => !name.endsWith('/'))).toEqual(expected)
})

test('an agent reads a group and downloads exact and latest versions from another Worker', async ({ page, authenticatedWorkspace, agentWorkingDir, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedWorkspace
  const query = `shared-${crypto.randomUUID()}`
  const { groupId } = await publishGroup(page, modelScript, query)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const group = await runCLI(cli, ['artifact', 'group', 'get', groupId]) as { entries: GroupEntry[] }
  const approved = group.entries.find(entry => entry.path === 'summary.md')
  const otherVersion = group.entries.find(entry => entry.path === 'timings.csv')?.revisionId
  if (!approved?.artifactId || !approved.revisionId || !otherVersion)
    throw new Error('The group must identify both published file versions.')

  // Keep the original IDs for the reviewer before the publisher adds a version.
  const { artifactId: summaryId, revisionId: approvedVersion } = approved
  const updated = '# Revised audit result\n'
  await writeFile(join(agentWorkingDir, 'updated.md'), updated)
  await runInAgentTab(page, modelScript, 'Revise the summary after approval.', [
    bashToolCall(AgentProvider.CLAUDE_CODE, 'revise-summary', `leapmux artifact revise ${summaryId} updated.md`),
  ])
  const readerDir = createTestDirectory('artifact-reader-')
  initGitRepo(readerDir)
  await withNativeWorker(leapmuxServer, { dataDirPrefix: 'reader-worker', workerName: 'Artifact reader' }, async ({ server }) => {
    const reader = await openAgentViaAPI(server, workspaceId, readerDir)
    await waitForAgentStartupViaAPI(server.hubUrl, server.adminToken, server.workerId, workspaceId)
    await tabById(page, reader).click()
    await writeFile(join(readerDir, 'local.md'), '# Local')
    await runInAgentTab(page, modelScript, 'Read the group on the first Worker.', [
      bashToolCall(AgentProvider.CLAUDE_CODE, 'publish-local', `leapmux artifact publish local.md --title ${query}`),
      bashToolCall(AgentProvider.CLAUDE_CODE, 'read-group', `leapmux artifact group get ${groupId} --json > group.json`),
    ])
    const reply = JSON.parse(await readFile(join(readerDir, 'group.json'), 'utf8')) as { data: { entries: GroupEntry[] } }
    expect(reply).toHaveProperty('data.entries')
    expect(reply.data.entries.find(entry => entry.path === 'summary.md')).toMatchObject({ artifactId: summaryId, revision: 2 })
    await runInAgentTab(page, modelScript, 'Download the summary from that group.', [
      bashToolCall(AgentProvider.CLAUDE_CODE, 'read-approved', `leapmux artifact get ${summaryId} --revision ${approvedVersion} --output approved.md`),
      bashToolCall(AgentProvider.CLAUDE_CODE, 'read-summary', `leapmux artifact get ${summaryId} --output copy.md`),
      bashToolCall(AgentProvider.CLAUDE_CODE, 'read-explicit', `leapmux artifact get ${summaryId} --worker ${leapmuxServer.workerId} --output explicit.md`),
      bashToolCall(AgentProvider.CLAUDE_CODE, 'list-both', `leapmux artifact list --query ${query} --limit 1 --json > first.json`),
    ])
    for (const file of ['copy.md', 'explicit.md'])
      expect(await readFile(join(readerDir, file), 'utf8')).toBe(updated)

    const output = join(readerDir, 'approved.md')
    const original = await readFile(join(agentWorkingDir, 'results', 'summary.md'))
    expect(await readFile(output)).toEqual(original)
    const mismatched = ['artifact', 'get', summaryId, '--revision', otherVersion, '--output', output]
    await expect(runCLI(cli, mismatched)).rejects.toMatchObject({ code: 'not_found' })
    expect(await readFile(output)).toEqual(original)

    // Continue the agent's merged page from the CLI outside a tab.
    const { data: first } = JSON.parse(await readFile(join(readerDir, 'first.json'), 'utf8')) as { data: { artifacts: unknown[], nextCursor: string } }
    expect(first.artifacts).toEqual([expect.objectContaining({ workerId: server.workerId, title: query })])
    expect(first.nextCursor).toBeTruthy()
    const second = await runCLI(cli, ['artifact', 'list', '--query', query, '--limit', '1', '--cursor', first.nextCursor])
    expect(second).toEqual({ artifacts: [expect.objectContaining({ workerId: leapmuxServer.workerId, groupId })] })
  })
})

test('revises the artifacts of another tab in place, and forks only on request', async ({ page, authenticatedWorkspace, agentWorkingDir, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedWorkspace
  const { card, groupId } = await publishGroup(page, modelScript)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const readGroup = async () => {
    const group = await runCLI(cli, ['artifact', 'group', 'get', groupId, '--worker', leapmuxServer.workerId]) as { entries: GroupEntry[] }
    return new Map(flatEntries(group.entries).map(entry => [entry.path, entry]))
  }
  const published = await readGroup()
  const summaryId = published.get('summary.md')!.artifactId!
  await card.getByRole('button', { name: 'Open in Tab', exact: true }).first().click()
  await leafCards(page).filter({ hasText: 'summary.md' }).click()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-id', summaryId)
  const groupTabId = (await selectedTabRow(page, TITLE).getAttribute('data-tab-id'))!

  // A second agent works in a second checkout with one changed screenshot and one new file.
  const secondDir = createTestDirectory('artifact-groups-second-')
  initGitRepo(secondDir)
  await cp(join(agentWorkingDir, 'results'), join(secondDir, 'results'), { recursive: true })
  await writeFile(join(secondDir, 'notes.txt'), 'Notes of the second checkout\n')
  await writeFile(join(secondDir, 'results', 'desktop', 'step-1-cart.png'), solidPng(1440, 900, [200, 60, 40]))
  await writeFile(join(secondDir, 'results', 'errors.md'), '# No errors\n')
  await writeFile(join(secondDir, 'second.md'), '# Audit result\n\nChecked again. See [the notes](notes.txt).\n')
  const secondAgent = await openAgentViaAPI(leapmuxServer, workspaceId, secondDir)
  await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
  await tabById(page, secondAgent).click()
  await runInAgentTab(page, modelScript, 'Publish what changed in the second checkout.', [
    bashToolCall(AgentProvider.CLAUDE_CODE, 'revise-group', `leapmux artifact group revise ${groupId} results --no-card --json`),
    bashToolCall(AgentProvider.CLAUDE_CODE, 'revise-one', `leapmux artifact revise ${summaryId} second.md --json`),
    bashToolCall(AgentProvider.CLAUDE_CODE, 'fork-one', `leapmux artifact revise ${summaryId} second.md --fork --title "Forked audit" --json`),
    bashToolCall(AgentProvider.CLAUDE_CODE, 'create-group', 'leapmux artifact group create --title "Nightly results" --no-card --json'),
  ])

  const revised = await readGroup()
  expect(revised.get('summary.md')).toMatchObject({ artifactId: summaryId, revision: 2 })
  expect(revised.get('desktop/step-1-cart.png')).toMatchObject({ artifactId: published.get('desktop/step-1-cart.png')!.artifactId, revision: 2 })
  expect(revised.get('desktop/step-2-payment.png')).toMatchObject({ revision: 1 })
  expect(revised.get('errors.md')).toMatchObject({ revision: 1 })
  const forks = (await runCLI(cli, ['artifact', 'list', '--query', 'Forked audit', '--worker', leapmuxServer.workerId]) as { artifacts: { artifactId: string, title: string, revision: number }[] })
    .artifacts
    .filter(item => item.title === 'Forked audit')
  expect(forks).toEqual([expect.objectContaining({ revision: 1 })])
  expect(forks[0]!.artifactId).not.toBe(summaryId)

  // The open tab follows without a reload, and keeps the version that the user reads.
  await tabById(page, groupTabId).click()
  await expect(treeItem(page, 'summary.md')).toContainText('v2')
  await expect(treeItem(page, 'errors.md')).toBeVisible()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-ordinal', '1')

  // The relative link of each version leads to the checkout that the version came from.
  const openNotes = async (text: string) => {
    await shownArtifact(page).locator('[data-local-link="notes.txt"]').click()
    await expect(selectedTabRow(page, 'notes.txt')).toBeVisible()
    await expect(visibleOnly(page.getByText(text))).toBeVisible()
    await tabById(page, groupTabId).click()
  }
  await openNotes('Notes of the first checkout')
  await groupTab(page).getByRole('button', { name: /^View Version 2/u }).click()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-ordinal', '2')
  await openNotes('Notes of the second checkout')

  // The two versions of one screenshot compare inside the group.
  await treeRow(page, 'desktop').click()
  await leafCards(page).filter({ hasText: 'step-1-cart.png' }).click()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-ordinal', '2')
  await groupTab(page).getByRole('radio', { name: 'Compare' }).click()
  await expect(visibleOnly(page.getByTestId('artifact-raster-compare'))).toBeVisible()
})

test('opens a group from its link, and previews it in an archived workspace', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedWorkspace
  const { card } = await publishGroup(page, modelScript)
  await card.getByRole('button', { name: 'Open in Tab', exact: true }).first().click()
  const viewerId = (await selectedTabRow(page, TITLE).getAttribute('data-tab-id'))!
  const link = new URL(await captureClipboardText(page, () => groupTab(page).getByRole('button', { name: 'Copy Group Link' }).click()))
  expect(link.hash).toMatch(/^#artifact-group=/u)
  await agentTabs(page).first().click()
  await expect(groupTab(page)).toHaveCount(0)
  await page.evaluate((hash) => {
    window.location.hash = hash
  }, link.hash)
  await expect(tabById(page, viewerId)).toHaveAttribute('aria-selected', 'true')
  await expect(groupTab(page)).toBeVisible()

  // Close the tab, so that the archived workspace has none for this group.
  await tabById(page, viewerId).hover()
  await tabById(page, viewerId).getByTestId('tab-close').click()
  await expect(tabById(page, viewerId)).toHaveCount(0)
  const otherWorkspace = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Open workspace')
  await archiveWorkspaceViaUI(page, workspaceId)
  await openWorkspace(page, otherWorkspace)
  await openWorkspace(page, workspaceId)
  const tabCount = await visibleOnly(page.getByTestId('tab')).count()
  await card.getByRole('button', { name: 'Open in Tab', exact: true }).first().click()
  const dialog = page.getByTestId('artifact-preview-dialog')
  await expect(dialog.getByTestId('artifact-group-overview')).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Open Group in Tab' })).toHaveCount(0)
  await expect(visibleOnly(page.getByTestId('tab'))).toHaveCount(tabCount)
})

test('opens a tab-sourced subgroup link as a preview when the root group tab stays open in an archived workspace', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedWorkspace
  const { card } = await publishGroup(page, modelScript)
  await card.getByRole('button', { name: 'Open in Tab', exact: true }).first().click()
  await treeRow(page, 'desktop').click()
  await expect(leafCards(page)).toHaveCount(3)
  const subgroupLink = new URL(await captureClipboardText(page, () => groupTab(page).getByRole('button', { name: 'Copy Group Link' }).click()))
  expect(subgroupLink.hash).toMatch(/^#artifact-group=/u)

  const otherWorkspace = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Other active workspace')
  await archiveWorkspaceViaUI(page, workspaceId)
  await openWorkspace(page, otherWorkspace)
  await openWorkspace(page, workspaceId)

  await page.evaluate((hash) => {
    window.location.hash = hash
  }, subgroupLink.hash)
  const dialog = page.getByTestId('artifact-preview-dialog')
  await expect(dialog.getByTestId('artifact-group-overview')).toBeVisible()
  await expect(dialog.locator('[data-artifact-group-leaf]')).toHaveCount(3)
})

test('replaces the tree with a picker on a narrow screen', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const { groupId } = await publishGroup(page, modelScript)
  await visibleOnly(page.getByTestId('sidebar-artifacts-expand')).first().click()
  const library = visibleOnly(page.getByTestId('artifacts-library-tab'))
  await expect(library).toBeVisible()
  await page.setViewportSize({ width: 390, height: 844 })
  const row = library.locator(`[data-artifact-mobile-row="${groupId}"]`)
  await row.getByRole('button', { name: 'Expand', exact: true }).click()
  await expect(row.getByRole('list', { name: `Contents of ${TITLE}` })).toContainText('desktop')
  await row.getByRole('button', { name: TITLE, exact: true }).click()

  const tab = groupTab(page)
  await expect(tab.getByRole('tree')).toHaveCount(0)
  await tab.getByRole('button', { name: 'Overview' }).click()
  await visibleOnly(page.getByRole('menuitemradio', { name: /^mobile \/ step-1-cart\.png/u })).click()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-title', 'step-1-cart.png')
  await expect(tab).toContainText(`${TITLE} › mobile (6 of 8)`)
  await tab.getByRole('button', { name: 'Next Item' }).click()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-title', 'step-2-payment.png')
  await tab.getByRole('button', { name: 'Previous Item' }).click()
  await expect(tab).toContainText('(6 of 8)')

  // The app builds the tab again for the other layout, and the open artifact stays.
  await page.setViewportSize({ width: 1280, height: 800 })
  await expect(tab.getByRole('tree')).toBeVisible()
  await expect(shownArtifact(page)).toHaveAttribute('data-artifact-title', 'step-1-cart.png')
  await expect(tab.locator('header')).toContainText('6 / 8')
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(tab).toContainText('(6 of 8)')
  // Nothing may reach past the edge of the screen.
  expect(await tab.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true)
})
