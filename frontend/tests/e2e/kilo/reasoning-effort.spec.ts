import { expect } from '@playwright/test'
import { MOCK_MODELS, MOCK_PROVIDER_IDS, OPENCODE_FAMILY_PLAIN_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption } from '../helpers/nativeSettings'
import { kiloTest } from '../kilo-fixtures'
import { KILO_PLAN_REMINDER } from './scenarios'
import { exercisePlanAndEffort } from './settingsScenario'

kiloTest('keeps its Plan mode and effort after a turn and reload', async ({ native }) => {
  await exercisePlanAndEffort(native, 'effort', KILO_PLAN_REMINDER)
})

// Kilo resets the effort to a variant of the new model on each model write. Both models offer high.
kiloTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'high' },
    model: `${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.pi}`,
    nativeProof: (request) => {
      expect(request.body).toMatchObject({ model: MOCK_MODELS.pi, reasoning_effort: 'high' })
    },
  })
})

// Kilo 7.8.3 states no effort option for a model that declares no reasoning variant, so the control hides, and the
// Worker drops the chosen level. When the reasoning model returns, Kilo runs the variant that the session held, Low.
// Nobody chose it for this model, so the ACP base reports it as observed and the Worker stores no effort. The native
// prompt still states the variant that the session holds.
kiloTest('hides the effort for a model without variants and observes the held variant after the round trip', async ({ native }) => {
  await exerciseEffortModelRoundTrip(native, {
    effortGroupId: 'effort',
    model: `${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.zai}`,
    chosen: 'low',
    via: OPENCODE_FAMILY_PLAIN_MODEL_ID,
    viaEfforts: 'hidden',
    settled: { observed: 'low', chip: 'Low (configured)' },
    nativeProof: request => expect(request.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: 'low' }),
  })
})
