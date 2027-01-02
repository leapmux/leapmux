import type { Browser, Locator, Page } from '@playwright/test'
import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import type { FixtureRepos } from '../siteFixtures'
import type { ClipRect } from '../sitePageHelpers'
import { AgentProvider, DefaultPermission, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions, agentSettings } from '../../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI } from '../../tests/e2e/helpers/api'
import { finishCleanup } from '../../tests/e2e/helpers/cleanup'
import {
  addMemoryRoleViaAPI,
  resetMemoryViaAPI,
  setLaunchDefaultsViaAPI,
  setMemoryViaAPI,
} from '../../tests/e2e/helpers/memory'
import { bashToolCall } from '../../tests/e2e/helpers/providerToolCalls'
import { deliberateWorkingDir } from '../../tests/e2e/helpers/providerWorkingDir'
import { needsAttentionRows } from '../../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../../tests/e2e/helpers/workerTabs'
import {
  clampClip,
  openSiteMediaPage,
  requireSettledBox,
  snap,
  typeComposerAndSend,
  waitFor,
  waitForNoToast,
  waitForTheme,
} from '../sitePageHelpers'

const VIEW = { width: 1280, height: 1900 }
const ROLE_EDIT_PROMPT = 'Update the Reviewer role for CI investigations.'
const DEFAULTS_EDIT_PROMPT = 'Update launch defaults for new tabs and automations.'
const CALL_ROLE = 'call_media_edit_role'
const CALL_DEFAULTS = 'call_media_edit_launch_defaults'

const CODEX_MODEL = agentSettings(AgentProvider.CODEX).model
const CLAUDE_MODEL = agentSettings(AgentProvider.CLAUDE_CODE).model

export const memoryProposalsRules: readonly MockModelRule[] = [
  {
    name: 'media-edit-defaults-done',
    priority: 'high',
    when: { body: CALL_DEFAULTS },
    respond: { text: 'Updated the launch defaults.' },
  },
  {
    name: 'media-edit-defaults',
    priority: 'high',
    when: { user: DEFAULTS_EDIT_PROMPT },
    respond: {
      toolCalls: [
        bashToolCall(
          AgentProvider.CLAUDE_CODE,
          CALL_DEFAULTS,
          `leapmux agent defaults --context new-tabs,new-automations --provider codex --model ${CODEX_MODEL} --effort high --permissions bypass`,
        ),
      ],
    },
  },
  {
    name: 'media-edit-role-done',
    priority: 'high',
    when: { body: CALL_ROLE },
    respond: { text: 'Updated the Reviewer role for CI investigations.' },
  },
  {
    name: 'media-edit-role',
    priority: 'high',
    when: { user: ROLE_EDIT_PROMPT },
    respond: {
      toolCalls: [
        bashToolCall(
          AgentProvider.CLAUDE_CODE,
          CALL_ROLE,
          [
            `leapmux role edit Reviewer --when "A second opinion on a plan, pull request, or CI failure." --instructions "Read the whole change and failing CI logs. Report only defects that you can prove in the code." --provider codex --model ${CODEX_MODEL} --effort high --permissions smart`,
            `leapmux role edit Reviewer --provider codex --model ${CODEX_MODEL} --effort high --permissions bypass`,
          ].join(' && '),
        ),
      ],
    },
  },
]

type Server = Parameters<typeof setMemoryViaAPI>[0]

/** Wait until ReviewDialog's 500 ms settling guard finishes and footer buttons reach full opacity. */
async function waitForReviewDialogSettled(page: Page, dialog: Locator): Promise<void> {
  const acknowledge = dialog.getByRole('button', { name: 'Acknowledge', exact: true })
  await acknowledge.waitFor({ state: 'visible', timeout: 15_000 })
  await dialog.getByTestId('markdown-pending').first().waitFor({ state: 'hidden' })
  await waitFor('review dialog buttons settled at full opacity', async () => {
    const disabled = await acknowledge.getAttribute('aria-disabled')
    if (disabled === 'true')
      return false
    const opacity = await acknowledge.evaluate(el => Number.parseFloat(getComputedStyle(el).opacity || '1'))
    return opacity >= 0.99
  }, 10_000, 100)
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur())
  await page.waitForTimeout(100)
}

async function dialogClip(dialog: Locator, label: string): Promise<ClipRect> {
  const box = await requireSettledBox(dialog, label)
  return clampClip({
    x: box.x - 32,
    y: box.y - 28,
    width: box.width + 64,
    height: box.height + 56,
  }, VIEW)
}

/** Capture `role-approval-dialog` and `launch-defaults-approval-dialog` post-change review dialogs in light and dark themes. */
export async function captureMemoryProposals(
  browser: Browser,
  server: Server,
  repos: FixtureRepos,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const { hubUrl, adminToken, workerId } = server
  const { ctx, page } = await openSiteMediaPage(browser, hubUrl, adminToken, { theme: 'light', viewport: VIEW })
  let workspaceId: string | undefined
  try {
    await resetMemoryViaAPI(server)
    await setMemoryViaAPI(server, true)
    await setLaunchDefaultsViaAPI(server, {
      newTabs: {
        provider: AgentProvider.CLAUDE_CODE,
        model: CLAUDE_MODEL,
        effort: 'medium',
        permission: DefaultPermission.SMART,
      },
      openedByAgents: {
        provider: AgentProvider.UNSPECIFIED,
        model: '',
        effort: '',
        permission: DefaultPermission.SMART,
      },
      newAutomations: {
        provider: AgentProvider.UNSPECIFIED,
        model: '',
        effort: '',
        permission: DefaultPermission.SMART,
      },
    })
    await addMemoryRoleViaAPI(server, {
      name: 'Reviewer',
      whenToUse: 'A second opinion on a plan or a pull request.',
      instructions: 'Read the whole change. Report only defects that you can prove in the code.',
      agents: [
        {
          provider: AgentProvider.CLAUDE_CODE,
          model: CLAUDE_MODEL,
          effort: 'medium',
          permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART },
        },
      ],
    })

    workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'CI triage')
    await openAgentViaAPI(server, workspaceId, deliberateWorkingDir(repos.paymentsMain, 'documentation screenshots of review dialogs'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
      title: 'Fix CI failure',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, 1, 45_000)

    await page.goto('/', { waitUntil: 'domcontentloaded' })
    const row = page.locator(`[data-testid="workspace-item-${workspaceId}"]:visible`).first()
    await row.waitFor({ state: 'visible', timeout: 25_000 })
    await row.getByTestId('workspace-title').click()

    await typeComposerAndSend(page, ROLE_EDIT_PROMPT)
    await page.getByText('Updated the Reviewer role for CI investigations.').first().waitFor({ state: 'visible', timeout: 45_000 })

    const roleRow = needsAttentionRows(page).filter({ hasText: 'Changed Role: Reviewer' }).first()
    await roleRow.waitFor({ state: 'visible', timeout: 15_000 })
    const roleReviewBtn = roleRow.getByTestId('needs-attention-review')
    await waitFor('role review button to settle', async () => (await roleReviewBtn.getAttribute('aria-disabled')) !== 'true', 10_000)
    await roleReviewBtn.click()
    const dialog = page.getByTestId('memory-notice-review')
    await dialog.waitFor({ state: 'visible', timeout: 15_000 })
    await dialog.getByTestId('memory-notice-permission-warning').waitFor({ state: 'visible', timeout: 10_000 })
    await dialog.getByText('Changes since version 1').waitFor({ state: 'visible', timeout: 10_000 })

    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await waitForNoToast(page)
      await waitForReviewDialogSettled(page, dialog)
      await snap(page, 'role-approval-dialog', theme, () => dialogClip(dialog, 'the role review dialog'), recorded)
    }
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden', timeout: 10_000 })

    await typeComposerAndSend(page, DEFAULTS_EDIT_PROMPT)
    await page.getByText('Updated the launch defaults.').first().waitFor({ state: 'visible', timeout: 45_000 })

    const defaultsRow = needsAttentionRows(page).filter({ hasText: 'Changed Launch Defaults' }).first()
    await defaultsRow.waitFor({ state: 'visible', timeout: 15_000 })
    const defaultsReviewBtn = defaultsRow.getByTestId('needs-attention-review')
    await waitFor('launch defaults review button to settle', async () => (await defaultsReviewBtn.getAttribute('aria-disabled')) !== 'true', 10_000)
    await defaultsReviewBtn.click()
    await dialog.waitFor({ state: 'visible', timeout: 15_000 })
    await dialog.getByTestId('memory-notice-permission-warning').waitFor({ state: 'visible', timeout: 10_000 })
    await dialog.getByTestId('memory-notice-launch-defaults-table').waitFor({ state: 'visible', timeout: 10_000 })

    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await waitForNoToast(page)
      await waitForReviewDialogSettled(page, dialog)
      await snap(page, 'launch-defaults-approval-dialog', theme, () => dialogClip(dialog, 'the launch defaults review dialog'), recorded)
    }
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden', timeout: 10_000 })
  }
  finally {
    await ctx.close()
    await finishCleanup([
      resetMemoryViaAPI(server),
      workspaceId ? deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId) : Promise.resolve(),
    ])
  }
}
