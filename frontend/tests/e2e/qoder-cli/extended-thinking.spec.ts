import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { expect } from '@playwright/test'
import { MOCK_MODELS, QODER_ALTERNATE_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { exerciseModelSwitchKeepsOption, exerciseNativeOptionSequence } from '../helpers/nativeSettings'
import { chooseSettingsOption, expectSettingsOptionChosen, expectUnsetEffortChip, waitForSettingsIdle } from '../helpers/ui'
import { qoderTest } from '../qoder-fixtures'

/** The Extended Thinking group of the Qoder provider, and its values. */
const THINKING = 'thinking'
const THINKING_VALUE = { auto: 'auto', off: 'false', on: 'true' } as const
const THINKING_STATE = { [THINKING_VALUE.auto]: 'auto', [THINKING_VALUE.off]: 'off', [THINKING_VALUE.on]: 'on' } as const

/**
 * Require Qoder 1.1.111's native request fields for the declared thinking-capable model.
 * Off states the effort `none`. On selects adaptive thinking. Auto keeps the model's adaptive default.
 * The agent holds no effort, and the Qoder settings prefer none for this model, so it runs its default Medium effort.
 * Qoder 1.1.111 writes no `enable_thinking` to an OpenAI chat-completions provider. Its request builder states
 * disabled thinking as `reasoning_effort: none`, and adaptive thinking through the effort alone.
 */
function expectNativeThinkingAtModelDefaultEffort(request: MockModelRequestRecord, thinking: 'auto' | 'off' | 'on'): void {
  expect(request.body).toMatchObject({
    reasoning_effort: thinking === 'off'
      ? 'none'
      : 'medium',
  })
  expect(request.body).not.toHaveProperty('enable_thinking')
}

qoderTest.describe('Qoder CLI extended thinking', () => {
  qoderTest('turns native thinking off and on before and after reload', async ({ native }) => {
    // The native session takes a launch flag after its first turn.
    await sendNativeAnswer(native, 'Reply once before the thinking setting changes.', 'The first turn answered.')
    await expectUnsetEffortChip(native.page)
    await exerciseNativeOptionSequence(native, {
      groupId: THINKING,
      steps: [
        { value: THINKING_VALUE.auto, via: 'default' },
        { value: THINKING_VALUE.off, via: 'choose' },
        { value: THINKING_VALUE.off, via: 'reload' },
        { value: THINKING_VALUE.on, via: 'choose' },
        { value: THINKING_VALUE.auto, via: 'choose' },
      ],
      nativeProof: (request, step) => {
        expectNativeThinkingAtModelDefaultEffort(request, THINKING_STATE[step.value as keyof typeof THINKING_STATE])
      },
    })
  })

  // Off sends the effort none, which Qoder 1.1.78 needed because it turned thinking back on for any other explicit
  // effort. Off must hold while the user changes the effort.
  qoderTest('keeps thinking Off when the effort changes, and sends the effort again when thinking returns', async ({ native }) => {
    const { page } = native
    const effortChip = page.locator('[data-testid="composer-effort-trigger"]:visible')
    // The native session takes a launch flag after its first turn.
    await sendNativeAnswer(native, 'Reply once before the reasoning settings change.', 'The first turn answered.')
    await chooseSettingsOption(page, `${THINKING}-${THINKING_VALUE.off}`)
    await waitForSettingsIdle(page)
    await chooseSettingsOption(page, 'effort-low')
    await waitForSettingsIdle(page)
    await expectSettingsOptionChosen(page, `${THINKING}-${THINKING_VALUE.off}`)
    await expect(effortChip).toContainText('Low')
    const off = await sendNativeAnswer(native, 'Reply once with thinking off at effort Low.', 'Thinking stayed off at effort Low.')
    expect(off.body).toMatchObject({ reasoning_effort: 'none' })
    expect(off.body).not.toHaveProperty('enable_thinking')

    await chooseSettingsOption(page, `${THINKING}-${THINKING_VALUE.on}`)
    await waitForSettingsIdle(page)
    await expectSettingsOptionChosen(page, `${THINKING}-${THINKING_VALUE.on}`)
    await expect(effortChip).toContainText('Low')
    const on = await sendNativeAnswer(native, 'Reply once with thinking on at effort Low.', 'Thinking returned at effort Low.')
    expect(on.body).toMatchObject({ reasoning_effort: 'low' })
    expect(on.body).not.toHaveProperty('enable_thinking')
  })

  qoderTest('keeps thinking Off after a model switch and a reload', async ({ native }) => {
    await exerciseModelSwitchKeepsOption(native, {
      // The native session takes a launch flag after its first turn.
      prepare: async () => {
        await sendNativeAnswer(native, 'Reply once before thinking changes.', 'The first turn answered.')
      },
      kept: { groupId: THINKING, value: THINKING_VALUE.off },
      model: QODER_ALTERNATE_MODEL_ID,
      nativeProof: (request) => {
        expect(request.body).toMatchObject({ model: MOCK_MODELS.qoder })
        // The alternate mock model declares no reasoning, so Qoder may omit the field; it never turns thinking on.
        expect((request.body as Record<string, unknown>).enable_thinking ?? false).toBe(false)
      },
    })
  })
})
