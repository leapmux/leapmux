import { expect } from '@playwright/test'
import { HERMES_PROFILE_EFFORT } from '../helpers/hermesEnvironment'
import { HERMES_ALT_MODEL_ID, HERMES_MODEL_ID, HERMES_PLAIN_MODEL_ID, MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, exerciseNativeOption } from '../helpers/nativeSettings'
import { hermesTest } from '../hermes-fixtures'

hermesTest('uses the selected native reasoning effort before and after reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'effort',
    value: 'low',
    nativeProof: request => expect(request.body).toMatchObject({ reasoning_effort: 'low' }),
  })
})

hermesTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: HERMES_ALT_MODEL_ID,
    nativeProof: request => expect(request.body).toMatchObject({
      model: MOCK_MODELS.hermesAlt,
      reasoning_effort: 'low',
    }),
  })
})

// The profile declares the plain model without reasoning, so LeapMux offers no effort for it. The Worker clears the
// chosen level and gives the level of the session back to the profile.
hermesTest('hides the effort for a model without reasoning and returns to the level of the profile', async ({ native }) => {
  await exerciseEffortModelRoundTrip(native, {
    effortGroupId: 'effort',
    model: HERMES_MODEL_ID,
    chosen: 'low',
    via: HERMES_PLAIN_MODEL_ID,
    viaEfforts: 'hidden',
    settled: { observed: HERMES_PROFILE_EFFORT, chip: 'Medium (configured)' },
    nativeProof: request => expect(request.body).toMatchObject({
      model: MOCK_MODELS.hermes,
      reasoning_effort: HERMES_PROFILE_EFFORT,
    }),
  })
})
