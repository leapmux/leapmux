import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { clearGoal, expectEmptyGoalCard, expectGoalObjective, expectGoalStatus, scriptedObjective, submitGoal } from '../helpers/goalsAndTodos'
import { completeGoalToolCall } from '../helpers/providerToolCalls'
import { assistantBubbles, waitForAgentIdle, waitForNativeSettingsHydrated } from '../helpers/ui'

const OBJECTIVE = 'Write the Devin release notes.'

devinTest('sets a native goal that the model completes, then clears it', async ({ native, page, modelScript }) => {
  await waitForNativeSettingsHydrated(page)
  const gate = 'devin-goal-round'
  await modelScript.rule({
    name: 'the goal round completes the goal',
    when: {
      body: OBJECTIVE,
      lastMessage: { role: 'user' },
    },
    once: true,
    respond: {
      gate,
      toolCalls: [
        completeGoalToolCall(native.provider, 'devin-goal-done'),
      ],
    },
  }, {
    name: 'the goal round ends after the completion',
    when: { body: OBJECTIVE },
    respond: { text: 'The goal round ended.' },
  })
  const objective = scriptedObjective(modelScript, OBJECTIVE)
  await submitGoal(page, objective.input)
  await modelScript.waitForGate(gate)
  await expectGoalObjective(page, objective)
  await expectGoalStatus(page, 'active')
  await modelScript.releaseGate(gate)
  await expectGoalStatus(page, 'done')
  await waitForAgentIdle(page)
  await expect(assistantBubbles(page).filter({ hasText: 'The goal round ended.' }).first()).toBeVisible()

  await page.reload()
  await waitForNativeSettingsHydrated(page)
  await expectGoalObjective(page, objective)
  await expectGoalStatus(page, 'done')
  await clearGoal(page)
  await expectEmptyGoalCard(page)
})

devinTest('clears a native goal while its round runs', async ({ authenticatedDevinWorkspace, page, modelScript }) => {
  void authenticatedDevinWorkspace
  await waitForNativeSettingsHydrated(page)
  const gate = 'devin-goal-held-round'
  await modelScript.rule({
    name: 'the goal round waits',
    when: { body: OBJECTIVE },
    respond: { text: 'This round never ends by itself.', gate },
  })
  const objective = scriptedObjective(modelScript, OBJECTIVE)
  await submitGoal(page, objective.input)
  await modelScript.waitForGate(gate)
  await expectGoalStatus(page, 'active')
  await clearGoal(page)
  await expectEmptyGoalCard(page)
  await waitForAgentIdle(page)
  const rounds = (await modelScript.status()).ruleMatches['the goal round waits']
  expect(rounds, 'the cleared goal starts no further round').toBe(1)
})
