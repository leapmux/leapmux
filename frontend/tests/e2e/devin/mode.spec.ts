import { expect } from '@playwright/test'
import { DEVIN_MODE } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { chooseNativeModeWithNotice } from '../helpers/nativeModeChange'
import { nativeModelToolNames } from '../helpers/nativeScenario'
import { expectSettingsOptionsOffered } from '../helpers/nativeSettings'
import { expectSettingsChip, expectSettingsOptionChosen, waitForNativeSettingsHydrated } from '../helpers/ui'

// The contract holds only the modes that LeapMux selects by itself.
const ASK_MODE = 'ask'
const CHANGING_TOOLS = ['exec', 'edit', 'write']

devinTest('changes the native mode, and the tools of the next turn follow it', async ({ native, page }) => {
  await waitForNativeSettingsHydrated(page)
  await expectSettingsOptionsOffered(page, 'permissionMode', [
    DEVIN_MODE.AcceptEdits,
    DEVIN_MODE.Smart,
    ASK_MODE,
    DEVIN_MODE.Plan,
    DEVIN_MODE.Bypass,
  ])
  const code = nativeModelToolNames(await sendNativeAnswer(native, 'Reply in the native Code mode.', 'The Code mode answered.'))
  expect(code).toEqual(expect.arrayContaining(CHANGING_TOOLS))

  const askNotice = await chooseNativeModeWithNotice(native, {
    groupId: 'permissionMode',
    value: ASK_MODE,
    label: 'Ask',
    previousLabel: 'Code',
    noticeLabel: 'Mode',
  })
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await waitForNativeSettingsHydrated(page)
      await expectSettingsChip(page, 'Ask')
      await expectSettingsOptionChosen(page, `permissionMode-${ASK_MODE}`)
    }
    const ask = nativeModelToolNames(await sendNativeAnswer(native, 'Reply in the native Ask mode.', reload ? 'The restored Ask mode answered.' : 'The Ask mode answered.'))
    expect(ask).toContain('read')
    for (const tool of CHANGING_TOOLS)
      expect(ask).not.toContain(tool)
  }
  await askNotice.assertStored()

  const codeNotice = await chooseNativeModeWithNotice(native, {
    groupId: 'permissionMode',
    value: DEVIN_MODE.AcceptEdits,
    label: 'Code',
    previousLabel: 'Ask',
    noticeLabel: 'Mode',
  })
  const returned = nativeModelToolNames(await sendNativeAnswer(native, 'Reply in the native Code mode again.', 'The returned Code mode answered.'))
  expect(returned).toEqual(expect.arrayContaining(CHANGING_TOOLS))
  await codeNotice.assertStored()
})
