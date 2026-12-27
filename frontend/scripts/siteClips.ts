/**
 * The clips of the site media generator (generate-site-media.ts). Each clip opens its own 2x page,
 * records it through siteVideoRecorder.ts, and writes the files that clipOutputs states.
 */

import type { Browser, BrowserContext, Locator, Page } from '@playwright/test'
import type { FixtureRepos } from './siteFixtures'
import type { DockerSshHost, SshEnvironmentFiles } from './siteSshHost'
import type { PointerStyle } from './siteVideoPointer'
import type { ClipSmoothnessReport, RecorderOutputs } from './siteVideoRecorder'
import { writeFileSync } from 'node:fs'
import { basename, join } from 'node:path'
import process from 'node:process'
import { AgentInputState, AgentProvider, PermissionPresetKind } from '../src/generated/proto/leapmux/v1/agent_pb'
import { TabFileDiffBase, TabFileViewMode } from '../src/generated/proto/leapmux/v1/tab_creation_pb'
import { agentOpenOptions } from '../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, getTestChannel, openAgentViaAPI } from '../tests/e2e/helpers/api'
import { EPISODE_HEADER, EPISODE_HEADER_BACK, EPISODE_HEADER_NEXT_PROMPT, EPISODE_HEADER_PREVIOUS_PROMPT, EPISODE_HEADER_TOGGLE, OUTLINE, OUTLINE_CLOSE, OUTLINE_EPISODE, OUTLINE_EPISODE_TOGGLE, OUTLINE_FILTER_INPUT } from '../tests/e2e/helpers/chatOutline'
import { LENS, LENS_CURRENT_ROW, RAIL_MARK } from '../tests/e2e/helpers/chatScrollRail'
import { finishCleanupInOrder, withCleanup } from '../tests/e2e/helpers/cleanup'
import { deliberateWorkingDir } from '../tests/e2e/helpers/providerWorkingDir'
import { queuedInputRow } from '../tests/e2e/helpers/steer'
import { tabIdSelector } from '../tests/e2e/helpers/tabSelectors'
import { assistantBubbles, chatScrollContainer, visibleOnly } from '../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../tests/e2e/helpers/workerTabs'
import { browserSaveButtonPoint, chooseBrowserPickOwner, switchBrowserController, waitForBrowserPaneFrame, waitForFittedBrowserPage, waitForSaveButtonPick, withBrowserTabScene } from './siteBrowserScene'
import { BACKOFF_AFTER, BACKOFF_TEST } from './siteFixtures'
import { BROWSER_PICK_SENT_HOLD_MS, BROWSER_PICK_TURN, BROWSER_WORKFLOW_TURN, PHONE_CLIP, phoneWorktreePath, QUEUE_CLIP, REVIEW_CLIP, reviewWorktreePath, TEAM_LEAD, TEAM_WORKERS, teamWorktreePath, TRANSCRIPT_NAV_PROMPT_COUNT, TRANSCRIPT_NAV_TURNS } from './siteFleetScript'
import { activeTab, CLIP_VIEWPORT, closeQuakeTerminal, composer, demoPromptCommand, execFileAsync, lightScrollRail, locatorIsEnabledQuick, MOD_KEY, openFileTabInTile, openQuakeTerminal, openSiteMediaPage, OUT_DIR, removeSshHostsOnGateway, requireBox, requireSettledBox, requireTileId, resetLeftSidebarScroll, seedTranscriptNavSteps, sendTerminalLine, sendToTile, settleMermaidCards, settleSyntaxColors, stackInputQueue, tileAnswered, unionRects, VIDEOS_OUT_DIR, waitFor, waitForLayoutSaved, waitForTheme, waitForTileAnswer, waitForTranscriptNavRailReady } from './sitePageHelpers'
import { LINUX_WORKER_BINARY, startDockerSshHost, useSshEnvironment } from './siteSshHost'
import { ClipSmoothnessError, DEFAULT_MIN_MOTION_FPS, resolveCaptureSlowdown, SiteVideoRecorder } from './siteVideoRecorder'

/**
 * The files of one clip in one theme: the clip at two sizes, and its first frame as the poster.
 * site/layouts/_partials/theme-video.html expects exactly these names.
 */
function clipOutputs(name: string, theme: 'light' | 'dark'): RecorderOutputs {
  return {
    largeVideo: join(VIDEOS_OUT_DIR, `${name}-${theme}-2x.mp4`),
    smallVideo: join(VIDEOS_OUT_DIR, `${name}-${theme}.mp4`),
    poster: join(OUT_DIR, `${name}-poster-${theme}.png`),
  }
}

function resolveMinMotionFps(): number {
  const raw = process.env.DOCS_MIN_MOTION_FPS
  if (raw === undefined || raw.trim() === '')
    return DEFAULT_MIN_MOTION_FPS
  const parsed = Number.parseFloat(raw.trim())
  return Number.isFinite(parsed) && parsed >= 0
    ? parsed
    : DEFAULT_MIN_MOTION_FPS
}

/**
 * Run one clip theme take with an automatic higher-slowdown retry if the
 * smoothness gate detects dropped frames under transient machine load.
 */
async function recordThemeTake(
  name: string,
  theme: 'light' | 'dark',
  run: (attempt: { slowdown: number, workSuffix: string }) => Promise<void>,
): Promise<void> {
  const baseSlowdown = resolveCaptureSlowdown(process.env.DOCS_CAPTURE_SLOWDOWN)
  const attempts = [
    { slowdown: baseSlowdown, workSuffix: '' },
    {
      slowdown: Math.min(8, baseSlowdown + 2),
      workSuffix: '-retry',
    },
  ]
  for (let i = 0; i < attempts.length; i++) {
    const attempt = attempts[i]!
    try {
      await run(attempt)
      return
    }
    catch (error) {
      if (error instanceof ClipSmoothnessError && i + 1 < attempts.length) {
        console.warn(`  retrying ${name}-${theme}.mp4 at ${attempts[i + 1]!.slowdown}x slowdown (${error.message})`)
        continue
      }
      throw error
    }
  }
}

/** The settings of one recording that differ between clips. */
interface ClipRecordingOptions {
  /** The pause, in milliseconds, for the last layout before frame 0. */
  settleMs: number
  /** Where the pointer starts, or a function that settles the page and then answers where. */
  initialPointer?: { x: number, y: number } | (() => Promise<{ x: number, y: number }>)
  /** The capture slowdown of the take (recordThemeTake). */
  slowdown: number
  /** The viewport of the clip (default: CLIP_VIEWPORT). */
  viewport?: { width: number, height: number }
  /** How the video shows the pointer (default: 'cursor'). */
  pointerStyle?: PointerStyle
}

/**
 * Start the recording of one clip in one theme, once the page settled: the theme, the scroll of
 * the left sidebar, a pause of `settleMs` for the last layout, and the syntax colors. Frame 0 then
 * shows no loading state.
 */
async function startClipRecording(
  page: Page,
  outputs: RecorderOutputs,
  theme: 'light' | 'dark',
  workDir: string,
  options: ClipRecordingOptions,
): Promise<SiteVideoRecorder> {
  await waitForTheme(page, theme)
  await resetLeftSidebarScroll(page)
  if (options.settleMs > 0)
    await page.waitForTimeout(options.settleMs)
  await settleMermaidCards(page, `${basename(outputs.smallVideo, '.mp4')} clip`)
  await settleSyntaxColors(page, `${basename(outputs.smallVideo, '.mp4')} clip`)
  const resolvedPointer = typeof options.initialPointer === 'function'
    ? await options.initialPointer()
    : options.initialPointer
  const minMotionFps = resolveMinMotionFps()
  return SiteVideoRecorder.start(page, {
    workDir,
    viewport: options.viewport ?? CLIP_VIEWPORT,
    scaleFactor: 2,
    captureSlowdown: options.slowdown,
    minMotionFps,
    strictSmoothness: minMotionFps > 0,
    ...(options.pointerStyle
      ? { pointerStyle: options.pointerStyle }
      : {}),
    ...(resolvedPointer
      ? { initialPointer: resolvedPointer }
      : {}),
  })
}

/** Encode the recording into the files of `outputs`, and report smoothness stats. */
async function finishClipRecording(recorder: SiteVideoRecorder, outputs: RecorderOutputs): Promise<ClipSmoothnessReport> {
  const report = await recorder.finish(outputs)
  const gapSummary = report.maxGapMs > 0
    ? `, max motion gap ${Math.round(report.maxGapMs)}ms (${report.effectiveMinFps.toFixed(1)} fps)`
    : ''
  console.log(`  wrote ${basename(outputs.smallVideo)} (${report.totalFrames} frames @ ${recorder.slowdown()}x capture${gapSummary})`)
  return report
}

async function hasFfmpeg(): Promise<boolean> {
  try {
    await execFileAsync('ffmpeg', ['-version'])
    return true
  }
  catch {
    return false
  }
}

async function openVideoPage(
  videoBrowser: Browser,
  hubUrl: string,
  adminToken: string,
  theme: 'light' | 'dark',
): Promise<{ ctx: BrowserContext, page: Page }> {
  return openSiteMediaPage(videoBrowser, hubUrl, adminToken, {
    theme,
    viewport: CLIP_VIEWPORT,
  })
}

/** Show the agent arranging and editing a Browser tab, then receiving a pick. */
export async function captureBrowserTabClip(
  videoBrowser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: FixtureRepos,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    throw new Error('The Browser tab clip requires ffmpeg on PATH.')

  console.log('Capturing Browser tab workflow clips (light & dark) ...')
  for (const theme of ['light', 'dark'] as const) {
    const outputs = clipOutputs('browser-tab-workflow', theme)
    await recordThemeTake('browser-tab-workflow', theme, async ({ slowdown, workSuffix }) => {
      const workDir = join(runDir, `clip-browser-${theme}${workSuffix}`)
      await withBrowserTabScene(videoBrowser, server, repos.billingWebRepo, { theme, viewport: CLIP_VIEWPORT }, async ({ page, agentId, pageUrl, waitForOpenedTab }) => {
        const rightSidebar = page.getByTestId('sidebar-right')
        await rightSidebar.first().waitFor({ state: 'attached', timeout: 5_000 })
        const expandedRightSidebar = visibleOnly(rightSidebar).first()
        if (await expandedRightSidebar.isVisible())
          await page.keyboard.press(`${MOD_KEY}+Shift+BracketRight`)
        await expandedRightSidebar.waitFor({ state: 'hidden', timeout: 5_000 })
        const editor = composer(page)
        const input = editor.locator(':scope > :first-child')
        await input.click()
        const inputBox = await requireBox(input, 'agent composer')
        const recorder = await startClipRecording(page, outputs, theme, workDir, {
          settleMs: 250,
          // Below the right end of the composer, off the prompt that the clip types.
          initialPointer: {
            x: inputBox.x + inputBox.width - 60,
            y: inputBox.y + inputBox.height + 26,
          },
          slowdown,
        })
        const click = (locator: Locator) => recorder.clickLocator(locator, 500)
        await recorder.wait(450)
        // Close in on the composer, so the prompt is readable while it is typed. The prompt states
        // the address without its scheme, as a person types it. The agent opens it as an http URL.
        const agentTile = page.getByTestId('tile').first()
        const agentBox = await requireBox(agentTile, 'agent tile')
        const editorBox = await requireBox(editor, 'agent composer')
        await recorder.zoomToRect(
          {
            x: agentBox.x,
            y: Math.max(agentBox.y, editorBox.y - 140),
            width: agentBox.width,
            height: editorBox.height + 180,
          },
          {
            padding: 16,
            maxZoom: 1.6,
            transitionMs: 550,
            settleMs: 150,
          },
        )
        await recorder.pressSequentially(editor, BROWSER_WORKFLOW_TURN.prompt(pageUrl.replace(/^https?:\/\//, '')), 18)
        await recorder.wait(600)
        await page.keyboard.press(`${MOD_KEY}+Enter`)
        await recorder.wait(250)
        await recorder.zoomOut({ transitionMs: 600, settleMs: 0 })

        // The agent splits its tile and opens the page in the new tile. Chromium's start on the Worker is
        // the one long wait, so the clip shortens it.
        const { pane } = await recorder.shortenWait(1500, async () => {
          const tiles = page.getByTestId('tile')
          await waitFor('the agent splits the workspace', async () => (await tiles.count()) === 2, 20_000)
          await tiles.nth(1).getByTestId('browser-pane').waitFor({ state: 'visible', timeout: 15_000 })
          const opened = await waitForOpenedTab()
          await waitForBrowserPaneFrame(opened.pane)
          if (await expandedRightSidebar.isVisible())
            throw new Error('The Files sidebar reopened after the agent split the tile.')
          await waitFor('the agent controls the browser in the right tile', async () => {
            return (await opened.pane.getByTestId('browser-control-banner').getAttribute('data-controller')) === 'agent'
          }, 15_000)
          return opened
        })

        // Close in on the form while the agent changes the billing email, and stay until it reports.
        const viewport = await requireBox(pane.getByTestId('browser-viewport'), 'Browser tab viewport')
        await recorder.zoomToRect(
          {
            x: viewport.x,
            y: viewport.y,
            width: viewport.width,
            height: viewport.height * 0.55,
          },
          {
            padding: 12,
            maxZoom: 1.7,
            transitionMs: 650,
            settleMs: 0,
          },
        )
        const editReply = assistantBubbles(page).filter({ hasText: BROWSER_WORKFLOW_TURN.marker }).last()
        await editReply.waitFor({ state: 'visible', timeout: 30_000 })
        await recorder.wait(700)
        await recorder.zoomOut({ transitionMs: 600, settleMs: 900 })

        await switchBrowserController(pane, 'user', click)
        await recorder.shortenWait(800, () => waitForFittedBrowserPage(pane))
        await recorder.wait(500)

        const picker = pane.getByTestId('browser-pick')
        await click(picker)
        const save = await recorder.shortenWait(800, async () => {
          await waitFor('the element picker is on', async () => (await picker.getAttribute('aria-pressed')) === 'true', 10_000)
          return browserSaveButtonPoint(pane)
        })
        await recorder.movePointer(save.x, save.y, 18, 900)
        await recorder.wait(950)
        await page.mouse.down()
        await page.mouse.up()
        const popover = await recorder.shortenWait(900, async () => {
          const picked = await waitForSaveButtonPick(pane)
          await waitFor('the element picker is off', async () => (await picker.getAttribute('aria-pressed')) === 'false', 10_000)
          return picked
        })
        await recorder.wait(750)
        await chooseBrowserPickOwner(page, popover, agentId, click)
        const note = popover.getByTestId('browser-pick-note')
        await click(note)
        await recorder.pressSequentially(note, BROWSER_PICK_TURN.note, 28)
        await recorder.wait(1000)

        const send = popover.getByTestId('browser-pick-send')
        await waitFor('the pick can be sent', () => locatorIsEnabledQuick(send), 10_000)
        await click(send)
        await popover.waitFor({ state: 'hidden', timeout: 10_000 })
        await waitFor('Send returns focus to the agent composer', () => editor.evaluate(element => element.contains(element.ownerDocument.activeElement)), 10_000)
        // Show the message that Send wrote into the conversation. The agent answers after this hold.
        await recorder.wait(BROWSER_PICK_SENT_HOLD_MS)
        await recorder.shortenWait(2000, async () => {
          const thinking = page.getByTestId('thinking-indicator').filter({ visible: true })
          await waitFor('the model reports thinking tokens', async () => {
            const counts = await thinking.locator('[data-animated-count] > :first-child').allTextContents()
            return counts.some(count => /\btokens?$/.test(count.trim()))
          }, 10_000)
          const reply = assistantBubbles(page).filter({ hasText: BROWSER_PICK_TURN.marker }).last()
          await reply.waitFor({ state: 'visible', timeout: 30_000 })
          await thinking.waitFor({ state: 'hidden', timeout: 30_000 })
        })
        await recorder.captureFrame()
        // The last second blends into the first frame.
        await recorder.wait(2250)
        await finishClipRecording(recorder, outputs)
      })
    })
  }
}

/**
 * Hide the right sidebar, so that three chat panes have room at 1280x800. The sidebar renders after
 * the tiles, so the helper waits for its Files section first: a check before that render finds no
 * sidebar and leaves it open.
 */
async function hideRightSidebar(page: Page): Promise<void> {
  const filesHeader = page.locator('[data-testid="section-header-files"]:visible').first()
  await filesHeader.waitFor({ state: 'visible', timeout: 15_000 })
  await page.keyboard.press(`${MOD_KEY}+Shift+BracketRight`)
  await filesHeader.waitFor({ state: 'hidden', timeout: 5_000 })
}

/** The branches of the team clip's workers. */
const TEAM_BRANCHES = TEAM_WORKERS.map(worker => worker.branch)

/**
 * Widen the left sidebar by `px`, as a user does by dragging its border. A clip whose sidebar nests
 * child tabs under a worktree needs the room for their titles. Each clip opens a new browser context,
 * whose storage keeps the width, so no other capture inherits it.
 */
async function widenLeftSidebar(page: Page, px: number): Promise<void> {
  const sidebar = page.getByTestId('sidebar-left').filter({ visible: true }).first()
  const before = await requireBox(sidebar, 'left sidebar')
  const handle = page.getByTestId('resize-handle').first()
  const box = await requireBox(handle, 'left sidebar resize handle')
  const x = box.x + box.width / 2
  const y = box.y + box.height / 2
  await page.mouse.move(x, y)
  await page.mouse.down()
  await page.mouse.move(x + px, y, { steps: 8 })
  await page.mouse.up()
  await waitFor('the left sidebar is wider', async () => (await requireBox(sidebar, 'left sidebar')).width >= before.width + px - 4, 5_000)
}

/** The tile that shows the tab with this title. */
function tileWithTab(tiles: Locator, title: string): Locator {
  return tiles.filter({
    has: tiles.page().locator('[data-testid="tab"]', { hasText: title }),
  }).first()
}

/**
 * Remove the worktrees and the branches that a take of a clip created, so that the next take can
 * create them again: the Worker refuses a worktree directory that exists. A missing worktree or
 * branch is the normal state before the first take.
 */
async function removeFixtureWorktrees(repos: FixtureRepos, branches: readonly string[]): Promise<void> {
  for (const branch of branches) {
    await execFileAsync('git', [
      '-C',
      repos.paymentsMain,
      'worktree',
      'remove',
      '--force',
      teamWorktreePath(repos, branch),
    ]).catch(() => {})
    await execFileAsync('git', [
      '-C',
      repos.paymentsMain,
      'branch',
      '-D',
      branch,
    ]).catch(() => {})
  }
  await execFileAsync('git', [
    '-C',
    repos.paymentsMain,
    'worktree',
    'prune',
  ])
  const { stdout } = await execFileAsync('git', [
    '-C',
    repos.paymentsMain,
    'worktree',
    'list',
    '--porcelain',
  ])
  for (const branch of branches) {
    if (stdout.includes(teamWorktreePath(repos, branch)))
      throw new Error(`The clip could not remove the worktree of ${branch}.`)
  }
}

/** The text that a pane shows when a tool call or a model request failed. */
const FAILED_TOOL_TEXTS = ['Error (exit', 'API Error'] as const

/**
 * The failure that a pane shows, with the text around it, or undefined when no pane shows one. It also
 * saves a screenshot to `failed-tool.png` in `workDir`. A clip fails on such a pane, so that a scripted
 * answer never describes a result that the pane contradicts.
 */
async function findFailedTool(p: Page, workDir: string): Promise<string | undefined> {
  // The panes of the tiles, or the one pane of the narrow layout of a phone.
  for (const tileText of await p.locator('[data-testid="tile"], [data-testid="mobile-swipe-band"]').allTextContents()) {
    const failed = FAILED_TOOL_TEXTS.find(marker => tileText.includes(marker))
    if (failed === undefined)
      continue
    const at = tileText.indexOf(failed)
    await p.screenshot({
      path: join(workDir, 'failed-tool.png'),
    })
    return `A pane shows ${JSON.stringify(failed)}: ${JSON.stringify(tileText.slice(Math.max(0, at - 600), at + 600))}`
  }
  return undefined
}

/**
 * Wait until a tile shows `text` and its agent is idle (see `tileAnswered`), and fail at once when a
 * pane shows a failed tool call. waitFor retries a check that throws, so the check records the failure
 * and ends the wait, and this function throws it.
 */
async function waitForAnswerWithoutFailedTool(p: Page, tile: Locator, text: string, workDir: string, timeoutMs: number): Promise<void> {
  let failure: string | undefined
  await waitFor(`tile shows ${JSON.stringify(text)} with no failed tool call`, async () => {
    failure = await findFailedTool(p, workDir)
    return failure !== undefined || await tileAnswered(tile, text)
  }, timeoutMs, 250)
  if (failure !== undefined)
    throw new Error(failure)
}

/**
 * The team clip: one lead agent, Claude Code, starts Codex, Antigravity, and Claude Code as its child
 * tabs, each in a new tile and a new worktree, the last one on the second Worker. The lead waits for
 * them and reports.
 *
 * Every step runs for real. The lead runs `leapmux tile make-grid` and `leapmux agent open` in its shell,
 * so the grid forms and the agents start as the script runs. Each worker edits one file in its own
 * worktree and builds the module there. The clip fails when a tool call fails, so the scripted
 * reports never describe a result that the panes contradict. Every agent runs with the Bypass preset.
 */
export async function captureAgentTeamClip(
  videoBrowser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: FixtureRepos,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  const { hubUrl, adminToken, workerId } = server
  const reason = 'documentation agent team clip'

  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('agent-team', theme, async ({ slowdown, workSuffix }) => {
      await removeFixtureWorktrees(repos, TEAM_BRANCHES)
      // A new workspace for each theme, so that both recordings start from the same transcript.
      const wsTeam = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout hardening')
      const workDir = join(runDir, `clip-team-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        await openAgentViaAPI(server, wsTeam, deliberateWorkingDir(repos.paymentsMain, reason), {
          ...agentOpenOptions(AgentProvider.CLAUDE_CODE),
          permissionPreset: PermissionPresetKind.BYPASS,
          title: TEAM_LEAD.title,
        })
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const wsRow = p.locator(`[data-testid="workspace-item-${wsTeam}"]:visible`).first()
        await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await wsRow.getAttribute('data-active') !== 'true')
          await wsRow.getByTestId('workspace-title').click()
        const tiles = p.locator('[data-testid="tile"]')
        await tiles.first().waitFor({ state: 'visible', timeout: 20_000 })
        await hideRightSidebar(p)
        await widenLeftSidebar(p, 90)
        await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsTeam, 1, 45_000)

        // An earlier turn, so that frame 0 shows the issues that the prompt refers to.
        const leadTile = tileWithTab(tiles, TEAM_LEAD.title)
        await sendToTile(p, leadTile, TEAM_LEAD.earlier.prompt)
        await waitForTileAnswer(leadTile, TEAM_LEAD.earlier.marker)
        const detachedPanes = p.getByRole('button', { name: 'Scroll to Bottom' })
        await waitFor('the lead pane follows its first answer', async () => await detachedPanes.count() === 0)
        await activeTab(leadTile).click()
        const editor = composer(p)
        await editor.click()

        const outputs = clipOutputs('agent-team', theme)
        const recorder = await startClipRecording(p, outputs, theme, workDir, {
          settleMs: 450,
          // Below the right end of the composer, off the prompt that the clip types.
          initialPointer: async () => {
            const box = await requireBox(editor, 'lead composer')
            return { x: box.x + box.width - 40, y: box.y + box.height + 26 }
          },
          slowdown,
        })
        await recorder.wait(900)
        // Close in on the composer, so the prompt is readable while it is typed.
        const leadBox = await requireBox(leadTile, 'lead tile')
        const editorBox = await requireBox(editor, 'lead composer')
        await recorder.zoomToRect(
          {
            x: leadBox.x,
            y: Math.max(leadBox.y, editorBox.y - 150),
            width: leadBox.width,
            height: editorBox.height + 190,
          },
          {
            padding: 16,
            maxZoom: 1.6,
            transitionMs: 550,
            settleMs: 150,
          },
        )
        await recorder.typeText(TEAM_LEAD.prompt, 24)
        await recorder.wait(500)
        await p.keyboard.press(`${MOD_KEY}+Enter`)
        await recorder.wait(300)
        await recorder.zoomOut({ transitionMs: 600, settleMs: 0 })

        // The three agents join the sidebar as child tabs of the lead. They appear without a click, so
        // an outline points the viewer at them.
        const childRows = p.locator(`[data-testid="workspace-children-${wsTeam}"] [data-parent-tab-id]:visible`)
        await waitFor('three child tabs under the lead in the sidebar', async () => await childRows.count() === TEAM_WORKERS.length, 60_000, 150)
        const childBoxes = await Promise.all(Array.from({ length: TEAM_WORKERS.length }, (_, index) => requireBox(childRows.nth(index), `child tab row ${index}`)))
        await recorder.highlightRect(childBoxes.reduce((union, box) => unionRects(union, box)), { holdMs: 2000 })

        // The lead splits its tile three times and starts one agent in each new tile. Each worker
        // then works in its own worktree while the lead waits, and the lead reports last. waitFor
        // retries a check that throws, so the check records a failure and returns.
        const question = p.getByTestId('control-allow-btn').filter({ visible: true })
        let failure: string | undefined
        await waitFor('every agent of the team finished and the lead reported', async () => {
          if (await question.count() > 0) {
            failure = 'An agent of the team clip asked a permission question.'
            return true
          }
          failure = await findFailedTool(p, workDir)
          if (failure !== undefined)
            return true
          if (await tiles.count() !== 1 + TEAM_WORKERS.length)
            return false
          for (const worker of TEAM_WORKERS) {
            if (!await tileAnswered(tileWithTab(tiles, worker.title), worker.marker))
              return false
          }
          return await tileAnswered(leadTile, TEAM_LEAD.marker) && await detachedPanes.count() === 0
        }, 300_000, 250)
        if (failure !== undefined)
          throw new Error(failure)

        // Close in on the report of the lead, and end there: the loop crossfade blends this view into frame 0.
        await recorder.zoomToLocator(leadTile, {
          padding: 12,
          maxZoom: 1.7,
          transitionMs: 800,
          settleMs: 3000,
        })
        if (await detachedPanes.count() > 0)
          throw new Error('A pane of the agent-team clip left the bottom of its conversation while its agent answered.')

        await finishClipRecording(recorder, outputs)
        await p.close()
      }
      finally {
        await ctx.close()
        await deleteWorkspaceViaAPI(hubUrl, adminToken, wsTeam)
        await removeFixtureWorktrees(repos, TEAM_BRANCHES)
      }
    })
  }
}

/**
 * The review clip: the reviewer reads an agent's diff beside its chat, selects the line that is wrong,
 * and quotes it into the agent's composer with a note. The agent fixes the line and builds the module,
 * and the diff follows the file.
 *
 * The agent works in a new worktree in a workspace of its own, with the Bypass preset. Its earlier turn
 * runs before the recording starts, so frame 0 shows the change under review.
 */
export async function captureReviewFixClip(
  videoBrowser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: FixtureRepos,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  const { hubUrl, adminToken, workerId } = server
  const worktree = reviewWorktreePath(repos)
  const filePath = join(worktree, REVIEW_CLIP.file)

  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('review-and-fix', theme, async ({ slowdown, workSuffix }) => {
      await removeFixtureWorktrees(repos, [REVIEW_CLIP.branch])
      await execFileAsync('git', [
        '-C',
        repos.paymentsMain,
        'worktree',
        'add',
        '-q',
        '-b',
        REVIEW_CLIP.branch,
        worktree,
      ])
      const wsReview = await createWorkspaceViaAPI(hubUrl, adminToken, REVIEW_CLIP.workspaceTitle)
      const workDir = join(runDir, `clip-review-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        await openAgentViaAPI(server, wsReview, deliberateWorkingDir(worktree, 'documentation review clip'), {
          ...agentOpenOptions(AgentProvider.CLAUDE_CODE),
          permissionPreset: PermissionPresetKind.BYPASS,
          title: REVIEW_CLIP.agentTitle,
        })
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const wsRow = p.locator(`[data-testid="workspace-item-${wsReview}"]:visible`).first()
        await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await wsRow.getAttribute('data-active') !== 'true')
          await wsRow.getByTestId('workspace-title').click()
        const tiles = p.locator('[data-testid="tile"]')
        const agentTile = tiles.first()
        await agentTile.waitFor({ state: 'visible', timeout: 20_000 })
        await hideRightSidebar(p)
        await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsReview, 1, 45_000)

        // The earlier turn writes the change under review.
        await sendToTile(p, agentTile, REVIEW_CLIP.earlier.prompt)
        await waitForAnswerWithoutFailedTool(p, agentTile, REVIEW_CLIP.earlier.marker, workDir, 60_000)

        // Show the diff of the file beside the chat. The Hub accepts a tab for the new tile only after the
        // split reaches it, so the tab waits for the saved layout.
        const splitSaved = waitForLayoutSaved(p)
        await agentTile.locator('[data-testid="split-vertical"]:visible').first().click()
        const diffTile = tiles.nth(1)
        await diffTile.waitFor({ state: 'visible', timeout: 15_000 })
        await splitSaved
        const channel = await getTestChannel(hubUrl, adminToken)
        await openFileTabInTile(channel, workerId, wsReview, await requireTileId(diffTile, 'diff tile'), worktree, filePath, {
          fileViewMode: TabFileViewMode.UNIFIED_DIFF,
          fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING,
        })
        const diffLine = (text: string) => diffTile.locator('diffs-container [data-line]:visible').filter({ hasText: text }).first()
        const lineNumber = (line: number) => diffTile.locator(`diffs-container [data-column-number="${line}"]`).filter({ visible: true }).first()
        const firstNumber = lineNumber(REVIEW_CLIP.quoted.firstLine)
        const lastNumber = lineNumber(REVIEW_CLIP.quoted.lastLine)
        await lastNumber.waitFor({ state: 'visible', timeout: 20_000 })
        // The quote goes to the agent that had the focus last.
        await activeTab(agentTile).click()
        const detachedPanes = p.getByRole('button', { name: 'Scroll to Bottom' })
        await waitFor('the agent pane follows its answer', async () => await detachedPanes.count() === 0)

        const outputs = clipOutputs('review-and-fix', theme)
        const recorder = await startClipRecording(p, outputs, theme, workDir, {
          settleMs: 450,
          // In the empty part of the diff, to the right of the lines that the clip selects.
          initialPointer: async () => {
            const box = await requireBox(diffTile, 'diff tile')
            const line = await requireBox(lastNumber, 'last quoted line number')
            return { x: box.x + box.width * 0.9, y: line.y + line.height / 2 + 36 }
          },
          slowdown,
        })
        await recorder.wait(1200)

        // Close in on the diff, around the lines that check the signature.
        const diffBox = await requireBox(diffTile, 'diff tile')
        const [firstBox, lastBox] = await Promise.all([
          requireBox(firstNumber, 'first quoted line number'),
          requireBox(lastNumber, 'last quoted line number'),
        ])
        const diffFocus = {
          x: diffBox.x,
          y: Math.max(diffBox.y, firstBox.y - 130),
          width: diffBox.width,
          height: 300,
        }
        await recorder.zoomToRect(diffFocus, {
          padding: 16,
          maxZoom: 1.8,
          transitionMs: 650,
          settleMs: 700,
        })

        // Drag down the line numbers of the check, and quote the lines into the composer of the agent. The
        // toolbar shows where the drag ends.
        await recorder.selectByDrag(firstBox.x + firstBox.width / 2, firstBox.y + firstBox.height / 2, lastBox.x + lastBox.width / 2, lastBox.y + lastBox.height / 2, 900)
        const quoteButton = p.getByTestId('quote-selection-button')
        await quoteButton.waitFor({ state: 'visible', timeout: 5_000 })
        await recorder.wait(500)
        await recorder.clickLocator(quoteButton, 320)
        const editor = composer(p)
        await waitFor('the quote reaches the composer', async () => (await editor.textContent() ?? '').includes(`From @${REVIEW_CLIP.file}`), 10_000)
        // The note refers to the comparison on the last line, so the quote must hold every dragged line.
        const quoted = (await editor.textContent() ?? '').replace(/\s+/g, ' ')
        const missing = REVIEW_CLIP.quoted.lines.filter(line => !quoted.includes(line.trim()))
        if (missing.length > 0)
          throw new Error(`The quote misses ${JSON.stringify(missing)}: ${JSON.stringify(quoted)}`)

        // Write the note under the quote, and send it.
        const agentBox = await requireBox(agentTile, 'agent tile')
        const editorBox = await requireBox(editor, 'composer')
        await recorder.zoomToRect(
          unionRects(editorBox, {
            x: agentBox.x,
            y: Math.max(agentBox.y, editorBox.y - 120),
            width: agentBox.width,
            height: 120,
          }),
          {
            padding: 16,
            maxZoom: 1.7,
            transitionMs: 650,
            settleMs: 400,
          },
        )
        await recorder.typeText(REVIEW_CLIP.note, 32)
        await recorder.wait(450)
        await p.keyboard.press(`${MOD_KEY}+Enter`)
        await recorder.wait(300)

        // Follow the agent while it edits the line and builds the module.
        await recorder.zoomToLocator(agentTile, {
          padding: 8,
          maxZoom: 1.45,
          transitionMs: 650,
          settleMs: 0,
        })
        await waitForAnswerWithoutFailedTool(p, agentTile, REVIEW_CLIP.fix.marker, workDir, 120_000)
        await waitFor('the agent pane follows its answer', async () => await detachedPanes.count() === 0)
        await recorder.wait(1600)

        // The diff follows the file: the line now compares in constant time. An outline points at the
        // changed lines, and the clip ends on them: the loop crossfade blends this view into frame 0.
        const changedLines = REVIEW_CLIP.fix.after.split('\n').map(line => diffLine(line.trim()))
        await changedLines.at(-1)!.waitFor({ state: 'visible', timeout: 15_000 })
        const changedBoxes = await Promise.all(changedLines.map((line, index) => requireBox(line, `changed diff line ${index}`)))
        const changed = changedBoxes.reduce((union, box) => unionRects(union, box))
        await recorder.zoomToRect(
          {
            x: diffBox.x,
            y: Math.max(diffBox.y, changed.y - 140),
            width: diffBox.width,
            height: 300,
          },
          {
            padding: 16,
            maxZoom: 1.8,
            transitionMs: 700,
            settleMs: 300,
          },
        )
        await recorder.highlightRect(changed, { holdMs: 2200, padding: 4 })
        await recorder.wait(700)

        await finishClipRecording(recorder, outputs)
        await p.close()
      }
      finally {
        await ctx.close()
        await deleteWorkspaceViaAPI(hubUrl, adminToken, wsReview)
        await removeFixtureWorktrees(repos, [REVIEW_CLIP.branch])
      }
    })
  }
}

/** The branch of the tiling clip's worktree. It holds the jitter change and its tests, uncommitted. */
const TILING_BRANCH = 'tiling-layout'

/**
 * The command that the tiling clip runs in the Quake terminal. `-count=1`, so each take runs the tests
 * instead of printing the cached result of an earlier take.
 */
const TILING_QUAKE_COMMAND = 'go test -count=1 -v ./internal/retry/'

/**
 * Drag `tab` onto the tab bar of `targetTile`, which moves the tab into that tile. A tab drag starts
 * only after the pointer moves 10 px (GuardedPointerSensor), so the drag passes that distance first,
 * and the recorder measures the smoothness of the glide after it.
 */
async function dragTabToTile(recorder: SiteVideoRecorder, p: Page, tab: Locator, targetTile: Locator): Promise<void> {
  const tabBox = await requireBox(tab, 'dragged tab')
  const barBox = await requireBox(targetTile.locator('[data-testid="tab-bar"]:visible').first(), 'target tab bar')
  const startX = tabBox.x + tabBox.width / 2
  const startY = tabBox.y + tabBox.height / 2
  const dropX = barBox.x + Math.min(90, barBox.width / 3)
  const dropY = barBox.y + barBox.height / 2
  const saved = waitForLayoutSaved(p)
  await recorder.movePointer(startX, startY, 12, 280)
  await recorder.wait(180)
  await p.mouse.down()
  await recorder.movePointer(startX + 16, startY + 6, 8, 160)
  await recorder.markMotionWindow('drag-tab', async () => {
    await recorder.movePointer(dropX, dropY, 24, 620)
  })
  await recorder.wait(260)
  await p.mouse.up()
  await saved
}

/** The gap between the floating window and the bottom-right corner of the page, after the tiling clip moves it. */
const TILING_WINDOW_MARGIN_PX = 48

/**
 * The text of a terminal. The `__getTerminalTextById` hook reads the terminal's buffer, which holds
 * the text whatever renders it. The rows of the DOM renderer are the fallback for a page without it.
 */
async function readTerminalText(p: Page, termId: string): Promise<string> {
  return await p.evaluate((id) => {
    const win = window as unknown as { __getTerminalTextById?: (terminalId: string) => string }
    if (typeof win.__getTerminalTextById === 'function')
      return win.__getTerminalTextById(id)
    return document.querySelector(`[data-terminal-id="${id}"] .xterm-rows`)?.textContent ?? ''
  }, termId)
}

/**
 * The tiling clip: one tile with an agent and three files becomes a split with a nested split, by
 * the split buttons and by tab drags. The agent then floats above the tiles, translucent, and docks
 * again. Last, the Quake terminal drops down over the workspace and runs the tests.
 *
 * The agent works in a new worktree in a workspace of its own, with the Bypass preset.
 */
export async function captureTilingFloatingClip(
  videoBrowser: Browser,
  hubUrl: string,
  adminToken: string,
  workerId: string,
  repos: FixtureRepos,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  const server = { hubUrl, adminToken, workerId }
  const worktree = teamWorktreePath(repos, TILING_BRANCH)
  const channel = await getTestChannel(hubUrl, adminToken)
  const files = {
    backoff: {
      path: join(worktree, 'internal/retry/backoff.go'),
      name: 'backoff.go',
    },
    test: {
      path: join(worktree, 'internal/retry/backoff_test.go'),
      name: 'backoff_test.go',
    },
    readme: {
      path: join(worktree, 'README.md'),
      name: 'README.md',
    },
  }

  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('tiling-floating-layout', theme, async ({ slowdown, workSuffix }) => {
      await removeFixtureWorktrees(repos, [TILING_BRANCH])
      await execFileAsync('git', [
        '-C',
        repos.paymentsMain,
        'worktree',
        'add',
        '-q',
        '-b',
        TILING_BRANCH,
        worktree,
      ])
      writeFileSync(files.backoff.path, BACKOFF_AFTER)
      writeFileSync(files.test.path, BACKOFF_TEST)
      // A new workspace for each theme, so that both recordings start from the same layout.
      const wsTiling = await createWorkspaceViaAPI(hubUrl, adminToken, 'Tiling & floating')
      const workDir = join(runDir, `clip-tiling-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        const agentTabId = await openAgentViaAPI(server, wsTiling, deliberateWorkingDir(worktree, 'documentation tiling and floating clip'), {
          ...agentOpenOptions(AgentProvider.CLAUDE_CODE),
          permissionPreset: PermissionPresetKind.BYPASS,
          title: 'Retry jitter',
        })
        await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsTiling, 1, 30_000)
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const wsRow = p.locator(`[data-testid="workspace-item-${wsTiling}"]:visible`).first()
        await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await wsRow.getAttribute('data-active') !== 'true')
          await wsRow.getByTestId('workspace-title').click()
        const agentTab = p.locator(`[data-testid="tab"]${tabIdSelector(agentTabId)}:visible`).first()
        await agentTab.waitFor({ state: 'visible', timeout: 20_000 })
        await hideRightSidebar(p)

        // One turn, so the agent tab shows a real conversation.
        const tiles = p.locator('[data-testid="tile"]')
        const firstTile = tiles.first()
        await sendToTile(p, firstTile, 'Summarize the retry backoff jitter update')
        await waitForTileAnswer(firstTile, 'full-jitter exponential backoff', 25_000)

        // The three files open beside the agent, in its tile.
        const firstTileId = await requireTileId(firstTile, 'first tile')
        await openFileTabInTile(channel, workerId, wsTiling, firstTileId, worktree, files.backoff.path, {
          fileViewMode: TabFileViewMode.UNIFIED_DIFF,
          fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING,
        })
        await openFileTabInTile(channel, workerId, wsTiling, firstTileId, worktree, files.test.path, { fileViewMode: TabFileViewMode.WORKING })
        await openFileTabInTile(channel, workerId, wsTiling, firstTileId, worktree, files.readme.path, { fileViewMode: TabFileViewMode.WORKING })
        const fileTab = (name: string) => p.locator('[data-testid="tab"]:visible').filter({ hasText: name }).first()
        for (const file of Object.values(files))
          await fileTab(file.name).waitFor({ state: 'visible', timeout: 15_000 })
        await agentTab.click()

        // The Quake terminal of the clip runs in this worktree. Start its shell now, so the clip shows a
        // shell that is ready, with the prompt of the demo.
        const quake = await openQuakeTerminal(p)
        await sendTerminalLine(p, quake, `${demoPromptCommand(TILING_BRANCH)} && clear`)
        await waitFor('the quake shell shows the demo prompt only', async () => {
          const text = await quake.locator('.xterm-rows').textContent() ?? ''
          return text.includes(`(${TILING_BRANCH})`) && !text.includes('LM_QUAKE_READY')
        }, 10_000)
        await closeQuakeTerminal(p)
        await agentTab.click()

        const outputs = clipOutputs('tiling-floating-layout', theme)
        const splitVerticalBtn = firstTile.locator('[data-testid="split-vertical"]:visible').first()
        const splitBtnBox = await requireBox(splitVerticalBtn, 'split-vertical button')
        const recorder = await startClipRecording(p, outputs, theme, workDir, {
          settleMs: 450,
          // Below the split buttons, so the first click is a short move, and off the chat text.
          initialPointer: { x: splitBtnBox.x - 40, y: splitBtnBox.y + 64 },
          slowdown,
        })
        await recorder.wait(1000)

        // Split the tile side by side, and drag backoff.go into the new tile.
        await recorder.zoomToRect(
          {
            x: Math.max(0, splitBtnBox.x - 180),
            y: Math.max(0, splitBtnBox.y - 20),
            width: 300,
            height: 240,
          },
          {
            padding: 40,
            maxZoom: 1.75,
            transitionMs: 550,
            settleMs: 400,
          },
        )
        const splitSaved = waitForLayoutSaved(p)
        await recorder.clickLocator(splitVerticalBtn)
        await waitFor('two side-by-side tiles', async () => await tiles.count() === 2, 10_000)
        await splitSaved
        await recorder.zoomOut({ transitionMs: 550, settleMs: 250 })
        const rightTile = tiles.nth(1)
        await dragTabToTile(recorder, p, fileTab(files.backoff.name), rightTile)
        await rightTile.locator('[data-testid="tab"]:visible').filter({ hasText: files.backoff.name }).first().waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(700)

        // Split the right tile into a top and a bottom tile, and drag the tests into the bottom one.
        const splitSaved2 = waitForLayoutSaved(p)
        await recorder.clickLocator(rightTile.locator('[data-testid="split-horizontal"]:visible').first())
        await waitFor('the right tile split in two', async () => await tiles.count() === 3, 10_000)
        await splitSaved2
        const bottomRightTile = tiles.nth(2)
        await dragTabToTile(recorder, p, fileTab(files.test.name), bottomRightTile)
        await bottomRightTile.locator('[data-testid="tab"]:visible').filter({ hasText: files.test.name }).first().waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(1000)

        // Pop the agent out into a floating window.
        const agentTile = tiles.filter({
          has: p.locator(`[data-testid="tab"]${tabIdSelector(agentTabId)}`),
        }).first()
        const popOutBtn = agentTile.locator('[data-testid="pop-out-button"]:visible').first()
        const popBtnBox = await requireBox(popOutBtn, 'agent tile pop-out button')
        await recorder.zoomToRect(
          {
            x: Math.max(0, popBtnBox.x - 160),
            y: Math.max(0, popBtnBox.y - 24),
            width: 280,
            height: 180,
          },
          {
            padding: 48,
            maxZoom: 1.7,
            transitionMs: 550,
            settleMs: 350,
          },
        )
        const popSaved = waitForLayoutSaved(p)
        await recorder.clickLocator(popOutBtn)
        const floatWin = p.locator('[data-testid="floating-window"]').first()
        await floatWin.waitFor({ state: 'visible', timeout: 10_000 })
        await popSaved
        await recorder.zoomOut({ transitionMs: 550, settleMs: 350 })

        // Drag the window into the bottom-right area, over the tiles, and then make it translucent: 7
        // wheel steps of 5% each over its title bar lower its opacity to 65%.
        const titleBar = floatWin.locator('[data-testid="floating-window-titlebar"]').first()
        const titleBox = await requireBox(titleBar, 'floating agent titlebar')
        const windowBox = await requireBox(floatWin, 'floating agent window')
        const moveX = CLIP_VIEWPORT.width - TILING_WINDOW_MARGIN_PX - (windowBox.x + windowBox.width)
        const moveY = CLIP_VIEWPORT.height - TILING_WINDOW_MARGIN_PX - (windowBox.y + windowBox.height)
        const moveSaved = waitForLayoutSaved(p)
        await recorder.drag(
          titleBox.x + titleBox.width / 2,
          titleBox.y + titleBox.height / 2,
          titleBox.x + titleBox.width / 2 + moveX,
          titleBox.y + titleBox.height / 2 + moveY,
          760,
        )
        await moveSaved
        await recorder.wait(350)
        const movedTitleBox = await requireBox(titleBar, 'moved floating agent titlebar')
        await recorder.movePointer(movedTitleBox.x + movedTitleBox.width / 2, movedTitleBox.y + movedTitleBox.height / 2, 12, 240)
        await recorder.wait(200)
        const opacitySaved = waitForLayoutSaved(p)
        await recorder.markMotionWindow('wheel-opacity', async () => {
          for (let i = 0; i < 7; i++) {
            await p.mouse.wheel(0, 120)
            await recorder.wait(140)
          }
        }, 140)
        await waitFor('floating window opacity lowered to about 65%', async () => {
          const opacity = await floatWin.evaluate(el => Number.parseFloat(getComputedStyle(el).opacity || '1'))
          return opacity <= 0.67 && opacity >= 0.58
        }, 10_000)
        await opacitySaved
        await recorder.wait(1300)

        // Dock the agent again: drag its tab into the tile that holds README.md. The floating window
        // closes when its last tab leaves.
        const floatingTab = floatWin.locator(`[data-testid="tab"]${tabIdSelector(agentTabId)}:visible`).first()
        const readmeTile = tiles.filter({
          has: p.locator('[data-testid="tab"]', { hasText: files.readme.name }),
        }).first()
        await dragTabToTile(recorder, p, floatingTab, readmeTile)
        await floatWin.waitFor({ state: 'hidden', timeout: 5_000 })
        await readmeTile.locator(`[data-testid="tab"]${tabIdSelector(agentTabId)}:visible`).waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(900)

        // Drop down the Quake terminal over the workspace, run the tests, and put it away.
        await p.keyboard.press('Control+Backquote')
        const quakePanel = p.locator('[data-testid="quake-panel"][data-quake-open="true"]').first()
        await quakePanel.waitFor({ state: 'visible', timeout: 5_000 })
        await recorder.wait(500)
        await recorder.typeText(TILING_QUAKE_COMMAND, 55)
        await recorder.wait(300)
        await p.keyboard.press('Enter')
        const quakeTermId = await quakePanel.locator('[data-terminal-id]').first().getAttribute('data-terminal-id')
        if (!quakeTermId)
          throw new Error('The Quake terminal has no terminal id.')
        let quakeText = ''
        try {
          await waitFor('the tests passed in the quake terminal', async () => {
            quakeText = await readTerminalText(p, quakeTermId)
            // No word boundary before `ok`: the buffer joins its lines with no separator, so the
            // line reads `PASSok  <module>/internal/retry  0.004s`.
            return /ok\s+\S*\/internal\/retry\s+[\d.]+s/.test(quakeText)
          }, 60_000, 150)
        }
        catch (err) {
          throw new Error(`The Quake terminal did not report passing tests (text=${JSON.stringify(quakeText.slice(-600))})`, { cause: err })
        }
        await recorder.wait(2200)
        await p.keyboard.press('Control+Backquote')
        await quakePanel.waitFor({ state: 'hidden', timeout: 5_000 })
        await recorder.wait(1200)

        await finishClipRecording(recorder, outputs)
        await p.close()
      }
      finally {
        await ctx.close()
        await deleteWorkspaceViaAPI(hubUrl, adminToken, wsTiling)
        await removeFixtureWorktrees(repos, [TILING_BRANCH])
      }
    })
  }
}

/** The viewport of the phone clip: the narrow layout of LeapMux in a phone browser. */
const PHONE_VIEWPORT = { width: 390, height: 844 } as const

/**
 * The phone clip: in a phone browser, the reviewer answers the question of an agent with two taps, and
 * the agent goes on to edit the code and build the module. The taps show as fingertips, not a cursor.
 *
 * The agent works in a new worktree in a workspace of its own, with the Bypass preset. It asks its
 * question before the recording starts, so frame 0 shows the agent waiting for an answer.
 */
export async function capturePhoneClip(
  videoBrowser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: FixtureRepos,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  const { hubUrl, adminToken, workerId } = server
  const worktree = phoneWorktreePath(repos)

  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('phone-agent', theme, async ({ slowdown, workSuffix }) => {
      await removeFixtureWorktrees(repos, [PHONE_CLIP.branch])
      await execFileAsync('git', [
        '-C',
        repos.paymentsMain,
        'worktree',
        'add',
        '-q',
        '-b',
        PHONE_CLIP.branch,
        worktree,
      ])
      const wsPhone = await createWorkspaceViaAPI(hubUrl, adminToken, PHONE_CLIP.workspaceTitle)
      const workDir = join(runDir, `clip-phone-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        await openAgentViaAPI(server, wsPhone, deliberateWorkingDir(worktree, 'documentation phone clip'), {
          ...agentOpenOptions(AgentProvider.CLAUDE_CODE),
          permissionPreset: PermissionPresetKind.BYPASS,
          title: PHONE_CLIP.agentTitle,
        })
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const wsRow = p.locator(`[data-testid="workspace-item-${wsPhone}"]:visible`).first()
        await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await wsRow.getAttribute('data-active') !== 'true')
          await wsRow.getByTestId('workspace-title').click()
        const tile = p.locator('[data-testid="tile"]').first()
        await tile.waitFor({ state: 'visible', timeout: 20_000 })
        await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsPhone, 1, 45_000)

        // The first turn asks the question. The phone then opens the same workspace in its narrow layout.
        await sendToTile(p, tile, PHONE_CLIP.prompt)
        const option = p.getByTestId(`question-option-${PHONE_CLIP.choice}`).filter({ visible: true }).first()
        await option.waitFor({ state: 'visible', timeout: 45_000 })
        await p.setViewportSize(PHONE_VIEWPORT)
        await option.waitFor({ state: 'visible', timeout: 15_000 })
        const detachedPanes = p.getByRole('button', { name: 'Scroll to Bottom' })
        await waitFor('the pane shows the question at its bottom', async () => await detachedPanes.count() === 0)

        const outputs = clipOutputs('phone-agent', theme)
        const recorder = await startClipRecording(p, outputs, theme, workDir, {
          settleMs: 500,
          slowdown,
          viewport: PHONE_VIEWPORT,
          pointerStyle: 'touch',
          initialPointer: { x: PHONE_VIEWPORT.width / 2, y: PHONE_VIEWPORT.height / 2 },
        })
        await recorder.wait(1800)
        await recorder.clickLocator(option)
        await recorder.wait(700)
        const submit = p.getByTestId('control-submit-btn').filter({ visible: true }).first()
        await waitFor('the answer can be submitted', () => locatorIsEnabledQuick(submit), 10_000)
        await recorder.clickLocator(submit)

        // The agent edits the backoff and builds the module, and the pane follows it. The narrow layout
        // shows the agent in its one pane, not in a tile.
        await waitForAnswerWithoutFailedTool(p, p.getByTestId('mobile-swipe-band'), PHONE_CLIP.marker, workDir, 90_000)
        // The answer ends with a Mermaid diagram, which renders after the text.
        await p.getByTestId('mobile-swipe-band').locator('[data-mermaid-block] svg').last().waitFor({ state: 'visible', timeout: 30_000 })
        await waitFor('the pane follows the answer', async () => await detachedPanes.count() === 0)
        await recorder.wait(3000)

        await finishClipRecording(recorder, outputs)
        await p.close()
      }
      finally {
        await ctx.close()
        await deleteWorkspaceViaAPI(hubUrl, adminToken, wsPhone)
        await removeFixtureWorktrees(repos, [PHONE_CLIP.branch])
      }
    })
  }
}

/** The ssh_config alias of the Linux machine in the remote-workers clip, which is also its hostname. */
const REMOTE_CLIP_HOST = 'ml-train'

/** The command that the remote-workers clip runs on the Linux machine. */
const REMOTE_CLIP_COMMAND = 'uname -sm && git status -sb'

/**
 * Connect a real Linux machine over SSH and run a command in a terminal on it.
 *
 * Each take starts a new container from the SSH host image (siteSshHost.ts), so LeapMux finds no LeapMux there.
 * It verifies the host key, uploads the Linux build, and starts the remote Worker, at the speed of the machine.
 */
export async function captureRemoteWorkersClip(
  videoBrowser: Browser,
  hubUrl: string,
  adminToken: string,
  gatewayWorkerId: string,
  wsMain: string,
  sshFiles: SshEnvironmentFiles,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return

  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('remote-workers-ssh', theme, async ({ slowdown, workSuffix }) => {
      let host: DockerSshHost | undefined
      let restoreSshEnvironment: (() => void) | undefined
      let opened: { ctx: BrowserContext, page: Page } | undefined
      let openedRemoteTermId: string | undefined
      await withCleanup(async () => {
        await removeSshHostsOnGateway(hubUrl, adminToken, gatewayWorkerId)
        host = await startDockerSshHost({ runDir, alias: REMOTE_CLIP_HOST, knownHostsPath: sshFiles.knownHostsPath })
        restoreSshEnvironment = useSshEnvironment(sshFiles, { sshConfig: host.sshConfig, workerBinary: LINUX_WORKER_BINARY })
        const workDir = join(runDir, `clip-workers-${theme}${workSuffix}`)
        opened = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
        const p = opened.page
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const mainRow = p.locator(`[data-testid="workspace-item-${wsMain}"]:visible`).first()
        await mainRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await mainRow.getAttribute('data-active') !== 'true')
          await mainRow.getByTestId('workspace-title').click()

        const workersHeader = p.locator('[data-testid="section-header-workers"]:visible').first()
        await workersHeader.waitFor({ state: 'visible', timeout: 15_000 })
        if (await workersHeader.evaluate(el => el.hasAttribute('data-closed')))
          await workersHeader.locator('> [role="button"]').click()
        const gpuRow = p.locator('[data-testid="worker-row"]:visible').filter({ hasText: 'gpu-devbox' }).first()
        await gpuRow.waitFor({ state: 'visible', timeout: 20_000 })

        const outputs = clipOutputs('remote-workers-ssh', theme)
        // Start the pointer inside the left sidebar above Workers so its first move never sweeps
        // across Tile 0's scroll rail at viewport center (which would flash the Hover Lens).
        const recorder = await startClipRecording(p, outputs, theme, workDir, {
          settleMs: 300,
          initialPointer: { x: 140, y: 520 },
          slowdown,
        })
        // Beat 1: The workspace, with the outbound gpu-devbox and Local online.
        await recorder.wait(1000)

        // Beat 2: Zoom onto the Workers section, then open Connect SSH Host.
        const gpuBox = await requireBox(gpuRow, 'gpu-devbox row')
        const workersRect = {
          x: 0,
          y: Math.max(0, gpuBox.y - 110),
          width: Math.max(360, gpuBox.width + 140),
          height: 300,
        }
        await recorder.zoomToRect(workersRect, {
          padding: 32,
          maxZoom: 1.7,
          transitionMs: 550,
          settleMs: 650,
        })
        await recorder.clickLocator(p.locator('[data-testid="sidebar-connect-ssh"]:visible').first(), 320)

        // Beat 3: Pick the host that ~/.ssh/config lists, and connect.
        const sshDialog = p.locator('[data-testid="ssh-host-dialog"]').first()
        await sshDialog.waitFor({ state: 'visible', timeout: 10_000 })
        const hostAlias = sshDialog.locator(`[data-testid="ssh-config-host-${REMOTE_CLIP_HOST}"]`).first()
        await hostAlias.waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.wait(350)
        const sshDialogBox = await requireBox(sshDialog, 'connect SSH host dialog')
        await recorder.zoomToRect(sshDialogBox, {
          padding: 24,
          maxZoom: 1.38,
          transitionMs: 550,
          settleMs: 800,
        })
        await recorder.clickLocator(hostAlias, 320)
        await recorder.wait(800)
        await recorder.clickLocator(sshDialog.locator('[data-testid="ssh-host-save-connect"]'), 320)

        // Beat 4: The machine's host key is new, so LeapMux asks to verify its fingerprint first. The
        // camera already frames the dialog, which the key dialog covers, so it stays where it is.
        const keyDialog = p.locator('[data-testid="ssh-host-key-dialog"]').first()
        await keyDialog.waitFor({ state: 'visible', timeout: 20_000 })
        await keyDialog.locator('[data-testid="ssh-host-key-fingerprint"]').waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(2000)
        await recorder.clickLocator(keyDialog.locator('[data-testid="ssh-host-key-trust"]'), 320)

        // Beat 5: Follow the progress of the upload and the start of the remote Worker until the dialog closes.
        await keyDialog.waitFor({ state: 'hidden', timeout: 10_000 })
        const progressDialogBox = await sshDialog.boundingBox()
        await recorder.zoomToRect(progressDialogBox ?? sshDialogBox, {
          padding: 36,
          maxZoom: 1.32,
          transitionMs: 420,
          settleMs: 0,
        })
        await sshDialog.waitFor({ state: 'hidden', timeout: 60_000 })
        await recorder.wait(350)

        // Beat 6: ml-train joins the Workers section with its SSH badge, beside gpu-devbox. It appears
        // without a click, so an outline points the viewer at it.
        const hostRow = p.locator('[data-testid="worker-row"][data-ssh-host-id]:visible').filter({ hasText: REMOTE_CLIP_HOST }).first()
        await hostRow.waitFor({ state: 'visible', timeout: 25_000 })
        await hostRow.locator('[data-testid="worker-ssh-badge"]').waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.zoomToRect(workersRect, {
          padding: 28,
          maxZoom: 1.65,
          transitionMs: 550,
          settleMs: 300,
        })
        await recorder.highlightLocator(hostRow, { holdMs: 1900 })

        // Beat 7: Draft a terminal on ml-train in its checkout, with the command that it runs on start.
        // The Worker menu states the platform of each Worker.
        const firstTile = p.locator('[data-testid="tile"]').first()
        const tabMoreBtn = firstTile.locator(
          '[data-testid="tab-more-menu"]:visible, [data-testid="collapsed-new-tab-button"]:visible, [data-testid="collapsed-overflow-button"]:visible',
        ).first()
        await recorder.zoomOut({ transitionMs: 550, settleMs: 350 })
        await recorder.clickLocator(tabMoreBtn, 320)
        const newTermItem = p.getByRole('menuitem', { name: /New Terminal…/ }).first()
        await newTermItem.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(450)
        await recorder.clickLocator(newTermItem, 300)

        const launcher = p.locator('[data-testid="tab-launcher"]:visible')
        await launcher.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(300)
        const launcherBox = await requireBox(launcher, 'Terminal launcher')
        await recorder.zoomToRect(launcherBox, {
          padding: 24,
          maxZoom: 1.25,
          transitionMs: 550,
          settleMs: 450,
        })

        await recorder.clickLocator(launcher.getByTestId('worker-select-menu-trigger'), 320)
        const hostOption = launcher.getByTestId('worker-select-menu').getByRole('menuitemradio').filter({ hasText: REMOTE_CLIP_HOST }).first()
        await hostOption.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(1100)
        await recorder.clickLocator(hostOption, 300)
        await recorder.wait(400)

        const choosePrimary = launcher.getByTestId('choose-primary')
        if (await choosePrimary.isVisible())
          await recorder.clickLocator(choosePrimary, 280)
        const pathInput = launcher.getByPlaceholder('Enter path…')
        await pathInput.waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.clickLocator(pathInput, 260)
        await pathInput.fill('')
        await recorder.typeText('~/ml-service', 70)
        await recorder.wait(250)
        await pathInput.press('Enter')
        const useFolder = launcher.getByRole('button', { name: 'Use Folder', exact: true })
        await waitFor('ml-service accepted as the working directory', () => locatorIsEnabledQuick(useFolder), 15_000, 150)
        await recorder.wait(400)
        await recorder.clickLocator(useFolder, 300)

        const commandInput = launcher.getByTestId('terminal-initial-command')
        await recorder.clickLocator(commandInput, 300)
        await recorder.typeText(REMOTE_CLIP_COMMAND, 60)
        await recorder.wait(500)
        await recorder.clickLocator(launcher.getByTestId('launch-terminal'), 320)
        await launcher.waitFor({ state: 'hidden', timeout: 15_000 })

        // Beat 8: The shell runs on the Linux machine, in the checkout with its uncommitted change.
        const remotePane = firstTile.locator('[data-terminal-id][data-active="true"]').first()
        await remotePane.waitFor({ state: 'visible', timeout: 15_000 })
        const remoteTermId = await remotePane.getAttribute('data-terminal-id')
        if (!remoteTermId)
          throw new Error('Remote terminal pane missing data-terminal-id')
        openedRemoteTermId = remoteTermId
        await remotePane.locator('.xterm').first().waitFor({ state: 'visible', timeout: 15_000 })
        const readRemoteTerminalText = () => readTerminalText(p, remoteTermId)
        const tileBox = await requireBox(firstTile, 'remote terminal tile')
        await recorder.zoomToRect(
          {
            x: tileBox.x,
            y: tileBox.y,
            width: tileBox.width * 0.62,
            height: Math.min(tileBox.height, 420),
          },
          {
            padding: 16,
            maxZoom: 2,
            transitionMs: 550,
            settleMs: 0,
          },
        )
        let lastRemoteText = ''
        try {
          await waitFor('the start command printed its output, and the prompt returned', async () => {
            lastRemoteText = await readRemoteTerminalText()
            return lastRemoteText.includes('Linux') && lastRemoteText.includes('M config.yaml') && lastRemoteText.includes(`dev@${REMOTE_CLIP_HOST}:~/ml-service`)
          }, 20_000, 150)
        }
        catch (err) {
          throw new Error(`The remote shell did not print the output of its start command (termId=${remoteTermId}, text=${JSON.stringify(lastRemoteText.slice(0, 400))})`, { cause: err })
        }
        // The clip ends on the output: the loop crossfade blends this view into frame 0.
        await recorder.wait(2800)

        await finishClipRecording(recorder, outputs)
      }, () => finishCleanupInOrder([
        async () => {
          if (opened && openedRemoteTermId)
            await closeRemoteTerminalTab(opened.page, openedRemoteTermId)
        },
        () => opened?.page.close(),
        () => opened?.ctx.close(),
        () => removeSshHostsOnGateway(hubUrl, adminToken, gatewayWorkerId),
        () => restoreSshEnvironment?.(),
        () => host?.stop(),
      ]))
    })
  }
}

/**
 * Close the terminal tab that the remote-workers clip opened in the first tile, and select Retry jitter in that
 * tile again, so the later captures of the main workspace find the tile as the setup left it.
 */
async function closeRemoteTerminalTab(p: Page, terminalId: string): Promise<void> {
  const remoteTab = p.locator(`[data-testid="tab"]${tabIdSelector(terminalId)}`).first()
  if ((await remoteTab.count()) > 0) {
    const layoutSaved = waitForLayoutSaved(p)
    const tabClose = remoteTab.locator('[data-testid="tab-close"]').first()
    await tabClose.evaluate((el: HTMLElement) => el.click())
    const confirmDialog = p.locator('dialog[open]').first()
    if (await confirmDialog.waitFor({ state: 'visible', timeout: 3_000 }).then(() => true, () => false)) {
      const confirmBtn = confirmDialog.locator('[data-testid="busy-tab-close-confirm"], button:has-text("Close Anyway"), button[data-variant="danger"]').last()
      await confirmBtn.click()
      await p.waitForTimeout(100)
      if (await confirmDialog.isVisible())
        await confirmBtn.click()
    }
    await remoteTab.waitFor({ state: 'detached', timeout: 10_000 })
    await layoutSaved
  }
  const retryTab = p.locator('[data-testid="tile"]').first().locator('[data-testid="tab"]').filter({ hasText: 'Retry jitter' }).first()
  if ((await retryTab.count()) > 0 && (await retryTab.getAttribute('aria-selected')) !== 'true') {
    const retrySaved = waitForLayoutSaved(p)
    await retryTab.evaluate((el: HTMLElement) => el.click())
    await retrySaved
  }
}

/**
 * The input-queue clip: while an agent works, the reviewer pauses and resumes its queue, queues a
 * prompt, moves it up, edits it, and steers it into the running turn.
 *
 * Each take opens its own workspace and agent, with the Bypass preset, and stacks its own queue
 * behind a held turn (stackInputQueue). A steered prompt waits in the queue until the agent reads it,
 * which happens only when the held turn ends, so a take that shared its queue would find the steered
 * prompt of the take before it.
 */
export async function captureInputQueueClip(
  videoBrowser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: FixtureRepos,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  const { hubUrl, adminToken, workerId } = server
  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('input-queue-steering', theme, async ({ slowdown, workSuffix }) => {
      const workDir = join(runDir, `clip-queue-${theme}${workSuffix}`)
      const wsQueue = await createWorkspaceViaAPI(hubUrl, adminToken, 'Retry hardening')
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        await openAgentViaAPI(server, wsQueue, deliberateWorkingDir(repos.wtRetryJitter, 'documentation input queue clip'), {
          ...agentOpenOptions(AgentProvider.CLAUDE_CODE),
          permissionPreset: PermissionPresetKind.BYPASS,
          title: 'Retry jitter',
        })
        await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsQueue, 1, 45_000)
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const wsRow = p.locator(`[data-testid="workspace-item-${wsQueue}"]:visible`).first()
        await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await wsRow.getAttribute('data-active') !== 'true')
          await wsRow.getByTestId('workspace-title').click()
        const tile = p.locator('[data-testid="tile"]').first()
        await tile.waitFor({ state: 'visible', timeout: 20_000 })

        // An earlier turn gives the chat its history. The held turn then keeps the agent working while
        // its queue holds the prompts to send next.
        await sendToTile(p, tile, 'Summarize the retry backoff jitter update')
        await waitForTileAnswer(tile, 'full-jitter exponential backoff', 25_000)
        await stackInputQueue(p, { scheduled: true })
        const queueRoot = p.locator('[data-testid="agent-input-queue"]:visible').first()

        const outputs = clipOutputs('input-queue-steering', theme)
        const pauseBtn = p.locator('[data-testid="queue-pause-button"]:visible').first()
        await pauseBtn.waitFor({ state: 'visible', timeout: 10_000 })
        const recorder = await startClipRecording(p, outputs, theme, workDir, {
          settleMs: 300,
          // Below Pause Queue, on the empty part of the status row, so the first click is a short move.
          initialPointer: async () => {
            const box = await requireBox(pauseBtn, 'Pause Queue button')
            return { x: box.x + box.width / 2, y: box.y + box.height + 30 }
          },
          slowdown,
        })
        await recorder.wait(1100)

        // Smoothly zoom onto the input queue and composer area at the bottom of the agent pane.
        const editor = composer(p)
        const queueBox = await queueRoot.boundingBox()
        const editorBox = await editor.boundingBox()
        if (queueBox && editorBox) {
          const focusRect = unionRects(queueBox, editorBox)
          await recorder.zoomToRect(
            {
              x: focusRect.x,
              y: Math.max(0, focusRect.y - 60),
              width: focusRect.width,
              height: focusRect.height + 80,
            },
            {
              padding: 48,
              maxZoom: 1.55,
              transitionMs: 550,
              settleMs: 500,
            },
          )
        }

        // Pause the queue and resume it. The button changes its label under the pointer, so the
        // second click stays where the pointer rests.
        await recorder.clickLocator(pauseBtn)
        await recorder.wait(1200)
        await recorder.clickAtPointer(pauseBtn)
        await recorder.wait(900)
        await recorder.clickLocator(editor)
        await recorder.wait(250)
        await recorder.typeText(QUEUE_CLIP.prompt, 52)
        await recorder.wait(750)
        // The queue chord: the send key steers into the running turn while
        // "Send and Steer" is on, its default.
        await p.keyboard.press(`${MOD_KEY}+Alt+Enter`)
        const addedRow = queuedInputRow(p, QUEUE_CLIP.prompt).filter({ visible: true }).first()
        await addedRow.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(300)
        // The queue grew by one row. Keep the queue and the composer in the view.
        await recorder.zoomToRect(unionRects(await requireBox(queueRoot, 'agent input queue'), await requireBox(editor, 'composer')), {
          padding: 40,
          maxZoom: 1.55,
          transitionMs: 420,
          settleMs: 750,
        })

        // Drag the new prompt ahead of the README prompt, then edit it. Both steps change only the
        // prompt that this take added, so deleting that prompt below restores the queue of the next take.
        const readmeRow = queuedInputRow(p, 'README.md').filter({ visible: true }).first()
        const [addedBox, readmeBox] = await Promise.all([
          requireBox(addedRow, 'newly queued prompt row'),
          requireBox(readmeRow, 'README queued prompt row'),
        ])
        const dragX = addedBox.x + Math.min(addedBox.width * 0.35, 160)
        await recorder.drag(
          dragX,
          addedBox.y + addedBox.height / 2,
          dragX,
          readmeBox.y + readmeBox.height * 0.35,
          550,
        )
        await waitFor('the new prompt moves ahead of the README prompt', async () => {
          const text = await queueRoot.textContent() ?? ''
          return text.includes(QUEUE_CLIP.prompt) && text.indexOf(QUEUE_CLIP.prompt) < text.indexOf('README.md')
        }, 10_000)
        await recorder.wait(1300)
        await recorder.clickLocator(addedRow.getByRole('button', { name: 'Edit', exact: true }))
        await waitFor('the edit loads the prompt into the composer', async () => (await editor.textContent() ?? '').includes(QUEUE_CLIP.prompt), 10_000)
        await recorder.wait(750)
        // `End` reaches the end of a visual line only, and the prompt can wrap. The editor reads a
        // caret that the DOM selection sets.
        await editor.evaluate((element) => {
          ;(element as HTMLElement).focus()
          const range = document.createRange()
          range.selectNodeContents(element)
          range.collapse(false)
          const selection = window.getSelection()
          selection?.removeAllRanges()
          selection?.addRange(range)
        })
        await recorder.typeText(QUEUE_CLIP.edit, 52)
        await recorder.wait(750)
        await p.keyboard.press(`${MOD_KEY}+Enter`)
        await waitFor('the edited prompt in the queue', async () => (await queueRoot.textContent() ?? '').includes(QUEUE_CLIP.edit.trim()), 10_000)
        await recorder.wait(1300)

        // Steer the edited prompt into the running turn. The row leaves the queue when the agent accepts
        // it, or waits for the agent's echo, which confirms that the model read it (steer.ts).
        const editedRow = queuedInputRow(p, QUEUE_CLIP.edit.trim()).filter({ visible: true }).first()
        await recorder.clickLocator(editedRow.getByRole('button', { name: 'Steer', exact: true }))
        const unacceptedRow = editedRow.and(p.locator(`:not([data-input-state="${AgentInputState.AWAITING_ECHO}"])`))
        await waitFor('the agent accepts the steered prompt', async () => await unacceptedRow.count() === 0, 10_000)
        // The clip ends on the queue: the loop crossfade blends this view into frame 0.
        await recorder.wait(2200)

        await finishClipRecording(recorder, outputs)
      }
      finally {
        await ctx.close()
        await deleteWorkspaceViaAPI(hubUrl, adminToken, wsQueue)
      }
    })
  }
}

/**
 * The transcript navigation clip: demonstrates the two-lane scroll rail, clickable landmark lens
 * with discrete wheel-stepping across landmarks, stepping between prompts with the episode header
 * navigation pill, docked outline panel with episode expansion, filter pills, live prompt search,
 * and returning via the episode header Back button.
 */
export async function captureTranscriptNavigationClip(
  videoBrowser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: FixtureRepos,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  const { hubUrl, adminToken, workerId } = server
  const reason = 'documentation transcript navigation clip'
  const wsNav = await createWorkspaceViaAPI(hubUrl, adminToken, 'Payment gateway audit')
  let seeded = false

  try {
    await openAgentViaAPI(server, wsNav, deliberateWorkingDir(repos.wtRetryJitter, reason), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE),
      permissionPreset: PermissionPresetKind.BYPASS,
      title: 'Gateway audit',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsNav, 1, 45_000)

    for (const theme of ['light', 'dark'] as const) {
      await recordThemeTake('transcript-navigation', theme, async ({ slowdown, workSuffix }) => {
        const workDir = join(runDir, `clip-navigation-${theme}${workSuffix}`)
        const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
        try {
          await p.goto('/', { waitUntil: 'domcontentloaded' })
          const wsRow = p.locator(`[data-testid="workspace-item-${wsNav}"]:visible`).first()
          await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
          if (await wsRow.getAttribute('data-active') !== 'true')
            await wsRow.getByTestId('workspace-title').click()
          const tile = p.locator('[data-testid="tile"]').first()
          await tile.waitFor({ state: 'visible', timeout: 20_000 })

          // Seed once on the first theme; both recordings only perform read-only navigation.
          if (!seeded) {
            await seedTranscriptNavSteps(p, tile, TRANSCRIPT_NAV_TURNS)
            seeded = true
          }

          const rail = await waitForTranscriptNavRailReady(p, TRANSCRIPT_NAV_PROMPT_COUNT)

          // Settle theme and syntax colors first, then scroll slightly so frame 0 (poster) captures the lit rail.
          const outputs = clipOutputs('transcript-navigation', theme)
          const recorder = await startClipRecording(p, outputs, theme, workDir, {
            settleMs: 0,
            // In the empty part of the Files panel beside the rail. A pointer on the chat would hover
            // a row and show its toolbar in frame 0.
            initialPointer: async () => {
              const scroller = chatScrollContainer(p)
              const scrollerBox = await requireBox(scroller, 'transcript navigation chat scroller')
              await lightScrollRail(p, rail, scrollerBox, 'scroll rail lit before frame 0')
              return {
                x: Math.min(CLIP_VIEWPORT.width - 24, scrollerBox.x + scrollerBox.width + 90),
                y: scrollerBox.y + scrollerBox.height * 0.45,
              }
            },
            slowdown,
          })
          await recorder.wait(1000)

          // 1. Hover the first reader mark on the rail to open the clickable landmark lens.
          const firstReaderMark = visibleOnly(p.locator(`${RAIL_MARK}[data-lane="reader"]`)).first()
          await recorder.hoverLocator(firstReaderMark, 320)
          const lens = visibleOnly(p.locator(LENS))
          await lens.waitFor({ state: 'visible', timeout: 10_000 })
          await recorder.wait(400)

          // Zoom smoothly onto the upper-right region (EpisodeHeader, landmark lens, and scroll rail).
          const lensBox = await requireBox(lens, 'rail landmark lens')
          const railBox = await requireBox(rail, 'scroll rail')
          const headerBox = await requireBox(visibleOnly(p.locator(EPISODE_HEADER)), 'episode header')
          const lensRegion = unionRects(
            unionRects(lensBox, {
              x: railBox.x,
              y: headerBox.y,
              width: railBox.width,
              height: lensBox.y + lensBox.height - headerBox.y + 40,
            }),
            {
              x: Math.max(headerBox.x, lensBox.x - 120),
              y: headerBox.y,
              width: 120,
              height: 80,
            },
          )
          await recorder.zoomToRect(lensRegion, {
            padding: 36,
            maxZoom: 1.45,
            transitionMs: 550,
            settleMs: 750,
          })

          // 2. Glide across the hover bridge onto the landmark lens, step two landmarks by wheel, and click.
          const lensBoxNow = await requireBox(lens, 'rail landmark lens after zoom')
          await recorder.movePointer(lensBoxNow.x + lensBoxNow.width * 0.65, lensBoxNow.y + lensBoxNow.height * 0.45, 10, 180)
          await recorder.wait(450)
          await p.mouse.wheel(0, 120)
          await recorder.wait(850)
          await p.mouse.wheel(0, 120)
          await recorder.wait(950)

          const currentLensRow = visibleOnly(p.locator(LENS_CURRENT_ROW)).first()
          await recorder.clickLocator(currentLensRow, 260)
          const headerBackBtn = visibleOnly(p.locator(EPISODE_HEADER_BACK))
          await waitFor('episode header Back button enabled', () => locatorIsEnabledQuick(headerBackBtn), 10_000)
          await recorder.wait(900)

          // 3. Step between prompts using the docked EpisodeHeader previous/next buttons while zoomed in.
          const headerPrevBtn = visibleOnly(p.locator(EPISODE_HEADER_PREVIOUS_PROMPT))
          const headerNextBtn = visibleOnly(p.locator(EPISODE_HEADER_NEXT_PROMPT))
          await recorder.clickLocator(headerPrevBtn, 280)
          await recorder.wait(900)
          await recorder.clickLocator(headerNextBtn, 260)
          await recorder.wait(800)
          await recorder.clickLocator(headerNextBtn, 240)
          await recorder.wait(950)

          // 4. Zoom back out briefly, open the docked Outline panel, and zoom onto the Outline UI
          //    so the filter pills, search input, and expanded episode tree are easy to read.
          await recorder.zoomOut({ transitionMs: 550, settleMs: 500 })

          await recorder.clickLocator(visibleOnly(p.locator(EPISODE_HEADER_TOGGLE)), 280)
          const outline = visibleOnly(p.locator(OUTLINE))
          await outline.waitFor({ state: 'visible', timeout: 10_000 })
          await recorder.wait(400)
          const outlineBox = await requireBox(outline, 'docked outline panel')
          const headerBoxForOutline = await requireBox(visibleOnly(p.locator(EPISODE_HEADER)), 'episode header for outline zoom')
          const outlineRegion = unionRects(outlineBox, {
            x: Math.max(headerBoxForOutline.x, outlineBox.x - 160),
            y: headerBoxForOutline.y,
            width: outlineBox.width + 180,
            height: outlineBox.y + outlineBox.height - headerBoxForOutline.y + 24,
          })
          await recorder.zoomToRect(outlineRegion, {
            padding: 32,
            maxZoom: 1.65,
            transitionMs: 550,
            settleMs: 600,
          })

          // Expand the first episode to show the vertical tree guide and nested turn entry.
          const firstToggle = outline.locator(OUTLINE_EPISODE_TOGGLE).first()
          await recorder.clickLocator(firstToggle, 280)
          await recorder.wait(1200)

          // Switch to the "Needs you" filter pill, then back to "All" and live-filter by prompt text.
          await recorder.clickLocator(outline.getByRole('radio', { name: 'Needs you' }), 280)
          await recorder.wait(1200)
          await recorder.clickLocator(outline.getByRole('radio', { name: 'All' }), 260)
          await recorder.wait(650)

          const filterInput = outline.locator(OUTLINE_FILTER_INPUT)
          await recorder.clickLocator(filterInput, 260)
          await recorder.wait(250)
          await recorder.typeText('webhook', 85)
          await waitFor('outline filtered to webhook episode', async () => {
            return (await outline.locator(OUTLINE_EPISODE).count()) === 1
          }, 10_000)
          await recorder.wait(1200)

          // Jump to the filtered episode, close the outline, zoom out, and return via the header Back button.
          await recorder.clickLocator(outline.locator(OUTLINE_EPISODE).first(), 280)
          await recorder.wait(850)
          await recorder.clickLocator(outline.locator(OUTLINE_CLOSE), 280)
          await outline.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
          await recorder.wait(300)
          await recorder.zoomOut({ transitionMs: 550, settleMs: 550 })

          await recorder.clickLocator(headerBackBtn, 300)
          await waitFor('episode header Back button disabled after returning', async () => !(await locatorIsEnabledQuick(headerBackBtn)), 10_000)
          await recorder.wait(1500)

          await finishClipRecording(recorder, outputs)
          await p.close()
        }
        finally {
          await ctx.close()
        }
      })
    }
  }
  finally {
    await deleteWorkspaceViaAPI(hubUrl, adminToken, wsNav).catch(() => {})
  }
}

/**
 * The Usage & Limits clip: starts on the Usage Overview dashboard with the sidebar Usage meters
 * visible, toggles Cache read off and back on to rescale the daily stacked bar chart, switches to
 * Limits to inspect rolling quota windows and credit balances, expands a session in Sessions to
 * inspect per-turn token buckets, opens the frosted sidebar quick popover, and returns cleanly to
 * Overview for a seamless loop.
 */
export async function captureUsageDashboardClip(
  videoBrowser: Browser,
  hubUrl: string,
  adminToken: string,
  wsMain: string,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('usage-dashboard', theme, async ({ slowdown, workSuffix }) => {
      const workDir = join(runDir, `clip-usage-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      let usageTabOpened = false
      try {
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const mainRow = p.locator(`[data-testid="workspace-item-${wsMain}"]:visible`).first()
        await mainRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await mainRow.getAttribute('data-active') !== 'true')
          await mainRow.getByTestId('workspace-title').click()

        // Collapse the Files sidebar so the Usage dashboard fills the center canvas cleanly.
        const rightSidebar = p.getByTestId('sidebar-right')
        await rightSidebar.first().waitFor({ state: 'attached', timeout: 5_000 })
        const expandedRightSidebar = visibleOnly(rightSidebar).first()
        if (await expandedRightSidebar.isVisible())
          await p.keyboard.press(`${MOD_KEY}+Shift+BracketRight`)
        await expandedRightSidebar.waitFor({ state: 'hidden', timeout: 5_000 })

        // Wait for Claude, Codex, and OpenCode meters in the left sidebar Usage section.
        const stripTrigger = p.locator('[data-testid="usage-sidebar-strip-trigger"]:visible').first()
        await stripTrigger.waitFor({ state: 'visible', timeout: 15_000 })
        await waitFor('usage sidebar strip populated with Claude, Codex, and OpenCode meters', async () => {
          const text = await stripTrigger.textContent()
          return Boolean(text && text.includes('Claude') && text.includes('Codex') && text.includes('OpenCode'))
        }, 15_000)

        // Open the Usage workspace tab in Overview mode before recording so Frame 0 / poster
        // immediately showcases the Usage dashboard and multi-provider sidebar meters.
        await p.keyboard.press(`${MOD_KEY}+u`)
        usageTabOpened = true
        const usageView = p.locator('[data-testid="usage-tab-view"]:visible').first()
        await usageView.waitFor({ state: 'visible', timeout: 15_000 })

        const modeGroup = usageView.getByRole('radiogroup', { name: 'Dashboard mode' })
        await modeGroup.getByRole('radio', { name: 'Overview' }).click()
        await waitFor('usage overview loaded for clip', async () => {
          const hero = await usageView.getByTestId('usage-hero-value').textContent().catch(() => '')
          const hasLimits = await usageView.getByTestId('usage-tightest-limits-strip').isVisible().catch(() => false)
          const chartSvg = usageView.getByTestId('usage-chart-svg')
          const hasChart = await chartSvg.isVisible().catch(() => false)
          const motionState = hasChart ? await chartSvg.getAttribute('data-ts-motion-state').catch(() => null) : 'running'
          return Boolean(
            hero && hero.trim() !== '' && hero.trim() !== '—' && hero.trim() !== '0'
            && hasLimits
            && hasChart
            && motionState !== 'running',
          )
        }, 15_000)

        const outputs = clipOutputs('usage-dashboard', theme)
        const overviewBtnBox = await requireBox(modeGroup.getByRole('radio', { name: 'Overview' }), 'usage overview mode radio')
        const recorder = await startClipRecording(p, outputs, theme, workDir, {
          settleMs: 300,
          // Just below the first button that the clip clicks, so the pointer covers no label of frame 0.
          initialPointer: {
            x: overviewBtnBox.x + overviewBtnBox.width / 2,
            y: overviewBtnBox.y + overviewBtnBox.height + 26,
          },
          slowdown,
        })
        await recorder.wait(1200)

        // The features section of the home page shows this clip at about half its width, so the
        // camera closes in on each subject. It pulls back before each mode switch, so that the
        // pointer stays in the frame when it clicks the mode buttons at the top.
        const closeUp = {
          padding: 28,
          maxZoom: 1.85,
          transitionMs: 650,
          settleMs: 350,
        }
        const pullBack = { transitionMs: 550, settleMs: 250 }

        // Toggle Cache read off to rescale the stacked chart for uncached input, output & reasoning,
        // then restore it.
        const chart = usageView.locator('[data-testid="usage-stacked-chart"]:visible').first()
        const cacheReadChip = chart.locator('[data-series="cacheRead"]:visible').first()
        await recorder.zoomToLocator(chart, closeUp)
        await recorder.clickLocator(cacheReadChip, 420)
        await recorder.wait(1800)
        await recorder.clickLocator(cacheReadChip, 340)
        await recorder.wait(900)
        await recorder.zoomOut(pullBack)

        // Switch to Limits mode to inspect rolling quota windows, pace ticks, and credit balance.
        await recorder.clickLocator(modeGroup.getByRole('radio', { name: 'Limits' }), 420)
        const windowsGrid = usageView.getByTestId('usage-rolling-windows-grid')
        await windowsGrid.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.zoomToLocator(windowsGrid, closeUp)
        await recorder.wait(2600)
        await recorder.zoomOut(pullBack)

        // Switch to Sessions mode and expand the first session to show per-turn token buckets.
        await recorder.clickLocator(modeGroup.getByRole('radio', { name: 'Sessions' }), 360)
        const firstSessionToggle = usageView.locator('[data-testid^="usage-session-toggle-"]:visible').first()
        await firstSessionToggle.waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.wait(400)
        await recorder.clickLocator(firstSessionToggle, 420)
        await usageView.locator('[data-testid^="usage-session-turns-"]:visible table').first().waitFor({ state: 'visible', timeout: 15_000 })
        const firstSessionCard = usageView.locator('[data-testid^="usage-session-card-"]:visible').first()
        await recorder.zoomToLocator(firstSessionCard, closeUp)
        await recorder.wait(2600)

        // Pan from the session to the Usage section of the sidebar, and open its quick popover from
        // there. The clip ends on the whole popover: the loop crossfade blends this view into frame 0.
        const usageSection = p.locator('[data-testid="usage-sidebar-footer"]:visible').first()
        await recorder.zoomToLocator(usageSection, { ...closeUp, padding: 24 })
        await recorder.clickLocator(stripTrigger, 480)
        const quickPopover = p.locator('[data-testid="usage-quick-popover"]:visible').first()
        await quickPopover.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.zoomToRect(await requireSettledBox(quickPopover, 'usage quick popover'), { ...closeUp, padding: 20 })
        await recorder.wait(3000)

        await finishClipRecording(recorder, outputs)
      }
      finally {
        if (usageTabOpened && !p.isClosed()) {
          const usageTab = p.locator('[data-testid="tab"]:visible').filter({ hasText: 'Usage' }).first()
          if (await usageTab.isVisible().catch(() => false)) {
            await usageTab.locator('[data-testid="tab-close"]').click().catch(() => {})
            await p.locator('[data-testid="usage-tab-view"]:visible').waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
          }
        }
        await p.close().catch(() => {})
        await ctx.close()
      }
    })
  }
}
