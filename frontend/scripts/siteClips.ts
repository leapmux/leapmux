/**
 * The clips of the site media generator (generate-site-media.ts). Each clip opens its own 2x page,
 * records it through siteVideoRecorder.ts, and writes the files that clipOutputs states.
 */

import type { Browser, BrowserContext, Locator, Page } from '@playwright/test'
import type { SshTestDaemonHandle } from '../tests/e2e/helpers/sshFixture'
import type { FixtureRepos } from './siteFixtures'
import type { ClipRect } from './sitePageHelpers'
import type { ClipSmoothnessReport, RecorderOutputs } from './siteVideoRecorder'
import { basename, join } from 'node:path'
import process from 'node:process'
import { AgentProvider } from '../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, getTestChannel, openAgentViaAPI } from '../tests/e2e/helpers/api'
import { EPISODE_HEADER, EPISODE_HEADER_BACK, EPISODE_HEADER_NEXT_PROMPT, EPISODE_HEADER_PREVIOUS_PROMPT, EPISODE_HEADER_TOGGLE, OUTLINE, OUTLINE_CLOSE, OUTLINE_EPISODE, OUTLINE_EPISODE_TOGGLE, OUTLINE_FILTER_INPUT } from '../tests/e2e/helpers/chatOutline'
import { LENS, LENS_CURRENT_ROW, RAIL_MARK } from '../tests/e2e/helpers/chatScrollRail'
import { cssAttributeValue } from '../tests/e2e/helpers/cssAttribute'
import { deliberateWorkingDir } from '../tests/e2e/helpers/providerWorkingDir'
import { queuedInputRow } from '../tests/e2e/helpers/steer'
import { tabIdSelector } from '../tests/e2e/helpers/tabSelectors'
import { assistantBubbles, chatScrollContainer, visibleOnly } from '../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../tests/e2e/helpers/workerTabs'
import { browserSaveButtonPoint, chooseBrowserPickOwner, switchBrowserController, waitForBrowserPaneFrame, waitForFittedBrowserPage, waitForSaveButtonPick, withBrowserTabScene } from './siteBrowserScene'
import { BROWSER_PICK_TURN, BROWSER_WORKFLOW_TURN, FLEET_AGENTS, TRANSCRIPT_NAV_PROMPT_COUNT, TRANSCRIPT_NAV_TURNS, WORKSPACE_TAB_TURNS } from './siteFleetScript'
import { activeTab, cleanupSshHostsOnGateway, CLIP_VIEWPORT, closeQuakeTerminal, composer, execFileAsync, lightScrollRail, locatorIsEnabledQuick, MOD_KEY, openFileTabInTile, openQuakeTerminalForDemo, openSiteMediaPage, OUT_DIR, presentSshMediaFixture, requireBox, requireTileId, resetLeftSidebarScroll, seedTranscriptNavSteps, sendToTile, settleMermaidCards, settleSyntaxColors, tileAnswered, typeComposerAndSend, unionRects, VIDEOS_OUT_DIR, waitFor, waitForLayoutSaved, waitForTheme, waitForTileAnswer, waitForTranscriptNavRailReady } from './sitePageHelpers'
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
  settleMs: number,
  initialPointer?: { x: number, y: number } | (() => Promise<{ x: number, y: number }>),
  captureSlowdown = resolveCaptureSlowdown(process.env.DOCS_CAPTURE_SLOWDOWN),
): Promise<SiteVideoRecorder> {
  await waitForTheme(page, theme)
  await resetLeftSidebarScroll(page)
  if (settleMs > 0)
    await page.waitForTimeout(settleMs)
  await settleMermaidCards(page, `${basename(outputs.smallVideo, '.mp4')} clip`)
  await settleSyntaxColors(page, `${basename(outputs.smallVideo, '.mp4')} clip`)
  const resolvedPointer = typeof initialPointer === 'function'
    ? await initialPointer()
    : initialPointer
  const minMotionFps = resolveMinMotionFps()
  return SiteVideoRecorder.start(page, {
    workDir,
    viewport: CLIP_VIEWPORT,
    scaleFactor: 2,
    captureSlowdown,
    minMotionFps,
    strictSmoothness: minMotionFps > 0,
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
        const recorder = await startClipRecording(page, outputs, theme, workDir, 250, {
          x: inputBox.x + inputBox.width / 2,
          y: inputBox.y + inputBox.height / 2,
        }, slowdown)
        const click = (locator: Locator) => recorder.clickLocator(locator, 500)
        await recorder.wait(550)
        await recorder.pressSequentially(editor, BROWSER_WORKFLOW_TURN.prompt(pageUrl), 20)
        await recorder.wait(850)
        await page.keyboard.press(`${MOD_KEY}+Enter`)
        const { pane } = await recorder.shortenWait(2200, async () => {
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
          const editReply = assistantBubbles(page).filter({ hasText: BROWSER_WORKFLOW_TURN.marker }).last()
          await editReply.waitFor({ state: 'visible', timeout: 30_000 })
          return opened
        })
        await recorder.wait(1500)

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
        await recorder.shortenWait(2000, async () => {
          await popover.waitFor({ state: 'hidden', timeout: 10_000 })
          await waitFor('Send returns focus to the agent composer', () => editor.evaluate(element => element.contains(element.ownerDocument.activeElement)), 10_000)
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
 * The clip of the landing page: three agents of three providers work at the same time, each in
 * its own worktree. The clip starts with a typed prompt and ends when every agent has answered.
 * The camera never moves, so the viewer always sees all three agents.
 */
export async function captureAgentFleetClip(
  videoBrowser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: FixtureRepos,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  const { hubUrl, adminToken, workerId } = server
  const reason = 'documentation agent fleet clip'
  const [first, ...others] = FLEET_AGENTS

  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('agent-fleet', theme, async ({ slowdown, workSuffix }) => {
      // A new workspace for each theme, so that both recordings start from the same transcripts.
      const wsFleet = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout hardening')
      const workDir = join(runDir, `clip-fleet-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        await openAgentViaAPI(server, wsFleet, deliberateWorkingDir(repos[first.worktree], reason), {
          ...agentOpenOptions(first.provider, {
            optionValues: { permissionMode: 'default' },
          }),
          title: first.title,
        })

        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const wsRow = p.locator(`[data-testid="workspace-item-${wsFleet}"]:visible`).first()
        await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await wsRow.getAttribute('data-active') !== 'true')
          await wsRow.getByTestId('workspace-title').click()
        const tiles = p.locator('[data-testid="tile"]')
        await tiles.first().waitFor({ state: 'visible', timeout: 20_000 })

        // Collapse the right Files sidebar, so that three chat panes have room at 1280x800.
        const filesTab = p.locator('[data-testid="files-filter-changed"]:visible').first()
        if (await filesTab.isVisible().catch(() => false)) {
          await p.keyboard.press(`${MOD_KEY}+Shift+BracketRight`)
          await filesTab.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
        }

        // One agent on the left, and two on the right. Each split leaves an empty tile, which
        // takes the next agent.
        const splits = ['split-vertical', 'split-horizontal'] as const
        for (const [index, agent] of others.entries()) {
          const saved = waitForLayoutSaved(p)
          await tiles.nth(index).locator(`[data-testid="${splits[index]}"]:visible`).first().click()
          await waitFor(`${index + 2} tiles visible`, async () => (await tiles.count()) === index + 2, 10_000)
          await saved
          await openAgentViaAPI(server, wsFleet, deliberateWorkingDir(repos[agent.worktree], reason), {
            ...agentOpenOptions(agent.provider),
            title: agent.title,
            tileId: await requireTileId(tiles.nth(index + 1), `fleet tile ${index + 1}`),
          })
        }
        await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsFleet, FLEET_AGENTS.length, 45_000)

        // An earlier turn in each pane, so that frame 0 shows three conversations. The three agents
        // work at the same time, so the wait lasts as long as the slowest turn.
        for (const [index, agent] of FLEET_AGENTS.entries())
          await sendToTile(p, tiles.nth(index), agent.earlier.prompt)
        for (const [index, agent] of FLEET_AGENTS.entries())
          await waitForTileAnswer(tiles.nth(index), agent.earlier.marker)
        const detachedPanes = p.getByRole('button', { name: 'Scroll to bottom' })
        // The final message can precede its layout and the scroll position
        // update. Check both before recording and before the final hold.
        await waitFor('all fleet panes follow their first answer', async () => await detachedPanes.count() === 0)
        // Frame 0 has the focus on the first agent and on its composer, where the clip types first,
        // so the first prompt needs no click.
        await activeTab(tiles.first()).click()
        await composer(p).click()

        const outputs = clipOutputs('agent-fleet', theme)
        const recorder = await startClipRecording(p, outputs, theme, workDir, 450, undefined, slowdown)
        await recorder.wait(1100)

        // Type one prompt for each agent: a click on the tab of the agent, then the prompt in the
        // composer. The first agent has the focus from frame 0 on. Each agent starts while the next
        // prompt is typed, so all three work at the same time.
        for (const [index, agent] of FLEET_AGENTS.entries()) {
          if (index > 0) {
            await recorder.clickLocator(activeTab(tiles.nth(index)))
            await recorder.wait(250)
            await recorder.clickLocator(composer(p))
            await recorder.wait(200)
          }
          await recorder.typeText(agent.prompt, 48)
          await recorder.wait(450)
          await p.keyboard.press(`${MOD_KEY}+Enter`)
          await recorder.wait(650)
        }
        await waitFor('every agent of the fleet answered and is idle', async () => {
          for (const [index, agent] of FLEET_AGENTS.entries()) {
            if (!await tileAnswered(tiles.nth(index), agent.marker))
              return false
          }
          return await detachedPanes.count() === 0
        }, 60_000, 200)
        await recorder.wait(2200)
        // Each pane follows its own output. A pane that left the bottom of its conversation shows
        // the "Scroll to bottom" button and hides the end of its answer, which is a defect of the app.
        if (await detachedPanes.count() > 0)
          throw new Error('A pane of the agent-fleet clip left the bottom of its conversation while its agent answered.')

        await finishClipRecording(recorder, outputs)
        await p.close()
      }
      finally {
        await ctx.close()
        await deleteWorkspaceViaAPI(hubUrl, adminToken, wsFleet)
      }
    })
  }
}

/**
 * The tabs that the parallel-worktrees clip switches to, in order, with a text of the answer that
 * each one shows and the time that the clip stays on it. Each tab shows another kind of work (see
 * WORKSPACE_TAB_TURNS).
 */
const PARALLEL_WORKTREE_TABS = [
  // Total hold before clicking Webhook HMAC: 350ms + 550ms zoomOut + 1200ms = 2100ms,
  // matching Webhook HMAC's 2100ms hold before clicking Retry jitter.
  { label: 'Token refresh', marker: WORKSPACE_TAB_TURNS.antigravity.marker, dwellMs: 1200 },
  { label: 'Webhook HMAC', marker: WORKSPACE_TAB_TURNS.codex.marker, dwellMs: 2100 },
  { label: 'Retry jitter', marker: 'All retry package tests passed', dwellMs: 1500 },
] as const

/** The leaf of the sidebar tree that opens the tab with this title. */
function treeLeaf(tree: Locator, label: string): Locator {
  return tree.locator('[data-testid="tab-tree-leaf"]:visible').filter({ hasText: label }).first()
}

export async function captureParallelWorktreesClip(
  videoBrowser: Browser,
  hubUrl: string,
  adminToken: string,
  wsMain: string,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg()) {
    console.log('Skipping workflow clips (ffmpeg not found on PATH).')
    return
  }
  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('parallel-worktrees', theme, async ({ slowdown, workSuffix }) => {
      const workDir = join(runDir, `clip-parallel-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const mainRow = p.locator(`[data-testid="workspace-item-${wsMain}"]:visible`).first()
        await mainRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await mainRow.getAttribute('data-active') !== 'true')
          await mainRow.getByTestId('workspace-title').click()
        await p.locator('[data-testid="tile"]').nth(1).waitFor({ state: 'visible', timeout: 20_000 })
        // The clip switches between the tabs of the three worktrees. Open each tab once first, so its
        // transcript is loaded and measured when the clip shows it. A tab that the page has not shown
        // yet draws an empty pane while its transcript loads.
        const wsChildren = p.locator(`[data-testid="workspace-children-${wsMain}"]:visible`).first()
        const agentTile = p.locator('[data-testid="tile"]').nth(0)
        for (const { label, marker } of PARALLEL_WORKTREE_TABS) {
          await treeLeaf(wsChildren, label).click()
          await waitForTileAnswer(agentTile, marker)
        }
        // The clip ends with the Quake terminal. Give its shell the prompt of the demo first. The
        // shortcut opens the Quake terminal of the tab that has the focus, so a tab needs it.
        await activeTab(agentTile).click()
        await openQuakeTerminalForDemo(p)
        await closeQuakeTerminal(p)
        // Clear any focus ring left by closing the Quake terminal so frame 0 starts clean.
        await p.evaluate(() => {
          if (document.activeElement instanceof HTMLElement)
            document.activeElement.blur()
        })

        // Start recording only after the workspace, tiles, and theme have settled
        // so frame 0 has no loading screen.
        const outputs = clipOutputs('parallel-worktrees', theme)
        const recorder = await startClipRecording(p, outputs, theme, workDir, 300, undefined, slowdown)
        await recorder.wait(1100)

        // Zoom onto Tile 1's diff viewer and toggle Split -> Unified diff mode.
        const tile1 = p.locator('[data-testid="tile"]').nth(1)
        const diffToolbar = tile1.locator('[data-testid="diff-mode-toolbar"]:visible').first()
        if (await diffToolbar.isVisible().catch(() => false)) {
          const tile1Box = await tile1.boundingBox()
          if (tile1Box) {
            await recorder.zoomToRect(
              {
                x: tile1Box.x,
                y: tile1Box.y,
                width: tile1Box.width,
                height: Math.min(tile1Box.height, 420),
              },
              {
                padding: 36,
                maxZoom: 1.65,
                transitionMs: 550,
                settleMs: 500,
              },
            )
          }
          await recorder.clickLocator(diffToolbar.getByText('Split', { exact: true }))
          await recorder.wait(1500)
          await recorder.clickLocator(diffToolbar.getByText('Unified', { exact: true }))
          await recorder.wait(1100)
        }

        // Pan from the diff to the worktree tree of the left sidebar. The pan shows the viewer that
        // both places belong to one window.
        const wsHeaderBox = await mainRow.boundingBox()
        const wsChildrenBox = await wsChildren.boundingBox()
        if (wsHeaderBox && wsChildrenBox) {
          const treeFocus = unionRects(wsHeaderBox, wsChildrenBox)
          await recorder.zoomToRect(
            {
              x: 0,
              y: Math.max(0, treeFocus.y - 16),
              width: Math.min(CLIP_VIEWPORT.width, treeFocus.width + 260),
              height: treeFocus.height + 120,
            },
            {
              padding: 32,
              maxZoom: 1.65,
              transitionMs: 650,
              settleMs: 550,
            },
          )
        }
        // Switch to each worktree's tab from the tree. The first switch happens in the tree view, and
        // the camera then pulls back, so each tab shows its own kind of work in full: a shell command,
        // a plan with its to-do list, and an edit with its test run.
        for (const [index, { label, marker, dwellMs }] of PARALLEL_WORKTREE_TABS.entries()) {
          await recorder.clickLocator(treeLeaf(wsChildren, label))
          await waitForTileAnswer(agentTile, marker)
          if (index === 0) {
            await recorder.wait(350)
            await recorder.zoomOut({ transitionMs: 550, settleMs: 0 })
          }
          await recorder.wait(dwellMs)
        }

        // Reveal the Quake terminal across the full workspace, then dismiss it.
        await p.keyboard.press('Control+Backquote')
        await recorder.wait(1800)
        await p.keyboard.press('Control+Backquote')
        await recorder.wait(1100)

        await finishClipRecording(recorder, outputs)
        await p.close()
      }
      finally {
        await ctx.close()
      }
    })
  }
}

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
  const { wtRetryJitter } = repos
  const channel = await getTestChannel(hubUrl, adminToken)
  // The files that fill the tiles of the clip, one for each tile that a split or the grid adds.
  const tileFiles = [
    repos.backoffPath,
    repos.readmePath,
    repos.webhookPath,
    join(wtRetryJitter, 'internal/retry/backoff_test.go'),
  ]

  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('tiling-floating-layout', theme, async ({ slowdown, workSuffix }) => {
      // Create a clean single-tile, single-tab workspace per theme so both light
      // and dark recordings start from an identical minimal layout.
      const wsTiling = await createWorkspaceViaAPI(hubUrl, adminToken, 'Tiling & floating')
      const agentTabId = await openAgentViaAPI(
        server,
        wsTiling,
        deliberateWorkingDir(wtRetryJitter, 'documentation tiling and floating clip'),
        {
          ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
            optionValues: { permissionMode: 'default' },
          }),
          title: 'Retry jitter',
        },
      )
      await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsTiling, 1, 30_000)

      const workDir = join(runDir, `clip-tiling-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const wsRow = p.locator(`[data-testid="workspace-item-${wsTiling}"]:visible`).first()
        await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await wsRow.getAttribute('data-active') !== 'true')
          await wsRow.getByTestId('workspace-title').click()
        await p.locator(`[data-testid="tab"]${tabIdSelector(agentTabId)}:visible`).first().waitFor({ state: 'visible', timeout: 20_000 })

        // Populate one quick turn so the single agent tab shows a real conversation.
        await typeComposerAndSend(p, 'Summarize the retry backoff jitter update')
        await waitFor('tiling demo summary rendered and turn settled', async () => {
          const text = await p.locator('[data-testid="tile"]').first().textContent()
          if (!text || !text.includes('full-jitter exponential backoff'))
            return false
          const interruptVisible = await p.getByRole('button', { name: 'Interrupt' }).first().isVisible().catch(() => false)
          return !interruptVisible
        }, 25_000)

        // Collapse the right Files sidebar if visible so the 2-column split and
        // 2x2 grid have generous width at 1280x800.
        const filesTab = p.locator('[data-testid="files-filter-changed"]:visible').first()
        if (await filesTab.isVisible().catch(() => false)) {
          await p.keyboard.press(`${MOD_KEY}+Shift+BracketRight`)
          await filesTab.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
        }

        // Start recording AFTER setup finishes -> frame 0 is a clean single tile
        // holding a single settled agent tab (zero loading screen).
        const outputs = clipOutputs('tiling-floating-layout', theme)
        const recorder = await startClipRecording(p, outputs, theme, workDir, 450, undefined, slowdown)
        await recorder.wait(1100)

        // Step 1: Zoom to the tile header controls and split into two side-by-side tiles.
        const tile0 = p.locator('[data-testid="tile"]').nth(0)
        const splitVerticalBtn = tile0.locator('[data-testid="split-vertical"]:visible').first()
        await splitVerticalBtn.waitFor({ state: 'visible', timeout: 10_000 })
        const splitBtnBox = await requireBox(splitVerticalBtn, 'split-vertical button')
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
            settleMs: 450,
          },
        )
        const splitSaved = waitForLayoutSaved(p)
        await recorder.clickLocator(splitVerticalBtn)
        await waitFor('2 side-by-side tiles visible', async () => (await p.locator('[data-testid="tile"]').count()) === 2, 10_000)
        await splitSaved
        // A split leaves the new tile empty. Put a file into it, as a user would next.
        const rightTile = p.locator('[data-testid="tile"]').nth(1)
        await openFileTabInTile(channel, workerId, wsTiling, await requireTileId(rightTile, 'right tile'), wtRetryJitter, tileFiles[0]!)
        await rightTile.locator('[data-testid="tab"]:visible').first().waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.wait(850)

        // Step 2: Stay zoomed in, pan to the Make grid button of the right tile, pick 2x2, and
        // click to create the real 2x2 grid before zooming out.
        const makeGridBtn = rightTile.locator('[data-testid="make-grid"]:visible').first()
        await makeGridBtn.waitFor({ state: 'visible', timeout: 10_000 })
        const gridBtnBox = await requireBox(makeGridBtn, 'right tile make-grid button')
        await recorder.zoomToRect(
          {
            x: Math.max(0, gridBtnBox.x - 220),
            y: Math.max(0, gridBtnBox.y - 20),
            width: 300,
            height: 280,
          },
          {
            padding: 40,
            maxZoom: 1.75,
            transitionMs: 480,
            settleMs: 450,
          },
        )
        await recorder.clickLocator(makeGridBtn)
        const gridPopover = p.locator('[data-testid="grid-size-popover"]:visible').first()
        await gridPopover.waitFor({ state: 'visible', timeout: 8_000 })
        await recorder.wait(350)
        await recorder.hoverLocator(gridPopover.locator('[data-testid="grid-size-cell-0-0"]'), 240)
        await recorder.wait(280)
        await recorder.hoverLocator(gridPopover.locator('[data-testid="grid-size-cell-0-1"]'), 240)
        await recorder.wait(280)
        const cell2x2 = gridPopover.locator('[data-testid="grid-size-cell-1-1"]')
        await recorder.hoverLocator(cell2x2, 260)
        await recorder.wait(700)

        const gridSaved = waitForLayoutSaved(p)
        await recorder.clickLocator(cell2x2, 180)
        await gridPopover.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
        await waitFor('left tile plus 2x2 right grid (5 tiles total)', async () => (await p.locator('[data-testid="tile"]').count()) === 5, 10_000)
        await gridSaved
        // The grid adds three empty tiles. Put a file into each of them, all at the same time, so
        // that the tiles are empty for a moment only.
        const gridTiles = p.locator('[data-testid="tile"]')
        const emptyTiles: Locator[] = []
        for (let index = 0; index < await gridTiles.count(); index++) {
          if (await gridTiles.nth(index).locator('[data-testid="tab"]').count() === 0)
            emptyTiles.push(gridTiles.nth(index))
        }
        const emptyTileIds = await Promise.all(emptyTiles.map((tile, index) => requireTileId(tile, `empty grid tile ${index}`)))
        await Promise.all(emptyTileIds.map((tileId, index) =>
          openFileTabInTile(channel, workerId, wsTiling, tileId, wtRetryJitter, tileFiles[(index + 1) % tileFiles.length]!)))
        await waitFor('every tile of the grid shows a tab', async () => {
          for (const tileId of emptyTileIds) {
            if (!await p.locator(`[data-testid="tile"][data-tile-id="${cssAttributeValue(tileId)}"] [data-testid="tab"]:visible`).first().isVisible().catch(() => false))
              return false
          }
          return true
        }, 15_000, 100)
        await recorder.wait(650)
        await recorder.zoomOut({ transitionMs: 550, settleMs: 350 })
        await recorder.wait(1500)

        // Step 3: Zoom to the left agent tile's Pop out button and pop the agent tab out.
        const agentTile = p.locator('[data-testid="tile"]').filter({
          has: p.locator(`[data-testid="tab"]${tabIdSelector(agentTabId)}`),
        }).first()
        const popOutBtn = agentTile.locator('[data-testid="pop-out-button"]:visible').first()
        await popOutBtn.waitFor({ state: 'visible', timeout: 10_000 })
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
            settleMs: 450,
          },
        )
        const popSaved = waitForLayoutSaved(p)
        await recorder.clickLocator(popOutBtn)
        const floatWin = p.locator('[data-testid="floating-window"]').first()
        await floatWin.waitFor({ state: 'visible', timeout: 10_000 })
        await popSaved
        await recorder.wait(650)
        await recorder.zoomOut({ transitionMs: 550, settleMs: 650 })

        // Drag the floating agent window slightly toward the left-center so the
        // right column of the 2x2 grid stays clearly visible, then lower its
        // opacity via titlebar wheel scroll.
        const titleBar = floatWin.locator('[data-testid="floating-window-titlebar"]').first()
        const titleBox = await requireBox(titleBar, 'floating agent titlebar')
        const moveSaved = waitForLayoutSaved(p)
        await recorder.drag(
          titleBox.x + titleBox.width / 2,
          titleBox.y + titleBox.height / 2,
          Math.max(360, titleBox.x + titleBox.width / 2 - 40),
          Math.min(CLIP_VIEWPORT.height - 200, titleBox.y + titleBox.height / 2 + 55),
          520,
        )
        await moveSaved
        await recorder.wait(600)

        const movedTitleBox = await requireBox(titleBar, 'moved floating agent titlebar')
        await recorder.movePointer(movedTitleBox.x + movedTitleBox.width / 2, movedTitleBox.y + movedTitleBox.height / 2, 12, 260)
        await recorder.wait(250)
        const opacitySaved = waitForLayoutSaved(p)
        // Lower opacity to 65% (7 wheel-down ticks at 5% each) so the 2x2 grid behind the
        // translucent floating window is unmistakably visible while chat text stays legible.
        await recorder.markMotionWindow('wheel-opacity', async () => {
          for (let i = 0; i < 7; i++) {
            await p.mouse.wheel(0, 120)
            await recorder.wait(140)
          }
        }, 140)
        await waitFor('floating window opacity lowered to ~65%', async () => {
          const opacity = await floatWin.evaluate(el => Number.parseFloat(getComputedStyle(el).opacity || '1'))
          return opacity <= 0.67 && opacity >= 0.58
        }, 10_000)
        await opacitySaved
        await recorder.wait(1400)

        // Step 4: Drag the agent tab out of the floating window into the top-right
        // cell of the 2x2 grid so it docks cleanly into the main area and the
        // empty floating window closes automatically.
        const floatingTab = floatWin.locator(`[data-testid="tab"]${tabIdSelector(agentTabId)}:visible`).first()
        await floatingTab.waitFor({ state: 'visible', timeout: 10_000 })
        const floatingTabBox = await requireBox(floatingTab, 'floating agent tab')

        // Pick the rightmost top-row main tile (outside the floating window) as the
        // drop destination so the tab lands visibly inside the 2x2 grid.
        const mainTiles = p.locator('[data-testid="tile"]')
        const tileCount = await mainTiles.count()
        let targetTabBarBox: ClipRect | null = null
        let bestScore = Number.NEGATIVE_INFINITY
        for (let i = 0; i < tileCount; i++) {
          const candidate = mainTiles.nth(i)
          const inFloat = await candidate.evaluate(el => Boolean(el.closest('[data-testid="floating-window"]'))).catch(() => true)
          if (inFloat)
            continue
          const bar = candidate.locator('[data-testid="tab-bar"]:visible').first()
          const barBox = await bar.boundingBox().catch(() => null)
          if (!barBox || barBox.width <= 0 || barBox.height <= 0)
            continue
          // Favor the top-right grid cell (high X, low Y).
          const score = barBox.x - barBox.y * 2
          if (score > bestScore) {
            bestScore = score
            targetTabBarBox = barBox
          }
        }
        if (!targetTabBarBox)
          throw new Error('Could not locate a 2x2 grid tile tab-bar drop target')

        const dragStartX = floatingTabBox.x + floatingTabBox.width / 2
        const dragStartY = floatingTabBox.y + floatingTabBox.height / 2
        const dropX = targetTabBarBox.x + Math.min(80, targetTabBarBox.width / 2)
        const dropY = targetTabBarBox.y + targetTabBarBox.height / 2

        const dockSaved = waitForLayoutSaved(p)
        await recorder.movePointer(dragStartX, dragStartY, 12, 280)
        await recorder.wait(200)
        await p.mouse.down()
        // Move past GuardedPointerSensor's 10px activation distance first, then glide
        // smoothly to the top-right grid tile's tab bar. Measure smoothness only
        // after activation so the pre-threshold deadzone is not mistaken for a stall.
        await recorder.movePointer(dragStartX + 18, dragStartY - 8, 8, 180)
        await recorder.markMotionWindow('drag-tab-dock', async () => {
          await recorder.movePointer(dropX, dropY, 24, 650)
        })
        await recorder.wait(350)
        await p.mouse.up()
        await dockSaved

        // Confirm the empty floating window closed automatically; close it as a
        // defensive fallback if it remains open.
        const closedAutomatically = await floatWin.waitFor({ state: 'hidden', timeout: 5_000 }).then(() => true, () => false)
        if (!closedAutomatically) {
          const closeFloatBtn = floatWin.locator('[data-testid="floating-window-close"]:visible').first()
          if (await closeFloatBtn.isVisible().catch(() => false)) {
            await recorder.clickLocator(closeFloatBtn)
            await floatWin.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
          }
        }
        await waitFor('agent tab docked inside main 2x2 grid', async () => {
          const docked = p.locator(`[data-testid="tab"]${tabIdSelector(agentTabId)}:visible`).first()
          const inFloat = await docked.evaluate(el => Boolean(el.closest('[data-testid="floating-window"]'))).catch(() => true)
          return !inFloat
        }, 10_000)
        await recorder.wait(1600)

        await finishClipRecording(recorder, outputs)
        await p.close()
      }
      finally {
        await ctx.close()
        await deleteWorkspaceViaAPI(hubUrl, adminToken, wsTiling)
      }
    })
  }
}

export async function captureRemoteWorkersClip(
  videoBrowser: Browser,
  hubUrl: string,
  adminToken: string,
  gatewayWorkerId: string,
  wsMain: string,
  sshDaemon: SshTestDaemonHandle,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return

  await cleanupSshHostsOnGateway(hubUrl, adminToken, gatewayWorkerId, sshDaemon)

  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('remote-workers-ssh', theme, async ({ slowdown, workSuffix }) => {
      // Clear any cached remote binary so each take demonstrates a real first-time
      // zero-install upload and smooth progress-bar progression.
      sshDaemon.clearRemoteBinaryCache()
      const workDir = join(runDir, `clip-workers-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      let openedRemoteTermId: string | undefined
      try {
        await presentSshMediaFixture(p, {
          sshAddr: sshDaemon.addr,
          sshUser: sshDaemon.sshUser,
          displayUser: 'dev',
          defaultHost: 'ml-train.internal',
          workerNames: ['gpu-devbox', 'ml-train'],
        })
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
        const recorder = await startClipRecording(p, outputs, theme, workDir, 300, { x: 140, y: 520 }, slowdown)
        // Beat 1: Establishing shot of the workspace with outbound gpu-devbox and Local online.
        await recorder.wait(1300)

        // Beat 2: Zoom onto the Workers section, pause so the viewer sees gpu-devbox and Local,
        // then click Connect SSH host.
        const gpuBox = await requireBox(gpuRow, 'gpu-devbox row')
        await recorder.zoomToRect(
          {
            x: 0,
            y: Math.max(0, gpuBox.y - 96),
            width: Math.max(360, gpuBox.width + 140),
            height: 300,
          },
          {
            padding: 32,
            maxZoom: 1.7,
            transitionMs: 550,
            settleMs: 700,
          },
        )
        const connectSshBtn = p.locator('[data-testid="sidebar-connect-ssh"]:visible').first()
        await recorder.clickLocator(connectSshBtn, 320)

        // Beat 3: Open Connect SSH host, pause briefly, zoom in, pick ml-train from ~/.ssh/config,
        // let the viewer see the populated target, and click Save & Connect.
        const sshDialog = p.locator('[data-testid="ssh-host-dialog"]').first()
        await sshDialog.waitFor({ state: 'visible', timeout: 10_000 })
        const mlAlias = sshDialog.locator('[data-testid="ssh-config-host-ml-train"]').first()
        await mlAlias.waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.wait(450)
        const sshDialogBox = await requireBox(sshDialog, 'connect SSH host dialog')
        await recorder.zoomToRect(sshDialogBox, {
          padding: 24,
          maxZoom: 1.38,
          transitionMs: 550,
          settleMs: 900,
        })
        await recorder.clickLocator(mlAlias, 320)
        await recorder.wait(900)
        // Slow down test-only sshtestd handshakes and execs during the SSH connect flow
        // so the viewer can read every progress stage instead of loopback finishing in a flash.
        await sshDaemon.setPacing({ handshakeDelayMs: 450, execDelayMs: 650 })
        await recorder.clickLocator(sshDialog.locator('[data-testid="ssh-host-save-connect"]'), 320)

        // Beat 4: First-contact OpenSSH TOFU verification — pause after opening, zoom in, dwell so
        // the viewer can read the fingerprint, then click Trust & connect.
        const keyDialog = p.locator('[data-testid="ssh-host-key-dialog"]').first()
        await keyDialog.waitFor({ state: 'visible', timeout: 20_000 })
        await keyDialog.locator('[data-testid="ssh-host-key-fingerprint"]').waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(400)
        const keyDialogBox = await requireBox(keyDialog, 'verify SSH host key dialog')
        await recorder.zoomToRect(keyDialogBox, {
          padding: 28,
          maxZoom: 1.5,
          transitionMs: 500,
          settleMs: 1800,
        })
        await recorder.clickLocator(keyDialog.locator('[data-testid="ssh-host-key-trust"]'), 320)

        // Reframe back onto Connect SSH host so its progress bar fills cleanly to 100% ("Connected")
        // before the dialog closes and we pan to the Workers sidebar.
        await keyDialog.waitFor({ state: 'hidden', timeout: 10_000 })
        await recorder.wait(200)
        const progressDialogBox = await sshDialog.boundingBox().catch(() => null)
        await recorder.zoomToRect(progressDialogBox ?? sshDialogBox, {
          padding: 36,
          maxZoom: 1.32,
          transitionMs: 420,
          settleMs: 0,
        })
        await sshDialog.waitFor({ state: 'hidden', timeout: 45_000 })
        await sshDaemon.setPacing({})
        await recorder.wait(450)

        // Beat 5: Pan to the Workers sidebar showing ml-train (SSH badge) online beside gpu-devbox.
        const mlRow = p.locator('[data-testid="worker-row"][data-ssh-host-id]:visible').filter({ hasText: 'ml-train' }).first()
        await mlRow.waitFor({ state: 'visible', timeout: 25_000 })
        await mlRow.locator('[data-testid="worker-ssh-badge"]').waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.zoomToRect(
          {
            x: 0,
            y: Math.max(0, gpuBox.y - 120),
            width: Math.max(360, gpuBox.width + 140),
            height: 310,
          },
          {
            padding: 28,
            maxZoom: 1.65,
            transitionMs: 550,
            settleMs: 1800,
          },
        )

        // Beat 6: Zoom back out, open New terminal..., pick ml-train in the Worker selector, set the
        // tab title to train-shell (distinct from the Worker name), pick ml-service, and run git status -sb.
        const firstTile = p.locator('[data-testid="tile"]').first()
        const tabMoreBtn = firstTile.locator(
          '[data-testid="tab-more-menu"]:visible, [data-testid="collapsed-new-tab-button"]:visible, [data-testid="collapsed-overflow-button"]:visible',
        ).first()
        await recorder.zoomOut({ transitionMs: 550, settleMs: 550 })
        await recorder.clickLocator(tabMoreBtn, 320)
        const newTermItem = p.getByRole('menuitem', { name: /New Terminal…/ }).first()
        await newTermItem.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(650)
        await recorder.clickLocator(newTermItem, 300)

        const launcher = p.locator('[data-testid="tab-launcher"]:visible')
        await launcher.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(450)
        const launcherBox = await requireBox(launcher, 'Terminal launcher')
        await recorder.zoomToRect(launcherBox, {
          padding: 24,
          maxZoom: 1.25,
          transitionMs: 550,
          settleMs: 600,
        })

        const workerTrigger = launcher.getByTestId('worker-select-menu-trigger')
        await recorder.clickLocator(workerTrigger, 320)
        const mlOption = launcher.getByTestId('worker-select-menu').getByRole('menuitemradio').filter({ hasText: 'ml-train' }).first()
        await mlOption.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(900)
        await recorder.clickLocator(mlOption, 300)
        await recorder.wait(600)

        const choosePrimary = launcher.getByTestId('choose-primary')
        if (await choosePrimary.isVisible().catch(() => false))
          await recorder.clickLocator(choosePrimary, 280)
        const titleInput = launcher.getByTestId('title-input')
        const homeBtn = launcher.getByTestId('directory-selector-home')
        await waitFor('ml-train home directory button enabled', async () => {
          return !(await homeBtn.isDisabled().catch(() => true))
        }, 15_000, 150)
        await recorder.clickLocator(homeBtn, 300)
        const mlServiceDir = launcher.getByText('ml-service', { exact: true }).first()
        await mlServiceDir.waitFor({ state: 'visible', timeout: 15_000 })
        await launcher.getByText('Loading...').waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
        await recorder.wait(500)
        await recorder.clickLocator(mlServiceDir, 300)
        const pathInput = launcher.getByPlaceholder('Enter path...')
        await waitFor('ml-service selected as working directory', async () => {
          const val = await pathInput.inputValue().catch(() => '')
          if (val.includes('ml-service'))
            return true
          await recorder.clickLocator(mlServiceDir, 300).catch(() => {})
          return false
        }, 10_000, 200)
        await recorder.wait(700)

        await recorder.clickLocator(launcher.getByRole('button', { name: 'Use Folder', exact: true }), 300)
        await recorder.clickLocator(launcher.getByTestId('launcher-options'), 280)
        await titleInput.fill('train-shell')
        await recorder.clickLocator(launcher.getByTestId('launch-terminal'), 320)
        await launcher.waitFor({ state: 'hidden', timeout: 15_000 })

        const remotePane = firstTile.locator('[data-terminal-id][data-active="true"]').first()
        await remotePane.waitFor({ state: 'visible', timeout: 15_000 })
        const remoteTermId = await remotePane.getAttribute('data-terminal-id')
        if (!remoteTermId)
          throw new Error('Remote terminal pane missing data-terminal-id')
        openedRemoteTermId = remoteTermId
        const remoteXterm = remotePane.locator('.xterm').first()
        await remoteXterm.waitFor({ state: 'visible', timeout: 15_000 })
        const readRemoteTerminalText = () => p.evaluate((id) => {
          const win = window as unknown as { __getTerminalTextById?: (termId: string) => string }
          if (typeof win.__getTerminalTextById === 'function')
            return win.__getTerminalTextById(id)
          return document.querySelector(`[data-terminal-id="${id}"] .xterm-rows`)?.textContent ?? ''
        }, remoteTermId)
        let lastRemoteText = ''
        try {
          await waitFor('remote ml-train shell prompt ready', async () => {
            lastRemoteText = await readRemoteTerminalText()
            return lastRemoteText.includes('dev@ml-train ml-service')
          }, 20_000, 150)
        }
        catch (err) {
          throw new Error(`Remote ml-train prompt did not appear (termId=${remoteTermId}, text=${JSON.stringify(lastRemoteText.slice(0, 400))})`, { cause: err })
        }
        await recorder.wait(500)
        const tileBox = await requireBox(firstTile, 'remote terminal tile')
        await recorder.zoomToRect(tileBox, {
          padding: 20,
          maxZoom: 1.38,
          transitionMs: 550,
          settleMs: 650,
        })
        // Park the cursor cleanly inside the lower area of the terminal so it never covers the prompt or output.
        await recorder.movePointer(tileBox.x + Math.min(260, tileBox.width * 0.65), tileBox.y + Math.min(210, tileBox.height * 0.45), 14, 280)
        await remotePane.locator('.xterm-helper-textarea').first().focus()
        await recorder.wait(250)
        await recorder.typeText('git status -sb', 95)
        await recorder.wait(350)
        await p.keyboard.press('Enter')
        let lastStatusText = ''
        try {
          await waitFor('remote git status shows config.yaml', async () => {
            lastStatusText = await readRemoteTerminalText()
            return lastStatusText.includes('config.yaml')
          }, 15_000, 150)
        }
        catch (err) {
          throw new Error(`Remote git status did not print config.yaml (text=${JSON.stringify(lastStatusText.slice(0, 400))})`, { cause: err })
        }
        await recorder.wait(2200)

        // Beat 7: Pull back to the full workspace and hold before the 1s crossfade back to frame 0.
        await recorder.zoomOut({ transitionMs: 650, settleMs: 1400 })

        await finishClipRecording(recorder, outputs)
      }
      finally {
        if (openedRemoteTermId) {
          const remoteTab = p.locator(`[data-testid="tab"]${tabIdSelector(openedRemoteTermId)}`).first()
          if ((await remoteTab.count()) > 0) {
            const layoutSaved = waitForLayoutSaved(p)
            const tabClose = remoteTab.locator('[data-testid="tab-close"]').first()
            await tabClose.evaluate((el: HTMLElement) => el.click())
            const confirmDialog = p.locator('dialog[open]').first()
            if (await confirmDialog.waitFor({ state: 'visible', timeout: 3_000 }).then(() => true, () => false)) {
              const confirmBtn = confirmDialog.locator('[data-testid="busy-tab-close-confirm"], button:has-text("Close Anyway"), button[data-variant="danger"]').last()
              await confirmBtn.click()
              await p.waitForTimeout(100)
              if (await confirmDialog.isVisible().catch(() => false))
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
        await sshDaemon.setPacing({}).catch(() => {})
        await p.close().catch(() => {})
        await ctx.close().catch(() => {})
        await cleanupSshHostsOnGateway(hubUrl, adminToken, gatewayWorkerId, sshDaemon)
      }
    })
  }
}

/** The prompt that the input-queue clip types, moves, and edits. */
const QUEUE_CLIP_PROMPT = 'Verify zero allocations under -race before merging.'

/** The words that the input-queue clip adds to its prompt in the edit. */
const QUEUE_CLIP_EDIT = ' Then update the benchmark table in README.md.'

export async function captureInputQueueClip(
  videoBrowser: Browser,
  hubUrl: string,
  adminToken: string,
  wsMain: string,
  claudeId: string,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  for (const theme of ['light', 'dark'] as const) {
    await recordThemeTake('input-queue-steering', theme, async ({ slowdown, workSuffix }) => {
      const workDir = join(runDir, `clip-queue-${theme}${workSuffix}`)
      const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
      try {
        await p.goto('/', { waitUntil: 'domcontentloaded' })
        const mainRow = p.locator(`[data-testid="workspace-item-${wsMain}"]:visible`).first()
        await mainRow.waitFor({ state: 'visible', timeout: 25_000 })
        if (await mainRow.getAttribute('data-active') !== 'true')
          await mainRow.getByTestId('workspace-title').click()
        const tab = p.locator(`[data-testid="tab"]${tabIdSelector(claudeId)}:visible`).first()
        await tab.waitFor({ state: 'visible', timeout: 25_000 })
        await tab.click()
        const queueRoot = p.locator('[data-testid="agent-input-queue"]:visible').first()
        await queueRoot.waitFor({ state: 'visible', timeout: 15_000 })

        const outputs = clipOutputs('input-queue-steering', theme)
        const recorder = await startClipRecording(p, outputs, theme, workDir, 300, undefined, slowdown)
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

        const pauseBtn = p.locator('[data-testid="queue-pause-button"]:visible').first()
        if (await pauseBtn.isVisible().catch(() => false)) {
          await recorder.clickLocator(pauseBtn)
          await recorder.wait(1200)
          await recorder.clickLocator(pauseBtn)
          await recorder.wait(900)
        }
        const scheduleTrigger = p.locator('[data-testid="schedule-send-trigger"]:visible').first()
        if (await scheduleTrigger.isVisible().catch(() => false)) {
          await recorder.clickLocator(scheduleTrigger)
          // The popover opens above the composer and reaches outside the zoomed view. Widen the
          // view to hold the queue, the composer, and the whole popover.
          const schedulePopover = p.locator('[data-testid="schedule-send-popover"]:visible').first()
          const popoverBox = await schedulePopover.waitFor({ state: 'visible', timeout: 10_000 }).then(() => schedulePopover.boundingBox(), () => null)
          await recorder.wait(300)
          const queueNow = await queueRoot.boundingBox()
          const editorNow = await editor.boundingBox()
          if (popoverBox && queueNow && editorNow) {
            await recorder.zoomToRect(unionRects(unionRects(queueNow, editorNow), popoverBox), {
              padding: 40,
              maxZoom: 1.55,
              transitionMs: 450,
              settleMs: 1400,
            })
          }
          await p.keyboard.press('Escape')
          await recorder.wait(750)
        }
        await recorder.clickLocator(editor)
        await recorder.wait(250)
        await recorder.typeText(QUEUE_CLIP_PROMPT, 52)
        await recorder.wait(750)
        // The queue chord: the send key steers into the running turn while
        // "Send and steer" is on, its default.
        await p.keyboard.press(`${MOD_KEY}+Alt+Enter`)
        const addedRow = queuedInputRow(p, QUEUE_CLIP_PROMPT).filter({ visible: true }).first()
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
          return text.includes(QUEUE_CLIP_PROMPT) && text.indexOf(QUEUE_CLIP_PROMPT) < text.indexOf('README.md')
        }, 10_000)
        await recorder.wait(1300)
        await recorder.clickLocator(addedRow.getByRole('button', { name: 'Edit', exact: true }))
        await waitFor('the edit loads the prompt into the composer', async () => (await editor.textContent() ?? '').includes(QUEUE_CLIP_PROMPT), 10_000)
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
        await recorder.typeText(QUEUE_CLIP_EDIT, 52)
        await recorder.wait(750)
        await p.keyboard.press(`${MOD_KEY}+Enter`)
        await waitFor('the edited prompt in the queue', async () => (await queueRoot.textContent() ?? '').includes(QUEUE_CLIP_EDIT.trim()), 10_000)
        await recorder.wait(1500)

        await recorder.zoomOut({ transitionMs: 550, settleMs: 1100 })

        await finishClipRecording(recorder, outputs)
      }
      finally {
        // Remove any prompt this take added so a retry or the next theme starts
        // from the same three-item queue.
        const added = queuedInputRow(p, QUEUE_CLIP_PROMPT).filter({ visible: true }).first()
        if (!p.isClosed() && await added.isVisible().catch(() => false)) {
          await added.getByRole('button', { name: 'Delete' }).first().click().catch(() => {})
          await added.getByRole('button', { name: 'Confirm delete?' }).first().click().catch(() => {})
          await added.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
        }
        await p.close().catch(() => {})
        await ctx.close()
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
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'default' },
      }),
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
          const recorder = await startClipRecording(p, outputs, theme, workDir, 0, async () => {
            const scroller = chatScrollContainer(p)
            const scrollerBox = await requireBox(scroller, 'transcript navigation chat scroller')
            await lightScrollRail(p, rail, scrollerBox, 'scroll rail lit before frame 0')
            return {
              x: scrollerBox.x + scrollerBox.width / 2,
              y: scrollerBox.y + scrollerBox.height / 2,
            }
          }, slowdown)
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
 * visible, toggles Cache Read off and back on to rescale the daily stacked bar chart, switches to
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
          return Boolean(hero && hero.trim() !== '' && hero.trim() !== '—' && hero.trim() !== '0' && hasLimits)
        }, 15_000)

        const outputs = clipOutputs('usage-dashboard', theme)
        const overviewBtnBox = await requireBox(modeGroup.getByRole('radio', { name: 'Overview' }), 'usage overview mode radio')
        const recorder = await startClipRecording(p, outputs, theme, workDir, 300, {
          x: overviewBtnBox.x + overviewBtnBox.width / 2,
          y: overviewBtnBox.y + overviewBtnBox.height / 2,
        }, slowdown)
        await recorder.wait(1200)

        // Toggle Cache Read off to rescale the stacked chart for uncached input, output & reasoning,
        // then restore it.
        const cacheReadChip = usageView.locator('[data-testid="usage-stacked-chart"] [data-series="cacheRead"]:visible').first()
        await recorder.clickLocator(cacheReadChip, 420)
        await recorder.wait(1500)
        await recorder.clickLocator(cacheReadChip, 340)
        await recorder.wait(700)

        // Switch to Limits mode to inspect rolling quota windows, pace ticks, and credit balance.
        await recorder.clickLocator(modeGroup.getByRole('radio', { name: 'Limits' }), 420)
        await usageView.getByTestId('usage-rolling-windows-grid').waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(1900)

        // Switch to Sessions mode and expand the first session to show per-turn token buckets.
        await recorder.clickLocator(modeGroup.getByRole('radio', { name: 'Sessions' }), 360)
        const firstSessionToggle = usageView.locator('[data-testid^="usage-session-toggle-"]:visible').first()
        await firstSessionToggle.waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.wait(500)
        await recorder.clickLocator(firstSessionToggle, 420)
        await usageView.locator('[data-testid^="usage-session-turns-"]:visible table').first().waitFor({ state: 'visible', timeout: 15_000 })
        await recorder.wait(1800)

        // Open the frosted sidebar Usage Limits quick popover, then dismiss it and return to
        // Overview so the clip loops smoothly back to Frame 0.
        await recorder.clickLocator(stripTrigger, 480)
        const quickPopover = p.locator('[data-testid="usage-quick-popover"]:visible').first()
        await quickPopover.waitFor({ state: 'visible', timeout: 10_000 })
        await recorder.wait(1800)
        await p.keyboard.press('Escape')
        await quickPopover.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
        await recorder.wait(300)

        await recorder.clickLocator(modeGroup.getByRole('radio', { name: 'Overview' }), 420)
        await recorder.wait(1300)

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
