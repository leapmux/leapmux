import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { DEVIN_MODE } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { readTextIfPresent } from '../helpers/fileText'
import { exerciseNativePermissionReason, exerciseNativePermissionWrite, exerciseRememberedAllow } from '../helpers/nativePermission'
import { currentNativeAgent, expectNativeOptionValue, nativeTextStep } from '../helpers/nativeScenario'
import { bashToolCall } from '../helpers/providerToolCalls'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { controlActions, expectNoControlBanner, expectSettingsChip, savedControlAnswer, sendMessage, waitForAgentIdle, waitForControlBanner } from '../helpers/ui'
import { devinConfigDirectory } from './scenarios'

// Devin asks before a command and keeps a rule for the program of it, such as `Exec(touch)`. Each command here creates one
// file in the scratch project, so the file proves that the command ran.
const TOUCH_RULE = 'Exec(touch)'

async function scratchProject(native: ManagedNativeScenarioContext): Promise<string> {
  const { workingDir } = await currentNativeAgent(native)
  expect(workingDir).not.toBe('')
  return workingDir
}

/** The two files in which Devin keeps a rule: the one of the project, and the one of the user. */
async function ruleFiles(native: ManagedNativeScenarioContext) {
  return {
    project: join(await scratchProject(native), '.devin', 'config.local.json'),
    user: join(devinConfigDirectory(native), 'config.json'),
  }
}

devinTest('asks before a native command and runs it after Allow', async ({ native }) => {
  await exerciseNativePermissionWrite(native, {
    viewProof: () => expect(savedControlAnswer(native.page)).toHaveText('Allow'),
  })
})

// The reply of Devin's request selects an option, and an option carries no text.
devinTest('sends a typed refusal reason as the next message', async ({ native }) => {
  const refused = join(await scratchProject(native), 'devin-refused.txt')
  await exerciseNativePermissionReason(native, {
    toolCall: bashToolCall(native.provider, 'devin-refused', 'touch devin-refused.txt'),
    route: 'next-message',
    beforeDecision: async (banner) => {
      await expect(banner).toContainText('Run a command')
      await expect(banner).toContainText('touch devin-refused.txt')
    },
    expectNotRun: () => expect(existsSync(refused)).toBe(false),
    viewProof: () => expect(savedControlAnswer(native.page)).toHaveText('Reject'),
  })
})

for (const { scope, keeps } of [
  { scope: 'Session', keeps: 'nothing' },
  { scope: 'Project', keeps: 'project' },
  { scope: 'Always', keeps: 'user' },
] as const) {
  devinTest(`keeps an approval with the scope ${scope}`, async ({ native }) => {
    const workingDir = await scratchProject(native)
    const files = await ruleFiles(native)
    const first = join(workingDir, 'devin-scope-first.txt')
    const second = join(workingDir, 'devin-scope-second.txt')
    await exerciseRememberedAllow(native, {
      scope,
      firstCall: bashToolCall(native.provider, 'devin-scope-first', 'touch devin-scope-first.txt'),
      secondCall: bashToolCall(native.provider, 'devin-scope-second', 'touch devin-scope-second.txt'),
      beforeDecision: async () => {
        expect(existsSync(first)).toBe(false)
        // The switch to the Bypass mode approves every later call, so it is no scope of this command.
        await expect(controlActions(native.page).getByRole('radiogroup', { name: 'Allow scope' }).getByRole('radio')).toHaveText(['Once', 'Session', 'Project', 'Always'])
      },
      firstProof: () => expect(existsSync(first)).toBe(true),
      secondProof: () => {
        expect(existsSync(second)).toBe(true)
        expect(readTextIfPresent(files.project).includes(TOUCH_RULE), 'the rule of the project').toBe(keeps === 'project')
        expect(readFileSync(files.user, 'utf8').includes(TOUCH_RULE), 'the rule of the user').toBe(keeps === 'user')
      },
      // The HOME of the run serves each later spec, and a kept rule would answer its requests.
      ruleFiles: [files.user],
    })
  })
}

devinTest('shows the switch to Bypass as its own choice and follows the native mode', async ({ native }) => {
  const { page, modelScript } = native
  const workingDir = await scratchProject(native)
  const start = await modelScript.queue(
    {
      toolCalls: [
        bashToolCall(native.provider, 'devin-switch', 'touch devin-switch.txt'),
      ],
    },
    {
      toolCalls: [
        bashToolCall(native.provider, 'devin-after-switch', 'mkdir devin-after-switch'),
      ],
    },
    nativeTextStep(native, 'Both commands ran.'),
  )
  await sendMessage(page, modelScript.prompt('Run the two scripted commands.'))
  await modelScript.waitForSteps(start + 1)
  await waitForControlBanner(page)
  await controlActions(page).getByTestId('control-more-actions').click()
  const option = page.getByTestId('control-decision-switch_bypass').filter({ visible: true })
  await expect(option).toHaveText('Allow and switch to Bypass Permissions')
  await option.click()
  // The second command matches no rule, so only the new mode lets it run without a question.
  await modelScript.waitForSteps(start + 3)
  await waitForAgentIdle(page)
  await expectNoControlBanner(page)
  expect(existsSync(join(workingDir, 'devin-switch.txt'))).toBe(true)
  expect(existsSync(join(workingDir, 'devin-after-switch'))).toBe(true)
  await retryUntilPass(() => expectNativeOptionValue(native, 'permissionMode', DEVIN_MODE.Bypass))
  await expectSettingsChip(page, 'Bypass Permissions')
  await expect(savedControlAnswer(page)).toHaveText('Allow and switch to Bypass Permissions')
})
