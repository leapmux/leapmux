import type { CDPSession, Locator, Page } from '@playwright/test'
import { writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { nativeToolOutcome } from '../helpers/nativeScenario'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { withNativeWorker } from '../helpers/nativeWorker'
import { bashToolCall } from '../helpers/providerToolCalls'
import { createTestDirectory } from '../helpers/runDirectory'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { agentTabs, chatScrollContainer, visibleOnly } from '../helpers/ui'
import { nativeContext } from './scenarios'

function resourceSizes(page: Page) {
  return page.evaluate(() => performance.getEntriesByType('resource').flatMap((entry) => {
    if (!(entry instanceof PerformanceResourceTiming) || !entry.name.includes('/_build/assets/'))
      return []
    return [
      {
        name: new URL(entry.name).pathname.split('/').at(-1),
        bytes: entry.encodedBodySize,
      },
    ]
  }))
}

async function heapUsed(session: CDPSession) {
  const { metrics } = await session.send('Performance.getMetrics')
  const used = metrics.find(metric => metric.name === 'JSHeapUsedSize')
  if (!used)
    throw new Error('Chromium did not report the viewer heap size.')
  return used.value
}

async function chatOffset(card: Locator, chat: Locator): Promise<number> {
  const [cardBox, chatBox] = await Promise.all([
    card.boundingBox(),
    chat.boundingBox(),
  ])
  if (!cardBox || !chatBox)
    throw new Error('The artifact card and chat need visible geometry.')
  return cardBox.y - chatBox.y
}

function frameIntervals(page: Page) {
  return page.evaluate(() => new Promise<number[]>((resolve) => {
    const intervals: number[] = []
    let previous: number | undefined
    const sample = (stamp: number) => {
      if (previous !== undefined)
        intervals.push(stamp - previous)
      previous = stamp
      if (intervals.length === 12)
        resolve(intervals)
      else
        requestAnimationFrame(sample)
    }
    requestAnimationFrame(sample)
  }))
}

claudeTest.use({ hasTouch: true })

claudeTest('measures a remote Worker transcript with 100 historical artifacts', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }, info) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  const directory = createTestDirectory('artifact-volume-')
  const script = join(directory, 'publish.mjs')
  await writeFile(script, `
import { execFileSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { deflateSync } from 'node:zlib'
import { Buffer } from 'node:buffer'
const cli = process.env.LEAPMUX_CONTROL_CLI;
const sampleSizes = {};
function publish(kind, title, data, id) {
  execFileSync(cli, ['artifact', 'publish', '--kind', kind, '--title', title, '--input', '-', '--request-id', id], { input: data, stdio: ['pipe', 'ignore', 'inherit'] });
  if (!id.startsWith('archived-')) sampleSizes[title] = Buffer.byteLength(data);
}
function report(size) {
  const rows = Array.from({ length: size }, (_, i) => ({ id: 'r' + i, cells: [{ text: 'build-' + i }, { number: i }] }));
  return JSON.stringify({ version: 1, title: 'Timings ' + size, tables: [{ id: 'table', title: 'Build timings', columns: [{ id: 'build', label: 'Build' }, { id: 'duration', label: 'Duration' }], rows }], blocks: [{ id: 'chart', title: 'Build duration', chart: { table: { tableId: 'table', labelColumnId: 'build', seriesColumnIds: ['duration'], shape: 'ARTIFACT_CHART_SHAPE_BAR' } } }, { id: 'data', title: 'Build records', tableId: 'table' }] });
}
function pngChunk(type, data) {
  const header = Buffer.alloc(8); header.writeUInt32BE(data.length); header.write(type, 4);
  let crc = 0xffffffff;
  for (const byte of Buffer.concat([header.subarray(4), data])) {
    crc ^= byte;
    for (let bit = 0; bit < 8; bit++) crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0);
  }
  const trailer = Buffer.alloc(4); trailer.writeUInt32BE((crc ^ 0xffffffff) >>> 0);
  return Buffer.concat([header, data, trailer]);
}
function image() {
  const width = 512, height = 512;
  const header = Buffer.alloc(13); header.writeUInt32BE(width); header.writeUInt32BE(height, 4); header[8] = 8; header[9] = 6;
  const data = randomBytes((width * 4 + 1) * height);
  for (let i = 0; i < height; i++) data[i * (width * 4 + 1)] = 0;
  return Buffer.concat([Buffer.from([137,80,78,71,13,10,26,10]), pngChunk('IHDR', header), pngChunk('IDAT', deflateSync(data)), pngChunk('IEND', Buffer.alloc(0))]);
}
for (let i = 0; i < 100; i++) publish('csv', 'Archived timing ' + i, 'Job,Seconds\\nBuild,42', 'archived-' + i);
for (const count of [50, 2000]) publish('report', 'Timings ' + count, report(count), 'report-' + count);
publish('image', 'High entropy image', image(), 'image');
publish('binary', 'Four MiB binary', randomBytes(4 * 1024 * 1024), 'binary');
console.log('Published every artifact fixture.');
console.log('Artifact sample sizes: ' + JSON.stringify(sampleSizes));
`)
  const sizes: unknown[] = []
  let bundles: unknown[] = []
  await withNativeWorker(native.leapmuxServer, {
    dataDirPrefix: 'artifact-volume-worker',
    workerName: 'Artifact measurement Worker',
    env: { LEAPMUX_WORKER_LOG_LEVEL: 'debug' },
  }, async ({ server, output }) => {
    const context = { ...native, leapmuxServer: server }
    await openNativeAgent(context)
    const turn = await runNativeToolTurn(context, {
      prompt: 'Publish the artifact volume fixture.',
      toolCalls: [
        bashToolCall(context.provider, 'publish-volume', `node ${quotePosixShellArgument(script)}`),
      ],
      answer: 'The artifact volume fixture is ready.',
    })
    const result = await nativeToolOutcome(context, turn.resultRequest, 'publish-volume')
    expect(result.text).toContain('Published every artifact fixture.')
    const sourceSizes = JSON.parse(result.text.match(/Artifact sample sizes: ([^\n]+)/u)?.[1] ?? '{}') as Record<string, number>
    const page = context.page
    const inspector = await page.context().newCDPSession(page)
    await inspector.send('Performance.enable')
    await page.reload()
    const binary = visibleOnly(page.getByRole('region', { name: 'Four MiB binary' }))
    await expect(binary).toBeVisible()
    bundles = await resourceSizes(page)
    expect(bundles).not.toEqual(expect.arrayContaining([
      expect.objectContaining({
        name: expect.stringMatching(/artifactHtmlGuest|emscripten/iu),
      }),
    ]))
    for (const title of [
      'Four MiB binary',
      'High entropy image',
      'Timings 2000',
      'Timings 50',
    ]) {
      const card = visibleOnly(page.getByRole('region', { name: title }))
      await card.scrollIntoViewIfNeeded()
      // Finish the visible inline image read before measuring the saved tab.
      if (title.includes('image'))
        await expect(card.getByRole('img')).toBeVisible()
      const chat = chatScrollContainer(page)
      const initialChatOffset = await chatOffset(card, chat)
      const mark = output.mark()
      const initialHeap = await heapUsed(inspector)
      const start = Date.now()
      await card.getByRole('button', { name: 'Open in tab' }).click()
      const viewer = visibleOnly(page.getByRole('region', { name: title }))
      await expect(viewer.getByRole('heading', { name: title, exact: true })).toBeVisible()
      if (title.startsWith('Timings')) {
        await expect(viewer.getByRole('button', {
          name: title.endsWith('2000')
            ? 'build-1999'
            : 'build-49',
          exact: true,
        })).toBeAttached()
      }
      else if (title.includes('image')) {
        await expect(viewer.getByRole('img')).toBeVisible()
      }
      const firstOpenMs = Date.now() - start
      const openHeap = await heapUsed(inspector)
      let frames: number[] | undefined
      if (title.startsWith('Timings')) {
        const chart = viewer.getByRole('group', { name: /^Build duration\./u })
        await chart.tap()
        await expect(chart).toHaveAccessibleName(/Selected build-\d+/u)
        await chart.focus()
        await expect(chart).toBeFocused()
        const sampling = frameIntervals(page)
        await page.keyboard.press('Home')
        await expect(chart).toHaveAccessibleName('Build duration. Selected build-0.')
        frames = await sampling
      }
      const requests = output.since(mark).split('\n').filter(line => line.includes('private request') && line.includes('WorkerArtifactService/GetArtifact')).length
      const sourceSize = sourceSizes[title]!
      expect(sourceSize).toBeGreaterThan(0)
      // The Worker logs only the method and size. Large replies distinguish the
      // selected source from inline CSV reads still completing in the chat.
      const fullResponses = output.since(mark).split('\n').filter((line) => {
        if (!line.includes('private response') || !line.includes('WorkerArtifactService/GetArtifact'))
          return false
        const size = Number(/"bytes":(\d+)/u.exec(line)?.[1])
        return size >= sourceSize && size < sourceSize + 1024
      }).length
      expect(fullResponses, title).toBe(1)
      const finalHeap = await heapUsed(inspector)
      await agentTabs(page).first().click()
      await expect(card).toBeInViewport()
      const restoredChatOffset = await chatOffset(card, chat)
      expect(Math.abs(restoredChatOffset - initialChatOffset), `Chat scroll offset for ${title}`).toBeLessThanOrEqual(2)
      sizes.push({
        title,
        firstOpenMs,
        getArtifactRequestsObserved: requests,
        fullSourceResponses: fullResponses,
        viewerHeapChangeBytes: Math.max(openHeap, finalHeap) - initialHeap,
        initialChatOffset,
        restoredChatOffset,
        frameIntervalsMs: frames,
      })
    }
    await inspector.detach()
  })
  await info.attach('artifact-volume-observations', {
    contentType: 'application/json',
    body: JSON.stringify({ sizes, bundles }, null, 2),
  })
})
