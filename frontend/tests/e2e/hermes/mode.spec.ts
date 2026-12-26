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
import { nativeContext } from './scenarios'

hermesTest('switches from YOLO to Ask and proves native approval before and after reload', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await expectSettingsOptionsOffered(page, 'permissionMode', Object.values(HERMES_PERMISSION_MODE))
  await expectSettingsChip(page, 'YOLO')
  await sendNativeAnswer(native, 'Reply before switching to Ask.', 'The Hermes Ask mode check started.')
  const notice = await chooseNativeModeWithNotice(native, {
    groupId: 'permissionMode',
    value: HERMES_PERMISSION_MODE.Ask,
    label: 'Ask',
    previousLabel: 'YOLO',
    noticeLabel: 'Mode',
  })
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await waitForNativeSettingsHydrated(page)
    }
    await expectSettingsChip(page, 'Ask')
    await expectSettingsOptionChosen(page, `permissionMode-${HERMES_PERMISSION_MODE.Ask}`)
    const removal = await createRemoval(native, `mode-${HERMES_PERMISSION_MODE.Ask}-${reload}`)
    await exerciseNativePermissionDecision(native, {
      toolCall: removal.toolCall,
      decision: 'allow',
      beforeDecision: removal.expectKept,
      nativeProof: removal.nativeProof,
    })
  }
  await notice.assertStored()
})

hermesTest('switches from Ask to YOLO and proves bypass before and after reload', async ({ askingHermesWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: askingHermesWorkspace.workspaceId,
  })
  await waitForNativeSettingsHydrated(page)
  await expectSettingsChip(page, 'Ask')
  await sendNativeAnswer(native, 'Reply before switching to YOLO.', 'The Hermes YOLO mode check started.')
  const notice = await chooseNativeModeWithNotice(native, {
    groupId: 'permissionMode',
    value: HERMES_PERMISSION_MODE.Yolo,
    label: 'YOLO',
    previousLabel: 'Ask',
    noticeLabel: 'Mode',
  })
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await waitForNativeSettingsHydrated(page)
    }
    await expectSettingsChip(page, 'YOLO')
    await expectSettingsOptionChosen(page, `permissionMode-${HERMES_PERMISSION_MODE.Yolo}`)
    const removal = await createRemoval(native, `mode-${HERMES_PERMISSION_MODE.Yolo}-${reload}`)
    await expectNoNativeControl(native, {
      testId: 'control-banner',
      relatedProof: async () => {
        const { resultRequest } = await runNativeToolTurn(native, {
          toolCalls: [removal.toolCall],
          prompt: 'Remove the directory without a question.',
          answer: `The YOLO removal ended after reload ${reload}.`,
          permissions: 'none',
        })
        await removal.nativeProof(resultRequest)
      },
    })
  }
  await notice.assertStored()
})
