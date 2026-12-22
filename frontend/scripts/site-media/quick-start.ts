import type { Browser, Locator, Page } from '@playwright/test'
import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import type { ClipRect } from '../sitePageHelpers'
import { join } from 'node:path'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { escapeRegExp } from '../../src/lib/regexp'
import { deleteWorkspaceViaAPI } from '../../tests/e2e/helpers/api'
import { extendMockModelScenario } from '../../tests/e2e/helpers/mockModelScenario'
import { AMBIENT_SCENARIO_ID } from '../../tests/e2e/helpers/mockModelScript'
import { editToolCall, readToolCall } from '../../tests/e2e/helpers/providerToolCalls'
import { activeWorkspaceId, activeWorkspaceRow, chooseGitMode, launcherPrompt, setWorkingDir, visibleLauncher } from '../../tests/e2e/helpers/ui'
import { createPaymentsRepo } from '../siteFixtures'
import { activeTab, clickHoveredAction, dragPointer, fillSuggestedTitle, launcherClip, openSiteMediaPage, requireBox, resetLeftSidebarScroll, snap, tileAnswered, waitFor, waitForLayoutSaved, waitForTabTurn, waitForTheme } from '../sitePageHelpers'

/**
 * The two agents of the Quick Start (site/content/docs/getting-started/quick-start.md). A reader compares
 * the pictures with the page, so the branches and the prompts are the ones that the page tells the reader
 * to type. The test of this file compares them.
 */
export const QUICK_START_AGENTS = {
  explore: {
    title: 'Agent Gabe',
    branch: 'explore',
    prompt: 'Read this repository, and tell me in five sentences what it does. Do not change any file.',
    answer: [
      '`payments-api` is a Go service that retries failed calls and receives webhooks.',
      'Before each retry, a client waits a random time of at most 30 seconds.',
      '`internal/retry` calculates that time.',
      '`internal/handler` receives the webhooks and checks their signatures.',
      '`internal/auth` holds a cache for access tokens.',
    ].join(' '),
    marker: 'a cache for access tokens',
  },
  readmeFix: {
    title: 'Agent Lena',
    branch: 'readme-fix',
    prompt: 'Improve one unclear sentence in the README file. Do not change any other file, and do not commit.',
    before: 'Outgoing webhook deliveries use **full-jitter exponential backoff** capped at `30s` so retrying clients never synchronize after a downstream outage:',
    after: 'Each webhook delivery waits a random time before it tries again, at most `30s`, so that clients do not all retry at the same moment after an outage:',
    answer: 'I rewrote the sentence that introduces the retry policy. It now says what waits, for how long, and why. I changed only `README.md`, and I made no commit.',
    marker: 'I made no commit',
  },
} as const

const CALL_IDS = {
  exploreRead: 'call_quick_start_explore_read',
  fixRead: 'call_quick_start_fix_read',
  fixEdit: 'call_quick_start_fix_edit',
} as const

/** The worktree that LeapMux creates for `branch` beside the repository. */
function worktreePath(repo: string, branch: string): string {
  return join(`${repo}-worktrees`, branch)
}

/** The time and the tokens of one model request. The line below a finished turn shows the sum as a time and a cost. */
const MODEL_REQUEST = {
  delayMs: 1_300,
  usage: {
    inputTokens: 14_200,
    cacheReadTokens: 9_600,
    outputTokens: 210,
    contextWindow: 200_000,
  },
}

/** The turns of the two agents. The rule of a tool result precedes the rule of its prompt, which the result request matches also. */
export function quickStartRules(repo: string): MockModelRule[] {
  const { explore, readmeFix } = QUICK_START_AGENTS
  const provider = AgentProvider.CLAUDE_CODE
  const exploreReadme = join(worktreePath(repo, explore.branch), 'README.md')
  const fixReadme = join(worktreePath(repo, readmeFix.branch), 'README.md')
  return [
    {
      name: 'quick-start-explore-answer',
      priority: 'high',
      when: {
        userHistory: escapeRegExp(explore.prompt),
        body: CALL_IDS.exploreRead,
      },
      respond: {
        ...MODEL_REQUEST,
        text: explore.answer,
      },
    },
    {
      name: 'quick-start-explore-read',
      priority: 'high',
      when: {
        user: escapeRegExp(explore.prompt),
      },
      respond: {
        ...MODEL_REQUEST,
        text: 'I will start with the README.',
        toolCalls: [
          readToolCall(provider, CALL_IDS.exploreRead, exploreReadme),
        ],
      },
    },
    {
      name: 'quick-start-fix-answer',
      priority: 'high',
      when: {
        userHistory: escapeRegExp(readmeFix.prompt),
        body: CALL_IDS.fixEdit,
      },
      respond: {
        ...MODEL_REQUEST,
        text: readmeFix.answer,
      },
    },
    {
      name: 'quick-start-fix-edit',
      priority: 'high',
      when: {
        userHistory: escapeRegExp(readmeFix.prompt),
        body: CALL_IDS.fixRead,
      },
      respond: {
        ...MODEL_REQUEST,
        toolCalls: [
          editToolCall(provider, CALL_IDS.fixEdit, { path: fixReadme, before: readmeFix.before, after: readmeFix.after }),
        ],
      },
    },
    {
      name: 'quick-start-fix-read',
      priority: 'high',
      when: {
        user: escapeRegExp(readmeFix.prompt),
      },
      respond: {
        ...MODEL_REQUEST,
        text: 'I will read the README and look for a sentence that is hard to understand.',
        toolCalls: [
          readToolCall(provider, CALL_IDS.fixRead, fixReadme),
        ],
      },
    },
  ]
}

/** Fill the form as the page describes it: a new worktree on `branch`, and then the message. */
async function fillAgentForm(page: Page, launcher: Locator, agent: { branch: string, prompt: string }): Promise<void> {
  await chooseGitMode(page, 'Create New Worktree')
  await launcher.getByRole('textbox', { name: 'Branch name' }).fill(agent.branch)
  await launcherPrompt(launcher).fill(agent.prompt)
}

/** Send the form. The options give the agent a fixed title, because the app picks a random one. */
async function sendAgentForm(launcher: Locator, title: string): Promise<void> {
  await launcher.getByTestId('launcher-options').click()
  await fillSuggestedTitle(launcher, title)
  await launcher.getByRole('button', { name: /^Send\b/ }).click()
}

/** The window of the split picture. Two short chats leave a taller window empty. */
const SPLIT_VIEWPORT = { width: 1440, height: 760 }
/** The workspace name of the picture. The app picks three random words of the same kind. */
const WORKSPACE_TITLE = 'Quietly Golden Heron'

/**
 * Capture the first steps of the Quick Start as a new reader sees them: the form without a workspace, and
 * then two agents in two tiles.
 *
 * The first form shows only while the account has no workspace, so this scene runs before every scene that
 * creates one. Its repository is in the home directory of the Worker, and the form then shows a path
 * that starts with `~`, not the run directory of the generator.
 */
export async function captureQuickStart(
  browser: Browser,
  server: { hubUrl: string, adminToken: string, mockModelUrl: string, workerHome: string },
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const { hubUrl, adminToken, mockModelUrl, workerHome } = server
  const { explore, readmeFix } = QUICK_START_AGENTS
  const repo = join(workerHome, 'code', 'payments-api')
  createPaymentsRepo(repo)
  await extendMockModelScenario(mockModelUrl, AMBIENT_SCENARIO_ID, {
    rules: quickStartRules(repo),
  })

  let workspaceId: string | undefined
  const { ctx, page } = await openSiteMediaPage(browser, hubUrl, adminToken, { theme: 'light', viewport: SPLIT_VIEWPORT })
  try {
    await page.goto('/', { waitUntil: 'domcontentloaded' })
    const launcher = visibleLauncher(page)
    await launcher.getByRole('heading', { name: 'Start a Workspace', exact: true }).waitFor({ state: 'visible', timeout: 30_000 })
    await setWorkingDir(page, repo)
    await fillAgentForm(page, launcher, explore)
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'quick-start-launcher', theme, () => launcherClip(page, launcher, SPLIT_VIEWPORT), recorded)
    }
    await waitForTheme(page, 'light')

    await sendAgentForm(launcher, explore.title)
    const tiles = page.locator('[data-testid="tile"]')
    const leftTile = tiles.nth(0)
    await leftTile.locator('[data-testid="tab"]').filter({ hasText: explore.title }).waitFor({ state: 'visible', timeout: 30_000 })
    workspaceId = await activeWorkspaceId(page)
    await waitForTabTurn(page, leftTile, explore.marker)

    const row = activeWorkspaceRow(page)
    await clickHoveredAction(row, row.getByTestId('workspace-row-menu-trigger'))
    await row.getByRole('menuitem', { name: 'Rename', exact: true }).click()
    const rename = row.locator('input')
    await rename.fill(WORKSPACE_TITLE)
    await rename.press('Enter')
    await rename.waitFor({ state: 'hidden', timeout: 10_000 })

    await leftTile.locator('[data-testid="new-tab-button"]:visible').click()
    await launcher.waitFor({ state: 'visible', timeout: 10_000 })
    await fillAgentForm(page, launcher, readmeFix)
    await sendAgentForm(launcher, readmeFix.title)
    const fixTab = page.locator('[data-testid="tab"]').filter({ hasText: readmeFix.title }).first()
    await fixTab.waitFor({ state: 'visible', timeout: 30_000 })
    await waitForTabTurn(page, leftTile, readmeFix.marker)

    const splitSaved = waitForLayoutSaved(page)
    await leftTile.locator('[data-testid="split-vertical"]:visible').first().click()
    const rightTile = tiles.nth(1)
    await rightTile.waitFor({ state: 'visible', timeout: 15_000 })
    await splitSaved
    const [from, to] = await Promise.all([
      requireBox(fixTab, 'second agent tab'),
      requireBox(rightTile.locator('[data-testid="tab-bar"]:visible').first(), 'tab bar of the new tile'),
    ])
    const moveSaved = waitForLayoutSaved(page)
    await dragPointer(page, from.x + from.width / 2, from.y + from.height / 2, to.x + Math.min(90, to.width / 3), to.y + to.height / 2)
    await moveSaved
    await activeTab(leftTile).click()
    await waitFor('each tile shows the chat of one agent', async () =>
      await tileAnswered(leftTile, explore.marker) && await tileAnswered(rightTile, readmeFix.marker), 15_000)
    await page.mouse.move(0, 0)
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await resetLeftSidebarScroll(page)
      await snap(page, 'quick-start-split', theme, { x: 0, y: 0, ...SPLIT_VIEWPORT }, recorded)
    }
  }
  finally {
    await ctx.close()
    if (workspaceId)
      await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
  }
}
