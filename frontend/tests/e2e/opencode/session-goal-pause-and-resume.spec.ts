import { expect } from '@playwright/test'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { clearGoal, expandGoalsAndTodosSection, expectEmptyGoalCard, expectGoalObjective, expectGoalStatus, goalAction, openGoalMenu, scriptedObjective, setGoal } from '../helpers/goalsAndTodos'
import { assistantBubbles, waitForAgentIdle } from '../helpers/ui'
import { opencodeTest } from '../opencode-fixtures'
import { openCodeGoalReview } from './goalScenario'

/** The gate that holds the first goal turn until the goal is paused. */
const FIRST_GOAL_GATE = 'opencode-goal-first-turn'

/** The gate that holds the resumed goal turn until the card proves the active goal. */
const RESUMED_GOAL_GATE = 'opencode-goal-resumed-turn'

// OpenCode's `/goal pause` stops the reviews without stopping the running turn, so the turn that the goal started
// ends without a review. `/goal resume` starts a turn again, and the reviewer ends the goal when that turn shows the
// result. The paused goal survives a reload.
opencodeTest('pauses a native goal during its turn, resumes it after a reload, and clears it', async ({ native }) => {
  const { page, modelScript } = native
  const review = openCodeGoalReview('the reviewer finds the resumed goal met', 'done', 'The transcript says GOAL_RESUMED.')
  await modelScript.rule(review)
  const start = await modelScript.queue(
    { text: 'The first goal turn finished.', gate: FIRST_GOAL_GATE },
    { text: 'GOAL_RESUMED', gate: RESUMED_GOAL_GATE },
  )
  const objective = scriptedObjective(modelScript, 'Reply with the word GOAL_RESUMED after the goal resumes.')
  await withCleanup(async () => {
    await setGoal(page, objective, async () => {
      await modelScript.waitForGate(FIRST_GOAL_GATE)
    })
    await openGoalMenu(page)
    await goalAction(page, 'pause').click()
    await expectGoalStatus(page, 'paused')
    await modelScript.releaseGate(FIRST_GOAL_GATE)
    await modelScript.waitForSteps(start + 1)
    await waitForAgentIdle(page)
    await expectGoalStatus(page, 'paused')
    expect((await modelScript.status()).ruleMatches[review.name] ?? 0, 'a paused goal gets no review').toBe(0)

    await page.reload()
    await expandGoalsAndTodosSection(page)
    await expectGoalObjective(page, objective)
    await expectGoalStatus(page, 'paused')

    await openGoalMenu(page)
    await goalAction(page, 'resume').click()
    await modelScript.waitForGate(RESUMED_GOAL_GATE)
    await expectGoalStatus(page, 'active')
    await modelScript.releaseGate(RESUMED_GOAL_GATE)
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    await expectGoalStatus(page, 'done')
    await expect(assistantBubbles(page).filter({ hasText: /^GOAL_RESUMED$/ })).toBeVisible()
    expect((await modelScript.status()).ruleMatches[review.name]).toBe(1)

    await clearGoal(page)
    await expectEmptyGoalCard(page)
  }, () => finishCleanup([
    modelScript.releaseGateIfHeld(FIRST_GOAL_GATE),
    modelScript.releaseGateIfHeld(RESUMED_GOAL_GATE),
  ]))
})
