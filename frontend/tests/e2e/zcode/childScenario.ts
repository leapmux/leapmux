import type { MockModelRule } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import type { NativeChildProfile } from '../helpers/runningChildProof'
import { expect } from '@playwright/test'
import { escapeRegExp } from '../../../src/lib/regexp'
import { exerciseLiveChildTranscript, LIVE_CHILD_DESCRIPTION, LIVE_CHILD_SPAWN_CALL_ID } from '../helpers/liveChildTranscript'
import { childTaskInUserHistory } from '../helpers/runningChildProof'
import { expectRowBecomesFinal } from '../helpers/subagentRegistry'
import { assistantBubbles, subagentReportBubble, tabById, userBubbles, waitForAgentIdle } from '../helpers/ui'
import { bypassToolRequests } from './scenarios'

/** The parent's answer to the notification turn of {@link zcodeChildReportRule} when a caller states no answer. */
export const ZCODE_CHILD_REPORT_REPLY = 'The parent received the child report.'

/**
 * Answer the parent turn that delivers the report of the child that `spawnCallId` started.
 *
 * ZCode 4.2.0 runs each child in the background. The spawn call returns at once, and the end of the child starts
 * another parent turn. The input of that turn is a native `<task-notification>` that states the spawn call in its
 * `<tool-use-id>` (`formatLocalAgentTaskNotification`), and the model request wraps it in a system reminder.
 */
export function zcodeChildReportRule(spawnCallId: string, reply = ZCODE_CHILD_REPORT_REPLY): MockModelRule {
  if (spawnCallId.trim() === '')
    throw new Error('A ZCode child report rule needs the call ID of the spawn.')
  return {
    name: `the ZCode parent receives the report of ${spawnCallId}`,
    when: { user: `<task-notification>\\n<task-id>[^<]+</task-id>\\n<tool-use-id>${escapeRegExp(spawnCallId)}</tool-use-id>\\n` },
    respond: { text: reply },
  }
}

/**
 * The facts of a held ZCode child.
 * ZCode keeps the task out of its parent's user prompts. Match a child prompt before the native token-budget reminder. The Bypass preset lets the spawn run without a permission request.
 * The child runs in the background, so its end starts another parent turn, which the report rule answers.
 */
export const ZCODE_CHILD: NativeChildProfile = {
  childTask: childTaskInUserHistory,
  rowTitleHoldsDescription: false,
  prepare: bypassToolRequests,
  beforeRelease: async (context, child) => {
    await context.modelScript.rule(zcodeChildReportRule(child.spawn.id))
  },
}

/**
 * Spawn one child that runs a shell probe before it answers, and follow its prompt, its tool row, and its report into
 * its own tab. The tool row of the child shows while the child still runs. The transcript tab, live transcript, and
 * background task cells all run this scenario.
 */
export async function exerciseZCodeChildToolTranscript(context: ManagedNativeScenarioContext): Promise<void> {
  const { page, modelScript } = context
  const child = await exerciseLiveChildTranscript(context, {
    // Match actual user prompts. The parent tool arguments quote the child task,
    // and a native token-budget reminder follows the child prompt.
    childWhen: ZCODE_CHILD.childTask('printf zcode-tool-ok'),
    childTask: 'Use Bash to run printf zcode-tool-ok, then reply with exactly ZCODE_CHILD_PONG.',
    parentTask: 'Spawn one subagent to run the shell probe, then report what it said.',
    toolProof: {
      shell: { command: 'printf zcode-tool-ok' },
    },
    childResponse: { text: 'ZCODE_CHILD_PONG' },
    // A ZCode child sends no text of its own to the child tab. Its report closes the transcript.
    finalAnswerInChildTab: false,
    beforeRelease: async () => {
      await modelScript.rule(zcodeChildReportRule(LIVE_CHILD_SPAWN_CALL_ID))
    },
  })
  await waitForAgentIdle(page)
  await expectRowBecomesFinal(page, child.row)
  await expect(userBubbles(page).filter({ hasText: 'ZCODE_CHILD_PONG' })).toBeVisible()
  // The report in the child's own tab carries no label, and the parent's copy names the child.
  await expect(subagentReportBubble(page, /ZCODE_CHILD_PONG/)).toBeVisible()
  await expect(subagentReportBubble(page, /ZCODE_CHILD_PONG/, LIVE_CHILD_DESCRIPTION)).toHaveCount(0)
  // The parent states which child reported, and it answers the turn that delivered the report.
  await tabById(page, child.parentId).click()
  await expect(subagentReportBubble(page, /ZCODE_CHILD_PONG/, LIVE_CHILD_DESCRIPTION)).toBeVisible()
  await expect(subagentReportBubble(page, /ZCODE_CHILD_PONG/)).toHaveCount(0)
  await expect(assistantBubbles(page).filter({ hasText: ZCODE_CHILD_REPORT_REPLY })).toBeVisible()
  await waitForAgentIdle(page)
}
