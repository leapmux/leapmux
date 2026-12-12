import type { Locator, Page } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { test as base } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { settleFrames } from './helpers/frames'
import { approveNativeToolsUntil } from './helpers/nativeToolExecution'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, assistantBubbles, sendMessage, visibleOnly, waitForAgentIdle } from './helpers/ui'
import { initGitRepo } from './helpers/worktree'

const SVG_FIXTURE = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 240 120" width="240" height="120">
  <rect x="8" y="8" width="224" height="104" rx="12" fill="#0f766e" />
  <text x="120" y="68" text-anchor="middle" fill="#ffffff" font-size="20">System Diagram</text>
</svg>
`

// Valid 1x1 opaque PNG (base64).
const PNG_FIXTURE = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
)

function buildTwoPagePdf(): Buffer {
  const s1 = 'BT /F1 18 Tf 20 60 Td (Page One) Tj ET\n'
  const s2 = 'BT /F1 18 Tf 20 60 Td (Page Two) Tj ET\n'
  const objects = [
    '1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n',
    '2 0 obj\n<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>\nendobj\n',
    '3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 120] /Contents 5 0 R /Resources << /Font << /F1 7 0 R >> >> >>\nendobj\n',
    '4 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 120] /Contents 6 0 R /Resources << /Font << /F1 7 0 R >> >> >>\nendobj\n',
    `5 0 obj\n<< /Length ${Buffer.byteLength(s1, 'ascii')} >>\nstream\n${s1}endstream\nendobj\n`,
    `6 0 obj\n<< /Length ${Buffer.byteLength(s2, 'ascii')} >>\nstream\n${s2}endstream\nendobj\n`,
    '7 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n',
  ]
  let body = '%PDF-1.4\n'
  const offsets: number[] = []
  for (const obj of objects) {
    offsets.push(Buffer.byteLength(body, 'ascii'))
    body += obj
  }
  const xrefOffset = Buffer.byteLength(body, 'ascii')
  let xref = `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`
  for (const offset of offsets)
    xref += `${String(offset).padStart(10, '0')} 00000 n \n`
  const trailer = `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xrefOffset}\n%%EOF\n`
  return Buffer.from(body + xref + trailer, 'ascii')
}

const executable = process.platform === 'win32'
  ? 'leapmux.exe'
  : 'leapmux'

function artifactViewer(page: Page, name: string): Locator {
  return visibleOnly(page.getByRole('region', { name, exact: true }))
}

/** The `data` payload of `leapmux artifact list --json`. */
interface ArtifactListing {
  artifacts: Array<{
    artifactId: string
    kind: string
    title: string
    revision: number
    hidden?: boolean
  }>
}

const test = base.extend({
  // eslint-disable-next-line no-empty-pattern -- Playwright requires a fixture argument.
  agentWorkingDir: async ({}, use) => {
    const directory = createTestDirectory('artifact-library-media-')
    initGitRepo(directory)
    await writeFile(join(directory, 'diagram.svg'), SVG_FIXTURE)
    await writeFile(join(directory, 'manual.pdf'), buildTwoPagePdf())
    await writeFile(join(directory, 'chart.png'), PNG_FIXTURE)
    await writeFile(join(directory, 'notes.md'), '# Release Notes\n\nInitial draft from FileViewer.\n')
    await writeFile(join(directory, 'second.md'), '# Release Notes\n\nAppended from a second file.\n')
    await use(directory)
  },
})

test('publishes SVG, PDF, and raster artifacts via low-ceremony CLI and renders PanZoomViewport + multi-page PDF', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const step = await modelScript.queue(
    {
      toolCalls: [
        bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-svg', `${executable} artifact publish diagram.svg --title "System Diagram"`),
        bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-pdf', `${executable} artifact publish manual.pdf --title "Field Manual"`),
        bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-png', `${executable} artifact publish chart.png --title "Raster Plot"`),
      ],
    },
    { text: 'Published SVG, PDF, and raster artifacts.' },
  )
  await sendMessage(page, modelScript.prompt('Publish the diagram, manual, and raster plot.'))
  await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
  await modelScript.waitForSteps(step + 2)
  await waitForAgentIdle(page)

  // 1. Raster image inline card has PanZoomViewport controls and non-zero bounding box.
  const rasterInline = artifactViewer(page, 'Raster Plot')
  await expect(rasterInline).toBeVisible()
  const inlineRasterImg = rasterInline.locator('img').first()
  await expect(inlineRasterImg).toBeVisible()
  const rasterLabel = rasterInline.getByTestId('panzoom-label')
  await expect(rasterLabel).not.toHaveText('Fit')
  const rasterInitialFit = (await rasterLabel.textContent())!.trim()
  await expect(rasterInline.getByRole('button', { name: 'Fit' })).toBeVisible()
  await expect(rasterInline.getByRole('button', { name: '100%' })).toBeVisible()
  await rasterInline.getByRole('button', { name: '100%' }).click()
  await expect(rasterLabel).toHaveText('100%')
  await rasterInline.getByRole('button', { name: 'Zoom in' }).click()
  await expect(rasterLabel).toHaveText('125%')
  await rasterInline.getByRole('button', { name: 'Fit' }).click()
  await expect(rasterLabel).toHaveText(rasterInitialFit)
  const inlineRasterBox = await rasterInline.locator('[data-panzoom-stage]').boundingBox()
  expect(inlineRasterBox).not.toBeNull()
  expect(inlineRasterBox!.height).toBeGreaterThan(40)
  const inlineRasterSurface = rasterInline.locator('[data-panzoom-surface]')
  await expect(inlineRasterSurface).toHaveCSS('touch-action', 'pan-y')
  // Panzoom applies the transform on the animation frame after the label changes.
  await settleFrames(page)
  const rasterTransformBeforeWheel = await inlineRasterSurface.evaluate(el => (el as HTMLElement).style.transform)
  await page.mouse.move(inlineRasterBox!.x + inlineRasterBox!.width / 2, inlineRasterBox!.y + inlineRasterBox!.height / 2)
  await page.mouse.wheel(0, 160)
  await settleFrames(page)
  await expect.poll(() => inlineRasterSurface.evaluate(el => (el as HTMLElement).style.transform)).toBe(rasterTransformBeforeWheel)

  await rasterInline.getByRole('button', { name: 'Open in tab' }).click()
  const rasterTab = artifactViewer(page, 'Raster Plot')
  await expect(rasterTab.getByRole('heading', { name: 'Raster Plot', exact: true })).toBeVisible()
  await expect(rasterTab.getByRole('button', { name: 'Fit' })).toBeVisible()
  await expect(rasterTab.locator('[data-panzoom-surface]')).toHaveCSS('touch-action', 'none')
  const tabRasterBox = await rasterTab.locator('[data-panzoom-stage]').boundingBox()
  expect(tabRasterBox).not.toBeNull()
  expect(tabRasterBox!.height).toBeGreaterThan(20)

  // Return to agent tab and inspect SVG inline + tab Preview/Source + PanZoomViewport.
  await agentTabs(page).first().click()
  const svgInline = artifactViewer(page, 'System Diagram')
  await svgInline.scrollIntoViewIfNeeded()
  await expect(svgInline.locator('img[src^="blob:"]')).toBeVisible()
  const svgLabel = svgInline.getByTestId('panzoom-label')
  await expect(svgLabel).not.toHaveText('Fit')
  const svgInitialFit = (await svgLabel.textContent())!.trim()
  await expect(svgInline.getByRole('button', { name: 'Fit' })).toBeVisible()
  await expect(svgInline.getByRole('button', { name: '100%' })).toBeVisible()
  const inlineSvgBox = await svgInline.locator('[data-panzoom-stage]').boundingBox()
  expect(inlineSvgBox).not.toBeNull()
  expect(inlineSvgBox!.height).toBeGreaterThan(40)
  await svgInline.getByRole('button', { name: '100%' }).click()
  await expect(svgLabel).toHaveText('100%')
  await svgInline.getByRole('button', { name: 'Zoom in' }).click()
  await expect(svgLabel).toHaveText('125%')
  await svgInline.getByRole('button', { name: 'Fit' }).click()
  await expect(svgLabel).toHaveText(svgInitialFit)
  await svgInline.getByRole('button', { name: 'Open in tab' }).click()
  const svgTab = artifactViewer(page, 'System Diagram')
  await expect(svgTab.getByRole('heading', { name: 'System Diagram', exact: true })).toBeVisible()
  await expect(svgTab.locator('img[src^="blob:"]')).toBeVisible()
  await expect(svgTab.getByRole('button', { name: 'Fit' })).toBeVisible()
  const tabSvgBox = await svgTab.locator('[data-panzoom-stage]').boundingBox()
  expect(tabSvgBox).not.toBeNull()
  expect(tabSvgBox!.height).toBeGreaterThan(20)
  await svgTab.getByRole('radio', { name: 'Source' }).click()
  await expect(svgTab.locator('pre')).toContainText('System Diagram')

  // Return to agent tab and open PDF in tab; verify multi-page canvas render.
  await agentTabs(page).first().click()
  const pdfCard = artifactViewer(page, 'Field Manual')
  await pdfCard.scrollIntoViewIfNeeded()
  await pdfCard.getByRole('button', { name: 'Open in tab' }).click()
  const pdfTab = artifactViewer(page, 'Field Manual')
  await expect(pdfTab.getByRole('heading', { name: 'Field Manual', exact: true })).toBeVisible()
  await expect(pdfTab.locator('canvas')).toBeVisible()
  await expect(pdfTab.getByText('1 / 2')).toBeVisible()
  await pdfTab.getByRole('button', { name: 'Next page' }).click()
  await expect(pdfTab.getByText('2 / 2')).toBeVisible()
})

test('manages artifacts via Right Sidebar, Expand to tab, soft-hide, Undo restore, and the CLI', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace

  // Artifacts sidebar section stays hidden until this workspace has an artifact.
  const artifactsHeader = page.getByTestId('section-header-artifacts')
  await expect(artifactsHeader).toHaveCount(0)

  const step = await modelScript.queue(
    {
      toolCalls: [
        bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-svg', `${executable} artifact publish diagram.svg --title "Sidebar Diagram"`),
        bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-md', `${executable} artifact publish notes.md --title "Sidebar Notes"`),
      ],
    },
    { text: 'Published Sidebar Diagram and Sidebar Notes.' },
  )
  await sendMessage(page, modelScript.prompt('Publish the sidebar diagram and notes.'))
  await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
  await modelScript.waitForSteps(step + 2)
  await waitForAgentIdle(page)

  // Built-in Artifacts section appears in the Right Sidebar once artifacts exist.
  await expect(artifactsHeader).toBeVisible()
  const sidebarSection = page.getByTestId('artifacts-sidebar-section')
  await expect(sidebarSection).toBeVisible()
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Diagram/u })).toBeVisible()
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Notes/u })).toBeVisible()

  // Search and kind filter narrow the sidebar section.
  await sidebarSection.getByRole('searchbox', { name: 'Search artifacts' }).fill('Diagram')
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Diagram/u })).toBeVisible()
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Notes/u })).toHaveCount(0)
  await sidebarSection.getByRole('searchbox', { name: 'Search artifacts' }).fill('')
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Notes/u })).toBeVisible()

  await sidebarSection.getByRole('button', { name: 'Filter by kind' }).click()
  await page.getByRole('menuitemradio', { name: 'SVG' }).click()
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Diagram/u })).toBeVisible()
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Notes/u })).toHaveCount(0)
  await sidebarSection.getByRole('button', { name: 'Filter by kind' }).click()
  await page.getByRole('menuitemradio', { name: 'All kinds' }).click()
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Notes/u })).toBeVisible()

  // Expand to tab opens ArtifactsLibraryTabView and places it inside Left Sidebar Viewers.
  await visibleOnly(page.getByTestId('sidebar-artifacts-expand')).first().click()
  const libraryTab = visibleOnly(page.getByTestId('artifacts-library-tab'))
  await expect(libraryTab).toBeVisible()
  await expect(libraryTab.getByRole('button', { name: 'Sidebar Diagram', exact: true })).toBeVisible()
  const viewersPlace = visibleOnly(page.getByTestId('tab-tree-viewers-group')).first()
  await expect(viewersPlace).toBeVisible()
  await expect(viewersPlace).toContainText('Viewers')

  // Opening an artifact from Right Sidebar marks it Open + active and exposes Locate active artifact.
  await sidebarSection.getByRole('button', { name: /^Sidebar Notes/u }).click()
  const notesRow = sidebarSection.locator('[data-artifact-sidebar-row][data-active="true"]')
  await expect(notesRow).toContainText('Sidebar Notes')
  await expect(notesRow).toContainText('Open')
  await expect(visibleOnly(page.getByTestId('sidebar-artifacts-locate')).first()).toBeVisible()

  // Switch back to Artifacts Library to test soft-hide and Undo restore.
  await visibleOnly(page.getByTestId('sidebar-artifacts-expand')).first().click()
  await expect(libraryTab).toBeVisible()

  // Soft-hide from the Library Tab disappears from both Library Tab and Sidebar.
  await libraryTab.getByRole('button', { name: 'Hide Sidebar Diagram' }).click()
  await expect(libraryTab.getByRole('button', { name: 'Sidebar Diagram', exact: true })).toHaveCount(0)
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Diagram/u })).toHaveCount(0)

  // Chat card remains readable even while hidden from the library.
  await agentTabs(page).first().click()
  const sidebarCard = artifactViewer(page, 'Sidebar Diagram')
  await sidebarCard.scrollIntoViewIfNeeded()
  await expect(sidebarCard.locator('img[src^="blob:"]')).toBeVisible()

  // Click Undo on the notification toast to restore the artifact.
  const undoBtn = page.getByRole('button', { name: 'Undo' })
  await expect(undoBtn).toBeVisible()
  await undoBtn.click()
  await expect(sidebarSection.getByRole('button', { name: /^Sidebar Diagram/u })).toBeVisible()

  // The CLI lists, hides, and restores the same artifact, and the sidebar follows each change.
  // The suite shares one Worker, so each listing keeps only this test's artifact ID.
  const diagramRow = sidebarSection.locator('[data-artifact-sidebar-row]').filter({
    has: page.getByRole('button', { name: /^Sidebar Diagram/u }),
  })
  const diagramId = await diagramRow.getAttribute('data-artifact-sidebar-row')
  if (!diagramId)
    throw new Error('The Sidebar Diagram row has no artifact ID.')
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const worker = ['--worker', leapmuxServer.workerId]
  const listDiagram = async (...flags: string[]) => {
    const listing = await runCLI(cli, [
      'artifact',
      'list',
      ...worker,
      '--query',
      'Sidebar Diagram',
      ...flags,
    ]) as ArtifactListing
    return listing.artifacts.filter(item => item.artifactId === diagramId)
  }
  const listed = await listDiagram('--kind', 'svg')
  expect(listed).toEqual([
    expect.objectContaining({ kind: 'svg', title: 'Sidebar Diagram', revision: 1 }),
  ])
  expect(listed[0]).not.toHaveProperty('hidden')
  expect(await listDiagram('--kind', 'markdown')).toEqual([])

  expect(await runCLI(cli, [
    'artifact',
    'hide',
    diagramId,
    ...worker,
  ])).toEqual({ artifactId: diagramId, hidden: true })
  await expect(diagramRow).toHaveCount(0)
  expect(await listDiagram()).toEqual([])
  expect(await listDiagram('--all')).toEqual([
    expect.objectContaining({ title: 'Sidebar Diagram', hidden: true }),
  ])

  expect(await runCLI(cli, [
    'artifact',
    'hide',
    diagramId,
    '--undo',
    ...worker,
  ])).toEqual({ artifactId: diagramId, hidden: false })
  await expect(diagramRow).toBeVisible()
  const restored = await listDiagram()
  expect(restored).toEqual([
    expect.objectContaining({ title: 'Sidebar Diagram' }),
  ])
  expect(restored[0]).not.toHaveProperty('hidden')
})

test('promotes files from FileViewer as v1, v2, and Add as version…, and exports standalone HTML from Source tab', async ({ page, authenticatedWorkspace, modelScript }) => {
  const dir = authenticatedWorkspace.workingDir
  if (!dir)
    throw new Error('The artifact library test needs its own working directory.')
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Link the draft files.',
    answer: 'Open [notes](./notes.md) and [second](./second.md).',
  })
  const bubble = assistantBubbles(page).filter({ hasText: 'Open' }).first()

  // 1. Open notes.md in FileViewer and click Save as artifact -> Save as new artifact.
  await bubble.locator('[data-local-link="./notes.md"]').click()
  const saveTrigger = visibleOnly(page.getByTestId('file-save-artifact-trigger'))
  await expect(saveTrigger).toBeEnabled()
  await saveTrigger.click()
  await page.getByRole('menuitem', { name: 'Save as new artifact' }).click()

  const viewerV1 = artifactViewer(page, 'notes.md')
  await expect(viewerV1.getByRole('heading', { name: 'notes.md', exact: true })).toBeVisible()
  await expect(viewerV1).toContainText('Initial draft from FileViewer.')

  // 2. Edit notes.md on disk, return to notes.md FileViewer tab, click Save as v2 of "notes.md".
  await writeFile(join(dir, 'notes.md'), '# Release Notes\n\nSecond revision from FileViewer.\n')
  await page.getByRole('tab', { name: /notes\.md/u }).first().click()
  await expect(saveTrigger).toBeEnabled()
  await saveTrigger.click()
  const v2Item = page.getByRole('menuitem', { name: 'Save as v2 of "notes.md"' })
  await expect(v2Item).toBeVisible()
  await v2Item.click()

  const viewerV2 = artifactViewer(page, 'notes.md')
  await expect(viewerV2).toContainText('Second revision from FileViewer.')

  // 3. Open second.md and use Add as version… via library-backed ArtifactRevisionPicker to append v3.
  await agentTabs(page).first().click()
  await bubble.locator('[data-local-link="./second.md"]').click()
  const secondTrigger = visibleOnly(page.getByTestId('file-save-artifact-trigger'))
  await expect(secondTrigger).toBeEnabled()
  await secondTrigger.click()
  await page.getByRole('menuitem', { name: 'Add as version…' }).click()

  const picker = page.getByRole('dialog', { name: 'Save as revision' })
  await picker.getByRole('button', { name: 'Choose a base revision' }).click()
  await picker.getByRole('menuitemradio', { name: /notes\.md v2/u }).click()
  await picker.getByRole('button', { name: 'Save revision', exact: true }).click()

  // Adding a revision from second.md onto "notes.md" preserves the family title.
  const viewerV3 = artifactViewer(page, 'notes.md')
  await expect(viewerV3).toContainText('Appended from a second file.')

  // 4. Switch to Source tab and click Export as HTML; verify zero-script CSP and rendered HTML.
  await viewerV3.getByRole('radio', { name: 'Source' }).click()
  await expect(viewerV3.locator('pre')).toContainText('Appended from a second file.')
  const downloadPromise = page.waitForEvent('download')
  await viewerV3.getByRole('button', { name: 'Export as HTML' }).click()
  const download = await downloadPromise
  expect(download.suggestedFilename()).toMatch(/-v3\.html$/u)
  const exportedHtml = await readFile(await download.path(), 'utf8')
  expect(exportedHtml).toContain('script-src \'none\'')
  expect(exportedHtml).toContain('Appended from a second file.')
})
