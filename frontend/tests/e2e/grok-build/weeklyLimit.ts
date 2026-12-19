import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { observeSettledReceipts, waitForIdleSoundReceipt } from '../helpers/turnEndSound'
import { sendMessage } from '../helpers/ui'

export const weeklyLimitMessage = 'Weekly usage limit reached. It resets in 4 days.'

/** Refuse both the first request and Grok's own short retry. */
export async function exhaustWeeklyLimit(context: ManagedNativeScenarioContext) {
  const { modelScript, page } = context
  const agent = await currentNativeAgent(context)
  const after = await observeSettledReceipts(page)
  const error = { status: 429, code: 'usage_pricing_required', message: weeklyLimitMessage }
  const start = await modelScript.queue({ error }, { error })
  const sentAt = Date.now()
  await sendMessage(page, modelScript.prompt('Check the weekly limit.'))
  await waitForIdleSoundReceipt(page, { agentId: agent.id, after })
  expect((await modelScript.status()).nextStep).toBe(start + 2)
  for (const step of [start, start + 1])
    expect((await modelScript.requestAt(step)).response?.status).toBe(429)
  return { agent, sentAt }
}
