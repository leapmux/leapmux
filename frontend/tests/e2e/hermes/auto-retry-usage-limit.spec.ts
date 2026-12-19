import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { hermesTest } from '../hermes-fixtures'

hermesTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
