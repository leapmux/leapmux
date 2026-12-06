import type { CDPSession, Locator, Page } from '@playwright/test'
import { writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { withCleanup } from '../helpers/cleanup'
import { settleFrames } from '../helpers/frames'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { nativeToolOutcome } from '../helpers/nativeScenario'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { withNativeWorker } from '../helpers/nativeWorker'
import { bashToolCall } from '../helpers/providerToolCalls'
import { createTestDirectory } from '../helpers/runDirectory'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { agentTabs, chatScrollContainer, loginViaToken, openWorkspace, visibleOnly } from '../helpers/ui'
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

async function measureViewerHeap(session: CDPSession, read: () => Promise<void>) {
  const baseline = await heapUsed(session)
  let peak = baseline
  let samples = 0
  const measurement = new AbortController()
  let sampleError: unknown
  const sample = async () => {
    while (!measurement.signal.aborted) {
      peak = Math.max(peak, await heapUsed(session))
      samples++
      await delay(25)
    }
  }
  const sampler = sample().catch((error: unknown) => {
    sampleError = error
  })
  try {
    await read()
    peak = Math.max(peak, await heapUsed(session))
    samples++
  }
  finally {
    measurement.abort()
    await sampler
  }
  if (sampleError !== undefined)
    throw sampleError
  return { peakViewerHeapChangeBytes: peak - baseline, heapSamples: samples }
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

async function scrollToHistoricalArtifact(chat: Locator, title: string): Promise<void> {
  await expect.poll(() => chat.evaluate((element, title) => {
    const card = element.querySelector(`[data-artifact-title="${CSS.escape(title)}"]`)
    const viewport = element.getBoundingClientRect()
    const cardRect = card?.getBoundingClientRect()
    if (cardRect && cardRect.top < viewport.bottom && cardRect.bottom > viewport.top)
      return true
    element.scrollTop += cardRect
      ? (cardRect.top + cardRect.bottom - viewport.top - viewport.bottom) / 2
      : -Math.max(1, element.clientHeight * 0.8)
    return false
  }, title), { message: `The chat scrolled to ${title}` }).toBe(true)
}

interface ChatFrame {
  offset: number | null
  scrollTop: number
}

function returningChatFrames(page: Page, title: string) {
  return page.evaluate(title => new Promise<ChatFrame[]>((resolve) => {
    const samples: ChatFrame[] = []
    const read = () => {
      const chat = [
        ...document.querySelectorAll<HTMLElement>('[data-chat-scroll-container]'),
      ].find(el =>
        el.clientHeight > 0 && getComputedStyle(el).visibility === 'visible',
      )
      if (chat) {
        const card = chat.querySelector(`[data-artifact-title="${CSS.escape(title)}"]`)
        const cardRect = card?.getBoundingClientRect()
        const viewport = chat.getBoundingClientRect()
        samples.push({
          offset: cardRect && cardRect.bottom > viewport.top && cardRect.top < viewport.bottom
            ? cardRect.top - viewport.top
            : null,
          scrollTop: chat.scrollTop,
        })
      }
      if (samples.length === 12)
        resolve(samples)
      else
        requestAnimationFrame(read)
    }
    requestAnimationFrame(read)
  }), title)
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

const PREMEASURE_IMAGE_TITLE = 'Offscreen premeasure image'
const PREMEASURE_HTML_TITLE = 'Offscreen HTML preview'
const PREMEASURE_HTML = '<p id="result">Static preview</p><script>document.getElementById("result").textContent = "Preview ran";</script>'

interface PremeasureObservation {
  seenImageCopy: boolean
  seenHtmlCopy: boolean
  renderedImageInCopy: boolean
}

async function observePremeasure(page: Page) {
  await page.addInitScript(({ imageTitle, htmlTitle }) => {
    const state = {
      seenImageCopy: false,
      seenHtmlCopy: false,
      renderedImageInCopy: false,
    }
    Object.assign(window, { artifactPremeasureObservation: state })
    new MutationObserver(() => {
      const copy = document.querySelector(`[data-chat-premeasure-root] [data-artifact-title="${CSS.escape(imageTitle)}"]`)
      if (copy) {
        state.seenImageCopy = true
        state.renderedImageInCopy ||= copy.querySelector('img') !== null
      }
      state.seenHtmlCopy ||= document.querySelector(`[data-chat-premeasure-root] [data-artifact-title="${CSS.escape(htmlTitle)}"]`) !== null
    }).observe(document, { childList: true, subtree: true })
  }, { imageTitle: PREMEASURE_IMAGE_TITLE, htmlTitle: PREMEASURE_HTML_TITLE })
  return () => page.evaluate(() => {
    const state = (window as Window & { artifactPremeasureObservation?: PremeasureObservation }).artifactPremeasureObservation
    if (state === undefined)
      throw new Error('The page did not install its premeasure observer.')
    return state
  })
}

function artifactReads(lines: string) {
  return lines.split('\n').filter(line => line.includes('private request') && line.includes('WorkerArtifactService/GetArtifact'))
}

claudeTest('measures a remote Worker transcript with 100 historical artifacts', async ({ authenticatedEmptyWorkspace, browser, page, modelScript, leapmuxServer }, info) => {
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
  const graph = {
    selectionTableId: 'table',
    nodes: [{ id: 'queue', label: 'Queue' }, { id: 'runner', label: 'Runner' }],
    edges: [{ id: 'assign', from: 'queue', to: 'runner' }],
    steps: [
      { id: 'enqueue', label: 'Enqueue', durationMs: 500, description: 'The job enters the queue.', nodeIds: ['queue'], rowId: 'r0' },
      { id: 'assign', label: 'Assign', durationMs: 500, description: 'A runner claims the queued job.', nodeIds: ['runner'], edgeIds: ['assign'], rowId: 'r1' },
    ],
  };
  return JSON.stringify({ version: 1, title: 'Timings ' + size, tables: [{ id: 'table', title: 'Build timings', columns: [{ id: 'build', label: 'Build' }, { id: 'duration', label: 'Duration' }], rows }], blocks: [{ id: 'chart', title: 'Build duration', chart: { table: { tableId: 'table', labelColumnId: 'build', seriesColumnIds: ['duration'], shape: 'ARTIFACT_CHART_SHAPE_BAR' } } }, { id: 'data', title: 'Build records', tableId: 'table' }, { id: 'flow', title: 'Queue flow', graph }] });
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
function image(width, height) {
  const header = Buffer.alloc(13); header.writeUInt32BE(width); header.writeUInt32BE(height, 4); header[8] = 8; header[9] = 6;
  const data = randomBytes((width * 4 + 1) * height);
  for (let i = 0; i < height; i++) data[i * (width * 4 + 1)] = 0;
  return Buffer.concat([Buffer.from([137,80,78,71,13,10,26,10]), pngChunk('IHDR', header), pngChunk('IDAT', deflateSync(data)), pngChunk('IEND', Buffer.alloc(0))]);
}
for (let i = 0; i < 95; i++) {
  if (i === 75) publish('image', ${JSON.stringify(PREMEASURE_IMAGE_TITLE)}, image(192, 192), 'archived-image');
  else if (i === 76) publish('html', ${JSON.stringify(PREMEASURE_HTML_TITLE)}, ${JSON.stringify(PREMEASURE_HTML)}, 'archived-html');
  else publish('binary', 'Archived timing ' + i, Buffer.from([i]), 'archived-' + i);
}
for (const count of [50, 2000]) publish('report', 'Timings ' + count, report(count), 'report-' + count);
publish('image', 'High entropy image', image(512, 512), 'image');
publish('binary', 'Four MiB binary', randomBytes(4 * 1024 * 1024), 'binary');
for (let i = 0; i < 5; i++) publish('binary', 'Tail card ' + i, Buffer.from([i]), 'archived-tail-' + i);
publish('binary', 'Reference artifact', Buffer.from([1, 2]), 'reference');
console.log('Published every artifact fixture.');
console.log('Artifact sample sizes: ' + JSON.stringify(sampleSizes));
`)
  const sizes: unknown[] = []
  let bundles: Awaited<ReturnType<typeof resourceSizes>> = []
  let premeasure: PremeasureObservation | undefined
  const previewWorkers: string[] = []
  const benchmark = withNativeWorker(native.leapmuxServer, {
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
    await context.page.goto('about:blank')
    const browserContext = await browser.newContext({ baseURL: context.leapmuxServer.hubUrl, hasTouch: true })
    await withCleanup(async () => {
      const page = await browserContext.newPage()
      const observation = await observePremeasure(page)
      page.on('worker', (worker) => {
        if (/artifactHtmlWorker/iu.test(worker.url()))
          previewWorkers.push(worker.url())
      })
      const inspector = await browserContext.newCDPSession(page)
      await inspector.send('Performance.enable')
      const initialMark = output.mark()
      await loginViaToken(page, context.leapmuxServer.adminToken)
      await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
      await expect(visibleOnly(page.getByRole('region', { name: 'Tail card 4' }))).toBeInViewport()
      await expect.poll(observation).toMatchObject({
        seenImageCopy: true,
        seenHtmlCopy: true,
      })
      premeasure = await observation()
      expect(premeasure.renderedImageInCopy).toBe(false)
      expect(artifactReads(output.since(initialMark))).toHaveLength(0)
      expect(previewWorkers).toEqual([])
      bundles = await resourceSizes(page)
      expect(bundles.filter(entry => /artifactHtmlWorker|artifactHtmlGuest|emscripten/iu.test(entry.name ?? ''))).toHaveLength(0)
      const artifactTabs = page.locator('[data-testid="tab"][data-tab-type="artifact"]')
      const reference = visibleOnly(page.getByRole('region', { name: 'Reference artifact' }))
      await reference.getByRole('button', { name: 'Open in tab' }).click()
      await expect(visibleOnly(page.getByRole('region', { name: 'Reference artifact' })).getByRole('heading', { name: 'Reference artifact', exact: true })).toBeVisible()
      expect(artifactReads(output.since(initialMark))).toHaveLength(1)
      expect((await observation()).renderedImageInCopy).toBe(false)
      await agentTabs(page).first().click()
      for (const title of [
        'Four MiB binary',
        'High entropy image',
        'Timings 2000',
        'Timings 50',
      ]) {
        const card = visibleOnly(page.getByRole('region', { name: title }))
        const chat = chatScrollContainer(page)
        await scrollToHistoricalArtifact(chat, title)
        // Finish the visible inline image read before measuring the saved tab.
        if (title.includes('image'))
          await expect(card.getByRole('img')).toBeVisible()
        const openButton = card.getByRole('button', { name: 'Open in tab' })
        await openButton.scrollIntoViewIfNeeded()
        await settleFrames(page)
        await expect(openButton).toBeInViewport()
        const initialChatOffset = await chatOffset(card, chat)
        const initialScrollTop = await chat.evaluate(element => element.scrollTop)
        const mark = output.mark()
        await expect(artifactTabs).toHaveCount(1)
        const viewer = visibleOnly(page.getByRole('region', { name: title }))
        let firstOpenMs = 0
        let frames: number[] | undefined
        const measuredHeap = await measureViewerHeap(inspector, async () => {
          const start = Date.now()
          await openButton.click()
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
          firstOpenMs = Date.now() - start
          await expect(artifactTabs).toHaveCount(2)
          if (title.startsWith('Timings')) {
            const chart = viewer.getByRole('group', { name: /^Build duration\./u })
            await chart.tap()
            await expect(chart).toHaveAccessibleName(/Selected build-\d+/u)
            await chart.focus()
            await expect(chart).toBeFocused()
            await page.keyboard.press('Home')
            await expect(chart).toHaveAccessibleName('Build duration. Selected build-0.')
            const graph = viewer.getByRole('region', { name: 'Queue flow' })
            const next = graph.getByRole('button', { name: 'Next', exact: true })
            await next.scrollIntoViewIfNeeded()
            const sampling = frameIntervals(page)
            await next.click()
            await expect(graph.getByRole('status')).toHaveText('Assign A runner claims the queued job.')
            frames = await sampling
          }
        })
        const requests = artifactReads(output.since(mark)).length
        const sourceSize = sourceSizes[title]!
        expect(sourceSize).toBeGreaterThan(0)
        // The response size includes the complete source and protobuf metadata.
        const fullResponses = output.since(mark).split('\n').filter((line) => {
          if (!line.includes('private response') || !line.includes('WorkerArtifactService/GetArtifact'))
            return false
          const size = Number(/"bytes":(\d+)/u.exec(line)?.[1])
          return size >= sourceSize && size < sourceSize + 1024
        }).length
        expect(fullResponses, title).toBe(1)
        expect(requests, title).toBe(1)
        const restoring = returningChatFrames(page, title)
        await agentTabs(page).first().click()
        const returnFrames = await restoring
        await expect(card).toBeInViewport()
        const restoredChatOffset = await chatOffset(card, chat)
        const restoredScrollTop = await chat.evaluate(element => element.scrollTop)
        returnFrames.forEach(({ offset }, index) => {
          expect.soft(offset, `Visible anchor for ${title} in frame ${index + 1}`).toBe(initialChatOffset)
        })
        expect.soft(restoredChatOffset, `Settled chat anchor for ${title}`).toBe(initialChatOffset)
        sizes.push({
          title,
          firstOpenMs,
          getArtifactRequestsObserved: requests,
          fullSourceResponses: fullResponses,
          ...measuredHeap,
          initialChatOffset,
          restoredChatOffset,
          initialScrollTop,
          restoredScrollTop,
          returnFrames,
          frameIntervalsMs: frames,
        })
        const measuredTab = artifactTabs.filter({ hasText: title })
        await measuredTab.getByTestId('tab-close').click()
        await expect(artifactTabs).toHaveCount(1)
      }
      // The same rendered occurrence fetches a real body when scrolled into view.
      const probe = visibleOnly(page.getByRole('region', { name: PREMEASURE_IMAGE_TITLE }))
      await scrollToHistoricalArtifact(chatScrollContainer(page), PREMEASURE_IMAGE_TITLE)
      await expect(probe.getByRole('img')).toBeVisible()
      expect(previewWorkers).toEqual([])

      // Opening this occurrence starts the Worker for the static projection. Run then evaluates its script.
      await scrollToHistoricalArtifact(chatScrollContainer(page), PREMEASURE_HTML_TITLE)
      const html = visibleOnly(page.getByRole('region', { name: PREMEASURE_HTML_TITLE, exact: true }))
      expect(previewWorkers).toEqual([])
      await html.getByRole('button', { name: 'Open interactive preview' }).click()
      const htmlReader = visibleOnly(page.getByRole('region', { name: PREMEASURE_HTML_TITLE, exact: true }))
      await expect(htmlReader.getByText('Static preview')).toBeVisible()
      expect(previewWorkers).toHaveLength(1)
      await htmlReader.getByRole('button', { name: 'Run preview' }).click()
      await expect(htmlReader.getByText('Preview ran')).toBeVisible()
      expect(previewWorkers).toHaveLength(1)
      await inspector.detach()
    }, () => browserContext.close())
  })
  await withCleanup(() => benchmark, () => info.attach('artifact-volume-observations', {
    contentType: 'application/json',
    body: JSON.stringify({
      sizes,
      bundles,
      premeasure,
      previewWorkers,
    }, null, 2),
  }))
})
