import { existsSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { QODER_MODE } from '../../../src/generated/contracts/qoder-protocol'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { chooseNativeModeWithNotice } from '../helpers/nativeModeChange'
import { exerciseNativePermissionDecision } from '../helpers/nativePermission'
import { expectSettingsOptionsOffered } from '../helpers/nativeSettings'
import { nativeToolResult, nativeToolResultContent } from '../helpers/nativeToolResult'
import { bashToolCall } from '../helpers/providerToolCalls'
import { chooseSettingsOption, closeComposerMenus, expectNoControlBanner, expectSettingsOptionChosen, openPlusMenu, sendMessage, settingsGroupTrigger, waitForAgentIdle, waitForSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { qoderTest } from '../qoder-fixtures'
import { expectQoderModeChip, nativeContext } from './scenarios'

/**
 * The refusal that Qoder writes into the tool result of a write in Don't Ask mode. Qoder 1.1.111 joins the text parts
 * of a tool result into one string for an OpenAI chat-completions provider, unless a part carries `cache_control`.
 */
const DONT_ASK_REFUSAL = 'the "Don\'t ask" permission mode does not prompt'

qoderTest.describe('Qoder CLI settings', () => {
  qoderTest('the mode menu lists the five modes, and a switch survives a reload', async ({ authenticatedQoderWorkspace, page }) => {
    void authenticatedQoderWorkspace
    await waitForSettingsHydrated(page)

    await expectSettingsOptionsOffered(page, 'permissionMode', Object.values(QODER_MODE))
    // The fixture opens the agent in Accept Edits.
    await expectSettingsOptionChosen(page, `permissionMode-${QODER_MODE.AcceptEdits}`)

    await chooseSettingsOption(page, `permissionMode-${QODER_MODE.Auto}`)
    await waitForSettingsIdle(page)
    await expectQoderModeChip(page, 'Auto')

    await page.reload()
    await waitForSettingsHydrated(page)
    await expectQoderModeChip(page, 'Auto')
    await expectSettingsOptionChosen(page, `permissionMode-${QODER_MODE.Auto}`)
    // The model axis is present; the account decides which models it lists.
    await openPlusMenu(page)
    await expect(settingsGroupTrigger(page, 'model')).toBeVisible()
    await closeComposerMenus(page)
  })

  qoderTest('asks in Default and denies a write in Don\'t Ask', async ({ askingQoderWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: askingQoderWorkspace.workspaceId,
    })
    const file = join(askingQoderWorkspace.workingDir, 'qoder-mode-write.txt')
    const command = 'printf qoder-mode-write > ./qoder-mode-write.txt'
    await waitForSettingsHydrated(page)
    await expectQoderModeChip(page, 'Default')

    await exerciseNativePermissionDecision(context, {
      toolCall: bashToolCall(AgentProvider.QODER, 'default-mode-write', command),
      decision: 'deny',
      beforeDecision: async (banner) => {
        await expect(banner).toContainText('qoder-mode-write.txt')
        expect(existsSync(file)).toBe(false)
      },
      nativeProof: (request) => {
        expect(nativeToolResult(request, 'default-mode-write')).toMatch(/denied|rejected|not allowed/i)
        expect(existsSync(file)).toBe(false)
      },
    })

    const denyNotice = await chooseNativeModeWithNotice(context, {
      groupId: 'permissionMode',
      value: QODER_MODE.DontAsk,
      label: 'Don\'t Ask',
      previousLabel: 'Default',
      noticeLabel: 'Permissions',
    })
    await expectQoderModeChip(page, 'Don\'t Ask')
    // Don't Ask refuses the write without a banner, so the scenario answers no control.
    const deniedStep = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(AgentProvider.QODER, 'dont-ask-mode-write', command),
        ],
      },
      { text: 'The Dont Ask decision was recorded.' },
    )
    await sendMessage(page, modelScript.prompt('Try the same write without asking.'))
    await modelScript.waitForSteps(deniedStep + 2)
    await waitForAgentIdle(page)
    await expectNoControlBanner(page)
    expect(existsSync(file)).toBe(false)
    expect(nativeToolResultContent(await modelScript.requestAt(deniedStep + 1), 'dont-ask-mode-write'))
      .toEqual(expect.stringContaining(DONT_ASK_REFUSAL))

    await page.reload()
    await waitForSettingsHydrated(page)
    await expectQoderModeChip(page, 'Don\'t Ask')
    await expectSettingsOptionChosen(page, `permissionMode-${QODER_MODE.DontAsk}`)
    const restoredStep = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(AgentProvider.QODER, 'dont-ask-mode-restored', command),
        ],
      },
      { text: 'The restored Dont Ask decision was recorded.' },
    )
    await sendMessage(page, modelScript.prompt('Try the same write after restoring Dont Ask.'))
    await modelScript.waitForSteps(restoredStep + 2)
    await waitForAgentIdle(page)
    await expectNoControlBanner(page)
    expect(existsSync(file)).toBe(false)
    expect(nativeToolResultContent(await modelScript.requestAt(restoredStep + 1), 'dont-ask-mode-restored'))
      .toEqual(expect.stringContaining(DONT_ASK_REFUSAL))
    await denyNotice.assertStored()

    const defaultNotice = await chooseNativeModeWithNotice(context, {
      groupId: 'permissionMode',
      value: QODER_MODE.Default,
      label: 'Default',
      previousLabel: 'Don\'t Ask',
      noticeLabel: 'Permissions',
    })
    for (const restored of [false, true]) {
      if (restored) {
        await page.reload()
        await waitForSettingsHydrated(page)
        await expectQoderModeChip(page, 'Default')
        await expectSettingsOptionChosen(page, `permissionMode-${QODER_MODE.Default}`)
      }
      const callId = restored ? 'default-mode-restored' : 'default-mode-returned'
      await exerciseNativePermissionDecision(context, {
        toolCall: bashToolCall(AgentProvider.QODER, callId, command),
        decision: 'deny',
        beforeDecision: async (banner) => {
          await expect(banner).toContainText('qoder-mode-write.txt')
          expect(existsSync(file)).toBe(false)
        },
        nativeProof: (request) => {
          expect(nativeToolResult(request, callId)).toMatch(/denied|rejected|not allowed/i)
          expect(existsSync(file)).toBe(false)
        },
      })
    }
    await defaultNotice.assertStored()
    await denyNotice.assertStored()
  })
})
