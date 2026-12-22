import type { Page } from '@playwright/test'
import type { MockModelStep } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { DEVIN_MODE } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { expectNativeOptionValue, nativeScenarioModelContextText, nativeTextStep, nativeToolOutcome } from '../helpers/nativeScenario'
import { exitPlanModeFromFileToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { answerPlanReview, assistantBubbles, chooseSettingsOption, controlActions, enterControlFeedback, expectNoControlBanner, expectSettingsChip, messageContents, sendMessage, userBubbles, waitForAgentIdle, waitForControlBanner, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'

const PLAN = '# Devin plan\n\n1. Read the actual source.\n2. Apply only the approved change.\n'
const PLAN_LINE = 'Apply only the approved change.'
const EXIT_CALL = 'devin-exit-plan'

/**
 * Two native steps that prepare the plan for review. Devin chooses the path of the plan file and states it only in the
 * guidance of the Plan mode, so the capture reads it from the request. The write of that file needs no permission.
 */
function planSteps(native: ManagedNativeScenarioContext): MockModelStep[] {
  return [
    {
      toolCalls: [
        writeToolCall(native.provider, 'devin-write-plan', { path: '{{planFile}}', content: PLAN }),
      ],
      captures: { planFile: '(/\\S+?/\\.devin/plans/plan-[0-9a-f]+\\.md)' },
    },
    {
      toolCalls: [
        exitPlanModeFromFileToolCall(native.provider, EXIT_CALL),
      ],
    },
  ]
}

async function enablePlanMode(page: Page): Promise<void> {
  await waitForNativeSettingsHydrated(page)
  await chooseSettingsOption(page, `permissionMode-${DEVIN_MODE.Plan}`)
  await waitForSettingsIdle(page)
  await expectSettingsChip(page, 'Plan')
}

/** The row that shows the plan. Devin's request states no plan, so LeapMux shows it above the request. */
function proposedPlan(page: Page) {
  return messageContents(page).filter({
    has: page.getByText('Proposed plan', { exact: true }),
  })
}

/** Run the plan turn until its review shows the whole plan file. */
async function openPlanReview(native: ManagedNativeScenarioContext, ...answers: string[]): Promise<number> {
  const { page, modelScript } = native
  await enablePlanMode(page)
  const start = await modelScript.queue(...planSteps(native), ...answers.map(answer => nativeTextStep(native, answer)))
  await sendMessage(page, modelScript.prompt('Write the native plan, then request its approval.'))
  await modelScript.waitForSteps(start + 2)
  await expect(await waitForControlBanner(page)).toContainText('Plan ready for review')
  await expect(proposedPlan(page)).toHaveCount(1)
  await expect(proposedPlan(page)).toContainText(PLAN_LINE)
  return start
}

for (const { preset, mode, chip } of [
  { preset: 'Smart', mode: DEVIN_MODE.Smart, chip: 'Smart' },
  { preset: 'Bypass', mode: DEVIN_MODE.Bypass, chip: 'Bypass Permissions' },
] as const) {
  devinTest(`implements an approved plan with the permissions ${preset}`, async ({ native, page, modelScript }) => {
    const answer = `The approved plan continues in ${preset}.`
    const start = await openPlanReview(native, answer)
    const permissions = controlActions(page).getByRole('radiogroup', { name: 'Permissions' })
    await permissions.getByRole('radio', { name: preset, exact: true }).click()
    await answerPlanReview(page, 'approve')
    await expectNoControlBanner(page)
    await modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(page)
    const result = await nativeToolOutcome(native, await modelScript.requestAt(start + 2), EXIT_CALL)
    expect(result.text, 'the model reads the plan file that the user approved').toContain(PLAN_LINE)
    await retryUntilPass(() => expectNativeOptionValue(native, 'permissionMode', mode))
    await expectSettingsChip(page, chip)

    for (const reload of [false, true]) {
      if (reload) {
        await page.reload()
        await waitForNativeSettingsHydrated(page)
        await expectSettingsChip(page, chip)
      }
      await expect(proposedPlan(page)).toHaveCount(1)
      await expect(proposedPlan(page)).toContainText(PLAN_LINE)
      await expect(assistantBubbles(page).filter({ hasText: answer })).toBeVisible()
    }
  })
}

// The reply of Devin's request carries no text, so the revisions follow as the next message.
devinTest('keeps the Plan mode after a rejection and sends the revisions to the model', async ({ native, page, modelScript }) => {
  const revisions = 'Split the second step into two.'
  const start = await openPlanReview(native, 'I wait for the revisions.', 'I revise the plan.')
  await enterControlFeedback(page, revisions)
  await answerPlanReview(page, 'reject')
  await expectNoControlBanner(page)
  await modelScript.waitForSteps(start + 4)
  await waitForAgentIdle(page)
  expect(nativeScenarioModelContextText(native, await modelScript.requestAt(start + 2))).not.toContain(revisions)
  expect(nativeScenarioModelContextText(native, await modelScript.requestAt(start + 3))).toContain(revisions)
  await expect(userBubbles(page).filter({ hasText: revisions })).toBeVisible()
  await expectNativeOptionValue(native, 'permissionMode', DEVIN_MODE.Plan)
  await expectSettingsChip(page, 'Plan')
})

// The model can ask for the approval without a plan file. Its call then states the plan.
devinTest('shows the plan that the call states when the model wrote no plan file', async ({ native, page, modelScript }) => {
  await enablePlanMode(page)
  const start = await modelScript.queue(
    {
      toolCalls: [
        {
          id: EXIT_CALL,
          name: 'exit_plan_mode',
          arguments: { plan: PLAN },
        },
      ],
    },
    nativeTextStep(native, 'The stated plan continues.'),
  )
  await sendMessage(page, modelScript.prompt('Request the approval of a short plan.'))
  await modelScript.waitForSteps(start + 1)
  await expect(await waitForControlBanner(page)).toContainText('Plan ready for review')
  await expect(proposedPlan(page)).toContainText(PLAN_LINE)
  await answerPlanReview(page, 'approve')
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)
  await expectNoControlBanner(page)
})
