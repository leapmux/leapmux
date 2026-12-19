import { expect } from '@playwright/test'
import { DEVIN_CONFIG } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { DEVIN_ALT_MODEL_ID, DEVIN_MODEL_ID, DEVIN_PLAIN_MODEL_ID } from '../helpers/devinSurface'
import { exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, exerciseNativeOption } from '../helpers/nativeSettings'

// Devin has no field for the effort in a request. Each level of a model family is a model of its own.
devinTest('sends the chosen effort into native turns before and after reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: DEVIN_CONFIG.ThoughtLevel,
    value: 'high',
    nativeProof: request => expect(request.body).toHaveProperty('model', 'devin-e2e-high'),
  })
})

devinTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: DEVIN_CONFIG.ThoughtLevel, value: 'high' },
    model: DEVIN_ALT_MODEL_ID,
    nativeProof: request => expect(request.body).toHaveProperty('model', 'devin-e2e-alt-high'),
  })
})

// A model with one variant has no effort option, so the Worker drops the chosen level. Devin starts the returned model at
// its default level, which nobody chose.
devinTest('hides the effort for a model without levels and observes the default after the round trip', async ({ native }) => {
  await exerciseEffortModelRoundTrip(native, {
    effortGroupId: DEVIN_CONFIG.ThoughtLevel,
    model: DEVIN_MODEL_ID,
    chosen: 'high',
    via: DEVIN_PLAIN_MODEL_ID,
    viaEfforts: 'hidden',
    settled: { observed: 'medium' },
    nativeProof: request => expect(request.body).toHaveProperty('model', DEVIN_MODEL_ID),
  })
})
