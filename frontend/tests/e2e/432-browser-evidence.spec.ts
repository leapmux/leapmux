/**
 * The evidence that a Browser tab keeps for its user: recordings, downloads, and the files that a page asks for.
 *
 * The user drives the tab here, through the pane and through `leapmux browser`, which acts as the user. A scripted
 * agent's activity log is in claude-code/browser-activity.spec.ts, because the Worker logs only an agent's actions.
 */

import type { Page } from '@playwright/test'
import type { CLIConfigDir } from './helpers/cli'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { browserCLI, browserPane, clickPageElement, openBrowserTabViaUI, pageElementBoxOnScreen, screenBoxCenter, waitForBrowserFrame } from './helpers/browserTabs'
import { mintCLITokenForAdmin } from './helpers/cli'
import { createTestDirectory } from './helpers/runDirectory'
import { TEST_PAGES_DIR } from './helpers/testPages'

/** The `data` of `leapmux browser record list`. */
interface RecordingList {
  recordings: Array<{ recording_id: string, in_progress: boolean, frame_count: number }>
}

/** The `data` of `leapmux browser downloads`. */
interface DownloadList {
  downloads: Array<{ download_id: string, file_name: string, bytes: number, complete: boolean }>
}

/** The `data` of `leapmux browser downloads --save`. */
interface SavedDownload {
  path: string
  bytes: number
}

/** The `data` of an `eval` of the browser CLI. */
interface BrowserEval {
  eval: unknown
}

/** Open a Browser tab at the fixture page `name`, and wait for its first frame. */
async function openPage(page: Page, url: string): Promise<string> {
  const tabId = await openBrowserTabViaUI(page, url)
  await waitForBrowserFrame(page, tabId, 0)
  return tabId
}

/** The recordings of the Browser tab `tabId`, oldest first. */
async function recordings(cli: CLIConfigDir, tabId: string): Promise<RecordingList['recordings']> {
  return (await browserCLI(cli, ['record', 'list', '--tab', tabId]) as RecordingList).recordings
}

test.describe('the evidence of a Browser tab', () => {
  test('records the tab while the user records it, and plays the recording back', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openPage(page, testPages.url('form.html'))
    const pane = browserPane(page, tabId)
    const record = pane.getByTestId('browser-record')

    await record.click()
    await expect(record).toHaveAttribute('aria-pressed', 'true')
    await expect(record).toHaveAccessibleName('Stop recording')
    await browserCLI(cli, [
      'fill',
      'css=#email',
      'ada@example.com',
      '--tab',
      tabId,
    ])
    await browserCLI(cli, [
      'click',
      'css=button[type=submit]',
      '--tab',
      tabId,
    ])
    await expect.poll(async () => (await recordings(cli, tabId)).at(0)?.frame_count ?? 0, 'the recording keeps the frames of both actions').toBeGreaterThan(1)
    await record.click()
    await expect(record).toHaveAttribute('aria-pressed', 'false')

    const [recording, ...others] = await recordings(cli, tabId)
    expect(others, 'one recording').toHaveLength(0)
    expect(recording!.in_progress).toBe(false)

    // The player replaces the live frame, and plays the recorded frames in order.
    await pane.getByTestId('browser-activity-toggle').click()
    const listed = pane.getByTestId('browser-recordings').getByTestId('browser-recording')
    await expect(listed).toHaveCount(1)
    await expect(listed).toHaveAttribute('data-recording-id', recording!.recording_id)
    await listed.getByTestId('browser-recording-play').click()
    const player = pane.getByTestId('browser-recording-player')
    // The player plays the recording from its first frame as it opens.
    await expect.poll(async () => Number(await player.getAttribute('data-frame-index')), 'the player draws the later frames').toBeGreaterThan(0)
    await player.getByTestId('browser-recording-close').click()
    await expect(player).toHaveCount(0)

    // `leapmux browser record start` and `record stop` record from the CLI too.
    await browserCLI(cli, ['record', 'start', '--tab', tabId])
    await expect(record).toHaveAttribute('aria-pressed', 'true')
    await browserCLI(cli, [
      'fill',
      'css=#email',
      'grace@example.com',
      '--tab',
      tabId,
    ])
    await browserCLI(cli, ['record', 'stop', '--tab', tabId])
    await expect(record).toHaveAttribute('aria-pressed', 'false')
    const both = await recordings(cli, tabId)
    expect(both).toHaveLength(2)
    expect(both[1]!.in_progress).toBe(false)
  })

  test('lists a download of the page, and saves the same bytes through the web client and the CLI', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const expected = readFileSync(join(TEST_PAGES_DIR, 'report.txt'))
    const tabId = await openPage(page, testPages.url('download.html'))
    const pane = browserPane(page, tabId)
    await expect(pane.getByTestId('browser-downloads-trigger'), 'the toolbar shows downloads only when the tab has one').toHaveCount(0)

    await clickPageElement(page, cli, tabId, 'css=#report')
    let downloadId = ''
    await expect.poll(async () => {
      const [download] = (await browserCLI(cli, ['downloads', '--tab', tabId]) as DownloadList).downloads
      downloadId = download?.complete
        ? download.download_id
        : ''
      return download && { file_name: download.file_name, bytes: download.bytes, complete: download.complete }
    }, 'the Worker keeps the finished download').toEqual({ file_name: 'report.txt', bytes: expected.length, complete: true })

    // The menu saves the file through a download of the web client.
    await pane.getByTestId('browser-downloads-trigger').click()
    const item = page.getByTestId('browser-downloads-menu').getByTestId('browser-download')
    await expect(item).toHaveAttribute('data-download-id', downloadId)
    await expect(item).toContainText('report.txt')
    const [saved] = await Promise.all([
      page.waitForEvent('download'),
      item.click(),
    ])
    expect(saved.suggestedFilename()).toBe('report.txt')
    expect(readFileSync(await saved.path())).toEqual(expected)

    // `leapmux browser downloads --save` writes the same bytes to the file that --out gives.
    const out = join(createTestDirectory('browser-download-'), 'report-copy.txt')
    const result = await browserCLI(cli, [
      'downloads',
      '--save',
      downloadId,
      '--out',
      out,
      '--tab',
      tabId,
    ]) as SavedDownload
    expect(result.bytes).toBe(expected.length)
    expect(readFileSync(result.path)).toEqual(expected)
  })

  test('asks the user for the files that a page asks for, and gives the page the chosen file', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openPage(page, testPages.url('controls.html'))
    const pane = browserPane(page, tabId)
    await expect(pane.getByTestId('browser-control-banner')).toHaveAttribute('data-controller', 'user')

    // A click on the page's file input opens the chooser of the pane, not one on the Worker's machine.
    await clickPageElement(page, cli, tabId, 'css=#file')
    const chooser = page.getByTestId('browser-file-chooser')
    await expect(chooser).toBeVisible()
    const fixture = join(TEST_PAGES_DIR, 'report.txt')
    const [fileChooser] = await Promise.all([
      page.waitForEvent('filechooser'),
      chooser.getByTestId('browser-file-chooser-choose').click(),
    ])
    await fileChooser.setFiles(fixture)
    await expect(chooser).toBeHidden()
    await expect.poll(async () => (await browserCLI(cli, [
      'eval',
      'document.getElementById("log").textContent',
      '--tab',
      tabId,
    ]) as BrowserEval).eval, 'the page receives the chosen file')
      .toContain(`uploaded: report.txt (${readFileSync(fixture).length} bytes)`)
  })

  test('identifies the cross-origin frame that receives a file', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openPage(page, testPages.url('upload-frame.html'))
    await expect.poll(async () => (await browserCLI(cli, [
      'eval',
      'Boolean(window.uploadFrameReady)',
      '--tab',
      tabId,
    ]) as BrowserEval).eval).toBe(true)
    await clickPageElement(page, cli, tabId, 'css=#destination')

    const origin = new URL(testPages.otherOriginUrl('upload-frame.html')).origin
    const chooser = page.getByTestId('browser-file-chooser')
    await expect(chooser.getByRole('heading')).toHaveText(`Upload to ${origin}`)
    const fixture = join(TEST_PAGES_DIR, 'report.txt')
    const [fileChooser] = await Promise.all([
      page.waitForEvent('filechooser'),
      chooser.getByTestId('browser-file-chooser-choose').click(),
    ])
    await fileChooser.setFiles(fixture)
    await expect(chooser).toBeHidden()
    await expect.poll(async () => (await browserCLI(cli, [
      'eval',
      'window.uploadedFile || null',
      '--tab',
      tabId,
    ]) as BrowserEval).eval)
      .toEqual({
        name: 'report.txt',
        text: readFileSync(fixture, 'utf8'),
      })
  })
})

test.describe('touch input in the Browser tab', () => {
  test.use({ hasTouch: true })

  test('focuses the local keyboard on a tap and sends its text to the page', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openPage(page, testPages.url('form.html'))
    const keyboard = browserPane(page, tabId).getByTestId('browser-keyboard')
    const point = screenBoxCenter(await pageElementBoxOnScreen(page, cli, tabId, 'css=#email'))
    await expect(keyboard).not.toBeFocused()
    await page.touchscreen.tap(point.x, point.y)
    await expect(keyboard).toBeFocused()
    await page.keyboard.insertText('ada@example.com')
    await expect.poll(async () => (await browserCLI(cli, [
      'eval',
      'document.querySelector("#email").value',
      '--tab',
      tabId,
    ]) as BrowserEval).eval)
      .toBe('ada@example.com')
  })
})

test.describe('Fit to pane on a high-DPR display', () => {
  test.use({
    deviceScaleFactor: 2,
    viewport: { width: 960, height: 660 },
  })

  test('fits the page and keeps the canvas filled as the pane grows', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openPage(page, testPages.url('form.html'))
    const pane = browserPane(page, tabId)
    const viewport = pane.getByTestId('browser-viewport')
    const canvas = viewport.locator('canvas')

    await pane.getByTestId('browser-viewport-menu-trigger').click()
    await expect(pane.getByTestId('browser-viewport-fit')).toHaveAttribute('aria-checked', 'true')
    await page.keyboard.press('Escape')

    const expectCurrentFit = async () => {
      const { width, height } = (await viewport.boundingBox())!
      const expectedWidth = Math.round(width)
      const expectedHeight = Math.round(height)
      await expect.poll(async () => (await browserCLI(cli, [
        'eval',
        '[innerWidth, innerHeight, devicePixelRatio]',
        '--tab',
        tabId,
      ]) as BrowserEval).eval).toEqual([expectedWidth, expectedHeight, 2])

      // JPEG pixels are opaque. Sample just inside each corner so a 1× JPEG
      // letterboxed on the 2× canvas fails even when its aspect is correct.
      await expect.poll(() => canvas.evaluate((element: HTMLCanvasElement) => {
        const { width, height } = element
        const context = element.getContext('2d')
        const edge = 8
        if (!context || width <= edge * 2 || height <= edge * 2)
          return undefined
        const alpha = (x: number, y: number) => context.getImageData(x, y, 1, 1).data[3]
        return {
          width,
          height,
          filled: [
            alpha(edge, edge),
            alpha(width - edge, edge),
            alpha(edge, height - edge),
            alpha(width - edge, height - edge),
          ]
            .every(value => value === 255),
        }
      })).toEqual({
        width: Math.round(width * 2),
        height: Math.round(height * 2),
        filled: true,
      })
      return { width, height }
    }

    const initial = await expectCurrentFit()
    await page.setViewportSize({ width: 1210, height: 760 })
    const grown = await expectCurrentFit()
    expect(grown.width).toBeGreaterThan(initial.width)
    expect(grown.height).toBeGreaterThan(initial.height)

    const sizeMenu = pane.getByTestId('browser-viewport-menu-trigger')
    await sizeMenu.click()
    await pane.getByTestId('browser-viewport-390x844').click()
    await expect.poll(async () => Number(await viewport.getAttribute('data-frame-aspect'))).toBeCloseTo(390 / 844, 2)
    await sizeMenu.click()
    await pane.getByTestId('browser-viewport-fit').click()
    await expectCurrentFit()

    await clickPageElement(page, cli, tabId, 'css=#email')
    await page.keyboard.insertText('retina@example.com')
    await expect.poll(async () => (await browserCLI(cli, [
      'eval',
      'document.querySelector("#email").value',
      '--tab',
      tabId,
    ]) as BrowserEval).eval).toBe('retina@example.com')
  })
})
