import type { Locator, Page } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { animatedGif, repeatedGif } from '~/test-support/gifFixture'
import { test as base } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { heldReplyCountIn, installReplyHoldIn, releaseHeldRepliesIn } from './helpers/chatScrollStability'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { settleFrames, settleTransitions } from './helpers/frames'
import { withExtraClients } from './helpers/multiClient'
import { approveNativeToolsUntil } from './helpers/nativeToolExecution'
import { withNativeWorker } from './helpers/nativeWorker'
import { encodePng } from './helpers/png'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { tabIdSelector } from './helpers/tabSelectors'
import { agentTabs, assistantBubbles, expectClipsToOneLine, loginViaToken, openWorkspace, selectedTabRow, sendMessage, sidebarLeaves, tabById, visibleOnly, waitForAgentIdle } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { withTestWorkspace } from './helpers/workspace'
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

function buildPdf(pageCount = 2, height = 120, marker?: { page: number, rgb: readonly number[] }): Buffer {
  const pageMarker = (page: number) => marker?.page === page
    ? `${marker.rgb.map(channel => channel / 255).join(' ')} rg 80 ${height / 2 - 20} 40 40 re f\n`
    : ''
  const s1 = `BT /F1 18 Tf 20 60 Td (Page One) Tj ET\n${pageMarker(1)}`
  const s2 = `BT /F1 18 Tf 20 60 Td (Page Two) Tj ET\n${pageMarker(2)}`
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
    body += obj.replace('200 120', `200 ${height}`).replace('4 0 R] /Count 2', pageCount === 1
      ? '] /Count 1'
      : '4 0 R] /Count 2')
  }
  const xrefOffset = Buffer.byteLength(body, 'ascii')
  let xref = `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`
  for (const offset of offsets)
    xref += `${String(offset).padStart(10, '0')} 00000 n \n`
  const trailer = `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xrefOffset}\n%%EOF\n`
  return Buffer.from(body + xref + trailer, 'ascii')
}

const REVISION_COLORS = [
  [255, 0, 0, 255],
  [0, 255, 0, 255],
  [0, 0, 255, 255],
] as const

function revisionPng(rgb: readonly number[]): Buffer {
  const width = 1300
  const height = 900
  const row = Buffer.alloc(1 + width * rgb.length)
  row.fill(Buffer.from(rgb), 1)
  return encodePng({
    width,
    height,
    colorType: 2,
    scanlines: Buffer.alloc(row.length * height).fill(row),
  })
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

const test = base.extend<{ agentWorkingDir: string }>({
  agentWorkingDir: async ({}, use) => {
    const directory = createTestDirectory('artifact-library-media-')
    initGitRepo(directory)
    await writeFile(join(directory, 'diagram.svg'), SVG_FIXTURE)
    await writeFile(join(directory, 'manual.pdf'), buildPdf())
    await writeFile(join(directory, 'chart.png'), PNG_FIXTURE)
    await writeFile(join(directory, 'notes.md'), '# Release Notes\n\nInitial draft from FileViewer.\n')
    await writeFile(join(directory, 'second.md'), '# Release Notes\n\nAppended from a second file.\n')
    await use(directory)
  },
})

test('plays long GIFs on request in chat, in a tab and when comparing two revisions', async ({ page, authenticatedWorkspace, agentWorkingDir, modelScript }) => {
  void authenticatedWorkspace
  // Repeat both frames on a larger canvas to exercise the frame count and
  // cumulative pixel limits that used to reject small GIF files.
  await writeFile(join(agentWorkingDir, 'long.gif'), repeatedGif(562, 858, 160))
  await writeFile(join(agentWorkingDir, 'short.gif'), Buffer.from(animatedGif, 'base64'))
  await writeFile(join(agentWorkingDir, 'publish.mjs'), `
    import { execFileSync } from 'node:child_process'
    const publish = (...args) => JSON.parse(execFileSync(process.env.LEAPMUX_CONTROL_CLI, ['artifact', ...args, '--json'])).data
    const first = publish('publish', 'short.gif', '--title', 'Short animation')
    publish('revise', first.artifactId, 'long.gif', '--source-message', first.messageId, '--title', 'Long animation')
  `)
  const step = await modelScript.queue(
    {
      toolCalls: [
        bashToolCall(AgentProvider.CLAUDE_CODE, 'publish-gifs', 'node publish.mjs'),
      ],
    },
    { text: 'Published both animations.' },
  )
  await sendMessage(page, modelScript.prompt('Publish two animation revisions.'))
  await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
  await modelScript.waitForSteps(step + 2)
  await waitForAgentIdle(page)

  const checkPlayback = async (viewer: Locator, count: number) => {
    const images = viewer.locator('img')
    const loadedUrls = () => images.evaluateAll(elements => elements
      .filter((image): image is HTMLImageElement => image instanceof HTMLImageElement && image.complete && image.naturalWidth > 0)
      .map(image => image.currentSrc))
    const play = viewer.getByRole('button', { name: 'Play', exact: true })
    await expect.poll(loadedUrls).toHaveLength(count)
    await expect(play).toBeEnabled()
    const posters = await loadedUrls()
    await play.click()
    await settleFrames(page)
    const pause = viewer.getByRole('button', { name: 'Pause', exact: true })
    await expect(pause).toBeVisible()
    await expect.poll(async () => (await loadedUrls()).filter(url => !posters.includes(url))).toHaveLength(count)
    const playing = await loadedUrls()
    await pause.click()
    await expect(play).toBeEnabled()
    await expect.poll(async () => (await loadedUrls()).filter(url => !playing.includes(url))).toHaveLength(count)
  }

  const viewer = artifactViewer(page, 'Long animation')
  await checkPlayback(viewer, 1)
  await viewer.getByRole('button', { name: 'Open in Tab' }).click()
  await expect(viewer.getByRole('heading', { name: 'Long animation', exact: true })).toBeVisible()
  await checkPlayback(viewer, 1)
  await visibleOnly(page.getByRole('radio', { name: 'Compare' })).click()
  await checkPlayback(visibleOnly(page.getByTestId('artifact-raster-compare')), 2)
})

test('steps through a published carousel with brackets in the tab and expanded viewer', async ({ page, authenticatedWorkspace, agentWorkingDir, modelScript }) => {
  void authenticatedWorkspace
  await writeFile(join(agentWorkingDir, 'deck.md'), 'Intro\n<!-- slide -->\nSecond slide\n<!-- slide -->\nConclusion')
  const step = await modelScript.queue({
    toolCalls: [
      bashToolCall(AgentProvider.CLAUDE_CODE, 'publish-deck', `${executable} artifact publish deck.md --kind carousel --title "Review slides"`),
    ],
  }, { text: 'Published the slides.' })
  await sendMessage(page, modelScript.prompt('Publish the review slides.'))
  await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
  await modelScript.waitForSteps(step + 2)
  await waitForAgentIdle(page)
  const viewer = artifactViewer(page, 'Review slides')
  await viewer.getByRole('button', { name: 'Open in Tab', exact: true }).click()
  await expect(viewer.getByTestId('artifact-tab-header')).toBeVisible()
  const deck = viewer.getByRole('region', { name: 'Slide carousel' })
  await expect(deck).toContainText('1 / 3')
  await page.keyboard.press(']')
  await expect(deck).toContainText('2 / 3')
  await deck.getByRole('button', { name: 'Expand Slides' }).click()
  const dialog = page.getByTestId('carousel-expand-dialog')
  await expect(dialog).toContainText('2 / 3')
  await page.keyboard.press('[')
  await expect(dialog).toContainText('1 / 3')
  await page.keyboard.press(']')
  await expect(dialog).toContainText('2 / 3')
  await dialog.getByRole('button', { name: 'Search Slides' }).click()
  await page.keyboard.press(']')
  await expect(dialog.getByRole('searchbox')).toHaveValue(']')
  await expect(dialog).toContainText('2 / 3')
  await page.keyboard.press('Escape')
  await expect(dialog.getByRole('searchbox')).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await page.keyboard.press('[')
  await expect(deck).toContainText('1 / 3')
})

test('opens the published Mermaid version from its expanded preview', async ({ page, authenticatedWorkspace, agentWorkingDir, modelScript }) => {
  void authenticatedWorkspace
  await writeFile(join(agentWorkingDir, 'flow.mmd'), 'graph LR\n  Build --> Deploy')
  const step = await modelScript.queue({
    toolCalls: [
      bashToolCall(AgentProvider.CLAUDE_CODE, 'publish-flow', `${executable} artifact publish flow.mmd --kind mermaid --title "Build flow"`),
    ],
  }, { text: 'Published the diagram.' })
  await sendMessage(page, modelScript.prompt('Publish the build diagram.'))
  await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
  await modelScript.waitForSteps(step + 2)
  await waitForAgentIdle(page)
  const viewer = artifactViewer(page, 'Build flow')
  const diagramBackground = await viewer.locator('[data-mermaid-block]').evaluate(el => getComputedStyle(el).backgroundColor)
  await viewer.getByRole('button', { name: 'Expand Diagram' }).click()
  const dialog = page.getByRole('dialog', { name: 'Mermaid diagram' })
  await dialog.getByRole('button', { name: 'Open in Tab' }).click()
  await expect(dialog).toBeHidden()
  await expect(viewer.getByRole('heading', { name: 'Build flow', exact: true })).toBeVisible()
  const header = viewer.getByTestId('artifact-tab-header')
  const stage = viewer.locator('[data-panzoom-surface]')
  await expect(stage.locator('[data-mermaid-block] svg')).toBeVisible()
  const expectFullCanvas = async () => {
    const canvas = viewer.locator('[data-panzoom-stage]')
    await expect(canvas).toBeVisible()
    expect(await canvas.boundingBox()).toEqual(await viewer.getByTestId('artifact-tab-content').boundingBox())
    expect(await canvas.evaluate(el => getComputedStyle(el.parentElement!).backgroundColor)).toBe(diagramBackground)
  }
  await expectFullCanvas()
  await expect(viewer.locator('[data-mermaid-card]')).toHaveCount(0)
  await expect(header.getByRole('button', { name: 'Copy Source' })).toBeVisible()
  await expect(header.getByRole('button', { name: 'Expand Diagram' })).toBeVisible()
  const download = page.waitForEvent('download')
  await header.getByRole('button', { name: 'Download SVG' }).click()
  expect(await readFile(await (await download).path(), 'utf8')).toContain('Deploy')
  await viewer.getByRole('button', { name: 'Actual Size (100%)' }).click()
  await viewer.getByRole('button', { name: 'Zoom In' }).click()
  await expect(viewer.getByTestId('panzoom-label')).toHaveText('125%')
  await header.getByRole('button', { name: 'Expand Diagram' }).click()
  const expandedHeader = dialog.locator('[data-viewer-header]')
  await expect(expandedHeader.getByRole('button', { name: 'Download SVG' })).toBeVisible()
  const expandedStage = dialog.locator('[data-panzoom-stage]')
  await expect.poll(async () => {
    const title = await expandedHeader.boundingBox()
    const canvas = await expandedStage.boundingBox()
    return !!title && !!canvas && title.x === canvas.x && title.width === canvas.width && title.y + title.height === canvas.y
  }).toBe(true)
  await expandedHeader.getByRole('button', { name: 'Close' }).click()
  await expect(dialog).toBeHidden()
  await header.getByRole('radio', { name: 'Source' }).click()
  await expect(header.getByRole('button', { name: 'Download SVG' })).toHaveCount(0)
  await header.getByRole('radio', { name: 'Preview' }).click()
  await expect(viewer.getByTestId('panzoom-label')).toHaveText('125%')
  for (const width of [1024, 390, 320]) {
    await page.setViewportSize({ width, height: 844 })
    await settleFrames(page)
    await expect(header.getByRole('button', { name: 'More Artifact Actions' })).toBeVisible()
    await expect(header.getByRole('button', { name: 'Download SVG' })).toBeVisible()
    await expect(header).toHaveCSS('height', '40px')
    await expectFullCanvas()
    await expect.poll(async () => {
      const version = await header.getByTestId('artifact-version-trigger').boundingBox()
      const modes = await header.getByRole('radiogroup', { name: 'Artifact view' }).boundingBox()
      return !!version && !!modes && version.x + version.width <= modes.x
    }).toBe(true)
    expect(await header.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
  }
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
  await rasterInline.getByRole('button', { name: 'Zoom In' }).click()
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

  await rasterInline.getByRole('button', { name: 'Open in Tab' }).click()
  const rasterTab = artifactViewer(page, 'Raster Plot')
  await expect(rasterTab.getByRole('heading', { name: 'Raster Plot', exact: true })).toBeVisible()
  await expect(rasterTab.getByRole('button', { name: 'Fit' })).toBeVisible()
  await expect(rasterTab.getByTestId('artifact-tab-header').getByRole('button', { name: 'Copy Image' })).toBeVisible()
  await expect(rasterTab.getByTestId('artifact-tab-header').getByRole('button', { name: 'Download Original' })).toBeVisible()
  await expect(rasterTab.getByRole('button', { name: 'Download Image' })).toHaveCount(0)
  await expect(rasterTab.locator('[data-panzoom-surface]')).toHaveCSS('touch-action', 'none')
  const tabRasterBox = await rasterTab.locator('[data-panzoom-stage]').boundingBox()
  expect(tabRasterBox).not.toBeNull()
  expect(tabRasterBox).toEqual(await rasterTab.getByTestId('artifact-tab-content').boundingBox())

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
  await svgInline.getByRole('button', { name: 'Zoom In' }).click()
  await expect(svgLabel).toHaveText('125%')
  await svgInline.getByRole('button', { name: 'Fit' }).click()
  await expect(svgLabel).toHaveText(svgInitialFit)
  await svgInline.getByRole('button', { name: 'Open in Tab' }).click()
  const svgTab = artifactViewer(page, 'System Diagram')
  await expect(svgTab.getByRole('heading', { name: 'System Diagram', exact: true })).toBeVisible()
  await expect(svgTab.locator('img[src^="blob:"]')).toBeVisible()
  await expect(svgTab.getByRole('button', { name: 'Fit' })).toBeVisible()
  await expect(svgTab.getByTestId('artifact-tab-header').getByRole('button', { name: 'Copy Image' })).toBeVisible()
  await expect(svgTab.getByTestId('artifact-tab-header').getByRole('button', { name: 'Download Original' })).toBeVisible()
  await expect(svgTab.getByRole('button', { name: 'Download Image' })).toHaveCount(0)
  const tabSvgBox = await svgTab.locator('[data-panzoom-stage]').boundingBox()
  expect(tabSvgBox).not.toBeNull()
  expect(tabSvgBox).toEqual(await svgTab.getByTestId('artifact-tab-content').boundingBox())
  await svgTab.getByRole('radio', { name: 'Source' }).click()
  await expect(svgTab.locator('pre')).toContainText('System Diagram')

  // Return to agent tab and open PDF in tab; verify multi-page canvas render.
  await agentTabs(page).first().click()
  const pdfCard = artifactViewer(page, 'Field Manual')
  await pdfCard.scrollIntoViewIfNeeded()
  await pdfCard.getByRole('button', { name: 'Open in Tab' }).click()
  const pdfTab = artifactViewer(page, 'Field Manual')
  await expect(pdfTab.getByRole('heading', { name: 'Field Manual', exact: true })).toBeVisible()
  await expect(pdfTab.locator('canvas')).toBeVisible()
  await expect(pdfTab.getByText('1 / 2')).toBeVisible()
  await pdfTab.getByRole('button', { name: 'Next Page' }).click()
  await expect(pdfTab.getByText('2 / 2')).toBeVisible()
})

test.describe('Library metadata', () => {
  test.use({ deviceScaleFactor: 2 })

  const workerName = `trustin-${'w'.repeat(56)}.local`
  const notesTitle = 'release-notes.md'
  const title = 'Plan for the release and the integration tests across all supported platforms.md'

  async function capture(page: Page, name: string) {
    await test.info().attach(name, { body: await page.screenshot(), contentType: 'image/png' })
  }

  async function expectAtRightEdge(container: Locator, badge: Locator) {
    const end = await container.evaluate((el) => {
      const style = getComputedStyle(el)
      return el.getBoundingClientRect().right - Number.parseFloat(style.borderRightWidth) - Number.parseFloat(style.paddingRight)
    })
    const box = (await badge.boundingBox())!
    expect(Math.abs(box.x + box.width - end)).toBeLessThanOrEqual(1)
  }

  async function expectPairedBadges(container: Locator) {
    const hidden = container.getByText('Hidden', { exact: true })
    await expect(hidden).toBeVisible()
    const open = (await container.getByText('Open', { exact: true }).boundingBox())!
    const last = (await hidden.boundingBox())!
    expect(open.y).toBeCloseTo(last.y, 0)
    expect(open.x + open.width).toBeLessThan(last.x)
    return { open, hidden }
  }

  async function expectDesktopBadges(row: Locator, placement: 'inline' | 'wrapped') {
    const button = row.getByRole('button', { name: notesTitle, exact: true })
    const { open } = await expectPairedBadges(button)
    await expect(button).toHaveAccessibleDescription('Open Hidden')
    const label = (await button.getByText(notesTitle, { exact: true }).boundingBox())!
    if (placement === 'wrapped') {
      expect(open.x).toBeCloseTo(label.x, 0)
      expect(open.y).toBeGreaterThanOrEqual(label.y + label.height)
    }
    else {
      expect(open.x - label.x - label.width).toBeGreaterThan(0)
      expect(open.x - label.x - label.width).toBeLessThanOrEqual(8)
      expect(Math.abs(open.y + open.height / 2 - label.y - label.height / 2)).toBeLessThanOrEqual(2)
    }
  }

  async function expectEntryLayout(row: Locator, label: Locator, metadata?: Locator) {
    const titleBox = await label.evaluate((el) => {
      const range = document.createRange()
      range.selectNodeContents(el)
      const lines = range.getClientRects()
      const rect = lines[0]!
      const last = lines[lines.length - 1]!
      return {
        left: rect.left,
        center: rect.top + rect.height / 2,
        lines: lines.length,
        lastRight: last.right,
        lastCenter: last.top + last.height / 2,
      }
    })
    const kind = (await row.locator('svg').first().boundingBox())!
    expect(Math.abs(kind.y + kind.height / 2 - titleBox.center)).toBeLessThanOrEqual(1)
    const worker = row.getByRole('img', { name: workerName })
    await expect(worker.getByTestId('worker-icon')).toBeVisible()
    const icon = (await worker.boundingBox())!
    expect(icon.x).toBeGreaterThanOrEqual(kind.x + kind.width)
    expect(icon.x + icon.width).toBeLessThanOrEqual(titleBox.left)
    expect(Math.abs(icon.y + icon.height / 2 - titleBox.center)).toBeLessThanOrEqual(1)

    const text = (await label.boundingBox())!
    // Even the narrow table must fit whole words from this title on each line.
    expect(titleBox.lines).toBeLessThanOrEqual(6)
    const badge = row.getByText('Open', { exact: true })
    await expect(badge).toBeVisible()
    await expect(badge).toHaveCSS('text-wrap-mode', 'nowrap')
    const status = (await badge.boundingBox())!
    if (metadata) {
      expect(status.y).toBeGreaterThanOrEqual(text.y + text.height)
      const meta = (await metadata.boundingBox())!
      expect(meta.x).toBeCloseTo(kind.x, 0)
      expect(Math.abs(status.y + status.height / 2 - meta.y - meta.height / 2)).toBeLessThanOrEqual(1)
      await expectAtRightEdge(row, badge)
      return
    }

    // This title leaves room for Open after its last word at both desktop widths.
    expect(status.x - titleBox.lastRight).toBeGreaterThan(0)
    expect(status.x - titleBox.lastRight).toBeLessThanOrEqual(8)
    expect(Math.abs(status.y + status.height / 2 - titleBox.lastCenter)).toBeLessThanOrEqual(2)
  }

  async function expectDesktopWorker(page: Page, row: Locator, name: string) {
    const icon = row.getByRole('img', { name, exact: true })
    const tooltip = visibleOnly(page.getByRole('tooltip'))
    await expect(row.getByText(name, { exact: true })).toHaveCount(0)
    await row.getByRole('checkbox').focus()
    await page.keyboard.press('Tab')
    await expect(icon).toBeFocused()
    await expect(tooltip).toHaveText(name)
    await page.keyboard.press('Tab')
    await expect(row.locator('[data-artifact-row-action="open-title"]')).toBeFocused()
    await expect(tooltip).toBeHidden()
    await icon.hover()
    await expect(tooltip).toHaveText(name)
    await page.mouse.move(0, 0)
    await expect(tooltip).toBeHidden()
  }

  async function expectMobileWorker(chip: Locator) {
    const geometry = await chip.evaluate((el) => {
      const range = document.createRange()
      range.selectNodeContents(el)
      const lines = Array.from(range.getClientRects())
      const box = el.getBoundingClientRect()
      const parent = el.parentElement!
      const overlaps = Array.from(parent.children).some((child) => {
        const rect = child.getBoundingClientRect()
        return child !== el && rect.left < box.right && rect.right > box.left && rect.top < box.bottom && rect.bottom > box.top
      })
      return {
        lines: new Set(lines.map(line => line.top)).size,
        width: box.width,
        height: box.height,
        contained: lines.every(line => line.left >= box.left - 1 && line.right <= box.right + 1
          && line.top >= box.top - 1 && line.bottom <= box.bottom + 1),
        overlaps,
      }
    })
    expect(geometry.lines).toBeGreaterThanOrEqual(2)
    expect(geometry.contained).toBe(true)
    expect(geometry.overlaps).toBe(false)
    return geometry
  }

  async function expectLiveDate(page: Page, row: Locator, view: string) {
    const age = row.locator('span:has(> svg)').filter({ hasText: /^\s*\d+[sm]\s*$/u })
    await expect(age.locator('svg')).toHaveCount(1)
    await expect(row.locator('[data-widest-age]')).toHaveCount(0)
    await expect(age).toHaveCSS('font-variant-numeric', 'tabular-nums')
    await expect(age).toHaveCSS('white-space', 'nowrap')
    const alignment = await age.evaluate((el) => {
      const clock = el.querySelector('svg')!.getBoundingClientRect()
      const range = document.createRange()
      const label = Array.from(el.childNodes).find(node => node.nodeType === Node.TEXT_NODE && node.textContent?.trim())
      if (!label)
        throw new Error('The clock has no age text.')
      range.selectNodeContents(label)
      const text = range.getBoundingClientRect()
      return {
        gap: text.left - clock.right,
        offset: Math.abs(text.top + text.height / 2 - clock.top - clock.height / 2),
      }
    })
    expect(alignment.gap).toBeGreaterThan(0)
    expect(alignment.offset).toBeLessThanOrEqual(1)
    const tooltip = visibleOnly(page.getByRole('tooltip'))
    await age.hover()
    await expect(tooltip).toHaveText(/^(Mon|Tue|Wed|Thu|Fri|Sat|Sun), \d+\/\d+\/\d{4},? \d+:\d+:\d+ [AP]M \S+$/u)
    const full = (await tooltip.textContent())!
    await capture(page, `${view}-hover`)
    await page.mouse.move(0, 0)
    await expect(tooltip).toBeHidden()
    const initial = (await age.textContent())!.trim()
    await page.clock.fastForward(75000)
    await expect(age).not.toHaveText(initial)
    await age.hover()
    await expect(tooltip).toHaveText(full)
    const updated = (await age.textContent())!.trim()
    await page.mouse.move(0, 0)
    await expect(tooltip).toBeHidden()
    return { initial, updated, full, ...alignment }
  }

  async function expectLibraryMetadata(page: Page, workerId: string, mobile: boolean) {
    const library = visibleOnly(page.getByTestId('artifacts-library-tab'))
    const attr = mobile ? 'data-artifact-mobile-row' : 'data-artifact-row'
    const row = library.locator(`[${attr}][data-artifact-worker="${workerId}"]`)
    let geometry
    if (mobile) {
      const chip = row.getByText(workerName, { exact: true })
      await expect(chip).toBeVisible()
      geometry = await expectMobileWorker(chip)
      await expectAtRightEdge(row, chip)
      expect(await row.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
      expect(await library.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
    }
    else {
      const local = library.locator('[data-artifact-row]').filter({ hasText: notesTitle })
      await expect(row).toBeVisible()
      await expect(library.getByRole('columnheader', { name: 'Worker' })).toHaveCount(0)
      await expect(library.getByRole('button', { name: 'Filter by Worker' })).toBeVisible()
      await expectDesktopWorker(page, row, workerName)
      await expectDesktopWorker(page, local, 'Local')
      expect(await row.evaluate(el => getComputedStyle(el.closest('table')!.parentElement!).overflowX)).toBe('auto')
    }
    const label = row.getByRole('button', { name: title, exact: true }).getByText(title, { exact: true })
    await expectEntryLayout(row, label, mobile ? row.getByText('Markdown', { exact: true }) : undefined)
    const size = row.getByText('1.5 KiB', { exact: true })
    await expect(size).toHaveCSS('font-variant-numeric', 'tabular-nums')
    await expect(size).toHaveCSS('white-space', 'nowrap')
    const view = mobile ? 'card' : 'table'
    await capture(page, view)
    const date = await expectLiveDate(page, row, view)
    if (!mobile) {
      await page.setViewportSize({ width: 1600, height: 768 })
      await expectEntryLayout(row, label)
      await capture(page, 'wide-table')
    }
    await test.info().attach(mobile ? 'card-geometry' : 'table-geometry', {
      body: JSON.stringify({
        geometry,
        ...date,
      }),
      contentType: 'application/json',
    })
    return {
      full: date.full,
      open: row.getByRole('button', { name: title, exact: true }),
    }
  }

  test('shows Worker icons and live dates in the sidebar and Library', async ({ page, leapmuxServer, agentWorkingDir }) => {
    await withNativeWorker(leapmuxServer, { dataDirPrefix: 'library-worker', workerName }, async ({ workerId, server }) => {
      await withTestWorkspace(server, 'Library metadata', async ({ workspaceId }) => {
        await writeFile(join(agentWorkingDir, title), '# Plan\n'.padEnd(1536, 'x'))
        const cli = await mintCLITokenForAdmin(leapmuxServer)
        const open = (file: string, worker: string) => runCLI(cli, [
          'file',
          'open',
          join(agentWorkingDir, file),
          '--worker',
          worker,
          '--workspace',
          workspaceId,
          '--dir',
          agentWorkingDir,
        ]) as Promise<{ id: string }>
        await writeFile(join(agentWorkingDir, notesTitle), '# Release notes')
        const local = await open(notesTitle, leapmuxServer.workerId)
        const { id } = await open(title, workerId)
        await page.clock.install()
        await page.setViewportSize({ width: 1024, height: 768 })
        await loginViaToken(page, server.adminToken)
        await openWorkspace(page, workspaceId)
        for (const [tabId, file] of [
          [local.id, notesTitle],
          [id, title],
        ] as const) {
          await tabById(page, tabId).click()
          await visibleOnly(page.getByTestId('file-save-artifact-trigger')).click()
          await page.getByRole('menuitem', { name: 'Save as New Artifact' }).click()
          await expect(artifactViewer(page, file)).toBeVisible()
        }
        const sidebar = visibleOnly(page.getByTestId('artifacts-sidebar-section'))
        const row = sidebar.locator(`[data-artifact-sidebar-row][data-artifact-worker="${workerId}"]`)
        const icon = row.getByRole('img', { name: workerName })
        await expect(row.getByText(workerName, { exact: true })).toHaveCount(0)
        const localRow = sidebar.locator(`[data-artifact-sidebar-row][data-artifact-worker="${leapmuxServer.workerId}"]`)
        await expect(localRow.getByRole('img', { name: 'Local' })).toBeVisible()
        const label = row.getByText(title, { exact: true })
        await expectClipsToOneLine(label)
        await expectEntryLayout(row, label, row.getByText(/^Markdown · v1/u))
        await expect(row.getByRole('button', {
          name: new RegExp(workerName.replace('.', '\\.')),
        })).toContainText(title)
        await expect(row.getByRole('button', { name: `Actions for ${title}` })).toBeEnabled()
        await test.info().attach('sidebar', { body: await sidebar.screenshot(), contentType: 'image/png' })
        await icon.hover()
        await page.clock.fastForward(1000)
        const tooltip = visibleOnly(page.getByRole('tooltip'))
        await expect(tooltip).toHaveText(workerName)
        await page.mouse.move(0, 0)
        await expect(tooltip).toBeHidden()
        const sidebarDate = await expectLiveDate(page, row, 'sidebar')
        expect(await row.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
        // The tab host does not identify the source of a multi-Worker view.
        await expect(selectedTabRow(page).getByTestId('worker-icon')).toBeVisible()
        await visibleOnly(page.getByTestId('sidebar-open-usage-tab')).first().click()
        await expect(selectedTabRow(page, 'Usage')).toBeVisible()
        await visibleOnly(page.getByTestId('sidebar-artifacts-expand')).first().click()
        await expect(selectedTabRow(page, 'Artifacts Library')).toBeVisible()
        for (const type of ['usage', 'artifacts']) {
          const tab = page.locator(`[data-testid="tab"][data-tab-type="${type}"]:visible`)
          await expect(tab).toHaveCount(1)
          const id = (await tab.getAttribute('data-tab-id'))!
          const leaf = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(id)))
          await expect(leaf).toBeVisible()
          await expect(tab.getByTestId('worker-icon')).toHaveCount(0)
          await expect(leaf.getByTestId('worker-icon')).toHaveCount(0)
        }
        const desktop = await expectLibraryMetadata(page, workerId, false)
        expect(desktop.full).toBe(sidebarDate.full)
        const library = visibleOnly(page.getByTestId('artifacts-library-tab'))
        await library.getByRole('checkbox', { name: 'Show hidden' }).check()
        await library.getByRole('button', { name: `Hide ${notesTitle}`, exact: true }).click()
        const notes = library.locator('[data-artifact-row]').filter({ hasText: notesTitle })
        await expectDesktopBadges(notes, 'inline')
        await test.info().attach('paired-badges', { body: await library.getByRole('treegrid').screenshot(), contentType: 'image/png' })
        await page.setViewportSize({ width: 1024, height: 768 })
        await expectDesktopBadges(notes, 'wrapped')
        const checkbox = library.getByRole('checkbox', { name: `Select ${title}`, exact: true })
        await checkbox.focus()
        await expect(checkbox).toBeFocused()
        await page.setViewportSize({ width: 390, height: 844 })
        const cards = library.getByTestId('artifacts-library-mobile-list')
        const mobileTitle = cards.getByRole('button', { name: title, exact: true })
        await expect(mobileTitle).toBeFocused()
        const chip = page.getByTestId('tab-chip')
        await expect(chip).toContainText('Artifacts Library')
        await expect(chip.getByTestId('worker-icon')).toHaveCount(0)
        await expect(mobileTitle).toHaveAccessibleDescription('')
        await expect(cards.getByText('Selected', { exact: true })).toHaveCount(0)
        await expect(cards.getByRole('checkbox')).toHaveCount(0)
        // The shell mounts a new Library at the mobile breakpoint.
        await library.getByRole('checkbox', { name: 'Show hidden' }).check()
        const notesCard = cards.locator('[data-artifact-mobile-row]').filter({ hasText: notesTitle })
        const { hidden } = await expectPairedBadges(notesCard)
        await expectAtRightEdge(notesCard, hidden)
        const mobile = await expectLibraryMetadata(page, workerId, true)
        expect(mobile.full).toBe(desktop.full)
        await mobile.open.click()
        await expect(artifactViewer(page, title)).toBeVisible()
        await expect(chip.getByTestId('worker-icon')).toBeVisible()
        await chip.click()
        const sheet = page.getByTestId('tab-sheet')
        for (const name of ['Usage', 'Artifacts Library']) {
          const tab = sheet.getByRole('group', { name, exact: true })
          await expect(tab).toBeVisible()
          await expect(tab.getByTestId('worker-icon')).toHaveCount(0)
        }
      })
    })
  })
})

test('manages artifacts via Right Sidebar, Expand to Tab, soft-hide, Undo restore, and the CLI', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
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
  await expect(sidebarSection.getByTestId('worker-icon')).toHaveCount(0)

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
  const table = libraryTab.getByRole('treegrid', { name: 'Artifacts', exact: true })
  await expect(table.getByRole('button', { name: 'Sidebar Diagram', exact: true })).toBeVisible()
  await expect(table.getByRole('columnheader', { name: 'Worker', exact: true })).toHaveCount(0)
  const viewersPlace = visibleOnly(page.getByTestId('tab-tree-viewers-group')).first()
  await expect(viewersPlace).toBeVisible()
  await expect(viewersPlace).toContainText('Viewers')

  // Opening an artifact from Right Sidebar marks it Open + active and exposes Locate Active Artifact.
  await sidebarSection.getByRole('button', { name: /^Sidebar Notes/u }).click()
  const notesRow = sidebarSection.locator('[data-artifact-sidebar-row][data-active="true"]')
  await expect(notesRow).toContainText('Sidebar Notes')
  await expect(notesRow).toContainText('Open')
  await expect(visibleOnly(page.getByTestId('sidebar-artifacts-locate')).first()).toBeVisible()

  // The Artifacts sidebar three-dot button floats out of flex flow and reveals only on hover.
  const notesActionsBtn = notesRow.getByRole('button', { name: 'Actions for Sidebar Notes' })
  await page.mouse.move(0, 0)
  await expect(notesActionsBtn).toHaveCSS('opacity', '0')
  const [notesRowBox, notesMainBox] = await Promise.all([
    notesRow.boundingBox(),
    notesRow.getByRole('button', { name: /^Sidebar Notes/u }).boundingBox(),
  ])
  expect(notesRowBox).not.toBeNull()
  expect(notesMainBox).not.toBeNull()
  // Only row horizontal padding (16px) separates the row width from the title button.
  expect(notesRowBox!.width - notesMainBox!.width).toBeLessThanOrEqual(20)
  await notesRow.hover()
  await expect(notesActionsBtn).toHaveCSS('opacity', '1')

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

  // Clicking the Artifacts sidebar refresh button completes a full 360deg rotation
  // even when the local Worker query returns in a few milliseconds, and skips
  // rotation when prefers-reduced-motion is enabled.
  const artifactsRefresh = visibleOnly(page.getByTestId('sidebar-artifacts-refresh')).first()
  await expect(artifactsRefresh).toBeEnabled()
  const completedTurn = artifactsRefresh.evaluate((btn) => {
    const svg = btn.querySelector('svg')
    if (!svg)
      return Promise.resolve({ rotated: false, animationName: 'missing-svg', elapsedTime: 0 })
    return new Promise<{ rotated: boolean, animationName: string, elapsedTime: number }>((resolve) => {
      let sawAnimation = false
      let startedName = 'none'
      let timer: ReturnType<typeof setTimeout> | undefined
      function cleanup() {
        if (timer !== undefined)
          clearTimeout(timer)
        btn.removeEventListener('animationstart', onStart)
        btn.removeEventListener('animationiteration', onIteration)
        btn.removeEventListener('animationend', onEnd)
      }
      function finish(rotated: boolean, animationName: string, elapsedTime: number) {
        cleanup()
        resolve({ rotated, animationName, elapsedTime })
      }
      function onStart(e: Event) {
        sawAnimation = true
        if (e instanceof AnimationEvent)
          startedName = e.animationName
      }
      function onIteration(e: Event) {
        const name = e instanceof AnimationEvent
          ? (e.animationName || startedName)
          : startedName
        const elapsed = e instanceof AnimationEvent
          ? e.elapsedTime
          : 0
        finish(true, name, elapsed)
      }
      function onEnd(e: Event) {
        const name = e instanceof AnimationEvent
          ? (e.animationName || startedName)
          : startedName
        const elapsed = e instanceof AnimationEvent
          ? e.elapsedTime
          : 0
        finish(sawAnimation, name, elapsed)
      }
      btn.addEventListener('animationstart', onStart)
      btn.addEventListener('animationiteration', onIteration)
      btn.addEventListener('animationend', onEnd)
      timer = setTimeout(finish, 3000, false, startedName, 0)
    })
  })
  await artifactsRefresh.click()
  const spinResult = await completedTurn
  expect(spinResult.rotated).toBe(true)
  expect(spinResult.animationName).not.toBe('none')
  expect(spinResult.elapsedTime).toBeGreaterThanOrEqual(0.35)
  await expect.poll(() => artifactsRefresh.evaluate((btn) => {
    const svg = btn.querySelector('svg')
    return svg
      ? getComputedStyle(svg).animationName
      : 'missing'
  })).toBe('none')

  await page.emulateMedia({ reducedMotion: 'reduce' })
  await artifactsRefresh.click()
  const reducedAnimation = await artifactsRefresh.evaluate((btn) => {
    const svg = btn.querySelector('svg')
    return svg
      ? getComputedStyle(svg).animationName
      : 'missing'
  })
  expect(reducedAnimation).toBe('none')
})

test('promotes files from FileViewer as v1, v2, and Add as Version…, and exports standalone HTML from Source tab', async ({ page, authenticatedWorkspace, modelScript }) => {
  const dir = authenticatedWorkspace.workingDir
  if (!dir)
    throw new Error('The artifact library test needs its own working directory.')
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Link the draft files.',
    answer: 'Open [notes](./notes.md) and [second](./second.md).',
  })
  const bubble = assistantBubbles(page).filter({ hasText: 'Open' }).first()

  // 1. Open notes.md in FileViewer and click Save as Artifact -> Save as New Artifact.
  await bubble.locator('[data-local-link="./notes.md"]').click()
  const saveTrigger = visibleOnly(page.getByTestId('file-save-artifact-trigger'))
  await expect(saveTrigger).toBeEnabled()
  await saveTrigger.click()
  await page.getByRole('menuitem', { name: 'Save as New Artifact' }).click()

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

  // 3. Open second.md and use Add as Version… via library-backed ArtifactRevisionPicker to append v3.
  await agentTabs(page).first().click()
  await bubble.locator('[data-local-link="./second.md"]').click()
  const secondTrigger = visibleOnly(page.getByTestId('file-save-artifact-trigger'))
  await expect(secondTrigger).toBeEnabled()
  await secondTrigger.click()
  await page.getByRole('menuitem', { name: 'Add as Version…' }).click()

  const picker = page.getByRole('dialog', { name: 'Save as Version' })
  await picker.getByRole('button', { name: 'Choose a base version' }).click()
  await picker.getByRole('menuitemradio', { name: /notes\.md v2/u }).click()
  await picker.getByRole('button', { name: 'Save Version', exact: true }).click()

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

for (const kind of ['png', 'pdf', 'md', 'html']) {
  test(`preserves viewer position when choosing a new ${kind} revision`, async ({ page, browser, authenticatedWorkspace, leapmuxServer, agentWorkingDir, modelScript }) => {
    const title = `Sample ${kind}`
    const filename = `fixture.${kind}`
    const publish = async (n: number) => {
      const color = REVISION_COLORS[n - 1]!
      const text = Array.from({ length: 150 }, (_, i) => `Section ${i} version ${n}`)
      const pdfPages = n === 3
        ? 1
        : 2
      const bytes = kind === 'pdf'
        ? buildPdf(pdfPages, 1700, {
            page: pdfPages,
            rgb: color.slice(0, 3),
          })
        : kind === 'png'
          ? revisionPng(color.slice(0, 3))
          : kind === 'md'
            ? `# Revision ${n}\n\n${text.join('\n\n')}`
            : `<pre>${'W'.repeat(300)}</pre>\n${text.map(line => `<p>${line}</p>`).join('\n')}`
      await writeFile(join(agentWorkingDir, filename), bytes)
      await writeFile(join(agentWorkingDir, 'publish.mjs'), `
        import { execFileSync } from 'node:child_process'
        import { readFileSync, writeFileSync } from 'node:fs'
        const publish = (...args) => JSON.parse(execFileSync(process.env.LEAPMUX_CONTROL_CLI, ['artifact', ...args, '--json'])).data
        const path = '${filename}'
        const title = '${title}'
        if (${n} === 1) {
          const first = publish('publish', path, '--title', title)
          writeFileSync('first.json', JSON.stringify(first))
        } else {
          const first = JSON.parse(readFileSync('first.json', 'utf8'))
          publish('revise', first.artifactId, path, '--source-message', first.messageId, '--title', title)
        }
      `)
      const step = await modelScript.queue({
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, `revision-${n}`, 'node publish.mjs'),
        ],
      }, { text: `Published revision ${n}.` })
      await sendMessage(page, modelScript.prompt(`Publish revision ${n}.`))
      await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
      await modelScript.waitForSteps(step + 2)
      await waitForAgentIdle(page)
    }
    await publish(1)
    await artifactViewer(page, title).getByRole('button', {
      name: kind === 'html'
        ? 'Open interactive preview'
        : 'Open in Tab',
    }).click()
    const tab = selectedTabRow(page, title)
    await expect(tab).toBeVisible()
    const id = await tab.getAttribute('data-tab-id')
    await agentTabs(page).first().click()
    await withExtraClients(browser, leapmuxServer, 1, async ([reader]) => {
      const holdKey = '__artifactMarkdownReply'
      if (kind === 'md')
        await reader.addInitScript(installReplyHoldIn, { key: holdKey, marker: 'Section 40 version 2' })
      await loginViaToken(reader, leapmuxServer.adminToken)
      await openWorkspace(reader, authenticatedWorkspace.workspaceId)
      await tabById(reader, id!).click()
      const viewer = artifactViewer(reader, title)
      const version = viewer.getByTestId('artifact-version-trigger')
      await expect(version).toHaveText('Version 1')
      const openRevision = (n: number) => viewer.getByRole('button', { name: `View Version ${n}` })
      if (kind === 'png') {
        await publish(2)
        await viewer.getByRole('radio', { name: 'Compare' }).click()
        const compare = viewer.getByTestId('artifact-raster-compare')
        const base = compare.getByTestId('artifact-compare-base-select')
        await expect(base).toContainText('v2')
        const overlay = compare.getByRole('radio', { name: 'Overlay' })
        await overlay.click()
        const checkPair = async (current: number) => {
          await expect(viewer.getByRole('radio', { name: 'Compare' })).toBeChecked()
          await expect(overlay).toBeChecked()
          const painted = compare.getByTestId('artifact-compare-overlay')
          for (const ordinal of [2, current]) {
            const image = painted.getByRole('img', { name: `v${ordinal} ${title}`, exact: true })
            await expect(image).toBeVisible()
            await expect.poll(() => image.evaluate((el: HTMLImageElement) => {
              if (!el.complete || !el.naturalWidth)
                return null
              const sample = document.createElement('canvas')
              sample.width = 1
              sample.height = 1
              const ctx = sample.getContext('2d')!
              ctx.drawImage(el, 0, 0, 1, 1)
              return Array.from(ctx.getImageData(0, 0, 1, 1).data)
            })).toEqual(REVISION_COLORS[ordinal - 1])
          }
        }
        await checkPair(1)
        await compare.getByRole('button', { name: 'Actual Size (100%)' }).click()
        await compare.getByRole('button', { name: 'Zoom In' }).click()
        const surface = compare.locator('[data-panzoom-surface]')
        const matrix = () => surface.evaluate((el) => {
          const m = new DOMMatrixReadOnly(getComputedStyle(el).transform)
          return [m.a, m.d, m.e, m.f]
        })
        const stage = compare.locator('[data-panzoom-stage]')
        await stage.locator('..').press('ArrowRight')
        await stage.locator('..').press('ArrowUp')
        await expect.poll(async () => Math.abs((await matrix())[2]!)).toBeGreaterThan(0)
        await settleFrames(reader)
        await settleTransitions(surface)
        const before = await matrix()
        expect(before[0]).toBe(1.25)
        expect(before.every(Number.isFinite)).toBe(true)
        expect(Math.abs(before[2]!)).toBeGreaterThan(0)
        expect(Math.abs(before[3]!)).toBeGreaterThan(0)
        await compare.getByRole('radio', { name: 'Swipe' }).click()
        const divider = compare.getByRole('slider', { name: 'Comparison split' })
        await divider.press('ArrowRight')
        await expect(divider).toHaveAttribute('aria-valuenow', '55')
        await settleTransitions(surface)
        expect(await matrix()).toEqual(before)
        await overlay.click()
        await version.click()
        const earlier = viewer.getByRole('menuitemradio', { name: /^Version 2\b/u })
        await earlier.focus()
        await publish(3)
        await expect(openRevision(3)).toBeVisible()
        await expect(earlier).toBeFocused()
        await earlier.press('Escape')
        await expect(version).toHaveText('Version 1')
        await expect(base).toContainText('v2')
        await checkPair(1)
        expect(await matrix()).toEqual(before)
        await openRevision(3).click()
        await expect(version).toHaveText('Version 3')
        await expect(base).toContainText('v2')
        await checkPair(3)
        await expect(compare.getByTestId('panzoom-label')).toHaveText('125%')
        await expect.poll(matrix).toEqual(before)
        await test.info().attach('Comparison transform', {
          body: JSON.stringify(before),
          contentType: 'application/json',
        })
        return
      }
      const body = viewer.getByTestId('artifact-tab-content')
      const ready = async (n: number) => {
        if (kind === 'pdf') {
          await expect(viewer.getByTestId('pdf-page-indicator')).toContainText(n === 3
            ? '1 / 1'
            : '2 / 2')
          await expect(viewer.getByRole('button', { name: 'Reset Zoom' })).toContainText('125%')
          await expect.poll(() => body.locator('canvas').evaluate((canvas: HTMLCanvasElement) =>
            Array.from(canvas.getContext('2d')!.getImageData(Math.floor(canvas.width / 2), Math.floor(canvas.height / 2), 1, 1).data),
          )).toEqual(REVISION_COLORS[n - 1])
        }
        else {
          if (kind === 'md')
            await expect(body.getByRole('heading', { name: `Revision ${n}` })).toBeVisible()
          await expect(body.getByText(`Section 40 version ${n}`, { exact: true })).toBeVisible()
        }
        await settleFrames(reader)
      }
      if (kind === 'pdf') {
        await viewer.getByRole('button', { name: 'Next Page' }).click()
        await viewer.getByRole('button', { name: 'Reset Zoom' }).click()
        await viewer.getByRole('button', { name: 'Zoom In' }).click()
      }
      await ready(1)
      const scroll = async (set: boolean) => {
        const top = await body.evaluate((el, change) => {
          const stage = el.querySelector('canvas')?.parentElement
          const pane = stage && stage.scrollHeight > stage.clientHeight
            ? stage
            : el
          if (change)
            pane.scrollTop = 540
          return { top: pane.scrollTop, maxTop: pane.scrollHeight - pane.clientHeight }
        }, set)
        await test.info().attach('Reader offset', {
          body: JSON.stringify(top),
          contentType: 'application/json',
        })
        expect(top.maxTop).toBeGreaterThan(540)
        expect(Math.abs(top.top - 540)).toBeLessThanOrEqual(1)
      }
      await scroll(true)
      const region = body.getByRole('region', { name: 'HTML preview' })
      if (kind === 'html') {
        await region.evaluate(el => el.scrollLeft = 94)
        expect(await region.evaluate(el => el.scrollLeft)).toBe(94)
      }
      await publish(2)
      await expect(openRevision(2)).toBeVisible()
      if (kind === 'pdf')
        await ready(1)
      await scroll(false)
      await openRevision(2).click()
      await expect(version).toHaveText('Version 2')
      if (kind === 'md') {
        const sourceMode = viewer.getByRole('radio', { name: 'Source' })
        const previewMode = viewer.getByRole('radio', { name: 'Preview' })
        const heading = body.getByRole('heading', { name: 'Revision 2' })
        try {
          await expect.poll(() => reader.evaluate(heldReplyCountIn, holdKey)).toBeGreaterThan(0)
          await expect(heading).toHaveCount(0)
          await sourceMode.click()
          const source = body.locator('pre')
          await expect(source).toContainText('Section 40 version 2')
          await expect.poll(() => source.evaluate(el => el.scrollHeight - el.clientHeight)).toBeGreaterThan(280)
          await source.evaluate(el => el.scrollTop = 280)
          await settleFrames(reader)
          await expect.poll(() => source.evaluate(el => el.scrollTop)).toBe(280)
          await previewMode.click()
          await expect(heading).toHaveCount(0)
          expect(await reader.evaluate(heldReplyCountIn, holdKey)).toBeGreaterThan(0)
        }
        finally {
          await reader.evaluate(releaseHeldRepliesIn, holdKey)
        }
      }
      await ready(2)
      await scroll(false)
      if (kind === 'html')
        expect(await region.evaluate(el => el.scrollLeft)).toBe(94)
      if (kind === 'md') {
        await viewer.getByRole('radio', { name: 'Source' }).click()
        const source = body.locator('pre')
        await expect(source).toContainText('Section 40 version 2')
        await settleFrames(reader)
        expect(await source.evaluate(el => el.scrollTop)).toBe(280)
        await version.click()
        await viewer.getByRole('menuitemradio', { name: /^Version 1\b/u }).click()
        await expect(source).toContainText('Section 40 version 1')
        await settleFrames(reader)
        expect(await source.evaluate(el => el.scrollTop)).toBe(280)
        await viewer.getByRole('radio', { name: 'Preview' }).click()
        await ready(1)
        await scroll(false)
      }
      if (kind === 'pdf') {
        await publish(3)
        await expect(openRevision(3)).toBeVisible()
        await ready(2)
        await openRevision(3).click()
        await ready(3)
        await scroll(false)
      }
    })
  })
}

for (const mobile of [false, true]) {
  test(`preserves viewer position in the ${mobile ? 'mobile' : 'desktop'} library`, async ({ page, browser, leapmuxServer, agentWorkingDir, modelScript }) => {
    const prefix = `catalog-${crypto.randomUUID().slice(0, 8)}`
    const local = leapmuxServer.workerId
    const secondaryFileSuffixes = ['East.md', 'West.md']
    await withNativeWorker(leapmuxServer, { dataDirPrefix: 'reader-worker', workerName: 'Library East with a long name for the mobile card' }, async ({ workerId, server }) => {
      await withTestWorkspace(server, 'Reader', async ({ workspaceId }) => {
        const cli = await mintCLITokenForAdmin(leapmuxServer)
        const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, agentWorkingDir)
        await waitForAgentStartupViaAPI(server.hubUrl, server.adminToken, local, workspaceId)
        await loginViaToken(page, server.adminToken)
        await openWorkspace(page, workspaceId)
        for (const suffix of secondaryFileSuffixes) {
          const name = `${prefix}-${suffix}`
          const path = join(agentWorkingDir, name)
          await writeFile(path, '# Published through FileViewer')
          const { id } = await runCLI(cli, [
            'file',
            'open',
            path,
            '--worker',
            workerId,
            '--workspace',
            workspaceId,
            '--dir',
            agentWorkingDir,
          ]) as { id: string }
          await tabById(page, id).click()
          await visibleOnly(page.getByTestId('file-save-artifact-trigger')).click()
          await page.getByRole('menuitem', { name: 'Save as New Artifact' }).click()
          await expect(artifactViewer(page, name)).toBeVisible()
        }
        await writeFile(join(agentWorkingDir, 'catalog.mjs'), `
          import { execFileSync } from 'node:child_process'
          import { readFileSync, writeFileSync } from 'node:fs'
          const publish = (...args) => JSON.parse(execFileSync(process.env.LEAPMUX_CONTROL_CLI, ['artifact', ...args, '--json'])).data
          const prefix = '${prefix}'
          const create = label => publish('publish', 'notes.md', '--title', prefix + '-' + label)
          if (process.argv[2] === 'initial') {
            for (let n = 0; n < 160; n++) {
              const item = create(String(n).padStart(3, '0'))
              if (n === 120) writeFileSync('revision.json', JSON.stringify(item))
            }
          } else if (process.argv[2] === 'update') {
            create('arrival')
            const base = JSON.parse(readFileSync('revision.json', 'utf8'))
            publish('revise', base.artifactId, 'second.md', '--source-message', base.messageId, '--title', prefix + '-changed')
          } else if (process.argv[2] === 'while-hidden') {
            create('while-hidden')
          } else {
            create('000-newest')
          }
        `)
        await withExtraClients(browser, leapmuxServer, 1, async ([publisher]) => {
          await loginViaToken(publisher, server.adminToken)
          await openWorkspace(publisher, workspaceId)
          await tabById(publisher, agentId).click()
          // Keep one publishing turn open. Each tool result reaches the model
          // before the reader requests the next change to the catalog.
          const actions = [
            'initial',
            'update',
            'while-hidden',
            'latest',
          ] as const
          const firstStep = await modelScript.queue(...actions.map(action => ({
            gate: action,
            toolCalls: [
              bashToolCall(AgentProvider.CLAUDE_CODE, `catalog-${action}`, `node catalog.mjs ${action}`),
            ],
          })), { text: 'Catalog published.' })
          await sendMessage(publisher, modelScript.prompt('Publish the catalog in four steps.'), 'insert')
          const publish = async (action: typeof actions[number]) => {
            await modelScript.waitForGate(action)
            await modelScript.releaseGate(action)
            const next = firstStep + actions.indexOf(action) + 2
            await approveNativeToolsUntil(publisher, async () => (await modelScript.status()).nextStep >= next)
            await modelScript.waitForSteps(next)
          }
          await publish('initial')
          if (!mobile) {
            const sidebar = visibleOnly(page.getByTestId('artifacts-sidebar-section'))
            // A fresh search starts at page one even if live updates retained all 160 rows.
            await sidebar.getByRole('searchbox').fill(prefix)
            const more = sidebar.getByRole('button', { name: 'Load More' })
            await more.scrollIntoViewIfNeeded()
            const button = (await more.boundingBox())!
            const row = (await sidebar.locator('[data-artifact-sidebar-row]').last().boundingBox())!
            await test.info().attach('load-more', { body: await sidebar.screenshot(), contentType: 'image/png' })
            expect(button.height).toBeLessThanOrEqual(24)
            expect(button.x + button.width).toBeCloseTo(row.x + row.width, 0)
          }
          await visibleOnly(page.getByTestId('sidebar-artifacts-expand')).first().click()
          const library = visibleOnly(page.getByTestId('artifacts-library-tab'))
          await expect(library).toBeVisible()
          const tab = await selectedTabRow(page).getAttribute('data-tab-id')
          if (mobile)
            await page.setViewportSize({ width: 390, height: 844 })
          const search = library.getByRole('searchbox')
          await search.fill(`${prefix}-159`)
          await expect(library.locator('[data-artifact-worker]')).toHaveCount(1)
          await search.fill(prefix)
          const attr = mobile ? 'data-artifact-mobile-row' : 'data-artifact-row'
          const rows = library.locator(`[${attr}]`)
          const localRows = rows.and(page.locator(`[data-artifact-worker="${local}"]`))
          const body = (mobile
            ? library.getByTestId('artifacts-library-mobile-list')
            : library.getByRole('treegrid')).locator('..')
          const more = library.getByRole('button', { name: 'Load More' })
          await expect(localRows).toHaveCount(50)
          await more.click()
          await expect(localRows).toHaveCount(100)
          await expect(rows).toHaveCount(102)
          if (mobile)
            expect(await rows.evaluateAll(list => new Set(list.map(row => row.getBoundingClientRect().height)).size)).toBeGreaterThan(1)
          const byId = (id: string) => library.locator(`[${attr}="${id}"]`)
          const byTitle = (suffix: string) => rows.filter({
            has: page.getByRole('button', { name: `${prefix}-${suffix}`, exact: true }),
          })
          const titleColumn = library.getByRole('columnheader', { name: 'Title' })
          const readRows = () => rows.evaluateAll((elements, idAttribute) => elements.map(row => ({
            id: row.getAttribute(idAttribute)!,
            worker: row.getAttribute('data-artifact-worker')!,
            title: row.querySelector('[data-artifact-row-action="open-title"] > span')!.textContent!.trim(),
          })), attr)
          const expectedTitles = (first: number) => [
            ...Array.from({ length: 160 - first }, (_, index) => String(first + index).padStart(3, '0')),
            ...secondaryFileSuffixes,
          ].map(suffix => `${prefix}-${suffix}`)
          const selectedIds: string[] = []
          if (!mobile) {
            await titleColumn.getByRole('button').click()
            for (const suffix of ['060', 'East.md']) {
              const row = byTitle(suffix)
              selectedIds.push((await row.getAttribute(attr))!)
              await row.getByRole('checkbox').check()
            }
            await expect(library.getByText('2 selected')).toBeVisible()
          }
          const opening = await readRows()
          expect(opening.map(row => row.title).sort()).toEqual(expectedTitles(60).sort())
          expect(opening.filter(row => row.worker === workerId).map(row => row.title).sort())
            .toEqual(secondaryFileSuffixes.map(suffix => `${prefix}-${suffix}`))
          const changedId = (await byTitle('120').getAttribute(attr))!
          const key = (await localRows.nth(65).getAttribute(attr))!
          const next = (await localRows.nth(66).getAttribute(attr))!
          const anchor = byId(key)
          const distance = async (row: Locator) => (await row.boundingBox())!.y - (await body.boundingBox())!.y
          const delta = await distance(anchor)
          await body.evaluate((el, offset) => el.scrollTop += offset + 6, delta)
          await settleFrames(page)
          const initial = await distance(anchor)
          expect(Math.abs(initial + 6)).toBeLessThanOrEqual(1)
          const check = async (id: string) => {
            await settleFrames(page)
            const actual = await distance(byId(id))
            await test.info().attach('Library anchor', {
              body: JSON.stringify({ id, initial, actual }),
              contentType: 'application/json',
            })
            expect(Math.abs(actual - initial)).toBeLessThanOrEqual(1)
            await expect(search).toHaveValue(prefix)
            if (!mobile) {
              await expect(library.getByText('2 selected')).toBeVisible()
              for (const selected of selectedIds)
                await expect(byId(selected).getByRole('checkbox')).toBeChecked()
              await expect(titleColumn).toHaveAttribute('aria-sort', 'ascending')
              const titles = (await readRows()).map(row => row.title)
              const compare = new Intl.Collator(undefined, { sensitivity: 'base' })
              expect(titles).toEqual(titles.toSorted(compare.compare))
            }
          }
          if (!mobile)
            await anchor.getByRole('checkbox').focus()
          await publish('update')
          await expect(library.getByText(`${prefix}-changed`, { exact: true })).toBeVisible()
          await expect(localRows).toHaveCount(101)
          await expect(byId(changedId)).toContainText(`${prefix}-changed`)
          await expect(byTitle('120')).toHaveCount(0)
          const arrivalId = (await byTitle('arrival').getAttribute(attr))!
          const withArrival = opening.map(row => row.id === changedId
            ? { ...row, title: `${prefix}-changed` }
            : row).concat({ id: arrivalId, worker: local, title: `${prefix}-arrival` })
          const byIdentity = (a: { id: string }, b: { id: string }) => a.id.localeCompare(b.id)
          expect((await readRows()).sort(byIdentity)).toEqual(withArrival.sort(byIdentity))
          await check(key)
          if (!mobile)
            await expect(anchor.getByRole('checkbox')).toBeFocused()
          const refresh = library.getByRole('button', { name: 'Refresh Artifacts' })
          await refresh.click()
          await expect(refresh).toBeEnabled()
          await check(key)
          async function selectTab(id: string) {
            if (!mobile)
              return tabById(page, id).click()
            await page.getByTestId('tab-chip').click()
            await page.getByTestId('tab-sheet-row').and(page.locator(tabIdSelector(id))).click()
          }
          await selectTab(agentId)
          await expect(library).toHaveCount(0)
          await publish('while-hidden')
          await selectTab(tab!)
          await expect(byTitle('while-hidden')).toBeVisible()
          await expect(localRows).toHaveCount(102)
          const hiddenArrivalId = (await byTitle('while-hidden').getAttribute(attr))!
          const withHiddenArrival = withArrival.concat({ id: hiddenArrivalId, worker: local, title: `${prefix}-while-hidden` })
          expect((await readRows()).sort(byIdentity)).toEqual(withHiddenArrival.sort(byIdentity))
          await check(key)
          await runCLI(cli, [
            'artifact',
            'hide',
            key,
            '--worker',
            local,
          ])
          await expect(anchor).toHaveCount(0)
          const backfillTitle = `${prefix}-059`
          const backfill = byTitle('059')
          await expect(backfill).toBeVisible()
          await expect(localRows).toHaveCount(102)
          const backfillId = (await backfill.getAttribute(attr))!
          const afterHide = withHiddenArrival.filter(row => row.id !== key)
            .concat({ id: backfillId, worker: local, title: backfillTitle })
          expect((await readRows()).sort(byIdentity)).toEqual(afterHide.sort(byIdentity))
          await check(next)
          await body.evaluate(el => el.scrollTop = 0)
          await publish('latest')
          await waitForAgentIdle(publisher)
          await expect(rows.first()).toContainText(`${prefix}-000-newest`)
          await expect(byTitle('000-newest')).toBeInViewport()
          expect(await body.evaluate(el => el.scrollTop)).toBe(0)
          await expect(localRows).toHaveCount(103)
          const newestId = (await byTitle('000-newest').getAttribute(attr))!
          const beforeMore = afterHide
            .concat({ id: newestId, worker: local, title: `${prefix}-000-newest` })
          expect((await readRows()).sort(byIdentity)).toEqual(beforeMore.sort(byIdentity))
          await more.click()
          await expect(localRows).toHaveCount(153)
          const finalRows = await readRows()
          expect(new Set(finalRows.map(row => row.id)).size).toBe(155)
          expect(finalRows.filter(row => beforeMore.some(previous => previous.id === row.id)).sort(byIdentity))
            .toEqual(beforeMore)
          const existingTitles = new Set(beforeMore.map(row => row.title))
          expect(finalRows.filter(row => !existingTitles.has(row.title)).map(row => row.title).sort())
            .toEqual(Array.from({ length: 50 }, (_, index) => `${prefix}-${String(index + 9).padStart(3, '0')}`))
        })
      })
    })
  })
}
