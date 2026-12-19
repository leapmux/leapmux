import { expect } from '@playwright/test'
import { HERMES_ALT_MODEL_ID, MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { exerciseNativeOption } from '../helpers/nativeSettings'
import { hermesTest } from '../hermes-fixtures'

hermesTest('uses the selected native model before and after reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'model',
    value: HERMES_ALT_MODEL_ID,
    nativeProof: request => expect(request.body).toMatchObject({ model: MOCK_MODELS.hermesAlt }),
  })
})
