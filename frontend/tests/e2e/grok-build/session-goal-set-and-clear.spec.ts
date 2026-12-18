import { expect } from '@playwright/test'
import { AgentGoalAction } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { grokTest } from '../grok-fixtures'
import { withCleanup } from '../helpers/cleanup'
import { expectGoalObjective, expectGoalStatus, scriptedObjective, submitGoal } from '../helpers/goalsAndTodos'
import { messageBubbles, openWorkspace, sendMessage, waitForAgentIdle, waitForSettingsHydrated } from '../helpers/ui'
import { expectUnsupportedGoalActions } from '../helpers/unsupportedConfiguration'
import { openProviderAgent } from '../helpers/workspace'
import { GROK_GOAL_AUTO_PAUSE_DETAIL, grokGoalSkillRules } from './goalScenario'
import { GROK_AGENT, nativeContext } from './scenarios'

grokTest.describe('Grok Build session goal', () => {
  // Grok Build 2.0.15 sets a goal through the model's `CreateGoal` call, which its `/goal` skill asks for. It pauses
  // a goal by itself after three rounds in a row that call no tool ("Goal auto-paused after 3 continuations in a row
  // with no tool call" in the agent host). It has no way to clear a goal: `/goal clear` answers that clearing is not
  // supported, and the goal stays. The answer to a paused goal states that the goal stays paused; the answer to an
  // active one reads "Clearing a goal isn't supported. /goal pause stops it." instead.
  grokTest('sets a native goal and proves that Grok cannot clear it', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    // The goal rounds call no tool, but `always-approve` keeps any approval out of the goal's own turns.
    await openProviderAgent(leapmuxServer, authenticatedEmptyWorkspace.workspaceId, GROK_AGENT, {
      optionValues: { approvalMode: 'always-approve' },
    })
    await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
    await waitForSettingsHydrated(page)
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const objective = scriptedObjective(modelScript, 'Keep the probe objective.')
    const gate = 'grok-goal-first-round'
    const firstRound = 'the first goal round holds its answer'
    const laterRounds = 'every later goal round answers with prose'
    // The goal rounds quote the objective. The first one holds its answer, which keeps the goal active while the test
    // reads the goal card.
    await modelScript.rule(...grokGoalSkillRules(objective.marker), {
      name: firstRound,
      when: { body: 'Keep the probe objective' },
      once: true,
      respond: { gate, text: 'No plan.' },
    }, {
      name: laterRounds,
      when: { body: 'Keep the probe objective' },
      respond: { text: 'No plan.' },
    })

    await withCleanup(async () => {
      await submitGoal(page, objective.input)
      await modelScript.waitForGate(gate)
      await expectGoalObjective(page, objective)
      await expectGoalStatus(page, 'active')
      await modelScript.releaseGate(gate)
    }, async () => {
      await modelScript.releaseGateIfHeld(gate)
    })
    // The held round and the two after it call no tool, so Grok pauses the goal after the third, and the card states
    // why.
    await expectGoalStatus(page, 'paused')
    await expect(page.locator('[data-testid="goal-status-detail"]:visible')).toContainText(GROK_GOAL_AUTO_PAUSE_DETAIL)
    const { ruleMatches } = await modelScript.status()
    expect({ first: ruleMatches[firstRound], later: ruleMatches[laterRounds] }).toEqual({ first: 1, later: 2 })

    await expectUnsupportedGoalActions(context, {
      actions: [AgentGoalAction.CLEAR],
      relatedProof: async () => {
        await sendMessage(page, '/goal clear')
        await expect(messageBubbles(page).filter({ hasText: 'Clearing a goal isn\'t supported. The goal stays paused.' }).first()).toBeVisible()
        await waitForAgentIdle(page)
      },
    })
    await expectGoalObjective(page, objective)
    await expectGoalStatus(page, 'paused')
    await expect(page.locator('[data-testid="goal-status-detail"]:visible')).toContainText(GROK_GOAL_AUTO_PAUSE_DETAIL)
  })
})
