import { HERMES_PERMISSION_MODE } from '../../../src/generated/contracts/hermes-protocol'
import { expectNoNativeControl } from '../helpers/nativeControlObservation'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { chooseNativeModeWithNotice } from '../helpers/nativeModeChange'
import { exerciseNativePermissionDecision } from '../helpers/nativePermission'
import { expectSettingsOptionsOffered } from '../helpers/nativeSettings'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { expectSettingsChip, expectSettingsOptionChosen, waitForNativeSettingsHydrated } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { createRemoval } from './permissionScenarios'

hermesTest('returns from YOLO to Ask and proves the native approval behavior after reload', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await expectSettingsOptionsOffered(page, 'permissionMode', Object.values(HERMES_PERMISSION_MODE))
  await expectSettingsChip(page, 'YOLO')
  await sendNativeAnswer(native, 'Reply before the mode sequence.', 'The Hermes mode sequence started.')
  for (const mode of [
    { value: HERMES_PERMISSION_MODE.Ask, label: 'Ask', previousLabel: 'YOLO' },
    { value: HERMES_PERMISSION_MODE.Yolo, label: 'YOLO', previousLabel: 'Ask' },
  ]) {
    const notice = await chooseNativeModeWithNotice(native, { groupId: 'permissionMode', ...mode, noticeLabel: 'Mode' })
    for (const reload of [false, true]) {
      if (reload) {
        await page.reload()
        await waitForNativeSettingsHydrated(page)
      }
      await expectSettingsChip(page, mode.label)
      await expectSettingsOptionChosen(page, `permissionMode-${mode.value}`)
      const removal = await createRemoval(native, `mode-${mode.value}-${reload}`)
      const { toolCall } = removal
      if (mode.value === HERMES_PERMISSION_MODE.Ask) {
        await exerciseNativePermissionDecision(native, {
          toolCall,
          decision: 'allow',
          beforeDecision: removal.expectKept,
          nativeProof: removal.nativeProof,
        })
      }
      else {
        await expectNoNativeControl(native, {
          testId: 'control-banner',
          relatedProof: async () => {
            const { resultRequest } = await runNativeToolTurn(native, {
              toolCalls: [toolCall],
              prompt: 'Remove the directory without a question.',
              answer: `The YOLO removal ended after reload ${reload}.`,
              permissions: 'none',
            })
            await removal.nativeProof(resultRequest)
          },
        })
      }
    }
    await notice.assertStored()
  }
})
