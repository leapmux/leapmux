/**
 * A child of a Muse Code workflow runs under the Auto-review profile of its parent, so
 * the review model judges the commands of the child too. Muse 1.5.0 raises the approvals
 * of the child on the approval plane of the parent and states the child in
 * subagentOrigin. The tab of the child shows the row of each verdict and the banner of an
 * escalation, beside the tool calls of the child. The tab of the parent shows neither.
 */
import type { MuseVerdictRow } from './verdictRow'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { expectNoUnrenderedRow } from '../helpers/nativeConversation'
import { currentNativeAgent, selectedAgentTabId } from '../helpers/nativeScenario'
import { bashToolCall, codeExecutionToolCall, museSubmitResultToolCall } from '../helpers/providerToolCalls'
import { backgroundTaskRows, expandBackgroundTasksSection, openChildTabFromRow } from '../helpers/subagentRegistry'
import { answerControl, applyPermissionPreset, assistantBubbles, controlAgentId, controlBanner, expectSettingsOptionChosen, messageContents, sendMessage, tabById, waitForAgentIdle, waitForControlBanner, waitForSettingsHydrated } from '../helpers/ui'
import { museTest } from '../muse-fixtures'
import { MUSE_AUTO_REVIEW_MODE, museReviewRule } from './autoReview'
import { expectVerdictRow } from './verdictRow'

/** The phrase of the system prompt of a workflow child, which no turn of the parent holds. */
const CHILD_PROTOCOL = 'Workflow child completion protocol'

museTest('shows the reviews of a child and its escalated approval in the tab of the child', async ({ native }) => {
  const { page, modelScript } = native
  const task = 'Write the two reviewed child files.'
  const approvedFile = 'muse-child-review-approved.txt'
  const escalatedFile = 'muse-child-review-escalated.txt'
  // Muse asks about the first stage of each command, the write, and knows the second
  // stage to be safe. So one answer decides each approval. The child requests that
  // follow a command are the first to quote it, so each marker selects the next step.
  const approvedOutput = 'MUSE_CHILD_REVIEW_APPROVED_42'
  const escalatedOutput = 'MUSE_CHILD_REVIEW_ESCALATED_42'
  const approvedCall = bashToolCall(native.provider, 'muse-child-review-approved', `echo approved > ${approvedFile} && echo ${approvedOutput}`)
  const escalatedCall = bashToolCall(native.provider, 'muse-child-review-escalated', `echo escalated > ${escalatedFile} && echo ${escalatedOutput}`)
  const rationale = 'The reviewer cannot tell whether the user wants the second child file.'
  const childResult = 'The reviewed child wrote both files.'
  const parentAnswer = 'The parent received the reviewed child outcome.'
  const approves = 'muse-child-review-approves'
  const escalates = 'muse-child-review-escalates'

  await waitForSettingsHydrated(page, 'permissionMode')
  await applyPermissionPreset(page, 'smart')
  await expectSettingsOptionChosen(page, MUSE_AUTO_REVIEW_MODE)
  const parentId = await selectedAgentTabId(page)
  const agent = await currentNativeAgent(native)
  await modelScript.rule(
    // The review of the second command quotes the first command, so its rule comes first.
    museReviewRule(escalates, { outcome: 'escalate', rationale }, escalatedFile),
    museReviewRule(approves, { outcome: 'approve', rationale: 'The child task asks for this file.' }, approvedFile),
    {
      name: 'the Muse child writes its first file',
      when: {
        body: [CHILD_PROTOCOL, task],
      },
      once: true,
      respond: {
        toolCalls: [approvedCall],
      },
    },
    {
      name: 'the Muse child writes its second file',
      when: {
        body: [CHILD_PROTOCOL, approvedOutput],
      },
      once: true,
      respond: {
        toolCalls: [escalatedCall],
      },
    },
    {
      name: 'the Muse child submits its result',
      when: {
        body: [CHILD_PROTOCOL, escalatedOutput],
      },
      once: true,
      respond: {
        text: childResult,
        toolCalls: [
          museSubmitResultToolCall('muse-child-review-submit', 'The reviewed child result contract is complete.'),
        ],
      },
    },
  )
  const childInput = modelScript.prompt(task)
  const start = await modelScript.queue(
    {
      toolCalls: [
        codeExecutionToolCall(native.provider, 'muse-child-review-workflow', `export default async function workflow(host) { return await host.agent({ input: ${JSON.stringify(childInput)} }); }`),
      ],
    },
    { text: 'The parent launched the reviewed child workflow.' },
    { text: parentAnswer },
  )
  await sendMessage(page, modelScript.prompt('Run the native child workflow under auto-review.'))
  await expandBackgroundTasksSection(page)
  const childId = await openChildTabFromRow(page, backgroundTaskRows(page, { kind: 'subagent' }).filter({ hasText: task }).first())
  await tabById(page, childId).click()

  const approved: MuseVerdictRow = { toolCall: approvedCall, outcome: 'approved', title: 'Auto-review approved' }
  const escalated: MuseVerdictRow = {
    toolCall: escalatedCall,
    outcome: 'escalated',
    title: 'Auto-review asked for your approval',
    rationale,
  }
  const banner = await waitForControlBanner(page)
  expect(await controlAgentId(banner)).toBe(childId)
  await expect(banner).toContainText(rationale)
  await expectVerdictRow(page, approved)
  await expectVerdictRow(page, escalated)
  expect(existsSync(join(agent.workingDir, escalatedFile))).toBe(false)
  await tabById(page, parentId).click()
  await expect(controlBanner(page)).toHaveCount(0)
  await expect(messageContents(page).getByTestId('auto-review')).toHaveCount(0)

  await tabById(page, childId).click()
  await answerControl(page, 'allow')
  await modelScript.waitForSteps(start + 3)
  await tabById(page, parentId).click()
  await waitForAgentIdle(page)
  await expect(assistantBubbles(page).filter({ hasText: parentAnswer })).toHaveCount(1)
  // Muse asks its reviewer once for each command.
  const status = await modelScript.status()
  expect(status.ruleMatches[approves]).toBe(1)
  expect(status.ruleMatches[escalates]).toBe(1)
  expect(readFileSync(join(agent.workingDir, approvedFile), 'utf8')).toBe('approved\n')
  expect(readFileSync(join(agent.workingDir, escalatedFile), 'utf8')).toBe('escalated\n')

  for (const reload of [false, true]) {
    if (reload)
      await page.reload()
    await tabById(page, childId).click()
    await expect(assistantBubbles(page).filter({ hasText: childResult })).toHaveCount(1)
    await expectVerdictRow(page, approved)
    await expectVerdictRow(page, escalated)
    await expect(controlBanner(page)).toHaveCount(0)
    await expectNoUnrenderedRow(page)
    await tabById(page, parentId).click()
    await expect(messageContents(page).getByTestId('auto-review')).toHaveCount(0)
    await expectNoUnrenderedRow(page)
  }
})
