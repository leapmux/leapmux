import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { currentNativeAgent, nativeModelContextText } from '../helpers/nativeScenario'
import { bashToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { answerPlanReview, assistantBubbles, chatScrollContainer, controlBanner, savedControlAnswer, sendMessage, waitForAgentIdle } from '../helpers/ui'
import { ohMyPiTest } from '../ohmypi-fixtures'

ohMyPiTest('enters native plan mode with /plan, blocks working-tree writes, and restores writes after approval', async ({ native, page, modelScript }) => {
  const agent = await currentNativeAgent(native)
  const blockedPath = join(agent.workingDir, 'blocked-in-plan.txt')
  const allowedPath = join(agent.workingDir, 'allowed-after-plan.txt')
  const planText = '# Mode Verification Plan\n\n- Create allowed-after-plan.txt after approval.'

  await sendMessage(page, '/plan')
  await expect(chatScrollContainer(page)).toContainText('Plan mode on.')
  await waitForAgentIdle(page)

  const start = await modelScript.queue(
    {
      toolCalls: [
        writeToolCall(AgentProvider.OH_MY_PI, 'plan-blocked-write', { path: blockedPath, content: 'should fail\n' }),
      ],
    },
    {
      toolCalls: [
        writeToolCall(AgentProvider.OH_MY_PI, 'plan-write-doc', { path: 'local://mode-plan.md', content: planText }),
        bashToolCall(AgentProvider.OH_MY_PI, 'plan-propose', 'propose mode'),
      ],
    },
    {
      toolCalls: [
        writeToolCall(AgentProvider.OH_MY_PI, 'post-plan-write', { path: allowedPath, content: 'written after approval\n' }),
      ],
    },
    { text: 'PLAN_MODE_EXITED' },
  )

  await sendMessage(page, modelScript.prompt('Plan the file creation.'))
  await modelScript.waitForSteps(start + 2)

  // Plan mode injects its instructions and blocks writes outside local://.
  const firstRequest = await modelScript.requestAt(start)
  expect(nativeModelContextText(firstRequest)).toContain('propose')
  expect(existsSync(blockedPath)).toBe(false)

  const banner = controlBanner(page)
  await expect(banner).toContainText('Plan ready for review')
  await expect(chatScrollContainer(page)).toContainText('Mode Verification Plan')

  await answerPlanReview(page, 'approve')
  await expect(banner).toHaveCount(0)
  await modelScript.waitForSteps(start + 4)
  await expect(assistantBubbles(page).filter({ hasText: 'PLAN_MODE_EXITED' }).last()).toBeVisible()
  await waitForAgentIdle(page)
  await expect(savedControlAnswer(page)).toHaveText('Approve')
  expect(existsSync(blockedPath)).toBe(false)
  expect(readFileSync(allowedPath, 'utf8')).toBe('written after approval\n')

  // /plan followed by /plan off exits plan mode without proposing.
  await sendMessage(page, '/plan')
  await expect(chatScrollContainer(page).getByText('Plan mode on.')).toHaveCount(2)
  await waitForAgentIdle(page)
  await sendMessage(page, '/plan off')
  await expect(chatScrollContainer(page)).toContainText('Plan mode off.')
  await waitForAgentIdle(page)

  const offPath = join(agent.workingDir, 'after-plan-off.txt')
  const offStart = await modelScript.queue(
    {
      toolCalls: [
        writeToolCall(AgentProvider.OH_MY_PI, 'plan-off-write', { path: offPath, content: 'plan off ok\n' }),
      ],
    },
    { text: 'PLAN_OFF_DONE' },
  )
  await sendMessage(page, modelScript.prompt('Write after /plan off.'))
  await modelScript.waitForSteps(offStart + 2)
  await expect(assistantBubbles(page).filter({ hasText: 'PLAN_OFF_DONE' }).last()).toBeVisible()
  await waitForAgentIdle(page)
  expect(readFileSync(offPath, 'utf8')).toBe('plan off ok\n')
})
