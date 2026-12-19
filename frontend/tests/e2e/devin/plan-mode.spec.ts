import { expect } from '@playwright/test'
import { DEVIN_MODE } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { nativeModelToolNames } from '../helpers/nativeScenario'
import { exerciseNativeOption } from '../helpers/nativeSettings'
import { expectSettingsChip, toggleModeWithShortcut, waitForNativeSettingsHydrated } from '../helpers/ui'

// Only the Plan mode offers the tool that asks to leave it.
const PLAN_TOOL = 'exit_plan_mode'

devinTest('plans under the native Plan mode before and after reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'permissionMode',
    value: DEVIN_MODE.Plan,
    nativeProof: request => expect(nativeModelToolNames(request)).toContain(PLAN_TOOL),
  })
})

devinTest('toggles the native Plan mode from the composer', async ({ native, page }) => {
  await waitForNativeSettingsHydrated(page)
  await expectSettingsChip(page, 'Code')
  expect(nativeModelToolNames(await sendNativeAnswer(native, 'Reply in the Code mode.', 'The Code mode answered.'))).not.toContain(PLAN_TOOL)
  await toggleModeWithShortcut(page, 'Plan')
  expect(nativeModelToolNames(await sendNativeAnswer(native, 'Reply in the Plan mode.', 'The Plan mode answered.'))).toContain(PLAN_TOOL)
  await toggleModeWithShortcut(page, 'Code')
  expect(nativeModelToolNames(await sendNativeAnswer(native, 'Reply in the Code mode again.', 'The returned Code mode answered.'))).not.toContain(PLAN_TOOL)
})
