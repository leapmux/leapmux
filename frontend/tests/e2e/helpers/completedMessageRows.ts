import type { NativeScenarioContext } from './nativeScenario'
import { expect } from '@playwright/test'
import { withCleanup } from './cleanup'
import { nativeTextStep } from './nativeScenario'
import { approveNativeToolsUntil } from './nativeToolExecution'
import { bashToolCall } from './providerToolCalls'
import { bandRows, expectRowsInOrder, sendMessage, toolRows, waitForAgentIdle } from './ui'

/** Hold the next model call so turn completion cannot supply these rows. */
export async function exerciseCompletedMessageRows(context: NativeScenarioContext, fullReasoning?: string) {
  const { page, modelScript, provider } = context
  const pause = 'before-final-answer'
  const reason = 'Updating Ledger Status'
  const note = 'I will check the result.'
  const answer = 'The result is correct.'
  const order = fullReasoning
    ? [reason, fullReasoning, note]
    : [reason, note]
  const thought = bandRows(page, 'thought').filter({ hasText: reason })
  const comment = bandRows(page, 'text').filter({ hasText: note })
  const final = bandRows(page, 'text').filter({ hasText: answer })
  const checkRows = async () => {
    await expect(thought).toBeVisible()
    await expect(thought.locator('strong')).toHaveText(reason)
    await expect(thought.locator('code')).toHaveText('G')
    if (fullReasoning)
      await expect(bandRows(page, 'thought').filter({ hasText: fullReasoning })).toBeVisible()
    await expect(comment).toBeVisible()
    await expectRowsInOrder(bandRows(page), order)
    await expect(toolRows(page).filter({ hasText: 'checked-42' }).first()).toBeVisible()
  }
  await withCleanup(async () => {
    const start = await modelScript.queue(
      {
        reasoning: '**Updating Ledger Status**\n\nCheck the `G` groups.',
        ...(fullReasoning
          ? { fullReasoning }
          : {}),
        text: note,
        toolCalls: [
          bashToolCall(provider, 'check-result', 'echo "checked-$((40 + 2))"'),
        ],
      },
      {
        ...nativeTextStep(context, answer),
        gate: pause,
      },
    )
    await sendMessage(page, modelScript.prompt('Check the result with the shell and report it.'))
    await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= start + 2)
    await modelScript.waitForGate(pause)
    await checkRows()
    await expect(final).toHaveCount(0)
    await modelScript.releaseGate(pause)
    await waitForAgentIdle(page)
    await expect(final).toBeVisible()
    await page.reload()
    await checkRows()
    await expectRowsInOrder(bandRows(page), [...order, answer])
  }, async () => { await modelScript.releaseGateIfHeld(pause) })
}
