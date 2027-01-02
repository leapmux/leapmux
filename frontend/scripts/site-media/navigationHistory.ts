import type { Browser } from '@playwright/test'
import type { AgentServer } from '../../tests/e2e/helpers/api'
import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import type { FixtureRepos } from '../siteFixtures'
import type { ClipRect } from '../sitePageHelpers'
import { randomUUID } from 'node:crypto'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerTerminalService } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { agentOpenOptions } from '../../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, getTestChannel, openAgentViaAPI } from '../../tests/e2e/helpers/api'
import { finishCleanup } from '../../tests/e2e/helpers/cleanup'
import { deliberateWorkingDir } from '../../tests/e2e/helpers/providerWorkingDir'
import { assistantBubbles, openPaletteWithKeys, openWorkspace, selectWorkspace, tabById } from '../../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../../tests/e2e/helpers/workerTabs'
import {
  demoPromptCommand,
  getActiveTerminalText,
  openSiteMediaPage,
  padClip,
  requireBox,
  requireSettledBox,
  requireSyntaxColors,
  requireTileId,
  sendTerminalLine,
  snap,
  typeComposerAndSend,
  waitFor,
  waitForNoToast,
  waitForTheme,
} from '../sitePageHelpers'

const VIEWPORT = { width: 1280, height: 800 }
const NAV_PROMPT = 'Where is CalculateBackoff defined?'
const NAV_FILE_LINK = './internal/retry/backoff.go#L12-L16'
const provider = AgentProvider.CLAUDE_CODE

export const navigationHistoryRules: readonly MockModelRule[] = [
  {
    name: 'navigation-history-backoff-link',
    priority: 'high',
    when: { user: NAV_PROMPT },
    respond: {
      text: `The retry cap and full-jitter delay live in [internal/retry/backoff.go](${NAV_FILE_LINK}).`,
    },
  },
]

export async function captureNavigationHistory(
  browser: Browser,
  server: AgentServer,
  repos: FixtureRepos,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const { hubUrl, adminToken, workerId } = server
  const { ctx, page } = await openSiteMediaPage(browser, hubUrl, adminToken, {
    theme: 'light',
    viewport: VIEWPORT,
  })
  const workspaces: string[] = []

  try {
    const wsPayments = await createWorkspaceViaAPI(hubUrl, adminToken, 'Payments')
    workspaces.push(wsPayments)
    const wsTelemetry = await createWorkspaceViaAPI(hubUrl, adminToken, 'Telemetry')
    workspaces.push(wsTelemetry)

    const agentId = await openAgentViaAPI(server, wsPayments, deliberateWorkingDir(repos.wtRetryJitter, 'navigation history documentation'), {
      ...agentOpenOptions(provider, { optionValues: { permissionMode: 'bypassPermissions' } }),
      title: 'Check retries',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, wsPayments)

    // Start in Telemetry so the history trail includes a workspace visit alongside tabs and file lines.
    await openWorkspace(page, wsTelemetry)
    await selectWorkspace(page, wsPayments)

    const agentTab = tabById(page, agentId)
    await agentTab.waitFor({ state: 'visible', timeout: 15_000 })
    await agentTab.click()

    // Open a shell tab in the same tile so both Forward and Back entries appear in the popover.
    const tile = page.locator('[data-testid="tile"]').filter({ has: agentTab }).first()
    const tileId = await requireTileId(tile, 'navigation history tile')
    const channel = await getTestChannel(hubUrl, adminToken)
    const termId = randomUUID()
    await channel.callWorker(
      workerId,
      WorkerTerminalService.method.openTerminal,
      {
        workingDir: repos.wtRetryJitter,
        title: 'Test shell',
        target: {
          case: 'creation',
          value: {
            tabId: termId,
            placement: {
              workspaceId: wsPayments,
              destination: { case: 'tileId', value: tileId },
              insertion: TabInsertion.LAST,
            },
          },
        },
      },
    )
    const termTab = tabById(page, termId)
    await termTab.waitFor({ state: 'visible', timeout: 15_000 })

    // Re-select the agent tab and follow a file link with a line range into backoff.go.
    await agentTab.click()
    await typeComposerAndSend(page, NAV_PROMPT)
    const fileLink = assistantBubbles(page).locator(`[data-local-link="${NAV_FILE_LINK}"]`).first()
    await fileLink.waitFor({ state: 'visible', timeout: 30_000 })
    await fileLink.click()

    const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"][aria-selected="true"]').first()
    await fileTab.waitFor({ state: 'visible', timeout: 15_000 })
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    await waitFor('backoff.go lines 12-16 selected', async () => {
      return (await fileContent.locator('[data-line][data-selected-line]').count()) === 5
    }, 15_000)
    await requireSyntaxColors(page, 'backoff.go')

    // Visit Test shell, wait for the PTY to settle, then step back once to backoff.go so both arrows are enabled.
    await termTab.click()
    await waitFor('Test shell startup overlay hidden', async () => {
      return (await page.locator('[data-testid="terminal-startup-overlay"]:visible').count()) === 0
    }, 20_000)

    const backBtn = page.getByTestId('nav-back-button')
    const fwdBtn = page.getByTestId('nav-forward-button')
    await backBtn.click()
    await waitFor('returned to backoff.go', async () => {
      return (await fileTab.getAttribute('aria-selected')) === 'true'
    }, 10_000)
    await waitForNoToast(page)

    // Dismiss the Developer tools setup banner if visible so the titlebar and tab bar stay unobstructed.
    const devtoolsBanner = page.locator('aside').filter({ hasText: 'Developer tools' }).first()
    if (await devtoolsBanner.waitFor({ state: 'visible', timeout: 2_000 }).then(() => true, () => false)) {
      await devtoolsBanner.getByRole('button').last().click()
      const remindLater = page.getByRole('button', { name: 'Remind Me Later' })
      await remindLater.waitFor({ state: 'visible', timeout: 5_000 })
      await remindLater.click()
      await devtoolsBanner.waitFor({ state: 'hidden', timeout: 5_000 })
    }

    // 1. Frosted Navigation History popover under the enabled titlebar arrows.
    await page.setViewportSize({ width: 960, height: 720 })
    const backBox = await requireBox(backBtn, 'Go Back button')
    await page.mouse.click(backBox.x + backBox.width / 2, backBox.y + backBox.height / 2, { button: 'right' })
    const popover = page.getByTestId('nav-history-popover')
    await popover.waitFor({ state: 'visible', timeout: 10_000 })
    await requireSettledBox(popover, 'Navigation History popover')

    const popoverClip: ClipRect = { x: 0, y: 0, width: 960, height: 460 }
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await popover.getByTestId('nav-history-item').first().hover()
      await snap(page, 'navigation-history-popover', theme, popoverClip, recorded)
    }

    // 2. Command Palette showing Navigation History with the backoff.go #L12-L16 detail label.
    await page.keyboard.press('Escape')
    await popover.waitFor({ state: 'hidden', timeout: 10_000 })
    await page.setViewportSize(VIEWPORT)
    await fwdBtn.click()
    await waitFor('stepped forward to Test shell', async () => {
      return (await termTab.getAttribute('aria-selected')) === 'true'
    }, 10_000)
    await waitForNoToast(page)

    // The top of the terminal shows behind the palette. Keep the local
    // account and host out of the published screenshots.
    await sendTerminalLine(page, tile, `${demoPromptCommand()} && clear`)
    await waitFor('the demo shell prompt', async () => (await getActiveTerminalText(page)).includes('payments-api ❯'), 10_000)
    await openPaletteWithKeys(page)
    const palette = page.getByTestId('command-palette')
    await palette.waitFor({ state: 'visible', timeout: 10_000 })
    await waitFor('Navigation History in Command Palette', async () => {
      const text = await palette.textContent()
      return Boolean(text && text.includes('Navigation History') && text.includes('#L12-L16'))
    }, 10_000)

    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await page.mouse.move(10, 10)
      await snap(
        page,
        'command-palette-navigation-history',
        theme,
        async () => padClip(await requireSettledBox(palette, 'the Command Palette'), 16, 12, VIEWPORT),
        recorded,
      )
    }
  }
  finally {
    await ctx.close()
    await finishCleanup(workspaces.map(id => deleteWorkspaceViaAPI(hubUrl, adminToken, id)))
  }
}
