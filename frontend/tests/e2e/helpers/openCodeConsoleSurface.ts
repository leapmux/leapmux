import type { MockModelScriptHost, MockSurface } from './mockModelRequest'
import type { MockQuotaHTTPResponse } from './scenarioQuota'
import { writeMockJSON } from './mockHttp'
import { createScenarioQuota } from './scenarioQuota'

export interface OpenCodeConsoleSurfaceOptions {
  /** The key of the mocked Console sign-in, which a test stores in the credential of OpenCode's `opencode` integration. */
  key: string
}

/** The control route that sets the Go usage of the active scenario. See ./scenarioQuota. */
export const OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX = '/__e2e/opencode/usage/'

/** The control route that sets the workspace budgets of the active scenario. See ./scenarioQuota. */
export const OPENCODE_CONSOLE_BUDGETS_CONTROL_PREFIX = '/__e2e/opencode/budgets/'

/**
 * The path of the mocked OpenCode Console. A Console sign-in states the Console in `metadata.server`, which replaces
 * `https://opencode.ai/console` (ConsoleAccess.server in packages/core/src/console-access.ts of OpenCode 2.5.1).
 */
export const OPENCODE_CONSOLE_PATH = '/opencode-console'

/** The workspace of the mocked Console sign-in. */
export const OPENCODE_CONSOLE_WORKSPACE = { id: 'wrk_leapmux_e2e', name: 'LeapMux E2E' } as const

/** The Console route of the workspace budgets. OpenCode reads it with the Go usage, and a failure fails both. */
const BUDGETS_PATH = `${OPENCODE_CONSOLE_PATH}/api/policies/current-budgets`

/** The Console route of the account configuration. OpenCode reads it for any Console sign-in and ignores a 404. */
const CONFIG_PATH = `${OPENCODE_CONSOLE_PATH}/api/v2/config`

/** The route of the Go allowance, on the origin of the Console (readGo in packages/core/src/usage-limits.ts). */
const GO_USAGE_PATH = '/zen/go/v1/usage'

/** One window of the Go allowance, in the shape that the Go usage route answers. */
export interface OpenCodeGoMeter {
  status: 'ok' | 'rate-limited'
  percent: number
  /** An ISO 8601 time. */
  resetsAt: string
}

/** One monthly spend limit of the workspace, in the shape that the Console budgets route answers. */
export interface OpenCodeConsoleBudget {
  ruleID: string
  limitDollars: number
  spentDollars: number
  scope: 'each' | 'combined'
  per: 'set' | 'model'
  coverage: 'all' | 'models'
  models: { providerID: string, modelID: string, name: string, spentDollars?: number }[]
  vendors: { id: string, name: string }[]
  inputPriceAtLeast?: number
  picked: boolean
  shared: boolean
  /** An ISO 8601 time. */
  resetsAt: string
}

/** The answer of the Console budgets route, with `budgets`. */
export function openCodeConsoleBudgets(budgets: readonly OpenCodeConsoleBudget[]): MockQuotaHTTPResponse {
  return {
    status: 200,
    body: budgets,
  }
}

/** The answer of the Go usage route, with the three windows of the plan. */
export function openCodeGoUsage(meters: { rolling: OpenCodeGoMeter, weekly: OpenCodeGoMeter, monthly: OpenCodeGoMeter }): MockQuotaHTTPResponse {
  return {
    status: 200,
    body: { usage: meters },
  }
}

/**
 * Serve the OpenCode Console routes that OpenCode's usage limits read: the budgets of the workspace and the Go
 * allowance, which a scenario owns each. Each route accepts only the key of the mocked sign-in and the header that
 * states its workspace. The workspace has no budget while no scenario owns its budgets. The Go route answers 404 while
 * no scenario owns its usage, so OpenCode reports the limits unavailable.
 */
export function createOpenCodeConsoleSurface(host: Pick<MockModelScriptHost, 'hasScenario'>, options: OpenCodeConsoleSurfaceOptions): MockSurface {
  const usage = createScenarioQuota<Record<string, never>>(host, OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX, 'OpenCode Go allowance')
  const budgets = createScenarioQuota<Record<string, never>>(host, OPENCODE_CONSOLE_BUDGETS_CONTROL_PREFIX, 'OpenCode Console budgets')
  const bearer = `Bearer ${options.key}`
  return {
    async handleHttp(request, response, url) {
      if (await usage.handleControl(request, response, url) || await budgets.handleControl(request, response, url))
        return true
      if (url.pathname !== BUDGETS_PATH && url.pathname !== CONFIG_PATH && url.pathname !== GO_USAGE_PATH)
        return false
      if (request.method !== 'GET') {
        writeMockJSON(response, 405, { error: 'An OpenCode Console read requires GET.' })
        return true
      }
      const unauthorized = 'The OpenCode Console credential does not belong to this test.'
      if (url.pathname === GO_USAGE_PATH) {
        usage.answer(response, request.headers.authorization === bearer && request.headers['x-opencode-org-id'] === OPENCODE_CONSOLE_WORKSPACE.id, {}, unauthorized)
        return true
      }
      const authorized = request.headers.authorization === bearer && request.headers['x-org-id'] === OPENCODE_CONSOLE_WORKSPACE.id
      if (url.pathname === BUDGETS_PATH && budgets.active()) {
        budgets.answer(response, authorized, {}, unauthorized)
        return true
      }
      if (!authorized) {
        writeMockJSON(response, 401, { error: unauthorized })
        return true
      }
      if (url.pathname === CONFIG_PATH)
        writeMockJSON(response, 404, { error: 'The mocked Console has no account configuration.' })
      else
        writeMockJSON(response, 200, [])
      return true
    },
    clearScenario(scenarioId) {
      usage.clearScenario(scenarioId)
      budgets.clearScenario(scenarioId)
    },
  }
}
