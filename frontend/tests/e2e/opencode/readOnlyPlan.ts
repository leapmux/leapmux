import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { exerciseNativeReadOnlyPlan } from '../helpers/nativeReadOnlyPlan'
import { currentNativeAgent, nativeModelContextText, nativeModelToolNames, nativeOptionValue } from '../helpers/nativeScenario'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { chooseSettingsOption, expectSettingsChip, waitForSettingsIdle } from '../helpers/ui'
import { expectNoPlanReview } from '../helpers/unsupportedPlanMode'

import { OPENCODE_PLAN_REMINDER } from './settingsScenario'

/**
 * Prove that OpenCode's plan agent completes a native read-only plan with no plan review.
 * The plan request holds the plan reminder of the provider and offers no plan-mode tool. The plan agent survives a
 * reload, and the session then returns to its default primary agent.
 */
export async function exerciseOpenCodeReadOnlyPlan(context: ManagedNativeScenarioContext): Promise<void> {
  const { page } = context
  const primaryAgent = async () => nativeOptionValue(await currentNativeAgent(context), 'primaryAgent')
  await retryUntilPass(async () => {
    expect(await primaryAgent(), 'the session starts on its default primary agent').toBe('build')
  })
  await expectNoPlanReview(context, {
    relatedProof: () => exerciseNativeReadOnlyPlan(context, {
      preparePlan: async () => {
        await chooseSettingsOption(page, 'primaryAgent-plan')
        await waitForSettingsIdle(page)
      },
      nativeProof: (request) => {
        expect(nativeModelContextText(request)).toContain(OPENCODE_PLAN_REMINDER)
        const tools = nativeModelToolNames(request)
        expect(tools.length).toBeGreaterThan(0)
        expect(tools.some(tool => /(?:enter|exit)[_-]?plan/i.test(tool))).toBe(false)
      },
    }),
    afterReload: () => expectSettingsChip(page, 'Plan'),
  })
  expect(await primaryAgent()).toBe('plan')
  await chooseSettingsOption(page, 'primaryAgent-build')
  await waitForSettingsIdle(page)
  expect(await primaryAgent()).toBe('build')
}
