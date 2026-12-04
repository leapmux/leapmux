import type { Browser, BrowserContext, Locator, Page } from '@playwright/test'
import type { SiteBrowserTheme } from './siteBrowserPage'
import { AgentProvider } from '../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI } from '../tests/e2e/helpers/api'
import { browserFrameSeq, browserPane, browserTabs } from '../tests/e2e/helpers/browserTabs'
import { finishCleanup } from '../tests/e2e/helpers/cleanup'
import { E2E_BROWSER_HOST } from '../tests/e2e/helpers/hubTransport'
import { deliberateWorkingDir } from '../tests/e2e/helpers/providerWorkingDir'
import { tabIdSelector } from '../tests/e2e/helpers/tabSelectors'
import { waitForAgentStartupViaAPI } from '../tests/e2e/helpers/workerTabs'
import { SAVE_BUTTON_SOURCE, saveButtonCenter, SETTINGS_PAGE_TITLE, startSiteBrowserPageServer } from './siteBrowserPage'
import { hideSiteMediaTooltips, locatorIsEnabledQuick, parseSessionCookie, requireBox, usePlainBusyText, waitFor, waitForTheme } from './sitePageHelpers'

interface BrowserScene {
  page: Page
  tile: Locator
  agentTab: Locator
  agentId: string
  pageUrl: string
  waitForOpenedTab: () => Promise<OpenedBrowserTab>
}

interface OpenedBrowserTab {
  pane: Locator
  browserTab: Locator
}

const CONTROL_BUTTON = {
  agent: 'browser-take-control',
  user: 'browser-hand-back',
} as const

type ClickLocator = (locator: Locator) => Promise<void>

/** Switch controller and wait for the Worker to confirm it before the next action. */
export async function switchBrowserController(pane: Locator, controller: 'agent' | 'user', click: ClickLocator = locator => locator.click()): Promise<void> {
  const previous = controller === 'user'
    ? 'agent'
    : 'user'
  await click(pane.getByTestId(CONTROL_BUTTON[previous]))
  await waitForBrowserController(pane, controller)
}

async function waitForBrowserController(pane: Locator, controller: 'agent' | 'user'): Promise<void> {
  const banner = pane.getByTestId('browser-control-banner')
  await waitFor(`the ${controller} controls the Browser tab`, async () => (await banner.getAttribute('data-controller')) === controller, 20_000)
  await waitFor(`the banner offers its button to the ${controller}`, () => locatorIsEnabledQuick(pane.getByTestId(CONTROL_BUTTON[controller])), 15_000)
}

export async function waitForBrowserPaneFrame(pane: Locator): Promise<void> {
  const viewport = pane.getByTestId('browser-viewport')
  await waitFor('the Browser tab draws a frame', async () => browserFrameSeq(await viewport.getAttribute('data-frame-seq')) > 0, 30_000)
}

/** Prepare a workspace with a billing page that the agent can open during the capture. */
export async function withBrowserTabScene(
  browser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  billingWebRepo: string,
  options: { theme: SiteBrowserTheme, viewport: { width: number, height: number } },
  capture: (scene: BrowserScene) => Promise<void>,
): Promise<void> {
  const { hubUrl, adminToken, workerId } = server
  const { theme, viewport } = options
  const pageServer = await startSiteBrowserPageServer(theme)
  let workspaceId: string | undefined
  let context: BrowserContext | undefined
  try {
    workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Billing settings')
    const agentId = await openAgentViaAPI(server, workspaceId, deliberateWorkingDir(billingWebRepo, 'documentation Browser tab scene'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        // The mock turn runs leapmux browser in a Bash tool.
        optionValues: { permissionMode: 'bypassPermissions' },
      }),
      title: 'Settings form',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, 1, 45_000)

    context = await browser.newContext({
      baseURL: hubUrl,
      viewport,
      deviceScaleFactor: 2,
      colorScheme: theme,
    })
    await usePlainBusyText(context)
    await hideSiteMediaTooltips(context)
    const { name, value } = parseSessionCookie(adminToken)
    await context.addCookies([
      {
        name,
        value,
        domain: E2E_BROWSER_HOST,
        path: '/',
        httpOnly: true,
      },
    ])
    const page = await context.newPage()
    await page.goto('/', { waitUntil: 'domcontentloaded' })
    const workspace = page.getByTestId(`workspace-item-${workspaceId}`).filter({ visible: true }).first()
    await workspace.waitFor({ state: 'visible', timeout: 25_000 })
    if (await workspace.getAttribute('data-active') !== 'true')
      await workspace.getByTestId('workspace-title').click()
    const tile = page.getByTestId('tile').first()
    await tile.waitFor({ state: 'visible', timeout: 20_000 })
    const agentTab = page.locator(`[data-testid="tab"]${tabIdSelector(agentId)}:visible`).first()
    await agentTab.click()

    await waitForTheme(page, theme)
    await capture({
      page,
      tile,
      agentTab,
      agentId,
      pageUrl: pageServer.url,
      waitForOpenedTab: async () => {
        const browserTab = browserTabs(page).filter({ visible: true }).first()
        await browserTab.waitFor({ state: 'visible', timeout: 15_000 })
        const browserTabId = await browserTab.getAttribute('data-tab-id')
        if (!browserTabId)
          throw new Error('The Browser tab that the agent opened has no tab ID.')
        await waitFor('the Browser tab shows the page title', async () => (await browserTab.textContent())?.includes(SETTINGS_PAGE_TITLE), 20_000)
        return {
          pane: browserPane(page, browserTabId),
          browserTab,
        }
      },
    })
  }
  finally {
    await finishCleanup([
      context?.close() ?? Promise.resolve(),
      workspaceId
        ? deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
        : Promise.resolve(),
      pageServer.close(),
    ])
  }
}

/** Wait for the Browser tab to draw the size that Fit to pane requests after Take control. */
export async function waitForFittedBrowserPage(pane: Locator): Promise<void> {
  const viewport = pane.getByTestId('browser-viewport')
  await waitFor('the Browser page fits its pane', async () => {
    const box = await viewport.boundingBox()
    if (!box || box.width <= 0 || box.height <= 0)
      return false
    const frameAspect = Number(await viewport.getAttribute('data-frame-aspect'))
    return Math.abs(frameAspect - Math.round(box.width) / Math.round(box.height)) < 0.005
  }, 30_000)
}

/** Find the Save button of the fixture in the outer page's coordinates. */
export async function browserSaveButtonPoint(pane: Locator): Promise<{ x: number, y: number }> {
  const viewport = await requireBox(pane.getByTestId('browser-viewport'), 'Browser tab viewport')
  const save = saveButtonCenter({
    width: Math.round(viewport.width),
    height: Math.round(viewport.height),
  })
  return { x: viewport.x + save.x, y: viewport.y + save.y }
}

/** Confirm that the pick shows the Save button, its exact source, and its crop. */
export async function waitForSaveButtonPick(pane: Locator): Promise<Locator> {
  const popover = pane.getByTestId('browser-pick-popover')
  await popover.waitFor({ state: 'visible', timeout: 20_000 })
  await waitFor('the pick states the Save button', async () => (await popover.getByTestId('browser-pick-element').textContent())?.includes('button "Save"'), 10_000)
  const sourceLine = `${SAVE_BUTTON_SOURCE.file}:${SAVE_BUTTON_SOURCE.line}`
  await waitFor(`the pick states its source ${sourceLine}`, async () => {
    const text = await popover.getByTestId('browser-pick-source').textContent()
    return Boolean(text?.includes(sourceLine) && text.includes('<SaveBar>'))
  }, 10_000)
  if (await popover.getByTestId('browser-pick-approximate').count() > 0)
    throw new Error(`The pick marks its source ${sourceLine} as approximate.`)
  await popover.getByTestId('browser-pick-crop').waitFor({ state: 'visible', timeout: 10_000 })
  return popover
}

/** Choose the agent that opened the tab, using the pick menu's Owner suggestion. */
export async function chooseBrowserPickOwner(page: Page, popover: Locator, agentId: string, click: ClickLocator = locator => locator.click()): Promise<void> {
  await click(popover.getByTestId('browser-pick-to-trigger'))
  const owner = page.getByTestId(`browser-pick-to-suggestion-${agentId}`)
  await owner.waitFor({ state: 'visible', timeout: 10_000 })
  await click(owner)
  await owner.waitFor({ state: 'hidden', timeout: 5_000 })
}
