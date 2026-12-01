/**
 * The clips of the site media generator (generate-site-media.ts). Each clip opens its own 2x page,
 * records it through siteVideoRecorder.ts, and writes the files that clipOutputs states.
 */

import type { Browser, BrowserContext, Locator, Page } from '@playwright/test'
import type { FixtureRepos } from './siteFixtures'
import type { ClipRect } from './sitePageHelpers'
import type { RecorderOutputs } from './siteVideoRecorder'
import { basename, join } from 'node:path'
import { AgentProvider } from '../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, getTestChannel, openAgentViaAPI } from '../tests/e2e/helpers/api'
import { EPISODE_HEADER, EPISODE_HEADER_BACK, EPISODE_HEADER_NEXT_PROMPT, EPISODE_HEADER_PREVIOUS_PROMPT, EPISODE_HEADER_TOGGLE, OUTLINE, OUTLINE_CLOSE, OUTLINE_EPISODE, OUTLINE_EPISODE_TOGGLE, OUTLINE_FILTER_INPUT } from '../tests/e2e/helpers/chatOutline'
import { LENS, LENS_CURRENT_ROW, RAIL, RAIL_MARK } from '../tests/e2e/helpers/chatScrollRail'
import { cssAttributeValue } from '../tests/e2e/helpers/cssAttribute'
import { E2E_BROWSER_HOST } from '../tests/e2e/helpers/hubTransport'
import { deliberateWorkingDir } from '../tests/e2e/helpers/providerWorkingDir'
import { queuedInputRow } from '../tests/e2e/helpers/steer'
import { tabIdSelector } from '../tests/e2e/helpers/tabSelectors'
import { chatScrollContainer, visibleOnly } from '../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../tests/e2e/helpers/workerTabs'
import { FLEET_AGENTS, TRANSCRIPT_NAV_PROMPT_COUNT, TRANSCRIPT_NAV_TURNS, WORKSPACE_TAB_TURNS } from './siteFleetScript'
import { activeTab, CLIP_VIEWPORT, closeQuakeTerminal, composer, execFileAsync, hideSiteMediaTooltips, installRegisterWorkerRoutes, MOD_KEY, openFileTabInTile, openQuakeTerminalForDemo, OUT_DIR, parseSessionCookie, presentWorkerAsLinuxHost, requireBox, requireTileId, resetLeftSidebarScroll, seedTranscriptNavSteps, sendToTile, settleSyntaxColors, tileAnswered, typeComposerAndSend, unionRects, usePlainBusyText, VIDEOS_OUT_DIR, waitFor, waitForLayoutSaved, waitForTheme, waitForTileAnswer } from './sitePageHelpers'
import { SiteVideoRecorder } from './siteVideoRecorder'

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
  initialPointer?: { x: number, y: number },
): Promise<SiteVideoRecorder> {
  await waitForTheme(page, theme)
  await resetLeftSidebarScroll(page)
  await page.waitForTimeout(settleMs)
  await settleSyntaxColors(page, `${basename(outputs.smallVideo, '.mp4')} clip`)
  return SiteVideoRecorder.start(page, {
    workDir,
    viewport: CLIP_VIEWPORT,
    scaleFactor: 2,
    ...(initialPointer
      ? { initialPointer }
      : {}),
  })
}

/** Encode the recording into the files of `outputs`, and say so. */
async function finishClipRecording(recorder: SiteVideoRecorder, outputs: RecorderOutputs): Promise<void> {
  await recorder.finish(outputs)
  console.log(`  wrote ${basename(outputs.smallVideo)}`)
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
  const adminCookie = parseSessionCookie(adminToken)
  const ctx = await videoBrowser.newContext({
    baseURL: hubUrl,
    viewport: CLIP_VIEWPORT,
    deviceScaleFactor: 2,
    colorScheme: theme,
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
    // A new workspace for each theme, so that both recordings start from the same transcripts.
    const wsFleet = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout hardening')
    const workDir = join(runDir, `clip-fleet-${theme}`)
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
      // Frame 0 has the focus on the first agent and on its composer, where the clip types first,
      // so the first prompt needs no click.
      await activeTab(tiles.first()).click()
      await composer(p).click()

      const outputs = clipOutputs('agent-fleet', theme)
      const recorder = await startClipRecording(p, outputs, theme, workDir, 450)
      await recorder.wait(700)

      // Type one prompt for each agent: a click on the tab of the agent, then the prompt in the
      // composer. The first agent has the focus from frame 0 on. Each agent starts while the next
      // prompt is typed, so all three work at the same time.
      for (const [index, agent] of FLEET_AGENTS.entries()) {
        if (index > 0) {
          await recorder.clickLocator(activeTab(tiles.nth(index)))
          await recorder.clickLocator(composer(p))
        }
        await p.keyboard.type(agent.prompt, { delay: 16 })
        await recorder.wait(220)
        await p.keyboard.press(`${MOD_KEY}+Enter`)
        await recorder.wait(320)
      }
      await waitFor('every agent of the fleet answered and is idle', async () => {
        for (const [index, agent] of FLEET_AGENTS.entries()) {
          if (!await tileAnswered(tiles.nth(index), agent.marker))
            return false
        }
        return true
      }, 60_000, 200)
      await recorder.wait(1400)
      // Each pane follows its own output. A pane that left the bottom of its conversation shows
      // the "Scroll to bottom" button and hides the end of its answer, which is a defect of the app.
      if (await p.getByRole('button', { name: 'Scroll to bottom' }).count() > 0)
        throw new Error('A pane of the agent-fleet clip left the bottom of its conversation while its agent answered.')

      await finishClipRecording(recorder, outputs)
      await p.close()
    }
    finally {
      await ctx.close()
      await deleteWorkspaceViaAPI(hubUrl, adminToken, wsFleet)
    }
  }
}

/**
 * The tabs that the parallel-worktrees clip switches to, in order, with a text of the answer that
 * each one shows and the time that the clip stays on it. Each tab shows another kind of work (see
 * WORKSPACE_TAB_TURNS).
 */
const PARALLEL_WORKTREE_TABS = [
  { label: 'Token refresh', marker: WORKSPACE_TAB_TURNS.antigravity.marker, dwellMs: 1400 },
  { label: 'Webhook HMAC', marker: WORKSPACE_TAB_TURNS.codex.marker, dwellMs: 1600 },
  { label: 'Retry jitter', marker: 'All retry package tests passed', dwellMs: 900 },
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
    const workDir = join(runDir, `clip-parallel-${theme}`)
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
      const recorder = await startClipRecording(p, outputs, theme, workDir, 300)
      await recorder.wait(650)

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
            { padding: 36, maxZoom: 1.65, transitionMs: 450 },
          )
        }
        await recorder.clickLocator(diffToolbar.getByText('Split', { exact: true }))
        await recorder.wait(950)
        await recorder.clickLocator(diffToolbar.getByText('Unified', { exact: true }))
        await recorder.wait(550)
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
          { padding: 32, maxZoom: 1.65, transitionMs: 650 },
        )
      }
      // Switch to each worktree's tab from the tree. The first switch happens in the tree view, and
      // the camera then pulls back, so each tab shows its own kind of work in full: a shell command,
      // a plan with its to-do list, and an edit with its test run.
      for (const [index, { label, marker, dwellMs }] of PARALLEL_WORKTREE_TABS.entries()) {
        await recorder.clickLocator(treeLeaf(wsChildren, label))
        await waitForTileAnswer(agentTile, marker)
        if (index === 0) {
          await recorder.wait(500)
          await recorder.zoomOut({ transitionMs: 450 })
        }
        await recorder.wait(dwellMs)
      }

      // Reveal the Quake terminal across the full workspace, then dismiss it.
      await p.keyboard.press('Control+Backquote')
      await recorder.wait(1100)
      await p.keyboard.press('Control+Backquote')
      await recorder.wait(650)

      await finishClipRecording(recorder, outputs)
      await p.close()
    }
    finally {
      await ctx.close()
    }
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

    const workDir = join(runDir, `clip-tiling-${theme}`)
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
      const recorder = await startClipRecording(p, outputs, theme, workDir, 450)
      await recorder.wait(750)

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
        { padding: 40, maxZoom: 1.75, transitionMs: 450 },
      )
      const splitSaved = waitForLayoutSaved(p)
      await recorder.clickLocator(splitVerticalBtn)
      await waitFor('2 side-by-side tiles visible', async () => (await p.locator('[data-testid="tile"]').count()) === 2, 10_000)
      await splitSaved
      // A split leaves the new tile empty. Put a file into it, as a user would next.
      const rightTile = p.locator('[data-testid="tile"]').nth(1)
      await openFileTabInTile(channel, workerId, wsTiling, await requireTileId(rightTile, 'right tile'), wtRetryJitter, tileFiles[0]!)
      await rightTile.locator('[data-testid="tab"]:visible').first().waitFor({ state: 'visible', timeout: 15_000 })
      await recorder.wait(350)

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
        { padding: 40, maxZoom: 1.75, transitionMs: 320 },
      )
      await recorder.clickLocator(makeGridBtn)
      const gridPopover = p.locator('[data-testid="grid-size-popover"]:visible').first()
      await gridPopover.waitFor({ state: 'visible', timeout: 8_000 })
      await recorder.hoverLocator(gridPopover.locator('[data-testid="grid-size-cell-0-0"]'), 150)
      await recorder.wait(160)
      await recorder.hoverLocator(gridPopover.locator('[data-testid="grid-size-cell-0-1"]'), 150)
      await recorder.wait(160)
      const cell2x2 = gridPopover.locator('[data-testid="grid-size-cell-1-1"]')
      await recorder.hoverLocator(cell2x2, 170)
      await recorder.wait(450)

      const gridSaved = waitForLayoutSaved(p)
      await recorder.clickLocator(cell2x2, 100)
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
      await recorder.wait(200)
      await recorder.zoomOut({ transitionMs: 480 })
      await recorder.wait(1100)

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
        { padding: 48, maxZoom: 1.7, transitionMs: 450 },
      )
      const popSaved = waitForLayoutSaved(p)
      await recorder.clickLocator(popOutBtn)
      const floatWin = p.locator('[data-testid="floating-window"]').first()
      await floatWin.waitFor({ state: 'visible', timeout: 10_000 })
      await popSaved
      await recorder.wait(250)
      await recorder.zoomOut({ transitionMs: 450 })
      await recorder.wait(350)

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
        380,
      )
      await moveSaved
      await recorder.wait(250)

      const movedTitleBox = await requireBox(titleBar, 'moved floating agent titlebar')
      await recorder.movePointer(movedTitleBox.x + movedTitleBox.width / 2, movedTitleBox.y + movedTitleBox.height / 2, 8, 140)
      const opacitySaved = waitForLayoutSaved(p)
      // Lower opacity to 65% (7 wheel-down ticks at 5% each) so the 2x2 grid behind the
      // translucent floating window is unmistakably visible while chat text stays legible.
      for (let i = 0; i < 7; i++) {
        await p.mouse.wheel(0, 120)
        await recorder.wait(100)
      }
      await waitFor('floating window opacity lowered to ~65%', async () => {
        const opacity = await floatWin.evaluate(el => Number.parseFloat(getComputedStyle(el).opacity || '1'))
        return opacity <= 0.67 && opacity >= 0.58
      }, 10_000)
      await opacitySaved
      await recorder.wait(850)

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
      await recorder.movePointer(dragStartX, dragStartY, 10, 180)
      await recorder.wait(80)
      await p.mouse.down()
      // Move past GuardedPointerSensor's 10px activation distance first, then glide
      // smoothly to the top-right grid tile's tab bar.
      await recorder.movePointer(dragStartX + 18, dragStartY - 8, 6, 120)
      await recorder.movePointer(dropX, dropY, 20, 480)
      await recorder.wait(220)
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
      await recorder.wait(950)

      await finishClipRecording(recorder, outputs)
      await p.close()
    }
    finally {
      await ctx.close()
      await deleteWorkspaceViaAPI(hubUrl, adminToken, wsTiling)
    }
  }
}

export async function captureRemoteWorkersClip(
  videoBrowser: Browser,
  hubUrl: string,
  adminToken: string,
  wsMain: string,
  runDir: string,
): Promise<void> {
  if (!await hasFfmpeg())
    return
  for (const theme of ['light', 'dark'] as const) {
    const workDir = join(runDir, `clip-workers-${theme}`)
    const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
    try {
      await installRegisterWorkerRoutes(p)
      await presentWorkerAsLinuxHost(p, 'gpu-devbox')
      await p.goto('/', { waitUntil: 'domcontentloaded' })
      const mainRow = p.locator(`[data-testid="workspace-item-${wsMain}"]:visible`).first()
      await mainRow.waitFor({ state: 'visible', timeout: 25_000 })
      if (await mainRow.getAttribute('data-active') !== 'true')
        await mainRow.getByTestId('workspace-title').click()
      const gpuRow = p.locator('[data-testid="worker-row"]:visible').filter({ hasText: 'gpu-devbox' }).first()
      await gpuRow.waitFor({ state: 'visible', timeout: 20_000 })

      const outputs = clipOutputs('remote-workers-tunnels', theme)
      // Start the pointer inside the left sidebar above Workers so its first move never sweeps
      // across Tile 0's scroll rail at viewport center (which would flash the Hover Lens).
      const recorder = await startClipRecording(p, outputs, theme, workDir, 300, { x: 140, y: 520 })
      await recorder.wait(600)

      // Zoom onto the Workers sidebar and open the gpu-devbox context menu.
      const gpuBox = await requireBox(gpuRow, 'gpu-devbox row')
      await recorder.zoomToRect(
        {
          x: 0,
          y: Math.max(0, gpuBox.y - 90),
          width: Math.max(360, gpuBox.width + 140),
          height: 300,
        },
        { padding: 36, maxZoom: 1.75, transitionMs: 450 },
      )
      await recorder.hoverLocator(gpuRow)
      await recorder.clickLocator(gpuRow.locator('[aria-expanded]').first())
      await p.getByRole('menuitem', { name: 'Deregister...', exact: true }).first().waitFor({ state: 'visible', timeout: 10_000 })
      // Long enough to read the four facts of the Worker at the top of the menu.
      await recorder.wait(1600)
      await p.keyboard.press('Escape')
      await recorder.wait(400)

      // Open the Register worker dialog and pan to its title, its POSIX/PowerShell toggle, and
      // its registration commands (cropping the bottom button row so the commands are large and
      // legible).
      await recorder.clickLocator(p.locator('[data-testid="sidebar-register-worker"]:visible').first())
      const regDialog = p.getByRole('dialog', { name: 'Register worker' })
      await regDialog.waitFor({ state: 'visible', timeout: 10_000 })
      await regDialog.getByTestId('registration-command').waitFor({ state: 'visible', timeout: 10_000 })
      const regDialogBox = await requireBox(regDialog, 'register worker dialog')
      await recorder.zoomToRect(
        {
          x: regDialogBox.x + 12,
          y: regDialogBox.y + 8,
          width: regDialogBox.width - 24,
          height: Math.round(regDialogBox.height * 0.68),
        },
        { padding: 20, maxZoom: 1.65, transitionMs: 480 },
      )
      await recorder.wait(900)

      const psTab = regDialog.getByRole('radio', { name: 'PowerShell' })
      if (await psTab.isVisible().catch(() => false)) {
        await recorder.clickLocator(psTab)
        await recorder.wait(950)
      }
      const posixTab = regDialog.getByRole('radio', { name: 'POSIX' })
      if (await posixTab.isVisible().catch(() => false)) {
        await recorder.clickLocator(posixTab)
        await recorder.wait(650)
      }

      await recorder.clickLocator(regDialog.getByRole('button', { name: 'Close', exact: true }))
      await regDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
      await recorder.zoomOut({ transitionMs: 450 })
      await recorder.wait(550)

      await finishClipRecording(recorder, outputs)
      await p.close()
    }
    finally {
      await ctx.close()
    }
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
    const workDir = join(runDir, `clip-queue-${theme}`)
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
      const recorder = await startClipRecording(p, outputs, theme, workDir, 300)
      await recorder.wait(600)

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
          { padding: 48, maxZoom: 1.55, transitionMs: 450 },
        )
      }

      const pauseBtn = p.locator('[data-testid="queue-pause-button"]:visible').first()
      if (await pauseBtn.isVisible().catch(() => false)) {
        await recorder.clickLocator(pauseBtn)
        await recorder.wait(850)
        await recorder.clickLocator(pauseBtn)
        await recorder.wait(650)
      }
      const scheduleTrigger = p.locator('[data-testid="schedule-send-trigger"]:visible').first()
      if (await scheduleTrigger.isVisible().catch(() => false)) {
        await recorder.clickLocator(scheduleTrigger)
        // The popover opens above the composer and reaches outside the zoomed view. Widen the
        // view to hold the queue, the composer, and the whole popover.
        const schedulePopover = p.locator('[data-testid="schedule-send-popover"]:visible').first()
        const popoverBox = await schedulePopover.waitFor({ state: 'visible', timeout: 10_000 }).then(() => schedulePopover.boundingBox(), () => null)
        const queueNow = await queueRoot.boundingBox()
        const editorNow = await editor.boundingBox()
        if (popoverBox && queueNow && editorNow)
          await recorder.zoomToRect(unionRects(unionRects(queueNow, editorNow), popoverBox), { padding: 40, maxZoom: 1.55, transitionMs: 300 })
        await recorder.wait(1050)
        await p.keyboard.press('Escape')
        await recorder.wait(500)
      }
      await recorder.clickLocator(editor)
      await p.keyboard.type(QUEUE_CLIP_PROMPT, { delay: 22 })
      await recorder.wait(550)
      await p.keyboard.press(`${MOD_KEY}+Enter`)
      const addedRow = queuedInputRow(p, QUEUE_CLIP_PROMPT).filter({ visible: true }).first()
      await addedRow.waitFor({ state: 'visible', timeout: 10_000 })
      // The queue grew by one row. Keep the queue and the composer in the view.
      await recorder.zoomToRect(unionRects(await requireBox(queueRoot, 'agent input queue'), await requireBox(editor, 'composer')), { padding: 40, maxZoom: 1.55, transitionMs: 300 })
      await recorder.wait(500)

      // Move the new prompt ahead of the README prompt, then edit it. Both steps change only the
      // prompt that this take added, so deleting that prompt below restores the queue of the next take.
      await recorder.clickLocator(addedRow.getByRole('button', { name: 'Move Up', exact: true }))
      await waitFor('the new prompt moves ahead of the README prompt', async () => {
        const text = await queueRoot.textContent() ?? ''
        return text.includes(QUEUE_CLIP_PROMPT) && text.indexOf(QUEUE_CLIP_PROMPT) < text.indexOf('README.md')
      }, 10_000)
      await recorder.wait(900)
      await recorder.clickLocator(addedRow.getByRole('button', { name: 'Edit', exact: true }))
      await waitFor('the edit loads the prompt into the composer', async () => (await editor.textContent() ?? '').includes(QUEUE_CLIP_PROMPT), 10_000)
      await recorder.wait(450)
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
      await p.keyboard.type(QUEUE_CLIP_EDIT, { delay: 22 })
      await recorder.wait(500)
      await p.keyboard.press(`${MOD_KEY}+Enter`)
      await waitFor('the edited prompt in the queue', async () => (await queueRoot.textContent() ?? '').includes(QUEUE_CLIP_EDIT.trim()), 10_000)
      await recorder.wait(1000)

      await recorder.zoomOut({ transitionMs: 450 })
      await recorder.wait(550)

      await finishClipRecording(recorder, outputs)

      // Remove the prompt that the light take added, moved, and edited, so the dark take starts
      // from the same three-item queue.
      if (theme === 'light') {
        await addedRow.getByRole('button', { name: 'Delete' }).first().click()
        await addedRow.getByRole('button', { name: 'Confirm delete?' }).first().click()
        await addedRow.waitFor({ state: 'hidden', timeout: 5_000 })
      }
      await p.close()
    }
    finally {
      await ctx.close()
    }
  }
}

/**
 * The transcript navigation clip: demonstrates the two-lane scroll rail, clickable hover lens
 * with discrete wheel-stepping across landmarks, docked outline panel with episode expansion,
 * filter pills, live prompt search, and returning with the floating Back chip.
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

  for (const theme of ['light', 'dark'] as const) {
    const wsNav = await createWorkspaceViaAPI(hubUrl, adminToken, 'Payment gateway audit')
    const workDir = join(runDir, `clip-navigation-${theme}`)
    const { ctx, page: p } = await openVideoPage(videoBrowser, hubUrl, adminToken, theme)
    try {
      await openAgentViaAPI(server, wsNav, deliberateWorkingDir(repos.wtRetryJitter, reason), {
        ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
          optionValues: { permissionMode: 'default' },
        }),
        title: 'Gateway audit',
      })
      await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsNav, 1, 45_000)

      await p.goto('/', { waitUntil: 'domcontentloaded' })
      const wsRow = p.locator(`[data-testid="workspace-item-${wsNav}"]:visible`).first()
      await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
      if (await wsRow.getAttribute('data-active') !== 'true')
        await wsRow.getByTestId('workspace-title').click()
      const tile = p.locator('[data-testid="tile"]').first()
      await tile.waitFor({ state: 'visible', timeout: 20_000 })

      // Seed the rich gateway audit turns so the rail populates reader, attention, and center-spine density.
      await seedTranscriptNavSteps(p, tile, TRANSCRIPT_NAV_TURNS)

      const rail = visibleOnly(p.locator(RAIL))
      await rail.waitFor({ state: 'visible', timeout: 15_000 })
      await waitFor('reader marks and density cells on the scroll rail', async () => {
        const readerCount = await visibleOnly(p.locator(`${RAIL_MARK}[data-lane="reader"]`)).count()
        const densityCount = await visibleOnly(p.locator('[data-testid="chat-scroll-rail-density"]')).count()
        return readerCount >= TRANSCRIPT_NAV_PROMPT_COUNT - 2 && densityCount > 0
      }, 15_000)

      // Settle theme and syntax colors first, then scroll slightly so frame 0 (poster) captures the lit rail.
      const outputs = clipOutputs('transcript-navigation', theme)
      await waitForTheme(p, theme)
      await resetLeftSidebarScroll(p)
      await settleSyntaxColors(p, `${basename(outputs.smallVideo, '.mp4')} clip`)

      const scroller = chatScrollContainer(p)
      const scrollerBox = await requireBox(scroller, 'transcript navigation chat scroller')
      await p.mouse.move(scrollerBox.x + scrollerBox.width / 2, scrollerBox.y + scrollerBox.height / 2)
      await p.mouse.wheel(0, -140)
      await waitFor('scroll rail lit before frame 0', async () => {
        return (await rail.evaluate(el => getComputedStyle(el).opacity)) === '1'
      }, 5_000)

      const recorder = await SiteVideoRecorder.start(p, {
        workDir,
        viewport: CLIP_VIEWPORT,
        scaleFactor: 2,
      })
      await recorder.wait(450)

      // 1. Hover the first reader mark on the rail to open the clickable Hover Lens.
      const firstReaderMark = visibleOnly(p.locator(`${RAIL_MARK}[data-lane="reader"]`)).first()
      await recorder.hoverLocator(firstReaderMark, 260)
      const lens = visibleOnly(p.locator(LENS))
      await lens.waitFor({ state: 'visible', timeout: 10_000 })

      // Zoom smoothly onto the upper-right region (EpisodeHeader, Hover Lens, and scroll rail).
      const lensBox = await requireBox(lens, 'rail hover lens')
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
      await recorder.zoomToRect(lensRegion, { padding: 36, maxZoom: 1.45, transitionMs: 420 })
      await recorder.wait(650)

      // 2. Glide across the hover bridge onto the Hover Lens, step two landmarks by wheel, and click.
      const lensBoxNow = await requireBox(lens, 'rail hover lens after zoom')
      await recorder.movePointer(lensBoxNow.x + lensBoxNow.width * 0.65, lensBoxNow.y + lensBoxNow.height * 0.45, 8, 110)
      await recorder.wait(320)
      await p.mouse.wheel(0, 120)
      await recorder.wait(580)
      await p.mouse.wheel(0, 120)
      await recorder.wait(650)

      const currentLensRow = visibleOnly(p.locator(LENS_CURRENT_ROW)).first()
      await recorder.clickLocator(currentLensRow, 180)
      const headerBackBtn = visibleOnly(p.locator(EPISODE_HEADER_BACK))
      await waitFor('episode header Back button enabled', () => headerBackBtn.isEnabled(), 10_000)
      await recorder.wait(550)

      // 3. Step between prompts using the docked EpisodeHeader previous/next buttons while zoomed in.
      const headerPrevBtn = visibleOnly(p.locator(EPISODE_HEADER_PREVIOUS_PROMPT))
      const headerNextBtn = visibleOnly(p.locator(EPISODE_HEADER_NEXT_PROMPT))
      await recorder.clickLocator(headerPrevBtn, 220)
      await recorder.wait(600)
      await recorder.clickLocator(headerNextBtn, 180)
      await recorder.wait(500)
      await recorder.clickLocator(headerNextBtn, 140)
      await recorder.wait(600)

      // 4. Zoom back out briefly, open the docked Outline panel, and zoom onto the Outline UI
      //    so the filter pills, search input, and expanded episode tree are easy to read.
      await recorder.zoomOut({ transitionMs: 420 })
      await recorder.wait(220)

      await recorder.clickLocator(visibleOnly(p.locator(EPISODE_HEADER_TOGGLE)), 220)
      const outline = visibleOnly(p.locator(OUTLINE))
      await outline.waitFor({ state: 'visible', timeout: 10_000 })
      const outlineBox = await requireBox(outline, 'docked outline panel')
      const headerBoxForOutline = await requireBox(visibleOnly(p.locator(EPISODE_HEADER)), 'episode header for outline zoom')
      const outlineRegion = unionRects(outlineBox, {
        x: Math.max(headerBoxForOutline.x, outlineBox.x - 160),
        y: headerBoxForOutline.y,
        width: outlineBox.width + 180,
        height: outlineBox.y + outlineBox.height - headerBoxForOutline.y + 24,
      })
      await recorder.zoomToRect(outlineRegion, { padding: 32, maxZoom: 1.65, transitionMs: 420 })
      await recorder.wait(450)

      // Expand the first episode to show the vertical tree guide and nested turn entry.
      const firstToggle = outline.locator(OUTLINE_EPISODE_TOGGLE).first()
      await recorder.clickLocator(firstToggle, 200)
      await recorder.wait(850)

      // Switch to the "Needs you" filter pill, then back to "All" and live-filter by prompt text.
      await recorder.clickLocator(outline.getByRole('radio', { name: 'Needs you' }), 200)
      await recorder.wait(850)
      await recorder.clickLocator(outline.getByRole('radio', { name: 'All' }), 180)
      await recorder.wait(350)

      const filterInput = outline.locator(OUTLINE_FILTER_INPUT)
      await recorder.clickLocator(filterInput, 180)
      await p.keyboard.type('webhook', { delay: 42 })
      await waitFor('outline filtered to webhook episode', async () => {
        return (await outline.locator(OUTLINE_EPISODE).count()) === 1
      }, 10_000)
      await recorder.wait(750)

      // Jump to the filtered episode, close the outline, zoom out, and return via the header Back button.
      await recorder.clickLocator(outline.locator(OUTLINE_EPISODE).first(), 200)
      await recorder.wait(450)
      await recorder.clickLocator(outline.locator(OUTLINE_CLOSE), 200)
      await outline.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
      await recorder.zoomOut({ transitionMs: 420 })
      await recorder.wait(300)

      await recorder.clickLocator(headerBackBtn, 240)
      await waitFor('episode header Back button disabled after returning', async () => !(await headerBackBtn.isEnabled()), 10_000)
      await recorder.wait(950)

      await finishClipRecording(recorder, outputs)
      await p.close()
    }
    finally {
      await ctx.close()
      await deleteWorkspaceViaAPI(hubUrl, adminToken, wsNav).catch(() => {})
    }
  }
}
