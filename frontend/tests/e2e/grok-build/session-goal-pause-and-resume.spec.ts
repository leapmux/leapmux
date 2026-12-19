import { expect } from '@playwright/test'
import { AgentGoalStatus, WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { grokTest } from '../grok-fixtures'
import { getTestChannel } from '../helpers/api'
import { exerciseNativeGoalPauseAndResume } from '../helpers/nativeGoalLifecycle'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { messageBubbles } from '../helpers/ui'
import { GROK_GOAL_AUTO_PAUSE_DETAIL, grokGoalSkillRules } from './goalScenario'

// Grok Build 2.0.15 runs each goal round as a turn of its own and starts the
// next round as soon as one ends, so the agent is never idle while the goal
// runs. The `/goal pause` command goes to Grok's own queue at once, and the held
// round finishes before the pause. Grok pauses a goal by itself after three
// rounds in a row that call no tool, so the resumed goal, whose rounds answer
// with text only, pauses itself, and the card states that reason. Grok has no
// way to clear a goal, so it stays.
grokTest('records the native user pause and resumes new native goal model work', async ({ native }) => {
  const { page, leapmuxServer } = native
  await exerciseNativeGoalPauseAndResume(native, {
    pauseTiming: 'after-the-round',
    afterSelfPause: 'keep',
    supportRules: ({ marker }) => grokGoalSkillRules(marker),
    pausedProof: async () => {
      // Grok answers a pause of an active goal so. A pause that reached a goal
      // that already paused itself reads "Goal is already paused." instead.
      await expect(messageBubbles(page).filter({ hasText: 'Goal paused. Use /goal resume to continue.' }).first()).toBeVisible()
      const agent = await currentNativeAgent(native)
      const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
      // The reader's pause states no reason. Each pause of Grok's own states one.
      await retryUntilPass(async () => {
        const response = await channel.callWorker(leapmuxServer.workerId, WorkerAgentService.method.listAgentMessages, { agentId: agent.id, limit: 1 })
        expect({ status: response.goal?.goal?.status, statusDetail: response.goal?.goal?.statusDetail }, 'the Worker holds the goal paused by the reader, with no reason')
          .toEqual({ status: AgentGoalStatus.PAUSED, statusDetail: '' })
      })
    },
  })
  await expect(page.locator('[data-testid="goal-status-detail"]:visible')).toContainText(GROK_GOAL_AUTO_PAUSE_DETAIL)
})
