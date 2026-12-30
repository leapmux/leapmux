import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { OH_MY_PI_MODE, OH_MY_PI_OPTION } from '../../../src/generated/contracts/ohmypi-protocol'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { currentNativeAgent, nativeModelContextText } from '../helpers/nativeScenario'
import { bashToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { answerPlanReview, assistantBubbles, chatScrollContainer, chooseSettingsOption, controlBanner, expectSettingsChip, expectSettingsOptionChosen, savedControlAnswer, sendMessage, toggleModeWithShortcut, waitForAgentIdle, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { ohMyPiTest } from '../ohmypi-fixtures'

ohMyPiTest('toggles visible Plan mode via Shift+Tab, picker, and /plan commands, blocks writes, and syncs on approval', async ({ native, page, modelScript }) => {
  const agent = await currentNativeAgent(native)
  const blockedPath = join(agent.workingDir, 'blocked-in-plan.txt')
  const allowedPath = join(agent.workingDir, 'allowed-after-plan.txt')
  const planText = '# Mode Verification Plan\n\n- Create allowed-after-plan.txt after approval.'

  await waitForNativeSettingsHydrated(page)
  await expectSettingsChip(page, 'Default')
  await expectSettingsOptionChosen(page, `${OH_MY_PI_OPTION.Mode}-${OH_MY_PI_MODE.Default}`)

  // Shift+Tab toggles Plan mode on and off cleanly without duplicate command_output rows.
  await toggleModeWithShortcut(page, 'Plan')
  await expectSettingsOptionChosen(page, `${OH_MY_PI_OPTION.Mode}-${OH_MY_PI_MODE.Plan}`)
  await expect(chatScrollContainer(page).getByText('Plan mode on.')).toHaveCount(0)

  await toggleModeWithShortcut(page, 'Default')
  await expectSettingsOptionChosen(page, `${OH_MY_PI_OPTION.Mode}-${OH_MY_PI_MODE.Default}`)
  await expect(chatScrollContainer(page).getByText('Plan mode off.')).toHaveCount(0)

  // Enter Plan mode via Shift+Tab and verify the visible indicator survives a page reload.
  await toggleModeWithShortcut(page, 'Plan')
  await page.reload()
  await waitForNativeSettingsHydrated(page)
  await expectSettingsChip(page, 'Plan')
  await expectSettingsOptionChosen(page, `${OH_MY_PI_OPTION.Mode}-${OH_MY_PI_MODE.Plan}`)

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
  await expectSettingsChip(page, 'Default')
  await expectSettingsOptionChosen(page, `${OH_MY_PI_OPTION.Mode}-${OH_MY_PI_MODE.Default}`)
  expect(existsSync(blockedPath)).toBe(false)
  expect(readFileSync(allowedPath, 'utf8')).toBe('written after approval\n')

  // /plan and /plan off keep the visible Mode chip synchronized.
  await sendMessage(page, '/plan')
  await expect(chatScrollContainer(page).getByText('Plan mode on.')).toHaveCount(1)
  await waitForAgentIdle(page)
  await expectSettingsChip(page, 'Plan')

  await sendMessage(page, '/plan off')
  await expect(chatScrollContainer(page).getByText('Plan mode off.')).toHaveCount(1)
  await waitForAgentIdle(page)
  await expectSettingsChip(page, 'Default')

  // Picker selection enters Plan mode and returns to Default.
  await chooseSettingsOption(page, `${OH_MY_PI_OPTION.Mode}-${OH_MY_PI_MODE.Plan}`)
  await waitForSettingsIdle(page)
  await expectSettingsChip(page, 'Plan')
  await chooseSettingsOption(page, `${OH_MY_PI_OPTION.Mode}-${OH_MY_PI_MODE.Default}`)
  await waitForSettingsIdle(page)
  await expectSettingsChip(page, 'Default')

  const offPath = join(agent.workingDir, 'after-plan-off.txt')
  const offStart = await modelScript.queue(
    {
      toolCalls: [
        writeToolCall(AgentProvider.OH_MY_PI, 'plan-off-write', { path: offPath, content: 'plan off ok\n' }),
      ],
    },
    { text: 'PLAN_OFF_DONE' },
  )
  await sendMessage(page, modelScript.prompt('Write after leaving Plan mode.'))
  await modelScript.waitForSteps(offStart + 2)
  await expect(assistantBubbles(page).filter({ hasText: 'PLAN_OFF_DONE' }).last()).toBeVisible()
  await waitForAgentIdle(page)
  expect(readFileSync(offPath, 'utf8')).toBe('plan off ok\n')
})
