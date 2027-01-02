import type { Browser, Page } from '@playwright/test'
import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import type { FixtureRepos } from '../siteFixtures'
import type { ClipRect } from '../sitePageHelpers'
import { mkdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { AgentProvider, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions, agentSettings } from '../../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI } from '../../tests/e2e/helpers/api'
import { finishCleanup } from '../../tests/e2e/helpers/cleanup'
import { addMemoryEntryViaAPI, addMemoryRoleViaAPI, repositoryLevel, resetMemoryViaAPI, roleLevel, setMemoryInstructionsViaAPI, setMemoryViaAPI, USER_LEVEL, workspaceLevel } from '../../tests/e2e/helpers/memory'
import { bashToolCall } from '../../tests/e2e/helpers/providerToolCalls'
import { deliberateWorkingDir } from '../../tests/e2e/helpers/providerWorkingDir'
import { needsAttentionRows, sidebarSectionHeader } from '../../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../../tests/e2e/helpers/workerTabs'
import { clampClip, openSiteMediaPage, padClip, requireBox, requireSettledBox, snap, typeComposerAndSend, waitForNoToast, waitForTheme } from '../sitePageHelpers'

/** The sidebar has 249 px here, as in every other picture of it. */
const VIEW = { width: 1280, height: 940 }
const PAYMENTS = repositoryLevel('github.com/acme/payments-api')
const TELEMETRY = repositoryLevel('github.com/acme/telemetry-store')

const LEARNED = 'Save what you learned about the integration tests.'
const RULE = 'Tell every agent how we rotate the token of the test user.'
const CALLS = { learned: 'call_memory_learned', rule: 'call_memory_rule' } as const

/**
 * The turns of the agent that saves a fact and then adds a user-level rule. The first match counts, and a request holds the
 * whole session, so the later turn stands first, and in each turn the answer to the result.
 */
export const memoryRules: readonly MockModelRule[] = [
  { name: 'memory-rule-answer', priority: 'high', when: { body: CALLS.rule }, respond: { text: 'I saved the token rotation rule for every agent.' } },
  {
    name: 'memory-rule',
    priority: 'high',
    when: { user: RULE },
    respond: { toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, CALLS.rule, 'leapmux memory create "Rotate the token of the test user on the first day of each month." --title "Token rotation" --level user')] },
  },
  { name: 'memory-learned-answer', priority: 'high', when: { body: CALLS.learned }, respond: { text: 'I saved it for the agents of this repository.' } },
  {
    name: 'memory-learned',
    priority: 'high',
    when: { user: LEARNED },
    respond: { toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, CALLS.learned, 'leapmux memory create "Without it, the suite waits 60 seconds and then fails." --title "The integration tests need Docker" --level repository')] },
  },
]

type Server = Parameters<typeof setMemoryViaAPI>[0]

async function seedMemory(server: Server, workspaces: { pkce: string, retry: string }): Promise<void> {
  await setMemoryViaAPI(server, true)
  await setMemoryInstructionsViaAPI(server, USER_LEVEL, 'Answer in English. Keep a pull request below 400 changed lines.')
  await setMemoryInstructionsViaAPI(server, PAYMENTS, 'Write commit messages in the imperative. Never push to main. Ask before you add a dependency.')
  const reviewer = await addMemoryRoleViaAPI(server, {
    name: 'Reviewer',
    whenToUse: 'A second opinion on a plan or a large diff.',
    instructions: 'Read the whole change. Report only a defect that you can prove.',
    agents: [
      {
        provider: AgentProvider.CODEX,
        model: agentSettings(AgentProvider.CODEX).model,
        effort: 'high',
        permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART },
        workers: ['gpu-*'],
        systems: ['linux'],
      },
      {
        provider: AgentProvider.CLAUDE_CODE,
        model: agentSettings(AgentProvider.CLAUDE_CODE).model,
        effort: 'high',
        permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART },
      },
    ],
  })
  const onCall = await addMemoryRoleViaAPI(server, { name: 'On call', instructions: 'Find the cause first, and then fix it.' })
  const entries: ReadonlyArray<readonly [Parameters<typeof addMemoryEntryViaAPI>[3], string, string]> = [
    [USER_LEVEL, 'Small commits', 'I read each commit alone, so one commit has one purpose.'],
    [USER_LEVEL, 'Dates', 'Write a date as 2026-12-26.'],
    [PAYMENTS, 'Migrations run in one transaction', 'PostgreSQL refuses `CREATE INDEX CONCURRENTLY` there.'],
    [PAYMENTS, 'Webhooks sign the raw body', 'The signature covers the bytes before the JSON parser reads them.'],
    [PAYMENTS, 'Retry tests use a fake clock', 'Never sleep in `internal/retry`. `quartz.NewMock` gives the clock, and `Advance` moves it.'],
    [TELEMETRY, 'The replay needs the old key', 'A span from before the rotation has the key of the week before.'],
    [workspaceLevel(workspaces.pkce), 'The verifier lives 10 minutes', 'After that, the app starts again.'],
    [workspaceLevel(workspaces.pkce), 'The staging port is 4327', 'The tests of the mobile app use it.'],
    [workspaceLevel(workspaces.retry), 'The cap is 30 seconds', 'The provider closes the connection after 35.'],
    [roleLevel(reviewer), 'Generated files', 'Skip everything below `generated/`.'],
    [roleLevel(onCall), 'The pager uses UTC', 'The dashboard shows local time.'],
  ]
  for (const [level, title, text] of entries)
    await addMemoryEntryViaAPI(server, title, text, level)
}

/** The part of the left sidebar from its top to the bottom of `last`. */
async function sidebarClip(page: Page, last: ClipRect): Promise<ClipRect> {
  const box = await requireBox(sidebarSectionHeader(page, 'workspaces_in_progress'), 'the section Workspaces')
  return clampClip({ x: 0, y: 0, width: box.x + box.width + 8, height: last.y + last.height + 20 }, VIEW)
}

/** The pictures of the shared memory, and of the sidebar with one group for each repository. */
export async function captureMemory(browser: Browser, server: Server, repos: FixtureRepos, recorded: Record<string, ClipRect>): Promise<void> {
  const { hubUrl, adminToken, workerId } = server
  const { ctx, page } = await openSiteMediaPage(browser, hubUrl, adminToken, { theme: 'light', viewport: VIEW })
  const workspaces: string[] = []
  const openAgent = async (id: string, dir: string, agent: string, count: number) => {
    await openAgentViaAPI(server, id, deliberateWorkingDir(dir, 'documentation screenshots of the shared memory'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'default' } }),
      title: agent,
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, id, count, 45_000)
  }
  const create = async (title: string, dir: string, agent: string) => {
    const id = await createWorkspaceViaAPI(hubUrl, adminToken, title)
    workspaces.push(id)
    await openAgent(id, dir, agent, 1)
    return id
  }
  try {
    // A folder outside of Git gives the group without a repository.
    const notes = join(dirname(repos.paymentsMain), 'release-notes')
    mkdirSync(notes, { recursive: true })
    await create('Release notes', notes, 'Changelog')
    // Two repositories in one workspace give the group for several of them.
    await openAgent(await create('Rename the retry header', repos.paymentsMain, 'Client'), repos.telemetryRepo, 'Server', 2)
    await create('Settings page', repos.billingWebRepo, 'Save bar')
    await create('Trace retention', repos.telemetryRepo, 'Retention job')
    const retry = await create('Refund retries', repos.wtRetryJitter, 'Refund backoff')
    const pkce = await create('Auth PKCE for the mobile app', repos.wtTokenRace, 'PKCE verifier')
    await seedMemory(server, { pkce, retry })
    await page.goto('/', { waitUntil: 'domcontentloaded' })
    const row = page.locator(`[data-testid="workspace-item-${pkce}"]:visible`).first()
    await row.waitFor({ state: 'visible', timeout: 25_000 })
    await row.getByTestId('workspace-title').click()
    const answer = (text: string) => page.getByText(text).first().waitFor({ state: 'visible', timeout: 45_000 })
    await typeComposerAndSend(page, LEARNED)
    await answer('I saved it for the agents of this repository.')

    const section = sidebarSectionHeader(page, 'workspaces_in_progress')
    const menu = section.getByTestId('sidebar-section-menu-workspaces_in_progress')
    await menu.click()
    await page.getByTestId('sidebar-open-memory').click()
    const dialog = page.getByTestId('memory-tab')
    await dialog.getByTestId('memory-levels').getByRole('button', { name: /payments-api/ }).click()
    await dialog.getByText('The integration tests need Docker').waitFor({ state: 'visible', timeout: 15_000 })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'memory', theme, async () => padClip(await requireSettledBox(dialog, 'the memory view'), 32, 28), recorded)
    }
    await dialog.getByTestId('memory-levels').getByRole('button', { name: /Reviewer/ }).click()
    await dialog.getByRole('button', { name: 'Edit Role…' }).click()
    const roleDialog = page.getByTestId('memory-role-editor')
    await roleDialog.waitFor({ state: 'visible', timeout: 15_000 })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'role-dialog', theme, async () => padClip(await requireSettledBox(roleDialog, 'the role dialog'), 32, 28), recorded)
    }
    await roleDialog.getByRole('button', { name: 'Cancel' }).click()
    await roleDialog.waitFor({ state: 'hidden' })
    await page.locator('[data-testid="tab"][data-tab-type="memory"]:visible').getByTestId('tab-close').click()
    await dialog.waitFor({ state: 'hidden' })

    await page.getByTestId('app-menu-trigger').first().click()
    await page.getByRole('menuitem', { name: 'Preferences' }).click()
    const preferences = page.getByTestId('preferences-tab').or(page.getByTestId('preferences-dialog'))
    await preferences.getByTestId('preferences-nav-memory').click()
    await preferences.getByText('Up to date').first().waitFor({ state: 'visible', timeout: 15_000 })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'memory-preferences', theme, () => requireSettledBox(preferences, 'the Preferences tab'), recorded)
    }
    await page.keyboard.press('Escape')
    await preferences.waitFor({ state: 'hidden' })

    await menu.click()
    // The section Archived has the same menu.
    await page.getByTestId('sidebar-sort-workspace').filter({ visible: true }).click()
    await page.getByTestId('workspace-group-by-repository').filter({ visible: true }).click()
    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
    const groups = section.getByTestId('workspace-repository-group').filter({ visible: true })
    await groups.nth(2).waitFor({ state: 'visible', timeout: 15_000 })
    // The focus is on the button of the menu, and its ring does not belong into the picture.
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur())
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await page.mouse.move(VIEW.width - 20, VIEW.height - 20)
      await snap(page, 'workspaces-by-repository', theme, async () => sidebarClip(page, await requireSettledBox(page.locator('[data-testid^="workspace-item-"]:visible').last(), 'the last workspace')), recorded)
    }

    await typeComposerAndSend(page, RULE)
    await answer('I saved the token rotation rule for every agent.')
    const noticeRow = needsAttentionRows(page).filter({ hasText: 'New Entry: Token rotation' })
    await noticeRow.waitFor({ state: 'visible', timeout: 15_000 })
    await page.waitForTimeout(700)
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur())
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await waitForNoToast(page)
      await page.waitForTimeout(200)
      await snap(page, 'memory-question', theme, async () => {
        const card = await requireSettledBox(noticeRow, 'the review card')
        const clip = await sidebarClip(page, card)
        const top = Math.max(0, card.y - 48)
        return { ...clip, y: top, height: card.y + card.height + 20 - top }
      }, recorded)
    }
  }
  finally {
    await ctx.close()
    await finishCleanup([
      resetMemoryViaAPI(server),
      ...workspaces.map(id => deleteWorkspaceViaAPI(hubUrl, adminToken, id)),
    ])
  }
}
