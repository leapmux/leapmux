import type { Page } from '@playwright/test'
import type { MockModelMatcher, MockModelPattern } from '../helpers/mockModelScript'
import { applyPermissionPreset, expectSettingsChip, waitForSettingsHydrated } from '../helpers/ui'

/** Kimi identifies the child in the system message of each request. */
export const KIMI_SUBAGENT_REMINDER = 'You are a subagent; the main agent is your caller'

/** Match the own turn of a Kimi Code child whose request body matches `body`. */
export function kimiChildTurn(body: MockModelPattern): MockModelMatcher {
  return { system: KIMI_SUBAGENT_REMINDER, body }
}

/**
 * Prepare a Kimi Code agent for a child run: wait for its settings, and apply the Bypass preset.
 * A command of the child stops at a banner under Always Ask, and a subagent spec proves the routing, not the approval.
 */
export async function prepareKimiChildRun(page: Page): Promise<void> {
  await waitForSettingsHydrated(page)
  await applyPermissionPreset(page, 'bypass')
  await expectSettingsChip(page, 'Never Ask')
}
