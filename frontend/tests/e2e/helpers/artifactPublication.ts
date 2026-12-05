import type { NativeScenarioContext } from './nativeScenario'
import { Buffer } from 'node:buffer'
import { readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { runNativeToolTurn } from './nativeToolExecution'
import { bashToolCall } from './providerToolCalls'
import { createTestDirectory } from './runDirectory'
import { quotePosixShellArgument } from './shellArguments'
import { agentTabs, visibleOnly } from './ui'

export async function exerciseArtifactPublication(context: NativeScenarioContext) {
  const raw = Buffer.from([0, 255, 13, 10, 0, 1])
  const report = {
    version: 1,
    title: 'CI run summary',
    blocks: [
      {
        id: 'result',
        title: 'Test outcome',
        metric: { label: 'Completed', value: '12' },
      },
    ],
  }
  const html = `<!doctype html>
<label>Queue target <input id="target" type="range" min="1" max="9" value="2"></label>
<p id="status">Static queue</p>
<script>
  const status = document.getElementById('status');
  const target = document.getElementById('target');
  status.textContent = 'Queue ready';
  target.addEventListener('input', () => {
    status.textContent = 'Queue target ' + target.value;
  });
</script>
`
  const directory = createTestDirectory('artifact-publication-')
  const runner = join(directory, 'publish.mjs')
  await writeFile(runner, `
import { execFileSync } from 'node:child_process'
import { strict as assert } from 'node:assert'
import { Buffer } from 'node:buffer'
assert.equal(process.env.LEAPMUX_ARTIFACTS, '1')
const cli = process.env.LEAPMUX_CONTROL_CLI
function publish(args, input) {
  return JSON.parse(execFileSync(cli, ['artifact', ...args, '--input', '-', '--json'], { input })).data
}
const report = ${JSON.stringify(report)}
const first = publish(['publish', '--kind', 'report', '--request-id', 'report-original'], JSON.stringify(report))
const replay = publish(['publish', '--kind', 'report', '--request-id', 'report-original'], JSON.stringify(report))
assert.deepEqual(replay, first)
const next = publish(['revise', first.artifactId, '--base-revision', first.revisionId, '--source-message', first.messageId, '--request-id', 'report-next'], JSON.stringify({ ...report, blocks: [{ ...report.blocks[0], metric: { label: 'Completed', value: '17' } }] }))
assert.equal(next.revision, 2)
publish(['publish', '--kind', 'csv', '--request-id', 'csv', '--title', 'Timing samples'], 'Step,Seconds\\r\\nBuild,002\\r\\n')
publish(['publish', '--kind', 'html', '--request-id', 'simulation', '--title', 'Queue controls', '--file-name', 'queue.html'], ${JSON.stringify(html)})
const binary = Buffer.from(${JSON.stringify(Array.from(raw))})
const receipt = publish(['publish', '--kind', 'binary', '--request-id', 'bytes', '--title', 'Raw measurements', '--file-name', 'timings.bin'], binary)
assert.deepEqual(execFileSync(cli, ['artifact', 'get', receipt.artifactId, '--revision', receipt.revisionId, '--source-message', receipt.messageId]), binary)
`)
  const callId = 'publish-artifacts'
  await runNativeToolTurn(context, {
    prompt: 'Publish the collected build results.',
    toolCalls: [
      bashToolCall(context.provider, callId, `node ${quotePosixShellArgument(runner)}`),
    ],
    answer: 'The collected results are ready.',
  })
  const page = context.page
  const binaryCard = page.getByRole('region', { name: 'Raw measurements' }).and(page.locator(':visible'))
  await expect(binaryCard).toBeVisible()
  const saved = page.waitForEvent('download')
  await binaryCard.getByRole('button', { name: 'Download' }).click()
  const download = await saved
  expect(download.suggestedFilename()).toBe('timings-v1.bin')
  expect(await readFile(await download.path())).toEqual(raw)
  const reportCards = page.getByRole('region', { name: report.title }).and(page.locator(':visible'))
  await expect(reportCards).toHaveCount(2)
  await reportCards.filter({ hasText: 'v2' }).getByRole('button', { name: 'Open in tab' }).click()
  const reader = page.getByRole('region', { name: report.title }).and(page.locator(':visible'))
  await expect(reader.getByRole('region', { name: 'Test outcome' })).toContainText('Completed 17')
  await expect(reader.getByText('Version 2', { exact: true })).toBeVisible()

  await agentTabs(page).first().click()
  const htmlCard = visibleOnly(page.getByRole('region', { name: 'Queue controls' }))
  const openHtml = () => htmlCard.getByRole('button', { name: 'Open in tab', exact: true }).click()
  await openHtml()
  const htmlReader = htmlCard.filter({
    has: page.getByRole('heading', { name: 'Queue controls', exact: true }),
  })
  const preview = htmlReader.getByRole('region', { name: 'HTML preview' })
  await expect(preview.getByText('Static queue')).toBeVisible()
  await htmlReader.getByRole('button', { name: 'Run preview' }).click()
  await expect(preview.getByText('Queue ready')).toBeVisible()
  const slider = preview.getByRole('slider', { name: 'Queue target' })
  await slider.press('End')
  await expect(preview.getByText('Queue target 9')).toBeVisible()
  await agentTabs(page).first().click()
  await openHtml()
  await expect(preview.getByText('Static queue')).toBeVisible()
  await expect(htmlReader.getByRole('button', { name: 'Run preview' })).toBeVisible()
  await expect(page.getByRole('tab', { name: 'Queue controls', exact: true })).toHaveCount(1)
  const downloadHTML = page.waitForEvent('download')
  await htmlReader.getByRole('button', { name: 'Download HTML source' }).click()
  expect(await readFile(await (await downloadHTML).path(), 'utf8')).toBe(html)
}
