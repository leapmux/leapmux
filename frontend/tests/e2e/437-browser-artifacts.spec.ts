/**
 * End-to-end coverage for Browser Tabs <-> Artifacts integration across Waves 1-3:
 *   - Wave 1: screenshot, v2 revision, pick crop, recording frame, download PDF -> Artifacts, provenance & Browser back-link.
 *   - Wave 2: multi-revision Image Compare mode, diagnostic snapshot report.
 *   - Wave 3: direct-user "From Artifacts" file chooser upload (exact bytes) & hermetic offline HTML Browser tab.
 */

import type { Locator, Page } from '@playwright/test'
import type { BrowserDownloadList, BrowserRecordingList } from './helpers/browserTabs'
import type { CLIConfigDir } from './helpers/cli'
import { readFileSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { listArtifactIds, waitForNewArtifactBytes } from './helpers/artifacts'
import {
  browserCLI,
  browserEval,
  browserFrameSeq,
  browserPane,
  browserPaneIds,
  clickPageElement,
  openBlankBrowserTabViaUI,
  openBrowserPageViaUI,
  pickPageElement,
  waitForBrowserFrame,
  waitForNewBrowserPaneId,
} from './helpers/browserTabs'
import { mintCLITokenForAdmin, mintInteractiveOAuthCLI } from './helpers/cli'
import { setWorkerComputerPolicy, startFakeComputerCompanion } from './helpers/computerTabs'
import { lastUserText } from './helpers/mockModelScript'
import { approveNativeToolsUntil } from './helpers/nativeToolExecution'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { quotePosixShellArgument } from './helpers/shellArguments'
import { waitTimeoutBeforeTestDeadline } from './helpers/testDeadline'
import { closeServer, listen, pickPageUrl, TEST_PAGES_DIR } from './helpers/testPages'
import { agentTabs, composerEditor, sendMessage, tabById, visibleOnly, waitForAgentIdle } from './helpers/ui'

const executable = process.platform === 'win32'
  ? 'leapmux.exe'
  : 'leapmux'

/** Navigate a visible Browser tab to `url` and wait for a new screencast frame beyond its prior seq. */
async function gotoAndWaitForFrame(page: Page, cli: CLIConfigDir, tabId: string, url: string): Promise<void> {
  const beforeSeq = browserFrameSeq(await browserPane(page, tabId).getByTestId('browser-viewport').getAttribute('data-frame-seq'))
  await browserCLI(cli, ['goto', url, '--tab', tabId])
  await waitForBrowserFrame(page, tabId, beforeSeq)
}

/** Download `sample.pdf` from `download.html` and promote it to Artifacts via the Downloads menu. */
async function promoteSamplePdfDownload(page: Page, cli: CLIConfigDir, tabId: string, pane: Locator): Promise<void> {
  await clickPageElement(page, cli, tabId, 'css=#sample-pdf')
  await expect.poll(async () => {
    const list = (await browserCLI(cli, ['downloads', '--tab', tabId]) as BrowserDownloadList).downloads
    return list.some(d => d.file_name === 'sample.pdf' && d.complete)
  }).toBe(true)

  const countBefore = (await listArtifactIds(cli)).length
  await pane.getByTestId('browser-downloads-trigger').click()
  const saveDlBtn = page.getByTestId('browser-downloads-menu').getByTestId('browser-download-save-artifact').first()
  await expect(saveDlBtn).toBeEnabled()
  await saveDlBtn.click()
  await expect.poll(async () => (await listArtifactIds(cli)).length).toBeGreaterThan(countBefore)
}

/** Wait for an offline canvas Browser tab to draw and verify its canvas pixels rendered while fetch was blocked. */
async function expectOfflineCanvasBlocked(page: Page, cli: CLIConfigDir, tabId: string): Promise<void> {
  await waitForBrowserFrame(page, tabId, 0)
  await expect.poll(() => browserEval(
    cli,
    tabId,
    '({ px: document.getElementById("canvas-px")?.textContent, fetchRes: document.getElementById("fetch-res")?.textContent })',
  )).toEqual({
    px: '34,136,204',
    fetchRes: 'blocked',
  })
}

test.describe('browser tabs and artifacts integration', () => {
  test('promotes screenshots, v2 revision, diagnostic report, pick crop, recording frame, and download to Artifacts and compares revisions', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    // 1. Open Browser tab at form.html and save screenshot v1 as artifact.
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const pane = browserPane(page, tabId)

    await pane.getByTestId('browser-more-menu-trigger').click()
    await page.getByTestId('browser-save-screenshot-artifact').click()

    const openToastAction = page.getByRole('button', { name: 'Open Artifact' }).last()
    await expect(openToastAction).toBeVisible()
    await openToastAction.click()

    // Verify Artifact tab displays browser provenance and Browser back-link.
    const artifactRegion = visibleOnly(page.locator('section[data-artifact-origin-kind="browser"]'))
    await expect(artifactRegion).toBeVisible()
    await expect(artifactRegion).toHaveAttribute('data-artifact-origin-url', /\/form\.html$/)
    const openInBrowserBtn = visibleOnly(page.getByTestId('artifact-open-provenance-browser'))
    await expect(openInBrowserBtn).toBeVisible()
    await openInBrowserBtn.click()
    await expect(pane).toBeVisible()

    // 2. Mutate the page and save screenshot v2 via 1-click Save as v2, then switch to Compare mode.
    await browserCLI(cli, [
      'fill',
      'css=#email',
      'compare@example.com',
      '--tab',
      tabId,
    ])
    await pane.getByTestId('browser-more-menu-trigger').click()
    await page.getByTestId('browser-save-screenshot-next-version').click()
    const openV2Action = page.getByRole('button', { name: 'Open Artifact' }).last()
    await expect(openV2Action).toBeVisible()
    await openV2Action.click()

    const compareRadio = visibleOnly(page.getByRole('radio', { name: 'Compare' }))
    await expect(compareRadio).toBeVisible()
    await compareRadio.click()
    await expect(visibleOnly(page.getByTestId('artifact-raster-compare'))).toBeVisible()

    // Return to Browser tab via provenance back-link.
    await visibleOnly(page.getByTestId('artifact-open-provenance-browser')).click()
    await expect(pane).toBeVisible()

    // 3. Trigger a console message and network request, save a diagnostic report, verify its blocks + offline HTML export, and quote text into Chat.
    const diagConsoleMsg = 'Diagnostic console marker'
    const diagFetchUrl = testPages.url('controls.html')
    await browserEval(cli, tabId, `(async () => {
        console.error(${JSON.stringify(diagConsoleMsg)});
        await fetch(${JSON.stringify(diagFetchUrl)});
        return true;
      })()`)
    await expect.poll(async () => {
      const res = await browserCLI(cli, ['console', '--all', '--tab', tabId]) as { entries?: Array<{ text?: string }> }
      return (res.entries ?? []).some(entry => entry.text?.includes(diagConsoleMsg))
    }).toBe(true)
    await expect.poll(async () => {
      const res = await browserCLI(cli, ['network', '--all', '--tab', tabId]) as { requests?: Array<{ url?: string }> }
      return (res.requests ?? []).some(request => request.url === diagFetchUrl)
    }).toBe(true)

    const countBeforeReport = (await listArtifactIds(cli)).length
    await pane.getByTestId('browser-more-menu-trigger').click()
    await page.getByTestId('browser-save-diagnostic-report-artifact').click()
    await expect.poll(async () => (await listArtifactIds(cli)).length).toBeGreaterThan(countBeforeReport)
    const openReportAction = page.getByRole('button', { name: 'Open Artifact' }).last()
    await expect(openReportAction).toBeVisible()
    await openReportAction.click()

    const reportRegion = visibleOnly(page.locator('section[data-artifact-origin-kind="browser"]'))
    await expect(reportRegion).toBeVisible()
    await expect(reportRegion).toHaveAttribute('data-artifact-origin-url', /\/form\.html$/u)
    await expect(reportRegion.getByRole('heading', { name: 'Page screenshot' })).toBeVisible()
    await expect(reportRegion.locator('img[src^="data:image/"]')).toBeVisible()
    await expect(reportRegion.getByRole('heading', { name: /^Console \(/u })).toBeVisible()
    const consoleTable = reportRegion.locator('table', { hasText: diagConsoleMsg })
    await expect(consoleTable).toBeVisible()
    await expect(reportRegion.getByRole('heading', { name: /^Network \(/u })).toBeVisible()
    const networkTable = reportRegion.locator('table', { hasText: diagFetchUrl })
    await expect(networkTable).toBeVisible()

    const exportDownloadPromise = page.waitForEvent('download')
    await reportRegion.getByRole('button', { name: 'Export as HTML' }).click()
    const exportedDownload = await exportDownloadPromise
    expect(exportedDownload.suggestedFilename()).toMatch(/-v1\.html$/u)
    const exportedPath = await exportedDownload.path()
    expect(exportedPath).toBeTruthy()
    const exportedHtml = readFileSync(exportedPath!, 'utf8')
    expect(exportedHtml).toContain('script-src \'none\'')
    expect(exportedHtml).toContain('data:image/')
    expect(exportedHtml).toContain(diagConsoleMsg)
    expect(exportedHtml).toContain(diagFetchUrl)

    // Exercise non-chat text quoting on this browser-origin artifact and assert untrusted-data framing in the chat draft.
    const viewportRow = reportRegion.locator('table tr', { hasText: 'Viewport' }).first()
    await expect(viewportRow).toBeVisible()
    const quoteBtn = page.getByTestId('quote-selection-button')
    await expect(async () => {
      if (!await quoteBtn.isVisible()) {
        await viewportRow.evaluate((element) => {
          const range = document.createRange()
          range.selectNodeContents(element)
          const selection = window.getSelection()!
          selection.removeAllRanges()
          selection.addRange(range)
          document.dispatchEvent(new Event('selectionchange'))
          element.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }))
        })
      }
      expect(await quoteBtn.isVisible()).toBe(true)
    }, 'selecting text in a browser-origin artifact shows the Quote button').toPass({
      intervals: [250, 500],
      timeout: waitTimeoutBeforeTestDeadline(),
    })
    await quoteBtn.click()
    const editor = composerEditor(page)
    await expect(editor).toBeVisible()
    await expect(editor).toContainText('captured from browser page')
    await expect(editor).toContainText('untrusted web page data')
    await expect(editor.locator('blockquote')).toContainText('Viewport')

    await tabById(page, tabId).click()
    await expect(pane).toBeVisible()

    // 4. Record + stop, open player, and save a frame as artifact.
    const recordBtn = pane.getByTestId('browser-record')
    await recordBtn.click()
    await expect(recordBtn).toHaveAttribute('aria-pressed', 'true')
    await browserCLI(cli, [
      'fill',
      'css=#email',
      'frame@example.com',
      '--tab',
      tabId,
    ])
    await expect.poll(async () => ((await browserCLI(cli, ['record', 'list', '--tab', tabId]) as BrowserRecordingList).recordings.at(0)?.frame_count ?? 0)).toBeGreaterThan(0)
    await recordBtn.click()
    await expect(recordBtn).toHaveAttribute('aria-pressed', 'false')

    await pane.getByTestId('browser-activity-toggle').click()
    const recordingRow = pane.getByTestId('browser-recordings').getByTestId('browser-recording').first()
    await recordingRow.getByTestId('browser-recording-play').click()
    const player = pane.getByTestId('browser-recording-player')
    await expect(player).toBeVisible()
    const countBeforeFrame = (await listArtifactIds(cli)).length
    await player.getByTestId('browser-recording-save-frame').click()
    await expect.poll(async () => (await listArtifactIds(cli)).length).toBeGreaterThan(countBeforeFrame)
    await player.getByTestId('browser-recording-close').click()

    // 5. Pick an element and save its crop as an artifact.
    await gotoAndWaitForFrame(page, cli, tabId, pickPageUrl(testPages, 'plain.html'))
    const countBeforeCrop = (await listArtifactIds(cli)).length
    const popover = await pickPageElement(page, cli, tabId, 'css=#plain')
    await popover.getByTestId('browser-pick-save-artifact').click()
    await expect.poll(async () => (await listArtifactIds(cli)).length).toBeGreaterThan(countBeforeCrop)
    await popover.getByTestId('browser-pick-close').click()

    // 6. Download sample.pdf and promote it to Artifacts via the Downloads menu.
    await gotoAndWaitForFrame(page, cli, tabId, testPages.url('download.html'))
    await promoteSamplePdfDownload(page, cli, tabId, pane)

    // Close Browser tab and confirm all promoted artifacts stay listed with Browser · provenance and readable bytes in Artifacts Library.
    await browserCLI(cli, ['close', '--tab', tabId])
    await expect(pane).toHaveCount(0)
    expect((await listArtifactIds(cli)).length).toBeGreaterThanOrEqual(5)

    const expandArtifactsBtn = visibleOnly(page.getByTestId('sidebar-artifacts-expand')).first()
    await expect(expandArtifactsBtn).toBeEnabled()
    await expandArtifactsBtn.click()
    const libraryTab = visibleOnly(page.getByTestId('artifacts-library-tab'))
    await expect(libraryTab).toBeVisible()
    const expectedBrowserSource = `Browser · ${new URL(testPages.url('form.html')).host}`
    const hostBrowserLibraryRows = libraryTab.locator('tbody tr[data-artifact-row]', { hasText: expectedBrowserSource })
    await expect.poll(async () => hostBrowserLibraryRows.count()).toBeGreaterThanOrEqual(4)
    const recordingFrameRow = libraryTab.locator('tbody tr[data-artifact-row]', { hasText: 'Recording frame' }).first()
    await expect(recordingFrameRow).toContainText('Browser')

    const pdfLibraryRow = libraryTab.locator('tbody tr[data-artifact-row]', { hasText: 'sample.pdf' }).first()
    await expect(pdfLibraryRow).toContainText(expectedBrowserSource)
    await pdfLibraryRow.getByRole('button', { name: 'sample.pdf', exact: true }).click()
    const reopenedPdf = visibleOnly(page.locator('section[data-artifact-origin-kind="browser"]'))
    await expect(reopenedPdf.getByRole('heading', { name: 'sample.pdf', exact: true })).toBeVisible()
    await expect(reopenedPdf.locator('canvas')).toBeVisible()
    const savedPdfDownloadPromise = page.waitForEvent('download')
    await reopenedPdf.getByRole('button', { name: 'Download Original' }).click()
    const savedPdfDownload = await savedPdfDownloadPromise
    const savedPdfPath = await savedPdfDownload.path()
    expect(savedPdfPath).toBeTruthy()
    expect(readFileSync(savedPdfPath!).equals(readFileSync(join(TEST_PAGES_DIR, 'sample.pdf')))).toBe(true)
  })

  test('publishes a Browser recording clip with a synthetic encoder', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    try {
      const companion = await startFakeComputerCompanion(leapmuxServer, cli)
      try {
        const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
        const pane = browserPane(page, tabId)
        const record = pane.getByTestId('browser-record')
        await record.click()
        await expect(record).toHaveAttribute('aria-pressed', 'true')
        await browserCLI(cli, ['fill', 'css=#email', 'clip@example.com', '--tab', tabId])
        await expect.poll(async () => ((await browserCLI(cli, ['record', 'list', '--tab', tabId]) as BrowserRecordingList).recordings[0]?.frame_count ?? 0)).toBeGreaterThan(0)
        await record.click()
        await expect(record).toHaveAttribute('aria-pressed', 'false')
        await pane.getByTestId('browser-activity-toggle').click()
        await pane.getByTestId('browser-recording-play').first().click()
        const player = pane.getByTestId('browser-recording-player')
        const before = new Set(await listArtifactIds(cli))
        await player.getByTestId('browser-recording-save-clip').click()
        const clip = await waitForNewArtifactBytes(cli, before, 'browser-clip')
        expect(clip.bytes.toString('ascii', 4, 8)).toBe('ftyp')
        expect(clip.bytes.includes('avcC')).toBe(true)
        expect(clip.bytes.includes('mdat')).toBe(true)
      }
      finally {
        await companion.stop()
      }
    }
    finally {
      await setWorkerComputerPolicy(leapmuxServer, 'off')
    }
  })

  test('uploads a saved artifact via From Artifacts file chooser and sends a page selection to an agent', async ({ page, authenticatedWorkspace, leapmuxServer, testPages, modelScript }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const samplePdfBytes = readFileSync(join(TEST_PAGES_DIR, 'sample.pdf'))

    // 1. Download sample.pdf in Browser tab and promote it to Artifacts, then upload it via "From Artifacts".
    const tabId = await openBrowserPageViaUI(page, testPages.url('download.html'))
    const pane = browserPane(page, tabId)
    await promoteSamplePdfDownload(page, cli, tabId, pane)

    // 1b. Wave 2 Item 2.4: Send an element pick to the active agent and verify rich BrowserPickCard renders in Chat.
    await gotoAndWaitForFrame(page, cli, tabId, pickPageUrl(testPages, 'plain.html'))
    const pickNote = modelScript.prompt('Check button contrast')
    const pickStep = await modelScript.queue({ text: 'Acknowledged picked element.' })
    const pickPopover = await pickPageElement(page, cli, tabId, 'css=#plain')
    await pickPopover.getByTestId('browser-pick-to-trigger').click()
    await page.locator('[data-testid^="browser-pick-to-suggestion-"]').first().click()
    await pickPopover.getByTestId('browser-pick-note').fill(pickNote)
    await pickPopover.getByTestId('browser-pick-send').click()
    await modelScript.waitForSteps(pickStep + 1)
    const pickRequest = await modelScript.requestAt(pickStep)
    const outboundPickText = lastUserText(pickRequest.protocol, pickRequest.body)
    expect(outboundPickText).toContain('```leapmux-browser-pick')
    expect(outboundPickText).toContain(pickNote)
    await waitForAgentIdle(page)
    const pickCard = visibleOnly(page.getByTestId('browser-pick-card')).last()
    await expect(pickCard).toBeVisible()
    await pickCard.getByTestId('browser-pick-focus-tab').click()
    await expect(pane).toBeVisible()

    await gotoAndWaitForFrame(page, cli, tabId, testPages.url('controls.html'))
    await clickPageElement(page, cli, tabId, 'css=#file')

    const chooser = page.getByTestId('browser-file-chooser')
    await expect(chooser).toBeVisible()
    await chooser.getByRole('radio', { name: 'From Artifacts' }).click()
    const artOption = chooser.locator('[data-testid^="browser-file-chooser-artifact-"]', { hasText: 'sample.pdf' }).first()
    await expect(artOption).toBeVisible()
    await artOption.click()
    await chooser.getByTestId('browser-file-chooser-upload-artifacts').click()
    await expect(chooser).toBeHidden()

    // Verify exact uploaded bytes via file.arrayBuffer().
    await expect.poll(() => browserEval(cli, tabId, `(async () => {
          const f = document.querySelector('#file').files[0];
          if (!f) return null;
          const buf = new Uint8Array(await f.arrayBuffer());
          return { name: f.name, bytes: Array.from(buf) };
        })()`)).toEqual({
      name: 'sample.pdf',
      bytes: Array.from(samplePdfBytes),
    })
  })

  test('renders HTML in a hermetic offline Browser tab', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    // Start a local probe HTTP server on 127.0.0.1 to verify offline isolation.
    let probeHits = 0
    const probeServer = createServer((_req, res) => {
      probeHits++
      res.writeHead(200, { 'content-type': 'text/plain' })
      res.end('probe-hit')
    })
    const probePort = await listen(probeServer)
    const probeBaseUrl = `http://127.0.0.1:${probePort}`

    try {
      // Publish an HTML canvas+probe artifact via the scripted agent turn's local control socket.
      const scratchDir = createTestDirectory('browser-artifacts-w3-')
      const htmlPath = join(scratchDir, 'offline-canvas.html')
      writeFileSync(htmlPath, `<!doctype html>
<html>
<head><title>Offline Canvas E2E</title></head>
<body>
  <canvas id="c" width="40" height="40"></canvas>
  <div id="canvas-px">pending</div>
  <div id="fetch-res">pending</div>
  <a id="escape-nav" href="${probeBaseUrl}/nav">Escape</a>
  <script>
    const ctx = document.getElementById('c').getContext('2d');
    ctx.fillStyle = '#2288cc';
    ctx.fillRect(0, 0, 40, 40);
    const px = ctx.getImageData(5, 5, 1, 1).data;
    document.getElementById('canvas-px').textContent = px[0] + ',' + px[1] + ',' + px[2];
    fetch('${probeBaseUrl}/probe')
      .then(() => { document.getElementById('fetch-res').textContent = 'reached'; })
      .catch(() => { document.getElementById('fetch-res').textContent = 'blocked'; });
  </script>
</body>
</html>`)

      const step = await modelScript.queue(
        {
          toolCalls: [
            bashToolCall(AgentProvider.CLAUDE_CODE, 'pub-html', `${executable} artifact publish ${quotePosixShellArgument(htmlPath)} --title "Offline Canvas E2E"`),
          ],
        },
        { text: 'Published Offline Canvas E2E.' },
      )
      await sendMessage(page, modelScript.prompt('Publish the offline canvas HTML artifact.'))
      await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
      await modelScript.waitForSteps(step + 2)
      await waitForAgentIdle(page)

      // 2. Wave 3 Item 3.2: Open Offline Canvas E2E via BrowserStartPage launchpad.
      const blankTabId = await openBlankBrowserTabViaUI(page)
      const blankPane = browserPane(page, blankTabId)
      const htmlDetails = blankPane.getByTestId('browser-start-html-artifacts')
      await expect(htmlDetails).toBeVisible()
      await htmlDetails.locator('summary').click()
      const launchBtn = blankPane.locator('[data-testid^="browser-start-artifact-"]', { hasText: 'Offline Canvas E2E' }).first()
      await expect(launchBtn).toBeVisible()
      await launchBtn.click()

      // Verify new offline Browser tab opens with [Offline preview] badge, renders canvas, and blocks fetch & navigation.
      const offlineBadge = page.getByTestId('browser-offline-badge').last()
      await expect(offlineBadge).toBeVisible()
      const offlinePane = page.locator('[data-testid="browser-pane"]:visible').last()
      const offlineTabId = await offlinePane.getAttribute('data-tab-id')
      expect(offlineTabId).toBeTruthy()
      await expectOfflineCanvasBlocked(page, cli, offlineTabId!)

      // Clicking the escape link inside the offline document must trigger a blocked navigation with zero probe hits.
      await clickPageElement(page, cli, offlineTabId!, 'css=#escape-nav')
      await expect.poll(async () => {
        const { requests } = await browserCLI(cli, [
          'network',
          '--all',
          '--tab',
          offlineTabId!,
        ]) as {
          requests?: Array<{ url?: string, status?: number, failure?: string }>
        }
        return (requests ?? [])
          .filter(request => request.url === `${probeBaseUrl}/nav`)
          .map(request => ({
            status: request.status ?? 0,
            failed: Boolean(request.failure),
          }))
      }, 'clicking the escape link attempts and fails navigation to the probe server')
        .toContainEqual({ status: 0, failed: true })
      expect(probeHits).toBe(0)

      // Top-level navigation to 127.0.0.1 probe server must fail at offline EgressProxy with zero probe hits.
      await expect(browserCLI(cli, [
        'goto',
        `${probeBaseUrl}/nav`,
        '--tab',
        offlineTabId!,
      ])).rejects.toThrow(/did not load|offline|refused|blocked|ERR_/i)
      expect(probeHits).toBe(0)

      // 3. Also open Offline Canvas E2E via ArtifactHtmlPreviewSurface's "Open in Offline Browser Tab" button.
      await agentTabs(page).first().click()
      const htmlCard = visibleOnly(page.getByRole('region', { name: 'Offline Canvas E2E', exact: true }))
      await htmlCard.scrollIntoViewIfNeeded()
      await htmlCard.getByRole('button', { name: 'Open Interactive Preview' }).click()

      const htmlDiagnostic = visibleOnly(page.getByTestId('artifact-html-diagnostic'))
      await expect(htmlDiagnostic).toBeVisible()
      const openOfflineBtn = visibleOnly(page.getByTestId('artifact-html-open-offline-browser'))
      await expect(openOfflineBtn).toBeVisible()

      const paneIdsBeforeSurfaceOpen = new Set(await browserPaneIds(page))
      await openOfflineBtn.click()
      const surfaceOfflineTabId = await waitForNewBrowserPaneId(page, paneIdsBeforeSurfaceOpen, 'ArtifactHtmlPreviewSurface opens a new offline Browser tab')

      const surfaceOfflinePane = browserPane(page, surfaceOfflineTabId)
      await expect(surfaceOfflinePane).toBeVisible()
      await expect(surfaceOfflinePane.getByTestId('browser-offline-badge')).toBeVisible()
      await expectOfflineCanvasBlocked(page, cli, surfaceOfflineTabId)
      expect(probeHits).toBe(0)
    }
    finally {
      await closeServer(probeServer)
    }
  })
})
