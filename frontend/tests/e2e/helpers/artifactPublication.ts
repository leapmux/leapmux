import type { ManagedNativeScenarioContext } from './nativeScenario'
import { Buffer } from 'node:buffer'
import { readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { ArtifactKind, ArtifactRepresentation, WorkerArtifactService } from '../../../src/generated/proto/leapmux/v1/artifact_pb'
import { getTestChannel } from './api'
import { nativeToolOutcome, selectedAgentTabId } from './nativeScenario'
import { runNativeToolTurn } from './nativeToolExecution'
import { bashToolCall } from './providerToolCalls'
import { createTestDirectory } from './runDirectory'
import { quotePosixShellArgument } from './shellArguments'
import { agentTabs, visibleOnly } from './ui'

interface PublicationReceipt {
  artifactId: string
  revisionId: string
  messageId: string
  seq: string
}

export async function exerciseArtifactPublication(context: ManagedNativeScenarioContext) {
  const raw = Buffer.from([0, 255, 13, 10, 0, 1])
  const csv = 'Step,Seconds\r\nBuild,002\r\n'
  const summaryTitle = 'CI run summary'
  const firstMarkdown = `# ${summaryTitle}\n\n## Test outcome\n\nCompleted 12\n\nThe packages are ready.\n`
  const nextMarkdown = `# ${summaryTitle}\n\n## Test outcome\n\nCompleted 17\n\nThe packages are ready.\n`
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
import { execFileSync, spawnSync } from 'node:child_process'
import { strict as assert } from 'node:assert'
import { Buffer } from 'node:buffer'
delete process.env.LEAPMUX_ARTIFACTS
const cli = process.env.LEAPMUX_CONTROL_CLI
function publish(args, input) {
  return JSON.parse(execFileSync(cli, ['artifact', ...args, '--input', '-', '--json'], { input })).data
}
const firstMarkdown = ${JSON.stringify(firstMarkdown)}
const nextMarkdown = ${JSON.stringify(nextMarkdown)}
const firstArgs = ['publish', '--kind', 'markdown', '--request-id', 'report-original', '--summary', 'The results cover the build and tests.']
const refusal = spawnSync(cli, ['artifact', 'publish', '--kind', 'report', '--request-id', 'report-original', '--input', '-', '--json'], {
  encoding: 'utf8',
  input: '{}',
})
assert.equal(refusal.error, undefined)
assert.notEqual(refusal.status, 0)
assert.match(refusal.stdout + refusal.stderr, /unsupported artifact kind/)
const first = publish(firstArgs, firstMarkdown)
const replay = publish(firstArgs, firstMarkdown)
assert.deepEqual(replay, first)
const next = publish(['revise', first.artifactId, '--base-revision', first.revisionId, '--source-message', first.messageId, '--request-id', 'report-next'], nextMarkdown)
assert.equal(next.revision, 2)
const csv = ${JSON.stringify(csv)}
const csvReceipt = publish(['publish', '--kind', 'csv', '--request-id', 'csv', '--title', 'Timing samples'], csv)
assert.equal(csvReceipt.kind, 'csv')
assert.deepEqual(execFileSync(cli, ['artifact', 'get', csvReceipt.artifactId, '--revision', csvReceipt.revisionId, '--source-message', csvReceipt.messageId]), Buffer.from(csv))
publish(['publish', '--kind', 'html', '--request-id', 'simulation', '--title', 'Queue controls', '--file-name', 'queue.html'], ${JSON.stringify(html)})
const binary = Buffer.from(${JSON.stringify(Array.from(raw))})
const receipt = publish(['publish', '--kind', 'binary', '--request-id', 'bytes', '--title', 'Raw measurements', '--file-name', 'timings.bin'], binary)
assert.deepEqual(execFileSync(cli, ['artifact', 'get', receipt.artifactId, '--revision', receipt.revisionId, '--source-message', receipt.messageId]), binary)
console.log('ARTIFACT_PROOF=' + JSON.stringify({ first, next, csv: csvReceipt }))
`)
  const callId = 'publish-artifacts'
  const turn = await runNativeToolTurn(context, {
    prompt: 'Publish the collected build results.',
    toolCalls: [
      bashToolCall(context.provider, callId, `node ${quotePosixShellArgument(runner)}`),
    ],
    answer: 'The collected results are ready.',
  })
  const outcome = await nativeToolOutcome(context, turn.resultRequest, callId)
  expect(outcome.failed).not.toBe(true)
  if (outcome.exitCode !== undefined)
    expect(outcome.exitCode).toBe(0)
  const proof = outcome.text.match(/ARTIFACT_PROOF=(\{[^\r\n]+\})/u)?.[1]
  if (!proof)
    throw new Error('The native shell did not report the completed CLI receipts.')
  const receipts = JSON.parse(proof) as { first: PublicationReceipt, next: PublicationReceipt, csv: PublicationReceipt }
  const page = context.page
  const agentId = await selectedAgentTabId(page)
  const { hubUrl, adminToken, workerId } = context.leapmuxServer
  const channel = await getTestChannel(hubUrl, adminToken)
  for (const [receipt, ordinal, kind] of [
    [receipts.first, 1n, ArtifactKind.MARKDOWN],
    [receipts.next, 2n, ArtifactKind.MARKDOWN],
    [receipts.csv, 1n, ArtifactKind.CSV],
  ] as const) {
    const response = await channel.callWorker(workerId, WorkerArtifactService.method.getArtifact, {
      address: {
        ref: { artifactId: receipt.artifactId, revisionId: receipt.revisionId },
        source: {
          reference: { case: 'messageId', value: receipt.messageId },
        },
      },
      representation: ArtifactRepresentation.SOURCE,
    })
    expect(response.view).toMatchObject({
      revision: {
        ref: { artifactId: receipt.artifactId, revisionId: receipt.revisionId },
        ordinal,
        kind,
      },
      source: {
        reference: { case: 'messageId', value: receipt.messageId },
      },
      origin: {
        agentId,
        messageId: receipt.messageId,
        messageSeq: BigInt(receipt.seq),
      },
    })
    if (kind === ArtifactKind.CSV)
      expect(Buffer.from(response.chunk)).toEqual(Buffer.from(csv))
  }
  const binaryCard = page.getByRole('region', { name: 'Raw measurements' }).and(page.locator(':visible'))
  await expect(binaryCard).toBeVisible()
  const saved = page.waitForEvent('download')
  await binaryCard.getByRole('button', { name: 'Download' }).click()
  const download = await saved
  expect(download.suggestedFilename()).toBe('timings-v1.bin')
  expect(await readFile(await download.path())).toEqual(raw)
  const reportCards = page.getByRole('region', { name: summaryTitle }).and(page.locator(':visible'))
  await expect(reportCards).toHaveCount(2)
  await reportCards.filter({ hasText: 'v2' }).getByRole('button', { name: 'Open in tab' }).click()
  const reader = page.getByRole('region', { name: summaryTitle }).and(page.locator(':visible'))
  await expect(reader.getByText('Completed 17')).toBeVisible()
  await expect(reader.getByText('Version 2', { exact: true })).toBeVisible()
  await expect(reader.getByText('The packages are ready.')).toBeVisible()
  await expect(reader).toHaveAttribute('data-artifact-revision', receipts.next.revisionId)
  await agentTabs(page).first().click()
  const csvCard = visibleOnly(page.getByRole('region', { name: 'Timing samples' }))
  await expect(csvCard.getByRole('cell', { name: '002', exact: true })).toBeVisible()
  await expect(csvCard).toHaveAttribute('data-artifact-revision', receipts.csv.revisionId)

  const htmlCard = visibleOnly(page.getByRole('region', { name: 'Queue controls' }))
  const openHtml = () => htmlCard.getByRole('button', { name: 'Open interactive preview', exact: true }).click()
  await openHtml()
  const htmlReader = htmlCard.filter({
    has: page.getByRole('heading', { name: 'Queue controls', exact: true }),
  })
  const preview = htmlReader.getByRole('region', { name: 'HTML preview' })
  await expect(preview.getByText('Static queue')).toBeVisible()
  const htmlTabs = visibleOnly(page.getByTestId('tab')).filter({
    has: page.getByText('Queue controls', { exact: true }),
  })
  await expect(htmlTabs).toHaveCount(1)
  const htmlTabId = await htmlTabs.getAttribute('data-tab-id')
  if (!htmlTabId)
    throw new Error('The published HTML viewer has no tab ID.')
  await htmlReader.getByRole('button', { name: 'Run preview' }).click()
  await expect(preview.getByText('Queue ready')).toBeVisible()
  const slider = preview.getByRole('slider', { name: 'Queue target' })
  await slider.press('End')
  await expect(preview.getByText('Queue target 9')).toBeVisible()
  await agentTabs(page).first().click()
  await openHtml()
  await expect(preview.getByText('Static queue')).toBeVisible()
  await expect(htmlReader.getByRole('button', { name: 'Run preview' })).toBeVisible()
  await expect(htmlTabs).toHaveCount(1)
  await expect(htmlTabs).toHaveAttribute('data-tab-id', htmlTabId)
  const downloadHTML = page.waitForEvent('download')
  await htmlReader.getByRole('button', { name: 'Download HTML source' }).click()
  expect(await readFile(await (await downloadHTML).path(), 'utf8')).toBe(html)
}
