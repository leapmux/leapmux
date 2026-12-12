import { expect } from '@playwright/test'
import { GOOSE_CONFIG } from '../../../src/generated/contracts/goose-protocol'
import { gooseTest } from '../goose-fixtures'
import { MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { chooseNativeModel, exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, waitForUnsetEffort } from '../helpers/nativeSettings'
import { chooseSettingsOption, expectUnsetEffortChip, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { exerciseGooseModelAndEffort } from './settingsScenario'

// A new Goose agent stores no `thinking_effort`: Goose reports its own default (`off` on the non-reasoning model, and
// the server's default on the reasoning model) as observed without persisting it across a turn or reload.
gooseTest('stores no effort for a new agent and observes the level that Goose reports', async ({ native, page }) => {
  await waitForNativeSettingsHydrated(page)
  await waitForUnsetEffort(native, 'off', GOOSE_CONFIG.ThinkingEffort)
  await expectUnsetEffortChip(page, 'Off')

  await chooseNativeModel(native, MOCK_MODELS.gooseReasoning)
  await waitForUnsetEffort(native, 'off', GOOSE_CONFIG.ThinkingEffort)
  await expectUnsetEffortChip(page, 'Off')

  const request = await sendNativeAnswer(native, 'Reply once at the default Goose effort.', 'Goose answered at its default effort.')
  expect(request.protocol).toBe('openai-responses')
  expect(request.body).toMatchObject({ model: MOCK_MODELS.gooseReasoning })

  await page.reload()
  await waitForNativeSettingsHydrated(page)
  await waitForUnsetEffort(native, 'off', GOOSE_CONFIG.ThinkingEffort)
  await expectUnsetEffortChip(page, 'Off')
})

gooseTest('keeps the high effort after a turn and reload', async ({ native }) => {
  await exerciseGooseModelAndEffort(native, 'effort')
})

// Goose keeps the raw `thinking_effort` value on a model write (`goose/settings_test.go`). The two reasoning models
// both offer Low, and the request of the new model must carry it.
gooseTest('keeps the chosen effort after a model switch and a reload', async ({ native, page }) => {
  await exerciseModelSwitchKeepsOption(native, {
    prepare: async () => {
      await chooseSettingsOption(page, `model-${MOCK_MODELS.gooseReasoning}`)
      await waitForSettingsIdle(page)
    },
    kept: { groupId: GOOSE_CONFIG.ThinkingEffort, value: 'low' },
    model: MOCK_MODELS.openai,
    nativeProof: (request) => {
      expect(request.protocol).toBe('openai-responses')
      expect(request.body).toMatchObject({
        model: MOCK_MODELS.openai,
        reasoning: { effort: 'low' },
      })
    },
  })
})

// A model that does not reason exposes only `off`, so the ACP base ends the chosen effort on the switch. Goose keeps
// its raw `thinking_effort` internally and reports it again when the reasoning model returns; nobody chose it after
// the drop, so the Worker stores no effort and observes High.
gooseTest('ends the chosen effort on a non-reasoning model and observes the returned level after the round trip', async ({ native }) => {
  await exerciseEffortModelRoundTrip(native, {
    effortGroupId: GOOSE_CONFIG.ThinkingEffort,
    model: MOCK_MODELS.gooseReasoning,
    chosen: 'high',
    via: MOCK_MODELS.goose,
    viaEfforts: ['off'],
    settled: { observed: 'high', chip: 'High (configured)' },
    nativeProof: (request) => {
      expect(request.protocol).toBe('openai-responses')
      expect(request.body).toMatchObject({
        model: MOCK_MODELS.gooseReasoning,
        reasoning: { effort: 'high' },
      })
    },
  })
})
