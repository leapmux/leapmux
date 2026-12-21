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
import { agentTabs, applyPermissionPreset, expectSettingsOptionChosen, selectedTabRow, visibleOnly, waitForSettingsHydrated } from '../helpers/ui'
import { codexExecContext } from './scenarios'

const chartTitle = 'Wait by job'
const chartSnapshot = {
  title: chartTitle,
  shape: 'ARTIFACT_CHART_SHAPE_BAR',
  labels: ['Build', 'Lint'],
  series: [
    {
      id: 'wait',
      label: 'Wait',
      values: {
        values: [12, 0],
      },
    },
  ],
}
const csv = '\uFEFFTask,Seconds\r\n"Build, stage",0012\r\nLint,0000\r\n'
const tsv = 'Task\tSeconds\r\nLint\t0000\r\n'

async function publishArtifacts(native: ManagedNativeScenarioContext, tables = false) {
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
publish('chart', ${JSON.stringify(chartTitle)}, JSON.stringify(${JSON.stringify(chartSnapshot)}))
${tables
  ? `publish('csv', 'CI CSV', ${JSON.stringify(csv)})\npublish('tsv', 'CI TSV', ${JSON.stringify(tsv)})`
  : ''}
`)
  await runNativeToolTurn(codexExecContext(native), {
    prompt: 'Publish the CI wait chart and delimited tables.',
    toolCalls: [
      bashToolCall(native.provider, 'publish-artifacts', `node ${quotePosixShellArgument(runner)}`),
    ],
    answer: 'The CI wait chart and tables are ready.',
  })
}

codexTest('reviews native chart and delimited artifacts with pointer and keyboard', async ({ native }, testInfo) => {
  const { page } = native
  await publishArtifacts(native, true)
  const card = visibleOnly(page.getByRole('region', { name: chartTitle }))
  await card.getByRole('button', { name: 'Open in Tab' }).click()
  const reader = visibleOnly(page.getByRole('region', { name: chartTitle }))
  await expect(reader.getByRole('img', { name: chartTitle })).toBeVisible()
  await reader.getByRole('radio', { name: 'Data' }).click()
  await expect(reader.getByRole('rowheader', { name: 'Build', exact: true })).toBeVisible()
  await expect(reader.getByRole('rowheader', { name: 'Lint', exact: true })).toBeVisible()
  await reader.getByRole('radio', { name: 'Preview' }).click()
  await expect(reader.getByRole('img', { name: chartTitle })).toBeVisible()
  const chartTab = selectedTabRow(page).and(page.locator('[data-tab-type="artifact"]'))
  await expect(chartTab).toContainText(chartTitle)
  await testInfo.attach('wide CI chart', { body: await page.screenshot(), contentType: 'image/png' })

  await agentTabs(page).first().click()
  for (const [title, bytes, markdown] of [
    ['CI CSV', csv, '| Task | Seconds |\n| --- | --- |\n| Build, stage | 0012 |\n| Lint | 0000 |'],
    ['CI TSV', tsv, '| Task | Seconds |\n| --- | --- |\n| Lint | 0000 |'],
  ] as const) {
    const occurrence = visibleOnly(page.getByRole('region', { name: title }))
    await occurrence.scrollIntoViewIfNeeded()
    await expect(occurrence.getByRole('button', { name: 'Copy as Markdown' })).toBeVisible()
    expect(await captureClipboardText(page, () => occurrence.getByRole('button', { name: 'Copy as Markdown' }).click())).toBe(markdown)
    await occurrence.getByRole('button', { name: 'Open in Tab' }).click()
    const tableReader = visibleOnly(page.getByRole('region', { name: title }))
    await tableReader.getByRole('button', { name: 'Seconds', exact: true }).click()
    await expect(tableReader.getByRole('columnheader', { name: 'Seconds' })).toHaveAttribute('aria-sort', 'ascending')
    const save = page.waitForEvent('download')
    await tableReader.getByRole('button', { name: 'Download original' }).click()
    expect(await readFile(await (await save).path())).toEqual(Buffer.from(bytes))
    await agentTabs(page).first().click()
  }
})

codexTest('reviews a narrow native chart artifact by touch', async ({ native, browser }, testInfo) => {
  await publishArtifacts(native)
  const context = await browser.newContext({
    storageState: await native.page.context().storageState({ indexedDB: true }),
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    reducedMotion: 'reduce',
  })
  try {
    const page = await context.newPage()
    await page.goto(native.page.url())
    const card = visibleOnly(page.getByRole('region', { name: chartTitle }))
    await card.getByRole('button', { name: 'Open in Tab' }).tap()
    const reader = visibleOnly(page.getByRole('region', { name: chartTitle }))
    await expect(reader.getByRole('img', { name: chartTitle })).toBeVisible()
    await reader.getByRole('radio', { name: 'Data' }).tap()
    await expect(reader.getByRole('rowheader', { name: 'Build', exact: true })).toBeVisible()
    await expect(reader.getByRole('rowheader', { name: 'Lint', exact: true })).toBeVisible()
    await testInfo.attach('narrow CI chart', { body: await page.screenshot(), contentType: 'image/png' })
  }
  finally {
    await context.close()
  }
})
