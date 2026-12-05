import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { Buffer } from 'node:buffer'
import { readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { captureClipboardText } from '../helpers/clipboardCapture'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { bashToolCall } from '../helpers/providerToolCalls'
import { createTestDirectory } from '../helpers/runDirectory'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { agentTabs, applyPermissionPreset, expectSettingsOptionChosen, tabById, visibleOnly, waitForSettingsHydrated } from '../helpers/ui'
import { codexExecContext } from './scenarios'

const report = {
  version: 1,
  title: 'CI jobs and queue',
  tables: [
    {
      id: 'jobs',
      title: 'Jobs',
      columns: [
        { id: 'name', label: 'Job' },
        { id: 'branch', label: 'Branch' },
        { id: 'wait', label: 'Wait' },
      ],
      rows: [
        {
          id: 'build',
          cells: [
            { text: 'Build' },
            { text: 'main' },
            { number: 12 },
          ],
        },
        {
          id: 'lint',
          cells: [
            { text: 'Lint' },
            { text: 'staging' },
            { number: 0 },
          ],
        },
      ],
    },
  ],
  filters: [
    {
      id: 'branch',
      label: 'Branch',
      tableId: 'jobs',
      columnId: 'branch',
    },
  ],
  blocks: [
    { id: 'rows', title: 'Jobs', tableId: 'jobs' },
    {
      id: 'chart',
      title: 'Wait by job',
      chart: {
        table: {
          tableId: 'jobs',
          labelColumnId: 'name',
          seriesColumnIds: ['wait'],
          shape: 'ARTIFACT_CHART_SHAPE_BAR',
        },
      },
    },
    {
      id: 'queue',
      title: 'Queue stages',
      graph: {
        selectionTableId: 'jobs',
        nodes: [
          { id: 'queued', label: 'Queued' },
          { id: 'running', label: 'Running' },
        ],
        edges: [
          {
            id: 'run',
            from: 'queued',
            to: 'running',
            label: 'Start',
          },
        ],
        steps: [
          {
            id: 'enqueue',
            label: 'Enqueue',
            description: 'A build enters the queue.',
            nodeIds: ['queued'],
            durationMs: 10000,
            rowId: 'build',
          },
          {
            id: 'assign',
            label: 'Assign',
            description: 'A runner takes the build.',
            nodeIds: ['running'],
            edgeIds: ['run'],
            durationMs: 10000,
            rowId: 'build',
          },
          {
            id: 'execute',
            label: 'Execute',
            description: 'The lint job runs.',
            nodeIds: ['running'],
            durationMs: 10000,
            rowId: 'lint',
          },
        ],
      },
    },
  ],
}
const csv = '\uFEFFTask,Seconds\r\n"Build, stage",0012\r\n'
const tsv = 'Task\tSeconds\r\nLint\t0000\r\n'

async function publishReport(native: ManagedNativeScenarioContext, tables = false) {
  await waitForSettingsHydrated(native.page, 'permissionMode')
  await applyPermissionPreset(native.page, 'bypass')
  await expectSettingsOptionChosen(native.page, 'permission_profile-:danger-full-access')
  const directory = createTestDirectory('artifact-report-interaction-')
  const runner = join(directory, 'publish.mjs')
  await writeFile(runner, `
import { execFileSync } from 'node:child_process'
const cli = process.env.LEAPMUX_CONTROL_CLI
function publish(kind, request, input) {
  execFileSync(cli, ['artifact', 'publish', '--kind', kind, '--request-id', request, '--input', '-', '--title', request], { input })
}
publish('report', ${JSON.stringify(report.title)}, JSON.stringify(${JSON.stringify(report)}))
${tables
  ? `publish('csv', 'CI CSV', ${JSON.stringify(csv)})\npublish('tsv', 'CI TSV', ${JSON.stringify(tsv)})`
  : ''}
`)
  await runNativeToolTurn(codexExecContext(native), {
    prompt: 'Publish the CI jobs and queue report.',
    toolCalls: [
      bashToolCall(native.provider, 'publish-report', `node ${quotePosixShellArgument(runner)}`),
    ],
    answer: 'The CI jobs report is ready.',
  })
}

codexTest('reviews a native report with pointer and keyboard and pauses playback when hidden', async ({ native }, testInfo) => {
  const { page } = native
  await publishReport(native, true)
  const card = visibleOnly(page.getByRole('region', { name: report.title }))
  await card.getByRole('button', { name: 'Open in tab' }).click()
  const reader = visibleOnly(page.getByRole('region', { name: report.title }))
  const table = reader.getByRole('region', { name: 'Jobs' })
  const chart = reader.getByRole('group', { name: /Wait by job/u })
  const graph = reader.getByRole('region', { name: 'Queue stages' })
  const branch = reader.getByRole('button', { name: 'Branch All' })
  await branch.click()
  const search = page.getByRole('searchbox', { name: 'Filter Branch choices' })
  await search.click()
  await search.pressSequentially('stag')
  await expect(page.getByRole('menuitemradio', { name: 'main', exact: true })).toHaveCount(0)
  const staging = page.getByRole('menuitemradio', { name: 'staging', exact: true })
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('ArrowDown')
  await expect(staging).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(reader.getByRole('button', { name: 'Branch staging' })).toBeFocused()
  await expect(table.getByRole('cell', { name: '0', exact: true })).toBeVisible()
  await chart.press('End')
  await expect(chart).toHaveAccessibleName('Wait by job. Selected Lint.')
  await expect(graph.getByRole('status')).toContainText('Execute')
  await reader.getByRole('button', { name: 'Branch staging' }).click()
  await page.getByRole('menuitemradio', { name: 'main', exact: true }).click()
  await expect(reader.getByRole('status').filter({ hasText: 'The selected row is outside the filters.' })).toBeVisible()
  await table.getByRole('button', { name: 'Wait', exact: true }).click()
  await expect(table.getByRole('columnheader', { name: 'Wait' })).toHaveAttribute('aria-sort', 'ascending')
  await graph.getByRole('button', { name: 'Restart' }).press('Enter')
  await graph.getByRole('button', { name: 'Next' }).press('Enter')
  await expect(graph.getByRole('status')).toContainText('Assign')
  const reportTab = visibleOnly(page.getByRole('tab', { selected: true })).and(page.locator('[data-tab-type="artifact"]'))
  await expect(reportTab).toContainText(report.title)
  const reportTabId = await reportTab.getAttribute('data-tab-id')
  if (!reportTabId)
    throw new Error('The report viewer has no tab ID.')

  await page.clock.install()
  await graph.getByRole('button', { name: 'Play' }).click()
  await expect(graph.getByRole('button', { name: 'Pause' })).toBeVisible()
  await agentTabs(page).first().click()
  await page.clock.runFor(11000)
  await tabById(page, reportTabId).click()
  await expect(graph.getByRole('status')).toContainText('Assign')
  await expect(graph.getByRole('button', { name: 'Play' })).toBeVisible()

  await graph.getByRole('button', { name: 'Play' }).click()
  await expect(graph.getByRole('button', { name: 'Pause' })).toBeVisible()
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await expect(graph.getByRole('button', { name: 'Play' })).toBeDisabled()
  await page.clock.runFor(11000)
  await expect(graph.getByRole('status')).toContainText('Assign')
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await expect(graph.getByRole('button', { name: 'Play' })).toBeEnabled()
  await testInfo.attach('wide CI report', { body: await page.screenshot(), contentType: 'image/png' })

  await agentTabs(page).first().click()
  for (const [title, bytes, markdown] of [
    ['CI CSV', csv, '| Task | Seconds |\n| --- | --- |\n| Build, stage | 0012 |'],
    ['CI TSV', tsv, '| Task | Seconds |\n| --- | --- |\n| Lint | 0000 |'],
  ] as const) {
    const occurrence = visibleOnly(page.getByRole('region', { name: title }))
    await occurrence.scrollIntoViewIfNeeded()
    await expect(occurrence.getByRole('button', { name: 'Copy as Markdown' })).toBeVisible()
    expect(await captureClipboardText(page, () => occurrence.getByRole('button', { name: 'Copy as Markdown' }).click())).toBe(markdown)
    await occurrence.getByRole('button', { name: 'Open in tab' }).click()
    const save = page.waitForEvent('download')
    await visibleOnly(page.getByRole('region', { name: title })).getByRole('button', { name: 'Download original' }).click()
    expect(await readFile(await (await save).path())).toEqual(Buffer.from(bytes))
    await agentTabs(page).first().click()
  }
})

codexTest('filters and steps a narrow native report by touch', async ({ native, browser }, testInfo) => {
  await publishReport(native)
  const context = await browser.newContext({
    storageState: await native.page.context().storageState({ indexedDB: true }),
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    reducedMotion: 'reduce',
  })
  try {
    const page = await context.newPage()
    await page.goto(native.page.url())
    const card = visibleOnly(page.getByRole('region', { name: report.title }))
    await card.getByRole('button', { name: 'Open in tab' }).tap()
    const reader = visibleOnly(page.getByRole('region', { name: report.title }))
    await reader.getByRole('button', { name: 'Branch All' }).tap()
    const search = page.getByRole('searchbox', { name: 'Filter Branch choices' })
    await search.tap()
    await expect(search).toBeFocused()
    await page.getByRole('menuitemradio', { name: 'main', exact: true }).tap()
    await expect(reader.getByRole('button', { name: 'Branch main' })).toBeFocused()
    const graph = reader.getByRole('region', { name: 'Queue stages' })
    await expect(graph.getByRole('button', { name: 'Play' })).toBeDisabled()
    await graph.getByRole('button', { name: 'Next' }).tap()
    await expect(graph.getByRole('status')).toContainText('Assign')
    await expect(reader.getByRole('region', { name: 'Jobs' }).getByRole('button', { name: 'Build', exact: true })).toHaveAttribute('aria-pressed', 'true')
    await testInfo.attach('narrow CI report', { body: await page.screenshot(), contentType: 'image/png' })
  }
  finally {
    await context.close()
  }
})
