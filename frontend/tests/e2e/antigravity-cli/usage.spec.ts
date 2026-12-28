import { expect } from '@playwright/test'
import { antigravityTest } from '../antigravity-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { chooseNativeModel, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { chooseSettingsOption, PLATFORM_MOD, visibleOnly, waitForSettingsIdle } from '../helpers/ui'

antigravityTest('groups Neon usage across effort levels and shows the effort of each turn', async ({ native }) => {
  const { page } = native
  const model = 'gemini-4-neon'
  await chooseNativeModel(native, model)
  for (const effort of ['low', 'high']) {
    await chooseSettingsOption(page, `effort-${effort}`)
    await waitForSettingsIdle(page)
    await waitForNativeOptionApplied(native, 'effort', effort)
    const request = await sendNativeAnswer(native, `Reply with the ${effort} effort setting.`, `Completed the ${effort} turn.`)
    expect(request.body).toHaveProperty('generationConfig.thinkingConfig.thinkingLevel', effort.toUpperCase())
  }
  const agent = await currentNativeAgent(native)
  await page.keyboard.press(`${PLATFORM_MOD}+u`)
  const usage = visibleOnly(page.getByTestId('usage-tab-view')).first()
  const breakdown = usage.getByTestId('usage-breakdown-model')
  await expect(breakdown.getByText(model, { exact: true })).toHaveCount(1)
  await expect(breakdown).not.toContainText(`${model}-`)
  await usage.getByTestId('usage-filter-model').click()
  const choice = page.getByRole('menuitemcheckbox', { name: model, exact: true })
  await choice.click()
  await expect(choice).toBeChecked()
  await page.keyboard.press('Escape')
  await usage.getByRole('radio', { name: 'Sessions' }).click()
  const card = usage.getByTestId(`usage-session-card-${agent.agentSessionId}`)
  await expect(card).toContainText(model)
  await expect(card).toContainText('Effort: high, low')
  await card.getByTestId(`usage-session-toggle-${agent.agentSessionId}`).click()
  const turns = card.getByTestId(`usage-session-turns-${agent.agentSessionId}`)
  for (const effort of ['low', 'high']) {
    const row = turns.getByRole('row').filter({ hasText: `Effort: ${effort}` })
    await expect(row.getByText(model, { exact: true })).toBeVisible()
  }
})
