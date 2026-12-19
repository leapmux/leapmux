import { expect } from '@playwright/test'
import { clearGoal, expandGoalsAndTodosSection, expectEmptyGoalCard, expectGoalObjective, expectGoalStatus, goalObjective, scriptedObjective, setGoal, submitGoal } from '../helpers/goalsAndTodos'
import { ruleRequest } from '../helpers/mockModelScript'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { nativeModelContextText } from '../helpers/nativeScenario'
import { uniqueMarker } from '../helpers/shellArguments'
import { assistantBubbles, waitForAgentIdle } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { CONTINUATION_PATTERN, judgeRule } from './goalScenario'

hermesTest('keeps the literal clear objective and clears the native goal without reading it as a command', async ({ native }) => {
  const { page, modelScript } = native
  await sendNativeAnswer(native, 'Prepare the session for a native goal.', 'The native session is ready for its goal.')
  const gate = 'hermes-reserved-objective'
  const round = 'the round of the reserved objective'
  await modelScript.rule({
    name: round,
    when: { user: '\\bclear\\b' },
    once: true,
    respond: { text: 'The literal clear objective reached the native goal.', gate },
  })
  await submitGoal(page, 'clear')
  await modelScript.waitForGate(gate)
  // The objective is exactly the reserved word, so the check requires the whole text, not a part of it.
  await expect(goalObjective(page)).toHaveText('clear')
  await expectGoalStatus(page, 'active')
  await clearGoal(page)
  await expectEmptyGoalCard(page)
  await modelScript.releaseGate(gate)
  await waitForAgentIdle(page)
  await page.reload()
  await expandGoalsAndTodosSection(page)
  await expectEmptyGoalCard(page)
})

hermesTest('works toward the goal until the native judge states that it holds', async ({ native }) => {
  const { page, modelScript } = native
  const marker = uniqueMarker('HERMESGOAL')
  const [first, second] = [`The first step of ${marker} ended.`, `The last step of ${marker} ended.`]
  const gate = 'hermes-goal-first'
  const objective = scriptedObjective(modelScript, `Finish ${marker}.`)
  await modelScript.rule(
    judgeRule('the judge continues', { verdict: 'continue', answer: first, reason: 'One step is missing.' }),
    judgeRule('the judge ends the goal', { verdict: 'done', answer: second, reason: 'Every step ended.' }),
    {
      name: 'the second round',
      priority: 'high',
      when: { user: `${CONTINUATION_PATTERN}[\\s\\S]*${marker}` },
      once: true,
      respond: { text: second },
    },
    {
      name: 'the first round',
      when: { user: marker },
      once: true,
      respond: { text: first, gate },
    },
  )
  await setGoal(page, objective, async () => {
    await modelScript.waitForGate(gate)
  })
  await modelScript.releaseGate(gate)
  await expectGoalStatus(page, 'done')
  await waitForAgentIdle(page)
  expect(nativeModelContextText(ruleRequest(await modelScript.status(), 'the second round'))).toContain(first)
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await expandGoalsAndTodosSection(page)
    }
    await expectGoalObjective(page, objective)
    await expectGoalStatus(page, 'done')
    for (const answer of [first, second])
      await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
  }
})
