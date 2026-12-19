import { join } from 'node:path'
import { expect } from '@playwright/test'
import { grokTest } from '../grok-fixtures'
import { expectNoUnrenderedRow } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeTextStep } from '../helpers/nativeScenario'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { bashToolCall } from '../helpers/providerToolCalls'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { applyPermissionPreset, assistantBubbles, sendMessage, toolCallRow, toolRunningBadge, waitForAgentIdle } from '../helpers/ui'

/**
 * The permission-check badge while the Smart classifier holds a tool call.
 *
 * Auto mode (the Smart preset) reviews every risky command through its own model-backed permission check before the
 * call runs. Grok Build 1.0 stated `pending_interaction` while the review held the call, and LeapMux drew it as the
 * running row's badge. Grok Build 2.0.15 states nothing while the review holds the call, so LeapMux has no badge to
 * draw. A gate on the review's model request holds the call while the test checks the row. The review then blocks
 * the call, and the model reads Grok's refusal.
 */
grokTest('shows no permission-check badge while the Smart classifier holds a tool call', async ({ native }) => {
  const { page, modelScript } = native
  const agent = await currentNativeAgent(native)
  const file = join(agent.workingDir, 'smart-permission-badge.txt')
  await applyPermissionPreset(page, 'smart')
  const gate = 'held-smart-review'
  const callId = 'smart-permission-badge'
  await modelScript.rule({
    name: 'held-smart-review',
    when: { system: '^You review a command that a coding agent wants to run' },
    respond: { text: '{"thinking":"The command removes the fixture file.","shouldBlock":true,"reason":"Ask before the fixture removal."}', gate },
  })
  const start = await modelScript.queue(
    {
      toolCalls: [
        bashToolCall(native.provider, callId, `rm -rf ${quotePosixShellArgument(file)}`),
      ],
    },
    nativeTextStep(native, 'The Smart reviewer blocked the removal.'),
  )
  try {
    await sendMessage(page, modelScript.prompt('Attempt the scripted risky removal under Smart permissions.'))
    await modelScript.waitForGate(gate)
    // The review holds the call, whose request row shows. Grok states no pending review, so the row has no badge.
    await expect(toolCallRow(page, callId, 'request')).toBeVisible()
    await expect(toolRunningBadge(page)).toHaveCount(0)
    await modelScript.releaseGate(gate)
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    expect(nativeToolResult(await modelScript.requestAt(start + 1), callId)).toContain('Auto mode blocked this action (Ask before the fixture removal)')
    await expect(toolRunningBadge(page)).toHaveCount(0)
    await expect(assistantBubbles(page).filter({ hasText: 'The Smart reviewer blocked the removal.' })).not.toHaveCount(0)
    await expectNoUnrenderedRow(page)
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
  }
})
