/**
 * Deterministic documentation screenshot and clip generator for https://leapmux.dev.
 *
 * Boots a real isolated LeapMux Hub + Worker + embedded SolidJS frontend
 * (`./leapmux`), registers a second online Worker (`gpu-devbox`), builds a
 * deterministic fixture Git repository with linked worktrees, scripts realistic
 * Claude Code / Codex / Antigravity sessions against the local mock model
 * server (zero network calls, zero API keys), drives a real xterm.js terminal,
 * floating windows, Quake-mode terminal, input queue, Markdown/diff viewers,
 * dialogs, context menus, Preferences panels, mobile layout, login screen, and
 * a Browser tab that an agent drives, and captures Retina (2x) light & dark PNGs
 * into `site/static/images/docs/`.
 *
 * Run explicitly by developers when the UI or fixtures change:
 *   task generate-site-media
 */

import type { Browser, BrowserContext, Locator, Page } from '@playwright/test'
import type { ChildProcess } from 'node:child_process'
import type { SshTestDaemonHandle } from '../tests/e2e/helpers/sshFixture'
import type { ScreenshotGroup } from './siteMediaSelection'
import type { ClipRect } from './sitePageHelpers'
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { chmodSync, mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { delimiter, join, resolve } from 'node:path'
import process from 'node:process'
import { AgentProvider } from '../src/generated/proto/leapmux/v1/agent_pb'
import { AppClientType, AppVisibility } from '../src/generated/proto/leapmux/v1/app_pb'
import { Scope } from '../src/generated/proto/leapmux/v1/scope_pb'
import { TabFileViewMode, TabInsertion } from '../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerTerminalService } from '../src/generated/proto/leapmux/v1/terminal_pb'
import { WorkerBrowserAgentPolicy } from '../src/generated/proto/leapmux/v1/worker_system_pb'
import { accountStorageKey, KEY_KEY_PINS, storageAccountFor } from '../src/lib/browserStorage'
import { agentOpenOptions } from '../tests/e2e/agentSettings'
import { closeTestChannels, createWorkspaceViaAPI, deleteWorkspaceViaAPI, elevatedAdminSessionViaAPI, getTestChannel, listWorkersViaAPI, mintRegistrationKeyViaAPI, openAgentViaAPI, setWorkerBrowserPolicyViaAPI, waitForNewOnlineWorkerViaAPI } from '../tests/e2e/helpers/api'
import { browserFrameSeq, browserPane, browserTabs } from '../tests/e2e/helpers/browserTabs'
import { EPISODE_HEADER, EPISODE_HEADER_BACK, EPISODE_HEADER_TOGGLE, OUTLINE, OUTLINE_CLOSE, OUTLINE_EPISODE, OUTLINE_EPISODE_TOGGLE, READ_DIVIDER, READ_MARKER_PILL } from '../tests/e2e/helpers/chatOutline'
import { LENS, LENS_CURRENT_ROW, LENS_HINT, RAIL_CARET, RAIL_MARK, RAIL_READ_LINE, THUMB } from '../tests/e2e/helpers/chatScrollRail'
import { finishCleanup } from '../tests/e2e/helpers/cleanup'
import { installDesktopBridgeMock } from '../tests/e2e/helpers/desktopProxyMock'
import { E2E_BROWSER_HOST } from '../tests/e2e/helpers/hubTransport'
import { extendMockModelScenario } from '../tests/e2e/helpers/mockModelScenario'
import { AMBIENT_SCENARIO_ID } from '../tests/e2e/helpers/mockModelScript'
import { authorizeURL, LOOPBACK_REDIRECT_URI, registerAppViaAPI } from '../tests/e2e/helpers/oauthApps'
import { stopProcess } from '../tests/e2e/helpers/process'
import { trackProcess } from '../tests/e2e/helpers/processRegistry'
import { askUserQuestionToolCall, bashToolCall, editToolCall, readToolCall, updateTodosToolCall } from '../tests/e2e/helpers/providerToolCalls'
import { deliberateWorkingDir } from '../tests/e2e/helpers/providerWorkingDir'
import { hubSpawnEnv } from '../tests/e2e/helpers/server'
import { startSshTestDaemon, waitForWorkerSshEnabled } from '../tests/e2e/helpers/sshFixture'
import { readEntry, writeEntry } from '../tests/e2e/helpers/storage'
import { startSuiteServer } from '../tests/e2e/helpers/suiteServer'
import { tabIdSelector } from '../tests/e2e/helpers/tabSelectors'
import { touchSwipe } from '../tests/e2e/helpers/touch'
import { chatScrollContainer, visibleOnly } from '../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../tests/e2e/helpers/workerTabs'
import { deleteRepositoryGitEnv } from './gitRepositoryEnv'
import { SAVE_BUTTON_SOURCE, saveButtonCenter, SETTINGS_PAGE_TITLE, startSiteBrowserPageServer } from './siteBrowserPage'
import { captureAgentFleetClip, captureInputQueueClip, captureParallelWorktreesClip, captureRemoteWorkersClip, captureTilingFloatingClip, captureTranscriptNavigationClip } from './siteClips'
import { BACKOFF_NEW_SNIPPET, BACKOFF_OLD_SNIPPET, createFixtureRepos } from './siteFixtures'
import { BROWSER_APPROVAL_TURN, BROWSER_TAB_TURN, browserTabRules, fleetRules, MOBILE_DIFF_TURN, mobileDiffRules, printModelRequests, TRANSCRIPT_NAV_NEW_TURN, TRANSCRIPT_NAV_PROMPT_COUNT, TRANSCRIPT_NAV_TURNS, transcriptNavRules, WORKSPACE_TAB_TURNS, workspaceTabRules } from './siteFleetScript'
import { formatMediaTargetList, formatMediaUsage, parseMediaSelection } from './siteMediaSelection'
import { centerCanvasClip, clampClip, cleanupSshHostsOnGateway, closeQuakeTerminal, composer, dragPointer, execFileAsync, fillSuggestedTitle, futureLocalDateTime, getActiveTerminalText, hideSiteMediaTooltips, installRegisterWorkerRoutes, lightScrollRail, locatorIsEnabledQuick, openFileTabInTile, openQuakeTerminalForDemo, OUT_DIR, padClip, parseSessionCookie, prepareActiveInputQueue, presentSshMediaFixture, presentWorkerAsLinuxHost, requireBox, requireSyntaxColors, requireTileId, resetLeftSidebarScroll, ROOT, runTabTurn, seedTranscriptNavSteps, sendTerminalLine, setSiteMediaSnapFilter, snap, typeComposerAndSend, unionRects, usePlainBusyText, VIEWPORT, waitFor, waitForControlAllowButton, waitForLayoutSaved, waitForTheme, waitForTileAnswer, waitForTranscriptNavRailReady } from './sitePageHelpers'

const require = createRequire(import.meta.url)
const { chromium } = require('playwright-core') as typeof import('@playwright/test')

const BINARY_PATH = resolve(ROOT, process.platform === 'win32'
  ? 'leapmux.exe'
  : 'leapmux')

async function captureDeveloperToolsViews(recorded: Record<string, ClipRect>) {
  const { startDeveloperToolsMedia } = await import('./siteDeveloperToolsServer')
  const fixture = await startDeveloperToolsMedia()
  try {
    const browser = await chromium.launch()
    try {
      const page = await browser.newPage({
        viewport: { width: 760, height: 960 },
        deviceScaleFactor: 2,
      })
      for (const theme of ['light', 'dark'] as const) {
        await page.goto(`${fixture.url}?theme=${theme}`)
        await page.getByRole('checkbox', { name: 'Select all available' }).check()
        await snap(page, 'preferences-developer-tools', theme, await requireBox(page.locator('main'), 'developer tools status'), recorded)
        await page.getByRole('button', { name: 'Review setup' }).click()
        await page.getByRole('button', { name: 'Review changes' }).click()
        await page.getByRole('heading', { name: 'Review changes', exact: true }).and(page.locator(':focus')).waitFor()
        await snap(page, 'developer-tools-review', theme, await requireBox(page.locator('main'), 'multi-machine review'), recorded)
      }
    }
    finally {
      await browser.close()
    }
  }
  finally {
    await fixture.close()
  }
}

/**
 * The shells of each media Worker. The tab bar's + menu and the New terminal dialog list a
 * Worker's shells by path, and the PATH scan of the Worker would put the shells of the
 * generating machine, such as /opt/homebrew/bin/fish, into the docs. Every Mac has these
 * three. The terminal clips type zsh syntax into the default shell, so zsh stays the default.
 */
const MEDIA_WORKER_SHELL_ENV = {
  LEAPMUX_DEFAULT_SHELL: '/bin/zsh',
  LEAPMUX_SHELLS: ['/bin/zsh', '/bin/sh', '/bin/bash'].join(delimiter),
}

async function startSecondWorker(
  runDir: string,
  hubUrl: string,
  adminToken: string,
  agentEnv: Record<string, string>,
): Promise<{ proc: ChildProcess, workerId: string }> {
  const dataDir = join(runDir, 'worker-gpu-devbox')
  mkdirSync(dataDir, { recursive: true })
  const before = new Set((await listWorkersViaAPI(hubUrl, adminToken)).map(w => w.id))
  const regKey = await mintRegistrationKeyViaAPI(hubUrl, adminToken)
  const env = hubSpawnEnv({
    ...agentEnv,
    ...MEDIA_WORKER_SHELL_ENV,
    LEAPMUX_WORKER_NAME: 'gpu-devbox',
    LEAPMUX_WORKER_SSH_ENABLED: 'false',
  })

  await execFileAsync(BINARY_PATH, [
    'daemon',
    'worker',
    'register',
    '--hub',
    hubUrl,
    '--registration-key',
    regKey,
    '--data-dir',
    dataDir,
  ], { env })

  const proc = spawn(BINARY_PATH, [
    'daemon',
    'worker',
    'run',
    '--data-dir',
    dataDir,
  ], {
    stdio: ['ignore', 'ignore', 'ignore'],
    env,
  })
  trackProcess(runDir, proc)

  const workerId = await waitForNewOnlineWorkerViaAPI(hubUrl, adminToken, before, 30_000)
  return { proc, workerId }
}

async function captureCleanWorkspaceViews(
  page: Page,
  theme: 'light' | 'dark',
  wsOAuth: string,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  await waitForTheme(page, theme)
  await resetLeftSidebarScroll(page)
  await page.waitForTimeout(200)

  const tiles = page.locator('[data-testid="tile"]')
  const tile1 = await requireBox(tiles.nth(1), 'tile 1 (diff viewer)')
  const tile2 = await requireBox(tiles.nth(2), 'tile 2 (terminal)')
  const resizeHandles = page.locator('[data-testid="resize-handle"]')
  const leftHandle = await requireBox(resizeHandles.nth(0), 'left resize handle')
  const oauthRow = page.locator(`[data-testid="workspace-item-${wsOAuth}"]:visible`).first()
  const oauthBox = await requireBox(oauthRow, 'OAuth workspace row')
  const centerClip = await centerCanvasClip(page)

  await snap(page, 'sidebar-workspaces', theme, clampClip({
    x: 0,
    y: 0,
    width: leftHandle.x + leftHandle.width + 150,
    height: VIEWPORT.height,
  }), recorded)

  await snap(page, 'sidebar-branch-tree', theme, clampClip({
    x: 0,
    y: 0,
    width: leftHandle.x + leftHandle.width + 6,
    height: oauthBox.y + oauthBox.height + 24,
  }), recorded)

  await snap(page, 'terminal-pane', theme, clampClip({
    x: tile2.x - 24,
    y: tile2.y - 28,
    width: tile2.width + 48,
    height: tile2.height + 52,
  }), recorded)

  await snap(page, 'tabs-tiling-layout', theme, centerClip, recorded)

  await snap(page, 'file-browser-diff', theme, clampClip({
    x: tile1.x - 24,
    y: 0,
    width: VIEWPORT.width - (tile1.x - 24),
    height: tile1.y + tile1.height + 72,
  }), recorded)
}

async function openFloatingLogWindow(
  page: Page,
  channel: Awaited<ReturnType<typeof getTestChannel>>,
  workerId: string,
  wsMain: string,
  tile2Id: string,
  wtRetryJitter: string,
): Promise<void> {
  const tile2 = page.locator('[data-testid="tile"]').nth(2)
  await waitFor('floating candidate terminal opened in Tile 2', async () => {
    await channel.callWorker(
      workerId,
      WorkerTerminalService.method.openTerminal,
      {
        workingDir: wtRetryJitter,
        title: 'git log',
        target: {
          case: 'creation',
          value: {
            tabId: randomUUID(),
            placement: {
              workspaceId: wsMain,
              destination: { case: 'tileId', value: tile2Id },
              insertion: TabInsertion.LAST,
            },
          },
        },
      },
    )
    return true
  }, 10_000, 200)

  const gitLogTab = tile2.locator('[data-testid="tab"]').filter({ hasText: 'git log' }).first()
  await gitLogTab.waitFor({ state: 'visible', timeout: 15_000 })
  await gitLogTab.click()
  await waitFor('floating terminal startup overlay gone', async () => {
    return (await tile2.locator('[data-testid="terminal-startup-overlay"]:visible').count()) === 0
  }, 20_000)

  await waitFor('git log shell ready', async () => {
    await sendTerminalLine(page, tile2, 'echo LM_FLOAT_READY')
    const txt = await getActiveTerminalText(page)
    return txt.includes('LM_FLOAT_READY')
  }, 20_000, 400)

  const logScript = [
    `export PS1=$'\\e[36mpayments-api\\e[0m \\e[32m❯\\e[0m '`,
    'clear',
    `printf '\\e[36mpayments-api\\e[0m \\e[32m❯\\e[0m git log --oneline -n 3\\n'`,
    `git log --format='%C(yellow)%h%C(reset) %s' -n 3`,
  ].join(' && ')
  await sendTerminalLine(page, tile2, logScript)
  await waitFor('git log rendered in floating terminal', async () => {
    const txt = await getActiveTerminalText(page)
    return txt.includes('feat(webhook)') && txt.includes('feat(retry)')
  }, 20_000, 300)

  // Pop out the `git log` tab into a real floating window.
  const popSaved = waitForLayoutSaved(page)
  await tile2.locator('[data-testid="pop-out-button"]').click()
  const floatWin = page.locator('[data-testid="floating-window"]').first()
  await floatWin.waitFor({ state: 'visible', timeout: 10_000 })
  await popSaved

  // Resize compactly using the SE resize handle (second-to-last child div in
  // FloatingWindowContainer's RESIZE_HANDLES) and position cleanly in the
  // bottom-right corner of the page so the underlying tiled panes and File
  // Browser remain legible around and faintly behind it.
  const layer = page.locator('[data-testid="floating-window-layer"]').first()
  const layerBox = await requireBox(layer, 'floating window layer')
  const desiredWidth = 460
  const desiredHeight = 250

  const seHandle = floatWin.locator(':scope > div').nth(-2)
  const seBox = await requireBox(seHandle, 'floating window SE resize handle')
  const beforeResize = await requireBox(floatWin, 'floating window before resize')
  const resizeSaved = waitForLayoutSaved(page)
  await dragPointer(
    page,
    seBox.x + seBox.width / 2,
    seBox.y + seBox.height / 2,
    beforeResize.x + desiredWidth,
    beforeResize.y + desiredHeight,
  )
  await resizeSaved
  await page.waitForTimeout(200)

  const afterResize = await requireBox(floatWin, 'floating window after resize')
  const titleBar = floatWin.locator('[data-testid="floating-window-titlebar"]').first()
  const titleBox = await requireBox(titleBar, 'floating window titlebar')
  const targetX = layerBox.x + layerBox.width - afterResize.width - 24
  const targetY = layerBox.y + layerBox.height - afterResize.height - 24
  const moveSaved = waitForLayoutSaved(page)
  await dragPointer(
    page,
    titleBox.x + titleBox.width / 2,
    titleBox.y + titleBox.height / 2,
    titleBox.x + titleBox.width / 2 + (targetX - afterResize.x),
    titleBox.y + titleBox.height / 2 + (targetY - afterResize.y),
  )
  await moveSaved
  await page.waitForTimeout(200)

  // Lower opacity to 85% via 3 wheel-down ticks on the floating titlebar so
  // the semi-transparent overlay effect is clearly visible in hero-workspace
  // and floating-window screenshots.
  const updatedTitleBox = await requireBox(titleBar, 'floating titlebar for opacity wheel')
  await page.mouse.move(updatedTitleBox.x + updatedTitleBox.width / 2, updatedTitleBox.y + updatedTitleBox.height / 2)
  const opacitySaved = waitForLayoutSaved(page)
  for (let i = 0; i < 3; i++) {
    await page.mouse.wheel(0, 120)
    await page.waitForTimeout(80)
  }
  await waitFor('floating window opacity lowered', async () => {
    const opacity = await floatWin.evaluate(el => Number.parseFloat(getComputedStyle(el).opacity || '1'))
    return opacity <= 0.87 && opacity >= 0.78
  }, 10_000)
  await opacitySaved
  await page.waitForTimeout(300)
}

async function closeFloatingLogWindow(page: Page): Promise<void> {
  const floatWin = page.locator('[data-testid="floating-window"]').first()
  if (!await floatWin.isVisible().catch(() => false))
    return
  await floatWin.locator('[data-testid="tab-close"]').first().click()
  await floatWin.waitFor({ state: 'hidden', timeout: 10_000 })
  await page.waitForTimeout(250)
}

async function captureFloatingViews(
  page: Page,
  theme: 'light' | 'dark',
  recorded: Record<string, ClipRect>,
): Promise<void> {
  await waitForTheme(page, theme)
  await resetLeftSidebarScroll(page)
  await page.waitForTimeout(200)
  await snap(page, 'hero-workspace', theme, {
    x: 0,
    y: 0,
    width: VIEWPORT.width,
    height: VIEWPORT.height,
  }, recorded)
  const resizeHandles = page.locator('[data-testid="resize-handle"]')
  const leftHandle = await requireBox(resizeHandles.nth(0), 'left resize handle')
  const floatClip = clampClip({
    x: leftHandle.x - 24,
    y: 0,
    width: VIEWPORT.width - (leftHandle.x - 24),
    height: VIEWPORT.height,
  })
  await snap(page, 'floating-window', theme, floatClip, recorded)
}

async function captureQuakeTerminalViews(
  page: Page,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  await waitForTheme(page, 'light')
  // Focus Tile 0 so the Quake terminal binds to wtRetryJitter.
  await page.locator('[data-testid="tile"]').nth(0).click({
    position: { x: 24, y: 12 },
  })
  await openQuakeTerminalForDemo(page)

  const centerClip = await centerCanvasClip(page)
  await page.waitForTimeout(300)
  await snap(page, 'quake-terminal', 'light', centerClip, recorded)
  await waitForTheme(page, 'dark')
  await snap(page, 'quake-terminal', 'dark', centerClip, recorded)
  await waitForTheme(page, 'light')

  await closeQuakeTerminal(page)
}

/**
 * Read composed text inside `locator`, piercing open Shadow DOM hosts such as
 * Pierre's `<diffs-container>` while skipping `<style>`, `<script>`, and `<svg>`.
 */
async function composedLocatorText(locator: Locator): Promise<string> {
  return locator.evaluate((root: Element) => {
    const collect = (node: Node): string => {
      if (node.nodeType === 3)
        return node.textContent ?? ''
      if (node.nodeType === 1) {
        const el = node as Element
        const tag = el.tagName.toUpperCase()
        if (tag === 'STYLE' || tag === 'SCRIPT' || el.namespaceURI === 'http://www.w3.org/2000/svg')
          return ''
        if (el.shadowRoot !== null)
          return collect(el.shadowRoot)
      }
      let out = ''
      for (const child of Array.from(node.childNodes))
        out += collect(child)
      return out
    }
    return collect(root)
  })
}

async function captureMarkdownViewerViews(
  page: Page,
  channel: Awaited<ReturnType<typeof getTestChannel>>,
  workerId: string,
  wsMain: string,
  wtRetryJitter: string,
  readmePath: string,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const tile1 = page.locator('[data-testid="tile"]').nth(1)
  const currentTile1Id = await requireTileId(tile1, 'Tile 1 for the Markdown viewer')
  await openFileTabInTile(channel, workerId, wsMain, currentTile1Id, wtRetryJitter, readmePath, {
    fileViewMode: TabFileViewMode.WORKING,
  })

  const readmeTab = tile1.locator('[data-testid="tab"]').filter({ hasText: 'README.md' }).first()
  await readmeTab.waitFor({ state: 'visible', timeout: 15_000 })
  await readmeTab.click()
  const sideBySideBtn = tile1.getByRole('button', { name: 'Side-by-side view' }).first()
  await sideBySideBtn.waitFor({ state: 'visible', timeout: 15_000 })
  await sideBySideBtn.click()
  await waitFor('Markdown side-by-side rendered', async () => {
    const text = await composedLocatorText(tile1)
    return Boolean(text && text.includes('Retry policy') && text.includes('## Retry policy'))
  }, 15_000)

  const tile1Box = await requireBox(tile1, 'tile 1 markdown side-by-side')
  const mdClip = clampClip({
    x: tile1Box.x - 16,
    y: 0,
    width: VIEWPORT.width - (tile1Box.x - 16),
    height: tile1Box.y + tile1Box.height + 24,
  })
  await waitForTheme(page, 'light')
  await snap(page, 'file-viewer-markdown', 'light', mdClip, recorded)
  await waitForTheme(page, 'dark')
  await snap(page, 'file-viewer-markdown', 'dark', mdClip, recorded)
  await waitForTheme(page, 'light')

  // Close README.md tab so Tile 1 returns to backoff.go diff.
  await readmeTab.locator('[data-testid="tab-close"]').click()
  await readmeTab.waitFor({ state: 'hidden', timeout: 10_000 })
  await page.waitForTimeout(250)
}

async function captureSplitDiffViews(
  page: Page,
  channel: Awaited<ReturnType<typeof getTestChannel>>,
  workerId: string,
  wsMain: string,
  wtRetryJitter: string,
  webhookPath: string,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const tile1 = page.locator('[data-testid="tile"]').nth(1)
  const currentTile1Id = await requireTileId(tile1, 'Tile 1 for the Split diff viewer')
  await openFileTabInTile(channel, workerId, wsMain, currentTile1Id, wtRetryJitter, webhookPath, {
    fileViewMode: TabFileViewMode.SPLIT_DIFF,
    fileDiffBase: 'head-vs-working',
  })

  const webhookTab = tile1.locator('[data-testid="tab"]').filter({ hasText: 'webhook.go' }).first()
  await webhookTab.waitFor({ state: 'visible', timeout: 15_000 })
  await webhookTab.click()
  const diffToolbar = tile1.locator('[data-testid="diff-mode-toolbar"]:visible').first()
  await diffToolbar.waitFor({ state: 'visible', timeout: 15_000 })
  await diffToolbar.getByText('Split', { exact: true }).click()
  await diffToolbar.getByText('vs Staged', { exact: true }).waitFor({ state: 'visible', timeout: 15_000 })
  await waitFor('Split diff lines rendered for webhook.go', async () => {
    const text = await composedLocatorText(tile1)
    return Boolean(text && text.includes('X-Backoff-Policy') && text.includes('X-Backoff-Cap'))
  }, 15_000)

  const tile1Box = await requireBox(tile1, 'tile 1 split diff')
  const splitClip = clampClip({
    x: tile1Box.x - 16,
    y: 0,
    width: VIEWPORT.width - (tile1Box.x - 16),
    height: tile1Box.y + tile1Box.height + 24,
  })
  await waitForTheme(page, 'light')
  await snap(page, 'file-browser-split-diff', 'light', splitClip, recorded)
  await waitForTheme(page, 'dark')
  await snap(page, 'file-browser-split-diff', 'dark', splitClip, recorded)
  await waitForTheme(page, 'light')

  await webhookTab.locator('[data-testid="tab-close"]').click()
  await webhookTab.waitFor({ state: 'hidden', timeout: 10_000 })
  await page.waitForTimeout(250)
}

async function captureDialogsAndMenus(
  page: Page,
  theme: 'light' | 'dark',
  wsMain: string,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  await waitForTheme(page, theme)
  await resetLeftSidebarScroll(page)

  // 1. Workspace row context menu (left sidebar).
  const wsRow = page.locator(`[data-testid="workspace-item-${wsMain}"]:visible`).first()
  await wsRow.hover()
  await wsRow.getByTestId('workspace-row-menu-trigger').click()
  await wsRow.getByRole('menuitem', { name: 'Rename', exact: true }).waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(150)
  const wsMenu = wsRow.locator('menu[popover]:visible').first()
  const wsRowBox = await requireBox(wsRow, 'workspace row')
  const wsMenuBox = await requireBox(wsMenu, 'workspace context menu')
  await snap(page, 'workspace-context-menu', theme, clampClip({
    x: 0,
    y: wsRowBox.y - 44,
    width: Math.max(wsRowBox.x + wsRowBox.width + 80, wsMenuBox.x + wsMenuBox.width + 48),
    height: (wsMenuBox.y + wsMenuBox.height + 48) - (wsRowBox.y - 44),
  }), recorded)
  await page.keyboard.press('Escape')
  await wsMenu.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 2. Branch group context menu (left sidebar tab tree).
  const wsChildren = page.locator(`[data-testid="workspace-children-${wsMain}"]:visible`).first()
  const branchRow = wsChildren.locator('[data-testid="tab-tree-branch-group"]:visible').first()
  try {
    await branchRow.hover()
    await branchRow.locator('[aria-expanded]').first().click()
    await page.getByRole('menuitem', { name: 'Switch to branch...' }).first().waitFor({ state: 'visible', timeout: 10_000 })
    await page.getByRole('menuitem', { name: 'Copy repository path', exact: true }).first().waitFor({ state: 'visible', timeout: 10_000 })
    await page.waitForTimeout(150)
    const branchMenu = page.locator('menu[popover]:visible').first()
    const initialBranchRow = await requireBox(branchRow, 'branch row')
    const menuContentHeight = await branchMenu.evaluate(menu => menu.scrollHeight)
    const branchViewport = {
      ...VIEWPORT,
      height: Math.max(VIEWPORT.height, Math.ceil(initialBranchRow.y + initialBranchRow.height + menuContentHeight + 192)),
    }
    await page.setViewportSize(branchViewport)
    await snap(page, 'branch-context-menu', theme, async () => {
      const branchMenuBox = await waitFor('the full branch context menu to fit', async () => {
        const box = await requireBox(branchMenu, 'branch context menu')
        const clipped = await branchMenu.evaluate(menu => menu.scrollHeight > menu.clientHeight + 1)
        return !clipped && box.y + box.height <= branchViewport.height
          ? box
          : null
      })
      const branchRowBox = await requireBox(branchRow, 'branch row')
      const branchTop = Math.max(0, Math.min(branchRowBox.y - 36, branchMenuBox.y - 24))
      return clampClip({
        x: 0,
        y: branchTop,
        width: Math.max(branchRowBox.x + branchRowBox.width + 80, branchMenuBox.x + branchMenuBox.width + 48),
        height: branchMenuBox.y + branchMenuBox.height + 36 - branchTop,
      }, branchViewport)
    }, recorded)
    await page.keyboard.press('Escape')
    await branchMenu.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
  }
  finally {
    await page.setViewportSize(VIEWPORT)
  }

  // 3. File browser context menu (right sidebar Files panel).
  const fileRow = page.locator('[data-testid="tree-row"]:visible').filter({ hasText: 'backoff.go' }).first()
  await fileRow.hover()
  await fileRow.locator('[data-testid="tree-context-button"]').click()
  await fileRow.locator('[data-testid="tree-copy-path-button"]:visible').first().waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(150)
  const fileMenu = fileRow.locator('menu[popover]:visible').first()
  const fileRowBox = await requireBox(fileRow, 'file row')
  const fileMenuBox = await requireBox(fileMenu, 'file context menu')
  const fileUnion = unionRects(fileRowBox, fileMenuBox)
  await snap(page, 'file-context-menu', theme, clampClip({
    x: fileUnion.x - 48,
    y: fileUnion.y - 60,
    width: VIEWPORT.width - (fileUnion.x - 48),
    height: fileUnion.height + 108,
  }), recorded)
  await page.keyboard.press('Escape')
  await fileMenu.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 4. Worker row context menu (left sidebar Workers section).
  const gpuRow = page.locator('[data-testid="worker-row"]:visible').filter({ hasText: 'gpu-devbox' }).first()
  await gpuRow.hover()
  await gpuRow.locator('[aria-expanded]').first().click()
  await page.getByRole('menuitem', { name: 'Deregister...', exact: true }).first().waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(150)
  const workerMenu = page.locator('menu[popover]:visible').first()
  const gpuRowBox = await requireBox(gpuRow, 'gpu-devbox worker row')
  const workerMenuBox = await requireBox(workerMenu, 'worker context menu')
  const workerUnion = unionRects(gpuRowBox, workerMenuBox)
  await snap(page, 'worker-context-menu', theme, clampClip({
    x: 0,
    y: workerUnion.y - 44,
    width: workerUnion.x + workerUnion.width + 48,
    height: workerUnion.height + 88,
  }), recorded)
  await page.keyboard.press('Escape')
  await workerMenu.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 5. Make grid popover (tile action strip — right-anchored around the popover).
  const tile0 = page.locator('[data-testid="tile"]').nth(0)
  const makeGridBtn = tile0.locator('[data-testid="make-grid"]').first()
  const makeGridBox = await requireBox(makeGridBtn, 'make-grid button')
  await makeGridBtn.click()
  const gridPopover = page.locator('[data-testid="grid-size-popover"]:visible').first()
  await gridPopover.waitFor({ state: 'visible', timeout: 10_000 })
  // Hover 3x4 cell so the grid preview highlights crisply.
  await gridPopover.locator('[data-testid="grid-size-cell-2-3"]').hover()
  await page.waitForTimeout(150)
  const gridPopoverBox = await requireBox(gridPopover, 'grid size popover')
  const gridUnion = unionRects(makeGridBox, gridPopoverBox)
  await snap(page, 'tile-grid-popover', theme, clampClip({
    x: gridUnion.x - 96,
    y: Math.max(0, gridUnion.y - 28),
    width: gridUnion.width + 156,
    height: gridUnion.height + 68,
  }), recorded)
  await page.keyboard.press('Escape')
  await gridPopover.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 6. Tab bar "+" (More options) menu.
  const tabMoreBtn = tile0.locator('[data-testid="tab-more-menu"]:visible, [data-testid="collapsed-new-tab-button"]:visible').first()
  const tabMoreBox = await requireBox(tabMoreBtn, 'tab-more-menu button')
  await tabMoreBtn.click()
  const tabMoreMenu = page.locator('menu[popover]:visible').first()
  await tabMoreMenu.waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(150)
  const tabMoreMenuBox = await requireBox(tabMoreMenu, 'tab bar more menu')
  const tabMoreUnion = unionRects(tabMoreBox, tabMoreMenuBox)
  await snap(page, 'tab-bar-more-menu', theme, clampClip({
    x: tabMoreUnion.x - 110,
    y: Math.max(0, tabMoreUnion.y - 24),
    width: tabMoreUnion.width + 170,
    height: tabMoreUnion.height + 56,
  }), recorded)
  await page.keyboard.press('Escape')
  await tabMoreMenu.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 7. Composer "[+]" menu + status bar chips (ensure Tile 0 agent tab is focused
  // so the shared bottom agent composer is mounted).
  await tile0.click({
    position: { x: 24, y: 12 },
  })
  const plusTrigger = page.locator('[data-testid="composer-plus-trigger"]:visible').first()
  await plusTrigger.waitFor({ state: 'visible', timeout: 10_000 })
  await plusTrigger.click()
  const plusPopover = page.locator('[data-testid="composer-plus-popover"]:visible').first()
  await plusPopover.waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(150)
  const plusPopoverBox = await requireBox(plusPopover, 'composer plus popover')
  const statusBar = page.locator('[data-testid="composer-status-bar"]:visible').first()
  const statusBarBox = await requireBox(statusBar, 'composer status bar')
  const composerUnion = unionRects(plusPopoverBox, statusBarBox)
  await snap(page, 'composer-plus-menu', theme, clampClip({
    x: composerUnion.x - 32,
    y: composerUnion.y - 36,
    width: composerUnion.width + 64,
    height: VIEWPORT.height - (composerUnion.y - 36),
  }), recorded)
  await page.keyboard.press('Escape')
  await plusPopover.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 8. Section header "..." menu & New workspace dialog (pre-filled with payments-api so Git options show).
  const inProgressMenuBtn = page.locator('[data-testid="sidebar-section-menu-workspaces_in_progress"]:visible').first()
  await inProgressMenuBtn.click()
  const newWsMenuItem = page.locator('[data-testid="sidebar-new-workspace"]:visible').first()
  await newWsMenuItem.waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(150)
  const sectionMenu = page.locator('menu[popover]:visible').first()
  const sectionBtnBox = await requireBox(inProgressMenuBtn, 'in-progress section menu trigger')
  const sectionMenuBox = await requireBox(sectionMenu, 'in-progress section menu')
  const sectionUnion = unionRects(sectionBtnBox, sectionMenuBox)
  await snap(page, 'workspace-section-menu', theme, clampClip({
    x: 0,
    y: Math.max(0, sectionUnion.y - 36),
    width: sectionUnion.x + sectionUnion.width + 64,
    height: Math.min(VIEWPORT.height - Math.max(0, sectionUnion.y - 36), sectionUnion.height + 88),
  }), recorded)

  const repoItem = page.locator('[data-testid="sidebar-new-workspace-repo"]:visible').filter({ hasText: 'payments-api' }).first()
  if (await repoItem.waitFor({ state: 'visible', timeout: 4_000 }).then(() => true, () => false))
    await repoItem.click()
  else
    await newWsMenuItem.click()
  const newWsDialog = page.locator('dialog[open]').first()
  await newWsDialog.waitFor({ state: 'visible', timeout: 10_000 })
  const titleInput = newWsDialog.getByTestId('title-input')
  if (await titleInput.isVisible().catch(() => false))
    await titleInput.fill('Rate limit middleware')
  await page.waitForTimeout(450)
  await snap(page, 'new-workspace-dialog', theme, padClip(await requireBox(newWsDialog, 'new workspace dialog'), 48, 36), recorded)
  await page.keyboard.press('Escape')
  await newWsDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 9. New agent dialog (showing Create new worktree + Worktree path preview).
  await tabMoreBtn.click()
  await page.getByRole('menuitem', { name: /New agent\.\.\./ }).first().click()
  const newAgentDialog = page.locator('dialog[open]').first()
  await newAgentDialog.waitFor({ state: 'visible', timeout: 10_000 })
  await fillSuggestedTitle(newAgentDialog, 'Agent Lucy')
  const createWtRadio = newAgentDialog.getByLabel('Create new worktree')
  await createWtRadio.waitFor({ state: 'visible', timeout: 10_000 })
  await createWtRadio.click()
  const branchNameInput = newAgentDialog.getByPlaceholder('feature-branch')
  await branchNameInput.waitFor({ state: 'visible', timeout: 5_000 })
  await branchNameInput.fill('feat/rate-limit')
  await page.waitForTimeout(350)
  await newAgentDialog.evaluate((dialog) => {
    for (const el of dialog.querySelectorAll('*')) {
      if (el.scrollHeight > el.clientHeight)
        el.scrollTop = 0
    }
  })
  await snap(page, 'new-agent-dialog', theme, padClip(await requireBox(newAgentDialog, 'new agent dialog'), 48, 36), recorded)
  await page.keyboard.press('Escape')
  await newAgentDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 10. New terminal dialog.
  await tabMoreBtn.click()
  await page.getByRole('menuitem', { name: /New terminal\.\.\./ }).first().click()
  const newTermDialog = page.locator('dialog[open]').first()
  await newTermDialog.waitFor({ state: 'visible', timeout: 10_000 })
  await fillSuggestedTitle(newTermDialog, 'Terminal Tim')
  await page.waitForTimeout(450)
  await newTermDialog.evaluate((dialog) => {
    for (const el of dialog.querySelectorAll('*')) {
      if (el.scrollHeight > el.clientHeight)
        el.scrollTop = 0
    }
  })
  await snap(page, 'new-terminal-dialog', theme, padClip(await requireBox(newTermDialog, 'new terminal dialog'), 48, 36), recorded)
  await page.keyboard.press('Escape')
  await newTermDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 11. Change branch dialog (opened on Create new worktree from branch menu).
  await branchRow.hover()
  await branchRow.locator('[aria-expanded]').first().click()
  await page.getByRole('menuitem', { name: 'Create new worktree...' }).first().click()
  const changeBranchDialog = page.locator('dialog[open]').first()
  await changeBranchDialog.waitFor({ state: 'visible', timeout: 10_000 })
  await fillSuggestedTitle(changeBranchDialog, 'Agent Gabe')
  const cbInput = changeBranchDialog.getByPlaceholder('feature-branch')
  if (await cbInput.waitFor({ state: 'visible', timeout: 5_000 }).then(() => true, () => false))
    await cbInput.fill('feat/retry-metrics')
  await page.waitForTimeout(350)
  await snap(page, 'change-branch-dialog', theme, padClip(await requireBox(changeBranchDialog, 'change branch dialog'), 48, 36), recorded)
  await page.keyboard.press('Escape')
  await changeBranchDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 11b. Delete branch/worktree dialog (opened from branch context menu).
  await branchRow.hover()
  await branchRow.locator('[aria-expanded]').first().click()
  await page.getByRole('menuitem', { name: /Delete (worktree|branch)\.\.\./ }).first().click()
  const deleteBranchDialog = page.locator('dialog[open]').first()
  await deleteBranchDialog.waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(450)
  await snap(page, 'delete-branch-dialog', theme, padClip(await requireBox(deleteBranchDialog, 'delete branch dialog'), 48, 36), recorded)
  await page.keyboard.press('Escape')
  await deleteBranchDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 12. Close last tab dialog (triggered on dirty linked worktree feat/webhook-signatures).
  const webhookLeaf = wsChildren.locator('[data-testid="tab-tree-leaf"]:visible').filter({ hasText: 'Webhook HMAC' }).first()
  await webhookLeaf.hover()
  await webhookLeaf.locator('[data-testid="workspace-tab-close"]').click()
  const closeLastDialog = page.getByRole('dialog', { name: 'Close last tab' })
  await closeLastDialog.waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(250)
  await snap(page, 'close-last-tab-dialog', theme, padClip(await requireBox(closeLastDialog, 'close last tab dialog'), 48, 36), recorded)
  await closeLastDialog.getByRole('button', { name: 'Cancel', exact: true }).click()
  await closeLastDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 13. Register worker dialog (deterministic hub URL + registration key).
  await page.locator('[data-testid="sidebar-register-worker"]:visible').first().click()
  const regDialog = page.getByRole('dialog', { name: 'Register worker' })
  await regDialog.waitFor({ state: 'visible', timeout: 10_000 })
  await regDialog.getByTestId('registration-command').waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(200)
  await snap(page, 'register-worker-dialog', theme, padClip(await requireBox(regDialog, 'register worker dialog'), 48, 36), recorded)
  await regDialog.getByRole('button', { name: 'Close', exact: true }).click()
  await regDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
}

async function capturePreferences(page: Page, theme: 'light' | 'dark', recorded: Record<string, ClipRect>) {
  await waitForTheme(page, theme)
  await page.getByTestId('app-menu-trigger').first().click()
  await page.getByRole('menuitem', { name: 'Preferences' }).click()
  const prefsDialog = page.getByRole('dialog', { name: 'Preferences' })
  await prefsDialog.waitFor({ state: 'visible', timeout: 10_000 })
  const prefsClip = padClip(await requireBox(prefsDialog, 'preferences dialog'), 40, 32)

  // 14a. Appearance (default overview of Preferences dialog).
  await prefsDialog.getByTestId('preferences-nav-appearance').click()
  await prefsDialog.locator('[data-setting-id="appearance.theme"]').waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(200)
  await snap(page, 'preferences-dialog', theme, prefsClip, recorded)

  // 14b. Account.
  await prefsDialog.getByTestId('preferences-nav-account').click()
  await prefsDialog.locator('[data-setting-id="account.profile"]').waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(200)
  await snap(page, 'preferences-account', theme, prefsClip, recorded)

  // 14c. Apps.
  await prefsDialog.getByTestId('preferences-nav-apps').click()
  await prefsDialog.locator('[data-setting-id="account.connectedApps"]').waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(200)
  await snap(page, 'preferences-apps', theme, prefsClip, recorded)

  // Reveal the row before accessing its lazy custom editor.
  await prefsDialog.getByTestId('preferences-nav-chat').click()
  await prefsDialog.locator('[data-setting-id="chat.agentSkills"]').scrollIntoViewIfNeeded()
  await prefsDialog.getByRole('button', { name: 'Open Developer tools' }).scrollIntoViewIfNeeded()
  await snap(page, 'preferences-agent-skills', theme, prefsClip, recorded)

  // 14e. Keyboard Shortcuts.
  await prefsDialog.getByTestId('preferences-nav-shortcuts').click()
  await prefsDialog.locator('[data-setting-id="shortcuts.keybindings"]').waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(200)
  await snap(page, 'preferences-keyboard-shortcuts', theme, prefsClip, recorded)

  // 14f. Administration -> Network access (trusted reverse proxies).
  await prefsDialog.getByTestId('preferences-nav-admin-network').click()
  await page.waitForTimeout(250)
  await snap(page, 'preferences-admin', theme, prefsClip, recorded)

  await page.keyboard.press('Escape')
  await prefsDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
}

async function captureAccountPreferences(hubUrl: string, adminToken: string, recorded: Record<string, ClipRect>) {
  const browser = await chromium.launch()
  try {
    const context = await browser.newContext({ baseURL: hubUrl, viewport: VIEWPORT, deviceScaleFactor: 2 })
    await hideSiteMediaTooltips(context)
    await context.addCookies([
      {
        ...parseSessionCookie(adminToken),
        url: hubUrl,
        httpOnly: true,
      },
    ])
    const page = await context.newPage()
    await page.goto('/', { waitUntil: 'domcontentloaded' })
    for (const theme of ['light', 'dark'] as const)
      await capturePreferences(page, theme, recorded)
  }
  finally {
    await browser.close()
  }
}

async function captureInputQueueAndQuestionViews(
  page: Page,
  server: { hubUrl: string, adminToken: string, workerId: string },
  wsMain: string,
  wtRetryJitter: string,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const claudeTabAfterCollapse = await prepareActiveInputQueue(page)
  const queueRoot = page.locator('[data-testid="agent-input-queue"]:visible').first()

  // Open the Schedule send popover, enter tomorrow 09:00, capture it in both
  // themes, then apply and queue a scheduled message.
  const scheduleTrigger = page.locator('[data-testid="schedule-send-trigger"]:visible').first()
  await scheduleTrigger.click()
  const schedulePopover = page.locator('[data-testid="schedule-send-popover"]:visible').first()
  await schedulePopover.waitFor({ state: 'visible', timeout: 10_000 })
  const scheduleField = schedulePopover.locator('[data-testid="schedule-send-field"]')
  await scheduleField.fill(futureLocalDateTime())
  await page.waitForTimeout(150)

  const schedulePopoverBox = await requireBox(schedulePopover, 'schedule send popover')
  const scheduleTriggerBox = await requireBox(scheduleTrigger, 'schedule send trigger')
  const scheduleUnion = unionRects(schedulePopoverBox, scheduleTriggerBox)
  const scheduleClip = clampClip({
    x: scheduleUnion.x - 64,
    y: scheduleUnion.y - 40,
    width: scheduleUnion.width + 128,
    height: Math.min(VIEWPORT.height - (scheduleUnion.y - 40), scheduleUnion.height + 96),
  })
  await snap(page, 'schedule-send-popover', 'light', scheduleClip, recorded)
  await waitForTheme(page, 'dark')
  await snap(page, 'schedule-send-popover', 'dark', scheduleClip, recorded)
  await waitForTheme(page, 'light')

  await schedulePopover.locator('[data-testid="schedule-send-apply"]').click()
  await schedulePopover.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
  await typeComposerAndSend(
    page,
    'Run the full integration test suite before opening the pull request.',
  )
  await waitFor('scheduled item visible in input queue', async () => {
    const text = await queueRoot.textContent()
    return Boolean(text && text.includes('Scheduled for'))
  }, 15_000)

  // Capture input-queue (lower portion of the center agent pane showing the
  // working indicator, immediate + scheduled queue rows with Steer/Move/Edit/
  // Delete controls, Pause Queue button, and composer).
  const centerClip = await centerCanvasClip(page)
  const queueBox = await requireBox(queueRoot, 'agent input queue')
  const queueClipTop = Math.max(0, queueBox.y - 120)
  const inputQueueClip = clampClip({
    x: centerClip.x,
    y: queueClipTop,
    width: centerClip.width,
    height: VIEWPORT.height - queueClipTop,
  })
  await snap(page, 'input-queue', 'light', inputQueueClip, recorded)
  await waitForTheme(page, 'dark')
  await snap(page, 'input-queue', 'dark', inputQueueClip, recorded)
  await waitForTheme(page, 'light')

  // Open a second Claude tab in wtRetryJitter first so Retry jitter is NOT the
  // last tab on the linked worktree (which would trigger Close last tab instead
  // of BusyTabCloseDialog).
  const goalsAgentId = await openAgentViaAPI(
    server,
    wsMain,
    deliberateWorkingDir(wtRetryJitter, 'documentation screenshot goals and todos'),
    {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'bypassPermissions' },
      }),
      title: 'Release checklist',
    },
  )
  const goalsTab = page.locator(`[data-testid="tab"]${tabIdSelector(goalsAgentId)}:visible`).first()
  await goalsTab.waitFor({ state: 'visible', timeout: 20_000 })

  // Capture BusyTabCloseDialog while the Retry jitter agent turn is still running.
  await claudeTabAfterCollapse.click()
  const activeBusyTabClose = claudeTabAfterCollapse.locator('[data-testid="tab-close"]').first()
  await activeBusyTabClose.click()
  const busyDialog = page.locator('dialog[data-testid="busy-tab-close-dialog"]').first()
  await busyDialog.waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(200)
  const busyClip = padClip(await requireBox(busyDialog, 'busy tab close dialog'), 48, 36)
  await snap(page, 'busy-tab-close-dialog', 'light', busyClip, recorded)
  await waitForTheme(page, 'dark')
  await snap(page, 'busy-tab-close-dialog', 'dark', busyClip, recorded)
  await waitForTheme(page, 'light')
  await busyDialog.getByTestId('busy-tab-close-cancel').click()
  await busyDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // Capture Goals & To-dos sidebar with a live session goal and structured to-do list.
  await goalsTab.click()
  await waitFor('goals agent composer ready', async () => {
    return composer(page).isVisible().catch(() => false)
  }, 20_000)

  await typeComposerAndSend(
    page,
    'Track the retry backoff release checklist in the to-do sidebar.',
  )
  const todosSection = page.locator('[data-testid="section-header-todos"]:visible').first()
  await todosSection.waitFor({ state: 'visible', timeout: 30_000 })
  if (await todosSection.evaluate(el => el.hasAttribute('data-closed')))
    await todosSection.locator('> [role="button"]').click()
  await waitFor('goals and todos populated in right sidebar', async () => {
    const text = await page.locator('[data-testid="goals-and-todos"]:visible').first().textContent().catch(() => '')
    return Boolean(text && text.includes('Add full-jitter backoff') && text.includes('Update retry README'))
  }, 30_000)

  // Collapse Files and widen the right sidebar slightly so every to-do item reads
  // cleanly without horizontal ellipsis and Goals & To-dos fills the frame.
  const filesSection = page.locator('[data-testid="section-header-files"]:visible').first()
  if (await filesSection.isVisible().catch(() => false)) {
    const filesClosed = await filesSection.evaluate(el => el.hasAttribute('data-closed'))
    if (!filesClosed)
      await filesSection.locator('> [role="button"]').click()
  }
  const rightHandleBeforeDrag = await requireBox(page.locator('[data-testid="resize-handle"]').nth(1), 'right resize handle before drag')
  await dragPointer(
    page,
    rightHandleBeforeDrag.x + rightHandleBeforeDrag.width / 2,
    VIEWPORT.height / 2,
    rightHandleBeforeDrag.x + rightHandleBeforeDrag.width / 2 - 120,
    VIEWPORT.height / 2,
  )
  await page.waitForTimeout(300)

  const rightHandleForGoals = await requireBox(page.locator('[data-testid="resize-handle"]').nth(1), 'right resize handle for goals')
  const todosHeaderBox = await requireBox(todosSection, 'goals and todos section header')
  const goalsTop = Math.max(0, todosHeaderBox.y - 8)
  const goalsClip = clampClip({
    x: rightHandleForGoals.x - 16,
    y: goalsTop,
    width: VIEWPORT.width - (rightHandleForGoals.x - 16),
    height: VIEWPORT.height - goalsTop,
  })
  await snap(page, 'agent-goals-subagents', 'light', goalsClip, recorded)
  await waitForTheme(page, 'dark')
  await snap(page, 'agent-goals-subagents', 'dark', goalsClip, recorded)
  await waitForTheme(page, 'light')

  // Open a fresh Claude Code tab to capture a clean AskUserQuestion control
  // banner without interrupting or mixing with the held benchmark turn.
  const questionAgentId = await openAgentViaAPI(
    server,
    wsMain,
    deliberateWorkingDir(wtRetryJitter, 'documentation screenshot question banner'),
    {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'default' },
      }),
      title: 'Jitter policy',
    },
  )
  const questionTab = page.locator(`[data-testid="tab"]${tabIdSelector(questionAgentId)}:visible`).first()
  await questionTab.waitFor({ state: 'visible', timeout: 20_000 })
  await questionTab.click()
  await waitFor('question agent composer ready', async () => {
    return composer(page).isVisible().catch(() => false)
  }, 20_000)

  await typeComposerAndSend(
    page,
    'Help standardize our retry jitter policy across all internal HTTP clients.',
  )
  await waitFor('question control banner visible', async () => {
    const banner = page.locator('[data-testid="control-banner"]:visible').first()
    if (!await banner.isVisible().catch(() => false))
      return false
    const text = await banner.textContent()
    return Boolean(text && text.includes('Full jitter (Recommended)'))
  }, 30_000)
  await page.waitForTimeout(250)

  const bannerBox = await requireBox(page.locator('[data-testid="control-banner"]:visible').first(), 'question control banner')
  const questionTop = Math.max(0, bannerBox.y - 120)
  const questionClip = clampClip({
    x: centerClip.x,
    y: questionTop,
    width: centerClip.width,
    height: VIEWPORT.height - questionTop,
  })
  await snap(page, 'question-prompt-banner', 'light', questionClip, recorded)
  await waitForTheme(page, 'dark')
  await snap(page, 'question-prompt-banner', 'dark', questionClip, recorded)
  await waitForTheme(page, 'light')
}

async function captureMobileView(
  browser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: Awaited<ReturnType<typeof createFixtureRepos>>,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  // Mobile layout (390x844 single-column shell) backed by its own isolated
  // Edit-diff fixture so the phone screenshot shows an inline diff, tool output,
  // and composer while desktop workspaces show the Mermaid reply instead.
  const { hubUrl, adminToken, workerId } = server
  const mobileViewport = { width: 390, height: 844 }
  const wsMobile = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout retry backoff')
  const adminCookie = parseSessionCookie(adminToken)
  const mobileCtx = await browser.newContext({
    baseURL: hubUrl,
    viewport: VIEWPORT,
    deviceScaleFactor: 2,
    colorScheme: 'light',
  })
  await usePlainBusyText(mobileCtx)
  await hideSiteMediaTooltips(mobileCtx)
  await mobileCtx.addCookies([
    {
      name: adminCookie.name,
      value: adminCookie.value,
      domain: E2E_BROWSER_HOST,
      path: '/',
      httpOnly: true,
    },
  ])
  const mobilePage = await mobileCtx.newPage()
  try {
    const mobileAgentId = await openAgentViaAPI(
      server,
      wsMobile,
      deliberateWorkingDir(repos.mobileRepo, 'documentation mobile layout screenshot'),
      {
        ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
          optionValues: { permissionMode: 'default' },
        }),
        title: 'Retry jitter',
      },
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsMobile, 1, 45_000)

    await mobilePage.goto('/', { waitUntil: 'domcontentloaded' })
    const wsRow = mobilePage.locator(`[data-testid="workspace-item-${wsMobile}"]:visible`).first()
    await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
    if (await wsRow.getAttribute('data-active') !== 'true')
      await wsRow.getByTestId('workspace-title').click()
    const mobileTab = mobilePage.locator(`[data-testid="tab"]${tabIdSelector(mobileAgentId)}:visible`).first()
    await mobileTab.waitFor({ state: 'visible', timeout: 20_000 })
    await mobileTab.click()

    await typeComposerAndSend(mobilePage, MOBILE_DIFF_TURN.prompt)
    const editAllowBtn = await waitForControlAllowButton(mobilePage, 45_000)
    await editAllowBtn.click()
    await waitFor('mobile Bash permission prompt visible', async () => {
      const banner = mobilePage.locator('[data-testid="control-banner"]:visible').first()
      if (!await banner.isVisible().catch(() => false))
        return false
      const text = await banner.textContent()
      return Boolean(text && text.includes('go test'))
    }, 45_000)
    const bashAllowBtn = await waitForControlAllowButton(mobilePage, 15_000)
    await bashAllowBtn.click()
    await waitFor('mobile diff turn completed and idle', async () => {
      const text = await mobilePage.locator('[data-testid="tile"]').first().textContent()
      if (!text || !text.includes(MOBILE_DIFF_TURN.marker))
        return false
      const interruptVisible = await mobilePage.getByRole('button', { name: 'Interrupt' }).first().isVisible().catch(() => false)
      return !interruptVisible
    }, 45_000)

    await mobilePage.setViewportSize(mobileViewport)
    await mobilePage.locator('[data-testid="composer-editor"]:visible').first().waitFor({ state: 'visible', timeout: 25_000 })
    await mobilePage.waitForTimeout(250)
    await waitForTheme(mobilePage, 'light')
    await requireSyntaxColors(mobilePage, 'mobile-layout')
    await snap(mobilePage, 'mobile-layout', 'light', { x: 0, y: 0, ...mobileViewport }, recorded)
    await waitForTheme(mobilePage, 'dark')
    await snap(mobilePage, 'mobile-layout', 'dark', { x: 0, y: 0, ...mobileViewport }, recorded)
  }
  finally {
    await mobileCtx.close()
    await deleteWorkspaceViaAPI(hubUrl, adminToken, wsMobile)
  }
}

async function captureLoginView(
  browser: Browser,
  hubUrl: string,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  // Login page (/login in a clean unauthenticated context).
  const loginViewport = { width: 960, height: 680 }
  const anonContext = await browser.newContext({
    baseURL: hubUrl,
    viewport: loginViewport,
    deviceScaleFactor: 2,
    colorScheme: 'light',
  })
  await hideSiteMediaTooltips(anonContext)
  try {
    const loginPage = await anonContext.newPage()
    await loginPage.goto('/login', { waitUntil: 'domcontentloaded' })
    await loginPage.getByRole('button', { name: /Sign in/i }).first().waitFor({ state: 'visible', timeout: 20_000 })
    await waitForTheme(loginPage, 'light')
    const headingBox = await requireBox(loginPage.locator('h1').first(), 'login heading')
    const formBox = await requireBox(loginPage.locator('form').first(), 'login form')
    const loginUnion = unionRects(headingBox, formBox)
    const loginClip = clampClip({
      x: Math.max(0, loginUnion.x - 96),
      y: Math.max(0, loginUnion.y - 72),
      width: loginUnion.width + 192,
      height: loginUnion.height + 156,
    }, loginViewport)
    await snap(loginPage, 'login-page', 'light', loginClip, recorded)
    await waitForTheme(loginPage, 'dark')
    await snap(loginPage, 'login-page', 'dark', loginClip, recorded)
  }
  finally {
    await anonContext.close()
  }
}

async function captureSecurityAndLauncherViews(
  browser: Browser,
  hubUrl: string,
  adminToken: string,
  adminUserId: string,
  workerId: string,
  wsMain: string | undefined,
  groups: ReadonlySet<ScreenshotGroup>,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  // 1. OAuth consent page (/oauth/authorize for an unverified registered app).
  if (groups.has('oauth-consent')) {
    const elevatedCookie = await elevatedAdminSessionViaAPI(hubUrl)
    const { clientId } = await registerAppViaAPI(hubUrl, elevatedCookie, {
      clientName: 'Deploy Bot',
      clientUri: 'https://deploy.acme.dev',
      redirectUris: [LOOPBACK_REDIRECT_URI],
      scopes: [Scope.WORKSPACE_READ, Scope.AGENT_READ, Scope.AGENT_WRITE],
      visibility: AppVisibility.PRIVATE,
      clientType: AppClientType.PUBLIC,
    })
    const elevCookie = parseSessionCookie(elevatedCookie)
    const consentViewport = { width: 960, height: 1400 }
    const consentContext = await browser.newContext({
      baseURL: hubUrl,
      viewport: consentViewport,
      deviceScaleFactor: 2,
      colorScheme: 'light',
    })
    await hideSiteMediaTooltips(consentContext)
    try {
      await consentContext.addCookies([
        {
          name: elevCookie.name,
          value: elevCookie.value,
          domain: E2E_BROWSER_HOST,
          path: '/',
          httpOnly: true,
        },
      ])
      const consentPage = await consentContext.newPage()
      await consentPage.goto(authorizeURL(hubUrl, {
        clientId,
        extra: {
          scope: 'workspace:read agent:read agent:write',
          installation_name: 'ci-runner-01',
        },
      }), { waitUntil: 'domcontentloaded' })
      await consentPage.getByRole('button', { name: 'Allow' }).waitFor({ state: 'visible', timeout: 15_000 })
      await consentPage.evaluate(() => document.fonts.ready)
      await consentPage.waitForTimeout(250)
      const card = consentPage.locator('main').first()
      const cardBox = await requireBox(card, 'oauth consent card')
      const fullHeight = Math.ceil(cardBox.y + cardBox.height + 48)
      if (fullHeight > consentViewport.height) {
        await consentPage.setViewportSize({ width: consentViewport.width, height: fullHeight })
        await consentPage.waitForTimeout(150)
      }
      const updatedCardBox = await requireBox(card, 'oauth consent card resized')
      const consentClip = clampClip({
        x: Math.max(0, updatedCardBox.x - 40),
        y: Math.max(0, updatedCardBox.y - 28),
        width: updatedCardBox.width + 80,
        height: updatedCardBox.height + 56,
      }, {
        width: consentViewport.width,
        height: Math.max(consentViewport.height, fullHeight),
      })
      await snap(consentPage, 'oauth-consent', 'light', consentClip, recorded)
      await consentPage.emulateMedia({ colorScheme: 'dark' })
      await consentPage.waitForTimeout(300)
      await snap(consentPage, 'oauth-consent', 'dark', consentClip, recorded)
    }
    finally {
      await consentContext.close()
    }
  }

  // 2. Worker public key changed (TOFU pin mismatch dialog) in an isolated context.
  if (groups.has('worker-key-mismatch')) {
    if (!wsMain)
      throw new Error('worker-key-mismatch capture requires wsMain workspace')
    const adminCookie = parseSessionCookie(adminToken)
    const mismatchViewport = { width: 1120, height: 760 }
    const mismatchContext = await browser.newContext({
      baseURL: hubUrl,
      viewport: mismatchViewport,
      deviceScaleFactor: 2,
      colorScheme: 'light',
    })
    await hideSiteMediaTooltips(mismatchContext)
    try {
      await mismatchContext.addCookies([
        {
          name: adminCookie.name,
          value: adminCookie.value,
          domain: E2E_BROWSER_HOST,
          path: '/',
          httpOnly: true,
        },
      ])
      const mismatchPage = await mismatchContext.newPage()
      await mismatchPage.goto('/', { waitUntil: 'domcontentloaded' })
      await mismatchPage.locator(`[data-testid="workspace-item-${wsMain}"]:visible`).first().waitFor({ state: 'visible', timeout: 25_000 })
      const account = storageAccountFor(new URL(hubUrl).origin, adminUserId)
      const storedKey = accountStorageKey(account, KEY_KEY_PINS)
      await waitFor('worker key pin stored in IndexedDB', async () => {
        const row = await readEntry(mismatchPage, storedKey)
        const pins = row?.v as Record<string, { publicKeyHex: string, firstSeen: number }> | undefined
        return Boolean(pins?.[workerId]?.publicKeyHex)
      }, 20_000)

      const row = await readEntry(mismatchPage, storedKey)
      if (!row)
        throw new Error('key-pin storage missing before tamper')
      const pins = { ...(row.v as Record<string, { publicKeyHex: string, firstSeen: number }>) }
      const existing = pins[workerId]
      if (!existing)
        throw new Error(`key-pin missing for worker ${workerId}`)
      const flipped = (existing.publicKeyHex[0] === 'a'
        ? 'b'
        : 'a') + existing.publicKeyHex.slice(1)
      pins[workerId] = { ...existing, publicKeyHex: flipped }
      await writeEntry(mismatchPage, storedKey, pins, row.e)

      await mismatchPage.reload({ waitUntil: 'domcontentloaded' })
      const mismatchDialog = mismatchPage.locator('[data-testid="key-pin-mismatch-dialog"]').first()
      await mismatchDialog.waitFor({ state: 'visible', timeout: 25_000 })
      await waitForTheme(mismatchPage, 'light')
      const mismatchClip = clampClip({
        x: Math.max(0, (await requireBox(mismatchDialog, 'key pin mismatch dialog')).x - 48),
        y: Math.max(0, (await requireBox(mismatchDialog, 'key pin mismatch dialog')).y - 36),
        width: (await requireBox(mismatchDialog, 'key pin mismatch dialog')).width + 96,
        height: (await requireBox(mismatchDialog, 'key pin mismatch dialog')).height + 72,
      }, mismatchViewport)
      await snap(mismatchPage, 'worker-key-mismatch', 'light', mismatchClip, recorded)
      await waitForTheme(mismatchPage, 'dark')
      await snap(mismatchPage, 'worker-key-mismatch', 'dark', mismatchClip, recorded)
    }
    finally {
      await mismatchContext.close()
    }
  }

  // 3. Desktop LauncherView (Solo vs. Distributed mode picker).
  if (groups.has('launcher-view')) {
    const launcherViewport = { width: 920, height: 640 }
    const launcherContext = await browser.newContext({
      baseURL: hubUrl,
      viewport: launcherViewport,
      deviceScaleFactor: 2,
      colorScheme: 'light',
    })
    await hideSiteMediaTooltips(launcherContext)
    try {
      const launcherPage = await launcherContext.newPage()
      await launcherPage.goto('/login', { waitUntil: 'domcontentloaded' })
      await launcherPage.getByRole('button', { name: /Sign in/i }).first().waitFor({ state: 'visible', timeout: 20_000 })
      await launcherPage.evaluate(() => {
        const win = window as unknown as { __leapmux_disconnectDesktop?: () => void }
        win.__leapmux_disconnectDesktop?.()
      })
      await launcherPage.getByText('Choose how you\'d like to connect').waitFor({ state: 'visible', timeout: 10_000 })
      await waitFor('launcher view faded in', async () => {
        const opacity = await launcherPage.locator('h1').first().evaluate(el => Number.parseFloat(getComputedStyle(el.closest('div')?.parentElement ?? el).opacity || '1'))
        return opacity > 0.95
      }, 10_000)
      await waitForTheme(launcherPage, 'light')
      await snap(launcherPage, 'launcher-view', 'light', { x: 0, y: 0, ...launcherViewport }, recorded)
      await waitForTheme(launcherPage, 'dark')
      await snap(launcherPage, 'launcher-view', 'dark', { x: 0, y: 0, ...launcherViewport }, recorded)
    }
    finally {
      await launcherContext.close()
    }
  }
}

async function captureSshHostViews(
  browser: Browser,
  hubUrl: string,
  adminToken: string,
  newuserToken: string,
  gatewayWorkerId: string,
  sshDaemon: SshTestDaemonHandle,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  await cleanupSshHostsOnGateway(hubUrl, adminToken, gatewayWorkerId, sshDaemon)

  const adminCookie = parseSessionCookie(adminToken)
  const sshCtx = await browser.newContext({
    baseURL: hubUrl,
    viewport: VIEWPORT,
    deviceScaleFactor: 2,
    colorScheme: 'light',
  })
  await hideSiteMediaTooltips(sshCtx)
  await sshCtx.addCookies([
    {
      name: adminCookie.name,
      value: adminCookie.value,
      domain: E2E_BROWSER_HOST,
      path: '/',
      httpOnly: true,
    },
  ])

  const measurePaddedClip = async (
    locator: ReturnType<Page['locator']>,
    name: string,
    padX: number,
    padY: number,
    viewport: { width: number, height: number },
  ): Promise<ClipRect> => {
    const box = await requireBox(locator, name)
    return clampClip({
      x: Math.max(0, box.x - padX),
      y: Math.max(0, box.y - padY),
      width: box.width + padX * 2,
      height: box.height + padY * 2,
    }, viewport)
  }

  try {
    const p = await sshCtx.newPage()
    await presentSshMediaFixture(p, {
      sshAddr: sshDaemon.addr,
      sshUser: sshDaemon.sshUser,
      displayUser: 'dev',
      defaultHost: 'ml-train.internal',
      workerNames: ['gpu-devbox', 'ml-train', 'staging-box'],
    })
    await p.goto('/', { waitUntil: 'domcontentloaded' })

    const workersHeader = p.locator('[data-testid="section-header-workers"]:visible').first()
    await workersHeader.waitFor({ state: 'visible', timeout: 25_000 })
    if (await workersHeader.evaluate(el => el.hasAttribute('data-closed')))
      await workersHeader.locator('> [role="button"]').click()
    await p.locator('[data-testid="worker-row"]:visible').filter({ hasText: 'gpu-devbox' }).first().waitFor({ state: 'visible', timeout: 20_000 })

    // 1. Connect SSH host dialog with ~/.ssh/config discovery and green Test connection result
    //    (fresh unsaved ml-train alias; Trust & test verifies key without leaving a Saved badge).
    await p.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
    const sshDialog = p.locator('[data-testid="ssh-host-dialog"]').first()
    await sshDialog.waitFor({ state: 'visible', timeout: 10_000 })
    await sshDialog.locator('[data-testid="ssh-config-host-ml-train"]').waitFor({ state: 'visible', timeout: 15_000 })
    await sshDialog.locator('[data-testid="ssh-config-host-ml-train"]').click()
    await sshDialog.locator('[data-testid="ssh-host-test-button"]').click()
    const keyDialog = p.locator('[data-testid="ssh-host-key-dialog"]').first()
    await keyDialog.waitFor({ state: 'visible', timeout: 20_000 })
    await keyDialog.locator('[data-testid="ssh-host-key-trust"]').click()
    await sshDialog.locator('[data-testid="ssh-host-test-result"]').waitFor({ state: 'visible', timeout: 20_000 })
    await waitForTheme(p, 'light')
    const sshDialogClip = await measurePaddedClip(sshDialog, 'ssh-host-dialog', 40, 32, VIEWPORT)
    await snap(p, 'ssh-host-dialog', 'light', sshDialogClip, recorded)
    await waitForTheme(p, 'dark')
    await snap(p, 'ssh-host-dialog', 'dark', sshDialogClip, recorded)
    await waitForTheme(p, 'light')

    // Connect ml-train right from the dialog (its host key is already trusted from Trust & test).
    await sshDialog.locator('[data-testid="ssh-host-save-connect"]').click()
    await sshDialog.waitFor({ state: 'hidden', timeout: 30_000 })
    const mlRow = p.locator('[data-testid="worker-row"][data-ssh-host-id]:visible').filter({ hasText: 'ml-train' }).first()
    await mlRow.waitFor({ state: 'visible', timeout: 25_000 })
    await mlRow.locator('[data-testid="worker-ssh-badge"]').waitFor({ state: 'visible', timeout: 15_000 })

    // 2. Verify SSH host key (first-contact TOFU) on staging-box (distinct HostKeyAlias so its key
    //    is genuinely unknown). Capture light & dark, then cancel so staging-box stays in
    //    Unknown host key state with an inline Verify key button in the sidebar.
    await p.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
    await sshDialog.waitFor({ state: 'visible', timeout: 10_000 })
    await sshDialog.locator('[data-testid="ssh-config-host-staging-box"]').waitFor({ state: 'visible', timeout: 15_000 })
    await sshDialog.locator('[data-testid="ssh-config-host-staging-box"]').click()
    await sshDialog.locator('[data-testid="ssh-host-save-connect"]').click()
    await keyDialog.waitFor({ state: 'visible', timeout: 20_000 })
    await keyDialog.locator('[data-testid="ssh-host-key-fingerprint"]').waitFor({ state: 'visible', timeout: 10_000 })
    await waitForTheme(p, 'light')
    const keyVerifyClip = await measurePaddedClip(keyDialog, 'ssh-host-key-verify', 40, 32, VIEWPORT)
    await snap(p, 'ssh-host-key-verify', 'light', keyVerifyClip, recorded)
    await waitForTheme(p, 'dark')
    await snap(p, 'ssh-host-key-verify', 'dark', keyVerifyClip, recorded)
    await waitForTheme(p, 'light')
    await keyDialog.locator('[data-testid="ssh-host-key-cancel"]').click()
    await sshDialog.locator('[data-testid="ssh-host-cancel"]').click()
    await sshDialog.waitFor({ state: 'hidden', timeout: 5_000 })

    const stagingRow = p.locator('[data-testid="ssh-host-row"][data-ssh-host-id]:visible').filter({ hasText: 'staging-box' }).first()
    await stagingRow.waitFor({ state: 'visible', timeout: 15_000 })
    const verifyKeyBtn = p.getByRole('button', { name: 'Verify key' }).first()
    await verifyKeyBtn.waitFor({ state: 'visible', timeout: 15_000 })

    // 3. Workers sidebar showing Local, outbound gpu-devbox, connected ml-train (SSH), and staging-box (Verify key).
    // Collapse workspace sections above Workers so all rows and the Verify key button fit without vertical clipping.
    const collapsedAbove: string[] = []
    for (const sectionId of ['section-header-workspaces_in_progress', 'section-header-workspaces_archived']) {
      const hdr = p.locator(`[data-testid="${sectionId}"]:visible`).first()
      if (await hdr.isVisible().catch(() => false)) {
        const isClosed = await hdr.evaluate(el => el.hasAttribute('data-closed')).catch(() => true)
        if (!isClosed) {
          await hdr.locator('> [role="button"]').click()
          collapsedAbove.push(sectionId)
        }
      }
    }
    await p.waitForTimeout(200)
    await waitForTheme(p, 'light')
    const headerBox = await requireBox(workersHeader, 'workers section header')
    const stagingBox = await requireBox(stagingRow, 'staging-box row')
    const verifyKeyBox = await requireBox(verifyKeyBtn, 'verify key button')
    const bottomEdge = Math.max(stagingBox.y + stagingBox.height, verifyKeyBox.y + verifyKeyBox.height)
    const sidebarClip = clampClip({
      x: 0,
      y: Math.max(0, headerBox.y - 2),
      width: Math.max(headerBox.width, stagingBox.width) + 4,
      height: bottomEdge - headerBox.y + 20,
    }, VIEWPORT)
    await snap(p, 'workers-sidebar-ssh', 'light', sidebarClip, recorded)
    await waitForTheme(p, 'dark')
    await snap(p, 'workers-sidebar-ssh', 'dark', sidebarClip, recorded)
    await waitForTheme(p, 'light')
    for (const sectionId of collapsedAbove) {
      const hdr = p.locator(`[data-testid="${sectionId}"]:visible`).first()
      if (await hdr.isVisible().catch(() => false))
        await hdr.locator('> [role="button"]').click()
    }

    // 4. Worker selector showing online Workers (including SSH badge), SAVED SSH HOSTS inline Connect, and + Connect SSH host...
    const emptyCreateBtn = p.getByRole('button', { name: 'Create a new workspace...' }).first()
    if (await emptyCreateBtn.isVisible().catch(() => false)) {
      await emptyCreateBtn.click()
    }
    else {
      const wsSectionMenu = p.locator('[data-testid="sidebar-section-menu-workspaces_in_progress"]:visible').first()
      await wsSectionMenu.click()
      const newWsItem = p.locator('[data-testid="sidebar-new-workspace"]:visible').first()
      await newWsItem.waitFor({ state: 'visible', timeout: 10_000 })
      await newWsItem.click()
    }
    const wsDialog = p.getByRole('dialog').filter({
      has: p.getByTestId('worker-select-menu-trigger'),
    }).first()
    await wsDialog.waitFor({ state: 'visible', timeout: 10_000 })
    await wsDialog.getByTestId('worker-select-menu-trigger').click()
    const workerMenu = wsDialog.getByTestId('worker-select-menu')
    await workerMenu.waitFor({ state: 'visible', timeout: 10_000 })
    await workerMenu.getByText('staging-box').first().waitFor({ state: 'visible', timeout: 10_000 })

    await waitForTheme(p, 'light')
    const wsDialogBox = await requireBox(wsDialog, 'new workspace dialog for worker selector')
    const menuBox = await requireBox(workerMenu, 'worker selector menu')
    const selectorUnion = unionRects(
      {
        x: wsDialogBox.x,
        y: wsDialogBox.y,
        width: wsDialogBox.width,
        height: Math.min(wsDialogBox.height, 260),
      },
      menuBox,
    )
    const selectorClip = clampClip(padClip(selectorUnion, 28, 24), VIEWPORT)
    await snap(p, 'worker-selector-ssh', 'light', selectorClip, recorded)
    await waitForTheme(p, 'dark')
    await snap(p, 'worker-selector-ssh', 'dark', selectorClip, recorded)
    await waitForTheme(p, 'light')
    await p.keyboard.press('Escape')
    await p.keyboard.press('Escape')
    await wsDialog.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

    // 5. SSH host key changed refusal dialog (disconnect ml-train, rotate sshtestd key, reconnect).
    await mlRow.hover()
    await mlRow.locator('[aria-expanded]').first().click()
    await p.locator('[data-testid="worker-menu-disconnect-ssh"]').first().click()
    await p.getByText('SSH disconnected').first().waitFor({ state: 'visible', timeout: 15_000 })

    await sshDaemon.rotateHostKey()
    await mlRow.hover()
    await mlRow.locator('[aria-expanded]').first().click()
    await p.getByRole('menuitem', { name: /Connect SSH|Reconnect SSH/ }).first().click()
    await keyDialog.locator('[data-testid="ssh-host-key-changed-warning"]').waitFor({ state: 'visible', timeout: 20_000 })
    await waitForTheme(p, 'light')
    const keyChangedClip = await measurePaddedClip(keyDialog, 'ssh-host-key-changed', 40, 32, VIEWPORT)
    await snap(p, 'ssh-host-key-changed', 'light', keyChangedClip, recorded)
    await waitForTheme(p, 'dark')
    await snap(p, 'ssh-host-key-changed', 'dark', keyChangedClip, recorded)
    await waitForTheme(p, 'light')
    await keyDialog.locator('[data-testid="ssh-host-key-close"]').click()
    await keyDialog.waitFor({ state: 'hidden', timeout: 5_000 })
  }
  finally {
    await sshCtx.close()
    await cleanupSshHostsOnGateway(hubUrl, adminToken, gatewayWorkerId, sshDaemon)
  }

  // 6. Desktop Distributed zero-gateway setup panel (real zero-Worker account + Desktop bridge mock).
  const desktopViewport = { width: 1120, height: 760 }
  const newuserCookie = parseSessionCookie(newuserToken)
  const desktopCtx = await browser.newContext({
    baseURL: hubUrl,
    viewport: desktopViewport,
    deviceScaleFactor: 2,
    colorScheme: 'light',
  })
  await hideSiteMediaTooltips(desktopCtx)
  await desktopCtx.addCookies([
    {
      name: newuserCookie.name,
      value: newuserCookie.value,
      domain: E2E_BROWSER_HOST,
      path: '/',
      httpOnly: true,
    },
  ])
  try {
    const dp = await desktopCtx.newPage()
    await installDesktopBridgeMock(dp)
    await dp.addInitScript(() => {
      const win = window as unknown as {
        __TAURI_INVOKE__: (cmd: string, args?: Record<string, unknown>) => Promise<unknown>
      }
      const status = {
        enabled: false,
        state: 'disabled',
        workerId: '',
        errorMessage: '',
        resetEpoch: 1,
      }
      win.__TAURI_INVOKE__ = (cmd) => {
        switch (cmd) {
          case 'get_runtime_state':
            return Promise.resolve({
              shellMode: 'distributed',
              connected: true,
              hubUrl: 'https://leapmux.example.com',
              localWorkerRunning: false,
              localWorkerId: '',
              capabilities: {
                mode: 'tauri-desktop-distributed',
                tunnels: true,
                localWorker: true,
                appControl: true,
                windowControl: true,
                systemPermissions: true,
                localSolo: false,
                sshInteractiveAuth: true,
              },
            })
          case 'get_startup_info':
            return Promise.resolve({
              config: {
                mode: 'distributed',
                hub_url: 'https://leapmux.example.com',
                window_width: 1120,
                window_height: 760,
                window_mode: 'normal',
              },
              build_info: {
                version: '0.4.0',
                commit_hash: 'docs',
                commit_time: '2026-01-01T00:00:00Z',
                build_time: '2026-01-01T00:00:00Z',
                branch: 'main',
              },
              launch_visibility: 'normal',
            })
          case 'get_local_worker_status':
          case 'reconcile_local_worker':
            return Promise.resolve({ ...status })
          case 'check_full_disk_access':
            return Promise.resolve(true)
          case 'list_tunnels':
            return Promise.resolve({ tunnels: [], channelEpoch: 'epoch-1' })
          case 'list_external_apps':
            return Promise.resolve([])
          default:
            return Promise.resolve(null)
        }
      }
      const rewriteHubHost = () => {
        const localHost = window.location.host
        if (!localHost)
          return
        for (const el of document.querySelectorAll('[data-testid="local-worker-consent-copy"]')) {
          const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
          for (let node = walker.nextNode(); node; node = walker.nextNode()) {
            const val = node.nodeValue ?? ''
            if (val.includes(localHost))
              node.nodeValue = val.replaceAll(localHost, 'leapmux.example.com')
          }
        }
      }
      const observeHubHost = () => {
        rewriteHubHost()
        new MutationObserver(rewriteHubHost).observe(document.body, { childList: true, subtree: true, characterData: true })
      }
      if (document.body)
        observeHubHost()
      else
        document.addEventListener('DOMContentLoaded', observeHubHost, { once: true })
    })
    await dp.goto('/', { waitUntil: 'domcontentloaded' })
    const desktopWorkersHeader = dp.locator('[data-testid="section-header-workers"]:visible').first()
    await desktopWorkersHeader.waitFor({ state: 'visible', timeout: 25_000 })
    if (await desktopWorkersHeader.evaluate(el => el.hasAttribute('data-closed')))
      await desktopWorkersHeader.locator('> [role="button"]').click()
    await dp.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
    const setupDialog = dp.locator('[data-testid="ssh-host-dialog"]').first()
    await setupDialog.waitFor({ state: 'visible', timeout: 10_000 })
    await setupDialog.locator('[data-testid="ssh-host-unavailable"]').waitFor({ state: 'visible', timeout: 15_000 })
    await waitForTheme(dp, 'light')
    const setupClip = await measurePaddedClip(setupDialog, 'ssh-setup-desktop', 40, 32, desktopViewport)
    await snap(dp, 'ssh-setup-desktop', 'light', setupClip, recorded)
    await waitForTheme(dp, 'dark')
    await snap(dp, 'ssh-setup-desktop', 'dark', setupClip, recorded)
  }
  finally {
    await desktopCtx.close()
  }
}

async function captureTranscriptNavigationViews(
  browser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: Awaited<ReturnType<typeof createFixtureRepos>>,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const { hubUrl, adminToken, workerId } = server
  const wsNav = await createWorkspaceViaAPI(hubUrl, adminToken, 'Payment gateway audit')
  const adminCookie = parseSessionCookie(adminToken)
  const navCtx = await browser.newContext({
    baseURL: hubUrl,
    viewport: VIEWPORT,
    deviceScaleFactor: 2,
    colorScheme: 'light',
  })
  await usePlainBusyText(navCtx)
  await hideSiteMediaTooltips(navCtx)
  await navCtx.addCookies([
    {
      name: adminCookie.name,
      value: adminCookie.value,
      domain: E2E_BROWSER_HOST,
      path: '/',
      httpOnly: true,
    },
  ])
  const p = await navCtx.newPage()
  try {
    await openAgentViaAPI(server, wsNav, deliberateWorkingDir(repos.wtRetryJitter, 'documentation transcript navigation screenshots'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'default' },
      }),
      title: 'Gateway audit',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsNav, 1, 45_000)

    await p.clock.install()
    await p.goto('/', { waitUntil: 'domcontentloaded' })
    const wsRow = p.locator(`[data-testid="workspace-item-${wsNav}"]:visible`).first()
    await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
    if (await wsRow.getAttribute('data-active') !== 'true')
      await wsRow.getByTestId('workspace-title').click()
    const tile = p.locator('[data-testid="tile"]').first()
    await tile.waitFor({ state: 'visible', timeout: 20_000 })

    await seedTranscriptNavSteps(p, tile, TRANSCRIPT_NAV_TURNS)

    const rail = await waitForTranscriptNavRailReady(p, TRANSCRIPT_NAV_PROMPT_COUNT)
    const chatClip = await centerCanvasClip(p)
    const scroller = chatScrollContainer(p)
    const scrollerBox = await requireBox(scroller, 'transcript navigation scroller')
    const lightRailNow = () => lightScrollRail(p, rail, scrollerBox)

    // 1. Scroll rail + clickable landmark lens (light & dark).
    await lightRailNow()
    const firstReaderMark = visibleOnly(p.locator(`${RAIL_MARK}[data-lane="reader"]`)).first()
    const markBox = await requireBox(firstReaderMark, 'first reader mark')
    await p.mouse.move(markBox.x + markBox.width / 2, markBox.y + markBox.height / 2)
    await visibleOnly(p.locator(LENS)).waitFor({ state: 'visible', timeout: 10_000 })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(p, theme)
      await snap(p, 'transcript-scroll-rail-lens', theme, chatClip, recorded)
    }

    // 2. Active press-and-scrub fine-step lens, tightly cropped around the lens, caret, and rail (light & dark).
    const railBox = await requireBox(rail, 'transcript scroll rail')
    const midReaderMark = visibleOnly(p.locator(`${RAIL_MARK}[data-lane="reader"]`)).nth(8)
    const midMarkBox = await requireBox(midReaderMark, 'middle reader mark')
    const scrubStartX = railBox.x + railBox.width / 2
    const scrubStartY = midMarkBox.y + midMarkBox.height / 2
    await p.mouse.move(scrubStartX, scrubStartY)
    await p.mouse.down()
    try {
      await visibleOnly(p.locator(RAIL_CARET)).waitFor({ state: 'visible', timeout: 10_000 })
      // Drag 80px left of the rail to enter fine-step mode and surface the "Fine steps" hint.
      await p.mouse.move(railBox.x - 80, scrubStartY, { steps: 6 })
      const hint = visibleOnly(p.locator(LENS_HINT))
      await waitFor('fine-step scrub hint', async () => (await hint.textContent())?.trim() === 'Fine steps', 10_000)
      const scrubLensBox = await requireBox(visibleOnly(p.locator(LENS)), 'fine-step lens')
      const scrubCaretBox = await requireBox(visibleOnly(p.locator(RAIL_CARET)), 'rail scrub caret')
      const scrubUnion = unionRects(scrubLensBox, scrubCaretBox)
      const scrubX = Math.max(chatClip.x, scrubUnion.x - 96)
      const scrubY = Math.max(chatClip.y, scrubUnion.y - 48)
      const scrubClip = clampClip({
        x: scrubX,
        y: scrubY,
        width: Math.min(chatClip.x + chatClip.width - scrubX, (railBox.x + railBox.width + 2) - scrubX),
        height: Math.min(chatClip.y + chatClip.height - scrubY, (scrubUnion.y + scrubUnion.height + 56) - scrubY),
      })
      for (const theme of ['light', 'dark'] as const) {
        await waitForTheme(p, theme)
        await snap(p, 'transcript-scroll-rail-scrub', theme, scrubClip, recorded)
      }
      // Return onto the viewport thumb before releasing so scrub cancels without moving the view.
      const thumbBox = await requireBox(visibleOnly(p.locator(THUMB)), 'scroll rail thumb')
      await p.mouse.move(thumbBox.x + thumbBox.width / 2, thumbBox.y + thumbBox.height / 2, { steps: 4 })
    }
    finally {
      await p.mouse.up()
    }

    // 3. Click the highlighted row in the landmark lens so the header Back button activates, then open Outline (light & dark).
    await lightRailNow()
    await p.mouse.move(markBox.x + markBox.width / 2, markBox.y + markBox.height / 2)
    await visibleOnly(p.locator(LENS)).waitFor({ state: 'visible', timeout: 10_000 })
    await visibleOnly(p.locator(LENS_CURRENT_ROW)).first().click()
    const headerBack = visibleOnly(p.locator(EPISODE_HEADER_BACK))
    await waitFor('episode header Back button enabled', () => locatorIsEnabledQuick(headerBack), 10_000)
    await visibleOnly(p.locator(EPISODE_HEADER_TOGGLE)).click()
    const outline = visibleOnly(p.locator(OUTLINE))
    await outline.waitFor({ state: 'visible', timeout: 10_000 })
    await outline.locator(OUTLINE_EPISODE_TOGGLE).first().click()
    await p.waitForTimeout(200)
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(p, theme)
      await lightRailNow()
      await snap(p, 'transcript-outline-panel', theme, chatClip, recorded)
    }

    // 4. Filtered Outline ("Needs you"), tightly cropped around the header pill, Outline panel, and rail (light & dark).
    await outline.getByRole('radio', { name: 'Needs you' }).click()
    await p.waitForTimeout(200)
    const headerBox = await requireBox(visibleOnly(p.locator(EPISODE_HEADER)), 'episode header for filtered outline')
    const outlineBox = await requireBox(outline, 'filtered outline panel')
    const filteredX = Math.max(chatClip.x, outlineBox.x - 56)
    const filteredY = Math.max(chatClip.y, headerBox.y - 8)
    const filteredClip = clampClip({
      x: filteredX,
      y: filteredY,
      width: Math.min(chatClip.x + chatClip.width - filteredX, (railBox.x + railBox.width + 2) - filteredX),
      height: Math.min(chatClip.y + chatClip.height - filteredY, (outlineBox.y + outlineBox.height + 24) - filteredY),
    })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(p, theme)
      await lightRailNow()
      await snap(p, 'transcript-outline-filtered', theme, filteredClip, recorded)
    }

    // 5. Mobile touch header pill (cropped) and drop-down Outline sheet (390x700 coarse pointer, light & dark).
    const mobileViewport = { width: 390, height: 700 }
    const navStorageState = await navCtx.storageState()
    const mobileNavCtx = await browser.newContext({
      baseURL: hubUrl,
      viewport: mobileViewport,
      deviceScaleFactor: 2,
      isMobile: true,
      hasTouch: true,
      colorScheme: 'light',
      storageState: navStorageState,
    })
    await usePlainBusyText(mobileNavCtx)
    await hideSiteMediaTooltips(mobileNavCtx)
    const mp = await mobileNavCtx.newPage()
    try {
      await mp.goto('/', { waitUntil: 'domcontentloaded' })
      const mobileRail = await waitForTranscriptNavRailReady(mp, TRANSCRIPT_NAV_PROMPT_COUNT)

      // Jump to a descriptive recent episode via the Outline so Back activates in teal and the
      // current row sits cleanly inside the drop-down sheet when reopened.
      await visibleOnly(mp.locator(EPISODE_HEADER_TOGGLE)).click()
      const mobileOutline = visibleOnly(mp.locator(OUTLINE))
      await mobileOutline.waitFor({ state: 'visible', timeout: 10_000 })
      await visibleOnly(mp.locator(OUTLINE_EPISODE))
        .filter({ hasText: 'Inspect internal/audit/pii_redactor_legacy.go' })
        .first()
        .click()
      await mobileOutline.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
      const mobileBack = visibleOnly(mp.locator(EPISODE_HEADER_BACK))
      await waitFor('mobile header Back button enabled', () => locatorIsEnabledQuick(mobileBack), 10_000)

      const mobileScrollerBox = await requireBox(chatScrollContainer(mp), 'mobile transcript scroller')
      const wakeMobileRail = async () => {
        const swipeX = mobileScrollerBox.x + mobileScrollerBox.width / 3
        await touchSwipe(mp, {
          from: { x: swipeX, y: mobileScrollerBox.y + mobileScrollerBox.height * 0.5 },
          to: { x: swipeX, y: mobileScrollerBox.y + mobileScrollerBox.height * 0.52 },
        })
        await waitFor('mobile scroll rail lit', async () => {
          return (await mobileRail.evaluate(el => getComputedStyle(el).opacity)) === '1'
        }, 5_000)
      }

      const mobileHeaderClip: ClipRect = {
        x: 0,
        y: 0,
        width: mobileViewport.width,
        height: 320,
      }
      for (const theme of ['light', 'dark'] as const) {
        await waitForTheme(mp, theme)
        await wakeMobileRail()
        await snap(mp, 'transcript-header-mobile', theme, mobileHeaderClip, recorded)
      }

      // Open the drop-down Outline sheet directly beneath the episode header and wait for the slide to settle.
      await visibleOnly(mp.locator(EPISODE_HEADER_TOGGLE)).click()
      await mobileOutline.waitFor({ state: 'visible', timeout: 10_000 })
      const mobileHeaderBox = await requireBox(visibleOnly(mp.locator(EPISODE_HEADER)), 'mobile episode header')
      await waitFor('mobile outline settled below header', async () => {
        const box = await mobileOutline.boundingBox()
        return box !== null && Math.abs(box.y - (mobileHeaderBox.y + mobileHeaderBox.height)) <= 1
      }, 5_000)
      const mobileFullClip: ClipRect = { x: 0, y: 0, ...mobileViewport }
      for (const theme of ['light', 'dark'] as const) {
        await waitForTheme(mp, theme)
        await snap(mp, 'transcript-outline-mobile', theme, mobileFullClip, recorded)
      }
    }
    finally {
      await mobileNavCtx.close()
    }

    // 6. Close Outline, return to the tail, flush read position, append a turn, and simulate an 11-minute absence.
    await waitForTheme(p, 'light')
    await outline.locator(OUTLINE_CLOSE).click()
    await outline.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
    await headerBack.click()
    await waitFor('episode header Back button disabled after returning', async () => !(await locatorIsEnabledQuick(headerBack)), 10_000)
    await p.mouse.move(scrollerBox.x + scrollerBox.width / 2, scrollerBox.y + scrollerBox.height / 2)
    await p.mouse.wheel(0, 600)
    await p.clock.fastForward(6_000)

    await typeComposerAndSend(p, TRANSCRIPT_NAV_NEW_TURN.prompt)
    await waitForTileAnswer(tile, TRANSCRIPT_NAV_NEW_TURN.marker)
    await p.locator('[data-testid="thinking-indicator"]:visible').waitFor({ state: 'hidden', timeout: 10_000 }).catch(() => {})
    await p.clock.fastForward(11 * 60 * 1000)
    await p.mouse.move(scrollerBox.x + scrollerBox.width / 2, scrollerBox.y + scrollerBox.height / 2)
    await p.mouse.wheel(0, 120)

    const pill = visibleOnly(p.locator(READ_MARKER_PILL))
    await pill.waitFor({ state: 'visible', timeout: 15_000 })
    await visibleOnly(p.locator(RAIL_READ_LINE)).waitFor({ state: 'visible', timeout: 10_000 })
    await pill.click()
    await visibleOnly(p.locator(READ_DIVIDER)).waitFor({ state: 'visible', timeout: 10_000 })
    await visibleOnly(p.locator(EPISODE_HEADER)).waitFor({ state: 'visible', timeout: 10_000 })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(p, theme)
      await p.mouse.move(scrollerBox.x + scrollerBox.width / 2, scrollerBox.y + scrollerBox.height / 2)
      await p.mouse.wheel(0, 1)
      await waitFor('scroll rail lit for read position', async () => {
        return (await rail.evaluate(el => getComputedStyle(el).opacity)) === '1'
      }, 5_000)
      await snap(p, 'transcript-read-position', theme, chatClip, recorded)
    }
  }
  finally {
    await navCtx.close()
    await deleteWorkspaceViaAPI(hubUrl, adminToken, wsNav).catch(() => {})
  }
}

/**
 * Wait until the Browser tab of `pane` draws a frame whose seq is above `afterSeq`, and return that seq.
 * See `waitForBrowserFrame` of the browser specs, whose `expect.poll` has no test runner here to set its timeout.
 */
async function waitForBrowserPaneFrame(pane: Locator, afterSeq: number): Promise<number> {
  const viewport = pane.getByTestId('browser-viewport')
  return waitFor(`the Browser tab draws a frame after frame ${afterSeq}`, async () => {
    const seq = browserFrameSeq(await viewport.getAttribute('data-frame-seq'))
    return seq > afterSeq
      ? seq
      : undefined
  }, 30_000)
}

/** The button of a Browser tab's banner while each controller controls the tab. */
const BROWSER_CONTROL_BUTTON = {
  agent: 'browser-take-control',
  user: 'browser-hand-back',
} as const

/**
 * Press the button of the banner of `pane`, and wait until `controller` controls the tab and the banner's new button
 * is enabled. The new button shows a spinner until the Worker confirms the change, which can come after the banner
 * already states the new controller.
 */
async function switchBrowserController(pane: Locator, controller: 'agent' | 'user'): Promise<void> {
  const banner = pane.getByTestId('browser-control-banner')
  const previous = controller === 'user'
    ? 'agent'
    : 'user'
  await pane.getByTestId(BROWSER_CONTROL_BUTTON[previous]).click()
  await waitFor(`the ${controller} controls the Browser tab`, async () => (await banner.getAttribute('data-controller')) === controller, 15_000)
  await waitFor(`the banner offers its button to the ${controller}`, () => locatorIsEnabledQuick(pane.getByTestId(BROWSER_CONTROL_BUTTON[controller])), 15_000)
}

/** How much of the page, in CSS px below the control banner, the approval banner screenshot shows. */
const APPROVAL_CLIP_PAGE_PX = 260

/**
 * The Browser tab screenshots (light & dark), in a workspace of their own:
 * - `browser-tab-agent-control`: an agent opened the billing app's settings page with `leapmux browser open`, so it
 *   controls the tab.
 * - `browser-tab-user-control`: the same tab after Take control.
 * - `browser-pick-popover`: the Element popover of a pick of the page's Save button, addressed to that agent.
 * - `browser-approval-banner`: under the agent policy Ask, the banner that asks the user to let that agent's next
 *   command, a snapshot, use the browser.
 *
 * The page fits the pane (Fit to pane), so the screenshots show it at its own size and not scaled down into a
 * letterbox. Only the user sets the viewport from the toolbar, so the user takes control for that and hands the tab
 * back, as a user who watches the agent would.
 */
async function captureBrowserTabViews(
  browser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  repos: Awaited<ReturnType<typeof createFixtureRepos>>,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const { hubUrl, adminToken, workerId } = server
  const pageServer = await startSiteBrowserPageServer()
  let wsBrowser: string | undefined
  let ctx: BrowserContext | undefined
  // The Worker keeps the agent policy, so the cleanup sets it back to On once the capture changed it.
  let askPolicy = false
  try {
    wsBrowser = await createWorkspaceViaAPI(hubUrl, adminToken, 'Billing settings')
    const agentId = await openAgentViaAPI(server, wsBrowser, deliberateWorkingDir(repos.billingWebRepo, 'documentation Browser tab screenshots'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        // The agent runs `leapmux browser` in its Bash tool with no permission prompt.
        optionValues: { permissionMode: 'bypassPermissions' },
      }),
      title: 'Settings form',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsBrowser, 1, 45_000)

    ctx = await browser.newContext({
      baseURL: hubUrl,
      viewport: VIEWPORT,
      deviceScaleFactor: 2,
      colorScheme: 'light',
    })
    await usePlainBusyText(ctx)
    await hideSiteMediaTooltips(ctx)
    const adminCookie = parseSessionCookie(adminToken)
    await ctx.addCookies([
      {
        name: adminCookie.name,
        value: adminCookie.value,
        domain: E2E_BROWSER_HOST,
        path: '/',
        httpOnly: true,
      },
    ])
    const p = await ctx.newPage()
    await p.goto('/', { waitUntil: 'domcontentloaded' })
    const wsRow = p.locator(`[data-testid="workspace-item-${wsBrowser}"]:visible`).first()
    await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
    if (await wsRow.getAttribute('data-active') !== 'true')
      await wsRow.getByTestId('workspace-title').click()
    const tile = p.locator('[data-testid="tile"]').first()
    await tile.waitFor({ state: 'visible', timeout: 20_000 })
    await p.locator(`[data-testid="tab"]${tabIdSelector(agentId)}:visible`).first().click()

    // The agent opens the page in a Browser tab right after its own tab, in the background.
    await typeComposerAndSend(p, BROWSER_TAB_TURN.prompt(pageServer.url))
    await waitForTileAnswer(tile, BROWSER_TAB_TURN.marker)
    const browserTab = browserTabs(p).filter({ visible: true }).first()
    await browserTab.waitFor({ state: 'visible', timeout: 15_000 })
    const browserTabId = await browserTab.getAttribute('data-tab-id')
    if (!browserTabId)
      throw new Error('The Browser tab that the agent opened has no tab ID.')
    await browserTab.click()
    await waitFor('the Browser tab shows the page title', async () => (await browserTab.textContent())?.includes(SETTINGS_PAGE_TITLE), 20_000)
    const pane = browserPane(p, browserTabId)
    const banner = pane.getByTestId('browser-control-banner')
    await waitFor('the agent controls its Browser tab', async () => (await banner.getAttribute('data-controller')) === 'agent', 20_000)
    const openedFrame = await waitForBrowserPaneFrame(pane, 0)

    await switchBrowserController(pane, 'user')
    await pane.getByTestId('browser-viewport-menu-trigger').click()
    await p.getByTestId('browser-viewport-fit').click()
    const viewportBox = await requireBox(pane.getByTestId('browser-viewport'), 'Browser tab viewport')
    // The page takes the size of the pane in a frame after the old one.
    await waitForBrowserPaneFrame(pane, openedFrame)
    await switchBrowserController(pane, 'agent')
    // The pointer rests on the banner's text, so no button shows its hover state.
    const bannerText = banner.getByText('is using this browser')
    await bannerText.hover()
    await p.waitForTimeout(300)

    const controlClip = await centerCanvasClip(p)
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(p, theme)
      await snap(p, 'browser-tab-agent-control', theme, controlClip, recorded)
    }
    await waitForTheme(p, 'light')

    await switchBrowserController(pane, 'user')
    await banner.getByText('You control this browser').hover()
    await p.waitForTimeout(300)
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(p, theme)
      await snap(p, 'browser-tab-user-control', theme, controlClip, recorded)
    }
    await waitForTheme(p, 'light')

    // Pick the Save button through the canvas. The save bar is fixed to the bottom of the page, and the page has the
    // size of the viewport, so the button's place follows from the viewport alone.
    const pick = pane.getByTestId('browser-pick')
    await pick.click()
    await waitFor('the element picker is on', async () => (await pick.getAttribute('aria-pressed')) === 'true', 10_000)
    const save = saveButtonCenter({
      width: Math.round(viewportBox.width),
      height: Math.round(viewportBox.height),
    })
    await p.mouse.move(viewportBox.x + save.x, viewportBox.y + save.y, { steps: 4 })
    await p.mouse.click(viewportBox.x + save.x, viewportBox.y + save.y)
    const popover = pane.getByTestId('browser-pick-popover')
    await popover.waitFor({ state: 'visible', timeout: 20_000 })
    await waitFor('the pick states the Save button', async () => (await popover.getByTestId('browser-pick-element').textContent())?.includes('button "Save"'), 10_000)
    const sourceLine = `${SAVE_BUTTON_SOURCE.file}:${SAVE_BUTTON_SOURCE.line}`
    await waitFor(`the pick states its source ${sourceLine}`, async () => {
      const text = await popover.getByTestId('browser-pick-source').textContent()
      return Boolean(text?.includes(sourceLine) && text.includes('<SaveBar>'))
    }, 10_000)
    if (await popover.getByTestId('browser-pick-approximate').count() > 0)
      throw new Error(`The pick marks its source ${sourceLine} as approximate, so the page and src/SaveBar.tsx disagree.`)
    await popover.getByTestId('browser-pick-crop').waitFor({ state: 'visible', timeout: 10_000 })
    // Address the pick to the agent that owns the tab, as a user does before Send.
    await popover.getByTestId('browser-pick-to-trigger').click()
    const owner = p.getByTestId(`browser-pick-to-suggestion-${agentId}`)
    await owner.waitFor({ state: 'visible', timeout: 10_000 })
    await owner.click()
    await owner.waitFor({ state: 'hidden', timeout: 5_000 })
    await popover.getByTestId('browser-pick-note').fill('Save does nothing after I change the billing email. Why?')
    await popover.locator('header').hover()
    await p.waitForTimeout(300)

    const paneBox = await requireBox(pane, 'Browser tab pane')
    const pickClip = clampClip(paneBox)
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(p, theme)
      await snap(p, 'browser-pick-popover', theme, pickClip, recorded)
    }
    await waitForTheme(p, 'light')
    await p.keyboard.press('Escape')
    await popover.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

    // Under the agent policy Ask, the agent's next browser command waits until the user answers in the Browser tab.
    // The user took control for the screenshots above, so the user hands the tab back first.
    await switchBrowserController(pane, 'agent')
    askPolicy = true
    await setWorkerBrowserPolicyViaAPI(server, WorkerBrowserAgentPolicy.ASK)
    const agentTab = p.locator(`[data-testid="tab"]${tabIdSelector(agentId)}:visible`).first()
    await agentTab.click()
    await typeComposerAndSend(p, BROWSER_APPROVAL_TURN.prompt)
    await browserTab.click()
    const approval = pane.getByTestId('browser-approval')
    await approval.waitFor({ state: 'visible', timeout: 30_000 })
    await approval.getByTestId('browser-approval-title').hover()
    await p.waitForTimeout(300)
    // The toolbar, the banners, and the top of the page; the clip ends above the toast of the same approval, which
    // shows at the bottom of the window.
    const bannerBox = await requireBox(banner, 'Browser tab control banner')
    const approvalClip = clampClip({
      x: paneBox.x,
      y: paneBox.y,
      width: paneBox.width,
      height: bannerBox.y + bannerBox.height - paneBox.y + APPROVAL_CLIP_PAGE_PX,
    })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(p, theme)
      await snap(p, 'browser-approval-banner', theme, approvalClip, recorded)
    }
    await waitForTheme(p, 'light')
    await approval.getByTestId('browser-approval-allow').click()
    await approval.waitFor({ state: 'hidden', timeout: 10_000 })
    await agentTab.click()
    await waitForTileAnswer(tile, BROWSER_APPROVAL_TURN.marker)
  }
  finally {
    // Each cleanup runs even when another one fails.
    await finishCleanup([
      askPolicy
        ? setWorkerBrowserPolicyViaAPI(server, WorkerBrowserAgentPolicy.ON)
        : Promise.resolve(),
      ctx?.close() ?? Promise.resolve(),
      wsBrowser
        ? deleteWorkspaceViaAPI(hubUrl, adminToken, wsBrowser).catch(() => {})
        : Promise.resolve(),
      pageServer.close(),
    ])
  }
}

async function main(): Promise<void> {
  // initGitRepo of the E2E helpers runs git with this environment, and so does each process that
  // the suite starts. A generator that a git hook starts would otherwise build its fixtures in the
  // repository of that hook.
  deleteRepositoryGitEnv(process.env)
  // Validate CLI targets (or DOCS_CLIPS_ONLY / DOCS_CLIPS_FILTER) before starting any process.
  const selection = parseMediaSelection(process.argv.slice(2), process.env)
  if (selection.mode === 'list') {
    console.log(formatMediaTargetList())
    return
  }
  if (selection.mode === 'help') {
    console.log(formatMediaUsage())
    return
  }
  const plan = selection
  setSiteMediaSnapFilter(plan.isFiltered
    ? plan.screenshots
    : null)
  if (plan.isFiltered) {
    const parts: string[] = []
    if (plan.screenshots.size > 0)
      parts.push(`screenshots=[${[...plan.screenshots].join(', ')}]`)
    if (plan.clips.length > 0)
      parts.push(`clips=[${plan.clips.join(', ')}]`)
    console.log(`Selective site media run: ${parts.join(' ')}`)
  }
  mkdirSync(OUT_DIR, { recursive: true })
  // Native agent CLIs read instruction files from ancestor directories and
  // macOS caps Unix domain socket paths at 104 bytes, so keep the ephemeral
  // run root under /tmp (matching frontend/scripts/run-e2e.ts) and remove it
  // unconditionally in finally.
  const runDir = mkdtempSync(join(realpathSync('/tmp'), 'lm-docs-'))
  let secondWorker: ChildProcess | undefined
  let suiteStop: (() => Promise<void>) | undefined
  let sshDaemon: SshTestDaemonHandle | undefined
  let hubUrlForCleanup: string | undefined
  let mockModelUrl: string | undefined
  const recordedClips: Record<string, ClipRect> = {}

  try {
    if (plan.groups.has('developer-tools')) {
      await captureDeveloperToolsViews(recordedClips)
      if (plan.groups.size === 1 && !plan.clips.length)
        return
    }
    console.log(`Creating deterministic fixture repos in ${runDir} ...`)
    const repos = createFixtureRepos(runDir)

    // Isolate the bundled Local Worker from the developer's real ~/.ssh/config and
    // ~/.ssh/known_hosts on every media run; when SSH media is selected, startSshTestDaemon
    // populates these exact disposable files with the in-process sshtestd aliases.
    const sshWorkDir = join(runDir, 'ssh-fixture')
    mkdirSync(sshWorkDir, { recursive: true })
    const sshConfigPath = join(sshWorkDir, 'ssh_config')
    const sshKnownHostsPath = join(sshWorkDir, 'known_hosts')
    writeFileSync(sshConfigPath, '', { mode: 0o600 })
    writeFileSync(sshKnownHostsPath, '', { mode: 0o600 })
    if (process.platform !== 'win32') {
      chmodSync(sshConfigPath, 0o600)
      chmodSync(sshKnownHostsPath, 0o600)
    }

    console.log('Starting real LeapMux Hub + Worker + mock model server ...')
    const suite = await startSuiteServer({
      binaryPath: BINARY_PATH,
      tmpDir: runDir,
      runRoot: runDir,
      env: {
        ...MEDIA_WORKER_SHELL_ENV,
        LEAPMUX_SSH_WORKER_BINARY: BINARY_PATH,
        LEAPMUX_SSH_CONFIG: sshConfigPath,
        LEAPMUX_SSH_KNOWN_HOSTS: sshKnownHostsPath,
        // The Local Worker is the embedded Worker of `daemon dev`, which reads its browser settings from the Hub's
        // LEAPMUX_HUB_* variables. It runs Playwright's own Chromium, as the E2E suite's Worker does
        // (tests/e2e/global-setup.ts), so no run downloads Chrome for Testing.
        LEAPMUX_HUB_BROWSER_EXECUTABLE: chromium.executablePath(),
      },
    })
    suiteStop = suite.stop
    const { state } = suite
    hubUrlForCleanup = state.hubUrl
    mockModelUrl = state.mockModelUrl

    if (plan.groups.has('preferences')) {
      await captureAccountPreferences(state.hubUrl, state.adminToken, recordedClips)
      if (!plan.clips.length && [...plan.groups].every(group => group === 'preferences' || group === 'developer-tools'))
        return
    }
    if (plan.needsSshFixture) {
      console.log('Starting in-process OpenSSH test daemon (sshtestd) ...')
      sshDaemon = await startSshTestDaemon({
        workDir: sshWorkDir,
        trackDir: runDir,
        binaryPath: BINARY_PATH,
        agentEnv: state.agentEnv,
        user: 'dev',
        aliases: ['ml-train', 'staging-box'],
        distinctHostKeyAliases: true,
        repoName: 'ml-service',
        cleanShellPrompt: true,
      })
      await waitForWorkerSshEnabled(state.hubUrl, state.adminToken, state.workerId)
    }

    console.log('Registering second online Worker (gpu-devbox) ...')
    const gpuWorker = await startSecondWorker(runDir, state.hubUrl, state.adminToken, state.agentEnv)
    secondWorker = gpuWorker.proc

    // Extend the ambient scenario so clean human prompts (no E2E markers) get
    // realistic, deterministic tool calls and responses.
    await extendMockModelScenario(state.mockModelUrl, AMBIENT_SCENARIO_ID, {
      rules: [
        ...fleetRules(repos),
        ...mobileDiffRules(repos),
        ...workspaceTabRules(),
        ...transcriptNavRules(repos),
        ...browserTabRules(),
        {
          // Codex consolidates its memories after a turn, in requests of its own. The shared
          // housekeeping rule matches another wording of that request. Without this rule each
          // request takes one queued answer of the Claude Code turn below.
          name: 'codex-memory-summary',
          priority: 'high',
          when: { protocol: 'openai-responses', user: 'Consolidate the supplied rollout summaries' },
          respond: { text: 'No memories to consolidate.' },
        },
        {
          name: 'antigravity-title',
          priority: 'high',
          when: { system: 'conversation title generator' },
          respond: { text: 'Audit token refresh' },
        },
        {
          name: 'goals-todo-checklist',
          priority: 'high',
          once: true,
          when: { user: 'Track the retry backoff release checklist' },
          respond: {
            text: 'I updated the release checklist in the Goals & To-dos sidebar.',
            toolCalls: [
              updateTodosToolCall(AgentProvider.CLAUDE_CODE, 'call_todos_retry', [
                { step: 'Add full-jitter backoff in internal/retry/backoff.go', status: 'completed' },
                { step: 'Verify 16-goroutine stress benchmark with -race', status: 'completed' },
                { step: 'Review webhook.go staged and unstaged diff headers', status: 'in_progress' },
                { step: 'Update retry README and open pull request', status: 'pending' },
              ]),
            ],
          },
        },
        {
          name: 'tiling-demo-summary',
          priority: 'high',
          when: { user: 'Summarize the retry backoff jitter update' },
          respond: {
            text: [
              'Updated `CalculateBackoff` in `internal/retry/backoff.go` to use **full-jitter exponential backoff** capped at `30s`:',
              '',
              '```go',
              'ceiling := min(baseBackoff<<min(attempt, 10), maxBackoff)',
              'return rand.N(ceiling + 1)',
              '```',
              '',
              '- Prevents synchronized retry storms after downstream outages.',
              '- Keeps `attempt <= 0` deterministic at `150ms` and enforces the `30s` ceiling.',
              '- All retry package tests pass with `go test -race ./internal/retry/...`.',
            ].join('\n'),
          },
        },
        {
          name: 'input-queue-hold',
          priority: 'high',
          once: true,
          when: { user: 'Run the retry stress benchmark' },
          respond: {
            text: 'Completed the 16-goroutine retry stress benchmark with zero heap allocations.',
            delayMs: 120_000,
          },
        },
        {
          name: 'question-prompt-demo',
          priority: 'high',
          once: true,
          when: { user: 'Help standardize our retry jitter policy' },
          respond: {
            text: 'Before updating the shared HTTP client defaults, confirm which jitter strategy the services should adopt.',
            toolCalls: [
              askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'call_ask_jitter', [
                {
                  header: 'Jitter',
                  question: 'Which retry jitter strategy should we standardize on across services?',
                  options: [
                    {
                      label: 'Full jitter (Recommended)',
                      description: 'Uniform random delay in [0, min(cap, base * 2^attempt)] for maximum spread.',
                    },
                    {
                      label: 'Equal jitter',
                      description: 'Keep half of the exponential delay deterministic and randomize the other half.',
                    },
                    {
                      label: 'Decorrelated jitter',
                      description: 'Compute each sleep from the previous sleep duration up to maxBackoff.',
                    },
                  ],
                },
              ]),
            ],
          },
        },
      ],
      steps: [
        {
          text: 'I will inspect `internal/retry/backoff.go` first to see how retry delays are calculated.',
          toolCalls: [
            readToolCall(AgentProvider.CLAUDE_CODE, 'call_read_backoff', repos.backoffPath),
          ],
          usage: {
            inputTokens: 34200,
            outputTokens: 180,
            cacheReadTokens: 24000,
            contextWindow: 200000,
          },
        },
        {
          text: '`CalculateBackoff` currently returns an unjittered exponential delay, which lets retrying clients synchronize after an outage. I will update it to apply full jitter via `math/rand/v2` while preserving the `maxBackoff` cap.',
          toolCalls: [
            editToolCall(AgentProvider.CLAUDE_CODE, 'call_edit_backoff', {
              path: repos.backoffPath,
              before: BACKOFF_OLD_SNIPPET,
              after: BACKOFF_NEW_SNIPPET,
            }),
          ],
          usage: {
            inputTokens: 42800,
            outputTokens: 520,
            cacheReadTokens: 31000,
            contextWindow: 200000,
          },
        },
        {
          text: 'The backoff implementation is updated. Next, I will run the retry package tests with the race detector enabled.',
          toolCalls: [
            {
              ...bashToolCall(AgentProvider.CLAUDE_CODE, 'call_test_retry', 'go test -race -v ./internal/retry/...'),
              arguments: {
                command: 'go test -race -v ./internal/retry/...',
                description: 'Run retry package tests with race detector',
              },
            },
          ],
          usage: {
            inputTokens: 48200,
            outputTokens: 290,
            cacheReadTokens: 36000,
            contextWindow: 200000,
          },
        },
        {
          text: [
            'All retry package tests passed with `-race`. Here is the updated retry flow:',
            '',
            '```mermaid',
            'sequenceDiagram',
            '    participant C as Client',
            '    participant B as Backoff',
            '    participant G as Gateway',
            '    C->>G: POST /charge',
            '    G-->>C: 503 Unavailable',
            '    C->>B: CalculateBackoff(n)',
            '    B-->>C: rand(0..ceiling)',
            '    C->>G: Retry after jitter',
            '```',
          ].join('\n'),
          usage: {
            inputTokens: 51400,
            outputTokens: 140,
            cacheReadTokens: 39000,
            contextWindow: 200000,
          },
        },
      ],
    })

    const server = { hubUrl: state.hubUrl, adminToken: state.adminToken, workerId: state.workerId }
    const hasClip = (key: typeof plan.clips[number]) => plan.clips.includes(key)
    const hasSecurityOrLauncher = plan.groups.has('oauth-consent')
      || plan.groups.has('worker-key-mismatch')
      || plan.groups.has('launcher-view')

    if (!plan.needsMainWorkspace) {
      const browser = plan.screenshots.size > 0
        ? await chromium.launch({
            args: ['--disable-webgl', '--disable-webgl2'],
          })
        : undefined
      const videoBrowser = plan.needsVideoBrowser
        ? await chromium.launch({
            args: ['--disable-webgl', '--disable-webgl2', '--force-device-scale-factor=2'],
          })
        : undefined
      try {
        if (plan.groups.has('mobile') && browser) {
          console.log('Capturing mobile layout (light & dark) ...')
          await captureMobileView(browser, server, repos, recordedClips)
        }
        if (plan.groups.has('login') && browser) {
          console.log('Capturing login page (light & dark) ...')
          await captureLoginView(browser, state.hubUrl, recordedClips)
        }
        if (plan.groups.has('transcript-nav-views') && browser) {
          console.log('Capturing transcript navigation screenshots (light & dark) ...')
          await captureTranscriptNavigationViews(browser, server, repos, recordedClips)
        }
        if (plan.groups.has('browser-tab') && browser) {
          console.log('Capturing Browser tab screenshots (light & dark) ...')
          await captureBrowserTabViews(browser, server, repos, recordedClips)
        }
        if (plan.groups.has('ssh-hosts') && browser && sshDaemon) {
          console.log('Capturing SSH host screenshots (light & dark) ...')
          await captureSshHostViews(
            browser,
            state.hubUrl,
            state.adminToken,
            state.newuserToken,
            state.workerId,
            sshDaemon,
            recordedClips,
          )
        }
        if (hasSecurityOrLauncher && browser) {
          console.log('Capturing OAuth consent / Desktop Launcher views (light & dark) ...')
          await captureSecurityAndLauncherViews(
            browser,
            state.hubUrl,
            state.adminToken,
            state.adminUserId,
            state.workerId,
            undefined,
            plan.groups,
            recordedClips,
          )
        }
        if (videoBrowser) {
          if (hasClip('fleet')) {
            console.log('Capturing agent fleet clips (light & dark) ...')
            await captureAgentFleetClip(videoBrowser, server, repos, runDir)
          }
          if (hasClip('tiling')) {
            console.log('Capturing tiling/floating workflow clips (light & dark) ...')
            await captureTilingFloatingClip(videoBrowser, state.hubUrl, state.adminToken, state.workerId, repos, runDir)
          }
          if (hasClip('navigation')) {
            console.log('Capturing transcript navigation workflow clips (light & dark) ...')
            await captureTranscriptNavigationClip(videoBrowser, server, repos, runDir)
          }
        }
        if (Object.keys(recordedClips).length > 0) {
          console.log('Summary of captured dimensions:')
          for (const [name, clip] of Object.entries(recordedClips))
            console.log(`  ${name}: ${clip.width}x${clip.height}`)
        }
      }
      finally {
        await videoBrowser?.close()
        await browser?.close()
      }
      return
    }

    console.log('Creating realistic workspaces and opening Claude Code, Codex, and Antigravity agents ...')

    // Create secondary workspaces first so the active workspace sits at the top.
    const wdReason = 'documentation screenshot fixture repository'
    const wsArchived = await createWorkspaceViaAPI(state.hubUrl, state.adminToken, 'v0.9 telemetry cleanup')
    await openAgentViaAPI(server, wsArchived, deliberateWorkingDir(repos.telemetryRepo, wdReason), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'default' },
      }),
      title: 'Drop legacy counters',
    })

    const wsOAuth = await createWorkspaceViaAPI(state.hubUrl, state.adminToken, 'OAuth PKCE callback audit')
    await openAgentViaAPI(server, wsOAuth, deliberateWorkingDir(repos.wtTokenRace, wdReason), {
      ...agentOpenOptions(AgentProvider.CODEX),
      title: 'Check state nonce',
    })

    const wsWal = await createWorkspaceViaAPI(state.hubUrl, state.adminToken, 'SQLite WAL migration')
    await openAgentViaAPI(server, wsWal, deliberateWorkingDir(repos.telemetryRepo, wdReason), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'default' },
      }),
      title: 'Enable WAL pragmas',
    })

    const wsMain = await createWorkspaceViaAPI(state.hubUrl, state.adminToken, 'Checkout retry backoff')
    const claudeId = await openAgentViaAPI(server, wsMain, deliberateWorkingDir(repos.wtRetryJitter, wdReason), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'default' },
      }),
      title: 'Retry jitter',
    })
    const antigravityId = await openAgentViaAPI(server, wsMain, deliberateWorkingDir(repos.wtTokenRace, wdReason), {
      ...agentOpenOptions(AgentProvider.ANTIGRAVITY_CLI),
      title: 'Token refresh',
    })
    const codexId = await openAgentViaAPI(server, wsMain, deliberateWorkingDir(repos.wtWebhookSigs, wdReason), {
      ...agentOpenOptions(AgentProvider.CODEX),
      title: 'Webhook HMAC',
    })

    await waitForAgentStartupViaAPI(state.hubUrl, state.adminToken, state.workerId, wsMain, 3, 45_000)

    console.log('Launching headless Chromium against real LeapMux frontend ...')
    // Disable WebGL so xterm.js uses its native DOM renderer instead of
    // SwiftShader WebGL, which double-scales glyphs under deviceScaleFactor: 2.
    const browser = await chromium.launch({
      args: ['--disable-webgl', '--disable-webgl2'],
    })
    // Dedicated 2x Retina browser for CDP lossless PNG screencasts: Chromium's
    // Page.startScreencast emits 2560x1600 frames when launched with
    // --force-device-scale-factor=2.
    const videoBrowser = plan.needsVideoBrowser
      ? await chromium.launch({
          args: ['--disable-webgl', '--disable-webgl2', '--force-device-scale-factor=2'],
        })
      : undefined
    try {
      const context = await browser.newContext({
        baseURL: state.hubUrl,
        viewport: VIEWPORT,
        deviceScaleFactor: 2,
        colorScheme: 'light',
      })
      await usePlainBusyText(context)
      await hideSiteMediaTooltips(context)
      const [cookieName, ...cookieRest] = state.adminToken.split('=')
      if (!cookieName)
        throw new Error(`Invalid session cookie: ${state.adminToken}`)
      await context.addCookies([
        {
          name: cookieName,
          value: cookieRest.join('='),
          domain: E2E_BROWSER_HOST,
          path: '/',
          httpOnly: true,
        },
      ])

      const page = await context.newPage()
      // Advertise a clean example Hub URL for RegisterWorkerDialog (the only
      // consumer of workerHubUrl) and supply a deterministic registration key
      // when that dialog opens during screenshot capture.
      await installRegisterWorkerRoutes(page)
      // The Worker menu screenshot and the remote Workers clip tell one story: a Linux devbox.
      await presentWorkerAsLinuxHost(page, 'gpu-devbox')

      await page.goto('/', { waitUntil: 'domcontentloaded' })
      const mainRow = page.locator(`[data-testid="workspace-item-${wsMain}"]:visible`).first()
      await mainRow.waitFor({ state: 'visible', timeout: 30_000 })
      if (await mainRow.getAttribute('data-active') !== 'true')
        await mainRow.getByTestId('workspace-title').click()
      await page.locator('[data-testid="tile"]').first().waitFor({ state: 'visible', timeout: 30_000 })

      // Archive the fourth workspace via UI so the Archived section appears naturally.
      const archivedRow = page.locator(`[data-testid="workspace-item-${wsArchived}"]:visible`).first()
      await archivedRow.waitFor({ state: 'visible', timeout: 15_000 })
      await archivedRow.hover()
      await archivedRow.getByTestId('workspace-row-menu-trigger').click()
      await archivedRow.getByRole('menuitem', { name: 'Archive', exact: true }).click()
      const archiveDialog = page.getByRole('dialog', { name: 'Archive workspace' })
      await archiveDialog.waitFor({ state: 'visible', timeout: 10_000 })
      await archiveDialog.getByRole('button', { name: 'Archive', exact: true }).click()
      await archiveDialog.waitFor({ state: 'hidden', timeout: 10_000 })

      // Ensure Workers section is expanded in the left sidebar.
      const workersHeader = page.locator('[data-testid="section-header-workers"]:visible').first()
      await workersHeader.waitFor({ state: 'visible', timeout: 15_000 })
      const workersClosed = await workersHeader.evaluate(el => el.hasAttribute('data-closed'))
      if (workersClosed)
        await workersHeader.locator('> [role="button"]').click()
      await waitFor('gpu-devbox visible in Workers sidebar', async () => {
        return page.getByText('gpu-devbox').first().isVisible()
      }, 15_000)

      // Ensure the active workspace tree is expanded in the left sidebar.
      const mainChildren = page.locator(`[data-testid="workspace-children-${wsMain}"]:visible`).first()
      if (!await mainChildren.isVisible().catch(() => false)) {
        await mainRow.locator(`[data-testid="workspace-chevron-${wsMain}"]`).click()
        await mainChildren.waitFor({ state: 'visible', timeout: 10_000 })
      }

      // Give the two other agents of the workspace a turn of their own kind (see WORKSPACE_TAB_TURNS).
      // A clip that switches to one of their tabs then shows that work, and not the empty state of a
      // new agent. Each turn runs while its tab is active, so no tab gets an unread mark.
      const firstTile = page.locator('[data-testid="tile"]').first()
      for (const [tabId, turn] of [
        [antigravityId, WORKSPACE_TAB_TURNS.antigravity],
        [codexId, WORKSPACE_TAB_TURNS.codex],
      ] as const) {
        await page.locator(`[data-testid="tab"]${tabIdSelector(tabId)}:visible`).first().click()
        await runTabTurn(page, firstTile, turn.prompt, turn.marker)
      }

      // Select the Claude Code tab explicitly.
      const claudeTab = page.locator(`[data-testid="tab"]${tabIdSelector(claudeId)}:visible`).first()
      await claudeTab.click()

      console.log('Driving live Claude Code turn (Read -> Edit diff -> Bash permission prompt) ...')
      await typeComposerAndSend(
        page,
        'Add full jitter to CalculateBackoff in internal/retry/backoff.go so retrying clients do not synchronize retries, then run the retry package tests.',
      )

      // Approve the Edit tool call so Claude writes backoff.go and renders the real Edit diff card.
      const editAllowBtn = await waitForControlAllowButton(page, 45_000)
      await editAllowBtn.click()

      // Wait for the next permission prompt (the Bash `go test` call) and capture
      // coding-agent-chat while the agent tile spans the full center width.
      await waitFor('Bash permission prompt visible', async () => {
        const banner = page.locator('[data-testid="control-banner"]:visible').first()
        if (!await banner.isVisible().catch(() => false))
          return false
        const text = await banner.textContent()
        return Boolean(text && text.includes('go test'))
      }, 45_000)

      if (plan.groups.has('coding-agent-chat')) {
        console.log('Capturing coding-agent-chat screenshots (light & dark) ...')
        const chatClip = await centerCanvasClip(page)
        await waitForTheme(page, 'light')
        // The Edit diff arrived a moment ago, and the app has not colored it yet.
        await requireSyntaxColors(page, 'coding-agent-chat')
        await snap(page, 'coding-agent-chat', 'light', chatClip, recordedClips)
        await waitForTheme(page, 'dark')
        await snap(page, 'coding-agent-chat', 'dark', chatClip, recordedClips)
        await waitForTheme(page, 'light')
      }

      // Approve the Bash command so Turn 1 completes cleanly.
      const bashAllowBtn = await waitForControlAllowButton(page, 15_000)
      await bashAllowBtn.click()
      await waitFor('Claude turn completed after Bash tests', async () => {
        const tile0 = page.locator('[data-testid="tile"]').first()
        const text = await tile0.textContent()
        if (!text || !text.includes('All retry package tests passed'))
          return false
        return (await tile0.locator('[data-mermaid-card] [data-mermaid-block] svg:visible').count()) > 0
      }, 45_000)

      console.log('Building 3-pane tiling layout (Agent | File Diff / Terminal) ...')
      const split1Saved = waitForLayoutSaved(page)
      await page.locator('[data-testid="split-vertical"]').first().click()
      await waitFor('2 tiles visible', async () => (await page.locator('[data-testid="tile"]').count()) === 2, 10_000)
      await split1Saved

      const tile1 = page.locator('[data-testid="tile"]').nth(1)
      const tile1Id = await requireTileId(tile1, 'Tile 1')

      const channel = await getTestChannel(state.hubUrl, state.adminToken)
      await openFileTabInTile(channel, state.workerId, wsMain, tile1Id, repos.wtRetryJitter, repos.backoffPath, {
        fileViewMode: TabFileViewMode.UNIFIED_DIFF,
        fileDiffBase: 'head-vs-working',
      })
      const diffToolbar = tile1.locator('[data-testid="diff-mode-toolbar"]:visible').first()
      await diffToolbar.waitFor({ state: 'visible', timeout: 20_000 })
      await diffToolbar.getByText('Unified', { exact: true }).click()
      await waitFor('Unified diff lines rendered', async () => {
        const text = await composedLocatorText(tile1)
        return Boolean(text && text.includes('delay := baseBackoff') && text.includes('rand.N(ceiling + 1)'))
      }, 15_000)

      const split2Saved = waitForLayoutSaved(page)
      await page.locator('[data-testid="tile"]').nth(1).locator('[data-testid="split-horizontal"]').click()
      await waitFor('3 tiles visible', async () => (await page.locator('[data-testid="tile"]').count()) === 3, 10_000)
      await split2Saved

      const tile2 = page.locator('[data-testid="tile"]').nth(2)
      const tile2Id = await requireTileId(tile2, 'Tile 2')

      await waitFor('PTY terminal opened in Tile 2', async () => {
        await channel.callWorker(
          state.workerId,
          WorkerTerminalService.method.openTerminal,
          {
            workingDir: repos.wtRetryJitter,
            title: 'zsh',
            target: {
              case: 'creation',
              value: {
                tabId: randomUUID(),
                placement: {
                  workspaceId: wsMain,
                  destination: { case: 'tileId', value: tile2Id },
                  insertion: TabInsertion.LAST,
                },
              },
            },
          },
        )
        return true
      }, 10_000, 200)

      await tile2.locator('.xterm').waitFor({ state: 'visible', timeout: 20_000 })
      await waitFor('terminal startup overlay gone', async () => {
        return (await tile2.locator('[data-testid="terminal-startup-overlay"]').count()) === 0
      }, 20_000)

      await waitFor('shell ready', async () => {
        await sendTerminalLine(page, tile2, 'echo LM_SHELL_READY')
        const txt = await getActiveTerminalText(page)
        return txt.includes('LM_SHELL_READY')
      }, 20_000, 400)

      const termScript = [
        `export PS1=$'\\e[36mpayments-api\\e[0m \\e[35m(retry-jitter)\\e[0m \\e[32m❯\\e[0m '`,
        'clear',
        `printf '\\e[36mpayments-api\\e[0m \\e[35m(retry-jitter)\\e[0m \\e[32m❯\\e[0m git status -sb\\n'`,
        'git status -sb',
        `printf '\\n\\e[36mpayments-api\\e[0m \\e[35m(retry-jitter)\\e[0m \\e[32m❯\\e[0m go test -v ./internal/retry\\n'`,
        'go test -v ./internal/retry',
      ].join(' && ')
      await sendTerminalLine(page, tile2, termScript)
      await waitFor('go test output rendered in xterm', async () => {
        const txt = await getActiveTerminalText(page)
        return txt.includes('PASS') && txt.includes('acme.dev/payments/internal/retry')
      }, 30_000, 300)

      // Ensure Tile 1 (backoff.go) stays in Unified diff mode after split-horizontal.
      const tile1AfterSplit = page.locator('[data-testid="tile"]').nth(1)
      const diffToolbarAfterSplit = tile1AfterSplit.locator('[data-testid="diff-mode-toolbar"]:visible').first()
      await diffToolbarAfterSplit.waitFor({ state: 'visible', timeout: 15_000 })
      await diffToolbarAfterSplit.getByText('Unified', { exact: true }).click()
      await waitFor('Unified diff lines rendered after split', async () => {
        const text = await composedLocatorText(tile1AfterSplit)
        return Boolean(text && text.includes('delay := baseBackoff') && text.includes('rand.N(ceiling + 1)'))
      }, 15_000)

      // Focus Tile 0 and select the Changed git filter in the right File Browser.
      await page.locator('[data-testid="tile"]').nth(0).click({
        position: { x: 20, y: 12 },
      })
      const changedTab = page.locator('[data-testid="files-filter-changed"]:visible').first()
      await changedTab.waitFor({ state: 'visible', timeout: 15_000 })
      await changedTab.click()
      await waitFor('Changed filter tab selected', async () => {
        return (await changedTab.getAttribute('aria-selected')) === 'true'
      }, 10_000)
      for (const dirName of ['internal', 'handler', 'retry']) {
        const dirRow = page.locator('[data-testid="tree-row"]:visible')
          .filter({
            has: page.getByTestId('tree-row-name').getByText(dirName, { exact: true }),
          })
          .first()
        if (await dirRow.waitFor({ state: 'visible', timeout: 3_000 }).then(() => true, () => false)) {
          const alreadyHasFile = await page.locator('[data-testid="tree-row"]:visible')
            .filter({
              hasText: dirName === 'handler'
                ? 'webhook.go'
                : 'backoff.go',
            })
            .first()
            .isVisible()
            .catch(() => false)
          if (!alreadyHasFile)
            await dirRow.click()
        }
      }
      await waitFor('backoff.go visible in Changed files tree', async () => {
        const row = page.locator('[data-testid="tree-row"]:visible').filter({ hasText: 'backoff.go' }).first()
        return row.isVisible()
      }, 15_000)
      await page.waitForTimeout(400)

      // Widen the left sidebar slightly so workspace titles and repo names fit
      // without horizontal clipping, then reset horizontal scroll to 0.
      const initialLeftHandle = await requireBox(page.locator('[data-testid="resize-handle"]').nth(0), 'initial left resize handle')
      await dragPointer(
        page,
        initialLeftHandle.x + initialLeftHandle.width / 2,
        VIEWPORT.height / 2,
        initialLeftHandle.x + initialLeftHandle.width / 2 + 44,
        VIEWPORT.height / 2,
      )
      await resetLeftSidebarScroll(page)
      await page.waitForTimeout(250)

      if (plan.groups.has('clean-workspace')) {
        console.log('Capturing clean 3-pane workspace views (light & dark) ...')
        await captureCleanWorkspaceViews(page, 'light', wsOAuth, recordedClips)
        await captureCleanWorkspaceViews(page, 'dark', wsOAuth, recordedClips)
        await waitForTheme(page, 'light')
      }

      if (plan.groups.has('floating')) {
        console.log('Popping out semi-transparent floating window for hero-workspace & floating-window ...')
        await openFloatingLogWindow(page, channel, state.workerId, wsMain, tile2Id, repos.wtRetryJitter)
        await captureFloatingViews(page, 'light', recordedClips)
        await captureFloatingViews(page, 'dark', recordedClips)
        await waitForTheme(page, 'light')
        await closeFloatingLogWindow(page)
      }

      if (plan.groups.has('quake')) {
        console.log('Capturing Quake-mode terminal screenshots (light & dark) ...')
        await captureQuakeTerminalViews(page, recordedClips)
      }

      if (plan.groups.has('markdown')) {
        console.log('Capturing Markdown side-by-side file viewer screenshots (light & dark) ...')
        await captureMarkdownViewerViews(
          page,
          channel,
          state.workerId,
          wsMain,
          repos.wtRetryJitter,
          repos.readmePath,
          recordedClips,
        )
      }

      if (plan.groups.has('split-diff')) {
        console.log('Capturing Split diff toolbar screenshots (light & dark) ...')
        await captureSplitDiffViews(
          page,
          channel,
          state.workerId,
          wsMain,
          repos.wtRetryJitter,
          repos.webhookPath,
          recordedClips,
        )
      }

      if (plan.groups.has('ssh-hosts') && sshDaemon) {
        console.log('Capturing SSH host screenshots (light & dark) ...')
        await captureSshHostViews(
          browser,
          state.hubUrl,
          state.adminToken,
          state.newuserToken,
          state.workerId,
          sshDaemon,
          recordedClips,
        )
      }

      if (videoBrowser) {
        if (hasClip('fleet')) {
          console.log('Capturing agent fleet clips (light & dark) ...')
          await captureAgentFleetClip(videoBrowser, server, repos, runDir)
        }
        if (hasClip('parallel')) {
          console.log('Capturing parallel worktrees workflow clips (light & dark) ...')
          await captureParallelWorktreesClip(videoBrowser, state.hubUrl, state.adminToken, wsMain, runDir)
        }
        if (hasClip('tiling')) {
          console.log('Capturing tiling/floating workflow clips (light & dark) ...')
          await captureTilingFloatingClip(videoBrowser, state.hubUrl, state.adminToken, state.workerId, repos, runDir)
        }
        if (hasClip('workers') && sshDaemon) {
          console.log('Capturing remote-worker & SSH workflow clips (light & dark) ...')
          await captureRemoteWorkersClip(
            videoBrowser,
            state.hubUrl,
            state.adminToken,
            state.workerId,
            wsMain,
            sshDaemon,
            runDir,
          )
        }
      }

      if (plan.groups.has('dialogs')) {
        console.log('Capturing light mode dialogs, menus and popovers ...')
        await captureDialogsAndMenus(page, 'light', wsMain, recordedClips)
        console.log('Capturing dark mode dialogs, menus and popovers ...')
        await captureDialogsAndMenus(page, 'dark', wsMain, recordedClips)
      }

      if (plan.groups.has('mobile')) {
        console.log('Capturing mobile layout (light & dark) ...')
        await captureMobileView(browser, server, repos, recordedClips)
      }
      if (plan.groups.has('login')) {
        console.log('Capturing login page (light & dark) ...')
        await captureLoginView(browser, state.hubUrl, recordedClips)
      }

      if (plan.groups.has('input-queue')) {
        console.log('Capturing input queue, schedule popover, busy close, goals & question banner (light & dark) ...')
        await captureInputQueueAndQuestionViews(page, server, wsMain, repos.wtRetryJitter, recordedClips)
      }

      if (videoBrowser && hasClip('queue')) {
        if (plan.needsQueuePrep) {
          // The queue clip needs the queue that the input-queue screenshots leave in a full run.
          await prepareActiveInputQueue(page)
          const scheduleTrigger = page.locator('[data-testid="schedule-send-trigger"]:visible').first()
          await scheduleTrigger.click()
          const schedulePopover = page.locator('[data-testid="schedule-send-popover"]:visible').first()
          await schedulePopover.waitFor({ state: 'visible', timeout: 10_000 })
          await schedulePopover.locator('[data-testid="schedule-send-field"]').fill(futureLocalDateTime())
          await schedulePopover.locator('[data-testid="schedule-send-apply"]').click()
          await schedulePopover.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})
          await typeComposerAndSend(
            page,
            'Run the full integration test suite before opening the pull request.',
          )
          await waitFor('scheduled item visible in input queue', async () => {
            const text = await page.locator('[data-testid="agent-input-queue"]:visible').first().textContent()
            return Boolean(text && text.includes('Scheduled for'))
          }, 15_000)
        }
        console.log('Capturing input queue steering workflow clips (light & dark) ...')
        await captureInputQueueClip(videoBrowser, state.hubUrl, state.adminToken, wsMain, claudeId, runDir)
      }

      if (plan.groups.has('transcript-nav-views')) {
        console.log('Capturing transcript navigation screenshots (light & dark) ...')
        await captureTranscriptNavigationViews(browser, server, repos, recordedClips)
      }
      if (plan.groups.has('browser-tab')) {
        console.log('Capturing Browser tab screenshots (light & dark) ...')
        await captureBrowserTabViews(browser, server, repos, recordedClips)
      }
      if (videoBrowser && hasClip('navigation')) {
        console.log('Capturing transcript navigation workflow clips (light & dark) ...')
        await captureTranscriptNavigationClip(videoBrowser, server, repos, runDir)
      }

      if (hasSecurityOrLauncher) {
        console.log('Capturing OAuth consent, Worker key mismatch, and Desktop Launcher views (light & dark) ...')
        await captureSecurityAndLauncherViews(
          browser,
          state.hubUrl,
          state.adminToken,
          state.adminUserId,
          state.workerId,
          wsMain,
          plan.groups,
          recordedClips,
        )
      }

      if (Object.keys(recordedClips).length > 0) {
        console.log('Summary of captured dimensions:')
        for (const [name, clip] of Object.entries(recordedClips))
          console.log(`  ${name}: ${clip.width}x${clip.height}`)
      }

      await context.close()
    }
    finally {
      await videoBrowser?.close()
      await browser.close()
    }
  }
  catch (error) {
    if (mockModelUrl)
      await printModelRequests(mockModelUrl).catch(reason => console.error(`Could not read the model requests: ${reason}`))
    throw error
  }
  finally {
    setSiteMediaSnapFilter(null)
    await finishCleanup([
      hubUrlForCleanup
        ? closeTestChannels(hubUrlForCleanup)
        : Promise.resolve(),
      secondWorker
        ? stopProcess(secondWorker)
        : Promise.resolve(),
      suiteStop
        ? suiteStop()
        : Promise.resolve(),
    ])
    if (sshDaemon)
      await sshDaemon.stop().catch(() => {})
    rmSync(runDir, { recursive: true, force: true })
  }
}

await main()
// User-events WebSocket clients from E2E API helpers keep Bun's event loop
// alive after server teardown completes; exit explicitly once cleanup finishes.
process.exit(0)
