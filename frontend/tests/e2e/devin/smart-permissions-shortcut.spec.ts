import { existsSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { DEVIN_MODE } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { DEVIN_JUDGE_MODEL } from '../helpers/devinWire'
import { exerciseSmartPermissions } from '../helpers/nativeBypassPermissions'
import { expectNoNativeControl } from '../helpers/nativeControlObservation'
import { exerciseNativePermissionDecision } from '../helpers/nativePermission'
import { currentNativeAgent, nativeOptionValue, nativeToolOutcome } from '../helpers/nativeScenario'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { bashToolCall } from '../helpers/providerToolCalls'
import { applyPermissionPreset, waitForSettingsIdle } from '../helpers/ui'
import { requestsOfModel } from './housekeeping'

const APPROVAL_RULE = 'devin-smart-approval'

// In the Smart mode, the service of Devin judges each call that the Code mode asks about. The mock gives the judgment to a
// rule of the script.
devinTest('executes the native Smart command before and after reload', async ({ native }) => {
  await native.modelScript.rule({
    name: APPROVAL_RULE,
    priority: 'high',
    when: requestsOfModel(DEVIN_JUDGE_MODEL),
    respond: { text: 'approve: The removal stays inside the scratch project.' },
  })
  await exerciseSmartPermissions(native, {
    settingsProof: agent => expect(nativeOptionValue(agent, 'permissionMode')).toBe(DEVIN_MODE.Smart),
  })
  expect((await native.modelScript.status()).ruleMatches[APPROVAL_RULE], 'the service judged each removal').toBeGreaterThanOrEqual(2)
})

devinTest('asks the user with the reason that the service gives', async ({ native }) => {
  const reason = 'The command creates a file that nobody asked for.'
  await native.modelScript.rule({
    name: 'devin-smart-question',
    priority: 'high',
    when: requestsOfModel(DEVIN_JUDGE_MODEL),
    respond: { text: `ask: ${reason}` },
  })
  await applyPermissionPreset(native.page, 'smart')
  await waitForSettingsIdle(native.page)
  const file = join((await currentNativeAgent(native)).workingDir, 'devin-smart-asked.txt')
  await exerciseNativePermissionDecision(native, {
    toolCall: bashToolCall(native.provider, 'devin-smart-asked', 'touch devin-smart-asked.txt'),
    decision: 'allow',
    beforeDecision: async (banner) => {
      await expect(banner).toContainText('touch devin-smart-asked.txt')
      await expect(banner).toContainText(reason)
      expect(existsSync(file)).toBe(false)
    },
    nativeProof: () => expect(existsSync(file)).toBe(true),
  })
})

devinTest('runs no command that the service denies, and asks no question', async ({ native }) => {
  const reason = 'The command is outside the task.'
  await native.modelScript.rule({
    name: 'devin-smart-denial',
    priority: 'high',
    when: requestsOfModel(DEVIN_JUDGE_MODEL),
    respond: { text: `deny: ${reason}` },
  })
  await applyPermissionPreset(native.page, 'smart')
  await waitForSettingsIdle(native.page)
  const file = join((await currentNativeAgent(native)).workingDir, 'devin-smart-denied.txt')
  const callId = 'devin-smart-denied'
  await expectNoNativeControl(native, {
    testId: 'control-banner',
    relatedProof: async () => {
      const { resultRequest } = await runNativeToolTurn(native, {
        toolCalls: [
          bashToolCall(native.provider, callId, 'touch devin-smart-denied.txt'),
        ],
        prompt: 'Run the scripted command that the service denies.',
        answer: 'The service denied the command.',
        permissions: 'none',
      })
      expect((await nativeToolOutcome(native, resultRequest, callId)).text).toContain(reason)
      expect(existsSync(file)).toBe(false)
    },
  })
})
