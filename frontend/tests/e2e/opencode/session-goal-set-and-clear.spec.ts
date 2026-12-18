import { expect } from '@playwright/test'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { clearGoal, expandGoalsAndTodosSection, expectEmptyGoalCard, expectGoalObjective, expectGoalStatus, scriptedObjective, setGoal } from '../helpers/goalsAndTodos'
import { assistantBubbles, waitForAgentIdle } from '../helpers/ui'
import { opencodeTest } from '../opencode-fixtures'
import { openCodeGoalReview } from './goalScenario'

/** The gate that holds the first goal turn until the card proves the active goal. */
const GOAL_TURN_GATE = 'opencode-goal-turn'

// LeapMux sets the goal with OpenCode's own `/goal` command, and reads its state from the `opencode.goal` plugin. The
// goal starts a turn, and the reviewer of OpenCode ends the goal when the turn shows the result.
opencodeTest('sets a native goal that the reviewer finds met, and clears it', async ({ native }) => {
  const { page, modelScript } = native
  const review = openCodeGoalReview('the reviewer finds the goal met', 'done', 'The transcript says GOAL_DONE.')
  await modelScript.rule(review)
  const start = await modelScript.queue({ text: 'GOAL_DONE', gate: GOAL_TURN_GATE })
  const objective = scriptedObjective(modelScript, 'Reply with the word GOAL_DONE.')
  await withCleanup(async () => {
    await setGoal(page, objective, async () => {
      await modelScript.waitForGate(GOAL_TURN_GATE)
    })
    await modelScript.releaseGate(GOAL_TURN_GATE)
    await modelScript.waitForSteps(start + 1)
    await waitForAgentIdle(page)
    await expectGoalStatus(page, 'done')
    // The model's own answer. The goal notice states the objective, which holds the word too.
    await expect(assistantBubbles(page).filter({ hasText: /^GOAL_DONE$/ })).toBeVisible()
    expect((await modelScript.status()).ruleMatches[review.name]).toBe(1)

    await page.reload()
    await expandGoalsAndTodosSection(page)
    await expectGoalObjective(page, objective)
    await expectGoalStatus(page, 'done')

    await clearGoal(page)
    await expectEmptyGoalCard(page)
    await page.reload()
    await expandGoalsAndTodosSection(page)
    await expectEmptyGoalCard(page)
  }, () => finishCleanup([
    modelScript.releaseGateIfHeld(GOAL_TURN_GATE),
  ]))
})
