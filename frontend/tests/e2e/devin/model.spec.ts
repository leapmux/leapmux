import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { DEVIN_ALT_MODEL_ID } from '../helpers/devinSurface'
import { exerciseNativeOption } from '../helpers/nativeSettings'

devinTest('switches the model for the next native request', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'model',
    value: DEVIN_ALT_MODEL_ID,
    nativeProof: request => expect(request.body).toHaveProperty('model', DEVIN_ALT_MODEL_ID),
  })
})
