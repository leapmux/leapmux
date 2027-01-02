import type { Browser, Page } from '@playwright/test'
import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import type { FixtureRepos } from '../siteFixtures'
import type { ClipRect } from '../sitePageHelpers'
import { AgentProvider, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { deleteAllAutomationsViaAPI, listAutomationRunsViaAPI, runAutomationViaAPI, saveAutomationViaAPI } from '../../tests/e2e/helpers/automations'
import { finishCleanup } from '../../tests/e2e/helpers/cleanup'
import { deliberateWorkingDir } from '../../tests/e2e/helpers/providerWorkingDir'
import { sidebarSectionHeader, workspaceRowTitle } from '../../tests/e2e/helpers/ui'
import { clampClip, openSiteMediaPage, requireBox, requireSettledBox, snap, waitForTheme } from '../sitePageHelpers'

const VIEW = { width: 1280, height: 1120 }
const AUTO_PROMPT = 'Investigate the failed CI run on main and summarize the failing test.'

export const automationsRules: readonly MockModelRule[] = [
  {
    name: 'automations-site-media-run',
    priority: 'high',
    when: { body: 'Investigate the failed CI run on main' },
    respond: { text: 'Checked the CI run on main: TestWebhookSignature timed out waiting for the mock clock. Opened a draft fix on the run branch.' },
  },
]

type Server = Parameters<typeof saveAutomationViaAPI>[0]

async function sidebarClip(page: Page, last: ClipRect): Promise<ClipRect> {
  const box = await requireBox(sidebarSectionHeader(page, 'workspaces_in_progress'), 'the section Workspaces')
  return clampClip({ x: 0, y: 0, width: box.x + box.width + 16, height: last.y + last.height + 24 }, VIEW)
}

/** Capture the workspace, sidebar, runs and form of an Automation in light and dark themes. */
export async function captureAutomations(
  browser: Browser,
  server: Server,
  repos: FixtureRepos,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const { hubUrl, adminToken } = server
  const { ctx, page } = await openSiteMediaPage(browser, hubUrl, adminToken, { theme: 'light', viewport: VIEW })
  try {
    const dir = deliberateWorkingDir(repos.paymentsMain, 'documentation screenshots of Automations')
    const ci = await saveAutomationViaAPI(server, {
      name: 'Watch CI on main',
      launch: {
        agentProvider: AgentProvider.CLAUDE_CODE,
        workingDir: dir,
        gitSetup: {
          mode: {
            case: 'createWorktree',
            value: {
              branch: 'automation/ci',
              baseBranch: 'main',
            },
          },
        },
        permissionPreset: PermissionPresetKind.SMART,
      },
      instruction: AUTO_PROMPT,
      events: [
        {
          title: 'Weekdays at 09:00',
          kind: {
            case: 'time',
            value: {
              expression: 'weekdays 09:00',
              timeZone: 'UTC',
              randomDelaySeconds: 900,
              runAfterAbsence: true,
            },
          },
        },
        {
          title: 'CI failed on main',
          kind: {
            case: 'check',
            value: {
              command: 'gh run list --branch main --workflow CI --limit 1 --json conclusion --jq \'.[0].conclusion\' | grep -q success',
              intervalSeconds: 600,
            },
          },
        },
      ],
      runLimitMs: BigInt(60 * 60 * 1000),
      notifyWhenDone: true,
    })

    const review = await saveAutomationViaAPI(server, {
      name: 'Review Dependabot PRs',
      launch: {
        agentProvider: AgentProvider.CLAUDE_CODE,
        workingDir: dir,
        gitSetup: {
          mode: {
            case: 'createWorktree',
            value: {
              branch: 'automation/dependabot',
              baseBranch: 'main',
            },
          },
        },
        permissionPreset: PermissionPresetKind.SMART,
      },
      instruction: 'Review open Dependabot pull requests and notify with a short summary.',
      events: [
        {
          title: 'Weekdays at 09:00',
          kind: {
            case: 'time',
            value: {
              expression: 'weekdays 09:00',
              timeZone: 'UTC',
              randomDelaySeconds: 900,
            },
          },
        },
      ],
      onlyIf: {
        command: 'prs=$(gh pr list --author app/dependabot --json number --jq \'.[].number\') || exit 2\n[ -n "$prs" ]',
      },
      runLimitMs: BigInt(60 * 60 * 1000),
      notifyWhenDone: false,
    })

    // Start one manual run so the Automation tab and sidebar show a live/finished run.
    await runAutomationViaAPI(server, ci.automationId)
    // Wait until the run finishes or starts cleanly.
    const deadline = Date.now() + 30_000
    while (Date.now() < deadline) {
      const runs = await listAutomationRunsViaAPI(server, ci.automationId, 10)
      if (runs.runs.length > 0 && runs.runs[0]!.endedAt)
        break
      await page.waitForTimeout(400)
    }

    await page.goto('/', { waitUntil: 'domcontentloaded' })
    const ciWorkspaceId = ci.response.automation?.workspaceId
    const ciRow = ciWorkspaceId
      ? page.locator(`[data-testid="workspace-item-${ciWorkspaceId}"]:visible`).first()
      : page.getByText('Watch CI on main').first()
    await ciRow.waitFor({ state: 'visible', timeout: 25_000 })

    // Show the controls of a scheduled Automation that has no run tabs.
    await workspaceRowTitle(page, review.response.automation!.workspaceId).filter({ hasText: 'Review Dependabot PRs' }).click()
    const empty = page.locator('[data-testid="automation-tab"]:visible')
    const emptyMessage = empty.getByTestId('automation-runs-empty')
    await emptyMessage.waitFor()
    const summary = empty.getByTestId('automation-summary')
    await summary.getByText('Next run', { exact: true }).waitFor()
    await summary.getByText(/Weekdays at 09:00/).waitFor()
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'automation-workspace', theme, async () => {
        const tab = await requireSettledBox(empty, 'the Automation tab before its first run')
        const bottom = await requireBox(emptyMessage, 'No runs yet')
        return clampClip({ ...tab, height: bottom.y + bottom.height - tab.y + 12 }, VIEW)
      }, recorded)
    }

    // Expand Watch CI on main so the sidebar shot also shows its run checkout and tab.
    await ciRow.locator('button').first().click().catch(() => undefined)
    await page.waitForTimeout(300)

    // 1. Sidebar screenshot showing Automation workspaces and the alert card.
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur())
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await page.mouse.move(VIEW.width - 20, VIEW.height - 20)
      await snap(
        page,
        'automations-in-the-sidebar',
        theme,
        async () => sidebarClip(page, await requireSettledBox(page.locator('[data-testid^="workspace-item-"]:visible').last(), 'the last workspace')),
        recorded,
      )
    }

    // 2. Automation tab (via workspace context menu -> Show Runs…).
    await ciRow.click({ button: 'right' })
    await page.getByRole('menuitem', { name: 'Show Runs…' }).click()
    const runsTab = page.getByTestId('automation-tab').filter({ visible: true })
    await runsTab.waitFor({ state: 'visible', timeout: 15_000 })
    await runsTab.locator('[data-testid^="automation-run-row-"]').first().waitFor({ state: 'visible', timeout: 15_000 })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'automation-runs', theme, () => requireSettledBox(runsTab, 'the Automation tab'), recorded)
    }

    // 3. Automation form (open Configuration from the Automation tab so all rich fields are populated).
    await runsTab.getByRole('radio', { name: 'Configuration' }).click()
    const configuration = runsTab.getByTestId('automation-configuration')
    await configuration.waitFor({ state: 'visible', timeout: 15_000 })
    await configuration.getByLabel('Name').waitFor({ state: 'visible', timeout: 15_000 })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'automation-form', theme, () => requireSettledBox(runsTab, 'the Automation tab with its configuration'), recorded)
    }
  }
  finally {
    await ctx.close()
    await finishCleanup([deleteAllAutomationsViaAPI(server)])
  }
}
