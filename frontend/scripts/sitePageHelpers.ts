/**
 * The page helpers of the site media generator (generate-site-media.ts): the shared constants, the
 * waits, the clip geometry, the composer and terminal actions, and the routes that the pages of the
 * generator install.
 */

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Browser, BrowserContext, Locator, Page } from '@playwright/test'
import type { TabPresentationSchema } from '../src/generated/proto/leapmux/v1/tab_creation_pb'
import type { SshTestDaemonHandle } from '../tests/e2e/helpers/sshFixture'
import type { TranscriptNavStep } from './siteFleetScript'
import { execFile } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { userInfo } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { promisify } from 'node:util'
import { SshHostService } from '../src/generated/proto/leapmux/v1/ssh_pb'
import { TabInsertion } from '../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerPrivateService } from '../src/generated/proto/leapmux/v1/worker_private_pb'
import { assertNever } from '../src/lib/assertNever'
import { deregisterWorkerViaAPI, getTestChannel, listWorkersViaAPI } from '../tests/e2e/helpers/api'
import { RAIL, RAIL_DENSITY, RAIL_MARK } from '../tests/e2e/helpers/chatScrollRail'
import { compactionIndicator, compactionNoticeRows } from '../tests/e2e/helpers/compaction'
import { E2E_BROWSER_HOST } from '../tests/e2e/helpers/hubTransport'
import { chatScrollContainer, composerEditor, interruptButton, queuePauseButton, visibleOnly } from '../tests/e2e/helpers/ui'
import { QUEUE_HOLD_PROMPT } from './siteFleetScript'
import { waitForSyntaxColors } from './syntaxColorWait'

export const execFileAsync = promisify(execFile)
const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url))
export const ROOT = resolve(SCRIPT_DIR, '../..')
export const OUT_DIR = resolve(ROOT, 'site/static/images/docs')
export const VIDEOS_OUT_DIR = resolve(ROOT, 'site/static/videos/docs')

export const VIEWPORT = { width: 1440, height: 900 }
/**
 * The CSS viewport of every clip. The recorder captures it at a scale factor of 2, and the site
 * gives an element the small clip only when the element shows at most this many pixels
 * (site/assets/js/lib/clip-source.mjs).
 */
export const CLIP_VIEWPORT = { width: 1280, height: 800 } as const
export const MOD_KEY = process.platform === 'darwin'
  ? 'Meta'
  : 'Control'

export interface ClipRect {
  x: number
  y: number
  width: number
  height: number
}

export async function waitFor<T>(
  description: string,
  check: () => Promise<T | null | undefined | false>,
  timeoutMs = 30_000,
  intervalMs = 150,
): Promise<T> {
  const deadline = Date.now() + timeoutMs
  let lastError: unknown
  while (Date.now() < deadline) {
    try {
      const value = await check()
      if (value)
        return value
    }
    catch (error) {
      lastError = error
    }
    await new Promise(resolveDelay => setTimeout(resolveDelay, intervalMs))
  }
  const suffix = lastError instanceof Error
    ? ` (${lastError.message})`
    : ''
  throw new Error(`Timed out waiting for ${description}${suffix}`)
}

export function clampClip(rect: ClipRect, viewport = VIEWPORT): ClipRect {
  const x = Math.max(0, Math.round(rect.x))
  const y = Math.max(0, Math.round(rect.y))
  const right = Math.min(viewport.width, Math.round(rect.x + rect.width))
  const bottom = Math.min(viewport.height, Math.round(rect.y + rect.height))
  return {
    x,
    y,
    width: Math.max(1, right - x),
    height: Math.max(1, bottom - y),
  }
}

export async function requireBox(locator: Locator, label: string): Promise<ClipRect> {
  const box = await locator.boundingBox()
  if (!box || box.width <= 0 || box.height <= 0)
    throw new Error(`Could not measure bounding box for ${label}`)
  return box
}

/**
 * The box of `locator` once it stops changing: the same box on two reads `intervalMs` apart. An
 * overlay that opens places itself in a later frame and may animate in, so its first box can lie
 * where it does not end.
 */
export async function requireSettledBox(locator: Locator, label: string, timeoutMs = 5_000, intervalMs = 120): Promise<ClipRect> {
  const deadline = Date.now() + timeoutMs
  let previous = await requireBox(locator, label)
  while (Date.now() < deadline) {
    await new Promise(resolveDelay => setTimeout(resolveDelay, intervalMs))
    const box = await requireBox(locator, label)
    if (box.x === previous.x && box.y === previous.y && box.width === previous.width && box.height === previous.height)
      return box
    previous = box
  }
  throw new Error(`The bounding box of ${label} did not settle within ${timeoutMs}ms`)
}

export function unionRects(a: ClipRect, b: ClipRect): ClipRect {
  const x = Math.min(a.x, b.x)
  const y = Math.min(a.y, b.y)
  const right = Math.max(a.x + a.width, b.x + b.width)
  const bottom = Math.max(a.y + a.height, b.y + b.height)
  return {
    x,
    y,
    width: right - x,
    height: bottom - y,
  }
}

export function padClip(rect: ClipRect, padX: number, padY = padX): ClipRect {
  return clampClip({
    x: rect.x - padX,
    y: rect.y - padY,
    width: rect.width + padX * 2,
    height: rect.height + padY * 2,
  })
}

/** Wait for the syntax colors before a capture, and report a capture that cannot wait longer. */
export async function settleSyntaxColors(page: Page, capture: string): Promise<void> {
  if (!await waitForSyntaxColors(page))
    console.warn(`  ${capture}: the syntax colors still changed after about 15 s, so the capture can show plain code`)
}

/** Wait until every visible Mermaid diagram on the page has replaced its pending skeleton with an SVG. */
export async function settleMermaidCards(page: Page, capture: string): Promise<void> {
  try {
    await waitFor(`${capture} Mermaid diagrams rendered`, async () => {
      return (await page.locator('[data-testid="mermaid-pending"]:visible').count()) === 0
    }, 15_000, 100)
  }
  catch {
    console.warn(`  ${capture}: a Mermaid diagram is still pending after 15 s`)
  }
}

/** Wait for the syntax colors of a code view that the capture is about, and fail without them. */
export async function requireSyntaxColors(page: Page, capture: string): Promise<void> {
  if (!await waitForSyntaxColors(page, { expectCode: true }))
    throw new Error(`${capture}: the code view has no settled syntax colors after about 15 s`)
}

export async function waitForTheme(page: Page, theme: 'light' | 'dark'): Promise<void> {
  await page.emulateMedia({ colorScheme: theme })
  await waitFor(`html[data-theme="${theme}"]`, async () => {
    return (await page.locator('html').getAttribute('data-theme')) === theme
  }, 10_000)
  await page.waitForTimeout(450)
  await page.evaluate(() => document.fonts.ready)
}

let activeSnapFilter: ReadonlySet<string> | null = null

/** Restrict screenshot capture to the given base names, or pass `null` to write every screenshot. */
export function setSiteMediaSnapFilter(allowed: ReadonlySet<string> | null): void {
  activeSnapFilter = allowed
}

export async function snap(
  page: Page,
  name: string,
  theme: 'light' | 'dark',
  clip: ClipRect | (() => Promise<ClipRect>),
  recorded: Record<string, ClipRect>,
): Promise<void> {
  if (activeSnapFilter && !activeSnapFilter.has(name))
    return
  const outPath = join(OUT_DIR, `${name}-${theme}.png`)
  await settleMermaidCards(page, `${name}-${theme}`)
  await settleSyntaxColors(page, `${name}-${theme}`)
  const rect = typeof clip === 'function'
    ? await clip()
    : clip
  await page.screenshot({ path: outPath, clip: rect, animations: 'disabled' })
  if (theme === 'light')
    recorded[name] = rect
  console.log(`  wrote ${name}-${theme}.png (${rect.width}x${rect.height} @2x)`)
}

export async function typeComposerAndSend(page: Page, text: string): Promise<void> {
  await typeComposerAndPress(page, text, `${MOD_KEY}+Enter`)
}

/**
 * Type `text` and send it to the agent's input queue with the queue chord: the
 * send key with Alt (Option) added, which queues while "Send and steer" is on,
 * its default. The plain send key steers a message into a running turn
 * instead, so a scene that stacks queued rows during a turn sends this way.
 */
export async function typeComposerAndQueue(page: Page, text: string): Promise<void> {
  await typeComposerAndPress(page, text, `${MOD_KEY}+Alt+Enter`)
}

async function typeComposerAndPress(page: Page, text: string, chord: string): Promise<void> {
  const editor = composer(page)
  await editor.waitFor({ state: 'visible', timeout: 20_000 })
  await editor.locator(':scope > :first-child').click()
  await page.keyboard.insertText(text)
  await page.keyboard.press(chord)
  await waitFor('composer cleared after send', async () => {
    const remaining = await editor.textContent().catch(() => '')
    return (remaining ?? '').trim() === ''
  }, 15_000)
}

export async function waitForControlAllowButton(page: Page, timeoutMs = 30_000): Promise<Locator> {
  const banner = page.locator('[data-testid="control-banner"]:visible').first()
  await banner.waitFor({ state: 'visible', timeout: timeoutMs })
  const allowBtn = page.getByTestId('control-allow-btn').filter({ visible: true }).first()
  await allowBtn.waitFor({ state: 'visible', timeout: timeoutMs })
  return allowBtn
}

export async function getActiveTerminalText(page: Page): Promise<string> {
  return page.evaluate(() => {
    const win = window as unknown as { __getActiveTerminalText?: () => string }
    if (typeof win.__getActiveTerminalText === 'function')
      return win.__getActiveTerminalText()
    return document.querySelector('[data-terminal-id][data-active="true"] .xterm-rows')?.textContent ?? ''
  })
}

export async function sendTerminalLine(page: Page, container: Locator, command: string): Promise<void> {
  const activePane = container.locator('[data-terminal-id][data-active="true"]').first()
  const target = (await activePane.count()) > 0
    ? activePane
    : container
  const xterm = target.locator('.xterm').first()
  await xterm.click({
    position: { x: 40, y: 40 },
  })
  const textarea = target.locator('.xterm-helper-textarea').first()
  await textarea.focus()
  await page.keyboard.type(command, { delay: 10 })
  await page.keyboard.press('Enter')
}

export async function waitForLayoutSaved(page: Page): Promise<void> {
  await page.evaluate(() => new Promise<void>((resolveSaved) => {
    const timer = setTimeout(() => {
      window.removeEventListener('leapmux:layout-saved', onSaved)
      resolveSaved()
    }, 3000)
    function onSaved() {
      clearTimeout(timer)
      window.removeEventListener('leapmux:layout-saved', onSaved)
      resolveSaved()
    }
    window.addEventListener('leapmux:layout-saved', onSaved)
  }))
}

export async function centerCanvasClip(page: Page): Promise<ClipRect> {
  const resizeHandles = page.locator('[data-testid="resize-handle"]')
  const leftHandle = await requireBox(resizeHandles.nth(0), 'left resize handle')
  const rightHandle = await requireBox(resizeHandles.nth(1), 'right resize handle')
  return clampClip({
    x: leftHandle.x - 24,
    y: 0,
    width: (rightHandle.x + rightHandle.width + 24) - (leftHandle.x - 24),
    height: VIEWPORT.height,
  })
}

export async function dragPointer(
  page: Page,
  fromX: number,
  fromY: number,
  toX: number,
  toY: number,
): Promise<void> {
  await page.mouse.move(fromX, fromY)
  await page.mouse.down()
  await page.mouse.move(toX, toY, { steps: 10 })
  await page.mouse.up()
}

export function futureLocalDateTime(): string {
  const target = new Date(Date.now() + 24 * 60 * 60 * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${target.getFullYear()}-${pad(target.getMonth() + 1)}-${pad(target.getDate())}T09:00`
}

/**
 * Replace the title that a dialog suggests. The app picks that title at random from the names of
 * contracts/tab-names.json, so a screenshot of the dialog would differ in each run.
 */
export async function fillSuggestedTitle(dialog: Locator, title: string): Promise<void> {
  const input = dialog.getByTestId('title-input')
  await input.waitFor({ state: 'visible', timeout: 10_000 })
  await input.fill(title)
}

export async function resetLeftSidebarScroll(page: Page): Promise<void> {
  await page.evaluate(() => {
    for (const el of document.querySelectorAll('*')) {
      if (el.scrollLeft > 0)
        el.scrollLeft = 0
    }
  })
}

/**
 * Open the Quake terminal of the focused tile, and wait until its shell runs commands. The shell
 * keeps its state, so a later open shows the same shell.
 */
export async function openQuakeTerminal(page: Page): Promise<Locator> {
  const quakePanel = page.locator('[data-testid="quake-panel"][data-quake-open="true"]').first()
  // The shortcut does nothing until the page knows the Worker and the directory of the focused
  // tab, which a page that just loaded learns a moment later. It is a toggle, so press it again
  // only while the panel is closed.
  await waitFor('quake panel open', async () => {
    if (await quakePanel.isVisible().catch(() => false))
      return true
    await page.keyboard.press('Control+Backquote')
    return quakePanel.waitFor({ state: 'visible', timeout: 2_500 }).then(() => true, () => false)
  }, 30_000, 250)
  await quakePanel.locator('.xterm').waitFor({ state: 'visible', timeout: 20_000 })
  await waitFor('quake terminal startup overlay gone', async () => {
    return (await quakePanel.locator('[data-testid="terminal-startup-overlay"]').count()) === 0
  }, 20_000)

  await waitFor('quake shell ready', async () => {
    await sendTerminalLine(page, quakePanel, 'echo LM_QUAKE_READY')
    const txt = await quakePanel.locator('.xterm-rows').textContent().catch(() => '')
    return Boolean(txt && txt.includes('LM_QUAKE_READY'))
  }, 20_000, 400)
  return quakePanel
}

/**
 * The prompt of a demo shell: the repository, a label in parentheses, and an arrow. A new shell
 * shows the prompt of the developer who runs the generator, with the user name and the host name
 * of that machine, so every picture of a shell sets this prompt first.
 */
export function demoPromptCommand(label: string): string {
  return `export PS1=$'\\e[36mpayments-api\\e[0m \\e[35m(${label})\\e[0m \\e[32m❯\\e[0m '`
}

/**
 * Open the Quake terminal of the focused tile, and give it the prompt and the output of the demo.
 */
export async function openQuakeTerminalForDemo(page: Page): Promise<Locator> {
  const quakePanel = await openQuakeTerminal(page)
  const quakeScript = [
    demoPromptCommand('quake'),
    'clear',
    `printf '\\e[36mpayments-api\\e[0m \\e[35m(quake)\\e[0m \\e[32m❯\\e[0m git diff --stat\\n'`,
    'git diff --stat',
  ].join(' && ')
  await sendTerminalLine(page, quakePanel, quakeScript)
  await waitFor('git diff --stat rendered in quake panel', async () => {
    const txt = await quakePanel.locator('.xterm-rows').textContent().catch(() => '')
    return Boolean(txt && txt.includes('backoff.go') && txt.includes('webhook.go'))
  }, 20_000, 300)
  return quakePanel
}

export async function closeQuakeTerminal(page: Page): Promise<void> {
  await page.keyboard.press('Control+Backquote')
  await waitFor('quake panel closed', async () => {
    const open = await page.locator('[data-testid="quake-panel"]').first().getAttribute('data-quake-open').catch(() => 'false')
    return open !== 'true'
  }, 10_000)
  await page.waitForTimeout(300)
}

export async function prepareActiveInputQueue(page: Page): Promise<Locator> {
  await waitForTheme(page, 'light')

  // Close Tile 2 (zsh) and Tile 1 (backoff.go) so the agent pane returns to
  // full 992px center width for clean, unwrapped input-queue and question cards.
  while ((await page.locator('[data-testid="tile"]').count()) > 1) {
    const lastTile = page.locator('[data-testid="tile"]').last()
    const tabClose = lastTile.locator('[data-testid="tab-close"]').first()
    if (await tabClose.isVisible().catch(() => false)) {
      await tabClose.click()
      await page.waitForTimeout(250)
    }
    const tileClose = lastTile.locator('[data-testid="close-tile"]').first()
    if (await tileClose.isVisible().catch(() => false)) {
      await tileClose.click()
      // A tile that still holds tabs opens the "Close tabs" dialog, whose
      // confirm button states the number of tabs it closes.
      const closeTabs = page.getByRole('dialog', { name: 'Close tabs' }).getByRole('button', { name: /^Close \d+ tabs?$/ })
      if (await closeTabs.waitFor({ state: 'visible', timeout: 1_500 }).then(() => true, () => false))
        await closeTabs.click()
    }
    await page.waitForTimeout(250)
  }

  // Ensure the primary Claude Code tab is focused after collapsing split tiles.
  const claudeTabAfterCollapse = page.locator('[data-testid="tab"]').filter({ hasText: 'Retry jitter' }).first()
  await claudeTabAfterCollapse.click()
  await stackInputQueue(page, { scheduled: false })
  return claudeTabAfterCollapse
}

/** The prompt that the input queue holds for a later time, behind the held turn. */
const SCHEDULED_QUEUE_PROMPT = 'Run the full integration test suite before opening the pull request.'

/**
 * Start the held turn in the focused agent (`input-queue-hold` in siteFleetScript.ts), and stack its
 * input queue while the turn runs: two prompts to send next, and with `scheduled` a third one for a
 * later time.
 */
export async function stackInputQueue(page: Page, options: { scheduled: boolean }): Promise<void> {
  await typeComposerAndSend(page, QUEUE_HOLD_PROMPT)
  await waitFor('agent working indicator visible', async () => {
    const pauseBtn = page.locator('[data-testid="queue-pause-button"]:visible').first()
    return pauseBtn.isVisible().catch(() => false)
  }, 15_000)

  // Queue two immediate follow-up messages while the turn is running.
  await typeComposerAndQueue(
    page,
    'Use a deterministic PRNG seed in the unit tests so CI never flakes.',
  )
  await typeComposerAndQueue(
    page,
    'Document the full-jitter backoff formula and maxBackoff cap in README.md.',
  )

  const queueRoot = page.locator('[data-testid="agent-input-queue"]:visible').first()
  await queueRoot.waitFor({ state: 'visible', timeout: 15_000 })
  await waitFor('two immediate items queued with Steer action', async () => {
    const text = await queueRoot.textContent()
    return Boolean(text && text.includes('PRNG seed') && text.includes('README.md') && text.includes('Steer'))
  }, 15_000)
  if (!options.scheduled)
    return

  const scheduleTrigger = page.locator('[data-testid="schedule-send-trigger"]:visible').first()
  await scheduleTrigger.click()
  const schedulePopover = page.locator('[data-testid="schedule-send-popover"]:visible').first()
  await schedulePopover.waitFor({ state: 'visible', timeout: 10_000 })
  await schedulePopover.locator('[data-testid="schedule-send-field"]').fill(futureLocalDateTime())
  await schedulePopover.locator('[data-testid="schedule-send-apply"]').click()
  await schedulePopover.waitFor({ state: 'hidden', timeout: 5_000 })
  await typeComposerAndSend(page, SCHEDULED_QUEUE_PROMPT)
  await waitFor('scheduled item visible in input queue', async () => (await queueRoot.textContent() ?? '').includes('Scheduled for'), 15_000)
}

export function parseSessionCookie(token: string): { name: string, value: string } {
  const [name, ...rest] = token.split('=')
  if (!name)
    throw new Error(`Invalid session cookie: ${token}`)
  return {
    name,
    value: rest.join('='),
  }
}

/**
 * The status text of a busy agent, for every screenshot and every clip.
 *
 * The app picks a playful verb at random from a large set, such as "Printing from MapQuest".
 * A first-time visitor of the site cannot know that such a text means "busy", and a random text
 * makes two generator runs differ. The style replaces the verb in the pictures only. The verb is
 * part of the bundle (`import.meta.glob` in src/components/chat/spinnerVerbs.ts), so no request
 * exists that a route can answer with another set.
 */
const PLAIN_BUSY_TEXT = 'Working'
const PLAIN_BUSY_TEXT_STYLE = `
  [data-testid="thinking-verb"] > * { display: none !important; }
  [data-testid="thinking-verb"]::after { content: "${PLAIN_BUSY_TEXT}"; }
`
const HIDE_TOOLTIPS_STYLE = `
  [role="tooltip"],
  [popover][role="tooltip"] {
    display: none !important;
    visibility: hidden !important;
    opacity: 0 !important;
    pointer-events: none !important;
  }
`

async function injectContextStyle(context: BrowserContext, css: string): Promise<void> {
  await context.addInitScript((text) => {
    const install = () => {
      const style = document.createElement('style')
      style.textContent = text
      ;(document.head || document.documentElement).appendChild(style)
    }
    if (document.head || document.documentElement)
      install()
    else
      document.addEventListener('DOMContentLoaded', install, { once: true })
  }, css)
}

/** Show the plain busy text on every page of a browser context, from the first paint on. */
export async function usePlainBusyText(context: BrowserContext): Promise<void> {
  await injectContextStyle(context, PLAIN_BUSY_TEXT_STYLE)
}

/** Hide all tooltips on every page of a browser context so screenshots and clips never capture stray tooltips. */
export async function hideSiteMediaTooltips(context: BrowserContext): Promise<void> {
  await injectContextStyle(context, HIDE_TOOLTIPS_STYLE)
}

/** Open an authenticated 2x browser context and page configured for site media capture. */
export async function openSiteMediaPage(
  browser: Browser,
  hubUrl: string,
  adminToken: string,
  options: { theme: 'light' | 'dark', viewport: { width: number, height: number } },
): Promise<{ ctx: BrowserContext, page: Page }> {
  const adminCookie = parseSessionCookie(adminToken)
  const ctx = await browser.newContext({
    baseURL: hubUrl,
    viewport: options.viewport,
    deviceScaleFactor: 2,
    colorScheme: options.theme,
  })
  await usePlainBusyText(ctx)
  await hideSiteMediaTooltips(ctx)
  await ctx.addCookies([
    {
      name: adminCookie.name,
      value: adminCookie.value,
      domain: E2E_BROWSER_HOST,
      path: '/',
      httpOnly: true,
    },
  ])
  const page = await ctx.newPage()
  return { ctx, page }
}

/**
 * The composer. The app has one composer, and it belongs to the agent tab that has the focus, so
 * a prompt for another agent needs a click on the tab of that agent first.
 */
export function composer(page: Page): Locator {
  return composerEditor(page).and(page.locator('[contenteditable="true"]')).first()
}

/** The tab that a tile shows. A click on it gives the focus to its agent. */
export function activeTab(tile: Locator): Locator {
  return tile.locator('[data-testid="tab"][aria-selected="true"]:visible').first()
}

/** Send a prompt to the agent that one tile shows, with no visible typing. */
export async function sendToTile(page: Page, tile: Locator, text: string): Promise<void> {
  await activeTab(tile).click()
  await typeComposerAndSend(page, text)
}

/**
 * Whether a tile shows a text and its agent no longer works. The busy indicator of a pane stays
 * for some seconds after the pane states that the turn ended, so the text alone does not prove
 * that the pane is at rest.
 */
export async function tileAnswered(tile: Locator, text: string): Promise<boolean> {
  const content = await tile.textContent()
  if (!content || !content.includes(text))
    return false
  // `:visible` skips the hidden copy of a row that the chat view keeps for its measurement.
  return (await tile.locator('[data-testid="thinking-indicator"]:visible').count()) === 0
}

/** Wait until a tile shows a text and its agent no longer works (see `tileAnswered`). */
export async function waitForTileAnswer(tile: Locator, text: string, timeoutMs = 60_000): Promise<void> {
  await waitFor(`tile shows ${JSON.stringify(text)} and its agent is idle`, () => tileAnswered(tile, text), timeoutMs)
}

async function maxDataSeq(locator: Locator): Promise<number> {
  return locator.evaluateAll((els) => {
    let max = 0
    for (const el of els) {
      const seq = Number(el.closest('[data-seq]')?.getAttribute('data-seq') ?? 0)
      if (Number.isFinite(seq) && seq > max)
        max = seq
    }
    return max
  })
}

async function locatorTextQuick(locator: Locator): Promise<string | undefined> {
  if ((await locator.count()) === 0)
    return undefined
  try {
    return (await locator.textContent({ timeout: 500 }))?.trim()
  }
  catch {
    return undefined
  }
}

/** Check whether a locator is enabled using a short timeout so polling loops never stall for 30s. */
export async function locatorIsEnabledQuick(locator: Locator): Promise<boolean> {
  if ((await locator.count()) === 0)
    return false
  try {
    return await locator.isEnabled({ timeout: 500 })
  }
  catch {
    return false
  }
}

/**
 * Wait until the visible scroll rail shows density cells and every seeded prompt mark
 * (summing `data-count` across merged reader marks so the check is exact at any height).
 */
export async function waitForTranscriptNavRailReady(page: Page, expectedPromptCount: number): Promise<Locator> {
  const rail = visibleOnly(page.locator(RAIL))
  await rail.waitFor({ state: 'visible', timeout: 15_000 })
  await waitFor('reader marks and density cells on the scroll rail', async () => {
    const readerTotal = await visibleOnly(page.locator(`${RAIL_MARK}[data-lane="reader"]`)).evaluateAll(
      els => els.reduce((sum, el) => sum + (Number(el.getAttribute('data-count')) || 1), 0),
    )
    const densityCount = await visibleOnly(page.locator(RAIL_DENSITY)).count()
    return readerTotal === expectedPromptCount && densityCount > 0
  }, 15_000)
  return rail
}

/** Nudge the chat scroller by wheel to wake the auto-hiding scroll rail and wait for full opacity. */
export async function lightScrollRail(page: Page, rail: Locator, scrollerBox: ClipRect, label = 'scroll rail lit'): Promise<void> {
  await page.mouse.move(scrollerBox.x + scrollerBox.width / 2, scrollerBox.y + scrollerBox.height / 2)
  await page.mouse.wheel(0, -140)
  await waitFor(label, async () => {
    return (await rail.evaluate(el => getComputedStyle(el).opacity)) === '1'
  }, 5_000)
}

/**
 * Seed the rich transcript-navigation fixture steps (normal turns, standalone failed tool
 * reads, failed turns, interrupted turns, and manual compactions) into an active agent tile.
 */
export async function seedTranscriptNavSteps(
  page: Page,
  tile: Locator,
  steps: readonly TranscriptNavStep[],
): Promise<void> {
  for (const step of steps) {
    switch (step.kind) {
      case 'normal':
      case 'failed-tool':
        await typeComposerAndSend(page, step.prompt)
        await waitForTileAnswer(tile, step.marker)
        break
      case 'error':
        await typeComposerAndSend(page, step.prompt)
        await waitForTileAnswer(tile, step.errorMessage)
        break
      case 'interrupt': {
        await typeComposerAndSend(page, step.prompt)
        const stop = interruptButton(page)
        await stop.waitFor({ state: 'visible', timeout: 15_000 })
        await stop.click()
        await waitFor('interrupted turn settled', async () => {
          return (await stop.count()) === 0
            && (await tile.locator('[data-testid="thinking-indicator"]:visible').count()) === 0
        }, 15_000)
        // Stopping a running turn pauses the input queue; wait briefly for the Worker pause
        // snapshot if needed, then resume before sending the next step.
        const pauseBtn = queuePauseButton(page)
        await waitFor('input queue pause state settled after interrupt', async () => {
          return (await locatorTextQuick(pauseBtn)) === 'Resume Queue'
        }, 2_000).catch(() => {})
        if ((await locatorTextQuick(pauseBtn)) === 'Resume Queue') {
          await pauseBtn.click()
          await waitFor('input queue resumed after interrupt', async () => {
            return (await locatorTextQuick(pauseBtn)) === 'Pause Queue'
          }, 10_000)
        }
        break
      }
      case 'compact': {
        // Compare sequence numbers rather than DOM row counts because ChatView virtualizes
        // older compaction rows out of the DOM as the transcript grows.
        const beforeMaxSeq = await maxDataSeq(chatScrollContainer(page).locator('[data-seq]'))
        await typeComposerAndSend(page, '/compact')
        await waitFor('compaction notice appeared and idle', async () => {
          return (await maxDataSeq(compactionNoticeRows(page))) > beforeMaxSeq
            && (await compactionIndicator(page).count()) === 0
            && (await tile.locator('[data-testid="thinking-indicator"]:visible').count()) === 0
        }, 30_000)
        break
      }
      default:
        assertNever(step)
    }
  }
}

/**
 * Register a file tab in one tile, shown as `presentation` states. A tile that a split created is
 * empty, and a clip must not leave an empty tile on screen.
 *
 * Every attempt sends the same tab ID. The Worker creates a tab once for each ID, so an attempt
 * that repeats a registration whose reply was lost adds no second tab.
 */
export async function openFileTabInTile(
  channel: Awaited<ReturnType<typeof getTestChannel>>,
  workerId: string,
  workspaceId: string,
  tileId: string,
  workingDir: string,
  filePath: string,
  presentation?: MessageInitShape<typeof TabPresentationSchema>,
): Promise<void> {
  const tabId = randomUUID()
  await waitFor(`file tab ${filePath} registered`, async () => {
    await channel.callWorker(
      workerId,
      WorkerPrivateService.method.registerTabPayload,
      {
        payload: {
          workingDir,
          kind: {
            case: 'file',
            value: { filePath },
          },
        },
        creation: {
          tabId,
          placement: {
            workspaceId,
            destination: { case: 'tileId', value: tileId },
            insertion: TabInsertion.LAST,
          },
          ...(presentation !== undefined
            ? { presentation }
            : {}),
        },
      },
    )
    return true
  }, 10_000, 200)
}

/** The ID of a tile, which a placement by tile needs. */
export async function requireTileId(tile: Locator, description: string): Promise<string> {
  const tileId = await tile.getAttribute('data-tile-id')
  if (!tileId)
    throw new Error(`${description} has no data-tile-id attribute`)
  return tileId
}

/**
 * Send `prompt` to the agent of the active tab, and wait until `tile` shows `marker` and the agent
 * is idle. The agent may ask to run a command first, and the helper allows each such request.
 */
export async function runTabTurn(page: Page, tile: Locator, prompt: string, marker: string): Promise<void> {
  await typeComposerAndSend(page, prompt)
  const allow = page.getByTestId('control-allow-btn').filter({ visible: true }).first()
  await waitFor(`tile shows ${JSON.stringify(marker)} and its agent is idle`, async () => {
    if (await allow.isVisible().catch(() => false))
      await allow.click().catch(() => {})
    return tileAnswered(tile, marker)
  }, 90_000, 250)
}

export async function installRegisterWorkerRoutes(page: Page): Promise<void> {
  await page.route('**/leapmux.v1.SystemService/GetSystemInfo', async (route) => {
    const response = await route.fetch()
    const body = await response.json() as Record<string, unknown>
    body.workerHubUrl = 'https://hub.example.com'
    await route.fulfill({ response, json: body })
  })
  await page.route('**/leapmux.v1.WorkerManagementService/CreateRegistrationKey', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        registrationKey: 'lmx_reg_example_7f8a2c9e4b1d',
        expiresAt: new Date(Date.now() + 5 * 60 * 1000).toISOString(),
      }),
    })
  })
  await page.route('**/leapmux.v1.WorkerManagementService/RevokeRegistrationKey', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: '{}' })
  })
}

/**
 * State in the Worker menu that the second Worker runs on Linux. The story of the clip is a
 * remote devbox, and the Worker of the generator runs on the machine of the developer, which can
 * be a Mac.
 *
 * The page reads the platform of a Worker through the encrypted channel, which a route cannot
 * answer. A stored copy of that answer is no alternative: the page then opens no channel to the
 * Worker, and the status dot of its row turns red. This function therefore replaces the platform
 * text itself, in the menu that states the name of that Worker.
 */
export async function presentWorkerAsLinuxHost(page: Page, workerName: string): Promise<void> {
  await page.addInitScript((name) => {
    const platformText = /^[a-z0-9]+ \((?:arm64|amd64)\)$/
    const rewrite = () => {
      // The app renders a menu as a <menu> element, which has no menu role of its own.
      for (const menu of document.querySelectorAll('menu')) {
        if (!menu.textContent?.includes(name))
          continue
        const walker = document.createTreeWalker(menu, NodeFilter.SHOW_TEXT)
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          if (platformText.test(node.nodeValue ?? '') && node.nodeValue !== 'linux (amd64)')
            node.nodeValue = 'linux (amd64)'
        }
      }
    }
    const observe = () => new MutationObserver(rewrite).observe(document.body, { childList: true, subtree: true, characterData: true })
    if (document.body)
      observe()
    else
      document.addEventListener('DOMContentLoaded', observe, { once: true })
  }, workerName)
}

/**
 * Normalize local-fixture presentation details on pages that capture SSH screenshots or clips:
 * - Rewrites macOS platform labels (`darwin (arm64)` / `darwin/arm64`) to `linux (amd64)` /
 *   `linux/amd64` inside Worker menus and SshHostDialog's Test connection banner.
 * - Replaces ephemeral loopback endpoints (`<user>@127.0.0.1:<port>`) in SSH config discovery
 *   rows and the host-key verification dialog with clean example hostnames (`dev@<alias>.internal`).
 */
export async function presentSshMediaFixture(
  page: Page,
  opts: {
    sshAddr: string
    sshUser: string
    displayUser: string
    defaultHost: string
    workerNames: readonly string[]
  },
): Promise<void> {
  const hostUsername = (() => {
    try {
      return userInfo().username
    }
    catch {
      return ''
    }
  })()
  await page.addInitScript(({ sshAddr, sshUser, displayUser, defaultHost, workerNames, hostUsername }) => {
    const platformParen = /^[a-z0-9]+ \((?:arm64|amd64)\)$/
    const platformSlash = /\b(?:darwin\/(?:arm64|amd64)|linux\/arm64)\b/g
    const platformSpace = /\b(?:darwin (?:arm64|amd64)|linux arm64)\b/g
    const installedWorkerPattern = /leapmux (?!not\b)[^\n]*installed/
    const rawUserAddr = `${sshUser}@${sshAddr}`
    const rewriteNode = (node: Text, targetHost: string) => {
      const value = node.nodeValue ?? ''
      let next = value
      if (next.includes(rawUserAddr))
        next = next.replaceAll(rawUserAddr, `${displayUser}@${targetHost}`)
      if (next.includes(sshAddr))
        next = next.replaceAll(sshAddr, targetHost)
      if (platformParen.test(next) && next !== 'linux (amd64)')
        next = 'linux (amd64)'
      next = next.replace(platformSlash, 'linux/amd64')
      next = next.replace(platformSpace, 'linux amd64')
      next = next.replace(installedWorkerPattern, 'leapmux not installed (will bootstrap)')
      if (next.startsWith('Detected agents:') && next.split(',').length > 6)
        next = 'Detected agents: agy, claude, codex'
      if (next !== value)
        node.nodeValue = next
    }
    const rewriteWorkerMetaNode = (node: Text, isLinuxRemote: boolean) => {
      const value = node.nodeValue ?? ''
      let next = value.replaceAll('0.0.1-dev', '0.4.0')
      if (isLinuxRemote)
        next = next.replace(/\b(?:darwin|linux),\s*(?:arm64|amd64)\b/g, 'linux, amd64')
      if (next !== value)
        node.nodeValue = next
    }
    const rewriteContainer = (root: Element, targetHost: string) => {
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
      for (let node = walker.nextNode(); node; node = walker.nextNode())
        rewriteNode(node as Text, targetHost)
    }
    const rewrite = () => {
      for (const menu of document.querySelectorAll('menu')) {
        if (workerNames.some(name => menu.textContent?.includes(name)))
          rewriteContainer(menu, defaultHost)
      }
      for (const item of document.querySelectorAll('[data-testid^="ssh-config-host-"]')) {
        const testId = item.getAttribute('data-testid') ?? ''
        const alias = testId.replace(/^ssh-config-host-/, '')
        rewriteContainer(
          item,
          alias
            ? `${alias}.internal`
            : defaultHost,
        )
      }
      for (const selector of [
        '[data-testid="ssh-host-test-result"]',
        '[data-testid="ssh-host-progress"]',
        '[data-testid="ssh-host-key-host"]',
        '[data-testid="ssh-host-key-dialog"]',
      ]) {
        for (const el of document.querySelectorAll(selector))
          rewriteContainer(el, defaultHost)
      }
      for (const trigger of document.querySelectorAll('[data-testid="worker-select-menu-trigger"]')) {
        const isRemote = workerNames.some(name => trigger.textContent?.includes(name))
        const walker = document.createTreeWalker(trigger, NodeFilter.SHOW_TEXT)
        for (let node = walker.nextNode(); node; node = walker.nextNode())
          rewriteWorkerMetaNode(node as Text, isRemote)
      }
      for (const menu of document.querySelectorAll('[data-testid="worker-select-menu"]')) {
        for (const row of menu.querySelectorAll('[role="menuitemradio"], [role="option"], button, li')) {
          const isRemote = workerNames.some(name => row.textContent?.includes(name))
          const walker = document.createTreeWalker(row, NodeFilter.SHOW_TEXT)
          for (let node = walker.nextNode(); node; node = walker.nextNode())
            rewriteWorkerMetaNode(node as Text, isRemote)
        }
      }
      if (hostUsername && hostUsername !== displayUser) {
        for (const rowName of document.querySelectorAll('[data-testid="tree-row-name"]')) {
          const walker = document.createTreeWalker(rowName, NodeFilter.SHOW_TEXT)
          for (let node = walker.nextNode(); node; node = walker.nextNode()) {
            const val = node.nodeValue ?? ''
            if (val.includes(hostUsername))
              node.nodeValue = val.replaceAll(hostUsername, displayUser)
          }
        }
      }
    }
    const observe = () => {
      rewrite()
      new MutationObserver(rewrite).observe(document.body, { childList: true, subtree: true, characterData: true })
    }
    if (document.body)
      observe()
    else
      document.addEventListener('DOMContentLoaded', observe, { once: true })
  }, { ...opts, hostUsername })
}

/** Remove every saved SSH host on `gatewayWorkerId`, and deregister the Hub Worker of each one. */
export async function removeSshHostsOnGateway(
  hubUrl: string,
  adminToken: string,
  gatewayWorkerId: string,
): Promise<void> {
  const channel = await getTestChannel(hubUrl, adminToken)
  const listed = await channel.callWorker(gatewayWorkerId, SshHostService.method.listSshHosts, {})
  const removedWorkerIds = new Set<string>()
  for (const host of listed.hosts) {
    if (host.workerId) {
      removedWorkerIds.add(host.workerId)
      await deregisterWorkerViaAPI(hubUrl, adminToken, host.workerId).catch(() => {})
    }
    await channel.callWorker(gatewayWorkerId, SshHostService.method.deleteSshHost, {
      id: host.id,
      stopRemoteWorker: false,
    })
  }
  if (removedWorkerIds.size > 0) {
    await waitFor('removed SSH workers gone from Hub list', async () => {
      const workers = await listWorkersViaAPI(hubUrl, adminToken)
      return workers.every(w => !removedWorkerIds.has(w.id))
    }, 15_000)
  }
}

/**
 * Remove every saved SSH host on `gatewayWorkerId`, deregister its linked Hub Worker,
 * stop detached remote Workers in `sshDaemon.remoteHome`, and clear disposable `known_hosts`
 * so the next capture pass starts from a clean first-contact state.
 */
export async function cleanupSshHostsOnGateway(
  hubUrl: string,
  adminToken: string,
  gatewayWorkerId: string,
  sshDaemon: SshTestDaemonHandle,
): Promise<void> {
  await removeSshHostsOnGateway(hubUrl, adminToken, gatewayWorkerId)
  await sshDaemon.stopDetachedWorkers()
  await sshDaemon.disconnectAll()
  sshDaemon.resetKnownHosts()
}

export interface ClickHoveredActionOptions {
  timeoutMs?: number
  attemptTimeoutMs?: number
  pollMs?: number
}

/**
 * Hover `row` and click a hover-revealed `trigger` inside it.
 *
 * Sidebar row action trays (`sidebarActions.css.ts`) keep `pointer-events: none`
 * when their parent row is not hovered. If an async sidebar update above `row`
 * shifts `row` out from under the pointer between `row.hover()` and
 * `trigger.click()`, Playwright's hit-test loops on `row` intercepting the
 * click until timeout without re-hovering `row`. Retry the hover+click pair
 * with a short per-attempt click timeout until the row stays under the pointer
 * or the overall deadline expires.
 */
export async function clickHoveredAction(
  row: Pick<Locator, 'hover'>,
  trigger: Pick<Locator, 'click'>,
  options: ClickHoveredActionOptions = {},
): Promise<void> {
  const timeoutMs = Math.max(1, options.timeoutMs ?? 15_000)
  const attemptTimeoutMs = Math.max(1, options.attemptTimeoutMs ?? 1_000)
  const pollMs = Math.max(0, options.pollMs ?? 50)
  const deadline = Date.now() + timeoutMs
  let lastError: unknown
  while (true) {
    const remaining = deadline - Date.now()
    if (remaining <= 0) {
      throw lastError instanceof Error
        ? lastError
        : new Error('Timed out clicking hover-revealed row action')
    }
    await row.hover({ timeout: remaining })
    const clickBudget = Math.max(1, Math.min(attemptTimeoutMs, deadline - Date.now()))
    try {
      await trigger.click({ timeout: clickBudget })
      return
    }
    catch (err) {
      lastError = err
      const waitMs = Math.min(pollMs, deadline - Date.now())
      if (waitMs <= 0)
        throw err
      await new Promise(resolve => setTimeout(resolve, waitMs))
    }
  }
}
