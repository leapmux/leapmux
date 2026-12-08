import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { expect } from '@playwright/test'
import { MOCK_MODELS, MOCK_PROVIDER_IDS, ZCODE_PLAIN_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, exerciseRestoredNativeOption, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, offeredSettingsOptions, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { zcodeTest } from '../zcode-fixtures'

/** The default model of the ZCode fixture. */
const FLASH_MODEL_ID = `${MOCK_PROVIDER_IDS.zcode}/${MOCK_MODELS.zai}`

/** Require low effort in a native ZCode Chat Completions request. */
function expectLowEffort(request: MockModelRequestRecord): void {
  expect(request.protocol).toBe('openai-chat-completions')
  expect(request.body).toMatchObject({ reasoning_effort: 'low' })
}

/** Require the flash model at the Max thought level in a native ZCode Chat Completions request. */
function expectFlashAtMax(request: MockModelRequestRecord): void {
  expect(request.protocol).toBe('openai-chat-completions')
  expect(request.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: 'max' })
}

zcodeTest('keeps the low effort after a turn and reload', async ({ native }) => {
  await exerciseNativeOption(native, { groupId: 'effort', value: 'low', nativeProof: expectLowEffort })
  await expectSettingsChip(native.page, 'Low')
})

// Both mock models offer low, medium, and high. ZCode starts the new model at its own default level.
zcodeTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: `${MOCK_PROVIDER_IDS.zcode}/${MOCK_MODELS.pi}`,
    nativeProof(request) {
      expectLowEffort(request)
      expect(request.body).toMatchObject({ model: MOCK_MODELS.pi })
    },
  })
})

// The plain model turns its reasoning off. ZCode (app 3.14.4) still reports a thought-level axis for it, with the
// levels Enabled and Disabled, so the effort control stays and a model without levels cannot hide it here. The round trip
// passes through a model that lacks Low, so the Worker clears the choice, and nothing is stored from then on. ZCode
// refuses a model selection without a level, so each switch states the level that runs when the new model offers it,
// else the new model's declared default: Max for the flash model. The menu shows that level as configured, and the next
// request carries it.
zcodeTest('stores no effort after a round trip through a model without the chosen level', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await chooseNativeModel(native, FLASH_MODEL_ID)
  await chooseSettingsOption(page, 'effort-low')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'low')
  const before = await offeredSettingsOptions(page, 'effort')

  await chooseNativeModel(native, ZCODE_PLAIN_MODEL_ID)
  await retryUntilPass(async () => {
    const offered = await offeredSettingsOptions(page, 'effort')
    expect([...offered].sort(), 'the effort menu of the plain model').toEqual(['auto', 'disabled', 'enabled'])
  })

  await chooseNativeModel(native, FLASH_MODEL_ID)
  await retryUntilPass(async () => {
    const group = nativeOptionGroup(await currentNativeAgent(native), 'effort')
    expect(group?.currentValue, 'the Worker stores no effort that nobody chose').toBe('')
    expect(group?.observedValue, 'the level that runs').toBe('max')
  })
  await retryUntilPass(async () => {
    expect(await offeredSettingsOptions(page, 'effort'), 'the effort menu after the trip').toEqual(before)
  })
  await expectSettingsChip(page, 'Max (configured)')
  const request = await sendNativeAnswer(native, 'Reply once after the model round trip.', 'ZCode answered after the round trip.')
  expectFlashAtMax(request)
})

// Auto runs the default level of the model, which ZCode states as `reasoning.defaultLevel` in its model list. The agent
// sends that level live through session/setThoughtLevel (`zcode/settings.go`, `applyZCodeThoughtLevelAxis`), and the menu
// keeps Auto, although ZCode reports the level that runs. The fixture pins High, and each mock model defaults to Max.
zcodeTest('choosing Auto runs the default level of the model and stays selected', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await chooseSettingsOption(page, 'effort-auto')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const live = await sendNativeAnswer(native, 'Reply once at the automatic effort.', 'ZCode answered at the automatic effort.')
  expectFlashAtMax(live)
  await exerciseRestoredNativeOption(native, { groupId: 'effort', value: 'auto', nativeProof: expectFlashAtMax })
})
