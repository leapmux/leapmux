import type { Page } from '@playwright/test'
import type { MockModelRateLimits } from '../helpers/mockModelScript'
import type { OpenCodeConsoleBudget, OpenCodeGoMeter } from '../helpers/openCodeConsoleSurface'
import type { MockQuotaHTTPResponse, MockQuotaReceipt } from '../helpers/scenarioQuota'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { MOCK_IDENTITY_TOKEN } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { exerciseNativeQuotaHeaders } from '../helpers/nativeQuota'
import { withNativeWorker } from '../helpers/nativeWorker'
import { OPENCODE_CONSOLE_BUDGETS_CONTROL_PREFIX, OPENCODE_CONSOLE_PATH, OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX, OPENCODE_CONSOLE_WORKSPACE, openCodeConsoleBudgets, openCodeGoUsage } from '../helpers/openCodeConsoleSurface'
import { expectRateLimitWindow, rateLimitWindowLabel } from '../helpers/rateLimit'
import { createTestDirectory } from '../helpers/runDirectory'
import { getGlobalState } from '../helpers/server'
import { closeComposerMenus, openAgentInfoCard, waitForAgentIdle } from '../helpers/ui'
import { expectNoRateLimitState } from '../helpers/unsupportedRateLimit'
import { opencodeTest } from '../opencode-fixtures'
import { nativeContext } from './scenarios'

/** The three windows of the Go plan, as the card states them. */
const PLAN_WINDOW_TYPES = ['five_hour', 'seven_day', 'one_month'] as const

/** The windows of the mocked Go plan, each with its used percent and its reset. */
function goMeters(rolling: number, weekly: number, monthly: number, rollingLimited = false): Parameters<typeof openCodeGoUsage>[0] {
  const now = Date.now()
  const meter = (percent: number, hours: number, limited = false): OpenCodeGoMeter => ({
    status: limited
      ? 'rate-limited'
      : 'ok',
    percent,
    resetsAt: new Date(now + hours * 3_600_000).toISOString(),
  })
  return {
    rolling: meter(rolling, 3, rollingLimited),
    weekly: meter(weekly, 96),
    monthly: meter(monthly, 480),
  }
}

/** The two monthly budgets of the mocked workspace, each with what it spent of its limit. */
function consoleBudgets(spentOnAll: number, spentOnVendors: number): OpenCodeConsoleBudget[] {
  const resetsAt = new Date(Date.now() + 12 * 86_400_000).toISOString()
  return [
    {
      ruleID: 'rule_all',
      limitDollars: 50,
      spentDollars: spentOnAll,
      scope: 'each',
      per: 'set',
      coverage: 'all',
      models: [],
      vendors: [],
      picked: false,
      shared: false,
      resetsAt,
    },
    {
      ruleID: 'rule_vendors',
      limitDollars: 50,
      spentDollars: spentOnVendors,
      scope: 'combined',
      per: 'model',
      coverage: 'models',
      models: [],
      vendors: [
        { id: 'anthropic', name: 'Anthropic' },
        { id: 'openai', name: 'OpenAI' },
      ],
      picked: false,
      shared: true,
      resetsAt,
    },
  ]
}

/** One budget row of the card: its label and the status and amounts that its value states. */
interface BudgetRow {
  label: string
  value: string
}

/** Require each budget row of the card, with its amounts and the time to its reset. */
async function expectBudgets(page: Page, rows: readonly BudgetRow[]): Promise<void> {
  const popover = await openAgentInfoCard(page)
  for (const row of rows) {
    const value = popover.getByText(row.label, { exact: true }).locator('..')
    await expect(value).toContainText(row.value)
    await expect(value, `the ${row.label} row states its reset`).toContainText('resets in')
  }
  await closeComposerMenus(page)
}

function controlURL(scenarioId: string, prefix = OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX): URL {
  return new URL(`${prefix}${encodeURIComponent(scenarioId)}`, getGlobalState().mockModelUrl)
}

async function configureUsage(scenarioId: string, profile: MockQuotaHTTPResponse, prefix = OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX): Promise<void> {
  const response = await fetch(controlURL(scenarioId, prefix), {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify(profile),
  })
  expect(response.status, await response.text()).toBe(200)
}

async function usageReceipts(scenarioId: string, prefix = OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX): Promise<MockQuotaReceipt[]> {
  const response = await fetch(controlURL(scenarioId, prefix))
  expect(response.status).toBe(200)
  return (await response.json() as { receipts: MockQuotaReceipt[] }).receipts
}

/** Require each window of the plan on the card, and the time to its reset in its row. */
async function expectPlanWindows(page: Page, windows: readonly MockModelRateLimits[]): Promise<void> {
  for (const window of windows)
    await expectRateLimitWindow(page, window)
  const popover = await openAgentInfoCard(page)
  for (const type of PLAN_WINDOW_TYPES)
    await expect(popover.getByText(rateLimitWindowLabel(type), { exact: true }).locator('..'), `the ${type} row states its reset`).toContainText('resets in')
  for (const window of windows) {
    if (window.status === 'exceeded')
      await expect(popover.getByText(rateLimitWindowLabel(window.type), { exact: true }).locator('..')).toContainText('Exceeded')
  }
  await expect(popover.getByText(/^(?:Rate Limit(?:\s|$)|.+ Rate Limit$)/)).toHaveCount(PLAN_WINDOW_TYPES.length)
  await closeComposerMenus(page)
}

/**
 * A private data directory whose OpenCode signs in to the mocked OpenCode Console on its first start. OpenCode 2.5.1
 * imports a legacy `auth.json` into its new database once (20260805200742_import_legacy_credentials in
 * packages/core/src/database/migration), and the `server` of the credential replaces https://opencode.ai/console.
 */
function consoleSignedInDataHome(): string {
  const dataHome = createTestDirectory('opencode-console-data-')
  mkdirSync(join(dataHome, 'opencode'), { recursive: true })
  writeFileSync(join(dataHome, 'opencode', 'auth.json'), JSON.stringify({
    opencode: {
      type: 'api',
      key: MOCK_IDENTITY_TOKEN,
      metadata: {
        orgID: OPENCODE_CONSOLE_WORKSPACE.id,
        orgName: OPENCODE_CONSOLE_WORKSPACE.name,
        server: new URL(OPENCODE_CONSOLE_PATH, getGlobalState().mockModelUrl).toString(),
      },
    },
  }), { mode: 0o600 })
  return dataHome
}

const STARTING_WINDOWS: MockModelRateLimits[] = [
  { type: 'five_hour', status: 'allowed', utilization: 0.42 },
  { type: 'seven_day', status: 'allowed_warning', utilization: 0.85 },
  { type: 'one_month', status: 'allowed', utilization: 0.1 },
]

// Go refuses requests until a limited window resets, so the card states the window exceeded.
const LIMITED_WINDOWS: MockModelRateLimits[] = [
  { type: 'five_hour', status: 'exceeded' },
  { type: 'seven_day', status: 'allowed_warning', utilization: 0.9 },
  { type: 'one_month', status: 'allowed', utilization: 0.15 },
]

const STARTING_BUDGETS: BudgetRow[] = [
  { label: 'Monthly Budget', value: 'Allowed, $12.40 of $50.00 spent' },
  { label: 'Shared Monthly Budget per Model (Anthropic, OpenAI)', value: 'Warning, $45.00 of $50.00 spent' },
]

const SPENT_BUDGETS: BudgetRow[] = [
  { label: 'Monthly Budget', value: 'Allowed, $13.90 of $50.00 spent' },
  { label: 'Shared Monthly Budget per Model (Anthropic, OpenAI)', value: 'Exceeded, $50.00 of $50.00 spent' },
]

// OpenCode 2.5.1 reports the Go plan and the monthly budgets of a Console sign-in through
// `GET /api/experimental/usage/limits`, which reads them from the Console. The mock stands in for the Console
// (helpers/openCodeConsoleSurface.ts). A private Worker gives OpenCode a new data directory with the sign-in, so no
// other spec signs in.
opencodeTest('shows the windows of an OpenCode Go plan and the workspace budgets with their reset times, and reads them after each turn', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  await configureUsage(modelScript.id, openCodeGoUsage(goMeters(42, 85, 10)))
  await configureUsage(modelScript.id, openCodeConsoleBudgets(consoleBudgets(12.4, 45)), OPENCODE_CONSOLE_BUDGETS_CONTROL_PREFIX)
  const dataHome = consoleSignedInDataHome()
  await withNativeWorker(leapmuxServer, {
    dataDirPrefix: 'opencode-console-worker',
    workerName: 'OpenCode Console sign-in',
    env: { XDG_DATA_HOME: dataHome },
    privateDirectories: [dataHome],
  }, async ({ server: worker }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer: worker,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await openNativeAgent(context, { directoryPrefix: 'opencode-usage-' })
    // The session reads the usage when it opens, so the windows and the budgets appear before the first turn.
    await expectPlanWindows(page, STARTING_WINDOWS)
    await expectBudgets(page, STARTING_BUDGETS)

    // The turn uses up the five-hour window and the shared budget, and the read after the turn states both.
    await configureUsage(modelScript.id, openCodeGoUsage(goMeters(100, 90, 15, true)))
    await configureUsage(modelScript.id, openCodeConsoleBudgets(consoleBudgets(13.9, 50)), OPENCODE_CONSOLE_BUDGETS_CONTROL_PREFIX)
    await sendNativeAnswer(context, 'Complete the turn on the Go plan.', 'The turn on the Go plan completed.')
    await expectPlanWindows(page, LIMITED_WINDOWS)
    await expectBudgets(page, SPENT_BUDGETS)
    await page.reload()
    await waitForAgentIdle(page)
    await expectPlanWindows(page, LIMITED_WINDOWS)
    await expectBudgets(page, SPENT_BUDGETS)

    for (const prefix of [OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX, OPENCODE_CONSOLE_BUDGETS_CONTROL_PREFIX]) {
      const receipts = await usageReceipts(modelScript.id, prefix)
      expect(receipts.every(receipt => receipt.status === 200 && receipt.authorized), 'every read used the key and the workspace of the sign-in').toBe(true)
      expect(receipts.length, 'the start and the turn end each read the usage').toBeGreaterThanOrEqual(2)
    }
  })
})

// Without a Console sign-in the route reports no limits, and quota headers of another model service are no window.
opencodeTest('shows no rate-limit state without a Console sign-in, also after quota-bearing model headers', async ({ native }) => {
  await expectNoRateLimitState(native, {
    relatedProof: () => exerciseNativeQuotaHeaders(native),
  })
})
