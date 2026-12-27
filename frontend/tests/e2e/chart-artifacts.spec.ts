import type { Locator, Page } from '@playwright/test'
import { readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
import { create, toJsonString } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactChartShape, ArtifactChartSnapshotSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { test as base } from './fixtures'
import { approveNativeToolsUntil } from './helpers/nativeToolExecution'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendMessage, visibleOnly, waitForAgentIdle } from './helpers/ui'
import { initGitRepo } from './helpers/worktree'

const executable = process.platform === 'win32'
  ? 'leapmux.exe'
  : 'leapmux'

function artifactViewer(page: Page, name: string): Locator {
  return visibleOnly(page.getByRole('region', { name, exact: true }))
}

const BAR_CHART_JSON = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
  title: 'Quarterly Latency',
  shape: ArtifactChartShape.BAR,
  labels: ['Q1', 'Q2', 'Q3'],
  series: [
    {
      id: 'series-1',
      label: 'P50',
      data: {
        case: 'values',
        value: { values: [18, 14, 11] },
      },
    },
    {
      id: 'series-2',
      label: 'P99',
      data: {
        case: 'values',
        value: { values: [42, 35, 29] },
      },
    },
  ],
}))

const RADAR_CHART_JSON = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
  title: 'Model Profile',
  shape: ArtifactChartShape.RADAR,
  labels: ['Speed', 'Quality', 'Safety', 'Cost'],
  series: [
    {
      id: 'series-1',
      label: 'Model A',
      data: {
        case: 'values',
        value: { values: [85, 92, 90, 70] },
      },
    },
    {
      id: 'series-2',
      label: 'Model B',
      data: {
        case: 'values',
        value: { values: [72, 88, 95, 86] },
      },
    },
  ],
}))

const POLAR_AREA_CHART_JSON = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
  title: 'Regional Share',
  shape: ArtifactChartShape.POLAR_AREA,
  labels: ['North', 'East', 'South', 'West'],
  series: [
    {
      id: 'series-1',
      label: 'Regions',
      data: {
        case: 'values',
        value: { values: [30, 50, 20, 40] },
      },
    },
  ],
}))

const test = base.extend<{ agentWorkingDir: string }>({
  agentWorkingDir: async ({}, use) => {
    const directory = createTestDirectory('chart-artifacts-')
    initGitRepo(directory)
    await writeFile(join(directory, 'bar.json'), BAR_CHART_JSON)
    await writeFile(join(directory, 'radar.json'), RADAR_CHART_JSON)
    await writeFile(join(directory, 'polar.json'), POLAR_AREA_CHART_JSON)
    await use(directory)
  },
})

test('renders bar, radar, and polarArea chart artifacts inline, in an Artifact tab with Data toggle and tooltip, and exports script-free HTML', async ({
  page,
  authenticatedWorkspace,
  modelScript,
}) => {
  void authenticatedWorkspace
  const step = await modelScript.queue(
    {
      toolCalls: [
        bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-bar', `${executable} artifact publish --kind chart --title "Quarterly Latency" --input bar.json`),
        bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-radar', `${executable} artifact publish --kind chart --title "Model Profile" --input radar.json`),
        bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-polar', `${executable} artifact publish --kind chart --title "Regional Share" --input polar.json`),
      ],
    },
    { text: 'Published bar, radar, and polar area charts.' },
  )

  await sendMessage(page, modelScript.prompt('Publish the bar, radar, and polar area charts.'))
  await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
  await modelScript.waitForSteps(step + 2)
  await waitForAgentIdle(page)

  // 1. Inline chat rendering: all three shapes render real SVG charts without angular-axes fallbacks.
  const barCard = artifactViewer(page, 'Quarterly Latency')
  await expect(barCard).toBeVisible()
  await expect(barCard.locator('svg.ts-chart[role="img"]')).toBeVisible()
  await expect(barCard.locator('g.ts-chart__bar-y path')).toHaveCount(6)

  const radarCard = artifactViewer(page, 'Model Profile')
  await expect(radarCard).toBeVisible()
  await expect(radarCard.locator('svg.ts-chart[role="img"]')).toBeVisible()
  await expect(radarCard).not.toContainText('angular axes')
  await expect(radarCard).toContainText('Speed')
  await expect(radarCard.locator('table')).toHaveCount(0)

  const polarCard = artifactViewer(page, 'Regional Share')
  await expect(polarCard).toBeVisible()
  await expect(polarCard.locator('svg.ts-chart[role="img"]')).toBeVisible()
  await expect(polarCard).not.toContainText('angular axes')
  await expect(polarCard).toContainText('North')
  await expect(polarCard.locator('table')).toHaveCount(0)

  // 2. Open radar chart in an Artifact tab, toggle Preview <-> Data, and verify keyboard tooltip.
  await radarCard.getByRole('button', { name: 'Open in Tab' }).click()
  const tabReader = visibleOnly(page.getByRole('region', { name: 'Model Profile', exact: true })).filter({
    has: page.getByRole('heading', { name: 'Model Profile', exact: true }),
  })
  await expect(tabReader).toBeVisible()
  const tabSvg = tabReader.locator('svg.ts-chart[role="img"]')
  await expect(tabSvg).toBeVisible()

  // Keyboard focus displays the Warm Precision frosted chart tooltip popover.
  await tabSvg.focus()
  await page.keyboard.press('ArrowRight')
  const chartTooltip = visibleOnly(page.locator('.ts-chart-tooltip')).first()
  await expect(chartTooltip).toBeVisible()
  await expect(chartTooltip).toContainText('Model A')
  await page.keyboard.press('Escape')

  // Toggle Preview -> Data -> Preview.
  await tabReader.getByRole('radio', { name: 'Data', exact: true }).click()
  await expect(tabReader.locator('table')).toBeVisible()
  await expect(tabReader.locator('table')).toContainText('Speed')
  await expect(tabReader.locator('table')).toContainText('92')

  await tabReader.getByRole('radio', { name: 'Preview', exact: true }).click()
  await expect(tabSvg).toBeVisible()

  // 3. Export as HTML and verify downloaded portable HTML contains static SVG, CSS tokens, and zero <script>.
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    tabReader.getByRole('button', { name: 'Export as HTML' }).click(),
  ])
  const downloadPath = await download.path()
  expect(downloadPath).toBeTruthy()
  const exportedHtml = await readFile(downloadPath!, 'utf8')
  expect(exportedHtml).toContain('class="ts-chart export-chart-svg"')
  expect(exportedHtml).toContain('var(--chart-series-1)')
  expect(exportedHtml).not.toContain('<script')
  expect(exportedHtml).toContain('Speed')
  expect(exportedHtml).toContain('<summary>Chart data</summary>')
})
