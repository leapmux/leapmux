import type { Page } from '@playwright/test'
import type { MockModelUsage } from './mockModelScript'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { expect } from '@playwright/test'
import { MOCK_MODEL_PRICE } from './mockModelScript'
import { nativeTextStep } from './nativeScenario'
import { chooseNativeModel } from './nativeSettings'
import { openAgentInfoCard, sendMessage, waitForAgentIdle } from './ui'

/**
 * The cost of a session on the agent info card.
 *
 * The card shows only a cost that the agent states. An estimate of LeapMux from token counts belongs to the Usage view.
 */

/** 12,000 input and 40 output tokens cost $0.0366 at MOCK_MODEL_PRICE. */
const PRICED_USAGE = { inputTokens: 12_000, outputTokens: 40, contextWindow: 128_000 } satisfies MockModelUsage
export const PRICED_USAGE_USD = (PRICED_USAGE.inputTokens * MOCK_MODEL_PRICE.input + PRICED_USAGE.outputTokens * MOCK_MODEL_PRICE.output) / 1e6

async function runPricedTurn(context: ManagedNativeScenarioContext): Promise<void> {
  const step = await context.modelScript.queue({
    ...nativeTextStep(context, 'Usage recorded.'),
    usage: { ...PRICED_USAGE },
  })
  await sendMessage(context.page, context.modelScript.prompt('Reply once.'))
  await context.modelScript.waitForSteps(step + 1)
  await waitForAgentIdle(context.page)
}

async function expectCostRow(page: Page, cost: string | RegExp | undefined): Promise<void> {
  const card = await openAgentInfoCard(page)
  // The row of the context proves that the card already has the usage of the turn.
  await expect(card).toContainText('Context')
  const row = card.getByTestId('info-row-cost')
  if (cost === undefined)
    await expect(row).toHaveCount(0)
  else
    await expect(row).toHaveText(cost)
  await page.keyboard.press('Escape')
}

/**
 * Run one turn whose cost the agent knows, and require this cost on the card, live and after a reload.
 *
 * `model` is the second model of the agent, which has MOCK_MODEL_PRICE. `cost` is the text of an agent with a price list of
 * its own.
 */
export async function exerciseReportedCost(context: ManagedNativeScenarioContext, options: { model?: string, cost?: RegExp } = {}): Promise<void> {
  if (options.model !== undefined)
    await chooseNativeModel(context, options.model)
  await runPricedTurn(context)
  const cost = options.cost ?? `Cost$${PRICED_USAGE_USD.toFixed(4)}`
  await expectCostRow(context.page, cost)
  await context.page.reload()
  await expectCostRow(context.page, cost)
}

/** Run the same turn in an agent that states no cost in US dollars, and require a card without a cost. */
export async function expectNoReportedCost(context: ManagedNativeScenarioContext): Promise<void> {
  await runPricedTurn(context)
  await expectCostRow(context.page, undefined)
  await context.page.reload()
  await expectCostRow(context.page, undefined)
}
