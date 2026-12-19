import { expect } from '@playwright/test'
import { clearGoal, expandGoalsAndTodosSection, expectEmptyGoalCard, expectGoalStatus, goalAction, openGoalMenu, scriptedObjective, setGoal } from '../helpers/goalsAndTodos'
import { ruleRequest } from '../helpers/mockModelScript'
import { nativeModelContextText } from '../helpers/nativeScenario'
import { uniqueMarker } from '../helpers/shellArguments'
import { waitForAgentIdle } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { CONTINUATION_PATTERN } from './goalScenario'

// A pause lets the running turn end, and Hermes starts no further one.
hermesTest('pauses the native goal and resumes its next round after reload', async ({ native }) => {
  const { page, modelScript } = native
  const marker = uniqueMarker('HERMESGOAL')
  const [firstGate, secondGate] = ['hermes-goal-first', 'hermes-goal-second']
  const secondRound = 'the round after the resume'
  await modelScript.rule(
    {
      name: secondRound,
      priority: 'high',
      when: { user: `${CONTINUATION_PATTERN}[\\s\\S]*${marker}` },
      once: true,
      respond: { text: 'The second native goal round completed.', gate: secondGate },
    },
    {
      name: 'the first round',
      when: { user: marker },
      once: true,
      respond: { text: 'The first native goal round completed.', gate: firstGate },
    },
  )
  await setGoal(page, scriptedObjective(modelScript, `Keep ${marker} until the operator clears it.`), async () => {
    await modelScript.waitForGate(firstGate)
  })
  await openGoalMenu(page)
  await goalAction(page, 'pause').click()
  await expectGoalStatus(page, 'paused')
  await modelScript.releaseGate(firstGate)
  await waitForAgentIdle(page)
  await page.reload()
  await expandGoalsAndTodosSection(page)
  await expectGoalStatus(page, 'paused')
  expect((await modelScript.status()).ruleMatches[secondRound] ?? 0, 'a paused goal starts no round').toBe(0)
  await openGoalMenu(page)
  await goalAction(page, 'resume').click()
  await modelScript.waitForGate(secondGate)
  await expectGoalStatus(page, 'active')
  expect(nativeModelContextText(ruleRequest(await modelScript.status(), secondRound))).toContain('The first native goal round completed.')
  await clearGoal(page)
  await expectEmptyGoalCard(page)
  await modelScript.releaseGate(secondGate)
  await waitForAgentIdle(page)
})
